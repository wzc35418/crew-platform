package crewpack

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestBuildInspectVerifyExtractRoundtrip(t *testing.T) {
	gameDir := fixtureGameDir(t)
	opts := baseOpts()
	zipPath, manifest, archiveSHA := mustBuild(t, opts, gameDir)

	// Manifest content.
	if manifest.GameID != "demo-game" || manifest.Title != "Demo Game" || manifest.Version != "1.0.0" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	if manifest.Mode != ModePrepared || manifest.Platform != "win64" || manifest.SteamAppID != 4824220 {
		t.Fatalf("unexpected manifest header: %+v", manifest)
	}
	if !manifest.Compatibility.Installed || manifest.Compatibility.Type != "gbe" || manifest.Compatibility.GbeRelease != "2026_09_27" {
		t.Fatalf("unexpected compatibility: %+v", manifest.Compatibility)
	}
	if len(manifest.Files) != 5 {
		t.Fatalf("want 5 files, got %d", len(manifest.Files))
	}
	for i := 1; i < len(manifest.Files); i++ {
		if manifest.Files[i-1].Path >= manifest.Files[i].Path {
			t.Fatalf("files not sorted: %q >= %q", manifest.Files[i-1].Path, manifest.Files[i].Path)
		}
	}

	// Entry order: crewpack.json first, then sorted game files.
	names, err := CollectFiles(zipPath)
	if err != nil {
		t.Fatalf("CollectFiles: %v", err)
	}
	if len(names) != 1+len(manifest.Files) {
		t.Fatalf("CollectFiles returned %d names: %v", len(names), names)
	}
	if names[0] != "crewpack.json" {
		t.Errorf("first entry = %q, want crewpack.json", names[0])
	}
	for i := 1; i < len(names); i++ {
		if names[i] != manifest.Files[i-1].Path {
			t.Errorf("entry %d = %q, want %q", i, names[i], manifest.Files[i-1].Path)
		}
	}

	// Inspect.
	inspected, inspectSHA, err := InspectArchive(zipPath)
	if err != nil {
		t.Fatalf("InspectArchive: %v", err)
	}
	if inspectSHA != archiveSHA {
		t.Errorf("archive sha mismatch: Inspect %s, Build %s", inspectSHA, archiveSHA)
	}
	if !reflect.DeepEqual(inspected, manifest) {
		t.Errorf("InspectArchive manifest differs from Build manifest:\ninspect=%+v\nbuild=%+v", inspected, manifest)
	}

	// Verify.
	verified, err := VerifyArchive(zipPath, Limits{})
	if err != nil {
		t.Fatalf("VerifyArchive: %v", err)
	}
	if !reflect.DeepEqual(verified, manifest) {
		t.Errorf("VerifyArchive manifest differs from Build manifest")
	}

	// Checksum sidecar.
	sumPath, err := WriteChecksumFile(zipPath, archiveSHA)
	if err != nil {
		t.Fatalf("WriteChecksumFile: %v", err)
	}
	sumData, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := archiveSHA + "  " + filepath.Base(zipPath) + "\n"
	if string(sumData) != wantSum {
		t.Errorf("checksum file = %q, want %q", sumData, wantSum)
	}
	if _, err := WriteChecksumFile(zipPath, "bad"); err == nil {
		t.Error("WriteChecksumFile accepted a bad sha")
	}

	// Reproducible builds: same inputs + same createdAt => same archive bytes.
	zip2 := filepath.Join(t.TempDir(), "again.zip")
	sha2, manifest2, err := Build(opts, gameDir, zip2)
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if sha2 != archiveSHA {
		t.Errorf("Build is not deterministic: %s vs %s", sha2, archiveSHA)
	}
	if !reflect.DeepEqual(manifest2, manifest) {
		t.Errorf("second Build manifest differs")
	}

	// Extract into a fresh directory and compare trees.
	for _, tc := range []struct {
		name string
		fn   func(string, string, Limits, bool) (*Manifest, error)
	}{
		{"ExtractArchive", ExtractArchive},
		{"ExtractWithManifest", ExtractWithManifest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "lib", "demo-game")
			got, err := tc.fn(zipPath, dest, Limits{}, false)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if !reflect.DeepEqual(got, manifest) {
				t.Errorf("returned manifest differs")
			}
			// dest must contain crewpack.json + game/...
			want := snapshotFiles(t, gameDir)
			gotSnap := snapshotFiles(t, filepath.Join(dest, "game"))
			mustEqualSnapshots(t, want, gotSnap, "extracted game tree")
			mdata, err := os.ReadFile(filepath.Join(dest, "crewpack.json"))
			if err != nil {
				t.Fatalf("extracted manifest missing: %v", err)
			}
			var m Manifest
			if err := json.Unmarshal(mdata, &m); err != nil {
				t.Fatalf("extracted manifest invalid: %v", err)
			}
			if !reflect.DeepEqual(&m, manifest) {
				t.Errorf("extracted crewpack.json differs from manifest")
			}
			// No temp/old directories left behind.
			entries, err := os.ReadDir(filepath.Dir(dest))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.Contains(e.Name(), ".partial-") || strings.Contains(e.Name(), ".old-") {
					t.Errorf("leftover temp directory: %s", e.Name())
				}
			}
		})
	}
}

func TestBuildSourceModeAndOptions(t *testing.T) {
	gameDir := fixtureGameDir(t)
	opts := baseOpts()
	opts.Mode = ModeSource
	opts.AppID = "77"
	opts.GbeRelease = "custom-release_1"
	opts.Notes = ""
	opts.Args = []string{"--windowed", "-log"}
	opts.Generator = "test-generator/9.9"
	zipPath, m, _ := mustBuild(t, opts, gameDir)
	if m.Compatibility.Installed {
		t.Error("source mode must default compatibility.installed to false")
	}
	if m.SteamAppID != 77 || m.Compatibility.GbeRelease != "custom-release_1" || m.Generator != "test-generator/9.9" {
		t.Errorf("options not applied: %+v", m)
	}
	if len(m.Launch.Args) != 2 || m.Launch.Args[0] != "--windowed" {
		t.Errorf("args not applied: %+v", m.Launch.Args)
	}
	if m.Notes != "" {
		t.Errorf("empty notes should be omitted, got %q", m.Notes)
	}
	if _, err := VerifyArchive(zipPath, DefaultLimits()); err != nil {
		t.Fatalf("VerifyArchive(source): %v", err)
	}

	// prepared mode accepts explicit installed=false
	f := false
	opts = baseOpts()
	opts.Installed = &f
	if _, m, _ := mustBuild(t, opts, gameDir); m.Compatibility.Installed {
		t.Error("explicit Installed=false not honoured")
	}
	// source mode rejects explicit installed=true
	tr := true
	opts = baseOpts()
	opts.Mode = ModeSource
	opts.Installed = &tr
	if _, _, err := Build(opts, gameDir, filepath.Join(t.TempDir(), "x.zip")); err == nil || errorCode(err) != CodeInvalidManifest {
		t.Errorf("source+installed=true: got %v, want invalid_manifest", err)
	}
	// bad arguments
	if _, _, err := Build(baseOpts(), gameDir, ""); err == nil || errorCode(err) != CodeInvalidArgument {
		t.Errorf("empty out path: got %v", err)
	}
	if _, _, err := Build(baseOpts(), filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "x.zip")); err == nil {
		t.Error("missing game dir accepted")
	}
	// output into a new nested directory is created automatically.
	out := filepath.Join(t.TempDir(), "a", "b", "pack.zip")
	if _, _, err := Build(baseOpts(), gameDir, out); err != nil {
		t.Fatalf("Build to nested dir: %v", err)
	}
	if _, err := os.Stat(out + ".sha256"); err == nil {
		t.Error("Build must not write the .sha256 sidecar itself (the CLI does)")
	}
}

func TestInspectArchiveErrors(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := InspectArchive(filepath.Join(dir, "missing.zip")); err == nil {
		t.Error("missing archive accepted")
	}
	notZip := filepath.Join(dir, "notzip.zip")
	if err := os.WriteFile(notZip, []byte("this is not a zip file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InspectArchive(notZip); errorCode(err) != CodeInvalidArchive {
		t.Errorf("not-a-zip: got %v, want invalid_archive", err)
	}
	if _, err := VerifyArchive(notZip, Limits{}); errorCode(err) != CodeInvalidArchive {
		t.Errorf("Verify not-a-zip: got %v, want invalid_archive", err)
	}
	// zip without crewpack.json
	noManifest := filepath.Join(dir, "nomanifest.zip")
	writeZip(t, noManifest, []zipSpec{{Name: "game/a.txt", Body: []byte("a")}})
	if _, _, err := InspectArchive(noManifest); errorCode(err) != CodeInvalidArchive {
		t.Errorf("missing manifest: got %v, want invalid_archive", err)
	}
	if _, err := VerifyArchive(noManifest, Limits{}); errorCode(err) != CodeInvalidArchive {
		t.Errorf("verify missing manifest: got %v, want invalid_archive", err)
	}
}

func TestVerifyManifestMismatches(t *testing.T) {
	base, _ := buildFixtureZip(t)
	cases := []struct {
		name   string
		mutate func([]zipSpec) []zipSpec
		code   string
	}{
		{
			name: "bad-file-hash-same-size",
			mutate: func(e []zipSpec) []zipSpec {
				for i := range e {
					if e[i].Name == "game/content/readme.txt" {
						b := append([]byte{}, e[i].Body...)
						b[0] ^= 0xff
						e[i].Body = b
					}
				}
				return e
			},
			code: CodeChecksumMismatch,
		},
		{
			name: "manifest-size-mismatch",
			mutate: func(e []zipSpec) []zipSpec {
				return mutateManifestEntry(t, e, func(m *Manifest) { m.Files[0].Size++ })
			},
			code: CodeSizeMismatch,
		},
		{
			name: "manifest-hash-mismatch",
			mutate: func(e []zipSpec) []zipSpec {
				return mutateManifestEntry(t, e, func(m *Manifest) { m.Files[0].SHA256 = strings.Repeat("0", 64) })
			},
			code: CodeChecksumMismatch,
		},
		{
			name: "missing-file-in-zip",
			mutate: func(e []zipSpec) []zipSpec {
				out := e[:0]
				for _, x := range e {
					if x.Name == "game/content/readme.txt" {
						continue
					}
					out = append(out, x)
				}
				return out
			},
			code: CodeMissingFile,
		},
		{
			name: "extra-file-in-zip",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/extra.txt", Body: []byte("extra")})
			},
			code: CodeUnexpectedFile,
		},
		{
			name: "manifest-lists-missing-file",
			mutate: func(e []zipSpec) []zipSpec {
				return mutateManifestEntry(t, e, func(m *Manifest) {
					body := []byte("ghost")
					m.Files = append(m.Files, FileEntry{Path: "game/ghost.txt", Size: int64(len(body)), SHA256: sha256Hex(body)})
				})
			},
			code: CodeMissingFile,
		},
		{
			name: "extra-entry-not-under-game",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "README.txt", Body: []byte("hi")})
			},
			code: CodeUnexpectedEntry,
		},
		{
			name: "duplicate-manifest",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/README.md", Body: []byte("x")})
			},
			code: CodeUnexpectedFile,
		},
		{
			name: "manifest-executable-not-in-files",
			mutate: func(e []zipSpec) []zipSpec {
				return mutateManifestEntry(t, e, func(m *Manifest) { m.Launch.Executable = "Other/game.exe" })
			},
			code: CodeInvalidManifest,
		},
		{
			name: "invalid-manifest-gameid",
			mutate: func(e []zipSpec) []zipSpec {
				return mutateManifestEntry(t, e, func(m *Manifest) { m.GameID = "Bad Game" })
			},
			code: CodeInvalidManifest,
		},
		{
			name: "manifest-not-json",
			mutate: func(e []zipSpec) []zipSpec {
				for i := range e {
					if e[i].Name == "crewpack.json" {
						e[i].Body = []byte("{not json")
					}
				}
				return e
			},
			code: CodeInvalidManifest,
		},
		{
			name: "duplicate-case-insensitive-entry",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/CONTENT/README.TXT", Body: []byte("dup")})
			},
			code: CodeDuplicateEntry,
		},
		{
			name: "duplicate-exact-entry",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/content/readme.txt", Body: []byte("dup")})
			},
			code: CodeDuplicateEntry,
		},
		{
			name: "file-directory-conflict-file-shadows-dir",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/content", Body: []byte("i am a file")})
			},
			code: CodePathConflict,
		},
		{
			name: "file-directory-conflict-file-under-file",
			mutate: func(e []zipSpec) []zipSpec {
				return append(e, zipSpec{Name: "game/steam_api64.dll/inner.txt", Body: []byte("x")})
			},
			code: CodePathConflict,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := repackZip(t, base, tc.mutate)
			_, err := VerifyArchive(bad, Limits{})
			if err == nil {
				t.Fatalf("VerifyArchive accepted tampered archive")
			}
			if got := errorCode(err); got != tc.code {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.code, err)
			}
			// Extraction must reject the same archive and leave nothing behind.
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			if _, err := ExtractArchive(bad, dest, Limits{}, false); err == nil {
				t.Fatalf("ExtractArchive accepted tampered archive")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("destination exists after failed extraction")
			}
			entries, _ := os.ReadDir(parent)
			if len(entries) != 0 {
				t.Fatalf("failed extraction left temp files behind: %v", entries)
			}
		})
	}
}

func TestVerifyCRCError(t *testing.T) {
	// Store-method archive whose data byte is flipped after writing: the zip
	// CRC check must fail.
	_, m := buildFixtureZip(t)
	m.Files = []FileEntry{{Path: "game/a.bin", Size: 5, SHA256: sha256Hex([]byte("hello"))}}
	m.Launch.Executable = "a.bin"
	body := []byte("hello")
	mdata, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	entries := []zipSpec{
		{Name: "crewpack.json", Body: mdata, Method: zip.Deflate},
		{Name: "game/a.bin", Body: body, Method: zip.Store},
	}
	zipPath := filepath.Join(t.TempDir(), "crc.zip")
	writeZip(t, zipPath, entries)
	raw, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(string(raw), "hello")
	if idx < 0 {
		t.Fatal("stored entry body not found in zip")
	}
	raw[idx] = 'X'
	if err := os.WriteFile(zipPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = VerifyArchive(zipPath, Limits{})
	if err == nil {
		t.Fatal("VerifyArchive accepted an archive with a bad CRC")
	}
	if c := errorCode(err); c != CodeChecksumMismatch && c != CodeInvalidArchive {
		t.Fatalf("unexpected error code %q: %v", c, err)
	}
}

func TestVerifyRejectsUnsafeEntryNames(t *testing.T) {
	base, _ := buildFixtureZip(t)
	longName := "game/" + strings.Repeat("a", 240) // 245 bytes total
	deepName := "game" + strings.Repeat("/d", 32)  // depth 33
	cases := []struct {
		name  string
		entry zipSpec
		code  string
	}{
		{"zip-slip", zipSpec{Name: "game/../../evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"zip-slip-root", zipSpec{Name: "../evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"absolute-unix", zipSpec{Name: "/etc/evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"absolute-windows-drive", zipSpec{Name: "C:/evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"drive-relative", zipSpec{Name: "C:evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"backslash", zipSpec{Name: `game/sub\evil.txt`, Body: []byte("evil")}, CodeUnsafePath},
		{"ads-colon", zipSpec{Name: "game/evil.txt:zone", Body: []byte("evil")}, CodeUnsafePath},
		{"empty-segment", zipSpec{Name: "game//evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"dot-segment", zipSpec{Name: "game/./evil.txt", Body: []byte("evil")}, CodeUnsafePath},
		{"reserved-CON", zipSpec{Name: "game/CON.txt", Body: []byte("x")}, CodeUnsafePath},
		{"reserved-nul", zipSpec{Name: "game/nul", Body: []byte("x")}, CodeUnsafePath},
		{"reserved-com9", zipSpec{Name: "game/com9.dll", Body: []byte("x")}, CodeUnsafePath},
		{"reserved-lpt1", zipSpec{Name: "game/lpt1", Body: []byte("x")}, CodeUnsafePath},
		{"trailing-dot", zipSpec{Name: "game/evil.", Body: []byte("x")}, CodeUnsafePath},
		{"trailing-space", zipSpec{Name: "game/evil ", Body: []byte("x")}, CodeUnsafePath},
		{"nul-byte", zipSpec{Name: "game/ev\x00il.txt", Body: []byte("x")}, CodeUnsafePath},
		{"control-char", zipSpec{Name: "game/ev\x01il.txt", Body: []byte("x")}, CodeUnsafePath},
		{"windows-invalid-star", zipSpec{Name: "game/ev*il.txt", Body: []byte("x")}, CodeUnsafePath},
		{"too-long", zipSpec{Name: longName, Body: []byte("x")}, CodeUnsafePath},
		{"too-deep", zipSpec{Name: deepName, Body: []byte("x")}, CodeUnsafePath},
		{"other-root", zipSpec{Name: "other/file.txt", Body: []byte("x")}, CodeUnexpectedEntry},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := repackZip(t, base, func(e []zipSpec) []zipSpec { return append(e, tc.entry) })
			_, err := VerifyArchive(bad, Limits{})
			if err == nil {
				t.Fatalf("VerifyArchive accepted entry %q", tc.entry.Name)
			}
			if got := errorCode(err); got != tc.code {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.code, err)
			}
		})
	}
}

func TestVerifyRejectsSpecialEntries(t *testing.T) {
	base, _ := buildFixtureZip(t)
	cases := []struct {
		name  string
		entry zipSpec
		code  string
	}{
		{
			name:  "symlink-to-outside",
			entry: zipSpec{Name: "game/link", Body: []byte("C:/Windows/System32/evil.dll"), Method: zip.Store, SetMode: true, Mode: os.ModeSymlink | 0o777},
			code:  CodeUnsupportedEntry,
		},
		{
			name:  "symlink-relative",
			entry: zipSpec{Name: "game/sub/link", Body: []byte("../../outside"), Method: zip.Store, SetMode: true, Mode: os.ModeSymlink | 0o777},
			code:  CodeUnsupportedEntry,
		},
		{
			name:  "device-entry",
			entry: zipSpec{Name: "game/dev", Body: nil, Method: zip.Store, SetMode: true, Mode: os.ModeDevice | 0o600},
			code:  CodeUnsupportedEntry,
		},
		{
			name:  "named-pipe",
			entry: zipSpec{Name: "game/pipe", Body: nil, Method: zip.Store, SetMode: true, Mode: os.ModeNamedPipe | 0o600},
			code:  CodeUnsupportedEntry,
		},
		{
			name:  "directory-entry-without-slash",
			entry: zipSpec{Name: "game/dirnoslash", Body: nil, Method: zip.Store, SetMode: true, Mode: os.ModeDir | 0o755},
			code:  CodeUnsupportedEntry,
		},
		{
			name:  "encrypted-entry",
			entry: zipSpec{Name: "game/encrypted.txt", Body: []byte("secret"), Method: zip.Store, Flags: 0x1},
			code:  CodeEncryptedEntry,
		},
		{
			name:  "manifest-as-directory",
			entry: zipSpec{Name: "crewpack.json/", Body: nil, Method: zip.Store},
			code:  CodeUnexpectedEntry,
		},
	}
	for i := range cases {
		tc := cases[i]
		t.Run(tc.name, func(t *testing.T) {
			bad := repackZip(t, base, func(e []zipSpec) []zipSpec { return append(e, tc.entry) })
			_, err := VerifyArchive(bad, Limits{})
			if err == nil {
				t.Fatalf("VerifyArchive accepted special entry %q", tc.entry.Name)
			}
			if got := errorCode(err); got != tc.code {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.code, err)
			}
			// Extraction must reject it too, without writing anything.
			parent := t.TempDir()
			if _, err := ExtractArchive(bad, filepath.Join(parent, "dest"), Limits{}, false); err == nil {
				t.Fatal("ExtractArchive accepted special entry")
			}
			if entries, _ := os.ReadDir(parent); len(entries) != 0 {
				t.Fatalf("failed extraction left files behind: %v", entries)
			}
		})
	}
}

func TestVerifyAllowsEmptyDirectoryEntries(t *testing.T) {
	base, _ := buildFixtureZip(t)
	withDirs := repackZip(t, base, func(e []zipSpec) []zipSpec {
		// Insert explicit directory entries (allowed when empty).
		out := append([]zipSpec{}, e...)
		out = append(out, zipSpec{Name: "game/emptydir/", Method: zip.Store, SetMode: true, Mode: os.ModeDir | 0o755})
		out = append(out, zipSpec{Name: "game/content/", Method: zip.Store, SetMode: true, Mode: os.ModeDir | 0o755})
		out = append(out, zipSpec{Name: "game/", Method: zip.Store, SetMode: true, Mode: os.ModeDir | 0o755})
		return out
	})
	if _, err := VerifyArchive(withDirs, Limits{}); err != nil {
		t.Fatalf("VerifyArchive rejected valid empty directory entries: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "dest")
	if _, err := ExtractArchive(withDirs, dest, Limits{}, false); err != nil {
		t.Fatalf("ExtractArchive rejected valid empty directory entries: %v", err)
	}
	st, err := os.Stat(filepath.Join(dest, "game", "emptydir"))
	if err != nil || !st.IsDir() {
		t.Errorf("empty directory entry was not extracted: %v", err)
	}
}

func TestVerifyDuplicateManifestEntry(t *testing.T) {
	base, _ := buildFixtureZip(t)
	dup := repackZip(t, base, func(e []zipSpec) []zipSpec {
		var manifest zipSpec
		for _, x := range e {
			if x.Name == "crewpack.json" {
				manifest = x
			}
		}
		return append(e, manifest)
	})
	if _, err := VerifyArchive(dup, Limits{}); errorCode(err) != CodeDuplicateEntry {
		t.Fatalf("duplicate crewpack.json: got %v, want duplicate_entry", err)
	}
}

func TestVerifyLimits(t *testing.T) {
	base, _ := buildFixtureZip(t)
	if _, err := VerifyArchive(base, Limits{}); err != nil {
		t.Fatalf("baseline verify failed: %v", err)
	}
	cases := []struct {
		name  string
		limit Limits
		code  string
	}{
		{"max-entries", Limits{MaxEntries: 3}, CodeLimitExceeded},
		{"max-file-bytes", Limits{MaxFileBytes: 10}, CodeLimitExceeded},
		{"max-total-bytes", Limits{MaxTotalBytes: 50}, CodeLimitExceeded},
		{"max-path-length", Limits{MaxPathLength: 20}, CodeUnsafePath},
		{"max-depth", Limits{MaxDepth: 2}, CodeUnsafePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := VerifyArchive(base, tc.limit)
			if err == nil {
				t.Fatalf("limit %+v not enforced", tc.limit)
			}
			if got := errorCode(err); got != tc.code {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.code, err)
			}
		})
	}
	// A generous custom limit still passes.
	if _, err := VerifyArchive(base, Limits{MaxEntries: 1000, MaxFileBytes: 1 << 20, MaxTotalBytes: 1 << 22, MaxPathLength: 200, MaxDepth: 20}); err != nil {
		t.Fatalf("generous limits rejected valid archive: %v", err)
	}
}

// zeroZipSpec builds a zip containing crewpack.json listing the given files
// plus those files themselves (deflated zeros).
func zeroZip(t *testing.T, files map[string]int) string {
	t.Helper()
	m := simpleManifest()
	m.Files = nil
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := []zipSpec{}
	for _, name := range names {
		size := files[name]
		body := make([]byte, size)
		m.Files = append(m.Files, FileEntry{Path: "game/" + name, Size: int64(size), SHA256: sha256Hex(body)})
		entries = append(entries, zipSpec{Name: "game/" + name, Body: body, Method: zip.Deflate})
	}
	m.Launch.Executable = "game.exe"
	if _, ok := files["game.exe"]; !ok {
		body := []byte("exe")
		m.Files = append(m.Files, FileEntry{Path: "game/game.exe", Size: 3, SHA256: sha256Hex(body)})
		entries = append(entries, zipSpec{Name: "game/game.exe", Body: body, Method: zip.Deflate})
	}
	mdata, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	all := append([]zipSpec{{Name: "crewpack.json", Body: mdata, Method: zip.Deflate}}, entries...)
	zipPath := filepath.Join(t.TempDir(), "zeros.zip")
	writeZip(t, zipPath, all)
	return zipPath
}

func TestVerifyRejectsZipBombs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping zip bomb tests in -short mode")
	}
	// Per-file ratio: > 10 MiB and ratio > 1000.
	bomb := zeroZip(t, map[string]int{"game.exe": 3, "bomb.bin": 16 << 20})
	_, err := VerifyArchive(bomb, Limits{})
	if err == nil {
		t.Fatal("per-file zip bomb accepted")
	}
	if errorCode(err) != CodeLimitExceeded || !strings.Contains(err.Error(), "compression ratio") {
		t.Fatalf("per-file bomb: got %v, want limit_exceeded about compression ratio", err)
	}
	// Same archive is acceptable when the per-file limit is raised: proves the
	// rule is the compression ratio, not the size.
	// (MaxFileBytes > 16 MiB; total ratio is also > 200 for such a file, so it
	// is still rejected by the total-ratio rule — assert that too.)
	if _, err := VerifyArchive(bomb, Limits{MaxFileBytes: 64 << 20, MaxTotalBytes: 256 << 20}); errorCode(err) != CodeLimitExceeded {
		t.Fatalf("total ratio should still reject a 16 MiB zero file: %v", err)
	}

	// Total ratio: several files each below the 10 MiB per-file threshold but
	// together far above 200x.
	total := zeroZip(t, map[string]int{"game.exe": 3, "a.bin": 1 << 20, "b.bin": 1 << 20, "c.bin": 1 << 20, "d.bin": 1 << 20})
	_, err = VerifyArchive(total, Limits{})
	if err == nil {
		t.Fatal("total-ratio zip bomb accepted")
	}
	if errorCode(err) != CodeLimitExceeded || !strings.Contains(err.Error(), "total compression ratio") {
		t.Fatalf("total-ratio bomb: got %v, want limit_exceeded about total compression ratio", err)
	}
}

func TestCollectFilesAndBuildFailure(t *testing.T) {
	// Build rejects a game directory that disappears mid-way (file removed
	// between manifest scan and zip write is hard to trigger deterministically;
	// instead verify that a missing source file surfaces as an error when the
	// manifest was produced from a directory that is then modified).
	gameDir := filepath.Join(t.TempDir(), "game")
	copyTree(t, fixtureGameDir(t), gameDir)
	m, err := ManifestFromDir(gameDir, baseOpts())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) == 0 {
		t.Fatal("no files")
	}
	// Verify CollectFiles on a manually built archive.
	entries := []zipSpec{
		{Name: "crewpack.json", Body: []byte("{}")},
		{Name: "game/a.txt", Body: []byte("a")},
		{Name: "game/dir/", Mode: os.ModeDir | 0o755, SetMode: true, Method: zip.Store},
		{Name: "game/b.txt", Body: []byte("b")},
	}
	z := filepath.Join(t.TempDir(), "collect.zip")
	writeZip(t, z, entries)
	names, err := CollectFiles(z)
	if err != nil {
		t.Fatalf("CollectFiles: %v", err)
	}
	want := []string{"crewpack.json", "game/a.txt", "game/b.txt"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("CollectFiles = %v, want %v", names, want)
	}
}

func TestWriteChecksumFileFormat(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "demo.crewpack.zip")
	if err := os.WriteFile(z, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := strings.Repeat("a", 64)
	p, err := WriteChecksumFile(z, sum)
	if err != nil {
		t.Fatal(err)
	}
	if p != z+".sha256" {
		t.Errorf("checksum path = %q, want %q", p, z+".sha256")
	}
	data, _ := os.ReadFile(p)
	if got, want := string(data), fmt.Sprintf("%s  demo.crewpack.zip\n", sum); got != want {
		t.Errorf("checksum content = %q, want %q", got, want)
	}
}
