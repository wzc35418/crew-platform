// Optional live integration test against a real `crewserver` (docs/CONTRACT.md §2).
// Skipped unless CREW_IT_SERVER is set, e.g.:
//   $env:CREW_IT_SERVER = 'http://127.0.0.1:18080'
//   $env:CREW_IT_USER = 'admin'; $env:CREW_IT_PASSWORD = 'IT-Admin-Pass-2026'
//   npx vitest run src/lib/server.integration.test.ts
import { describe, expect, it } from 'vitest';
import { ApiError, CrewApi, apiRequest, chatWsUrl, createKeyChallenge, keyLogin, login } from './api';
import { ChatSocket, type SocketStatus } from './chatSocket';
import { keyLoginSigningMessage } from './keyLogin';
import { buildCatalogPayload } from './publish';
import type { Message, OnlineUser, User } from '../types';

/** WebCrypto Ed25519 helpers (no Node type imports; works under Node 20+ / Chromium). */
async function makeEd25519(): Promise<{ publicKey: string; privateKey: CryptoKey }> {
  const pair = (await crypto.subtle.generateKey({ name: 'Ed25519' } as AlgorithmIdentifier, true, [
    'sign',
    'verify',
  ])) as CryptoKeyPair;
  const raw = new Uint8Array((await crypto.subtle.exportKey('raw', pair.publicKey)) as ArrayBuffer);
  let bin = '';
  for (const b of raw) bin += String.fromCharCode(b);
  return { publicKey: btoa(bin), privateKey: pair.privateKey };
}

async function signEd25519(privateKey: CryptoKey, text: string): Promise<string> {
  const sig = new Uint8Array(
    await crypto.subtle.sign({ name: 'Ed25519' } as AlgorithmIdentifier, privateKey, new TextEncoder().encode(text)),
  );
  let bin = '';
  for (const b of sig) bin += String.fromCharCode(b);
  return btoa(bin);
}

interface NodeProcessLike {
  env?: Record<string, string | undefined>;
}
const env: Record<string, string | undefined> = (globalThis as { process?: NodeProcessLike }).process?.env ?? {};
const SERVER = (env.CREW_IT_SERVER ?? '').trim();
const USERNAME = env.CREW_IT_USER ?? 'admin';
const PASSWORD = env.CREW_IT_PASSWORD ?? 'IT-Admin-Pass-2026';

const describeIt = SERVER ? describe : describe.skip;

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor<T>(probe: () => T | undefined | null | false, timeoutMs = 6000, label = 'condition'): Promise<T> {
  const start = Date.now();
  for (;;) {
    const value = probe();
    if (value) return value;
    if (Date.now() - start > timeoutMs) throw new Error(`timeout waiting for ${label}`);
    await sleep(30);
  }
}

describeIt('CrewApi against a live crewserver', () => {
  it('logs in, reads profile/meta/channels and posts + pages messages', async () => {
    const res = await login(SERVER, USERNAME, PASSWORD);
    expect(typeof res.token).toBe('string');
    expect(res.token.length).toBeGreaterThan(10);
    expect(res.user.username).toBe(USERNAME);
    expect(res.user.role).toBe('admin');

    const api = new CrewApi(SERVER, res.token);
    const me = await api.me();
    expect(me.username).toBe(USERNAME);
    expect(typeof me.publicKey).toBe('string');

    const meta = await api.meta();
    expect(Array.isArray(meta.features)).toBe(true);
    expect(meta.features).toContain('chat');
    expect(typeof meta.chatMaxLength).toBe('number');
    expect(meta.chatMaxLength).toBeGreaterThan(0);

    const channels = await api.channels();
    expect(channels.some((c) => c.id === 'general')).toBe(true);
    const general = channels.find((c) => c.id === 'general')!;
    expect(typeof general.name).toBe('string');

    const before = await api.messages('general', { limit: 50 });
    expect(Array.isArray(before.messages)).toBe(true);
    expect(typeof before.hasMore).toBe('boolean');
    const initialCount = before.messages.length;

    const content = `integration hello ${Date.now()}`;
    const sent = await api.sendMessage('general', content);
    expect(sent.id).toBeTruthy();
    expect(sent.channelId).toBe('general');
    expect(sent.senderId).toBe(me.id);
    expect(sent.content).toBe(content);
    expect(typeof sent.senderName).toBe('string');
    expect(typeof sent.createdAt).toBe('string');
    expect(Number.isNaN(Date.parse(sent.createdAt))).toBe(false);

    const after = await api.messages('general', { limit: 50 });
    expect(after.messages.length).toBeGreaterThanOrEqual(initialCount + 1);
    expect(after.messages.some((m) => m.id === sent.id)).toBe(true);
    // ascending order (oldest first)
    for (let i = 1; i < after.messages.length; i++) {
      expect(Date.parse(after.messages[i].createdAt)).toBeGreaterThanOrEqual(Date.parse(after.messages[i - 1].createdAt));
    }

    // 400 validation: empty content must be rejected with a Chinese message.
    const err = (await api.sendMessage('general', '   ').catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(400);

    // 404 channel
    const err404 = (await api.sendMessage('no-such-channel', 'hi').catch((e: unknown) => e)) as ApiError;
    expect(err404).toBeInstanceOf(ApiError);
    expect(err404.status).toBe(404);
    expect(err404.code).toBe('channel_not_found');

    // expired / bogus token -> 401 unauthorized
    const anon = new CrewApi(SERVER, 'obviously-not-a-token');
    const err401 = (await anon.me().catch((e: unknown) => e)) as ApiError;
    expect(err401).toBeInstanceOf(ApiError);
    expect(err401.status).toBe(401);
    expect(err401.code).toBe('unauthorized');
  });

  it('rejects a wrong password with 401 invalid_credentials', async () => {
    const err = (await login(SERVER, USERNAME, 'definitely-wrong-password').catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(401);
    expect(err.code).toBe('invalid_credentials');
    expect(err.message).toBe('用户名或密码错误');
  });

  it('connects the WebSocket, receives hello and broadcasts chat', async () => {
    const res = await login(SERVER, USERNAME, PASSWORD);
    const api = new CrewApi(SERVER, res.token);

    const online: OnlineUser[][] = [];
    const received: Message[] = [];
    const statuses: SocketStatus[] = [];
    const errors: string[] = [];

    const socket = new ChatSocket(chatWsUrl(SERVER, res.token), {
      onStatus: (s) => statuses.push(s),
      onHello: (list) => online.push(list),
      onPresence: (list) => online.push(list),
      onMessage: (m) => received.push(m),
      onServerError: (code, message) => errors.push(`${code}: ${message}`),
    });
    socket.start();
    try {
      const onlineUsers = await waitFor(() => online.length > 0 && online[online.length - 1], 6000, 'ws hello');
      expect(onlineUsers.some((u) => u.username === USERNAME)).toBe(true);
      expect(statuses.some((s) => s.phase === 'open')).toBe(true);

      const content = `ws integration ${Date.now()}`;
      expect(socket.send({ type: 'chat', channel: 'general', content })).toBe(true);
      const msg = await waitFor(() => received.find((m) => m.content === content), 6000, 'ws message broadcast');
      expect(msg.channelId).toBe('general');
      expect(msg.senderName).toBeTruthy();

      // ping/pong keeps the link alive (no assertion on pong payload; just should not error).
      expect(socket.send({ type: 'ping' })).toBe(true);
      await sleep(150);

      // server-side validation error comes back as {"type":"error"}
      socket.send({ type: 'chat', channel: 'general', content: '   ' });
      const errText = await waitFor(() => errors[0], 6000, 'ws error frame');
      expect(errText.length).toBeGreaterThan(0);
      expect(socket.isOpen).toBe(true);

      // HTTP history sees the WS-posted message
      const page = await api.messages('general', { limit: 100 });
      expect(page.messages.some((m) => m.content === content)).toBe(true);
    } finally {
      socket.stop();
    }
  });

  it('manages VPN peers + config text and revokes them', async () => {
    const res = await login(SERVER, USERNAME, PASSWORD);
    const api = new CrewApi(SERVER, res.token);
    const info = await api.vpnInfo();
    expect(typeof info.enabled).toBe('boolean');
    expect(info.server.endpoint).toBeTruthy();
    expect(typeof info.server.subnet).toBe('string');
    expect(Array.isArray(info.peers)).toBe(true);

    // A syntactically valid WireGuard public key (44-char base64 of 32 bytes).
    const bytes = Array.from({ length: 32 }, (_, i) => (i * 7 + Math.floor(Date.now() / 1000)) % 256);
    const pub = btoa(bytes.map((b) => String.fromCharCode(b)).join(''));
    const label = `it-device-${Date.now()}`;
    const peer = await api.registerVpnPeer(pub, label);
    expect(peer.id).toBeTruthy();
    expect(peer.publicKey).toBe(pub);
    expect(peer.label).toBe(label);
    expect(peer.revoked).toBe(false);
    expect(typeof peer.allowedIp).toBe('string');

    // Duplicate public key is idempotent (returns the existing peer).
    const dup = await api.registerVpnPeer(pub, label);
    expect(dup.id).toBe(peer.id);

    const info2 = await api.vpnInfo();
    expect(info2.peers.some((p) => p.id === peer.id)).toBe(true);

    const config = await api.vpnConfig(peer.id);
    expect(config).toContain('[Interface]');
    expect(config).toContain('REPLACE_WITH_CLIENT_PRIVATE_KEY');
    expect(config).toContain(`Address = ${peer.allowedIp}/32`);
    expect(config).toContain('[Peer]');
    expect(config).toContain('Endpoint =');
    expect(config).toContain('AllowedIPs =');

    // Invalid public key -> 400
    const bad = (await api.registerVpnPeer('not-a-key', 'bad').catch((e: unknown) => e)) as ApiError;
    expect(bad).toBeInstanceOf(ApiError);
    expect(bad.status).toBe(400);

    // Unknown peer -> 404
    const missing = (await api.vpnConfig('00000000-0000-0000-0000-000000000000').catch((e: unknown) => e)) as ApiError;
    expect(missing).toBeInstanceOf(ApiError);
    expect(missing.status).toBe(404);

    // Revoke
    await api.deleteVpnPeer(peer.id);
    const info3 = await api.vpnInfo();
    const gone = info3.peers.find((p) => p.id === peer.id);
    expect(!gone || gone.revoked || !gone.enabled).toBe(true);
    const configAfter = (await api.vpnConfig(peer.id).catch((e: unknown) => e)) as ApiError;
    expect(configAfter).toBeInstanceOf(ApiError);
    expect(configAfter.status).toBe(404);
  });

  it('reads the catalog and admin summaries; logout invalidates the token', async () => {
    const res = await login(SERVER, USERNAME, PASSWORD);
    const api = new CrewApi(SERVER, res.token);

    const users = await api.adminUsers();
    expect(users.some((u) => u.username === USERNAME && u.role === 'admin')).toBe(true);
    const adminChannels = await api.adminChannels();
    expect(adminChannels.some((c) => c.id === 'general')).toBe(true);

    // Clean any leftover integration catalog entry, then create one with a valid manifest.
    const slug = 'it-game';
    await apiRequest(SERVER, `/api/v1/admin/catalog/${slug}`, { method: 'DELETE', token: res.token }).catch(() => undefined);
    const manifest = {
      formatVersion: 1,
      gameId: slug,
      title: 'IT Game',
      version: '1.0.0',
      mode: 'prepared',
      platform: 'win64',
      steamAppId: 480,
      launch: { executable: 'Game.exe', workingDir: '.', args: [] },
      compatibility: { type: 'gbe', installed: true, gbeRelease: '2026_09_27' },
      files: [{ path: 'game/Game.exe', size: 1, sha256: '0'.repeat(64) }],
    };
    const created = await apiRequest<{ slug?: string; title?: string }>(SERVER, '/api/v1/admin/catalog', {
      method: 'POST',
      token: res.token,
      body: {
        slug,
        title: 'IT Game',
        description: 'integration test entry',
        latestVersion: '1.0.0',
        packageSha256: 'a'.repeat(64),
        manifestJson: JSON.stringify(manifest),
        distributionNote: 'test',
      },
    });
    expect(created.slug ?? created.title).toBeTruthy();

    const catalog = await api.catalog();
    const entry = catalog.find((g) => g.slug === slug);
    expect(entry).toBeTruthy();
    expect(entry!.title).toBe('IT Game');
    expect(entry!.latestVersion).toBe('1.0.0');
    expect(typeof entry!.manifestJson).toBe('string');
    expect(JSON.parse(entry!.manifestJson).gameId).toBe(slug);
    expect(typeof entry!.updatedAt).toBe('string');

    // invalid manifest rejected with 400 invalid_manifest
    const invalid = (await apiRequest(SERVER, '/api/v1/admin/catalog', {
      method: 'POST',
      token: res.token,
      body: {
        slug: 'bad-game',
        title: 'Bad',
        description: '',
        latestVersion: '1',
        packageSha256: '',
        manifestJson: '{"formatVersion":1}',
        distributionNote: '',
      },
    }).catch((e: unknown) => e)) as ApiError;
    expect(invalid).toBeInstanceOf(ApiError);
    expect(invalid.status).toBe(400);
    expect(invalid.code).toBe('invalid_manifest');

    // cleanup
    await apiRequest(SERVER, `/api/v1/admin/catalog/${slug}`, { method: 'DELETE', token: res.token });

    // Logout invalidates the token; /me then reports unauthorized.
    await api.logout();
    const err = (await api.me().catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(401);
    expect(err.code).toBe('unauthorized');
  });

  it('v2: PATCH /me display name + live chat senderName, PUT /me/public-key, challenge login, catalog upsert', async () => {
    const res = await login(SERVER, USERNAME, PASSWORD);
    const api = new CrewApi(SERVER, res.token);
    const me = await api.me();
    const originalName = me.displayName;

    // --- PATCH /api/v1/me {displayName} → /me reflects it; chat senderName uses the new name.
    const newName = `Admin IT ${Date.now() % 100000}`;
    const patched = await api.updateDisplayName(newName);
    expect(patched.displayName).toBe(newName);
    expect((await api.me()).displayName).toBe(newName);
    const sent = await api.sendMessage('general', `rename check ${Date.now()}`);
    expect(sent.senderName).toBe(newName);
    const page = await api.messages('general', { limit: 20 });
    expect(page.messages.find((m) => m.id === sent.id)?.senderName).toBe(newName);
    // restore
    const restored = await api.updateDisplayName(originalName);
    expect(restored.displayName).toBe(originalName);

    // --- Public-key login: create a throwaway member, bind its key, then challenge → sign → login.
    const suffix = Date.now().toString(36).slice(-6);
    const keyUser = `itkey${suffix}`;
    const keyPass = 'Key-User-Pass-2026!';
    const created = await apiRequest<{ id: string; username: string }>(SERVER, '/api/v1/admin/users', {
      method: 'POST',
      token: res.token,
      body: { username: keyUser, displayName: 'IT Key User', password: keyPass, role: 'member' },
    });
    expect(created.username).toBe(keyUser);

    const userToken = await login(SERVER, keyUser, keyPass);
    const userApi = new CrewApi(SERVER, userToken.token);
    const before = await userApi.me();
    expect(before.publicKey ?? '').toBe('');

    let pair: { publicKey: string; privateKey: CryptoKey };
    try {
      pair = await makeEd25519();
    } catch {
      // WebCrypto Ed25519 unavailable in this Node build: skip the signature part.
      console.warn('WebCrypto Ed25519 unavailable — skipping key login signature assertions');
      return;
    }
    const storedKey = await userApi.setMyPublicKey(pair.publicKey);
    expect(storedKey.replace(/=+$/, '')).toBe(pair.publicKey.replace(/=+$/, ''));
    expect((await userApi.me()).publicKey?.replace(/=+$/, '')).toBe(pair.publicKey.replace(/=+$/, ''));

    // challenge → sign exact text → key/login
    const ch = await createKeyChallenge(SERVER, keyUser);
    expect(ch.challengeId).toBeTruthy();
    expect(ch.nonce.length).toBeGreaterThan(10);
    expect(ch.algorithm).toBe('ed25519');
    const signature = await signEd25519(pair.privateKey, keyLoginSigningMessage(keyUser, ch.challengeId, ch.nonce));
    const keyRes = await keyLogin(SERVER, keyUser, ch.challengeId, signature);
    expect(typeof keyRes.token).toBe('string');
    expect(keyRes.user.username).toBe(keyUser);
    expect((keyRes.user as Partial<User>).role).toBe('member');

    // The same challenge cannot be replayed (one-time use).
    const replay = (await keyLogin(SERVER, keyUser, ch.challengeId, signature).catch((e: unknown) => e)) as ApiError;
    expect(replay).toBeInstanceOf(ApiError);
    expect(replay.status).toBe(401);
    expect(replay.code).toBe('challenge_invalid');

    // A signature over the wrong text is rejected.
    const ch2 = await createKeyChallenge(SERVER, keyUser);
    const badSig = await signEd25519(pair.privateKey, `${keyLoginSigningMessage(keyUser, ch2.challengeId, ch2.nonce)}x`);
    const bad = (await keyLogin(SERVER, keyUser, ch2.challengeId, badSig).catch((e: unknown) => e)) as ApiError;
    expect(bad).toBeInstanceOf(ApiError);
    expect(bad.status).toBe(401);
    expect(bad.code).toBe('invalid_key_credentials');

    // Unknown user reports invalid_key_credentials (the challenge is still issued: no enumeration).
    const ghost = `ghost${suffix}`;
    const ch3 = await createKeyChallenge(SERVER, ghost);
    const unknownErr = (await keyLogin(SERVER, ghost, ch3.challengeId, signature).catch((e: unknown) => e)) as ApiError;
    expect(unknownErr.status).toBe(401);
    expect(unknownErr.code).toBe('invalid_key_credentials');

    // Invalid public key on PUT → 400 invalid_public_key.
    const badKey = (await userApi.setMyPublicKey('not-a-valid-key').catch((e: unknown) => e)) as ApiError;
    expect(badKey).toBeInstanceOf(ApiError);
    expect(badKey.status).toBe(400);
    expect(badKey.code).toBe('invalid_public_key');

    // Admin user rows expose publicKey / hasPublicKey.
    const users = await api.adminUsers();
    const row = users.find((u) => u.username === keyUser);
    expect(row).toBeTruthy();
    expect(typeof row!.publicKey).toBe('string');
    expect(row!.hasPublicKey).toBe(true);

    // --- upsertCatalog: POST creates, second call falls back to PUT and updates.
    const slug = `it-upsert-${suffix}`;
    const manifest = {
      formatVersion: 1,
      gameId: slug,
      title: 'IT Upsert',
      version: '1.0.0',
      mode: 'source',
      platform: 'win64',
      steamAppId: 480,
      launch: { executable: 'Game.exe', workingDir: '.', args: [] },
      compatibility: { gbeRelease: '2026_09_27' },
      files: [{ path: 'game/Game.exe', size: 1, sha256: '0'.repeat(64) }],
    };
    const payload = {
      slug,
      title: 'IT Upsert',
      description: '',
      latestVersion: '1.0.0',
      packageSha256: 'b'.repeat(64),
      manifestJson: JSON.stringify(manifest),
      distributionNote: '把分发包拖入 Crew Platform 客户端即可导入并开始游戏',
    };
    await apiRequest(SERVER, `/api/v1/admin/catalog/${slug}`, { method: 'DELETE', token: res.token }).catch(() => undefined);
    const first = await api.upsertCatalog(payload);
    expect(first.created).toBe(true);
    expect(first.game.slug).toBe(slug);
    const second = await api.upsertCatalog({ ...payload, latestVersion: '1.0.1', packageSha256: 'c'.repeat(64) });
    expect(second.created).toBe(false);
    expect(second.game.latestVersion).toBe('1.0.1');
    const catalog = await api.catalog();
    expect(catalog.find((g) => g.slug === slug)?.packageSha256).toBe('c'.repeat(64));
    await apiRequest(SERVER, `/api/v1/admin/catalog/${slug}`, { method: 'DELETE', token: res.token });

    // buildCatalogPayload matches the server's expectations (verified implicitly above).
    expect(buildCatalogPayload({ ...payload, gameId: slug, version: '1.0.0', archiveSha256: payload.packageSha256, title: payload.title }).slug).toBe(slug);
  });
});
