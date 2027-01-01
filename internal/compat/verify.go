package compat

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// issueList collects unique issues while preserving order.
type issueList struct {
	seen  map[string]bool
	items []string
}

func newIssueList() *issueList {
	return &issueList{seen: map[string]bool{}}
}

func (l *issueList) add(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if l.seen[s] {
		return
	}
	l.seen[s] = true
	l.items = append(l.items, s)
}

func (l *issueList) list() []string {
	if l.items == nil {
		return []string{}
	}
	return l.items
}

// expectedSettingsFiles lists the generated steam_settings files (relative to
// steam_settings/) that must exist for the given options.
func expectedSettingsFiles(opts Options) []string {
	names := []string{SteamAppIDFile, ConfigMainINI, ConfigUserINI, ConfigAppINI, ConfigOverlayINI, SupportedLangFile}
	if opts.AutoAcceptInvite {
		names = append(names, AutoAcceptFile)
	}
	return names
}

// verifyState checks an existing installation described by state (which must
// already have passed readStateFile/validateStateShape). It returns a
// deduplicated list of human-readable issues; an empty list means healthy.
func verifyState(gameDir string, state *State) []string {
	issues := newIssueList()
	stateDir := filepath.Join(gameDir, StateDirName)
	backupDir := filepath.Join(stateDir, BackupDirName)

	// 1. Installed files: presence, type, size and SHA-256.
	for i := range state.Files {
		f := state.Files[i]
		target := filepath.Join(gameDir, filepath.FromSlash(f.Path))
		info, err := os.Lstat(target)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				issues.add("file_missing: %s", f.Path)
			} else {
				issues.add("file_unreadable: %s (%v)", f.Path, err)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			issues.add("file_not_regular: %s", f.Path)
			continue
		}
		size, sum, err := hashFile(target)
		if err != nil {
			issues.add("file_unreadable: %s (%v)", f.Path, err)
			continue
		}
		if size != f.Size {
			issues.add("file_size_mismatch: %s (state %d, actual %d)", f.Path, f.Size, size)
		} else if sum != f.SHA256 {
			issues.add("file_hash_mismatch: %s (state %s, actual %s)", f.Path, f.SHA256, sum)
		}
		if f.BackedUp {
			bp := filepath.Join(backupDir, filepath.FromSlash(f.Path))
			binfo, berr := os.Lstat(bp)
			if berr != nil || !binfo.Mode().IsRegular() {
				issues.add("backup_missing: %s", f.Path)
			}
		}
	}
	if state.SteamSettingsExisted {
		info, err := os.Lstat(filepath.Join(backupDir, SteamSettingsDir))
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			issues.add("backup_missing: %s", SteamSettingsDir)
		}
	}

	// 2. configFiles listed in state must exist.
	for _, cf := range state.ConfigFiles {
		target := filepath.Join(gameDir, filepath.FromSlash(cf))
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			issues.add("config_file_missing: %s", cf)
		}
	}

	// 3. steam_settings key files must exist and carry the expected keys.
	settingsDir := filepath.Join(gameDir, SteamSettingsDir)
	opts := state.Options
	existing := map[string]bool{}
	for _, name := range expectedSettingsFiles(opts) {
		p := filepath.Join(settingsDir, name)
		if _, ok := existing[name]; ok {
			continue
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			existing[name] = false
			issues.add("config_file_missing: %s/%s", SteamSettingsDir, name)
			continue
		}
		existing[name] = true
	}
	readSettings := func(name string) ([]byte, bool) {
		data, err := os.ReadFile(filepath.Join(settingsDir, name))
		if err != nil {
			return nil, false
		}
		return data, true
	}
	if data, ok := readSettings(SteamAppIDFile); ok {
		if got := strings.TrimSpace(string(data)); got != strconv.FormatUint(uint64(state.AppID), 10) {
			issues.add("config_invalid: %s/%s: expected appid %d, got %q", SteamSettingsDir, SteamAppIDFile, state.AppID, got)
		}
	}
	if data, ok := readSettings(ConfigMainINI); ok {
		doc := parseINI(data)
		checkINIValue(issues, ConfigMainINI, doc, "main::general", "matchmaking_server_list_actual_type", "0")
		checkINIValue(issues, ConfigMainINI, doc, "main::connectivity", "disable_lan_only", "0")
		checkINIValue(issues, ConfigMainINI, doc, "main::connectivity", "disable_networking", "0")
		checkINIValue(issues, ConfigMainINI, doc, "main::connectivity", "offline", "0")
		checkINIValue(issues, ConfigMainINI, doc, "main::connectivity", "listen_port", strconv.Itoa(opts.ListenPort))
	}
	if data, ok := readSettings(ConfigUserINI); ok {
		doc := parseINI(data)
		checkINIValue(issues, ConfigUserINI, doc, "user::general", "account_name", opts.AccountName)
		checkINIValue(issues, ConfigUserINI, doc, "user::general", "language", opts.Language)
	}
	if data, ok := readSettings(ConfigOverlayINI); ok {
		doc := parseINI(data)
		want := "0"
		if opts.Overlay {
			want = "1"
		}
		checkINIValue(issues, ConfigOverlayINI, doc, "overlay::general", "enable_experimental_overlay", want)
		checkINIValue(issues, ConfigOverlayINI, doc, "overlay::general", "disable_achievement_progress", "1")
		checkKeyCombo(issues, doc, "overlay::hotkeys", "key_combo", DefaultOverlayKey)
		font, hasFont := doc.get("overlay::appearance", "Font_Override")
		if !hasFont {
			issues.add("config_invalid: %s/%s: missing [overlay::appearance] Font_Override", SteamSettingsDir, ConfigOverlayINI)
		} else if opts.Font != "" && font != opts.Font {
			issues.add("config_invalid: %s/%s: [overlay::appearance] Font_Override: expected %q, got %q", SteamSettingsDir, ConfigOverlayINI, opts.Font, font)
		}
	}
	if data, ok := readSettings(SupportedLangFile); ok {
		got := splitLanguages(string(data))
		if !sameStringSet(got, opts.SupportedLanguages) {
			issues.add("config_invalid: %s/%s: expected languages %v, got %v", SteamSettingsDir, SupportedLangFile, opts.SupportedLanguages, got)
		}
	}

	// 4. steamclient mode: ColdClientLoader.ini fields and loader file.
	if state.Mode == ModeSteamClient {
		spec := expectedColdClientSpec(state)
		data, err := os.ReadFile(filepath.Join(gameDir, ColdClientIniName))
		if err != nil {
			issues.add("coldclient_ini_missing: %s", ColdClientIniName)
		} else {
			verifyColdClientINI(issues, data, spec)
		}
	}
	return issues.list()
}

func expectedColdClientSpec(state *State) coldClientSpec {
	wd := state.LaunchWorkingDir
	if wd == "" {
		wd = "."
	}
	dlls := ""
	if state.Options.InjectExtra {
		dlls = ExtraDLLsDirName
	}
	return coldClientSpec{
		Exe:                state.LaunchExecutable,
		WorkingDir:         wd,
		Args:               state.LaunchArgs,
		AppID:              state.AppID,
		DllsToInjectFolder: dlls,
	}
}

func checkINIValue(issues *issueList, fileName string, doc *iniDoc, section, key, want string) {
	got, ok := doc.get(section, key)
	if !ok {
		issues.add("config_invalid: %s/%s: missing [%s] %s (expected %q)", SteamSettingsDir, fileName, section, key, want)
		return
	}
	if got != want {
		issues.add("config_invalid: %s/%s: [%s] %s: expected %q, got %q", SteamSettingsDir, fileName, section, key, want, got)
	}
}

func checkKeyCombo(issues *issueList, doc *iniDoc, section, key, want string) {
	got, ok := doc.get(section, key)
	if !ok {
		issues.add("config_invalid: %s/%s: missing [%s] %s (expected %q)", SteamSettingsDir, ConfigOverlayINI, section, key, want)
		return
	}
	norm := strings.Join(strings.Fields(got), " ")
	if !strings.EqualFold(norm, strings.Join(strings.Fields(want), " ")) {
		issues.add("config_invalid: %s/%s: [%s] %s: expected %q, got %q", SteamSettingsDir, ConfigOverlayINI, section, key, want, got)
	}
}

// verifyColdClientINI compares ColdClientLoader.ini against the values that
// would be generated from state.
func verifyColdClientINI(issues *issueList, data []byte, spec coldClientSpec) {
	doc := parseINI(data)
	wd := spec.WorkingDir
	if wd == "" {
		wd = "."
	}
	runDir := wd
	if runDir != "." {
		runDir = windowsPath(runDir)
	}
	want := []struct{ section, key, value string }{
		{"SteamClient", "Exe", windowsPath(spec.Exe)},
		{"SteamClient", "ExeRunDir", runDir},
		{"SteamClient", "ExeCommandLine", formatExeCommandLine(spec.Args)},
		{"SteamClient", "AppId", strconv.FormatUint(uint64(spec.AppID), 10)},
		{"SteamClient", "SteamClientDll", "steamclient.dll"},
		{"SteamClient", "SteamClient64Dll", "steamclient64.dll"},
		{"Injection", "ForceInjectSteamClient", "1"},
		{"Injection", "ForceInjectGameOverlayRenderer", "1"},
		{"Injection", "DllsToInjectFolder", spec.DllsToInjectFolder},
		{"Injection", "IgnoreInjectionError", "1"},
		{"Injection", "IgnoreLoaderArchDifference", "0"},
		{"Persistence", "Mode", "0"},
		{"Debug", "ResumeByDebugger", "0"},
	}
	for _, w := range want {
		got, ok := doc.get(w.section, w.key)
		if !ok {
			issues.add("coldclient_ini_invalid: [%s] %s is missing (expected %q)", w.section, w.key, w.value)
			continue
		}
		if got != w.value {
			issues.add("coldclient_ini_invalid: [%s] %s: expected %q, got %q", w.section, w.key, w.value, got)
		}
	}
}

func splitLanguages(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sa := append([]string{}, a...)
	sb := append([]string{}, b...)
	sort.Strings(sa)
	sort.Strings(sb)
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

// Verify checks an installation in gameDir and reports issues. A missing
// installation is reported as ok=false with the single issue "state_missing".
func Verify(gameDir string) (*VerifyReport, error) {
	abs, err := absGameDir(gameDir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(statePath(abs)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &VerifyReport{OK: false, Installed: false, Issues: []string{"state_missing"}}, nil
		}
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", statePath(abs), err)
	}
	state, err := readStateFile(abs)
	if err != nil {
		return &VerifyReport{OK: false, Installed: false, Issues: []string{"state_invalid: " + AsError(err).Message}}, nil
	}
	issues := verifyState(abs, state)
	if issues == nil {
		issues = []string{}
	}
	return &VerifyReport{OK: len(issues) == 0, Installed: true, Issues: issues, State: state}, nil
}

// Status returns the summary described in CONTRACT 4.3-7.
func GetStatus(gameDir string) (*Status, error) {
	abs, err := absGameDir(gameDir)
	if err != nil {
		return nil, err
	}
	st := &Status{LaunchVia: LaunchViaDirect, Issues: []string{}}
	if _, err := os.Lstat(statePath(abs)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if _, derr := os.Lstat(filepath.Join(abs, StateDirName)); derr == nil {
				st.Issues = []string{"state_missing"}
			}
			return st, nil
		}
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", statePath(abs), err)
	}
	state, err := readStateFile(abs)
	if err != nil {
		st.Issues = []string{"state_invalid: " + AsError(err).Message}
		return st, nil
	}
	st.Installed = true
	st.GameID = state.GameID
	st.Title = state.Title
	st.GBERelease = state.GBERelease
	overlay := state.Options.Overlay
	st.Overlay = &overlay
	st.AppID = state.AppID
	st.Mode = state.Mode
	st.LaunchVia = state.LaunchVia
	st.Issues = verifyState(abs, state)
	return st, nil
}

// LaunchInfo returns how the client should launch the game (CONTRACT 4.3-7).
func GetLaunchInfo(gameDir string) (*LaunchInfo, error) {
	abs, err := absGameDir(gameDir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(statePath(abs)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &LaunchInfo{OK: true, Installed: false, LaunchVia: LaunchViaDirect}, nil
		}
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", statePath(abs), err)
	}
	state, err := readStateFile(abs)
	if err != nil {
		return nil, err
	}
	info := &LaunchInfo{OK: true, Installed: true, LaunchVia: state.LaunchVia}
	executable := ""
	workingDir := "."
	args := []string{}
	if state.LaunchVia == LaunchViaLoader {
		executable = state.Loader
		if executable == "" {
			executable = DefaultLoaderName
		}
	} else {
		executable = state.LaunchExecutable
		if state.LaunchWorkingDir != "" {
			workingDir = state.LaunchWorkingDir
		}
		if len(state.LaunchArgs) > 0 {
			args = append([]string{}, state.LaunchArgs...)
		}
	}
	info.Executable = &executable
	info.WorkingDir = &workingDir
	info.Args = &args
	return info, nil
}

// absGameDir resolves and validates that gameDir is an existing directory.
func absGameDir(gameDir string) (string, error) {
	if strings.TrimSpace(gameDir) == "" {
		return "", newErr(CodeGameDirInvalid, "--game-dir is required")
	}
	abs, err := filepath.Abs(gameDir)
	if err != nil {
		return "", wrapErr(CodeGameDirInvalid, err, "invalid game directory %q: %v", gameDir, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", wrapErr(CodeGameDirInvalid, err, "game directory %q: %v", gameDir, err)
	}
	if !st.IsDir() {
		return "", newErr(CodeGameDirInvalid, "game directory %q is not a directory", gameDir)
	}
	return abs, nil
}
