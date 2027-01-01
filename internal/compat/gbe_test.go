package compat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

// writeGBEDir creates a custom GBE payload directory with the given gbe.json
// and files (relative paths -> content).
func writeGBEDir(t *testing.T, gbeJSON string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "gbe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if gbeJSON != "" {
		if err := os.WriteFile(filepath.Join(dir, "gbe.json"), []byte(gbeJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSelectModeFromFixture(t *testing.T) {
	gbeDir := fixtureGBEDir(t)
	p, err := LoadPayload(PayloadOptions{GBEDir: gbeDir})
	if err != nil {
		t.Fatalf("LoadPayload: %v", err)
	}
	if !p.Descriptor || p.Release != fixtureGBERelease || p.SourceKind != "fixture" || p.Dir != gbeDir {
		t.Fatalf("unexpected payload header: %+v", p)
	}
	if !p.Modes[ModeRegular].Available() || !p.Modes[ModeSteamClient].Available() {
		t.Fatalf("fixture modes should both be available: %+v / %+v", p.Modes[ModeRegular], p.Modes[ModeSteamClient])
	}
	if len(p.Fonts) != 1 || p.Fonts[0].Name != "CrewCJKFixture.ttf" {
		t.Fatalf("fonts = %+v", p.Fonts)
	}

	mode, files, err := p.SelectMode(ModeAuto, true, false)
	if err != nil || mode != ModeSteamClient {
		t.Fatalf("auto/overlay=true: mode=%q err=%v", mode, err)
	}
	if len(files) != 6 {
		t.Fatalf("steamclient mode without extra should select 6 files, got %d: %+v", len(files), files)
	}
	for _, f := range files {
		if isExtraFile(f) {
			t.Fatalf("extra file selected without inject-extra: %+v", f)
		}
		if strings.EqualFold(f.To, "steam_api64.dll") || strings.EqualFold(f.To, "steam_api.dll") {
			t.Fatalf("steamclient selection must not touch steam_api dlls: %+v", f)
		}
	}

	mode, files, err = p.SelectMode(ModeAuto, false, false)
	if err != nil || mode != ModeRegular {
		t.Fatalf("auto/overlay=false: mode=%q err=%v", mode, err)
	}
	if len(files) != 2 || files[0].To != "steam_api64.dll" || files[1].To != "steam_api.dll" {
		t.Fatalf("unexpected regular files: %+v", files)
	}

	mode, files, err = p.SelectMode(ModeAuto, true, true)
	if err != nil || mode != ModeSteamClient {
		t.Fatalf("auto/overlay=true/injectExtra: mode=%q err=%v", mode, err)
	}
	extras := 0
	for _, f := range files {
		if isExtraFile(f) {
			extras++
		}
	}
	if extras != 2 || len(files) != 8 {
		t.Fatalf("injectExtra should add 2 extra files, got %d extras of %d files", extras, len(files))
	}

	mode, _, err = p.SelectMode(ModeRegular, true, false)
	if err != nil || mode != ModeRegular {
		t.Fatalf("explicit regular: mode=%q err=%v", mode, err)
	}
	if _, _, err := p.SelectMode("turbo", true, false); codeOf(err) != CodeOptionInvalid {
		t.Fatalf("invalid mode: got %v, want option_invalid", err)
	}
	// regular mode never includes extras even with injectExtra
	_, files, err = p.SelectMode(ModeRegular, true, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if isExtraFile(f) {
			t.Fatalf("regular mode selected an extra file: %+v", f)
		}
	}
}

func TestDefaultMappingWithoutGBEJSON(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)

	gbeCopy := newGBECopy(t)
	if err := os.Remove(filepath.Join(gbeCopy, "gbe.json")); err != nil {
		t.Fatal(err)
	}
	// Also remove fonts: the default upstream mapping has no font config.
	if err := os.RemoveAll(filepath.Join(gbeCopy, "fonts")); err != nil {
		t.Fatal(err)
	}
	releaseDir := filepath.Join(gbeCopy, "release")

	p, err := LoadPayload(PayloadOptions{GBEDir: releaseDir})
	if err != nil {
		t.Fatalf("LoadPayload(release dir): %v", err)
	}
	if p.Descriptor {
		t.Fatal("descriptor flag should be false without gbe.json")
	}
	if p.Release != "" {
		t.Fatalf("release should not be inferred from a dir named 'release', got %q", p.Release)
	}
	if p.SourceKind != "upstream" {
		t.Fatalf("source kind = %q, want upstream", p.SourceKind)
	}
	if !p.Modes[ModeRegular].Available() || !p.Modes[ModeSteamClient].Available() {
		t.Fatalf("default mapping should provide both modes: %+v / %+v", p.Modes[ModeRegular], p.Modes[ModeSteamClient])
	}
	// default regular mapping = regular/x64/steam_api64.dll only (CONTRACT 4.2 example)
	mode, files, err := p.SelectMode(ModeRegular, false, false)
	if err != nil || mode != ModeRegular || len(files) != 1 || files[0].To != "steam_api64.dll" {
		t.Fatalf("default regular selection: mode=%q files=%+v err=%v", mode, files, err)
	}
	// default steamclient mapping = 6 base files (loader x86 optional, extras excluded)
	mode, files, err = p.SelectMode(ModeSteamClient, true, false)
	if err != nil || mode != ModeSteamClient || len(files) != 6 {
		t.Fatalf("default steamclient selection: mode=%q files=%d err=%v", mode, len(files), err)
	}

	// End-to-end: auto/overlay=true selects steamclient; release defaults to 2026_09_27.
	res := mustInstall(t, baseInstall(t, gameDir, releaseDir, nil))
	if res.Mode != ModeSteamClient {
		t.Fatalf("mode = %q, want steamclient", res.Mode)
	}
	if res.State.GBERelease != DefaultGBERelease || res.State.GBESource != "upstream" {
		t.Fatalf("unexpected gbe metadata: release=%q source=%q", res.State.GBERelease, res.State.GBESource)
	}
	if res.State.Options.Font != "" {
		t.Fatalf("no fonts in default mapping, Font_Override should be empty: %q", res.State.Options.Font)
	}
	if strings.Contains(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), "Font_Override=CrewCJKFixture.ttf") {
		t.Fatal("Font_Override should be empty")
	}
	mustNotExist(t, filepath.Join(gameDir, "steam_settings", "fonts"))
	mustVerifyOK(t, gameDir)

	// Force regular via the same release dir.
	res = mustInstall(t, baseInstall(t, gameDir, releaseDir, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
		o.Force = true
	}))
	if res.Mode != ModeRegular || res.State.LaunchVia != LaunchViaDirect {
		t.Fatalf("force regular from default mapping failed: %+v", res.State)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after default-mapping roundtrip")
}

func TestMissingRequiredFiles(t *testing.T) {
	gbeCopy := newGBECopy(t)
	// Break the steamclient mode by removing a required DLL.
	if err := os.Remove(filepath.Join(gbeCopy, "release", "steamclient_experimental", "steamclient64.dll")); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPayload(PayloadOptions{GBEDir: gbeCopy})
	if err != nil {
		t.Fatalf("LoadPayload should fail only at mode selection: %v", err)
	}
	if !p.Modes[ModeSteamClient].Declared || len(p.Modes[ModeSteamClient].MissingRequired) != 1 {
		t.Fatalf("missing required not recorded: %+v", p.Modes[ModeSteamClient])
	}
	if p.Modes[ModeSteamClient].Available() {
		t.Fatal("steamclient should not be available")
	}
	if _, _, err := p.SelectMode(ModeSteamClient, true, false); codeOf(err) != CodeGBEPayloadInvalid {
		t.Fatalf("explicit steamclient with missing required: got %v, want gbe_payload_invalid", err)
	} else if !strings.Contains(err.Error(), "steamclient64.dll") {
		t.Fatalf("error should name the missing file: %v", err)
	}
	// auto falls back to regular when steamclient is incomplete.
	mode, _, err := p.SelectMode(ModeAuto, true, false)
	if err != nil || mode != ModeRegular {
		t.Fatalf("auto fallback: mode=%q err=%v", mode, err)
	}

	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	_, err = Install(baseInstall(t, gameDir, gbeCopy, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
	}))
	wantErrCode(t, err, CodeGBEPayloadInvalid)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after missing-payload error")

	// auto/overlay=true silently falls back to regular in this payload.
	res := mustInstall(t, baseInstall(t, gameDir, gbeCopy, nil))
	if res.Mode != ModeRegular {
		t.Fatalf("auto should fall back to regular, got %q", res.Mode)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)

	// Now break regular too: no usable mode at all.
	if err := os.Remove(filepath.Join(gbeCopy, "release", "regular", "x64", "steam_api64.dll")); err != nil {
		t.Fatal(err)
	}
	_, err = Install(baseInstall(t, gameDir, gbeCopy, nil))
	wantErrCode(t, err, CodeGBEPayloadInvalid)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after all-modes-broken error")

	// Optional missing files are skipped silently.
	gbeCopy2 := newGBECopy(t)
	for _, rel := range []string{
		"release/steamclient_experimental/steamclient_loader_x86.exe",
		"release/steamclient_experimental/extra_dlls/steamclient_extra_x64.dll",
		"release/steamclient_experimental/extra_dlls/steamclient_extra_x86.dll",
		"release/regular/x86/steam_api.dll",
		"fonts/CrewCJKFixture.ttf",
	} {
		if err := os.Remove(filepath.Join(gbeCopy2, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	res = mustInstall(t, baseInstall(t, gameDir, gbeCopy2, func(o *InstallOptions) { o.InjectExtra = true }))
	if res.Mode != ModeSteamClient {
		t.Fatalf("mode = %q", res.Mode)
	}
	// injectExtra requested but no extra files exist => option persisted as false.
	if res.State.Options.InjectExtra {
		t.Fatal("injectExtra should be false when no extra file exists")
	}
	if strings.Contains(mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini")), "DllsToInjectFolder=extra_dlls") {
		t.Fatal("DllsToInjectFolder should stay empty when no extra file exists")
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
}

func TestPayloadValidationErrors(t *testing.T) {
	base := map[string]string{
		"regular/game.dll":              "emu",
		"sc/steamclient.dll":            "emu",
		"sc/steamclient64.dll":          "emu",
		"sc/GameOverlayRenderer.dll":    "ov",
		"sc/GameOverlayRenderer64.dll":  "ov",
		"sc/steamclient_loader_x64.exe": "loader",
	}
	validSC := `{"from":"sc/steamclient.dll","to":"steamclient.dll","role":"steamclient-emu","required":true},
		{"from":"sc/steamclient64.dll","to":"steamclient64.dll","role":"steamclient-emu","required":true},
		{"from":"sc/GameOverlayRenderer.dll","to":"GameOverlayRenderer.dll","role":"overlay","required":true},
		{"from":"sc/GameOverlayRenderer64.dll","to":"GameOverlayRenderer64.dll","role":"overlay","required":true},
		{"from":"sc/steamclient_loader_x64.exe","to":"steamclient_loader_x64.exe","role":"loader","required":true}`
	valid := `{"release":"2026_09_27","modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll","role":"steam-api-emu","required":true}],"steamclient":[` + validSC + `]}}`

	if _, err := LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, valid, base)}); err != nil {
		t.Fatalf("valid custom payload rejected: %v", err)
	}
	cases := []struct {
		name  string
		gbe   string
		files map[string]string
	}{
		{"invalid-json", `{not json`, base},
		{"no-modes", `{"release":"2026_09_27"}`, base},
		{"empty-modes", `{"modes":{}}`, base},
		{"unknown-mode", `{"modes":{"turbo":[{"from":"regular/game.dll","to":"steam_api64.dll","required":true}]}}`, base},
		{"bad-release", `{"release":"bad/release","modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll"}]}}`, base},
		{"empty-from-to", `{"modes":{"regular":[{"from":"","to":""}]}}`, base},
		{"dotdot-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"../evil.dll"}]}}`, base},
		{"absolute-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"/evil.dll"}]}}`, base},
		{"backslash-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"sub\\evil.dll"}]}}`, base},
		{"colon-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"C:evil.dll"}]}}`, base},
		{"reserved-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"CON.dll"}]}}`, base},
		{"steam-settings-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"steam_settings/x.dll"}]}}`, base},
		{"crewcompat-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":".crewcompat/x.dll"}]}}`, base},
		{"dotdot-from", `{"modes":{"regular":[{"from":"../outside.dll","to":"x.dll"}]}}`, base},
		{"duplicate-to", `{"modes":{"regular":[{"from":"regular/game.dll","to":"a.dll"},{"from":"regular/game.dll","to":"A.DLL"}]}}`, base},
		{"steamclient-touches-steam-api", `{"modes":{"steamclient":[` + validSC + `,{"from":"regular/game.dll","to":"steam_api64.dll","role":"steam-api-emu"}]}}`, base},
		{"steamclient-touches-steam-api32", `{"modes":{"steamclient":[` + validSC + `,{"from":"regular/game.dll","to":"STEAM_API.DLL","role":"steam-api-emu-32"}]}}`, base},
		{"fonts-dotdot", `{"modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll"}]},"fonts":["../*.ttf"]}`, base},
		{"fonts-absolute", `{"modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll"}]},"fonts":["/etc/*"]}`, base},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, tc.gbe, tc.files)})
			if err == nil {
				t.Fatalf("LoadPayload accepted %s", tc.name)
			}
			if codeOf(err) != CodeGBEPayloadInvalid {
				t.Fatalf("code = %q, want gbe_payload_invalid (err=%v)", codeOf(err), err)
			}
		})
	}

	// A missing required file is recorded at load time and rejected when the
	// mode is selected (see also TestMissingRequiredFiles).
	missingFrom := `{"modes":{"regular":[{"from":"nope.dll","to":"steam_api64.dll","required":true}]}}`
	pm, err := LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, missingFrom, base)})
	if err != nil {
		t.Fatalf("LoadPayload(missing required): %v", err)
	}
	if pm.Modes[ModeRegular].Available() {
		t.Fatal("mode with missing required file must not be available")
	}
	if _, _, err := pm.SelectMode(ModeRegular, false, false); codeOf(err) != CodeGBEPayloadInvalid {
		t.Fatalf("selecting a mode with missing required file: got %v, want gbe_payload_invalid", err)
	}

	// Steamclient mode without a role=loader entry cannot be selected.
	noLoader := `{"modes":{"steamclient":[
		{"from":"sc/steamclient.dll","to":"steamclient.dll","role":"steamclient-emu","required":true},
		{"from":"sc/steamclient64.dll","to":"steamclient64.dll","role":"steamclient-emu","required":true}
	]}}`
	p, err := LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, noLoader, base)})
	if err != nil {
		t.Fatalf("LoadPayload(no loader): %v", err)
	}
	if _, _, err := p.SelectMode(ModeSteamClient, true, false); codeOf(err) != CodeGBEPayloadInvalid {
		t.Fatalf("steamclient without loader: got %v, want gbe_payload_invalid", err)
	}

	// Required defaults to true when omitted; required:false is optional.
	reqDefault := `{"modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll"}]}}`
	p, err = LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, reqDefault, map[string]string{})})
	if err == nil {
		if p.Modes[ModeRegular].Available() {
			t.Fatal("omitted required should default to required=true")
		}
		if _, _, err := p.SelectMode(ModeRegular, false, false); codeOf(err) != CodeGBEPayloadInvalid {
			t.Fatalf("missing default-required file: got %v, want gbe_payload_invalid", err)
		}
	} else {
		t.Fatalf("LoadPayload(reqDefault): %v", err)
	}
	optFalse := `{"modes":{"regular":[{"from":"regular/game.dll","to":"steam_api64.dll","required":true},{"from":"nope.dll","to":"nope.dll","required":false}]}}`
	p, err = LoadPayload(PayloadOptions{GBEDir: writeGBEDir(t, optFalse, base)})
	if err != nil {
		t.Fatalf("LoadPayload(optional missing): %v", err)
	}
	if !p.Modes[ModeRegular].Available() {
		t.Fatal("missing optional file should not make the mode unavailable")
	}
	_, files, err := p.SelectMode(ModeRegular, false, false)
	if err != nil || len(files) != 1 {
		t.Fatalf("optional missing file should be skipped: files=%d err=%v", len(files), err)
	}
}

func TestNoGBEJSONInvalidDirectory(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPayload(PayloadOptions{GBEDir: empty}); codeOf(err) != CodeGBEPayloadInvalid {
		t.Fatalf("empty dir without gbe.json: got %v, want gbe_payload_invalid", err)
	}
	// A dir with only regular/ but no x64 dll: declared but not available.
	partial := filepath.Join(t.TempDir(), "partial")
	if err := os.MkdirAll(filepath.Join(partial, "regular"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPayload(PayloadOptions{GBEDir: partial})
	if err != nil {
		t.Fatalf("LoadPayload(partial): %v", err)
	}
	if p.Modes[ModeRegular].Available() || p.Modes[ModeSteamClient] != nil {
		t.Fatalf("unexpected mode availability: %+v", p.Modes)
	}
	if _, _, err := p.SelectMode(ModeAuto, false, false); codeOf(err) != CodeGBEPayloadInvalid {
		t.Fatalf("auto with no usable mode: got %v, want gbe_payload_invalid", err)
	}
}

func TestResolveGBEDirAndRelease(t *testing.T) {
	gbeDir := fixtureGBEDir(t)
	// Explicit dir.
	got, err := ResolveGBEDir(PayloadOptions{GBEDir: gbeDir})
	if err != nil || got != gbeDir {
		t.Fatalf("explicit dir: got %q err=%v", got, err)
	}
	// Explicit missing dir.
	if _, err := ResolveGBEDir(PayloadOptions{GBEDir: filepath.Join(t.TempDir(), "nope")}); codeOf(err) != CodeGBEDirNotFound {
		t.Fatalf("missing explicit dir: got %v, want gbe_dir_not_found", err)
	}
	// Env var.
	t.Setenv("CREW_GBE_DIR", gbeDir)
	got, err = ResolveGBEDir(PayloadOptions{})
	if err != nil || got != gbeDir {
		t.Fatalf("CREW_GBE_DIR: got %q err=%v", got, err)
	}
	t.Setenv("CREW_GBE_DIR", "")
	// Default LOCALAPPDATA path.
	local := t.TempDir()
	defDir := filepath.Join(local, "CrewPlatform", "gbe", fixtureGBERelease)
	copyDirTest(t, gbeDir, defDir)
	t.Setenv("LOCALAPPDATA", local)
	got, err = ResolveGBEDir(PayloadOptions{})
	if err != nil || got != defDir {
		t.Fatalf("LOCALAPPDATA default: got %q err=%v", got, err)
	}
	// Exe dir fallback when LOCALAPPDATA has nothing.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	exeDir := t.TempDir()
	exeFallback := filepath.Join(exeDir, "gbe", fixtureGBERelease)
	if err := os.MkdirAll(exeFallback, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveGBEDir(PayloadOptions{ExeDir: exeDir})
	if err != nil || got != exeFallback {
		t.Fatalf("exe-dir fallback: got %q err=%v", got, err)
	}
	// Nothing found.
	if _, err := ResolveGBEDir(PayloadOptions{ExeDir: t.TempDir(), GBERelease: "1999_01_01"}); codeOf(err) != CodeGBEDirNotFound {
		t.Fatalf("nothing found: got %v, want gbe_dir_not_found", err)
	}

	// Release override wins over gbe.json.release.
	p, err := LoadPayload(PayloadOptions{GBEDir: gbeDir, GBERelease: "custom_1"})
	if err != nil || p.Release != "custom_1" {
		t.Fatalf("release override: got %q err=%v", p.Release, err)
	}
	if _, err := LoadPayload(PayloadOptions{GBEDir: gbeDir, GBERelease: "bad/release"}); codeOf(err) != CodeOptionInvalid {
		t.Fatalf("invalid release: got %v, want option_invalid", err)
	}
	// Release inference from a dated directory name.
	dated := filepath.Join(t.TempDir(), "fixture-gbe-2027_01_02")
	copyDirTest(t, gbeDir, dated)
	p, err = LoadPayload(PayloadOptions{GBEDir: dated})
	if err != nil {
		t.Fatal(err)
	}
	if p.Release != "2026_09_27" {
		// gbe.json declares 2026_09_27, which wins over the dir name.
		t.Fatalf("descriptor release should win: %q", p.Release)
	}
	// Without gbe.json the dir name is used.
	if err := os.Remove(filepath.Join(dated, "gbe.json")); err != nil {
		t.Fatal(err)
	}
	p, err = LoadPayload(PayloadOptions{GBEDir: filepath.Join(dated, "release")})
	if err != nil {
		t.Fatal(err)
	}
	if p.Release != "" {
		t.Fatalf("release inference for 'release' dir should be empty, got %q", p.Release)
	}
	// Direct gbeDir pointing at the fixture root with env works end to end.
	t.Setenv("CREW_GBE_DIR", gbeDir)
	gameDir := newGame(t)
	res, err := Install(InstallOptions{GameDir: gameDir, AppID: 42, AppIDSet: true, Overlay: false, Mode: ModeRegular})
	if err != nil {
		t.Fatalf("install via CREW_GBE_DIR: %v", err)
	}
	if res.Mode != ModeRegular || res.State.GBERelease != fixtureGBERelease {
		t.Fatalf("unexpected result: %+v", res.State)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
}

func TestPayloadCannotOverwriteExecutable(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	files := map[string]string{"sc/x.dll": "evil", "sc/loader.exe": "loader"}
	gbe := `{"release":"2026_09_27","modes":{"steamclient":[
		{"from":"sc/x.dll","to":"DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe","role":"payload","required":true},
		{"from":"sc/loader.exe","to":"steamclient_loader_x64.exe","role":"loader","required":true}
	]}}`
	gbeDir := writeGBEDir(t, gbe, files)
	_, err := Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) { o.Mode = ModeSteamClient }))
	wantErrCode(t, err, CodeTargetIsExecutable)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after exe-overwrite attempt")

	// Case-insensitive match of the launch executable is also refused.
	gbeUpper := `{"release":"2026_09_27","modes":{"steamclient":[
		{"from":"sc/x.dll","to":"demogame/binaries/win64/demogame-win64-shipping.exe","role":"payload","required":true},
		{"from":"sc/loader.exe","to":"steamclient_loader_x64.exe","role":"loader","required":true}
	]}}`
	_, err = Install(baseInstall(t, gameDir, writeGBEDir(t, gbeUpper, files), func(o *InstallOptions) { o.Mode = ModeSteamClient }))
	wantErrCode(t, err, CodeTargetIsExecutable)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after case-insensitive exe-overwrite attempt")

	// A regular-mode payload that targets the exe is refused too.
	gbeRegular := `{"release":"2026_09_27","modes":{"regular":[
		{"from":"sc/x.dll","to":"DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe","role":"steam-api-emu","required":true}
	]}}`
	_, err = Install(baseInstall(t, gameDir, writeGBEDir(t, gbeRegular, files), func(o *InstallOptions) { o.Mode = ModeRegular }))
	wantErrCode(t, err, CodeTargetIsExecutable)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after regular exe-overwrite attempt")
}

func TestFixtureIsMarkedAsFixture(t *testing.T) {
	root := fixtureGBEDir(t)
	data := mustReadFile(t, filepath.Join(root, "gbe.json"))
	var d GbeDescriptor
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatalf("fixture gbe.json invalid: %v", err)
	}
	if d.Fixture == nil || !*d.Fixture {
		t.Fatal("fixture gbe.json must set \"fixture\": true")
	}
	if !strings.Contains(strings.ToLower(d.Source), "fixture") || !strings.Contains(d.Source, "NOT A REAL") {
		t.Fatalf("fixture source must clearly state it is a fixture: %q", d.Source)
	}
	readme := mustReadString(t, filepath.Join(root, "README.md"))
	if !strings.Contains(readme, "不是真实 GBE") {
		t.Fatal("fixture README must state that it is not real GBE")
	}
	err := filepath.WalkDir(root, func(p string, entry os.DirEntry, werr error) error {
		if werr != nil || entry.IsDir() {
			return werr
		}
		if strings.HasSuffix(p, ".dll") || strings.HasSuffix(p, ".exe") || strings.HasSuffix(p, ".ttf") {
			content := mustReadString(t, p)
			if !strings.Contains(content, "TEST FIXTURE") || !strings.Contains(content, "NOT A REAL") {
				t.Errorf("fixture file %s must contain the TEST FIXTURE / NOT A REAL marker", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInstallValidationErrors(t *testing.T) {
	gbeDir := fixtureGBEDir(t)
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)

	// Missing game dir.
	_, err := Install(InstallOptions{GameDir: filepath.Join(t.TempDir(), "absent"), AppID: 1, AppIDSet: true, Mode: ModeRegular, GBEDir: gbeDir})
	wantErrCode(t, err, CodeGameDirInvalid)

	// Missing manifest file.
	_, err = Install(InstallOptions{GameDir: gameDir, ManifestPath: filepath.Join(t.TempDir(), "missing.json"), Overlay: true, GBEDir: gbeDir})
	wantErrCode(t, err, CodeManifestInvalid)

	// Corrupt manifest file.
	badManifest := filepath.Join(t.TempDir(), "crewpack.json")
	if err := os.WriteFile(badManifest, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Install(InstallOptions{GameDir: gameDir, ManifestPath: badManifest, Overlay: true, GBEDir: gbeDir})
	wantErrCode(t, err, CodeManifestInvalid)

	// No manifest and no appid.
	_, err = Install(InstallOptions{GameDir: gameDir, Overlay: false, Mode: ModeRegular, GBEDir: gbeDir})
	wantErrCode(t, err, CodeAppIDInvalid)
	// appid 0 is rejected.
	_, err = Install(InstallOptions{GameDir: gameDir, Overlay: false, Mode: ModeRegular, GBEDir: gbeDir, AppIDSet: true, AppID: 0})
	wantErrCode(t, err, CodeAppIDInvalid)

	// Manifest with a launch executable that is not in the game dir.
	m, err := crewpack.ManifestFromDir(gameDir, crewpack.BuildOptions{
		GameID: fixtureGameID, Title: "Demo Game", Version: "1.0.0", Mode: crewpack.ModePrepared,
		AppID: "4824220", Executable: fixtureExe, WorkingDir: ".", CreatedAt: "2026-12-30T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("ManifestFromDir: %v", err)
	}
	m.Launch.Executable = "Missing/Game.exe"
	ghost := []byte("ghost")
	ghostSum := sha256.Sum256(ghost)
	m.Files = append(m.Files, crewpack.FileEntry{Path: "game/Missing/Game.exe", Size: int64(len(ghost)), SHA256: hex.EncodeToString(ghostSum[:])})
	data, _ := json.MarshalIndent(m, "", "  ")
	ghostManifest := filepath.Join(t.TempDir(), "crewpack.json")
	if err := os.WriteFile(ghostManifest, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Install(InstallOptions{GameDir: gameDir, ManifestPath: ghostManifest, Overlay: false, Mode: ModeRegular, GBEDir: gbeDir})
	wantErrCode(t, err, CodeLaunchExecutableMissing)

	// steamclient mode without a manifest.
	_, err = Install(InstallOptions{GameDir: gameDir, AppID: 42, AppIDSet: true, Overlay: true, Mode: ModeSteamClient, GBEDir: gbeDir})
	wantErrCode(t, err, CodeManifestRequired)
	// auto + overlay=true without a manifest selects steamclient => manifest required.
	_, err = Install(InstallOptions{GameDir: gameDir, AppID: 42, AppIDSet: true, Overlay: true, Mode: ModeAuto, GBEDir: gbeDir})
	wantErrCode(t, err, CodeManifestRequired)

	// Missing payload dir.
	_, err = Install(InstallOptions{GameDir: gameDir, AppID: 42, AppIDSet: true, Overlay: false, Mode: ModeRegular, GBEDir: filepath.Join(t.TempDir(), "nope")})
	wantErrCode(t, err, CodeGBEDirNotFound)

	// None of the above touched the game directory.
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after validation errors")

	// Source-mode manifest is accepted (compatibility.installed=false).
	srcManifest := writeManifest(t, gameDir, func(o *crewpack.BuildOptions) { o.Mode = crewpack.ModeSource })
	res, err := Install(InstallOptions{GameDir: gameDir, ManifestPath: srcManifest, Overlay: false, Mode: ModeRegular, GBEDir: gbeDir})
	if err != nil {
		t.Fatalf("source-mode manifest install: %v", err)
	}
	if res.State.Mode != ModeRegular || res.State.GameID != fixtureGameID {
		t.Fatalf("unexpected state: %+v", res.State)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after source-mode manifest test")
}
