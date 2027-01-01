package compat

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func randSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// lstatExists reports whether path exists (without following symlinks);
// the second return is the FileInfo when it exists.
func lstatExists(path string) (bool, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil, nil
		}
		return false, nil, err
	}
	return true, info, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// writeFileAtomic writes data to path via a temporary file in the same
// directory and an atomic rename, so path is either the old content or the
// complete new content. The file mode is 0644.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	suffix, err := randSuffix()
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp-"+suffix)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// copyFileAtomic copies src to dst via a temporary file and rename, so dst is
// either the old content or the complete new content.
func copyFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	suffix, err := randSuffix()
	if err != nil {
		return err
	}
	tmp := dst + ".crewtmp-" + suffix
	if err := copyFile(src, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// copyPath copies a regular file or a directory tree from src to dst.
func copyPath(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to copy symlink %q", src)
	}
	if !info.IsDir() {
		return copyFileAtomic(src, dst)
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to copy symlink %q", p)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to copy non-regular file %q", p)
		}
		return copyFile(p, target)
	})
}

// safeJoin joins an already validated slash-separated relative path onto root
// and double-checks the result stays inside root.
func safeJoin(root, rel string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(rel))
	r, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", fmt.Errorf("path %q escapes %q", rel, root)
	}
	return target, nil
}

// missingDirs returns the relative (slash) directories under gameDir that do
// not exist yet for the directory relDir. It fails with target_conflict when
// an existing component on the way is not a real directory.
func missingDirs(gameDir, relDir string) ([]string, error) {
	if relDir == "" || relDir == "." {
		return nil, nil
	}
	segs := strings.Split(relDir, "/")
	cur := ""
	var missing []string
	missingSeen := false
	for _, seg := range segs {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		abs := filepath.Join(gameDir, filepath.FromSlash(cur))
		if missingSeen {
			missing = append(missing, cur)
			continue
		}
		ok, info, err := lstatExists(abs)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, cur)
			missingSeen = true
			continue
		}
		if !info.IsDir() {
			return nil, newErr(CodeTargetConflict, "cannot create directory %q: %q exists and is not a directory", cur, cur)
		}
	}
	return missing, nil
}

// removeEmptyDirs removes the given relative directories (deepest first) when
// they are empty. Errors are ignored: leftovers are harmless.
func removeEmptyDirs(gameDir string, relDirs []string) {
	dirs := append([]string{}, relDirs...)
	sort.Slice(dirs, func(i, j int) bool {
		di := strings.Count(dirs[i], "/")
		dj := strings.Count(dirs[j], "/")
		if di != dj {
			return di > dj
		}
		return dirs[i] > dirs[j]
	})
	for _, d := range dirs {
		abs := filepath.Join(gameDir, filepath.FromSlash(d))
		entries, err := os.ReadDir(abs)
		if err != nil {
			continue
		}
		if len(entries) == 0 {
			_ = os.Remove(abs)
		}
	}
}

// resolveCaseInsensitive resolves a slash-separated relative path under
// baseDir case-insensitively (exact spelling wins, otherwise a unique
// case-insensitive match per segment). It returns the actual relative path.
func resolveCaseInsensitive(baseDir, rel string) (string, bool, error) {
	segs := strings.Split(rel, "/")
	curAbs := baseDir
	actual := make([]string, 0, len(segs))
	for _, seg := range segs {
		entries, err := os.ReadDir(curAbs)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", false, nil
			}
			return "", false, err
		}
		found := ""
		count := 0
		for _, e := range entries {
			if e.Name() == seg {
				found = e.Name()
				count = 1
				break
			}
			if strings.EqualFold(e.Name(), seg) {
				found = e.Name()
				count++
			}
		}
		if count != 1 {
			return "", false, nil
		}
		actual = append(actual, found)
		curAbs = filepath.Join(curAbs, found)
	}
	return strings.Join(actual, "/"), true, nil
}

// snapshotTree returns rel(slash) -> "size:sha256" for every regular file and
// the sorted list of directories (used by tests and diagnostics).
func snapshotTree(root string) (map[string]string, []string, error) {
	files := map[string]string{}
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		sum, err := fileSHA256(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files[rel] = fmt.Sprintf("%d:%s", info.Size(), sum)
		return nil
	})
	sort.Strings(dirs)
	return files, dirs, err
}
