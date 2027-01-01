// Portable client paths + persistent settings (docs/CONTRACT.md §8.3).
//
// Layout (all relative to the directory containing the executable):
//   <installDir>/Games        local game library          (library_dir)
//   <installDir>/data         settings.json, auth-key.json (data_dir; falls back to %APPDATA%)
//   <installDir>/vpn          keys.json, <peerId>.conf    (vpn_dir)
//   <installDir>/dist         distributable CrewPack zips (dist_dir)
//   <installDir>/gbe/<release> GBE payload (fallback %LOCALAPPDATA%/CrewPlatform/gbe/<release>)
//
// `CREW_INSTALL_DIR` overrides install_dir for the headless selftest only.
// `CREW_SERVER_URL` overrides the built-in server URL for local development (get_runtime_config).
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

pub const DEFAULT_GBE_RELEASE: &str = "2026_09_27";

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase", default)]
pub struct Settings {
    pub language: String,
    pub overlay: bool,
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            language: "schinese".to_string(),
            overlay: true,
        }
    }
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RuntimeConfig {
    /// Normalized `CREW_SERVER_URL` (None = use the built-in default in the UI).
    pub server_url: Option<String>,
}

pub fn env_nonempty(key: &str) -> Option<String> {
    std::env::var(key)
        .ok()
        .map(|v| v.trim().to_string())
        .filter(|v| !v.is_empty())
}

fn env_dir(key: &str) -> Option<PathBuf> {
    env_nonempty(key).map(PathBuf::from)
}

fn now_millis() -> u128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0)
}

pub fn now_ms() -> u64 {
    now_millis() as u64
}

/// Directory that holds the executable itself.
pub fn exe_dir() -> PathBuf {
    std::env::current_exe()
        .ok()
        .and_then(|p| p.parent().map(|d| d.to_path_buf()))
        .unwrap_or_else(|| PathBuf::from("."))
}

/// Portable install directory = executable directory (with a dev/test override).
pub fn install_dir() -> PathBuf {
    if let Some(d) = env_nonempty("CREW_INSTALL_DIR") {
        return PathBuf::from(d);
    }
    exe_dir()
}

pub fn library_dir() -> PathBuf {
    install_dir().join("Games")
}

pub fn vpn_dir() -> PathBuf {
    install_dir().join("vpn")
}

pub fn dist_dir() -> PathBuf {
    install_dir().join("dist")
}

pub fn gbe_root() -> PathBuf {
    install_dir().join("gbe")
}

/// WireGuard config export directory (`Documents/CrewPlatform/vpn`), no setting any more.
pub fn vpn_export_dir() -> PathBuf {
    if cfg!(windows) {
        if let Some(p) = env_dir("USERPROFILE") {
            return p.join("Documents").join("CrewPlatform").join("vpn");
        }
    }
    if let Some(h) = env_dir("HOME") {
        return h.join("Documents").join("CrewPlatform").join("vpn");
    }
    install_dir().join("vpn-export")
}

/// Bundled WireGuard for Windows component shipped with the client (`<installDir>/wireguard/wireguard.exe`).
/// Users never need to install WireGuard themselves (contract §8.6).
pub fn bundled_wireguard_exe() -> PathBuf {
    let name = if cfg!(windows) { "wireguard.exe" } else { "wg" };
    install_dir().join("wireguard").join(name)
}

/// System WireGuard for Windows CLI location (second choice after the bundled component).
pub fn default_wireguard_exe() -> PathBuf {
    if cfg!(windows) {
        if let Some(pf) = env_dir("ProgramFiles") {
            return pf.join("WireGuard").join("wireguard.exe");
        }
        return PathBuf::from(r"C:\Program Files\WireGuard\wireguard.exe");
    }
    PathBuf::from("/usr/bin/wg")
}

/// Fallback data directory when `<installDir>/data` is not writable.
pub fn fallback_data_dir() -> PathBuf {
    if cfg!(windows) {
        if let Some(d) = env_dir("APPDATA") {
            return d.join("CrewPlatform").join("client");
        }
        if let Some(d) = env_dir("LOCALAPPDATA") {
            return d.join("CrewPlatform").join("client");
        }
    } else {
        if let Some(d) = env_dir("XDG_CONFIG_HOME") {
            return d.join("crewplatform-client");
        }
        if let Some(h) = env_dir("HOME") {
            return h.join(".config").join("crewplatform-client");
        }
    }
    install_dir().join("data")
}

fn dir_writable(dir: &Path) -> bool {
    if fs::create_dir_all(dir).is_err() {
        return false;
    }
    let probe = dir.join(format!(".probe-{}", now_millis()));
    match fs::write(&probe, b"ok") {
        Ok(_) => {
            let _ = fs::remove_file(&probe);
            true
        }
        Err(_) => false,
    }
}

/// `<installDir>/data`; falls back to `%APPDATA%/CrewPlatform/client` if not writable.
pub fn data_dir() -> PathBuf {
    let portable = install_dir().join("data");
    if dir_writable(&portable) {
        return portable;
    }
    let fallback = fallback_data_dir();
    let _ = fs::create_dir_all(&fallback);
    fallback
}

pub fn settings_path() -> PathBuf {
    data_dir().join("settings.json")
}

pub fn auth_key_path() -> PathBuf {
    data_dir().join("auth-key.json")
}

fn is_payload_dir(dir: &Path) -> bool {
    dir.is_dir()
        && (dir.join("gbe.json").is_file()
            || dir.join("release").is_dir()
            || dir.join("regular").is_dir()
            || dir.join("steamclient_experimental").is_dir()
            || dir.join("steam_api64.dll").is_file())
}

fn newest_subdir(root: &Path) -> Option<(String, PathBuf)> {
    let rd = fs::read_dir(root).ok()?;
    let mut dirs: Vec<(String, PathBuf)> = rd
        .flatten()
        .filter(|e| e.path().is_dir() && !e.file_name().to_string_lossy().starts_with('.'))
        .map(|e| (e.file_name().to_string_lossy().into_owned(), e.path()))
        .collect();
    // Release directories are named by date (2026_09_27), so name order == chronological order.
    dirs.sort_by(|a, b| a.0.cmp(&b.0));
    dirs.pop()
}

/// Resolve the GBE payload directory and its release name.
/// Order: `<installDir>/gbe/<release>` → newest subdirectory of `<installDir>/gbe`
///        → `%LOCALAPPDATA%/CrewPlatform/gbe/<release>` → newest subdirectory thereof.
pub fn resolve_gbe_payload() -> Option<(PathBuf, String)> {
    // Dev/test override (same variable name crew-compat uses): an explicit payload dir.
    if let Some(explicit) = env_nonempty("CREW_GBE_DIR") {
        let dir = PathBuf::from(&explicit);
        if dir.is_dir() {
            let name = dir
                .file_name()
                .map(|s| s.to_string_lossy().into_owned())
                .filter(|s| !s.is_empty())
                .unwrap_or_else(|| DEFAULT_GBE_RELEASE.to_string());
            return Some((dir, name));
        }
    }
    let release = DEFAULT_GBE_RELEASE.to_string();
    let root = gbe_root();
    let direct = root.join(&release);
    if is_payload_dir(&direct) {
        return Some((direct, release));
    }
    if let Some((name, path)) = newest_subdir(&root) {
        if is_payload_dir(&path) || name == release {
            return Some((path, name));
        }
        // Even a directory that does not look like a payload is handed to crew-compat,
        // which produces the precise `gbe_payload_invalid` error.
        return Some((path, name));
    }

    let mut legacy_roots: Vec<PathBuf> = Vec::new();
    if let Some(d) = env_dir("LOCALAPPDATA") {
        legacy_roots.push(d.join("CrewPlatform").join("gbe"));
    }
    legacy_roots.push(exe_dir().join("gbe"));
    for legacy in legacy_roots {
        let direct = legacy.join(&release);
        if is_payload_dir(&direct) {
            return Some((direct, release));
        }
        if let Some((name, path)) = newest_subdir(&legacy) {
            if is_payload_dir(&path) || name == release {
                return Some((path, name));
            }
        }
    }
    None
}

fn trim_or(value: &str, fallback: &str) -> String {
    let v = value.trim();
    if v.is_empty() {
        fallback.to_string()
    } else {
        v.to_string()
    }
}

pub fn normalize(mut s: Settings) -> Settings {
    s.language = trim_or(&s.language, "schinese");
    if s.language.chars().count() > 32 {
        s.language = "schinese".to_string();
    }
    s
}

pub fn load_settings() -> Settings {
    let path = settings_path();
    match fs::read_to_string(&path) {
        Ok(text) => match serde_json::from_str::<Settings>(&text) {
            Ok(parsed) => normalize(parsed),
            Err(_) => {
                let backup = path.with_extension(format!("json.corrupt-{}", now_millis()));
                let _ = fs::copy(&path, &backup);
                Settings::default()
            }
        },
        Err(_) => Settings::default(),
    }
}

pub fn save_settings(mut s: Settings) -> Result<Settings, String> {
    s = normalize(s);
    let dir = data_dir();
    fs::create_dir_all(&dir).map_err(|e| format!("无法创建设置目录 {}：{e}", dir.display()))?;
    let text = serde_json::to_string_pretty(&s).map_err(|e| format!("序列化设置失败：{e}"))?;
    let path = settings_path();
    let tmp = path.with_extension(format!("json.tmp-{}", now_millis()));
    fs::write(&tmp, text.as_bytes())
        .map_err(|e| format!("写入设置临时文件失败 {}：{e}", tmp.display()))?;
    if fs::rename(&tmp, &path).is_err() {
        fs::write(&path, text.as_bytes())
            .map_err(|e| format!("写入设置文件失败 {}：{e}", path.display()))?;
        let _ = fs::remove_file(&tmp);
    }
    Ok(s)
}

fn normalize_server(value: &str) -> String {
    let mut s = value.trim().to_string();
    if !s.contains("://") {
        s = format!("http://{s}");
    }
    while s.ends_with('/') {
        s.pop();
    }
    s
}

/// Runtime overrides for local development / tests (`CREW_SERVER_URL`).
pub fn runtime_config() -> RuntimeConfig {
    RuntimeConfig {
        server_url: env_nonempty("CREW_SERVER_URL").map(|v| normalize_server(&v)),
    }
}
