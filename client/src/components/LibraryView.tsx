// Game library (v2, contract §8.3): card grid, top-right + (add game modal),
// drag-drop import target, admin "add & publish" / republish, catalog popover.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { CrewApi } from '../lib/api';
import { desktop, isDesktop } from '../lib/bridge';
import { formatDateTime, formatDuration } from '../lib/format';
import {
  buildCatalogPayload,
  fileNameFromPath,
  isValidGameId,
  isValidSlug,
  isValidVersion,
  slugifyGameId,
} from '../lib/publish';
import { ensureVpnConnected, findConnectedPeer, friendlyVpnError } from '../lib/vpnFlow';
import {
  startGameIgnoringVpn,
  startGameWithVpn,
  type GameVpnSession,
} from '../lib/vpnSession';
import type {
  CatalogGame,
  LibraryGame,
  PublishInfo,
  PushToast,
  RunningGame,
  Session,
  Settings,
  VerifyResult,
} from '../types';
import { InfoTip } from './InfoTip';
import {
  IconCheck,
  IconCopy,
  IconDownload,
  IconFolder,
  IconList,
  IconPackage,
  IconPlus,
  IconShieldCheck,
  IconShieldOff,
  IconTrash,
  IconUpload,
  IconWrench,
} from './icons';
import { Badge, EmptyState, Field, IconButton, Modal, Notice, Spinner } from './ui';

/** A drag-drop request forwarded by App (zip → auto import, dir → prefill add modal). */
export interface DropRequest {
  seq: number;
  kind: 'zip' | 'dir';
  path: string;
}

interface LibraryViewProps {
  api: CrewApi;
  session: Session;
  pushToast: PushToast;
  dropRequest: DropRequest | null;
  onDropHandled: () => void;
  /** Registers a launched game with App's running poll (auto VPN disconnect on exit). */
  onGameStarted: (session: GameVpnSession) => void;
}

const DEFAULT_SETTINGS: Settings = { language: 'schinese', overlay: true };

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? '未知错误');
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

function compatTone(state: string): 'ok' | 'warn' | 'muted' {
  if (state === 'installed') return 'ok';
  if (state === 'needs_repair') return 'warn';
  return 'muted';
}

function compatLabel(game: LibraryGame): string {
  if (game.compat.state === 'installed') return 'GBE 已安装';
  if (game.compat.state === 'needs_repair') return '可修复';
  if (!game.compat.binaryFound) return '未找到 CLI';
  return '未安装';
}

function modeLabel(mode: string): string {
  if (mode === 'source') return 'source';
  if (mode === 'prepared') return 'prepared';
  return mode || '未知';
}

export function LibraryView({ api, session, pushToast, dropRequest, onDropHandled, onGameStarted }: LibraryViewProps) {
  const desktopMode = isDesktop();
  const isAdmin = session.user.role === 'admin';
  const displayName = session.user.displayName || session.user.username;

  const [games, setGames] = useState<LibraryGame[]>([]);
  const [gameError, setGameError] = useState('');
  const [gamesLoading, setGamesLoading] = useState(false);
  const [catalog, setCatalog] = useState<CatalogGame[]>([]);
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [catalogError, setCatalogError] = useState('');
  const [settings, setSettings] = useState<Settings>(DEFAULT_SETTINGS);
  const [running, setRunning] = useState<Record<string, RunningGame>>({});
  const [busy, setBusy] = useState<Record<string, string>>({});
  const [verifyResults, setVerifyResults] = useState<Record<string, VerifyResult>>({});
  const [publishErrors, setPublishErrors] = useState<Record<string, string>>({});
  const [importingZip, setImportingZip] = useState('');
  const [launchBlock, setLaunchBlock] = useState<{ game: LibraryGame; message: string } | null>(null);
  const [vpnFailed, setVpnFailed] = useState<{ game: LibraryGame; force: boolean; error: string } | null>(null);
  const [uninstallTarget, setUninstallTarget] = useState<LibraryGame | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<LibraryGame | null>(null);
  const [addSeq, setAddSeq] = useState(0);
  const [addInitial, setAddInitial] = useState<AddGameInitial>({ tab: 'zip' });
  const [addOpen, setAddOpen] = useState(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadCatalog = useCallback(async () => {
    try {
      const list = await api.catalog();
      if (!mountedRef.current) return;
      setCatalog(list);
      setCatalogError('');
    } catch (err) {
      if (!mountedRef.current) return;
      setCatalogError(errorMessage(err));
    }
  }, [api]);

  const loadGames = useCallback(async () => {
    if (!desktopMode) return;
    setGamesLoading(true);
    try {
      const list = await desktop.libraryList();
      if (!mountedRef.current) return;
      setGames(list);
      setGameError('');
      setPublishErrors((prev) => {
        if (Object.keys(prev).length === 0) return prev;
        const next: Record<string, string> = {};
        for (const g of list) {
          if (prev[g.gameId]) next[g.gameId] = prev[g.gameId];
        }
        return next;
      });
    } catch (err) {
      if (!mountedRef.current) return;
      setGameError(errorMessage(err));
    } finally {
      if (mountedRef.current) setGamesLoading(false);
    }
  }, [desktopMode]);

  const refresh = useCallback(async () => {
    await Promise.all([loadGames(), loadCatalog()]);
  }, [loadGames, loadCatalog]);

  useEffect(() => {
    void loadCatalog();
    if (!desktopMode) return;
    void loadGames();
    void desktop
      .getSettings()
      .then((s) => {
        if (mountedRef.current) setSettings({ language: s.language || 'schinese', overlay: s.overlay !== false });
      })
      .catch(() => {
        /* fall back to defaults */
      });
  }, [desktopMode, loadGames, loadCatalog]);

  // Poll running games while on this page (PID/time badge, disable launch).
  useEffect(() => {
    if (!desktopMode) return;
    let cancelled = false;
    const tick = async () => {
      try {
        const list = await desktop.runningGames();
        if (cancelled) return;
        const map: Record<string, RunningGame> = {};
        for (const r of list) map[r.gameId] = r;
        setRunning(map);
      } catch {
        /* transient — keep last known state */
      }
    };
    void tick();
    const timer = window.setInterval(() => void tick(), 2500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [desktopMode]);

  const setGameBusy = useCallback((key: string, label: string) => {
    setBusy((prev) => ({ ...prev, [key]: label }));
  }, []);
  const clearGameBusy = useCallback((key: string) => {
    setBusy((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  }, []);
  const isBusy = useCallback((gameId: string) => Object.keys(busy).some((k) => k.endsWith(`:${gameId}`)), [busy]);

  // ------------------------------------------------------------- actions --

  const refreshRunning = useCallback(async () => {
    try {
      const list = await desktop.runningGames();
      const map: Record<string, RunningGame> = {};
      for (const r of list) map[r.gameId] = r;
      if (mountedRef.current) setRunning(map);
    } catch {
      // The 2.5 s poll will refresh the running state again.
    }
  }, []);

  // Launch = VPN auto-start (contract §8.6): already connected → launch; not connected →
  // prepare/connect → launch (autoStarted); connect failure → confirm modal; launch failure
  // after an auto-connect → roll back the VPN (handled by startGameWithVpn).
  const launchWithVpn = useCallback(
    async (game: LibraryGame, force: boolean) => {
      if (!desktopMode) {
        pushToast('error', '此功能仅桌面客户端可用');
        return;
      }
      const key = `launch:${game.gameId}`;
      setGameBusy(key, '正在检查 VPN…');
      try {
        const outcome = await startGameWithVpn(game.gameId, {
          status: async () => {
            const found = await findConnectedPeer(api);
            return { connected: !!found, peerId: found?.peerId ?? null };
          },
          prepareAndConnect: async () => {
            setGameBusy(key, '正在连接 VPN…');
            const res = await ensureVpnConnected(api, {
              label: `Crew Platform (${displayName})`,
              onWarnings: (warnings) => {
                if (warnings.length > 0) pushToast('warn', `VPN 配置提示：${warnings.join('；')}`);
              },
            });
            return { peerId: res.peerId };
          },
          launchGame: async (gameId) => {
            setGameBusy(key, '正在启动…');
            return desktop.launchGame(gameId, force);
          },
          disconnect: async (peerId) => {
            await desktop.vpnDisconnect(peerId);
          },
        });
        if (outcome.kind === 'launched') {
          const { result } = outcome;
          pushToast(
            'success',
            result.autoStarted
              ? `已自动连接 VPN 并启动「${game.title}」（PID ${result.pid}）`
              : `已启动「${game.title}」（PID ${result.pid}）`,
          );
          onGameStarted({ gameId: game.gameId, peerId: result.peerId, autoStarted: result.autoStarted });
          await refreshRunning();
        } else if (outcome.kind === 'vpn_failed') {
          setVpnFailed({ game, force, error: friendlyVpnError(outcome.error) });
        } else {
          pushToast('error', `启动失败：${friendlyVpnError(outcome.error)}`);
        }
      } catch (err) {
        pushToast('error', `启动失败：${errorMessage(err)}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [api, clearGameBusy, desktopMode, displayName, onGameStarted, pushToast, refreshRunning, setGameBusy],
  );

  // 「仍然启动」 after a VPN failure: launch without the VPN (autoStarted stays false).
  const launchWithoutVpn = useCallback(
    async (game: LibraryGame, force: boolean) => {
      const key = `launch:${game.gameId}`;
      setGameBusy(key, '正在启动…');
      try {
        const res = await startGameIgnoringVpn(game.gameId, (gameId) => desktop.launchGame(gameId, force));
        if (res.ok) {
          pushToast('success', `已启动「${game.title}」（PID ${res.pid}，未使用 VPN）`);
          onGameStarted({ gameId: game.gameId, peerId: null, autoStarted: false });
          await refreshRunning();
        } else {
          pushToast('error', `启动失败：${friendlyVpnError(res.error)}`);
        }
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, onGameStarted, pushToast, refreshRunning, setGameBusy],
  );

  const onLaunchClick = useCallback(
    async (game: LibraryGame) => {
      const key = `launch:${game.gameId}`;
      setGameBusy(key, '正在启动…');
      try {
        const status = await desktop.compatStatus(game.gameId);
        if (status.state !== 'installed') {
          clearGameBusy(key);
          setLaunchBlock({ game, message: status.message || 'GBE 尚未安装或需要修复' });
          return;
        }
        clearGameBusy(key);
        await launchWithVpn(game, false);
      } catch (err) {
        pushToast('error', `启动前检查失败：${errorMessage(err)}`);
        clearGameBusy(key);
      }
    },
    [clearGameBusy, launchWithVpn, pushToast, setGameBusy],
  );

  const installGbe = useCallback(
    async (game: LibraryGame, force: boolean) => {
      const key = `install:${game.gameId}`;
      setGameBusy(key, '正在安装 GBE…');
      try {
        const res = await desktop.compatInstall(game.gameId, {
          accountName: displayName,
          language: settings.language,
          overlay: settings.overlay,
          force: force || undefined,
        });
        pushToast('success', res.message || 'GBE 已安装');
        await loadGames();
      } catch (err) {
        pushToast('error', `安装 GBE 失败：${errorMessage(err)}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, displayName, loadGames, pushToast, setGameBusy, settings.language, settings.overlay],
  );

  const repairGbe = useCallback(
    async (game: LibraryGame) => {
      const key = `repair:${game.gameId}`;
      setGameBusy(key, '正在修复 GBE…');
      try {
        const res = await desktop.compatRepair(game.gameId);
        pushToast('success', res.message || 'GBE 已修复');
        await loadGames();
      } catch (err) {
        pushToast('error', `修复 GBE 失败：${errorMessage(err)}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, loadGames, pushToast, setGameBusy],
  );

  const verifyGbe = useCallback(
    async (game: LibraryGame) => {
      const key = `verify:${game.gameId}`;
      setGameBusy(key, '正在校验…');
      try {
        const res = await desktop.compatVerify(game.gameId);
        setVerifyResults((prev) => ({ ...prev, [game.gameId]: res }));
        if (res.ok) pushToast('success', `${game.title}：GBE 校验通过`);
        else pushToast('error', `${game.title}：GBE 校验未通过（${res.issues.length} 个问题）`);
        await loadGames();
      } catch (err) {
        pushToast('error', `校验 GBE 失败：${errorMessage(err)}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, loadGames, pushToast, setGameBusy],
  );

  const confirmUninstall = useCallback(async () => {
    const game = uninstallTarget;
    if (!game) return;
    setUninstallTarget(null);
    const key = `uninstall:${game.gameId}`;
    setGameBusy(key, '正在卸载 GBE…');
    try {
      const res = await desktop.compatUninstall(game.gameId);
      pushToast('success', res.message || 'GBE 已卸载');
      setVerifyResults((prev) => {
        const next = { ...prev };
        delete next[game.gameId];
        return next;
      });
      await loadGames();
    } catch (err) {
      pushToast('error', `卸载 GBE 失败：${errorMessage(err)}`);
    } finally {
      clearGameBusy(key);
    }
  }, [clearGameBusy, loadGames, pushToast, setGameBusy, uninstallTarget]);

  const confirmRemove = useCallback(async () => {
    const game = deleteTarget;
    if (!game) return;
    setDeleteTarget(null);
    const key = `remove:${game.gameId}`;
    setGameBusy(key, '正在删除…');
    try {
      await desktop.removeGame(game.gameId);
      pushToast('success', `已删除「${game.title}」`);
      await loadGames();
    } catch (err) {
      pushToast('error', `删除失败：${errorMessage(err)}`);
    } finally {
      clearGameBusy(key);
    }
  }, [clearGameBusy, deleteTarget, loadGames, pushToast, setGameBusy]);

  const openDir = useCallback(
    async (game: LibraryGame) => {
      try {
        await desktop.openGameDir(game.gameId);
      } catch (err) {
        pushToast('error', `打开目录失败：${errorMessage(err)}`);
      }
    },
    [pushToast],
  );

  const uploadCatalog = useCallback(
    async (info: PublishInfo): Promise<{ ok: boolean; error: string }> => {
      try {
        const res = await api.upsertCatalog(buildCatalogPayload(info));
        pushToast(
          'success',
          res.created
            ? `已上传游戏信息：${res.game.title} v${res.game.latestVersion}`
            : `已更新平台游戏信息：${res.game.title} v${res.game.latestVersion}`,
        );
        await loadCatalog();
        return { ok: true, error: '' };
      } catch (err) {
        return { ok: false, error: errorMessage(err) };
      }
    },
    [api, loadCatalog, pushToast],
  );

  const publishExisting = useCallback(
    async (game: LibraryGame) => {
      const key = `publish:${game.gameId}`;
      setGameBusy(key, '正在发布…');
      try {
        const info = await desktop.adminPublishInfo(game.gameId, false);
        const res = await uploadCatalog(info);
        if (!res.ok) {
          setPublishErrors((prev) => ({ ...prev, [game.gameId]: res.error }));
          pushToast('error', `发布到服务器失败：${res.error}`);
        } else {
          setPublishErrors((prev) => {
            if (!prev[game.gameId]) return prev;
            const next = { ...prev };
            delete next[game.gameId];
            return next;
          });
        }
        await loadGames();
      } catch (err) {
        const msg = errorMessage(err);
        setPublishErrors((prev) => ({ ...prev, [game.gameId]: msg }));
        pushToast('error', `发布到服务器失败：${msg}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, loadGames, pushToast, setGameBusy, uploadCatalog],
  );

  const republish = useCallback(
    async (game: LibraryGame) => {
      const key = `rebuild:${game.gameId}`;
      setGameBusy(key, '正在生成分发包…');
      try {
        const info = await desktop.adminPublishInfo(game.gameId, true);
        pushToast('info', `已重新生成分发包：${fileNameFromPath(info.zipPath)}`);
        const res = await uploadCatalog(info);
        if (!res.ok) {
          setPublishErrors((prev) => ({ ...prev, [game.gameId]: res.error }));
          pushToast('error', `发布到服务器失败：${res.error}`);
        } else {
          setPublishErrors((prev) => {
            if (!prev[game.gameId]) return prev;
            const next = { ...prev };
            delete next[game.gameId];
            return next;
          });
        }
        await loadGames();
      } catch (err) {
        const msg = errorMessage(err);
        setPublishErrors((prev) => ({ ...prev, [game.gameId]: msg }));
        pushToast('error', `重新生成分发包失败：${msg}`);
      } finally {
        clearGameBusy(key);
      }
    },
    [clearGameBusy, loadGames, pushToast, setGameBusy, uploadCatalog],
  );

  const copyToClipboard = useCallback(
    async (text: string, what: string) => {
      if (await copyText(text)) pushToast('success', `${what}已复制`);
      else pushToast('error', `无法访问剪贴板，请手动复制${what}`);
    },
    [pushToast],
  );

  // ---------------------------------------------------------- drag & drop --

  const importZip = useCallback(
    async (zipPath: string) => {
      if (!desktopMode) {
        pushToast('error', '此功能仅桌面客户端可用');
        return;
      }
      setImportingZip(zipPath);
      try {
        const outcome = await desktop.importCrewpack(zipPath, displayName);
        if (outcome.warning) {
          pushToast('warn', `已导入「${outcome.game.title}」，但 GBE 尚未就绪：${outcome.warning}`);
        } else {
          pushToast('success', `已导入并准备就绪：${outcome.game.title}`);
        }
        await loadGames();
      } catch (err) {
        pushToast('error', `导入失败：${errorMessage(err)}`);
      } finally {
        setImportingZip('');
      }
    },
    [desktopMode, displayName, loadGames, pushToast],
  );

  const openAdd = useCallback(
    (initial: AddGameInitial) => {
      if (!desktopMode) {
        pushToast('error', '此功能仅桌面客户端可用');
        return;
      }
      setAddInitial(initial);
      setAddSeq((n) => n + 1);
      setAddOpen(true);
    },
    [desktopMode, pushToast],
  );

  const dropSeqRef = useRef(0);
  useEffect(() => {
    if (!dropRequest || dropRequest.seq === dropSeqRef.current) return;
    dropSeqRef.current = dropRequest.seq;
    onDropHandled();
    if (dropRequest.kind === 'zip') {
      void importZip(dropRequest.path);
    } else if (dropRequest.kind === 'dir') {
      openAdd({ tab: 'source', sourceDir: dropRequest.path });
    }
  }, [dropRequest, importZip, onDropHandled, openAdd]);

  // ------------------------------------------------------------- derived --

  const catalogBySlug = useMemo(() => {
    const map: Record<string, CatalogGame> = {};
    for (const g of catalog) map[g.slug] = g;
    return map;
  }, [catalog]);

  // --------------------------------------------------------------- render --

  return (
    <div className="view library-view">
      <div className="view-head">
        <h1>游戏库</h1>
        <div className="view-actions">
          <IconButton
            label="平台游戏清单"
            tipAlign="end"
            onClick={() => {
              setCatalogOpen(true);
              void loadCatalog();
            }}
          >
            <IconList />
          </IconButton>
          <IconButton label="添加游戏" tone="primary" tipAlign="end" onClick={() => openAdd({ tab: isAdmin ? 'source' : 'zip' })}>
            <IconPlus />
          </IconButton>
        </div>
      </div>

      {!desktopMode ? (
        <Notice kind="warn">游戏库仅桌面客户端可用：请在 Crew Platform 桌面客户端中导入、安装 GBE 与启动游戏。</Notice>
      ) : null}

      {importingZip ? (
        <div className="import-banner">
          <Spinner label={`正在导入并准备 GBE：${fileNameFromPath(importingZip)}`} />
        </div>
      ) : null}

      {gameError ? (
        <Notice kind="error" title="读取本地游戏库失败" onRetry={() => void loadGames()} retryLabel="重试">
          {gameError}
        </Notice>
      ) : null}

      {desktopMode && gamesLoading && games.length === 0 && !gameError ? <Spinner label="正在读取游戏库…" /> : null}

      {desktopMode && !gameError && !gamesLoading && games.length === 0 ? (
        <EmptyState title="还没有游戏">
          <IconButton label="添加游戏" tone="primary" onClick={() => openAdd({ tab: isAdmin ? 'source' : 'zip' })}>
            <IconPlus />
          </IconButton>
        </EmptyState>
      ) : null}

      {games.length > 0 ? (
        <div className="game-grid">
          {games.map((game) => {
            const cat = catalogBySlug[game.gameId];
            const run = running[game.gameId];
            const result = verifyResults[game.gameId];
            const pubErr = publishErrors[game.gameId];
            const gameBusy = isBusy(game.gameId);
            const launchLabel = busy[`launch:${game.gameId}`];
            const actionLabel = Object.keys(busy)
              .filter((k) => k.endsWith(`:${game.gameId}`) && !k.startsWith('launch:'))
              .map((k) => busy[k])[0];
            const installed = game.compat.state === 'installed';
            return (
              <article key={game.gameId} className={`game-card${gameBusy ? ' is-busy' : ''}`}>
                <header className="game-card-head">
                  <h3 className="game-title">{game.title}</h3>
                  <span className="game-version">v{game.version || '—'}</span>
                </header>

                <div className="badge-row">
                  <Badge tone={game.mode === 'source' ? 'accent' : 'neutral'} tip={`CrewPack 模式：${modeLabel(game.mode)}`}>
                    {modeLabel(game.mode)}
                  </Badge>
                  <Badge
                    tone={compatTone(game.compat.state)}
                    tip={game.compat.message || 'GBE 状态未知'}
                  >
                    {compatLabel(game)}
                  </Badge>
                  {run ? (
                    <Badge tone="ok" tip={`运行中：PID ${run.pid}${run.launchVia ? `，经 ${run.launchVia === 'loader' ? 'steamclient_loader_x64.exe' : '游戏 exe'}` : ''}`}>
                      运行中 {formatDuration(Math.max(0, Date.now() - run.startedAtMs))}
                    </Badge>
                  ) : null}
                  {cat ? (
                    <Badge
                      tone={cat.latestVersion === game.version ? 'neutral' : 'warn'}
                      tip={
                        cat.latestVersion === game.version
                          ? `平台登记版本 v${cat.latestVersion}（与本地一致）`
                          : `平台登记版本 v${cat.latestVersion}，本地为 v${game.version}`
                      }
                    >
                      平台 v{cat.latestVersion}
                    </Badge>
                  ) : null}
                  {pubErr ? (
                    <Badge tone="danger" tip={`上次发布失败：${pubErr}`}>
                      发布失败
                    </Badge>
                  ) : null}
                </div>

                <div className="game-meta">
                  <span>{game.gameId}</span>
                  <span>AppID {game.steamAppId}</span>
                </div>
                <div className={`game-status status-${compatTone(game.compat.state)}`}>{game.compat.message}</div>
                {actionLabel ? <div className="game-working">{actionLabel}</div> : null}
                {result ? (
                  <div className={`game-verify ${result.ok ? 'ok' : 'bad'}`}>
                    {result.ok
                      ? '校验通过'
                      : `校验未通过（${result.issues.length}）：${result.issues.slice(0, 3).join('；')}${result.issues.length > 3 ? '…' : ''}`}
                  </div>
                ) : null}

                {isAdmin && game.distZipPath ? (
                  <div className="game-dist">
                    <span className="dist-label">分发包</span>
                    <code className="dist-path">{game.distZipPath}</code>
                    <IconButton
                      label="复制分发包路径"
                      tipAlign="end"
                      onClick={() => void copyToClipboard(game.distZipPath as string, '分发包路径')}
                    >
                      <IconCopy width={15} height={15} />
                    </IconButton>
                    <IconButton
                      label="打开分发包所在文件夹"
                      tipAlign="end"
                      onClick={() => {
                        desktop.openInstallSubdir('dist').catch((err: unknown) => pushToast('error', `打开目录失败：${errorMessage(err)}`));
                      }}
                    >
                      <IconFolder width={15} height={15} />
                    </IconButton>
                  </div>
                ) : null}

                <div className="game-actions">
                  <button
                    type="button"
                    className="btn btn-primary game-launch"
                    disabled={(gameBusy && !launchLabel) || !!launchLabel || !!run}
                    onClick={() => void onLaunchClick(game)}
                  >
                    {launchLabel ? '正在启动…' : run ? '运行中' : '启动'}
                  </button>
                  <div className="game-icons">
                    <IconButton
                      label="校验 GBE"
                      disabled={gameBusy}
                      onClick={() => void verifyGbe(game)}
                    >
                      <IconShieldCheck />
                    </IconButton>
                    {installed ? (
                      <IconButton label="修复 GBE" disabled={gameBusy} onClick={() => void repairGbe(game)}>
                        <IconWrench />
                      </IconButton>
                    ) : (
                      <IconButton
                        label={
                          settings.overlay
                            ? '安装 GBE（steamclient 模式，经 loader 启动，不替换原文件）'
                            : '安装 GBE（regular 模式，替换 steam_api64.dll）'
                        }
                        disabled={gameBusy}
                        onClick={() => void installGbe(game, game.compat.state === 'needs_repair')}
                      >
                        <IconDownload />
                      </IconButton>
                    )}
                    {installed ? (
                      <IconButton
                        label="卸载 GBE（恢复原始文件）"
                        tone="danger"
                        disabled={gameBusy}
                        onClick={() => setUninstallTarget(game)}
                      >
                        <IconShieldOff />
                      </IconButton>
                    ) : null}
                    <IconButton label="打开游戏目录" disabled={gameBusy} onClick={() => void openDir(game)}>
                      <IconFolder />
                    </IconButton>
                    <IconButton
                      label="删除游戏（从本地库移除整个目录）"
                      tone="danger"
                      disabled={gameBusy || !!run}
                      onClick={() => setDeleteTarget(game)}
                    >
                      <IconTrash />
                    </IconButton>
                    {isAdmin ? (
                      <>
                        {game.distZipPath ? (
                          <>
                            <IconButton
                              label={
                                pubErr
                                  ? `重新上传游戏信息到平台（上次失败：${pubErr}）`
                                  : '重新上传游戏信息到平台（使用现有分发包）'
                              }
                              tone={pubErr ? 'danger' : 'primary'}
                              disabled={gameBusy}
                              onClick={() => void publishExisting(game)}
                            >
                              <IconUpload />
                            </IconButton>
                            <IconButton
                              label="重新生成分发包并发布（只打包原始文件，不含 GBE 注入文件）"
                              disabled={gameBusy}
                              onClick={() => void republish(game)}
                            >
                              <IconPackage />
                            </IconButton>
                          </>
                        ) : (
                          <IconButton
                            label={
                              pubErr
                                ? `生成分发包并发布到平台（上次失败：${pubErr}）`
                                : '生成分发包并发布到平台'
                            }
                            tone={pubErr ? 'danger' : 'primary'}
                            disabled={gameBusy}
                            onClick={() => void republish(game)}
                          >
                            <IconPackage />
                          </IconButton>
                        )}
                      </>
                    ) : null}
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      ) : null}

      {/* Launch pre-check modal when GBE is not ready */}
      {launchBlock ? (
        <Modal
          title="启动前需要处理 GBE"
          onClose={() => setLaunchBlock(null)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setLaunchBlock(null)}>
                取消
              </button>
              <button
                type="button"
                className="btn"
                onClick={() => {
                  const g = launchBlock.game;
                  setLaunchBlock(null);
                  void launchWithVpn(g, true);
                }}
              >
                仍然启动
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => {
                  const g = launchBlock.game;
                  setLaunchBlock(null);
                  if (g.compat.state === 'needs_repair') void repairGbe(g);
                  else void installGbe(g, false);
                }}
              >
                {launchBlock.game.compat.state === 'needs_repair' ? '修复 GBE' : '安装 GBE'}
              </button>
            </>
          }
        >
          <p className="modal-text">{launchBlock.message}</p>
          <p className="modal-text">「{launchBlock.game.title}」的 GBE 尚未安装或需要修复。建议先安装/修复后再启动（仍会按需自动连接 VPN）。</p>
        </Modal>
      ) : null}

      {/* VPN could not be started before the game: offer 「仍然启动 / 取消」 (no auto retry) */}
      {vpnFailed ? (
        <Modal
          title="VPN 连接失败"
          onClose={() => setVpnFailed(null)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setVpnFailed(null)}>
                取消
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => {
                  const f = vpnFailed;
                  setVpnFailed(null);
                  void launchWithoutVpn(f.game, f.force);
                }}
              >
                仍然启动
              </button>
            </>
          }
        >
          <p className="modal-text">
            VPN 连接失败（{vpnFailed.error.replace(/[。.]+$/u, '')}）。仍然启动游戏？
          </p>
        </Modal>
      ) : null}

      {uninstallTarget ? (
        <Modal
          title="卸载 GBE"
          onClose={() => setUninstallTarget(null)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setUninstallTarget(null)}>
                取消
              </button>
              <button type="button" className="btn btn-danger" onClick={() => void confirmUninstall()}>
                卸载
              </button>
            </>
          }
        >
          <p className="modal-text">
            将卸载「{uninstallTarget.title}」的 GBE（恢复被替换的文件并移除 GBE 注入内容）。游戏本体保留，卸载后需重新安装 GBE 才能启动。
          </p>
        </Modal>
      ) : null}

      {deleteTarget ? (
        <Modal
          title="删除游戏"
          onClose={() => setDeleteTarget(null)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setDeleteTarget(null)}>
                取消
              </button>
              <button type="button" className="btn btn-danger" onClick={() => void confirmRemove()}>
                删除
              </button>
            </>
          }
        >
          <p className="modal-text">
            将从本地库删除「{deleteTarget.title}」及其 GBE 状态、备份（整个目录：{deleteTarget.rootDir}）。此操作不可撤销。
          </p>
        </Modal>
      ) : null}

      {catalogOpen ? (
        <Modal title="平台游戏清单" wide onClose={() => setCatalogOpen(false)} footer={<button type="button" className="btn" onClick={() => setCatalogOpen(false)}>关闭</button>}>
          {catalogError ? (
            <Notice kind="error" title="读取平台游戏清单失败" onRetry={() => void loadCatalog()} retryLabel="重试">
              {catalogError}
            </Notice>
          ) : null}
          {!catalogError && catalog.length === 0 ? <EmptyState title="平台清单为空" /> : null}
          <ul className="catalog-list">
            {catalog.map((g) => (
              <li key={g.slug} className="catalog-item">
                <div className="catalog-head">
                  <span className="catalog-title">{g.title}</span>
                  <span className="catalog-version">v{g.latestVersion}</span>
                  <span className="catalog-slug">{g.slug}</span>
                </div>
                {g.description ? <div className="catalog-desc">{g.description}</div> : null}
                {g.distributionNote ? <div className="catalog-note">{g.distributionNote}</div> : null}
                <div className="catalog-sha">
                  <code>{g.packageSha256 || '（无 SHA-256）'}</code>
                  {g.packageSha256 ? (
                    <IconButton label="复制整包 SHA-256" onClick={() => void copyToClipboard(g.packageSha256, 'SHA-256')}>
                      <IconCopy width={15} height={15} />
                    </IconButton>
                  ) : null}
                </div>
                <div className="catalog-time">更新于 {formatDateTime(g.updatedAt)}</div>
              </li>
            ))}
          </ul>
        </Modal>
      ) : null}

      {addOpen ? (
        <AddGameModal
          key={addSeq}
          api={api}
          isAdmin={isAdmin}
          displayName={displayName}
          initial={addInitial}
          pushToast={pushToast}
          onClose={() => setAddOpen(false)}
          onChanged={refresh}
        />
      ) : null}
    </div>
  );
}

// ---------------------------------------------------------------- add game --

interface AddGameInitial {
  tab: 'zip' | 'source';
  sourceDir?: string;
  zipPath?: string;
}

interface AddResultState {
  messages: string[];
  warning: string | null;
  publish?: { info: PublishInfo; ok: boolean; error: string };
}

interface AddGameModalProps {
  api: CrewApi;
  isAdmin: boolean;
  displayName: string;
  initial: AddGameInitial;
  pushToast: PushToast;
  onClose: () => void;
  onChanged: () => Promise<void>;
}

function AddGameModal({ api, isAdmin, displayName, initial, pushToast, onClose, onChanged }: AddGameModalProps) {
  const [tab, setTab] = useState<'zip' | 'source'>(initial.tab);
  const [zipPath, setZipPath] = useState(initial.zipPath ?? '');
  const [sourceDir, setSourceDir] = useState(initial.sourceDir ?? '');
  const [title, setTitle] = useState('');
  const [gameId, setGameId] = useState('');
  const [version, setVersion] = useState('1.0.0');
  const [appId, setAppId] = useState('480');
  const [exe, setExe] = useState('');
  const [workingDir, setWorkingDir] = useState('.');
  const [argsText, setArgsText] = useState('');
  const [notes, setNotes] = useState('');
  const [exeCandidates, setExeCandidates] = useState<string[]>([]);
  const [scanning, setScanning] = useState(false);
  const [scanError, setScanError] = useState('');
  const [busy, setBusy] = useState<'' | 'import' | 'submit' | 'publish' | 'scan'>('');
  const [formError, setFormError] = useState('');
  const [result, setResult] = useState<AddResultState | null>(null);
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const scanDir = useCallback(async (dir: string) => {
    const d = dir.trim();
    if (!d) return;
    setScanning(true);
    setBusy('scan');
    setScanError('');
    try {
      const scan = await desktop.scanSourceDir(d);
      if (!mountedRef.current) return;
      setExeCandidates(scan.exeCandidates);
      if (scan.title) setTitle(scan.title);
      if (scan.gameId) setGameId(isAdmin ? slugifyGameId(scan.gameId) : scan.gameId);
      if (scan.suggestedExe) setExe(scan.suggestedExe);
      if (scan.exeCandidates.length === 0) setScanError('未在目录中找到可执行文件（.exe），请手动填写启动 exe');
    } catch (err) {
      if (mountedRef.current) setScanError(errorMessage(err));
    } finally {
      if (mountedRef.current) {
        setScanning(false);
        setBusy('');
      }
    }
  }, [isAdmin]);

  useEffect(() => {
    if (initial.sourceDir) void scanDir(initial.sourceDir);
    // Only on mount: initial values are fixed for a given modal instance.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pickZip = async () => {
    try {
      const picked = await desktop.pickFile('选择 CrewPack 分发包', ['zip']);
      if (picked) {
        setZipPath(picked);
        setFormError('');
      }
    } catch (err) {
      setFormError(errorMessage(err));
    }
  };

  const pickDir = async () => {
    try {
      const picked = await desktop.pickDirectory('选择源游戏目录');
      if (picked) {
        setSourceDir(picked);
        setFormError('');
        void scanDir(picked);
      }
    } catch (err) {
      setFormError(errorMessage(err));
    }
  };

  const submitZip = async () => {
    if (busy) return;
    const z = zipPath.trim();
    if (!z) {
      setFormError('请选择或填写 CrewPack 分发包（.zip）');
      return;
    }
    setBusy('import');
    setFormError('');
    try {
      const outcome = await desktop.importCrewpack(z, displayName);
      pushToast(
        outcome.warning ? 'warn' : 'success',
        outcome.warning ? `已导入「${outcome.game.title}」，但 GBE 尚未就绪` : `已导入并准备就绪：${outcome.game.title}`,
      );
      await onChanged();
      setResult({ messages: outcome.messages, warning: outcome.warning });
    } catch (err) {
      setFormError(`导入失败：${errorMessage(err)}`);
    } finally {
      setBusy('');
    }
  };

  const submitSource = async () => {
    if (busy) return;
    const sd = sourceDir.trim();
    const t = title.trim();
    const gid = gameId.trim();
    const ver = version.trim();
    const x = exe.trim();
    const appNum = Number(appId);
    if (!sd) return setFormError('请选择或填写源游戏目录');
    if (!t) return setFormError('请填写游戏标题');
    if (isAdmin ? !isValidSlug(gid) : !isValidGameId(gid)) {
      return setFormError(
        isAdmin
          ? 'gameId 将作为平台 slug：仅小写字母/数字/连字符，2–48 位，且以字母或数字开头'
          : 'gameId 需为 2–64 位小写字母/数字/./_/-，且以字母或数字开头',
      );
    }
    if (!isValidVersion(ver)) return setFormError('version 需为 1–64 位字母/数字/./_/+/-，且以字母或数字开头');
    if (!x) return setFormError('请填写启动 exe（相对游戏目录的路径，用 / 分隔）');
    if (!Number.isInteger(appNum) || appNum < 1 || appNum > 4294967295) return setFormError('AppId 需为 1..4294967295 的正整数');
    const args = argsText
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter((s) => s.length > 0);
    setBusy('submit');
    setFormError('');
    try {
      if (isAdmin) {
        const add = await desktop.adminAddGame({
          sourceDir: sd,
          title: t,
          gameId: gid,
          version: ver,
          exe: x,
          appId: appNum,
          workingDir: workingDir.trim() || '.',
          args: args.length ? args : undefined,
          notes: notes.trim() || undefined,
          accountName: displayName,
        });
        if (add.warning) pushToast('warn', `已添加「${add.title}」，但 GBE 尚未就绪：${add.warning}`);
        else pushToast('success', `已添加「${add.title}」并准备就绪，分发包已生成`);
        await onChanged();
        // Publish game info to the server catalog (POST, PUT on conflict).
        let pub = { info: add, ok: false, error: '' };
        try {
          const res = await api.upsertCatalog(buildCatalogPayload(add));
          pub = { info: add, ok: true, error: '' };
          pushToast(
            'success',
            res.created
              ? `已上传游戏信息：${res.game.title} v${res.game.latestVersion}`
              : `已更新平台游戏信息：${res.game.title} v${res.game.latestVersion}`,
          );
          await onChanged();
        } catch (err) {
          pub = { info: add, ok: false, error: errorMessage(err) };
          pushToast('error', `上传游戏信息失败：${pub.error}`);
        }
        setResult({ messages: add.messages, warning: add.warning, publish: pub });
      } else {
        const outcome = await desktop.importSource({
          sourceDir: sd,
          title: t,
          gameId: gid,
          version: ver,
          exe: x,
          appId: appNum,
          workingDir: workingDir.trim() || '.',
          args: args.length ? args : undefined,
          notes: notes.trim() || undefined,
          accountName: displayName,
        });
        pushToast(
          outcome.warning ? 'warn' : 'success',
          outcome.warning ? `已导入「${outcome.game.title}」，但 GBE 尚未就绪` : `已导入并准备就绪：${outcome.game.title}`,
        );
        await onChanged();
        setResult({ messages: outcome.messages, warning: outcome.warning });
      }
    } catch (err) {
      setFormError(`${isAdmin ? '添加并发布' : '添加游戏'}失败：${errorMessage(err)}`);
    } finally {
      setBusy('');
    }
  };

  const retryPublish = async () => {
    const info = result?.publish?.info;
    if (!info || busy) return;
    setBusy('publish');
    try {
      const res = await api.upsertCatalog(buildCatalogPayload(info));
      pushToast(
        'success',
        res.created ? `已上传游戏信息：${res.game.title} v${res.game.latestVersion}` : `已更新平台游戏信息：${res.game.title} v${res.game.latestVersion}`,
      );
      setResult((prev) => (prev ? { ...prev, publish: { info, ok: true, error: '' } } : prev));
      await onChanged();
    } catch (err) {
      const msg = errorMessage(err);
      pushToast('error', `上传游戏信息失败：${msg}`);
      setResult((prev) => (prev ? { ...prev, publish: { info, ok: false, error: msg } } : prev));
    } finally {
      setBusy('');
    }
  };

  const copyText2 = async (text: string, what: string) => {
    if (await copyText(text)) pushToast('success', `${what}已复制`);
    else pushToast('error', `无法访问剪贴板，请手动复制${what}`);
  };

  const footer = result ? (
    <button type="button" className="btn btn-primary" onClick={onClose}>
      完成
    </button>
  ) : (
    <>
      <button type="button" className="btn" onClick={onClose} disabled={busy !== ''}>
        取消
      </button>
      {tab === 'zip' ? (
        <button type="button" className="btn btn-primary" onClick={() => void submitZip()} disabled={busy !== ''}>
          {busy === 'import' ? '正在导入并准备 GBE…' : '导入'}
        </button>
      ) : (
        <button type="button" className="btn btn-primary" onClick={() => void submitSource()} disabled={busy !== ''}>
          {busy === 'submit' ? (isAdmin ? '正在添加并发布…' : '正在导入并准备 GBE…') : isAdmin ? '添加并发布' : '添加游戏'}
        </button>
      )}
    </>
  );

  return (
    <Modal title="添加游戏" onClose={onClose} footer={footer}>
      {result ? (
        <div className="add-result">
          {result.warning ? <Notice kind="warn">{result.warning}</Notice> : null}
          {result.publish?.ok ? (
            <Notice kind="success">
              <span className="inline-icon">
                <IconCheck width={15} height={15} />
              </span>
              已上传游戏信息到平台
            </Notice>
          ) : null}
          {result.publish && !result.publish.ok ? (
            <Notice kind="error" title="上传游戏信息失败">
              <div className="publish-error-row">
                <span>{result.publish.error}</span>
                <button type="button" className="btn btn-primary btn-small" onClick={() => void retryPublish()} disabled={busy !== ''}>
                  {busy === 'publish' ? '上传中…' : '发布到服务器'}
                </button>
              </div>
            </Notice>
          ) : null}
          {result.messages.length > 0 ? (
            <ul className="result-lines">
              {result.messages.map((m, i) => (
                <li key={i}>{m}</li>
              ))}
            </ul>
          ) : null}
          {result.publish ? (
            <div className="dist-box">
              <div className="dist-box-label">分发包</div>
              <code className="dist-box-path">{result.publish.info.zipPath}</code>
              <div className="dist-box-actions">
                <button
                  type="button"
                  className="btn btn-ghost btn-small"
                  onClick={() => void copyText2(result.publish?.info.zipPath ?? '', '分发包路径')}
                >
                  <IconCopy width={14} height={14} />
                  <span>复制路径</span>
                </button>
                <button
                  type="button"
                  className="btn btn-ghost btn-small"
                  onClick={() =>
                    desktop.openInstallSubdir('dist').catch((err: unknown) => pushToast('error', `打开目录失败：${errorMessage(err)}`))
                  }
                >
                  <IconFolder width={14} height={14} />
                  <span>打开所在文件夹</span>
                </button>
              </div>
            </div>
          ) : null}
        </div>
      ) : (
        <form className="add-form" onSubmit={(e) => e.preventDefault()}>
          <div className="login-tabs add-tabs" role="tablist" aria-label="来源">
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'zip'}
              className={`login-tab ${tab === 'zip' ? 'active' : ''}`}
              onClick={() => {
                setTab('zip');
                setFormError('');
              }}
            >
              CrewPack 分发包
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'source'}
              className={`login-tab ${tab === 'source' ? 'active' : ''}`}
              onClick={() => {
                setTab('source');
                setFormError('');
              }}
            >
              源游戏目录
            </button>
            <InfoTip
              tip={tab === 'zip' ? '也可以直接把 .zip 分发包拖进客户端窗口，自动导入并准备 GBE。' : '选择游戏根目录后会自动扫描并推断标题、gameId 与启动 exe，确认无误即可。'}
              side="bottom"
              align="end"
              className="add-tip"
            >
              <span className="info-dot" tabIndex={0} aria-label="提示">
                i
              </span>
            </InfoTip>
          </div>

          {tab === 'zip' ? (
            <>
              <Field label="CrewPack 分发包（.zip）">
                <div className="input-with-btn">
                  <input
                    type="text"
                    value={zipPath}
                    onChange={(e) => setZipPath(e.target.value)}
                    placeholder="例如 D:\Packs\meldown-1.0.0.crewpack.zip"
                    spellCheck={false}
                    disabled={busy !== ''}
                  />
                  <button type="button" className="btn btn-ghost btn-small" onClick={() => void pickZip()} disabled={busy !== ''}>
                    选择 zip…
                  </button>
                </div>
              </Field>
              <div className="add-note">导入后会自动准备 GBE（steamclient 模式，账号名使用当前显示名「{displayName}」），完成后即可直接启动。</div>
            </>
          ) : (
            <>
              <Field label="源游戏目录">
                <div className="input-with-btn">
                  <input
                    type="text"
                    value={sourceDir}
                    onChange={(e) => setSourceDir(e.target.value)}
                    placeholder="例如 D:\Games\MyGame"
                    spellCheck={false}
                    disabled={busy !== ''}
                  />
                  <button type="button" className="btn btn-ghost btn-small" onClick={() => void pickDir()} disabled={busy !== ''}>
                    选择目录…
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost btn-small"
                    onClick={() => void scanDir(sourceDir)}
                    disabled={busy !== '' || scanning || !sourceDir.trim()}
                  >
                    {scanning ? '扫描中…' : '重新扫描'}
                  </button>
                </div>
              </Field>
              {scanError ? <Notice kind="warn">{scanError}</Notice> : null}
              <div className="form-grid">
                <Field label="标题">
                  <input type="text" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="游戏标题" disabled={busy !== ''} />
                </Field>
                <Field label="gameId">
                  <input
                    type="text"
                    value={gameId}
                    onChange={(e) => setGameId(e.target.value)}
                    placeholder={isAdmin ? '如 my-game' : '如 my-game'}
                    spellCheck={false}
                    disabled={busy !== ''}
                  />
                </Field>
                <Field label="版本">
                  <input type="text" value={version} onChange={(e) => setVersion(e.target.value)} placeholder="1.0.0" spellCheck={false} disabled={busy !== ''} />
                </Field>
                <Field label="AppId">
                  <input type="text" value={appId} onChange={(e) => setAppId(e.target.value)} inputMode="numeric" placeholder="480" disabled={busy !== ''} />
                </Field>
              </div>
              <Field label="启动 exe（相对游戏目录）">
                <input
                  type="text"
                  value={exe}
                  onChange={(e) => setExe(e.target.value)}
                  placeholder="如 DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe"
                  spellCheck={false}
                  list="crew-exe-candidates"
                  disabled={busy !== ''}
                />
                <datalist id="crew-exe-candidates">
                  {exeCandidates.map((c) => (
                    <option key={c} value={c} />
                  ))}
                </datalist>
              </Field>
              <details className="add-more">
                <summary>
                  <IconChevronDownSmall />
                  <span>更多选项</span>
                </summary>
                <div className="form-grid">
                  <Field label="工作目录（相对游戏目录，默认 .）">
                    <input type="text" value={workingDir} onChange={(e) => setWorkingDir(e.target.value)} spellCheck={false} disabled={busy !== ''} />
                  </Field>
                  <Field label="备注（可选）">
                    <input type="text" value={notes} onChange={(e) => setNotes(e.target.value)} disabled={busy !== ''} />
                  </Field>
                </div>
                <Field label="启动参数（可选，每行一个）">
                  <textarea rows={2} value={argsText} onChange={(e) => setArgsText(e.target.value)} disabled={busy !== ''} />
                </Field>
              </details>
            </>
          )}

          {formError ? <Notice kind="error">{formError}</Notice> : null}
        </form>
      )}
    </Modal>
  );
}

function IconChevronDownSmall() {
  return (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M6 9l6 6 6-6" />
    </svg>
  );
}
