package compat

import (
	"strings"
	"testing"
)

func TestRenderSteamSettings(t *testing.T) {
	files := renderSteamSettings(settingsSpec{
		AppID:              4824220,
		AccountName:        "Player",
		Language:           "schinese",
		Overlay:            true,
		ListenPort:         47584,
		SupportedLanguages: []string{"schinese", "english"},
		FontOverride:       "CrewCJKFixture.ttf",
		AutoAcceptInvite:   false,
	})
	if len(files) != 6 {
		t.Fatalf("want 6 generated files, got %d", len(files))
	}
	want := map[string]string{
		SteamAppIDFile:    "4824220\n",
		ConfigMainINI:     "[main::general]\nmatchmaking_server_list_actual_type=0\n\n[main::connectivity]\ndisable_lan_only=0\ndisable_networking=0\noffline=0\nlisten_port=47584\n",
		ConfigUserINI:     "[user::general]\naccount_name=Player\nlanguage=schinese\n",
		ConfigOverlayINI:  "[overlay::general]\nenable_experimental_overlay=1\ndisable_achievement_progress=1\n\n[overlay::hotkeys]\nkey_combo=shift + tab\n\n[overlay::appearance]\nFont_Override=CrewCJKFixture.ttf\n",
		SupportedLangFile: "schinese\nenglish\n",
	}
	for _, f := range files {
		if f.Name == ConfigAppINI {
			if strings.Contains(string(f.Data), "unlock_all=1") {
				t.Fatalf("configs.app.ini must not contain unlock_all=1: %s", f.Data)
			}
			if !strings.HasPrefix(string(f.Data), "#") {
				t.Fatalf("configs.app.ini must be comments only: %q", f.Data)
			}
			continue
		}
		w, ok := want[f.Name]
		if !ok {
			t.Fatalf("unexpected generated file %q", f.Name)
		}
		if string(f.Data) != w {
			t.Errorf("%s:\n got %q\nwant %q", f.Name, f.Data, w)
		}
		if strings.Contains(string(f.Data), "\r") || strings.HasPrefix(string(f.Data), "\xEF\xBB\xBF") {
			t.Errorf("%s must be LF UTF-8 without BOM", f.Name)
		}
	}

	// Overlay off + auto accept + custom languages/port.
	files = renderSteamSettings(settingsSpec{
		AppID:              7,
		AccountName:        "Crew Tester",
		Language:           "english",
		Overlay:            false,
		ListenPort:         50000,
		SupportedLanguages: []string{"english"},
		FontOverride:       "",
		AutoAcceptInvite:   true,
	})
	if len(files) != 7 {
		t.Fatalf("want 7 generated files with auto_accept_invite.txt, got %d", len(files))
	}
	byName := map[string]string{}
	for _, f := range files {
		byName[f.Name] = string(f.Data)
	}
	if byName[SteamAppIDFile] != "7\n" {
		t.Errorf("steam_appid = %q", byName[SteamAppIDFile])
	}
	if byName[ConfigMainINI] != "[main::general]\nmatchmaking_server_list_actual_type=0\n\n[main::connectivity]\ndisable_lan_only=0\ndisable_networking=0\noffline=0\nlisten_port=50000\n" {
		t.Errorf("configs.main.ini = %q", byName[ConfigMainINI])
	}
	if byName[ConfigUserINI] != "[user::general]\naccount_name=Crew Tester\nlanguage=english\n" {
		t.Errorf("configs.user.ini = %q", byName[ConfigUserINI])
	}
	if !strings.Contains(byName[ConfigOverlayINI], "enable_experimental_overlay=0\n") ||
		!strings.Contains(byName[ConfigOverlayINI], "Font_Override=\n") ||
		!strings.Contains(byName[ConfigOverlayINI], "key_combo=shift + tab\n") {
		t.Errorf("configs.overlay.ini (off) = %q", byName[ConfigOverlayINI])
	}
	if byName[SupportedLangFile] != "english\n" {
		t.Errorf("supported_languages = %q", byName[SupportedLangFile])
	}
	if v, ok := byName[AutoAcceptFile]; !ok || v != "" {
		t.Errorf("auto_accept_invite.txt must exist and be empty: %q (present=%v)", v, ok)
	}
}

func TestRenderColdClientLoader(t *testing.T) {
	// Default manifest launch info.
	got := string(renderColdClientLoader(coldClientSpec{
		Exe: "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe", WorkingDir: ".", Args: nil, AppID: 4824220,
	}))
	want := `[SteamClient]
Exe=DemoGame\Binaries\Win64\DemoGame-Win64-Shipping.exe
ExeRunDir=.
ExeCommandLine=
AppId=4824220
SteamClientDll=steamclient.dll
SteamClient64Dll=steamclient64.dll

[Injection]
ForceInjectSteamClient=1
ForceInjectGameOverlayRenderer=1
DllsToInjectFolder=
IgnoreInjectionError=1
IgnoreLoaderArchDifference=0

[Persistence]
Mode=0

[Debug]
ResumeByDebugger=0
`
	if got != want {
		t.Fatalf("ColdClientLoader.ini mismatch:\n got:\n%s\nwant:\n%s", got, want)
	}

	// Working dir, args quoting, inject folder.
	got = string(renderColdClientLoader(coldClientSpec{
		Exe:                "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
		WorkingDir:         "DemoGame/Content/Config",
		Args:               []string{"-windowed", "hello world", `say "hi"`, "", "-log"},
		AppID:              42,
		DllsToInjectFolder: "extra_dlls",
	}))
	for _, line := range []string{
		"ExeRunDir=DemoGame\\Content\\Config\n",
		"ExeCommandLine=-windowed \"hello world\" \"say \\\"hi\\\"\" \"\" -log\n",
		"AppId=42\n",
		"DllsToInjectFolder=extra_dlls\n",
	} {
		if !strings.Contains(got, line) {
			t.Errorf("ColdClientLoader.ini missing %q:\n%s", line, got)
		}
	}
	if strings.Contains(got, "\r") {
		t.Error("ColdClientLoader.ini must use LF")
	}
}

func TestQuoteWindowsArg(t *testing.T) {
	cases := map[string]string{
		"-windowed":       "-windowed",
		"hello world":     `"hello world"`,
		"":                `""`,
		"tab\there":       "\"tab\there\"",
		`say "hi"`:        `"say \"hi\""`,
		"path/to/file":    "path/to/file",
		"-dx11 -windowed": `"-dx11 -windowed"`,
	}
	for in, want := range cases {
		if got := quoteWindowsArg(in); got != want {
			t.Errorf("quoteWindowsArg(%q) = %q, want %q", in, got, want)
		}
	}
	if got := formatExeCommandLine([]string{"-dx11", "-windowed"}); got != "-dx11 -windowed" {
		t.Errorf("formatExeCommandLine = %q", got)
	}
}

func TestParseINI(t *testing.T) {
	doc := parseINI([]byte("\xEF\xBB\xBF# comment\r\n[section one]\r\nkey=value\r\n; another comment\r\n  spaced =  val with = sign  \r\n[empty]\r\n[overlay::appearance]\r\nFont_Override=Roboto-Medium.ttf\r\n"))
	if v, ok := doc.get("section one", "key"); !ok || v != "value" {
		t.Errorf("key = %q (ok=%v)", v, ok)
	}
	if v, ok := doc.get("section one", "spaced"); !ok || v != "val with = sign" {
		t.Errorf("spaced = %q (ok=%v)", v, ok)
	}
	if _, ok := doc.get("section one", "missing"); ok {
		t.Error("missing key reported present")
	}
	if _, ok := doc.get("nope", "key"); ok {
		t.Error("missing section reported present")
	}
	if v, ok := doc.get("overlay::appearance", "Font_Override"); !ok || v != "Roboto-Medium.ttf" {
		t.Errorf("Font_Override = %q (ok=%v)", v, ok)
	}
	// Default section (keys before any [section]).
	doc = parseINI([]byte("a=b\n[s]\nc=d\n"))
	if v, ok := doc.get("", "a"); !ok || v != "b" {
		t.Errorf("default section: %q ok=%v", v, ok)
	}
}

func TestSelectFontOverride(t *testing.T) {
	fonts := []PayloadFont{{Name: "Arial.ttf"}, {Name: "Readme.txt"}, {Name: "CJK.otf"}}
	if got := selectFontOverride("", fonts); got != "Arial.ttf" {
		t.Errorf("first ttf/otf = %q, want Arial.ttf", got)
	}
	if got := selectFontOverride("Custom.ttf", fonts); got != "Custom.ttf" {
		t.Errorf("explicit font = %q", got)
	}
	if got := selectFontOverride("", nil); got != "" {
		t.Errorf("no fonts = %q", got)
	}
	if got := selectFontOverride("", []PayloadFont{{Name: "readme.txt"}}); got != "" {
		t.Errorf("non-font files = %q", got)
	}
	// resolveFontName strips directories and rejects control characters.
	if got, err := resolveFontName(`C:\Windows\Fonts\msyh.ttc`); err != nil || got != "msyh.ttc" {
		t.Errorf("resolveFontName = %q, %v", got, err)
	}
	if got, err := resolveFontName("sub/dir/Font.ttf"); err != nil || got != "Font.ttf" {
		t.Errorf("resolveFontName = %q, %v", got, err)
	}
	if _, err := resolveFontName("bad\nname.ttf"); err == nil {
		t.Error("resolveFontName accepted a newline")
	}
}
