import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  DESKTOP_ONLY_MESSAGE,
  DesktopOnlyError,
  desktop,
  invokeDesktop,
  isDesktop,
  subscribeDragDrop,
} from './bridge';

function stubTauri(invoke: (cmd: string, args?: Record<string, unknown>) => unknown, extra: Record<string, unknown> = {}) {
  const spy = vi.fn(invoke);
  vi.stubGlobal('window', { __TAURI__: { core: { invoke: spy }, ...extra } });
  return spy;
}

describe('bridge in a plain browser (no window.__TAURI__)', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('reports isDesktop() === false in node / plain web preview', () => {
    expect(isDesktop()).toBe(false);
  });

  it('invokeDesktop rejects with a clear Chinese "仅桌面客户端可用" DesktopOnlyError', async () => {
    const err = await invokeDesktop('library_list').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(DesktopOnlyError);
    expect((err as Error).message).toContain('仅桌面客户端可用');
    expect((err as Error).message).toBe(DESKTOP_ONLY_MESSAGE);
    expect((err as DesktopOnlyError).code).toBe('desktop_only');
  });

  it('every local desktop helper rejects with DesktopOnlyError instead of throwing synchronously', async () => {
    await expect(desktop.getSettings()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.saveSettings({ language: 'schinese', overlay: true })).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.getRuntimeConfig()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.authKeyStatus()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.authKeyGenerate()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.authKeySignChallenge('u', 'c', 'n')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.libraryList()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.importCrewpack('x.zip', 'Name')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.scanSourceDir('D:/src')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.resolveDropPaths(['x'])).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.adminAddGame({ sourceDir: 'D:/src', title: 'T', gameId: 'g', version: '1.0.0', exe: 'a.exe', appId: 480 })).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.adminPublishInfo('g', true)).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.syncGbeAccountName('Name')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.launchGame('g')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.generateKeypair()).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.vpnConnect('p')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.vpnReadConf('p')).rejects.toBeInstanceOf(DesktopOnlyError);
    await expect(desktop.pickFile()).rejects.toBeInstanceOf(DesktopOnlyError);
  });

  it('subscribeDragDrop is a no-op outside the desktop client', async () => {
    const onDrop = vi.fn();
    const unlisten = await subscribeDragDrop({ onDrop });
    expect(typeof unlisten).toBe('function');
    unlisten();
    expect(onDrop).not.toHaveBeenCalled();
  });
});

describe('bridge inside Tauri (window.__TAURI__.core.invoke)', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('detects the Tauri global', () => {
    stubTauri(() => Promise.resolve(null));
    expect(isDesktop()).toBe(true);
  });

  it('maps every v2 helper to the right command and camelCase argument names', async () => {
    const spy = stubTauri(() => Promise.resolve({}));
    const settings = { language: 'schinese', overlay: true };
    const sourceReq = {
      sourceDir: 'D:/src',
      title: 'T',
      gameId: 'test-game',
      version: '1.0.0',
      exe: 'Game.exe',
      appId: 480,
      accountName: 'Alice',
    };

    await desktop.getSettings();
    await desktop.saveSettings(settings);
    await desktop.getRuntimeConfig();
    await desktop.pickFile('选择 zip', ['zip']);
    await desktop.pickDirectory('选择目录');
    await desktop.authKeyStatus();
    await desktop.authKeyGenerate(true);
    await desktop.authKeyImport('PRIV=');
    await desktop.authKeySignChallenge('alice', 'cid-1', 'nonce-1');
    await desktop.libraryList();
    await desktop.importCrewpack('D:/packs/a.zip', 'Alice');
    await desktop.importSource(sourceReq);
    await desktop.removeGame('test-game');
    await desktop.openGameDir('test-game', 'game');
    await desktop.openInstallSubdir('dist');
    await desktop.scanSourceDir('D:/src');
    await desktop.resolveDropPaths(['D:/a.zip', 'D:/dir']);
    await desktop.adminAddGame(sourceReq);
    await desktop.adminPublishInfo('test-game', true);
    await desktop.syncGbeAccountName('Alice');
    await desktop.compatStatus('test-game');
    await desktop.compatInstall('test-game', { overlay: false, accountName: 'Alice' });
    await desktop.compatRepair('test-game');
    await desktop.compatVerify('test-game');
    await desktop.compatUninstall('test-game');
    await desktop.compatLaunchInfo('test-game');
    await desktop.launchGame('test-game', true);
    await desktop.runningGames();
    await desktop.generateKeypair();
    await desktop.getPrivateKey('PUB=');
    await desktop.writeVpnConfig('peer-1', 'PRIV=', 'cfg', true);
    await desktop.wireguardStatus('peer-1');
    await desktop.vpnConnect('peer-1');
    await desktop.vpnDisconnect('peer-1');
    await desktop.vpnRemoveConf('peer-1');
    await desktop.vpnReadConf('peer-1');

    const calls = spy.mock.calls as Array<[string, Record<string, unknown> | undefined]>;
    expect(calls.map((c) => c[0])).toEqual([
      'get_settings',
      'save_settings',
      'get_runtime_config',
      'dialog_pick_file',
      'dialog_pick_directory',
      'auth_key_status',
      'auth_key_generate',
      'auth_key_import',
      'auth_key_sign_challenge',
      'library_list',
      'library_import_crewpack',
      'library_import_source',
      'library_remove',
      'library_open_dir',
      'open_install_subdir',
      'scan_source_dir',
      'resolve_drop_paths',
      'admin_add_game',
      'admin_publish_info',
      'sync_gbe_account_name',
      'compat_status',
      'compat_install',
      'compat_repair',
      'compat_verify',
      'compat_uninstall',
      'compat_launch_info',
      'game_launch',
      'game_running',
      'vpn_generate_keypair',
      'vpn_get_private_key',
      'vpn_write_config',
      'vpn_wireguard_status',
      'vpn_connect',
      'vpn_disconnect',
      'vpn_remove_conf',
      'vpn_read_conf',
    ]);

    const args = (cmd: string) => calls.find((c) => c[0] === cmd)?.[1];
    expect(args('save_settings')).toEqual({ settings });
    expect(args('dialog_pick_file')).toEqual({ title: '选择 zip', extensions: ['zip'] });
    expect(args('dialog_pick_directory')).toEqual({ title: '选择目录' });
    expect(args('auth_key_generate')).toEqual({ force: true });
    expect(args('auth_key_import')).toEqual({ privateKey: 'PRIV=' });
    expect(args('auth_key_sign_challenge')).toEqual({ username: 'alice', challengeId: 'cid-1', nonce: 'nonce-1' });
    expect(args('library_import_crewpack')).toEqual({ zipPath: 'D:/packs/a.zip', accountName: 'Alice' });
    expect(args('library_import_source')).toEqual({ request: sourceReq });
    expect(args('library_remove')).toEqual({ gameId: 'test-game' });
    expect(args('library_open_dir')).toEqual({ gameId: 'test-game', sub: 'game' });
    expect(args('open_install_subdir')).toEqual({ sub: 'dist' });
    expect(args('scan_source_dir')).toEqual({ dir: 'D:/src' });
    expect(args('resolve_drop_paths')).toEqual({ paths: ['D:/a.zip', 'D:/dir'] });
    expect(args('admin_add_game')).toEqual({ request: sourceReq });
    expect(args('admin_publish_info')).toEqual({ gameId: 'test-game', rebuild: true });
    expect(args('sync_gbe_account_name')).toEqual({ name: 'Alice' });
    expect(args('compat_install')).toEqual({ gameId: 'test-game', options: { overlay: false, accountName: 'Alice' } });
    expect(args('compat_launch_info')).toEqual({ gameId: 'test-game' });
    expect(args('game_launch')).toEqual({ gameId: 'test-game', force: true });
    expect(args('vpn_get_private_key')).toEqual({ publicKey: 'PUB=' });
    expect(args('vpn_write_config')).toEqual({ peerId: 'peer-1', privateKey: 'PRIV=', configText: 'cfg', exportToDocuments: true });
    expect(args('vpn_wireguard_status')).toEqual({ peerId: 'peer-1' });
    expect(args('vpn_connect')).toEqual({ peerId: 'peer-1' });
    expect(args('vpn_read_conf')).toEqual({ peerId: 'peer-1' });
  });

  it('surfaces Rust Err(String) verbatim as Error.message', async () => {
    stubTauri(() => Promise.reject('找不到 crewpack.exe。请先构建该工具'));
    const err = await desktop.importCrewpack('x.zip').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(Error);
    expect((err as Error).message).toBe('找不到 crewpack.exe。请先构建该工具');
  });

  it('normalizes non-string rejection values', async () => {
    stubTauri(() => Promise.reject({ message: '对象形式的错误' }));
    await expect(invokeDesktop('compat_status', { gameId: 'x' })).rejects.toThrow('对象形式的错误');

    stubTauri(() => Promise.reject(undefined));
    await expect(invokeDesktop('compat_status', { gameId: 'x' })).rejects.toThrow('桌面命令执行失败');
  });

  it('falls back to the legacy __TAURI__.invoke shape', async () => {
    const spy = vi.fn(() => Promise.resolve('ok'));
    vi.stubGlobal('window', { __TAURI__: { invoke: spy } });
    await expect(invokeDesktop<string>('library_list')).resolves.toBe('ok');
    expect(spy).toHaveBeenCalledWith('library_list', {});
  });
});

describe('subscribeDragDrop (Tauri onDragDropEvent)', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('subscribes through webview.getCurrentWebview().onDragDropEvent and forwards enter/drop/leave', async () => {
    let handler: ((e: { payload?: { type?: string; paths?: string[] } }) => void | Promise<void>) | null = null;
    const unlistenSpy = vi.fn();
    const onDragDropEvent = vi.fn(async (cb: (e: { payload?: { type?: string; paths?: string[] } }) => void | Promise<void>) => {
      handler = cb;
      return unlistenSpy;
    });
    const invoke = vi.fn(() => Promise.resolve(null));
    vi.stubGlobal('window', { __TAURI__: { core: { invoke }, webview: { getCurrentWebview: () => ({ onDragDropEvent }) } } });

    const onEnter = vi.fn();
    const onDrop = vi.fn();
    const onLeave = vi.fn();
    const unlisten = await subscribeDragDrop({ onEnter, onDrop, onLeave });
    expect(onDragDropEvent).toHaveBeenCalledTimes(1);
    expect(handler).toBeTypeOf('function');

    await handler!({ payload: { type: 'enter', paths: ['D:/a.zip'] } });
    expect(onEnter).toHaveBeenCalledWith(['D:/a.zip']);
    await handler!({ payload: { type: 'over' } });
    expect(onDrop).not.toHaveBeenCalled();
    await handler!({ payload: { type: 'drop', paths: ['D:/a.zip'] } });
    expect(onDrop).toHaveBeenCalledWith(['D:/a.zip']);
    await handler!({ payload: { type: 'leave' } });
    expect(onLeave).toHaveBeenCalledTimes(1);
    // events without paths / payload are ignored gracefully
    await handler!({ payload: { type: 'drop' } });
    await handler!({});
    expect(onDrop).toHaveBeenCalledWith([]);

    unlisten();
    expect(unlistenSpy).toHaveBeenCalledTimes(1);
  });

  it('returns a no-op when the webview API is missing', async () => {
    vi.stubGlobal('window', { __TAURI__: { core: { invoke: vi.fn() }, webview: {} } });
    const onDrop = vi.fn();
    const unlisten = await subscribeDragDrop({ onDrop });
    expect(typeof unlisten).toBe('function');
  });
});
