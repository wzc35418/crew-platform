// Package compat implements the crew-compat GBE installer: it installs a
// gbe_fork payload plus a generated steam_settings/ directory next to a game,
// keeps backups in .crewcompat/backup, and can verify, repair and uninstall
// the installation. It never modifies the game's own executable and never
// copies TDTD files.
//
// Two installation modes are supported (docs/CONTRACT.md 4.1/4.3):
//   - regular:      replace <gameDir>/steam_api64.dll with the emulator DLL
//     (the original is backed up); launch the game exe directly.
//   - steamclient:  keep the original steam_api(64).dll, copy the
//     steamclient_experimental files + overlay DLLs + loader into the game
//     directory, generate ColdClientLoader.ini; launch through the loader.
package compat

import (
	"time"
)

// Layout and schema constants.
const (
	StateSchemaVersion = 1
	StateDirName       = ".crewcompat"
	StateFileName      = "state.json"
	BackupDirName      = "backup"
	SteamSettingsDir   = "steam_settings"
	SteamAppIDFile     = "steam_appid.txt"
	ConfigMainINI      = "configs.main.ini"
	ConfigUserINI      = "configs.user.ini"
	ConfigAppINI       = "configs.app.ini"
	ConfigOverlayINI   = "configs.overlay.ini"
	SupportedLangFile  = "supported_languages.txt"
	AutoAcceptFile     = "auto_accept_invite.txt"
	FontsDirName       = "fonts"
	ColdClientIniName  = "ColdClientLoader.ini"
	ExtraDLLsDirName   = "extra_dlls"
)

// Installation modes and launch kinds.
const (
	ModeAuto        = "auto"
	ModeRegular     = "regular"
	ModeSteamClient = "steamclient"

	LaunchViaDirect = "direct"
	LaunchViaLoader = "loader"
)

// Defaults.
const (
	DefaultGBERelease  = "2026_09_27"
	DefaultListenPort  = 47584
	DefaultLanguage    = "schinese"
	DefaultAccountName = "Player"
	DefaultOverlayKey  = "shift + tab"
	// DefaultLoaderName is the x64 loader used in steamclient mode when no
	// payload entry with role "loader" is given.
	DefaultLoaderName = "steamclient_loader_x64.exe"
)

// Role values used in state.json / gbe.json.
const (
	RoleSteamAPIEmu    = "steam-api-emu"
	RoleSteamAPIEmu32  = "steam-api-emu-32"
	RoleSteamClientEmu = "steamclient-emu"
	RoleOverlay        = "overlay"
	RoleLoader         = "loader"
	RoleLoaderX86      = "loader-x86"
	RoleExtra          = "extra"
	RoleOptional       = "optional"
	RoleColdClientIni  = "coldclient-ini"
)

// DefaultSupportedLanguages is the default content of supported_languages.txt.
var DefaultSupportedLanguages = []string{"schinese", "english"}

// InstallOptions are the inputs of Install. Zero values are replaced by
// defaults where documented (AccountName, Language, ListenPort,
// SupportedLanguages, Mode); Overlay is a plain bool because false is a
// meaningful value and the CLI defaults it to true.
type InstallOptions struct {
	GameDir            string
	ManifestPath       string
	AppID              uint32
	AppIDSet           bool
	AccountName        string
	Language           string
	Overlay            bool
	ListenPort         int
	GBEDir             string
	GBERelease         string
	Font               string
	InjectExtra        bool
	AutoAcceptInvite   bool
	SupportedLanguages []string
	// Mode is auto (default), regular or steamclient.
	Mode  string
	Force bool
}

// RepairOptions are the inputs of Repair. When GBEDir is empty the payload
// directory recorded in state.json is used (falling back to the default
// resolution for the recorded release). Repair always reuses the mode and
// options stored in state.json.
type RepairOptions struct {
	GameDir string
	GBEDir  string
}

// Options is the persisted option block of state.json.
type Options struct {
	Overlay            bool     `json:"overlay"`
	AccountName        string   `json:"accountName"`
	Language           string   `json:"language"`
	ListenPort         int      `json:"listenPort"`
	SupportedLanguages []string `json:"supportedLanguages"`
	// Font is the effective Font_Override value written to configs.overlay.ini
	// (empty when no font is configured).
	Font             string `json:"font,omitempty"`
	AutoAcceptInvite bool   `json:"autoAcceptInvite,omitempty"`
	InjectExtra      bool   `json:"injectExtra,omitempty"`
}

// StateFile describes one file installed into the game dir (relative path):
// payload files and, in steamclient mode, the generated ColdClientLoader.ini
// (role "coldclient-ini").
type StateFile struct {
	Path       string `json:"path"`
	Role       string `json:"role"`
	BackedUp   bool   `json:"backedUp"`
	BackupPath string `json:"backupPath"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

// State is .crewcompat/state.json. The schema is documented in
// docs/GBE_COMPAT.md.
type State struct {
	SchemaVersion        int         `json:"schemaVersion"`
	GameID               string      `json:"gameId"`
	Title                string      `json:"title"`
	AppID                uint32      `json:"appId"`
	GBERelease           string      `json:"gbeRelease"`
	GBESource            string      `json:"gbeSource"`
	GBEDir               string      `json:"gbeDir"`
	InstalledAt          string      `json:"installedAt"`
	UpdatedAt            string      `json:"updatedAt"`
	Mode                 string      `json:"mode"`
	LaunchVia            string      `json:"launchVia"`
	Loader               string      `json:"loader"`
	ColdClientIni        bool        `json:"coldClientIni"`
	Options              Options     `json:"options"`
	SteamSettingsExisted bool        `json:"steamSettingsExisted"`
	Files                []StateFile `json:"files"`
	ConfigFiles          []string    `json:"configFiles"`
	// LaunchExecutable/LaunchWorkingDir/LaunchArgs record the manifest launch
	// block (relative to the game dir) so that launch-info can answer for
	// launchVia=direct even without the manifest. Optional fields.
	LaunchExecutable string   `json:"launchExecutable,omitempty"`
	LaunchWorkingDir string   `json:"launchWorkingDir,omitempty"`
	LaunchArgs       []string `json:"launchArgs,omitempty"`
	// CreatedDirs lists directories (relative to the game dir) that the
	// installer created for installed files; uninstall removes them again when
	// they are empty. Extension over CONTRACT 4.3-6.
	CreatedDirs []string `json:"createdDirs,omitempty"`
}

func (s *State) fileByPath(p string) *StateFile {
	for i := range s.Files {
		if s.Files[i].Path == p {
			return &s.Files[i]
		}
	}
	return nil
}

// InstallResult is returned by Install.
type InstallResult struct {
	State       *State
	Mode        string
	Reinstalled bool // true when an existing installation was replaced (--force or broken state)
}

// RepairResult is returned by Repair.
type RepairResult struct {
	State *State
}

// UninstallResult is returned by Uninstall.
type UninstallResult struct {
	Restored []string `json:"restored"`
	Removed  []string `json:"removed"`
}

// VerifyReport is returned by Verify. OK is true when Issues is empty.
type VerifyReport struct {
	OK        bool     `json:"ok"`
	Installed bool     `json:"installed"`
	Issues    []string `json:"issues"`
	State     *State   `json:"-"`
}

// Status is the summary returned by Status (CONTRACT 4.3-7).
type Status struct {
	Installed  bool     `json:"installed"`
	GameID     string   `json:"gameId"`
	Title      string   `json:"title,omitempty"`
	GBERelease string   `json:"gbeRelease"`
	Overlay    *bool    `json:"overlay,omitempty"`
	AppID      uint32   `json:"appId"`
	Mode       string   `json:"mode"`
	LaunchVia  string   `json:"launchVia"`
	Issues     []string `json:"issues"`
}

// LaunchInfo is the output of LaunchInfo (CONTRACT 4.3-7 launch-info).
// When Installed is false only OK/Installed/LaunchVia are populated.
type LaunchInfo struct {
	OK         bool      `json:"ok"`
	Installed  bool      `json:"installed"`
	LaunchVia  string    `json:"launchVia"`
	Executable *string   `json:"executable,omitempty"`
	WorkingDir *string   `json:"workingDir,omitempty"`
	Args       *[]string `json:"args,omitempty"`
}

// SetAccountResult is returned by SetAccount. GameDir is the absolute game
// directory; AccountName is the trimmed, validated name that was written.
type SetAccountResult struct {
	GameDir     string `json:"gameDir"`
	AccountName string `json:"accountName"`
}

// nowRFC3339 returns the current UTC time truncated to seconds in RFC3339.
func nowRFC3339() string {
	return time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
}
