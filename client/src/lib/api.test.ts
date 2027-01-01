import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  CrewApi,
  DEFAULT_SERVER_URL,
  apiRequest,
  chatWsUrl,
  createKeyChallenge,
  friendlyErrorMessage,
  keyLogin,
  login,
  normalizeServerUrl,
  wsBaseUrl,
} from './api';

interface Call {
  url: string;
  init: RequestInit;
}

function mockFetch(responder: (url: string, init: RequestInit) => Response | Promise<Response>) {
  const calls: Call[] = [];
  const impl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const requestInit = init ?? {};
    calls.push({ url, init: requestInit });
    return responder(url, requestInit);
  }) as typeof fetch;
  return { impl, calls };
}

function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  });
}

describe('server URL (v2: built in, not editable)', () => {
  it('defaults to the production server on port 18080', () => {
    expect(DEFAULT_SERVER_URL).toBe('http://106.54.223.171:18080');
  });

  it('normalizes overrides and rejects invalid values', () => {
    expect(normalizeServerUrl('127.0.0.1:18080')).toBe('http://127.0.0.1:18080');
    expect(normalizeServerUrl('  http://127.0.0.1:18080/  ')).toBe('http://127.0.0.1:18080');
    expect(normalizeServerUrl('https://crew.example.com/')).toBe('https://crew.example.com');
    expect(normalizeServerUrl('https://crew.example.com/sub//')).toBe('https://crew.example.com/sub');
    expect(() => normalizeServerUrl('   ')).toThrowError(ApiError);
    expect(() => normalizeServerUrl('ftp://example.com')).toThrowError(/http:\/\/ 或 https:\/\//);
    expect(() => normalizeServerUrl('http://')).toThrowError(ApiError);
  });
});

describe('ws helpers', () => {
  it('maps http -> ws and https -> wss', () => {
    expect(wsBaseUrl('http://127.0.0.1:18080')).toBe('ws://127.0.0.1:18080');
    expect(wsBaseUrl('https://crew.example.com/')).toBe('wss://crew.example.com');
  });

  it('builds the contract WS URL with an encoded token', () => {
    expect(chatWsUrl('http://127.0.0.1:18080', 'a+b/c=')).toBe('ws://127.0.0.1:18080/api/v1/ws?token=a%2Bb%2Fc%3D');
    expect(chatWsUrl('https://crew.example.com', 'tok')).toBe('wss://crew.example.com/api/v1/ws?token=tok');
  });
});

describe('friendlyErrorMessage', () => {
  it('maps v2 public-key login and catalog error codes', () => {
    expect(friendlyErrorMessage(401, 'invalid_credentials', '')).toBe('用户名或密码错误');
    expect(friendlyErrorMessage(401, 'invalid_key_credentials', '')).toContain('密钥登录失败');
    expect(friendlyErrorMessage(401, 'challenge_invalid', '')).toBe('登录挑战已失效，请重试');
    expect(friendlyErrorMessage(400, 'invalid_public_key', '')).toContain('Ed25519');
    expect(friendlyErrorMessage(409, 'slug_taken', '')).toBe('该游戏 slug 已存在');
    expect(friendlyErrorMessage(403, 'account_disabled', '')).toBe('账号已被禁用，请联系管理员');
    expect(friendlyErrorMessage(429, 'rate_limited', '', 30)).toContain('30 秒');
    expect(friendlyErrorMessage(409, 'too_many_peers', '')).toContain('最多 3 个');
    expect(friendlyErrorMessage(400, 'invalid_request', '内容不能为空')).toBe('内容不能为空');
  });

  it('prefers an explicit server message for unknown codes', () => {
    expect(friendlyErrorMessage(400, 'bad_request', '内容不能为空')).toBe('内容不能为空');
    expect(friendlyErrorMessage(500, 'weird', '')).toContain('HTTP 500');
    expect(friendlyErrorMessage(502, 'weird', '', undefined)).toBe('服务器内部错误（HTTP 502）');
    expect(friendlyErrorMessage(0, 'network_error', '')).toBe('无法连接服务器');
  });
});

describe('apiRequest', () => {
  it('sends GET with bearer token and parses JSON', async () => {
    const { impl, calls } = mockFetch(() => json(200, { channels: [] }));
    const res = await apiRequest<{ channels: unknown[] }>('http://127.0.0.1:18080', '/api/v1/chat/channels', {
      token: 'tok-1',
      fetchImpl: impl,
    });
    expect(res).toEqual({ channels: [] });
    expect(calls[0].url).toBe('http://127.0.0.1:18080/api/v1/chat/channels');
    expect(calls[0].init.method).toBe('GET');
    expect((calls[0].init.headers as Record<string, string>).Authorization).toBe('Bearer tok-1');
  });

  it('sends JSON bodies for POST and PATCH', async () => {
    const { impl, calls } = mockFetch(() => json(200, { ok: true }));
    await apiRequest('http://127.0.0.1:18080', '/api/v1/me', { method: 'PATCH', body: { displayName: '新名字' }, token: 't', fetchImpl: impl });
    await apiRequest('http://127.0.0.1:18080', '/api/v1/auth/key/challenge', { method: 'POST', body: { username: 'alice' }, fetchImpl: impl });
    expect(calls[0].init.method).toBe('PATCH');
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ displayName: '新名字' });
    expect(calls[1].init.method).toBe('POST');
    expect(JSON.parse(String(calls[1].init.body))).toEqual({ username: 'alice' });
    expect((calls[1].init.headers as Record<string, string>)['Content-Type']).toBe('application/json');
  });

  it('maps 429 rate limits from the Retry-After header and body retryAfterSec', async () => {
    const h = mockFetch(() => json(429, { error: 'rate_limited', message: 'slow down' }, { 'Retry-After': '12' }));
    const err1 = (await apiRequest('http://127.0.0.1:18080', '/x', { fetchImpl: h.impl }).catch((e: unknown) => e)) as ApiError;
    expect(err1).toBeInstanceOf(ApiError);
    expect(err1.status).toBe(429);
    expect(err1.code).toBe('rate_limited');
    expect(err1.retryAfterSec).toBe(12);
    expect(err1.message).toContain('12 秒');

    const b = mockFetch(() => json(429, { error: 'rate_limited', message: '', retryAfterSec: 7 }));
    const err2 = (await apiRequest('http://127.0.0.1:18080', '/x', { fetchImpl: b.impl }).catch((e: unknown) => e)) as ApiError;
    expect(err2.retryAfterSec).toBe(7);
    expect(err2.message).toContain('7 秒');
  });

  it('maps 401/400 error bodies and keeps the server code', async () => {
    const { impl } = mockFetch(() => json(401, { error: 'challenge_invalid', message: 'expired' }));
    const err = (await apiRequest('http://127.0.0.1:18080', '/api/v1/auth/key/login', { method: 'POST', body: {}, fetchImpl: impl }).catch((e: unknown) => e)) as ApiError;
    expect(err.status).toBe(401);
    expect(err.code).toBe('challenge_invalid');
    expect(err.message).toBe('登录挑战已失效，请重试');

    const nonJson = mockFetch(() => new Response('<html>bad gateway</html>', { status: 502 }));
    const err2 = (await apiRequest('http://127.0.0.1:18080', '/x', { fetchImpl: nonJson.impl }).catch((e: unknown) => e)) as ApiError;
    expect(err2.status).toBe(502);
    expect(err2.code).toBe('http_502');
    expect(err2.message).toContain('HTTP 502');
  });

  it('wraps network failures in a Chinese ApiError', async () => {
    const impl = (() => Promise.reject(new TypeError('Failed to fetch'))) as typeof fetch;
    const err = (await apiRequest('http://127.0.0.1:18080', '/x', { fetchImpl: impl }).catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(0);
    expect(err.code).toBe('network_error');
    expect(err.message).toContain('无法连接服务器（http://127.0.0.1:18080）');
  });

  it('handles 204 and expectText, and rejects unparsable JSON', async () => {
    const noContent = mockFetch(() => new Response(null, { status: 204 }));
    await expect(apiRequest('http://127.0.0.1:18080', '/x', { method: 'DELETE', fetchImpl: noContent.impl })).resolves.toBeUndefined();

    const text = mockFetch(() => new Response('[Interface]\nPrivateKey = X\n', { status: 200, headers: { 'Content-Type': 'text/plain' } }));
    const cfg = await apiRequest<string>('http://127.0.0.1:18080', '/api/v1/vpn/config?peerId=p', { expectText: true, fetchImpl: text.impl });
    expect(cfg).toContain('PrivateKey');

    const broken = mockFetch(() => new Response('not json', { status: 200 }));
    const err = (await apiRequest('http://127.0.0.1:18080', '/x', { fetchImpl: broken.impl }).catch((e: unknown) => e)) as ApiError;
    expect(err.code).toBe('bad_response');
  });
});

describe('password login + public-key login endpoints', () => {
  it('login posts username/password and validates the response shape', async () => {
    const user = { id: 'u1', username: 'alice', displayName: 'Alice', role: 'member' };
    const { impl, calls } = mockFetch(() => json(200, { token: 't1', expiresAt: '2099-01-01T00:00:00Z', user }));
    const res = await login('http://127.0.0.1:18080', 'alice', 'secret', impl);
    expect(res.token).toBe('t1');
    expect(res.user.username).toBe('alice');
    expect(calls[0].url).toBe('http://127.0.0.1:18080/api/v1/auth/login');

    const bad = mockFetch(() => json(200, { token: '' }));
    await expect(login('http://127.0.0.1:18080', 'alice', 'x', bad.impl)).rejects.toMatchObject({ code: 'bad_response' });

    const wrong = mockFetch(() => json(401, { error: 'invalid_credentials', message: 'bad' }));
    await expect(login('http://127.0.0.1:18080', 'alice', 'x', wrong.impl)).rejects.toMatchObject({ message: '用户名或密码错误' });
  });

  it('createKeyChallenge posts {username} and returns the challenge fields', async () => {
    const { impl, calls } = mockFetch(() =>
      json(200, { challengeId: 'cid-1', nonce: 'bm9uY2U=', expiresAt: '2026-12-31T00:00:00Z', algorithm: 'ed25519' }),
    );
    const ch = await createKeyChallenge('http://127.0.0.1:18080', 'alice', impl);
    expect(ch).toEqual({ challengeId: 'cid-1', nonce: 'bm9uY2U=', expiresAt: '2026-12-31T00:00:00Z', algorithm: 'ed25519' });
    expect(calls[0].url).toBe('http://127.0.0.1:18080/api/v1/auth/key/challenge');
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ username: 'alice' });

    const bad = mockFetch(() => json(200, { challengeId: 'x' }));
    await expect(createKeyChallenge('http://127.0.0.1:18080', 'alice', bad.impl)).rejects.toMatchObject({ code: 'bad_response' });
  });

  it('keyLogin posts {username, challengeId, signature}', async () => {
    const user = { id: 'u1', username: 'alice', displayName: 'Alice', role: 'member' };
    const { impl, calls } = mockFetch(() => json(200, { token: 't2', expiresAt: 'e', user }));
    const res = await keyLogin('http://127.0.0.1:18080', 'alice', 'cid-1', 'c2ln', impl);
    expect(res.token).toBe('t2');
    expect(calls[0].url).toBe('http://127.0.0.1:18080/api/v1/auth/key/login');
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ username: 'alice', challengeId: 'cid-1', signature: 'c2ln' });

    const invalid = mockFetch(() => json(401, { error: 'invalid_key_credentials', message: 'nope' }));
    await expect(keyLogin('http://127.0.0.1:18080', 'alice', 'cid-1', 'c2ln', invalid.impl)).rejects.toMatchObject({
      code: 'invalid_key_credentials',
    });
  });
});

describe('CrewApi', () => {
  const server = 'http://127.0.0.1:18080';
  const user = { id: 'u1', username: 'alice', displayName: 'Alice', role: 'member', publicKey: '' };

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('takes server + token and sends the bearer header', async () => {
    const { impl, calls } = mockFetch(() => json(200, { id: 'u1', username: 'alice', displayName: 'Alice', role: 'admin', publicKey: 'PUB' }));
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(impl);
    const api = new CrewApi(server, 'tok');
    const me = await api.me();
    expect(me.role).toBe('admin');
    expect(calls[0].url).toBe(`${server}/api/v1/me`);
    expect((calls[0].init.headers as Record<string, string>).Authorization).toBe('Bearer tok');
    expect(spy).toHaveBeenCalled();
  });

  it('PATCHes /api/v1/me for display name and PUTs /api/v1/me/public-key', async () => {
    const { impl, calls } = mockFetch((url) => {
      if (url.endsWith('/public-key')) return json(200, { publicKey: 'NEWPUB' });
      return json(200, { ...user, displayName: '新名字' });
    });
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(impl);
    const api = new CrewApi(server, 'tok');
    const updated = await api.updateDisplayName('新名字');
    expect(updated.displayName).toBe('新名字');
    expect(calls[0].url).toBe(`${server}/api/v1/me`);
    expect(calls[0].init.method).toBe('PATCH');
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ displayName: '新名字' });

    const stored = await api.setMyPublicKey('NEWPUB');
    expect(stored).toBe('NEWPUB');
    expect(calls[1].url).toBe(`${server}/api/v1/me/public-key`);
    expect(calls[1].init.method).toBe('PUT');
    expect(JSON.parse(String(calls[1].init.body))).toEqual({ publicKey: 'NEWPUB' });

    await api.setMyPublicKey('');
    expect(JSON.parse(String(calls[2].init.body))).toEqual({ publicKey: '' });
    expect(spy).toHaveBeenCalled();
  });

  it('upsertCatalog: POST first, PUT /{slug} on 409/slug_taken, rethrows other errors', async () => {
    const body = {
      slug: 'my-game',
      title: 'My Game',
      description: '',
      latestVersion: '1.0.0',
      packageSha256: 'a'.repeat(64),
      manifestJson: '{"formatVersion":1}',
      distributionNote: '把分发包拖入 Crew Platform 客户端即可导入并开始游戏',
    };

    const created = mockFetch(() => json(201, { ...body, updatedAt: 'now' }));
    vi.spyOn(globalThis, 'fetch').mockImplementation(created.impl);
    const r1 = await new CrewApi(server, 'tok').upsertCatalog(body);
    expect(r1.created).toBe(true);
    expect(created.calls).toHaveLength(1);
    expect(created.calls[0].url).toBe(`${server}/api/v1/admin/catalog`);
    expect(created.calls[0].init.method).toBe('POST');

    const conflict409 = mockFetch((url) => {
      if (url.endsWith('/api/v1/admin/catalog')) return json(409, { error: 'slug_taken', message: 'exists' });
      return json(200, { ...body, updatedAt: 'now2' });
    });
    vi.spyOn(globalThis, 'fetch').mockImplementation(conflict409.impl);
    const r2 = await new CrewApi(server, 'tok').upsertCatalog(body);
    expect(r2.created).toBe(false);
    expect(conflict409.calls.map((c) => `${c.init.method} ${c.url}`)).toEqual([
      `POST ${server}/api/v1/admin/catalog`,
      `PUT ${server}/api/v1/admin/catalog/my-game`,
    ]);
    expect(JSON.parse(String(conflict409.calls[1].init.body))).toEqual(body);

    // A conflict error code even when the status is not 409 still triggers PUT.
    const conflictCode = mockFetch((url) => {
      if (url.endsWith('/api/v1/admin/catalog')) return json(400, { error: 'slug_taken', message: 'taken' });
      return json(200, { ...body, updatedAt: 'now3' });
    });
    vi.spyOn(globalThis, 'fetch').mockImplementation(conflictCode.impl);
    const r3 = await new CrewApi(server, 'tok').upsertCatalog(body);
    expect(r3.created).toBe(false);
    expect(conflictCode.calls).toHaveLength(2);

    const other = mockFetch(() => json(400, { error: 'invalid_manifest', message: 'bad manifest' }));
    vi.spyOn(globalThis, 'fetch').mockImplementation(other.impl);
    const err = (await new CrewApi(server, 'tok').upsertCatalog(body).catch((e: unknown) => e)) as ApiError;
    expect(err.code).toBe('invalid_manifest');
    expect(other.calls).toHaveLength(1);
  });

  it('fires onUnauthorized on 401 and never on logout errors', async () => {
    const unauthorized = mockFetch(() => json(401, { error: 'unauthorized', message: 'expired' }));
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(unauthorized.impl);
    const onUnauthorized = vi.fn();
    const api = new CrewApi(server, 'tok', onUnauthorized);
    await expect(api.me()).rejects.toMatchObject({ status: 401 });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    const failed = mockFetch(() => json(500, { error: 'internal', message: 'boom' }));
    spy.mockImplementation(failed.impl);
    await expect(api.logout()).resolves.toBeUndefined();
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it('covers chat, catalog, vpn and admin read endpoints', async () => {
    const { impl, calls } = mockFetch((url, init) => {
      if (url.includes('/vpn/config')) return new Response('[Interface]\nPrivateKey = REPLACE\n', { status: 200 });
      if (url.includes('/vpn/info')) {
        return json(200, {
          enabled: true,
          server: { endpoint: '106.54.223.171:51820', publicKey: 'PUB', dns: '10.66.0.1', subnet: '10.66.0.0/24', serverAddress: '10.66.0.1' },
          peers: [],
        });
      }
      if (url.includes('/chat/messages') && (init?.method ?? 'GET') === 'GET') return json(200, { messages: [], hasMore: true });
      if (url.includes('/chat/channels')) return json(200, { channels: [{ id: 'general', name: 'general', description: '' }] });
      if (url.includes('/catalog')) return json(200, { games: [] });
      if (url.includes('/admin/users')) return json(200, { users: [] });
      if (url.includes('/admin/channels')) return json(200, { channels: [] });
      if (url.includes('/vpn/peers')) return json(200, { id: 'p1', publicKey: 'K', label: 'L', allowedIp: '10.66.0.2', address: '10.66.0.2/32', enabled: true, revoked: false, createdAt: 't' });
      return json(201, { id: 'm1', channelId: 'general', senderId: 'u1', senderName: 'A', content: 'hi', createdAt: 't' });
    });
    vi.spyOn(globalThis, 'fetch').mockImplementation(impl);
    const api = new CrewApi(server, 'tok');
    expect(await api.channels()).toHaveLength(1);
    const page = await api.messages('general', { before: 'm9', limit: 20 });
    expect(page.hasMore).toBe(true);
    expect(calls[1].url).toContain('channel=general');
    expect(calls[1].url).toContain('before=m9');
    expect(calls[1].url).toContain('limit=20');
    expect((await api.sendMessage('general', 'hi')).content).toBe('hi');
    expect(await api.catalog()).toEqual([]);
    const info = await api.vpnInfo();
    expect(info.server.endpoint).toBe('106.54.223.171:51820');
    expect((await api.registerVpnPeer('K', 'L')).id).toBe('p1');
    expect(await api.vpnConfig('p1')).toContain('REPLACE');
    await api.deleteVpnPeer('p1');
    expect(calls.some((c) => c.init.method === 'DELETE' && c.url.endsWith('/api/v1/vpn/peers/p1'))).toBe(true);
    expect(await api.adminUsers()).toEqual([]);
    expect(await api.adminChannels()).toEqual([]);
  });
});
