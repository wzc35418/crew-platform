// "Start game → auto VPN" state machine (v3, contract §8.6) and exit settling.
// Pure logic with injected bridge dependencies so every branch is unit-testable (vitest).
//
// Rules:
//   - already connected (manual)      → launch, autoStarted = false (never reconnect)
//   - not connected                    → prepare + connect → launch, autoStarted = true
//   - VPN failed                       → caller shows "仍然启动 / 取消"; nothing is launched here
//   - game_launch fails after auto VPN → roll back (disconnect) and report the error
//   - game exited: autoStarted         → disconnect + "游戏已退出，VPN 已断开"
//                  manual connection   → keep the tunnel untouched
//   - manual disconnect while playing  → next start auto-connects again (status() is false)

export interface VpnPeerState {
  /** Is a tunnel for one of our peers currently running? */
  connected: boolean;
  /** The running peer id, when known. */
  peerId: string | null;
}

export interface LaunchVpnDeps {
  /** Current VPN tunnel state (never throws for the caller's purposes; must resolve). */
  status(): Promise<VpnPeerState>;
  /** Full preparation + connect (reuse/generate key → register peer → config → write → connect). */
  prepareAndConnect(): Promise<{ peerId: string }>;
  /** Start the game (desktop `game_launch`). Rejects with the Rust error. */
  launchGame(gameId: string): Promise<{ pid: number }>;
  /** Disconnect a tunnel (`vpn_disconnect`). */
  disconnect(peerId: string): Promise<void>;
}

export interface LaunchWithVpnResult {
  /** True when this launch started the VPN itself (so it is disconnected on exit). */
  autoStarted: boolean;
  /** Peer id of the tunnel that was connected (manual or auto), null when none. */
  peerId: string | null;
  /** True when the tunnel was already connected before the click (manual connection). */
  preConnected: boolean;
  pid: number;
}

export type LaunchWithVpnOutcome =
  | { kind: 'launched'; result: LaunchWithVpnResult }
  | { kind: 'vpn_failed'; error: string }
  | { kind: 'launch_failed'; error: string; autoStarted: boolean };

function errText(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? '未知错误');
}

/**
 * The click on 「启动」: check the VPN → auto-connect when needed → launch the game.
 * When `vpn_failed` is returned the caller asks the user (`仍然启动 / 取消`); if the user
 * chooses 「仍然启动」, call `startGameIgnoringVpn`.
 */
export async function startGameWithVpn(gameId: string, deps: LaunchVpnDeps): Promise<LaunchWithVpnOutcome> {
  let current: VpnPeerState = { connected: false, peerId: null };
  try {
    current = await deps.status();
  } catch {
    current = { connected: false, peerId: null };
  }

  // 1) Already connected (typically a manual connection from the VPN page): do not touch it.
  if (current.connected && current.peerId) {
    try {
      const res = await deps.launchGame(gameId);
      return {
        kind: 'launched',
        result: { autoStarted: false, peerId: current.peerId, preConnected: true, pid: res.pid },
      };
    } catch (err) {
      return { kind: 'launch_failed', error: errText(err), autoStarted: false };
    }
  }

  // 2) Not connected: prepare + connect, then launch.
  let peerId = '';
  try {
    const prepared = await deps.prepareAndConnect();
    peerId = prepared.peerId;
  } catch (err) {
    return { kind: 'vpn_failed', error: errText(err) };
  }

  try {
    const res = await deps.launchGame(gameId);
    return {
      kind: 'launched',
      result: { autoStarted: true, peerId, preConnected: false, pid: res.pid },
    };
  } catch (err) {
    // Launch itself failed: roll back the VPN we just started for it.
    try {
      await deps.disconnect(peerId);
    } catch {
      // Best-effort rollback; the launch error is the one the user needs to see.
    }
    return { kind: 'launch_failed', error: errText(err), autoStarted: true };
  }
}

export type LaunchIgnoringVpnOutcome =
  | { ok: true; pid: number; autoStarted: false }
  | { ok: false; error: string };

/** 「仍然启动」 after a VPN failure: launch without touching the VPN (autoStarted = false). */
export async function startGameIgnoringVpn(
  gameId: string,
  launchGame: (gameId: string) => Promise<{ pid: number }>,
): Promise<LaunchIgnoringVpnOutcome> {
  try {
    const res = await launchGame(gameId);
    return { ok: true, pid: res.pid, autoStarted: false };
  } catch (err) {
    return { ok: false, error: errText(err) };
  }
}

// -------------------------------------------------------------- exit settling --

/** A launched game that still has a VPN decision attached. */
export interface GameVpnSession {
  gameId: string;
  /** Peer id of the auto-started tunnel, or the manual one (info only). */
  peerId: string | null;
  /** True only when this launch started the VPN itself. */
  autoStarted: boolean;
}

export interface SettleDeps {
  disconnect(peerId: string): Promise<void>;
  /**
   * Optional probe: is the tunnel still running? When it returns false (user disconnected
   * manually while playing) the auto disconnect is skipped instead of calling disconnect
   * and reporting a misleading toast.
   */
  isTunnelActive?(peerId: string): Promise<boolean>;
}

export interface SettleEvent {
  gameId: string;
  peerId: string | null;
  /**
   * disconnected        — auto-started tunnel was taken down after the game exited
   * already_disconnected — auto-started tunnel was already down (manual disconnect)
   * kept_manual         — manual connection (autoStarted=false) left untouched
   * disconnect_failed   — auto disconnect errored
   */
  action: 'disconnected' | 'already_disconnected' | 'kept_manual' | 'disconnect_failed';
  error?: string;
}

export interface SettleResult {
  /** Sessions whose game is still running. */
  remaining: GameVpnSession[];
  events: SettleEvent[];
}

/** Game ids currently running (from `game_running`). */
export function runningGameIds(running: ReadonlyArray<{ gameId: string }>): Set<string> {
  return new Set(running.map((g) => g.gameId));
}

/**
 * One poll tick: sessions whose game is no longer running are settled.
 *   autoStarted && peerId  → disconnect (unless isTunnelActive says it is already down)
 *   manual (autoStarted=false) → keep the tunnel, session simply ends
 */
export async function settleExitedGames(
  sessions: ReadonlyArray<GameVpnSession>,
  runningIds: ReadonlySet<string>,
  deps: SettleDeps,
): Promise<SettleResult> {
  const remaining: GameVpnSession[] = [];
  const events: SettleEvent[] = [];

  for (const session of sessions) {
    if (runningIds.has(session.gameId)) {
      remaining.push(session);
      continue;
    }
    if (!session.autoStarted || !session.peerId) {
      events.push({ gameId: session.gameId, peerId: session.peerId, action: 'kept_manual' });
      continue;
    }
    const peerId = session.peerId;
    if (deps.isTunnelActive) {
      let active = true;
      try {
        active = await deps.isTunnelActive(peerId);
      } catch {
        active = true;
      }
      if (!active) {
        events.push({ gameId: session.gameId, peerId, action: 'already_disconnected' });
        continue;
      }
    }
    try {
      await deps.disconnect(peerId);
      events.push({ gameId: session.gameId, peerId, action: 'disconnected' });
    } catch (err) {
      events.push({ gameId: session.gameId, peerId, action: 'disconnect_failed', error: errText(err) });
    }
  }

  return { remaining, events };
}
