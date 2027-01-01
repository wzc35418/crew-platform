// VPN page (v3, contract §8.3/§8.6): read-only endpoint info from GET /v1/vpn/info,
// built-in WireGuard component (no user installation), automatic one-shot preparation on
// entry (keypair → peer → config → write → connect), one big status card with 连接/断开
// and small icon actions (copy / export / reset). Manual connect/disconnect stay available;
// starting a game also auto-connects (see lib/vpnSession.ts).
import { useCallback, useEffect, useRef, useState } from 'react';
import type { CrewApi } from '../lib/api';
import { desktop, isDesktop } from '../lib/bridge';
import { keyFingerprint } from '../lib/publish';
import { friendlyVpnError } from '../lib/vpnFlow';
import type { PushToast, Session, VpnInfo, VpnPeer, WireguardStatus } from '../types';
import { InfoTip } from './InfoTip';
import { IconCopy, IconDownload, IconPower, IconRefresh } from './icons';
import { IconButton, Modal, Notice, Spinner } from './ui';

interface VpnViewProps {
  api: CrewApi;
  session: Session;
  pushToast: PushToast;
}

type Phase = 'loading' | 'preparing' | 'ready' | 'error' | 'disabled';

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? '未知错误');
}

/** Where the WireGuard CLI comes from (built-in component first). */
function wgSourceLabel(wg: WireguardStatus | null): string {
  if (!wg?.installed) return '缺失';
  switch (wg.source) {
    case 'bundled':
      return '内置组件';
    case 'programfiles':
      return '系统安装';
    case 'path':
      return 'PATH';
    default:
      return '已找到';
  }
}

export function VpnView({ api, session, pushToast }: VpnViewProps) {
  const desktopMode = isDesktop();
  const displayName = session.user.displayName || session.user.username;

  const [phase, setPhase] = useState<Phase>('loading');
  const [error, setError] = useState('');
  const [info, setInfo] = useState<VpnInfo | null>(null);
  const [peer, setPeer] = useState<VpnPeer | null>(null);
  const [publicKey, setPublicKey] = useState('');
  const [privateKey, setPrivateKey] = useState('');
  const [wg, setWg] = useState<WireguardStatus | null>(null);
  const [connectError, setConnectError] = useState('');
  const [busy, setBusy] = useState<'' | 'connect' | 'disconnect' | 'export' | 'copy' | 'reset'>('');
  const [resetOpen, setResetOpen] = useState(false);
  const autoRanRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  /**
   * One-shot automatic preparation:
   * existing active peer with a local private key → reuse; else generate a keypair and
   * register a new peer → GET config → write <vpnDir>/<peerId>.conf → if WireGuard is
   * installed and the tunnel is down, connect once.
   */
  const prepare = useCallback(async () => {
    if (!desktopMode) {
      setPhase('error');
      setError('VPN 配置与连接仅桌面客户端可用：请在 Crew Platform 桌面客户端中运行。');
      return;
    }
    setPhase('preparing');
    setError('');
    setConnectError('');
    try {
      const vpnInfo = await api.vpnInfo();
      if (!mountedRef.current) return;
      setInfo(vpnInfo);
      if (!vpnInfo.enabled) {
        setPhase('disabled');
        return;
      }

      let chosen: { peer: VpnPeer; privateKey: string; publicKey: string } | null = null;
      const active = (vpnInfo.peers || []).filter((p) => p.enabled && !p.revoked);
      for (const p of active) {
        const priv = await desktop.getPrivateKey(p.publicKey);
        if (priv) {
          chosen = { peer: p, privateKey: priv, publicKey: p.publicKey };
          break;
        }
      }
      if (!chosen) {
        const kp = await desktop.generateKeypair();
        const registered = await api.registerVpnPeer(kp.publicKey, `Crew Platform (${displayName})`);
        chosen = { peer: registered, privateKey: kp.privateKey, publicKey: kp.publicKey };
      }
      if (!mountedRef.current) return;
      setPeer(chosen.peer);
      setPublicKey(chosen.publicKey);
      setPrivateKey(chosen.privateKey);

      const configText = await api.vpnConfig(chosen.peer.id);
      const written = await desktop.writeVpnConfig(chosen.peer.id, chosen.privateKey, configText, false);
      if (written.warnings.length > 0) pushToast('warn', written.warnings.join(' '));
      if (!mountedRef.current) return;

      const st = await desktop.wireguardStatus(chosen.peer.id);
      if (!mountedRef.current) return;
      setWg(st);

      if (st.installed && !st.tunnelActive) {
        try {
          const res = await desktop.vpnConnect(chosen.peer.id);
          pushToast('success', res.message || 'VPN 已连接');
          const st2 = await desktop.wireguardStatus(chosen.peer.id);
          if (mountedRef.current) setWg(st2);
        } catch (err) {
          if (mountedRef.current) setConnectError(friendlyVpnError(err));
        }
      }
      if (mountedRef.current) setPhase('ready');
    } catch (err) {
      if (!mountedRef.current) return;
      setError(friendlyVpnError(err));
      setPhase('error');
    }
  }, [api, desktopMode, displayName, pushToast]);

  // Auto flow: at most one attempt per entry into the page (component mount).
  useEffect(() => {
    if (autoRanRef.current) return;
    autoRanRef.current = true;
    void prepare();
  }, [prepare]);

  const refreshWg = useCallback(async () => {
    if (!peer) return;
    try {
      const st = await desktop.wireguardStatus(peer.id);
      if (mountedRef.current) setWg(st);
    } catch {
      /* keep previous status */
    }
  }, [peer]);

  const connect = useCallback(async () => {
    if (!peer || busy) return;
    setBusy('connect');
    setConnectError('');
    try {
      const res = await desktop.vpnConnect(peer.id);
      pushToast('success', res.message || 'VPN 已连接');
      await refreshWg();
    } catch (err) {
      const msg = friendlyVpnError(err);
      setConnectError(msg);
      pushToast('error', msg);
      await refreshWg();
    } finally {
      if (mountedRef.current) setBusy('');
    }
  }, [busy, peer, pushToast, refreshWg]);

  const disconnect = useCallback(async () => {
    if (!peer || busy) return;
    setBusy('disconnect');
    try {
      const res = await desktop.vpnDisconnect(peer.id);
      pushToast('success', res.message || 'VPN 已断开');
      setConnectError('');
      await refreshWg();
    } catch (err) {
      const msg = friendlyVpnError(err);
      setConnectError(msg);
      pushToast('error', msg);
      await refreshWg();
    } finally {
      if (mountedRef.current) setBusy('');
    }
  }, [busy, peer, pushToast, refreshWg]);

  const copyConfig = useCallback(async () => {
    if (!peer || busy) return;
    setBusy('copy');
    try {
      const text = await desktop.vpnReadConf(peer.id);
      if (!text) {
        pushToast('warn', '本机还没有该配置的 .conf 文件，请稍后重试或点击「撤销重置」');
        return;
      }
      await navigator.clipboard.writeText(text);
      pushToast('success', '已复制 WireGuard 配置（含本机私钥，请勿分享）');
    } catch (err) {
      pushToast('error', `复制配置失败：${errorMessage(err)}`);
    } finally {
      if (mountedRef.current) setBusy('');
    }
  }, [busy, peer, pushToast]);

  const exportConfig = useCallback(async () => {
    if (!peer || busy) return;
    setBusy('export');
    try {
      const priv = privateKey || (await desktop.getPrivateKey(publicKey)) || '';
      if (!priv) {
        pushToast('error', '找不到本机私钥，无法导出配置；请点击「撤销重置」重新准备');
        return;
      }
      const text = await api.vpnConfig(peer.id);
      const res = await desktop.writeVpnConfig(peer.id, priv, text, true);
      pushToast('success', res.exportPath ? `已导出配置：${res.exportPath}` : '已导出配置');
      if (res.warnings.length > 0) pushToast('warn', res.warnings.join(' '));
    } catch (err) {
      pushToast('error', `导出配置失败：${errorMessage(err)}`);
    } finally {
      if (mountedRef.current) setBusy('');
    }
  }, [api, busy, peer, privateKey, publicKey, pushToast]);

  const confirmReset = useCallback(async () => {
    setResetOpen(false);
    if (!peer || busy) return;
    setBusy('reset');
    try {
      if (wg?.tunnelActive) {
        try {
          await desktop.vpnDisconnect(peer.id);
        } catch {
          /* continue: server-side revoke is still valid */
        }
      }
      await api.deleteVpnPeer(peer.id);
      await desktop.vpnRemoveConf(peer.id).catch(() => false);
      pushToast('info', '已撤销旧配置并重置，正在重新准备…');
      setBusy('');
      await prepare();
    } catch (err) {
      pushToast('error', `撤销重置失败：${errorMessage(err)}`);
      await refreshWg();
    } finally {
      if (mountedRef.current) setBusy('');
    }
  }, [busy, peer, prepare, pushToast, refreshWg, wg]);

  const connected = !!wg?.tunnelActive;
  const wgInstalled = !!wg?.installed;
  const primaryBusy = busy === 'connect' ? 'connect' : busy === 'disconnect' ? 'disconnect' : '';

  return (
    <div className="view vpn-view">
      <div className="view-head">
        <h1>VPN</h1>
        <div className="view-actions">
          <IconButton label="重新读取 WireGuard 状态" tipAlign="end" onClick={() => void refreshWg()} disabled={!peer || busy !== ''}>
            <IconRefresh />
          </IconButton>
        </div>
      </div>

      {phase === 'error' ? (
        <div className="vpn-card">
          <Notice kind="error" title="VPN 准备失败" onRetry={() => void prepare()} retryLabel="重试">
            {error}
          </Notice>
        </div>
      ) : null}

      {phase === 'disabled' ? (
        <div className="vpn-card">
          <div className="vpn-state">
            <div className="vpn-state-title">未启用</div>
            <div className="vpn-state-sub">服务器未启用 VPN（管理员尚未配置 WireGuard 服务端）</div>
          </div>
          {info?.server?.endpoint ? (
            <dl className="vpn-facts">
              <div>
                <dt>服务器</dt>
                <dd>{info.server.endpoint}</dd>
              </div>
            </dl>
          ) : null}
        </div>
      ) : null}

      {phase === 'loading' || phase === 'preparing' ? (
        <div className="vpn-card">
          <Spinner label={phase === 'preparing' ? '正在自动准备 VPN…' : '正在读取 VPN 信息…'} />
        </div>
      ) : null}

      {phase === 'ready' ? (
        <section className={`vpn-card ${connected ? 'is-connected' : ''}`}>
          <div className="vpn-state">
            <span className={`vpn-dot ${connected ? 'on' : wgInstalled ? 'idle' : 'off'}`} aria-hidden="true" />
            <div className="vpn-state-text">
              <div className="vpn-state-title">
                {!wgInstalled ? '内置 WireGuard 组件缺失' : connected ? '已连接' : '未连接'}
              </div>
              {!wgInstalled ? (
                <div className="vpn-state-sub">客户端包不完整，请重新下载并解压完整的 Crew Platform 客户端包</div>
              ) : connected ? (
                <div className="vpn-state-sub">隧道 {peer?.id} 运行中</div>
              ) : (
                <div className="vpn-state-sub">配置已准备好，点击「连接」建立隧道；启动游戏时会自动连接</div>
              )}
            </div>
          </div>

          <dl className="vpn-facts">
            <div>
              <dt>服务器</dt>
              <dd>{info?.server.endpoint || '—'}</dd>
            </div>
            <div>
              <dt>本机地址</dt>
              <dd>{peer?.address || peer?.allowedIp || '—'}</dd>
            </div>
            <div>
              <dt>隧道</dt>
              <dd>{peer?.id || '—'}</dd>
            </div>
            <div>
              <dt>本机公钥</dt>
              <dd>
                <InfoTip tip={publicKey || '尚未生成密钥'} side="top" align="end">
                  <code className="vpn-pubkey">{keyFingerprint(publicKey) || '—'}</code>
                </InfoTip>
              </dd>
            </div>
            <div>
              <dt>WireGuard</dt>
              <dd>
                <InfoTip tip={wg?.exePath || '未找到 <安装目录>\\wireguard\\wireguard.exe'} side="top" align="start">
                  <span className="vpn-pubkey">{wgSourceLabel(wg)}</span>
                </InfoTip>
              </dd>
            </div>
          </dl>

          {info && !info.server.publicKey ? (
            <Notice kind="warn">服务器尚未配置 WireGuard 公钥，连接可能无法成功，请联系管理员。</Notice>
          ) : null}
          {connectError ? <Notice kind="warn">{connectError}</Notice> : null}

          <div className="vpn-actions">
            {connected ? (
              <button type="button" className="btn vpn-primary" onClick={() => void disconnect()} disabled={busy !== ''}>
                {primaryBusy === 'disconnect' ? '正在断开…' : '断开'}
              </button>
            ) : (
              <button type="button" className="btn btn-primary vpn-primary" onClick={() => void connect()} disabled={busy !== ''}>
                <IconPower width={16} height={16} />
                <span>{primaryBusy === 'connect' ? '正在连接…' : '连接'}</span>
              </button>
            )}
            <div className="vpn-icons">
              <IconButton label="复制配置（含本机私钥的 WireGuard 配置文本）" onClick={() => void copyConfig()} disabled={busy !== '' || !peer}>
                <IconCopy />
              </IconButton>
              <IconButton
                label="导出配置到「文档\CrewPlatform\vpn」"
                onClick={() => void exportConfig()}
                disabled={busy !== '' || !peer}
              >
                <IconDownload />
              </IconButton>
              <IconButton
                label="撤销重置：断开连接 → 撤销当前 peer → 删除本机配置 → 重新注册并准备"
                tone="danger"
                tipAlign="end"
                onClick={() => setResetOpen(true)}
                disabled={busy !== '' || !peer}
              >
                <IconRefresh />
              </IconButton>
            </div>
          </div>
        </section>
      ) : null}

      {resetOpen ? (
        <Modal
          title="撤销重置 VPN"
          onClose={() => setResetOpen(false)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setResetOpen(false)}>
                取消
              </button>
              <button type="button" className="btn btn-danger" onClick={() => void confirmReset()}>
                撤销并重置
              </button>
            </>
          }
        >
          <p className="modal-text">
            将断开当前隧道（如已连接）、在服务器撤销当前配置、删除本机配置，然后重新生成并注册一份新配置。其他设备不受影响。
          </p>
        </Modal>
      ) : null}
    </div>
  );
}
