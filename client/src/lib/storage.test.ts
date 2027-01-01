import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LEGACY_SERVER_KEY, SESSION_KEY, clearLegacyServerKey, loadSession, saveSession } from './storage';
import type { Session } from '../types';

function memoryStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => (map.has(k) ? (map.get(k) as string) : null),
    setItem: (k: string, v: string) => {
      map.set(k, v);
    },
    removeItem: (k: string) => {
      map.delete(k);
    },
    clear: () => map.clear(),
    key: (i: number) => Array.from(map.keys())[i] ?? null,
    get length() {
      return map.size;
    },
    _map: map,
  };
}

let store: ReturnType<typeof memoryStorage>;

beforeEach(() => {
  store = memoryStorage();
  vi.stubGlobal('window', { localStorage: store });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('session storage (v2: crew.session only)', () => {
  const session: Session = {
    token: 'tok-1',
    expiresAt: new Date(Date.now() + 60_000).toISOString(),
    user: { id: 'u1', username: 'alice', displayName: 'Alice', role: 'member', publicKey: 'PUB=' },
  };

  it('round-trips a session including publicKey', () => {
    saveSession(session);
    expect(store.getItem(SESSION_KEY)).toContain('"publicKey":"PUB="');
    expect(loadSession()).toEqual(session);
  });

  it('normalizes partial users and missing publicKey', () => {
    store.setItem(
      SESSION_KEY,
      JSON.stringify({ token: 't', expiresAt: '', user: { id: 'u', username: 'bob', role: 'admin' } }),
    );
    expect(loadSession()).toEqual({
      token: 't',
      expiresAt: '',
      user: { id: 'u', username: 'bob', displayName: 'bob', role: 'admin', publicKey: '' },
    });
  });

  it('drops expired / malformed sessions', () => {
    store.setItem(
      SESSION_KEY,
      JSON.stringify({ token: 't', expiresAt: new Date(Date.now() - 1000).toISOString(), user: { id: 'u', username: 'x' } }),
    );
    expect(loadSession()).toBeNull();
    expect(store.getItem(SESSION_KEY)).toBeNull();

    store.setItem(SESSION_KEY, '{not json');
    expect(loadSession()).toBeNull();
    store.setItem(SESSION_KEY, JSON.stringify({ token: '', user: { id: 'u', username: 'x' } }));
    expect(loadSession()).toBeNull();
    store.setItem(SESSION_KEY, JSON.stringify({ token: 't', user: { id: 'u' } }));
    expect(loadSession()).toBeNull();
  });

  it('saveSession(null) removes the stored session', () => {
    saveSession(session);
    saveSession(null);
    expect(store.getItem(SESSION_KEY)).toBeNull();
  });

  it('clears the obsolete crew.server key and never writes it', () => {
    store.setItem(LEGACY_SERVER_KEY, 'http://127.0.0.1:8080');
    saveSession(session);
    clearLegacyServerKey();
    expect(store.getItem(LEGACY_SERVER_KEY)).toBeNull();
    expect(store.getItem(SESSION_KEY)).not.toBeNull();
    expect(Array.from(store._map.keys())).toEqual([SESSION_KEY]);
  });

  it('tolerates a disabled localStorage (no throw)', () => {
    vi.stubGlobal('window', {
      localStorage: {
        getItem: () => {
          throw new Error('denied');
        },
        setItem: () => {
          throw new Error('denied');
        },
        removeItem: () => {
          throw new Error('denied');
        },
      },
    });
    expect(loadSession()).toBeNull();
    expect(() => saveSession(session)).not.toThrow();
    expect(() => clearLegacyServerKey()).not.toThrow();
  });
});
