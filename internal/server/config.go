// Package server implements the Crew Platform crewserver: REST API, WebSocket
// chat hub, embedded web UI and SQLite persistence.
package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Protocol and policy constants. Values that are part of the contract in
// docs/CONTRACT.md are exported so tests and callers can refer to them.
const (
	// ServerVersion is reported by GET /api/v1/meta.
	ServerVersion = "0.1.0"
	// GBERelease is the gbe_fork release advertised to clients.
	GBERelease = "2026_09_27"

	// ChatMaxLength is the maximum message length in characters (runes).
	ChatMaxLength = 2000
	// SessionTTL is the default lifetime of a login session.
	SessionTTL = 30 * 24 * time.Hour

	// LoginMaxFailures is the number of failed logins (per username|IP)
	// within LoginFailureWindow that triggers a lockout.
	LoginMaxFailures = 5
	// LoginFailureWindow is how long failed login attempts are remembered.
	LoginFailureWindow = 10 * time.Minute
	// LoginLockDuration is how long a key stays locked after too many failures.
	LoginLockDuration = 5 * time.Minute

	// MessageRateLimit is the maximum number of chat messages a user may send
	// within MessageRateWindow (HTTP POST and WebSocket chat share the quota).
	MessageRateLimit = 30
	// MessageRateWindow is the sliding window for MessageRateLimit.
	MessageRateWindow = time.Minute

	// MaxActivePeersPerUser is the maximum number of non-revoked VPN peers a
	// user may register.
	MaxActivePeersPerUser = 3

	// DefaultWSClientSendBuffer is the per-connection outbound queue size. A
	// client whose queue is full is disconnected instead of blocking broadcast.
	DefaultWSClientSendBuffer = 64

	// WebSocket heartbeat timings (see docs/CONTRACT.md 2.3).
	wsPingPeriod = 30 * time.Second
	wsPongWait   = 60 * time.Second
	wsWriteWait  = 10 * time.Second
	// maxInboundWSMessageBytes bounds a single client->server WebSocket frame.
	maxInboundWSMessageBytes = 32 << 10

	// maxRequestBodyBytes is the default JSON request body limit.
	maxRequestBodyBytes = 1 << 20
	// maxCatalogBodyBytes allows large pasted manifests on catalog endpoints.
	maxCatalogBodyBytes = 32 << 20

	// defaultAdminUsername is used when CREW_ADMIN_USER is empty.
	defaultAdminUsername = "admin"

	// defaultListen is the default HTTP listen address. Port 18080 avoids the
	// 8080 commonly occupied by llama.cpp on the operator's machine (v2).
	defaultListen = "127.0.0.1:18080"
	// defaultVPNEndpoint is the WireGuard endpoint written into client configs.
	defaultVPNEndpoint = "106.54.223.171:51820"
	// DefaultWGInterface is the default WireGuard interface for auto sync.
	DefaultWGInterface = "wg0"

	// WireGuard auto-sync modes (CREW_WG_SYNC_MODE, v3).
	//   auto    — service on Windows, wg everywhere else (default)
	//   wg      — wg-quick strip + wg syncconf (Linux)
	//   service — WireGuard for Windows tunnel service commands
	WGModeAuto    = "auto"
	WGModeWG      = "wg"
	WGModeService = "service"

	// KeyLoginPrefix is the exact, fixed prefix of the Ed25519 login message:
	// "crew-key-login-v1\n" + username + "\n" + challengeId + "\n" + nonce.
	KeyLoginPrefix = "crew-key-login-v1\n"
	// KeyChallengeTTL is the lifetime of a key-login challenge.
	KeyChallengeTTL = 120 * time.Second
	// KeyChallengeMax bounds the in-memory challenge table.
	KeyChallengeMax = 10000
	// KeyChallengeRateLimit / KeyChallengeRateWindow limit challenge requests per client IP.
	KeyChallengeRateLimit  = 10
	KeyChallengeRateWindow = 10 * time.Minute
	// KeyLoginMaxFailures / KeyLoginFailureWindow limit failed key logins per username|IP.
	KeyLoginMaxFailures   = 10
	KeyLoginFailureWindow = 10 * time.Minute
)

// Environment variable names (docs/CONTRACT.md 2.1).
const (
	EnvListen          = "CREW_LISTEN"
	EnvDB              = "CREW_DB"
	EnvDataDir         = "CREW_DATA_DIR"
	EnvAdminUser       = "CREW_ADMIN_USER"
	EnvAdminPassword   = "CREW_ADMIN_PASSWORD"
	EnvAdminAllowCIDRs = "CREW_ADMIN_ALLOW_CIDRS"
	EnvTrustProxy      = "CREW_TRUST_PROXY"
	EnvVPNEndpoint     = "CREW_VPN_ENDPOINT"
	EnvVPNServerPublic = "CREW_VPN_SERVER_PUBLIC_KEY"
	EnvVPNSubnet       = "CREW_VPN_SUBNET"
	EnvVPNDNS          = "CREW_VPN_DNS"
	EnvLogLevel        = "CREW_LOG_LEVEL"
	// WireGuard auto-sync (v2, default off).
	EnvWGAutoSync  = "CREW_WG_AUTO_SYNC"
	EnvWGInterface = "CREW_WG_INTERFACE"
	EnvWGConfig    = "CREW_WG_CONFIG"
	// WireGuard auto-sync mode and Windows wireguard.exe override (v3).
	EnvWGSyncMode     = "CREW_WG_SYNC_MODE"
	EnvWGWireGuardExe = "CREW_WG_WIREGUARD_EXE"
)

// Config is the runtime configuration of a Server. LoadConfig builds it from
// environment variables; tests may construct it with DefaultConfig and
// override individual fields.
type Config struct {
	// Listen is the TCP listen address (CREW_LISTEN).
	Listen string
	// DBPath is the SQLite database file (CREW_DB). Defaults to
	// filepath.Join(DataDir, "crew.db").
	DBPath string
	// DataDir is the data directory (CREW_DATA_DIR).
	DataDir string
	// AdminUser is the bootstrap administrator username (CREW_ADMIN_USER).
	AdminUser string
	// AdminPassword is the bootstrap administrator password
	// (CREW_ADMIN_PASSWORD). When empty a random password is generated and
	// logged exactly once.
	AdminPassword string
	// AdminAllowCIDRs restricts /api/v1/admin/* and /admin* to these source
	// prefixes when non-empty (CREW_ADMIN_ALLOW_CIDRS).
	AdminAllowCIDRs []netip.Prefix
	// TrustProxy trusts the first X-Forwarded-For address (CREW_TRUST_PROXY).
	TrustProxy bool
	// VPNEndpoint is written into generated WireGuard client configs.
	VPNEndpoint string
	// VPNServerPublicKey is the WireGuard server public key. Empty leaves a
	// placeholder in generated client configs.
	VPNServerPublicKey string
	// VPNSubnet is the WireGuard subnet; the server takes the .1 address and
	// peers are allocated from .2 upwards.
	VPNSubnet netip.Prefix
	// VPNDNS is the DNS server written into client configs.
	VPNDNS string
	// LogLevel controls structured log verbosity.
	LogLevel slog.Level
	// WGAutoSync enables rewriting the WireGuard server config [Peer]
	// sections from the database and applying them with "wg syncconf"
	// (CREW_WG_AUTO_SYNC, default false).
	WGAutoSync bool
	// WGInterface is the WireGuard interface name (CREW_WG_INTERFACE, default wg0).
	WGInterface string
	// WGConfig is the WireGuard server config path (CREW_WG_CONFIG, default
	// /etc/wireguard/<iface>.conf).
	WGConfig string
	// WGSyncMode selects how auto sync applies the rewritten config
	// (CREW_WG_SYNC_MODE, default auto): auto = service on Windows and wg
	// elsewhere; wg = wg-quick strip + wg syncconf; service = WireGuard for
	// Windows tunnel-service commands.
	WGSyncMode string
	// WGWireGuardExe is the wireguard.exe used by service mode
	// (CREW_WG_WIREGUARD_EXE). Empty means the resolution order: explicit
	// value, <crewserver exe dir>\wireguard\wireguard.exe,
	// C:\Program Files\WireGuard\wireguard.exe, then wireguard.exe on PATH.
	WGWireGuardExe string

	// Now is the clock used for all persisted timestamps and rate limiting.
	// nil means time.Now. Tests inject a fake clock.
	Now func() time.Time
	// BcryptCost is the bcrypt cost. 0 means bcrypt.DefaultCost; tests may
	// lower it to bcrypt.MinCost to stay fast.
	BcryptCost int
	// LogWriter receives structured logs. nil means os.Stdout.
	LogWriter io.Writer
	// WSClientSendBuffer overrides DefaultWSClientSendBuffer when > 0.
	WSClientSendBuffer int

	// wgExeResolver is a test seam that overrides service-mode wireguard.exe
	// discovery (nil = resolveWireGuardExe: explicit path, bundled exe next to
	// crewserver.exe, Program Files, PATH). Unexported so it is not part of
	// the configuration surface.
	wgExeResolver func() string

	// v3.1 service-mode hardening test seams. Zero values mean the production
	// defaults: wgScExe = "sc.exe"; wgSCTimeout = 10s per sc.exe command;
	// wgInstallTimeout = 45s for wireguard.exe /installtunnelservice;
	// wgRemoveTimeout = 10s for polling a deleted tunnel service away;
	// wgPollInterval = 400ms between sc.exe query polls. Unexported: they only
	// exist so tests can substitute a fake sc helper and shorten timeouts.
	wgScExe          string
	wgSCTimeout      time.Duration
	wgInstallTimeout time.Duration
	wgRemoveTimeout  time.Duration
	wgPollInterval   time.Duration
}

// DefaultConfig returns the built-in defaults (no environment applied).
func DefaultConfig() Config {
	return Config{
		Listen:             defaultListen,
		DataDir:            "data",
		AdminUser:          defaultAdminUsername,
		VPNEndpoint:        defaultVPNEndpoint,
		VPNSubnet:          netip.MustParsePrefix("10.66.0.0/24"),
		VPNDNS:             "10.66.0.1",
		LogLevel:           slog.LevelInfo,
		WGAutoSync:         false,
		WGInterface:        DefaultWGInterface,
		WGConfig:           defaultWGConfigPath(DefaultWGInterface),
		WGSyncMode:         WGModeAuto,
		BcryptCost:         bcrypt.DefaultCost,
		WSClientSendBuffer: DefaultWSClientSendBuffer,
	}
}

// LoadConfig reads configuration from environment variables.
func LoadConfig(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := DefaultConfig()

	if v := strings.TrimSpace(getenv(EnvListen)); v != "" {
		cfg.Listen = v
	}
	if v := strings.TrimSpace(getenv(EnvDataDir)); v != "" {
		cfg.DataDir = v
	}
	cfg.DBPath = strings.TrimSpace(getenv(EnvDB))
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, "crew.db")
	}
	if v := strings.TrimSpace(getenv(EnvAdminUser)); v != "" {
		cfg.AdminUser = v
	} else {
		cfg.AdminUser = defaultAdminUsername
	}
	// Passwords are taken verbatim; only the presence of the variable matters.
	cfg.AdminPassword = getenv(EnvAdminPassword)

	if v := strings.TrimSpace(getenv(EnvAdminAllowCIDRs)); v != "" {
		prefixes, err := parseCIDRList(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: %w", EnvAdminAllowCIDRs, err)
		}
		cfg.AdminAllowCIDRs = prefixes
	}
	if v := strings.TrimSpace(getenv(EnvTrustProxy)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("%s 必须是 true 或 false: %q", EnvTrustProxy, v)
		}
		cfg.TrustProxy = b
	}
	if v := strings.TrimSpace(getenv(EnvVPNEndpoint)); v != "" {
		cfg.VPNEndpoint = v
	}
	cfg.VPNServerPublicKey = strings.TrimSpace(getenv(EnvVPNServerPublic))
	if v := strings.TrimSpace(getenv(EnvVPNSubnet)); v != "" {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return cfg, fmt.Errorf("%s 不是合法 CIDR: %q", EnvVPNSubnet, v)
		}
		cfg.VPNSubnet = p
	}
	if v := strings.TrimSpace(getenv(EnvVPNDNS)); v != "" {
		cfg.VPNDNS = v
	}
	if v := strings.TrimSpace(getenv(EnvLogLevel)); v != "" {
		lvl, err := parseLogLevel(v)
		if err != nil {
			return cfg, err
		}
		cfg.LogLevel = lvl
	}
	if v := strings.TrimSpace(getenv(EnvWGAutoSync)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("%s 必须是 true 或 false: %q", EnvWGAutoSync, v)
		}
		cfg.WGAutoSync = b
	}
	if v := strings.TrimSpace(getenv(EnvWGInterface)); v != "" {
		cfg.WGInterface = v
	}
	cfg.WGConfig = strings.TrimSpace(getenv(EnvWGConfig))
	if cfg.WGConfig == "" {
		cfg.WGConfig = defaultWGConfigPath(cfg.WGInterface)
	}
	mode, err := parseWGSyncMode(getenv(EnvWGSyncMode))
	if err != nil {
		return cfg, err
	}
	cfg.WGSyncMode = mode
	cfg.WGWireGuardExe = strings.TrimSpace(getenv(EnvWGWireGuardExe))
	return cfg, nil
}

// parseWGSyncMode validates CREW_WG_SYNC_MODE. Empty means "auto".
func parseWGSyncMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", WGModeAuto:
		return WGModeAuto, nil
	case WGModeWG:
		return WGModeWG, nil
	case WGModeService:
		return WGModeService, nil
	default:
		return "", fmt.Errorf("%s 必须是 auto/wg/service 之一: %q", EnvWGSyncMode, raw)
	}
}

// defaultWGConfigPath returns the conventional WireGuard config location
// (/etc/wireguard/<iface>.conf). Slashes are used literally because the
// default is meaningless on Windows anyway; operators set CREW_WG_CONFIG.
func defaultWGConfigPath(iface string) string {
	return "/etc/wireguard/" + iface + ".conf"
}

// parseCIDRList parses a comma separated list of CIDR prefixes.
func parseCIDRList(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("非法 CIDR %q: %w", part, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("%s 必须是 debug/info/warn/error 之一: %q", EnvLogLevel, s)
	}
}

// normalizeConfig fills defaults and validates fields for a Config that may
// have been constructed programmatically rather than through LoadConfig.
func normalizeConfig(cfg Config) (Config, error) {
	def := DefaultConfig()
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = def.Listen
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = def.DataDir
	}
	if strings.TrimSpace(cfg.DBPath) == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, "crew.db")
	}
	if strings.TrimSpace(cfg.AdminUser) == "" {
		cfg.AdminUser = defaultAdminUsername
	}
	if strings.TrimSpace(cfg.VPNEndpoint) == "" {
		cfg.VPNEndpoint = def.VPNEndpoint
	}
	if strings.TrimSpace(cfg.VPNDNS) == "" {
		cfg.VPNDNS = def.VPNDNS
	}
	if !cfg.VPNSubnet.IsValid() {
		cfg.VPNSubnet = def.VPNSubnet
	}
	subnet, err := normalizeVPNSubnet(cfg.VPNSubnet)
	if err != nil {
		return cfg, err
	}
	cfg.VPNSubnet = subnet
	for _, p := range cfg.AdminAllowCIDRs {
		if !p.IsValid() {
			return cfg, fmt.Errorf("CREW_ADMIN_ALLOW_CIDRS 中存在非法 CIDR: %s", p)
		}
	}
	if strings.TrimSpace(cfg.WGInterface) == "" {
		cfg.WGInterface = def.WGInterface
	}
	cfg.WGInterface = strings.TrimSpace(cfg.WGInterface)
	if strings.TrimSpace(cfg.WGConfig) == "" {
		cfg.WGConfig = defaultWGConfigPath(cfg.WGInterface)
	}
	mode, err := parseWGSyncMode(cfg.WGSyncMode)
	if err != nil {
		return cfg, err
	}
	cfg.WGSyncMode = mode
	cfg.WGWireGuardExe = strings.TrimSpace(cfg.WGWireGuardExe)
	if cfg.BcryptCost == 0 {
		cfg.BcryptCost = bcrypt.DefaultCost
	}
	if cfg.BcryptCost < bcrypt.MinCost || cfg.BcryptCost > bcrypt.MaxCost {
		return cfg, fmt.Errorf("BcryptCost %d 超出范围 [%d,%d]", cfg.BcryptCost, bcrypt.MinCost, bcrypt.MaxCost)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.LogWriter == nil {
		cfg.LogWriter = os.Stdout
	}
	if cfg.WSClientSendBuffer <= 0 {
		cfg.WSClientSendBuffer = DefaultWSClientSendBuffer
	}
	return cfg, nil
}

// normalizeVPNSubnet validates and masks the WireGuard subnet. The subnet must
// be IPv4 and have room for the server address (.1) plus at least one peer.
func normalizeVPNSubnet(p netip.Prefix) (netip.Prefix, error) {
	if !p.IsValid() {
		return netip.Prefix{}, fmt.Errorf("VPN 子网无效")
	}
	p = p.Masked()
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("VPN 子网必须是 IPv4 CIDR: %s", p)
	}
	if p.Bits() > 30 {
		return netip.Prefix{}, fmt.Errorf("VPN 子网过小（至少需要 /30）: %s", p)
	}
	if p.Bits() < 8 {
		return netip.Prefix{}, fmt.Errorf("VPN 子网过大（最小支持 /8）: %s", p)
	}
	return p, nil
}
