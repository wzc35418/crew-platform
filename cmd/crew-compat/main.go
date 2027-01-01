// Command crew-compat is the Crew Platform GBE installer CLI: it installs a
// gbe_fork payload (regular or steamclient mode) into a game directory,
// verifies/repairs/uninstalls it and reports how to launch the game.
//
// Exit codes: 0 success, 2 any failure or unhealthy verification. Failures
// print {"ok":false,"error":"<code>","message":"..."} to stderr.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/steamlike/crew-platform/internal/compat"
)

const usageText = `crew-compat - GBE installer for Crew Platform

Usage:
  crew-compat install --game-dir <dir> [--manifest <crewpack.json>] [--appid <n>]
                      [--account-name <name>] [--language schinese]
                      [--overlay=true|false] [--mode auto|regular|steamclient]
                      [--listen-port 47584] [--gbe-dir <dir>] [--gbe-release <r>]
                      [--font <file.ttf>] [--inject-extra] [--auto-accept-invite]
                      [--supported-languages schinese,english] [--force] [--json]
  crew-compat verify --game-dir <dir> [--json]
  crew-compat repair --game-dir <dir> [--gbe-dir <dir>] [--json]
  crew-compat uninstall --game-dir <dir> [--json]
  crew-compat status --game-dir <dir> [--json]
  crew-compat launch-info --game-dir <dir> [--json]
  crew-compat set-account --game-dir <dir> --account-name <name> [--json]

Environment:
  CREW_GBE_DIR   default GBE payload directory when --gbe-dir is not given
                 (otherwise %LOCALAPPDATA%/CrewPlatform/gbe/<release> or
                 <exe dir>/gbe/<release> is used)

Exit codes: 0 = success, 2 = failure (including verify issues).
Failures are printed to stderr as {"ok":false,"error":"<code>","message":"<details>"}.
Flags may appear in any order (e.g. "status --json --game-dir <dir>" and
"status --game-dir <dir> --json" are equivalent); commands take no positional args.
`

type errorOutput struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

func printJSON(w io.Writer, v any, indent bool) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(v)
}

func fail(code, format string, args ...any) int {
	printJSON(os.Stderr, errorOutput{OK: false, Error: code, Message: fmt.Sprintf(format, args...)}, false)
	return 2
}

func failErr(err error) int {
	ce := compat.AsError(err)
	return fail(ce.Code, "%s", ce.Message)
}

func usageError(format string, args ...any) int {
	return fail("usage", format, args...)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// splitFlagArgs separates flag tokens (and the separate value of known
// value-taking flags) from positional arguments before handing them to the
// flag package. The standard flag package stops at the first non-flag token;
// splitting first means flags are accepted in any order relative to each other
// and to stray positional arguments (which every crew-compat command rejects
// with a usage error). valueFlags names the flags that consume the following
// token as their value.
func splitFlagArgs(args []string, valueFlags map[string]bool) (flagArgs, positional []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				continue
			}
			if valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return flagArgs, positional
}

// parseFlags splits args first (see splitFlagArgs) and then parses the flag
// tokens, returning any positional arguments the caller should reject.
func parseFlags(fs *flag.FlagSet, args []string, valueFlags map[string]bool) (help bool, err error, positional []string) {
	flagArgs, positional := splitFlagArgs(args, valueFlags)
	err = fs.Parse(flagArgs)
	if errors.Is(err, flag.ErrHelp) {
		return true, nil, nil
	}
	return false, err, positional
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usageText)
		return usageError("missing command (expected install, verify, repair, uninstall, status, launch-info or set-account)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(os.Stdout, usageText)
		return 0
	case "install":
		return cmdInstall(args[1:])
	case "verify":
		return cmdVerify(args[1:])
	case "repair":
		return cmdRepair(args[1:])
	case "uninstall":
		return cmdUninstall(args[1:])
	case "status":
		return cmdStatus(args[1:])
	case "launch-info":
		return cmdLaunchInfo(args[1:])
	case "set-account":
		return cmdSetAccount(args[1:])
	default:
		fmt.Fprint(os.Stderr, usageText)
		return usageError("unknown command %q (expected install, verify, repair, uninstall, status, launch-info or set-account)", args[0])
	}
}

func parseAppID(s string) (uint32, error) {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("--appid %q must be a positive decimal integer in 1..4294967295", s)
	}
	return uint32(v), nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// install
// ---------------------------------------------------------------------------

type installOutput struct {
	OK          bool     `json:"ok"`
	GameDir     string   `json:"gameDir"`
	GameID      string   `json:"gameId"`
	AppID       uint32   `json:"appId"`
	GBERelease  string   `json:"gbeRelease"`
	GBESource   string   `json:"gbeSource"`
	Mode        string   `json:"mode"`
	LaunchVia   string   `json:"launchVia"`
	Overlay     bool     `json:"overlay"`
	Reinstalled bool     `json:"reinstalled"`
	Files       []string `json:"files"`
	ConfigFiles []string `json:"configFiles"`
}

func stateFilePaths(st *compat.State) []string {
	out := make([]string, 0, len(st.Files))
	for _, f := range st.Files {
		out = append(out, f.Path)
	}
	return out
}

func cmdInstall(args []string) int {
	fs := newFlagSet("install")
	var (
		gameDir    = fs.String("game-dir", "", "game directory")
		manifest   = fs.String("manifest", "", "crewpack.json (required for steamclient mode)")
		appID      = fs.String("appid", "", "Steam AppID (overrides the manifest)")
		account    = fs.String("account-name", "", "account name (default "+compat.DefaultAccountName+")")
		language   = fs.String("language", "", "language (default "+compat.DefaultLanguage+")")
		overlay    = fs.Bool("overlay", true, "enable the experimental overlay config")
		mode       = fs.String("mode", "", "installation mode: auto|regular|steamclient (default auto)")
		listenPort = fs.Int("listen-port", 0, "listen port (default "+strconv.Itoa(compat.DefaultListenPort)+")")
		gbeDir     = fs.String("gbe-dir", "", "GBE payload directory (or CREW_GBE_DIR)")
		gbeRelease = fs.String("gbe-release", "", "GBE release (default: payload release)")
		font       = fs.String("font", "", "Font_Override file name")
		inject     = fs.Bool("inject-extra", false, "copy extra_dlls/ and set DllsToInjectFolder=extra_dlls (steamclient mode)")
		autoAccept = fs.Bool("auto-accept-invite", false, "generate an empty auto_accept_invite.txt")
		supported  = fs.String("supported-languages", "", "comma separated language list (default schinese,english)")
		force      = fs.Bool("force", false, "reinstall even if a healthy installation exists")
		asJSON     = fs.Bool("json", false, "compact JSON output")
	)
	help, err, positional := parseFlags(fs, args, map[string]bool{
		"game-dir": true, "manifest": true, "appid": true, "account-name": true, "language": true,
		"mode": true, "listen-port": true, "gbe-dir": true, "gbe-release": true, "font": true,
		"supported-languages": true,
	})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("install takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("install requires --game-dir <dir>")
	}
	opts := compat.InstallOptions{
		GameDir:          *gameDir,
		ManifestPath:     *manifest,
		AccountName:      *account,
		Language:         *language,
		Overlay:          *overlay,
		Mode:             *mode,
		ListenPort:       *listenPort,
		GBEDir:           *gbeDir,
		GBERelease:       *gbeRelease,
		Font:             *font,
		InjectExtra:      *inject,
		AutoAcceptInvite: *autoAccept,
		Force:            *force,
	}
	if strings.TrimSpace(*appID) != "" {
		id, perr := parseAppID(*appID)
		if perr != nil {
			return usageError("%v", perr)
		}
		opts.AppID = id
		opts.AppIDSet = true
	}
	if strings.TrimSpace(*supported) != "" {
		opts.SupportedLanguages = splitList(*supported)
		if len(opts.SupportedLanguages) == 0 {
			return usageError("--supported-languages must contain at least one language")
		}
	}
	res, ierr := compat.Install(opts)
	if ierr != nil {
		return failErr(ierr)
	}
	st := res.State
	out := installOutput{
		OK:          true,
		GameDir:     opts.GameDir,
		GameID:      st.GameID,
		AppID:       st.AppID,
		GBERelease:  st.GBERelease,
		GBESource:   st.GBESource,
		Mode:        st.Mode,
		LaunchVia:   st.LaunchVia,
		Overlay:     st.Options.Overlay,
		Reinstalled: res.Reinstalled,
		Files:       stateFilePaths(st),
		ConfigFiles: st.ConfigFiles,
	}
	if *asJSON {
		printJSON(os.Stdout, out, false)
		return 0
	}
	if res.Reinstalled {
		fmt.Printf("Reinstalled GBE %s (mode %s, overlay=%v) into %s\n", st.GBERelease, st.Mode, st.Options.Overlay, opts.GameDir)
	} else {
		fmt.Printf("Installed GBE %s (mode %s, overlay=%v) into %s\n", st.GBERelease, st.Mode, st.Options.Overlay, opts.GameDir)
	}
	fmt.Printf("AppID: %d  launchVia: %s\n", st.AppID, st.LaunchVia)
	fmt.Printf("Installed files (%d): %s\n", len(st.Files), strings.Join(out.Files, ", "))
	fmt.Printf("Config files (%d): %s\n", len(st.ConfigFiles), strings.Join(st.ConfigFiles, ", "))
	return 0
}

// ---------------------------------------------------------------------------
// verify
// ---------------------------------------------------------------------------

type verifyOutput struct {
	OK     bool     `json:"ok"`
	Issues []string `json:"issues"`
}

func cmdVerify(args []string) int {
	fs := newFlagSet("verify")
	gameDir := fs.String("game-dir", "", "game directory")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("verify takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("verify requires --game-dir <dir>")
	}
	rep, verr := compat.Verify(*gameDir)
	if verr != nil {
		return failErr(verr)
	}
	issues := rep.Issues
	if issues == nil {
		issues = []string{}
	}
	out := verifyOutput{OK: rep.OK, Issues: issues}
	if *asJSON {
		printJSON(os.Stdout, out, false)
	} else if rep.OK {
		fmt.Println("OK: installation verified")
	} else {
		fmt.Printf("Verification failed (%d issue(s)):\n", len(issues))
		for _, s := range issues {
			fmt.Printf("  - %s\n", s)
		}
	}
	if !rep.OK {
		return 2
	}
	return 0
}

// ---------------------------------------------------------------------------
// repair
// ---------------------------------------------------------------------------

type repairOutput struct {
	OK          bool     `json:"ok"`
	GameDir     string   `json:"gameDir"`
	Mode        string   `json:"mode"`
	LaunchVia   string   `json:"launchVia"`
	GBERelease  string   `json:"gbeRelease"`
	Files       []string `json:"files"`
	ConfigFiles []string `json:"configFiles"`
}

func cmdRepair(args []string) int {
	fs := newFlagSet("repair")
	gameDir := fs.String("game-dir", "", "game directory")
	gbeDir := fs.String("gbe-dir", "", "GBE payload directory (default: the recorded gbeDir)")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true, "gbe-dir": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("repair takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("repair requires --game-dir <dir>")
	}
	res, rerr := compat.Repair(compat.RepairOptions{GameDir: *gameDir, GBEDir: *gbeDir})
	if rerr != nil {
		return failErr(rerr)
	}
	st := res.State
	out := repairOutput{
		OK:          true,
		GameDir:     *gameDir,
		Mode:        st.Mode,
		LaunchVia:   st.LaunchVia,
		GBERelease:  st.GBERelease,
		Files:       stateFilePaths(st),
		ConfigFiles: st.ConfigFiles,
	}
	if *asJSON {
		printJSON(os.Stdout, out, false)
		return 0
	}
	fmt.Printf("Repaired GBE %s (mode %s) in %s\n", st.GBERelease, st.Mode, *gameDir)
	fmt.Printf("Installed files (%d): %s\n", len(st.Files), strings.Join(out.Files, ", "))
	return 0
}

// ---------------------------------------------------------------------------
// uninstall
// ---------------------------------------------------------------------------

type uninstallOutput struct {
	OK       bool     `json:"ok"`
	Restored []string `json:"restored"`
	Removed  []string `json:"removed"`
}

func cmdUninstall(args []string) int {
	fs := newFlagSet("uninstall")
	gameDir := fs.String("game-dir", "", "game directory")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("uninstall takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("uninstall requires --game-dir <dir>")
	}
	res, uerr := compat.Uninstall(*gameDir)
	if uerr != nil {
		return failErr(uerr)
	}
	restored, removed := res.Restored, res.Removed
	if restored == nil {
		restored = []string{}
	}
	if removed == nil {
		removed = []string{}
	}
	if *asJSON {
		printJSON(os.Stdout, uninstallOutput{OK: true, Restored: restored, Removed: removed}, false)
		return 0
	}
	fmt.Printf("Uninstalled GBE from %s\n", *gameDir)
	if len(restored) > 0 {
		fmt.Printf("Restored (%d): %s\n", len(restored), strings.Join(restored, ", "))
	}
	if len(removed) > 0 {
		fmt.Printf("Removed (%d): %s\n", len(removed), strings.Join(removed, ", "))
	}
	return 0
}

// ---------------------------------------------------------------------------
// status
// ---------------------------------------------------------------------------

type statusOutput struct {
	OK bool `json:"ok"`
	compat.Status
}

func cmdStatus(args []string) int {
	fs := newFlagSet("status")
	gameDir := fs.String("game-dir", "", "game directory")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("status takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("status requires --game-dir <dir>")
	}
	st, serr := compat.GetStatus(*gameDir)
	if serr != nil {
		return failErr(serr)
	}
	if st.Issues == nil {
		st.Issues = []string{}
	}
	if *asJSON {
		printJSON(os.Stdout, statusOutput{OK: true, Status: *st}, false)
		return 0
	}
	if !st.Installed {
		fmt.Println("GBE is not installed")
		for _, s := range st.Issues {
			fmt.Printf("  ! %s\n", s)
		}
		return 0
	}
	overlay := "unknown"
	if st.Overlay != nil {
		overlay = strconv.FormatBool(*st.Overlay)
	}
	fmt.Printf("GBE installed: gameId=%s gbeRelease=%s appId=%d mode=%s launchVia=%s overlay=%s issues=%d\n",
		st.GameID, st.GBERelease, st.AppID, st.Mode, st.LaunchVia, overlay, len(st.Issues))
	for _, s := range st.Issues {
		fmt.Printf("  ! %s\n", s)
	}
	return 0
}

// ---------------------------------------------------------------------------
// launch-info
// ---------------------------------------------------------------------------

func cmdLaunchInfo(args []string) int {
	fs := newFlagSet("launch-info")
	gameDir := fs.String("game-dir", "", "game directory")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("launch-info takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("launch-info requires --game-dir <dir>")
	}
	info, lerr := compat.GetLaunchInfo(*gameDir)
	if lerr != nil {
		return failErr(lerr)
	}
	if *asJSON {
		printJSON(os.Stdout, info, false)
		return 0
	}
	if !info.Installed {
		fmt.Println("GBE is not installed; launch the game directly from the manifest")
		return 0
	}
	exe, wd := "", "."
	var cargs []string
	if info.Executable != nil {
		exe = *info.Executable
	}
	if info.WorkingDir != nil {
		wd = *info.WorkingDir
	}
	if info.Args != nil {
		cargs = *info.Args
	}
	fmt.Printf("launchVia=%s executable=%q workingDir=%q args=%v\n", info.LaunchVia, exe, wd, cargs)
	return 0
}

// ---------------------------------------------------------------------------
// set-account
// ---------------------------------------------------------------------------

type setAccountOutput struct {
	OK          bool   `json:"ok"`
	GameDir     string `json:"gameDir"`
	AccountName string `json:"accountName"`
}

func cmdSetAccount(args []string) int {
	fs := newFlagSet("set-account")
	gameDir := fs.String("game-dir", "", "game directory")
	accountName := fs.String("account-name", "", "GBE account name (after trim: 1..64 characters, no CR/LF or control characters)")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"game-dir": true, "account-name": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("set-account takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	if strings.TrimSpace(*gameDir) == "" {
		return usageError("set-account requires --game-dir <dir>")
	}
	// A missing --account-name is an empty name and is reported as
	// invalid_account_name by compat.SetAccount (docs/CONTRACT.md 8.2).
	res, serr := compat.SetAccount(*gameDir, *accountName)
	if serr != nil {
		return failErr(serr)
	}
	out := setAccountOutput{OK: true, GameDir: *gameDir, AccountName: res.AccountName}
	if *asJSON {
		printJSON(os.Stdout, out, false)
		return 0
	}
	fmt.Printf("Account name for %s set to %q\n", *gameDir, res.AccountName)
	return 0
}
