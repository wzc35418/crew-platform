// Headless self-test for the Rust layer (`CREW_CLIENT_SELFTEST=1`), v3.
//
// Exercises the exact functions behind the Tauri commands without opening a window:
// portable paths, settings, runtime config, Ed25519 login keys, VPN key/config files,
// built-in WireGuard lookup/status/missing-component errors, source import + GBE preparing
// (steamclient loader), launch-info / launch + loader-mode game-process running/exit
// detection, account-name sync, admin add & republish (distributable must only contain
// original files), drop-path resolution and cleanup.
//
// Isolation: everything happens under %TEMP%\crew-client-selftest (override with
// CREW_SELFTEST_ROOT). APPDATA / LOCALAPPDATA / USERPROFILE / HOME are redirected and
// CREW_INSTALL_DIR points at <root>\install so the real portable dirs are never touched.
//
// Env:
//   CREW_SELFTEST_SOURCE   source game dir (default: testdata/crewpack/sample-game)
//   CREW_SELFTEST_EXE      launch exe relative to the source dir (default DemoGame/...Shipping.exe)
//   CREW_SELFTEST_APPID    Steam AppID (default 480)
//   CREW_SELFTEST_GBE_DIR  GBE payload dir (default: <repo>/bin/gbe/<newest>)
//   CREW_SELFTEST_ZIP      optional extra CrewPack zip to import (with .sha256 sidecar)
//   CREW_SELFTEST_WIREGUARD bundled wireguard.exe source (default: <repo>/bin/wireguard/wireguard.exe)
//   CREW_SELFTEST_SLEEPY   real sleepy game exe (default: client/src-tauri/testdata/sleepy-game.exe)
//   CREW_SELFTEST_CREWPACK / CREW_SELFTEST_COMPAT  optional explicit CLI paths (verified)
use crate::auth;
use crate::binaries;
use crate::compat;
use crate::game;
use crate::library;
use crate::settings;
use crate::vpn;
use base64::Engine as _;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Stdio;

const ACCOUNT: &str = "Selftest User";
const RENAMED: &str = "Selftest Renamed";
const DEFAULT_EXE: &str = "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe";

macro_rules! check {
    ($failed:expr, $cond:expr, $($arg:tt)*) => {{
        if $cond {
            println!("  [ok] {}", format!($($arg)*));
        } else {
            $failed += 1;
            println!("  [FAIL] {}", format!($($arg)*));
        }
    }};
}

macro_rules! skip {
    ($($arg:tt)*) => {{
        println!("  [skip] {}", format!($($arg)*));
    }};
}

fn env_opt(key: &str) -> Option<String> {
    std::env::var(key).ok().map(|v| v.trim().to_string()).filter(|v| !v.is_empty())
}

fn ancestors() -> Vec<PathBuf> {
    let mut out = Vec::new();
    if let Ok(exe) = std::env::current_exe() {
        let mut cur = exe.parent().map(|p| p.to_path_buf());
        while let Some(dir) = cur {
            out.push(dir.clone());
            cur = dir.parent().map(|p| p.to_path_buf());
            if out.len() > 12 {
                break;
            }
        }
    }
    out
}

/// Newest GBE payload directory: env, then `<ancestor>/bin/gbe/<release>`, then `<ancestor>/testdata/gbe/<newest>`.
fn discover_gbe_dir() -> Option<PathBuf> {
    if let Some(d) = env_opt("CREW_SELFTEST_GBE_DIR") {
        return Some(PathBuf::from(d));
    }
    let mut candidates: Vec<PathBuf> = Vec::new();
    for a in ancestors() {
        candidates.push(a.join("bin").join("gbe"));
        candidates.push(a.join("testdata").join("gbe"));
    }
    let mut best: Option<(String, PathBuf)> = None;
    for root in candidates {
        let Ok(rd) = fs::read_dir(&root) else { continue };
        for e in rd.flatten() {
            let p = e.path();
            let name = e.file_name().to_string_lossy().into_owned();
            if !p.is_dir() || name.starts_with('.') {
                continue;
            }
            // Prefer real payloads under bin/gbe over testdata fixtures.
            let rank = format!("{}{}", if root.to_string_lossy().replace('\\', "/").contains("/bin/gbe") { "1" } else { "0" }, name);
            if best.as_ref().map(|(r, _)| rank > *r).unwrap_or(true) {
                best = Some((rank, p));
            }
        }
    }
    best.map(|(_, p)| p)
}

fn discover_source() -> Option<PathBuf> {
    if let Some(d) = env_opt("CREW_SELFTEST_SOURCE") {
        return Some(PathBuf::from(d));
    }
    for a in ancestors() {
        let cand = a.join("testdata").join("crewpack").join("sample-game");
        if cand.is_dir() {
            return Some(cand);
        }
    }
    None
}

/// Small real executable (sleeps ~3 s) used to replace the fake fixture game exe so the
/// loader-mode game-process monitor can be exercised (contract §8.6).
fn discover_sleepy() -> Option<PathBuf> {
    if let Some(p) = env_opt("CREW_SELFTEST_SLEEPY") {
        let p = PathBuf::from(p);
        return p.is_file().then_some(p);
    }
    for a in ancestors() {
        for cand in [
            a.join("client")
                .join("src-tauri")
                .join("testdata")
                .join("sleepy-game.exe"),
            a.join("testdata").join("sleepy-game.exe"),
        ] {
            if cand.is_file() {
                return Some(cand);
            }
        }
    }
    None
}

/// Bundled official WireGuard for Windows component (`bin/wireguard/wireguard.exe`).
fn discover_wireguard() -> Option<PathBuf> {
    if let Some(p) = env_opt("CREW_SELFTEST_WIREGUARD") {
        let p = PathBuf::from(p);
        return p.is_file().then_some(p);
    }
    for a in ancestors() {
        for cand in [
            a.join("wireguard").join("wireguard.exe"),
            a.join("bin").join("wireguard").join("wireguard.exe"),
        ] {
            if cand.is_file() {
                return Some(cand);
            }
        }
    }
    None
}

fn copy_dir_all(src: &Path, dst: &Path) -> Result<(), String> {
    fs::create_dir_all(dst).map_err(|e| format!("mkdir {}: {e}", dst.display()))?;
    let rd = fs::read_dir(src).map_err(|e| format!("readdir {}: {e}", src.display()))?;
    for entry in rd {
        let entry = entry.map_err(|e| format!("readdir entry: {e}"))?;
        let from = entry.path();
        let to = dst.join(entry.file_name());
        if from.is_dir() {
            copy_dir_all(&from, &to)?;
        } else {
            fs::copy(&from, &to).map_err(|e| format!("copy {}: {e}", from.display()))?;
        }
    }
    Ok(())
}

pub fn run() -> i32 {
    let root = env_opt("CREW_SELFTEST_ROOT")
        .map(PathBuf::from)
        .unwrap_or_else(|| std::env::temp_dir().join("crew-client-selftest"));
    let _ = fs::remove_dir_all(&root);
    let install = root.join("install");
    for d in ["appdata", "localappdata", "userprofile", "install"] {
        if let Err(e) = fs::create_dir_all(root.join(d)) {
            println!("[FAIL] 无法创建自测目录 {}：{e}", root.join(d).display());
            return 1;
        }
    }
    std::env::set_var("APPDATA", root.join("appdata"));
    std::env::set_var("LOCALAPPDATA", root.join("localappdata"));
    std::env::set_var("USERPROFILE", root.join("userprofile"));
    std::env::set_var("HOME", root.join("userprofile"));
    std::env::set_var("CREW_INSTALL_DIR", &install);
    std::env::remove_var("CREW_SERVER_URL");

    println!("== Crew Platform client selftest (v3) ==");
    println!("  root: {}", root.display());

    if let Some(gbe) = discover_gbe_dir() {
        std::env::set_var("CREW_GBE_DIR", &gbe);
        println!("  gbe payload: {}", gbe.display());
    } else {
        println!("  gbe payload: (not found — GBE install checks will be skipped)");
    }

    let mut failed: u32 = 0;
    let outcome = body(&root, &install, &mut failed);
    if let Err(e) = outcome {
        failed += 1;
        println!("  [FAIL] aborted: {e}");
    }
    if failed == 0 {
        println!("SELFTEST_OK");
        0
    } else {
        println!("SELFTEST_FAILED ({failed})");
        1
    }
}

fn body(root: &Path, install: &Path, failed: &mut u32) -> Result<(), String> {
    // ------------------------------------------------------------- paths --
    println!("-- paths --");
    check!(*failed, settings::library_dir() == install.join("Games"), "library dir = <installDir>/Games");
    check!(*failed, settings::vpn_dir() == install.join("vpn"), "vpn dir = <installDir>/vpn");
    check!(*failed, settings::dist_dir() == install.join("dist"), "dist dir = <installDir>/dist");
    check!(*failed, settings::data_dir() == install.join("data"), "data dir = <installDir>/data (portable)");
    check!(*failed, settings::settings_path() == install.join("data").join("settings.json"), "settings path = data/settings.json");
    check!(*failed, settings::auth_key_path() == install.join("data").join("auth-key.json"), "auth key path = data/auth-key.json");
    check!(*failed, settings::exe_dir().is_dir(), "exe dir resolvable");

    // ---------------------------------------------------------- settings --
    println!("-- settings --");
    let def = settings::load_settings();
    check!(*failed, def.language == "schinese" && def.overlay, "default settings: language=schinese overlay=true");
    let saved = settings::save_settings(settings::Settings { language: "english".into(), overlay: false })?;
    check!(*failed, saved.language == "english" && !saved.overlay, "save_settings round-trips language/overlay");
    let loaded = settings::load_settings();
    check!(*failed, loaded == saved, "load_settings returns the saved values");
    // A v1 settings.json (extra keys, missing overlay) must still load cleanly.
    fs::write(
        settings::settings_path(),
        r#"{"serverUrl":"http://127.0.0.1:8080","libraryDir":"C:/old","gbeDir":"","language":"schinese"}"#,
    )
    .map_err(|e| format!("write legacy settings: {e}"))?;
    let legacy = settings::load_settings();
    check!(*failed, legacy.language == "schinese" && legacy.overlay, "legacy v1 settings.json tolerated (extra keys ignored)");
    settings::save_settings(settings::Settings::default())?;
    let normalized = settings::save_settings(settings::Settings { language: "  ".into(), overlay: true })?;
    check!(*failed, normalized.language == "schinese", "blank language normalizes to schinese");

    // ----------------------------------------------------- runtime config --
    println!("-- runtime config --");
    check!(*failed, settings::runtime_config().server_url.is_none(), "no CREW_SERVER_URL -> serverUrl null");
    std::env::set_var("CREW_SERVER_URL", "127.0.0.1:18080//");
    let rc = settings::runtime_config();
    check!(*failed, rc.server_url.as_deref() == Some("http://127.0.0.1:18080"), "CREW_SERVER_URL normalized to http://127.0.0.1:18080 (got {:?})", rc.server_url);
    std::env::set_var("CREW_SERVER_URL", "  http://example.test:18080/  ");
    check!(*failed, settings::runtime_config().server_url.as_deref() == Some("http://example.test:18080"), "trailing slashes stripped");
    std::env::remove_var("CREW_SERVER_URL");
    check!(*failed, settings::runtime_config().server_url.is_none(), "empty override -> null");

    // --------------------------------------------------------- login keys --
    println!("-- login keys (ed25519) --");
    let st0 = auth::status()?;
    check!(*failed, !st0.has_key && st0.public_key.is_empty(), "no auth key initially");
    let e = auth::sign_challenge("alice", "cid", "nonce").unwrap_err();
    check!(*failed, e.contains("key_missing"), "sign without a key fails with key_missing");
    let info = auth::generate(false)?;
    check!(*failed, info.public_key.len() == 44 && info.algorithm == "ed25519", "generated public key is 44-char Base64 (32 bytes)", );
    let st1 = auth::status()?;
    check!(*failed, st1.has_key && st1.public_key == info.public_key, "auth_key_status reports the generated key");
    let e = auth::generate(false).unwrap_err();
    check!(*failed, e.contains("key_exists"), "generate without force refuses to overwrite (key_exists)");
    check!(*failed, settings::auth_key_path().is_file(), "auth-key.json stored under <installDir>/data");
    let sig = auth::sign_challenge("alice", "challenge-1", "nonce-abc")?;
    check!(*failed, sig.signature.len() == 88, "signature is 88-char Base64 (64 bytes)");
    let message = auth::signing_message("alice", "challenge-1", "nonce-abc");
    check!(*failed, message == "crew-key-login-v1\nalice\nchallenge-1\nnonce-abc", "signing message = crew-key-login-v1\\n<username>\\n<challengeId>\\n<nonce>");
    check!(*failed, auth::verify(&info.public_key, "alice", "challenge-1", "nonce-abc", &sig.signature)?, "signature verifies against the public key");
    check!(*failed, !auth::verify(&info.public_key, "alice", "challenge-2", "nonce-abc", &sig.signature)?, "signature does not verify for a different challenge");
    let seed = base64::engine::general_purpose::STANDARD.encode([7u8; 32]);
    let imported = auth::import(&seed)?;
    check!(*failed, imported.public_key.len() == 44 && imported.public_key != info.public_key, "auth_key_import derives a different public key");
    let imported_sig = auth::sign_challenge("bob", "c2", "n2")?;
    check!(*failed, auth::verify(&imported.public_key, "bob", "c2", "n2", &imported_sig.signature)?, "imported key signs/verifies");
    check!(*failed, auth::import("not-base64!!").is_err(), "invalid private key rejected");
    let info2 = auth::generate(true)?;
    check!(*failed, info2.public_key != info.public_key, "generate(force) replaces the key");

    // ---------------------------------------------------------------- vpn --
    println!("-- vpn keypair / config --");
    let kp = vpn::generate_keypair()?;
    check!(*failed, kp.private_key.len() == 44 && kp.public_key.len() == 44 && kp.private_key != kp.public_key, "x25519 keypair generated (44-char Base64)");
    check!(*failed, vpn::get_private_key(&kp.public_key)?.as_deref() == Some(kp.private_key.as_str()), "private key looked up by public key");
    check!(*failed, vpn::get_private_key("").is_ok() && vpn::get_private_key("").unwrap().is_none(), "empty public key -> None");
    // --- Built-in WireGuard component (contract §8.6): bundled <installDir>/wireguard/wireguard.exe
    //     wins over Program Files / PATH; no "please install WireGuard" guidance anywhere.
    let wg_src = discover_wireguard();
    let wg_dir = install.join("wireguard");
    let wg_dest = wg_dir.join("wireguard.exe");
    if let Some(src) = &wg_src {
        fs::create_dir_all(&wg_dir).map_err(|e| format!("wireguard dir: {e}"))?;
        fs::copy(src, &wg_dest).map_err(|e| format!("copy wireguard: {e}"))?;
    }
    let wg = vpn::wireguard_status(None)?;
    check!(*failed, !wg.message.is_empty(), "wireguard_status returns a message (installed={})", wg.installed);
    if wg_src.is_some() {
        check!(
            *failed,
            wg.installed
                && wg.source.as_deref() == Some("bundled")
                && wg.exe_path.as_deref() == Some(wg_dest.to_string_lossy().as_ref()),
            "bundled WireGuard preferred (<installDir>/wireguard/wireguard.exe, source={:?})",
            wg.source
        );
        check!(*failed, !wg.message.contains("请先安装"), "status message never asks to install WireGuard");
        let wgp = vpn::wireguard_status(Some("selftest-peer"))?;
        check!(
            *failed,
            wgp.installed && !wgp.tunnel_active && !wgp.service_exists,
            "status for a peer without a tunnel: installed, not connected"
        );
        println!(
            "    wireguard manager active on this machine: {} (selftest never installs/starts it)",
            wgp.manager_active
        );
        // v3.1: never call /installmanagerservice or /installtunnelservice here (they modify
        // system services and need admin rights). Without a tunnel, disconnect must be a safe
        // no-op that does not touch the manager; when the manager is not running the status
        // message explains that the first connect installs it.
        let disc_noop = vpn::disconnect("selftest-peer")?;
        check!(
            *failed,
            !disc_noop.tunnel_active && !disc_noop.message.contains("已断开"),
            "disconnect without a tunnel is a no-op (no manager install attempted)"
        );
        if !wgp.manager_active && !wgp.service_exists {
            check!(
                *failed,
                wgp.message.contains("管理器"),
                "status explains that the first connect installs the WireGuard manager service"
            );
        }
        // No real /installtunnelservice here: it needs admin rights (UAC) and would create a
        // real tunnel. Hiding the bundled copy exercises the missing-component branch instead.
        fs::remove_file(&wg_dest).ok();
        let wg_missing = vpn::wireguard_status(None)?;
        if !wg_missing.installed {
            check!(
                *failed,
                wg_missing.source.is_none() && wg_missing.message.contains("内置 WireGuard 组件缺失（客户端包不完整）"),
                "missing bundled component -> 内置 WireGuard 组件缺失（客户端包不完整）"
            );
            let e = vpn::connect("selftest-peer").unwrap_err();
            check!(*failed, e.contains("内置 WireGuard 组件缺失"), "connect without bundled component explains the incomplete package");
            let e2 = vpn::disconnect("selftest-peer").unwrap_err();
            check!(*failed, e2.contains("内置 WireGuard 组件缺失"), "disconnect without bundled component explains the incomplete package");
        } else {
            skip!("system WireGuard present — missing-component branch skipped");
        }
        fs::copy(wg_src.as_ref().unwrap(), &wg_dest).map_err(|e| format!("restore wireguard: {e}"))?;
        let wg_back = vpn::wireguard_status(None)?;
        check!(*failed, wg_back.installed && wg_back.source.as_deref() == Some("bundled"), "bundled component restored");
    } else {
        skip!("bin/wireguard/wireguard.exe not found — bundled WireGuard checks skipped");
        if !wg.installed {
            check!(*failed, wg.message.contains("内置 WireGuard 组件缺失"), "not-installed message explains the incomplete package");
            let e = vpn::connect("selftest-peer").unwrap_err();
            check!(*failed, e.contains("内置 WireGuard 组件缺失"), "connect without WireGuard returns a clear Chinese error");
            let e = vpn::disconnect("selftest-peer").unwrap_err();
            check!(*failed, e.contains("内置 WireGuard 组件缺失"), "disconnect without WireGuard returns a clear Chinese error");
        } else {
            skip!("system WireGuard is installed on this machine — connect/disconnect not exercised by selftest");
        }
    }

    let config = "\
[Interface]
PrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY
Address = 10.66.0.2/32
DNS = 10.66.0.1

[Peer]
PublicKey = REPLACE_WITH_SERVER_PUBLIC_KEY
Endpoint = 106.54.223.171:51820
AllowedIPs = 10.66.0.0/24
PersistentKeepalive = 25
";
    let w = vpn::write_config("selftest-peer", &kp.private_key, config, false)?;
    let expect_conf = install.join("vpn").join("selftest-peer.conf");
    check!(*failed, PathBuf::from(&w.library_path) == expect_conf, "config written to <installDir>/vpn/<peerId>.conf");
    let written = fs::read_to_string(&expect_conf).unwrap_or_default();
    check!(*failed, written.contains(&format!("PrivateKey = {}", kp.private_key)) && !written.contains("REPLACE_WITH_CLIENT_PRIVATE_KEY"), "client private key placeholder replaced");
    check!(*failed, w.warnings.iter().any(|x| x.contains("REPLACE_WITH_SERVER_PUBLIC_KEY")), "missing server public key produces a warning (got {:?})", w.warnings);
    check!(*failed, w.export_path.is_none(), "no export path unless requested");
    let w2 = vpn::write_config("selftest-peer", &kp.private_key, config, true)?;
    let expect_export = root.join("userprofile").join("Documents").join("CrewPlatform").join("vpn").join("selftest-peer.conf");
    check!(*failed, w2.export_path.as_deref() == Some(expect_export.to_string_lossy().as_ref()), "exported copy under Documents/CrewPlatform/vpn");
    check!(*failed, expect_export.is_file(), "exported file exists");
    let w3 = vpn::write_config("selftest-peer", &kp.private_key, "[Interface]\nAddress = 10.66.0.2/32\n", false)?;
    check!(*failed, w3.warnings.iter().any(|x| x.contains("REPLACE_WITH_CLIENT_PRIVATE_KEY")), "config without the client placeholder warns");
    check!(*failed, vpn::write_config("selftest-peer", "bad-key", config, false).is_err(), "invalid private key rejected");
    check!(*failed, vpn::write_config("../evil", &kp.private_key, config, false).is_err(), "invalid peerId rejected");
    check!(*failed, vpn::remove_conf("selftest-peer")? && !expect_conf.is_file(), "vpn_remove_conf deletes the local conf");
    check!(*failed, !vpn::remove_conf("selftest-peer")?, "vpn_remove_conf on a missing conf returns false");

    // v1 -> v2 key store migration: a key in <library>/vpn/keys.json is still found.
    let legacy_dir = install.join("Games").join("vpn");
    fs::create_dir_all(&legacy_dir).map_err(|e| format!("legacy vpn dir: {e}"))?;
    let legacy_store = format!(
        r#"{{"version":1,"keys":{{"{pub}":{{"publicKey":"{pub}","privateKey":"{priv}","createdAtMs":1}}}}}}"#,
        pub = kp.public_key,
        priv = kp.private_key
    );
    fs::write(legacy_dir.join("keys.json"), legacy_store).map_err(|e| format!("legacy keys: {e}"))?;
    fs::remove_file(install.join("vpn").join("keys.json")).ok();
    check!(*failed, vpn::get_private_key(&kp.public_key)?.as_deref() == Some(kp.private_key.as_str()), "legacy <library>/vpn/keys.json still readable");
    let _ = fs::remove_dir_all(&legacy_dir);

    // ------------------------------------------------------ source import --
    println!("-- source dir scan + import --");
    let fixture = discover_source().ok_or_else(|| "无法定位 testdata/crewpack/sample-game，请设置 CREW_SELFTEST_SOURCE".to_string())?;
    let exe_rel = env_opt("CREW_SELFTEST_EXE").unwrap_or_else(|| DEFAULT_EXE.to_string());
    let app_id: u32 = env_opt("CREW_SELFTEST_APPID").and_then(|v| v.parse().ok()).unwrap_or(480);
    // Work on a private copy of the fixture (same folder name -> same scan suggestions). When a
    // real sleepy executable is available it replaces the fake fixture game exe so that the
    // loader actually starts a real game process (running/exit detection, contract §8.6).
    let source = root.join("source").join("sample-game");
    copy_dir_all(&fixture, &source)?;
    let sleepy = discover_sleepy();
    let mut sleepy_used = false;
    if let Some(sl) = &sleepy {
        let target = source.join(exe_rel.replace('/', std::path::MAIN_SEPARATOR_STR));
        if target.is_file() {
            fs::copy(sl, &target).map_err(|e| format!("copy sleepy fixture: {e}"))?;
            sleepy_used = true;
        }
    }
    println!(
        "    source: {} (sleepy game exe: {})",
        fixture.display(),
        if sleepy_used { "yes" } else { "no" }
    );
    check!(*failed, fixture.is_dir() && source.is_dir(), "source fixture found and copied: {}", fixture.display());
    let scan = library::scan_source_dir(source.to_string_lossy().as_ref())?;
    check!(*failed, scan.suggested_exe == exe_rel, "scan suggests the shipping exe (got {:?})", scan.suggested_exe);
    check!(*failed, scan.game_id == "sample-game" && scan.title == "sample-game", "scan suggests gameId/title from the folder (got {:?}/{:?})", scan.game_id, scan.title);
    check!(*failed, scan.exe_candidates.iter().all(|c| !c.contains("steamclient_loader")), "scan prefers the game exe over GBE helpers");
    check!(*failed, library::scan_source_dir("Z:\\definitely\\missing").is_err(), "scan of a missing dir errors");

    let outcome = library::import_source(library::SourceImportRequest {
        source_dir: source.to_string_lossy().into_owned(),
        title: "Selftest Game".into(),
        game_id: "selftest-game".into(),
        version: "1.0.0".into(),
        exe: exe_rel.clone(),
        app_id,
        working_dir: Some(".".into()),
        args: Some(vec!["-selftest".into()]),
        notes: Some("selftest".into()),
        account_name: Some(ACCOUNT.to_string()),
    })?;
    for m in &outcome.messages {
        println!("    msg: {m}");
    }
    if let Some(w) = &outcome.warning {
        println!("    warning: {w}");
    }
    check!(*failed, outcome.game.manifest_ok && outcome.game.title == "Selftest Game", "source import created selftest-game with a valid manifest");
    check!(*failed, outcome.game.dist_zip_path.is_none(), "manual source import does not create a dist zip");
    check!(*failed, outcome.game.compat.state == "installed" && outcome.game.compat.mode == "steamclient" && outcome.game.compat.launch_via == "loader", "auto GBE prepare -> installed steamclient/loader (got state={} mode={} via={})", outcome.game.compat.state, outcome.game.compat.mode, outcome.game.compat.launch_via);
    check!(*failed, outcome.warning.is_none(), "auto GBE prepare reported no warning");
    let user_ini_path = install.join("Games").join("selftest-game").join("game").join("steam_settings").join("configs.user.ini");
    let user_ini = fs::read_to_string(&user_ini_path).unwrap_or_default();
    check!(*failed, user_ini.to_lowercase().contains(&format!("account_name={}", ACCOUNT.to_lowercase())), "GBE account name set to the display name ({})", ACCOUNT);

    // verify + launch-info + launch (loader-mode running/exit detection)
    println!("-- launch / running-state monitor --");
    let vr = compat::compat_verify("selftest-game")?;
    check!(*failed, vr.ok, "compat verify ok");
    let li = compat::launch_info("selftest-game")?;
    check!(*failed, li.installed && li.launch_via == "loader" && li.executable == "steamclient_loader_x64.exe" && li.args.is_empty(), "launch-info: loader / steamclient_loader_x64.exe [{}]", li.executable);
    check!(*failed, game::running_games().is_empty(), "no games running before launch");
    let game_exe_name = exe_rel.rsplit('/').next().unwrap_or(exe_rel.as_str()).to_string();
    let started = std::time::Instant::now();
    let mut launched_pid: Option<u32> = None;
    match game::launch("selftest-game", false) {
        Ok(res) => {
            launched_pid = Some(res.pid);
            println!(
                "    game_launch: pid={} via={} exe={} gameExe={} monitor={}",
                res.pid, res.launch_via, res.launched_exe, res.game_exe, res.monitor
            );
            check!(*failed, res.launch_via == "loader", "game_launch launched via the loader decided by launch-info");
            check!(*failed, res.game_exe == game_exe_name, "LaunchResult.gameExe = manifest exe file name ({})", game_exe_name);
            check!(*failed, res.monitor == "process" && res.pid != 0, "loader launch monitors the manifest game process");
        }
        Err(e) => {
            println!("    game_launch: Err({e})");
            check!(*failed, e.contains("启动进程失败") || e.contains("无法启动") || e.contains("找不到启动程序"), "game_launch fails clearly for the non-executable fixture");
        }
    }
    check!(*failed, started.elapsed().as_secs() < 20, "game_launch returns promptly ({:?})", started.elapsed());

    // Watch the running state: it must stay "running" while the real game process lives (the
    // loader may already have exited) and clear once the game process is gone.
    let mut saw_running = false;
    let mut saw_game_pid = false;
    let mut saw_monitor_process = false;
    let mut clear_at: Option<std::time::Duration> = None;
    let wait_limit = if sleepy_used { 15 } else { 27 };
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(wait_limit);
    while std::time::Instant::now() < deadline {
        let running = game::running_games();
        if let Some(g) = running.iter().find(|g| g.game_id == "selftest-game") {
            saw_running = true;
            if g.game_pid.is_some() {
                saw_game_pid = true;
            }
            if g.monitor == "process" {
                saw_monitor_process = true;
            }
        } else if saw_running {
            clear_at = Some(started.elapsed());
            break;
        }
        std::thread::sleep(std::time::Duration::from_millis(120));
    }
    println!(
        "    monitor: sawRunning={saw_running} sawGamePid={saw_game_pid} monitor=process:{saw_monitor_process} clearedAt={:?}",
        clear_at
    );
    if sleepy_used {
        check!(*failed, saw_running, "loader launch shows up as running");
        check!(*failed, saw_game_pid && saw_monitor_process, "game process observed and tracked by process name");
        let cleared = clear_at.is_some();
        check!(*failed, cleared, "running state cleared after the sleepy game process exited");
        if let Some(t) = clear_at {
            check!(
                *failed,
                t >= std::time::Duration::from_millis(2000),
                "running state outlived the loader (cleared only when the game process exited, at {:?})",
                t
            );
        }
    } else {
        // Fake 331-byte exe: the loader cannot start a game process, so the 20 s grace window
        // elapses and the loader-child fallback clears the entry.
        skip!("sleepy fixture exe missing — game-process assertions skipped (waiting for the 20 s loader fallback)");
        if saw_running {
            check!(*failed, clear_at.is_some(), "running state cleared (loader fallback)");
        }
    }
    if clear_at.is_none() {
        // Best-effort cleanup: kill any leftover game/loader process so the selftest stays tidy.
        #[cfg(windows)]
        {
            let _ = std::process::Command::new("taskkill")
                .args(["/IM", &game_exe_name, "/F"])
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .output();
            if let Some(pid) = launched_pid {
                let _ = std::process::Command::new("taskkill")
                    .args(["/PID", &pid.to_string(), "/T", "/F"])
                    .stdin(Stdio::null())
                    .stdout(Stdio::null())
                    .stderr(Stdio::null())
                    .output();
            }
        }
        let _ = launched_pid;
        for _ in 0..30 {
            if game::running_games().is_empty() {
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(200));
        }
        check!(*failed, game::running_games().is_empty(), "running list cleared (after cleanup)");
    }
    // The monitoring closure must have removed the entry; starting the game again works.
    check!(*failed, !game::is_running("selftest-game"), "not running after the game exited");

    // display name sync -> crew-compat set-account
    match compat::sync_gbe_account_name(RENAMED) {
        Ok(res) => {
            if let Some(f) = res.failed.iter().find(|f| f.game_id == "selftest-game") {
                if f.error.contains("set-account") {
                    skip!("sync_gbe_account_name: 当前 crew-compat.exe 尚未提供 set-account（{}）", f.error);
                } else {
                    *failed += 1;
                    println!("  [FAIL] sync_gbe_account_name failed: {}", f.error);
                }
            } else {
                check!(*failed, res.updated.iter().any(|g| g == "selftest-game"), "sync_gbe_account_name updated selftest-game");
                let ini = fs::read_to_string(&user_ini_path).unwrap_or_default();
                check!(*failed, ini.to_lowercase().contains(&format!("account_name={}", RENAMED.to_lowercase())), "configs.user.ini account name rewritten to {}", RENAMED);
                check!(*failed, compat::compat_verify("selftest-game")?.ok, "verify still passes after set-account");
            }
        }
        Err(e) => return Err(format!("sync_gbe_account_name: {e}")),
    }
    check!(*failed, compat::sync_gbe_account_name("   ").is_err(), "blank account name rejected");

    // uninstall -> regular install -> direct launch-info -> remove
    let un = compat::compat_uninstall("selftest-game")?;
    println!("    uninstall: {}", un.message);
    let st = compat::compat_status("selftest-game")?;
    check!(*failed, st.state == "not_installed", "after uninstall state=not_installed");
    let reg = compat::compat_install("selftest-game", Some(compat::CompatOptions { overlay: Some(false), account_name: Some(ACCOUNT.into()), force: Some(true), ..Default::default() }))?;
    println!("    regular install: {}", reg.message);
    let st = compat::compat_status("selftest-game")?;
    check!(*failed, st.state == "installed" && st.mode == "regular" && st.launch_via == "direct", "regular install -> mode=regular launchVia=direct");
    let li2 = compat::launch_info("selftest-game")?;
    check!(*failed, li2.launch_via == "direct" && li2.executable == exe_rel && li2.args.iter().any(|a| a == "-selftest"), "regular launch-info: {} {:?}", li2.executable, li2.args);
    let dup = library::import_source(library::SourceImportRequest { source_dir: source.to_string_lossy().into_owned(), title: "Dup".into(), game_id: "selftest-game".into(), version: "1.0.0".into(), exe: exe_rel.clone(), app_id, account_name: None, ..Default::default() });
    check!(*failed, dup.is_err() && dup.as_ref().unwrap_err().contains("已存在"), "duplicate import rejected");
    let games = library::list_games()?;
    check!(*failed, games.len() == 1 && games[0].game_id == "selftest-game", "library_list shows the imported game");

    // ---------------------------------------------------- admin add game --
    println!("-- admin add game + distributable + republish --");
    let add = library::admin_add_game(library::AdminAddGameRequest {
        source_dir: source.to_string_lossy().into_owned(),
        title: "Admin Game".into(),
        game_id: "admin-game".into(),
        version: "1.0.0".into(),
        exe: exe_rel.clone(),
        app_id,
        working_dir: Some(".".into()),
        args: None,
        notes: None,
        account_name: Some(ACCOUNT.to_string()),
    })?;
    println!("    messages: {:?}", add.messages);
    if let Some(w) = &add.warning {
        println!("    warning: {w}");
    }
    let zip = install.join("dist").join("admin-game-1.0.0.crewpack.zip");
    let sha_sidecar = fs::read_to_string(format!("{}.sha256", zip.display())).unwrap_or_default();
    check!(*failed, add.zip_path == zip.to_string_lossy(), "dist zip path = <installDir>/dist/<gameId>-<version>.crewpack.zip");
    check!(*failed, zip.is_file(), "distributable zip exists");
    check!(*failed, add.archive_sha256.len() == 64 && sha_sidecar.to_ascii_lowercase().starts_with(&add.archive_sha256.to_ascii_lowercase()), "archiveSha256 matches the .sha256 sidecar");
    check!(*failed, add.game.compat.state == "installed" && add.game.compat.mode == "steamclient", "admin game auto-installed in steamclient mode (state={})", add.game.compat.state);
    check!(*failed, add.game.dist_zip_path.as_deref() == Some(zip.to_string_lossy().as_ref()), "library card exposes distZipPath");
    let mj: serde_json::Value = serde_json::from_str(&add.manifest_json).map_err(|e| format!("manifestJson not JSON: {e}"))?;
    check!(*failed, mj.get("gameId").and_then(|v| v.as_str()) == Some("admin-game") && mj.get("mode").and_then(|v| v.as_str()) == Some("source"), "manifestJson is the source-mode crewpack.json");
    check!(*failed, mj.get("launch").and_then(|v| v.get("executable")).and_then(|v| v.as_str()) == Some(exe_rel.as_str()), "manifestJson launch.executable matches");

    let pub1 = library::admin_publish_info("admin-game", false)?;
    check!(*failed, pub1.archive_sha256 == add.archive_sha256 && pub1.zip_path == add.zip_path, "admin_publish_info(rebuild=false) reuses the existing dist zip");
    check!(*failed, library::admin_publish_info("missing-game", false).is_err(), "publish info for an unknown game errors");

    // Rebuild from the ORIGINAL manifest files only: GBE files in game/ must not be packed.
    let lib_manifest = library::read_manifest_from(&install.join("Games").join("admin-game"))?;
    let mut original_files: Vec<String> = lib_manifest.files.iter().map(|f| f.path.clone()).collect();
    original_files.sort();
    let pub2 = library::admin_publish_info("admin-game", true)?;
    println!("    rebuilt zip: {} (sha {}…)", pub2.zip_path, &pub2.archive_sha256[..pub2.archive_sha256.len().min(12)]);
    check!(*failed, pub2.archive_sha256.len() == 64 && Path::new(&pub2.zip_path).is_file(), "rebuild produced a new zip and sha");
    let rp_bin = binaries::resolve_crewpack()?;
    let iout = binaries::run_cli(&rp_bin, &["inspect".to_string(), "--json".to_string(), pub2.zip_path.clone()])?;
    let iv = binaries::parse_json_output(&iout.stdout).ok_or_else(|| "cannot parse rebuilt zip inspect output".to_string())?;
    let mut rebuilt_files: Vec<String> = iv
        .get("manifest")
        .and_then(|m| m.get("files"))
        .and_then(|f| f.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|f| f.get("path").and_then(|p| p.as_str()).map(|s| s.to_string()))
                .collect()
        })
        .unwrap_or_default();
    rebuilt_files.sort();
    check!(*failed, rebuilt_files == original_files, "rebuilt zip contains exactly the manifest files list ({} files)", rebuilt_files.len());
    check!(
        *failed,
        rebuilt_files.iter().all(|p| !p.contains(".crewcompat") && !p.contains("steam_settings") && !p.contains("steamclient_loader") && !p.contains("ColdClientLoader")),
        "rebuilt zip contains no GBE-injected files"
    );
    check!(*failed, !rebuilt_files.is_empty(), "rebuilt zip is not empty");

    // ------------------------------------------------------- zip import --
    println!("-- zip import + sidecar --");
    let pkg_dir = root.join("pkg");
    fs::create_dir_all(&pkg_dir).map_err(|e| format!("pkg dir: {e}"))?;
    let dup_zip = pkg_dir.join("admin-game-copy.zip");
    fs::copy(&zip, &dup_zip).map_err(|e| format!("copy zip: {e}"))?;
    let wrong = "0".repeat(64);
    fs::write(format!("{}.sha256", dup_zip.display()), format!("{wrong}  admin-game-copy.zip\n"))
        .map_err(|e| format!("tampered sidecar: {e}"))?;
    let tampered = library::import_crewpack(dup_zip.to_string_lossy().as_ref(), Some(ACCOUNT));
    check!(*failed, tampered.is_err() && tampered.as_ref().unwrap_err().contains("SHA-256"), "tampered .sha256 sidecar is rejected");
    fs::remove_file(format!("{}.sha256", dup_zip.display())).ok();
    let dup = library::import_crewpack(dup_zip.to_string_lossy().as_ref(), Some(ACCOUNT));
    check!(*failed, dup.is_err() && dup.as_ref().unwrap_err().contains("已存在"), "importing an existing gameId is rejected");
    check!(*failed, library::import_crewpack("Z:\\missing\\x.zip", None).is_err(), "missing zip path errors");

    if let Some(extra) = env_opt("CREW_SELFTEST_ZIP") {
        let z = PathBuf::from(&extra);
        let res = library::import_crewpack(z.to_string_lossy().as_ref(), Some(ACCOUNT))?;
        println!("    zip import: {:?} warning={:?}", res.messages, res.warning);
        check!(*failed, res.game.manifest_ok, "extra zip import produced a valid game ({})", res.game.game_id);
        let rm = library::remove_game(&res.game.game_id);
        check!(*failed, rm.is_ok(), "extra zip game removed");
    }

    // ---------------------------------------------------------- drop paths --
    println!("-- drop path resolution --");
    let dir_target = library::resolve_drop_paths(vec![source.to_string_lossy().into_owned()])?.ok_or("dir drop not resolved")?;
    check!(*failed, dir_target.kind == "dir" && dir_target.path == source.to_string_lossy(), "directory drop -> dir");
    let zip_target = library::resolve_drop_paths(vec![zip.to_string_lossy().into_owned(), source.to_string_lossy().into_owned()])?.ok_or("zip drop not resolved")?;
    check!(*failed, zip_target.kind == "zip" && zip_target.path == zip.to_string_lossy(), "zip drop -> zip");
    let other = pkg_dir.join("note.txt");
    fs::write(&other, b"x").map_err(|e| format!("note: {e}"))?;
    let other_target = library::resolve_drop_paths(vec![other.to_string_lossy().into_owned()])?.ok_or("other drop not resolved")?;
    check!(*failed, other_target.kind == "other", "non-zip file -> other");
    check!(*failed, library::resolve_drop_paths(vec!["Z:\\nope\\nope".into()])?.is_none(), "unresolvable drop -> None");
    check!(*failed, library::open_install_subdir("bogus").is_err(), "open_install_subdir rejects unknown names");

    // ------------------------------------------------------------ cleanup --
    println!("-- cleanup --");
    let e = library::remove_game("missing-game");
    check!(*failed, e.is_err(), "removing a missing game errors");
    library::remove_game("admin-game")?;
    check!(*failed, !install.join("Games").join("admin-game").exists(), "admin-game removed");
    check!(*failed, library::list_games()?.len() == 1, "library has only selftest-game left");
    check!(*failed, library::remove_game("selftest-game").is_ok(), "selftest-game removed");
    check!(*failed, library::list_games()?.is_empty(), "library empty after cleanup");
    let _ = fs::remove_dir_all(root.join("pkg"));
    Ok(())
}
