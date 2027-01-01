import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import type { CrewApi } from '../lib/api';
import { chatWsUrl } from '../lib/api';
import { HISTORY_PAGE_SIZE, MAX_MESSAGE_LENGTH, isNearBottom, mergeMessages, prependOlder, validateOutgoing } from '../lib/chat';
import { ChatSocket, type SocketStatus } from '../lib/chatSocket';
import { errorText, formatClock, formatDate, formatDateTime } from '../lib/format';
import type { Channel, Message, OnlineUser, PushToast, Session } from '../types';
import { Badge, EmptyState, Notice, Spinner } from './ui';

interface Props {
  api: CrewApi;
  server: string;
  session: Session;
  pushToast: PushToast;
}

function statusSummary(status: SocketStatus): { tone: 'ok' | 'warn' | 'bad' | 'muted'; text: string } {
  switch (status.phase) {
    case 'open':
      return { tone: 'ok', text: '实时连接正常' };
    case 'connecting':
      return { tone: 'warn', text: '正在连接实时通道…' };
    case 'reconnecting': {
      const sec = Math.max(1, Math.round((status.nextRetryMs ?? 1000) / 1000));
      return { tone: 'bad', text: `实时连接已断开，约 ${sec} 秒后自动重连（第 ${status.attempt} 次）` };
    }
    default:
      return { tone: 'muted', text: '实时连接已关闭' };
  }
}

export function ChatView({ api, server, session, pushToast }: Props) {
  const [channels, setChannels] = useState<Channel[]>([]);
  const [channelsError, setChannelsError] = useState<string | null>(null);
  const [channelsLoading, setChannelsLoading] = useState(true);
  const [activeId, setActiveId] = useState('general');
  const [messagesByChannel, setMessagesByChannel] = useState<Record<string, Message[]>>({});
  const [hasMoreByChannel, setHasMoreByChannel] = useState<Record<string, boolean>>({});
  const [loadedByChannel, setLoadedByChannel] = useState<Record<string, boolean>>({});
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [online, setOnline] = useState<OnlineUser[]>([]);
  const [wsStatus, setWsStatus] = useState<SocketStatus>({ phase: 'connecting', attempt: 0, nextRetryMs: null });
  const [input, setInput] = useState('');
  const [sending, setSending] = useState(false);
  const [unread, setUnread] = useState<Record<string, number>>({});
  const [hasNewBelow, setHasNewBelow] = useState(false);
  const [maxLength, setMaxLength] = useState(MAX_MESSAGE_LENGTH);

  const activeIdRef = useRef(activeId);
  activeIdRef.current = activeId;
  const messagesRef = useRef(messagesByChannel);
  messagesRef.current = messagesByChannel;
  const socketRef = useRef<ChatSocket | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const stickRef = useRef(true);
  const prependAnchorRef = useRef<{ height: number; top: number } | null>(null);
  const attemptedRef = useRef<Set<string>>(new Set());
  const loadingOlderRef = useRef(false);
  const composingRef = useRef(false);
  const sendingRef = useRef(false);

  const activeMessages = messagesByChannel[activeId] ?? [];
  const activeCount = activeMessages.length;
  const activeFirstId = activeCount > 0 ? activeMessages[0].id : '';
  const activeChannel = useMemo(() => channels.find((c) => c.id === activeId) ?? null, [channels, activeId]);

  // --- channels -----------------------------------------------------------
  const loadChannels = useCallback(async () => {
    setChannelsLoading(true);
    setChannelsError(null);
    try {
      const list = await api.channels();
      setChannels(list);
      if (list.length > 0 && !list.some((c) => c.id === activeIdRef.current)) {
        setActiveId(list[0].id);
      }
    } catch (err) {
      setChannelsError(errorText(err));
    } finally {
      setChannelsLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void loadChannels();
  }, [loadChannels]);

  // --- history ------------------------------------------------------------
  const loadLatest = useCallback(
    async (channelId: string): Promise<boolean> => {
      setHistoryLoading(true);
      setHistoryError(null);
      try {
        const page = await api.messages(channelId, { limit: HISTORY_PAGE_SIZE });
        setMessagesByChannel((prev) => {
          const merged = mergeMessages(prev[channelId] ?? [], page.messages);
          return { ...prev, [channelId]: merged };
        });
        setHasMoreByChannel((prev) => ({ ...prev, [channelId]: page.hasMore }));
        setLoadedByChannel((prev) => ({ ...prev, [channelId]: true }));
        return true;
      } catch (err) {
        setHistoryError(errorText(err));
        return false;
      } finally {
        setHistoryLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    if (!activeId) return;
    if (loadedByChannel[activeId] || attemptedRef.current.has(activeId)) return;
    attemptedRef.current.add(activeId);
    void loadLatest(activeId).then((ok) => {
      if (!ok) attemptedRef.current.delete(activeId);
    });
  }, [activeId, loadedByChannel, loadLatest]);

  const handleRetryHistory = () => {
    attemptedRef.current.delete(activeId);
    void loadLatest(activeId);
  };

  const handleLoadOlder = useCallback(async () => {
    const channel = activeIdRef.current;
    const list = messagesRef.current[channel] ?? [];
    if (loadingOlderRef.current || list.length === 0) return;
    const el = scrollRef.current;
    if (el) prependAnchorRef.current = { height: el.scrollHeight, top: el.scrollTop };
    loadingOlderRef.current = true;
    setLoadingOlder(true);
    try {
      const page = await api.messages(channel, { before: list[0].id, limit: HISTORY_PAGE_SIZE });
      setMessagesByChannel((prev) => ({ ...prev, [channel]: prependOlder(prev[channel] ?? [], page.messages) }));
      setHasMoreByChannel((prev) => ({ ...prev, [channel]: page.hasMore }));
    } catch (err) {
      prependAnchorRef.current = null;
      pushToast('error', `加载更早消息失败：${errorText(err)}`);
    } finally {
      loadingOlderRef.current = false;
      setLoadingOlder(false);
    }
  }, [api, pushToast]);

  // --- meta (chatMaxLength) ----------------------------------------------
  useEffect(() => {
    let cancelled = false;
    api
      .meta()
      .then((meta) => {
        if (!cancelled && meta && typeof meta.chatMaxLength === 'number' && meta.chatMaxLength > 0) {
          setMaxLength(meta.chatMaxLength);
        }
      })
      .catch(() => {
        // Optional refinement only; fall back to the contract default 2000.
      });
    return () => {
      cancelled = true;
    };
  }, [api]);

  // --- websocket ----------------------------------------------------------
  useEffect(() => {
    const socket = new ChatSocket(chatWsUrl(server, session.token), {
      onStatus: (status) => setWsStatus(status),
      onHello: (list) => setOnline(list),
      onPresence: (list) => setOnline(list),
      onMessage: (msg) => {
        setMessagesByChannel((prev) => {
          const current = prev[msg.channelId] ?? [];
          const merged = mergeMessages(current, [msg]);
          if (merged.length === current.length && merged.every((m, i) => m === current[i])) return prev;
          return { ...prev, [msg.channelId]: merged };
        });
        if (msg.channelId === activeIdRef.current) {
          if (!stickRef.current) setHasNewBelow(true);
        } else {
          setUnread((prev) => ({ ...prev, [msg.channelId]: (prev[msg.channelId] ?? 0) + 1 }));
        }
      },
      onServerError: (_code, message) => {
        pushToast('error', `消息发送失败：${message}`);
      },
    });
    socketRef.current = socket;
    socket.start();
    return () => {
      socket.stop();
      if (socketRef.current === socket) socketRef.current = null;
    };
  }, [server, session.token, pushToast]);

  // --- scrolling ----------------------------------------------------------
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const anchor = prependAnchorRef.current;
    if (anchor) {
      prependAnchorRef.current = null;
      el.scrollTop = anchor.top + (el.scrollHeight - anchor.height);
      stickRef.current = false;
      return;
    }
    if (stickRef.current) {
      el.scrollTop = el.scrollHeight;
      setHasNewBelow(false);
    }
  }, [activeId, activeCount, activeFirstId]);

  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const near = isNearBottom({ scrollTop: el.scrollTop, scrollHeight: el.scrollHeight, clientHeight: el.clientHeight });
    stickRef.current = near;
    if (near) setHasNewBelow(false);
  };

  const jumpToBottom = () => {
    const el = scrollRef.current;
    if (!el) return;
    stickRef.current = true;
    el.scrollTop = el.scrollHeight;
    setHasNewBelow(false);
  };

  // --- actions ------------------------------------------------------------
  const selectChannel = (id: string) => {
    if (id === activeIdRef.current) return;
    stickRef.current = true;
    setHasNewBelow(false);
    setInput('');
    setUnread((prev) => {
      if (!prev[id]) return prev;
      const next = { ...prev };
      delete next[id];
      return next;
    });
    setActiveId(id);
  };

  const handleSend = useCallback(async () => {
    if (sendingRef.current) return;
    const check = validateOutgoing(input, maxLength);
    if (!check.ok) {
      if (input.trim()) pushToast('warn', check.error);
      return;
    }
    const channel = activeIdRef.current;
    stickRef.current = true;
    const socket = socketRef.current;
    if (socket && socket.isOpen && socket.send({ type: 'chat', channel, content: check.text })) {
      setInput('');
      return;
    }
    // WS unavailable: fall back to HTTP POST. The broadcast copy (if any) is deduped by id.
    sendingRef.current = true;
    setSending(true);
    try {
      const msg = await api.sendMessage(channel, check.text);
      setMessagesByChannel((prev) => ({ ...prev, [channel]: mergeMessages(prev[channel] ?? [], [msg]) }));
      setInput('');
    } catch (err) {
      pushToast('error', `发送失败：${errorText(err)}`);
    } finally {
      sendingRef.current = false;
      setSending(false);
    }
  }, [api, input, maxLength, pushToast]);

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey && !composingRef.current && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void handleSend();
    }
  };

  const retryNow = () => {
    socketRef.current?.retryNow();
  };

  const status = statusSummary(wsStatus);
  const onlineCount = online.length;
  const trimmedLen = input.trim().length;
  const canSend = trimmedLen > 0 && trimmedLen <= maxLength && !sending;

  return (
    <div className="chat-layout">
      <aside className="chat-side">
        <div className="side-block">
          <div className="side-title">频道</div>
          {channelsLoading && channels.length === 0 && <Spinner label="加载频道…" />}
          {channelsError && (
            <Notice kind="error" onRetry={() => void loadChannels()} retryLabel="重试">
              {channelsError}
            </Notice>
          )}
          {channels.map((c) => (
            <button
              key={c.id}
              type="button"
              className={`channel-item ${c.id === activeId ? 'active' : ''}`}
              onClick={() => selectChannel(c.id)}
              aria-label={`频道 ${c.name}`}
            >
              <span className="channel-hash">#</span>
              <span className="channel-name">{c.name}</span>
              {!!unread[c.id] && <span className="unread-dot">{unread[c.id] > 99 ? '99+' : unread[c.id]}</span>}
            </button>
          ))}
          {!channelsLoading && !channelsError && channels.length === 0 && (
            <div className="muted small">服务器上还没有频道，请联系管理员。</div>
          )}
        </div>

        <div className="side-block">
          <div className="side-title">
            在线成员 <span className="online-count">{onlineCount}</span>
          </div>
          {online.length === 0 ? (
            <div className="muted small">暂无在线成员</div>
          ) : (
            <ul className="online-list">
              {online.map((u) => (
                <li key={u.userId} className="online-item" title={`@${u.username}`}>
                  <span className="online-dot" aria-hidden="true" />
                  <span className="online-name">{u.displayName || u.username}</span>
                  {u.userId === session.user.id && <span className="online-me">我</span>}
                </li>
              ))}
            </ul>
          )}
        </div>
      </aside>

      <section className="chat-panel">
        <header className="chat-head">
          <div className="chat-head-left">
            <h2>
              <span className="channel-hash">#</span>
              {activeChannel?.name ?? activeId}
            </h2>
          </div>
          <div className="chat-head-right">
            <Badge tone={status.tone}>{status.text}</Badge>
            {wsStatus.phase !== 'open' && (
              <button type="button" className="btn btn-sm" onClick={retryNow}>
                立即重连
              </button>
            )}
          </div>
        </header>

        <div className="chat-scroll" ref={scrollRef} onScroll={handleScroll}>
          {activeMessages.length > 0 && hasMoreByChannel[activeId] && (
            <div className="load-older">
              <button type="button" className="btn btn-sm" onClick={() => void handleLoadOlder()} disabled={loadingOlder}>
                {loadingOlder ? '加载中…' : '加载更早的消息'}
              </button>
            </div>
          )}
          {activeMessages.length > 0 && !hasMoreByChannel[activeId] && (
            <div className="history-start" aria-hidden="true">
              —
            </div>
          )}

          {activeCount === 0 && historyLoading && <Spinner label="加载历史消息…" />}
          {activeCount === 0 && !historyLoading && historyError && (
            <Notice kind="error" title="加载历史消息失败" onRetry={handleRetryHistory}>
              {historyError}
            </Notice>
          )}
          {activeCount === 0 && !historyLoading && !historyError && loadedByChannel[activeId] && (
            <EmptyState title="还没有消息" />
          )}

          {renderMessageList(activeMessages, session.user.id)}

          {hasNewBelow && (
            <button type="button" className="new-below" onClick={jumpToBottom}>
              有新消息 ↓
            </button>
          )}
        </div>

        <div className="composer">
          <textarea
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={handleKeyDown}
            onCompositionStart={() => {
              composingRef.current = true;
            }}
            onCompositionEnd={() => {
              composingRef.current = false;
            }}
            placeholder="输入消息…"
            rows={2}
            maxLength={maxLength}
            aria-label="消息内容"
          />
          <div className="composer-foot">
            <div className="composer-hints">
              <span className={`char-count ${trimmedLen > maxLength ? 'over' : ''}`}>
                {trimmedLen}/{maxLength}
              </span>
              {wsStatus.phase !== 'open' && <span className="composer-warn">实时通道未连接，发送时将改用 HTTP 提交</span>}
            </div>
            <button type="button" className="btn btn-primary" onClick={() => void handleSend()} disabled={!canSend}>
              {sending ? '发送中…' : '发送'}
            </button>
          </div>
        </div>
      </section>
    </div>
  );
}

function renderMessageList(messages: Message[], selfId: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  let prev: Message | null = null;
  for (const m of messages) {
    const dayChanged = !prev || formatDate(prev.createdAt) !== formatDate(m.createdAt);
    if (dayChanged) {
      nodes.push(
        <div className="date-sep" key={`day-${m.id}`}>
          <span>{formatDate(m.createdAt)}</span>
        </div>,
      );
    }
    const own = m.senderId === selfId;
    const prevTime = prev ? Date.parse(prev.createdAt) : NaN;
    const curTime = Date.parse(m.createdAt);
    const compact =
      !!prev &&
      !dayChanged &&
      prev.senderId === m.senderId &&
      !Number.isNaN(prevTime) &&
      !Number.isNaN(curTime) &&
      Math.abs(curTime - prevTime) < 5 * 60 * 1000;
    nodes.push(
      <div className={`msg ${own ? 'msg-own' : ''} ${compact ? 'msg-compact' : ''}`} key={m.id}>
        <div className="msg-avatar" aria-hidden="true">
          {(m.senderName || '?').slice(0, 1).toUpperCase()}
        </div>
        <div className="msg-main">
          {!compact && (
            <div className="msg-head">
              <span className="msg-sender">
                {m.senderName}
                {own ? '（我）' : ''}
              </span>
              <span className="msg-time" aria-label={formatDateTime(m.createdAt)}>
                {formatClock(m.createdAt)}
              </span>
            </div>
          )}
          <div className="msg-body">{m.content}</div>
        </div>
      </div>,
    );
    prev = m;
  }
  return nodes;
}
