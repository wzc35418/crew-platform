// Startup server URL resolution (contract §8.3): the server address is built in and not
// editable. Desktop builds may override it at runtime through the Tauri `get_runtime_config`
// command (Rust reads CREW_SERVER_URL for local development / testing); the Web preview
// always uses the compiled-in default.
import { DEFAULT_SERVER_URL, normalizeServerUrl } from './api';
import { invokeDesktop, isDesktop } from './bridge';
import type { RuntimeConfig } from '../types';

/**
 * Returns the normalized server base URL. Never throws: an invalid or empty runtime
 * override falls back to the built-in default.
 */
export async function resolveServerUrl(): Promise<string> {
  let chosen = DEFAULT_SERVER_URL;
  if (isDesktop()) {
    try {
      const cfg = await invokeDesktop<RuntimeConfig>('get_runtime_config');
      const override = typeof cfg?.serverUrl === 'string' ? cfg.serverUrl.trim() : '';
      if (override) chosen = override;
    } catch {
      // A missing command / broken IPC must not prevent the app from starting.
    }
  }
  try {
    return normalizeServerUrl(chosen);
  } catch {
    return normalizeServerUrl('http://106.54.223.171:18080');
  }
}
