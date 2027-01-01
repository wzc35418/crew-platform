// WebSocket client for /api/v1/ws with heartbeat + exponential backoff reconnect.
// Protocol (docs/CONTRACT.md §2.3):
//   server -> {"type":"hello","online":[...],"onlineCount":N}
//             {"type":"presence","online":[...],"onlineCount":N}
//             {"type":"message","message":Message}
//             {"type":"pong"}
//             {"type":"error","error":"...","message":"..."}
//   client -> {"type":"chat","channel":"general","content":"..."}
//             {"type":"ping"}
import type { Message, OnlineUser } from '../types';
import { nextBackoffMs } from './chat';

export type SocketPhase = 'connecting' | 'open' | 'reconnecting' | 'closed';

export interface SocketStatus {
  phase: SocketPhase;
  /** Consecutive failed attempts (0 while open). */
  attempt: number;
  /** Delay before the next reconnect attempt, while phase === 'reconnecting'. */
  nextRetryMs: number | null;
}

export interface ChatSocketHandlers {
  onStatus(status: SocketStatus): void;
  onHello?(online: OnlineUser[]): void;
  onPresence?(online: OnlineUser[]): void;
  onMessage?(message: Message): void;
  onServerError?(code: string, message: string): void;
}

/** Application-level ping cadence; the server answers {"type":"pong"}. */
export const HEARTBEAT_PING_MS = 20_000;
/** No frame (message/presence/pong) for this long -> assume dead link, reconnect. */
export const LIVENESS_TIMEOUT_MS = 60_000;
const WATCHDOG_TICK_MS = 5_000;

type WebSocketCtor = new (url: string) => WebSocket;

function parseOnline(value: unknown): OnlineUser[] {
  if (!Array.isArray(value)) return [];
  const out: OnlineUser[] = [];
  for (const item of value) {
    if (item && typeof item === 'object') {
      const u = item as Record<string, unknown>;
      const userId = typeof u.userId === 'string' ? u.userId : '';
      const username = typeof u.username === 'string' ? u.username : '';
      if (!userId && !username) continue;
      out.push({
        userId: userId || username,
        username: username || userId,
        displayName: typeof u.displayName === 'string' && u.displayName ? u.displayName : username || userId,
      });
    }
  }
  return out;
}

export class ChatSocket {
  private ws: WebSocket | null = null;
  private stopped = true;
  private attempt = 0;
  private retryTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private watchdogTimer: ReturnType<typeof setInterval> | null = null;
  private lastActivity = 0;

  constructor(
    private readonly url: string,
    private readonly handlers: ChatSocketHandlers,
    private readonly WebSocketImpl: WebSocketCtor = WebSocket,
  ) {}

  get isOpen(): boolean {
    return !!this.ws && this.ws.readyState === 1;
  }

  start(): void {
    this.stopped = false;
    this.attempt = 0;
    this.open();
  }

  stop(): void {
    this.stopped = true;
    this.clearTimers();
    this.dropSocket();
    this.handlers.onStatus({ phase: 'closed', attempt: 0, nextRetryMs: null });
  }

  /** Skip the remaining backoff delay and reconnect immediately. */
  retryNow(): void {
    if (this.stopped) return;
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
    this.dropSocket();
    this.open();
  }

  /** Send a JSON frame. Returns false when the socket is not open. */
  send(payload: unknown): boolean {
    if (!this.isOpen || !this.ws) return false;
    try {
      this.ws.send(JSON.stringify(payload));
      return true;
    } catch {
      return false;
    }
  }

  private dropSocket(): void {
    const ws = this.ws;
    this.ws = null;
    if (!ws) return;
    ws.onopen = null;
    ws.onclose = null;
    ws.onerror = null;
    ws.onmessage = null;
    try {
      ws.close();
    } catch {
      // ignore
    }
  }

  private open(): void {
    if (this.stopped) return;
    this.clearTimers();
    this.handlers.onStatus({ phase: this.attempt === 0 ? 'connecting' : 'reconnecting', attempt: this.attempt, nextRetryMs: null });

    let ws: WebSocket;
    try {
      ws = new this.WebSocketImpl(this.url);
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.attempt = 0;
      this.lastActivity = Date.now();
      this.handlers.onStatus({ phase: 'open', attempt: 0, nextRetryMs: null });
      this.startHeartbeat();
    };

    ws.onmessage = (ev: MessageEvent) => {
      if (this.ws !== ws) return;
      this.lastActivity = Date.now();
      let data: unknown;
      try {
        data = JSON.parse(typeof ev.data === 'string' ? ev.data : String(ev.data));
      } catch {
        return;
      }
      if (!data || typeof data !== 'object') return;
      const frame = data as Record<string, unknown>;
      switch (frame.type) {
        case 'hello':
          this.handlers.onHello?.(parseOnline(frame.online));
          break;
        case 'presence':
          this.handlers.onPresence?.(parseOnline(frame.online));
          break;
        case 'message':
          if (frame.message && typeof frame.message === 'object') {
            this.handlers.onMessage?.(frame.message as Message);
          }
          break;
        case 'error':
          this.handlers.onServerError?.(
            typeof frame.error === 'string' ? frame.error : 'error',
            typeof frame.message === 'string' && frame.message ? frame.message : '服务器返回错误',
          );
          break;
        case 'pong':
          break;
        default:
          break;
      }
    };

    ws.onerror = () => {
      // The close event that follows drives reconnection.
    };

    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.clearTimers();
      if (this.stopped) return;
      this.scheduleReconnect();
    };
  }

  private scheduleReconnect(): void {
    if (this.stopped || this.retryTimer) return;
    this.attempt += 1;
    const delay = nextBackoffMs(this.attempt);
    this.handlers.onStatus({ phase: 'reconnecting', attempt: this.attempt, nextRetryMs: delay });
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      this.open();
    }, delay);
  }

  private startHeartbeat(): void {
    this.clearHeartbeat();
    this.pingTimer = setInterval(() => {
      if (!this.stopped) this.send({ type: 'ping' });
    }, HEARTBEAT_PING_MS);
    this.watchdogTimer = setInterval(() => {
      if (this.stopped || !this.ws) return;
      if (Date.now() - this.lastActivity > LIVENESS_TIMEOUT_MS) {
        // Dead link: drop it and go through the normal backoff path.
        this.dropSocket();
        this.clearTimers();
        this.scheduleReconnect();
      }
    }, WATCHDOG_TICK_MS);
  }

  private clearHeartbeat(): void {
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    if (this.watchdogTimer) {
      clearInterval(this.watchdogTimer);
      this.watchdogTimer = null;
    }
  }

  private clearTimers(): void {
    this.clearHeartbeat();
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
  }
}
