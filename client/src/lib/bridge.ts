// Desktop bridge: every Tauri command goes through here.
//
// `tauri.conf.json` sets `app.withGlobalTauri = true`, so the webview exposes
// `window.__TAURI__` ({ core.invoke, event, webview, ... }). In a plain browser preview
// that global is missing and every local capability rejects with a clear Chinese
// DesktopOnlyError, while login / chat / catalog / VPN metadata keep working over HTTP.
import type {
  AdminAddGameRequest,
  AdminAddGameResult,
  AuthKeyInfo,
  AuthKeyStatus,
  CompatActionResult,
  CompatInstallOptions,
  CompatStatus,
  DropTarget,
  ImportOutcome,
  KeyPair,
  LaunchInfo,
  LaunchResult,
  LibraryGame,
  PublishInfo,
  RunningGame,
  RuntimeConfig,
  Settings,
  SignatureResult,
  SourceImportRequest,
  SourceScan,
  SyncAccountNameResult,
  VerifyResult,
  WireguardActionResult,
  WireguardStatus,
  WriteConfigResult,
} from '../types';

export const DESKTOP_ONLY_MESSAGE =
  '此功能仅桌面客户端可用：请在 Crew Platform 桌面客户端（Tauri）中运行。当前为浏览器预览模式，登录、聊天与清单查看仍可使用。';

export class DesktopOnlyError extends Error {
  readonly code = 'desktop_only';
  constructor(message = DESKTOP_ONLY_MESSAGE) {
    super(message);
    this.name = 'DesktopOnlyError';
  }
}

interface TauriInvokeGlobal {
  core?: { invoke?: (cmd: string, args?: Record<string, unknown>) => Promise<unknown> };
  invoke?: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>;
  webview?: {
    getCurrentWebview?: () => {
      onDragDropEvent?: (
        handler: (event: { payload?: DragDropPayload }) => void | Promise<void>,
      ) => Promise<() => void>;
    };
  };
}

export interface DragDropPayload {
  type: 'enter' | 'over' | 'drop' | 'leave' | string;
  paths?: string[];
  position?: { x: number; y: number };
}

function tauriGlobal(): TauriInvokeGlobal | null {
  if (typeof window === 'undefined') return null;
  const g = (window as unknown as { __TAURI__?: TauriInvokeGlobal }).__TAURI__;
  return g ?? null;
}

/** True when running inside the Tauri desktop client (window.__TAURI__ present). */
export function isDesktop(): boolean {
  return tauriGlobal() !== null;
}

function normalizeInvokeError(err: unknown): Error {
  if (err instanceof Error) return err;
  if (typeof err === 'string' && err.trim()) return new Error(err);
  if (err && typeof err === 'object') {
    const obj = err as { message?: unknown; error?: unknown };
    if (typeof obj.message === 'string' && obj.message.trim()) return new Error(obj.message);
    if (typeof obj.error === 'string' && obj.error.trim()) return new Error(obj.error);
  }
  return new Error('桌面命令执行失败（无错误详情）');
}

/** Invoke a Tauri command. Rejects with DesktopOnlyError outside the desktop client. */
export async function invokeDesktop<T>(cmd: string, args: Record<string, unknown> = {}): Promise<T> {
  const g = tauriGlobal();
  const invoke = g?.core?.invoke ?? g?.invoke;
  if (typeof invoke !== 'function') throw new DesktopOnlyError();
  try {
    return (await invoke(cmd, args)) as T;
  } catch (err) {
    throw normalizeInvokeError(err);
  }
}

export interface DragDropHandlers {
  onEnter?: (paths: string[]) => void;
  onLeave?: () => void;
  onDrop?: (paths: string[]) => void;
}

/**
 * Subscribe to Tauri's native drag-drop events (`onDragDropEvent` on the current webview,
 * which listens to tauri://drag-enter / drag-over / drag-drop / drag-leave).
 * Returns an unlisten function; a no-op outside the desktop client.
 */
export async function subscribeDragDrop(handlers: DragDropHandlers): Promise<() => void> {
  const g = tauriGlobal();
  const webview = g?.webview?.getCurrentWebview?.();
  if (!webview || typeof webview.onDragDropEvent !== 'function') return () => {};
  try {
    const unlisten = await webview.onDragDropEvent((event) => {
      const p = event?.payload;
      if (!p) return;
      if (p.type === 'enter') {
        handlers.onEnter?.(Array.isArray(p.paths) ? p.paths : []);
      } else if (p.type === 'drop') {
        handlers.onDrop?.(Array.isArray(p.paths) ? p.paths : []);
      } else if (p.type === 'leave') {
        handlers.onLeave?.();
      }
    });
    return typeof unlisten === 'function' ? unlisten : () => {};
  } catch {
    return () => {};
  }
}

/**
 * Typed wrappers around every Tauri command. JS argument names are camelCase and map to
 * Rust snake_case parameters; objects are serialized with camelCase field names.
 */
export const desktop = {
  // settings / runtime
  getSettings: () => invokeDesktop<Settings>('get_settings'),
  saveSettings: (settings: Settings) => invokeDesktop<Settings>('save_settings', { settings }),
  getRuntimeConfig: () => invokeDesktop<RuntimeConfig>('get_runtime_config'),

  // dialogs
  pickFile: (title?: string, extensions?: string[]) =>
    invokeDesktop<string | null>('dialog_pick_file', { title, extensions }),
  pickDirectory: (title?: string) => invokeDesktop<string | null>('dialog_pick_directory', { title }),

  // login keys
  authKeyStatus: () => invokeDesktop<AuthKeyStatus>('auth_key_status'),
  authKeyGenerate: (force?: boolean) => invokeDesktop<AuthKeyInfo>('auth_key_generate', { force }),
  authKeyImport: (privateKey: string) => invokeDesktop<AuthKeyInfo>('auth_key_import', { privateKey }),
  authKeySignChallenge: (username: string, challengeId: string, nonce: string) =>
    invokeDesktop<SignatureResult>('auth_key_sign_challenge', { username, challengeId, nonce }),

  // library
  libraryList: () => invokeDesktop<LibraryGame[]>('library_list'),
  importCrewpack: (zipPath: string, accountName?: string) =>
    invokeDesktop<ImportOutcome>('library_import_crewpack', { zipPath, accountName }),
  importSource: (request: SourceImportRequest) =>
    invokeDesktop<ImportOutcome>('library_import_source', { request }),
  removeGame: (gameId: string) => invokeDesktop<void>('library_remove', { gameId }),
  openGameDir: (gameId: string, sub?: string) => invokeDesktop<void>('library_open_dir', { gameId, sub }),
  openInstallSubdir: (sub: 'dist' | 'vpn' | 'data' | 'games') => invokeDesktop<void>('open_install_subdir', { sub }),
  scanSourceDir: (dir: string) => invokeDesktop<SourceScan>('scan_source_dir', { dir }),
  resolveDropPaths: (paths: string[]) => invokeDesktop<DropTarget | null>('resolve_drop_paths', { paths }),
  adminAddGame: (request: AdminAddGameRequest) =>
    invokeDesktop<AdminAddGameResult>('admin_add_game', { request }),
  adminPublishInfo: (gameId: string, rebuild?: boolean) =>
    invokeDesktop<PublishInfo>('admin_publish_info', { gameId, rebuild }),
  syncGbeAccountName: (name: string) =>
    invokeDesktop<SyncAccountNameResult>('sync_gbe_account_name', { name }),

  // GBE
  compatStatus: (gameId: string) => invokeDesktop<CompatStatus>('compat_status', { gameId }),
  compatInstall: (gameId: string, options?: CompatInstallOptions) =>
    invokeDesktop<CompatActionResult>('compat_install', { gameId, options }),
  compatRepair: (gameId: string) => invokeDesktop<CompatActionResult>('compat_repair', { gameId }),
  compatVerify: (gameId: string) => invokeDesktop<VerifyResult>('compat_verify', { gameId }),
  compatUninstall: (gameId: string) => invokeDesktop<CompatActionResult>('compat_uninstall', { gameId }),
  compatLaunchInfo: (gameId: string) => invokeDesktop<LaunchInfo>('compat_launch_info', { gameId }),

  // game
  launchGame: (gameId: string, force?: boolean) => invokeDesktop<LaunchResult>('game_launch', { gameId, force }),
  runningGames: () => invokeDesktop<RunningGame[]>('game_running'),

  // VPN
  generateKeypair: () => invokeDesktop<KeyPair>('vpn_generate_keypair'),
  getPrivateKey: (publicKey: string) => invokeDesktop<string | null>('vpn_get_private_key', { publicKey }),
  writeVpnConfig: (peerId: string, privateKey: string, configText: string, exportToDocuments = false) =>
    invokeDesktop<WriteConfigResult>('vpn_write_config', { peerId, privateKey, configText, exportToDocuments }),
  wireguardStatus: (peerId?: string) => invokeDesktop<WireguardStatus>('vpn_wireguard_status', { peerId }),
  vpnConnect: (peerId: string) => invokeDesktop<WireguardActionResult>('vpn_connect', { peerId }),
  vpnDisconnect: (peerId: string) => invokeDesktop<WireguardActionResult>('vpn_disconnect', { peerId }),
  vpnRemoveConf: (peerId: string) => invokeDesktop<boolean>('vpn_remove_conf', { peerId }),
  vpnReadConf: (peerId: string) => invokeDesktop<string | null>('vpn_read_conf', { peerId }),
};
