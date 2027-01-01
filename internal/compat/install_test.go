package compat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSteamClientRoundtrip(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	origSteamAPI := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))
	origExe := mustReadFile(t, filepath.Join(gameDir, filepath.FromSlash(fixtureExe)))
	gbeDir := fixtureGBEDir(t)

	// auto + overlay=true + payload supports steamclient => steamclient mode.
	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	if res.Mode != ModeSteamClient || res.State.Mode != ModeSteamClient || res.State.LaunchVia != LaunchViaLoader {
		t.Fatalf("auto/overlay=true should select steamclient: mode=%q state=%+v", res.Mode, res.State)
	}
	if res.Reinstalled {
		t.Fatal("fresh install reported Reinstalled=true")
	}
	state := res.State
	if state.SchemaVersion != 1 || state.GameID != fixtureGameID || state.Title != "Demo Game" || state.AppID != fixtureAppID {
		t.Fatalf("unexpected state header: %+v", state)
	}
	if state.GBERelease != fixtureGBERelease || state.GBESource != "fixture" || state.GBEDir != gbeDir {
		t.Fatalf("unexpected gbe metadata: release=%q source=%q dir=%q", state.GBERelease, state.GBESource, state.GBEDir)
	}
	if state.Loader != "steamclient_loader_x64.exe" || !state.ColdClientIni {
		t.Fatalf("unexpected loader metadata: loader=%q coldClientIni=%v", state.Loader, state.ColdClientIni)
	}
	if state.SteamSettingsExisted {
		t.Fatal("steamSettingsExisted should be false")
	}
	if state.Options.Overlay != true || state.Options.AccountName != "Player" || state.Options.Language != "schinese" ||
		state.Options.ListenPort != 47584 || len(state.Options.SupportedLanguages) != 2 ||
		state.Options.SupportedLanguages[0] != "schinese" || state.Options.SupportedLanguages[1] != "english" {
		t.Fatalf("unexpected options: %+v", state.Options)
	}
	if state.Options.Font != "CrewCJKFixture.ttf" {
		t.Fatalf("expected Font_Override from payload font, got %q", state.Options.Font)
	}
	if state.LaunchExecutable != fixtureExe || state.LaunchWorkingDir != "." {
		t.Fatalf("launch info not recorded: exe=%q wd=%q", state.LaunchExecutable, state.LaunchWorkingDir)
	}
	// The original steam_api64.dll and the game exe must be untouched.
	if got := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll")); string(got) != string(origSteamAPI) {
		t.Fatal("steamclient mode modified the original steam_api64.dll")
	}
	if got := mustReadFile(t, filepath.Join(gameDir, filepath.FromSlash(fixtureExe))); string(got) != string(origExe) {
		t.Fatal("game executable was modified")
	}
	// No backend files, no TDTD files.
	for _, absent := range []string{"steam_api.dll", "tdtd", "td.exe", "extra_dlls", ".crewcompat/backup/steam_api64.dll"} {
		mustNotExist(t, filepath.Join(gameDir, filepath.FromSlash(absent)))
	}
	// Payload files copied byte-for-byte.
	gbeDirFixture := gbeDir
	for to, from := range map[string]string{
		"steamclient.dll":            "release/steamclient_experimental/steamclient.dll",
		"steamclient64.dll":          "release/steamclient_experimental/steamclient64.dll",
		"GameOverlayRenderer.dll":    "release/steamclient_experimental/GameOverlayRenderer.dll",
		"GameOverlayRenderer64.dll":  "release/steamclient_experimental/GameOverlayRenderer64.dll",
		"steamclient_loader_x64.exe": "release/steamclient_experimental/steamclient_loader_x64.exe",
		"steamclient_loader_x86.exe": "release/steamclient_experimental/steamclient_loader_x86.exe",
	} {
		got := mustReadFile(t, filepath.Join(gameDir, to))
		want := mustReadFile(t, filepath.Join(gbeDirFixture, filepath.FromSlash(from)))
		if string(got) != string(want) {
			t.Fatalf("%s was not copied from the payload", to)
		}
	}

	// ColdClientLoader.ini exact field values.
	ini := mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini"))
	for _, want := range []string{
		"[SteamClient]\nExe=DemoGame\\Binaries\\Win64\\DemoGame-Win64-Shipping.exe\nExeRunDir=.\nExeCommandLine=\nAppId=4824220\nSteamClientDll=steamclient.dll\nSteamClient64Dll=steamclient64.dll\n",
		"[Injection]\nForceInjectSteamClient=1\nForceInjectGameOverlayRenderer=1\nDllsToInjectFolder=\nIgnoreInjectionError=1\nIgnoreLoaderArchDifference=0\n",
		"[Persistence]\nMode=0\n",
		"[Debug]\nResumeByDebugger=0\n",
	} {
		if !strings.Contains(ini, want) {
			t.Errorf("ColdClientLoader.ini is missing block:\n%s\n--- actual ---\n%s", want, ini)
		}
	}
	if strings.Contains(ini, "\r") {
		t.Error("ColdClientLoader.ini must use LF line endings")
	}
	if strings.Contains(ini, "\xEF\xBB\xBF") {
		t.Error("ColdClientLoader.ini must not contain a BOM")
	}

	// Generated steam_settings files.
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "steam_appid.txt")), "4824220\n", "steam_appid.txt")
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.main.ini")), `[main::general]
matchmaking_server_list_actual_type=0

[main::connectivity]
disable_lan_only=0
disable_networking=0
offline=0
listen_port=47584
`, "configs.main.ini")
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.user.ini")), `[user::general]
account_name=Player
language=schinese
`, "configs.user.ini")
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), `[overlay::general]
enable_experimental_overlay=1
disable_achievement_progress=1

[overlay::hotkeys]
key_combo=shift + tab

[overlay::appearance]
Font_Override=CrewCJKFixture.ttf
`, "configs.overlay.ini")
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "supported_languages.txt")), "schinese\nenglish\n", "supported_languages.txt")
	appIni := mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.app.ini"))
	if strings.Contains(appIni, "unlock_all=1") {
		t.Fatalf("configs.app.ini must not write unlock_all=1:\n%s", appIni)
	}
	if strings.Contains(appIni, "[") {
		t.Fatalf("configs.app.ini should be comments only:\n%s", appIni)
	}
	fontCopied := mustReadFile(t, filepath.Join(gameDir, "steam_settings", "fonts", "CrewCJKFixture.ttf"))
	wantFont := mustReadFile(t, filepath.Join(gbeDir, "fonts", "CrewCJKFixture.ttf"))
	if string(fontCopied) != string(wantFont) {
		t.Fatal("payload font was not copied to steam_settings/fonts")
	}
	mustNotExist(t, filepath.Join(gameDir, "steam_settings", "auto_accept_invite.txt"))
	for _, name := range []string{"steam_appid.txt", "configs.main.ini", "configs.overlay.ini"} {
		data := mustReadFile(t, filepath.Join(gameDir, "steam_settings", name))
		if strings.Contains(string(data), "\r") || strings.HasPrefix(string(data), "\xEF\xBB\xBF") {
			t.Fatalf("%s must be LF UTF-8 without BOM", name)
		}
	}

	// configFiles includes the generated loader ini.
	hasIniCfg := false
	for _, c := range state.ConfigFiles {
		if c == "ColdClientLoader.ini" {
			hasIniCfg = true
		}
	}
	if !hasIniCfg {
		t.Fatalf("state.configFiles does not contain ColdClientLoader.ini: %v", state.ConfigFiles)
	}
	// state.json on disk parses back to the same state.
	diskState := readState(t, gameDir)
	if diskState.Mode != ModeSteamClient || diskState.Loader != "steamclient_loader_x64.exe" {
		t.Fatalf("state.json on disk differs: %+v", diskState)
	}
	mustExist(t, filepath.Join(gameDir, ".crewcompat", "state.json"))

	// verify
	mustVerifyOK(t, gameDir)

	// launch-info returns the loader.
	info, err := GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatalf("GetLaunchInfo: %v", err)
	}
	if !info.Installed || info.LaunchVia != LaunchViaLoader || info.Executable == nil || *info.Executable != "steamclient_loader_x64.exe" ||
		info.WorkingDir == nil || *info.WorkingDir != "." || info.Args == nil || len(*info.Args) != 0 {
		t.Fatalf("unexpected launch-info: %+v", info)
	}

	// Tamper a payload file: verify reports it, repair fixes it.
	if err := os.WriteFile(filepath.Join(gameDir, "steamclient64.dll"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	issues := verifyIssues(t, gameDir)
	if !hasIssuePrefix(issues, "file_hash_mismatch: steamclient64.dll") && !hasIssuePrefix(issues, "file_size_mismatch: steamclient64.dll") {
		t.Fatalf("tampered payload file not reported: %v", issues)
	}
	if rep, _ := Verify(gameDir); rep.OK {
		t.Fatal("Verify OK after tampering")
	}
	mustRepair(t, gameDir, "")
	mustVerifyOK(t, gameDir)
	if got, want := mustReadFile(t, filepath.Join(gameDir, "steamclient64.dll")), mustReadFile(t, filepath.Join(gbeDir, "release", "steamclient_experimental", "steamclient64.dll")); string(got) != string(want) {
		t.Fatal("repair did not restore steamclient64.dll from the payload")
	}

	// Repair is idempotent and preserves backups/state identity.
	stBefore := readState(t, gameDir)
	mustRepair(t, gameDir, gbeDir)
	mustVerifyOK(t, gameDir)
	stAfter := readState(t, gameDir)
	if stAfter.InstalledAt != stBefore.InstalledAt {
		t.Fatalf("repair changed installedAt: %q -> %q", stBefore.InstalledAt, stAfter.InstalledAt)
	}

	// Tamper a generated config and the loader ini: verify reports, repair fixes.
	overlayPath := filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")
	if err := os.WriteFile(overlayPath, []byte("[overlay::general]\nenable_experimental_overlay=0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	issues = verifyIssues(t, gameDir)
	if !findIssue(issues, "configs.overlay.ini") {
		t.Fatalf("tampered overlay config not reported: %v", issues)
	}
	iniPath := filepath.Join(gameDir, "ColdClientLoader.ini")
	if err := os.WriteFile(iniPath, []byte("[SteamClient]\nExe=evil.exe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	issues = verifyIssues(t, gameDir)
	if !findIssue(issues, "ColdClientLoader.ini") {
		t.Fatalf("tampered ColdClientLoader.ini not reported: %v", issues)
	}
	mustRepair(t, gameDir, "")
	mustVerifyOK(t, gameDir)

	// Uninstall restores the initial snapshot exactly.
	ures := mustUninstall(t, gameDir)
	if len(ures.Removed) == 0 {
		t.Fatal("uninstall reported nothing removed")
	}
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after uninstall")

	// State's original launch info for direct mode is recorded even in
	// loader mode (useful for diagnostics); the original exe was never touched.
	_ = origExe
}

func TestRegularModeReplacesAndBacksUpSteamAPI(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	origSteamAPI := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))
	gbeDir := fixtureGBEDir(t)

	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
	}))
	if res.Mode != ModeRegular || res.State.Mode != ModeRegular || res.State.LaunchVia != LaunchViaDirect || res.State.ColdClientIni || res.State.Loader != "" {
		t.Fatalf("unexpected regular state: %+v", res.State)
	}
	// steam_api64.dll replaced by the emulator DLL; original backed up.
	got := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))
	want := mustReadFile(t, filepath.Join(gbeDir, "release", "regular", "x64", "steam_api64.dll"))
	if string(got) != string(want) {
		t.Fatal("regular mode did not install the emulator steam_api64.dll")
	}
	backup := mustReadFile(t, filepath.Join(gameDir, ".crewcompat", "backup", "steam_api64.dll"))
	if string(backup) != string(origSteamAPI) {
		t.Fatal("original steam_api64.dll was not backed up")
	}
	// Optional x86 payload DLL was installed (it did not exist before).
	gotX86 := mustReadFile(t, filepath.Join(gameDir, "steam_api.dll"))
	wantX86 := mustReadFile(t, filepath.Join(gbeDir, "release", "regular", "x86", "steam_api.dll"))
	if string(gotX86) != string(wantX86) {
		t.Fatal("optional x86 steam_api.dll not installed")
	}
	// No steamclient files, no ColdClientLoader.ini.
	for _, absent := range []string{"steamclient.dll", "steamclient64.dll", "steamclient_loader_x64.exe", "GameOverlayRenderer64.dll", "ColdClientLoader.ini"} {
		mustNotExist(t, filepath.Join(gameDir, absent))
	}
	// State entries and backup flags.
	st := res.State
	byPath := map[string]StateFile{}
	for _, f := range st.Files {
		byPath[f.Path] = f
	}
	api, ok := byPath["steam_api64.dll"]
	if !ok || !api.BackedUp || api.BackupPath != ".crewcompat/backup/steam_api64.dll" || api.Role != RoleSteamAPIEmu {
		t.Fatalf("state entry for steam_api64.dll wrong: %+v", api)
	}
	x86, ok := byPath["steam_api.dll"]
	if !ok || x86.BackedUp || x86.BackupPath != "" || x86.Role != RoleSteamAPIEmu32 {
		t.Fatalf("state entry for steam_api.dll wrong: %+v", x86)
	}
	if st.Options.Overlay {
		t.Fatal("overlay should be false")
	}
	overlay := mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini"))
	if !strings.Contains(overlay, "enable_experimental_overlay=0\n") {
		t.Fatalf("overlay config should be disabled:\n%s", overlay)
	}
	mustVerifyOK(t, gameDir)

	// launch-info answers direct mode from recorded manifest launch data.
	info, err := GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatalf("GetLaunchInfo: %v", err)
	}
	if !info.Installed || info.LaunchVia != LaunchViaDirect || info.Executable == nil || *info.Executable != fixtureExe ||
		info.WorkingDir == nil || *info.WorkingDir != "." || info.Args == nil || len(*info.Args) != 0 {
		t.Fatalf("unexpected launch-info: %+v", info)
	}

	// A failed repair (payload lost) must leave the install untouched.
	broken := newGBECopy(t)
	if err := os.Remove(filepath.Join(broken, "release", "regular", "x64", "steam_api64.dll")); err != nil {
		t.Fatal(err)
	}
	beforeFiles, beforeDirs := snapshotGame(t, gameDir)
	_, err = Repair(RepairOptions{GameDir: gameDir, GBEDir: broken})
	wantErrCode(t, err, CodeGBEPayloadInvalid)
	assertGameUnchanged(t, gameDir, beforeFiles, beforeDirs, "after failed repair")
	mustVerifyOK(t, gameDir)

	// Deleting the backup makes repair/uninstall refuse clearly instead of
	// silently losing the original file.
	backupPath := filepath.Join(gameDir, ".crewcompat", "backup", "steam_api64.dll")
	if err := os.Remove(backupPath); err != nil {
		t.Fatal(err)
	}
	issues := verifyIssues(t, gameDir)
	if !hasIssuePrefix(issues, "backup_missing: steam_api64.dll") {
		t.Fatalf("missing backup not reported: %v", issues)
	}
	_, err = Repair(RepairOptions{GameDir: gameDir, GBEDir: gbeDir})
	wantErrCode(t, err, CodeBackupMissing)
	_, err = Uninstall(gameDir)
	wantErrCode(t, err, CodeBackupMissing)
	// Restore the backup manually and finish.
	if err := os.WriteFile(backupPath, origSteamAPI, 0o644); err != nil {
		t.Fatal(err)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after regular uninstall")
}

func TestModeSwitchingRegularSteamClient(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	origSteamAPI := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))
	gbeDir := fixtureGBEDir(t)

	// regular first
	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
	}))
	if res.Mode != ModeRegular {
		t.Fatalf("mode = %q, want regular", res.Mode)
	}
	if string(mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))) == string(origSteamAPI) {
		t.Fatal("regular install did not replace steam_api64.dll")
	}
	mustVerifyOK(t, gameDir)

	// regular -> steamclient with --force (overlay=true)
	res = mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = true
		o.Force = true
	}))
	if res.Mode != ModeSteamClient || !res.Reinstalled || res.State.Mode != ModeSteamClient || res.State.LaunchVia != LaunchViaLoader {
		t.Fatalf("switch to steamclient failed: mode=%q reinstalled=%v state=%+v", res.Mode, res.Reinstalled, res.State)
	}
	// The original steam_api64.dll is back and no longer backed up; the x86
	// file added by the regular install is gone.
	if string(mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))) != string(origSteamAPI) {
		t.Fatal("steam_api64.dll was not restored to the original when switching to steamclient")
	}
	mustNotExist(t, filepath.Join(gameDir, ".crewcompat", "backup", "steam_api64.dll"))
	mustNotExist(t, filepath.Join(gameDir, ".crewcompat", "backup", "steam_api.dll"))
	mustNotExist(t, filepath.Join(gameDir, "steam_api.dll"))
	for _, f := range res.State.Files {
		if f.Path == "steam_api64.dll" {
			t.Fatalf("steamclient state must not contain steam_api64.dll: %+v", f)
		}
	}
	mustExist(t, filepath.Join(gameDir, "ColdClientLoader.ini"))
	mustVerifyOK(t, gameDir)
	info, _ := GetLaunchInfo(gameDir)
	if info.LaunchVia != LaunchViaLoader {
		t.Fatalf("launch-info after switch = %q", info.LaunchVia)
	}

	// steamclient -> regular again with --force
	res = mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
		o.Force = true
	}))
	if res.Mode != ModeRegular || res.State.LaunchVia != LaunchViaDirect {
		t.Fatalf("switch back to regular failed: %+v", res.State)
	}
	if string(mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))) == string(origSteamAPI) {
		t.Fatal("regular install did not replace steam_api64.dll after switching back")
	}
	if string(mustReadFile(t, filepath.Join(gameDir, ".crewcompat", "backup", "steam_api64.dll"))) != string(origSteamAPI) {
		t.Fatal("original steam_api64.dll backup missing after switching back")
	}
	for _, absent := range []string{"ColdClientLoader.ini", "steamclient.dll", "steamclient_loader_x64.exe"} {
		mustNotExist(t, filepath.Join(gameDir, absent))
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after mode switching")
}

func TestOverlayAndOptions(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	gbeDir := fixtureGBEDir(t)

	// overlay on
	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	if !res.State.Options.Overlay {
		t.Fatal("overlay option should be true")
	}
	// switch overlay off with --force --mode steamclient
	res = mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = false
		o.Force = true
	}))
	if res.State.Options.Overlay {
		t.Fatal("overlay option should be false after forced reinstall")
	}
	overlay := mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini"))
	if !strings.Contains(overlay, "enable_experimental_overlay=0\n") || !strings.Contains(overlay, "key_combo=shift + tab\n") ||
		!strings.Contains(overlay, "disable_achievement_progress=1\n") || !strings.Contains(overlay, "Font_Override=CrewCJKFixture.ttf\n") {
		t.Fatalf("unexpected overlay config (off):\n%s", overlay)
	}
	mustVerifyOK(t, gameDir)

	// custom options via --force
	res = mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = true
		o.Force = true
		o.AccountName = "Crew Tester"
		o.Language = "english"
		o.ListenPort = 49000
		o.SupportedLanguages = []string{"english", "schinese"}
		o.AutoAcceptInvite = true
		o.Font = "CustomFont.ttf"
	}))
	opts := res.State.Options
	if opts.AccountName != "Crew Tester" || opts.Language != "english" || opts.ListenPort != 49000 ||
		len(opts.SupportedLanguages) != 2 || opts.SupportedLanguages[0] != "english" || !opts.AutoAcceptInvite ||
		opts.Font != "CustomFont.ttf" || !opts.Overlay {
		t.Fatalf("custom options not persisted: %+v", opts)
	}
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.user.ini")), "[user::general]\naccount_name=Crew Tester\nlanguage=english\n", "configs.user.ini")
	mainIni := mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.main.ini"))
	if !strings.Contains(mainIni, "listen_port=49000\n") {
		t.Fatalf("listen_port not applied:\n%s", mainIni)
	}
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "supported_languages.txt")), "english\nschinese\n", "supported_languages.txt")
	mustEqual(t, mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), `[overlay::general]
enable_experimental_overlay=1
disable_achievement_progress=1

[overlay::hotkeys]
key_combo=shift + tab

[overlay::appearance]
Font_Override=CustomFont.ttf
`, "configs.overlay.ini")
	mustExist(t, filepath.Join(gameDir, "steam_settings", "auto_accept_invite.txt"))
	if sz := len(mustReadFile(t, filepath.Join(gameDir, "steam_settings", "auto_accept_invite.txt"))); sz != 0 {
		t.Fatalf("auto_accept_invite.txt should be empty, got %d bytes", sz)
	}
	mustVerifyOK(t, gameDir)

	// Options validation errors leave the installation untouched.
	beforeFiles, beforeDirs := snapshotGame(t, gameDir)
	_, err := Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Force = true
		o.Language = "klingon"
	}))
	wantErrCode(t, err, CodeOptionInvalid)
	_, err = Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Force = true
		o.ListenPort = 70000
	}))
	wantErrCode(t, err, CodeOptionInvalid)
	_, err = Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Force = true
		o.Mode = "turbo"
	}))
	wantErrCode(t, err, CodeOptionInvalid)
	_, err = Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Force = true
		o.AccountName = "bad\nname"
	}))
	wantErrCode(t, err, CodeOptionInvalid)
	assertGameUnchanged(t, gameDir, beforeFiles, beforeDirs, "after invalid options")

	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after options tests")
}

func TestExistingSteamSettingsIsBackedUpAndRestored(t *testing.T) {
	gameDir := newGame(t)
	// Pre-existing steam_settings belonging to the user.
	ss := filepath.Join(gameDir, "steam_settings")
	if err := os.MkdirAll(filepath.Join(ss, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	origFiles := map[string]string{
		"steam_settings/steam_appid.txt":         "999\n",
		"steam_settings/configs.overlay.ini":     "[overlay::general]\nenable_experimental_overlay=0\n# user setting\n",
		"steam_settings/nested/user_note.txt":    "my old settings\n",
		"steam_settings/supported_languages.txt": "english\n",
	}
	for rel, content := range origFiles {
		if err := os.WriteFile(filepath.Join(gameDir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	gbeDir := fixtureGBEDir(t)

	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	if !res.State.SteamSettingsExisted {
		t.Fatal("steamSettingsExisted should be true")
	}
	// New generated settings are in place; the original tree is in backup.
	mustEqual(t, mustReadString(t, filepath.Join(ss, "steam_appid.txt")), "4824220\n", "regenerated steam_appid.txt")
	mustNotExist(t, filepath.Join(ss, "nested", "user_note.txt"))
	bak := filepath.Join(gameDir, ".crewcompat", "backup", "steam_settings")
	for rel, content := range origFiles {
		got := mustReadString(t, filepath.Join(bak, filepath.FromSlash(strings.TrimPrefix(rel, "steam_settings/"))))
		if got != content {
			t.Fatalf("backup of %s differs", rel)
		}
	}
	mustVerifyOK(t, gameDir)

	// Repair must not touch the existing backups.
	mustRepair(t, gameDir, "")
	mustVerifyOK(t, gameDir)
	for rel := range origFiles {
		mustExist(t, filepath.Join(bak, filepath.FromSlash(strings.TrimPrefix(rel, "steam_settings/"))))
	}

	// Uninstall restores the original tree exactly.
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after uninstall with original steam_settings")
}

func TestPreExistingTargetsAreBackedUpAndRestored(t *testing.T) {
	gameDir := newGame(t)
	// Pre-existing files that the steamclient install will overwrite.
	pre := map[string]string{
		"steamclient64.dll":          "old steamclient64\n",
		"ColdClientLoader.ini":       "[SteamClient]\nExe=old.exe\n",
		"steamclient_loader_x64.exe": "old loader\n",
		"extra_dlls/user_extra.dll":  "user owned extra dll\n",
	}
	for rel, content := range pre {
		p := filepath.Join(gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	gbeDir := fixtureGBEDir(t)

	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = true
		o.InjectExtra = true
	}))
	byPath := map[string]StateFile{}
	for _, f := range res.State.Files {
		byPath[f.Path] = f
	}
	for rel, content := range pre {
		f, ok := byPath[rel]
		if rel == "extra_dlls/user_extra.dll" {
			if ok {
				t.Fatalf("user file %q must not be part of state", rel)
			}
			continue
		}
		if !ok || !f.BackedUp || f.BackupPath != ".crewcompat/backup/"+rel {
			t.Fatalf("state entry for pre-existing %q wrong: %+v", rel, f)
		}
		got := mustReadString(t, filepath.Join(gameDir, ".crewcompat", "backup", filepath.FromSlash(rel)))
		if got != content {
			t.Fatalf("backup of %q differs", rel)
		}
	}
	mustVerifyOK(t, gameDir)
	// Inject-extra copied the extra DLLs next to the user's file.
	mustExist(t, filepath.Join(gameDir, "extra_dlls", "steamclient_extra_x64.dll"))
	mustExist(t, filepath.Join(gameDir, "extra_dlls", "user_extra.dll"))

	mustRepair(t, gameDir, "")
	mustVerifyOK(t, gameDir)

	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after uninstall with pre-existing targets")
}

func TestInjectExtra(t *testing.T) {
	gameDir := newGame(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	gbeDir := fixtureGBEDir(t)

	// default: no extra dlls, DllsToInjectFolder empty
	res := mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = true
	}))
	mustNotExist(t, filepath.Join(gameDir, "extra_dlls"))
	ini := mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini"))
	if !strings.Contains(ini, "DllsToInjectFolder=\n") {
		t.Fatalf("DllsToInjectFolder should be empty:\n%s", ini)
	}
	if res.State.Options.InjectExtra {
		t.Fatal("injectExtra should be false by default")
	}
	mustVerifyOK(t, gameDir)

	// with --inject-extra
	res = mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeSteamClient
		o.Overlay = true
		o.InjectExtra = true
		o.Force = true
	}))
	if !res.State.Options.InjectExtra {
		t.Fatal("injectExtra should be true")
	}
	for _, name := range []string{"steamclient_extra_x64.dll", "steamclient_extra_x86.dll"} {
		got := mustReadFile(t, filepath.Join(gameDir, "extra_dlls", name))
		want := mustReadFile(t, filepath.Join(gbeDir, "release", "steamclient_experimental", "extra_dlls", name))
		if string(got) != string(want) {
			t.Fatalf("extra dll %s not installed from payload", name)
		}
	}
	ini = mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini"))
	if !strings.Contains(ini, "DllsToInjectFolder=extra_dlls\n") {
		t.Fatalf("DllsToInjectFolder should be extra_dlls:\n%s", ini)
	}
	mustVerifyOK(t, gameDir)

	// Repair keeps injectExtra.
	mustRepair(t, gameDir, "")
	mustVerifyOK(t, gameDir)
	st := readState(t, gameDir)
	if !st.Options.InjectExtra {
		t.Fatal("repair lost injectExtra")
	}
	if !strings.Contains(mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini")), "DllsToInjectFolder=extra_dlls\n") {
		t.Fatal("repair did not regenerate DllsToInjectFolder=extra_dlls")
	}

	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after uninstall with inject-extra")
}

func TestDuplicateInstallAndForce(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	initialFiles, initialDirs := snapshotGame(t, gameDir)

	mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	mustVerifyOK(t, gameDir)

	// Second install without --force => already_installed, nothing changes.
	beforeFiles, beforeDirs := snapshotGame(t, gameDir)
	_, err := Install(baseInstall(t, gameDir, gbeDir, nil))
	wantErrCode(t, err, CodeAlreadyInstalled)
	assertGameUnchanged(t, gameDir, beforeFiles, beforeDirs, "after refused duplicate install")
	mustVerifyOK(t, gameDir)

	// --force reinstalls.
	res, err := Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) { o.Force = true }))
	if err != nil {
		t.Fatalf("force reinstall failed: %v", err)
	}
	if !res.Reinstalled {
		t.Fatal("force reinstall should report Reinstalled=true")
	}
	mustVerifyOK(t, gameDir)

	// A broken installation is reinstalled without --force.
	if err := os.Remove(filepath.Join(gameDir, "steamclient64.dll")); err != nil {
		t.Fatal(err)
	}
	if issues := verifyIssues(t, gameDir); !hasIssuePrefix(issues, "file_missing: steamclient64.dll") {
		t.Fatalf("missing file not reported: %v", issues)
	}
	res, err = Install(baseInstall(t, gameDir, gbeDir, nil))
	if err != nil {
		t.Fatalf("reinstall over broken install failed: %v", err)
	}
	if !res.Reinstalled {
		t.Fatal("reinstall over broken state should report Reinstalled=true")
	}
	mustVerifyOK(t, gameDir)

	// Uninstall without an installation.
	mustUninstall(t, gameDir)
	assertGameUnchanged(t, gameDir, initialFiles, initialDirs, "after duplicate/force tests")
	_, err = Uninstall(gameDir)
	wantErrCode(t, err, CodeNotInstalled)
	if _, err := Verify(gameDir); err != nil {
		t.Fatalf("Verify on clean dir: %v", err)
	}
	rep, _ := Verify(gameDir)
	if rep.OK || rep.Installed || len(rep.Issues) != 1 || rep.Issues[0] != "state_missing" {
		t.Fatalf("Verify on clean dir should report state_missing: %+v", rep)
	}
	st, err := GetStatus(gameDir)
	if err != nil {
		t.Fatalf("GetStatus on clean dir: %v", err)
	}
	if st.Installed || len(st.Issues) != 0 || st.LaunchVia != LaunchViaDirect {
		t.Fatalf("unexpected status on clean dir: %+v", st)
	}
	info, err := GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatalf("GetLaunchInfo on clean dir: %v", err)
	}
	if !info.OK || info.Installed || info.LaunchVia != LaunchViaDirect || info.Executable != nil || info.WorkingDir != nil || info.Args != nil {
		t.Fatalf("unexpected launch-info on clean dir: %+v", info)
	}
}
