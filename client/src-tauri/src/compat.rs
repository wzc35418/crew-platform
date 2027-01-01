// GBE compatibility layer: status / install / verify / repair / uninstall.
// All real work is delegated to `crew-compat.exe` (docs/CONTRACT.md §4) and
// its `.crewcompat/state.json`; this module only orchestrates and translates.
use crate::binaries::{self, cli_error_code, cli_error_text, parse_json_output, run_cli};
use crate::library::{self, CrewPackManifest};
use crate::settings;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::fs;
use std::path::{Path, PathBuf};

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CompatStatus {
    pub game_id: String,
    /// `state.json` exists (GBE was installed by crew-compat).
    pub installed: bool,
    pub state_present: bool,
    pub verify_ok: bool,
    pub gbe_release: String,
    pub overlay: bool,
    pub app_id: u32,
    /// Install mode recorded in state.json: "regular" | "steamclient" | "" (not installed).
    pub mode: String,
    /// Launch mode recorded in state.json: "direct" | "loader" | "" (not installed).
    pub launch_via: String,
    pub issues: Vec<String>,
    /// "installed" | "not_installed" | "needs_repair"
    pub state: String,
    pub binary_found: bool,
    pub message: String,
}

#[derive(Debug, Clone, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
pub struct CompatOptions {
    pub account_name: Option<String>,
    pub language: Option<String>,
    pub overlay: Option<bool>,
    /// "auto" | "regular" | "steamclient". None = steamclient when overlay is true, regular otherwise.
    pub mode: Option<String>,
    pub listen_port: Option<u16>,
    pub force: Option<bool>,
    pub app_id: Option<u32>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncAccountFailed {
    pub game_id: String,
    pub error: String,
}

/// Result of `sync_gbe_account_name` (contract §8.3).
#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncAccountResult {
    pub updated: Vec<String>,
    pub failed: Vec<SyncAccountFailed>,
}

/// Result of `crew-compat launch-info --game-dir <game> --json` (contract §4.3).
#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct LaunchInfo {
    pub ok: bool,
    pub installed: bool,
    /// "direct" | "loader"
    pub launch_via: String,
    /// Path relative to the game directory ("" -> fall back to the manifest).
    pub executable: String,
    /// Path relative to the game directory, "." = the game directory itself.
    pub working_dir: String,
    pub args: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct VerifyResult {
    pub ok: bool,
    pub issues: Vec<String>,
    pub raw: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CompatActionResult {
    pub message: String,
    pub raw: String,
    pub restored: Vec<String>,
    pub removed: Vec<String>,
}

#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct StateFile {
    #[allow(dead_code)]
    schema_version: u32,
    #[allow(dead_code)]
    game_id: String,
    app_id: u32,
    gbe_release: String,
    #[serde(default)]
    mode: String,
    #[serde(default)]
    launch_via: String,
    options: StateOptions,
}

#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct StateOptions {
    overlay: Option<bool>,
    #[allow(dead_code)]
    account_name: String,
    #[allow(dead_code)]
    language: String,
    #[allow(dead_code)]
    listen_port: Option<u16>,
}

struct GameCtx {
    game_dir: PathBuf,
    manifest_path: PathBuf,
    manifest: CrewPackManifest,
}

fn state_file_path(game_dir: &Path) -> PathBuf {
    game_dir.join(".crewcompat").join("state.json")
}

fn read_state(game_dir: &Path) -> Option<StateFile> {
    let text = fs::read_to_string(state_file_path(game_dir)).ok()?;
    serde_json::from_str::<StateFile>(&text).ok()
}

fn game_ctx(game_id: &str) -> Result<GameCtx, String> {
    library::validate_game_id(game_id)?;
    let root = library::game_root(game_id)?;
    if !root.is_dir() {
        return Err(format!(
            "游戏 {game_id} 未导入（目录不存在：{}）",
            root.display()
        ));
    }
    let manifest_path = root.join("crewpack.json");
    let manifest = library::read_manifest_from(&root).map_err(|e| {
        format!("无法读取 {}：{e}；请删除该游戏后重新导入 CrewPack。", manifest_path.display())
    })?;
    let game_dir = root.join("game");
    if !game_dir.is_dir() {
        return Err(format!(
            "游戏 {game_id} 的 game/ 目录不存在：{}",
            game_dir.display()
        ));
    }
    Ok(GameCtx {
        game_dir,
        manifest_path,
        manifest,
    })
}

fn string_list(v: &Value, key: &str) -> Vec<String> {
    v.get(key)
        .and_then(|x| x.as_array())
        .map(|arr| {
            arr.iter()
                .map(|item| match item {
                    Value::String(s) => s.clone(),
                    other => other.to_string(),
                })
                .filter(|s| !s.trim().is_empty())
                .collect()
        })
        .unwrap_or_default()
}

fn parse_verify(v: &Value) -> (bool, Vec<String>) {
    let ok = v.get("ok").and_then(|x| x.as_bool()).unwrap_or(false);
    let issues = string_list(v, "issues");
    (ok, issues)
}

fn json_ok_failed(out: &binaries::CliOutput, parsed: &Option<Value>) -> bool {
    if !out.success {
        return true;
    }
    matches!(
        parsed.as_ref().and_then(|v| v.get("ok").and_then(|x| x.as_bool())),
        Some(false)
    )
}

/// Derive the UI status without requiring the game directory to exist.
pub fn compute_status(game_id: &str, game_dir: &Path, manifest: Option<&CrewPackManifest>) -> CompatStatus {
    let state_path = state_file_path(game_dir);
    let state_present = state_path.is_file();
    let state = read_state(game_dir);
    let manifest_mode = manifest.map(|m| m.mode.as_str()).unwrap_or("");
    let manifest_release = manifest
        .map(|m| m.compatibility.gbe_release.clone())
        .unwrap_or_default();

    let mut binary_found = true;
    let mut verify_ok = false;
    let mut issues: Vec<String> = Vec::new();

    match binaries::resolve_crew_compat() {
        Err(err) => {
            binary_found = false;
            issues.push(err);
        }
        Ok(bin) => {
            let args = vec![
                "verify".to_string(),
                "--game-dir".to_string(),
                game_dir.to_string_lossy().into_owned(),
                "--json".to_string(),
            ];
            match run_cli(&bin, &args) {
                Err(err) => {
                    issues.push(err);
                }
                Ok(out) => {
                    if let Some(v) = parse_json_output(&out.stdout) {
                        let (ok, mut found) = parse_verify(&v);
                        verify_ok = ok;
                        issues.append(&mut found);
                        if !ok && issues.is_empty() {
                            issues.push("crew-compat verify 未通过（未返回具体问题）".to_string());
                        }
                    } else if !out.success {
                        issues.push(cli_error_text("crew-compat", &out));
                    } else {
                        issues.push(format!(
                            "无法解析 crew-compat verify 输出：{}",
                            binaries::clip(&out.stdout, 200)
                        ));
                    }
                }
            }
        }
    }

    let gbe_release = state
        .as_ref()
        .map(|s| s.gbe_release.clone())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| manifest_release.clone());
    let app_id = state
        .as_ref()
        .map(|s| s.app_id)
        .filter(|n| *n > 0)
        .unwrap_or_else(|| manifest.map(|m| m.steam_app_id).unwrap_or(0));
    let overlay = state
        .as_ref()
        .and_then(|s| s.options.overlay)
        .unwrap_or(true);
    let mode = state
        .as_ref()
        .map(|s| s.mode.trim().to_string())
        .unwrap_or_default();
    let launch_via = state
        .as_ref()
        .map(|s| s.launch_via.trim().to_string())
        .unwrap_or_default();

    let (state_name, installed, message) = if !state_present {
        // Not installed: verify failures are expected, keep issues empty.
        issues.clear();
        let mut msg = String::from("未安装 GBE");
        if !binary_found {
            msg.push_str("（且未找到 crew-compat.exe，无法安装/校验）");
        } else if manifest_mode == "source" {
            msg.push_str("（source 包需安装 GBE）");
        } else if manifest_mode == "prepared" {
            msg.push_str("（预置包已含 GBE；建议安装由平台管理的 GBE 以支持校验/修复）");
        }
        ("not_installed".to_string(), false, msg)
    } else if verify_ok && state.is_some() {
        let rel = if gbe_release.is_empty() {
            "版本未知".to_string()
        } else {
            gbe_release.clone()
        };
        let how = match (mode.as_str(), launch_via.as_str()) {
            ("steamclient", "loader") => " · steamclient 模式，经 loader 启动",
            ("regular", "direct") => " · regular 模式，直接启动",
            ("steamclient", _) => " · steamclient 模式",
            ("regular", _) => " · regular 模式",
            _ => "",
        };
        (
            "installed".to_string(),
            true,
            format!("GBE 已安装（{rel}{how}）"),
        )
    } else {
        if state.is_none() {
            issues.insert(
                0,
                "state.json 存在但无法解析（可能已损坏），可尝试「修复 GBE」".to_string(),
            );
        }
        if issues.is_empty() {
            issues.push("crew-compat verify 未通过".to_string());
        }
        let msg = if binary_found {
            format!("GBE 安装状态异常，可修复（{} 项校验问题）", issues.len())
        } else {
            "GBE 安装状态异常（未找到 crew-compat.exe，无法校验/修复）".to_string()
        };
        ("needs_repair".to_string(), true, msg)
    };

    CompatStatus {
        game_id: game_id.to_string(),
        installed,
        state_present,
        verify_ok,
        gbe_release,
        overlay,
        app_id,
        mode,
        launch_via,
        issues,
        state: state_name,
        binary_found,
        message,
    }
}

pub fn compat_status(game_id: &str) -> Result<CompatStatus, String> {
    library::validate_game_id(game_id)?;
    let root = library::game_root(game_id)?;
    let game_dir = root.join("game");
    let manifest = library::read_manifest_from(&root).ok();
    Ok(compute_status(game_id, &game_dir, manifest.as_ref()))
}

pub fn compat_verify(game_id: &str) -> Result<VerifyResult, String> {
    let ctx = game_ctx(game_id)?;
    let bin = binaries::resolve_crew_compat()?;
    let args = vec![
        "verify".to_string(),
        "--game-dir".to_string(),
        ctx.game_dir.to_string_lossy().into_owned(),
        "--json".to_string(),
    ];
    let out = run_cli(&bin, &args)?;
    let raw = binaries::clip(&out.stdout, 4000);
    if let Some(v) = parse_json_output(&out.stdout) {
        let (ok, issues) = parse_verify(&v);
        return Ok(VerifyResult { ok, issues, raw });
    }
    if out.success {
        Ok(VerifyResult {
            ok: true,
            issues: Vec::new(),
            raw,
        })
    } else {
        Err(format!("校验失败：{}", cli_error_text("crew-compat", &out)))
    }
}

pub fn compat_install(game_id: &str, options: Option<CompatOptions>) -> Result<CompatActionResult, String> {
    let ctx = game_ctx(game_id)?;
    let cfg = settings::load_settings();
    let opts = options.unwrap_or_default();
    let bin = binaries::resolve_crew_compat()?;

    let non_empty = |v: &str| -> Option<String> {
        let t = v.trim();
        if t.is_empty() {
            None
        } else {
            Some(t.to_string())
        }
    };

    // The GBE account name is always the current display name (passed by the UI; no
    // separate setting any more). "Player" is only a fallback for headless callers.
    let account_name = opts
        .account_name
        .as_deref()
        .and_then(non_empty)
        .unwrap_or_else(|| "Player".to_string());
    let language = opts
        .language
        .as_deref()
        .and_then(non_empty)
        .or_else(|| non_empty(&cfg.language))
        .unwrap_or_else(|| "schinese".to_string());
    let overlay = opts.overlay.unwrap_or(cfg.overlay);
    let listen_port = opts.listen_port.unwrap_or(47584);
    if listen_port == 0 {
        return Err("GBE listen port 需在 1..65535 之间".to_string());
    }
    // Portable payload lookup (contract §8.3): <installDir>/gbe/<release> → newest
    // subdirectory → %LOCALAPPDATA%/CrewPlatform/gbe/<release>. When nothing is found the
    // release name is still passed so crew-compat can try its own defaults.
    let (gbe_dir, gbe_release) = match settings::resolve_gbe_payload() {
        Some((dir, release)) => (
            Some(dir.to_string_lossy().into_owned()),
            Some(release),
        ),
        None => (
            None,
            Some(
                non_empty(&ctx.manifest.compatibility.gbe_release)
                    .unwrap_or_else(|| settings::DEFAULT_GBE_RELEASE.to_string()),
            ),
        ),
    };
    let app_id = opts
        .app_id
        .or_else(|| (ctx.manifest.steam_app_id > 0).then_some(ctx.manifest.steam_app_id));
    let force = opts.force.unwrap_or(false);

    // Install mode (contract §4.3 / §5.2): overlay needs the steamclient (ColdClientLoader)
    // mode; without overlay we use regular. An explicit "auto" lets crew-compat decide.
    let mode = match opts.mode.as_deref().map(str::trim) {
        Some("auto") => "auto".to_string(),
        Some("regular") => "regular".to_string(),
        Some("steamclient") => "steamclient".to_string(),
        Some(other) if !other.is_empty() => {
            return Err(format!("不支持的 GBE 安装模式：{other}（可选 auto / regular / steamclient）"));
        }
        _ => {
            if overlay {
                "steamclient".to_string()
            } else {
                "regular".to_string()
            }
        }
    };

    let mut args: Vec<String> = vec![
        "install".to_string(),
        "--game-dir".to_string(),
        ctx.game_dir.to_string_lossy().into_owned(),
        "--manifest".to_string(),
        ctx.manifest_path.to_string_lossy().into_owned(),
    ];
    if let Some(id) = app_id {
        args.push("--appid".to_string());
        args.push(id.to_string());
    }
    args.push("--account-name".to_string());
    args.push(account_name);
    args.push("--language".to_string());
    args.push(language);
    args.push(format!("--overlay={overlay}"));
    args.push("--mode".to_string());
    args.push(mode);
    args.push("--listen-port".to_string());
    args.push(listen_port.to_string());
    if let Some(dir) = gbe_dir {
        args.push("--gbe-dir".to_string());
        args.push(dir);
    }
    if let Some(release) = gbe_release {
        args.push("--gbe-release".to_string());
        args.push(release);
    }
    if force {
        args.push("--force".to_string());
    }
    args.push("--json".to_string());

    let out = run_cli(&bin, &args)?;
    let parsed = parse_json_output(&out.stdout).or_else(|| parse_json_output(&out.stderr));
    if json_ok_failed(&out, &parsed) {
        let text = cli_error_text("crew-compat", &out);
        if text.contains("already_installed") {
            return Err(
                "GBE 已安装（already_installed）。如需重新安装或修复，请使用「修复 GBE」。".to_string(),
            );
        }
        return Err(format!("安装 GBE 失败：{text}"));
    }

    let release = read_state(&ctx.game_dir)
        .map(|s| s.gbe_release)
        .unwrap_or_default();
    let message = if release.is_empty() {
        "GBE 安装完成".to_string()
    } else {
        format!("GBE 安装完成（{release}）")
    };
    Ok(CompatActionResult {
        message,
        raw: binaries::clip(&out.stdout, 4000),
        restored: Vec::new(),
        removed: Vec::new(),
    })
}

pub fn compat_repair(game_id: &str) -> Result<CompatActionResult, String> {
    let ctx = game_ctx(game_id)?;
    let bin = binaries::resolve_crew_compat()?;

    let mut args: Vec<String> = vec![
        "repair".to_string(),
        "--game-dir".to_string(),
        ctx.game_dir.to_string_lossy().into_owned(),
    ];
    if let Some((dir, _release)) = settings::resolve_gbe_payload() {
        args.push("--gbe-dir".to_string());
        args.push(dir.to_string_lossy().into_owned());
    }
    args.push("--json".to_string());

    let out = run_cli(&bin, &args)?;
    let parsed = parse_json_output(&out.stdout).or_else(|| parse_json_output(&out.stderr));
    if json_ok_failed(&out, &parsed) {
        return Err(format!("修复 GBE 失败：{}", cli_error_text("crew-compat", &out)));
    }
    let restored = parsed.as_ref().map(|v| string_list(v, "restored")).unwrap_or_default();
    let removed = parsed.as_ref().map(|v| string_list(v, "removed")).unwrap_or_default();
    Ok(CompatActionResult {
        message: "GBE 修复完成".to_string(),
        raw: binaries::clip(&out.stdout, 4000),
        restored,
        removed,
    })
}

/// `crew-compat launch-info --game-dir <gameDir> --json`.
/// When GBE is not installed, crew-compat answers `{ok:true, installed:false, launchVia:"direct"}`
/// and the caller falls back to the manifest launch spec. A missing crew-compat binary or a
/// failed launch-info call is a hard, clearly-worded error (contract §5.1).
pub fn launch_info(game_id: &str) -> Result<LaunchInfo, String> {
    library::validate_game_id(game_id)?;
    let root = library::game_root(game_id)?;
    if !root.is_dir() {
        return Err(format!(
            "无法获取启动信息：游戏 {game_id} 未导入（目录不存在：{}）",
            root.display()
        ));
    }
    let game_dir = root.join("game");
    if !game_dir.is_dir() {
        return Err(format!(
            "无法获取启动信息：游戏 {game_id} 的 game/ 目录不存在：{}",
            game_dir.display()
        ));
    }
    let bin = binaries::resolve_crew_compat().map_err(|e| format!("无法获取启动信息：{e}"))?;
    let cmd_args = vec![
        "launch-info".to_string(),
        "--game-dir".to_string(),
        game_dir.to_string_lossy().into_owned(),
        "--json".to_string(),
    ];
    let out = run_cli(&bin, &cmd_args).map_err(|e| format!("无法执行 crew-compat launch-info：{e}"))?;
    let parsed = parse_json_output(&out.stdout).or_else(|| parse_json_output(&out.stderr));
    let v = match parsed {
        Some(v) => v,
        None => {
            let text = cli_error_text("crew-compat", &out);
            return Err(format!(
                "crew-compat launch-info 失败：{text}（stdout：{}）",
                binaries::clip(&out.stdout, 200)
            ));
        }
    };
    let ok = v.get("ok").and_then(|x| x.as_bool()).unwrap_or(out.success);
    if !ok || !out.success {
        let text = cli_error_text("crew-compat", &out);
        return Err(format!(
            "crew-compat launch-info 失败：{}",
            if text.is_empty() {
                "未知错误".to_string()
            } else {
                text
            }
        ));
    }
    let installed = v.get("installed").and_then(|x| x.as_bool()).unwrap_or(false);
    let launch_via = v
        .get("launchVia")
        .and_then(|x| x.as_str())
        .filter(|s| !s.trim().is_empty())
        .unwrap_or("direct")
        .to_string();
    let executable = v
        .get("executable")
        .and_then(|x| x.as_str())
        .unwrap_or("")
        .to_string();
    let working_dir = v
        .get("workingDir")
        .and_then(|x| x.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(".")
        .to_string();
    let launch_args = string_list(&v, "args");
    Ok(LaunchInfo {
        ok: true,
        installed,
        launch_via,
        executable,
        working_dir,
        args: launch_args,
    })
}

pub fn compat_uninstall(game_id: &str) -> Result<CompatActionResult, String> {
    let ctx = game_ctx(game_id)?;
    let bin = binaries::resolve_crew_compat()?;
    let args = vec![
        "uninstall".to_string(),
        "--game-dir".to_string(),
        ctx.game_dir.to_string_lossy().into_owned(),
        "--json".to_string(),
    ];
    let out = run_cli(&bin, &args)?;
    let parsed = parse_json_output(&out.stdout).or_else(|| parse_json_output(&out.stderr));
    if json_ok_failed(&out, &parsed) {
        return Err(format!("卸载 GBE 失败：{}", cli_error_text("crew-compat", &out)));
    }
    let restored = parsed.as_ref().map(|v| string_list(v, "restored")).unwrap_or_default();
    let removed = parsed.as_ref().map(|v| string_list(v, "removed")).unwrap_or_default();
    let message = if restored.is_empty() && removed.is_empty() {
        "GBE 已卸载".to_string()
    } else {
        format!("GBE 已卸载（恢复 {} 个文件，移除 {} 个文件）", restored.len(), removed.len())
    };
    Ok(CompatActionResult {
        message,
        raw: binaries::clip(&out.stdout, 4000),
        restored,
        removed,
    })
}

/// Validate a GBE account name (trimmed 1..64 chars, no CR/LF/control chars).
pub fn validate_account_name(name: &str) -> Result<String, String> {
    let n = name.trim();
    if n.is_empty() || n.chars().count() > 64 {
        return Err("账号名需为 1..64 个字符".to_string());
    }
    if n.chars().any(|c| c == '\r' || c == '\n' || c.is_control()) {
        return Err("账号名不能包含换行或控制字符".to_string());
    }
    Ok(n.to_string())
}

/// Rewrite the GBE account name of every installed game in the library via
/// `crew-compat set-account` (contract §8.2 / §8.3). Games without
/// `.crewcompat/state.json` are skipped; individual failures are reported per game.
pub fn sync_gbe_account_name(name: &str) -> Result<SyncAccountResult, String> {
    let name = validate_account_name(name)?;
    let lib = settings::library_dir();
    let mut updated: Vec<String> = Vec::new();
    let mut failed: Vec<SyncAccountFailed> = Vec::new();
    let entries = match fs::read_dir(&lib) {
        Ok(rd) => rd,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            return Ok(SyncAccountResult { updated, failed })
        }
        Err(e) => return Err(format!("无法读取库目录 {}：{e}", lib.display())),
    };
    let bin = binaries::resolve_crew_compat();
    let mut game_ids: Vec<String> = Vec::new();
    for entry in entries.flatten() {
        let root = entry.path();
        if !root.is_dir() {
            continue;
        }
        let game_id = entry.file_name().to_string_lossy().into_owned();
        if library::validate_game_id(&game_id).is_err() {
            continue;
        }
        if !root
            .join("game")
            .join(".crewcompat")
            .join("state.json")
            .is_file()
        {
            continue;
        }
        game_ids.push(game_id);
    }
    game_ids.sort();
    for game_id in game_ids {
        let game_dir = lib.join(&game_id).join("game");
        let bin_path = match &bin {
            Ok(p) => p,
            Err(e) => {
                failed.push(SyncAccountFailed {
                    game_id,
                    error: e.clone(),
                });
                continue;
            }
        };
        let args = vec![
            "set-account".to_string(),
            "--game-dir".to_string(),
            game_dir.to_string_lossy().into_owned(),
            "--account-name".to_string(),
            name.clone(),
            "--json".to_string(),
        ];
        match run_cli(bin_path, &args) {
            Err(e) => failed.push(SyncAccountFailed {
                game_id,
                error: e,
            }),
            Ok(out) => {
                let parsed =
                    parse_json_output(&out.stdout).or_else(|| parse_json_output(&out.stderr));
                if json_ok_failed(&out, &parsed) {
                    let code = cli_error_code(&out);
                    let mut text = cli_error_text("crew-compat", &out);
                    if code == "usage" || code == "unknown_command" || text.contains("unknown command")
                    {
                        text = format!("当前 crew-compat.exe 不支持 set-account（{text}）");
                    }
                    failed.push(SyncAccountFailed {
                        game_id,
                        error: text,
                    });
                } else {
                    updated.push(game_id);
                }
            }
        }
    }
    Ok(SyncAccountResult { updated, failed })
}
