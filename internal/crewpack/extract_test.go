package crewpack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractExistingDestAndReplace(t *testing.T) {
	gameDirA := fixtureGameDir(t)
	zipA, m := buildFixtureZip(t)

	// Second pack: modified fixture (one file changed, one added, one removed).
	gameDirB := filepath.Join(t.TempDir(), "game-b")
	copyTree(t, gameDirA, gameDirB)
	if err := os.WriteFile(filepath.Join(gameDirB, "content", "readme.txt"), []byte("rewritten content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDirB, "content", "new.txt"), []byte("new file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(gameDirB, "DemoGame", "Content", "Config", "engine.ini")); err != nil {
		t.Fatal(err)
	}
	zipB, mB, _ := mustBuild(t, baseOpts(), gameDirB)
	if mB.GameID != m.GameID {
		t.Fatal("unexpected manifest")
	}

	parent := t.TempDir()
	dest := filepath.Join(parent, "lib", "demo-game")
	if _, err := ExtractArchive(zipA, dest, Limits{}, false); err != nil {
		t.Fatalf("first extract: %v", err)
	}
	// Snapshot of A inside dest.
	before := snapshotFiles(t, dest)

	// Without replace the existing destination must not be touched.
	_, err := ExtractArchive(zipB, dest, Limits{}, false)
	if err == nil || errorCode(err) != CodeDestExists {
		t.Fatalf("extract over existing dest: got %v, want dest_exists", err)
	}
	mustEqualSnapshots(t, before, snapshotFiles(t, dest), "dest after refused extract")

	// With replace the new pack wins completely.
	if _, err := ExtractArchive(zipB, dest, Limits{}, true); err != nil {
		t.Fatalf("extract with replace: %v", err)
	}
	wantB := snapshotFiles(t, gameDirB)
	gotB := snapshotFiles(t, filepath.Join(dest, "game"))
	mustEqualSnapshots(t, wantB, gotB, "dest after replace")
	if _, err := os.Stat(filepath.Join(dest, "game", "DemoGame", "Content", "Config", "engine.ini")); !os.IsNotExist(err) {
		t.Error("stale file from the replaced pack still exists")
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".partial-") || strings.Contains(e.Name(), ".old-") {
			t.Errorf("leftover temp/old entry in parent: %s", e.Name())
		}
	}

	// ExtractWithManifest also supports replace.
	if _, err := ExtractWithManifest(zipA, dest, Limits{}, true); err != nil {
		t.Fatalf("ExtractWithManifest replace: %v", err)
	}
	mustEqualSnapshots(t, snapshotFiles(t, gameDirA), snapshotFiles(t, filepath.Join(dest, "game")), "dest after strict replace")
}

func TestExtractReplacingExistingFile(t *testing.T) {
	zipA, _ := buildFixtureZip(t)
	parent := t.TempDir()
	dest := filepath.Join(parent, "dest")
	if err := os.WriteFile(dest, []byte("i am a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractArchive(zipA, dest, Limits{}, false); err == nil || errorCode(err) != CodeDestExists {
		t.Fatalf("dest is a file: got %v, want dest_exists", err)
	}
	st, err := os.Stat(dest)
	if err != nil || st.IsDir() {
		t.Fatalf("refused extraction modified the destination file: %v", err)
	}
	if _, err := ExtractArchive(zipA, dest, Limits{}, true); err != nil {
		t.Fatalf("replace existing file with directory: %v", err)
	}
	st, err = os.Stat(filepath.Join(dest, "crewpack.json"))
	if err != nil || st.IsDir() {
		t.Fatalf("extracted manifest missing: %v", err)
	}
}

func TestExtractCreatesParentDirectories(t *testing.T) {
	zipA, _ := buildFixtureZip(t)
	dest := filepath.Join(t.TempDir(), "a", "b", "c", "demo")
	if _, err := ExtractArchive(zipA, dest, Limits{}, false); err != nil {
		t.Fatalf("extract into new nested parent: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "crewpack.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
}

func TestExtractZipSlipWritesNothingOutside(t *testing.T) {
	base, _ := buildFixtureZip(t)
	malicious := repackZip(t, base, func(e []zipSpec) []zipSpec {
		return append(e,
			zipSpec{Name: "../escape.txt", Body: []byte("pwned")},
			zipSpec{Name: "game/../../escape2.txt", Body: []byte("pwned")},
		)
	})
	root := t.TempDir()
	parent := filepath.Join(root, "lib")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "demo")
	_, err := ExtractArchive(malicious, dest, Limits{}, false)
	if err == nil || errorCode(err) != CodeUnsafePath {
		t.Fatalf("zip slip: got %v, want unsafe_path", err)
	}
	// Nothing created anywhere: not in parent, not in root.
	for _, p := range []string{dest, filepath.Join(parent, "escape.txt"), filepath.Join(root, "escape.txt"), filepath.Join(root, "escape2.txt")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("zip slip created %s", p)
		}
	}
	entries, _ := os.ReadDir(parent)
	if len(entries) != 0 {
		t.Errorf("failed extraction left entries in parent: %v", entries)
	}
	// With replace on an existing dest, the old destination must survive a
	// failed extraction untouched.
	goodParent := t.TempDir()
	goodDest := filepath.Join(goodParent, "demo")
	if _, err := ExtractArchive(base, goodDest, Limits{}, false); err != nil {
		t.Fatal(err)
	}
	before := snapshotFiles(t, goodDest)
	if _, err := ExtractArchive(malicious, goodDest, Limits{}, true); err == nil {
		t.Fatal("malicious archive accepted with replace=true")
	}
	mustEqualSnapshots(t, before, snapshotFiles(t, goodDest), "dest after failed replace")
	entries, _ = os.ReadDir(goodParent)
	if len(entries) != 1 || entries[0].Name() != "demo" {
		t.Errorf("failed replace left extra entries: %v", entries)
	}
}

func TestExtractRejectsSymlinkWithoutFollowing(t *testing.T) {
	base, _ := buildFixtureZip(t)
	malicious := repackZip(t, base, func(e []zipSpec) []zipSpec {
		return append(e, zipSpec{
			Name: "game/link.dll", Body: []byte("../../outside.txt"), Method: 0,
			SetMode: true, Mode: os.ModeSymlink | 0o777,
		})
	})
	parent := t.TempDir()
	dest := filepath.Join(parent, "demo")
	_, err := ExtractWithManifest(malicious, dest, Limits{}, false)
	if err == nil || errorCode(err) != CodeUnsupportedEntry {
		t.Fatalf("symlink entry: got %v, want unsupported_entry", err)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Errorf("symlink archive created destination %s", dest)
	}
	if _, err := os.Lstat(filepath.Join(parent, "outside.txt")); !os.IsNotExist(err) {
		t.Error("symlink target was created outside the destination")
	}
}

func TestExtractRequiresDestination(t *testing.T) {
	zipA, _ := buildFixtureZip(t)
	if _, err := ExtractArchive(zipA, "", Limits{}, false); err == nil || errorCode(err) != CodeInvalidArgument {
		t.Fatalf("empty dest: got %v, want invalid_argument", err)
	}
	if _, err := ExtractArchive(filepath.Join(t.TempDir(), "missing.zip"), filepath.Join(t.TempDir(), "d"), Limits{}, false); err == nil {
		t.Fatal("missing archive accepted")
	}
}

func TestExtractLimitsEnforced(t *testing.T) {
	zipA, _ := buildFixtureZip(t)
	parent := t.TempDir()
	dest := filepath.Join(parent, "demo")
	if _, err := ExtractArchive(zipA, dest, Limits{MaxTotalBytes: 100}, false); err == nil || errorCode(err) != CodeLimitExceeded {
		t.Fatalf("extract with tiny total limit: got %v, want limit_exceeded", err)
	}
	entries, _ := os.ReadDir(parent)
	if len(entries) != 0 {
		t.Errorf("failed extraction left entries behind: %v", entries)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("destination exists after failed extraction")
	}
}
