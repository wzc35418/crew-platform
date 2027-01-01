package crewpack

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultLimitsMatchContract(t *testing.T) {
	l := DefaultLimits()
	if l.MaxEntries != 200000 {
		t.Errorf("MaxEntries = %d, want 200000", l.MaxEntries)
	}
	if l.MaxFileBytes != int64(64)<<30 {
		t.Errorf("MaxFileBytes = %d, want 64 GiB", l.MaxFileBytes)
	}
	if l.MaxTotalBytes != int64(256)<<30 {
		t.Errorf("MaxTotalBytes = %d, want 256 GiB", l.MaxTotalBytes)
	}
	if l.MaxPathLength != 240 {
		t.Errorf("MaxPathLength = %d, want 240", l.MaxPathLength)
	}
	if l.MaxDepth != 32 {
		t.Errorf("MaxDepth = %d, want 32", l.MaxDepth)
	}
	if z := (Limits{}).WithDefaults(); z != l {
		t.Errorf("zero Limits must normalize to defaults, got %+v", z)
	}
	custom := Limits{MaxEntries: 5}.WithDefaults()
	if custom.MaxEntries != 5 || custom.MaxFileBytes != l.MaxFileBytes || custom.MaxDepth != l.MaxDepth {
		t.Errorf("custom limits must keep explicit values and default the rest: %+v", custom)
	}
}

func TestValidateManifestOK(t *testing.T) {
	if err := ValidateManifest(simpleManifest()); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	if err := ValidateManifest(nil); err == nil || errorCode(err) != CodeInvalidManifest {
		t.Fatalf("nil manifest: got %v, want invalid_manifest", err)
	}
	// source mode with installed=false is valid; prepared with installed=false
	// is allowed (the contract does not enforce it).
	m := simpleManifest()
	m.Mode = ModeSource
	m.Compatibility.Installed = false
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("source manifest rejected: %v", err)
	}
	m = simpleManifest()
	m.Compatibility.Installed = false
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("prepared manifest with installed=false rejected: %v", err)
	}
	// workingDir pointing at a real directory containing a file.
	m = simpleManifest()
	m.Launch.WorkingDir = "sub"
	m.Files = append(m.Files, FileEntry{Path: "game/sub/data.bin", Size: 1, SHA256: sha256Hex([]byte("x"))})
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("manifest with workingDir=sub rejected: %v", err)
	}
}

func TestValidateManifestErrors(t *testing.T) {
	longTitle := strings.Repeat("T", 121)
	longVersion := strings.Repeat("v", 65)
	argsLong := strings.Repeat("a", 8193)
	cases := []struct {
		name   string
		mutate func(m *Manifest)
		want   string
	}{
		{"formatVersion", func(m *Manifest) { m.FormatVersion = 2 }, "formatVersion"},
		{"gameId-empty", func(m *Manifest) { m.GameID = "" }, "gameId"},
		{"gameId-short", func(m *Manifest) { m.GameID = "a" }, "gameId"},
		{"gameId-upper", func(m *Manifest) { m.GameID = "Demo-Game" }, "gameId"},
		{"gameId-leading-dash", func(m *Manifest) { m.GameID = "-demo" }, "gameId"},
		{"gameId-too-long", func(m *Manifest) { m.GameID = "a" + strings.Repeat("b", 64) }, "gameId"},
		{"title-empty", func(m *Manifest) { m.Title = "" }, "title"},
		{"title-too-long", func(m *Manifest) { m.Title = longTitle }, "title"},
		{"title-whitespace", func(m *Manifest) { m.Title = " Demo" }, "title"},
		{"title-newline", func(m *Manifest) { m.Title = "De\nmo" }, "title"},
		{"version-empty", func(m *Manifest) { m.Version = "" }, "version"},
		{"version-space", func(m *Manifest) { m.Version = "1 0" }, "version"},
		{"version-slash", func(m *Manifest) { m.Version = "1/0" }, "version"},
		{"version-too-long", func(m *Manifest) { m.Version = longVersion }, "version"},
		{"mode", func(m *Manifest) { m.Mode = "patched" }, "mode"},
		{"platform", func(m *Manifest) { m.Platform = "linux" }, "platform"},
		{"appid-zero", func(m *Manifest) { m.SteamAppID = 0 }, "steamAppId"},
		{"compat-type", func(m *Manifest) { m.Compatibility.Type = "proton" }, "compatibility.type"},
		{"compat-release", func(m *Manifest) { m.Compatibility.GbeRelease = "bad/release" }, "compatibility.gbeRelease"},
		{"source-installed", func(m *Manifest) { m.Mode = ModeSource }, "compatibility.installed"},
		{"exe-empty", func(m *Manifest) { m.Launch.Executable = "" }, "launch.executable"},
		{"exe-missing-from-files", func(m *Manifest) { m.Launch.Executable = "missing.exe" }, "launch.executable"},
		{"exe-dotdot", func(m *Manifest) { m.Launch.Executable = "../game.exe" }, "launch.executable"},
		{"exe-absolute", func(m *Manifest) { m.Launch.Executable = "/game.exe" }, "launch.executable"},
		{"exe-backslash", func(m *Manifest) { m.Launch.Executable = `sub\game.exe` }, "launch.executable"},
		{"exe-colon", func(m *Manifest) { m.Launch.Executable = "C:game.exe" }, "launch.executable"},
		{"exe-reserved", func(m *Manifest) { m.Launch.Executable = "CON.exe" }, "launch.executable"},
		{"workdir-dotdot", func(m *Manifest) { m.Launch.WorkingDir = "../x" }, "launch.workingDir"},
		{"workdir-missing", func(m *Manifest) { m.Launch.WorkingDir = "nope" }, "launch.workingDir"},
		{"workdir-trailing-slash", func(m *Manifest) { m.Launch.WorkingDir = "sub/" }, "launch.workingDir"},
		{"args-nul", func(m *Manifest) { m.Launch.Args = []string{"ok", "a\x00b"} }, "launch.args[1]"},
		{"args-too-long", func(m *Manifest) { m.Launch.Args = []string{argsLong} }, "launch.args[0]"},
		{"files-empty", func(m *Manifest) { m.Files = nil }, "files"},
		{"file-no-game-prefix", func(m *Manifest) { m.Files[0].Path = "game.exe" }, "files[0].path"},
		{"file-dotdot", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/../evil.exe", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-backslash", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: `game/sub\x.exe`, Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-colon", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/a:b.exe", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-reserved", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/CON.txt", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-reserved-extension", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/sub/com1.tar.gz", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-trailing-dot", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/a.", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-trailing-space", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/a ", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-empty-segment", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/a//b", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-dot-segment", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/./b", Size: 1, SHA256: sha256Hex([]byte("x"))})
		}, "files[1].path"},
		{"file-bad-sha", func(m *Manifest) { m.Files[0].SHA256 = strings.Repeat("A", 64) }, "sha256"},
		{"file-short-sha", func(m *Manifest) { m.Files[0].SHA256 = "abcd" }, "sha256"},
		{"file-negative-size", func(m *Manifest) { m.Files[0].Size = -1 }, "size"},
		{"file-duplicate", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/game.exe", Size: 3, SHA256: sha256Hex([]byte("exe"))})
		}, "duplicate path"},
		{"file-duplicate-case", func(m *Manifest) {
			m.Files = append(m.Files, FileEntry{Path: "game/GAME.EXE", Size: 3, SHA256: sha256Hex([]byte("exe"))})
		}, "case-insensitive"},
		{"file-path-conflict", func(m *Manifest) {
			m.Files = append(m.Files,
				FileEntry{Path: "game/a", Size: 1, SHA256: sha256Hex([]byte("a"))},
				FileEntry{Path: "game/a/b", Size: 1, SHA256: sha256Hex([]byte("b"))})
		}, "conflicts"},
		{"notes-nul", func(m *Manifest) { m.Notes = "a\x00b" }, "notes"},
		{"notes-too-long", func(m *Manifest) { m.Notes = strings.Repeat("n", 4097) }, "notes"},
		{"createdAt", func(m *Manifest) { m.CreatedAt = "yesterday" }, "createdAt"},
		{"generator", func(m *Manifest) { m.Generator = strings.Repeat("g", 129) }, "generator"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := simpleManifest()
			tc.mutate(m)
			err := ValidateManifest(m)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if errorCode(err) != CodeInvalidManifest {
				t.Fatalf("error code = %q, want %q (err=%v)", errorCode(err), CodeInvalidManifest, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateManifestAcceptsMultilineNotes(t *testing.T) {
	m := simpleManifest()
	m.Notes = "line one\nline two"
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("multiline notes rejected: %v", err)
	}
}

func TestParseManifestJSON(t *testing.T) {
	m := simpleManifest()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseManifestJSON(data)
	if err != nil {
		t.Fatalf("parse valid manifest: %v", err)
	}
	if got.GameID != m.GameID || len(got.Files) != 1 || got.Launch.Args == nil {
		t.Fatalf("parsed manifest mismatch: %+v", got)
	}
	// null args normalize to an empty slice, empty workingDir to ".".
	raw := strings.Replace(string(data), `"args":[]`, `"args":null`, 1)
	raw = strings.Replace(raw, `"workingDir":"."`, `"workingDir":""`, 1)
	got, err = parseManifestJSON([]byte(raw))
	if err != nil {
		t.Fatalf("parse manifest with null args: %v", err)
	}
	if got.Launch.Args == nil || len(got.Launch.Args) != 0 || got.Launch.WorkingDir != "." {
		t.Fatalf("normalization failed: args=%#v workingDir=%q", got.Launch.Args, got.Launch.WorkingDir)
	}
	for _, bad := range []string{
		``,
		`[]`,
		`null`,
		`"str"`,
		`{`,
		string(data) + ` {}`,
		string(data) + ` garbage`,
	} {
		if _, err := parseManifestJSON([]byte(bad)); err == nil || errorCode(err) != CodeInvalidManifest {
			t.Errorf("parseManifestJSON(%q) = %v, want invalid_manifest", bad, err)
		}
	}
}

func TestManifestFromDirFixture(t *testing.T) {
	gameDir := fixtureGameDir(t)
	opts := baseOpts()
	opts.Executable = "demogame/binaries/win64/demogame-win64-shipping.exe" // wrong case on purpose
	opts.WorkingDir = "demogame"                                            // wrong case on purpose
	m, err := ManifestFromDir(gameDir, opts)
	if err != nil {
		t.Fatalf("ManifestFromDir: %v", err)
	}
	if m.Launch.Executable != "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe" {
		t.Errorf("executable not resolved to on-disk case: %q", m.Launch.Executable)
	}
	if m.Launch.WorkingDir != "DemoGame" {
		t.Errorf("workingDir not resolved to on-disk case: %q", m.Launch.WorkingDir)
	}
	if m.FormatVersion != 1 || m.Platform != "win64" || m.SteamAppID != 4824220 || m.Mode != ModePrepared {
		t.Errorf("unexpected manifest header: %+v", m)
	}
	if !m.Compatibility.Installed || m.Compatibility.Type != "gbe" || m.Compatibility.GbeRelease != "2026_09_27" {
		t.Errorf("unexpected compatibility: %+v", m.Compatibility)
	}
	if m.Generator != DefaultGenerator {
		t.Errorf("generator = %q, want default %q", m.Generator, DefaultGenerator)
	}
	if m.CreatedAt != "2026-12-30T00:00:00Z" {
		t.Errorf("createdAt = %q", m.CreatedAt)
	}
	wantPaths := []string{
		"game/DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
		"game/DemoGame/Content/Config/engine.ini",
		"game/DemoGame/Content/readme.txt",
		"game/content/readme.txt",
		"game/steam_api64.dll",
	}
	if len(m.Files) != len(wantPaths) {
		t.Fatalf("files = %d, want %d: %+v", len(m.Files), len(wantPaths), m.Files)
	}
	for i, want := range wantPaths {
		if m.Files[i].Path != want {
			t.Errorf("files[%d].Path = %q, want %q", i, m.Files[i].Path, want)
		}
		data, err := os.ReadFile(filepath.Join(gameDir, filepath.FromSlash(strings.TrimPrefix(want, "game/"))))
		if err != nil {
			t.Fatal(err)
		}
		if m.Files[i].Size != int64(len(data)) || m.Files[i].SHA256 != sha256Hex(data) {
			t.Errorf("files[%d] size/sha mismatch", i)
		}
	}
	if err := ValidateManifest(m); err != nil {
		t.Errorf("ManifestFromDir produced invalid manifest: %v", err)
	}
}

func TestManifestFromDirErrors(t *testing.T) {
	gameDir := fixtureGameDir(t)
	cases := []struct {
		name   string
		mutate func(o *BuildOptions)
		code   string
	}{
		{"missing-exe", func(o *BuildOptions) { o.Executable = "Nope/game.exe" }, CodeExecutableMissing},
		{"empty-exe", func(o *BuildOptions) { o.Executable = "" }, CodeInvalidArgument},
		{"missing-workdir", func(o *BuildOptions) { o.WorkingDir = "does/not/exist" }, CodeInvalidArgument},
		{"bad-appid", func(o *BuildOptions) { o.AppID = "abc" }, CodeInvalidArgument},
		{"zero-appid", func(o *BuildOptions) { o.AppID = "0" }, CodeInvalidArgument},
		{"bad-mode", func(o *BuildOptions) { o.Mode = "something" }, CodeInvalidArgument},
		{"bad-gameid", func(o *BuildOptions) { o.GameID = "Bad ID" }, CodeInvalidManifest},
		{"bad-exclude", func(o *BuildOptions) { o.Exclude = []string{"[bad"} }, CodeInvalidArgument},
		{"source-with-installed", func(o *BuildOptions) {
			o.Mode = ModeSource
			tr := true
			o.Installed = &tr
		}, CodeInvalidManifest},
		{"bad-createdAt", func(o *BuildOptions) { o.CreatedAt = "not-a-time" }, CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseOpts()
			tc.mutate(&opts)
			_, err := ManifestFromDir(gameDir, opts)
			if err == nil {
				t.Fatalf("expected error")
			}
			if errorCode(err) != tc.code {
				t.Fatalf("code = %q, want %q (err=%v)", errorCode(err), tc.code, err)
			}
		})
	}
	// non-existent game dir
	if _, err := ManifestFromDir(filepath.Join(t.TempDir(), "missing"), baseOpts()); err == nil {
		t.Fatal("missing game dir accepted")
	}
	// gameDir is a file
	f := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ManifestFromDir(f, baseOpts()); err == nil {
		t.Fatal("file as game dir accepted")
	}
}

func TestManifestFromDirSkipsCrewCompatAndExcludes(t *testing.T) {
	gameDir := filepath.Join(t.TempDir(), "game")
	copyTree(t, fixtureGameDir(t), gameDir)
	// .crewcompat must always be skipped
	if err := os.MkdirAll(filepath.Join(gameDir, ".crewcompat", "backup"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, ".crewcompat", "state.json"), []byte(`{"schemaVersion":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gameDir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "logs", "debug.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "notes.tmp"), []byte("tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := baseOpts()
	opts.Exclude = []string{"*.log", "notes.tmp", "logs"}
	m, err := ManifestFromDir(gameDir, opts)
	if err != nil {
		t.Fatalf("ManifestFromDir: %v", err)
	}
	for _, f := range m.Files {
		if strings.Contains(f.Path, ".crewcompat") || strings.Contains(f.Path, ".log") || strings.HasSuffix(f.Path, ".tmp") {
			t.Errorf("excluded file was packed: %s", f.Path)
		}
	}
	if len(m.Files) != 5 {
		t.Errorf("expected the 5 fixture files, got %d: %+v", len(m.Files), m.Files)
	}
}

func TestManifestFromDirRejectsSymlink(t *testing.T) {
	gameDir := filepath.Join(t.TempDir(), "game")
	copyTree(t, fixtureGameDir(t), gameDir)
	link := filepath.Join(gameDir, "link.txt")
	if err := os.Symlink(filepath.Join(gameDir, "steam_api64.dll"), link); err != nil {
		t.Skipf("cannot create symlink on this system: %v", err)
	}
	_, err := ManifestFromDir(gameDir, baseOpts())
	if err == nil || errorCode(err) != CodeUnsupportedEntry {
		t.Fatalf("symlink in game dir: got %v, want unsupported_entry", err)
	}
}

func TestValidateSafePath(t *testing.T) {
	valid := []string{
		"steam_api64.dll",
		"a/b/c.txt",
		".hidden",
		"COM10.txt",
		"LPT0.txt",
		"console.dll",
		"auxiliary.txt",
		"null.txt",
		"nested/dir/file.bin",
		"..hidden",
		"trailing..name",
	}
	for _, p := range valid {
		if err := ValidateSafePath(p); err != nil {
			t.Errorf("ValidateSafePath(%q) rejected: %v", p, err)
		}
	}
	deep := "a" + strings.Repeat("/b", 32) // 33 segments
	invalid := map[string]string{
		"":                       "empty",
		"/abs":                   "absolute",
		"a/":                     "trailing slash",
		"a//b":                   "empty segment",
		"a/../b":                 "dotdot",
		"a/./b":                  "dot",
		"a\\b":                   "backslash",
		"C:file":                 "drive",
		"a:b":                    "ads",
		"CON":                    "reserved",
		"con.txt":                "reserved",
		"sub/LPT9.tar.gz":        "reserved",
		"AUX ":                   "trailing space",
		"a.":                     "trailing dot",
		"a/. ":                   "dot+space",
		"NUL":                    "reserved",
		"a\x00b":                 "nul",
		"a\tb":                   "control",
		"a<b":                    "windows invalid",
		"a>b":                    "windows invalid",
		`a"b`:                    "windows invalid",
		"a|b":                    "windows invalid",
		"a?b":                    "windows invalid",
		"a*b":                    "windows invalid",
		strings.Repeat("a", 241): "too long",
		deep:                     "too deep",
		"COM1":                   "reserved",
		"com1.txt":               "reserved",
		"sub/prn.log":            "reserved",
	}
	for p, why := range invalid {
		err := ValidateSafePath(p)
		if err == nil {
			t.Errorf("ValidateSafePath(%q) accepted (%s)", p, why)
			continue
		}
		if errorCode(err) != CodeUnsafePath {
			t.Errorf("ValidateSafePath(%q) code = %q, want unsafe_path", p, errorCode(err))
		}
	}
}

func TestReadManifestFile(t *testing.T) {
	dir := t.TempDir()
	m := simpleManifest()
	data, _ := json.MarshalIndent(m, "", "  ")
	p := filepath.Join(dir, "crewpack.json")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifestFile(p)
	if err != nil {
		t.Fatalf("ReadManifestFile: %v", err)
	}
	if got.GameID != m.GameID {
		t.Fatalf("gameId = %q", got.GameID)
	}
	missing := filepath.Join(dir, "nope.json")
	if _, err := ReadManifestFile(missing); err == nil {
		t.Fatal("missing manifest accepted")
	} else if !errors.Is(err, os.ErrNotExist) && errorCode(err) != CodeInvalidArgument {
		t.Fatalf("unexpected error for missing manifest: %v", err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifestFile(bad); errorCode(err) != CodeInvalidManifest {
		t.Fatalf("bad manifest: got %v, want invalid_manifest", err)
	}
}
