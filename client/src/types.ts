// Shared types: server API (docs/CONTRACT.md §2 + v2 §8.1), desktop bridge commands (client/src-tauri, §8.3).

export type Role = 'admin' | 'member';

export type ToastKind = 'info' | 'success' | 'warn' | 'error';

/** App-level toast emitter passed down to every view. */
export type PushToast = (kind: ToastKind, text: string) => void;

export interface User {
  id: string;
  username: string;
  displayName: string;
  role: Role;
  /** Ed25519 public key bound to the account (Base64, 44 chars) — null when none. */
  publicKey?: string | null;
}

export interface Session {
  token: string;
  expiresAt: string;
  user: User;
}

export interface LoginResponse {
  token: string;
  expiresAt: string;
  user: User;
}

/** POST /api/v1/auth/key/challenge (contract §8.1). */
export interface KeyChallenge {
  challengeId: string;
  nonce: string;
  expiresAt: string;
  algorithm: string;
}

export interface Meta {
  serverVersion: string;
  gbeRelease: string;
  chatMaxLength: number;
  features: string[];
}

export interface Channel {
  id: string;
  name: string;
  description: string;
}

export interface Message {
  id: string;
  channelId: string;
  senderId: string;
  senderName: string;
  content: string;
  createdAt: string;
}

export interface MessagesPage {
  messages: Message[];
  hasMore: boolean;
}

export interface OnlineUser {
  userId: string;
  username: string;
  displayName: string;
}

export interface CatalogGame {
  slug: string;
  title: string;
  description: string;
  latestVersion: string;
  packageSha256: string;
  manifestJson: string;
  distributionNote: string;
  updatedAt: string;
}

/** Body of POST /api/v1/admin/catalog and PUT /api/v1/admin/catalog/{slug}. */
export interface CatalogUpsert {
  slug: string;
  title: string;
  description: string;
  latestVersion: string;
  packageSha256: string;
  manifestJson: string;
  distributionNote: string;
}

/** Row of GET /api/v1/admin/users (contract §2.3 + §8.1). */
export interface AdminUser {
  id: string;
  username: string;
  displayName: string;
  role: Role;
  disabled: boolean;
  createdAt: string;
  lastLoginAt?: string | null;
  publicKey?: string;
  hasPublicKey?: boolean;
}

export interface VpnServerInfo {
  endpoint: string;
  publicKey: string;
  dns: string;
  subnet: string;
  serverAddress: string;
}

export interface VpnPeer {
  id: string;
  label: string;
  publicKey: string;
  allowedIp: string;
  address: string;
  enabled: boolean;
  revoked: boolean;
  createdAt: string;
}

export interface VpnInfo {
  enabled: boolean;
  server: VpnServerInfo;
  peers: VpnPeer[];
}

// ---------------------------------------------------------------------------
// Desktop-local types (must stay in sync with src-tauri/src/*.rs serde names,
// which are all `rename_all = "camelCase"`).
// ---------------------------------------------------------------------------

/** Portable settings (contract §8.3): only the GBE language and overlay toggle remain. */
export interface Settings {
  language: string;
  overlay: boolean;
}

/** get_runtime_config — CREW_SERVER_URL override for local development. */
export interface RuntimeConfig {
  serverUrl: string | null;
}

export interface AuthKeyStatus {
  hasKey: boolean;
  publicKey: string;
  algorithm: string;
}

export interface AuthKeyInfo {
  publicKey: string;
  algorithm: string;
}

export interface SignatureResult {
  signature: string;
}

export interface SyncAccountFailed {
  gameId: string;
  error: string;
}

export interface SyncAccountNameResult {
  updated: string[];
  failed: SyncAccountFailed[];
}

export interface CompatInstallOptions {
  accountName?: string;
  language?: string;
  overlay?: boolean;
  mode?: string;
  listenPort?: number;
  force?: boolean;
  appId?: number;
}

export type CompatState = 'installed' | 'not_installed' | 'needs_repair';

export interface CompatStatus {
  gameId: string;
  installed: boolean;
  statePresent: boolean;
  verifyOk: boolean;
  gbeRelease: string;
  overlay: boolean;
  appId: number;
  /** Install mode recorded in state.json: "regular" | "steamclient" | "". */
  mode: string;
  /** Launch mode recorded in state.json: "direct" | "loader" | "". */
  launchVia: string;
  issues: string[];
  state: CompatState;
  binaryFound: boolean;
  message: string;
}

/** Result of `crew-compat launch-info --game-dir <game> --json`. */
export interface LaunchInfo {
  ok: boolean;
  installed: boolean;
  launchVia: 'direct' | 'loader' | string;
  /** Path relative to the game directory; "" means fall back to the manifest launch. */
  executable: string;
  workingDir: string;
  args: string[];
}

export interface LibraryGame {
  gameId: string;
  title: string;
  version: string;
  mode: string;
  platform: string;
  steamAppId: number;
  executable: string;
  workingDir: string;
  args: string[];
  notes: string;
  rootDir: string;
  gameDir: string;
  /** `<installDir>/dist/<gameId>-<version>.crewpack.zip` when that file exists. */
  distZipPath: string | null;
  manifestOk: boolean;
  compat: CompatStatus;
}

export interface ImportOutcome {
  game: LibraryGame;
  messages: string[];
  warning: string | null;
}

export interface SourceImportRequest {
  sourceDir: string;
  title: string;
  gameId: string;
  version: string;
  exe: string;
  appId: number;
  workingDir?: string;
  args?: string[];
  notes?: string;
  accountName?: string;
}

export interface AdminAddGameRequest extends SourceImportRequest {}

export interface PublishInfo {
  gameId: string;
  zipPath: string;
  archiveSha256: string;
  manifestJson: string;
  title: string;
  version: string;
}

export interface AdminAddGameResult extends PublishInfo {
  game: LibraryGame;
  messages: string[];
  warning: string | null;
}

export interface SourceScan {
  suggestedExe: string;
  exeCandidates: string[];
  title: string;
  gameId: string;
}

export interface DropTarget {
  kind: 'zip' | 'dir' | 'other' | string;
  path: string;
}

export interface VerifyResult {
  ok: boolean;
  issues: string[];
  raw: string;
}

export interface CompatActionResult {
  message: string;
  raw: string;
  restored: string[];
  removed: string[];
}

export interface LaunchResult {
  gameId: string;
  pid: number;
  startedAtMs: number;
  exe: string;
  cwd: string;
  /** "loader" (steamclient_loader_x64.exe) or "direct" (game exe). */
  launchVia: string;
  /** Executable relative to the game directory. */
  launchedExe: string;
  /** Manifest `launch.executable` file name — the process watched for running/exit (v3). */
  gameExe?: string;
  /** Observed game process id once seen (loader mode); null right after launch. */
  gamePid?: number | null;
  /** "process" (watch game exe) | "loader" (fallback to loader child) | "direct". */
  monitor?: string;
}

export interface RunningGame {
  gameId: string;
  /** Effective pid: the observed game process when known, else the started process. */
  pid: number;
  startedAtMs: number;
  exe: string;
  launchVia?: string;
  /** Game process id (loader mode; null until observed) or the direct child pid. */
  gamePid?: number | null;
  /** Loader child pid in loader mode (null in direct mode). */
  loaderPid?: number | null;
  /** Manifest game executable file name being watched (loader mode). */
  gameExe?: string | null;
  /** "process" | "loader" | "direct". */
  monitor?: string;
}

export interface KeyPair {
  privateKey: string;
  publicKey: string;
}

export interface WriteConfigResult {
  libraryPath: string;
  exportPath: string | null;
  warnings: string[];
}

export interface WireguardStatus {
  installed: boolean;
  exePath: string | null;
  /** "bundled" (shipped with the client) | "programfiles" | "path" | null (v3). */
  source?: 'bundled' | 'programfiles' | 'path' | string | null;
  /** Is the `WireGuardManager` service RUNNING? Installed automatically on first connect (v3.1). */
  managerActive?: boolean;
  tunnelName: string | null;
  tunnelActive: boolean;
  serviceExists: boolean;
  message: string;
}

export interface WireguardActionResult {
  message: string;
  raw: string;
  tunnelActive: boolean;
}
