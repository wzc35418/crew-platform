import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ChatView } from './components/ChatView';
import { InfoTip } from './components/InfoTip';
import { LibraryView, type DropRequest } from './components/LibraryView';
import { LoginView } from './components/LoginView';
import { SettingsView } from './components/SettingsView';
import { VpnView } from './components/VpnView';
import { IconChat, IconGamepad, IconLogout, IconSettings, IconShield } from './components/icons';
import { Spinner } from './components/ui';
import { ApiError, CrewApi, DEFAULT_SERVER_URL } from './lib/api';
import { desktop, isDesktop, subscribeDragDrop } from './lib/bridge';
import { dropKind } from './lib/publish';
import { resolveServerUrl } from './lib/runtime';
import { clearLegacyServerKey, loadSession, saveSession } from './lib/storage';
import { runningGameIds, settleExitedGames, type GameVpnSession } from './lib/vpnSession';
import type { DropTarget, LoginResponse, PushToast, RunningGame, Session, ToastKind, User } from './types';

type View = 'chat' | 'library' | 'vpn' | 'settings';

interface Toast {
  id: number;
  kind: ToastKind;
  text: string;
}

function ToastStack({ toasts, onDismiss }: { toasts: Toast[]; onDismiss: (id: number) => void }) {
  return (
    <div className="toast-stack" aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} className={`toast toast-${t.kind}`} role={t.kind === 'error' ? 'alert' : 'status'}>
          <span className="toast-text">{t.text}</span>
          <button type="button" className="toast-close" onClick={() => onDismiss(t.id)} aria-label="关闭通知">
            ×
          </button>
        </div>
      ))}
    </div>
  );
}

const NAV_ITEMS: Array<{ id: View; label: string; icon: typeof IconChat }> = [
  { id: 'chat', label: '聊天', icon: IconChat },
  { id: 'library', label: '游戏库', icon: IconGamepad },
  { id: 'vpn', label: 'VPN', icon: IconShield },
  { id: 'settings', label: '设置', icon: IconSettings },
];

function normalizeUser(raw: Partial<User> | null | undefined, fallback?: User): User {
  return {
    id: typeof raw?.id === 'string' ? raw.id : (fallback?.id ?? ''),
    username: typeof raw?.username === 'string' ? raw.username : (fallback?.username ?? ''),
    displayName:
      typeof raw?.displayName === 'string' && raw.displayName
        ? raw.displayName
        : (fallback?.displayName ?? raw?.username ?? ''),
    role: raw?.role === 'admin' ? 'admin' : 'member',
    publicKey: typeof raw?.publicKey === 'string' ? raw.publicKey : (fallback?.publicKey ?? ''),
  };
}

function userChanged(a: User, b: User): boolean {
  return (
    a.id !== b.id ||
    a.username !== b.username ||
    a.displayName !== b.displayName ||
    a.role !== b.role ||
    (a.publicKey ?? '') !== (b.publicKey ?? '')
  );
}

export default function App() {
  const [booted, setBooted] = useState(false);
  const [serverUrl, setServerUrl] = useState<string>(DEFAULT_SERVER_URL);
  const [session, setSession] = useState<Session | null>(() => loadSession());
  const [view, setView] = useState<View>('chat');
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [dragActive, setDragActive] = useState(false);
  const [dropRequest, setDropRequest] = useState<DropRequest | null>(null);
  const toastSeq = useRef(0);
  const dragSeq = useRef(0);
  const sessionRef = useRef(session);
  sessionRef.current = session;
  /** Games launched from the library whose VPN was auto-started (or manually connected). */
  const vpnSessionsRef = useRef<GameVpnSession[]>([]);
  const toastRef = useRef<PushToast | null>(null);

  const removeToast = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const pushToast = useCallback<PushToast>(
    (kind, text) => {
      toastSeq.current += 1;
      const id = toastSeq.current;
      setToasts((prev) => [...prev.slice(-4), { id, kind, text }]);
      const ttl = kind === 'error' ? 9000 : kind === 'warn' ? 7000 : 4500;
      window.setTimeout(() => removeToast(id), ttl);
    },
    [removeToast],
  );
  const pushToastRef = useRef(pushToast);
  pushToastRef.current = pushToast;
  toastRef.current = pushToast;

  /** Called by LibraryView after a successful launch (contract §8.6). */
  const handleGameStarted = useCallback((sessionInfo: GameVpnSession) => {
    vpnSessionsRef.current = [
      ...vpnSessionsRef.current.filter((s) => s.gameId !== sessionInfo.gameId),
      sessionInfo,
    ];
  }, []);

  // App-level running poll (2 s): when a tracked game exits, auto-disconnect the VPN that
  // this launch started; a manual connection (autoStarted=false) is never touched.
  useEffect(() => {
    if (!session || !isDesktop()) return;
    const timer = window.setInterval(() => {
      void (async () => {
        const tracked = vpnSessionsRef.current;
        if (tracked.length === 0) return;
        let running: RunningGame[];
        try {
          running = await desktop.runningGames();
        } catch {
          return; // transient desktop error: try again on the next tick
        }
        const { remaining, events } = await settleExitedGames(tracked, runningGameIds(running), {
          disconnect: async (peerId) => {
            await desktop.vpnDisconnect(peerId);
          },
          isTunnelActive: async (peerId) => {
            const status = await desktop.wireguardStatus(peerId);
            return status.tunnelActive;
          },
        });
        // Merge with sessions registered while this tick was awaiting (different game ids).
        const capturedIds = new Set(tracked.map((s) => s.gameId));
        const added = vpnSessionsRef.current.filter((s) => !capturedIds.has(s.gameId));
        vpnSessionsRef.current = [...remaining, ...added];
        const toast = toastRef.current;
        if (!toast) return;
        for (const ev of events) {
          if (ev.action === 'disconnected') {
            toast('success', '游戏已退出，VPN 已断开');
          } else if (ev.action === 'disconnect_failed') {
            toast('warn', `游戏已退出，但 VPN 断开失败：${ev.error ?? '未知错误'}`);
          }
          // kept_manual / already_disconnected: nothing to announce.
        }
      })();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [session]);

  // Resolve the built-in server URL (desktop: optional runtime override via CREW_SERVER_URL).
  useEffect(() => {
    clearLegacyServerKey();
    let cancelled = false;
    resolveServerUrl()
      .then((url) => {
        if (!cancelled) setServerUrl(url);
      })
      .finally(() => {
        if (!cancelled) setBooted(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const handleUnauthorized = useCallback(() => {
    if (!sessionRef.current) return;
    saveSession(null);
    setSession(null);
    setView('chat');
    pushToast('warn', '登录已失效，请重新登录');
  }, [pushToast]);

  const api = useMemo(
    () => (session ? new CrewApi(serverUrl, session.token, handleUnauthorized) : null),
    [serverUrl, session, handleUnauthorized],
  );

  // Validate the persisted session once per (server, token); keep it on network errors.
  const sessionToken = session?.token;
  useEffect(() => {
    if (!sessionToken || !booted) return;
    let cancelled = false;
    const probe = new CrewApi(serverUrl, sessionToken);
    probe
      .me()
      .then((raw) => {
        if (cancelled) return;
        setSession((prev) => {
          if (!prev || prev.token !== sessionToken) return prev;
          const user = normalizeUser(raw, prev.user);
          if (!userChanged(prev.user, user)) return prev;
          const next: Session = { ...prev, user };
          saveSession(next);
          return next;
        });
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
          saveSession(null);
          setSession(null);
          setView('chat');
          pushToast('warn', err.status === 403 ? '账号已被禁用或无权访问，请重新登录' : '登录已失效，请重新登录');
        }
        // Network failure: keep the stored session; the chat view surfaces the disconnect.
      });
    return () => {
      cancelled = true;
    };
  }, [serverUrl, sessionToken, booted, pushToast]);

  const handleLogin = useCallback(
    (resp: LoginResponse) => {
      const next: Session = {
        token: resp.token,
        expiresAt: resp.expiresAt,
        user: normalizeUser(resp.user),
      };
      saveSession(next);
      setSession(next);
      setView('chat');
      pushToast('success', `登录成功，欢迎 ${next.user.displayName || next.user.username}`);
    },
    [pushToast],
  );

  const handleLogout = useCallback(() => {
    if (api) void api.logout();
    saveSession(null);
    setSession(null);
    setView('chat');
    setDropRequest(null);
    vpnSessionsRef.current = [];
    pushToast('info', '已退出登录');
  }, [api, pushToast]);

  const handleUserUpdated = useCallback((user: User) => {
    setSession((prev) => {
      if (!prev) return prev;
      const next: Session = { ...prev, user: normalizeUser(user, prev.user) };
      saveSession(next);
      return next;
    });
  }, []);

  // Native window drag & drop (Tauri onDragDropEvent): zip → import, directory → add modal.
  const handleDrop = useCallback(async (paths: string[]) => {
    if (!sessionRef.current) {
      pushToastRef.current('warn', '请先登录后再导入游戏');
      return;
    }
    let target: DropTarget | null = null;
    try {
      target = await desktop.resolveDropPaths(paths);
    } catch (err) {
      pushToastRef.current('error', err instanceof Error ? err.message : String(err));
      return;
    }
    const kind = dropKind(target);
    if (kind === 'zip' && target) {
      dragSeq.current += 1;
      setView('library');
      setDropRequest({ seq: dragSeq.current, kind: 'zip', path: target.path });
    } else if (kind === 'dir' && target) {
      dragSeq.current += 1;
      setView('library');
      setDropRequest({ seq: dragSeq.current, kind: 'dir', path: target.path });
    } else if (kind === 'other') {
      pushToastRef.current('warn', '只能拖入 CrewPack 分发包（.zip）或游戏源目录');
    } else {
      pushToastRef.current('warn', '没有可导入的文件');
    }
  }, []);

  useEffect(() => {
    if (!isDesktop()) return;
    let disposed = false;
    let unlisten: (() => void) | null = null;
    void subscribeDragDrop({
      onEnter: () => {
        if (!disposed) setDragActive(true);
      },
      onLeave: () => {
        if (!disposed) setDragActive(false);
      },
      onDrop: (paths) => {
        if (disposed) return;
        setDragActive(false);
        void handleDrop(paths);
      },
    }).then((fn) => {
      if (disposed) fn();
      else unlisten = fn;
    });
    return () => {
      disposed = true;
      unlisten?.();
    };
  }, [handleDrop]);

  if (!booted) {
    return (
      <div className="boot-screen">
        <Spinner />
      </div>
    );
  }

  if (!session || !api) {
    return (
      <>
        <LoginView serverUrl={serverUrl} onLogin={handleLogin} />
        <ToastStack toasts={toasts} onDismiss={removeToast} />
      </>
    );
  }

  const isAdmin = session.user.role === 'admin';
  const displayName = session.user.displayName || session.user.username;

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand">
          <div className="brand-logo" aria-hidden="true">
            C
          </div>
          <div className="brand-name">Crew Platform</div>
          <InfoTip tip="私有游戏平台：账号由管理员创建，不提供自助注册。" side="right" className="brand-info">
            <span className="info-dot" tabIndex={0} aria-label="关于 Crew Platform">
              i
            </span>
          </InfoTip>
        </div>

        <nav className="nav" aria-label="主导航">
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            return (
              <button
                key={item.id}
                type="button"
                className={`nav-item ${view === item.id ? 'active' : ''}`}
                onClick={() => setView(item.id)}
                aria-current={view === item.id ? 'page' : undefined}
              >
                <Icon />
                <span>{item.label}</span>
              </button>
            );
          })}
        </nav>

        <div className="sidebar-foot">
          <InfoTip tip={`${isAdmin ? '管理员' : '成员'} · @${session.user.username}`} side="right" className="user-tip">
            <div className="user-chip">
              <div className="user-avatar" aria-hidden="true">
                {displayName.slice(0, 1).toUpperCase()}
              </div>
              <div className="user-meta">
                <div className="user-name">{displayName}</div>
                <div className="user-handle">@{session.user.username}</div>
              </div>
            </div>
          </InfoTip>
          <button type="button" className="btn btn-ghost btn-block" onClick={handleLogout}>
            <IconLogout width={16} height={16} />
            <span>退出登录</span>
          </button>
        </div>
      </aside>

      <main className="content">
        {view === 'chat' && <ChatView api={api} server={serverUrl} session={session} pushToast={pushToast} />}
        {view === 'library' && (
          <LibraryView
            api={api}
            session={session}
            pushToast={pushToast}
            dropRequest={dropRequest}
            onDropHandled={() => setDropRequest(null)}
            onGameStarted={handleGameStarted}
          />
        )}
        {view === 'vpn' && <VpnView api={api} session={session} pushToast={pushToast} />}
        {view === 'settings' && (
          <SettingsView
            api={api}
            session={session}
            pushToast={pushToast}
            onUserUpdated={handleUserUpdated}
          />
        )}
      </main>

      {dragActive && (
        <div className="drop-overlay" aria-hidden="true">
          <div className="drop-box">
            <div className="drop-title">松手导入</div>
          </div>
        </div>
      )}

      <ToastStack toasts={toasts} onDismiss={removeToast} />
    </div>
  );
}
