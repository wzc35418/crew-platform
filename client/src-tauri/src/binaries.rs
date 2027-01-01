// External CLI helpers: locating crewpack.exe / crew-compat.exe / wireguard.exe
// and running them without flashing console windows.
//
// v2 search order (docs/CONTRACT.md §8.3): next to the client exe → `<exeDir>/bin/`
// → `bin/` under each ancestor directory (dev layout hits <repo>/bin) → PATH.
use serde_json::Value;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

#[cfg(windows)]
use std::os::windows::process::CommandExt;

#[cfg(windows)]
const CREATE_NO_WINDOW: u32 = 0x0800_0000;

#[cfg(windows)]
fn tool_name(base: &str) -> String {
    if base.ends_with(".exe") {
        base.to_string()
    } else {
        format!("{base}.exe")
    }
}

#[cfg(not(windows))]
fn tool_name(base: &str) -> String {
    base.to_string()
}

pub fn wireguard_file_name() -> String {
    tool_name("wireguard")
}

/// Command configured to never allocate a console window (CLI helpers, sc.exe).
pub fn hidden_command(program: &Path) -> Command {
    let mut cmd = Command::new(program);
    #[cfg(windows)]
    {
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    cmd
}

/// Locate a helper binary: exe dir → exe dir/bin → ancestors' bin → PATH.
pub fn resolve_binary(base_name: &str) -> Result<PathBuf, String> {
    let file_name = tool_name(base_name);
    let mut tried: Vec<String> = Vec::new();

    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let same = dir.join(&file_name);
            if same.is_file() {
                return Ok(same);
            }
            tried.push(same.display().to_string());

            let in_bin = dir.join("bin").join(&file_name);
            if in_bin.is_file() {
                return Ok(in_bin);
            }
            tried.push(in_bin.display().to_string());

            // Walk up the directory tree looking for `<ancestor>/bin/<name>`.
            let mut cur: Option<&Path> = Some(dir);
            for _ in 0..8 {
                let Some(d) = cur else { break };
                let Some(parent) = d.parent() else { break };
                let cand = parent.join("bin").join(&file_name);
                if cand.is_file() {
                    return Ok(cand);
                }
                tried.push(cand.display().to_string());
                cur = Some(parent);
            }
        }
    }

    if let Some(paths) = std::env::var_os("PATH") {
        for dir in std::env::split_paths(&paths) {
            let cand = dir.join(&file_name);
            if cand.is_file() {
                return Ok(cand);
            }
        }
    }

    let shown = tried.iter().take(5).cloned().collect::<Vec<_>>().join("、");
    Err(format!(
        "找不到 {file_name}。已查找：客户端同目录、客户端目录下的 bin/、上级各目录的 bin/、系统 PATH（{shown}）。请把它放到客户端 exe 同目录，或在仓库根执行 go build -o bin\\{file_name} ./cmd/…。"
    ))
}

pub fn resolve_crewpack() -> Result<PathBuf, String> {
    resolve_binary("crewpack")
}

pub fn resolve_crew_compat() -> Result<PathBuf, String> {
    resolve_binary("crew-compat")
}

#[derive(Debug, Clone)]
pub struct CliOutput {
    pub success: bool,
    pub code: Option<i32>,
    pub stdout: String,
    pub stderr: String,
}

/// Run a helper CLI to completion and capture stdout/stderr as UTF-8 (lossy).
pub fn run_cli(program: &Path, args: &[String]) -> Result<CliOutput, String> {
    let output = hidden_command(program)
        .args(args)
        .stdin(Stdio::null())
        .output()
        .map_err(|e| format!("无法启动 {}：{e}", program.display()))?;
    Ok(CliOutput {
        success: output.status.success(),
        code: output.status.code(),
        stdout: String::from_utf8_lossy(&output.stdout).trim().to_string(),
        stderr: String::from_utf8_lossy(&output.stderr).trim().to_string(),
    })
}

fn limit_text(s: &str, max_chars: usize) -> String {
    let trimmed = s.trim();
    if trimmed.chars().count() <= max_chars {
        trimmed.to_string()
    } else {
        let mut out: String = trimmed.chars().take(max_chars).collect();
        out.push('…');
        out
    }
}

/// Parse a JSON document from CLI stdout. Tolerates pretty-printed output and
/// log lines before/after the JSON object.
pub fn parse_json_output(text: &str) -> Option<Value> {
    let t = text.trim();
    if t.is_empty() {
        return None;
    }
    if let Ok(v) = serde_json::from_str::<Value>(t) {
        return Some(v);
    }
    for line in t.lines().rev() {
        let line = line.trim();
        if line.starts_with('{') && line.ends_with('}') {
            if let Ok(v) = serde_json::from_str::<Value>(line) {
                return Some(v);
            }
        }
    }
    if let (Some(start), Some(end)) = (t.find('{'), t.rfind('}')) {
        if start < end {
            if let Ok(v) = serde_json::from_str::<Value>(&t[start..=end]) {
                return Some(v);
            }
        }
    }
    None
}

/// Extract a human-readable error from a CLI failure. Both crewpack and
/// crew-compat print `{"ok":false,"error":"code","message":"..."}` on failure.
pub fn cli_error_text(tool: &str, out: &CliOutput) -> String {
    for text in [&out.stderr, &out.stdout] {
        if let Some(v) = parse_json_output(text) {
            let err = v.get("error").and_then(|x| x.as_str()).unwrap_or("").trim();
            let msg = v.get("message").and_then(|x| x.as_str()).unwrap_or("").trim();
            if !err.is_empty() || !msg.is_empty() {
                return match (err.is_empty(), msg.is_empty()) {
                    (false, false) => format!("{msg}（{err}）"),
                    (true, false) => msg.to_string(),
                    (false, true) => err.to_string(),
                    (true, true) => String::new(),
                };
            }
        }
    }
    let raw = if !out.stderr.is_empty() {
        &out.stderr
    } else {
        &out.stdout
    };
    let code = out
        .code
        .map(|c| c.to_string())
        .unwrap_or_else(|| "未知".to_string());
    if raw.is_empty() {
        format!("{tool} 执行失败（退出码 {code}）")
    } else {
        format!("{}（{tool} 退出码 {code}）", limit_text(raw, 500))
    }
}

/// Extract `{"error":"code","message":"..."}` from a CLI failure (empty strings when absent).
pub fn cli_error_code(out: &CliOutput) -> String {
    for text in [&out.stderr, &out.stdout] {
        if let Some(v) = parse_json_output(text) {
            let err = v.get("error").and_then(|x| x.as_str()).unwrap_or("").trim();
            if !err.is_empty() {
                return err.to_string();
            }
        }
    }
    String::new()
}

pub fn clip(s: &str, max_chars: usize) -> String {
    limit_text(s, max_chars)
}
