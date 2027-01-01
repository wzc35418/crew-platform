import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { desktop } from './bridge';
import { ensureVpnConnected, findConnectedPeer, friendlyVpnError } from './vpnFlow';
import type { CrewApi } from './api';
import type { VpnInfo, VpnServerInfo } from '../types';

vi.mock('./bridge', () => ({
  desktop: {
    wireguardStatus: vi.fn(),
    getPrivateKey: vi.fn(),
    generateKeypair: vi.fn(),
    writeVpnConfig: vi.fn(),
    vpnConnect: vi.fn(),
  },
}));

const d = vi.mocked(desktop);

function vpnInfo(partial: Partial<VpnInfo> = {}): VpnInfo {
  const server: VpnServerInfo = {
    endpoint: '106.54.223.171:51820',
    publicKey: 'SERVERPUB',
    dns: '10.66.0.1',
    subnet: '10.66.0.0/24',
    serverAddress: '10.66.0.1',
  };
  return { enabled: true, server, peers: [], ...partial } as VpnInfo;
}

function fakeApi(info: VpnInfo, overrides: Partial<CrewApi> = {}) {
  return {
    vpnInfo: vi.fn(async () => info),
    registerVpnPeer: vi.fn(async (_pub: string, label: string) => ({
      id: 'peer-new',
      publicKey: 'NEWPUB',
      label,
      allowedIp: '10.66.0.9',
      address: '10.66.0.9/32',
      enabled: true,
      revoked: false,
      createdAt: 't',
    })),
    vpnConfig: vi.fn(async (peerId: string) => `[Interface]\n# ${peerId}\nPrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY\n`),
    ...overrides,
  } as unknown as CrewApi;
}

const peer = (id: string, extra: Record<string, unknown> = {}) =>
  ({
    id,
    publicKey: `PUB-${id}`,
    label: 'Crew Platform (Alice)',
    allowedIp: '10.66.0.3',
    address: '10.66.0.3/32',
    enabled: true,
    revoked: false,
    createdAt: 't',
    ...extra,
  }) as never;

const wgStatus = (extra: Record<string, unknown> = {}) =>
  ({
    installed: true,
    exePath: 'C:/app/wireguard/wireguard.exe',
    source: 'bundled',
    tunnelName: null,
    tunnelActive: false,
    serviceExists: false,
    message: 'VPN 未连接',
    ...extra,
  }) as never;

beforeEach(() => {
  vi.clearAllMocks();
  d.getPrivateKey.mockResolvedValue(null);
  d.generateKeypair.mockResolvedValue({ privateKey: 'NEWPRIV', publicKey: 'NEWPUB' });
  d.writeVpnConfig.mockResolvedValue({ libraryPath: 'vpn/peer-new.conf', exportPath: null, warnings: [] });
  d.vpnConnect.mockResolvedValue({ message: 'VPN 已连接', raw: '', tunnelActive: true });
  d.wireguardStatus.mockResolvedValue(wgStatus());
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('findConnectedPeer', () => {
  it('ignores disabled and revoked peers and finds the active one', async () => {
    const info = vpnInfo({
      peers: [peer('p-disabled', { enabled: false }), peer('p-revoked', { revoked: true }), peer('p-on')],
    });
    const api = fakeApi(info);
    d.wireguardStatus.mockImplementation(async (peerId?: string) => wgStatus({ tunnelActive: peerId === 'p-on' }));
    const found = await findConnectedPeer(api);
    expect(found?.peerId).toBe('p-on');
    expect(d.wireguardStatus.mock.calls.map((c) => c[0])).toEqual(['p-on']);
  });

  it('returns null when no tunnel is active or VPN is disabled on the server', async () => {
    const api = fakeApi(vpnInfo({ peers: [peer('p1')] }));
    expect(await findConnectedPeer(api)).toBeNull();
    expect(d.wireguardStatus).toHaveBeenCalledWith('p1');

    vi.clearAllMocks();
    const disabled = fakeApi(vpnInfo({ enabled: false, peers: [peer('p1')] }));
    expect(await findConnectedPeer(disabled)).toBeNull();
    expect(d.wireguardStatus).not.toHaveBeenCalled();
  });

  it('a status error for one peer does not hide another active tunnel', async () => {
    const api = fakeApi(vpnInfo({ peers: [peer('p1'), peer('p2')] }));
    d.wireguardStatus.mockImplementation(async (peerId?: string) => {
      if (peerId === 'p1') throw new Error('sc failed');
      return wgStatus({ tunnelActive: peerId === 'p2' });
    });
    const found = await findConnectedPeer(api);
    expect(found?.peerId).toBe('p2');
  });
});

describe('ensureVpnConnected (built-in WireGuard, auto preparation)', () => {
  it('reuses an active peer whose private key is local: no new keypair, no new peer', async () => {
    const api = fakeApi(vpnInfo({ peers: [peer('p1'), peer('p2')] }));
    d.getPrivateKey.mockImplementation(async (pub: string) => (pub === 'PUB-p2' ? 'PRIV-p2' : null));
    d.writeVpnConfig.mockResolvedValue({
      libraryPath: 'C:/app/vpn/p2.conf',
      exportPath: null,
      warnings: ['配置中仍包含 REPLACE_WITH_SERVER_PUBLIC_KEY'],
    });
    const onWarnings = vi.fn();
    const out = await ensureVpnConnected(api, { label: 'Crew Platform (Alice)', onWarnings });
    expect(out).toEqual({ peerId: 'p2', warnings: ['配置中仍包含 REPLACE_WITH_SERVER_PUBLIC_KEY'] });
    expect(d.getPrivateKey.mock.calls.map((c) => c[0])).toEqual(['PUB-p1', 'PUB-p2']);
    expect(d.generateKeypair).not.toHaveBeenCalled();
    expect(api.registerVpnPeer).not.toHaveBeenCalled();
    expect(api.vpnConfig).toHaveBeenCalledWith('p2');
    expect(d.writeVpnConfig).toHaveBeenCalledWith('p2', 'PRIV-p2', expect.stringContaining('REPLACE_WITH_CLIENT_PRIVATE_KEY'), false);
    expect(d.vpnConnect).toHaveBeenCalledWith('p2');
    expect(onWarnings).toHaveBeenCalledWith(['配置中仍包含 REPLACE_WITH_SERVER_PUBLIC_KEY']);
  });

  it('no reusable peer: generates a keypair, registers a peer with the display-name label, then config → connect', async () => {
    const api = fakeApi(vpnInfo({ peers: [] }));
    const order: string[] = [];
    d.generateKeypair.mockImplementation(async () => {
      order.push('keygen');
      return { privateKey: 'NEWPRIV', publicKey: 'NEWPUB' };
    });
    (api.registerVpnPeer as ReturnType<typeof vi.fn>).mockImplementation(async () => {
      order.push('register');
      return { id: 'peer-new', publicKey: 'NEWPUB', label: 'Crew Platform (Alice)', allowedIp: '10.66.0.9', address: '10.66.0.9/32', enabled: true, revoked: false, createdAt: 't' };
    });
    (api.vpnConfig as ReturnType<typeof vi.fn>).mockImplementation(async () => {
      order.push('config');
      return 'cfg';
    });
    d.writeVpnConfig.mockImplementation(async () => {
      order.push('write');
      return { libraryPath: 'vpn/peer-new.conf', exportPath: null, warnings: [] };
    });
    d.vpnConnect.mockImplementation(async () => {
      order.push('connect');
      return { message: 'VPN 已连接（隧道 peer-new）。', raw: '', tunnelActive: true };
    });
    const out = await ensureVpnConnected(api, { label: 'Crew Platform (Alice)' });
    expect(out).toEqual({ peerId: 'peer-new', warnings: [] });
    expect(api.registerVpnPeer).toHaveBeenCalledWith('NEWPUB', 'Crew Platform (Alice)');
    expect(d.writeVpnConfig).toHaveBeenCalledWith('peer-new', 'NEWPRIV', 'cfg', false);
    expect(d.vpnConnect).toHaveBeenCalledWith('peer-new');
    expect(order).toEqual(['keygen', 'register', 'config', 'write', 'connect']);
  });

  it('skips revoked/disabled peers when looking for a reusable key', async () => {
    const api = fakeApi(vpnInfo({ peers: [peer('p-revoked', { revoked: true }), peer('p-off', { enabled: false })] }));
    await ensureVpnConnected(api, { label: 'L' });
    expect(d.getPrivateKey).not.toHaveBeenCalled();
    expect(d.generateKeypair).toHaveBeenCalledTimes(1);
    expect(api.registerVpnPeer).toHaveBeenCalledWith('NEWPUB', 'L');
  });

  it('server VPN disabled → rejects with a clear Chinese error before touching the desktop', async () => {
    const api = fakeApi(vpnInfo({ enabled: false }));
    await expect(ensureVpnConnected(api, { label: 'L' })).rejects.toThrow('服务器未启用 VPN');
    expect(d.generateKeypair).not.toHaveBeenCalled();
    expect(d.vpnConnect).not.toHaveBeenCalled();
  });

  it('propagates connect failures verbatim (UAC cancelled / connect failed) and does not swallow them', async () => {
    const api = fakeApi(vpnInfo({ peers: [] }));
    d.vpnConnect.mockRejectedValue(new Error('vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。'));
    await expect(ensureVpnConnected(api, { label: 'L' })).rejects.toThrow('vpn_elevation_cancelled');
    d.vpnConnect.mockRejectedValue(new Error('vpn_connect_failed: 未能启动 VPN 隧道 peer-new'));
    await expect(ensureVpnConnected(api, { label: 'L' })).rejects.toThrow('vpn_connect_failed');
  });

  it('a connect result that is not active is treated as a failure (never "connected")', async () => {
    const api = fakeApi(vpnInfo({ peers: [] }));
    d.vpnConnect.mockResolvedValue({ message: '隧道服务已安装但未运行', raw: '', tunnelActive: false });
    await expect(ensureVpnConnected(api, { label: 'L' })).rejects.toThrow('隧道服务已安装但未运行');
  });

  it('propagates config fetch / write errors', async () => {
    const api = fakeApi(vpnInfo({ peers: [] }), {
      vpnConfig: vi.fn(async () => {
        throw new Error('VPN peer 不存在或已撤销');
      }),
    });
    await expect(ensureVpnConnected(api, { label: 'L' })).rejects.toThrow('VPN peer 不存在或已撤销');
    expect(d.writeVpnConfig).not.toHaveBeenCalled();
    expect(d.vpnConnect).not.toHaveBeenCalled();
  });
});

describe('friendlyVpnError (display helper)', () => {
  it('strips the machine code prefix and keeps the Chinese explanation', () => {
    expect(friendlyVpnError(new Error('vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。'))).toBe(
      '已取消管理员授权（UAC），VPN 操作未完成。',
    );
    expect(friendlyVpnError('vpn_connect_failed: 未能启动 VPN 隧道 p1（WireGuard 退出码 1）。')).toBe(
      '未能启动 VPN 隧道 p1（WireGuard 退出码 1）。',
    );
    expect(friendlyVpnError('vpn_disconnect_failed: 未能移除 VPN 隧道服务 WireGuardTunnel$p1')).toBe(
      '未能移除 VPN 隧道服务 WireGuardTunnel$p1',
    );
    expect(friendlyVpnError('vpn_elevation_failed: 管理员授权执行 WireGuard 失败')).toBe(
      '管理员授权执行 WireGuard 失败',
    );
    // v3.1: WireGuardManager auto-install errors (clean Windows first connect)
    expect(
      friendlyVpnError(
        'vpn_manager_install_failed: 未能启动 WireGuard 管理器服务（WireGuardManager，退出码 1）。VPN 未连接。若系统弹出 WireGuard 提示请先关闭，再以管理员身份运行客户端后重试。',
      ),
    ).toBe(
      '未能启动 WireGuard 管理器服务（WireGuardManager，退出码 1）。VPN 未连接。若系统弹出 WireGuard 提示请先关闭，再以管理员身份运行客户端后重试。',
    );
    expect(
      friendlyVpnError('vpn_manager_missing: 未找到正在运行的 WireGuard 管理器服务（WireGuardManager），无法断开隧道 p1。'),
    ).toBe('未找到正在运行的 WireGuard 管理器服务（WireGuardManager），无法断开隧道 p1。');
  });

  it('falls back to a readable default for an empty cancelled error and passes unknown errors through', () => {
    expect(friendlyVpnError('vpn_elevation_cancelled:')).toContain('已取消管理员授权（UAC）');
    expect(friendlyVpnError('服务器未启用 VPN')).toBe('服务器未启用 VPN');
    expect(friendlyVpnError(new Error('内置 WireGuard 组件缺失（客户端包不完整）。'))).toContain('内置 WireGuard 组件缺失');
    expect(friendlyVpnError('')).toBe('未知错误');
  });
});
