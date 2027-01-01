package crewpack

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
)

const fixtureGameRel = "../../testdata/crewpack/sample-game"

func fixtureGameDir(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(fixtureGameRel)
	if err != nil {
		t.Fatalf("abs fixture path: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		t.Fatalf("fixture game directory %s is missing: %v", p, err)
	}
	return p
}

func baseOpts() BuildOptions {
	return BuildOptions{
		GameID:     "demo-game",
		Title:      "Demo Game",
		Version:    "1.0.0",
		Mode:       ModePrepared,
		AppID:      "4824220",
		Executable: "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
		WorkingDir: ".",
		Notes:      "synthetic fixture",
		GbeRelease: "2026_09_27",
		CreatedAt:  "2026-12-30T00:00:00Z",
	}
}

func mustBuild(t *testing.T, opts BuildOptions, gameDir string) (zipPath string, manifest *Manifest, sha string) {
	t.Helper()
	zipPath = filepath.Join(t.TempDir(), "demo.crewpack.zip")
	sha, manifest, err := Build(opts, gameDir, zipPath)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(sha) != 64 {
		t.Fatalf("Build returned archive sha %q, want 64 hex chars", sha)
	}
	return zipPath, manifest, sha
}

func buildFixtureZip(t *testing.T) (string, *Manifest) {
	t.Helper()
	zipPath, m, _ := mustBuild(t, baseOpts(), fixtureGameDir(t))
	return zipPath, m
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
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
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copyTree(%s -> %s): %v", src, dst, err)
	}
}

// snapshotFiles returns rel(slash) -> "size:sha256" for every regular file.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = strconv.FormatInt(int64(len(data)), 10) + ":" + sha256Hex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	return out
}

func mustEqualSnapshots(t *testing.T, want, got map[string]string, label string) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("%s: file count differs: want %d, got %d\nwant=%v\ngot=%v", label, len(want), len(got), sortedKeys(want), sortedKeys(got))
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: file %q differs: want %s, got %s", label, k, v, got[k])
		}
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// zipSpec describes one entry for the dynamic zip generator used by tests.
type zipSpec struct {
	Name    string
	Body    []byte
	Method  uint16
	Mode    os.FileMode
	SetMode bool
	Flags   uint16
}

func writeZip(t *testing.T, path string, entries []zipSpec) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip %s: %v", path, err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.Name, Method: e.Method, Modified: fixedZipTime, Flags: e.Flags}
		if h.Method == 0 {
			h.Method = zip.Deflate
		}
		if e.SetMode {
			h.SetMode(e.Mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", e.Name, err)
		}
		if len(e.Body) > 0 {
			if _, err := w.Write(e.Body); err != nil {
				t.Fatalf("write zip entry %q: %v", e.Name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}
}

func readZipEntries(t *testing.T, path string) []zipSpec {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip %s: %v", path, err)
	}
	defer zr.Close()
	out := make([]zipSpec, 0, len(zr.File))
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open entry %q: %v", zf.Name, err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read entry %q: %v", zf.Name, err)
		}
		spec := zipSpec{Name: zf.Name, Body: body, Method: zf.Method, Flags: zf.Flags &^ 0x8}
		if m := zf.Mode(); m != 0 && (m&os.ModeType) != 0 {
			spec.Mode = m
			spec.SetMode = true
		}
		out = append(out, spec)
	}
	return out
}

// repackZip rewrites a zip through the dynamic generator, letting fn change
// the entry list.
func repackZip(t *testing.T, srcZip string, fn func([]zipSpec) []zipSpec) string {
	t.Helper()
	entries := readZipEntries(t, srcZip)
	if fn != nil {
		entries = fn(entries)
	}
	out := filepath.Join(t.TempDir(), "repacked.zip")
	writeZip(t, out, entries)
	return out
}

// mutateManifestEntry decodes crewpack.json inside entries, applies fn, and
// writes it back (indented, LF).
func mutateManifestEntry(t *testing.T, entries []zipSpec, fn func(*Manifest)) []zipSpec {
	t.Helper()
	for i := range entries {
		if entries[i].Name != manifestEntryName {
			continue
		}
		var m Manifest
		if err := json.Unmarshal(entries[i].Body, &m); err != nil {
			t.Fatalf("unmarshal manifest in zip: %v", err)
		}
		fn(&m)
		data, err := json.MarshalIndent(&m, "", "  ")
		if err != nil {
			t.Fatalf("marshal manifest: %v", err)
		}
		entries[i].Body = append(data, '\n')
		return entries
	}
	t.Fatalf("manifest entry not found in zip")
	return nil
}

func simpleManifest() *Manifest {
	return &Manifest{
		FormatVersion: FormatVersion,
		GameID:        "demo-game",
		Title:         "Demo Game",
		Version:       "1.0.0",
		Mode:          ModePrepared,
		Platform:      PlatformWin64,
		SteamAppID:    4824220,
		Launch:        Launch{Executable: "game.exe", WorkingDir: ".", Args: []string{}},
		Compatibility: Compatibility{Type: CompatTypeGBE, Installed: true, GbeRelease: "2026_09_27"},
		Files:         []FileEntry{{Path: "game/game.exe", Size: 3, SHA256: sha256Hex([]byte("exe"))}},
		CreatedAt:     "2026-12-30T00:00:00Z",
		Generator:     DefaultGenerator,
	}
}

func errorCode(err error) string {
	return CodeOf(err)
}
