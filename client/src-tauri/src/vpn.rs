// VPN helpers: WireGuard key generation (x25519-dalek), local config writing and
// status/connect/disconnect through the bundled official WireGuard for Windows CLI.
// On a clean Windows the `WireGuardManager` service (installed by `/installmanagerservice`)
// is required before `/installtunnelservice` works — `connect` ensures it exists and is
// RUNNING, installing it through a single UAC prompt when the client is not elevated (v3.1).
// The server only ever receives the public key (contract §2.3 / §5.1).
use crate::binaries;
use crate::settings;
use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD};
use base64::Engine as _;
use rand::rngs::OsRng;
use rand::RngCore;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::{Duration, Instant};
use x25519_dalek::{PublicKey, StaticSecret};

pub const PRIVATE_KEY_PLACEHOLDER: &str = "REPLACE_WITH_CLIENT_PRIVATE_KEY";
pub const SERVER_KEY_PLACEHOLDER: &str = "REPLACE_WITH_SERVER_PUBLIC_KEY";

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct KeyPair {
    pub private_key: String,
    pub public_key: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WriteConfigResult {
    /// `<library>/vpn/<peerId>.conf`
    pub library_path: String,
    /// `<vpn_export_dir or Documents/CrewPlatform/vpn>/<peerId>.conf` when exported
    pub export_path: Option<String>,
    pub warnings: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WireguardStatus {
    pub installed: bool,
    pub exe_path: Option<String>,
    /// Where the WireGuard executable came from: "bundled" (shipped with the client),
    /// "programfiles" (system install) or "path" (found on PATH); null when missing.
    pub source: Option<String>,
    /// Is the `WireGuardManager` service currently RUNNING? (v3.1) The manager is installed
    /// automatically on the first connect (`/installmanagerservice`); `/installtunnelservice`
    /// cannot work on a clean Windows without it.
    pub manager_active: bool,
    pub tunnel_name: Option<String>,
    pub tunnel_active: bool,
    pub service_exists: bool,
    pub message: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WireguardActionResult {
    pub message: String,
    pub raw: String,
    pub tunnel_active: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
struct KeyStore {
    version: u32,
    keys: BTreeMap<String, StoredKey>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
struct StoredKey {
    public_key: String,
    private_key: String,
    created_at_ms: u64,
}

// -------------------------------------------------------------------- paths --

fn vpn_dir() -> PathBuf {
    settings::vpn_dir()
}

fn legacy_vpn_dir() -> PathBuf {
    // v1 stored keys/configs under <library>/vpn; still read for a seamless upgrade.
    settings::library_dir().join("vpn")
}

fn keys_path() -> PathBuf {
    vpn_dir().join("keys.json")
}

/// WireGuard tunnel/config name derived from a peer id (v3.2).
///
/// `wireguard-windows` validates the tunnel name (the conf file stem) with
/// `^[a-zA-Z0-9_=+.-]{1,32}$` and rejects Windows reserved device names; using the raw peer id
/// (a 36-char UUID) made `wireguard.exe /installtunnelservice` pop "Tunnel name is not valid".
/// Rules: a peer id that already is a valid tunnel name is kept as-is; otherwise hyphens are
/// dropped (a UUID becomes its 32 hex digits), and if still too long the first 32 allowed
/// characters are kept. Reserved names get a `wg-` prefix.
fn wg_tunnel_name(peer_id: &str) -> String {
    const RESERVED: [&str; 22] = [
        "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7",
        "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
    ];
    fn allowed(c: char) -> bool {
        c.is_ascii_alphanumeric() || matches!(c, '_' | '=' | '+' | '.' | '-')
    }
    fn valid_name(s: &str) -> bool {
        !s.is_empty()
            && s.len() <= 32
            && s.chars().all(allowed)
            && !s.starts_with('.')
            && !s.ends_with('.')
    }
    let p = peer_id.trim();
    let mut name = if valid_name(p) {
        p.to_string()
    } else {
        let stripped: String = p.chars().filter(|c| *c != '-').collect();
        if valid_name(&stripped) {
            stripped
        } else {
            let cleaned: String = p.chars().filter(|c| allowed(*c)).collect();
            let mut s: String = cleaned.chars().take(32).collect();
            while s.ends_with('.') {
                s.pop();
            }
            s
        }
    };
    if name.is_empty() {
        name = "crew".to_string();
    }
    let stem = name
        .split('.')
        .next()
        .unwrap_or("")
        .to_ascii_uppercase();
    if RESERVED.contains(&stem.as_str()) {
        name = format!("wg-{name}");
        if name.len() > 32 {
            name.truncate(32);
        }
        while name.ends_with('.') {
            name.pop();
        }
    }
    name
}

fn conf_path(peer_id: &str) -> PathBuf {
    vpn_dir().join(format!("{}.conf", wg_tunnel_name(peer_id)))
}

pub fn validate_peer_id(peer_id: &str) -> Result<(), String> {
    let p = peer_id.trim();
    let ok = !p.is_empty()
        && p.len() <= 64
        && p.bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-');
    if ok {
        Ok(())
    } else {
        Err(format!(
            "peerId 不合法：{peer_id}（只允许字母、数字、下划线与连字符，最多 64 个字符）"
        ))
    }
}

#[cfg(unix)]
fn restrict_permissions(path: &Path) {
    use std::os::unix::fs::PermissionsExt;
    let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
}

#[cfg(not(unix))]
fn restrict_permissions(_path: &Path) {}

fn write_private_file(path: &Path, bytes: &[u8]) -> Result<(), String> {
    fs::write(path, bytes).map_err(|e| format!("写入文件失败 {}：{e}", path.display()))?;
    restrict_permissions(path);
    Ok(())
}

// --------------------------------------------------------------- key store --

fn load_keys() -> KeyStore {
    for path in [keys_path(), legacy_vpn_dir().join("keys.json")] {
        if let Ok(text) = fs::read_to_string(&path) {
            if let Ok(store) = serde_json::from_str::<KeyStore>(&text) {
                return store;
            }
        }
    }
    KeyStore::default()
}

fn save_keys(store: &KeyStore) -> Result<(), String> {
    let dir = vpn_dir();
    fs::create_dir_all(&dir).map_err(|e| format!("无法创建 VPN 目录 {}：{e}", dir.display()))?;
    let text = serde_json::to_string_pretty(store).map_err(|e| format!("序列化密钥存储失败：{e}"))?;
    let path = keys_path();
    let tmp = path.with_extension("json.tmp");
    write_private_file(&tmp, text.as_bytes())?;
    if fs::rename(&tmp, &path).is_err() {
        write_private_file(&path, text.as_bytes())?;
        let _ = fs::remove_file(&tmp);
    }
    restrict_permissions(&path);
    Ok(())
}

fn normalize_b64_key(key: &str) -> String {
    key.trim().trim_end_matches('=').to_string()
}

/// Generate a WireGuard key pair: 32 random bytes as the X25519 secret, standard
/// padded Base64 (44 chars) for both keys. The private key is stored locally in
/// `<library>/vpn/keys.json` keyed by the public key so configs can be rebuilt later.
pub fn generate_keypair() -> Result<KeyPair, String> {
    let mut secret_bytes = [0u8; 32];
    OsRng.fill_bytes(&mut secret_bytes);
    let secret = StaticSecret::from(secret_bytes);
    let public = PublicKey::from(&secret);
    let private_key = STANDARD.encode(secret.to_bytes());
    let public_key = STANDARD.encode(public.as_bytes());

    let mut store = load_keys();
    store.version = 1;
    store.keys.insert(
        public_key.clone(),
        StoredKey {
            public_key: public_key.clone(),
            private_key: private_key.clone(),
            created_at_ms: settings::now_ms(),
        },
    );
    save_keys(&store)?;
    Ok(KeyPair {
        private_key,
        public_key,
    })
}

/// Look up the locally stored private key for a peer's public key (padding-insensitive).
pub fn get_private_key(public_key: &str) -> Result<Option<String>, String> {
    let target = normalize_b64_key(public_key);
    if target.is_empty() {
        return Ok(None);
    }
    let store = load_keys();
    for (k, v) in store.keys.iter() {
        if normalize_b64_key(k) == target || normalize_b64_key(&v.public_key) == target {
            return Ok(Some(v.private_key.clone()));
        }
    }
    Ok(None)
}

// -------------------------------------------------------------- config file --

/// Replace `REPLACE_WITH_CLIENT_PRIVATE_KEY` with the local private key and write
/// `<library>/vpn/<peerId>.conf` (plus an export copy when requested).
pub fn write_config(
    peer_id: &str,
    private_key: &str,
    config_text: &str,
    export_to_documents: bool,
) -> Result<WriteConfigResult, String> {
    let peer_id = peer_id.trim();
    validate_peer_id(peer_id)?;

    let private_key = private_key.trim();
    let decoded = STANDARD
        .decode(private_key)
        .or_else(|_| STANDARD_NO_PAD.decode(private_key))
        .map_err(|_| "私钥格式不正确：需要 32 字节密钥的标准 Base64 文本（44 字符）".to_string())?;
    if decoded.len() != 32 {
        return Err(format!(
            "私钥格式不正确：Base64 解码后为 {} 字节，应为 32 字节",
            decoded.len()
        ));
    }

    let text = config_text.replace("\r\n", "\n");
    if text.trim().is_empty() {
        return Err("服务器返回的 WireGuard 配置为空，无法写入".to_string());
    }
    if !text.contains("[Interface]") {
        return Err("服务器返回的 WireGuard 配置无效：缺少 [Interface] 段".to_string());
    }

    let mut warnings: Vec<String> = Vec::new();
    let rendered = if text.contains(PRIVATE_KEY_PLACEHOLDER) {
        text.replace(PRIVATE_KEY_PLACEHOLDER, private_key)
    } else {
        warnings.push(
            "服务器配置中未找到占位符 REPLACE_WITH_CLIENT_PRIVATE_KEY，已按原样写入（未替换私钥）。"
                .to_string(),
        );
        text.clone()
    };
    if rendered.contains(SERVER_KEY_PLACEHOLDER) {
        warnings.push(
            "配置中仍包含 REPLACE_WITH_SERVER_PUBLIC_KEY：服务端尚未配置 WireGuard 公钥（CREW_VPN_SERVER_PUBLIC_KEY），连接可能无法成功，请联系管理员。"
                .to_string(),
        );
    }

    let dir = vpn_dir();
    fs::create_dir_all(&dir).map_err(|e| format!("无法创建 VPN 配置目录 {}：{e}", dir.display()))?;
    let path = conf_path(peer_id);
    write_private_file(&path, rendered.as_bytes())?;
    let library_path = path.to_string_lossy().into_owned();

    let mut export_path = None;
    if export_to_documents {
        // Fixed export location (no setting any more): Documents/CrewPlatform/vpn/<peerId>.conf
        let export_dir = settings::vpn_export_dir();
        fs::create_dir_all(&export_dir)
            .map_err(|e| format!("无法创建导出目录 {}：{e}", export_dir.display()))?;
        let export = export_dir.join(format!("{}.conf", wg_tunnel_name(peer_id)));
        write_private_file(&export, rendered.as_bytes())?;
        export_path = Some(export.to_string_lossy().into_owned());
    }

    Ok(WriteConfigResult {
        library_path,
        export_path,
        warnings,
    })
}

// -------------------------------------------------------------- wireguard --

/// Shown only when neither the bundled component nor a system WireGuard install exists.
const WG_MISSING_MSG: &str = "内置 WireGuard 组件缺失（客户端包不完整）";
const WG_MISSING_HINT: &str = "未找到 <安装目录>\\wireguard\\wireguard.exe。请重新下载并解压完整的 Crew Platform 客户端包。";

/// Wait budget for the direct (non-elevated) attempt; when WireGuard is not elevated its GUI
/// shows its own error box and stays open — we stop it and retry once through UAC instead.
const DIRECT_WAIT_MS: u64 = 3000;
/// How long a single UAC prompt may stay open before we give up waiting.
const ELEVATE_WAIT_MS: u64 = 120_000;

/// Windows service created by `wireguard.exe /installmanagerservice`. On a clean Windows
/// `/installtunnelservice` fails with "The specified service does not exist as an installed
/// service." until this manager exists and is RUNNING (v3.1).
const MANAGER_SERVICE: &str = "WireGuardManager";
/// How long to wait for `WireGuardManager` to reach RUNNING after a direct install attempt.
const MANAGER_DIRECT_WAIT_MS: u64 = 15_000;
/// How long the elevated script waits for the manager before continuing to the tunnel step.
const MANAGER_SCRIPT_WAIT_SECS: u64 = 30;
/// How long to wait for the manager after a direct `sc start`/install without exit code 0.
const MANAGER_SHORT_WAIT_MS: u64 = 1500;

enum WgLookup {
    Found { path: PathBuf, source: &'static str },
    NotFound,
}

/// Resolution order (contract §8.6): bundled `<installDir>\wireguard\wireguard.exe`
/// → `C:\Program Files\WireGuard\wireguard.exe` → PATH.
fn lookup_wireguard() -> WgLookup {
    let bundled = settings::bundled_wireguard_exe();
    if bundled.is_file() {
        return WgLookup::Found {
            path: bundled,
            source: "bundled",
        };
    }
    let system = settings::default_wireguard_exe();
    if system.is_file() {
        return WgLookup::Found {
            path: system,
            source: "programfiles",
        };
    }
    if let Some(paths) = std::env::var_os("PATH") {
        let name = binaries::wireguard_file_name();
        for dir in std::env::split_paths(&paths) {
            let cand = dir.join(&name);
            if cand.is_file() {
                return WgLookup::Found {
                    path: cand,
                    source: "path",
                };
            }
        }
    }
    WgLookup::NotFound
}

fn tunnel_service_name(peer_id: &str) -> String {
    format!("WireGuardTunnel${}", wg_tunnel_name(peer_id))
}

/// `%SystemRoot%\System32\sc.exe` (fallback: PATH).
fn sc_exe() -> PathBuf {
    std::env::var_os("SystemRoot")
        .map(|r| PathBuf::from(r).join("System32").join("sc.exe"))
        .filter(|p| p.is_file())
        .unwrap_or_else(|| PathBuf::from("sc.exe"))
}

/// Query the Windows service manager for `service_name` (tunnel or `WireGuardManager`).
/// Returns (service_exists, running).
fn sc_query(service_name: &str) -> (bool, bool) {
    #[cfg(windows)]
    {
        match binaries::hidden_command(&sc_exe())
            .args(["query", service_name])
            .stdin(Stdio::null())
            .output()
        {
            Ok(out) => {
                let text = format!(
                    "{}\n{}",
                    String::from_utf8_lossy(&out.stdout),
                    String::from_utf8_lossy(&out.stderr)
                );
                // `sc query <missing>` exits with 1060; an existing service (even stopped) exits 0.
                let exists = out.status.success();
                let active = exists && (text.contains("RUNNING") || text.contains("正在运行"));
                (exists, active)
            }
            Err(_) => (false, false),
        }
    }
    #[cfg(not(windows))]
    {
        let _ = service_name;
        (false, false)
    }
}

struct SpawnOutcome {
    exited: bool,
    code: Option<i32>,
    raw: String,
}

/// Run wireguard.exe without blocking forever (it is a GUI binary that may show a
/// message box when not elevated). Pipes are drained only after the process exits.
fn run_wireguard(exe: &Path, args: &[String], wait_ms: u64) -> Result<SpawnOutcome, String> {
    let mut child = binaries::hidden_command(exe)
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| format!("无法启动 WireGuard（{}）：{e}", exe.display()))?;
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) => {
                if start.elapsed() >= Duration::from_millis(wait_ms) {
                    // Without elevation WireGuard keeps its own error box open; stop our own
                    // helper (it cannot have changed the service without admin rights) and
                    // report "not exited" so the caller can retry through UAC.
                    let _ = child.kill();
                    let _ = child.wait();
                    return Ok(SpawnOutcome {
                        exited: false,
                        code: None,
                        raw: String::new(),
                    });
                }
                std::thread::sleep(Duration::from_millis(120));
            }
            Err(e) => return Err(format!("等待 WireGuard 进程失败：{e}")),
        }
    }
    let output = child
        .wait_with_output()
        .map_err(|e| format!("读取 WireGuard 输出失败：{e}"))?;
    let out = String::from_utf8_lossy(&output.stdout).trim().to_string();
    let err = String::from_utf8_lossy(&output.stderr).trim().to_string();
    let raw = [out, err]
        .into_iter()
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>()
        .join(" ");
    Ok(SpawnOutcome {
        exited: true,
        code: output.status.code(),
        raw: binaries::clip(&raw, 1000),
    })
}

fn wait_for_service_timeout(service_name: &str, want_running: bool, timeout_ms: u64) -> (bool, bool) {
    let deadline = Instant::now() + Duration::from_millis(timeout_ms);
    loop {
        let (exists, active) = sc_query(service_name);
        if (want_running && active) || (!want_running && !exists) {
            return (exists, active);
        }
        if Instant::now() >= deadline {
            return (exists, active);
        }
        std::thread::sleep(Duration::from_millis(250));
    }
}

fn join_notes(notes: &[String]) -> String {
    notes
        .iter()
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>()
        .join(" | ")
}

fn notes_suffix(notes: &[String]) -> String {
    let joined = join_notes(notes);
    if joined.is_empty() {
        String::new()
    } else {
        format!(" WireGuard 输出：{joined}")
    }
}

/// Single-quote a value for a PowerShell literal (`'` is escaped by doubling).
fn ps_quote(value: &str) -> String {
    format!("'{}'", value.replace('\'', "''"))
}

/// One token of `Start-Process -ArgumentList`. Start-Process joins the array with spaces and
/// does not quote elements itself, so tokens containing whitespace are wrapped in `"..."`.
#[cfg(windows)]
fn ps_arg_token(arg: &str) -> Result<String, String> {
    if arg.contains('"') || arg.chars().any(|c| c.is_control()) {
        return Err("参数包含不安全字符，已拒绝提权执行".to_string());
    }
    if arg.is_empty() {
        Ok("\"\"".to_string())
    } else if arg.chars().any(char::is_whitespace) {
        Ok(format!("\"{arg}\""))
    } else {
        Ok(arg.to_string())
    }
}

/// Path to Windows PowerShell (fallback: PATH).
#[cfg(windows)]
fn powershell_exe() -> PathBuf {
    std::env::var_os("SystemRoot")
        .map(|r| {
            PathBuf::from(r)
                .join("System32")
                .join("WindowsPowerShell")
                .join("v1.0")
                .join("powershell.exe")
        })
        .filter(|p| p.is_file())
        .unwrap_or_else(|| PathBuf::from("powershell.exe"))
}

/// `wireguard.exe` arguments that install/repair the `WireGuardManager` service.
fn manager_install_args() -> Vec<String> {
    vec!["/installmanagerservice".to_string()]
}

/// Build the outer PowerShell command that launches `file` with `tokens` elevated through a
/// single UAC prompt (`Start-Process -Verb RunAs -PassThru -Wait`) and exits with the child's
/// exit code. Each raw token goes through `ps_arg_token` (quotes whitespace) and `ps_quote`
/// (PowerShell literal), so paths with spaces / apostrophes are safe; tokens containing `"`
/// or control characters are rejected.
#[cfg(windows)]
fn build_elevated_start_script(file: &Path, tokens: &[String]) -> Result<String, String> {
    let mut quoted = Vec::with_capacity(tokens.len());
    for t in tokens {
        let token = ps_arg_token(t).map_err(|e| format!("vpn_elevation_failed: {e}"))?;
        quoted.push(ps_quote(&token));
    }
    Ok(format!(
        "$ErrorActionPreference='Stop'; $p = Start-Process -FilePath {} -ArgumentList {} -Verb RunAs -PassThru -Wait; exit $p.ExitCode",
        ps_quote(&file.to_string_lossy()),
        quoted.join(",")
    ))
}

/// Inner PowerShell script for the **first non-elevated connect on a clean machine** (run as
/// administrator through one UAC prompt):
///   1. `wireguard.exe /installmanagerservice` (registers `WireGuardManager`, auto-start);
///   2. wait up to `MANAGER_SCRIPT_WAIT_SECS` for `WireGuardManager` to be Running;
///   3. remove a stale tunnel service only if it exists (`/uninstalltunnelservice`), never
///      blindly — WireGuard would pop its own error box for a missing tunnel;
///   4. `/installtunnelservice <conf>` and exit with its exit code.
/// Paths are embedded as PowerShell single-quoted literals (`ps_quote`).
fn build_manager_tunnel_script(exe: &Path, peer_id: &str, conf: &Path) -> String {
    let tunnel_svc = tunnel_service_name(peer_id);
    format!(
        "$ErrorActionPreference = 'Continue'\r\n\
$wg = {wg}\r\n\
& $wg '/installmanagerservice' | Out-Null\r\n\
$deadline = (Get-Date).AddSeconds({wait})\r\n\
while ($true) {{\r\n\
  $svc = Get-Service -Name {mgr} -ErrorAction SilentlyContinue\r\n\
  if ($svc -and $svc.Status -eq 'Running') {{ break }}\r\n\
  if ((Get-Date) -gt $deadline) {{ break }}\r\n\
  Start-Sleep -Milliseconds 300\r\n\
}}\r\n\
Start-Sleep -Milliseconds 500\r\n\
if (Get-Service -Name {tunnel} -ErrorAction SilentlyContinue) {{ & $wg '/uninstalltunnelservice' {peer} | Out-Null; Start-Sleep -Milliseconds 300 }}\r\n\
& $wg '/installtunnelservice' {conf}\r\n\
exit $LASTEXITCODE\r\n",
        wg = ps_quote(&exe.to_string_lossy()),
        wait = MANAGER_SCRIPT_WAIT_SECS,
        mgr = ps_quote(MANAGER_SERVICE),
        tunnel = ps_quote(&tunnel_svc),
        peer = ps_quote(&tunnel_svc.trim_start_matches("WireGuardTunnel$")),
        conf = ps_quote(&conf.to_string_lossy()),
    )
}

/// Run a PowerShell command (the outer elevation wrapper) hidden and wait for it; classify
/// its exit code: 0 → `Ok(exited)`, cancelled UAC → `vpn_elevation_cancelled: ...`,
/// anything else → `vpn_elevation_failed: ...`; `wait_ms` timeout → `Ok { exited:false }`.
#[cfg(windows)]
fn run_powershell_outer(outer_script: &str, wait_ms: u64) -> Result<SpawnOutcome, String> {
    let ps = powershell_exe();
    let mut child = binaries::hidden_command(&ps)
        .args(["-NoProfile", "-NonInteractive", "-Command", outer_script])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| format!("vpn_elevation_failed: 无法启动 PowerShell 进行 UAC 提权：{e}"))?;
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) => {
                if start.elapsed() >= Duration::from_millis(wait_ms) {
                    // The UAC prompt may still be on screen; leave PowerShell alone and let
                    // the caller poll the service (it may still come up).
                    return Ok(SpawnOutcome {
                        exited: false,
                        code: None,
                        raw: String::new(),
                    });
                }
                std::thread::sleep(Duration::from_millis(150));
            }
            Err(e) => return Err(format!("vpn_elevation_failed: 等待提权进程失败：{e}")),
        }
    }
    let output = child
        .wait_with_output()
        .map_err(|e| format!("vpn_elevation_failed: 读取提权进程输出失败：{e}"))?;
    let out = String::from_utf8_lossy(&output.stdout).trim().to_string();
    let err = String::from_utf8_lossy(&output.stderr).trim().to_string();
    let raw = [out, err]
        .into_iter()
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>()
        .join(" ");
    let raw = binaries::clip(&raw, 1000);
    let code = output.status.code();
    if code == Some(0) {
        return Ok(SpawnOutcome {
            exited: true,
            code,
            raw,
        });
    }
    let lower = raw.to_lowercase();
    let cancelled = lower.contains("canceled")
        || lower.contains("cancelled")
        || raw.contains("取消")
        || raw.contains("已取消");
    if cancelled {
        return Err("vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。".to_string());
    }
    Err(format!(
        "vpn_elevation_failed: 管理员授权执行 WireGuard 失败（退出码 {}）：{}",
        code.map(|c| c.to_string()).unwrap_or_else(|| "未知".to_string()),
        if raw.is_empty() { "无输出".to_string() } else { raw }
    ))
}

/// Run wireguard.exe elevated through exactly one UAC prompt (manager already installed).
/// - user cancels the UAC prompt → `Err("vpn_elevation_cancelled: ...")`
/// - PowerShell/Start-Process fails → `Err("vpn_elevation_failed: ...")`
/// - still waiting for the user when `wait_ms` elapses → `Ok(SpawnOutcome { exited: false, .. })`
fn run_wireguard_elevated(exe: &Path, args: &[String], wait_ms: u64) -> Result<SpawnOutcome, String> {
    #[cfg(not(windows))]
    {
        let _ = (exe, args, wait_ms);
        Err("vpn_elevation_failed: 当前系统不支持通过 UAC 提权运行 WireGuard。".to_string())
    }
    #[cfg(windows)]
    {
        let outer = build_elevated_start_script(exe, args)?;
        run_powershell_outer(&outer, wait_ms)
    }
}

/// Run a PowerShell script body elevated through one UAC prompt. The body is written to a
/// UTF-8 (BOM) temp `.ps1` and started with `powershell -ExecutionPolicy Bypass -File <tmp>`
/// (`Start-Process -Verb RunAs -PassThru -Wait`); the temp file is always removed afterwards.
fn run_script_elevated(script_body: &str, wait_ms: u64) -> Result<SpawnOutcome, String> {
    #[cfg(not(windows))]
    {
        let _ = (script_body, wait_ms);
        Err("vpn_elevation_failed: 当前系统不支持通过 UAC 提权运行 WireGuard。".to_string())
    }
    #[cfg(windows)]
    {
        let tmp = std::env::temp_dir().join(format!(
            "crew-wg-elevated-{}-{}.ps1",
            std::process::id(),
            settings::now_ms()
        ));
        let mut bytes = Vec::with_capacity(script_body.len() + 3);
        bytes.extend_from_slice(&[0xEF, 0xBB, 0xBF]); // BOM: Windows PowerShell 5.1 reads UTF-8 only with it
        bytes.extend_from_slice(script_body.as_bytes());
        fs::write(&tmp, &bytes).map_err(|e| {
            format!(
                "vpn_elevation_failed: 无法写入临时提权脚本 {}：{e}",
                tmp.display()
            )
        })?;
        let ps = powershell_exe();
        let tokens = vec![
            "-NoProfile".to_string(),
            "-NonInteractive".to_string(),
            "-ExecutionPolicy".to_string(),
            "Bypass".to_string(),
            "-File".to_string(),
            tmp.to_string_lossy().into_owned(),
        ];
        let outer = match build_elevated_start_script(&ps, &tokens) {
            Ok(o) => o,
            Err(e) => {
                let _ = fs::remove_file(&tmp);
                return Err(e);
            }
        };
        let result = run_powershell_outer(&outer, wait_ms);
        let _ = fs::remove_file(&tmp);
        result
    }
}

/// Is `WireGuardManager` RUNNING?
fn manager_running() -> bool {
    let (exists, active) = sc_query(MANAGER_SERVICE);
    exists && active
}

/// Try to get `WireGuardManager` RUNNING **without** elevation (works when the client runs
/// as administrator, or when the manager is already there). Returns true when it is running
/// afterwards. A non-elevated failure is silent (notes only) — the caller then elevates once.
fn ensure_manager_direct(exe: &Path, notes: &mut Vec<String>) -> bool {
    if manager_running() {
        return true;
    }
    let (exists, _) = sc_query(MANAGER_SERVICE);
    if exists {
        // Installed but stopped: try `sc start WireGuardManager` first (elevated session).
        match binaries::hidden_command(&sc_exe())
            .args(["start", MANAGER_SERVICE])
            .stdin(Stdio::null())
            .output()
        {
            Ok(o) => {
                let text = [
                    String::from_utf8_lossy(&o.stdout).trim().to_string(),
                    String::from_utf8_lossy(&o.stderr).trim().to_string(),
                ]
                .into_iter()
                .filter(|s| !s.is_empty())
                .collect::<Vec<_>>()
                .join(" ");
                if !text.is_empty() && !o.status.success() {
                    notes.push(binaries::clip(&text, 400));
                }
            }
            Err(e) => notes.push(format!("sc start 失败：{e}")),
        }
        if wait_for_service_timeout(MANAGER_SERVICE, true, 3000).1 {
            return true;
        }
    }
    // `/installmanagerservice` registers the service (auto-start) and starts it; on a stopped
    // service it repairs/starts it. Direct attempt: succeeds in an elevated session; otherwise
    // WireGuard shows its own error box (stopped by run_wireguard) and we return false.
    let outcome = match run_wireguard(exe, &manager_install_args(), DIRECT_WAIT_MS) {
        Ok(o) => o,
        Err(e) => {
            notes.push(e);
            return manager_running();
        }
    };
    if !outcome.raw.is_empty() {
        notes.push(outcome.raw);
    }
    if outcome.exited && outcome.code == Some(0) {
        return wait_for_service_timeout(MANAGER_SERVICE, true, MANAGER_DIRECT_WAIT_MS).1;
    }
    // Killed at the timeout / non-zero: give the service a short moment anyway.
    wait_for_service_timeout(MANAGER_SERVICE, true, MANAGER_SHORT_WAIT_MS).1
}

#[cfg(all(test, windows))]
mod elevation_script_tests {
    use std::path::Path;

    #[test]
    fn quotes_plain_and_escaped_values() {
        assert_eq!(
            super::ps_quote("C:\\Program Files\\WireGuard\\wireguard.exe"),
            "'C:\\Program Files\\WireGuard\\wireguard.exe'"
        );
        assert_eq!(super::ps_quote("it's"), "'it''s'");
    }

    #[test]
    fn manager_command_arguments() {
        assert_eq!(super::manager_install_args(), vec!["/installmanagerservice".to_string()]);
        assert_eq!(super::MANAGER_SERVICE, "WireGuardManager");
        assert_eq!(super::tunnel_service_name("peer-1"), "WireGuardTunnel$peer-1");
    }

    /// v3.2: the server peer id is a 36-char UUID; wireguard-windows rejects tunnel names longer
    /// than 32 chars with "Tunnel name is not valid", so the UUID must be compressed to 32 hex
    /// chars before the config file / service name is derived.
    #[test]
    fn tunnel_name_sanitizes_peer_ids_for_wireguard() {
        let uuid = "550e8400-e29b-41d4-a716-446655440000";
        assert_eq!(super::wg_tunnel_name(uuid), "550e8400e29b41d4a716446655440000");
        assert_eq!(super::wg_tunnel_name(uuid).len(), 32);
        assert_eq!(
            super::tunnel_service_name(uuid),
            "WireGuardTunnel$550e8400e29b41d4a716446655440000"
        );
        // short valid ids stay unchanged (selftest-peer / peer-1 / existing tests rely on this)
        assert_eq!(super::wg_tunnel_name("selftest-peer"), "selftest-peer");
        assert_eq!(super::wg_tunnel_name("peer-1"), "peer-1");
        // Windows reserved device names get a prefix
        assert_eq!(super::wg_tunnel_name("CON"), "wg-CON");
        assert_eq!(super::wg_tunnel_name("com1"), "wg-com1");
        // 33..64 char ids are truncated to 32 valid chars
        let long = "a".repeat(40);
        assert_eq!(super::wg_tunnel_name(&long), "a".repeat(32));
        assert_eq!(super::wg_tunnel_name("x.dot"), "x.dot");
    }

    #[test]
    fn manager_tunnel_script_uses_tunnel_name_for_uuid_peer() {
        let uuid = "550e8400-e29b-41d4-a716-446655440000";
        let conf = Path::new("C:\\Crew\\vpn\\550e8400e29b41d4a716446655440000.conf");
        let script = super::build_manager_tunnel_script(Path::new("C:\\wg\\wireguard.exe"), uuid, conf);
        assert!(
            script.contains("Get-Service -Name 'WireGuardTunnel$550e8400e29b41d4a716446655440000'"),
            "{script}"
        );
        assert!(
            script.contains("& $wg '/uninstalltunnelservice' '550e8400e29b41d4a716446655440000'"),
            "{script}"
        );
        assert!(
            script.contains("& $wg '/installtunnelservice' 'C:\\Crew\\vpn\\550e8400e29b41d4a716446655440000.conf'"),
            "{script}"
        );
    }

    #[test]
    fn elevated_start_script_quotes_file_and_tokens() {
        let s = super::build_elevated_start_script(
            Path::new("C:\\Program Files\\My'App\\wireguard\\wireguard.exe"),
            &[
                "/installtunnelservice".to_string(),
                "C:\\my vpn\\peer's.conf".to_string(),
            ],
        )
        .unwrap();
        assert!(
            s.contains("-FilePath 'C:\\Program Files\\My''App\\wireguard\\wireguard.exe'"),
            "{s}"
        );
        // A token with whitespace is wrapped in double quotes (Start-Process joins with spaces)
        // and embedded in a single-quoted PowerShell literal.
        assert!(s.contains("'\"C:\\my vpn\\peer''s.conf\"'"), "{s}");
        assert!(s.contains("'/installtunnelservice'"), "{s}");
        assert!(s.contains("-Verb RunAs -PassThru -Wait"), "{s}");
        assert!(s.contains("exit $p.ExitCode"), "{s}");
    }

    #[test]
    fn elevated_start_script_rejects_double_quotes() {
        let err = super::build_elevated_start_script(Path::new("wg.exe"), &["bad\"arg".to_string()]).unwrap_err();
        assert!(err.starts_with("vpn_elevation_failed:"), "{err}");
        assert!(err.contains("不安全字符"), "{err}");
    }

    #[test]
    fn manager_tunnel_script_installs_manager_then_tunnel_in_order() {
        let script = super::build_manager_tunnel_script(
            Path::new("C:\\app\\wireguard\\wireguard.exe"),
            "peer-1",
            Path::new("D:\\my games\\vpn\\peer-1.conf"),
        );
        let order: Vec<usize> = [
            "& $wg '/installmanagerservice'",
            "Get-Service -Name 'WireGuardManager'",
            "$svc.Status -eq 'Running'",
            "if (Get-Service -Name 'WireGuardTunnel$peer-1' -ErrorAction SilentlyContinue) { & $wg '/uninstalltunnelservice' 'peer-1' | Out-Null",
            "& $wg '/installtunnelservice' 'D:\\my games\\vpn\\peer-1.conf'",
            "exit $LASTEXITCODE",
        ]
        .iter()
        .map(|needle| script.find(needle).unwrap_or_else(|| panic!("missing {needle} in:\n{script}")))
        .collect();
        let mut sorted = order.clone();
        sorted.sort_unstable();
        assert_eq!(order, sorted, "steps must be in order:\n{script}");
        assert!(script.contains("AddSeconds(30)"), "{script}");
        assert!(script.contains("$wg = 'C:\\app\\wireguard\\wireguard.exe'"), "{script}");
    }

    #[test]
    fn manager_tunnel_script_escapes_apostrophes_in_paths() {
        let script = super::build_manager_tunnel_script(
            Path::new("C:\\Program Files\\Bob's App\\wireguard.exe"),
            "peer-2",
            Path::new("C:\\Users\\Bob's\\vpn\\peer-2.conf"),
        );
        assert!(script.contains("$wg = 'C:\\Program Files\\Bob''s App\\wireguard.exe'"), "{script}");
        assert!(
            script.contains("& $wg '/installtunnelservice' 'C:\\Users\\Bob''s\\vpn\\peer-2.conf'"),
            "{script}"
        );
        assert!(
            script.contains("Get-Service -Name 'WireGuardTunnel$peer-2'"),
            "{script}"
        );
    }
}

pub fn wireguard_status(peer_id: Option<&str>) -> Result<WireguardStatus, String> {
    let pid = match peer_id.map(str::trim).filter(|s| !s.is_empty()) {
        Some(p) => {
            validate_peer_id(p)?;
            Some(p.to_string())
        }
        None => None,
    };

    let (installed, exe_path, source, missing_message) = match lookup_wireguard() {
        WgLookup::Found { path, source } => (
            true,
            Some(path.to_string_lossy().into_owned()),
            Some(source.to_string()),
            None,
        ),
        WgLookup::NotFound => (
            false,
            None,
            None,
            Some(format!("{WG_MISSING_MSG}。{WG_MISSING_HINT}")),
        ),
    };

    let mut tunnel_name: Option<String> = None;
    let mut tunnel_active = false;
    let mut service_exists = false;
    let mut manager_active = false;
    let message = if !installed {
        missing_message.unwrap_or_default()
    } else {
        let exe = exe_path.clone().unwrap_or_default();
        {
            let (m_exists, m_active) = sc_query(MANAGER_SERVICE);
            manager_active = m_exists && m_active;
        }
        match &pid {
            None => {
                if source.as_deref() == Some("bundled") {
                    format!("内置 WireGuard 组件就绪（{exe}）。")
                } else {
                    format!("已检测到系统 WireGuard（{exe}）；内置组件缺失时会使用它。")
                }
            }
            Some(p) => {
                let tn = wg_tunnel_name(p);
                let svc = tunnel_service_name(p);
                let (exists, active) = sc_query(&svc);
                service_exists = exists;
                tunnel_active = active;
                tunnel_name = Some(tn.clone());
                if exists && active {
                    format!("VPN 隧道 {tn} 正在运行。")
                } else if exists {
                    format!("VPN 隧道服务 {svc} 已存在但未运行；可尝试「断开」后重新「连接」。")
                } else if !manager_active {
                    format!(
                        "VPN 未连接（首次连接会自动安装 WireGuard 管理器服务，并在需要时请求管理员授权（UAC））。"
                    )
                } else {
                    format!("VPN 未连接（隧道 {tn} 已就绪）。")
                }
            }
        }
    };

    Ok(WireguardStatus {
        installed,
        exe_path,
        source,
        manager_active,
        tunnel_name,
        tunnel_active,
        service_exists,
        message,
    })
}

/// `/installtunnelservice <installDir>/vpn/<peerId>.conf`; the tunnel name equals the
/// conf file stem, i.e. the peerId (contract §8.6 / v3.1).
///
/// Steps:
///   0. Make sure the `WireGuardManager` service is installed and RUNNING (a clean Windows has
///      no WireGuard: `/installtunnelservice` fails with "The specified service does not exist
///      as an installed service." until `/installmanagerservice` ran).
///      - already running → continue with no extra UAC;
///      - otherwise try directly (`sc start` if present, then `/installmanagerservice`), which
///        succeeds when the client runs as administrator;
///      - if that did not get it running, ONE UAC prompt runs a script that installs/starts the
///        manager, waits for it, removes a stale tunnel service (only if present) and installs
///        the tunnel — so the first connect on a clean non-admin machine costs one UAC.
///   1. Manager RUNNING: best-effort stale tunnel cleanup, direct `/installtunnelservice`, and
///      if that did not come up one UAC-elevated `/installtunnelservice` retry.
/// Errors: `vpn_manager_install_failed:` (manager never reached RUNNING after elevation),
/// `vpn_elevation_cancelled:` / `vpn_elevation_failed:` (UAC), `vpn_connect_failed:` (tunnel).
pub fn connect(peer_id: &str) -> Result<WireguardActionResult, String> {
    let p = peer_id.trim();
    validate_peer_id(p)?;
    let exe = match lookup_wireguard() {
        WgLookup::Found { path, .. } => path,
        WgLookup::NotFound => return Err(format!("无法连接：{WG_MISSING_MSG}。{WG_MISSING_HINT}")),
    };
    let conf = conf_path(p);
    if !conf.is_file() {
        return Err(format!(
            "无法连接：未找到配置文件 {}。请先在 VPN 页面完成自动准备（写入配置）后再连接。",
            conf.display()
        ));
    }

    let svc = tunnel_service_name(p);
    let (exists, active) = sc_query(&svc);
    if active {
        return Ok(WireguardActionResult {
            message: format!("VPN 已连接（隧道 {p}）。"),
            raw: String::new(),
            tunnel_active: true,
        });
    }
    let mut notes: Vec<String> = Vec::new();

    // ---- 0) WireGuardManager must exist and be RUNNING before /installtunnelservice ----
    if !ensure_manager_direct(&exe, &mut notes) {
        let script = build_manager_tunnel_script(&exe, p, &conf);
        let elevated = match run_script_elevated(&script, ELEVATE_WAIT_MS) {
            Ok(o) => o,
            Err(e) => {
                let (_, a) = wait_for_service_timeout(&svc, true, 1500);
                if a {
                    return Ok(WireguardActionResult {
                        message: format!("VPN 已连接（隧道 {p}）。"),
                        raw: join_notes(&notes),
                        tunnel_active: true,
                    });
                }
                return Err(e);
            }
        };
        if !elevated.raw.is_empty() {
            notes.push(elevated.raw);
        }
        let manager_wait = if elevated.exited { 6000 } else { 3000 };
        let (_, manager_now) = wait_for_service_timeout(MANAGER_SERVICE, true, manager_wait);
        let tunnel_wait = if elevated.exited { 10_000 } else { 6000 };
        let (exists_now, active_now) = wait_for_service_timeout(&svc, true, tunnel_wait);
        if active_now {
            return Ok(WireguardActionResult {
                message: format!("VPN 已连接（隧道 {p}）。"),
                raw: join_notes(&notes),
                tunnel_active: true,
            });
        }
        let suffix = notes_suffix(&notes);
        let code_text = elevated
            .code
            .map(|c| c.to_string())
            .unwrap_or_else(|| "未知".to_string());
        if !elevated.exited {
            return Err(format!(
                "vpn_connect_failed: 等待管理员授权（UAC）超时，VPN 未连接。请重新点击「连接」，并在系统提示时选择「是」。{suffix}"
            ));
        }
        if !manager_now {
            return Err(format!(
                "vpn_manager_install_failed: 未能启动 WireGuard 管理器服务（WireGuardManager，退出码 {code_text}）。VPN 未连接。若系统弹出 WireGuard 提示请先关闭，再以管理员身份运行客户端后重试。{suffix}"
            ));
        }
        if exists_now {
            return Err(format!(
                "vpn_connect_failed: 隧道服务 {svc} 已安装但未进入运行状态（WireGuard 退出码 {code_text}）。{suffix}"
            ));
        }
        return Err(format!(
            "vpn_connect_failed: 未能启动 VPN 隧道 {p}（WireGuard 退出码 {code_text}）。{suffix}"
        ));
    }
    // The manager may still be opening its IPC endpoint right after reaching RUNNING.
    std::thread::sleep(Duration::from_millis(300));

    // ---- 1) Manager is RUNNING: install the tunnel (direct, then one UAC retry) ----
    // A stale service from an earlier session blocks /installtunnelservice: best-effort remove it.
    if exists {
        let rm = vec![
            "/uninstalltunnelservice".to_string(),
            wg_tunnel_name(p),
        ];
        if let Ok(o) = run_wireguard(&exe, &rm, DIRECT_WAIT_MS) {
            if !o.raw.is_empty() {
                notes.push(o.raw);
            }
        }
        let (_e2, a2) = wait_for_service_timeout(&svc, false, 1500);
        if a2 {
            return Ok(WireguardActionResult {
                message: format!("VPN 已连接（隧道 {p}）。"),
                raw: join_notes(&notes),
                tunnel_active: true,
            });
        }
    }

    let args = vec![
        "/installtunnelservice".to_string(),
        conf.to_string_lossy().into_owned(),
    ];
    match run_wireguard(&exe, &args, DIRECT_WAIT_MS) {
        Ok(o) => {
            if !o.raw.is_empty() {
                notes.push(o.raw);
            }
        }
        Err(e) => notes.push(e),
    }
    let (_, active_now) = wait_for_service_timeout(&svc, true, 1500);
    if active_now {
        return Ok(WireguardActionResult {
            message: format!("VPN 已连接（隧道 {p}）。"),
            raw: join_notes(&notes),
            tunnel_active: true,
        });
    }

    // Direct attempt did not bring the tunnel up (typically missing admin rights): retry once
    // through a single UAC prompt. If the manager disappeared meanwhile, reinstall it in the
    // same elevated script instead of a bare tunnel install.
    let elevated = if manager_running() {
        match run_wireguard_elevated(&exe, &args, ELEVATE_WAIT_MS) {
            Ok(o) => o,
            Err(e) => {
                let (_, a) = wait_for_service_timeout(&svc, true, 1500);
                if a {
                    return Ok(WireguardActionResult {
                        message: format!("VPN 已连接（隧道 {p}）。"),
                        raw: join_notes(&notes),
                        tunnel_active: true,
                    });
                }
                return Err(e);
            }
        }
    } else {
        let script = build_manager_tunnel_script(&exe, p, &conf);
        match run_script_elevated(&script, ELEVATE_WAIT_MS) {
            Ok(o) => o,
            Err(e) => {
                let (_, a) = wait_for_service_timeout(&svc, true, 1500);
                if a {
                    return Ok(WireguardActionResult {
                        message: format!("VPN 已连接（隧道 {p}）。"),
                        raw: join_notes(&notes),
                        tunnel_active: true,
                    });
                }
                return Err(e);
            }
        }
    };
    if !elevated.raw.is_empty() {
        notes.push(elevated.raw);
    }
    let poll_ms = if elevated.exited { 10_000 } else { 6_000 };
    let (exists_now, active_now2) = wait_for_service_timeout(&svc, true, poll_ms);
    if active_now2 {
        return Ok(WireguardActionResult {
            message: format!("VPN 已连接（隧道 {p}）。"),
            raw: join_notes(&notes),
            tunnel_active: true,
        });
    }
    let suffix = notes_suffix(&notes);
    let code_text = elevated
        .code
        .map(|c| c.to_string())
        .unwrap_or_else(|| "未知".to_string());
    if !elevated.exited {
        return Err(format!(
            "vpn_connect_failed: 等待管理员授权（UAC）超时，VPN 未连接。请重新点击「连接」，并在系统提示时选择「是」。{suffix}"
        ));
    }
    if !manager_running() {
        return Err(format!(
            "vpn_manager_install_failed: WireGuard 管理器服务（WireGuardManager）未在运行（退出码 {code_text}）。VPN 未连接。{suffix}"
        ));
    }
    if exists_now {
        return Err(format!(
            "vpn_connect_failed: 隧道服务 {svc} 已安装但未进入运行状态（WireGuard 退出码 {code_text}）。{suffix}"
        ));
    }
    Err(format!(
        "vpn_connect_failed: 未能启动 VPN 隧道 {p}（WireGuard 退出码 {code_text}）。{suffix}"
    ))
}

/// `/uninstalltunnelservice <peerId>` — the tunnel name is the conf file stem. Needs the
/// `WireGuardManager` service to be RUNNING (it removes the tunnel service); without it we
/// return a readable `vpn_manager_missing:` error instead of installing the manager here.
/// Direct call first, then one UAC-elevated retry; polls until the service is gone.
pub fn disconnect(peer_id: &str) -> Result<WireguardActionResult, String> {
    let p = peer_id.trim();
    validate_peer_id(p)?;
    let exe = match lookup_wireguard() {
        WgLookup::Found { path, .. } => path,
        WgLookup::NotFound => return Err(format!("无法断开：{WG_MISSING_MSG}。{WG_MISSING_HINT}")),
    };
    let svc = tunnel_service_name(p);
    let (exists, _active) = sc_query(&svc);
    if !exists {
        return Ok(WireguardActionResult {
            message: format!("VPN 未连接（隧道 {p} 未在运行）。"),
            raw: String::new(),
            tunnel_active: false,
        });
    }
    let (manager_exists, manager_active) = sc_query(MANAGER_SERVICE);
    if !(manager_exists && manager_active) {
        return Err(format!(
            "vpn_manager_missing: 未找到正在运行的 WireGuard 管理器服务（WireGuardManager），无法断开隧道 {p}。{}",
            if manager_exists {
                "服务存在但未运行：请以管理员身份运行客户端后重试。"
            } else {
                "请以管理员身份运行客户端后重试，或重新点击「连接」自动安装管理器服务。"
            }
        ));
    }

    let args = vec![
        "/uninstalltunnelservice".to_string(),
        wg_tunnel_name(p),
    ];
    let mut notes: Vec<String> = Vec::new();
    match run_wireguard(&exe, &args, DIRECT_WAIT_MS) {
        Ok(o) => {
            if !o.raw.is_empty() {
                notes.push(o.raw);
            }
        }
        Err(e) => notes.push(e),
    }
    let (still_exists, _still_active) = wait_for_service_timeout(&svc, false, 1500);
    if !still_exists {
        return Ok(WireguardActionResult {
            message: format!("VPN 隧道 {p} 已断开。"),
            raw: join_notes(&notes),
            tunnel_active: false,
        });
    }

    let elevated = match run_wireguard_elevated(&exe, &args, ELEVATE_WAIT_MS) {
        Ok(o) => o,
        Err(e) => {
            let (e2, _) = wait_for_service_timeout(&svc, false, 1500);
            if !e2 {
                return Ok(WireguardActionResult {
                    message: format!("VPN 隧道 {p} 已断开。"),
                    raw: join_notes(&notes),
                    tunnel_active: false,
                });
            }
            return Err(e);
        }
    };
    if !elevated.raw.is_empty() {
        notes.push(elevated.raw);
    }
    let poll_ms = if elevated.exited { 10_000 } else { 6_000 };
    let (after_exists, after_active) = wait_for_service_timeout(&svc, false, poll_ms);
    if !after_exists {
        return Ok(WireguardActionResult {
            message: format!("VPN 隧道 {p} 已断开。"),
            raw: join_notes(&notes),
            tunnel_active: false,
        });
    }
    let suffix = notes_suffix(&notes);
    if !elevated.exited {
        return Err(format!(
            "vpn_disconnect_failed: 等待管理员授权（UAC）超时，VPN 隧道 {p} 仍未断开。请重新点击「断开」，并在系统提示时选择「是」。{suffix}"
        ));
    }
    Err(format!(
        "vpn_disconnect_failed: 未能移除 VPN 隧道服务 {svc}（服务仍{}，WireGuard 退出码 {}）。{suffix}",
        if after_active { "运行" } else { "存在" },
        elevated
            .code
            .map(|c| c.to_string())
            .unwrap_or_else(|| "未知".to_string())
    ))
}

/// Read back the rendered config (`<installDir>/vpn/<peerId>.conf`, private key included).
pub fn read_conf(peer_id: &str) -> Result<Option<String>, String> {
    let p = peer_id.trim();
    validate_peer_id(p)?;
    let path = conf_path(p);
    if !path.is_file() {
        return Ok(None);
    }
    fs::read_to_string(&path)
        .map(Some)
        .map_err(|e| format!("读取配置文件失败 {}：{e}", path.display()))
}

/// Delete the local WireGuard config of a peer (`<installDir>/vpn/<peerId>.conf`).
/// Used by the "撤销重置" action after the peer has been revoked on the server.
pub fn remove_conf(peer_id: &str) -> Result<bool, String> {
    let p = peer_id.trim();
    validate_peer_id(p)?;
    let path = conf_path(p);
    if !path.is_file() {
        return Ok(false);
    }
    fs::remove_file(&path).map_err(|e| format!("删除配置文件失败 {}：{e}", path.display()))?;
    Ok(true)
}
