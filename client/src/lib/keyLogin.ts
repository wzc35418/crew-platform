// Public-key login (Ed25519 challenge-response, docs/CONTRACT.md §8.1 / §8.3).
import type { KeyChallenge, LoginResponse } from '../types';
import { ApiError } from './api';

export const KEY_LOGIN_CONTEXT = 'crew-key-login-v1';

/**
 * Exact UTF-8 text signed by the client's Ed25519 key (contract §8.1):
 *   "crew-key-login-v1\n" + username + "\n" + challengeId + "\n" + nonce
 * The nonce is used verbatim as returned by the challenge endpoint.
 */
export function keyLoginSigningMessage(username: string, challengeId: string, nonce: string): string {
  return `${KEY_LOGIN_CONTEXT}\n${username}\n${challengeId}\n${nonce}`;
}

export interface KeyLoginDeps {
  challenge(serverUrl: string, username: string): Promise<KeyChallenge>;
  sign(args: { username: string; challengeId: string; nonce: string }): Promise<{ signature: string }>;
  login(serverUrl: string, username: string, challengeId: string, signature: string): Promise<LoginResponse>;
}

/**
 * challenge → sign → key/login. When the server answers `challenge_invalid`
 * (expired / already used / unknown) the whole challenge is fetched again and the
 * attempt is repeated exactly once; any other error is surfaced immediately.
 */
export async function keyLoginWithRetry(serverUrl: string, username: string, deps: KeyLoginDeps): Promise<LoginResponse> {
  const user = username.trim();
  if (!user) throw new ApiError(400, 'invalid_request', '请输入用户名');
  let lastError: unknown = null;
  for (let attempt = 0; attempt < 2; attempt++) {
    const challenge = await deps.challenge(serverUrl, user);
    const { signature } = await deps.sign({
      username: user,
      challengeId: challenge.challengeId,
      nonce: challenge.nonce,
    });
    try {
      return await deps.login(serverUrl, user, challenge.challengeId, signature);
    } catch (err) {
      lastError = err;
      const retriable = err instanceof ApiError && err.code === 'challenge_invalid';
      if (attempt === 0 && retriable) continue;
      throw err;
    }
  }
  throw lastError instanceof Error ? lastError : new ApiError(401, 'challenge_invalid', '登录挑战已失效，请重试');
}
