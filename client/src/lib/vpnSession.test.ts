import { describe, expect, it, vi } from 'vitest';
import {
  runningGameIds,
  settleExitedGames,
  startGameIgnoringVpn,
  startGameWithVpn,
  type GameVpnSession,
  type LaunchVpnDeps,
  type SettleDeps,
} from './vpnSession';

function orderedDeps(overrides: Partial<LaunchVpnDeps> = {}) {
  const order: string[] = [];
  const deps = {
    status: vi.fn(async () => {
      order.push('status');
      return { connected: false, peerId: null };
    }),
    prepareAndConnect: vi.fn(async () => {
      order.push('prepare');
      return { peerId: 'peer-auto' };
    }),
    launchGame: vi.fn(async () => {
      order.push('launch');
      return { pid: 4321 };
    }),
    disconnect: vi.fn(async () => {
      order.push('disconnect');
    }),
    ...overrides,
  };
  return { deps, order };
}

describe('startGameWithVpn — click on 启动 (contract §8.6)', () => {
  it('已连接（手动）→ 不重连，直接启动，autoStarted=false', async () => {
    const { deps, order } = orderedDeps({
      status: vi.fn(async () => ({ connected: true, peerId: 'peer-manual' })),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out.kind).toBe('launched');
    if (out.kind !== 'launched') return;
    expect(out.result).toEqual({ autoStarted: false, peerId: 'peer-manual', preConnected: true, pid: 4321 });
    expect(deps.prepareAndConnect).not.toHaveBeenCalled();
    expect(deps.disconnect).not.toHaveBeenCalled();
    expect(order).toEqual(['launch']);
  });

  it('未连接 → 自动准备并连接成功 → 启动，autoStarted=true，顺序为 status→prepare→launch', async () => {
    const { deps, order } = orderedDeps();
    const out = await startGameWithVpn('demo', deps);
    expect(out.kind).toBe('launched');
    if (out.kind !== 'launched') return;
    expect(out.result).toEqual({ autoStarted: true, peerId: 'peer-auto', preConnected: false, pid: 4321 });
    expect(order).toEqual(['status', 'prepare', 'launch']);
    expect(deps.disconnect).not.toHaveBeenCalled();
  });

  it('连接失败 → 返回 vpn_failed（不启动、不自动重试），可交给用户选择「仍然启动 / 取消」', async () => {
    const { deps } = orderedDeps({
      prepareAndConnect: vi.fn(async () => {
        throw new Error('vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out).toEqual({
      kind: 'vpn_failed',
      error: 'vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。',
    });
    expect(deps.prepareAndConnect).toHaveBeenCalledTimes(1);
    expect(deps.launchGame).not.toHaveBeenCalled();
    expect(deps.disconnect).not.toHaveBeenCalled();
  });

  it('连接失败后选「仍然启动」→ 不碰 VPN 直接启动，autoStarted=false（取消则什么都不发生）', async () => {
    const launch = vi.fn(async () => ({ pid: 77 }));
    const out = await startGameIgnoringVpn('demo', launch);
    expect(out).toEqual({ ok: true, pid: 77, autoStarted: false });
    expect(launch).toHaveBeenCalledWith('demo');
    expect(launch).toHaveBeenCalledTimes(1);
  });

  it('「仍然启动」自身启动失败 → 返回错误', async () => {
    const launch = vi.fn(async () => {
      throw new Error('找不到启动程序：x.exe');
    });
    await expect(startGameIgnoringVpn('demo', launch)).resolves.toEqual({ ok: false, error: '找不到启动程序：x.exe' });
  });

  it('game_launch 失败且 VPN 是本次自动连的 → 回滚断开 VPN 并报告启动错误', async () => {
    const { deps, order } = orderedDeps({
      launchGame: vi.fn(async () => {
        order.push('launch');
        throw new Error('启动进程失败（x.exe）：拒绝访问');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out).toEqual({ kind: 'launch_failed', error: '启动进程失败（x.exe）：拒绝访问', autoStarted: true });
    expect(deps.disconnect).toHaveBeenCalledWith('peer-auto');
    expect(order).toEqual(['status', 'prepare', 'launch', 'disconnect']);
  });

  it('回滚断开自身失败也不掩盖启动错误', async () => {
    const { deps } = orderedDeps({
      launchGame: vi.fn(async () => {
        throw new Error('boom');
      }),
      disconnect: vi.fn(async () => {
        throw new Error('vpn_disconnect_failed: x');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out).toEqual({ kind: 'launch_failed', error: 'boom', autoStarted: true });
  });

  it('已连接但启动失败 → 不碰手动连接（不调用 disconnect）', async () => {
    const { deps } = orderedDeps({
      status: vi.fn(async () => ({ connected: true, peerId: 'peer-manual' })),
      launchGame: vi.fn(async () => {
        throw new Error('game already running');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out).toEqual({ kind: 'launch_failed', error: 'game already running', autoStarted: false });
    expect(deps.disconnect).not.toHaveBeenCalled();
    expect(deps.prepareAndConnect).not.toHaveBeenCalled();
  });

  it('status 查询失败时按未连接处理，仍会自动连 VPN', async () => {
    const { deps } = orderedDeps({
      status: vi.fn(async () => {
        throw new Error('status unavailable');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out.kind).toBe('launched');
    if (out.kind === 'launched') expect(out.result.autoStarted).toBe(true);
    expect(deps.prepareAndConnect).toHaveBeenCalledTimes(1);
  });

  it('手动断开后再次启动 → 状态为未连接，重新自动连接（每次点击最多连一次）', async () => {
    // 1st click: manually connected (autoStarted=false) → launch.
    const launch = vi.fn(async () => ({ pid: 1 }));
    const prepare = vi.fn(async () => ({ peerId: 'peer-auto' }));
    const disconnect = vi.fn(async () => undefined);
    const first = await startGameWithVpn('demo', {
      status: async () => ({ connected: true, peerId: 'peer-manual' }),
      prepareAndConnect: prepare,
      launchGame: launch,
      disconnect,
    });
    expect(first.kind).toBe('launched');
    if (first.kind === 'launched') expect(first.result.autoStarted).toBe(false);
    expect(prepare).not.toHaveBeenCalled();

    // The user disconnects on the VPN page; the next click sees "not connected".
    const second = await startGameWithVpn('demo', {
      status: async () => ({ connected: false, peerId: null }),
      prepareAndConnect: prepare,
      launchGame: launch,
      disconnect,
    });
    expect(second.kind).toBe('launched');
    if (second.kind === 'launched') {
      expect(second.result.autoStarted).toBe(true);
      expect(second.result.preConnected).toBe(false);
      expect(second.result.peerId).toBe('peer-auto');
    }
    expect(prepare).toHaveBeenCalledTimes(1);
    expect(launch).toHaveBeenCalledTimes(2);
    expect(disconnect).not.toHaveBeenCalled();
  });

  it('连接已成功但 prepare 在返回前抛错（例如 connect 返回未运行）→ vpn_failed，不启动', async () => {
    const { deps } = orderedDeps({
      prepareAndConnect: vi.fn(async () => {
        throw new Error('vpn_connect_failed: 未能启动 VPN 隧道 peer-x');
      }),
    });
    const out = await startGameWithVpn('demo', deps);
    expect(out).toEqual({ kind: 'vpn_failed', error: 'vpn_connect_failed: 未能启动 VPN 隧道 peer-x' });
    expect(deps.launchGame).not.toHaveBeenCalled();
  });
});

describe('settleExitedGames — 游戏退出后的 VPN 处置', () => {
  function sessions(): GameVpnSession[] {
    return [
      { gameId: 'auto-game', peerId: 'peer-auto', autoStarted: true },
      { gameId: 'manual-game', peerId: 'peer-manual', autoStarted: false },
    ];
  }

  function deps(overrides: Partial<SettleDeps> = {}) {
    return {
      disconnect: vi.fn(async () => undefined),
      ...overrides,
    };
  }

  it('自动连的游戏退出 → 自动断开 VPN；仍在运行的手动连接游戏原样保留', async () => {
    const d = deps();
    const running = runningGameIds([{ gameId: 'manual-game' }]);
    const res = await settleExitedGames(sessions(), running, d);
    expect(d.disconnect).toHaveBeenCalledTimes(1);
    expect(d.disconnect).toHaveBeenCalledWith('peer-auto');
    expect(res.events).toEqual([{ gameId: 'auto-game', peerId: 'peer-auto', action: 'disconnected' }]);
    expect(res.remaining).toEqual([{ gameId: 'manual-game', peerId: 'peer-manual', autoStarted: false }]);
  });

  it('手动连接的游戏退出 → 保持连接（不调用 disconnect，事件为 kept_manual）', async () => {
    const d = deps();
    const res = await settleExitedGames([{ gameId: 'manual-game', peerId: 'peer-manual', autoStarted: false }], new Set(), d);
    expect(d.disconnect).not.toHaveBeenCalled();
    expect(res.events).toEqual([{ gameId: 'manual-game', peerId: 'peer-manual', action: 'kept_manual' }]);
    expect(res.remaining).toEqual([]);
  });

  it('两个游戏都在运行 → 不下发断开，两个会话都保留', async () => {
    const d = deps();
    const res = await settleExitedGames(sessions(), runningGameIds([{ gameId: 'auto-game' }, { gameId: 'manual-game' }]), d);
    expect(d.disconnect).not.toHaveBeenCalled();
    expect(res.events).toEqual([]);
    expect(res.remaining).toHaveLength(2);
  });

  it('自动连的游戏退出且隧道已被手动断开 → 不再调用 disconnect，事件为 already_disconnected', async () => {
    const d = deps({ isTunnelActive: vi.fn(async () => false) });
    const res = await settleExitedGames([{ gameId: 'auto-game', peerId: 'peer-auto', autoStarted: true }], new Set(), d);
    expect(d.disconnect).not.toHaveBeenCalled();
    expect(d.isTunnelActive).toHaveBeenCalledWith('peer-auto');
    expect(res.events).toEqual([{ gameId: 'auto-game', peerId: 'peer-auto', action: 'already_disconnected' }]);
    expect(res.remaining).toEqual([]);
  });

  it('自动断开失败 → 事件为 disconnect_failed 并带错误，会话不残留（不无限重试）', async () => {
    const d = deps({
      disconnect: vi.fn(async () => {
        throw new Error('vpn_elevation_cancelled: 已取消管理员授权（UAC）');
      }),
    });
    const res = await settleExitedGames([{ gameId: 'auto-game', peerId: 'peer-auto', autoStarted: true }], new Set(), d);
    expect(res.events).toEqual([
      { gameId: 'auto-game', peerId: 'peer-auto', action: 'disconnect_failed', error: 'vpn_elevation_cancelled: 已取消管理员授权（UAC）' },
    ]);
    expect(res.remaining).toEqual([]);
  });

  it('手动连接即使隧道被手动断开也只结束会话，绝不调用 disconnect', async () => {
    const d = deps({ isTunnelActive: vi.fn(async () => false) });
    const res = await settleExitedGames([{ gameId: 'manual-game', peerId: 'peer-manual', autoStarted: false }], new Set(), d);
    expect(d.disconnect).not.toHaveBeenCalled();
    expect(d.isTunnelActive).not.toHaveBeenCalled();
    expect(res.events).toEqual([{ gameId: 'manual-game', peerId: 'peer-manual', action: 'kept_manual' }]);
  });

  it('多条会话按顺序串行处理：已退出的自动断开，仍在运行的原样保留', async () => {
    const d: SettleDeps = { disconnect: vi.fn(async () => undefined) };
    const list: GameVpnSession[] = [
      { gameId: 'a', peerId: 'peer-a', autoStarted: true },
      { gameId: 'b', peerId: 'peer-b', autoStarted: true },
      { gameId: 'c', peerId: null, autoStarted: true },
    ];
    const res = await settleExitedGames(list, new Set(['b']), d);
    expect(res.remaining).toEqual([{ gameId: 'b', peerId: 'peer-b', autoStarted: true }]);
    expect(res.events.map((e) => [e.gameId, e.action])).toEqual([
      ['a', 'disconnected'],
      ['c', 'kept_manual'],
    ]);
    expect(d.disconnect).toHaveBeenCalledTimes(1);
    expect(d.disconnect).toHaveBeenCalledWith('peer-a');
  });
});
