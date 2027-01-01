// Local game library (v2, docs/CONTRACT.md §8.3).
//
// Portable layout: <installDir>/Games/<gameId>/{crewpack.json, game/}
// Distributable packs (admin): <installDir>/dist/<gameId>-<version>.crewpack.zip
// CrewPack validation / extraction / building is delegated to `crewpack.exe` (§3).
use crate::binaries::{self, cli_error_text, parse_json_output, run_cli};
use crate::compat::{self, CompatOptions, CompatStatus};
use crate::settings;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs;
use std::path::{Path, PathBuf};

pub const GAME_ID_RULE: &str = "2-64 位小写字母/数字/./_/-，且以字母或数字开头";
pub const VERSION_RULE: &str = "1-64 位字母/数字/./_/+/-，且以字母或数字开头";

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ManifestLaunch {
    pub executable: String,
    pub working_dir: String,
    pub args: Vec<String>,
}

impl Default for ManifestLaunch {
    fn default() -> Self {
        Self {
            executable: String::new(),
            working_dir: ".".to_string(),
            args: Vec::new(),
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ManifestCompatibility {
    pub gbe_release: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ManifestFile {
    pub path: String,
    pub size: u64,
    pub sha256: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CrewPackManifest {
    pub format_version: u32,
    pub game_id: String,
    pub title: String,
    pub version: String,
    pub mode: String,
    pub platform: String,
    pub steam_app_id: u32,
    pub launch: ManifestLaunch,
    pub compatibility: ManifestCompatibility,
    pub files: Vec<ManifestFile>,
    pub notes: String,
    pub created_at: String,
    pub generator: String,
}

impl Default for CrewPackManifest {
    fn default() -> Self {
        Self {
            format_version: 1,
            game_id: String::new(),
            title: String::new(),
            version: String::new(),
            mode: String::new(),
            platform: "win64".to_string(),
            steam_app_id: 0,
            launch: ManifestLaunch::default(),
            compatibility: ManifestCompatibility::default(),
            files: Vec::new(),
            notes: String::new(),
            created_at: String::new(),
            generator: String::new(),
        }
    }
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct LibraryGame {
    pub game_id: String,
    pub title: String,
    pub version: String,
    pub mode: String,
    pub platform: String,
    pub steam_app_id: u32,
    pub executable: String,
    pub working_dir: String,
    pub args: Vec<String>,
    pub notes: String,
    /// `<installDir>/Games/<gameId>`
    pub root_dir: String,
    /// `<installDir>/Games/<gameId>/game`
    pub game_dir: String,
    /// `<installDir>/dist/<gameId>-<version>.crewpack.zip` when that file exists.
    pub dist_zip_path: Option<String>,
    pub manifest_ok: bool,
    pub compat: CompatStatus,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ImportOutcome {
    pub game: LibraryGame,
    pub messages: Vec<String>,
    pub warning: Option<String>,
}

#[derive(Debug, Clone, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
pub struct SourceImportRequest {
    pub source_dir: String,
    pub title: String,
    pub game_id: String,
    pub version: String,
    pub exe: String,
    pub app_id: u32,
    pub working_dir: Option<String>,
    pub args: Option<Vec<String>>,
    pub notes: Option<String>,
    pub account_name: Option<String>,
}

#[derive(Debug, Clone, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
pub struct AdminAddGameRequest {
    pub source_dir: String,
    pub title: String,
    pub game_id: String,
    pub version: String,
    pub exe: String,
    pub app_id: u32,
    pub working_dir: Option<String>,
    pub args: Option<Vec<String>>,
    pub notes: Option<String>,
    pub account_name: Option<String>,
}

/// Everything the server catalog needs about a distributable pack.
#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct PublishInfo {
    pub game_id: String,
    pub zip_path: String,
    pub archive_sha256: String,
    pub manifest_json: String,
    pub title: String,
    pub version: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AdminAddGameResult {
    pub game_id: String,
    pub zip_path: String,
    pub archive_sha256: String,
    pub manifest_json: String,
    pub title: String,
    pub version: String,
    pub game: LibraryGame,
    pub messages: Vec<String>,
    pub warning: Option<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SourceScan {
    pub suggested_exe: String,
    pub exe_candidates: Vec<String>,
    pub title: String,
    pub game_id: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DropTarget {
    /// "zip" | "dir" | "other"
    pub kind: String,
    pub path: String,
}

// ---------------------------------------------------------------- validation --

pub fn validate_game_id(id: &str) -> Result<(), String> {
    let bytes = id.as_bytes();
    let ok = (2..=64).contains(&bytes.len())
        && (bytes[0].is_ascii_lowercase() || bytes[0].is_ascii_digit())
        && bytes[1..]
            .iter()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || matches!(b, b'.' | b'_' | b'-'));
    if ok {
        Ok(())
    } else {
        Err(format!("gameId 不合法：{id}（需为 {GAME_ID_RULE}）"))
    }
}

/// Catalog slug rule (contract §2.3): `[a-z0-9][a-z0-9-]{1,47}`. Admin-added games use their
/// gameId as the catalog slug, so `admin_add_game` requires this stricter form.
pub fn validate_slug(id: &str) -> Result<(), String> {
    let bytes = id.as_bytes();
    let ok = (2..=48).contains(&bytes.len())
        && (bytes[0].is_ascii_lowercase() || bytes[0].is_ascii_digit())
        && bytes[1..].iter().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || *b == b'-');
    if ok {
        Ok(())
    } else {
        Err(format!(
            "gameId 不合法：{id}（发布到平台要求作为 slug：2-48 位小写字母/数字/连字符，且以字母或数字开头）"
        ))
    }
}

pub fn validate_version(version: &str) -> Result<(), String> {
    let bytes = version.as_bytes();
    let ok = (1..=64).contains(&bytes.len())
        && bytes[0].is_ascii_alphanumeric()
        && bytes[1..]
            .iter()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'+' | b'-'));
    if ok {
        Ok(())
    } else {
        Err(format!("version 不合法：{version}（需为 {VERSION_RULE}）"))
    }
}

/// Relative path under game/ using '/' separators; no absolute paths, drive letters or "..".
pub fn validate_relative_path(path: &str, what: &str) -> Result<(), String> {
    let p = path.trim();
    if p.is_empty() {
        return Err(format!("{what} 不能为空"));
    }
    if p.len() > 240 {
        return Err(format!("{what} 过长（最多 240 个字符）"));
    }
    if p.starts_with('/') || p.contains('\\') || p.contains(':') || p.contains('\0') {
        return Err(format!("{what} 必须使用 / 分隔的相对路径，不允许盘符、反斜杠或冒号：{p}"));
    }
    for seg in p.split('/') {
        if seg.is_empty() || seg == "." || seg == ".." {
            return Err(format!("{what} 不允许包含空段、. 或 ..：{p}"));
        }
    }
    Ok(())
}

fn validate_working_dir(dir: &str) -> Result<(), String> {
    let d = dir.trim();
    if d.is_empty() || d == "." {
        return Ok(());
    }
    if d.starts_with('/') || d.contains('\\') || d.contains(':') || d.contains('\0') {
        return Err(format!("workingDir 必须为相对 game/ 的路径（用 / 分隔，不允许盘符/反斜杠/冒号）：{d}"));
    }
    for seg in d.split('/') {
        if seg.is_empty() || seg == ".." {
            return Err(format!("workingDir 不允许包含空段或 ..：{d}"));
        }
    }
    Ok(())
}

fn validate_manifest(m: &CrewPackManifest) -> Result<(), String> {
    validate_game_id(&m.game_id)?;
    if m.title.trim().is_empty() || m.title.chars().count() > 120 {
        return Err("crewpack.json 的 title 需为 1..120 个字符".to_string());
    }
    validate_version(&m.version)?;
    if m.platform != "win64" {
        return Err(format!("crewpack.json 的 platform 必须为 win64（实际：{}）", m.platform));
    }
    if m.mode != "prepared" && m.mode != "source" {
        return Err(format!("crewpack.json 的 mode 必须为 prepared 或 source（实际：{}）", m.mode));
    }
    if m.steam_app_id == 0 {
        return Err("crewpack.json 的 steamAppId 缺失或为 0".to_string());
    }
    validate_relative_path(&m.launch.executable, "launch.executable")?;
    validate_working_dir(&m.launch.working_dir)?;
    Ok(())
}

// ------------------------------------------------------------------- paths --

/// `<installDir>/Games/<gameId>` after validating the id (never escapes the library).
pub fn game_root(game_id: &str) -> Result<PathBuf, String> {
    validate_game_id(game_id)?;
    Ok(settings::library_dir().join(game_id))
}

pub fn dist_zip_path(game_id: &str, version: &str) -> PathBuf {
    settings::dist_dir().join(format!("{game_id}-{version}.crewpack.zip"))
}

pub fn read_manifest_from(root: &Path) -> Result<CrewPackManifest, String> {
    let path = root.join("crewpack.json");
    let text = fs::read_to_string(&path).map_err(|e| format!("无法读取 {}：{e}", path.display()))?;
    let m: CrewPackManifest = serde_json::from_str(&text).map_err(|e| format!("crewpack.json 解析失败：{e}"))?;
    validate_manifest(&m)?;
    Ok(m)
}

pub fn build_library_game(game_id: &str, root: &Path) -> LibraryGame {
    let game_dir = root.join("game");
    let parsed = read_manifest_from(root);
    let manifest_ref = parsed.as_ref().ok();
    let compat = compat::compute_status(game_id, &game_dir, manifest_ref);
    match parsed {
        Ok(m) => {
            let zip = dist_zip_path(game_id, &m.version);
            LibraryGame {
                game_id: game_id.to_string(),
                title: if m.title.trim().is_empty() {
                    game_id.to_string()
                } else {
                    m.title.clone()
                },
                version: m.version.clone(),
                mode: m.mode.clone(),
                platform: m.platform.clone(),
                steam_app_id: m.steam_app_id,
                executable: m.launch.executable.clone(),
                working_dir: if m.launch.working_dir.trim().is_empty() {
                    ".".to_string()
                } else {
                    m.launch.working_dir.clone()
                },
                args: m.launch.args.clone(),
                notes: m.notes.clone(),
                root_dir: root.to_string_lossy().into_owned(),
                game_dir: game_dir.to_string_lossy().into_owned(),
                dist_zip_path: zip
                    .is_file()
                    .then(|| zip.to_string_lossy().into_owned()),
                manifest_ok: true,
                compat,
            }
        }
        Err(_) => LibraryGame {
            game_id: game_id.to_string(),
            title: game_id.to_string(),
            version: String::new(),
            mode: String::new(),
            platform: String::new(),
            steam_app_id: 0,
            executable: String::new(),
            working_dir: ".".to_string(),
            args: Vec::new(),
            notes: String::new(),
            root_dir: root.to_string_lossy().into_owned(),
            game_dir: game_dir.to_string_lossy().into_owned(),
            dist_zip_path: None,
            manifest_ok: false,
            compat,
        },
    }
}

fn sha256_hex(bytes: &[u8]) -> String {
    let mut hasher = Sha256::new();
    hasher.update(bytes);
    hex(&hasher.finalize())
}

fn hex(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut out = String::with_capacity(bytes.len() * 2);
    for b in bytes {
        out.push(HEX[(b >> 4) as usize] as char);
        out.push(HEX[(b & 0x0f) as usize] as char);
    }
    out
}

// ---------------------------------------------------------------- building --

struct BuildSpec<'a> {
    game_id: &'a str,
    title: &'a str,
    version: &'a str,
    exe: &'a str,
    working_dir: &'a str,
    app_id: u32,
    args: &'a [String],
    notes: &'a str,
    gbe_release: &'a str,
}

/// `crewpack build --mode source --installed=false ... --out <out_zip>`.
/// Returns the archive SHA-256 printed by the builder.
fn run_build(source_dir: &Path, spec: &BuildSpec<'_>, out_zip: &Path) -> Result<String, String> {
    let bin = binaries::resolve_crewpack()?;
    if let Some(parent) = out_zip.parent() {
        fs::create_dir_all(parent).map_err(|e| format!("无法创建输出目录 {}：{e}", parent.display()))?;
    }
    let mut args: Vec<String> = vec![
        "build".to_string(),
        "--game-dir".to_string(),
        source_dir.to_string_lossy().into_owned(),
        "--id".to_string(),
        spec.game_id.to_string(),
        "--title".to_string(),
        spec.title.to_string(),
        "--version".to_string(),
        spec.version.to_string(),
        "--mode".to_string(),
        "source".to_string(),
        "--installed=false".to_string(),
        "--gbe-release".to_string(),
        spec.gbe_release.to_string(),
        "--appid".to_string(),
        spec.app_id.to_string(),
        "--exe".to_string(),
        spec.exe.to_string(),
        "--workdir".to_string(),
        spec.working_dir.to_string(),
        "--out".to_string(),
        out_zip.to_string_lossy().into_owned(),
    ];
    if !spec.notes.trim().is_empty() {
        args.push("--notes".to_string());
        args.push(spec.notes.trim().to_string());
    }
    for a in spec.args.iter().map(|s| s.trim()).filter(|s| !s.is_empty()) {
        args.push("--arg".to_string());
        args.push(a.to_string());
    }
    let out = run_cli(&bin, &args)?;
    let parsed = parse_json_output(&out.stdout);
    let failed = !out.success
        || matches!(parsed.as_ref().and_then(|v| v.get("ok").and_then(|x| x.as_bool())), Some(false));
    if failed {
        return Err(format!("构建 CrewPack 失败：{}", cli_error_text("crewpack", &out)));
    }
    let sha = parsed
        .as_ref()
        .and_then(|v| v.get("archiveSha256").and_then(|x| x.as_str()))
        .unwrap_or("")
        .to_string();
    Ok(sha)
}

// ----------------------------------------------------------------- import --

fn clean_account(account_name: Option<&str>) -> Option<String> {
    account_name
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(|s| s.to_string())
}

/// verify → inspect → (sidecar .sha256) → target must not exist → extract → read manifest →
/// prepare GBE (`--overlay=true --mode steamclient --account-name <display name>`; `--force`
/// when the pack already carries `.crewcompat` or `steam_settings`) → verify.
fn import_zip_locked(zip: &Path, account_name: Option<&str>, prepare_gbe: bool) -> Result<ImportOutcome, String> {
    let root = settings::library_dir();
    let bin = binaries::resolve_crewpack()?;
    let zip_s = zip.to_string_lossy().into_owned();

    // NOTE: the CLIs parse options with Go's `flag` package, which stops at the first
    // positional argument — flags must come BEFORE the zip path.
    let vout = run_cli(
        &bin,
        &["verify".to_string(), "--json".to_string(), zip_s.clone()],
    )?;
    let vparsed = parse_json_output(&vout.stdout);
    let v_failed = !vout.success
        || matches!(vparsed.as_ref().and_then(|v| v.get("ok").and_then(|x| x.as_bool())), Some(false));
    if v_failed {
        return Err(format!("CrewPack 校验失败：{}", cli_error_text("crewpack", &vout)));
    }

    let iout = run_cli(
        &bin,
        &["inspect".to_string(), "--json".to_string(), zip_s.clone()],
    )?;
    if !iout.success {
        return Err(format!("CrewPack 解析失败：{}", cli_error_text("crewpack", &iout)));
    }
    let iv = parse_json_output(&iout.stdout)
        .ok_or_else(|| format!("无法解析 crewpack inspect 输出：{}", binaries::clip(&iout.stdout, 200)))?;
    let manifest_val = iv.get("manifest").cloned().unwrap_or_else(|| iv.clone());
    let manifest: CrewPackManifest =
        serde_json::from_value(manifest_val).map_err(|e| format!("crewpack.json 字段不合法：{e}"))?;
    validate_manifest(&manifest)?;
    let game_id = manifest.game_id.clone();

    // Optional sidecar `<zip>.sha256`: "64hex  <filename>" — verify when present.
    let sidecar = PathBuf::from(format!("{}.sha256", zip.display()));
    if sidecar.is_file() {
        let archive_hash = iv
            .get("archiveSha256")
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .to_ascii_lowercase();
        if let Ok(text) = fs::read_to_string(&sidecar) {
            if let Some(first) = text.split_whitespace().next() {
                if first.len() == 64
                    && archive_hash.len() == 64
                    && first.to_ascii_lowercase() != archive_hash
                {
                    return Err(format!(
                        "CrewPack 整包 SHA-256 与同目录 .sha256 文件不一致：期望 {first}，实际 {archive_hash}。文件可能在传输中损坏，请重新获取。"
                    ));
                }
            }
        }
    }

    let target = root.join(&game_id);
    if target.exists() {
        return Err(format!(
            "游戏「{}」（{game_id}）已存在：{}。请先在游戏库中删除旧版本再导入。",
            manifest.title,
            target.display()
        ));
    }
    fs::create_dir_all(&root).map_err(|e| format!("无法创建库目录 {}：{e}", root.display()))?;

    let eout = run_cli(
        &bin,
        &[
            "extract".to_string(),
            "--dest".to_string(),
            target.to_string_lossy().into_owned(),
            "--json".to_string(),
            zip_s,
        ],
    )?;
    if !eout.success {
        let eparsed = parse_json_output(&eout.stdout).or_else(|| parse_json_output(&eout.stderr));
        let failed = !eout.success
            || matches!(eparsed.as_ref().and_then(|v| v.get("ok").and_then(|x| x.as_bool())), Some(false));
        if failed {
            if target.exists() {
                let _ = fs::remove_dir_all(&target);
            }
            return Err(format!("解压 CrewPack 失败：{}", cli_error_text("crewpack", &eout)));
        }
    }

    let installed = match read_manifest_from(&target) {
        Ok(m) => m,
        Err(e) => {
            let _ = fs::remove_dir_all(&target);
            return Err(format!("导入后读取 crewpack.json 失败：{e}"));
        }
    };

    let mut messages = vec![format!("已导入「{}」到 {}", installed.title, target.display())];
    let mut warning: Option<String> = None;

    if prepare_gbe {
        let game_dir = target.join("game");
        // A pack may already ship GBE files (prepared packs / previous install):
        // --force lets crew-compat re-apply everything with the current account name.
        let needs_force = game_dir.join(".crewcompat").exists() || game_dir.join("steam_settings").exists();
        let opts = CompatOptions {
            account_name: clean_account(account_name),
            overlay: Some(true),
            mode: Some("steamclient".to_string()),
            force: Some(needs_force),
            ..Default::default()
        };
        match compat::compat_install(&game_id, Some(opts)) {
            Ok(res) => {
                messages.push(format!("已自动准备 GBE：{}", res.message));
                match compat::compat_verify(&game_id) {
                    Ok(v) if v.ok => messages.push("GBE 校验通过，可以直接启动".to_string()),
                    Ok(v) => {
                        warning = Some(format!(
                            "GBE 已安装但校验未通过（{} 个问题：{}）。可在游戏卡片上点击「修复 GBE」重试。",
                            v.issues.len(),
                            v.issues.iter().take(3).cloned().collect::<Vec<_>>().join("；")
                        ));
                    }
                    Err(e) => {
                        warning = Some(format!(
                            "GBE 已安装但校验失败：{e}。可在游戏卡片上点击「修复 GBE」重试。"
                        ));
                    }
                }
            }
            Err(e) => {
                warning = Some(format!(
                    "导入成功，但自动准备 GBE 失败：{e}。游戏已保留在库中，可在卡片上点击「修复 GBE」重试。"
                ));
            }
        }
    }

    Ok(ImportOutcome {
        game: build_library_game(&game_id, &target),
        messages,
        warning,
    })
}

pub fn import_crewpack(zip_path: &str, account_name: Option<&str>) -> Result<ImportOutcome, String> {
    let raw = zip_path.trim().trim_matches('"');
    if raw.is_empty() {
        return Err("请先选择要导入的 CrewPack 分发包（.zip）".to_string());
    }
    let zip = PathBuf::from(raw);
    if !zip.is_file() {
        return Err(format!("找不到 CrewPack 文件：{}", zip.display()));
    }
    import_zip_locked(&zip, account_name, true)
}

pub fn import_source(req: SourceImportRequest) -> Result<ImportOutcome, String> {
    // Member-side manual "source directory" import: build to a temp zip, import & prepare GBE.
    let root = settings::library_dir();
    let tmp_dir = root.join(".tmp");
    let tmp_zip = tmp_dir.join(format!(
        "{}-{}.crewpack.zip",
        req.game_id.trim(),
        settings::now_ms()
    ));
    let result = (|| -> Result<ImportOutcome, String> {
        let built = build_source_zip(&req, &tmp_zip)?;
        let _ = built;
        let mut outcome = import_zip_locked(&tmp_zip, req.account_name.as_deref(), true)?;
        outcome.messages.insert(
            0,
            format!("已从源目录构建并导入（{}）", tmp_zip.file_name().unwrap_or_default().to_string_lossy()),
        );
        Ok(outcome)
    })();
    let _ = fs::remove_file(&tmp_zip);
    let _ = fs::remove_file(PathBuf::from(format!("{}.sha256", tmp_zip.display())));
    let _ = fs::remove_dir(&tmp_dir);
    result
}

/// Validate a source-directory request and build its CrewPack into `out_zip`.
fn build_source_zip(req: &SourceImportRequest, out_zip: &Path) -> Result<String, String> {
    let source_raw = req.source_dir.trim().trim_matches('"');
    if source_raw.is_empty() {
        return Err("请选择或填写源游戏目录".to_string());
    }
    let source_dir = PathBuf::from(source_raw);
    if !source_dir.is_dir() {
        return Err(format!("源游戏目录不存在或不是目录：{}", source_dir.display()));
    }
    let title = req.title.trim().to_string();
    let game_id = req.game_id.trim().to_string();
    let version = req.version.trim().to_string();
    let exe = req.exe.trim().replace('\\', "/");
    let exe = exe.trim_start_matches("./").to_string();
    let working_dir = req
        .working_dir
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(".")
        .to_string();
    validate_game_id(&game_id)?;
    if title.is_empty() || title.chars().count() > 120 {
        return Err("游戏标题（title）需为 1..120 个字符".to_string());
    }
    validate_version(&version)?;
    validate_relative_path(&exe, "启动程序 exe")?;
    validate_working_dir(&working_dir)?;
    if req.app_id == 0 {
        return Err("AppId 需为 1..4294967295 的正整数".to_string());
    }
    let target = settings::library_dir().join(&game_id);
    if target.exists() {
        return Err(format!(
            "游戏 {game_id} 已存在：{}。请先在游戏库中删除旧版本再导入。",
            target.display()
        ));
    }
    let args = req.args.clone().unwrap_or_default();
    let spec = BuildSpec {
        game_id: &game_id,
        title: &title,
        version: &version,
        exe: &exe,
        working_dir: &working_dir,
        app_id: req.app_id,
        args: &args,
        notes: req.notes.as_deref().unwrap_or(""),
        gbe_release: settings::DEFAULT_GBE_RELEASE,
    };
    run_build(&source_dir, &spec, out_zip)
}

// ------------------------------------------------------------ admin publish --

/// Admin "add game": build a source-mode distributable into `<installDir>/dist/`, import it
/// into the local library, prepare GBE (steamclient, current display name) and verify.
pub fn admin_add_game(req: AdminAddGameRequest) -> Result<AdminAddGameResult, String> {
    let source_req = SourceImportRequest {
        source_dir: req.source_dir.clone(),
        title: req.title.clone(),
        game_id: req.game_id.clone(),
        version: req.version.clone(),
        exe: req.exe.clone(),
        app_id: req.app_id,
        working_dir: req.working_dir.clone(),
        args: req.args.clone(),
        notes: req.notes.clone(),
        account_name: req.account_name.clone(),
    };
    let game_id = req.game_id.trim().to_string();
    let version = req.version.trim().to_string();
    validate_slug(&game_id)?;
    validate_version(&version)?;
    let zip = dist_zip_path(&game_id, &version);
    let sha = build_source_zip(&source_req, &zip)?;
    let manifest: CrewPackManifest = {
        // Read the generated manifest from the zip-independent source: inspect the zip.
        let bin = binaries::resolve_crewpack()?;
        let out = run_cli(
            &bin,
            &[
                "inspect".to_string(),
                "--json".to_string(),
                zip.to_string_lossy().into_owned(),
            ],
        )?;
        let iv = parse_json_output(&out.stdout)
            .ok_or_else(|| "无法解析 crewpack inspect 输出".to_string())?;
        let mv = iv.get("manifest").cloned().unwrap_or(iv);
        serde_json::from_value::<CrewPackManifest>(mv).map_err(|e| format!("crewpack.json 字段不合法：{e}"))?
    };

    let mut outcome = import_zip_locked(&zip, req.account_name.as_deref(), true)?;
    let zip_path = zip.to_string_lossy().into_owned();
    let manifest_json = fs::read_to_string(PathBuf::from(&outcome.game.root_dir).join("crewpack.json"))
        .unwrap_or_else(|_| serde_json::to_string(&manifest).unwrap_or_default());
    let mut messages = vec![format!("分发包已生成：{zip_path}")];
    messages.append(&mut outcome.messages);

    Ok(AdminAddGameResult {
        game_id,
        zip_path,
        archive_sha256: sha,
        manifest_json,
        title: manifest.title.clone(),
        version: manifest.version.clone(),
        game: outcome.game,
        messages,
        warning: outcome.warning,
    })
}

/// Rebuild `<installDir>/dist/<gameId>-<version>.crewpack.zip` from the ORIGINAL files
/// listed in the library manifest (never from GBE-injected files: every listed file must
/// still match its manifest SHA-256, so a `regular`-mode install has to be uninstalled first).
fn rebuild_dist_from_manifest(game_id: &str, manifest: &CrewPackManifest) -> Result<String, String> {
    let root = settings::library_dir().join(game_id);
    if manifest.files.is_empty() {
        return Err("crewpack.json 缺少 files 列表，无法重新生成分发包".to_string());
    }
    let tmp = settings::data_dir().join(format!("republish-{game_id}-{}", settings::now_ms()));
    let _ = fs::remove_dir_all(&tmp);
    fs::create_dir_all(&tmp).map_err(|e| format!("无法创建临时目录 {}：{e}", tmp.display()))?;

    let mut missing: Vec<String> = Vec::new();
    let mut modified: Vec<String> = Vec::new();
    let result = (|| -> Result<String, String> {
        for f in &manifest.files {
            let rel = f
                .path
                .strip_prefix("game/")
                .ok_or_else(|| format!("crewpack.json files 路径不合法：{}", f.path))?;
            validate_relative_path(rel, "manifest files 路径")?;
            let src = root.join(&f.path);
            let bytes = match fs::read(&src) {
                Ok(b) => b,
                Err(_) => {
                    missing.push(f.path.clone());
                    continue;
                }
            };
            if !f.sha256.is_empty() && !sha256_hex(&bytes).eq_ignore_ascii_case(&f.sha256) {
                modified.push(f.path.clone());
                continue;
            }
            let dest = tmp.join(rel);
            if let Some(parent) = dest.parent() {
                fs::create_dir_all(parent).map_err(|e| format!("创建临时目录失败：{e}"))?;
            }
            fs::write(&dest, &bytes).map_err(|e| format!("写入临时文件失败 {}：{e}", dest.display()))?;
        }
        if !missing.is_empty() {
            return Err(format!(
                "无法重新生成分发包：库内缺少原始文件（{}）。请先「修复 GBE」后再试。",
                missing.join("、")
            ));
        }
        if !modified.is_empty() {
            return Err(format!(
                "无法重新生成分发包：库内文件已被 GBE 修改（{}），不能保证分发包只含原始文件。请先在游戏卡片上「卸载 GBE」，再重新生成并发布（发布后可再次安装 GBE）。",
                modified.join("、")
            ));
        }
        let args = manifest.launch.args.clone();
        let gbe_release = if manifest.compatibility.gbe_release.trim().is_empty() {
            settings::DEFAULT_GBE_RELEASE.to_string()
        } else {
            manifest.compatibility.gbe_release.trim().to_string()
        };
        let spec = BuildSpec {
            game_id: &manifest.game_id,
            title: &manifest.title,
            version: &manifest.version,
            exe: &manifest.launch.executable,
            working_dir: if manifest.launch.working_dir.trim().is_empty() {
                "."
            } else {
                manifest.launch.working_dir.trim()
            },
            app_id: manifest.steam_app_id,
            args: &args,
            notes: &manifest.notes,
            gbe_release: &gbe_release,
        };
        let out_zip = dist_zip_path(&manifest.game_id, &manifest.version);
        run_build(&tmp, &spec, &out_zip)
    })();
    let _ = fs::remove_dir_all(&tmp);
    result
}

/// Info for the admin "re-publish to server" action. `rebuild=true` regenerates the
/// distributable from the original manifest files first; `rebuild=false` reuses the
/// existing `<installDir>/dist/...zip` (error when it is missing).
pub fn admin_publish_info(game_id: &str, rebuild: bool) -> Result<PublishInfo, String> {
    validate_game_id(game_id)?;
    let root = settings::library_dir().join(game_id);
    if !root.is_dir() {
        return Err(format!("游戏 {game_id} 未导入（目录不存在：{}）", root.display()));
    }
    let manifest = read_manifest_from(&root)?;
    let manifest_json = fs::read_to_string(root.join("crewpack.json"))
        .map_err(|e| format!("无法读取 crewpack.json：{e}"))?;
    let zip = dist_zip_path(&manifest.game_id, &manifest.version);
    let sha = if rebuild {
        rebuild_dist_from_manifest(game_id, &manifest)?
    } else {
        if !zip.is_file() {
            return Err(format!(
                "分发包不存在：{}。请点击「重新生成分发包」后再发布。",
                zip.display()
            ));
        }
        let bin = binaries::resolve_crewpack()?;
        let out = run_cli(
            &bin,
            &[
                "inspect".to_string(),
                "--json".to_string(),
                zip.to_string_lossy().into_owned(),
            ],
        )?;
        let iv = parse_json_output(&out.stdout)
            .ok_or_else(|| format!("无法解析 crewpack inspect 输出：{}", cli_error_text("crewpack", &out)))?;
        iv.get("archiveSha256")
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .to_string()
    };
    if sha.is_empty() {
        return Err("无法获取分发包的 SHA-256".to_string());
    }
    Ok(PublishInfo {
        game_id: manifest.game_id.clone(),
        zip_path: zip.to_string_lossy().into_owned(),
        archive_sha256: sha,
        manifest_json,
        title: manifest.title.clone(),
        version: manifest.version.clone(),
    })
}

// ------------------------------------------------------------- list / remove --

pub fn list_games() -> Result<Vec<LibraryGame>, String> {
    let root = settings::library_dir();
    let entries = match fs::read_dir(&root) {
        Ok(rd) => rd,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(format!("无法读取库目录 {}：{e}", root.display())),
    };
    let mut games: Vec<LibraryGame> = Vec::new();
    for entry in entries.flatten() {
        let path = entry.path();
        if !path.is_dir() {
            continue;
        }
        let name = entry.file_name().to_string_lossy().into_owned();
        if name.starts_with('.') || validate_game_id(&name).is_err() {
            continue;
        }
        if !path.join("crewpack.json").is_file() && !path.join("game").is_dir() {
            continue;
        }
        games.push(build_library_game(&name, &path));
    }
    games.sort_by(|a, b| {
        a.title
            .to_lowercase()
            .cmp(&b.title.to_lowercase())
            .then_with(|| a.game_id.cmp(&b.game_id))
    });
    Ok(games)
}

pub fn remove_game(game_id: &str) -> Result<(), String> {
    validate_game_id(game_id)?;
    if crate::game::is_running(game_id) {
        return Err("游戏正在运行中，请先退出游戏后再删除。".to_string());
    }
    let root = game_root(game_id)?;
    if !root.exists() {
        return Err(format!("游戏 {game_id} 不存在（目录已删除）：{}", root.display()));
    }
    fs::remove_dir_all(&root).map_err(|e| {
        format!(
            "删除目录失败 {}：{e}（可能有文件被占用，请先关闭相关程序后重试）",
            root.display()
        )
    })
}

// -------------------------------------------------------------- open folder --

pub fn open_path_in_file_manager(path: &Path) -> Result<(), String> {
    #[cfg(windows)]
    let mut cmd = {
        let mut c = std::process::Command::new("explorer.exe");
        c.arg(path);
        c
    };
    #[cfg(target_os = "macos")]
    let mut cmd = {
        let mut c = std::process::Command::new("open");
        c.arg(path);
        c
    };
    #[cfg(all(unix, not(target_os = "macos")))]
    let mut cmd = {
        let mut c = std::process::Command::new("xdg-open");
        c.arg(path);
        c
    };
    cmd.spawn()
        .map(|_| ())
        .map_err(|e| format!("无法打开目录 {}：{e}", path.display()))
}

pub fn open_dir(game_id: &str, sub: Option<&str>) -> Result<(), String> {
    validate_game_id(game_id)?;
    let mut dir = game_root(game_id)?;
    if !dir.is_dir() {
        return Err(format!("游戏目录不存在：{}", dir.display()));
    }
    match sub.unwrap_or("") {
        "" => {}
        "game" => {
            dir = dir.join("game");
            if !dir.is_dir() {
                return Err(format!("game/ 目录不存在：{}", dir.display()));
            }
        }
        other => return Err(format!("不支持的子目录：{other}")),
    }
    open_path_in_file_manager(&dir)
}

/// Open one of the portable subdirectories (dist / vpn / data / games).
pub fn open_install_subdir(sub: &str) -> Result<(), String> {
    let dir = match sub {
        "dist" => settings::dist_dir(),
        "vpn" => settings::vpn_dir(),
        "data" => settings::data_dir(),
        "games" => settings::library_dir(),
        other => return Err(format!("不支持的目录：{other}")),
    };
    fs::create_dir_all(&dir).map_err(|e| format!("无法创建目录 {}：{e}", dir.display()))?;
    open_path_in_file_manager(&dir)
}

// ------------------------------------------------------- source dir scanning --

fn score_exe(lower_name: &str, rel: &str, depth: usize) -> i64 {
    let mut score: i64 = 100 - (depth as i64) * 6;
    let rel_lower = rel.to_ascii_lowercase();
    if lower_name.starts_with("steamclient_loader") {
        score -= 300;
    }
    for bad in [
        "unins",
        "setup",
        "vcredist",
        "dxsetup",
        "dxwebsetup",
        "crashreport",
        "crashpad",
        "installer",
        "redist",
        "easyanticheat",
        "start_protected",
        "beclient",
        "beservice",
        "activate",
    ] {
        if lower_name.starts_with(bad) {
            score -= 80;
        }
    }
    if lower_name.contains("shipping") {
        score += 60;
    }
    if rel_lower.contains("binaries/win64") {
        score += 25;
    }
    if rel_lower.contains("bin/x64") || rel_lower.contains("binaries/win32") {
        score += 10;
    }
    score
}

fn collect_exes(root: &Path, dir: &Path, depth: usize, out: &mut Vec<(String, usize, u64, i64)>) {
    if depth > 6 || out.len() > 400 {
        return;
    }
    let Ok(rd) = fs::read_dir(dir) else { return };
    for entry in rd.flatten() {
        let path = entry.path();
        let name = entry.file_name().to_string_lossy().into_owned();
        let lower = name.to_ascii_lowercase();
        if path.is_dir() {
            if name.starts_with('.')
                || matches!(
                    lower.as_str(),
                    "steam_settings" | "extra_dlls" | "crewpack" | "crew_compat" | "redist" | "__redist" | "directx" | "vcredist" | "dotnet"
                )
            {
                continue;
            }
            collect_exes(root, &path, depth + 1, out);
        } else if lower.ends_with(".exe") {
            let rel = match path.strip_prefix(root) {
                Ok(p) => p
                    .components()
                    .map(|c| c.as_os_str().to_string_lossy().into_owned())
                    .collect::<Vec<_>>()
                    .join("/"),
                Err(_) => continue,
            };
            if rel.is_empty() {
                continue;
            }
            let size = entry.metadata().map(|m| m.len()).unwrap_or(0);
            let score = score_exe(&lower, &rel, depth);
            out.push((rel, depth, size, score));
        }
    }
}

fn suggest_game_id(base: &str) -> String {
    // Keep the suggestion catalog-slug compatible (`[a-z0-9][a-z0-9-]{1,47}`) so an
    // admin-added game can be published directly.
    let mut id = String::new();
    let mut last_dash = false;
    for ch in base.chars().flat_map(|c| c.to_lowercase()) {
        if ch.is_ascii_lowercase() || ch.is_ascii_digit() {
            id.push(ch);
            last_dash = false;
        } else if !id.is_empty() && !last_dash {
            id.push('-');
            last_dash = true;
        }
        if id.len() >= 48 {
            break;
        }
    }
    while id.ends_with('-') {
        id.pop();
    }
    if id.len() < 2 {
        id = format!("game-{}", if id.is_empty() { "local".to_string() } else { id });
    }
    if id.len() > 48 {
        id.truncate(48);
    }
    while id.ends_with('-') {
        id.pop();
    }
    id
}

/// Inspect a source game directory: find launch candidates and suggest title/gameId.
pub fn scan_source_dir(dir: &str) -> Result<SourceScan, String> {
    let raw = dir.trim().trim_matches('"');
    if raw.is_empty() {
        return Err("请选择或填写源游戏目录".to_string());
    }
    let root = PathBuf::from(raw);
    if !root.is_dir() {
        return Err(format!("源游戏目录不存在或不是目录：{}", root.display()));
    }
    let mut found: Vec<(String, usize, u64, i64)> = Vec::new();
    collect_exes(&root, &root, 0, &mut found);
    found.sort_by(|a, b| b.3.cmp(&a.3).then(b.2.cmp(&a.2)).then(a.0.cmp(&b.0)));
    let exe_candidates: Vec<String> = found.iter().take(8).map(|f| f.0.clone()).collect();
    let suggested_exe = exe_candidates.first().cloned().unwrap_or_default();
    let base = root
        .file_name()
        .map(|s| s.to_string_lossy().into_owned())
        .unwrap_or_default();
    let title = if base.trim().is_empty() {
        "My Game".to_string()
    } else {
        base.chars().take(120).collect()
    };
    let game_id = suggest_game_id(&base);
    Ok(SourceScan {
        suggested_exe,
        exe_candidates,
        title,
        game_id,
    })
}

/// Decide what to do with Tauri's drag-drop payload: first directory → "dir",
/// else first `.zip` file → "zip", else the first file → "other".
pub fn resolve_drop_paths(paths: Vec<String>) -> Result<Option<DropTarget>, String> {
    let mut first_other: Option<String> = None;
    for raw in paths {
        let s = raw.trim().trim_matches('"');
        if s.is_empty() {
            continue;
        }
        let p = PathBuf::from(s);
        if p.is_dir() {
            return Ok(Some(DropTarget {
                kind: "dir".to_string(),
                path: p.to_string_lossy().into_owned(),
            }));
        }
        if p.is_file() {
            let is_zip = p
                .extension()
                .map(|e| e.to_string_lossy().eq_ignore_ascii_case("zip"))
                .unwrap_or(false);
            if is_zip {
                return Ok(Some(DropTarget {
                    kind: "zip".to_string(),
                    path: p.to_string_lossy().into_owned(),
                }));
            }
            if first_other.is_none() {
                first_other = Some(p.to_string_lossy().into_owned());
            }
        }
    }
    Ok(first_other.map(|path| DropTarget {
        kind: "other".to_string(),
        path,
    }))
}

// ---------------------------------------------------------------- dialogs --

pub fn pick_file(title: Option<String>, extensions: Option<Vec<String>>) -> Result<Option<String>, String> {
    let mut dialog = rfd::FileDialog::new();
    if let Some(t) = title.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        dialog = dialog.set_title(t);
    }
    if let Some(exts) = extensions {
        let cleaned: Vec<String> = exts
            .into_iter()
            .map(|s| s.trim().trim_start_matches('.').to_string())
            .filter(|s| !s.is_empty())
            .collect();
        if !cleaned.is_empty() {
            let refs: Vec<&str> = cleaned.iter().map(|s| s.as_str()).collect();
            dialog = dialog.add_filter("支持的文件", &refs);
            dialog = dialog.add_filter("所有文件", &["*"]);
        }
    }
    Ok(dialog.pick_file().map(|p| p.to_string_lossy().into_owned()))
}

pub fn pick_directory(title: Option<String>) -> Result<Option<String>, String> {
    let mut dialog = rfd::FileDialog::new();
    if let Some(t) = title.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        dialog = dialog.set_title(t);
    }
    Ok(dialog.pick_folder().map(|p| p.to_string_lossy().into_owned()))
}
