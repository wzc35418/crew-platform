import { afterEach, describe, expect, it, vi } from 'vitest';
import { resolveServerUrl } from './runtime';

function stubTauri(invoke: (cmd: string, args?: Record<string, unknown>) => unknown) {
  const spy = vi.fn(invoke);
  vi.stubGlobal('window', { __TAURI__: { core: { invoke: spy } } });
  return spy;
}

describe('resolveServerUrl (startup server URL, contract §8.3)', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('uses the built-in default in the web preview (no Tauri global)', async () => {
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');
  });

  it('uses the built-in default when get_runtime_config returns serverUrl: null', async () => {
    const spy = stubTauri(() => Promise.resolve({ serverUrl: null }));
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');
    expect(spy).toHaveBeenCalledWith('get_runtime_config', {});
  });

  it('uses the runtime override (CREW_SERVER_URL) and normalizes it', async () => {
    stubTauri(() => Promise.resolve({ serverUrl: 'http://127.0.0.1:18080/' }));
    await expect(resolveServerUrl()).resolves.toBe('http://127.0.0.1:18080');

    stubTauri(() => Promise.resolve({ serverUrl: '  127.0.0.1:18080  ' }));
    await expect(resolveServerUrl()).resolves.toBe('http://127.0.0.1:18080');
  });

  it('ignores blank overrides and falls back to the default', async () => {
    stubTauri(() => Promise.resolve({ serverUrl: '   ' }));
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');
  });

  it('falls back to the default when the command fails or returns garbage', async () => {
    stubTauri(() => Promise.reject('boom'));
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');

    stubTauri(() => Promise.resolve(null));
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');

    stubTauri(() => Promise.resolve({ serverUrl: 'ftp://nope' }));
    await expect(resolveServerUrl()).resolves.toBe('http://106.54.223.171:18080');
  });
});
