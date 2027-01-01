import { describe, expect, it, vi } from 'vitest';
import { ApiError } from './api';
import { KEY_LOGIN_CONTEXT, keyLoginSigningMessage, keyLoginWithRetry, type KeyLoginDeps } from './keyLogin';
import type { KeyChallenge, LoginResponse } from '../types';

const CHALLENGE: KeyChallenge = {
  challengeId: 'challenge-1',
  nonce: 'bm9uY2UtMzItYnl0ZXMtYmFzZTY0LXZhbHVlISE=',
  expiresAt: '2099-01-01T00:00:00Z',
  algorithm: 'ed25519',
};

const LOGIN: LoginResponse = {
  token: 'tok-1',
  expiresAt: '2099-01-01T00:00:00Z',
  user: { id: 'u1', username: 'alice', displayName: 'Alice', role: 'member' },
};

function deps(overrides: Partial<KeyLoginDeps> = {}) {
  const challenge = vi.fn(async (): Promise<KeyChallenge> => CHALLENGE);
  const sign = vi.fn(async () => ({ signature: 'c2lnbmF0dXJl' }));
  const login = vi.fn(async (): Promise<LoginResponse> => LOGIN);
  return { challenge, sign, login, ...overrides };
}

describe('key login signing message (contract §8.1)', () => {
  it('is exactly "crew-key-login-v1\\n<username>\\n<challengeId>\\n<nonce>"', () => {
    expect(KEY_LOGIN_CONTEXT).toBe('crew-key-login-v1');
    expect(keyLoginSigningMessage('alice', 'challenge-1', 'bm9uY2U=')).toBe(
      'crew-key-login-v1\nalice\nchallenge-1\nbm9uY2U=',
    );
  });

  it('keeps the nonce verbatim (padded base64, no trimming inside the text)', () => {
    const msg = keyLoginSigningMessage('bob.smith', 'c-9', 'AbCd+/==');
    expect(msg.split('\n')).toEqual(['crew-key-login-v1', 'bob.smith', 'c-9', 'AbCd+/==']);
  });
});

describe('keyLoginWithRetry', () => {
  it('runs challenge → sign → login', async () => {
    const d = deps();
    const res = await keyLoginWithRetry('http://srv', '  alice  ', d);
    expect(res.token).toBe('tok-1');
    expect(d.challenge).toHaveBeenCalledTimes(1);
    expect(d.challenge).toHaveBeenCalledWith('http://srv', 'alice');
    expect(d.sign).toHaveBeenCalledWith({
      username: 'alice',
      challengeId: CHALLENGE.challengeId,
      nonce: CHALLENGE.nonce,
    });
    expect(d.login).toHaveBeenCalledWith('http://srv', 'alice', CHALLENGE.challengeId, 'c2lnbmF0dXJl');
  });

  it('refreshes the challenge and retries exactly once on challenge_invalid', async () => {
    const second: KeyChallenge = { ...CHALLENGE, challengeId: 'challenge-2', nonce: 'bm9uY2UtMg==' };
    const challenge = vi
      .fn<KeyLoginDeps['challenge']>()
      .mockResolvedValueOnce(CHALLENGE)
      .mockResolvedValueOnce(second);
    const sign = vi
      .fn<KeyLoginDeps['sign']>()
      .mockResolvedValueOnce({ signature: 'sig-1' })
      .mockResolvedValueOnce({ signature: 'sig-2' });
    const login = vi
      .fn<KeyLoginDeps['login']>()
      .mockRejectedValueOnce(new ApiError(401, 'challenge_invalid', '登录挑战已失效，请重试'))
      .mockResolvedValueOnce(LOGIN);

    const res = await keyLoginWithRetry('http://srv', 'alice', { challenge, sign, login });
    expect(res.token).toBe('tok-1');
    expect(challenge).toHaveBeenCalledTimes(2);
    expect(sign).toHaveBeenCalledTimes(2);
    expect(sign.mock.calls[1][0]).toEqual({ username: 'alice', challengeId: 'challenge-2', nonce: second.nonce });
    expect(login.mock.calls[1]).toEqual(['http://srv', 'alice', 'challenge-2', 'sig-2']);
  });

  it('stops after the second challenge_invalid (no infinite retry)', async () => {
    const challenge = vi.fn(async () => CHALLENGE);
    const sign = vi.fn(async () => ({ signature: 'sig' }));
    const login = vi.fn(async () => {
      throw new ApiError(401, 'challenge_invalid', '登录挑战已失效，请重试');
    });
    const err = await keyLoginWithRetry('http://srv', 'alice', { challenge, sign, login }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe('challenge_invalid');
    expect(challenge).toHaveBeenCalledTimes(2);
    expect(login).toHaveBeenCalledTimes(2);
  });

  it('does not retry other errors (wrong key / unknown user / disabled)', async () => {
    for (const code of ['invalid_key_credentials', 'account_disabled', 'rate_limited']) {
      const challenge = vi.fn(async () => CHALLENGE);
      const sign = vi.fn(async () => ({ signature: 'sig' }));
      const login = vi.fn(async () => {
        throw new ApiError(code === 'account_disabled' ? 403 : 401, code, code);
      });
      const err = await keyLoginWithRetry('http://srv', 'alice', { challenge, sign, login }).catch((e: unknown) => e);
      expect((err as ApiError).code).toBe(code);
      expect(challenge).toHaveBeenCalledTimes(1);
    }
  });

  it('propagates signing errors (e.g. no local key) without calling login', async () => {
    const challenge = vi.fn(async () => CHALLENGE);
    const sign = vi.fn(async () => {
      throw new Error('本机还没有登录密钥（key_missing）');
    });
    const login = vi.fn(async () => LOGIN);
    await expect(keyLoginWithRetry('http://srv', 'alice', { challenge, sign, login })).rejects.toThrow('key_missing');
    expect(login).not.toHaveBeenCalled();
  });

  it('rejects an empty username before doing anything', async () => {
    const d = deps();
    await expect(keyLoginWithRetry('http://srv', '   ', d)).rejects.toMatchObject({ code: 'invalid_request' });
    expect(d.challenge).not.toHaveBeenCalled();
  });
});
