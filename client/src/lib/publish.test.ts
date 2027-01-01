import { describe, expect, it } from 'vitest';
import {
  CATALOG_DISTRIBUTION_NOTE,
  buildCatalogPayload,
  dropKind,
  fileNameFromPath,
  isValidGameId,
  isValidSlug,
  isValidVersion,
  keyFingerprint,
  slugifyGameId,
} from './publish';

describe('catalog publishing payload (contract §8.3)', () => {
  const info = {
    gameId: 'my-game',
    title: 'My Game',
    version: '1.2.3',
    archiveSha256: 'a'.repeat(64),
    manifestJson: '{"formatVersion":1}',
  };

  it('uses the fixed distribution note', () => {
    expect(CATALOG_DISTRIBUTION_NOTE).toBe('把分发包拖入 Crew Platform 客户端即可导入并开始游戏');
  });

  it('maps AddGameResult/PublishInfo to the exact POST/PUT body', () => {
    expect(buildCatalogPayload(info)).toEqual({
      slug: 'my-game',
      title: 'My Game',
      description: '',
      latestVersion: '1.2.3',
      packageSha256: 'a'.repeat(64),
      manifestJson: '{"formatVersion":1}',
      distributionNote: '把分发包拖入 Crew Platform 客户端即可导入并开始游戏',
    });
  });

  it('accepts the extra fields of AdminAddGameResult without leaking them into the body', () => {
    const rich = { ...info, zipPath: 'C:/x/dist/my-game-1.2.3.crewpack.zip', game: { gameId: 'my-game' } };
    const body = buildCatalogPayload(rich as never);
    expect(Object.keys(body).sort()).toEqual(
      ['description', 'distributionNote', 'latestVersion', 'manifestJson', 'packageSha256', 'slug', 'title'].sort(),
    );
    expect(JSON.stringify(body)).not.toContain('zipPath');
  });
});

describe('validators mirrored from Rust / server rules', () => {
  it('gameId: 2-64 chars, lowercase start, [a-z0-9._-]', () => {
    expect(isValidGameId('selftest-game')).toBe(true);
    expect(isValidGameId('a1')).toBe(true);
    expect(isValidGameId('my.game_v2-beta')).toBe(true);
    expect(isValidGameId('a')).toBe(false);
    expect(isValidGameId('-abc')).toBe(false);
    expect(isValidGameId('Abc')).toBe(false);
    expect(isValidGameId('has space')).toBe(false);
    expect(isValidGameId('x'.repeat(65))).toBe(false);
    expect(isValidGameId('x'.repeat(64))).toBe(true);
  });

  it('slug (catalog): 2-48 chars, only lowercase letters/digits/hyphen', () => {
    expect(isValidSlug('my-game')).toBe(true);
    expect(isValidSlug('a1')).toBe(true);
    expect(isValidSlug('my_game')).toBe(false);
    expect(isValidSlug('my.game')).toBe(false);
    expect(isValidSlug('My-Game')).toBe(false);
    expect(isValidSlug('x'.repeat(48))).toBe(true);
    expect(isValidSlug('x'.repeat(49))).toBe(false);
  });

  it('version: starts alphanumeric, then [a-z0-9._+-], up to 64 chars', () => {
    expect(isValidVersion('1.0.0')).toBe(true);
    expect(isValidVersion('2.0.0-beta.1+build5')).toBe(true);
    expect(isValidVersion('v1')).toBe(true);
    expect(isValidVersion('.1')).toBe(false);
    expect(isValidVersion('1 0')).toBe(false);
    expect(isValidVersion('')).toBe(false);
    expect(isValidVersion('x'.repeat(65))).toBe(false);
  });
});

describe('keyFingerprint', () => {
  it('returns empty for empty input and keeps short keys intact', () => {
    expect(keyFingerprint('')).toBe('');
    expect(keyFingerprint('   ')).toBe('');
    expect(keyFingerprint('shortkey')).toBe('shortkey');
  });

  it('shows first 8 + … + last 6 characters of a 44-char public key', () => {
    const key = 'AbCdEfGh' + 'x'.repeat(30) + 'WxYz12';
    expect(key).toBe(key); // 8 + 30 + 6 = 44
    expect(keyFingerprint(key)).toBe('AbCdEfGh…WxYz12');
    expect(keyFingerprint(`  ${key}  `)).toBe('AbCdEfGh…WxYz12');
  });
});

describe('slugifyGameId', () => {
  it('lowercases, collapses separators to hyphens and bounds the length', () => {
    expect(slugifyGameId('My Cool Game!')).toBe('my-cool-game');
    expect(slugifyGameId('  Demo_Game_v2  ')).toBe('demo-game-v2');
    // Non-ASCII letters are dropped (lossy) but the result still satisfies the slug rule.
    expect(slugifyGameId('Łódź Świat')).toBe('d-wiat');
    expect(slugifyGameId('A')).toBe('game-a');
    expect(slugifyGameId('!!!')).toBe('game-local');
    const long = slugifyGameId('x'.repeat(80));
    expect(long.length).toBeLessThanOrEqual(48);
    expect(isValidSlug(long)).toBe(true);
    for (const name of ['My Cool Game!', 'A', '!!!', 'Demo_Game_v2', 'Game (2024) - Remastered Edition']) {
      const slug = slugifyGameId(name);
      expect(isValidSlug(slug)).toBe(true);
    }
  });
});

describe('path + drop helpers', () => {
  it('fileNameFromPath handles Windows and POSIX paths', () => {
    expect(fileNameFromPath('C:\\Packs\\my-game-1.0.0.crewpack.zip')).toBe('my-game-1.0.0.crewpack.zip');
    expect(fileNameFromPath('/home/u/packs/a.zip')).toBe('a.zip');
    expect(fileNameFromPath('name.zip')).toBe('name.zip');
    expect(fileNameFromPath('')).toBe('');
    expect(fileNameFromPath('D:\\dir\\')).toBe('dir');
  });

  it('dropKind normalizes resolved drop targets', () => {
    expect(dropKind({ kind: 'zip', path: 'D:/a.zip' })).toBe('zip');
    expect(dropKind({ kind: 'dir', path: 'D:/dir' })).toBe('dir');
    expect(dropKind({ kind: 'other', path: 'D:/a.txt' })).toBe('other');
    expect(dropKind({ kind: 'zip', path: '' })).toBe('');
    expect(dropKind({ kind: 'weird', path: 'D:/x' })).toBe('');
    expect(dropKind(null)).toBe('');
    expect(dropKind(undefined)).toBe('');
  });
});
