package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureRun runs the CLI in-process while capturing stdout/stderr.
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

func parseOutput(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(stdout), &v); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, stdout)
	}
	return v
}

func TestCrewpackCLIAcceptsFlagsBeforeAndAfterPositional(t *testing.T) {
	fixtureGame := filepath.Join("..", "..", "testdata", "crewpack", "sample-game")
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "demo.crewpack.zip")

	// build: flags in reverse order + a --arg value that starts with '-' (must
	// be consumed as the value of --arg, not parsed as a flag).
	code, stdout, stderr := captureRun(t,
		"build",
		"--out", zipPath,
		"--arg", "-windowed",
		"--exe", "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
		"--appid", "4824220",
		"--mode", "prepared",
		"--version", "1.0.0",
		"--title", "Demo Game",
		"--id", "demo-game",
		"--game-dir", fixtureGame,
		"--notes", "cli arg order",
		"--gbe-release", "2026_09_27",
	)
	if code != 0 || stderr != "" {
		t.Fatalf("build (reversed flags): code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	buildOut := parseOutput(t, stdout)
	if buildOut["ok"] != true || buildOut["archive"] != zipPath || buildOut["fileCount"] != float64(5) {
		t.Fatalf("unexpected build output: %s", stdout)
	}
	if _, err := os.Stat(zipPath + ".sha256"); err != nil {
		t.Fatalf("checksum sidecar missing: %v", err)
	}

	// inspect: flags after / before the positional <zip>, plus a JSON-manifest
	// content check via encoding/json.
	codeA, outA, errA := captureRun(t, "inspect", zipPath, "--json")
	codeB, outB, errB := captureRun(t, "inspect", "--json", zipPath)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" {
		t.Fatalf("inspect order: codeA=%d codeB=%d errA=%q errB=%q", codeA, codeB, errA, errB)
	}
	if outA != outB {
		t.Fatalf("inspect output differs by flag order:\n%s\n%s", outA, outB)
	}
	inspected := parseOutput(t, outA)
	if inspected["archiveSha256"] == "" || inspected["manifest"] == nil {
		t.Fatalf("inspect output missing fields: %s", outA)
	}
	argv := strings.SplitN(strings.SplitN(outA, `"args":[`, 2)[1], "]", 2)[0]
	if !strings.Contains(argv, `"-windowed"`) {
		t.Fatalf("manifest args missing -windowed: %s", argv)
	}
	// inspect without --json: pretty-printed JSON.
	code, pretty, stderr := captureRun(t, "inspect", zipPath)
	if code != 0 || stderr != "" || !strings.HasPrefix(pretty, "{\n  ") {
		t.Fatalf("inspect (pretty): code=%d stderr=%q stdout=%q", code, stderr, pretty)
	}
	// `--` also ends flag parsing.
	if code, _, stderr := captureRun(t, "inspect", "--json", "--", zipPath); code != 0 || stderr != "" {
		t.Fatalf("inspect with --: code=%d stderr=%q", code, stderr)
	}

	// verify: both orders.
	codeA, outA, errA = captureRun(t, "verify", zipPath, "--json")
	codeB, outB, errB = captureRun(t, "verify", "--json", zipPath)
	if codeA != 0 || codeB != 0 || errA != "" || errB != "" || outA != outB {
		t.Fatalf("verify order mismatch: codeA=%d codeB=%d errA=%q errB=%q\na=%s\nb=%s", codeA, codeB, errA, errB, outA, outB)
	}
	if v := parseOutput(t, outA); v["ok"] != true || v["manifest"] == nil {
		t.Fatalf("unexpected verify output: %s", outA)
	}

	// extract: positional first, JSON before, dest in the middle, replace with
	// mixed order. Each destination must contain crewpack.json + game/.
	extractCases := [][]string{
		{"extract", zipPath, "--dest", filepath.Join(tmp, "out1"), "--json"},
		{"extract", "--dest", filepath.Join(tmp, "out2"), "--json", zipPath},
		{"extract", zipPath, "--json", "--dest", filepath.Join(tmp, "out3")},
	}
	for i, args := range extractCases {
		dest := filepath.Join(tmp, "out"+string(rune('1'+i)))
		code, stdout, stderr := captureRun(t, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("extract %v: code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
		}
		if v := parseOutput(t, stdout); v["ok"] != true || v["dest"] != dest {
			t.Fatalf("extract output: %s", stdout)
		}
		if _, err := os.Stat(filepath.Join(dest, "crewpack.json")); err != nil {
			t.Fatalf("extract %v: crewpack.json missing: %v", args, err)
		}
		if _, err := os.Stat(filepath.Join(dest, "game", "steam_api64.dll")); err != nil {
			t.Fatalf("extract %v: game file missing: %v", args, err)
		}
	}
	// replace: positional first and flags first.
	for _, args := range [][]string{
		{"extract", zipPath, "--replace", "--dest", filepath.Join(tmp, "out1"), "--json"},
		{"extract", "--replace", "--dest", filepath.Join(tmp, "out2"), "--json", zipPath},
	} {
		if code, stdout, stderr := captureRun(t, args...); code != 0 || stderr != "" {
			t.Fatalf("extract replace %v: code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
		}
	}
	// existing dest without --replace: dest_exists in both orders.
	for _, args := range [][]string{
		{"extract", zipPath, "--dest", filepath.Join(tmp, "out1"), "--json"},
		{"extract", "--dest", filepath.Join(tmp, "out1"), "--json", zipPath},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" {
			t.Fatalf("extract over existing %v: code=%d stdout=%q", args, code, stdout)
		}
		var e struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(stderr), &e); err != nil || e.OK || e.Error != "dest_exists" {
			t.Fatalf("extract over existing %v: stderr=%q", args, stderr)
		}
	}
}

func TestCrewpackCLIErrorsBothOrders(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(bad, []byte("this is not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "never")
	cases := [][]string{
		{"verify", bad, "--json"},
		{"verify", "--json", bad},
		{"inspect", bad, "--json"},
		{"inspect", "--json", bad},
		{"extract", bad, "--dest", dest, "--json"},
		{"extract", "--dest", dest, "--json", bad},
	}
	for _, args := range cases {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
		var e struct {
			OK      bool   `json:"ok"`
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(stderr), &e); err != nil {
			t.Fatalf("%v: stderr is not JSON: %q", args, stderr)
		}
		if e.OK || e.Error != "invalid_archive" || e.Message == "" {
			t.Fatalf("%v: unexpected error JSON: %s", args, stderr)
		}
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("failed extract created destination %s", dest)
	}

	// Stray positional arguments and unknown flags are usage errors regardless
	// of where they appear.
	goodZip := filepath.Join(t.TempDir(), "good.zip")
	if err := os.WriteFile(goodZip, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"inspect", goodZip, "extra", "--json"},
		{"inspect", "extra", "--json", goodZip},
		{"inspect", "--bogus", goodZip},
		{"verify", "--json"},
		{"extract", goodZip, "--json"},
		{"build", "--json"},
		{"nope"},
	} {
		code, stdout, stderr := captureRun(t, args...)
		if code != 2 || stdout != "" {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
		if !strings.Contains(stderr, `"error":"usage"`) {
			t.Fatalf("%v: expected usage error JSON, got %q", args, stderr)
		}
	}
	if code, stdout, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(stdout, "Usage:") {
		t.Fatalf("--help: code=%d stdout=%q", code, stdout)
	}
}
