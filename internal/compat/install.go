package compat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

// stageFile is one file to materialise inside the staging directory. Rel is
// the path relative to the game dir (and to the staging root).
type stageFile struct {
	Rel     string
	SrcPath string // copy from this file when Data is nil
	Data    []byte // generated content
	Size    int64
	SHA256  string // expected content hash for payload files (optional for generated)
}

// plan is the fully resolved, side-effect-free description of one
// installation: which files go where, what state.json will contain and which
// files need backups.
type plan struct {
	Mode             string
	LaunchVia        string
	Loader           string
	ColdClientIni    bool
	Options          Options
	AppID            uint32
	GameID           string
	Title            string
	GBERelease       string
	GBESource        string
	GBEDir           string
	LaunchExecutable string
	LaunchWorkingDir string
	LaunchArgs       []string
	StageFiles       []stageFile // payload + generated steam_settings + ColdClientLoader.ini
	StateFiles       []StateFile // payload files + ColdClientLoader.ini (backup fields filled later)
	ConfigFiles      []string    // steam_settings/... + ColdClientLoader.ini
}

type planInputs struct {
	GameDir          string
	AppID            uint32
	GameID           string
	Title            string
	Payload          *Payload
	PayloadFiles     []PayloadFile // already selected (extras filtered by SelectMode)
	Mode             string
	Options          Options // Overlay, AccountName, Language, ListenPort, SupportedLanguages, AutoAcceptInvite, InjectExtra
	ExplicitFont     string
	GBERelease       string
	LaunchExecutable string // relative to game dir, slash separated; "" when unknown
	LaunchWorkingDir string
	LaunchArgs       []string
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// buildPlan renders all generated files and lays out the install plan. It
// does not touch the filesystem.
func buildPlan(in planInputs) (*plan, error) {
	pl := &plan{
		Mode:             in.Mode,
		AppID:            in.AppID,
		GameID:           in.GameID,
		Title:            in.Title,
		GBERelease:       in.GBERelease,
		GBESource:        in.Payload.SourceKind,
		GBEDir:           in.Payload.Dir,
		LaunchExecutable: in.LaunchExecutable,
		LaunchWorkingDir: in.LaunchWorkingDir,
		LaunchArgs:       append([]string{}, in.LaunchArgs...),
	}
	if pl.LaunchWorkingDir == "" {
		pl.LaunchWorkingDir = "."
	}
	if pl.LaunchArgs == nil {
		pl.LaunchArgs = []string{}
	}
	// Effective extra_dlls usage: only when requested AND the payload has extra
	// files (the selected PayloadFiles already exclude extras when not
	// requested).
	extraInstalled := false
	for _, f := range in.PayloadFiles {
		if isExtraFile(f) {
			extraInstalled = true
			break
		}
	}
	opts := in.Options
	opts.InjectExtra = opts.InjectExtra && extraInstalled
	opts.Font = selectFontOverride(in.ExplicitFont, in.Payload.Fonts)
	pl.Options = opts

	// Payload files.
	for _, pf := range in.PayloadFiles {
		if pl.LaunchExecutable != "" && strings.EqualFold(pf.To, pl.LaunchExecutable) {
			return nil, newErr(CodeTargetIsExecutable, "payload %q refuses to overwrite the game executable %q", in.Payload.Dir, pl.LaunchExecutable)
		}
		if pl.Mode == ModeSteamClient && strings.EqualFold(pf.To, ColdClientIniName) {
			return nil, newErr(CodeGBEPayloadInvalid, "payload %q: steamclient mode reserves %s for the generated loader config", in.Payload.Dir, ColdClientIniName)
		}
		pl.StageFiles = append(pl.StageFiles, stageFile{
			Rel: pf.To, SrcPath: pf.AbsPath, Size: pf.Size, SHA256: pf.SHA256,
		})
		pl.StateFiles = append(pl.StateFiles, StateFile{
			Path: pf.To, Role: pf.Role, Size: pf.Size, SHA256: pf.SHA256,
		})
	}

	// Fonts (copied to steam_settings/fonts in both modes).
	for _, f := range in.Payload.Fonts {
		rel := SteamSettingsDir + "/" + FontsDirName + "/" + f.Name
		pl.StageFiles = append(pl.StageFiles, stageFile{Rel: rel, SrcPath: f.AbsPath, Size: f.Size, SHA256: f.SHA256})
		pl.ConfigFiles = append(pl.ConfigFiles, rel)
	}

	// Generated steam_settings files.
	spec := settingsSpec{
		AppID:              in.AppID,
		AccountName:        opts.AccountName,
		Language:           opts.Language,
		Overlay:            opts.Overlay,
		ListenPort:         opts.ListenPort,
		SupportedLanguages: opts.SupportedLanguages,
		FontOverride:       opts.Font,
		AutoAcceptInvite:   opts.AutoAcceptInvite,
	}
	for _, g := range renderSteamSettings(spec) {
		rel := SteamSettingsDir + "/" + g.Name
		pl.StageFiles = append(pl.StageFiles, stageFile{Rel: rel, Data: g.Data, Size: int64(len(g.Data)), SHA256: sha256HexBytes(g.Data)})
		pl.ConfigFiles = append(pl.ConfigFiles, rel)
	}

	// steamclient mode: ColdClientLoader.ini + loader metadata.
	if in.Mode == ModeSteamClient {
		if pl.LaunchExecutable == "" {
			return nil, newErr(CodeManifestRequired, "steamclient mode needs a manifest (--manifest) to generate %s and launch info", ColdClientIniName)
		}
		pl.LaunchVia = LaunchViaLoader
		pl.ColdClientIni = true
		pl.Loader = loaderFromFiles(in.PayloadFiles)
		if pl.Loader == "" {
			pl.Loader = DefaultLoaderName
		}
		dlls := ""
		if opts.InjectExtra {
			dlls = ExtraDLLsDirName
		}
		ini := renderColdClientLoader(coldClientSpec{
			Exe:                pl.LaunchExecutable,
			WorkingDir:         pl.LaunchWorkingDir,
			Args:               pl.LaunchArgs,
			AppID:              pl.AppID,
			DllsToInjectFolder: dlls,
		})
		pl.StageFiles = append(pl.StageFiles, stageFile{Rel: ColdClientIniName, Data: ini, Size: int64(len(ini)), SHA256: sha256HexBytes(ini)})
		pl.StateFiles = append(pl.StateFiles, StateFile{Path: ColdClientIniName, Role: RoleColdClientIni, Size: int64(len(ini)), SHA256: sha256HexBytes(ini)})
		pl.ConfigFiles = append(pl.ConfigFiles, ColdClientIniName)
	} else {
		pl.LaunchVia = LaunchViaDirect
		pl.Loader = ""
		pl.ColdClientIni = false
	}
	return pl, nil
}

func writeStageFiles(stageDir string, files []stageFile) error {
	for _, sf := range files {
		target := filepath.Join(stageDir, filepath.FromSlash(sf.Rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return wrapErr(CodeIO, err, "cannot create staging directory for %q: %v", sf.Rel, err)
		}
		if sf.Data != nil {
			if err := os.WriteFile(target, sf.Data, 0o644); err != nil {
				return wrapErr(CodeIO, err, "cannot write staged file %q: %v", sf.Rel, err)
			}
			continue
		}
		in, err := os.Open(sf.SrcPath)
		if err != nil {
			return wrapErr(CodeIO, err, "cannot read payload file %q: %v", sf.SrcPath, err)
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			in.Close()
			return wrapErr(CodeIO, err, "cannot create staged file %q: %v", sf.Rel, err)
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, h), in)
		in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return wrapErr(CodeIO, copyErr, "cannot stage %q: %v", sf.Rel, copyErr)
		}
		if closeErr != nil {
			return wrapErr(CodeIO, closeErr, "cannot close staged file %q: %v", sf.Rel, closeErr)
		}
		if n != sf.Size || hex.EncodeToString(h.Sum(nil)) != sf.SHA256 {
			return newErr(CodeGBEPayloadInvalid, "payload file for %q changed while installing (staged %d bytes, expected %d)", sf.Rel, n, sf.Size)
		}
	}
	return nil
}

// txn records undo actions for a commit. Undo functions run in reverse order.
type txn struct {
	undo []func() error
}

func (t *txn) add(f func() error) {
	t.undo = append(t.undo, f)
}

func (t *txn) rollback() {
	for i := len(t.undo) - 1; i >= 0; i-- {
		_ = t.undo[i]()
	}
}

// createdDirsFor computes the sorted, unique list of directories (relative to
// gameDir) that must be created for the given target files.
func createdDirsFor(gameDir string, stateFiles []StateFile) ([]string, error) {
	set := map[string]bool{}
	var out []string
	for _, sf := range stateFiles {
		dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(sf.Path)))
		missing, err := missingDirs(gameDir, dir)
		if err != nil {
			return nil, err
		}
		for _, d := range missing {
			if !set[d] {
				set[d] = true
				out = append(out, d)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func mergeDirs(a, b []string) []string {
	set := map[string]bool{}
	var out []string
	for _, d := range append(append([]string{}, a...), b...) {
		if !set[d] {
			set[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// stageStateFiles writes every staged file into stageDir and returns the list
// of state files with backup information attached.
func makeStateFile(f StateFile, existed bool) StateFile {
	if existed {
		f.BackedUp = true
		f.BackupPath = backupRel(f.Path)
	} else {
		f.BackedUp = false
		f.BackupPath = ""
	}
	return f
}

// freshInstall performs a brand-new installation. It requires that
// <gameDir>/.crewcompat does not exist yet. On any failure all changes are
// rolled back and the game directory is left as it was.
func freshInstall(gameDir string, pl *plan) (*State, error) {
	stateDir := filepath.Join(gameDir, StateDirName)
	stageDir := filepath.Join(stateDir, "stage")
	// Preconditions (no modifications yet).
	if ok, info, err := lstatExists(stateDir); err != nil {
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", stateDir, err)
	} else if ok {
		_ = info
		return nil, newErr(CodeCompatDirConflict, "%s already exists; refusing to install over it", stateDir)
	}
	existed := map[string]bool{}
	for _, sf := range pl.StateFiles {
		target, err := safeJoin(gameDir, sf.Path)
		if err != nil {
			return nil, err
		}
		ok, info, err := lstatExists(target)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot inspect target %q: %v", sf.Path, err)
		}
		if ok {
			if !info.Mode().IsRegular() {
				return nil, newErr(CodeTargetConflict, "target %q exists and is not a regular file", sf.Path)
			}
			if _, berr := os.Lstat(filepath.Join(gameDir, filepath.FromSlash(backupRel(sf.Path)))); berr == nil {
				return nil, newErr(CodeBackupConflict, "backup %q already exists before installation", backupRel(sf.Path))
			}
		}
		existed[sf.Path] = ok
	}
	ssTarget, err := safeJoin(gameDir, SteamSettingsDir)
	if err != nil {
		return nil, err
	}
	ssExists, ssInfo, err := lstatExists(ssTarget)
	if err != nil {
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", ssTarget, err)
	}
	if ssExists && ssInfo.Mode()&os.ModeSymlink != 0 {
		return nil, newErr(CodeTargetConflict, "%s exists as a symlink; refusing to replace it", SteamSettingsDir)
	}
	if _, berr := os.Lstat(filepath.Join(gameDir, filepath.FromSlash(backupRel(SteamSettingsDir)))); berr == nil {
		return nil, newErr(CodeBackupConflict, "backup %q already exists before installation", backupRel(SteamSettingsDir))
	}
	createdDirs, err := createdDirsFor(gameDir, pl.StateFiles)
	if err != nil {
		return nil, err
	}

	// Build the state document.
	now := nowRFC3339()
	state := &State{
		SchemaVersion:        StateSchemaVersion,
		GameID:               pl.GameID,
		Title:                pl.Title,
		AppID:                pl.AppID,
		GBERelease:           pl.GBERelease,
		GBESource:            pl.GBESource,
		GBEDir:               pl.GBEDir,
		InstalledAt:          now,
		UpdatedAt:            now,
		Mode:                 pl.Mode,
		LaunchVia:            pl.LaunchVia,
		Loader:               pl.Loader,
		ColdClientIni:        pl.ColdClientIni,
		Options:              pl.Options,
		SteamSettingsExisted: ssExists,
		Files:                make([]StateFile, 0, len(pl.StateFiles)),
		ConfigFiles:          append([]string{}, pl.ConfigFiles...),
		LaunchExecutable:     pl.LaunchExecutable,
		LaunchWorkingDir:     pl.LaunchWorkingDir,
		LaunchArgs:           append([]string{}, pl.LaunchArgs...),
		CreatedDirs:          createdDirs,
	}
	for _, sf := range pl.StateFiles {
		state.Files = append(state.Files, makeStateFile(sf, existed[sf.Path]))
	}
	// The state must be self-consistent before anything is written.
	if err := validateStateShape(state); err != nil {
		return nil, newErr(CodeStateInvalid, "internal error: generated state is invalid: %v", err)
	}

	// Create .crewcompat and stage everything.
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, wrapErr(CodeIO, err, "cannot create stage directory: %v", err)
	}
	if err := writeStageFiles(stageDir, pl.StageFiles); err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, err
	}

	// Commit.
	t := &txn{}
	// Registers: .crewcompat removal runs last on rollback.
	t.add(func() error {
		removeEmptyDirs(gameDir, createdDirs)
		return os.RemoveAll(stateDir)
	})
	for _, sf := range pl.StateFiles {
		target, _ := safeJoin(gameDir, sf.Path)
		backup := filepath.Join(gameDir, filepath.FromSlash(backupRel(sf.Path)))
		staged := filepath.Join(stageDir, filepath.FromSlash(sf.Path))
		if existed[sf.Path] {
			if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
				t.rollback()
				return nil, wrapErr(CodeIO, err, "cannot create backup directory for %q: %v", sf.Path, err)
			}
			if err := os.Rename(target, backup); err != nil {
				t.rollback()
				return nil, wrapErr(CodeIO, err, "cannot back up %q: %v", sf.Path, err)
			}
			b := backup
			t.add(func() error { return os.Rename(b, target) })
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.rollback()
			return nil, wrapErr(CodeIO, err, "cannot create directory for %q: %v", sf.Path, err)
		}
		if err := os.Rename(staged, target); err != nil {
			t.rollback()
			return nil, wrapErr(CodeIO, err, "cannot install %q: %v", sf.Path, err)
		}
		tg := target
		t.add(func() error { return os.Remove(tg) })
	}
	// steam_settings directory (whole-directory backup + replacement).
	ssBackup := filepath.Join(gameDir, filepath.FromSlash(backupRel(SteamSettingsDir)))
	if ssExists {
		if err := os.MkdirAll(filepath.Dir(ssBackup), 0o755); err != nil {
			t.rollback()
			return nil, wrapErr(CodeIO, err, "cannot create backup directory for %s: %v", SteamSettingsDir, err)
		}
		if err := os.Rename(ssTarget, ssBackup); err != nil {
			t.rollback()
			return nil, wrapErr(CodeIO, err, "cannot back up existing %s: %v", SteamSettingsDir, err)
		}
		t.add(func() error { return os.Rename(ssBackup, ssTarget) })
	}
	if err := os.Rename(filepath.Join(stageDir, SteamSettingsDir), ssTarget); err != nil {
		t.rollback()
		return nil, wrapErr(CodeIO, err, "cannot install %s: %v", SteamSettingsDir, err)
	}
	t.add(func() error { return os.RemoveAll(ssTarget) })
	// State last.
	if err := writeStateFile(gameDir, state); err != nil {
		t.rollback()
		return nil, err
	}
	t.add(func() error { return os.Remove(statePath(gameDir)) })

	_ = os.RemoveAll(stageDir)
	return state, nil
}

// ---------------------------------------------------------------------------
// Install
// ---------------------------------------------------------------------------

func normalizeMode(mode string) (string, error) {
	switch mode {
	case "", ModeAuto:
		return ModeAuto, nil
	case ModeRegular, ModeSteamClient:
		return mode, nil
	default:
		return "", newErr(CodeOptionInvalid, "--mode %q is invalid (must be %s, %s or %s)", mode, ModeAuto, ModeRegular, ModeSteamClient)
	}
}

// installInputs holds the validated, resolved inputs shared by Install.
type installInputs struct {
	GameDir          string
	Manifest         *crewpack.Manifest
	LaunchExecutable string
	LaunchWorkingDir string
	LaunchArgs       []string
	AppID            uint32
	GameID           string
	Title            string
	Mode             string
	Options          Options
	ExplicitFont     string
	Payload          *Payload
	Files            []PayloadFile
	GBERelease       string
	Force            bool
}

// resolveInstallInputs validates options, manifest and payload and selects the
// mode + files. It performs no writes.
func resolveInstallInputs(opts InstallOptions) (*installInputs, error) {
	gameDir, err := absGameDir(opts.GameDir)
	if err != nil {
		return nil, err
	}
	mode, err := normalizeMode(opts.Mode)
	if err != nil {
		return nil, err
	}
	in := &installInputs{GameDir: gameDir, Mode: mode, Force: opts.Force}

	// Manifest (optional).
	if opts.AppIDSet && (opts.AppID == 0) {
		return nil, newErr(CodeAppIDInvalid, "--appid must be a positive integer (1..4294967295)")
	}
	if strings.TrimSpace(opts.ManifestPath) != "" {
		m, merr := crewpack.ReadManifestFile(opts.ManifestPath)
		if merr != nil {
			return nil, wrapErr(CodeManifestInvalid, merr, "invalid manifest %q: %v", opts.ManifestPath, merr)
		}
		// launch.executable must exist under gameDir (case-insensitive; use
		// the actual on-disk spelling).
		actual, ok, rerr := resolveCaseInsensitive(gameDir, m.Launch.Executable)
		if rerr != nil {
			return nil, wrapErr(CodeIO, rerr, "cannot inspect game directory while resolving launch executable %q: %v", m.Launch.Executable, rerr)
		}
		if !ok {
			return nil, newErr(CodeLaunchExecutableMissing, "launch.executable %q from the manifest does not exist under %q", m.Launch.Executable, gameDir)
		}
		exeAbs := filepath.Join(gameDir, filepath.FromSlash(actual))
		if info, serr := os.Lstat(exeAbs); serr != nil || !info.Mode().IsRegular() {
			return nil, newErr(CodeLaunchExecutableMissing, "launch.executable %q is not a regular file under %q", m.Launch.Executable, gameDir)
		}
		in.Manifest = m
		in.LaunchExecutable = actual
		in.LaunchWorkingDir = m.Launch.WorkingDir
		if in.LaunchWorkingDir == "" {
			in.LaunchWorkingDir = "."
		}
		in.LaunchArgs = append([]string{}, m.Launch.Args...)
		in.GameID = m.GameID
		in.Title = m.Title
		in.AppID = m.SteamAppID
	}
	if opts.AppIDSet {
		in.AppID = opts.AppID
	}
	if in.AppID == 0 {
		return nil, newErr(CodeAppIDInvalid, "--appid is required when no --manifest is given (or the manifest has no steamAppId)")
	}

	// Options.
	account := strings.TrimSpace(opts.AccountName)
	if account == "" {
		account = DefaultAccountName
	}
	if err := validateAccountName(account); err != nil {
		return nil, newErr(CodeOptionInvalid, "--account-name: %v", err)
	}
	langs := opts.SupportedLanguages
	if len(langs) == 0 {
		langs = append([]string{}, DefaultSupportedLanguages...)
	}
	cleanLangs := make([]string, 0, len(langs))
	seenLang := map[string]bool{}
	for _, l := range langs {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if err := validateLanguage(l); err != nil {
			return nil, newErr(CodeOptionInvalid, "--supported-languages: %v", err)
		}
		if seenLang[l] {
			return nil, newErr(CodeOptionInvalid, "--supported-languages contains duplicate %q", l)
		}
		seenLang[l] = true
		cleanLangs = append(cleanLangs, l)
	}
	if len(cleanLangs) == 0 {
		return nil, newErr(CodeOptionInvalid, "--supported-languages must contain at least one language")
	}
	language := strings.TrimSpace(opts.Language)
	if language == "" {
		language = DefaultLanguage
	}
	if err := validateLanguage(language); err != nil {
		return nil, newErr(CodeOptionInvalid, "--language: %v", err)
	}
	if !seenLang[language] {
		return nil, newErr(CodeOptionInvalid, "--language %q is not in supported languages %v; add it with --supported-languages", language, cleanLangs)
	}
	port := opts.ListenPort
	if port == 0 {
		port = DefaultListenPort
	}
	if port < 1 || port > 65535 {
		return nil, newErr(CodeOptionInvalid, "--listen-port %d is out of range (1..65535)", opts.ListenPort)
	}
	font, err := resolveFontName(opts.Font)
	if err != nil {
		return nil, err
	}
	in.Options = Options{
		Overlay:            opts.Overlay,
		AccountName:        account,
		Language:           language,
		ListenPort:         port,
		SupportedLanguages: cleanLangs,
		AutoAcceptInvite:   opts.AutoAcceptInvite,
		InjectExtra:        opts.InjectExtra,
	}
	in.ExplicitFont = font

	// Payload + mode selection.
	payload, perr := LoadPayload(PayloadOptions{GBEDir: opts.GBEDir, GBERelease: opts.GBERelease})
	if perr != nil {
		return nil, perr
	}
	in.Payload = payload
	selMode, files, serr := payload.SelectMode(mode, opts.Overlay, opts.InjectExtra)
	if serr != nil {
		return nil, serr
	}
	in.Mode = selMode
	in.Files = files
	in.GBERelease = payload.Release
	if in.GBERelease == "" {
		in.GBERelease = DefaultGBERelease
	}
	if in.Mode == ModeSteamClient && in.Manifest == nil {
		return nil, newErr(CodeManifestRequired, "--manifest is required for steamclient mode: it provides launch.executable/workingDir/args for %s and launch-info", ColdClientIniName)
	}
	return in, nil
}

// Install installs the GBE payload into the game directory according to opts.
// If a healthy installation already exists it fails with already_installed
// unless opts.Force is set; a broken installation or --force triggers a clean
// restore followed by a fresh installation (this is also how the mode is
// switched between regular and steamclient).
func Install(opts InstallOptions) (*InstallResult, error) {
	in, err := resolveInstallInputs(opts)
	if err != nil {
		return nil, err
	}
	pl, err := buildPlan(planInputs{
		GameDir:          in.GameDir,
		AppID:            in.AppID,
		GameID:           in.GameID,
		Title:            in.Title,
		Payload:          in.Payload,
		PayloadFiles:     in.Files,
		Mode:             in.Mode,
		Options:          in.Options,
		ExplicitFont:     in.ExplicitFont,
		GBERelease:       in.GBERelease,
		LaunchExecutable: in.LaunchExecutable,
		LaunchWorkingDir: in.LaunchWorkingDir,
		LaunchArgs:       in.LaunchArgs,
	})
	if err != nil {
		return nil, err
	}

	// Existing installation?
	stateDir := filepath.Join(in.GameDir, StateDirName)
	if ok, _, lerr := lstatExists(stateDir); lerr != nil {
		return nil, wrapErr(CodeIO, lerr, "cannot inspect %s: %v", stateDir, lerr)
	} else if ok {
		if stateFileExists(in.GameDir) {
			old, rerr := readStateFile(in.GameDir)
			if rerr != nil {
				return nil, newErr(CodeStateInvalid, "existing installation state is invalid (%s); refusing to overwrite it (inspect %s manually)", AsError(rerr).Message, stateDir)
			}
			healthy := len(verifyState(in.GameDir, old)) == 0
			if healthy && !opts.Force {
				return nil, newErr(CodeAlreadyInstalled, "GBE is already installed in %q (gbe %s, mode %s); use --force to reinstall", in.GameDir, old.GBERelease, old.Mode)
			}
			// Restore the previous installation completely, then install fresh.
			if _, uerr := uninstallWithState(in.GameDir, old); uerr != nil {
				return nil, uerr
			}
			state, ferr := freshInstall(in.GameDir, pl)
			if ferr != nil {
				return nil, ferr
			}
			return &InstallResult{State: state, Mode: pl.Mode, Reinstalled: true}, nil
		}
		return nil, newErr(CodeCompatDirConflict, "%s exists without %s; refusing to overwrite it (remove it manually if it is not a crew-compat installation)", stateDir, StateFileName)
	}
	state, err := freshInstall(in.GameDir, pl)
	if err != nil {
		return nil, err
	}
	return &InstallResult{State: state, Mode: pl.Mode, Reinstalled: false}, nil
}

func stateFileExists(gameDir string) bool {
	info, err := os.Lstat(statePath(gameDir))
	return err == nil && info.Mode().IsRegular()
}

// ---------------------------------------------------------------------------
// Repair
// ---------------------------------------------------------------------------

// Repair reinstalls the GBE payload using the options and launch information
// recorded in state.json, keeping the existing backups (they are never
// re-taken). Everything is written to a staging directory first and swapped in
// with rollback: a failed repair leaves the existing installation untouched.
func Repair(opts RepairOptions) (*RepairResult, error) {
	gameDir, err := absGameDir(opts.GameDir)
	if err != nil {
		return nil, err
	}
	if !stateFileExists(gameDir) {
		if ok, _, _ := lstatExists(filepath.Join(gameDir, StateDirName)); ok {
			return nil, newErr(CodeCompatDirConflict, "%s exists without %s; cannot repair", StateDirName, StateFileName)
		}
		return nil, newErr(CodeNotInstalled, "GBE is not installed in %q (no %s)", gameDir, filepath.Join(StateDirName, StateFileName))
	}
	old, rerr := readStateFile(gameDir)
	if rerr != nil {
		return nil, newErr(CodeStateInvalid, "cannot repair: existing state is invalid: %s", AsError(rerr).Message)
	}

	// Resolve the payload: explicit --gbe-dir > recorded gbeDir > default for
	// the recorded release.
	payOpts := PayloadOptions{GBEDir: opts.GBEDir}
	if payOpts.GBEDir == "" {
		if old.GBEDir != "" {
			if st, serr := os.Stat(old.GBEDir); serr == nil && st.IsDir() {
				payOpts.GBEDir = old.GBEDir
			}
		}
		if payOpts.GBEDir == "" {
			payOpts.GBERelease = old.GBERelease
		}
	}
	payload, perr := LoadPayload(payOpts)
	if perr != nil {
		return nil, perr
	}
	// Repair always reuses the recorded mode; extras follow the recorded option.
	_, files, serr := payload.SelectMode(old.Mode, old.Options.Overlay, old.Options.InjectExtra)
	if serr != nil {
		return nil, serr
	}
	release := old.GBERelease
	if payload.Release != "" {
		release = payload.Release
	}
	pl, berr := buildPlan(planInputs{
		GameDir:          gameDir,
		AppID:            old.AppID,
		GameID:           old.GameID,
		Title:            old.Title,
		Payload:          payload,
		PayloadFiles:     files,
		Mode:             old.Mode,
		Options:          old.Options,
		ExplicitFont:     old.Options.Font,
		GBERelease:       release,
		LaunchExecutable: old.LaunchExecutable,
		LaunchWorkingDir: old.LaunchWorkingDir,
		LaunchArgs:       old.LaunchArgs,
	})
	if berr != nil {
		return nil, berr
	}
	state, rerr2 := repairWithPlan(gameDir, old, pl)
	if rerr2 != nil {
		return nil, rerr2
	}
	return &RepairResult{State: state}, nil
}

// repairWithPlan performs the staged swap for Repair.
func repairWithPlan(gameDir string, old *State, pl *plan) (*State, error) {
	stateDir := filepath.Join(gameDir, StateDirName)
	backupDir := filepath.Join(stateDir, BackupDirName)

	// Preconditions.
	if ok, _, err := lstatExists(stateDir); err != nil || !ok {
		return nil, newErr(CodeNotInstalled, "GBE is not installed in %q (missing %s)", gameDir, StateDirName)
	}
	oldMap := map[string]*StateFile{}
	for i := range old.Files {
		oldMap[old.Files[i].Path] = &old.Files[i]
	}
	newSet := map[string]bool{}
	targetExists := map[string]bool{}
	for _, sf := range pl.StateFiles {
		newSet[sf.Path] = true
		target, err := safeJoin(gameDir, sf.Path)
		if err != nil {
			return nil, err
		}
		ok, info, err := lstatExists(target)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot inspect target %q: %v", sf.Path, err)
		}
		if ok && !info.Mode().IsRegular() {
			return nil, newErr(CodeTargetConflict, "target %q exists and is not a regular file", sf.Path)
		}
		targetExists[sf.Path] = ok
		if _, err := checkBackupForInstall(gameDir, sf.Path, oldMap[sf.Path], ok); err != nil {
			return nil, err
		}
	}
	type removedFile struct {
		f      StateFile
		exists bool
	}
	var removed []removedFile
	for i := range old.Files {
		f := old.Files[i]
		if newSet[f.Path] {
			continue
		}
		target, err := safeJoin(gameDir, f.Path)
		if err != nil {
			return nil, newErr(CodeStateInvalid, "invalid path in state: %v", err)
		}
		ok, info, err := lstatExists(target)
		if err != nil {
			return nil, wrapErr(CodeIO, err, "cannot inspect target %q: %v", f.Path, err)
		}
		if ok && !info.Mode().IsRegular() {
			return nil, newErr(CodeTargetConflict, "target %q exists and is not a regular file", f.Path)
		}
		if f.BackedUp {
			if err := requireBackupFile(backupDir, f.Path); err != nil {
				return nil, err
			}
		}
		removed = append(removed, removedFile{f: f, exists: ok})
	}
	if old.SteamSettingsExisted {
		if err := requireBackupPath(filepath.Join(backupDir, SteamSettingsDir), SteamSettingsDir); err != nil {
			return nil, err
		}
	}
	ssTarget := filepath.Join(gameDir, SteamSettingsDir)
	ssExists, ssInfo, err := lstatExists(ssTarget)
	if err != nil {
		return nil, wrapErr(CodeIO, err, "cannot inspect %s: %v", ssTarget, err)
	}
	if ssExists && ssInfo.Mode()&os.ModeSymlink != 0 {
		return nil, newErr(CodeTargetConflict, "%s exists as a symlink; refusing to replace it", SteamSettingsDir)
	}

	createdDirs, err := createdDirsFor(gameDir, pl.StateFiles)
	if err != nil {
		return nil, err
	}
	newlyCreated := []string{}
	oldDirs := map[string]bool{}
	for _, d := range old.CreatedDirs {
		oldDirs[d] = true
	}
	for _, d := range createdDirs {
		if !oldDirs[d] {
			newlyCreated = append(newlyCreated, d)
		}
	}
	createdDirs = mergeDirs(old.CreatedDirs, createdDirs)

	// Build the new state document.
	now := nowRFC3339()
	installedAt := old.InstalledAt
	if installedAt == "" {
		installedAt = now
	}
	state := &State{
		SchemaVersion:        StateSchemaVersion,
		GameID:               pl.GameID,
		Title:                pl.Title,
		AppID:                pl.AppID,
		GBERelease:           pl.GBERelease,
		GBESource:            pl.GBESource,
		GBEDir:               pl.GBEDir,
		InstalledAt:          installedAt,
		UpdatedAt:            now,
		Mode:                 pl.Mode,
		LaunchVia:            pl.LaunchVia,
		Loader:               pl.Loader,
		ColdClientIni:        pl.ColdClientIni,
		Options:              pl.Options,
		SteamSettingsExisted: old.SteamSettingsExisted,
		Files:                make([]StateFile, 0, len(pl.StateFiles)),
		ConfigFiles:          append([]string{}, pl.ConfigFiles...),
		LaunchExecutable:     pl.LaunchExecutable,
		LaunchWorkingDir:     pl.LaunchWorkingDir,
		LaunchArgs:           append([]string{}, pl.LaunchArgs...),
		CreatedDirs:          createdDirs,
	}
	var newBackups []string // backups created by this repair (moved from target)
	for _, sf := range pl.StateFiles {
		if of := oldMap[sf.Path]; of != nil {
			state.Files = append(state.Files, StateFile{
				Path: sf.Path, Role: sf.Role, BackedUp: of.BackedUp, BackupPath: of.BackupPath, Size: sf.Size, SHA256: sf.SHA256,
			})
			continue
		}
		if targetExists[sf.Path] {
			state.Files = append(state.Files, StateFile{
				Path: sf.Path, Role: sf.Role, BackedUp: true, BackupPath: backupRel(sf.Path), Size: sf.Size, SHA256: sf.SHA256,
			})
			newBackups = append(newBackups, sf.Path)
		} else {
			state.Files = append(state.Files, StateFile{
				Path: sf.Path, Role: sf.Role, BackedUp: false, BackupPath: "", Size: sf.Size, SHA256: sf.SHA256,
			})
		}
	}
	if err := validateStateShape(state); err != nil {
		return nil, newErr(CodeStateInvalid, "internal error: generated state is invalid: %v", err)
	}

	// Stage everything before touching the game dir.
	suffix, err := randSuffix()
	if err != nil {
		return nil, wrapErr(CodeIO, err, "cannot generate temporary name: %v", err)
	}
	stageDir := filepath.Join(stateDir, "stage-"+suffix)
	rollbackDir := filepath.Join(stateDir, "rollback-"+suffix)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, wrapErr(CodeIO, err, "cannot create stage directory: %v", err)
	}
	if err := writeStageFiles(stageDir, pl.StageFiles); err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}
	cleanupDirs := func() {
		_ = os.RemoveAll(stageDir)
		_ = os.RemoveAll(rollbackDir)
	}

	t := &txn{}
	t.add(func() error {
		removeEmptyDirs(gameDir, newlyCreated)
		return nil
	})
	// 1. Replace / install new files.
	for i := range state.Files {
		sf := state.Files[i]
		target, _ := safeJoin(gameDir, sf.Path)
		staged := filepath.Join(stageDir, filepath.FromSlash(sf.Path))
		oldF := oldMap[sf.Path]
		if oldF != nil {
			if targetExists[sf.Path] {
				rb := filepath.Join(rollbackDir, "files", filepath.FromSlash(sf.Path))
				if err := os.MkdirAll(filepath.Dir(rb), 0o755); err != nil {
					t.rollback()
					cleanupDirs()
					return nil, wrapErr(CodeIO, err, "cannot create rollback directory for %q: %v", sf.Path, err)
				}
				if err := os.Rename(target, rb); err != nil {
					t.rollback()
					cleanupDirs()
					return nil, wrapErr(CodeIO, err, "cannot move %q aside: %v", sf.Path, err)
				}
				rbCopy, tg := rb, target
				t.add(func() error {
					_ = os.Remove(tg)
					return os.Rename(rbCopy, tg)
				})
			}
		} else if targetExists[sf.Path] {
			backup := filepath.Join(gameDir, filepath.FromSlash(backupRel(sf.Path)))
			if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
				t.rollback()
				cleanupDirs()
				return nil, wrapErr(CodeIO, err, "cannot create backup directory for %q: %v", sf.Path, err)
			}
			if err := os.Rename(target, backup); err != nil {
				t.rollback()
				cleanupDirs()
				return nil, wrapErr(CodeIO, err, "cannot back up %q: %v", sf.Path, err)
			}
			b, tg := backup, target
			t.add(func() error { return os.Rename(b, tg) })
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.rollback()
			cleanupDirs()
			return nil, wrapErr(CodeIO, err, "cannot create directory for %q: %v", sf.Path, err)
		}
		if err := os.Rename(staged, target); err != nil {
			t.rollback()
			cleanupDirs()
			return nil, wrapErr(CodeIO, err, "cannot install %q: %v", sf.Path, err)
		}
		tg := target
		t.add(func() error { return os.Remove(tg) })
	}
	// 2. Files that are no longer part of the installation: restore their
	// backup (if any) or just remove the installed file.
	removedBackups := []string{}
	for _, r := range removed {
		target, _ := safeJoin(gameDir, r.f.Path)
		var rb string
		if r.exists {
			rb = filepath.Join(rollbackDir, "files", filepath.FromSlash(r.f.Path))
			if err := os.MkdirAll(filepath.Dir(rb), 0o755); err != nil {
				t.rollback()
				cleanupDirs()
				return nil, wrapErr(CodeIO, err, "cannot create rollback directory for %q: %v", r.f.Path, err)
			}
			if err := os.Rename(target, rb); err != nil {
				t.rollback()
				cleanupDirs()
				return nil, wrapErr(CodeIO, err, "cannot move %q aside: %v", r.f.Path, err)
			}
			rbCopy, tg := rb, target
			t.add(func() error {
				_ = os.Remove(tg)
				return os.Rename(rbCopy, tg)
			})
		}
		if r.f.BackedUp {
			backup := filepath.Join(backupDir, filepath.FromSlash(r.f.Path))
			if err := copyFileAtomic(backup, target); err != nil {
				t.rollback()
				cleanupDirs()
				return nil, wrapErr(CodeIO, err, "cannot restore original %q: %v", r.f.Path, err)
			}
			tg := target
			t.add(func() error { return os.Remove(tg) })
			removedBackups = append(removedBackups, backup)
		}
	}
	// 3. steam_settings directory swap.
	if ssExists {
		rb := filepath.Join(rollbackDir, SteamSettingsDir)
		if err := os.Rename(ssTarget, rb); err != nil {
			t.rollback()
			cleanupDirs()
			return nil, wrapErr(CodeIO, err, "cannot move existing %s aside: %v", SteamSettingsDir, err)
		}
		rbCopy, tg := rb, ssTarget
		t.add(func() error {
			_ = os.RemoveAll(tg)
			return os.Rename(rbCopy, tg)
		})
	}
	if err := os.Rename(filepath.Join(stageDir, SteamSettingsDir), ssTarget); err != nil {
		t.rollback()
		cleanupDirs()
		return nil, wrapErr(CodeIO, err, "cannot install %s: %v", SteamSettingsDir, err)
	}
	t.add(func() error { return os.RemoveAll(ssTarget) })
	// 4. state.json (write the old state back on rollback).
	if err := writeStateFile(gameDir, state); err != nil {
		t.rollback()
		cleanupDirs()
		return nil, err
	}
	oldStateForUndo := *old
	t.add(func() error { return writeStateFile(gameDir, &oldStateForUndo) })

	// Success: drop backups of files that were restored/removed, then the
	// rollback and staging directories.
	for _, b := range removedBackups {
		_ = os.Remove(b)
	}
	cleanupDirs()
	return state, nil
}

// checkBackupForInstall validates backup preconditions for one target file of
// a fresh-install-like operation inside repair.
func checkBackupForInstall(gameDir, rel string, oldF *StateFile, targetExists bool) (*StateFile, error) {
	if oldF == nil {
		if targetExists {
			if _, err := os.Lstat(filepath.Join(gameDir, filepath.FromSlash(backupRel(rel)))); err == nil {
				return nil, newErr(CodeBackupConflict, "backup %q already exists but state does not reference it", backupRel(rel))
			}
		}
		return nil, nil
	}
	if oldF.BackedUp {
		if err := requireBackupFile(filepath.Join(gameDir, StateDirName, BackupDirName), rel); err != nil {
			return nil, err
		}
	}
	return oldF, nil
}

func requireBackupFile(backupDir string, rel string) error {
	p := filepath.Join(backupDir, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return newErr(CodeBackupMissing, "backup for %q is missing (%s); cannot safely restore or repair", rel, backupRel(rel))
	}
	return nil
}

func requireBackupPath(p, label string) error {
	if _, err := os.Lstat(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return newErr(CodeBackupMissing, "backup for %q is missing (%s); cannot safely restore or repair", label, p)
		}
		return wrapErr(CodeIO, err, "cannot inspect backup for %q: %v", label, err)
	}
	return nil
}
