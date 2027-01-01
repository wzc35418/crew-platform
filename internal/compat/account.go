package compat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SetAccount changes the GBE account name of an existing installation
// (docs/CONTRACT.md 8.2):
//
//   - <gameDir>/.crewcompat/state.json must exist and be valid, otherwise
//     not_installed;
//   - accountName is trimmed and must then be 1..64 characters without CR/LF
//     or other control characters, otherwise invalid_account_name;
//   - steam_settings/configs.user.ini is rewritten so that [user::general]
//     carries account_name=<name>; every other key, section, comment and blank
//     line is preserved; the file is written as UTF-8 without BOM and with LF
//     line endings;
//   - state.json gets options.accountName and updatedAt updated; all other
//     state fields, game files, backups and other configs are left untouched.
func SetAccount(gameDir, accountName string) (*SetAccountResult, error) {
	abs, err := absGameDir(gameDir)
	if err != nil {
		return nil, err
	}
	if !stateFileExists(abs) {
		return nil, newErr(CodeNotInstalled, "GBE is not installed in %q (no %s)", abs, filepath.Join(StateDirName, StateFileName))
	}
	state, rerr := readStateFile(abs)
	if rerr != nil {
		return nil, newErr(CodeNotInstalled, "GBE is not installed in %q or its state is invalid (%s); run 'crew-compat verify' for details", abs, AsError(rerr).Message)
	}
	name := strings.TrimSpace(accountName)
	if verr := validateAccountName(name); verr != nil {
		return nil, newErr(CodeInvalidAccountName, "account name %q is invalid: %v (after trimming: 1..64 characters, no CR/LF or control characters)", accountName, verr)
	}
	settingsDir := filepath.Join(abs, SteamSettingsDir)
	if info, serr := os.Lstat(settingsDir); serr != nil || !info.IsDir() {
		return nil, newErr(CodeIO, "%s/%s is not editable: %s is missing or not a real directory; run 'crew-compat repair' first", SteamSettingsDir, ConfigUserINI, SteamSettingsDir)
	}
	cfgPath := filepath.Join(settingsDir, ConfigUserINI)
	info, cerr := os.Lstat(cfgPath)
	if cerr != nil || !info.Mode().IsRegular() {
		return nil, newErr(CodeIO, "%s/%s is not editable: the file is missing or not a regular file; run 'crew-compat repair' first", SteamSettingsDir, ConfigUserINI)
	}
	oldData, rerr2 := os.ReadFile(cfgPath)
	if rerr2 != nil {
		return nil, wrapErr(CodeIO, rerr2, "cannot read %s/%s: %v", SteamSettingsDir, ConfigUserINI, rerr2)
	}
	newData, werr := rewriteAccountName(oldData, name)
	if werr != nil {
		return nil, newErr(CodeIO, "cannot update %s/%s: %v", SteamSettingsDir, ConfigUserINI, werr)
	}
	if werr := writeFileAtomic(cfgPath, newData); werr != nil {
		return nil, wrapErr(CodeIO, werr, "cannot write %s/%s: %v", SteamSettingsDir, ConfigUserINI, werr)
	}
	state.Options.AccountName = name
	state.UpdatedAt = nowRFC3339()
	if werr := writeStateFile(abs, state); werr != nil {
		// Roll the config back so the config and the state stay consistent.
		_ = writeFileAtomic(cfgPath, oldData)
		return nil, werr
	}
	return &SetAccountResult{GameDir: abs, AccountName: name}, nil
}

// iniBlock is one section of an INI file: the preamble block has an empty
// rawHeader; every [section] block keeps its original header line verbatim so
// that untouched sections are written back byte-for-byte.
type iniBlock struct {
	header    string // trimmed section name; "" for the preamble
	rawHeader string // original header line ("" for the preamble)
	body      []string
}

// splitINISections splits raw lines into a preamble block plus one block per
// [section] header, preserving every line verbatim.
func splitINISections(lines []string) []iniBlock {
	var blocks []iniBlock
	cur := -1
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) >= 2 && strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			blocks = append(blocks, iniBlock{header: strings.TrimSpace(trimmed[1 : len(trimmed)-1]), rawHeader: line})
			cur = len(blocks) - 1
			continue
		}
		if cur < 0 {
			blocks = append(blocks, iniBlock{})
			cur = 0
		}
		blocks[cur].body = append(blocks[cur].body, line)
	}
	return blocks
}

// flattenINISections rebuilds the raw lines from blocks.
func flattenINISections(blocks []iniBlock) []string {
	var lines []string
	for _, b := range blocks {
		if b.rawHeader != "" {
			lines = append(lines, b.rawHeader)
		}
		lines = append(lines, b.body...)
	}
	return lines
}

// rewriteAccountName returns configs.user.ini content with the account_name
// key of [user::general] set to name. Every other key, section, comment and
// blank line is preserved; a UTF-8 BOM is dropped and line endings are
// normalised to LF. A missing account_name key is inserted at the end of the
// section body; a missing [user::general] section is appended at the end of
// the file. The result always ends with a single LF.
func rewriteAccountName(data []byte, name string) ([]byte, error) {
	if strings.ContainsAny(name, "\r\n") {
		return nil, fmt.Errorf("account name must not contain line breaks")
	}
	text := strings.TrimPrefix(string(data), "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	blocks := splitINISections(strings.Split(text, "\n"))
	found := false
	for bi := range blocks {
		b := &blocks[bi]
		if b.header != "user::general" {
			continue
		}
		found = true
		replaced := false
		for li, line := range b.body {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
				continue
			}
			eq := strings.IndexByte(trimmed, '=')
			if eq < 0 {
				continue
			}
			if strings.TrimSpace(trimmed[:eq]) != "account_name" {
				continue
			}
			b.body[li] = "account_name=" + name
			replaced = true
		}
		if !replaced {
			// Insert after the last non-blank line of the section body.
			idx := len(b.body)
			for idx > 0 && strings.TrimSpace(b.body[idx-1]) == "" {
				idx--
			}
			b.body = append(b.body, "")
			copy(b.body[idx+1:], b.body[idx:])
			b.body[idx] = "account_name=" + name
		}
	}
	if !found {
		existing := strings.TrimRight(strings.Join(flattenINISections(blocks), "\n"), "\n")
		if existing != "" {
			existing += "\n\n"
		}
		return []byte(existing + "[user::general]\naccount_name=" + name + "\n"), nil
	}
	out := strings.Join(flattenINISections(blocks), "\n")
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return []byte(out), nil
}
