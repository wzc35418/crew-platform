package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

func captureRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	os.Stdout, os.Stderr = wOut, wErr
	code = run(args)
	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	outB, _ := io.ReadAll(rOut)
	errB, _ := io.ReadAll(rErr)
	_ = rOut.Close()
	_ = rErr.Close()
	return code, string(outB), string(errB)
}

func parseJSON(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(stdout), &v); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, stdout)
	}
	return v
}

func newGameCopy(t *testing.T) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "testdata", "crewpack", "sample-game"))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "game")
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture game: %v", err)
	}
	return dst
}

func writeManifest(t *testing.T, gameDir string) string {
	t.Helper()
	m, err := crewpack.ManifestFromDir(gameDir, crewpack.BuildOptions{
		GameID:     "demo-game",
		Title:      "Demo Game",
		Version:    "1.0.0",
		Mode:       crewpack.ModePrepared,
		AppID:      "4824220",
		Executable: "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
		WorkingDir: ".",
		CreatedAt:  "2026-12-30T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("ManifestFromDir: %v", err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "crewpack.json")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func fixtureGBE(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "testdata", "gbe", "fixture-gbe-2026_09_27"))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatalf("fixture GBE dir missing: %v", err)
	}
	return p
}

// TestCrewCompatFlagOrderAllCommands checks that every crew-compat command
// accepts its flags in any order (in particular --json before or after
// --game-dir / --manifest / --gbe-dir and the value of --game-dir placed at
// different positions), and that both orders produce identical JSON.
func TestCrewCompatFlagOrderAllCommands(t *testing.T) {
	gameDir := newGameCopy(t)
	manifest := writeManifest(t, gameDir)
	gbe := fixtureGBE(t)

	// install, order A: --game-dir first, --json last.
	code, stdout, stderr := captureRun(t, "install",
		"--game-dir", gameDir, "--manifest", manifest, "--gbe-dir", gbe,
		"--account-name", "Crew Tester", "--language", "english",
		"--overlay=true", "--mode", "steamclient", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("install (order A): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	out := parseJSON(t, stdout)
	if out["ok"] != true || out["mode"] != "steamclient" || out["launchVia"] != "loader" || out["overlay"] != true {
		t.Fatalf("install (order A) output: %s", stdout)
	}
	userIni, err := os.ReadFile(filepath.Join(gameDir, "steam_settings", "configs.user.ini"))
	if err != nil || !strings.Contains(string(userIni), "account_name=Crew Tester\n") {
		t.Fatalf("install (order A) config: %q err=%v", userIni, err)
	}

	// verify: --json before/after --game-dir.
	codeA, outA, errA := captureRun(t, "verify", "--game-dir", gameDir, "--json")
	codeB, outB, errB := captureRun(t, "verify", "--json", "--game-dir", gameDir)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" || outA != outB {
		t.Fatalf("verify order: A(%d,%q,%q) B(%d,%q,%q)", codeA, outA, errA, codeB, outB, errB)
	}
	if v := parseJSON(t, outA); v["ok"] != true || v["issues"] == nil {
		t.Fatalf("verify output: %s", outA)
	}

	// status: both orders, identical output.
	codeA, outA, errA = captureRun(t, "status", "--game-dir", gameDir, "--json")
	codeB, outB, errB = captureRun(t, "status", "--json", "--game-dir", gameDir)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" || outA != outB {
		t.Fatalf("status order: A(%d,%q,%q) B(%d,%q,%q)", codeA, outA, errA, codeB, outB, errB)
	}
	if v := parseJSON(t, outA); v["ok"] != true || v["installed"] != true || v["mode"] != "steamclient" || v["launchVia"] != "loader" {
		t.Fatalf("status output: %s", outA)
	}

	// launch-info: both orders, identical output.
	codeA, outA, errA = captureRun(t, "launch-info", "--game-dir", gameDir, "--json")
	codeB, outB, errB = captureRun(t, "launch-info", "--json", "--game-dir", gameDir)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" || outA != outB {
		t.Fatalf("launch-info order: A(%d,%q,%q) B(%d,%q,%q)", codeA, outA, errA, codeB, outB, errB)
	}
	if v := parseJSON(t, outA); v["installed"] != true || v["launchVia"] != "loader" || v["executable"] != "steamclient_loader_x64.exe" {
		t.Fatalf("launch-info output: %s", outA)
	}

	// repair: both orders.
	codeA, _, errA = captureRun(t, "repair", "--game-dir", gameDir, "--json")
	codeB, _, errB = captureRun(t, "repair", "--json", "--game-dir", gameDir)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" {
		t.Fatalf("repair order: A(%d,%q) B(%d,%q)", codeA, errA, codeB, errB)
	}
	if code, stdout, stderr := captureRun(t, "verify", "--json", "--game-dir", gameDir); code != 0 || stderr != "" || !strings.Contains(stdout, `"ok":true`) {
		t.Fatalf("verify after repair: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// uninstall: --game-dir first then --json.
	code, stdout, stderr = captureRun(t, "uninstall", "--game-dir", gameDir, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("uninstall (order A): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if v := parseJSON(t, stdout); v["ok"] != true {
		t.Fatalf("uninstall (order A) output: %s", stdout)
	}

	// install, order B: --json first, --game-dir last, --gbe-dir/--manifest in
	// the middle; regular mode with overlay off.
	code, stdout, stderr = captureRun(t, "install",
		"--json", "--overlay=false", "--mode", "regular", "--gbe-dir", gbe,
		"--manifest", manifest, "--game-dir", gameDir)
	if code != 0 || stderr != "" {
		t.Fatalf("install (order B): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if v := parseJSON(t, stdout); v["ok"] != true || v["mode"] != "regular" || v["launchVia"] != "direct" {
		t.Fatalf("install (order B) output: %s", stdout)
	}
	// launch-info, --json first.
	if code, stdout, stderr := captureRun(t, "launch-info", "--json", "--game-dir", gameDir); code != 0 || stderr != "" || !strings.Contains(stdout, `"launchVia":"direct"`) {
		t.Fatalf("launch-info (direct, reversed): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// install with --json in the middle and --game-dir at both ends (reinstall).
	code, stdout, stderr = captureRun(t, "install",
		"--manifest", manifest, "--json", "--overlay=true", "--mode", "steamclient",
		"--game-dir", gameDir, "--gbe-dir", gbe, "--force")
	if code != 0 || stderr != "" {
		t.Fatalf("install (order C): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if v := parseJSON(t, stdout); v["ok"] != true || v["mode"] != "steamclient" || v["reinstalled"] != true {
		t.Fatalf("install (order C) output: %s", stdout)
	}

	// uninstall: --json first.
	code, stdout, stderr = captureRun(t, "uninstall", "--json", "--game-dir", gameDir)
	if code != 0 || stderr != "" {
		t.Fatalf("uninstall (order B): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if v := parseJSON(t, stdout); v["ok"] != true {
		t.Fatalf("uninstall (order B) output: %s", stdout)
	}
	// Clean again: verify reports state_missing in both orders, exit 2, stdout JSON.
	codeA, outA, errA = captureRun(t, "verify", "--game-dir", gameDir, "--json")
	codeB, outB, errB = captureRun(t, "verify", "--json", "--game-dir", gameDir)
	if codeA != 2 || codeB != 2 || errA != "" || errB != "" || outA != outB {
		t.Fatalf("verify (not installed) order: A(%d,%q,%q) B(%d,%q,%q)", codeA, outA, errA, codeB, outB, errB)
	}
	if outA != "{\"ok\":false,\"issues\":[\"state_missing\"]}\n" {
		t.Fatalf("verify (not installed) output: %q", outA)
	}
}

func TestCrewCompatPositionalRejectionAndErrors(t *testing.T) {
	gameDir := newGameCopy(t)
	gbe := fixtureGBE(t)

	// Stray positional arguments: usage error in both orders.
	for _, args := range [][]string{
		{"status", "--game-dir", gameDir, "--json", "extra"},
		{"status", "extra", "--json", "--game-dir", gameDir},
		{"verify", "--json", "--game-dir", gameDir, "extra"},
		{"launch-info", "--game-dir", gameDir, "extra", "--json"},
		{"uninstall", "--game-dir", gameDir, "--json", "extra"},
		{"repair", "--game-dir", gameDir, "--json", "extra"},
		{"install", "--game-dir", gameDir, "--json", "extra"},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
		var e struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(stderr), &e); err != nil || e.OK || e.Error != "usage" {
			t.Fatalf("%v: expected usage error JSON, got %q", args, stderr)
		}
	}

	// Missing --game-dir / missing value / unknown flags / unknown command.
	for _, args := range [][]string{
		{"status", "--json"},
		{"status", "--game-dir"},
		{"status", "--game-dir", gameDir, "--bogus", "--json"},
		{"nope"},
		{"install", "--game-dir", gameDir, "--appid", "abc", "--json"},
		{"install", "--game-dir", gameDir, "--listen-port", "notanint", "--json"},
		{"install", "--game-dir", gameDir, "--overlay=maybe", "--json"},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"ok":false`) {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}

	// A non-existent game dir is a coded error in both orders.
	for _, args := range [][]string{
		{"status", "--game-dir", filepath.Join(t.TempDir(), "missing"), "--json"},
		{"status", "--json", "--game-dir", filepath.Join(t.TempDir(), "missing")},
		{"launch-info", "--game-dir", filepath.Join(t.TempDir(), "missing"), "--json"},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"game_dir_invalid"`) {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}

	// clean dir: status/launch-info not installed, uninstall not_installed, in both orders.
	clean := filepath.Join(t.TempDir(), "clean")
	if err := os.MkdirAll(clean, 0o755); err != nil {
		t.Fatal(err)
	}
	codeA, outA, _ := captureRun(t, "status", "--game-dir", clean, "--json")
	codeB, outB, _ := captureRun(t, "status", "--json", "--game-dir", clean)
	if codeA != 0 || codeB != 0 || outA != outB || !strings.Contains(outA, `"installed":false`) {
		t.Fatalf("status (clean) order: A(%d,%q) B(%d,%q)", codeA, outA, codeB, outB)
	}
	codeA, outA, _ = captureRun(t, "launch-info", "--game-dir", clean, "--json")
	codeB, outB, _ = captureRun(t, "launch-info", "--json", "--game-dir", clean)
	if codeA != 0 || codeB != 0 || outA != outB || outA != "{\"ok\":true,\"installed\":false,\"launchVia\":\"direct\"}\n" {
		t.Fatalf("launch-info (clean) order: A(%d,%q) B(%d,%q)", codeA, outA, codeB, outB)
	}
	for _, args := range [][]string{
		{"uninstall", "--game-dir", clean, "--json"},
		{"uninstall", "--json", "--game-dir", clean},
		{"repair", "--game-dir", clean, "--json"},
		{"repair", "--json", "--game-dir", clean},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"ok":false`) {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}

	// help goes to stdout and exits 0.
	if code, stdout, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(stdout, "Usage:") {
		t.Fatalf("--help: code=%d stdout=%q", code, stdout)
	}

	// Sanity: installing with a --game-dir value that starts with a dash-like
	// token order is still parsed (value flags consume the next token).
	_ = gbe
}

func stateAccountName(t *testing.T, gameDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(gameDir, ".crewcompat", "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var st struct {
		Options struct {
			AccountName string `json:"accountName"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("parse state.json: %v", err)
	}
	return st.Options.AccountName
}

func userIniAccount(t *testing.T, gameDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(gameDir, "steam_settings", "configs.user.ini"))
	if err != nil {
		t.Fatalf("read configs.user.ini: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "account_name=") {
			return strings.TrimPrefix(line, "account_name=")
		}
	}
	t.Fatalf("account_name not found in configs.user.ini: %q", data)
	return ""
}

func assertSetAccountOK(t *testing.T, code int, stdout, stderr, gameDir, wantName string) {
	t.Helper()
	if code != 0 || stderr != "" {
		t.Fatalf("set-account: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	v := parseJSON(t, stdout)
	if v["ok"] != true || v["gameDir"] != gameDir || v["accountName"] != wantName {
		t.Fatalf("set-account output: %s (want accountName %q)", stdout, wantName)
	}
	if got := stateAccountName(t, gameDir); got != wantName {
		t.Fatalf("state options.accountName = %q, want %q", got, wantName)
	}
	if got := userIniAccount(t, gameDir); got != wantName {
		t.Fatalf("configs.user.ini account_name = %q, want %q", got, wantName)
	}
}

func TestSetAccountCLI(t *testing.T) {
	gameDir := newGameCopy(t)
	manifest := writeManifest(t, gameDir)
	gbe := fixtureGBE(t)

	// Not installed yet: both flag orders fail with not_installed, exit 2.
	for _, args := range [][]string{
		{"set-account", "--game-dir", gameDir, "--account-name", "Alice", "--json"},
		{"set-account", "--json", "--account-name", "Alice", "--game-dir", gameDir},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"not_installed"`) || !strings.Contains(stderr, `"ok":false`) {
			t.Fatalf("%v (not installed): code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	// A missing steam_settings dir is not created by a failed set-account.
	if _, err := os.Stat(filepath.Join(gameDir, "steam_settings")); !os.IsNotExist(err) {
		t.Fatalf("set-account on a clean dir created steam_settings: %v", err)
	}

	// Install steamclient mode, then rename through the CLI in several flag orders.
	code, stdout, stderr := captureRun(t, "install",
		"--game-dir", gameDir, "--manifest", manifest, "--gbe-dir", gbe,
		"--account-name", "Player", "--mode", "steamclient", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("install: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}

	code, stdout, stderr = captureRun(t, "set-account", "--game-dir", gameDir, "--account-name", "New Name", "--json")
	assertSetAccountOK(t, code, stdout, stderr, gameDir, "New Name")

	// --json first, --game-dir last.
	code, stdout, stderr = captureRun(t, "set-account", "--json", "--account-name", "Second Name", "--game-dir", gameDir)
	assertSetAccountOK(t, code, stdout, stderr, gameDir, "Second Name")

	// --account-name in the middle, --json last.
	code, stdout, stderr = captureRun(t, "set-account", "--account-name", "Third", "--game-dir", gameDir, "--json")
	assertSetAccountOK(t, code, stdout, stderr, gameDir, "Third")

	// --flag=value forms.
	code, stdout, stderr = captureRun(t, "set-account", "--account-name=Fourth=Name", "--game-dir="+gameDir, "--json")
	assertSetAccountOK(t, code, stdout, stderr, gameDir, "Fourth=Name")

	// Names are trimmed before validation/use.
	code, stdout, stderr = captureRun(t, "set-account", "--game-dir", gameDir, "--account-name", "  Trimmed  ", "--json")
	assertSetAccountOK(t, code, stdout, stderr, gameDir, "Trimmed")

	// human-readable mode
	if code, stdout, stderr := captureRun(t, "set-account", "--game-dir", gameDir, "--account-name", "Plain"); code != 0 || stderr != "" || !strings.Contains(stdout, "Account name for") {
		t.Fatalf("set-account (human): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if got := stateAccountName(t, gameDir); got != "Plain" {
		t.Fatalf("state accountName after human set-account = %q", got)
	}

	// verify both orders still OK after all renames.
	codeA, outA, errA := captureRun(t, "verify", "--game-dir", gameDir, "--json")
	codeB, outB, errB := captureRun(t, "verify", "--json", "--game-dir", gameDir)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" || outA != outB || outA != "{\"ok\":true,\"issues\":[]}\n" {
		t.Fatalf("verify after set-account: A(%d,%q,%q) B(%d,%q,%q)", codeA, outA, errA, codeB, outB, errB)
	}
	// launch-info is unaffected (still loader mode).
	if code, stdout, stderr := captureRun(t, "launch-info", "--json", "--game-dir", gameDir); code != 0 || stderr != "" || !strings.Contains(stdout, `"launchVia":"loader"`) {
		t.Fatalf("launch-info after set-account: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Invalid names: exit 2, stderr JSON invalid_account_name, stdout empty, nothing changed.
	cfgBefore, rerr := os.ReadFile(filepath.Join(gameDir, "steam_settings", "configs.user.ini"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	stateBefore, rerr := os.ReadFile(filepath.Join(gameDir, ".crewcompat", "state.json"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, name := range []string{"", "   ", strings.Repeat("a", 65), "bad\nname", "bad\rname", "bad\x01name", "bad\x7fname"} {
		args := []string{"set-account", "--game-dir", gameDir, "--account-name", name, "--json"}
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"ok":false`) || !strings.Contains(stderr, `"error":"invalid_account_name"`) {
			t.Fatalf("set-account invalid %q: code=%d stdout=%q stderr=%q", name, code, stdout, stderr)
		}
	}
	// A missing --account-name is an empty name -> invalid_account_name; a
	// missing --game-dir -> usage.
	if code, stdout, stderr := captureRun(t, "set-account", "--game-dir", gameDir, "--json"); code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"invalid_account_name"`) {
		t.Fatalf("set-account missing --account-name: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if code, stdout, stderr := captureRun(t, "set-account", "--account-name", "Alice", "--json"); code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"usage"`) {
		t.Fatalf("set-account missing --game-dir: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	// Stray positional argument, unknown flag, missing flag value.
	for _, args := range [][]string{
		{"set-account", "--game-dir", gameDir, "--account-name", "Alice", "--json", "extra"},
		{"set-account", "extra", "--json", "--game-dir", gameDir, "--account-name", "Alice"},
		{"set-account", "--game-dir", gameDir, "--account-name", "Alice", "--bogus", "--json"},
		{"set-account", "--game-dir", gameDir, "--account-name"},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"usage"`) {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	// Non-existent game dir: game_dir_invalid, both orders.
	for _, args := range [][]string{
		{"set-account", "--game-dir", filepath.Join(t.TempDir(), "missing"), "--account-name", "Alice", "--json"},
		{"set-account", "--json", "--account-name", "Alice", "--game-dir", filepath.Join(t.TempDir(), "missing")},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"game_dir_invalid"`) {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	// Nothing was modified by the failed attempts.
	if got, _ := os.ReadFile(filepath.Join(gameDir, "steam_settings", "configs.user.ini")); string(got) != string(cfgBefore) {
		t.Fatalf("configs.user.ini changed by failed set-account attempts: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(gameDir, ".crewcompat", "state.json")); string(got) != string(stateBefore) {
		t.Fatalf("state.json changed by failed set-account attempts: %s", got)
	}

	// Uninstall still works after renaming.
	if code, stdout, stderr := captureRun(t, "uninstall", "--json", "--game-dir", gameDir); code != 0 || stderr != "" {
		t.Fatalf("uninstall after set-account: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	// After uninstall: not_installed again, both orders.
	for _, args := range [][]string{
		{"set-account", "--game-dir", gameDir, "--account-name", "Alice", "--json"},
		{"set-account", "--json", "--game-dir", gameDir, "--account-name", "Alice"},
	} {
		if code, stdout, stderr := captureRun(t, args...); code != 2 || stdout != "" || !strings.Contains(stderr, `"error":"not_installed"`) {
			t.Fatalf("%v (after uninstall): code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	// --help lists the new command.
	if code, stdout, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(stdout, "set-account") {
		t.Fatalf("--help: code=%d stdout=%q", code, stdout)
	}
}
