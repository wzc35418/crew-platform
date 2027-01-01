// localStorage persistence (contract §5.1 + v2 §8.3).
//   crew.session -> { token, expiresAt, user }
// `crew.server` is obsolete in v2: the server URL is built in (see DEFAULT_SERVER_URL).
// The legacy key is removed on startup; it is never read or written any more.
import type { Session } from '../types';

export const SESSION_KEY = 'crew.session';
export const LEGACY_SERVER_KEY = 'crew.server';

function safeGet(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeSet(key: string, value: string | null): void {
  try {
    if (value === null) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, value);
  } catch {
    // Storage disabled/full: the app keeps working in memory.
  }
}

/** Remove the obsolete `crew.server` value left behind by v1 clients. */
export function clearLegacyServerKey(): void {
  safeSet(LEGACY_SERVER_KEY, null);
}

function normalizeUser(u: Partial<Session['user']> | null | undefined): Session['user'] | null {
  if (!u || typeof u.id !== 'string' || typeof u.username !== 'string') return null;
  const publicKey = typeof u.publicKey === 'string' && u.publicKey ? u.publicKey : '';
  return {
    id: u.id,
    username: u.username,
    displayName: typeof u.displayName === 'string' && u.displayName ? u.displayName : u.username,
    role: u.role === 'admin' ? 'admin' : 'member',
    publicKey,
  };
}

export function loadSession(): Session | null {
  const raw = safeGet(SESSION_KEY);
  if (!raw) return null;
  try {
    const s = JSON.parse(raw) as Partial<Session> | null;
    if (!s || typeof s.token !== 'string' || !s.token) return null;
    const user = normalizeUser(s.user);
    if (!user) return null;
    if (typeof s.expiresAt === 'string' && s.expiresAt) {
      const t = Date.parse(s.expiresAt);
      if (!Number.isNaN(t) && t <= Date.now()) {
        safeSet(SESSION_KEY, null);
        return null;
      }
    }
    return {
      token: s.token,
      expiresAt: typeof s.expiresAt === 'string' ? s.expiresAt : '',
      user,
    };
  } catch {
    return null;
  }
}

export function saveSession(session: Session | null): void {
  safeSet(SESSION_KEY, session ? JSON.stringify(session) : null);
}
