package crewpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Format and generator defaults.
const (
	FormatVersion    = 1
	PlatformWin64    = "win64"
	ModePrepared     = "prepared"
	ModeSource       = "source"
	CompatTypeGBE    = "gbe"
	DefaultGenerator = "crewpack/0.1.0"
	// DefaultGBERelease is used when BuildOptions.GbeRelease is empty.
	DefaultGBERelease = "2026_09_27"

	manifestEntryName = "crewpack.json"
	gamePrefix        = "game/"
	// MaxManifestBytes caps the crewpack.json payload size (a manifest with
	// the maximum 200000 files needs roughly 45 MiB).
	MaxManifestBytes = int64(64) << 20
)

var (
	gameIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	sha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	releaseRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// Manifest is crewpack.json. Field names and JSON keys follow
// docs/CONTRACT.md section 3.1.
type Manifest struct {
	FormatVersion int           `json:"formatVersion"`
	GameID        string        `json:"gameId"`
	Title         string        `json:"title"`
	Version       string        `json:"version"`
	Mode          string        `json:"mode"`
	Platform      string        `json:"platform"`
	SteamAppID    uint32        `json:"steamAppId"`
	Launch        Launch        `json:"launch"`
	Compatibility Compatibility `json:"compatibility"`
	Files         []FileEntry   `json:"files"`
	Notes         string        `json:"notes,omitempty"`
	CreatedAt     string        `json:"createdAt,omitempty"`
	Generator     string        `json:"generator,omitempty"`
}

// Launch describes how to start the game from the extracted game/ directory.
type Launch struct {
	Executable string   `json:"executable"`
	WorkingDir string   `json:"workingDir"`
	Args       []string `json:"args"`
}

// Compatibility records which compatibility layer the pack expects.
type Compatibility struct {
	Type       string `json:"type"`
	Installed  bool   `json:"installed"`
	GbeRelease string `json:"gbeRelease"`
}

// FileEntry describes one file under game/ inside the archive.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// BuildOptions controls ManifestFromDir/Build.
//
// AppID is a decimal string holding a positive uint32 (1..4294967295).
// Installed, when non-nil, overrides the default compatibility.installed value
// (true for mode=prepared, false for mode=source). CreatedAt, when non-empty,
// overrides the default UTC timestamp (useful for reproducible builds).
type BuildOptions struct {
	GameID     string
	Title      string
	Version    string
	Mode       string
	AppID      string
	Executable string
	WorkingDir string
	Args       []string
	Notes      string
	GbeRelease string
	Generator  string
	Exclude    []string
	Installed  *bool
	CreatedAt  string
}

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

func checkText(field, s string, min, max int) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s is not valid UTF-8", field)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s contains a control character", field)
		}
	}
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return fmt.Errorf("%s length must be %d..%d characters (got %d)", field, min, max, n)
	}
	if strings.TrimSpace(s) != s {
		return fmt.Errorf("%s must not have leading or trailing whitespace", field)
	}
	return nil
}

// ValidateManifest performs field-level validation of m. Errors carry the
// field name (and path for file entries) and are coded invalid_manifest.
func ValidateManifest(m *Manifest) error {
	if m == nil {
		return newError(CodeInvalidManifest, "manifest is nil")
	}
	l := DefaultLimits()
	bad := func(format string, args ...any) error {
		return newError(CodeInvalidManifest, "%s", "manifest: "+fmt.Sprintf(format, args...))
	}
	if m.FormatVersion != FormatVersion {
		return bad("formatVersion must be %d (got %d)", FormatVersion, m.FormatVersion)
	}
	if !gameIDRe.MatchString(m.GameID) {
		return bad("gameId %q is invalid (must match [a-z0-9][a-z0-9._-]{1,63})", m.GameID)
	}
	if err := checkText("title", m.Title, 1, 120); err != nil {
		return bad("%v", err)
	}
	if !versionRe.MatchString(m.Version) {
		return bad("version %q is invalid (must match [A-Za-z0-9][A-Za-z0-9._+-]{0,63})", m.Version)
	}
	if m.Mode != ModePrepared && m.Mode != ModeSource {
		return bad("mode %q is invalid (must be %q or %q)", m.Mode, ModePrepared, ModeSource)
	}
	if m.Platform != PlatformWin64 {
		return bad("platform %q is invalid (must be %q)", m.Platform, PlatformWin64)
	}
	if m.SteamAppID == 0 {
		return bad("steamAppId must be a positive integer (1..4294967295)")
	}
	if m.Notes != "" {
		if !utf8.ValidString(m.Notes) {
			return bad("notes is not valid UTF-8")
		}
		if strings.ContainsRune(m.Notes, 0) {
			return bad("notes contains a NUL byte")
		}
		if n := utf8.RuneCountInString(m.Notes); n < 1 || n > 4096 {
			return bad("notes length must be 1..4096 characters (got %d)", n)
		}
	}
	if m.Generator != "" {
		if len(m.Generator) > 128 || strings.ContainsAny(m.Generator, "\x00\r\n") {
			return bad("generator is invalid (max 128 bytes, no control characters)")
		}
	}
	if m.CreatedAt != "" {
		if _, err := time.Parse(time.RFC3339, m.CreatedAt); err != nil {
			return bad("createdAt %q is not an RFC3339 timestamp", m.CreatedAt)
		}
	}
	// compatibility
	switch m.Compatibility.Type {
	case "", CompatTypeGBE:
	default:
		return bad("compatibility.type %q is unsupported (must be %q)", m.Compatibility.Type, CompatTypeGBE)
	}
	if m.Compatibility.GbeRelease != "" && !releaseRe.MatchString(m.Compatibility.GbeRelease) {
		return bad("compatibility.gbeRelease %q is invalid (must match [A-Za-z0-9][A-Za-z0-9._-]{0,63})", m.Compatibility.GbeRelease)
	}
	if m.Mode == ModeSource && m.Compatibility.Installed {
		return bad("compatibility.installed must be false when mode is %q", ModeSource)
	}
	// launch
	if m.Launch.Executable == "" {
		return bad("launch.executable is required")
	}
	if err := validateGameRelPath(m.Launch.Executable, l); err != nil {
		return bad("launch.executable %q: %v", m.Launch.Executable, err)
	}
	wd := m.Launch.WorkingDir
	if wd == "" {
		wd = "."
	}
	if wd != "." {
		if strings.HasSuffix(wd, "/") {
			return bad("launch.workingDir %q must not end with '/'", wd)
		}
		if err := validateGameRelPath(wd, l); err != nil {
			return bad("launch.workingDir %q: %v", wd, err)
		}
	}
	for i, a := range m.Launch.Args {
		if !utf8.ValidString(a) {
			return bad("launch.args[%d] is not valid UTF-8", i)
		}
		if strings.ContainsRune(a, 0) {
			return bad("launch.args[%d] contains a NUL byte", i)
		}
		if len(a) > 8192 {
			return bad("launch.args[%d] is too long (%d bytes, limit 8192)", i, len(a))
		}
	}
	// files
	if len(m.Files) == 0 {
		return bad("files must contain at least one entry")
	}
	seen := make(map[string]string, len(m.Files)) // lower-cased path -> original
	fileSet := make(map[string]struct{}, len(m.Files))
	for i := range m.Files {
		f := &m.Files[i]
		if err := validateManifestFilePath(f.Path, l); err != nil {
			return bad("files[%d].path: %v", i, err)
		}
		if f.Size < 0 {
			return bad("files[%d] %q: size must not be negative (got %d)", i, f.Path, f.Size)
		}
		if !sha256Re.MatchString(f.SHA256) {
			return bad("files[%d] %q: sha256 must be 64 lowercase hex characters", i, f.Path)
		}
		lower := strings.ToLower(f.Path)
		if prev, dup := seen[lower]; dup {
			if prev == f.Path {
				return bad("files[%d]: duplicate path %q", i, f.Path)
			}
			return bad("files[%d]: path %q duplicates %q (case-insensitive)", i, f.Path, prev)
		}
		seen[lower] = f.Path
		fileSet[f.Path] = struct{}{}
	}
	// file vs directory conflicts: no file may be an ancestor directory of
	// another file (case-insensitive).
	for i := range m.Files {
		segs := strings.Split(m.Files[i].Path, "/")
		for j := 1; j < len(segs); j++ {
			anc := strings.Join(segs[:j], "/")
			if _, ok := seen[strings.ToLower(anc)]; ok {
				return bad("files[%d] %q conflicts with file %q (a file cannot be a parent directory)", i, m.Files[i].Path, anc)
			}
		}
	}
	// launch.executable must be listed in files (exact match; Build resolves
	// the on-disk case before writing the manifest).
	exePath := gamePrefix + m.Launch.Executable
	if _, ok := fileSet[exePath]; !ok {
		return bad("launch.executable %q does not exist in files (expected entry %q)", m.Launch.Executable, exePath)
	}
	if wd != "." {
		prefix := gamePrefix + wd + "/"
		found := false
		for p := range fileSet {
			if strings.HasPrefix(strings.ToLower(p), strings.ToLower(prefix)) {
				found = true
				break
			}
		}
		if !found {
			return bad("launch.workingDir %q does not exist under game/", m.Launch.WorkingDir)
		}
	}
	return nil
}

// parseManifestJSON decodes crewpack.json bytes strictly (exactly one JSON
// object, no trailing data) and validates it.
func parseManifestJSON(data []byte) (*Manifest, error) {
	trimmed := strings.TrimSpace(string(data))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, newError(CodeInvalidManifest, "manifest: JSON value must be an object")
	}
	var m Manifest
	// json.Unmarshal rejects trailing content after the top-level value.
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, newError(CodeInvalidManifest, "manifest: invalid JSON: %v", err)
	}
	if err := ValidateManifest(&m); err != nil {
		return nil, err
	}
	// Normalize nil slices so callers never see null arrays.
	if m.Files == nil {
		m.Files = []FileEntry{}
	}
	if m.Launch.Args == nil {
		m.Launch.Args = []string{}
	}
	if m.Launch.WorkingDir == "" {
		m.Launch.WorkingDir = "."
	}
	return &m, nil
}

// ReadManifestFile reads, parses and validates a crewpack.json file from disk.
// (Extension over the CONTRACT API; used by crew-compat --manifest and tests.)
func ReadManifestFile(path string) (*Manifest, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, wrapError(CodeInvalidArgument, err, "cannot read manifest %q: %v", path, err)
	}
	if !st.Mode().IsRegular() {
		return nil, newError(CodeInvalidArgument, "manifest %q is not a regular file", path)
	}
	if st.Size() > MaxManifestBytes {
		return nil, newError(CodeInvalidManifest, "manifest %q is too large (%d bytes, limit %d)", path, st.Size(), MaxManifestBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, wrapError(CodeInvalidArgument, err, "cannot read manifest %q: %v", path, err)
	}
	m, err := parseManifestJSON(data)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// ---------------------------------------------------------------------------
// ManifestFromDir
// ---------------------------------------------------------------------------

type excludeRule struct {
	pattern  string
	hasGlob  bool
	dirOnly  bool
	basename bool
}

func compileExcludes(patterns []string) ([]excludeRule, error) {
	rules := make([]excludeRule, 0, len(patterns))
	for _, raw := range patterns {
		p := strings.ReplaceAll(raw, "\\", "/")
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimPrefix(p, "/")
		if p == "" {
			return nil, newError(CodeInvalidArgument, "exclude pattern %q is empty", raw)
		}
		if strings.HasSuffix(p, "/") {
			p = strings.TrimSuffix(p, "/")
			if p == "" {
				return nil, newError(CodeInvalidArgument, "exclude pattern %q is invalid", raw)
			}
		}
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." {
				return nil, newError(CodeInvalidArgument, "exclude pattern %q must not contain '..'", raw)
			}
		}
		r := excludeRule{pattern: p}
		r.hasGlob = strings.ContainsAny(p, "*?[")
		if r.hasGlob {
			if _, err := path.Match(p, ""); err != nil {
				return nil, newError(CodeInvalidArgument, "exclude pattern %q is invalid: %v", raw, err)
			}
			r.basename = !strings.Contains(p, "/")
		} else {
			r.dirOnly = true
		}
		rules = append(rules, r)
	}
	return rules, nil
}

func (r excludeRule) match(rel string, isDir bool) bool {
	if !r.hasGlob {
		return rel == r.pattern || strings.HasPrefix(rel, r.pattern+"/")
	}
	if ok, _ := path.Match(r.pattern, rel); ok {
		return true
	}
	if r.basename {
		if ok, _ := path.Match(r.pattern, path.Base(rel)); ok {
			return true
		}
	}
	return false
}

func isCrewCompatSegment(seg string) bool {
	return strings.EqualFold(seg, ".crewcompat")
}

// excludedPath reports whether rel (slash separated, relative to gameDir)
// should be skipped: any ".crewcompat" segment is always skipped, then the
// user-supplied exclude patterns apply.
func excludedPath(rules []excludeRule, rel string, isDir bool) bool {
	for _, seg := range strings.Split(rel, "/") {
		if isCrewCompatSegment(seg) {
			return true
		}
	}
	for _, r := range rules {
		if r.match(rel, isDir) {
			return true
		}
	}
	return false
}

func hashFile(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func parseAppID(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("steamAppId is required")
	}
	v, err := strconv.ParseUint(s, 10, 32)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("steamAppId %q must be a positive decimal integer in 1..4294967295", s)
	}
	return uint32(v), nil
}

// ManifestFromDir scans gameDir and builds a validated manifest (files sorted
// by path, each with size and SHA-256). ".crewcompat" directories and
// opts.Exclude matches are skipped. opts.Executable/opts.WorkingDir are
// resolved case-insensitively against the scanned files and rewritten to the
// actual on-disk spelling. gameDir is the game root; manifest paths are
// prefixed with "game/".
func ManifestFromDir(gameDir string, opts BuildOptions) (*Manifest, error) {
	absDir, err := filepath.Abs(gameDir)
	if err != nil {
		return nil, wrapError(CodeInvalidArgument, err, "invalid game directory %q: %v", gameDir, err)
	}
	st, err := os.Stat(absDir)
	if err != nil {
		return nil, wrapError(CodeInvalidArgument, err, "game directory %q: %v", gameDir, err)
	}
	if !st.IsDir() {
		return nil, newError(CodeInvalidArgument, "game directory %q is not a directory", gameDir)
	}
	rules, err := compileExcludes(opts.Exclude)
	if err != nil {
		return nil, err
	}
	appID, err := parseAppID(opts.AppID)
	if err != nil {
		return nil, newError(CodeInvalidArgument, "%v", err)
	}
	mode := opts.Mode
	if mode == "" {
		mode = ModePrepared
	}
	if mode != ModePrepared && mode != ModeSource {
		return nil, newError(CodeInvalidArgument, "mode %q is invalid (must be %q or %q)", opts.Mode, ModePrepared, ModeSource)
	}
	generator := opts.Generator
	if generator == "" {
		generator = DefaultGenerator
	}
	gbeRelease := opts.GbeRelease
	if gbeRelease == "" {
		gbeRelease = DefaultGBERelease
	}
	createdAt := opts.CreatedAt
	if createdAt == "" {
		createdAt = time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	} else {
		if _, err := time.Parse(time.RFC3339, createdAt); err != nil {
			return nil, newError(CodeInvalidArgument, "createdAt %q is not an RFC3339 timestamp", createdAt)
		}
	}
	installed := mode == ModePrepared
	if opts.Installed != nil {
		installed = *opts.Installed
	}
	l := DefaultLimits()

	var entries []FileEntry
	walkErr := filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relOS, err := filepath.Rel(absDir, p)
		if err != nil {
			return err
		}
		if relOS == "." {
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if d.IsDir() {
			if excludedPath(rules, rel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if excludedPath(rules, rel, false) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return newError(CodeUnsupportedEntry, "game directory contains a symlink %q; symlinks are not supported in CrewPack", rel)
		}
		if !info.Mode().IsRegular() {
			return newError(CodeUnsupportedEntry, "game directory contains a non-regular file %q (%s); only regular files are supported", rel, info.Mode())
		}
		if err := validateGameRelPath(rel, l); err != nil {
			return newError(CodeUnsafePath, "file %q in game directory cannot be packed: %v", rel, err)
		}
		size, sum, err := hashFile(p)
		if err != nil {
			return wrapError(CodeIO, err, "reading %q: %v", rel, err)
		}
		entries = append(entries, FileEntry{Path: gamePrefix + rel, Size: size, SHA256: sum})
		return nil
	})
	if walkErr != nil {
		var ce *Error
		if errors.As(walkErr, &ce) {
			return nil, ce
		}
		return nil, wrapError(CodeIO, walkErr, "scanning game directory %q: %v", gameDir, walkErr)
	}
	if len(entries) == 0 {
		return nil, newError(CodeInvalidArgument, "game directory %q contains no files", gameDir)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	// Resolve executable (case-insensitive against scanned entries).
	exeRel := strings.ReplaceAll(opts.Executable, "\\", "/")
	exeRel = strings.TrimPrefix(exeRel, "./")
	if exeRel == "" {
		return nil, newError(CodeInvalidArgument, "launch executable is required")
	}
	resolvedExe, ok := resolvePathCaseInsensitive(entries, exeRel)
	if !ok {
		return nil, newError(CodeExecutableMissing, "launch executable %q not found in game directory %q", opts.Executable, gameDir)
	}
	// Resolve working directory (default ".").
	wd := strings.ReplaceAll(opts.WorkingDir, "\\", "/")
	wd = strings.TrimPrefix(wd, "./")
	if wd == "" {
		wd = "."
	}
	resolvedWD := "."
	if wd != "." {
		wd = strings.TrimSuffix(wd, "/")
		wdSegs := strings.Split(wd, "/")
		found := false
		for _, e := range entries {
			rel := strings.TrimPrefix(e.Path, gamePrefix)
			segs := strings.Split(rel, "/")
			if len(segs) <= len(wdSegs) {
				continue
			}
			match := true
			for i := range wdSegs {
				if !strings.EqualFold(segs[i], wdSegs[i]) {
					match = false
					break
				}
			}
			if match {
				resolvedWD = strings.Join(segs[:len(wdSegs)], "/")
				found = true
				break
			}
		}
		if !found {
			return nil, newError(CodeInvalidArgument, "workingDir %q does not exist under game directory %q", opts.WorkingDir, gameDir)
		}
	}

	args := append([]string{}, opts.Args...)
	if args == nil {
		args = []string{}
	}
	m := &Manifest{
		FormatVersion: FormatVersion,
		GameID:        opts.GameID,
		Title:         opts.Title,
		Version:       opts.Version,
		Mode:          mode,
		Platform:      PlatformWin64,
		SteamAppID:    appID,
		Launch: Launch{
			Executable: resolvedExe,
			WorkingDir: resolvedWD,
			Args:       args,
		},
		Compatibility: Compatibility{
			Type:       CompatTypeGBE,
			Installed:  installed,
			GbeRelease: gbeRelease,
		},
		Files:     entries,
		Notes:     opts.Notes,
		CreatedAt: createdAt,
		Generator: generator,
	}
	if err := ValidateManifest(m); err != nil {
		return nil, err
	}
	return m, nil
}

// resolvePathCaseInsensitive finds the actual spelling of rel among entries.
// Exact match wins; otherwise a unique case-insensitive match is used.
func resolvePathCaseInsensitive(entries []FileEntry, rel string) (string, bool) {
	want := gamePrefix + rel
	lower := strings.ToLower(want)
	match := ""
	count := 0
	for _, e := range entries {
		if e.Path == want {
			return rel, true
		}
		if strings.ToLower(e.Path) == lower {
			match = strings.TrimPrefix(e.Path, gamePrefix)
			count++
		}
	}
	if count == 1 {
		return match, true
	}
	return "", false
}
