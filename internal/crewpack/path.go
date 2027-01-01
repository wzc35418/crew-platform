package crewpack

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Windows reserved device names (checked case-insensitively, ignoring an
// extension and trailing spaces in the base name).
var reservedNames = func() map[string]struct{} {
	m := map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	}
	for i := 1; i <= 9; i++ {
		m[fmt.Sprintf("COM%d", i)] = struct{}{}
		m[fmt.Sprintf("LPT%d", i)] = struct{}{}
	}
	return m
}()

// checkSegment validates one path segment against the CrewPack path rules.
func checkSegment(seg string) error {
	if seg == "" {
		return fmt.Errorf("empty path segment")
	}
	if seg == "." || seg == ".." {
		return fmt.Errorf("path segment %q is not allowed", seg)
	}
	if !utf8.ValidString(seg) {
		return fmt.Errorf("path segment is not valid UTF-8")
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return fmt.Errorf("path segment %q ends with a dot or space", seg)
	}
	for _, r := range seg {
		switch {
		case r < 0x20 || r == 0x7f:
			return fmt.Errorf("path segment %q contains a control character", seg)
		}
	}
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '<', '>', '"', '|', '?', '*':
			return fmt.Errorf("path segment %q contains a character that is invalid on Windows", seg)
		}
	}
	// Reserved device names: compare the part before the first dot, with
	// trailing spaces ignored, case-insensitively.
	base := seg
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " ")
	if _, ok := reservedNames[strings.ToUpper(base)]; ok {
		return fmt.Errorf("path segment %q is a reserved Windows device name", seg)
	}
	return nil
}

// checkSegments validates a slash-separated relative path (no trailing slash)
// and returns its segments. lenLimit/depthLimit are applied to the path text
// and segment count respectively; depthBase counts implicit leading segments
// (e.g. 1 when the path will be prefixed with "game/").
func checkSegments(p string, lenLimit, depthLimit, depthBase int) ([]string, error) {
	if p == "" {
		return nil, fmt.Errorf("path is empty")
	}
	if len(p) > lenLimit {
		return nil, fmt.Errorf("path is too long (%d bytes, limit %d)", len(p), lenLimit)
	}
	if !utf8.ValidString(p) {
		return nil, fmt.Errorf("path is not valid UTF-8")
	}
	for _, r := range p {
		switch {
		case r == '\\':
			return nil, fmt.Errorf("path contains a backslash; only '/' is allowed")
		case r == ':':
			return nil, fmt.Errorf("path contains ':' (drive letter or alternate data stream not allowed)")
		case r < 0x20 || r == 0x7f:
			return nil, fmt.Errorf("path contains a control character (0x%02x)", r)
		}
	}
	segs := strings.Split(p, "/")
	if depthBase+len(segs) > depthLimit {
		return nil, fmt.Errorf("path is too deep (%d segments, limit %d)", depthBase+len(segs), depthLimit)
	}
	for _, seg := range segs {
		if err := checkSegment(seg); err != nil {
			return nil, err
		}
	}
	return segs, nil
}

// ValidateSafePath validates a relative, slash-separated path using the default
// limits (this is an extension over the CONTRACT API used by crew-compat for
// payload targets from gbe.json). It rejects leading/trailing slashes, empty
// segments, "." and ".." segments, backslashes, ':', control characters,
// Windows-invalid characters, trailing dots/spaces, reserved device names and
// paths over the default length/depth limits.
func ValidateSafePath(p string) error {
	if strings.HasPrefix(p, "/") {
		return newError(CodeUnsafePath, "path %q: absolute paths are not allowed", p)
	}
	segs, err := checkSegments(p, DefaultMaxPathLength, DefaultMaxDepth, 0)
	if err != nil {
		return newError(CodeUnsafePath, "path %q: %v", p, err)
	}
	_ = segs
	return nil
}

// validateGameRelPath validates a path relative to the game/ root (as used by
// launch.executable and launch.workingDir). The effective archive path is
// "game/"+rel. depthBase=1 accounts for the implicit "game" segment.
func validateGameRelPath(rel string, l Limits) error {
	if rel == "" {
		return fmt.Errorf("path is empty")
	}
	full := "game/" + rel
	if len(full) > l.MaxPathLength {
		return fmt.Errorf("path too long (%d bytes including \"game/\", limit %d)", len(full), l.MaxPathLength)
	}
	if _, err := checkSegments(rel, len(full), l.MaxDepth, 1); err != nil {
		return err
	}
	return nil
}

// validateManifestFilePath validates a manifest files[].path (must start with
// "game/" and be a canonical relative path).
func validateManifestFilePath(p string, l Limits) error {
	if !strings.HasPrefix(p, "game/") {
		return fmt.Errorf("path %q must start with \"game/\"", p)
	}
	if _, err := checkSegments(p, l.MaxPathLength, l.MaxDepth, 0); err != nil {
		return err
	}
	return nil
}

// archiveEntryName validates a raw zip entry name and returns its canonical
// form (without a trailing slash for directories) plus whether it is a
// directory entry. It enforces the top-level layout: only "crewpack.json" and
// "game/..." entries are allowed.
func archiveEntryName(name string, l Limits) (canonical string, isDir bool, err error) {
	if name == "" {
		return "", false, newError(CodeUnsafePath, "entry name is empty")
	}
	isDir = strings.HasSuffix(name, "/")
	canonical = name
	if isDir {
		canonical = strings.TrimSuffix(name, "/")
		if canonical == "" {
			return "", false, newError(CodeUnsafePath, "entry name %q is invalid", name)
		}
		if strings.HasSuffix(canonical, "/") {
			return "", false, newError(CodeUnsafePath, "entry name %q contains an empty path segment", name)
		}
	}
	if _, err := checkSegments(canonical, l.MaxPathLength, l.MaxDepth, 0); err != nil {
		return "", false, newError(CodeUnsafePath, "entry %q: %v", name, err)
	}
	if canonical == "crewpack.json" {
		if isDir {
			return "", false, newError(CodeUnexpectedEntry, "entry %q: crewpack.json must be a regular file at the archive root", name)
		}
		return canonical, false, nil
	}
	if canonical != "game" && !strings.HasPrefix(canonical, "game/") {
		return "", false, newError(CodeUnexpectedEntry, "entry %q: only crewpack.json and game/... entries are allowed", name)
	}
	if isDir && canonical == "game" {
		return canonical, true, nil
	}
	if !isDir && (canonical == "game" || canonical == "game/") {
		return "", false, newError(CodeUnexpectedEntry, "entry %q: invalid entry name", name)
	}
	return canonical, isDir, nil
}
