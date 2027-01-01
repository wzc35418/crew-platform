package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

const (
	fixtureGameRel    = "../../testdata/crewpack/sample-game"
	fixtureGBERel     = "../../testdata/gbe/fixture-gbe-2026_09_27"
	fixtureExe        = "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe"
	fixtureAppID      = 4824220
	fixtureGameID     = "demo-game"
	fixtureGBERelease = "2026_09_27"
)

func fixtureGameDir(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(fixtureGameRel)
	if err != nil {
		t.Fatalf("abs fixture game: %v", err)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatalf("fixture game directory %s missing: %v", p, err)
	}
	return p
}

func fixtureGBEDir(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(fixtureGBERel)
	if err != nil {
		t.Fatalf("abs fixture gbe: %v", err)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatalf("fixture GBE directory %s missing: %v", p, err)
	}
	return p
}

// copyDirTest copies a directory tree (regular files and directories only).
func copyDirTest(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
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
		t.Fatalf("copyDir(%s -> %s): %v", src, dst, err)
	}
}

// newGame copies the sample game fixture into a fresh temp directory.
func newGame(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "game")
	copyDirTest(t, fixtureGameDir(t), dir)
	return dir
}

// newGBECopy copies the GBE fixture into a fresh temp directory.
func newGBECopy(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "gbe")
	copyDirTest(t, fixtureGBEDir(t), dir)
	return dir
}

func snapshotGame(t *testing.T, dir string) (map[string]string, []string) {
	t.Helper()
	files, dirs, err := snapshotTree(dir)
	if err != nil {
		t.Fatalf("snapshotTree(%s): %v", dir, err)
	}
	return files, dirs
}

func assertGameUnchanged(t *testing.T, dir string, wantFiles map[string]string, wantDirs []string, label string) {
	t.Helper()
	gotFiles, gotDirs := snapshotGame(t, dir)
	if len(wantFiles) != len(gotFiles) {
		t.Fatalf("%s: file count changed: want %d (%v), got %d (%v)", label, len(wantFiles), keysOf(wantFiles), len(gotFiles), keysOf(gotFiles))
	}
	for k, v := range wantFiles {
		if gotFiles[k] != v {
			t.Fatalf("%s: file %q differs: want %s, got %s", label, k, v, gotFiles[k])
		}
	}
	if len(wantDirs) != len(gotDirs) {
		t.Fatalf("%s: directory list changed:\nwant %v\ngot  %v", label, wantDirs, gotDirs)
	}
	for i := range wantDirs {
		if wantDirs[i] != gotDirs[i] {
			t.Fatalf("%s: directory list changed:\nwant %v\ngot  %v", label, wantDirs, gotDirs)
		}
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func writeManifest(t *testing.T, gameDir string, mutate func(*crewpack.BuildOptions)) string {
	t.Helper()
	opts := crewpack.BuildOptions{
		GameID:     fixtureGameID,
		Title:      "Demo Game",
		Version:    "1.0.0",
		Mode:       crewpack.ModePrepared,
		AppID:      "4824220",
		Executable: fixtureExe,
		WorkingDir: ".",
		GbeRelease: fixtureGBERelease,
		Generator:  "crewpack/0.1.0",
		CreatedAt:  "2026-12-30T00:00:00Z",
	}
	if mutate != nil {
		mutate(&opts)
	}
	m, err := crewpack.ManifestFromDir(gameDir, opts)
	if err != nil {
		t.Fatalf("ManifestFromDir: %v", err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	p := filepath.Join(t.TempDir(), "crewpack.json")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return p
}

func baseInstall(t *testing.T, gameDir, gbeDir string, mutate func(*InstallOptions)) InstallOptions {
	t.Helper()
	o := InstallOptions{
		GameDir:      gameDir,
		ManifestPath: writeManifest(t, gameDir, nil),
		Overlay:      true,
		Mode:         ModeAuto,
		GBEDir:       gbeDir,
	}
	if mutate != nil {
		mutate(&o)
	}
	return o
}

func mustInstall(t *testing.T, opts InstallOptions) *InstallResult {
	t.Helper()
	res, err := Install(opts)
	if err != nil {
		t.Fatalf("Install(%+v) failed: %v", opts, err)
	}
	return res
}

func mustVerifyOK(t *testing.T, gameDir string) *VerifyReport {
	t.Helper()
	rep, err := Verify(gameDir)
	if err != nil {
		t.Fatalf("Verify(%s): %v", gameDir, err)
	}
	if !rep.OK || !rep.Installed || len(rep.Issues) != 0 {
		t.Fatalf("Verify(%s) not OK: installed=%v issues=%v", gameDir, rep.Installed, rep.Issues)
	}
	return rep
}

func verifyIssues(t *testing.T, gameDir string) []string {
	t.Helper()
	rep, err := Verify(gameDir)
	if err != nil {
		t.Fatalf("Verify(%s): %v", gameDir, err)
	}
	return rep.Issues
}

func hasIssuePrefix(issues []string, prefix string) bool {
	for _, s := range issues {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func findIssue(issues []string, substr string) bool {
	for _, s := range issues {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

func mustUninstall(t *testing.T, gameDir string) *UninstallResult {
	t.Helper()
	res, err := Uninstall(gameDir)
	if err != nil {
		t.Fatalf("Uninstall(%s) failed: %v", gameDir, err)
	}
	return res
}

func mustRepair(t *testing.T, gameDir string, gbeDir string) *RepairResult {
	t.Helper()
	res, err := Repair(RepairOptions{GameDir: gameDir, GBEDir: gbeDir})
	if err != nil {
		t.Fatalf("Repair(%s) failed: %v", gameDir, err)
	}
	return res
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	return string(mustReadFile(t, path))
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Fatalf("%s exists but should not", path)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s does not exist: %v", path, err)
	}
}

func mustEqual(t *testing.T, got, want, label string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s:\n got: %q\nwant: %q", label, got, want)
	}
}

func mustEqualBytes(t *testing.T, got, want []byte, label string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: content differs", label)
	}
}

func readJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	data := mustReadFile(t, path)
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
}

func readState(t *testing.T, gameDir string) *State {
	t.Helper()
	st, err := readStateFile(gameDir)
	if err != nil {
		t.Fatalf("readStateFile: %v", err)
	}
	return st
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	return CodeOf(err)
}

func wantErrCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %q, got nil", code)
	}
	if got := CodeOf(err); got != code {
		t.Fatalf("error code = %q, want %q (err=%v)", got, code, err)
	}
}
