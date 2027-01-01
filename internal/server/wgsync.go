package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// wgAutoSyncNonLinuxWarning is logged once at startup when auto sync runs in
// "wg" mode on a platform where wg-quick/wg are not available in practice. The
// sync still attempts to run the commands (which is also what lets the tests
// drive it with fake scripts on any OS); failures only produce warnings.
const wgAutoSyncNonLinuxWarning = "WireGuard 自动同步（wg 模式）仅在 Linux 上受支持（需要 root 或 CAP_NET_ADMIN，以及 wg-quick / wg）；当前平台仍会尝试调用命令，但通常只产生 warning 日志，API 不受影响"

// wgAutoSyncServiceNonWindowsNotice is logged once at startup when auto sync
// runs in "service" mode on a platform other than Windows. Service mode is the
// WireGuard for Windows tunnel-service workflow; elsewhere it just invokes the
// configured wireguard executable (useful with fake scripts in tests).
const wgAutoSyncServiceNonWindowsNotice = "WireGuard 自动同步采用 service 模式（通常用于 Windows）；当前平台将照常调用 wireguard 可执行文件"

// v3.1 service-mode hardening: every external command runs under a context
// timeout so that a stuck command can never block the sync goroutine and keep
// wgMu locked forever. wireguard.exe is a GUI-subsystem binary that pops a
// modal MessageBox on errors (which may block for a long time in session 0),
// and sc.exe is a console tool; both are bounded here.
const (
	// defaultWGSCCommandTimeout bounds a single sc.exe invocation.
	defaultWGSCCommandTimeout = 10 * time.Second
	// defaultWGInstallTimeout bounds wireguard.exe /installtunnelservice.
	defaultWGInstallTimeout = 45 * time.Second
	// defaultWGServiceRemoveTimeout bounds the sc.exe polling loop that waits
	// for a stopped/deleted tunnel service to disappear.
	defaultWGServiceRemoveTimeout = 10 * time.Second
	// defaultWGServicePollInterval is the pause between sc.exe query polls.
	defaultWGServicePollInterval = 400 * time.Millisecond
	// wgCommandWaitDelay bounds Cmd.Wait when a killed process leaves child
	// processes holding the captured output pipes open.
	wgCommandWaitDelay = 2 * time.Second
)

// wgTunnelServiceName returns the Windows service name of the tunnel for an
// interface: WireGuardTunnel$<iface> (WireGuard for Windows naming).
func wgTunnelServiceName(iface string) string {
	return "WireGuardTunnel$" + iface
}

// syncWireGuard rewrites the [Peer] sections of the WireGuard server config
// from the database and applies the result with "wg syncconf".
//
// It is a no-op unless CREW_WG_AUTO_SYNC is enabled. The whole operation is
// serialised by s.wgMu. Every failure is logged at WARN level and swallowed:
// API responses are never affected by WireGuard sync problems.
func (s *Server) syncWireGuard(reason string) {
	if !s.cfg.WGAutoSync {
		return
	}
	s.wgMu.Lock()
	defer s.wgMu.Unlock()

	peers, err := s.store.listActivePeers()
	if err != nil {
		s.log.Warn("WireGuard 自动同步：读取 peers 失败", "reason", reason, "err", err)
		return
	}
	cfgPath := s.cfg.WGConfig
	original, err := os.ReadFile(cfgPath)
	if err != nil {
		s.log.Warn("WireGuard 自动同步：读取配置文件失败，已跳过本次同步", "reason", reason, "config", cfgPath, "err", err)
		return
	}
	rendered := renderWireGuardServerConfig(string(original), peers)
	if err := writeFileAtomic(cfgPath, []byte(rendered), 0o600); err != nil {
		s.log.Warn("WireGuard 自动同步：原子写入配置文件失败", "reason", reason, "config", cfgPath, "err", err)
		return
	}
	// v3: choose how to apply the rewritten config.
	if s.wgSyncMode() == WGModeService {
		s.applyWireGuardServiceConfig(reason)
		return
	}
	s.applyWireGuardConfig(reason)
}

// resolveWGSyncMode maps the configured CREW_WG_SYNC_MODE plus the OS name to
// the effective mode: "auto" (and empty) means "service" on Windows and "wg"
// everywhere else. Explicit "wg" / "service" are returned as-is.
func resolveWGSyncMode(mode, goos string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", WGModeAuto:
		if goos == "windows" {
			return WGModeService
		}
		return WGModeWG
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

// wgSyncMode returns the effective auto-sync mode for this process.
func (s *Server) wgSyncMode() string {
	return resolveWGSyncMode(s.cfg.WGSyncMode, runtime.GOOS)
}

// programFilesWireGuardExe is the default WireGuard for Windows installation
// path, tried third in the service-mode executable resolution order.
const programFilesWireGuardExe = `C:\Program Files\WireGuard\wireguard.exe`

// isRegularFile reports whether path exists and is not a directory.
func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// wireGuardExeDir returns the directory containing the running crewserver
// executable (where a bundled wireguard\wireguard.exe is expected).
func wireGuardExeDir() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	return filepath.Dir(exe)
}

// resolveWireGuardExe finds wireguard.exe for service mode. Candidates are
// tried in this order and the first existing one wins:
//
//  1. explicit CREW_WG_WIREGUARD_EXE
//  2. <directory of crewserver.exe>\wireguard\wireguard.exe
//  3. C:\Program Files\WireGuard\wireguard.exe
//  4. wireguard.exe on PATH
//
// An empty return means nothing was found.
func resolveWireGuardExe(explicit, exeDir string) string {
	return resolveWireGuardExeWith(explicit, exeDir, programFilesWireGuardExe, exec.LookPath)
}

// resolveWireGuardExeWith is resolveWireGuardExe with the Program Files
// location and PATH lookup injectable, so the full order is unit-testable.
func resolveWireGuardExeWith(explicit, exeDir, programFilesExe string, lookPath func(string) (string, error)) string {
	if explicit = strings.TrimSpace(explicit); explicit != "" && isRegularFile(explicit) {
		return explicit
	}
	if exeDir != "" {
		bundled := filepath.Join(exeDir, "wireguard", "wireguard.exe")
		if isRegularFile(bundled) {
			return bundled
		}
	}
	if isRegularFile(programFilesExe) {
		return programFilesExe
	}
	if lookPath != nil {
		if p, err := lookPath("wireguard.exe"); err == nil && p != "" {
			return p
		}
	}
	return ""
}

// wireGuardExe resolves the wireguard executable for this server. The unexported
// Config.wgExeResolver seam overrides discovery in tests; nil uses the default
// resolution order (CREW_WG_WIREGUARD_EXE, bundled exe, Program Files, PATH).
func (s *Server) wireGuardExe() string {
	if s.cfg.wgExeResolver != nil {
		return s.cfg.wgExeResolver()
	}
	return resolveWireGuardExe(s.cfg.WGWireGuardExe, wireGuardExeDir())
}

// scExe returns the sc.exe path used in service mode. The unexported
// Config.wgScExe seam lets tests substitute a fake helper.
func (s *Server) scExe() string {
	if s.cfg.wgScExe != "" {
		return s.cfg.wgScExe
	}
	return "sc.exe"
}

// durationOr returns v when positive, def otherwise.
func durationOr(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

// wgSCTimeout bounds each sc.exe command (default 10s; Config seam for tests).
func (s *Server) wgSCTimeout() time.Duration {
	return durationOr(s.cfg.wgSCTimeout, defaultWGSCCommandTimeout)
}

// wgInstallTimeout bounds wireguard.exe /installtunnelservice (default 45s).
func (s *Server) wgInstallTimeout() time.Duration {
	return durationOr(s.cfg.wgInstallTimeout, defaultWGInstallTimeout)
}

// wgRemoveTimeout bounds the poll loop waiting for a tunnel service to vanish
// after "sc.exe delete" (default 10s).
func (s *Server) wgRemoveTimeout() time.Duration {
	return durationOr(s.cfg.wgRemoveTimeout, defaultWGServiceRemoveTimeout)
}

// wgPollInterval is the pause between sc.exe query polls (default 400ms).
func (s *Server) wgPollInterval() time.Duration {
	return durationOr(s.cfg.wgPollInterval, defaultWGServicePollInterval)
}

// runWGCommand runs name with args under a context timeout. On timeout the
// process is killed and the returned error wraps context.DeadlineExceeded (so
// callers can detect a timeout with errors.Is) and mentions 超时 in its text.
// WaitDelay keeps Cmd.Wait from hanging if a killed process left children
// holding the captured output pipes open. A nil error means exit code 0.
func runWGCommand(name string, args []string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = wgCommandWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, fmt.Errorf("命令超时（%s）已终止（%v）: %w", timeout, err, context.DeadlineExceeded)
	}
	return out, err
}

// scQueryService reports whether the Windows service exists by running
// "sc.exe query <svc>": exit code 0 means it exists, anything else means it is
// not confirmed to exist (typically 1060 "service does not exist"). A timed-out
// query logs a WARN and is treated as "does not exist" so sync can continue.
func (s *Server) scQueryService(reason, svc string) bool {
	out, err := runWGCommand(s.scExe(), []string{"query", svc}, s.wgSCTimeout())
	if err == nil {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		s.log.Warn("WireGuard 自动同步（service 模式）：sc.exe query 超时已终止，按服务不存在处理",
			"reason", reason, "service", svc, "timeout", s.wgSCTimeout(), "err", err, "output", strings.TrimSpace(string(out)))
	} else {
		s.log.Debug("WireGuard 自动同步（service 模式）：sc.exe query 未返回 0，判定服务不存在",
			"reason", reason, "service", svc, "err", err, "output", strings.TrimSpace(string(out)))
	}
	return false
}

// removeWireGuardTunnelService stops and deletes an existing tunnel service
// with sc.exe and waits (bounded) until "sc.exe query" no longer finds it:
//
//	sc.exe query <svc>      absent → nothing to do
//	sc.exe stop <svc>       failure ignored
//	sc.exe delete <svc>     failure ignored
//	sc.exe query <svc> ...  poll every wgPollInterval, up to wgRemoveTimeout
//
// wireguard.exe /uninstalltunnelservice is deliberately NOT used: wireguard.exe
// is a GUI-subsystem binary that pops a modal MessageBox when the tunnel
// service is missing or already stopped (e.g. "OpenService FAILED 1060" or a
// stop-control error), which can block a non-interactive (session 0) process
// for a long time. sc.exe is a console tool and every call here is
// timeout-bounded. Every failure is logged at WARN/DEBUG only.
func (s *Server) removeWireGuardTunnelService(reason, svc string) {
	if !s.scQueryService(reason, svc) {
		return
	}
	for _, action := range []string{"stop", "delete"} {
		out, err := runWGCommand(s.scExe(), []string{action, svc}, s.wgSCTimeout())
		if err == nil {
			continue
		}
		if errors.Is(err, context.DeadlineExceeded) {
			s.log.Warn("WireGuard 自动同步（service 模式）：sc.exe "+action+" 超时已终止，已忽略并继续",
				"reason", reason, "service", svc, "timeout", s.wgSCTimeout(), "err", err, "output", strings.TrimSpace(string(out)))
			continue
		}
		// Stopping or deleting can legitimately fail (service not running,
		// already marked for deletion, ...). The subsequent install reports
		// the real error, so these are recorded at debug level only.
		s.log.Debug("WireGuard 自动同步（service 模式）：sc.exe "+action+" 未成功（已忽略）",
			"reason", reason, "service", svc, "err", err, "output", strings.TrimSpace(string(out)))
	}
	deadline := time.Now().Add(s.wgRemoveTimeout())
	for {
		// "sc delete" is asynchronous: the service can stay visible for a short
		// while, so wait before polling again.
		time.Sleep(s.wgPollInterval())
		if !s.scQueryService(reason, svc) {
			return
		}
		if time.Now().After(deadline) {
			s.log.Warn("WireGuard 自动同步（service 模式）：旧隧道服务在限定时间内仍未消失，继续尝试安装",
				"reason", reason, "service", svc, "timeout", s.wgRemoveTimeout())
			return
		}
	}
}

// applyWireGuardServiceConfig applies the rewritten config through the
// WireGuard for Windows tunnel service (service mode, docs/CONTRACT.md 8.6):
//
//	sc.exe query WireGuardTunnel$<iface>             (exists?)
//	sc.exe stop / delete / poll query until gone     (only when it exists)
//	<wireguard.exe> /installtunnelservice <configPath>
//
// The service name is WireGuardTunnel$<iface>. Installing needs administrator
// rights and the WireGuardManager service (installed by the one-click setup);
// a missing wireguard.exe, a missing manager service or any command failure or
// timeout only produces log lines and never affects API responses (v3.1).
func (s *Server) applyWireGuardServiceConfig(reason string) {
	exe := s.wireGuardExe()
	if exe == "" {
		s.log.Warn("WireGuard 自动同步（service 模式）：未找到 wireguard.exe，已跳过隧道服务安装",
			"reason", reason, "env", EnvWGWireGuardExe,
			"hint", `可设置 CREW_WG_WIREGUARD_EXE，或把 wireguard.exe 放到 crewserver.exe 同目录的 wireguard 子目录（或 C:\Program Files\WireGuard\wireguard.exe）`)
		return
	}
	iface := s.cfg.WGInterface
	svc := wgTunnelServiceName(iface)

	// Replace any existing tunnel service. Removal goes through sc.exe only;
	// see removeWireGuardTunnelService for why wireguard.exe must not be used.
	s.removeWireGuardTunnelService(reason, svc)

	// Create/start the tunnel. When the WireGuardManager service is missing
	// this fails and is only reported as a warning (the one-click installer
	// installs the manager service).
	out, err := runWGCommand(exe, []string{"/installtunnelservice", s.cfg.WGConfig}, s.wgInstallTimeout())
	if err != nil {
		s.log.Warn("WireGuard 自动同步（service 模式）：wireguard.exe /installtunnelservice 失败",
			"reason", reason, "exe", exe, "iface", iface, "config", s.cfg.WGConfig, "err", err, "output", strings.TrimSpace(string(out)))
		return
	}
	s.log.Info("WireGuard 自动同步完成（service 模式）", "reason", reason, "iface", iface, "config", s.cfg.WGConfig)
}

// renderWireGuardServerConfig keeps every non-[Peer] section of the existing
// config verbatim (for example [Interface] with Address/ListenPort/PostUp),
// drops every existing [Peer] section (including any comment lines inside it),
// and appends one block per active peer:
//
//	[Peer]
//	# user=<username> peer=<id>
//	PublicKey = <publicKey>
//	AllowedIPs = <allowedIp>/32
//
// The identifying comment lives inside the [Peer] section so that rewriting
// the file never leaves stale "# user=..." lines behind. Blocks are separated
// by one blank line and the result always ends with a single newline. Peers
// are expected in creation order.
func renderWireGuardServerConfig(existing string, peers []peerRecord) string {
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	inPeer := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inPeer = strings.EqualFold(trimmed, "[Peer]")
			if inPeer {
				continue
			}
		}
		if inPeer {
			continue
		}
		kept = append(kept, line)
	}
	base := strings.TrimRight(strings.Join(kept, "\n"), "\n")

	var b strings.Builder
	if base != "" {
		b.WriteString(base)
	}
	for _, p := range peers {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("[Peer]\n")
		b.WriteString("# user=" + p.Username + " peer=" + p.ID + "\n")
		b.WriteString("PublicKey = " + p.PublicKey + "\n")
		b.WriteString("AllowedIPs = " + p.AllowedIP + "/32")
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

// writeFileAtomic writes data to a temporary file in the same directory and
// renames it over path, so readers never observe a partial config. The final
// file is created with perm (0600).
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".crew-wg-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// applyWireGuardConfig runs the two-step apply from docs/CONTRACT.md 8.1:
//
//	wg-quick strip <iface>          → stripped config written to a temp file
//	wg syncconf <iface> <tempfile>
//
// Missing binaries and non-zero exits are logged as warnings only.
func (s *Server) applyWireGuardConfig(reason string) {
	iface := s.cfg.WGInterface

	strip := exec.Command("wg-quick", "strip", iface)
	var stripStderr bytes.Buffer
	strip.Stderr = &stripStderr
	stripped, err := strip.Output()
	if err != nil {
		s.log.Warn("WireGuard 自动同步：wg-quick strip 失败", "reason", reason, "iface", iface, "err", err, "stderr", strings.TrimSpace(stripStderr.String()))
		return
	}

	tmp, err := os.CreateTemp("", "crew-wg-syncconf-*.conf")
	if err != nil {
		s.log.Warn("WireGuard 自动同步：创建临时文件失败", "reason", reason, "err", err)
		return
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(stripped); err != nil {
		_ = tmp.Close()
		s.log.Warn("WireGuard 自动同步：写入临时文件失败", "reason", reason, "err", err)
		return
	}
	if err := tmp.Close(); err != nil {
		s.log.Warn("WireGuard 自动同步：关闭临时文件失败", "reason", reason, "err", err)
		return
	}

	syncCmd := exec.Command("wg", "syncconf", iface, tmpName)
	if out, err := syncCmd.CombinedOutput(); err != nil {
		s.log.Warn("WireGuard 自动同步：wg syncconf 失败", "reason", reason, "iface", iface, "err", err, "output", strings.TrimSpace(string(out)))
		return
	}
	s.log.Info("WireGuard 自动同步完成", "reason", reason, "iface", iface)
}
