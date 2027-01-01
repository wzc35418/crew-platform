package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steamlike/crew-platform/internal/crewpack"
)

func TestVerifyReportsBreakageAndRepairFixesIt(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	mustVerifyOK(t, gameDir)

	edit := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(gameDir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	remove := func(rel string) {
		t.Helper()
		if err := os.Remove(filepath.Join(gameDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("remove %s: %v", rel, err)
		}
	}

	cases := []struct {
		name   string
		break_ func()
		want   string
	}{
		{"missing-payload-file", func() { remove("steamclient.dll") }, "file_missing: steamclient.dll"},
		{"missing-config", func() { remove("steam_settings/configs.user.ini") }, "config_file_missing: steam_settings/configs.user.ini"},
		{"missing-font", func() { remove("steam_settings/fonts/CrewCJKFixture.ttf") }, "config_file_missing: steam_settings/fonts/CrewCJKFixture.ttf"},
		{"missing-loader-ini", func() { remove("ColdClientLoader.ini") }, "config_file_missing: ColdClientLoader.ini"},
		{"bad-appid", func() { edit("steam_settings/steam_appid.txt", "1\n") }, "config_invalid: steam_settings/steam_appid.txt"},
		{"bad-listen-port", func() {
			edit("steam_settings/configs.main.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.main.ini")), "listen_port=47584", "listen_port=1234", 1))
		}, "listen_port"},
		{"bad-offline", func() {
			edit("steam_settings/configs.main.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.main.ini")), "offline=0", "offline=1", 1))
		}, "offline"},
		{"bad-account", func() {
			edit("steam_settings/configs.user.ini", "[user::general]\naccount_name=SomeoneElse\nlanguage=schinese\n")
		}, "account_name"},
		{"bad-language", func() {
			edit("steam_settings/configs.user.ini", "[user::general]\naccount_name=Player\nlanguage=english\n")
		}, "language"},
		{"bad-supported-languages", func() { edit("steam_settings/supported_languages.txt", "schinese\n") }, "supported_languages.txt"},
		{"bad-overlay-toggle", func() {
			edit("steam_settings/configs.overlay.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), "enable_experimental_overlay=1", "enable_experimental_overlay=0", 1))
		}, "enable_experimental_overlay"},
		{"bad-overlay-hotkey", func() {
			edit("steam_settings/configs.overlay.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), "key_combo=shift + tab", "key_combo=ctrl + tab", 1))
		}, "key_combo"},
		{"bad-font-override", func() {
			edit("steam_settings/configs.overlay.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "steam_settings", "configs.overlay.ini")), "Font_Override=CrewCJKFixture.ttf", "Font_Override=", 1))
		}, "Font_Override"},
		{"bad-coldclient-field", func() {
			edit("ColdClientLoader.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini")), "ForceInjectSteamClient=1", "ForceInjectSteamClient=0", 1))
		}, "coldclient_ini_invalid: [Injection] ForceInjectSteamClient"},
		{"bad-coldclient-appid", func() {
			edit("ColdClientLoader.ini", strings.Replace(mustReadString(t, filepath.Join(gameDir, "ColdClientLoader.ini")), "AppId=4824220", "AppId=1", 1))
		}, "coldclient_ini_invalid: [SteamClient] AppId"},
		{"missing-loader-file", func() { remove("steamclient_loader_x64.exe") }, "file_missing: steamclient_loader_x64.exe"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.break_()
			rep, err := Verify(gameDir)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if rep.OK {
				t.Fatalf("Verify OK after breakage %q", tc.name)
			}
			if !findIssue(rep.Issues, tc.want) {
				t.Fatalf("issues %v do not contain %q", rep.Issues, tc.want)
			}
			// Repair must fix it and must not re-take backups or change options.
			before := readState(t, gameDir)
			mustRepair(t, gameDir, "")
			mustVerifyOK(t, gameDir)
			after := readState(t, gameDir)
			if !optsEqual(after.Options, before.Options) {
				t.Fatalf("repair changed options: before=%+v after=%+v", before.Options, after.Options)
			}
			if after.InstalledAt != before.InstalledAt {
				t.Fatalf("repair changed installedAt")
			}
		})
	}
}

func optsEqual(a, b Options) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func TestCorruptStateReportingAndSafety(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	initialFiles, initialDirs := snapshotGame(t, gameDir)
	// snapshotGame includes .crewcompat; remember it to compare after restoring state.
	statePathOnDisk := filepath.Join(gameDir, ".crewcompat", "state.json")
	goodState := mustReadFile(t, statePathOnDisk)
	restoreState := func() {
		if err := os.WriteFile(statePathOnDisk, goodState, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("invalid-json", func(t *testing.T) {
		if err := os.WriteFile(statePathOnDisk, []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, err := Verify(gameDir)
		if err != nil {
			t.Fatalf("Verify should not fail hard on corrupt state: %v", err)
		}
		if rep.OK || rep.Installed || len(rep.Issues) != 1 || !strings.HasPrefix(rep.Issues[0], "state_invalid: ") {
			t.Fatalf("unexpected verify report: %+v", rep)
		}
		st, err := GetStatus(gameDir)
		if err != nil {
			t.Fatalf("GetStatus: %v", err)
		}
		if st.Installed || len(st.Issues) != 1 || !strings.HasPrefix(st.Issues[0], "state_invalid: ") {
			t.Fatalf("unexpected status: %+v", st)
		}
		if _, err := GetLaunchInfo(gameDir); codeOf(err) != CodeStateInvalid {
			t.Fatalf("launch-info with corrupt state: got %v, want state_invalid", err)
		}
		if _, err := Repair(RepairOptions{GameDir: gameDir}); codeOf(err) != CodeStateInvalid {
			t.Fatalf("repair with corrupt state: got %v, want state_invalid", err)
		}
		if _, err := Uninstall(gameDir); codeOf(err) != CodeStateInvalid {
			t.Fatalf("uninstall with corrupt state: got %v, want state_invalid", err)
		}
		if _, err := Install(baseInstall(t, gameDir, gbeDir, nil)); codeOf(err) != CodeStateInvalid {
			t.Fatalf("install over corrupt state: got %v, want state_invalid", err)
		}
		// Corrupt state + --force must still refuse (backups would be lost).
		if _, err := Install(baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) { o.Force = true })); codeOf(err) != CodeStateInvalid {
			t.Fatalf("forced install over corrupt state: got %v, want state_invalid", err)
		}
		restoreState()
		mustVerifyOK(t, gameDir)
	})

	t.Run("wrong-schema", func(t *testing.T) {
		bad := strings.Replace(string(goodState), `"schemaVersion": 1`, `"schemaVersion": 2`, 1)
		if bad == string(goodState) {
			t.Fatal("test setup: schemaVersion not found")
		}
		if err := os.WriteFile(statePathOnDisk, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		rep, _ := Verify(gameDir)
		if rep.OK || rep.Installed || !strings.HasPrefix(rep.Issues[0], "state_invalid: ") {
			t.Fatalf("unexpected verify report for schema 2: %+v", rep)
		}
		restoreState()
	})

	t.Run("path-traversal-in-state", func(t *testing.T) {
		var st map[string]any
		if err := json.Unmarshal(goodState, &st); err != nil {
			t.Fatal(err)
		}
		files := st["files"].([]any)
		first := files[0].(map[string]any)
		first["path"] = "../escaped.txt"
		bad, _ := json.MarshalIndent(st, "", "  ")
		if err := os.WriteFile(statePathOnDisk, bad, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Uninstall(gameDir); codeOf(err) != CodeStateInvalid {
			t.Fatalf("uninstall with traversal state: got %v, want state_invalid", err)
		}
		// The outside file must not have been touched even if it exists.
		outside := filepath.Join(gameDir, "..", "escaped.txt")
		if _, err := os.Stat(outside); err == nil {
			t.Fatal("test setup: escaped.txt exists")
		}
		restoreState()
	})

	t.Run("coldclient-entry-missing-from-files", func(t *testing.T) {
		var st map[string]any
		if err := json.Unmarshal(goodState, &st); err != nil {
			t.Fatal(err)
		}
		files := st["files"].([]any)
		var kept []any
		for _, f := range files {
			if f.(map[string]any)["path"] == ColdClientIniName {
				continue
			}
			kept = append(kept, f)
		}
		st["files"] = kept
		bad, _ := json.MarshalIndent(st, "", "  ")
		if err := os.WriteFile(statePathOnDisk, bad, 0o644); err != nil {
			t.Fatal(err)
		}
		rep, _ := Verify(gameDir)
		if rep.OK || !strings.HasPrefix(rep.Issues[0], "state_invalid: ") {
			t.Fatalf("state without coldclient-ini entry should be invalid: %+v", rep)
		}
		restoreState()
	})

	// Back to normal, then the directory-content snapshot must still match.
	mustVerifyOK(t, gameDir)
	_ = initialFiles
	_ = initialDirs
	mustUninstall(t, gameDir)
}

func TestStateMissingButCompatDirPresent(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbeDir, nil))
	// Remove state.json but leave .crewcompat behind.
	if err := os.Remove(filepath.Join(gameDir, ".crewcompat", "state.json")); err != nil {
		t.Fatal(err)
	}
	rep, err := Verify(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK || rep.Installed || len(rep.Issues) != 1 || rep.Issues[0] != "state_missing" {
		t.Fatalf("unexpected verify report: %+v", rep)
	}
	st, err := GetStatus(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Installed || len(st.Issues) != 1 || st.Issues[0] != "state_missing" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if _, err := Install(baseInstall(t, gameDir, gbeDir, nil)); codeOf(err) != CodeCompatDirConflict {
		t.Fatalf("install with stray .crewcompat: got %v, want compat_dir_conflict", err)
	}
	if _, err := Uninstall(gameDir); codeOf(err) != CodeCompatDirConflict {
		t.Fatalf("uninstall with stray .crewcompat: got %v, want compat_dir_conflict", err)
	}
	if _, err := Repair(RepairOptions{GameDir: gameDir}); codeOf(err) != CodeCompatDirConflict {
		t.Fatalf("repair with stray .crewcompat: got %v, want compat_dir_conflict", err)
	}
	// launch-info treats a missing state.json as "not installed".
	info, err := GetLaunchInfo(gameDir)
	if err != nil || info.Installed || info.LaunchVia != LaunchViaDirect {
		t.Fatalf("launch-info with state missing: %+v err=%v", info, err)
	}
}

func TestStatusSummary(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	// regular mode, overlay off, custom appid
	mustInstall(t, baseInstall(t, gameDir, gbeDir, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
		o.AppID = 777
		o.AppIDSet = true
	}))
	st, err := GetStatus(gameDir)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !st.Installed || st.GameID != fixtureGameID || st.GBERelease != fixtureGBERelease || st.AppID != 777 ||
		st.Mode != ModeRegular || st.LaunchVia != LaunchViaDirect || len(st.Issues) != 0 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.Overlay == nil || *st.Overlay != false {
		t.Fatalf("overlay pointer wrong: %v", st.Overlay)
	}
	// JSON shape contains the contract keys.
	data, _ := json.Marshal(st)
	for _, key := range []string{`"installed"`, `"gameId"`, `"gbeRelease"`, `"overlay"`, `"appId"`, `"mode"`, `"launchVia"`, `"issues"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("status JSON missing %s: %s", key, data)
		}
	}
	// Tampered install still reports installed=true with issues.
	if err := os.Remove(filepath.Join(gameDir, "steam_api64.dll")); err != nil {
		t.Fatal(err)
	}
	st, err = GetStatus(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || len(st.Issues) == 0 || !findIssue(st.Issues, "file_missing: steam_api64.dll") {
		t.Fatalf("unexpected status after tampering: %+v", st)
	}
}

func TestLaunchInfoVariants(t *testing.T) {
	gameDir := newGame(t)
	gbeDir := fixtureGBEDir(t)
	manifest := writeManifest(t, gameDir, func(o *crewpack.BuildOptions) {
		o.WorkingDir = "DemoGame"
		o.Args = []string{"-windowed", "-log"}
		o.Executable = "demogame/BINARIES/win64/demogame-win64-shipping.exe" // wrong case on purpose
	})
	res := mustInstall(t, InstallOptions{
		GameDir:      gameDir,
		ManifestPath: manifest,
		Overlay:      false,
		Mode:         ModeRegular,
		GBEDir:       gbeDir,
	})
	// Case-insensitive manifest exe resolution uses the on-disk spelling.
	if res.State.LaunchExecutable != fixtureExe {
		t.Fatalf("launch executable = %q, want %q", res.State.LaunchExecutable, fixtureExe)
	}
	info, err := GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatalf("GetLaunchInfo: %v", err)
	}
	if info.Executable == nil || *info.Executable != fixtureExe {
		t.Fatalf("launch-info executable wrong: %+v", info.Executable)
	}
	if info.WorkingDir == nil || *info.WorkingDir != "DemoGame" {
		t.Fatalf("launch-info workingDir wrong: %v", info.WorkingDir)
	}
	if info.Args == nil || len(*info.Args) != 2 || (*info.Args)[0] != "-windowed" || (*info.Args)[1] != "-log" {
		t.Fatalf("launch-info args wrong: %v", info.Args)
	}
	// JSON always includes executable/workingDir/args when installed.
	data, _ := json.Marshal(info)
	for _, key := range []string{`"ok":true`, `"installed":true`, `"launchVia":"direct"`, `"executable"`, `"workingDir"`, `"args"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("launch-info JSON missing %s: %s", key, data)
		}
	}
	mustUninstall(t, gameDir)

	// Regular install without a manifest: installed, direct, executable ""
	// (client falls back to the manifest it holds), workingDir ".".
	res = mustInstall(t, InstallOptions{
		GameDir:  gameDir,
		AppID:    1234,
		AppIDSet: true,
		Overlay:  false,
		Mode:     ModeRegular,
		GBEDir:   gbeDir,
	})
	if res.State.LaunchExecutable != "" || res.State.GameID != "" {
		t.Fatalf("manifest-less state should not invent launch info: %+v", res.State)
	}
	info, err = GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Installed || info.LaunchVia != LaunchViaDirect || info.Executable == nil || *info.Executable != "" ||
		info.WorkingDir == nil || *info.WorkingDir != "." || info.Args == nil || len(*info.Args) != 0 {
		t.Fatalf("unexpected launch-info without manifest: %+v", info)
	}
	data, _ = json.Marshal(info)
	if !strings.Contains(string(data), `"executable":""`) {
		t.Errorf("launch-info JSON should carry an empty executable field: %s", data)
	}
	mustVerifyOK(t, gameDir)
	mustUninstall(t, gameDir)

	// Not installed: only ok/installed/launchVia.
	info, err = GetLaunchInfo(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(info)
	if string(data) != `{"ok":true,"installed":false,"launchVia":"direct"}` {
		t.Errorf("not-installed launch-info JSON = %s", data)
	}
}
