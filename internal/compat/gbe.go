package compat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

// GbeInstallEntry is one entry of a gbe.json "modes.<mode>" array.
// Required defaults to true when omitted; use "required": false for optional
// files (missing optional files are skipped).
type GbeInstallEntry struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Role     string `json:"role"`
	Required *bool  `json:"required,omitempty"`
}

// GbeDescriptor is the optional gbe.json description of a GBE payload
// directory (docs/CONTRACT.md 4.2, docs/GBE_COMPAT.md).
type GbeDescriptor struct {
	Release string                       `json:"release"`
	Source  string                       `json:"source"`
	Fixture *bool                        `json:"fixture,omitempty"`
	Modes   map[string][]GbeInstallEntry `json:"modes"`
	Fonts   []string                     `json:"fonts"`
}

// PayloadFile is one resolved payload file to install into the game dir.
type PayloadFile struct {
	From    string // relative path inside the payload directory
	To      string // relative path inside the game directory
	Role    string
	AbsPath string
	Size    int64
	SHA256  string
}

// PayloadFont is one font file copied to steam_settings/fonts.
type PayloadFont struct {
	Name    string
	AbsPath string
	Size    int64
	SHA256  string
}

// PayloadMode describes one installable mode of a payload.
type PayloadMode struct {
	Declared        bool
	Files           []PayloadFile
	MissingRequired []string // "from (to)" for required entries that do not exist
}

// Available reports whether the mode is declared and all required files exist.
func (m *PayloadMode) Available() bool {
	return m != nil && m.Declared && len(m.MissingRequired) == 0
}

// Payload is a validated GBE payload directory plus its description.
type Payload struct {
	Dir        string
	Release    string // declared (gbe.json) or inferred from the dir name; may be ""
	SourceKind string // "fixture" or "upstream"
	Source     string
	Descriptor bool // true when gbe.json was used
	Modes      map[string]*PayloadMode
	Fonts      []PayloadFont
}

// PayloadOptions controls payload directory resolution.
type PayloadOptions struct {
	GBEDir     string // explicit directory (--gbe-dir)
	GBERelease string // explicit release (--gbe-release)
	ExeDir     string // directory of the crew-compat executable (for the fallback); empty = os.Executable()
}

var releaseRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var dateReleaseRe = regexp.MustCompile(`(\d{4}_\d{2}_\d{2})`)

func validateRelease(release string) error {
	if !releaseRe.MatchString(release) {
		return fmt.Errorf("release %q is invalid (must match [A-Za-z0-9][A-Za-z0-9._-]{0,63})", release)
	}
	return nil
}

// Default entries for an upstream release/ directory without gbe.json
// (CONTRACT 4.2; layout verified against the real release-2026_09_27).
func defaultModeEntries() map[string][]GbeInstallEntry {
	req := func(v bool) *bool { return &v }
	return map[string][]GbeInstallEntry{
		ModeRegular: {
			{From: "regular/x64/steam_api64.dll", To: "steam_api64.dll", Role: RoleSteamAPIEmu, Required: req(true)},
		},
		ModeSteamClient: {
			{From: "steamclient_experimental/steamclient.dll", To: "steamclient.dll", Role: RoleSteamClientEmu, Required: req(true)},
			{From: "steamclient_experimental/steamclient64.dll", To: "steamclient64.dll", Role: RoleSteamClientEmu, Required: req(true)},
			{From: "steamclient_experimental/GameOverlayRenderer.dll", To: "GameOverlayRenderer.dll", Role: RoleOverlay, Required: req(true)},
			{From: "steamclient_experimental/GameOverlayRenderer64.dll", To: "GameOverlayRenderer64.dll", Role: RoleOverlay, Required: req(true)},
			{From: "steamclient_experimental/steamclient_loader_x64.exe", To: "steamclient_loader_x64.exe", Role: RoleLoader, Required: req(true)},
			{From: "steamclient_experimental/steamclient_loader_x86.exe", To: "steamclient_loader_x86.exe", Role: RoleLoaderX86, Required: req(false)},
			{From: "steamclient_experimental/extra_dlls/steamclient_extra_x64.dll", To: "extra_dlls/steamclient_extra_x64.dll", Role: RoleExtra, Required: req(false)},
			{From: "steamclient_experimental/extra_dlls/steamclient_extra_x86.dll", To: "extra_dlls/steamclient_extra_x86.dll", Role: RoleExtra, Required: req(false)},
		},
	}
}

// ResolveGBEDir determines the GBE payload directory:
//
//	explicit --gbe-dir (or CREW_GBE_DIR) ->
//	%LOCALAPPDATA%/CrewPlatform/gbe/<release> ->
//	<exe dir>/gbe/<release>
//
// release defaults to DefaultGBERelease when neither --gbe-release nor a
// default-worthy value is available.
func ResolveGBEDir(opts PayloadOptions) (string, error) {
	if opts.GBEDir == "" {
		opts.GBEDir = os.Getenv("CREW_GBE_DIR")
	}
	if opts.GBEDir != "" {
		abs, err := filepath.Abs(opts.GBEDir)
		if err != nil {
			return "", wrapErr(CodeInvalidArgument, err, "invalid GBE payload directory %q: %v", opts.GBEDir, err)
		}
		st, err := os.Stat(abs)
		if err != nil || !st.IsDir() {
			return "", newErr(CodeGBEDirNotFound, "GBE payload directory %q does not exist or is not a directory", opts.GBEDir)
		}
		return abs, nil
	}
	release := opts.GBERelease
	if release == "" {
		release = DefaultGBERelease
	}
	if err := validateRelease(release); err != nil {
		return "", newErr(CodeOptionInvalid, "--gbe-release: %v", err)
	}
	var candidates []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates, filepath.Join(local, "CrewPlatform", "gbe", release))
	}
	exeDir := opts.ExeDir
	if exeDir == "" {
		if exe, err := os.Executable(); err == nil {
			exeDir = filepath.Dir(exe)
		}
	}
	if exeDir != "" {
		candidates = append(candidates, filepath.Join(exeDir, "gbe", release))
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if st, err := os.Stat(abs); err == nil && st.IsDir() {
			return abs, nil
		}
	}
	return "", newErr(CodeGBEDirNotFound, "GBE payload directory for release %q was not found (looked in: %s); pass --gbe-dir <dir> or set CREW_GBE_DIR", release, strings.Join(candidates, ", "))
}

// LoadPayload resolves the payload directory, reads and validates gbe.json
// (or applies the default upstream release/ mapping) and hashes every selected
// file. An explicit opts.GBERelease overrides the payload's declared release.
func LoadPayload(opts PayloadOptions) (*Payload, error) {
	if opts.GBERelease != "" {
		if err := validateRelease(opts.GBERelease); err != nil {
			return nil, newErr(CodeOptionInvalid, "--gbe-release: %v", err)
		}
	}
	dir, err := ResolveGBEDir(opts)
	if err != nil {
		return nil, err
	}
	p, err := loadGbePayload(dir)
	if err != nil {
		return nil, err
	}
	if opts.GBERelease != "" {
		p.Release = opts.GBERelease
	}
	return p, nil
}

// inferReleaseFromDir looks for a YYYY_MM_DD date in the directory name (for
// example "fixture-gbe-2026_09_27" -> "2026_09_27").
func inferReleaseFromDir(dir string) string {
	base := filepath.Base(dir)
	matches := dateReleaseRe.FindAllStringSubmatch(base, -1)
	if len(matches) > 0 {
		return matches[len(matches)-1][1]
	}
	return ""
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

func isRegularFile(path string) (bool, error) {
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return st.Mode().IsRegular(), nil
}

func firstSegment(p string) string {
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return p
}

// validatePayloadTarget validates a path inside the game directory that a
// payload file will be written to. It refuses steam_settings/ and .crewcompat/
// so payloads cannot clobber generated config or state/backup files.
func validatePayloadTarget(to, what string) error {
	if err := crewpack.ValidateSafePath(to); err != nil {
		return newErr(CodeGBEPayloadInvalid, "%s %q is not a safe relative path: %v", what, to, err)
	}
	first := strings.ToLower(firstSegment(to))
	if first == SteamSettingsDir || first == StateDirName {
		return newErr(CodeGBEPayloadInvalid, "%s %q targets the reserved directory %q", what, to, firstSegment(to))
	}
	return nil
}

func validatePayloadSource(from, what string) error {
	if err := crewpack.ValidateSafePath(from); err != nil {
		return newErr(CodeGBEPayloadInvalid, "%s %q is not a safe relative path: %v", what, from, err)
	}
	return nil
}

func isSteamAPIName(to string) bool {
	return strings.EqualFold(to, "steam_api64.dll") || strings.EqualFold(to, "steam_api.dll")
}

// isExtraFile reports whether a payload entry belongs to the optional
// extra_dlls/ injection folder (copied only with --inject-extra).
func isExtraFile(f PayloadFile) bool {
	if strings.EqualFold(f.Role, RoleExtra) {
		return true
	}
	return strings.EqualFold(firstSegment(f.To), ExtraDLLsDirName)
}

func (p *Payload) buildMode(mode string, entries []GbeInstallEntry) (*PayloadMode, error) {
	pm := &PayloadMode{Declared: len(entries) > 0}
	if len(entries) == 0 {
		return pm, nil
	}
	usedTo := map[string]string{}
	for i, e := range entries {
		what := fmt.Sprintf("mode %q entry[%d]", mode, i)
		if e.From == "" || e.To == "" {
			return nil, newErr(CodeGBEPayloadInvalid, "%s: from and to are required", what)
		}
		if err := validatePayloadSource(e.From, what+" from"); err != nil {
			return nil, err
		}
		if err := validatePayloadTarget(e.To, what+" to"); err != nil {
			return nil, err
		}
		role := e.Role
		if role == "" {
			role = "payload"
		}
		required := true
		if e.Required != nil {
			required = *e.Required
		}
		lower := strings.ToLower(e.To)
		if prev, dup := usedTo[lower]; dup {
			return nil, newErr(CodeGBEPayloadInvalid, "%s: target %q collides with %s (case-insensitive)", what, e.To, prev)
		}
		usedTo[lower] = what
		if mode == ModeSteamClient && isSteamAPIName(e.To) {
			return nil, newErr(CodeGBEPayloadInvalid, "%s: steamclient mode must keep the original %s (to=%q is not allowed)", what, e.To, e.To)
		}
		src := filepath.Join(p.Dir, filepath.FromSlash(e.From))
		ok, err := isRegularFile(src)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot inspect payload file %q: %v", src, err)
		}
		if !ok {
			if required {
				pm.MissingRequired = append(pm.MissingRequired, fmt.Sprintf("%s (to %s)", e.From, e.To))
			}
			continue
		}
		size, sum, err := hashFile(src)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot read payload file %q: %v", src, err)
		}
		pm.Files = append(pm.Files, PayloadFile{From: e.From, To: e.To, Role: role, AbsPath: src, Size: size, SHA256: sum})
	}
	return pm, nil
}

// loadGbePayload reads gbe.json from dir (if present) or applies the default
// upstream release/ mapping, validates everything and hashes each existing
// selected file. Missing required files are recorded per mode and reported
// when that mode is selected.
func loadGbePayload(dir string) (*Payload, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, wrapErr(CodeInvalidArgument, err, "invalid GBE payload directory %q: %v", dir, err)
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return nil, newErr(CodeGBEDirNotFound, "GBE payload directory %q does not exist or is not a directory", dir)
	}
	p := &Payload{Dir: abs, SourceKind: "upstream", Modes: map[string]*PayloadMode{}}
	descPath := filepath.Join(abs, "gbe.json")
	descInfo, statErr := os.Lstat(descPath)
	hasDescriptor := false
	if statErr == nil {
		if !descInfo.Mode().IsRegular() {
			return nil, newErr(CodeGBEPayloadInvalid, "%q exists but is not a regular file", descPath)
		}
		hasDescriptor = true
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return nil, wrapErr(CodeIO, statErr, "cannot inspect %q: %v", descPath, statErr)
	}

	if hasDescriptor {
		if descInfo.Size() > 1<<20 {
			return nil, newErr(CodeGBEPayloadInvalid, "%q is too large (%d bytes, limit 1 MiB)", descPath, descInfo.Size())
		}
		data, err := os.ReadFile(descPath)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot read %q: %v", descPath, err)
		}
		var d GbeDescriptor
		if err := json.Unmarshal(data, &d); err != nil {
			return nil, newErr(CodeGBEPayloadInvalid, "%q is not valid JSON: %v", descPath, err)
		}
		if d.Release != "" {
			if err := validateRelease(d.Release); err != nil {
				return nil, newErr(CodeGBEPayloadInvalid, "%q: %v", descPath, err)
			}
		}
		p.Descriptor = true
		p.Release = d.Release
		p.Source = d.Source
		if d.Fixture != nil {
			if *d.Fixture {
				p.SourceKind = "fixture"
			} else {
				p.SourceKind = "upstream"
			}
		} else if strings.Contains(strings.ToLower(d.Source), "fixture") {
			p.SourceKind = "fixture"
		}
		declared := 0
		for mode, entries := range d.Modes {
			if mode != ModeRegular && mode != ModeSteamClient {
				return nil, newErr(CodeGBEPayloadInvalid, "%q: unsupported mode %q in \"modes\" (allowed: %q, %q)", descPath, mode, ModeRegular, ModeSteamClient)
			}
			pm, err := p.buildMode(mode, entries)
			if err != nil {
				return nil, err
			}
			if pm.Declared {
				p.Modes[mode] = pm
				declared++
			}
		}
		if declared == 0 {
			return nil, newErr(CodeGBEPayloadInvalid, "%q: \"modes\" declares no installable mode (expected non-empty %q and/or %q arrays)", descPath, ModeRegular, ModeSteamClient)
		}
		fonts, err := collectFonts(abs, d.Fonts)
		if err != nil {
			return nil, err
		}
		p.Fonts = fonts
		return p, nil
	}

	// No gbe.json: default mapping over the upstream release/ layout.
	defaults := defaultModeEntries()
	regularDir := filepath.Join(abs, "regular")
	steamClientDir := filepath.Join(abs, "steamclient_experimental")
	hasRegular := dirExists(regularDir)
	hasSteamClient := dirExists(steamClientDir)
	if !hasRegular && !hasSteamClient {
		return nil, newErr(CodeGBEPayloadInvalid, "no gbe.json found in %q and neither \"regular/\" nor \"steamclient_experimental/\" exists there; not a recognised upstream gbe_fork release directory", abs)
	}
	if hasRegular {
		pm, err := p.buildMode(ModeRegular, defaults[ModeRegular])
		if err != nil {
			return nil, err
		}
		p.Modes[ModeRegular] = pm
	}
	if hasSteamClient {
		pm, err := p.buildMode(ModeSteamClient, defaults[ModeSteamClient])
		if err != nil {
			return nil, err
		}
		p.Modes[ModeSteamClient] = pm
	}
	p.Release = inferReleaseFromDir(abs)
	return p, nil
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// collectFonts expands the gbe.json "fonts" glob patterns (e.g. "fonts/*")
// into the sorted list of font files to copy to steam_settings/fonts.
func collectFonts(dir string, patterns []string) ([]PayloadFont, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	seen := map[string]string{}
	var fonts []PayloadFont
	for pi, raw := range patterns {
		pattern := strings.ReplaceAll(raw, "\\", "/")
		if pattern == "" {
			return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: empty pattern", pi)
		}
		if strings.HasPrefix(pattern, "/") || strings.Contains(pattern, ":") {
			return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: pattern %q must be relative", pi, raw)
		}
		for _, seg := range strings.Split(pattern, "/") {
			if seg == ".." || seg == "" {
				return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: pattern %q contains an invalid segment", pi, raw)
			}
		}
		for _, r := range pattern {
			if r < 0x20 || r == 0x7f {
				return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: pattern %q contains a control character", pi, raw)
			}
		}
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pattern)))
		if err != nil {
			return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: invalid pattern %q: %v", pi, raw, err)
		}
		sort.Strings(matches)
		for _, m := range matches {
			info, err := os.Lstat(m)
			if err != nil {
				return nil, wrapErr(CodeIO, err, "cannot inspect font file %q: %v", m, err)
			}
			if !info.Mode().IsRegular() {
				continue
			}
			name := filepath.Base(m)
			if err := crewpack.ValidateSafePath(name); err != nil {
				return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: font file name %q is not safe: %v", pi, name, err)
			}
			if prev, dup := seen[name]; dup {
				return nil, newErr(CodeGBEPayloadInvalid, "gbe.json fonts[%d]: font %q matches multiple files (%q and %q)", pi, name, prev, m)
			}
			size, sum, err := hashFile(m)
			if err != nil {
				return nil, wrapErr(CodeIO, err, "cannot read font file %q: %v", m, err)
			}
			seen[name] = m
			fonts = append(fonts, PayloadFont{Name: name, AbsPath: m, Size: size, SHA256: sum})
		}
	}
	sort.Slice(fonts, func(i, j int) bool { return fonts[i].Name < fonts[j].Name })
	return fonts, nil
}

// selectFontOverride picks the Font_Override value: an explicit --font (base
// name) if given, otherwise the first .ttf/.otf font in the payload, otherwise
// "".
func selectFontOverride(explicit string, fonts []PayloadFont) string {
	if explicit != "" {
		return explicit
	}
	for _, f := range fonts {
		ext := strings.ToLower(filepath.Ext(f.Name))
		if ext == ".ttf" || ext == ".otf" {
			return f.Name
		}
	}
	return ""
}

// resolveFontName normalises --font to a bare file name.
func resolveFontName(font string) (string, error) {
	font = strings.TrimSpace(font)
	if font == "" {
		return "", nil
	}
	font = strings.ReplaceAll(font, "\\", "/")
	font = filepath.Base(font)
	if font == "" || font == "." || font == ".." {
		return "", newErr(CodeOptionInvalid, "--font %q is not a valid font file name", font)
	}
	for _, r := range font {
		if r < 0x20 || r == 0x7f {
			return "", newErr(CodeOptionInvalid, "--font contains a control character")
		}
	}
	if len(font) > 128 {
		return "", newErr(CodeOptionInvalid, "--font file name is too long (%d bytes, limit 128)", len(font))
	}
	return font, nil
}

// SelectMode resolves the requested installation mode against the payload.
//   - auto: overlay && steamclient available -> steamclient; else regular
//     available -> regular; else error.
//   - regular / steamclient: the mode must be declared and have all required
//     files present.
//
// Extra (extra_dlls) entries are removed unless injectExtra is true.
func (p *Payload) SelectMode(requested string, overlay, injectExtra bool) (mode string, files []PayloadFile, err error) {
	describe := func(m string) string {
		pm := p.Modes[m]
		if pm == nil || !pm.Declared {
			return fmt.Sprintf("%s: not provided by payload", m)
		}
		if len(pm.MissingRequired) > 0 {
			return fmt.Sprintf("%s: missing required file(s) %s", m, strings.Join(pm.MissingRequired, ", "))
		}
		return m + ": available"
	}
	switch requested {
	case "", ModeAuto:
		if overlay && p.Modes[ModeSteamClient].Available() {
			mode = ModeSteamClient
		} else if p.Modes[ModeRegular].Available() {
			mode = ModeRegular
		} else {
			return "", nil, newErr(CodeGBEPayloadInvalid, "payload %q provides no usable mode (overlay=%v; %s; %s)", p.Dir, overlay, describe(ModeSteamClient), describe(ModeRegular))
		}
	case ModeRegular, ModeSteamClient:
		pm := p.Modes[requested]
		if pm == nil || !pm.Declared {
			return "", nil, newErr(CodeGBEPayloadInvalid, "payload %q does not provide mode %q (%s)", p.Dir, requested, describe(requested))
		}
		if len(pm.MissingRequired) > 0 {
			return "", nil, newErr(CodeGBEPayloadInvalid, "payload %q mode %q is missing required file(s): %s", p.Dir, requested, strings.Join(pm.MissingRequired, ", "))
		}
		mode = requested
	default:
		return "", nil, newErr(CodeOptionInvalid, "--mode %q is invalid (must be %s, %s or %s)", requested, ModeAuto, ModeRegular, ModeSteamClient)
	}
	pm := p.Modes[mode]
	for _, f := range pm.Files {
		if isExtraFile(f) && !injectExtra {
			continue
		}
		files = append(files, f)
	}
	if mode == ModeSteamClient {
		hasLoader := false
		for _, f := range files {
			if strings.EqualFold(f.Role, RoleLoader) {
				hasLoader = true
				break
			}
		}
		if !hasLoader {
			return "", nil, newErr(CodeGBEPayloadInvalid, "payload %q mode %q has no entry with role %q; cannot determine the loader executable", p.Dir, mode, RoleLoader)
		}
	}
	return mode, files, nil
}

// loaderFromFiles returns the loader target (relative to the game dir) of the
// selected steamclient files.
func loaderFromFiles(files []PayloadFile) string {
	for _, f := range files {
		if strings.EqualFold(f.Role, RoleLoader) {
			return f.To
		}
	}
	return ""
}
