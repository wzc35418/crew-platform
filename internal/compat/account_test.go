package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// assertUnchangedExcept fails if any file outside allowed (slash-separated,
// relative to the game directory) or any directory changed.
func assertUnchangedExcept(t *testing.T, beforeFiles map[string]string, beforeDirs []string, afterFiles map[string]string, afterDirs []string, allowed ...string) {
	t.Helper()
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	if len(beforeFiles) != len(afterFiles) {
		t.Fatalf("file set changed: before=%v after=%v", keysOf(beforeFiles), keysOf(afterFiles))
	}
	for k, v := range beforeFiles {
		if ok[k] {
			continue
		}
		if afterFiles[k] != v {
			t.Fatalf("file %q changed unexpectedly (before %s, after %s)", k, v, afterFiles[k])
		}
	}
	if !reflect.DeepEqual(beforeDirs, afterDirs) {
		t.Fatalf("directories changed:\nbefore %v\nafter  %v", beforeDirs, afterDirs)
	}
}

func TestSetAccountSteamClientSyncsConfigAndState(t *testing.T) {
	gameDir := newGame(t)
	gbe := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbe, nil))
	mustVerifyOK(t, gameDir)

	// Give updatedAt an old value so the update is observable regardless of
	// how fast the test runs.
	before := readState(t, gameDir)
	before.UpdatedAt = "2000-01-01T00:00:00Z"
	if err := writeStateFile(gameDir, before); err != nil {
		t.Fatalf("writeStateFile: %v", err)
	}
	beforeFiles, beforeDirs := snapshotGame(t, gameDir)
	before = readState(t, gameDir)

	res, err := SetAccount(gameDir, "  Crew Tester  ")
	if err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	absGame, _ := filepath.Abs(gameDir)
	if res.GameDir != absGame {
		t.Fatalf("result.GameDir = %q, want %q", res.GameDir, absGame)
	}
	if res.AccountName != "Crew Tester" {
		t.Fatalf("result.AccountName = %q, want %q", res.AccountName, "Crew Tester")
	}

	// configs.user.ini: account_name replaced, language kept, LF, no BOM.
	userIni := filepath.Join(gameDir, "steam_settings", "configs.user.ini")
	gotIni := mustReadString(t, userIni)
	wantIni := "[user::general]\naccount_name=Crew Tester\nlanguage=schinese\n"
	mustEqual(t, gotIni, wantIni, "configs.user.ini")
	if strings.Contains(gotIni, "\r") || strings.HasPrefix(gotIni, "\uFEFF") {
		t.Fatalf("configs.user.ini must be LF without BOM: %q", gotIni)
	}

	// state.json: options.accountName and updatedAt updated, everything else
	// (options, files, backups, installedAt, ...) unchanged.
	after := readState(t, gameDir)
	if after.Options.AccountName != "Crew Tester" {
		t.Fatalf("state options.accountName = %q", after.Options.AccountName)
	}
	if after.UpdatedAt == before.UpdatedAt || after.UpdatedAt == "2000-01-01T00:00:00Z" {
		t.Fatalf("state updatedAt was not refreshed: %q", after.UpdatedAt)
	}
	if _, err := time.Parse(time.RFC3339, after.UpdatedAt); err != nil {
		t.Fatalf("state updatedAt is not RFC3339: %q (%v)", after.UpdatedAt, err)
	}
	if after.InstalledAt != before.InstalledAt {
		t.Fatalf("installedAt changed: %q -> %q", before.InstalledAt, after.InstalledAt)
	}
	normalizedBefore := *before
	normalizedBefore.Options.AccountName = after.Options.AccountName
	normalizedBefore.UpdatedAt = after.UpdatedAt
	if !reflect.DeepEqual(&normalizedBefore, after) {
		t.Fatalf("state changed beyond options.accountName/updatedAt:\nbefore %+v\nafter  %+v", before, after)
	}

	// Only configs.user.ini and state.json changed; game files, backups and
	// other configs are byte-identical, directories unchanged.
	afterFiles, afterDirs := snapshotGame(t, gameDir)
	assertUnchangedExcept(t, beforeFiles, beforeDirs, afterFiles, afterDirs,
		"steam_settings/configs.user.ini", ".crewcompat/state.json")

	// verify still passes and launch-info is unaffected.
	mustVerifyOK(t, gameDir)
	info, err := GetLaunchInfo(gameDir)
	if err != nil || !info.Installed || info.LaunchVia != LaunchViaLoader {
		t.Fatalf("launch-info after SetAccount: %+v err=%v", info, err)
	}
	// Status reflects the new name via state validity (still installed, no issues).
	st, err := GetStatus(gameDir)
	if err != nil || !st.Installed || len(st.Issues) != 0 {
		t.Fatalf("status after SetAccount: %+v err=%v", st, err)
	}

	// Uninstall after renaming still restores the original game directory.
	mustUninstall(t, gameDir)
	rep, err := Verify(gameDir)
	if err != nil || rep.OK || len(rep.Issues) != 1 || rep.Issues[0] != "state_missing" {
		t.Fatalf("verify after uninstall: %+v err=%v", rep, err)
	}
	if _, err := os.Stat(userIni); !os.IsNotExist(err) {
		t.Fatalf("steam_settings/configs.user.ini survived uninstall: %v", err)
	}
}

func TestSetAccountRegularPreservesBackupsAndGameFiles(t *testing.T) {
	gameDir := newGame(t)
	gbe := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbe, func(o *InstallOptions) {
		o.Mode = ModeRegular
		o.Overlay = false
	}))
	mustVerifyOK(t, gameDir)
	origAPI := mustReadFile(t, filepath.Join(fixtureGameDir(t), "steam_api64.dll"))
	backupPath := filepath.Join(gameDir, ".crewcompat", "backup", "steam_api64.dll")
	mustEqualBytes(t, mustReadFile(t, backupPath), origAPI, "backup before SetAccount")

	before := readState(t, gameDir)
	before.UpdatedAt = "2000-01-01T00:00:00Z"
	if err := writeStateFile(gameDir, before); err != nil {
		t.Fatal(err)
	}
	beforeFiles, beforeDirs := snapshotGame(t, gameDir)

	res, err := SetAccount(gameDir, "RegUser")
	if err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	if res.AccountName != "RegUser" {
		t.Fatalf("result.AccountName = %q", res.AccountName)
	}
	afterFiles, afterDirs := snapshotGame(t, gameDir)
	assertUnchangedExcept(t, beforeFiles, beforeDirs, afterFiles, afterDirs,
		"steam_settings/configs.user.ini", ".crewcompat/state.json")
	// The backup and the installed emulator DLL are untouched.
	mustEqualBytes(t, mustReadFile(t, backupPath), origAPI, "backup after SetAccount")
	installedAPI := mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll"))
	payloadAPI := mustReadFile(t, filepath.Join(fixtureGBEDir(t), "release", "regular", "x64", "steam_api64.dll"))
	mustEqualBytes(t, installedAPI, payloadAPI, "installed steam_api64.dll")
	// options except accountName and mode/launchVia are unchanged.
	after := readState(t, gameDir)
	if after.Mode != ModeRegular || after.LaunchVia != LaunchViaDirect {
		t.Fatalf("mode/launchVia changed: %q/%q", after.Mode, after.LaunchVia)
	}
	if after.Options.Overlay || after.Options.AccountName != "RegUser" {
		t.Fatalf("options changed unexpectedly: %+v", after.Options)
	}
	mustVerifyOK(t, gameDir)

	// Uninstall restores the original steam_api64.dll.
	mustUninstall(t, gameDir)
	mustEqualBytes(t, mustReadFile(t, filepath.Join(gameDir, "steam_api64.dll")), origAPI, "restored steam_api64.dll")
	beforeFiles, _ = snapshotGame(t, gameDir)
	origFiles, _ := snapshotGame(t, fixtureGameDir(t))
	if !reflect.DeepEqual(beforeFiles, origFiles) {
		t.Fatalf("game dir after uninstall differs from fixture:\n%v\n%v", keysOf(beforeFiles), keysOf(origFiles))
	}
}

func TestSetAccountPreservesCustomKeysSectionsAndNormalises(t *testing.T) {
	gameDir := newGame(t)
	gbe := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbe, nil))
	userIni := filepath.Join(gameDir, "steam_settings", "configs.user.ini")

	// BOM + CRLF + extra keys/comments/sections in [user::general] and other
	// sections; the account_name in another section is just a comment/text.
	custom := "\uFEFF# my header\r\n[user::general]\r\naccount_name=Player\r\nlanguage=schinese\r\nip_country=CN\r\n# trailing note\r\n\r\n[user::saves]\r\nlocal_save_path=./saves\r\nsaves_folder_name=GSE Saves\r\n\r\n# account_name=in-other-section\r\n[custom]\r\nfoo=bar\r\n"
	if err := os.WriteFile(userIni, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := SetAccount(gameDir, "Crew Tester")
	if err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	if res.AccountName != "Crew Tester" {
		t.Fatalf("AccountName = %q", res.AccountName)
	}
	got := mustReadString(t, userIni)
	want := "# my header\n[user::general]\naccount_name=Crew Tester\nlanguage=schinese\nip_country=CN\n# trailing note\n\n[user::saves]\nlocal_save_path=./saves\nsaves_folder_name=GSE Saves\n\n# account_name=in-other-section\n[custom]\nfoo=bar\n"
	mustEqual(t, got, want, "custom configs.user.ini after SetAccount")
	if strings.Contains(got, "\r") || strings.HasPrefix(got, "\uFEFF") {
		t.Fatalf("output must be LF without BOM: %q", got)
	}
	parsed := parseINI([]byte(got))
	for _, tc := range []struct{ sec, key, val string }{
		{"user::general", "account_name", "Crew Tester"},
		{"user::general", "language", "schinese"},
		{"user::general", "ip_country", "CN"},
		{"user::saves", "local_save_path", "./saves"},
		{"user::saves", "saves_folder_name", "GSE Saves"},
		{"custom", "foo", "bar"},
	} {
		if v, ok := parsed.get(tc.sec, tc.key); !ok || v != tc.val {
			t.Fatalf("[%s] %s = %q (present=%v), want %q", tc.sec, tc.key, v, ok, tc.val)
		}
	}
	mustVerifyOK(t, gameDir)

	// [user::general] exists without account_name: the key is inserted at the
	// end of that section body, other sections are untouched.
	noKey := "[user::general]\nlanguage=schinese\n\n[user::saves]\nlocal_save_path=./saves\n"
	if err := os.WriteFile(userIni, []byte(noKey), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Inserted"); err != nil {
		t.Fatalf("SetAccount (insert): %v", err)
	}
	mustEqual(t, mustReadString(t, userIni), "[user::general]\nlanguage=schinese\naccount_name=Inserted\n\n[user::saves]\nlocal_save_path=./saves\n", "inserted account_name")
	mustVerifyOK(t, gameDir)

	// No [user::general] section at all: a new section is appended; verify
	// reports the missing language until repair regenerates the config from
	// the recorded state options (which keep the new account name).
	noSection := "[user::saves]\nlocal_save_path=./x\n[custom]\nfoo=bar"
	if err := os.WriteFile(userIni, []byte(noSection), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Solo"); err != nil {
		t.Fatalf("SetAccount (no section): %v", err)
	}
	mustEqual(t, mustReadString(t, userIni), "[user::saves]\nlocal_save_path=./x\n[custom]\nfoo=bar\n\n[user::general]\naccount_name=Solo\n", "appended section")
	issues := verifyIssues(t, gameDir)
	if !findIssue(issues, "language") {
		t.Fatalf("expected a language issue after removing [user::general]: %v", issues)
	}
	if findIssue(issues, "account_name") {
		t.Fatalf("account_name should not be reported after SetAccount: %v", issues)
	}
	mustRepair(t, gameDir, gbe)
	mustVerifyOK(t, gameDir)
	regen := mustReadString(t, userIni)
	if !strings.Contains(regen, "account_name=Solo\n") {
		t.Fatalf("repair did not keep the recorded account name: %q", regen)
	}
	if got := readState(t, gameDir).Options.AccountName; got != "Solo" {
		t.Fatalf("state accountName after repair = %q", got)
	}
}

func TestRewriteAccountNameUnit(t *testing.T) {
	cases := []struct {
		name string
		in   string
		acct string
		want string
	}{
		{
			name: "generated",
			in:   "[user::general]\naccount_name=Player\nlanguage=schinese\n",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\nlanguage=schinese\n",
		},
		{
			name: "spaces-around-key-and-value",
			in:   "[user::general]\n  account_name = Player  \nlanguage=schinese\n",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\nlanguage=schinese\n",
		},
		{
			name: "crlf-and-bom",
			in:   "\uFEFF[user::general]\r\naccount_name=Player\r\nlanguage=schinese\r\n",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\nlanguage=schinese\n",
		},
		{
			name: "lone-cr",
			in:   "[user::general]\raccount_name=Player\r",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\n",
		},
		{
			name: "insert-at-end-of-section-body",
			in:   "[user::general]\nlanguage=schinese\n\n[other]\nk=v\n",
			acct: "Alice",
			want: "[user::general]\nlanguage=schinese\naccount_name=Alice\n\n[other]\nk=v\n",
		},
		{
			name: "insert-into-empty-section",
			in:   "[user::general]\n\n[other]\nk=v\n",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\n\n[other]\nk=v\n",
		},
		{
			name: "section-at-eof-without-newline",
			in:   "[user::general]",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\n",
		},
		{
			name: "append-section",
			in:   "[user::saves]\nlocal_save_path=./x\n",
			acct: "Alice",
			want: "[user::saves]\nlocal_save_path=./x\n\n[user::general]\naccount_name=Alice\n",
		},
		{
			name: "append-section-no-trailing-newline",
			in:   "[user::saves]\nlocal_save_path=./x",
			acct: "Alice",
			want: "[user::saves]\nlocal_save_path=./x\n\n[user::general]\naccount_name=Alice\n",
		},
		{
			name: "empty-file",
			in:   "",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\n",
		},
		{
			name: "comment-only-file",
			in:   "# nothing here",
			acct: "Alice",
			want: "# nothing here\n\n[user::general]\naccount_name=Alice\n",
		},
		{
			name: "duplicate-keys-all-replaced",
			in:   "[user::general]\naccount_name=one\nlanguage=schinese\naccount_name = two\n",
			acct: "Alice",
			want: "[user::general]\naccount_name=Alice\nlanguage=schinese\naccount_name=Alice\n",
		},
		{
			name: "comment-and-other-section-untouched",
			in:   "# account_name=top\n[user::general]\n# account_name=commented\n; account_name=semicolon\naccount_name=Player\n[other]\naccount_name=othervalue\n",
			acct: "Alice",
			want: "# account_name=top\n[user::general]\n# account_name=commented\n; account_name=semicolon\naccount_name=Alice\n[other]\naccount_name=othervalue\n",
		},
		{
			name: "value-with-equals-and-spaces",
			in:   "[user::general]\naccount_name=Player\n",
			acct: "A=B C",
			want: "[user::general]\naccount_name=A=B C\n",
		},
		{
			name: "no-trailing-newline-in-section",
			in:   "[user::general]\nlanguage=schinese\naccount_name=Player",
			acct: "Alice",
			want: "[user::general]\nlanguage=schinese\naccount_name=Alice\n",
		},
		{
			name: "preamble-and-header-whitespace-preserved",
			in:   "# pre\n[ user::saves ]\nx=1\n[user::general]\naccount_name=Player\n",
			acct: "Alice",
			want: "# pre\n[ user::saves ]\nx=1\n[user::general]\naccount_name=Alice\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rewriteAccountName([]byte(tc.in), tc.acct)
			if err != nil {
				t.Fatalf("rewriteAccountName: %v", err)
			}
			mustEqual(t, string(got), tc.want, "rewritten configs.user.ini")
		})
	}
	if _, err := rewriteAccountName([]byte("[user::general]\naccount_name=x\n"), "bad\nname"); err == nil {
		t.Fatal("rewriteAccountName accepted a name with a line break")
	}
}

func TestSetAccountErrors(t *testing.T) {
	// Not installed (clean game dir): not_installed, nothing written.
	clean := newGame(t)
	cleanBefore, cleanDirs := snapshotGame(t, clean)
	_, err := SetAccount(clean, "Alice")
	wantErrCode(t, err, CodeNotInstalled)
	assertGameUnchanged(t, clean, cleanBefore, cleanDirs, "after SetAccount on clean dir")

	// Missing / non-directory game dir: game_dir_invalid.
	if _, err := SetAccount(filepath.Join(t.TempDir(), "missing"), "Alice"); codeOf(err) != CodeGameDirInvalid {
		t.Fatalf("missing gameDir: got %v, want game_dir_invalid", err)
	}
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(notADir, "Alice"); codeOf(err) != CodeGameDirInvalid {
		t.Fatalf("file gameDir: got %v, want game_dir_invalid", err)
	}

	// .crewcompat without state.json: not_installed.
	noState := newGame(t)
	if err := os.MkdirAll(filepath.Join(noState, ".crewcompat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(noState, "Alice"); codeOf(err) != CodeNotInstalled {
		t.Fatalf("compat dir without state: got %v, want not_installed", err)
	}

	// Installed game for the remaining cases.
	gameDir := newGame(t)
	gbe := fixtureGBEDir(t)
	mustInstall(t, baseInstall(t, gameDir, gbe, nil))
	mustVerifyOK(t, gameDir)
	userIni := filepath.Join(gameDir, "steam_settings", "configs.user.ini")
	goodState := readState(t, gameDir)
	statePath := filepath.Join(gameDir, ".crewcompat", "state.json")

	// Corrupt state: not_installed (CONTRACT 8.2), config untouched.
	checkBefore := mustReadFile(t, userIni)
	if err := os.WriteFile(statePath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Alice"); codeOf(err) != CodeNotInstalled {
		t.Fatalf("corrupt state: got %v, want not_installed", err)
	}
	mustEqualBytes(t, mustReadFile(t, userIni), checkBefore, "config after corrupt-state SetAccount")

	// Unsupported schema version: not_installed as well.
	badSchema := *goodState
	badSchema.SchemaVersion = 2
	badData, jerr := json.Marshal(&badSchema)
	if jerr != nil {
		t.Fatal(jerr)
	}
	if err := os.WriteFile(statePath, badData, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Alice"); codeOf(err) != CodeNotInstalled {
		t.Fatalf("schemaVersion 2: got %v, want not_installed", err)
	}
	mustEqualBytes(t, mustReadFile(t, userIni), checkBefore, "config after schemaVersion-2 SetAccount")
	// Back to the valid state for the remaining cases.
	if err := writeStateFile(gameDir, goodState); err != nil {
		t.Fatalf("writeStateFile: %v", err)
	}

	// Invalid names: invalid_account_name, nothing changed.
	stateBytes := mustReadFile(t, statePath)
	cfgBytes := mustReadFile(t, userIni)
	invalid := []string{
		"", "   ", "\t\n", "x\ny", "x\ry", "x\x00y", "x\x01y", "x\x7fy",
		strings.Repeat("a", 65), "  " + strings.Repeat("a", 65) + "  ",
	}
	for _, name := range invalid {
		_, err := SetAccount(gameDir, name)
		if code := codeOf(err); code != CodeInvalidAccountName {
			t.Fatalf("name %q: got code %q (err=%v), want invalid_account_name", name, code, err)
		}
		mustEqualBytes(t, mustReadFile(t, userIni), cfgBytes, "config after invalid name "+name)
		mustEqualBytes(t, mustReadFile(t, filepath.Join(gameDir, ".crewcompat", "state.json")), stateBytes, "state after invalid name "+name)
	}

	// Boundary names: 1 and 64 characters are accepted, trimmed.
	if res, err := SetAccount(gameDir, strings.Repeat("a", 64)); err != nil || res.AccountName != strings.Repeat("a", 64) {
		t.Fatalf("64-char name: res=%+v err=%v", res, err)
	}
	if res, err := SetAccount(gameDir, "  B  "); err != nil || res.AccountName != "B" {
		t.Fatalf("trimmed 1-char name: res=%+v err=%v", res, err)
	}
	if !strings.Contains(mustReadString(t, userIni), "account_name=B\n") {
		t.Fatalf("config does not contain the trimmed name: %q", mustReadString(t, userIni))
	}
	mustVerifyOK(t, gameDir)

	// configs.user.ini missing: io_error, state untouched.
	stBefore := readState(t, gameDir)
	stateBytes = mustReadFile(t, filepath.Join(gameDir, ".crewcompat", "state.json"))
	if err := os.Remove(userIni); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Alice"); codeOf(err) != CodeIO {
		t.Fatalf("missing configs.user.ini: got %v, want io_error", err)
	}
	mustEqualBytes(t, mustReadFile(t, filepath.Join(gameDir, ".crewcompat", "state.json")), stateBytes, "state after io_error")
	if got := readState(t, gameDir).Options.AccountName; got != stBefore.Options.AccountName {
		t.Fatalf("state accountName changed on io_error: %q", got)
	}

	// configs.user.ini is a directory: io_error.
	if err := os.Mkdir(userIni, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Alice"); codeOf(err) != CodeIO {
		t.Fatalf("configs.user.ini as directory: got %v, want io_error", err)
	}
	if err := os.Remove(userIni); err != nil {
		t.Fatal(err)
	}

	// steam_settings missing entirely: io_error.
	if err := os.RemoveAll(filepath.Join(gameDir, "steam_settings")); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAccount(gameDir, "Alice"); codeOf(err) != CodeIO {
		t.Fatalf("missing steam_settings: got %v, want io_error", err)
	}
	// Repair recreates the files from the state (which still has the old account name).
	mustRepair(t, gameDir, gbe)
	mustVerifyOK(t, gameDir)
	if _, err := SetAccount(gameDir, "Alice"); err != nil {
		t.Fatalf("SetAccount after repair: %v", err)
	}
	mustVerifyOK(t, gameDir)
}
