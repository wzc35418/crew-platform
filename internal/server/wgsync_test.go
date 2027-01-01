package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Fake wg / wg-quick scripts (prepended to PATH)
// ---------------------------------------------------------------------------

// fakeWG installs fake `wg-quick` and `wg` executables in a temp directory and
// prepends that directory to PATH, so the production sync code path runs end
// to end (including exec, stdout capture and temp files) without touching the
// system's WireGuard.
//
// The fakes append every invocation to FAKE_WG_LOG (one line, "wg-quick <args>"
// or "wg <args>"):
//   - `wg-quick strip ...` prints the contents of FAKE_WG_STRIP_FILE to stdout
//     (exit 5 when FAKE_WG_STRIP_FAIL is non-empty);
//   - `wg syncconf <iface> <temp>` copies <temp> to FAKE_WG_SYNCED
//     (exit 6 when FAKE_WG_SYNC_FAIL is non-empty).
type fakeWG struct {
	dir       string
	logPath   string
	stripSrc  string
	syncedOut string
}

func newFakeWG(t *testing.T) *fakeWG {
	t.Helper()
	dir := t.TempDir()
	f := &fakeWG{
		dir:       dir,
		logPath:   filepath.Join(dir, "calls.log"),
		stripSrc:  filepath.Join(dir, "strip.txt"),
		syncedOut: filepath.Join(dir, "synced.conf"),
	}
	var wgQuick, wg string
	if runtime.GOOS == "windows" {
		wgQuick = "@echo off\r\n" +
			">>\"%FAKE_WG_LOG%\" echo wg-quick %*\r\n" +
			"if not \"%FAKE_WG_STRIP_FAIL%\"==\"\" exit /b 5\r\n" +
			"if \"%1\"==\"strip\" type \"%FAKE_WG_STRIP_FILE%\"\r\n"
		wg = "@echo off\r\n" +
			">>\"%FAKE_WG_LOG%\" echo wg %*\r\n" +
			"if not \"%FAKE_WG_SYNC_FAIL%\"==\"\" exit /b 6\r\n" +
			"if \"%1\"==\"syncconf\" copy /y \"%3\" \"%FAKE_WG_SYNCED%\" >nul\r\n"
		f.writeScript(t, "wg-quick.cmd", wgQuick)
		f.writeScript(t, "wg.cmd", wg)
	} else {
		wgQuick = "#!/bin/sh\n" +
			"printf 'wg-quick %s\\n' \"$*\" >> \"$FAKE_WG_LOG\"\n" +
			"[ -n \"$FAKE_WG_STRIP_FAIL\" ] && exit 5\n" +
			"if [ \"$1\" = \"strip\" ]; then cat \"$FAKE_WG_STRIP_FILE\"; fi\n" +
			"exit 0\n"
		wg = "#!/bin/sh\n" +
			"printf 'wg %s\\n' \"$*\" >> \"$FAKE_WG_LOG\"\n" +
			"[ -n \"$FAKE_WG_SYNC_FAIL\" ] && exit 6\n" +
			"if [ \"$1\" = \"syncconf\" ]; then cp \"$3\" \"$FAKE_WG_SYNCED\"; fi\n" +
			"exit 0\n"
		f.writeScript(t, "wg-quick", wgQuick)
		f.writeScript(t, "wg", wg)
		if err := os.Chmod(filepath.Join(dir, "wg-quick"), 0o755); err != nil {
			t.Fatalf("chmod wg-quick: %v", err)
		}
		if err := os.Chmod(filepath.Join(dir, "wg"), 0o755); err != nil {
			t.Fatalf("chmod wg: %v", err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_WG_LOG", f.logPath)
	t.Setenv("FAKE_WG_STRIP_FILE", f.stripSrc)
	t.Setenv("FAKE_WG_SYNCED", f.syncedOut)
	t.Setenv("FAKE_WG_STRIP_FAIL", "")
	t.Setenv("FAKE_WG_SYNC_FAIL", "")
	return f
}

func (f *fakeWG) writeScript(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o755); err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
}

// setStripOutput writes the canned stdout that the fake `wg-quick strip` prints.
func (f *fakeWG) setStripOutput(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(f.stripSrc, []byte(content), 0o600); err != nil {
		t.Fatalf("write strip source: %v", err)
	}
}

// calls returns the trimmed invocations recorded by the fakes since the last reset.
func (f *fakeWG) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read fake call log: %v", err)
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

// reset clears the recorded invocations and any synced output.
func (f *fakeWG) reset(t *testing.T) {
	t.Helper()
	for _, p := range []string{f.logPath, f.syncedOut} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatalf("reset fake state %s: %v", p, err)
		}
	}
}

// synced returns the content the last `wg syncconf` received (the stripped config).
func (f *fakeWG) synced(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.syncedOut)
	if err != nil {
		t.Fatalf("fake wg syncconf did not receive a config: %v (calls=%v)", err, f.calls(t))
	}
	return string(data)
}

// expectSyncedPair asserts the exact two-step call sequence from CONTRACT 8.1:
// `wg-quick strip <iface>` then `wg syncconf <iface> <tempfile>`, with the
// stripped output as the temp file content.
func (f *fakeWG) expectSyncedPair(t *testing.T, iface, stripOutput string) {
	t.Helper()
	calls := f.calls(t)
	if len(calls) != 2 {
		t.Fatalf("expected exactly 2 wg calls (strip + syncconf), got %d: %v", len(calls), calls)
	}
	if calls[0] != "wg-quick strip "+iface {
		t.Fatalf("first call: want %q, got %q", "wg-quick strip "+iface, calls[0])
	}
	prefix := "wg syncconf " + iface + " "
	if !strings.HasPrefix(calls[1], prefix) {
		t.Fatalf("second call: want prefix %q, got %q", prefix, calls[1])
	}
	tmpPath := strings.TrimPrefix(calls[1], prefix)
	if tmpPath == "" || tmpPath == calls[1] || !strings.HasSuffix(tmpPath, ".conf") {
		t.Fatalf("syncconf temp path looks wrong: %q", tmpPath)
	}
	if got := f.synced(t); got != stripOutput {
		t.Fatalf("wg syncconf temp file content mismatch:\nwant:\n%s\ngot:\n%s", stripOutput, got)
	}
}

// ---------------------------------------------------------------------------
// Unit tests for the config renderer and atomic writer
// ---------------------------------------------------------------------------

func TestRenderWireGuardServerConfig(t *testing.T) {
	base := "# managed by crewserver\n[Interface]\nAddress = 10.66.0.1/24\nListenPort = 51820\nPrivateKey = SERVERKEY\nPostUp = iptables -A FORWARD -i wg0 -j ACCEPT\n"
	peers := []peerRecord{
		{ID: "peer-1", Username: "bob", PublicKey: "KEY1", AllowedIP: "10.66.0.2"},
		{ID: "peer-2", Username: "carol", PublicKey: "KEY2", AllowedIP: "10.66.0.3"},
	}
	want := "# managed by crewserver\n[Interface]\nAddress = 10.66.0.1/24\nListenPort = 51820\nPrivateKey = SERVERKEY\nPostUp = iptables -A FORWARD -i wg0 -j ACCEPT\n\n" +
		"[Peer]\n# user=bob peer=peer-1\nPublicKey = KEY1\nAllowedIPs = 10.66.0.2/32\n\n" +
		"[Peer]\n# user=carol peer=peer-2\nPublicKey = KEY2\nAllowedIPs = 10.66.0.3/32\n"
	if got := renderWireGuardServerConfig(base, peers); got != want {
		t.Fatalf("render mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}

	// No peers: non-peer content is kept and the file ends with one newline.
	if got := renderWireGuardServerConfig(base, nil); got != base {
		t.Fatalf("no-peer render mismatch:\nwant:\n%s\ngot:\n%s", base, got)
	}

	// Multiple existing [Peer] sections (any case, with comments and blank
	// lines inside) are removed; other non-peer content is preserved verbatim.
	// A comment that follows a [Peer] header is part of that peer section and
	// is removed with it.
	existing := "top comment\n\n[Interface]\nAddress = 10.66.0.1/24\n\n[Peer]\n# stale peer\nPublicKey = OLD1\nAllowedIPs = 10.66.0.99/32\nPersistentKeepalive = 25\n\n[peer]\nPublicKey = OLD2\nAllowedIPs = 10.66.0.98/32\n\n# trailing comment\n"
	got := renderWireGuardServerConfig(existing, []peerRecord{{ID: "p", Username: "u", PublicKey: "K", AllowedIP: "10.66.0.2"}})
	want = "top comment\n\n[Interface]\nAddress = 10.66.0.1/24\n\n[Peer]\n# user=u peer=p\nPublicKey = K\nAllowedIPs = 10.66.0.2/32\n"
	if got != want {
		t.Fatalf("stale-peer render mismatch:\nwant:\n%q\ngot:\n%q", want, got)
	}
	// Rendering twice from the previous output is stable (no comment build-up).
	once := renderWireGuardServerConfig(existing, peers)
	if twice := renderWireGuardServerConfig(once, peers); twice != once {
		t.Fatalf("render is not idempotent:\nfirst:\n%q\nsecond:\n%q", once, twice)
	}

	// A [Peer] block at the very top with no [Interface] leaves an empty base.
	if got := renderWireGuardServerConfig("[Peer]\nPublicKey = X\nAllowedIPs = 10.66.0.9/32\n", nil); got != "" {
		t.Fatalf("peer-only config should render empty, got %q", got)
	}
	if got := renderWireGuardServerConfig("[Peer]\nPublicKey = X\n", peers); got != "[Peer]\n# user=bob peer=peer-1\nPublicKey = KEY1\nAllowedIPs = 10.66.0.2/32\n\n[Peer]\n# user=carol peer=peer-2\nPublicKey = KEY2\nAllowedIPs = 10.66.0.3/32\n" {
		t.Fatalf("empty base render: %q", got)
	}

	// CRLF input is normalised to LF and trailing blank lines are collapsed.
	crlf := "[Interface]\r\nAddress = 10.66.0.1/24\r\n\r\n[Peer]\r\nPublicKey = OLD\r\n\r\n\r\n"
	if got := renderWireGuardServerConfig(crlf, nil); got != "[Interface]\nAddress = 10.66.0.1/24\n" {
		t.Fatalf("CRLF render: %q", got)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(path, []byte("old-content\n"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := writeFileAtomic(path, []byte("new-content\n"), 0o600); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new-content\n" {
		t.Fatalf("atomic replace: %q err=%v", got, err)
	}
	// No temporary files are left behind next to the target.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".crew-wg-") {
			t.Fatalf("leftover temp file: %s", ent.Name())
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config file mode: want 0600, got %o", perm)
		}
	}
	// Writing into a missing directory fails (and the caller only logs a warning).
	if err := writeFileAtomic(filepath.Join(dir, "missing", "x.conf"), []byte("x"), 0o600); err == nil {
		t.Fatalf("writeFileAtomic into missing directory should fail")
	}
}

// ---------------------------------------------------------------------------
// Startup sync
// ---------------------------------------------------------------------------

const wgInterfaceForTest = "wg-test"

// wgBaseConfig is a server config with an [Interface] section and two stale
// [Peer] sections that must be dropped by sync.
const wgBaseConfig = "# server config managed by crewserver\n" +
	"[Interface]\n" +
	"Address = 10.66.0.1/24\n" +
	"ListenPort = 51820\n" +
	"PrivateKey = SERVER_PRIVATE_KEY_PLACEHOLDER\n" +
	"PostUp = iptables -A FORWARD -i wg-test -j ACCEPT\n" +
	"\n" +
	"[Peer]\n" +
	"# stale peer that no longer exists in the database\n" +
	"PublicKey = STALEKEYSTALEKEYSTALEKEYSTALEKEYSTALEKEYSTALEKEYSTALEKEY=\n" +
	"AllowedIPs = 10.66.0.99/32\n" +
	"\n" +
	"[Peer]\n" +
	"PublicKey = ANOTHERSTALEKEYANOTHERSTALEKEYANOTHERSTALEKEYANOTHERSTALEKEY=\n" +
	"AllowedIPs = 10.66.0.98/32\n"

// wgExpectedBase is wgBaseConfig with all [Peer] sections removed.
const wgExpectedBase = "# server config managed by crewserver\n" +
	"[Interface]\n" +
	"Address = 10.66.0.1/24\n" +
	"ListenPort = 51820\n" +
	"PrivateKey = SERVER_PRIVATE_KEY_PLACEHOLDER\n" +
	"PostUp = iptables -A FORWARD -i wg-test -j ACCEPT\n"

func wgPeerBlock(username, peerID, key, ip string) string {
	return fmt.Sprintf("[Peer]\n# user=%s peer=%s\nPublicKey = %s\nAllowedIPs = %s/32\n", username, peerID, key, ip)
}

func readFileT(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestWireGuardSyncAtStartup(t *testing.T) {
	fake := newFakeWG(t)
	confPath := filepath.Join(t.TempDir(), wgInterfaceForTest+".conf")
	if err := os.WriteFile(confPath, []byte(wgBaseConfig), 0o600); err != nil {
		t.Fatalf("seed wg config: %v", err)
	}
	const stripOut = "[Interface]\nPrivateKey = SERVER_PRIVATE_KEY_PLACEHOLDER\nListenPort = 51820\n"
	fake.setStripOutput(t, stripOut)

	// Build a database with a mix of active and revoked peers, with auto sync off.
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	_, carolTok := e.createMember(admin, "carol", "Carol")
	dave, daveTok := e.createMember(admin, "dave", "Dave")

	created := func(r httpResult) Peer {
		e.wantStatus(r, http.StatusCreated)
		var p Peer
		r.decode(t, &p)
		return p
	}
	p1 := created(e.postPeer(bobTok, wgKey(1), "laptop"))   // active, .2
	p2 := created(e.postPeer(carolTok, wgKey(2), "phone"))  // active, .3
	p3 := created(e.postPeer(bobTok, wgKey(3), "tablet"))   // revoked below, .4
	p4 := created(e.postPeer(daveTok, wgKey(4), "desktop")) // revoked by disabling dave, .5
	e.wantStatus(e.del("/api/v1/vpn/peers/"+p3.ID, bobTok), http.StatusNoContent)
	e.wantStatus(e.post("/api/v1/admin/users/"+dave.ID+"/disable", admin, nil), http.StatusOK)
	_ = p4
	// With auto sync off nothing has touched the config file or run wg yet.
	if got := readFileT(t, confPath); got != wgBaseConfig {
		t.Fatalf("config must be untouched while CREW_WG_AUTO_SYNC=false:\n%s", got)
	}
	if calls := fake.calls(t); len(calls) != 0 {
		t.Fatalf("wg must not run while auto sync is off: %v", calls)
	}

	// Close this server and reopen the same database with auto sync enabled:
	// the startup sync must rewrite the [Peer] sections and apply them.
	if err := e.srv.Close(); err != nil {
		t.Fatalf("close first server: %v", err)
	}
	cfg2 := e.cfg
	cfg2.WGAutoSync = true
	cfg2.WGSyncMode = WGModeWG // this test exercises the Linux wg mode explicitly
	cfg2.WGInterface = wgInterfaceForTest
	cfg2.WGConfig = confPath
	logs2 := &syncBuffer{}
	cfg2.LogWriter = logs2
	srv2, err := New(cfg2)
	if err != nil {
		t.Fatalf("New with auto sync: %v", err)
	}
	defer func() { _ = srv2.Close() }()

	want := wgExpectedBase + "\n" +
		wgPeerBlock("bob", p1.ID, wgKey(1), "10.66.0.2") + "\n" +
		wgPeerBlock("carol", p2.ID, wgKey(2), "10.66.0.3")
	if got := readFileT(t, confPath); got != want {
		t.Fatalf("startup sync config mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	logs := logs2.String()
	if !strings.Contains(logs, "WireGuard 自动同步完成") || !strings.Contains(logs, "reason=startup") {
		t.Fatalf("startup sync log missing: %s", logs)
	}
	if runtime.GOOS != "linux" && !strings.Contains(logs, "仅在 Linux 上受支持") {
		t.Fatalf("non-Linux startup should warn that auto sync is Linux-only: %s", logs)
	}
	// The atomic write leaves no temp files behind.
	entries, err := os.ReadDir(filepath.Dir(confPath))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".crew-wg-") {
			t.Fatalf("leftover temp file next to config: %s", ent.Name())
		}
	}
}

// TestWireGuardSyncPeerLifecycle drives every peer mutation endpoint with
// auto sync enabled and asserts the config content and the exact wg calls
// after each one.
func TestWireGuardSyncPeerLifecycle(t *testing.T) {
	fake := newFakeWG(t)
	confPath := filepath.Join(t.TempDir(), wgInterfaceForTest+".conf")
	if err := os.WriteFile(confPath, []byte(wgBaseConfig), 0o600); err != nil {
		t.Fatalf("seed wg config: %v", err)
	}
	const stripOut = "stripped-config-v1\n"
	fake.setStripOutput(t, stripOut)

	e := newTestEnv(t, func(c *Config) {
		c.WGAutoSync = true
		c.WGSyncMode = WGModeWG // existing Linux wg-mode path (fake wg-quick/wg)
		c.WGInterface = wgInterfaceForTest
		c.WGConfig = confPath
	})
	// Startup sync ran (no peers yet) and left only the base content.
	if got, want := readFileT(t, confPath), wgExpectedBase; got != want {
		t.Fatalf("startup config mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)

	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")
	_, carolTok := e.createMember(admin, "carol", "Carol")
	dave, daveTok := e.createMember(admin, "dave", "Dave")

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

	// --- peer create --------------------------------------------------------
	fake.reset(t)
	first := e.wantStatus(e.postPeer(bobTok, wgKey(11), "laptop"), http.StatusCreated)
	var bobPeer Peer
	first.decode(t, &bobPeer)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1,
		wgPeerBlock("bob", bobPeer.ID, wgKey(11), "10.66.0.2"),
	)
	fake.reset(t)
	// A duplicate submission of the same key is 200 and keeps one [Peer].
	dup := e.wantStatus(e.postPeer(bobTok, wgKey(11), "laptop"), http.StatusOK)
	var dupPeer Peer
	dup.decode(t, &dupPeer)
	if dupPeer.ID != bobPeer.ID {
		t.Fatalf("duplicate peer id: want %s, got %s", bobPeer.ID, dupPeer.ID)
	}
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1, wgPeerBlock("bob", bobPeer.ID, wgKey(11), "10.66.0.2"))
	fake.reset(t)

	// --- second peer --------------------------------------------------------
	r := e.wantStatus(e.postPeer(carolTok, wgKey(12), "phone"), http.StatusCreated)
	var carolPeer Peer
	r.decode(t, &carolPeer)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(2,
		wgPeerBlock("bob", bobPeer.ID, wgKey(11), "10.66.0.2")+"\n"+wgPeerBlock("carol", carolPeer.ID, wgKey(12), "10.66.0.3"),
	)
	fake.reset(t)

	// --- self revoke --------------------------------------------------------
	e.wantStatus(e.del("/api/v1/vpn/peers/"+bobPeer.ID, bobTok), http.StatusNoContent)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1, wgPeerBlock("carol", carolPeer.ID, wgKey(12), "10.66.0.3"))
	if got := readFileT(t, confPath); strings.Contains(got, bobPeer.ID) || strings.Contains(got, wgKey(11)) {
		t.Fatalf("revoked peer still present in config:\n%s", got)
	}
	fake.reset(t)
	// Idempotent repeat revoke is still 204 and syncs again without changes.
	e.wantStatus(e.del("/api/v1/vpn/peers/"+bobPeer.ID, bobTok), http.StatusNoContent)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1, wgPeerBlock("carol", carolPeer.ID, wgKey(12), "10.66.0.3"))
	fake.reset(t)

	// --- three active peers -------------------------------------------------
	r = e.wantStatus(e.postPeer(bobTok, wgKey(13), "laptop2"), http.StatusCreated)
	var bobPeer2 Peer
	r.decode(t, &bobPeer2)
	e.wantStatus(e.postPeer(daveTok, wgKey(14), "desktop"), http.StatusCreated)
	// bobPeer2 and the dave peer were created at the same fake-clock instant;
	// creation order is defined by rowid, so the config lists carol, bob, dave.
	// Addresses are never reused: .2 and .3 were already handed out, so the
	// new peers get .4 and .5.
	confHas(3,
		wgPeerBlock("carol", carolPeer.ID, wgKey(12), "10.66.0.3")+"\n"+wgPeerBlock("bob", bobPeer2.ID, wgKey(13), "10.66.0.4"),
	)
	fake.reset(t)

	// --- admin revoke one ---------------------------------------------------
	e.wantStatus(e.post("/api/v1/admin/vpn/peers/"+carolPeer.ID+"/revoke", admin, nil), http.StatusOK)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(2, wgPeerBlock("bob", bobPeer2.ID, wgKey(13), "10.66.0.4"))
	if got := readFileT(t, confPath); strings.Contains(got, carolPeer.ID) {
		t.Fatalf("admin-revoked peer still present:\n%s", got)
	}
	fake.reset(t)

	// --- revoke-all for one user ---------------------------------------------
	oneUser := e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{"userId": bob.ID}), http.StatusOK)
	var ra struct {
		Revoked int `json:"revoked"`
	}
	oneUser.decode(t, &ra)
	if ra.Revoked != 1 {
		t.Fatalf("revoke-all userId revoked: want 1, got %d", ra.Revoked)
	}
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1)
	if got := readFileT(t, confPath); strings.Contains(got, bobPeer2.ID) {
		t.Fatalf("user-revoked peer still present:\n%s", got)
	}
	fake.reset(t)

	// --- revoke-all -----------------------------------------------------------
	all := e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, nil), http.StatusOK)
	all.decode(t, &ra)
	if ra.Revoked != 1 {
		t.Fatalf("revoke-all revoked: want 1, got %d", ra.Revoked)
	}
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(0)
	if got := readFileT(t, confPath); got != wgExpectedBase {
		t.Fatalf("after revoke-all the config must be the base only:\n%s", got)
	}
	fake.reset(t)

	// --- disable user revokes their peers and syncs ---------------------------
	r = e.wantStatus(e.postPeer(daveTok, wgKey(15), "derek"), http.StatusCreated)
	var davePeer Peer
	r.decode(t, &davePeer)
	e.wantStatus(e.postPeer(bobTok, wgKey(16), "laptop3"), http.StatusCreated)
	confHas(2, wgPeerBlock("dave", davePeer.ID, wgKey(15), "10.66.0.6"))
	fake.reset(t)
	e.wantStatus(e.post("/api/v1/admin/users/"+dave.ID+"/disable", admin, nil), http.StatusOK)
	fake.expectSyncedPair(t, wgInterfaceForTest, stripOut)
	confHas(1)
	if got := readFileT(t, confPath); strings.Contains(got, davePeer.ID) || strings.Contains(got, wgKey(15)) {
		t.Fatalf("disabled user's peer still present:\n%s", got)
	}
}

// ---------------------------------------------------------------------------
// Failure handling
// ---------------------------------------------------------------------------

func TestWireGuardSyncFailuresAreWarningsOnly(t *testing.T) {
	fake := newFakeWG(t)
	confPath := filepath.Join(t.TempDir(), wgInterfaceForTest+".conf")
	if err := os.WriteFile(confPath, []byte(wgBaseConfig), 0o600); err != nil {
		t.Fatalf("seed wg config: %v", err)
	}
	fake.setStripOutput(t, "stripped\n")

	e := newTestEnv(t, func(c *Config) {
		c.WGAutoSync = true
		c.WGSyncMode = WGModeWG // failure handling of the Linux wg-mode path
		c.WGInterface = wgInterfaceForTest
		c.WGConfig = confPath
	})
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	fake.reset(t)

	// (a) wg-quick strip fails: the config file is still rewritten, the API
	// succeeds and only a warning is logged; syncconf is not attempted.
	t.Setenv("FAKE_WG_STRIP_FAIL", "1")
	r := e.wantStatus(e.postPeer(bobTok, wgKey(21), "a"), http.StatusCreated)
	var p1 Peer
	r.decode(t, &p1)
	calls := fake.calls(t)
	if len(calls) != 1 || calls[0] != "wg-quick strip "+wgInterfaceForTest {
		t.Fatalf("strip-failure call sequence: %v", calls)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(21)) || !strings.Contains(got, p1.ID) {
		t.Fatalf("config must still be rewritten when strip fails:\n%s", got)
	}
	logs := e.logBuf.String()
	if !strings.Contains(logs, "wg-quick strip 失败") || !strings.Contains(logs, "level=WARN") {
		t.Fatalf("expected a strip-failure warning in logs:\n%s", logs)
	}
	t.Setenv("FAKE_WG_STRIP_FAIL", "")

	// (b) wg syncconf fails: both commands ran, API succeeds, warning logged.
	t.Setenv("FAKE_WG_SYNC_FAIL", "1")
	fake.reset(t)
	r = e.wantStatus(e.postPeer(bobTok, wgKey(22), "b"), http.StatusCreated)
	var p2 Peer
	r.decode(t, &p2)
	calls = fake.calls(t)
	if len(calls) != 2 || !strings.HasPrefix(calls[1], "wg syncconf "+wgInterfaceForTest+" ") {
		t.Fatalf("syncconf-failure call sequence: %v", calls)
	}
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(22)) || !strings.Contains(got, wgKey(21)) {
		t.Fatalf("config must still contain both peers when syncconf fails:\n%s", got)
	}
	logs = e.logBuf.String()
	if !strings.Contains(logs, "wg syncconf 失败") || !strings.Contains(logs, "level=WARN") {
		t.Fatalf("expected a syncconf-failure warning in logs:\n%s", logs)
	}
	t.Setenv("FAKE_WG_SYNC_FAIL", "")

	// (c) wg-quick/wg are not on PATH at all: API still works, warning logged.
	// bob is at the 3-active-peer quota now, so revoke p1 first (the revoke
	// itself also hits the missing commands, which is fine).
	e.wantStatus(e.del("/api/v1/vpn/peers/"+p1.ID, bobTok), http.StatusNoContent)
	emptyDir := t.TempDir()
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", emptyDir)
	fake.reset(t)
	r = e.wantStatus(e.postPeer(bobTok, wgKey(23), "c"), http.StatusCreated)
	var p3 Peer
	r.decode(t, &p3)
	if got := readFileT(t, confPath); !strings.Contains(got, wgKey(23)) {
		t.Fatalf("config must still be rewritten when wg is missing:\n%s", got)
	}
	logs = e.logBuf.String()
	if !strings.Contains(logs, "wg-quick strip 失败") || !strings.Contains(logs, "level=WARN") {
		t.Fatalf("expected a missing-command warning in logs:\n%s", logs)
	}
	t.Setenv("PATH", oldPath)

	// (d) the config file does not exist: no write, no commands, API succeeds.
	// Revoke p2 first so bob has room for one more active peer (quota 3).
	if err := os.Remove(confPath); err != nil {
		t.Fatalf("remove conf: %v", err)
	}
	fake.reset(t)
	e.wantStatus(e.del("/api/v1/vpn/peers/"+p2.ID, bobTok), http.StatusNoContent)
	if calls := fake.calls(t); len(calls) != 0 {
		t.Fatalf("no wg commands should run when the config file is missing: %v", calls)
	}
	e.wantStatus(e.postPeer(bobTok, wgKey(24), "d"), http.StatusCreated)
	if _, err := os.Stat(confPath); !os.IsNotExist(err) {
		t.Fatalf("sync must not create a missing WireGuard config file (err=%v)", err)
	}
	if calls := fake.calls(t); len(calls) != 0 {
		t.Fatalf("no wg commands should run when the config file is missing: %v", calls)
	}
	logs = e.logBuf.String()
	if !strings.Contains(logs, "读取配置文件失败") || !strings.Contains(logs, "level=WARN") {
		t.Fatalf("expected a missing-config warning in logs:\n%s", logs)
	}
	// Revokes also keep working (API-level) when the file is gone.
	e.wantStatus(e.del("/api/v1/vpn/peers/"+p3.ID, bobTok), http.StatusNoContent)
}

// TestWireGuardSyncDisabledByDefault asserts CREW_WG_AUTO_SYNC=false (the
// default) never reads the config, never runs wg and leaves everything alone.
func TestWireGuardSyncDisabledByDefault(t *testing.T) {
	fake := newFakeWG(t)
	confPath := filepath.Join(t.TempDir(), "wg0.conf")
	if err := os.WriteFile(confPath, []byte(wgBaseConfig), 0o600); err != nil {
		t.Fatalf("seed wg config: %v", err)
	}
	fake.setStripOutput(t, "stripped\n")

	e := newTestEnv(t, func(c *Config) {
		c.WGConfig = confPath // auto sync stays false
		c.WGInterface = wgInterfaceForTest
	})
	admin := e.adminToken()
	dave, daveTok := e.createMember(admin, "dave", "Dave")
	_, bobTok := e.createMember(admin, "bob", "Bob")
	r := e.wantStatus(e.postPeer(bobTok, wgKey(31), "laptop"), http.StatusCreated)
	var peer Peer
	r.decode(t, &peer)
	e.wantStatus(e.del("/api/v1/vpn/peers/"+peer.ID, bobTok), http.StatusNoContent)
	e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, nil), http.StatusOK)
	e.wantStatus(e.post("/api/v1/admin/users/"+dave.ID+"/disable", admin, nil), http.StatusOK)
	e.wantStatus(e.postPeer(daveTok, wgKey(32), "x"), http.StatusUnauthorized) // sanity: dave is truly disabled

	if got := readFileT(t, confPath); got != wgBaseConfig {
		t.Fatalf("config must not change when auto sync is disabled:\n%s", got)
	}
	if calls := fake.calls(t); len(calls) != 0 {
		t.Fatalf("wg must not be invoked when auto sync is disabled: %v", calls)
	}
	if logs := e.logBuf.String(); strings.Contains(logs, "WireGuard 自动同步") {
		t.Fatalf("no WireGuard sync logs expected when disabled:\n%s", logs)
	}
}
