package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Fake wireguard.exe: records "/installtunnelservice <configPath>" invocations
// ---------------------------------------------------------------------------

// fakeWGService installs a fake "wireguard.exe" in a temp directory — a .cmd
// batch file on Windows, a POSIX shell script elsewhere — that records every
// invocation's arguments (one line per call) into FAKE_WG_EXE_LOG:
//
//	/installtunnelservice <configPath>
//
// /uninstalltunnelservice must never be called any more (v3.1 hardening), and
// the tests assert that. FAKE_WG_INSTALL_FAIL (non-empty) makes the install
// exit with code 7 after logging; FAKE_WG_INSTALL_HANG (non-empty) makes it
// hang for ~30s to exercise the command timeout.
type fakeWGService struct {
	dir string
	exe string
	log string
}

func newFakeWGService(t *testing.T) *fakeWGService {
	t.Helper()
	dir := t.TempDir()
	f := &fakeWGService{
		dir: dir,
		exe: filepath.Join(dir, "wireguard.exe"),
		log: filepath.Join(dir, "wireguard-calls.log"),
	}
	if runtime.GOOS == "windows" {
		// On Windows exec cannot run a shebang script, so the fake is a .cmd
		// batch file; the configured path still points at it explicitly.
		f.exe = filepath.Join(dir, "wireguard.cmd")
		script := "@echo off\r\n" +
			">>\"%FAKE_WG_EXE_LOG%\" echo %*\r\n" +
			"if not \"%FAKE_WG_INSTALL_HANG%\"==\"\" if \"%1\"==\"/installtunnelservice\" ping -n 30 127.0.0.1 >nul\r\n" +
			"if not \"%FAKE_WG_INSTALL_FAIL%\"==\"\" if \"%1\"==\"/installtunnelservice\" exit /b 7\r\n" +
			"exit /b 0\r\n"
		if err := os.WriteFile(f.exe, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake wireguard.cmd: %v", err)
		}
	} else {
		script := "#!/bin/sh\n" +
			"printf '%s\\n' \"$*\" >> \"$FAKE_WG_EXE_LOG\"\n" +
			"if [ \"$1\" = \"/installtunnelservice\" ] && [ -n \"$FAKE_WG_INSTALL_HANG\" ]; then sleep 30 >/dev/null 2>&1; exit 0; fi\n" +
			"if [ \"$1\" = \"/installtunnelservice\" ] && [ -n \"$FAKE_WG_INSTALL_FAIL\" ]; then exit 7; fi\n" +
			"exit 0\n"
		if err := os.WriteFile(f.exe, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake wireguard.exe: %v", err)
		}
		if err := os.Chmod(f.exe, 0o755); err != nil {
			t.Fatalf("chmod fake wireguard.exe: %v", err)
		}
	}
	t.Setenv("FAKE_WG_EXE_LOG", f.log)
	t.Setenv("FAKE_WG_INSTALL_FAIL", "")
	t.Setenv("FAKE_WG_INSTALL_HANG", "")
	return f
}

// calls returns the trimmed invocations recorded by the fake since reset().
func (f *fakeWGService) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read fake wireguard call log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (f *fakeWGService) reset(t *testing.T) {
	t.Helper()
	if err := os.Remove(f.log); err != nil && !os.IsNotExist(err) {
		t.Fatalf("reset fake wireguard log: %v", err)
	}
}

// expectInstall asserts that exactly one wireguard.exe call was made — the
// /installtunnelservice with the given config path — and that
// /uninstalltunnelservice was never invoked.
func (f *fakeWGService) expectInstall(t *testing.T, configPath string) {
	t.Helper()
	calls := f.calls(t)
	want := "/installtunnelservice " + configPath
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("expected exactly one wireguard.exe call %q, got %d: %v", want, len(calls), calls)
	}
	for _, c := range calls {
		if strings.Contains(c, "uninstalltunnelservice") {
			t.Fatalf("wireguard.exe /uninstalltunnelservice must never be called (v3.1), saw %q", c)
		}
	}
}

// ---------------------------------------------------------------------------
// Fake sc.exe: the test binary re-executed as a helper (TestMain below)
// ---------------------------------------------------------------------------

// The fake sc.exe is the test binary itself: TestMain checks fakeScToolEnv
// before running the tests and, when it is "sc", executes runFakeSC instead.
// This works on every OS (a real executable, so Windows exec runs it directly)
// and lets tests emulate the Windows service state machine deterministically:
//
//	sc.exe query <svc>   → exit 0 while present / while the delete lag counts
//	                       down; exit 1 + "OpenService FAILED 1060" otherwise
//	sc.exe stop <svc>    → exit 0 (exit 1 when FAKE_SC_STOP_FAIL is set)
//	sc.exe delete <svc>  → marks the service absent; subsequent queries still
//	                       report it present for FAKE_SC_LAG more times (models
//	                       "delete is asynchronous"); exit 1 and no state change
//	                       when FAKE_SC_DELETE_FAIL is set
//
// FAKE_SC_HANG_ACTION=<action> makes that action sleep ~30s (timeout tests).
const fakeScToolEnv = "CREW_TEST_FAKE_TOOL"

const (
	fakeScLogEnv        = "FAKE_SC_LOG"
	fakeScStateEnv      = "FAKE_SC_STATE"
	fakeScLagStateEnv   = "FAKE_SC_LAG_STATE"
	fakeScLagEnv        = "FAKE_SC_LAG"
	fakeScStopFailEnv   = "FAKE_SC_STOP_FAIL"
	fakeScDeleteFailEnv = "FAKE_SC_DELETE_FAIL"
	fakeScHangActionEnv = "FAKE_SC_HANG_ACTION"
)

// TestMain intercepts process startup only when this test binary is
// re-executed as the fake sc.exe helper (CREW_TEST_FAKE_TOOL=sc).
func TestMain(m *testing.M) {
	if os.Getenv(fakeScToolEnv) == "sc" {
		os.Exit(runFakeSC(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runFakeSC emulates the subset of sc.exe used by the WireGuard service-mode
// sync. args are ["query"|"stop"|"delete", serviceName].
func runFakeSC(args []string) int {
	if len(args) < 2 {
		return 1
	}
	action, svc := args[0], args[1]
	if logPath := os.Getenv(fakeScLogEnv); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = fmt.Fprintf(f, "%s\n", strings.Join(args, " "))
			_ = f.Close()
		}
	}
	if hang := os.Getenv(fakeScHangActionEnv); hang != "" && hang == action {
		time.Sleep(30 * time.Second)
		return 0
	}
	statePath := os.Getenv(fakeScStateEnv)
	lagPath := os.Getenv(fakeScLagStateEnv)
	readInt := func(path string) int {
		if path == "" {
			return 0
		}
		b, _ := os.ReadFile(path)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	writeState := func(content string) {
		if statePath != "" {
			_ = os.WriteFile(statePath, []byte(content), 0o644)
		}
	}
	switch action {
	case "query":
		if lag := readInt(lagPath); lag > 0 {
			// Deleted, but the service is still visible for a short while.
			_ = os.WriteFile(lagPath, []byte(strconv.Itoa(lag-1)), 0o644)
			fmt.Printf("SERVICE_NAME: %s\n        STATE              : 3  STOP_PENDING\n", svc)
			return 0
		}
		if b, _ := os.ReadFile(statePath); strings.TrimSpace(string(b)) == "present" {
			fmt.Printf("SERVICE_NAME: %s\n        TYPE               : 10  WIN32_OWN_PROCESS\n        STATE              : 4  RUNNING\n", svc)
			return 0
		}
		fmt.Println("[SC] EnumQueryServicesStatus:OpenService FAILED 1060:")
		fmt.Println("")
		fmt.Println("The specified service does not exist as an installed service.")
		return 1
	case "stop":
		if os.Getenv(fakeScStopFailEnv) != "" {
			fmt.Println("[SC] ControlService FAILED 1062:")
			fmt.Println("")
			fmt.Println("The service has not been started.")
			return 1
		}
		fmt.Printf("SERVICE_NAME: %s\n        STATE              : 3  STOP_PENDING\n", svc)
		return 0
	case "delete":
		if os.Getenv(fakeScDeleteFailEnv) != "" {
			fmt.Println("[SC] DeleteService FAILED 1072:")
			fmt.Println("")
			fmt.Println("The specified service has been marked for deletion.")
			return 1
		}
		writeState("absent")
		// "sc delete" is asynchronous: the service may remain visible for a
		// few more queries (FAKE_SC_LAG counts those queries).
		lag, _ := strconv.Atoi(strings.TrimSpace(os.Getenv(fakeScLagEnv)))
		if lagPath != "" {
			_ = os.WriteFile(lagPath, []byte(strconv.Itoa(lag)), 0o644)
		}
		fmt.Printf("DeleteService SUCCESS for %s\n", svc)
		return 0
	}
	return 1
}

// fakeSC configures the environment so that s.cfg.wgScExe (the test binary)
// behaves as the fake sc.exe helper.
type fakeSC struct {
	exe   string
	log   string
	state string
	lag   string
}

func newFakeSC(t *testing.T) *fakeSC {
	t.Helper()
	dir := t.TempDir()
	f := &fakeSC{
		exe:   os.Args[0], // the test binary, re-executed as the fake sc helper
		log:   filepath.Join(dir, "sc-calls.log"),
		state: filepath.Join(dir, "sc-state"),
		lag:   filepath.Join(dir, "sc-lag"),
	}
	t.Setenv(fakeScToolEnv, "sc")
	t.Setenv(fakeScLogEnv, f.log)
	t.Setenv(fakeScStateEnv, f.state)
	t.Setenv(fakeScLagStateEnv, f.lag)
	t.Setenv(fakeScLagEnv, "0")
	t.Setenv(fakeScStopFailEnv, "")
	t.Setenv(fakeScDeleteFailEnv, "")
	t.Setenv(fakeScHangActionEnv, "")
	return f
}

// setPresent marks the tunnel service as installed (true) or absent (false).
func (f *fakeSC) setPresent(t *testing.T, present bool) {
	t.Helper()
	content := "absent"
	if present {
		content = "present"
	}
	if err := os.WriteFile(f.state, []byte(content), 0o644); err != nil {
		t.Fatalf("write fake sc state: %v", err)
	}
}

// setLag sets how many sc.exe query calls still report the service as present
// after a successful delete (asynchronous deletion). It applies to the next
// delete.
func (f *fakeSC) setLag(t *testing.T, n int) {
	t.Helper()
	t.Setenv(fakeScLagEnv, strconv.Itoa(n))
}

func (f *fakeSC) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read fake sc call log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (f *fakeSC) reset(t *testing.T) {
	t.Helper()
	if err := os.Remove(f.log); err != nil && !os.IsNotExist(err) {
		t.Fatalf("reset fake sc log: %v", err)
	}
}

// expect asserts the exact sc.exe call sequence recorded since reset().
// The service name is always WireGuardTunnel$<wgInterfaceForTest>.
func (f *fakeSC) expect(t *testing.T, want ...string) []string {
	t.Helper()
	got := f.calls(t)
	if len(got) != len(want) {
		t.Fatalf("sc.exe call count mismatch:\nwant (%d): %v\ngot  (%d): %v", len(want), want, len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sc.exe call %d: want %q, got %q (all: %v)", i, want[i], got[i], got)
		}
	}
	return got
}

// scCall is a convenience wrapper: scCall("query") == "query WireGuardTunnel$wg-test".
func scCall(action string) string {
	return action + " " + wgTunnelServiceName(wgInterfaceForTest)
}

// ---------------------------------------------------------------------------
// Service-mode server fixtures
// ---------------------------------------------------------------------------

// serviceTestConfig returns env options for a hermetic service-mode server:
// fake wireguard.exe (explicit path), fake sc.exe (test-binary helper), the
// shared test config path and the test interface.
func serviceTestConfig(wireGuardExe, scExe, confPath string) envOption {
	return func(c *Config) {
		c.WGAutoSync = true
		c.WGSyncMode = WGModeService
		c.WGInterface = wgInterfaceForTest
		c.WGConfig = confPath
		c.WGWireGuardExe = wireGuardExe
		c.wgScExe = scExe
		// Shorten only the poll interval: each fake sc call re-executes the
		// test binary, so the 400ms production interval would dominate test
		// time without adding coverage.
		c.wgPollInterval = 20 * time.Millisecond
	}
}

func seedWGConf(t *testing.T) string {
	t.Helper()
	confPath := filepath.Join(t.TempDir(), wgInterfaceForTest+".conf")
	if err := os.WriteFile(confPath, []byte(wgBaseConfig), 0o600); err != nil {
		t.Fatalf("seed wg config: %v", err)
	}
	return confPath
}

// ---------------------------------------------------------------------------
// Mode / executable resolution / tunnel service name / command timeouts
// ---------------------------------------------------------------------------

func TestResolveWGSyncMode(t *testing.T) {
	cases := []struct {
		mode, goos, want string
	}{
		{"", "windows", WGModeService},
		{"auto", "windows", WGModeService},
		{" AUTO ", "windows", WGModeService},
		{"", "linux", WGModeWG},
		{"auto", "linux", WGModeWG},
		{"auto", "darwin", WGModeWG},
		{"wg", "windows", WGModeWG},
		{"WG", "linux", WGModeWG},
		{"service", "linux", WGModeService},
		{" Service ", "windows", WGModeService},
		{"service", "darwin", WGModeService},
	}
	for _, tc := range cases {
		if got := resolveWGSyncMode(tc.mode, tc.goos); got != tc.want {
			t.Fatalf("resolveWGSyncMode(%q, %q) = %q, want %q", tc.mode, tc.goos, got, tc.want)
		}
	}
	// A Server with the default "auto" mode resolves by its own platform.
	e := newTestEnv(t)
	want := WGModeWG
	if runtime.GOOS == "windows" {
		want = WGModeService
	}
	if got := e.srv.wgSyncMode(); got != want {
		t.Fatalf("default mode on %s: want %q, got %q", runtime.GOOS, want, got)
	}
	// The tunnel service is named WireGuardTunnel$<iface> (WireGuard for Windows).
	for iface, wantSvc := range map[string]string{"wg0": "WireGuardTunnel$wg0", "wg-test": "WireGuardTunnel$wg-test"} {
		if got := wgTunnelServiceName(iface); got != wantSvc {
			t.Fatalf("wgTunnelServiceName(%q) = %q, want %q", iface, got, wantSvc)
		}
	}
}

func TestResolveWireGuardExeOrder(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel string) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, []byte("fake"), 0o755); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		return p
	}
	explicit := mk("explicit/custom-wireguard.exe")
	bundleDir := filepath.Join(dir, "bundle")
	bundled := mk("bundle/wireguard/wireguard.exe")
	programFiles := mk("programfiles/wireguard.exe")
	pathExe := mk("pathexe/wireguard.exe")
	lookPath := func(name string) (string, error) {
		if name != "wireguard.exe" {
			return "", exec.ErrNotFound
		}
		return pathExe, nil
	}
	noLook := func(string) (string, error) { return "", exec.ErrNotFound }
	missing := filepath.Join(dir, "missing", "wireguard.exe")

	// 1. Explicit CREW_WG_WIREGUARD_EXE wins over everything else.
	if got := resolveWireGuardExeWith(explicit, bundleDir, programFiles, lookPath); got != explicit {
		t.Fatalf("explicit candidate: want %q, got %q", explicit, got)
	}
	// 2. Missing explicit → bundled <exeDir>\wireguard\wireguard.exe.
	if got := resolveWireGuardExeWith(missing, bundleDir, programFiles, lookPath); got != bundled {
		t.Fatalf("bundled candidate: want %q, got %q", bundled, got)
	}
	// 3. Bundled missing (or no exeDir) → C:\Program Files\WireGuard\wireguard.exe.
	if got := resolveWireGuardExeWith("", filepath.Join(dir, "nobundle"), programFiles, lookPath); got != programFiles {
		t.Fatalf("program files candidate: want %q, got %q", programFiles, got)
	}
	if got := resolveWireGuardExeWith(missing, "", programFiles, lookPath); got != programFiles {
		t.Fatalf("program files candidate (no exeDir): want %q, got %q", programFiles, got)
	}
	// 4. Everything else missing → wireguard.exe on PATH.
	if got := resolveWireGuardExeWith("", "", missing, lookPath); got != pathExe {
		t.Fatalf("PATH candidate: want %q, got %q", pathExe, got)
	}
	// 5. Nothing found → "".
	if got := resolveWireGuardExeWith("", "", "", noLook); got != "" {
		t.Fatalf("nothing found: want %q, got %q", "", got)
	}
	// A directory (not a file) named like the exe is rejected and falls through.
	dirAsExe := filepath.Join(dir, "explicit-dir")
	if err := os.MkdirAll(dirAsExe, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if got := resolveWireGuardExeWith(dirAsExe, bundleDir, programFiles, lookPath); got != bundled {
		t.Fatalf("directory must be skipped: want %q, got %q", bundled, got)
	}
	// An empty PATH lookup result is treated as not found.
	if got := resolveWireGuardExeWith("", "", "", func(string) (string, error) { return "", nil }); got != "" {
		t.Fatalf("empty lookPath result: want %q, got %q", "", got)
	}
	// The exported resolver returns an existing explicit path as-is.
	if got := resolveWireGuardExe(explicit, ""); got != explicit {
		t.Fatalf("resolveWireGuardExe(explicit) = %q, want %q", got, explicit)
	}
}

// TestRunWGCommandTimeout exercises the timeout wrapper directly: a hanging
// command is killed, the error wraps context.DeadlineExceeded and mentions
// 超时; a non-zero exit is returned as-is (not a timeout); exit 0 is success.
func TestRunWGCommandTimeout(t *testing.T) {
	sc := newFakeSC(t)
	t.Setenv(fakeScHangActionEnv, "query")

	start := time.Now()
	_, err := runWGCommand(sc.exe, []string{"query", "WireGuardTunnel$wg-test"}, 200*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hanging command: want DeadlineExceeded, got %v", err)
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Fatalf("timeout error should mention 超时: %v", err)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}

	// Without the hang the same command returns the fake's exit codes quickly.
	t.Setenv(fakeScHangActionEnv, "")
	sc.setPresent(t, false)
	out, err := runWGCommand(sc.exe, []string{"query", "WireGuardTunnel$wg-test"}, 5*time.Second)
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("absent service query: want a plain non-zero exit error, got %v", err)
	}
	if !strings.Contains(string(out), "1060") {
		t.Fatalf("absent service query output should mention 1060: %q", string(out))
	}
	sc.setPresent(t, true)
	if out, err := runWGCommand(sc.exe, []string{"query", "WireGuardTunnel$wg-test"}, 5*time.Second); err != nil {
		t.Fatalf("present service query should succeed: %v (%q)", err, string(out))
	}
}

// ---------------------------------------------------------------------------
// Service mode: startup + lifecycle via sc.exe + wireguard /installtunnelservice
// ---------------------------------------------------------------------------

func TestWGSyncServiceModeLifecycle(t *testing.T) {
	wg := newFakeWGService(t)
	sc := newFakeSC(t)
	confPath := seedWGConf(t)
	// The tunnel service does not exist before startup (fake default: absent).
	sc.setPresent(t, false)

	e := newTestEnv(t, serviceTestConfig(wg.exe, sc.exe, confPath))

	// --- startup: config rewritten, sc query (absent), then direct install ----
	if got, want := readFileT(t, confPath), wgExpectedBase; got != want {
		t.Fatalf("startup config mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	startupLogs := e.logBuf.String()
	if !strings.Contains(startupLogs, "WireGuard 自动同步完成（service 模式）") || !strings.Contains(startupLogs, "reason=startup") {
		t.Fatalf("startup service-mode sync log missing:\n%s", startupLogs)
	}
	// On Windows, the effective auto mode is service: no Linux-only warning.
	if runtime.GOOS == "windows" && strings.Contains(startupLogs, "仅在 Linux 上受支持") {
		t.Fatalf("service mode on Windows must not log the Linux-only warning:\n%s", startupLogs)
	}
	// On non-Windows, service mode is still allowed and only notes the mode.
	if runtime.GOOS != "windows" && !strings.Contains(startupLogs, "service 模式（通常用于 Windows）") {
		t.Fatalf("non-Windows service mode should log an informational notice:\n%s", startupLogs)
	}

	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")
	carol, carolTok := e.createMember(admin, "carol", "Carol")
	_, daveTok := e.createMember(admin, "dave", "Dave")

	confHas := func(wantPeers int, blocks ...string) {
		t.Helper()
		got := readFileT(t, confPath)
		if !strings.HasPrefix(got, wgExpectedBase) {
			t.Fatalf("config lost its non-peer content:\n%s", got)
		}
		if n := strings.Count(got, "[Peer]"); n != wantPeers {
			t.Fatalf("want %d [Peer] sections, got %d:\n%s", wantPeers, n, got)
		}
		for _, b := range blocks {
			if !strings.Contains(got, b) {
				t.Fatalf("config missing block %q:\n%s", b, got)
			}
		}
	}

	// --- peer create with no tunnel service: sc query only, then install ------
	sc.reset(t)
	wg.reset(t)
	first := e.wantStatus(e.postPeer(bobTok, wgKey(41), "laptop"), http.StatusCreated)
	var bobPeer Peer
	first.decode(t, &bobPeer)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(1, wgPeerBlock("bob", bobPeer.ID, wgKey(41), "10.66.0.2"))
	sc.reset(t)
	wg.reset(t)

	// --- peer create with an existing tunnel: query → stop → delete → poll ----
	// FAKE_SC_LAG=1 keeps the deleted service visible for one more query, so
	// the poll loop must query twice before it is gone.
	sc.setPresent(t, true)
	sc.setLag(t, 1)
	second := e.wantStatus(e.postPeer(carolTok, wgKey(42), "phone"), http.StatusCreated)
	var carolPeer Peer
	second.decode(t, &carolPeer)
	sc.expect(t,
		scCall("query"),
		scCall("stop"),
		scCall("delete"),
		scCall("query"), // poll 1: still visible (async delete lag)
		scCall("query"), // poll 2: gone
	)
	wg.expectInstall(t, confPath)
	confHas(2,
		wgPeerBlock("bob", bobPeer.ID, wgKey(41), "10.66.0.2")+"\n"+wgPeerBlock("carol", carolPeer.ID, wgKey(42), "10.66.0.3"),
	)
	sc.reset(t)
	wg.reset(t)

	// --- self revoke with an existing tunnel (lag 0): stop+delete+one poll ----
	// (the previous delete left the fake service absent)
	sc.setPresent(t, true)
	sc.setLag(t, 0)
	e.wantStatus(e.del("/api/v1/vpn/peers/"+bobPeer.ID, bobTok), http.StatusNoContent)
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(1, wgPeerBlock("carol", carolPeer.ID, wgKey(42), "10.66.0.3"))
	if got := readFileT(t, confPath); strings.Contains(got, wgKey(41)) {
		t.Fatalf("revoked peer still present:\n%s", got)
	}
	sc.reset(t)
	wg.reset(t)

	// --- more active peers (tunnel absent again after the delete) --------------
	third := e.wantStatus(e.postPeer(daveTok, wgKey(43), "desktop"), http.StatusCreated)
	var davePeer Peer
	third.decode(t, &davePeer)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	sc.reset(t)
	wg.reset(t)
	fourth := e.wantStatus(e.postPeer(bobTok, wgKey(46), "laptop2"), http.StatusCreated)
	var bobPeer2 Peer
	fourth.decode(t, &bobPeer2)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(3,
		wgPeerBlock("carol", carolPeer.ID, wgKey(42), "10.66.0.3")+"\n"+
			wgPeerBlock("dave", davePeer.ID, wgKey(43), "10.66.0.4")+"\n"+
			wgPeerBlock("bob", bobPeer2.ID, wgKey(46), "10.66.0.5"),
	)
	sc.reset(t)
	wg.reset(t)

	// --- admin revoke-all for one user (bob), then all --------------------------
	sc.setPresent(t, true)
	sc.setLag(t, 0)
	one := e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{"userId": bob.ID}), http.StatusOK)
	var ra struct {
		Revoked int `json:"revoked"`
	}
	one.decode(t, &ra)
	if ra.Revoked != 1 {
		t.Fatalf("revoke-all userId revoked: want 1, got %d", ra.Revoked)
	}
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(2,
		wgPeerBlock("carol", carolPeer.ID, wgKey(42), "10.66.0.3")+"\n"+
			wgPeerBlock("dave", davePeer.ID, wgKey(43), "10.66.0.4"),
	)
	if got := readFileT(t, confPath); strings.Contains(got, bobPeer2.ID) {
		t.Fatalf("bob's peer should be revoked by revoke-all userId:\n%s", got)
	}
	sc.reset(t)
	wg.reset(t)

	sc.setPresent(t, true)
	sc.setLag(t, 0)
	allR := e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, nil), http.StatusOK)
	allR.decode(t, &ra)
	if ra.Revoked != 2 {
		t.Fatalf("revoke-all revoked: want 2, got %d", ra.Revoked)
	}
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(0)
	if got, want := readFileT(t, confPath), wgExpectedBase; got != want {
		t.Fatalf("after revoke-all the config must be the base only:\n%s", got)
	}
	sc.reset(t)
	wg.reset(t)

	// --- disable user revokes their peers and syncs ----------------------------
	// Addresses are never reused: carol's new peer gets .6, dave's gets .7.
	// (tunnel absent after the last delete)
	carolAgain := e.wantStatus(e.postPeer(carolTok, wgKey(44), "carol2"), http.StatusCreated)
	var carolPeer2 Peer
	carolAgain.decode(t, &carolPeer2)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	sc.reset(t)
	wg.reset(t)
	daveAgain := e.wantStatus(e.postPeer(daveTok, wgKey(45), "dave2"), http.StatusCreated)
	var davePeer2 Peer
	daveAgain.decode(t, &davePeer2)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	if carolPeer2.AllowedIP != "10.66.0.6" || davePeer2.AllowedIP != "10.66.0.7" {
		t.Fatalf("unexpected fresh addresses: carol=%s dave=%s", carolPeer2.AllowedIP, davePeer2.AllowedIP)
	}
	confHas(2,
		wgPeerBlock("carol", carolPeer2.ID, wgKey(44), "10.66.0.6")+"\n"+
			wgPeerBlock("dave", davePeer2.ID, wgKey(45), "10.66.0.7"),
	)
	sc.reset(t)
	wg.reset(t)
	sc.setPresent(t, true)
	sc.setLag(t, 0)
	e.wantStatus(e.post("/api/v1/admin/users/"+carol.ID+"/disable", admin, nil), http.StatusOK)
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	confHas(1, wgPeerBlock("dave", davePeer2.ID, wgKey(45), "10.66.0.7"))
	if got := readFileT(t, confPath); strings.Contains(got, wgKey(44)) || strings.Contains(got, carolPeer2.ID) {
		t.Fatalf("disabled user's peer still present:\n%s", got)
	}
}

// TestWGSyncServiceModeStopDeleteFailuresIgnored: failing sc stop / sc delete
// calls are ignored. Stop failure still proceeds to delete; a delete that
// never takes effect is bounded by the poll timeout, logged at WARN and the
// install is still attempted; the API always succeeds.
func TestWGSyncServiceModeStopDeleteFailuresIgnored(t *testing.T) {
	wg := newFakeWGService(t)
	sc := newFakeSC(t)
	confPath := seedWGConf(t)

	e := newTestEnv(t, func(c *Config) {
		serviceTestConfig(wg.exe, sc.exe, confPath)(c)
		c.wgRemoveTimeout = 300 * time.Millisecond
		c.wgPollInterval = 20 * time.Millisecond
	})
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	// (a) sc stop fails (service already stopped / not started): ignored, delete
	// still runs, the poll sees the service gone and install runs; no WARN.
	sc.setPresent(t, true)
	sc.setLag(t, 0)
	sc.reset(t)
	wg.reset(t)
	t.Setenv(fakeScStopFailEnv, "1")
	before := len(e.logBuf.String())
	r := e.wantStatus(e.postPeer(bobTok, wgKey(60), "laptop"), http.StatusCreated)
	var peer1 Peer
	r.decode(t, &peer1)
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	delta := e.logBuf.String()[before:]
	if strings.Contains(delta, "level=WARN") {
		t.Fatalf("a failing sc stop must be ignored without WARN:\n%s", delta)
	}
	if !strings.Contains(delta, "WireGuard 自动同步完成（service 模式）") {
		t.Fatalf("sync should complete after an ignored stop failure:\n%s", delta)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(60)) {
		t.Fatalf("config must be rewritten even when sc stop fails:\n%s", got)
	}

	// (b) sc delete fails: the service stays present. The poll loop is bounded:
	// it keeps querying until the removal timeout, logs a WARN, and install is
	// still attempted. The API returns 201 and the config was rewritten.
	t.Setenv(fakeScStopFailEnv, "")
	t.Setenv(fakeScDeleteFailEnv, "1")
	sc.setPresent(t, true)
	sc.reset(t)
	wg.reset(t)
	before = len(e.logBuf.String())
	start := time.Now()
	e.wantStatus(e.postPeer(bobTok, wgKey(61), "phone"), http.StatusCreated)
	pollElapsed := time.Since(start)
	scCalls := sc.calls(t)
	if len(scCalls) < 5 {
		t.Fatalf("expected query, stop, delete and several polling queries, got: %v", scCalls)
	}
	for i, want := range []string{scCall("query"), scCall("stop"), scCall("delete")} {
		if scCalls[i] != want {
			t.Fatalf("sc call %d: want %q, got %q (all: %v)", i, want, scCalls[i], scCalls)
		}
	}
	for _, c := range scCalls[3:] {
		if c != scCall("query") {
			t.Fatalf("after delete only sc query polls are expected, got %q (all: %v)", c, scCalls)
		}
	}
	if pollElapsed > 8*time.Second {
		t.Fatalf("poll loop was not bounded: took %s", pollElapsed)
	}
	wg.expectInstall(t, confPath)
	delta = e.logBuf.String()[before:]
	for _, want := range []string{"level=WARN", "旧隧道服务在限定时间内仍未消失", "reason=peer-create", "timeout=300ms"} {
		if !strings.Contains(delta, want) {
			t.Fatalf("poll-timeout warning missing %q:\n%s", want, delta)
		}
	}
	if !strings.Contains(delta, "WireGuard 自动同步完成（service 模式）") {
		t.Fatalf("install should still be attempted after the poll timeout:\n%s", delta)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(61)) {
		t.Fatalf("config must be rewritten when sc delete fails:\n%s", got)
	}

	// (c) Once sc delete works again the next revoke removes the lingering
	// service and the sync succeeds without warnings.
	t.Setenv(fakeScDeleteFailEnv, "")
	sc.reset(t)
	wg.reset(t)
	before = len(e.logBuf.String())
	e.wantStatus(e.del("/api/v1/vpn/peers/"+peer1.ID, bobTok), http.StatusNoContent)
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	if got := readFileT(t, confPath); strings.Contains(got, wgKey(60)) {
		t.Fatalf("revoked peer still present:\n%s", got)
	}
	delta = e.logBuf.String()[before:]
	if strings.Contains(delta, "level=WARN") {
		t.Fatalf("recovery revoke should not log WARN:\n%s", delta)
	}
}

// TestWGSyncServiceModeInstallFailureIsWarningOnly: a failing
// /installtunnelservice logs a WARN (with output/exit code and reason) and
// never affects the API; after the failure clears, sync succeeds again.
func TestWGSyncServiceModeInstallFailureIsWarningOnly(t *testing.T) {
	wg := newFakeWGService(t)
	sc := newFakeSC(t)
	confPath := seedWGConf(t)
	sc.setPresent(t, false)
	e := newTestEnv(t, serviceTestConfig(wg.exe, sc.exe, confPath))
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	sc.reset(t)
	wg.reset(t)

	t.Setenv("FAKE_WG_INSTALL_FAIL", "1")
	before := len(e.logBuf.String())
	r := e.wantStatus(e.postPeer(bobTok, wgKey(47), "laptop"), http.StatusCreated)
	var peer Peer
	r.decode(t, &peer)

	// The sc query ran, the config was rewritten and install was attempted.
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(47)) {
		t.Fatalf("config must be rewritten even when install fails:\n%s", got)
	}
	delta := e.logBuf.String()[before:]
	for _, want := range []string{"level=WARN", "installtunnelservice 失败", "reason=peer-create", "exit status 7"} {
		if !strings.Contains(delta, want) {
			t.Fatalf("install-failure warning missing %q:\n%s", want, delta)
		}
	}
	if !strings.Contains(delta, "service 模式") || strings.Contains(delta, "自动同步完成") {
		t.Fatalf("failed install must not log completion:\n%s", delta)
	}

	// Revokes keep working while install still fails (each is a warning only).
	sc.reset(t)
	wg.reset(t)
	e.wantStatus(e.del("/api/v1/vpn/peers/"+peer.ID, bobTok), http.StatusNoContent)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	if got := readFileT(t, confPath); strings.Contains(got, wgKey(47)) {
		t.Fatalf("revoked peer still present:\n%s", got)
	}

	// Once the failure condition is cleared the next sync succeeds again.
	t.Setenv("FAKE_WG_INSTALL_FAIL", "")
	sc.reset(t)
	wg.reset(t)
	e.wantStatus(e.postPeer(bobTok, wgKey(48), "laptop2"), http.StatusCreated)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(48)) {
		t.Fatalf("config missing peer after recovery:\n%s", got)
	}
}

// TestWGSyncServiceModeCommandTimeouts: every external command is bounded by a
// context timeout. A hanging sc query / sc stop is killed at wgSCTimeout with a
// WARN and sync continues; a hanging wireguard install is killed at
// wgInstallTimeout with a WARN and the API still succeeds. Sync recovers once
// the command stops hanging (no permanently blocked wgMu).
func TestWGSyncServiceModeCommandTimeouts(t *testing.T) {
	wg := newFakeWGService(t)
	sc := newFakeSC(t)
	confPath := seedWGConf(t)
	sc.setPresent(t, false)

	e := newTestEnv(t, func(c *Config) {
		serviceTestConfig(wg.exe, sc.exe, confPath)(c)
		c.wgSCTimeout = 250 * time.Millisecond
		c.wgInstallTimeout = 250 * time.Millisecond
		c.wgRemoveTimeout = 200 * time.Millisecond
		c.wgPollInterval = 20 * time.Millisecond
	})
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	_, daveTok := e.createMember(admin, "dave", "Dave")

	// (a) sc query hangs: killed at 250ms → WARN, treated as "absent", the
	// install still runs and completes; the API call is not blocked for long.
	t.Setenv(fakeScHangActionEnv, "query")
	before := len(e.logBuf.String())
	sc.reset(t)
	wg.reset(t)
	start := time.Now()
	e.wantStatus(e.postPeer(bobTok, wgKey(70), "laptop"), http.StatusCreated)
	queryElapsed := time.Since(start)
	if queryElapsed > 8*time.Second {
		t.Fatalf("hanging sc query blocked the peer create for %s", queryElapsed)
	}
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	delta := e.logBuf.String()[before:]
	for _, want := range []string{"level=WARN", "sc.exe query 超时已终止", "按服务不存在处理", "reason=peer-create"} {
		if !strings.Contains(delta, want) {
			t.Fatalf("sc query timeout warning missing %q:\n%s", want, delta)
		}
	}
	if !strings.Contains(delta, "WireGuard 自动同步完成（service 模式）") {
		t.Fatalf("install should still run after a sc query timeout:\n%s", delta)
	}

	// (b) sc stop hangs (service present): query ok → stop killed at 250ms
	// (WARN) → delete still runs → poll query sees it gone → install.
	t.Setenv(fakeScHangActionEnv, "stop")
	sc.setPresent(t, true)
	sc.setLag(t, 0)
	sc.reset(t)
	wg.reset(t)
	before = len(e.logBuf.String())
	e.wantStatus(e.postPeer(bobTok, wgKey(71), "phone"), http.StatusCreated)
	sc.expect(t, scCall("query"), scCall("stop"), scCall("delete"), scCall("query"))
	wg.expectInstall(t, confPath)
	delta = e.logBuf.String()[before:]
	for _, want := range []string{"level=WARN", "sc.exe stop 超时已终止", "已忽略并继续", "reason=peer-create"} {
		if !strings.Contains(delta, want) {
			t.Fatalf("sc stop timeout warning missing %q:\n%s", want, delta)
		}
	}

	// (c) wireguard install hangs: killed at 250ms → WARN (timeout + failure),
	// the API still succeeds and the config was rewritten.
	t.Setenv(fakeScHangActionEnv, "")
	t.Setenv("FAKE_WG_INSTALL_HANG", "1")
	sc.reset(t)
	wg.reset(t)
	before = len(e.logBuf.String())
	start = time.Now()
	e.wantStatus(e.postPeer(bobTok, wgKey(72), "desktop"), http.StatusCreated)
	installElapsed := time.Since(start)
	if installElapsed > 10*time.Second {
		t.Fatalf("hanging install blocked the peer create for %s", installElapsed)
	}
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	delta = e.logBuf.String()[before:]
	for _, want := range []string{"level=WARN", "installtunnelservice 失败", "命令超时", "reason=peer-create"} {
		if !strings.Contains(delta, want) {
			t.Fatalf("install timeout warning missing %q:\n%s", want, delta)
		}
	}
	if strings.Contains(delta, "自动同步完成") {
		t.Fatalf("timed-out install must not log completion:\n%s", delta)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(72)) {
		t.Fatalf("config must be rewritten even when the install times out:\n%s", got)
	}

	// (d) Recovery: once the install no longer hangs, the next sync succeeds —
	// wgMu was released and nothing is stuck. (New user: bob already has 3
	// active peers.)
	t.Setenv("FAKE_WG_INSTALL_HANG", "")
	sc.reset(t)
	wg.reset(t)
	before = len(e.logBuf.String())
	e.wantStatus(e.postPeer(daveTok, wgKey(73), "dave-laptop"), http.StatusCreated)
	sc.expect(t, scCall("query"))
	wg.expectInstall(t, confPath)
	delta = e.logBuf.String()[before:]
	if !strings.Contains(delta, "WireGuard 自动同步完成（service 模式）") || strings.Contains(delta, "level=WARN") {
		t.Fatalf("sync should fully recover after timeouts:\n%s", delta)
	}
}

// TestWGSyncServiceModeMissingExe: when no wireguard.exe can be resolved the
// config is still rewritten and the API works; only a warning is logged and no
// command (not even sc.exe) is executed.
func TestWGSyncServiceModeMissingExe(t *testing.T) {
	confPath := seedWGConf(t)
	e := newTestEnv(t, func(c *Config) {
		c.WGAutoSync = true
		c.WGSyncMode = WGModeService
		c.WGInterface = wgInterfaceForTest
		c.WGConfig = confPath
		// Force "not found" regardless of what is installed on the host.
		c.wgExeResolver = func() string { return "" }
	})

	// Startup: config rewritten, warning logged, no panic.
	if got, want := readFileT(t, confPath), wgExpectedBase; got != want {
		t.Fatalf("startup config mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
	logs := e.logBuf.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "未找到 wireguard.exe") || !strings.Contains(logs, "reason=startup") {
		t.Fatalf("expected a missing-exe warning at startup:\n%s", logs)
	}

	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	before := len(e.logBuf.String())
	r := e.wantStatus(e.postPeer(bobTok, wgKey(49), "laptop"), http.StatusCreated)
	var peer Peer
	r.decode(t, &peer)
	delta := e.logBuf.String()[before:]
	if !strings.Contains(delta, "未找到 wireguard.exe") || !strings.Contains(delta, "reason=peer-create") {
		t.Fatalf("expected a missing-exe warning on peer create:\n%s", delta)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(49)) {
		t.Fatalf("config must still be rewritten when wireguard.exe is missing:\n%s", got)
	}
	// Revokes still succeed at the API level.
	e.wantStatus(e.del("/api/v1/vpn/peers/"+peer.ID, bobTok), http.StatusNoContent)
	if got := readFileT(t, confPath); strings.Contains(got, wgKey(49)) {
		t.Fatalf("revoked peer still present:\n%s", got)
	}
}

// TestWGSyncModeAutoSelectsPlatformDefault boots a server with the default
// (auto) mode: on Windows auto must pick service mode (sc.exe query → install
// via the configured wireguard.exe, never wg-quick/wg); elsewhere auto picks wg
// mode and uses wg-quick/wg (never sc.exe / wireguard.exe).
func TestWGSyncModeAutoSelectsPlatformDefault(t *testing.T) {
	wgFake := newFakeWG(t)
	wgFake.setStripOutput(t, "stripped-auto\n")
	fakeExe := newFakeWGService(t)
	sc := newFakeSC(t)
	sc.setPresent(t, false)
	confPath := seedWGConf(t)

	e := newTestEnv(t, func(c *Config) {
		c.WGAutoSync = true
		// WGSyncMode deliberately left at the default "auto".
		c.WGInterface = wgInterfaceForTest
		c.WGConfig = confPath
		c.WGWireGuardExe = fakeExe.exe // only consulted in service mode
		c.wgScExe = sc.exe
	})
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	if runtime.GOOS == "windows" {
		// Startup sync already ran in service mode: sc query then install.
		sc.expect(t, scCall("query"))
		fakeExe.expectInstall(t, confPath)
		if calls := wgFake.calls(t); len(calls) != 0 {
			t.Fatalf("auto mode on Windows must not invoke wg-quick/wg: %v", calls)
		}
		sc.reset(t)
		fakeExe.reset(t)
		e.wantStatus(e.postPeer(bobTok, wgKey(51), "laptop"), http.StatusCreated)
		sc.expect(t, scCall("query"))
		fakeExe.expectInstall(t, confPath)
		if got := readFileT(t, confPath); !strings.Contains(got, wgKey(51)) {
			t.Fatalf("config missing peer after auto-mode create:\n%s", got)
		}
		if len(wgFake.calls(t)) != 0 {
			t.Fatalf("auto mode on Windows must not invoke wg-quick/wg after peer create")
		}
	} else {
		// Startup sync already ran in wg mode.
		wgFake.expectSyncedPair(t, wgInterfaceForTest, "stripped-auto\n")
		if calls := fakeExe.calls(t); len(calls) != 0 {
			t.Fatalf("auto mode on %s must not invoke wireguard.exe service commands: %v", runtime.GOOS, calls)
		}
		if calls := sc.calls(t); len(calls) != 0 {
			t.Fatalf("auto mode on %s must not invoke sc.exe: %v", runtime.GOOS, calls)
		}
		wgFake.reset(t)
		e.wantStatus(e.postPeer(bobTok, wgKey(51), "laptop"), http.StatusCreated)
		wgFake.expectSyncedPair(t, wgInterfaceForTest, "stripped-auto\n")
		if len(fakeExe.calls(t)) != 0 {
			t.Fatalf("auto mode on %s must not invoke wireguard.exe service commands after peer create", runtime.GOOS)
		}
		if len(sc.calls(t)) != 0 {
			t.Fatalf("auto mode on %s must not invoke sc.exe after peer create", runtime.GOOS)
		}
	}
}
