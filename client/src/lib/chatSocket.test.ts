import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ChatSocket, HEARTBEAT_PING_MS, LIVENESS_TIMEOUT_MS, type ChatSocketHandlers, type SocketStatus } from './chatSocket';
import type { Message } from '../types';

class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  readyState = 0;
  readonly url: string;
  sent: string[] = [];
  closed = false;
  onopen: ((ev: unknown) => void) | null = null;
  onclose: ((ev: unknown) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(): void {
    this.closed = true;
    this.readyState = 3;
  }

  // --- test helpers ---
  serverOpen(): void {
    this.readyState = 1;
    this.onopen?.({});
  }

  serverSend(obj: unknown): void {
    this.onmessage?.({ data: JSON.stringify(obj) });
  }

  serverSendRaw(data: string): void {
    this.onmessage?.({ data });
  }

  serverClose(): void {
    this.readyState = 3;
    this.onclose?.({});
  }
}

type FakeCtor = new (url: string) => WebSocket;

function makeHandlers() {
  const statuses: SocketStatus[] = [];
  const hellos: unknown[] = [];
  const presences: unknown[] = [];
  const messages: Message[] = [];
  const errors: Array<{ code: string; message: string }> = [];
  const handlers: ChatSocketHandlers = {
    onStatus: (s) => statuses.push(s),
    onHello: (online) => hellos.push(online),
    onPresence: (online) => presences.push(online),
    onMessage: (m) => messages.push(m),
    onServerError: (code, message) => errors.push({ code, message }),
  };
  return { handlers, statuses, hellos, presences, messages, errors };
}

function makeSocket(handlers: ChatSocketHandlers) {
  return new ChatSocket('ws://127.0.0.1:8080/api/v1/ws?token=t', handlers, FakeWebSocket as unknown as FakeCtor);
}

const sampleMessage: Message = {
  id: 'm1',
  channelId: 'general',
  senderId: 'u1',
  senderName: 'Alice',
  content: 'hello',
  createdAt: '2026-12-30T00:00:00Z',
};

describe('ChatSocket', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeWebSocket.instances = [];
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('connects, reports status and parses hello/presence/message/error frames', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    expect(FakeWebSocket.instances).toHaveLength(1);
    expect(FakeWebSocket.instances[0].url).toBe('ws://127.0.0.1:8080/api/v1/ws?token=t');
    expect(h.statuses[0]).toEqual({ phase: 'connecting', attempt: 0, nextRetryMs: null });

    const ws = FakeWebSocket.instances[0];
    ws.serverOpen();
    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'open', attempt: 0, nextRetryMs: null });
    expect(socket.isOpen).toBe(true);

    ws.serverSend({
      type: 'hello',
      online: [{ userId: 'u1', username: 'alice', displayName: 'Alice' }],
      onlineCount: 1,
    });
    expect(h.hellos).toEqual([[{ userId: 'u1', username: 'alice', displayName: 'Alice' }]]);

    ws.serverSend({ type: 'presence', online: [], onlineCount: 0 });
    expect(h.presences).toEqual([[]]);

    ws.serverSend({ type: 'message', message: sampleMessage });
    expect(h.messages).toEqual([sampleMessage]);

    ws.serverSend({ type: 'error', error: 'rate_limited', message: '发送过于频繁' });
    expect(h.errors).toEqual([{ code: 'rate_limited', message: '发送过于频繁' }]);
  });

  it('ignores malformed frames without crashing', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const ws = FakeWebSocket.instances[0];
    ws.serverOpen();
    ws.serverSendRaw('not json');
    ws.serverSendRaw('null');
    ws.serverSendRaw('[]');
    ws.serverSend({ type: 'pong' });
    ws.serverSend({ type: 'unknown' });
    ws.serverSend({ type: 'message' });
    ws.serverSend({ type: 'hello', online: 'nope' });
    expect(h.messages).toEqual([]);
    expect(h.hellos).toEqual([[]]);
    expect(socket.isOpen).toBe(true);
  });

  it('send() serializes JSON only while open', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    expect(socket.send({ type: 'ping' })).toBe(false);
    socket.start();
    const ws = FakeWebSocket.instances[0];
    expect(socket.send({ type: 'ping' })).toBe(false);
    ws.serverOpen();
    expect(socket.send({ type: 'chat', channel: 'general', content: 'hi' })).toBe(true);
    expect(ws.sent).toEqual([JSON.stringify({ type: 'chat', channel: 'general', content: 'hi' })]);
  });

  it('reconnects with 1s, 2s, 4s ... backoff and resets after a successful open', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const first = FakeWebSocket.instances[0];
    first.serverOpen();
    first.serverClose();

    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'reconnecting', attempt: 1, nextRetryMs: 1000 });
    expect(FakeWebSocket.instances).toHaveLength(1);

    vi.advanceTimersByTime(999);
    expect(FakeWebSocket.instances).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(FakeWebSocket.instances).toHaveLength(2);

    // second attempt fails -> 2s
    FakeWebSocket.instances[1].serverClose();
    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'reconnecting', attempt: 2, nextRetryMs: 2000 });
    vi.advanceTimersByTime(2000);
    expect(FakeWebSocket.instances).toHaveLength(3);

    // third attempt fails -> 4s
    FakeWebSocket.instances[2].serverClose();
    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'reconnecting', attempt: 3, nextRetryMs: 4000 });
    vi.advanceTimersByTime(4000);
    expect(FakeWebSocket.instances).toHaveLength(4);

    // open resets the attempt counter
    FakeWebSocket.instances[3].serverOpen();
    FakeWebSocket.instances[3].serverClose();
    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'reconnecting', attempt: 1, nextRetryMs: 1000 });
  });

  it('caps the reconnect delay at 30s', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const expected = [1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000];
    for (let i = 0; i < expected.length; i++) {
      const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
      ws.serverClose();
      const status = h.statuses[h.statuses.length - 1];
      expect(status.phase).toBe('reconnecting');
      expect(status.nextRetryMs).toBe(expected[i]);
      vi.advanceTimersByTime(expected[i]);
    }
    expect(FakeWebSocket.instances.length).toBe(expected.length + 1);
  });

  it('stop() closes the socket and prevents further reconnects', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const ws = FakeWebSocket.instances[0];
    ws.serverOpen();
    socket.stop();
    expect(ws.closed).toBe(true);
    expect(socket.isOpen).toBe(false);
    expect(h.statuses[h.statuses.length - 1]).toEqual({ phase: 'closed', attempt: 0, nextRetryMs: null });
    ws.serverClose();
    vi.advanceTimersByTime(120000);
    expect(FakeWebSocket.instances).toHaveLength(1);
  });

  it('retryNow() skips the remaining backoff', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    FakeWebSocket.instances[0].serverClose();
    expect(FakeWebSocket.instances).toHaveLength(1);
    socket.retryNow();
    expect(FakeWebSocket.instances).toHaveLength(2);
    // The old timer must not spawn a third socket.
    vi.advanceTimersByTime(5000);
    expect(FakeWebSocket.instances).toHaveLength(2);
  });

  it('sends application-level pings while open', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const ws = FakeWebSocket.instances[0];
    ws.serverOpen();
    vi.advanceTimersByTime(HEARTBEAT_PING_MS);
    expect(ws.sent).toContain(JSON.stringify({ type: 'ping' }));
    socket.stop();
  });

  it('reconnects when the link goes silent for longer than the liveness timeout', () => {
    const h = makeHandlers();
    const socket = makeSocket(h.handlers);
    socket.start();
    const ws = FakeWebSocket.instances[0];
    ws.serverOpen();

    // Server keeps answering pings: stay connected well past the timeout.
    vi.advanceTimersByTime(HEARTBEAT_PING_MS);
    ws.serverSend({ type: 'pong' });
    vi.advanceTimersByTime(HEARTBEAT_PING_MS);
    ws.serverSend({ type: 'pong' });
    vi.advanceTimersByTime(LIVENESS_TIMEOUT_MS - 10_000);
    expect(h.statuses.filter((s) => s.phase === 'reconnecting')).toHaveLength(0);
    expect(FakeWebSocket.instances).toHaveLength(1);

    // Now go silent: the watchdog must drop the socket and schedule a reconnect.
    vi.advanceTimersByTime(LIVENESS_TIMEOUT_MS);
    expect(ws.closed).toBe(true);
    expect(h.statuses[h.statuses.length - 1].phase).toBe('reconnecting');
    vi.advanceTimersByTime(5000);
    expect(FakeWebSocket.instances).toHaveLength(2);
    socket.stop();
  });
});
