// Crew Platform desktop client — Tauri 2 entrypoint (v2, docs/CONTRACT.md §8.3).
//
// All local capabilities are exposed as Tauri commands and consumed by
// `src/lib/bridge.ts` through `window.__TAURI__.core.invoke` (withGlobalTauri).
// Signatures & behaviour are documented in client/README.md and
// client/src-tauri/README.md.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod auth;
mod binaries;
mod compat;
mod game;
mod library;
mod selftest;
mod settings;
mod vpn;

// ------------------------------------------------------------- settings ----

#[tauri::command(async)]
fn get_settings() -> Result<settings::Settings, String> {
    Ok(settings::load_settings())
}

#[tauri::command(async)]
fn save_settings(settings: settings::Settings) -> Result<settings::Settings, String> {
    settings::save_settings(settings)
}

/// Runtime overrides for local development (`CREW_SERVER_URL`); `serverUrl: null`
/// means "use the server URL compiled into the frontend".
#[tauri::command(async)]
fn get_runtime_config() -> Result<settings::RuntimeConfig, String> {
    Ok(settings::runtime_config())
}

// -------------------------------------------------------------- dialogs ----

#[tauri::command(async)]
fn dialog_pick_file(
    title: Option<String>,
    extensions: Option<Vec<String>>,
) -> Result<Option<String>, String> {
    library::pick_file(title, extensions)
}

#[tauri::command(async)]
fn dialog_pick_directory(title: Option<String>) -> Result<Option<String>, String> {
    library::pick_directory(title)
}

// ---------------------------------------------------------- login keys ----

#[tauri::command(async)]
fn auth_key_status() -> Result<auth::AuthKeyStatus, String> {
    auth::status()
}

#[tauri::command(async)]
fn auth_key_generate(force: Option<bool>) -> Result<auth::AuthKeyInfo, String> {
    auth::generate(force.unwrap_or(false))
}

#[tauri::command(async)]
fn auth_key_import(private_key: String) -> Result<auth::AuthKeyInfo, String> {
    auth::import(&private_key)
}

#[tauri::command(async)]
fn auth_key_sign_challenge(
    username: String,
    challenge_id: String,
    nonce: String,
) -> Result<auth::SignatureResult, String> {
    auth::sign_challenge(&username, &challenge_id, &nonce)
}

// -------------------------------------------------------------- library ----

#[tauri::command(async)]
fn library_list() -> Result<Vec<library::LibraryGame>, String> {
    library::list_games()
}

#[tauri::command(async)]
fn library_import_crewpack(
    zip_path: String,
    account_name: Option<String>,
) -> Result<library::ImportOutcome, String> {
    library::import_crewpack(&zip_path, account_name.as_deref())
}

#[tauri::command(async)]
fn library_import_source(
    request: library::SourceImportRequest,
) -> Result<library::ImportOutcome, String> {
    library::import_source(request)
}

#[tauri::command(async)]
fn library_remove(game_id: String) -> Result<(), String> {
    library::remove_game(&game_id)
}

#[tauri::command(async)]
fn library_open_dir(game_id: String, sub: Option<String>) -> Result<(), String> {
    library::open_dir(&game_id, sub.as_deref())
}

#[tauri::command(async)]
fn open_install_subdir(sub: String) -> Result<(), String> {
    library::open_install_subdir(&sub)
}

#[tauri::command(async)]
fn scan_source_dir(dir: String) -> Result<library::SourceScan, String> {
    library::scan_source_dir(&dir)
}

#[tauri::command(async)]
fn resolve_drop_paths(paths: Vec<String>) -> Result<Option<library::DropTarget>, String> {
    library::resolve_drop_paths(paths)
}

#[tauri::command(async)]
fn admin_add_game(
    request: library::AdminAddGameRequest,
) -> Result<library::AdminAddGameResult, String> {
    library::admin_add_game(request)
}

#[tauri::command(async)]
fn admin_publish_info(
    game_id: String,
    rebuild: Option<bool>,
) -> Result<library::PublishInfo, String> {
    library::admin_publish_info(&game_id, rebuild.unwrap_or(false))
}

/// Rewrite the GBE account name of every installed game (display-name change).
#[tauri::command(async)]
fn sync_gbe_account_name(name: String) -> Result<compat::SyncAccountResult, String> {
    compat::sync_gbe_account_name(&name)
}

// --------------------------------------------------------------- compat ----

#[tauri::command(async)]
fn compat_status(game_id: String) -> Result<compat::CompatStatus, String> {
    compat::compat_status(&game_id)
}

#[tauri::command(async)]
fn compat_install(
    game_id: String,
    options: Option<compat::CompatOptions>,
) -> Result<compat::CompatActionResult, String> {
    compat::compat_install(&game_id, options)
}

#[tauri::command(async)]
fn compat_repair(game_id: String) -> Result<compat::CompatActionResult, String> {
    compat::compat_repair(&game_id)
}

#[tauri::command(async)]
fn compat_verify(game_id: String) -> Result<compat::VerifyResult, String> {
    compat::compat_verify(&game_id)
}

#[tauri::command(async)]
fn compat_uninstall(game_id: String) -> Result<compat::CompatActionResult, String> {
    compat::compat_uninstall(&game_id)
}

#[tauri::command(async)]
fn compat_launch_info(game_id: String) -> Result<compat::LaunchInfo, String> {
    compat::launch_info(&game_id)
}

// ----------------------------------------------------------------- game ----

#[tauri::command(async)]
fn game_launch(game_id: String, force: Option<bool>) -> Result<game::LaunchResult, String> {
    game::launch(&game_id, force.unwrap_or(false))
}

#[tauri::command(async)]
fn game_running() -> Result<Vec<game::RunningGame>, String> {
    Ok(game::running_games())
}

// ------------------------------------------------------------------ vpn ----

#[tauri::command(async)]
fn vpn_generate_keypair() -> Result<vpn::KeyPair, String> {
    vpn::generate_keypair()
}

#[tauri::command(async)]
fn vpn_get_private_key(public_key: String) -> Result<Option<String>, String> {
    vpn::get_private_key(&public_key)
}

#[tauri::command(async)]
fn vpn_write_config(
    peer_id: String,
    private_key: String,
    config_text: String,
    export_to_documents: Option<bool>,
) -> Result<vpn::WriteConfigResult, String> {
    vpn::write_config(
        &peer_id,
        &private_key,
        &config_text,
        export_to_documents.unwrap_or(false),
    )
}

#[tauri::command(async)]
fn vpn_wireguard_status(peer_id: Option<String>) -> Result<vpn::WireguardStatus, String> {
    vpn::wireguard_status(peer_id.as_deref())
}

#[tauri::command(async)]
fn vpn_connect(peer_id: String) -> Result<vpn::WireguardActionResult, String> {
    vpn::connect(&peer_id)
}

#[tauri::command(async)]
fn vpn_disconnect(peer_id: String) -> Result<vpn::WireguardActionResult, String> {
    vpn::disconnect(&peer_id)
}

#[tauri::command(async)]
fn vpn_remove_conf(peer_id: String) -> Result<bool, String> {
    vpn::remove_conf(&peer_id)
}

#[tauri::command(async)]
fn vpn_read_conf(peer_id: String) -> Result<Option<String>, String> {
    vpn::read_conf(&peer_id)
}

fn main() {
    // Headless self-test hook (see src/selftest.rs and client/README.md). Never active in normal use.
    if std::env::var("CREW_CLIENT_SELFTEST").map(|v| v == "1").unwrap_or(false) {
        std::process::exit(selftest::run());
    }
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![
            get_settings,
            save_settings,
            get_runtime_config,
            dialog_pick_file,
            dialog_pick_directory,
            auth_key_status,
            auth_key_generate,
            auth_key_import,
            auth_key_sign_challenge,
            library_list,
            library_import_crewpack,
            library_import_source,
            library_remove,
            library_open_dir,
            open_install_subdir,
            scan_source_dir,
            resolve_drop_paths,
            admin_add_game,
            admin_publish_info,
            sync_gbe_account_name,
            compat_status,
            compat_install,
            compat_repair,
            compat_verify,
            compat_uninstall,
            compat_launch_info,
            game_launch,
            game_running,
            vpn_generate_keypair,
            vpn_get_private_key,
            vpn_write_config,
            vpn_wireguard_status,
            vpn_connect,
            vpn_disconnect,
            vpn_remove_conf,
            vpn_read_conf
        ])
        .run(tauri::generate_context!())
        .expect("运行 Crew Platform 客户端失败");
}
