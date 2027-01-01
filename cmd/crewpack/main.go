// Command crewpack is the CrewPack v1 builder / verifier / extractor CLI.
//
// Exit codes: 0 success, 2 any failure. Failures print
// {"ok":false,"error":"<code>","message":"..."} to stderr and never panic.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

const usageText = `crewpack - CrewPack v1 builder, verifier and extractor

Usage:
  crewpack build --game-dir <dir> --id <gameId> --title <title> --version <version>
                 --mode prepared|source --appid <n> --exe <relative exe>
                 [--workdir <dir>] [--arg <arg>]... [--notes <text>]
                 [--gbe-release <release>] [--installed=true|false]
                 [--out <file.zip>] [--generator <name>]
  crewpack inspect <zip> [--json]
  crewpack verify <zip> [--json]
  crewpack extract <zip> --dest <dir> [--replace] [--json]

Exit codes: 0 = success, 2 = failure. Failures are printed to stderr as
{"ok":false,"error":"<code>","message":"<details>"}.
Flags and the positional <zip> argument may appear in any order: both
"inspect demo.zip --json" and "inspect --json demo.zip" work (likewise
"extract demo.zip --dest out --json" and "extract --dest out --json demo.zip").
`

type errorOutput struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

type buildOutput struct {
	OK            bool   `json:"ok"`
	Archive       string `json:"archive"`
	ArchiveSHA256 string `json:"archiveSha256"`
	FileCount     int    `json:"fileCount"`
	TotalBytes    int64  `json:"totalBytes"`
	ChecksumFile  string `json:"checksumFile"`
}

type inspectOutput struct {
	ArchiveSHA256 string             `json:"archiveSha256"`
	Manifest      *crewpack.Manifest `json:"manifest"`
}

type verifyOutput struct {
	OK            bool               `json:"ok"`
	ArchiveSHA256 string             `json:"archiveSha256"`
	Manifest      *crewpack.Manifest `json:"manifest"`
}

type extractOutput struct {
	OK            bool               `json:"ok"`
	Dest          string             `json:"dest"`
	ArchiveSHA256 string             `json:"archiveSha256"`
	FileCount     int                `json:"fileCount"`
	TotalBytes    int64              `json:"totalBytes"`
	Manifest      *crewpack.Manifest `json:"manifest"`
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
	ce := crewpack.AsError(err)
	return fail(ce.Code, "%s", ce.Message)
}

func usageError(format string, args ...any) int {
	return fail("usage", format, args...)
}

// stringList is a repeatable string flag (--arg a --arg b).
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// optBool is a tri-state boolean flag: --installed=true, --installed=false or
// bare --installed (true); unset leaves IsSet=false.
type optBool struct {
	IsSet bool
	Value bool
}

func (b *optBool) String() string {
	if !b.IsSet {
		return ""
	}
	return strconv.FormatBool(b.Value)
}

func (b *optBool) Set(v string) error {
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("invalid boolean %q (use true or false)", v)
	}
	b.IsSet = true
	b.Value = parsed
	return nil
}

func (b *optBool) IsBoolFlag() bool { return true }

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseFlags separates flags from positional arguments before parsing, so
// that flags may appear before or after the positional <zip> argument (the
// standard flag package stops at the first non-flag token). valueFlags names
// the flags that consume a following argument (e.g. "dest").
func parseFlags(fs *flag.FlagSet, args []string, valueFlags map[string]bool) (help bool, err error, positional []string) {
	var flagArgs []string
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
		return usageError("missing command (expected build, inspect, verify or extract)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(os.Stdout, usageText)
		return 0
	case "build":
		return cmdBuild(args[1:])
	case "inspect":
		return cmdInspect(args[1:])
	case "verify":
		return cmdVerify(args[1:])
	case "extract":
		return cmdExtract(args[1:])
	default:
		fmt.Fprint(os.Stderr, usageText)
		return usageError("unknown command %q (expected build, inspect, verify or extract)", args[0])
	}
}

func cmdBuild(args []string) int {
	fs := newFlagSet("build")
	var (
		gameDir   = fs.String("game-dir", "", "game directory to pack")
		id        = fs.String("id", "", "gameId")
		title     = fs.String("title", "", "game title")
		version   = fs.String("version", "", "game version")
		mode      = fs.String("mode", "", "prepared or source")
		appID     = fs.String("appid", "", "Steam AppID (positive integer)")
		exe       = fs.String("exe", "", "launch executable, relative to the game directory")
		workdir   = fs.String("workdir", ".", "working directory, relative to the game directory")
		notes     = fs.String("notes", "", "optional notes")
		gbeRel    = fs.String("gbe-release", "", "GBE release (default "+crewpack.DefaultGBERelease+")")
		out       = fs.String("out", "", "output zip (default <id>-<version>.crewpack.zip)")
		generator = fs.String("generator", "", "generator string (default "+crewpack.DefaultGenerator+")")
	)
	var argList stringList
	fs.Var(&argList, "arg", "game launch argument (repeatable)")
	var installed optBool
	fs.Var(&installed, "installed", "compatibility.installed (true|false, default: true for prepared, false for source)")
	help, err, positional := parseFlags(fs, args, map[string]bool{
		"game-dir": true, "id": true, "title": true, "version": true, "mode": true, "appid": true,
		"exe": true, "workdir": true, "arg": true, "notes": true, "gbe-release": true, "out": true, "generator": true,
	})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	if len(positional) != 0 {
		return usageError("build takes no positional arguments (got %q)", strings.Join(positional, " "))
	}
	missing := []string{}
	for _, req := range []struct{ name, val string }{
		{"--game-dir", *gameDir}, {"--id", *id}, {"--title", *title}, {"--version", *version},
		{"--mode", *mode}, {"--appid", *appID}, {"--exe", *exe},
	} {
		if strings.TrimSpace(req.val) == "" {
			missing = append(missing, req.name)
		}
	}
	if len(missing) > 0 {
		return usageError("missing required flag(s): %s", strings.Join(missing, ", "))
	}
	zipPath := *out
	if strings.TrimSpace(zipPath) == "" {
		zipPath = fmt.Sprintf("%s-%s.crewpack.zip", *id, *version)
	}
	opts := crewpack.BuildOptions{
		GameID:     *id,
		Title:      *title,
		Version:    *version,
		Mode:       *mode,
		AppID:      *appID,
		Executable: *exe,
		WorkingDir: *workdir,
		Args:       []string(argList),
		Notes:      *notes,
		GbeRelease: *gbeRel,
		Generator:  *generator,
	}
	if installed.IsSet {
		v := installed.Value
		opts.Installed = &v
	}
	absOut, err := filepath.Abs(zipPath)
	if err != nil {
		return failErr(err)
	}
	sha, manifest, err := crewpack.Build(opts, *gameDir, absOut)
	if err != nil {
		return failErr(err)
	}
	sumPath, err := crewpack.WriteChecksumFile(absOut, sha)
	if err != nil {
		return failErr(err)
	}
	var total int64
	for _, f := range manifest.Files {
		total += f.Size
	}
	printJSON(os.Stdout, buildOutput{
		OK:            true,
		Archive:       absOut,
		ArchiveSHA256: sha,
		FileCount:     len(manifest.Files),
		TotalBytes:    total,
		ChecksumFile:  sumPath,
	}, false)
	return 0
}

func requireOnePositional(cmd string, positional []string) (string, int, bool) {
	if len(positional) != 1 {
		return "", usageError("%s requires exactly one <zip> argument (got %d)", cmd, len(positional)), false
	}
	return positional[0], 0, true
}

func cmdInspect(args []string) int {
	fs := newFlagSet("inspect")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, nil)
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	zipPath, code, ok := requireOnePositional("inspect", positional)
	if !ok {
		return code
	}
	m, sha, err := crewpack.InspectArchive(zipPath)
	if err != nil {
		return failErr(err)
	}
	printJSON(os.Stdout, inspectOutput{ArchiveSHA256: sha, Manifest: m}, !*asJSON)
	return 0
}

func cmdVerify(args []string) int {
	fs := newFlagSet("verify")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, nil)
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	zipPath, code, ok := requireOnePositional("verify", positional)
	if !ok {
		return code
	}
	m, err := crewpack.VerifyArchive(zipPath, crewpack.DefaultLimits())
	if err != nil {
		return failErr(err)
	}
	_, sha, err := crewpack.InspectArchive(zipPath)
	if err != nil {
		return failErr(err)
	}
	printJSON(os.Stdout, verifyOutput{OK: true, ArchiveSHA256: sha, Manifest: m}, !*asJSON)
	return 0
}

func cmdExtract(args []string) int {
	fs := newFlagSet("extract")
	dest := fs.String("dest", "", "destination directory")
	replace := fs.Bool("replace", false, "replace an existing destination directory")
	asJSON := fs.Bool("json", false, "compact JSON output")
	help, err, positional := parseFlags(fs, args, map[string]bool{"dest": true})
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return 0
	}
	if err != nil {
		return usageError("%v", err)
	}
	zipPath, code, ok := requireOnePositional("extract", positional)
	if !ok {
		return code
	}
	if strings.TrimSpace(*dest) == "" {
		return usageError("extract requires --dest <dir>")
	}
	m, err := crewpack.ExtractWithManifest(zipPath, *dest, crewpack.DefaultLimits(), *replace)
	if err != nil {
		return failErr(err)
	}
	_, sha, err := crewpack.InspectArchive(zipPath)
	if err != nil {
		return failErr(err)
	}
	absDest, err := filepath.Abs(*dest)
	if err != nil {
		return failErr(err)
	}
	var total int64
	for _, f := range m.Files {
		total += f.Size
	}
	printJSON(os.Stdout, extractOutput{
		OK:            true,
		Dest:          absDest,
		ArchiveSHA256: sha,
		FileCount:     len(m.Files),
		TotalBytes:    total,
		Manifest:      m,
	}, !*asJSON)
	return 0
}
