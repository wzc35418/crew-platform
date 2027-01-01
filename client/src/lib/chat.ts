// Pure chat helpers: message merging/dedupe, reconnect backoff, validation.
// Kept free of React/DOM so they can be unit-tested with vitest (chat.test.ts).
import type { Message } from '../types';

export const RECONNECT_MIN_MS = 1000;
export const RECONNECT_MAX_MS = 30000;
export const MAX_MESSAGE_LENGTH = 2000;
export const HISTORY_PAGE_SIZE = 50;

/**
 * Exponential backoff for a reconnect attempt (1-based): 1s, 2s, 4s, 8s, 16s,
 * then 30s for every attempt after that. Never exceeds RECONNECT_MAX_MS.
 */
export function nextBackoffMs(attempt: number): number {
  const n = Number.isFinite(attempt) ? Math.max(1, Math.floor(attempt)) : 1;
  const raw = RECONNECT_MIN_MS * 2 ** (n - 1);
  return Math.min(raw, RECONNECT_MAX_MS);
}

function timeOf(iso: string): number {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? 0 : t;
}

/** Ascending by createdAt; id breaks ties so history merges are deterministic. */
export function compareMessages(a: Message, b: Message): number {
  const d = timeOf(a.createdAt) - timeOf(b.createdAt);
  if (d !== 0) return d;
  if (a.id === b.id) return 0;
  return a.id < b.id ? -1 : 1;
}

/**
 * Merge history pages and live WebSocket messages without duplicates (by id).
 * Later entries for the same id win. Result is sorted oldest -> newest.
 */
export function mergeMessages(existing: readonly Message[], incoming: readonly Message[]): Message[] {
  if (incoming.length === 0) return existing as Message[];
  const byId = new Map<string, Message>();
  for (const m of existing) byId.set(m.id, m);
  for (const m of incoming) {
    if (m && typeof m.id === 'string' && m.id) byId.set(m.id, m);
  }
  return Array.from(byId.values()).sort(compareMessages);
}

/** Older history page merged in front of the current list (still id-deduped). */
export function prependOlder(existing: readonly Message[], older: readonly Message[]): Message[] {
  return mergeMessages(existing, older);
}

export function messagesForChannel(
  map: Readonly<Record<string, Message[] | undefined>>,
  channelId: string,
): Message[] {
  return map[channelId] ?? [];
}

export type OutgoingCheck = { ok: true; text: string } | { ok: false; error: string };

/** Client-side mirror of the server rule: trimmed length 1..maxLength. */
export function validateOutgoing(content: string, maxLength: number = MAX_MESSAGE_LENGTH): OutgoingCheck {
  const text = content.trim();
  if (!text) return { ok: false, error: '消息不能为空' };
  if (text.length > maxLength) return { ok: false, error: `消息过长（最多 ${maxLength} 个字符）` };
  return { ok: true, text };
}

export function messagePreview(content: string, maxLength = 60): string {
  const oneLine = content.replace(/\s+/g, ' ').trim();
  if (oneLine.length <= maxLength) return oneLine;
  return `${oneLine.slice(0, maxLength - 1)}…`;
}

/** True when the scroll container is within `threshold` px of its bottom. */
export function isNearBottom(opts: { scrollTop: number; scrollHeight: number; clientHeight: number }, threshold = 80): boolean {
  return opts.scrollHeight - opts.scrollTop - opts.clientHeight <= threshold;
}
