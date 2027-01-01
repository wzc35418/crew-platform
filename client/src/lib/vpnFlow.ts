// Built-in VPN auto-connect helpers (v3, contract §8.6).
// Shared by the VPN page and the "start game → auto VPN" path: the client ships its own
// WireGuard component, so there is no user-facing "install WireGuard" step anywhere.
import type { CrewApi } from './api';
import { desktop } from './bridge';
import type { WireguardStatus } from '../types';

/** A peer whose tunnel is currently running (typically the one the user connected manually). */
export interface ConnectedPeer {
  peerId: string;
  status: WireguardStatus;
}

/**
 * Make a Rust VPN error readable for toasts/notices: strip the machine code prefix
 * (`vpn_elevation_cancelled: …`, `vpn_connect_failed: …`, `vpn_manager_install_failed: …`,
 * `vpn_manager_missing: …`) while keeping the Chinese text. Unknown messages are returned
 * verbatim.
 */
export function friendlyVpnError(err: unknown): string {
  const raw = (err instanceof Error ? err.message : String(err ?? '')).trim();
  if (!raw) return '未知错误';
  const m =
    /^vpn_(elevation_cancelled|connect_failed|disconnect_failed|elevation_failed|manager_install_failed|manager_missing):\s*(.*)$/s.exec(
      raw,
    );
  if (!m) return raw;
  const [, code, rest] = m;
  if (rest) return rest;
  return code === 'elevation_cancelled' ? '已取消管理员授权（UAC），VPN 操作未完成。' : raw;
}

/** Find our enabled, non-revoked peer whose WireGuard tunnel is currently running. */
export async function findConnectedPeer(api: CrewApi): Promise<ConnectedPeer | null> {
  const info = await api.vpnInfo();
  if (!info.enabled) return null;
  for (const peer of info.peers) {
    if (!peer.enabled || peer.revoked) continue;
    try {
      const status = await desktop.wireguardStatus(peer.id);
      if (status.installed && status.tunnelActive) {
        return { peerId: peer.id, status };
      }
    } catch {
      // A status probe failing for one peer must not hide another connected tunnel.
    }
  }
  return null;
}

export interface EnsureVpnOptions {
  /** Label for a newly registered peer, e.g. `Crew Platform (<displayName>)`. */
  label: string;
  /** Config-writing warnings (e.g. the server has no WireGuard public key yet). */
  onWarnings?: (warnings: string[]) => void;
}

export interface EnsureVpnResult {
  peerId: string;
  warnings: string[];
}

/**
 * Prepare the VPN and bring the tunnel up:
 *   reuse an active peer with a local private key (or generate a keypair + register a peer)
 *   → GET /api/v1/vpn/config → write `<installDir>/vpn/<peerId>.conf` → wireguard connect.
 * Throws an Error with the Rust/Chinese message on any failure (UAC cancelled, missing
 * built-in component, server disabled, …). Never loops or retries.
 */
export async function ensureVpnConnected(api: CrewApi, opts: EnsureVpnOptions): Promise<EnsureVpnResult> {
  const info = await api.vpnInfo();
  if (!info.enabled) {
    throw new Error('服务器未启用 VPN');
  }

  let peerId = '';
  let privateKey = '';
  // 1) Reuse an active peer whose private key is stored on this machine.
  for (const peer of info.peers) {
    if (!peer.enabled || peer.revoked) continue;
    const priv = await desktop.getPrivateKey(peer.publicKey);
    if (priv) {
      peerId = peer.id;
      privateKey = priv;
      break;
    }
  }
  // 2) Otherwise generate a keypair and register a new peer.
  if (!peerId) {
    const kp = await desktop.generateKeypair();
    const peer = await api.registerVpnPeer(kp.publicKey, opts.label);
    peerId = peer.id;
    privateKey = kp.privateKey;
  }

  // 3) Fetch the rendered config and write it next to the client (`<installDir>/vpn/<peerId>.conf`).
  const configText = await api.vpnConfig(peerId);
  const written = await desktop.writeVpnConfig(peerId, privateKey, configText, false);
  const warnings = written.warnings ?? [];
  opts.onWarnings?.(warnings);

  // 4) Bring the tunnel up. The Rust command tries directly and falls back to one UAC prompt;
  //    it rejects with a clear Chinese error (vpn_elevation_cancelled / vpn_connect_failed…).
  const result = await desktop.vpnConnect(peerId);
  if (!result.tunnelActive) {
    throw new Error(result.message || `VPN 隧道 ${peerId} 未能启动`);
  }
  return { peerId, warnings };
}
