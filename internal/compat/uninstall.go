package compat

import (
	"os"
	"path/filepath"
)

// Uninstall restores every backed-up file, removes installed files that had no
// backup, restores or removes steam_settings (depending on
// steamSettingsExisted), removes the directories the installer created for
// payload targets and finally deletes .crewcompat/. It never modifies the
// game executable. Backups are copied (not moved) while restoring, so an
// interrupted uninstall can safely be re-run.
func Uninstall(gameDir string) (*UninstallResult, error) {
	abs, err := absGameDir(gameDir)
	if err != nil {
		return nil, err
	}
	if !stateFileExists(abs) {
		if ok, _, _ := lstatExists(filepath.Join(abs, StateDirName)); ok {
			return nil, newErr(CodeCompatDirConflict, "%s exists without %s; cannot uninstall safely (remove it manually after inspecting it)", StateDirName, StateFileName)
		}
		return nil, newErr(CodeNotInstalled, "GBE is not installed in %q (no %s)", abs, filepath.Join(StateDirName, StateFileName))
	}
	state, rerr := readStateFile(abs)
	if rerr != nil {
		return nil, newErr(CodeStateInvalid, "cannot uninstall: existing state is invalid: %s", AsError(rerr).Message)
	}
	return uninstallWithState(abs, state)
}

// uninstallWithState performs the uninstall for a validated state.
func uninstallWithState(gameDir string, state *State) (*UninstallResult, error) {
	stateDir := filepath.Join(gameDir, StateDirName)
	backupDir := filepath.Join(stateDir, BackupDirName)
	ssTarget := filepath.Join(gameDir, SteamSettingsDir)

	// Preconditions: all backups we will need must exist, and no installed
	// file may have been replaced by a directory.
	for i := range state.Files {
		f := state.Files[i]
		target, err := safeJoin(gameDir, f.Path)
		if err != nil {
			return nil, newErr(CodeStateInvalid, "invalid path %q in state: %v", f.Path, err)
		}
		ok, info, lerr := lstatExists(target)
		if lerr != nil {
			return nil, wrapErr(CodeIO, lerr, "cannot inspect %q: %v", f.Path, lerr)
		}
		if ok && info.IsDir() {
			return nil, newErr(CodeTargetConflict, "target %q is a directory; refusing to overwrite it during uninstall", f.Path)
		}
		if f.BackedUp {
			if err := requireBackupFile(backupDir, f.Path); err != nil {
				return nil, err
			}
		}
	}
	if state.SteamSettingsExisted {
		if err := requireBackupPath(filepath.Join(backupDir, SteamSettingsDir), SteamSettingsDir); err != nil {
			return nil, err
		}
	}

	result := &UninstallResult{Restored: []string{}, Removed: []string{}}

	// Files.
	for i := range state.Files {
		f := state.Files[i]
		target, _ := safeJoin(gameDir, f.Path)
		ok, info, lerr := lstatExists(target)
		if lerr != nil {
			return nil, wrapErr(CodeIO, lerr, "cannot inspect %q: %v", f.Path, lerr)
		}
		if f.BackedUp {
			backup := filepath.Join(backupDir, filepath.FromSlash(f.Path))
			if ok && !info.Mode().IsRegular() {
				// A symlink (or other non-regular entry) is not ours; remove the
				// entry itself before restoring the original file.
				if err := os.Remove(target); err != nil {
					return nil, wrapErr(CodeIO, err, "cannot remove %q before restoring its backup: %v", f.Path, err)
				}
			}
			if err := copyFileAtomic(backup, target); err != nil {
				return nil, wrapErr(CodeIO, err, "cannot restore original %q: %v", f.Path, err)
			}
			result.Restored = append(result.Restored, f.Path)
		} else if ok {
			if info.IsDir() {
				return nil, newErr(CodeTargetConflict, "target %q is a directory; refusing to remove it", f.Path)
			}
			if err := os.Remove(target); err != nil {
				return nil, wrapErr(CodeIO, err, "cannot remove installed file %q: %v", f.Path, err)
			}
			result.Removed = append(result.Removed, f.Path)
		}
	}

	// steam_settings.
	ssExists, ssInfo, lerr := lstatExists(ssTarget)
	if lerr != nil {
		return nil, wrapErr(CodeIO, lerr, "cannot inspect %s: %v", SteamSettingsDir, lerr)
	}
	if ssExists {
		if ssInfo.IsDir() {
			if err := os.RemoveAll(ssTarget); err != nil {
				return nil, wrapErr(CodeIO, err, "cannot remove %s: %v", SteamSettingsDir, err)
			}
		} else if err := os.Remove(ssTarget); err != nil {
			return nil, wrapErr(CodeIO, err, "cannot remove %s: %v", SteamSettingsDir, err)
		}
	}
	if state.SteamSettingsExisted {
		backup := filepath.Join(backupDir, SteamSettingsDir)
		if err := copyPath(backup, ssTarget); err != nil {
			return nil, wrapErr(CodeIO, err, "cannot restore original %s: %v", SteamSettingsDir, err)
		}
		result.Restored = append(result.Restored, SteamSettingsDir)
	} else if ssExists {
		result.Removed = append(result.Removed, SteamSettingsDir)
	}

	// Directories the installer created for payload targets.
	removeEmptyDirs(gameDir, state.CreatedDirs)

	// Finally remove the state/backup directory.
	if err := os.RemoveAll(stateDir); err != nil {
		return nil, wrapErr(CodeIO, err, "cannot remove %s: %v", stateDir, err)
	}
	return result, nil
}
