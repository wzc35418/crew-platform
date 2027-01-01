import { describe, expect, it } from 'vitest';
import type { Message } from '../types';
import {
  HISTORY_PAGE_SIZE,
  MAX_MESSAGE_LENGTH,
  RECONNECT_MAX_MS,
  RECONNECT_MIN_MS,
  compareMessages,
  isNearBottom,
  mergeMessages,
  messagePreview,
  messagesForChannel,
  nextBackoffMs,
  prependOlder,
  validateOutgoing,
} from './chat';

function msg(id: string, createdAt: string, extra: Partial<Message> = {}): Message {
  return {
    id,
    channelId: 'general',
    senderId: 'u1',
    senderName: 'Alice',
    content: `content-${id}`,
    createdAt,
    ...extra,
  };
}

describe('nextBackoffMs', () => {
  it('doubles from 1s and caps at 30s', () => {
    expect(RECONNECT_MIN_MS).toBe(1000);
    expect(RECONNECT_MAX_MS).toBe(30000);
    expect(nextBackoffMs(1)).toBe(1000);
    expect(nextBackoffMs(2)).toBe(2000);
    expect(nextBackoffMs(3)).toBe(4000);
    expect(nextBackoffMs(4)).toBe(8000);
    expect(nextBackoffMs(5)).toBe(16000);
    expect(nextBackoffMs(6)).toBe(30000);
    expect(nextBackoffMs(7)).toBe(30000);
    expect(nextBackoffMs(60)).toBe(30000);
  });

  it('clamps bad inputs to the minimum delay', () => {
    expect(nextBackoffMs(0)).toBe(1000);
    expect(nextBackoffMs(-5)).toBe(1000);
    expect(nextBackoffMs(Number.NaN)).toBe(1000);
    expect(nextBackoffMs(1.9)).toBe(1000);
  });
});

describe('mergeMessages', () => {
  it('returns the same array reference for an empty incoming list', () => {
    const existing = [msg('a', '2026-12-30T00:00:00Z')];
    expect(mergeMessages(existing, [])).toBe(existing);
  });

  it('dedupes by id, keeps later versions and sorts ascending', () => {
    const existing = [msg('m2', '2026-12-30T00:00:02Z'), msg('m1', '2026-12-30T00:00:01Z')];
    const incoming = [
      msg('m2', '2026-12-30T00:00:02Z'),
      msg('m3', '2026-12-30T00:00:03Z'),
      msg('m1', '2026-12-30T00:00:01Z', { content: 'edited' }),
    ];
    const merged = mergeMessages(existing, incoming);
    expect(merged.map((m) => m.id)).toEqual(['m1', 'm2', 'm3']);
    expect(merged[0].content).toBe('edited');
    expect(merged).toHaveLength(3);
  });

  it('keeps ws message and history copy of the same id only once', () => {
    const live = msg('m1', '2026-12-30T00:00:01Z');
    const history = [msg('m0', '2026-12-30T00:00:00Z'), msg('m1', '2026-12-30T00:00:01Z')];
    expect(mergeMessages([live], history).map((m) => m.id)).toEqual(['m0', 'm1']);
  });

  it('ignores entries without a usable id', () => {
    const merged = mergeMessages([msg('m1', '2026-12-30T00:00:01Z')], [
      { ...msg('', '2026-12-30T00:00:02Z') },
      null as unknown as Message,
    ]);
    expect(merged.map((m) => m.id)).toEqual(['m1']);
  });

  it('breaks createdAt ties by id so ordering is deterministic', () => {
    const a = msg('b', '2026-12-30T00:00:00Z');
    const b = msg('a', '2026-12-30T00:00:00Z');
    expect([a, b].sort(compareMessages).map((m) => m.id)).toEqual(['a', 'b']);
  });

  it('treats invalid dates as epoch 0 rather than throwing', () => {
    const good = msg('g', '2026-12-30T00:00:00Z');
    const bad = msg('x', 'not-a-date');
    expect(mergeMessages([good], [bad]).map((m) => m.id)).toEqual(['x', 'g']);
  });
});

describe('prependOlder', () => {
  it('places older messages before existing ones without duplicates', () => {
    const existing = [msg('m3', '2026-12-30T00:00:03Z'), msg('m4', '2026-12-30T00:00:04Z')];
    const older = [msg('m1', '2026-12-30T00:00:01Z'), msg('m2', '2026-12-30T00:00:02Z'), msg('m3', '2026-12-30T00:00:03Z')];
    expect(prependOlder(existing, older).map((m) => m.id)).toEqual(['m1', 'm2', 'm3', 'm4']);
  });
});

describe('messagesForChannel', () => {
  it('returns an empty list for unknown channels', () => {
    expect(messagesForChannel({}, 'general')).toEqual([]);
    expect(messagesForChannel({ general: [msg('m1', '2026-12-30T00:00:00Z')] }, 'general')).toHaveLength(1);
  });
});

describe('validateOutgoing', () => {
  it('trims and accepts valid text', () => {
    expect(validateOutgoing('  hello  ')).toEqual({ ok: true, text: 'hello' });
  });

  it('rejects empty / whitespace-only messages', () => {
    expect(validateOutgoing('   ')).toEqual({ ok: false, error: '消息不能为空' });
    expect(validateOutgoing('')).toMatchObject({ ok: false });
  });

  it('enforces the default 2000-char limit and custom limits', () => {
    expect(MAX_MESSAGE_LENGTH).toBe(2000);
    expect(validateOutgoing('x'.repeat(2000))).toMatchObject({ ok: true });
    expect(validateOutgoing('x'.repeat(2001))).toMatchObject({ ok: false });
    expect(validateOutgoing('abcd', 3)).toMatchObject({ ok: false });
    expect(validateOutgoing('  abc  ', 3)).toEqual({ ok: true, text: 'abc' });
  });
});

describe('misc helpers', () => {
  it('exposes the history page size from the contract', () => {
    expect(HISTORY_PAGE_SIZE).toBe(50);
  });

  it('messagePreview collapses whitespace and truncates', () => {
    expect(messagePreview('  a\n\nb  ')).toBe('a b');
    expect(messagePreview('abcdef', 4)).toBe('abc…');
    expect(messagePreview('abc', 3)).toBe('abc');
  });

  it('isNearBottom checks the remaining scroll distance', () => {
    expect(isNearBottom({ scrollTop: 900, scrollHeight: 1000, clientHeight: 100 })).toBe(true);
    expect(isNearBottom({ scrollTop: 700, scrollHeight: 1000, clientHeight: 100 })).toBe(false);
    expect(isNearBottom({ scrollTop: 830, scrollHeight: 1000, clientHeight: 100 }, 80)).toBe(true);
    expect(isNearBottom({ scrollTop: 800, scrollHeight: 1000, clientHeight: 100 }, 80)).toBe(false);
  });
});
