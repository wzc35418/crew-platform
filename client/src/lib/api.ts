// REST + error handling for the Crew Platform server (docs/CONTRACT.md §2 + v2 §8.1).
// Pure fetch based: works identically in the browser preview and Tauri webview.
import type {
  AdminUser,
  CatalogGame,
  CatalogUpsert,
  Channel,
  KeyChallenge,
  LoginResponse,
  Message,
  MessagesPage,
  Meta,
  User,
  VpnInfo,
  VpnPeer,
} from '../types';
import { HISTORY_PAGE_SIZE } from './chat';

/**
 * Built-in server URL (v2, contract §8.3). The server address is no longer editable in the
 * UI; `VITE_CREW_SERVER_URL` can override it at build time and the desktop client's
 * `get_runtime_config` command can override it at runtime (CREW_SERVER_URL, dev/testing).
 */
export const DEFAULT_SERVER_URL =
  (import.meta.env.VITE_CREW_SERVER_URL as string | undefined)?.trim() || 'http://106.54.223.171:18080';

/** Error thrown for every failed request; `message` is always user-facing Chinese. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfterSec?: number;

  constructor(status: number, code: string, message: string, retryAfterSec?: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.retryAfterSec = retryAfterSec;
  }
}

/**
 * Accepts "106.54.223.171:18080", "http://host:18080/", "https://crew.example.com/sub/"
 * and returns a canonical base URL without trailing slash. Throws ApiError(invalid_server).
 */
export function normalizeServerUrl(input: string): string {
  let s = (input ?? '').trim();
  if (!s) throw new ApiError(0, 'invalid_server', '服务器地址为空');
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) s = `http://${s}`;
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    throw new ApiError(0, 'invalid_server', '服务器地址格式不正确');
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') {
    throw new ApiError(0, 'invalid_server', '服务器地址必须以 http:// 或 https:// 开头');
  }
  if (!u.hostname) throw new ApiError(0, 'invalid_server', '服务器地址缺少主机名');
  const path = u.pathname.replace(/\/+$/, '');
  return `${u.protocol}//${u.host}${path}`;
}

/** http -> ws, https -> wss (base URL, no trailing slash). */
export function wsBaseUrl(serverUrl: string): string {
  const base = normalizeServerUrl(serverUrl);
  if (base.startsWith('https://')) return `wss://${base.slice('https://'.length)}`;
  if (base.startsWith('http://')) return `ws://${base.slice('http://'.length)}`;
  return base;
}

/** ws(s)://<host>/api/v1/ws?token=<token> per contract §2.3. */
export function chatWsUrl(serverUrl: string, token: string): string {
  return `${wsBaseUrl(serverUrl)}/api/v1/ws?token=${encodeURIComponent(token)}`;
}

function parseRetryAfter(header: string | null): number | undefined {
  if (!header) return undefined;
  const n = Number(header);
  if (Number.isFinite(n) && n > 0) return Math.ceil(n);
  const when = Date.parse(header);
  if (!Number.isNaN(when)) {
    const sec = Math.ceil((when - Date.now()) / 1000);
    if (sec > 0) return sec;
  }
  return undefined;
}

/** Maps server error codes to stable Chinese copy; server message wins otherwise. */
export function friendlyErrorMessage(status: number, code: string, serverMessage: string, retryAfterSec?: number): string {
  switch (code) {
    case 'invalid_credentials':
      return '用户名或密码错误';
    case 'invalid_key_credentials':
      return '密钥登录失败：该账号未绑定当前公钥，或签名无效';
    case 'challenge_invalid':
      return '登录挑战已失效，请重试';
    case 'invalid_public_key':
      return '公钥格式不正确（应为 Ed25519 32 字节公钥的标准 Base64）';
    case 'invalid_request':
      return serverMessage || '请求参数不合法';
    case 'account_disabled':
      return '账号已被禁用，请联系管理员';
    case 'unauthorized':
      return '登录已失效，请重新登录';
    case 'forbidden':
      return '没有权限执行此操作';
    case 'rate_limited':
      return retryAfterSec && retryAfterSec > 0
        ? `操作过于频繁，请 ${retryAfterSec} 秒后重试`
        : serverMessage || '操作过于频繁，请稍后重试';
    case 'too_many_peers':
      return 'VPN 配置数量已达上限（最多 3 个未撤销的 peer），请先撤销旧配置';
    case 'channel_not_found':
      return '频道不存在';
    case 'last_admin':
      return '不能禁用或降级最后一个管理员';
    case 'invalid_manifest':
      return '游戏清单（manifest）格式不合法';
    case 'gameid_mismatch':
      return 'slug 与 manifest 的 gameId 不一致';
    case 'slug_taken':
      return '该游戏 slug 已存在';
    case 'already_exists':
      return '已存在同名记录';
    case 'not_found':
      return '请求的资源不存在';
    default:
      break;
  }
  if (serverMessage) return serverMessage;
  if (status === 400) return '请求参数不合法';
  if (status === 401) return '未登录或登录已失效';
  if (status === 403) return '没有权限执行此操作';
  if (status === 404) return '请求的资源不存在';
  if (status === 409) return '操作冲突，请刷新后重试';
  if (status === 429) return '操作过于频繁，请稍后重试';
  if (status >= 500) return `服务器内部错误（HTTP ${status}）`;
  if (status === 0) return '无法连接服务器';
  return `请求失败（HTTP ${status}）`;
}

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  body?: unknown;
  token?: string;
  signal?: AbortSignal;
  /** Return the response body as plain text instead of JSON. */
  expectText?: boolean;
  /** Injectable fetch for unit tests. */
  fetchImpl?: typeof fetch;
}

/**
 * Low-level JSON request. Resolves to `undefined` for 204/empty bodies.
 * Throws ApiError with a Chinese message for HTTP errors and network failures.
 */
export async function apiRequest<T>(serverUrl: string, path: string, options: RequestOptions = {}): Promise<T> {
  const base = normalizeServerUrl(serverUrl);
  const doFetch = options.fetchImpl ?? fetch;
  const method = options.method ?? 'GET';
  const headers: Record<string, string> = {
    Accept: options.expectText ? 'text/plain, */*' : 'application/json',
  };
  if (options.token) headers.Authorization = `Bearer ${options.token}`;
  let body: string | undefined;
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(options.body);
  }

  let res: Response;
  try {
    res = await doFetch(`${base}${path}`, {
      method,
      headers,
      body,
      signal: options.signal,
    });
  } catch (err) {
    if ((err as { name?: string } | null)?.name === 'AbortError') throw err;
    throw new ApiError(0, 'network_error', `无法连接服务器（${base}），请检查网络或稍后重试`);
  }

  let raw = '';
  try {
    raw = await res.text();
  } catch {
    raw = '';
  }

  if (!res.ok) {
    let code = `http_${res.status}`;
    let serverMessage = '';
    let retryAfterSec = parseRetryAfter(res.headers?.get?.('Retry-After') ?? null);
    if (raw) {
      try {
        const parsed = JSON.parse(raw) as { error?: unknown; message?: unknown; retryAfterSec?: unknown };
        if (parsed && typeof parsed.error === 'string' && parsed.error) code = parsed.error;
        if (parsed && typeof parsed.message === 'string') serverMessage = parsed.message;
        if (parsed && typeof parsed.retryAfterSec === 'number' && parsed.retryAfterSec > 0) {
          retryAfterSec = Math.ceil(parsed.retryAfterSec);
        }
      } catch {
        // Non-JSON error body (proxy page, plain text): keep the generic mapping.
      }
    }
    throw new ApiError(res.status, code, friendlyErrorMessage(res.status, code, serverMessage, retryAfterSec), retryAfterSec);
  }

  if (options.expectText) return raw as unknown as T;
  if (res.status === 204 || raw === '') return undefined as T;
  try {
    return JSON.parse(raw) as T;
  } catch {
    throw new ApiError(res.status, 'bad_response', '服务器返回了无法解析的数据');
  }
}

function validateLoginResponse(res: Partial<LoginResponse> | undefined | null): LoginResponse {
  if (!res || typeof res.token !== 'string' || !res.token || !res.user || typeof res.user.username !== 'string') {
    throw new ApiError(500, 'bad_response', '服务器登录响应格式不正确');
  }
  return {
    token: res.token,
    expiresAt: typeof res.expiresAt === 'string' ? res.expiresAt : '',
    user: res.user as User,
  };
}

/** Unauthenticated password login (POST /api/v1/auth/login). */
export async function login(
  serverUrl: string,
  username: string,
  password: string,
  fetchImpl?: typeof fetch,
): Promise<LoginResponse> {
  const res = await apiRequest<Partial<LoginResponse>>(serverUrl, '/api/v1/auth/login', {
    method: 'POST',
    body: { username, password },
    fetchImpl,
  });
  return validateLoginResponse(res);
}

/** POST /api/v1/auth/key/challenge {username} — no auth. */
export async function createKeyChallenge(
  serverUrl: string,
  username: string,
  fetchImpl?: typeof fetch,
): Promise<KeyChallenge> {
  const res = await apiRequest<Partial<KeyChallenge>>(serverUrl, '/api/v1/auth/key/challenge', {
    method: 'POST',
    body: { username },
    fetchImpl,
  });
  if (!res || typeof res.challengeId !== 'string' || typeof res.nonce !== 'string' || !res.challengeId || !res.nonce) {
    throw new ApiError(500, 'bad_response', '服务器登录挑战响应格式不正确');
  }
  return {
    challengeId: res.challengeId,
    nonce: res.nonce,
    expiresAt: typeof res.expiresAt === 'string' ? res.expiresAt : '',
    algorithm: typeof res.algorithm === 'string' ? res.algorithm : 'ed25519',
  };
}

/** POST /api/v1/auth/key/login {username, challengeId, signature} — no auth. */
export async function keyLogin(
  serverUrl: string,
  username: string,
  challengeId: string,
  signature: string,
  fetchImpl?: typeof fetch,
): Promise<LoginResponse> {
  const res = await apiRequest<Partial<LoginResponse>>(serverUrl, '/api/v1/auth/key/login', {
    method: 'POST',
    body: { username, challengeId, signature },
    fetchImpl,
  });
  return validateLoginResponse(res);
}

/**
 * Authenticated API client bound to one server + token.
 * `onUnauthorized` fires when a request fails with 401 (expired/invalid token).
 */
export class CrewApi {
  constructor(
    readonly serverUrl: string,
    readonly token: string,
    private readonly onUnauthorized?: () => void,
  ) {}

  private async call<T>(path: string, options: Omit<RequestOptions, 'token'> = {}): Promise<T> {
    try {
      return await apiRequest<T>(this.serverUrl, path, { ...options, token: this.token });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401 && this.onUnauthorized) this.onUnauthorized();
      throw err;
    }
  }

  me(): Promise<User> {
    return this.call<User>('/api/v1/me');
  }

  meta(): Promise<Meta> {
    return this.call<Meta>('/api/v1/meta');
  }

  /** PATCH /api/v1/me {displayName} -> updated user (v2 §8.1). */
  updateDisplayName(displayName: string): Promise<User> {
    return this.call<User>('/api/v1/me', { method: 'PATCH', body: { displayName } });
  }

  /** PUT /api/v1/me/public-key {publicKey} -> {publicKey} (empty string clears). */
  async setMyPublicKey(publicKey: string): Promise<string> {
    const res = await this.call<{ publicKey?: string }>('/api/v1/me/public-key', {
      method: 'PUT',
      body: { publicKey },
    });
    return typeof res?.publicKey === 'string' ? res.publicKey : '';
  }

  /** POST /api/v1/auth/logout -> 204. Never triggers onUnauthorized / never throws. */
  async logout(): Promise<void> {
    try {
      await apiRequest<void>(this.serverUrl, '/api/v1/auth/logout', { method: 'POST', token: this.token });
    } catch {
      // Logging out locally must succeed even when the server is unreachable.
    }
  }

  async channels(): Promise<Channel[]> {
    const res = await this.call<{ channels?: Channel[] }>('/api/v1/chat/channels');
    return Array.isArray(res?.channels) ? res.channels : [];
  }

  messages(channel: string, opts: { before?: string; limit?: number; signal?: AbortSignal } = {}): Promise<MessagesPage> {
    const q = new URLSearchParams();
    q.set('channel', channel);
    q.set('limit', String(opts.limit ?? HISTORY_PAGE_SIZE));
    if (opts.before) q.set('before', opts.before);
    return this.call<MessagesPage>(`/api/v1/chat/messages?${q.toString()}`, { signal: opts.signal }).then((r) => ({
      messages: Array.isArray(r?.messages) ? r.messages : [],
      hasMore: !!r?.hasMore,
    }));
  }

  sendMessage(channel: string, content: string): Promise<Message> {
    return this.call<Message>('/api/v1/chat/messages', { method: 'POST', body: { channel, content } });
  }

  async catalog(): Promise<CatalogGame[]> {
    const res = await this.call<{ games?: CatalogGame[] }>('/api/v1/catalog');
    return Array.isArray(res?.games) ? res.games : [];
  }

  vpnInfo(): Promise<VpnInfo> {
    return this.call<VpnInfo>('/api/v1/vpn/info');
  }

  registerVpnPeer(publicKey: string, label: string): Promise<VpnPeer> {
    return this.call<VpnPeer>('/api/v1/vpn/peers', { method: 'POST', body: { publicKey, label } });
  }

  async deleteVpnPeer(peerId: string): Promise<void> {
    await this.call<void>(`/api/v1/vpn/peers/${encodeURIComponent(peerId)}`, { method: 'DELETE' });
  }

  /** GET /api/v1/vpn/config?peerId= -> text/plain WireGuard config. */
  vpnConfig(peerId: string): Promise<string> {
    return this.call<string>(`/api/v1/vpn/config?peerId=${encodeURIComponent(peerId)}`, { expectText: true });
  }

  /**
   * Publish game info to the catalog: POST /api/v1/admin/catalog, and when the slug
   * already exists (409 / slug_taken / already_exists) fall back to
   * PUT /api/v1/admin/catalog/{slug}.
   */
  async upsertCatalog(body: CatalogUpsert): Promise<{ game: CatalogGame; created: boolean }> {
    try {
      const game = await this.call<CatalogGame>('/api/v1/admin/catalog', { method: 'POST', body });
      return { game, created: true };
    } catch (err) {
      const conflict =
        err instanceof ApiError &&
        (err.status === 409 ||
          err.code === 'slug_taken' ||
          err.code === 'already_exists' ||
          err.code === 'slug_exists' ||
          err.code === 'conflict');
      if (!conflict) throw err;
      const slug = encodeURIComponent(body.slug);
      const game = await this.call<CatalogGame>(`/api/v1/admin/catalog/${slug}`, { method: 'PUT', body });
      return { game, created: false };
    }
  }

  async adminUsers(): Promise<AdminUser[]> {
    const res = await this.call<{ users?: AdminUser[] }>('/api/v1/admin/users');
    return Array.isArray(res?.users) ? res.users : [];
  }

  async adminChannels(): Promise<Channel[]> {
    const res = await this.call<{ channels?: Channel[] }>('/api/v1/admin/channels');
    return Array.isArray(res?.channels) ? res.channels : [];
  }
}
