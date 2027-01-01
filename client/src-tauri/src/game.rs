// Launching games: fully offline, driven by `crew-compat launch-info` (contract §5.1/§5.2).
//   launchVia=loader -> <gameDir>/steamclient_loader_x64.exe, cwd = <gameDir>, args = []
//                       (ColdClientLoader.ini already carries Exe / ExeRunDir / ExeCommandLine)
//   launchVia=direct -> launch-info executable/workingDir/args if present, else the manifest launch
// The running state (game id / pid / start time / exe) lives in this process and is
// cleared by a reaper thread once the child exits.
use crate::binaries;
use crate::compat;
use crate::library;
use crate::settings;
use serde::Serialize;
use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{Mutex, OnceLock};

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct LaunchResult {
    pub game_id: String,
    pub pid: u32,
    pub started_at_ms: u64,
    /// Absolute path of the process that was started (loader or game exe).
    pub exe: String,
    pub cwd: String,
    /// "loader" | "direct"
    pub launch_via: String,
    /// Executable relative to the game directory (for display).
    pub launched_exe: String,
    /// File name of the real game executable from the manifest (`launch.executable`).
    /// In loader mode the running state is tracked by this process (contract §8.6).
    pub game_exe: String,
    /// PID of the game process once observed (loader mode); null right after launch.
    pub game_pid: Option<u32>,
    /// "process" (watch the game executable), "loader" (fall back to the loader child),
    /// or "direct" (the started process is the game).
    pub monitor: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RunningGame {
    /// Effective pid: the observed game process when known, else the started process.
    pub game_id: String,
    pub pid: u32,
    pub started_at_ms: u64,
    pub exe: String,
    pub launch_via: String,
    /// Observed game process id (loader mode; null until seen) or the direct child pid.
    pub game_pid: Option<u32>,
    /// Loader child pid in loader mode (null in direct mode).
    pub loader_pid: Option<u32>,
    /// Manifest game executable file name that is being watched (loader mode).
    pub game_exe: Option<String>,
    /// "process" | "loader" | "direct" — see `LaunchResult::monitor`.
    pub monitor: String,
}

struct RunningEntry {
    /// Effective pid (game pid when known, else the started process).
    pid: u32,
    started_at_ms: u64,
    exe: String,
    launch_via: String,
    loader_pid: Option<u32>,
    game_pid: Option<u32>,
    game_exe: Option<String>,
    monitor: String,
}

fn running_map() -> &'static Mutex<HashMap<String, RunningEntry>> {
    static RUNNING: OnceLock<Mutex<HashMap<String, RunningEntry>>> = OnceLock::new();
    RUNNING.get_or_init(|| Mutex::new(HashMap::new()))
}

pub fn is_running(game_id: &str) -> bool {
    running_map()
        .lock()
        .map(|m| m.contains_key(game_id))
        .unwrap_or(false)
}

pub fn running_games() -> Vec<RunningGame> {
    let mut out: Vec<RunningGame> = match running_map().lock() {
        Ok(m) => m
            .iter()
            .map(|(game_id, e)| RunningGame {
                game_id: game_id.clone(),
                pid: e.pid,
                started_at_ms: e.started_at_ms,
                exe: e.exe.clone(),
                launch_via: e.launch_via.clone(),
                game_pid: e.game_pid,
                loader_pid: e.loader_pid,
                game_exe: e.game_exe.clone(),
                monitor: e.monitor.clone(),
            })
            .collect(),
        Err(_) => Vec::new(),
    };
    out.sort_by_key(|g| g.started_at_ms);
    out
}

/// Does this entry belong to the process we started (`started_pid` = child id at launch)?
fn entry_belongs(entry: &RunningEntry, started_pid: u32) -> bool {
    match entry.loader_pid {
        Some(lp) => lp == started_pid,
        None => entry.pid == started_pid,
    }
}

/// Clear the entry for `key` when it still belongs to the launch identified by `started_pid`.
fn remove_if_same(key: &str, started_pid: u32) {
    if let Ok(mut m) = running_map().lock() {
        let same = m
            .get(key)
            .map(|e| entry_belongs(e, started_pid))
            .unwrap_or(false);
        if same {
            m.remove(key);
        }
    }
}

/// Update the tracked game pid / monitor mode for an entry that still belongs to `started_pid`.
fn update_entry(
    key: &str,
    started_pid: u32,
    game_pid: Option<u32>,
    monitor: Option<&str>,
) {
    if let Ok(mut m) = running_map().lock() {
        if let Some(e) = m.get_mut(key) {
            if !entry_belongs(e, started_pid) {
                return;
            }
            if let Some(gp) = game_pid {
                e.game_pid = Some(gp);
                e.pid = gp;
            }
            if let Some(mode) = monitor {
                e.monitor = mode.to_string();
            }
        }
    }
}

/// PIDs of running processes whose image name equals `exe_name` (case-insensitive), except
/// `exclude_pid`. Windows: `tasklist /FI "IMAGENAME eq <name>" /NH /FO CSV` (no extra crates).
#[cfg(windows)]
fn find_processes_by_name(exe_name: &str, exclude_pid: u32) -> Vec<u32> {
    let tasklist = std::env::var_os("SystemRoot")
        .map(|r| PathBuf::from(r).join("System32").join("tasklist.exe"))
        .filter(|p| p.is_file())
        .unwrap_or_else(|| PathBuf::from("tasklist.exe"));
    let filter = format!("IMAGENAME eq {exe_name}");
    let output = match binaries::hidden_command(&tasklist)
        .args(["/FI", &filter, "/NH", "/FO", "CSV"])
        .stdin(Stdio::null())
        .output()
    {
        Ok(o) => o,
        Err(_) => return Vec::new(),
    };
    let text = String::from_utf8_lossy(&output.stdout);
    let lower_name = exe_name.to_lowercase();
    let mut pids: Vec<u32> = Vec::new();
    for line in text.lines() {
        let line = line.trim();
        if !line.starts_with('"') {
            // "INFO: No tasks are running..." (localized) or an empty line.
            continue;
        }
        let mut fields = line.split("\",\"");
        let name = fields
            .next()
            .unwrap_or("")
            .trim_matches('"')
            .trim();
        if name.to_lowercase() != lower_name {
            continue;
        }
        let pid_text = fields.next().unwrap_or("").trim_matches('"').trim();
        if let Ok(pid) = pid_text.parse::<u32>() {
            if pid != exclude_pid && !pids.contains(&pid) {
                pids.push(pid);
            }
        }
    }
    pids
}

#[cfg(not(windows))]
fn find_processes_by_name(_exe_name: &str, _exclude_pid: u32) -> Vec<u32> {
    Vec::new()
}

/// How long the loader may take to get the real game process going before we fall back to
/// the loader child lifecycle (contract §8.6).
const LOADER_GAME_GRACE: std::time::Duration = std::time::Duration::from_secs(20);
const PROCESS_POLL: std::time::Duration = std::time::Duration::from_millis(350);

/// Reaper for a loader launch: the loader (`steamclient_loader_x64.exe`) may exit while the
/// real game keeps running, so the running state follows the manifest game executable.
///   - game process seen → running until it disappears, then clear the entry;
///   - no game process within 20 s → fall back to the loader child lifecycle (clear when the
///     loader has exited / exits later), and mark `monitor = "loader"`.
fn watch_loader_launch(key: String, started_pid: u32, mut child: std::process::Child, game_name: String) {
    let started = std::time::Instant::now();
    let mut child_exited = false;
    let mut confirmed = false;
    let mut fallback = game_name.trim().is_empty();
    if fallback {
        update_entry(&key, started_pid, None, Some("loader"));
    }
    loop {
        std::thread::sleep(PROCESS_POLL);
        if !child_exited {
            match child.try_wait() {
                Ok(Some(_)) => child_exited = true,
                Ok(None) => {}
                Err(_) => child_exited = true,
            }
        }
        let mut seen_pid: Option<u32> = None;
        if !fallback {
            let pids = find_processes_by_name(&game_name, started_pid);
            if !pids.is_empty() {
                confirmed = true;
                seen_pid = Some(pids[0]);
            }
        }
        if seen_pid.is_some() {
            update_entry(&key, started_pid, seen_pid, Some("process"));
        } else if confirmed {
            // The game process existed earlier and is gone now: the game has exited.
            remove_if_same(&key, started_pid);
            break;
        } else if fallback {
            if child_exited {
                remove_if_same(&key, started_pid);
                break;
            }
        } else if started.elapsed() >= LOADER_GAME_GRACE {
            // Never saw the game process within the grace window: trust the loader child.
            fallback = true;
            update_entry(&key, started_pid, None, Some("loader"));
            if child_exited {
                remove_if_same(&key, started_pid);
                break;
            }
        }
    }
}

/// Join a validated relative path (using '/') onto the game directory.
fn resolve_under_game(game_dir: &Path, rel: &str, what: &str) -> Result<PathBuf, String> {
    library::validate_relative_path(rel, what)?;
    let mut p = game_dir.to_path_buf();
    for seg in rel.split('/') {
        p.push(seg);
    }
    Ok(p)
}

/// Working directory relative to game/ ("." or empty = the game directory itself).
fn resolve_workdir(game_dir: &Path, rel: &str) -> Result<PathBuf, String> {
    let r = rel.trim();
    if r.is_empty() || r == "." {
        return Ok(game_dir.to_path_buf());
    }
    if r.starts_with('/') || r.contains('\\') || r.contains(':') || r.contains('\0') {
        return Err(format!("工作目录不合法（必须为相对 game/ 的路径）：{rel}"));
    }
    let mut p = game_dir.to_path_buf();
    for seg in r.split('/') {
        if seg.is_empty() || seg == ".." {
            return Err(format!("工作目录不合法（不允许空段或 ..）：{rel}"));
        }
        if seg != "." {
            p.push(seg);
        }
    }
    Ok(p)
}

pub fn launch(game_id: &str, force: bool) -> Result<LaunchResult, String> {
    library::validate_game_id(game_id)?;
    let root = library::game_root(game_id)?;
    if !root.is_dir() {
        return Err(format!(
            "游戏 {game_id} 未导入（目录不存在：{}）",
            root.display()
        ));
    }
    let manifest = library::read_manifest_from(&root)
        .map_err(|e| format!("无法读取 crewpack.json：{e}；请删除该游戏后重新导入。"))?;
    let game_dir = root.join("game");
    if !game_dir.is_dir() {
        return Err(format!("游戏目录不存在：{}", game_dir.display()));
    }

    if let Ok(m) = running_map().lock() {
        if let Some(entry) = m.get(game_id) {
            return Err(format!(
                "游戏已在运行中（PID {}）。请先退出游戏窗口后再启动。",
                entry.pid
            ));
        }
    }

    // 1) Always ask crew-compat how to launch (loader vs direct). A missing binary or a
    //    failed launch-info call is surfaced as a clear Chinese error.
    let info = compat::launch_info(game_id)?;

    // 2) Unless the user explicitly forced it, require a healthy GBE installation.
    if !force {
        let status = compat::compute_status(game_id, &game_dir, Some(&manifest));
        if status.state != "installed" {
            let action = if status.state == "needs_repair" {
                "修复"
            } else {
                "安装"
            };
            return Err(format!(
                "无法启动：{}。请先在游戏库中「{action} GBE」后再启动；若该游戏无需 GBE，可在提示中选择「仍然启动」。",
                status.message
            ));
        }
    }

    // 3) Build the launch spec.
    let use_loader = info.installed && info.launch_via == "loader";
    let (rel_exe, rel_workdir, args) = if use_loader {
        let exe = if info.executable.trim().is_empty() {
            "steamclient_loader_x64.exe".to_string()
        } else {
            info.executable.trim().replace('\\', "/")
        };
        // ColdClientLoader.ini already carries Exe / ExeRunDir / ExeCommandLine.
        (exe, ".".to_string(), Vec::new())
    } else if info.installed
        && info.launch_via == "direct"
        && !info.executable.trim().is_empty()
    {
        (
            info.executable.trim().replace('\\', "/"),
            if info.working_dir.trim().is_empty() {
                ".".to_string()
            } else {
                info.working_dir.trim().to_string()
            },
            info.args.clone(),
        )
    } else {
        // Not installed, or launch-info gave no executable: fall back to the manifest.
        (
            manifest.launch.executable.trim().replace('\\', "/"),
            if manifest.launch.working_dir.trim().is_empty() {
                ".".to_string()
            } else {
                manifest.launch.working_dir.trim().to_string()
            },
            manifest.launch.args.clone(),
        )
    };
    let launch_via = if use_loader { "loader" } else { "direct" };

    let exe_path = resolve_under_game(&game_dir, &rel_exe, "启动程序 executable")?;
    if !exe_path.is_file() {
        return Err(format!(
            "找不到启动程序：{}（launchVia={launch_via}）。请检查 crewpack.json 的 launch.executable，或重新安装/修复 GBE。",
            exe_path.display()
        ));
    }
    let cwd = resolve_workdir(&game_dir, &rel_workdir)?;
    if !cwd.is_dir() {
        return Err(format!(
            "工作目录不存在：{}（launchVia={launch_via}）",
            cwd.display()
        ));
    }

    // File name of the real game executable (manifest `launch.executable`): running/exit
    // detection in loader mode follows this process name (contract §8.6).
    let game_name = manifest
        .launch
        .executable
        .trim()
        .replace('\\', "/")
        .rsplit('/')
        .next()
        .unwrap_or("")
        .trim()
        .to_string();
    let watch_by_process = use_loader && !game_name.is_empty();
    let monitor_mode = if use_loader {
        if watch_by_process {
            "process"
        } else {
            "loader"
        }
    } else {
        "direct"
    };

    let mut cmd = Command::new(&exe_path);
    cmd.current_dir(&cwd);
    if !args.is_empty() {
        cmd.args(&args);
    }
    cmd.stdin(Stdio::null());

    let mut child = cmd.spawn().map_err(|e| {
        format!(
            "启动进程失败（{}）：{e}。请确认可执行文件有效且未被安全软件拦截。",
            exe_path.display()
        )
    })?;
    let pid = child.id();
    let started_at_ms = settings::now_ms();
    let exe_string = exe_path.to_string_lossy().into_owned();

    {
        let mut m = running_map()
            .lock()
            .map_err(|_| "内部运行状态锁损坏，无法记录运行状态；请重启客户端。".to_string())?;
        m.insert(
            game_id.to_string(),
            RunningEntry {
                pid,
                started_at_ms,
                exe: exe_string.clone(),
                launch_via: launch_via.to_string(),
                loader_pid: if use_loader { Some(pid) } else { None },
                game_pid: if use_loader { None } else { Some(pid) },
                game_exe: if watch_by_process {
                    Some(game_name.clone())
                } else {
                    None
                },
                monitor: monitor_mode.to_string(),
            },
        );
    }

    // Loader launches: the loader may exit while the real game keeps running → watch the
    // manifest game executable. Direct launches: the child itself is the game.
    let key = game_id.to_string();
    if use_loader {
        let watch_name = game_name.clone();
        std::thread::spawn(move || watch_loader_launch(key, pid, child, watch_name));
    } else {
        std::thread::spawn(move || {
            let _ = child.wait();
            remove_if_same(&key, pid);
        });
    }

    Ok(LaunchResult {
        game_id: game_id.to_string(),
        pid,
        started_at_ms,
        exe: exe_string,
        cwd: cwd.to_string_lossy().into_owned(),
        launch_via: launch_via.to_string(),
        launched_exe: rel_exe,
        game_exe: game_name,
        game_pid: if use_loader { None } else { Some(pid) },
        monitor: monitor_mode.to_string(),
    })
}
