// Publishing helpers for the admin "add game → publish to the server" flow (contract §8.3):
// the exact catalog body, client-side validators mirrored from the server/Rust rules,
// public-key fingerprints and small path helpers used by the UI.
import type { CatalogUpsert, DropTarget, PublishInfo } from '../types';

/** Fixed distribution note stored in the server catalog (contract §8.3). */
export const CATALOG_DISTRIBUTION_NOTE = '把分发包拖入 Crew Platform 客户端即可导入并开始游戏';

export const GAME_ID_RE = /^[a-z0-9][a-z0-9._-]{1,63}$/;
/** Catalog slug rule from contract §2.3: `[a-z0-9][a-z0-9-]{1,47}`. */
export const SLUG_RE = /^[a-z0-9][a-z0-9-]{1,47}$/;
export const VERSION_RE = /^[a-z0-9][a-z0-9._+-]{0,63}$/;
export const USERNAME_RE = /^[a-z0-9][a-z0-9._-]{2,31}$/;

export interface PublishSource {
  gameId: string;
  title: string;
  version: string;
  archiveSha256: string;
  manifestJson: string;
}

/** Body for POST /api/v1/admin/catalog (and PUT /api/v1/admin/catalog/{slug}). */
export function buildCatalogPayload(info: PublishInfo | PublishSource): CatalogUpsert {
  return {
    slug: info.gameId,
    title: info.title,
    description: '',
    latestVersion: info.version,
    packageSha256: info.archiveSha256,
    manifestJson: info.manifestJson,
    distributionNote: CATALOG_DISTRIBUTION_NOTE,
  };
}

export function isValidGameId(value: string): boolean {
  return GAME_ID_RE.test(value);
}

export function isValidSlug(value: string): boolean {
  return SLUG_RE.test(value);
}

export function isValidVersion(value: string): boolean {
  return VERSION_RE.test(value);
}

/** Short display fingerprint of an Ed25519 public key (first 8 + last 6 chars). */
export function keyFingerprint(publicKey: string): string {
  const k = (publicKey ?? '').trim();
  if (!k) return '';
  if (k.length <= 16) return k;
  return `${k.slice(0, 8)}…${k.slice(-6)}`;
}

/** Turn an arbitrary folder/file name into a catalog-safe game id (a-z0-9-, 2..48). */
export function slugifyGameId(name: string): string {
  let out = '';
  let lastDash = false;
  for (const ch of (name ?? '').toLowerCase()) {
    if ((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
      out += ch;
      lastDash = false;
    } else if (out && !lastDash) {
      out += '-';
      lastDash = true;
    }
    if (out.length >= 48) break;
  }
  out = out.replace(/-+$/g, '');
  if (out.length < 2) out = `game-${out || 'local'}`;
  return out.slice(0, 48).replace(/-+$/g, '');
}

/** Basename of a Windows or POSIX path. */
export function fileNameFromPath(path: string): string {
  const parts = (path ?? '').split(/[\\/]/).filter((s) => s.length > 0);
  return parts.length ? parts[parts.length - 1] : '';
}

/** What a resolved drop target means for the UI ('' when nothing usable was dropped). */
export function dropKind(target: DropTarget | null | undefined): 'zip' | 'dir' | 'other' | '' {
  if (!target || !target.path) return '';
  if (target.kind === 'zip' || target.kind === 'dir' || target.kind === 'other') return target.kind;
  return '';
}
