package compat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

var (
	sha256Re    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	languageRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	statePathRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

const maxStateBytes = int64(8) << 20

func backupRel(rel string) string {
	return StateDirName + "/" + BackupDirName + "/" + rel
}

// statePath returns <gameDir>/.crewcompat/state.json.
func statePath(gameDir string) string {
	return filepath.Join(gameDir, StateDirName, StateFileName)
}

// readStateFile reads, parses and validates <gameDir>/.crewcompat/state.json.
// Any problem is reported as state_invalid (or io_error for unreadable files).
func readStateFile(gameDir string) (*State, error) {
	p := statePath(gameDir)
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, newErr(CodeStateInvalid, "%s does not exist", p)
		}
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", p, err)
	}
	if !info.Mode().IsRegular() {
		return nil, newErr(CodeStateInvalid, "%s is not a regular file", p)
	}
	if info.Size() > maxStateBytes {
		return nil, newErr(CodeStateInvalid, "%s is too large (%d bytes, limit %d)", p, info.Size(), maxStateBytes)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, wrapErr(CodeIO, err, "cannot read %s: %v", p, err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, newErr(CodeStateInvalid, "%s is not valid JSON: %v", p, err)
	}
	if s.Files == nil {
		s.Files = []StateFile{}
	}
	if s.ConfigFiles == nil {
		s.ConfigFiles = []string{}
	}
	if s.Options.SupportedLanguages == nil {
		s.Options.SupportedLanguages = []string{}
	}
	if s.LaunchArgs == nil {
		s.LaunchArgs = []string{}
	}
	if err := validateStateShape(&s); err != nil {
		return nil, newErr(CodeStateInvalid, "%s: %v", p, err)
	}
	return &s, nil
}

// validateStateShape validates the structural integrity of a state document.
// It is the security boundary for uninstall/repair: every path in state.json
// is re-validated before it is used.
func validateStateShape(s *State) error {
	if s.SchemaVersion != StateSchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d (expected %d)", s.SchemaVersion, StateSchemaVersion)
	}
	if s.AppID == 0 {
		return fmt.Errorf("appId must be a positive integer")
	}
	switch s.Mode {
	case ModeRegular:
		if s.LaunchVia != LaunchViaDirect {
			return fmt.Errorf("launchVia %q is invalid for mode %q (expected %q)", s.LaunchVia, s.Mode, LaunchViaDirect)
		}
		if s.Loader != "" {
			return fmt.Errorf("loader %q must be empty for mode %q", s.Loader, s.Mode)
		}
		if s.ColdClientIni {
			return fmt.Errorf("coldClientIni must be false for mode %q", s.Mode)
		}
	case ModeSteamClient:
		if s.LaunchVia != LaunchViaLoader {
			return fmt.Errorf("launchVia %q is invalid for mode %q (expected %q)", s.LaunchVia, s.Mode, LaunchViaLoader)
		}
		if err := crewpack.ValidateSafePath(s.Loader); err != nil {
			return fmt.Errorf("loader %q is not a safe relative path: %v", s.Loader, err)
		}
		if !s.ColdClientIni {
			return fmt.Errorf("coldClientIni must be true for mode %q", s.Mode)
		}
		if s.LaunchExecutable == "" {
			return fmt.Errorf("launchExecutable is required for mode %q", s.Mode)
		}
	default:
		return fmt.Errorf("mode %q is invalid (must be %q or %q)", s.Mode, ModeRegular, ModeSteamClient)
	}
	if s.GBERelease == "" {
		return fmt.Errorf("gbeRelease must not be empty")
	}
	if s.InstalledAt != "" {
		if _, err := time.Parse(time.RFC3339, s.InstalledAt); err != nil {
			return fmt.Errorf("installedAt %q is not RFC3339", s.InstalledAt)
		}
	}
	if s.UpdatedAt != "" {
		if _, err := time.Parse(time.RFC3339, s.UpdatedAt); err != nil {
			return fmt.Errorf("updatedAt %q is not RFC3339", s.UpdatedAt)
		}
	}
	// Options.
	if s.Options.ListenPort < 1 || s.Options.ListenPort > 65535 {
		return fmt.Errorf("options.listenPort %d is out of range (1..65535)", s.Options.ListenPort)
	}
	if err := validateAccountName(s.Options.AccountName); err != nil {
		return fmt.Errorf("options.accountName: %v", err)
	}
	if err := validateLanguage(s.Options.Language); err != nil {
		return fmt.Errorf("options: %v", err)
	}
	if len(s.Options.SupportedLanguages) == 0 {
		return fmt.Errorf("options.supportedLanguages must not be empty")
	}
	seenLang := map[string]bool{}
	for _, l := range s.Options.SupportedLanguages {
		if err := validateLanguage(l); err != nil {
			return fmt.Errorf("options.supportedLanguages: %v", err)
		}
		if seenLang[l] {
			return fmt.Errorf("options.supportedLanguages contains duplicate %q", l)
		}
		seenLang[l] = true
	}
	if !seenLang[s.Options.Language] {
		return fmt.Errorf("options.language %q is not in options.supportedLanguages", s.Options.Language)
	}
	if s.Options.Font != "" {
		if _, err := resolveFontName(s.Options.Font); err != nil {
			return fmt.Errorf("options.font: %v", err)
		}
	}
	// Files.
	seen := map[string]string{}
	for i := range s.Files {
		f := &s.Files[i]
		if err := crewpack.ValidateSafePath(f.Path); err != nil {
			return fmt.Errorf("files[%d].path %q is not safe: %v", i, f.Path, err)
		}
		if first := strings.ToLower(firstSegment(f.Path)); first == SteamSettingsDir || first == StateDirName {
			return fmt.Errorf("files[%d].path %q targets a reserved directory", i, f.Path)
		}
		lower := strings.ToLower(f.Path)
		if prev, dup := seen[lower]; dup {
			return fmt.Errorf("files[%d].path %q duplicates %q (case-insensitive)", i, f.Path, prev)
		}
		seen[lower] = f.Path
		if strings.TrimSpace(f.Role) == "" {
			return fmt.Errorf("files[%d] %q: role must not be empty", i, f.Path)
		}
		if f.Size < 0 {
			return fmt.Errorf("files[%d] %q: size must not be negative", i, f.Path)
		}
		if !sha256Re.MatchString(f.SHA256) {
			return fmt.Errorf("files[%d] %q: sha256 must be 64 lowercase hex characters", i, f.Path)
		}
		wantBackup := backupRel(f.Path)
		if f.BackedUp {
			if f.BackupPath != wantBackup {
				return fmt.Errorf("files[%d] %q: backupPath %q is invalid (expected %q)", i, f.Path, f.BackupPath, wantBackup)
			}
		} else if f.BackupPath != "" {
			return fmt.Errorf("files[%d] %q: backupPath must be empty when backedUp is false", i, f.Path)
		}
	}
	if s.Options.InjectExtra {
		hasExtra := false
		for _, f := range s.Files {
			if isRoleExtra(f.Role) || strings.EqualFold(firstSegment(f.Path), ExtraDLLsDirName) {
				hasExtra = true
				break
			}
		}
		if !hasExtra {
			return fmt.Errorf("options.injectExtra is true but no extra_dlls file is installed")
		}
	}
	if s.GameID != "" && !validateGameIDPattern(s.GameID) {
		return fmt.Errorf("gameId %q is invalid", s.GameID)
	}
	if s.Mode == ModeSteamClient {
		// steamclient mode must install the loader and the generated
		// ColdClientLoader.ini, both recorded in files.
		hasLoader, hasIni := false, false
		for _, f := range s.Files {
			if strings.EqualFold(f.Role, RoleLoader) && f.Path == s.Loader {
				hasLoader = true
			}
			if f.Path == ColdClientIniName && strings.EqualFold(f.Role, RoleColdClientIni) {
				hasIni = true
			}
		}
		if !hasLoader {
			return fmt.Errorf("files must contain the loader entry %q with role %q", s.Loader, RoleLoader)
		}
		if !hasIni {
			return fmt.Errorf("files must contain %q with role %q", ColdClientIniName, RoleColdClientIni)
		}
		// The loader must not target the game executable and the generated
		// ini is not a payload file: no extra restrictions needed here.
	}
	// Config files.
	seenCfg := map[string]bool{}
	for i, c := range s.ConfigFiles {
		if c == ColdClientIniName {
			if s.Mode != ModeSteamClient {
				return fmt.Errorf("configFiles[%d] %q is only valid in steamclient mode", i, c)
			}
		} else if strings.HasPrefix(c, SteamSettingsDir+"/") {
			rel := strings.TrimPrefix(c, SteamSettingsDir+"/")
			if err := crewpack.ValidateSafePath(rel); err != nil {
				return fmt.Errorf("configFiles[%d] %q is not safe: %v", i, c, err)
			}
		} else {
			return fmt.Errorf("configFiles[%d] %q is outside %s/", i, c, SteamSettingsDir)
		}
		lower := strings.ToLower(c)
		if seenCfg[lower] {
			return fmt.Errorf("configFiles[%d] %q is duplicated", i, c)
		}
		seenCfg[lower] = true
	}
	if s.Mode == ModeSteamClient && !seenCfg[strings.ToLower(ColdClientIniName)] {
		return fmt.Errorf("configFiles must contain %q in steamclient mode", ColdClientIniName)
	}
	// Created dirs.
	seenDir := map[string]bool{}
	for i, d := range s.CreatedDirs {
		if err := crewpack.ValidateSafePath(d); err != nil {
			return fmt.Errorf("createdDirs[%d] %q is not safe: %v", i, d, err)
		}
		if first := strings.ToLower(firstSegment(d)); first == SteamSettingsDir || first == StateDirName {
			return fmt.Errorf("createdDirs[%d] %q targets a reserved directory", i, d)
		}
		lower := strings.ToLower(d)
		if seenDir[lower] {
			return fmt.Errorf("createdDirs[%d] %q is duplicated", i, d)
		}
		seenDir[lower] = true
	}
	// Launch info.
	if s.LaunchExecutable != "" {
		if err := crewpack.ValidateSafePath(s.LaunchExecutable); err != nil {
			return fmt.Errorf("launchExecutable %q is not safe: %v", s.LaunchExecutable, err)
		}
	}
	if s.LaunchWorkingDir != "" && s.LaunchWorkingDir != "." {
		if err := crewpack.ValidateSafePath(s.LaunchWorkingDir); err != nil {
			return fmt.Errorf("launchWorkingDir %q is not safe: %v", s.LaunchWorkingDir, err)
		}
	}
	for i, a := range s.LaunchArgs {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("launchArgs[%d] contains a NUL byte", i)
		}
		if len(a) > 8192 {
			return fmt.Errorf("launchArgs[%d] is too long (limit 8192 bytes)", i)
		}
	}
	return nil
}

func isRoleExtra(role string) bool {
	return strings.EqualFold(role, RoleExtra)
}

func validateAccountName(name string) error {
	if name == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("must not have leading or trailing whitespace")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("contains a control character")
		}
	}
	if len([]rune(name)) > 64 {
		return fmt.Errorf("is too long (%d characters, limit 64)", len([]rune(name)))
	}
	return nil
}

func validateLanguage(l string) error {
	if !languageRe.MatchString(l) {
		return fmt.Errorf("language %q is invalid (must match [a-z][a-z0-9_]{1,31})", l)
	}
	return nil
}

// validateGameIDPattern reports whether s matches the CrewPack gameId
// pattern. Empty is allowed (state may be created without a manifest).
func validateGameIDPattern(s string) bool {
	return statePathRe.MatchString(s)
}

// writeStateFile writes state.json atomically (temp file + rename).
func writeStateFile(gameDir string, s *State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return wrapErr(CodeIO, err, "cannot encode state: %v", err)
	}
	data = append(data, '\n')
	dir := filepath.Join(gameDir, StateDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return wrapErr(CodeIO, err, "cannot create %s: %v", dir, err)
	}
	suffix, err := randSuffix()
	if err != nil {
		return wrapErr(CodeIO, err, "cannot generate temporary name: %v", err)
	}
	tmp := filepath.Join(dir, StateFileName+".tmp-"+suffix)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return wrapErr(CodeIO, err, "cannot write %s: %v", tmp, err)
	}
	if err := os.Rename(tmp, statePath(gameDir)); err != nil {
		os.Remove(tmp)
		return wrapErr(CodeIO, err, "cannot replace %s: %v", statePath(gameDir), err)
	}
	return nil
}
