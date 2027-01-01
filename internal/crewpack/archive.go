package crewpack

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// fixedZipTime makes Build output reproducible: every entry carries the same
// DOS-epoch timestamp.
var fixedZipTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

func randSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func openZip(zipPath string) (*zip.ReadCloser, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, wrapError(CodeInvalidArgument, err, "archive %q does not exist", zipPath)
		}
		return nil, wrapError(CodeInvalidArchive, err, "cannot open %q as a zip archive: %v", zipPath, err)
	}
	return zr, nil
}

// ---------------------------------------------------------------------------
// Entry validation (shared by VerifyArchive / InspectArchive / extraction)
// ---------------------------------------------------------------------------

// checkZipEntry validates one entry header against the safety rules and
// returns its canonical path (no trailing slash for directories) and kind.
func checkZipEntry(zf *zip.File, l Limits) (canonical string, isDir bool, err error) {
	if zf.Flags&0x1 != 0 {
		return "", false, newError(CodeEncryptedEntry, "entry %q: encrypted zip entries are not allowed", zf.Name)
	}
	if zf.Flags&0x40 != 0 {
		return "", false, newError(CodeEncryptedEntry, "entry %q: encrypted zip entries are not allowed (strong encryption flag)", zf.Name)
	}
	canonical, isDir, err = archiveEntryName(zf.Name, l)
	if err != nil {
		return "", false, err
	}
	mode := zf.Mode()
	if mode&(os.ModeSymlink|os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeIrregular) != 0 {
		return "", false, newError(CodeUnsupportedEntry, "entry %q: symlinks, hard links, devices and other special entries are not allowed (mode %s)", zf.Name, mode)
	}
	if isDir {
		if !mode.IsDir() && mode != 0 {
			return "", false, newError(CodeUnsupportedEntry, "entry %q: unsupported directory entry mode %s", zf.Name, mode)
		}
		if zf.UncompressedSize64 != 0 {
			return "", false, newError(CodeUnsupportedEntry, "entry %q: directory entry must be empty (declares %d bytes of data)", zf.Name, zf.UncompressedSize64)
		}
		return canonical, true, nil
	}
	if mode.IsDir() {
		return "", false, newError(CodeUnsupportedEntry, "entry %q: directory entry without a trailing slash", zf.Name)
	}
	if mode != 0 && !mode.IsRegular() {
		return "", false, newError(CodeUnsupportedEntry, "entry %q: unsupported entry type (mode %s)", zf.Name, mode)
	}
	if zf.Method != zip.Store && zf.Method != zip.Deflate {
		return "", false, newError(CodeUnsupportedEntry, "entry %q: unsupported compression method %d (only store and deflate are allowed)", zf.Name, zf.Method)
	}
	// Per-file limits and zip-bomb heuristics.
	if zf.UncompressedSize64 > uint64(l.MaxFileBytes) {
		return "", false, newError(CodeLimitExceeded, "entry %q: uncompressed size %d exceeds the per-file limit %d", zf.Name, zf.UncompressedSize64, l.MaxFileBytes)
	}
	if zf.UncompressedSize64 > 0 {
		if zf.CompressedSize64 == 0 {
			return "", false, newError(CodeLimitExceeded, "entry %q: compressed size is 0 with uncompressed size %d (zip bomb)", zf.Name, zf.UncompressedSize64)
		}
		if zf.UncompressedSize64 > uint64(CompressionRatioMinSize) {
			ratio := float64(zf.UncompressedSize64) / float64(zf.CompressedSize64)
			if ratio > MaxFileCompressionRatio {
				return "", false, newError(CodeLimitExceeded, "entry %q: compression ratio %.0f exceeds %d (uncompressed %d bytes > %d, zip bomb)", zf.Name, ratio, int(MaxFileCompressionRatio), zf.UncompressedSize64, CompressionRatioMinSize)
			}
		}
	}
	return canonical, false, nil
}

// ---------------------------------------------------------------------------
// Archive scanning
// ---------------------------------------------------------------------------

type archiveScan struct {
	manifest      *Manifest
	manifestData  []byte
	manifestFile  *zip.File
	gameFiles     map[string]*zip.File // canonical "game/..." path -> entry
	dirs          []string             // canonical directory entries
	totalUnpacked int64
	totalPacked   int64
	entryCount    int
}

func scanArchive(zr *zip.ReadCloser, l Limits) (*archiveScan, error) {
	l = l.WithDefaults()
	if len(zr.File) > l.MaxEntries {
		return nil, newError(CodeLimitExceeded, "archive has %d entries, exceeding the limit of %d", len(zr.File), l.MaxEntries)
	}
	scan := &archiveScan{
		gameFiles:  make(map[string]*zip.File),
		entryCount: len(zr.File),
	}
	type seenKey struct {
		lower string
		isDir bool
	}
	seen := make(map[seenKey]string, len(zr.File)) // key -> original canonical
	fileLower := make(map[string]string)           // lower canonical -> original canonical
	var manifestFile *zip.File
	for _, zf := range zr.File {
		canonical, isDir, err := checkZipEntry(zf, l)
		if err != nil {
			return nil, err
		}
		key := seenKey{strings.ToLower(canonical), isDir}
		if prev, dup := seen[key]; dup {
			return nil, newError(CodeDuplicateEntry, "entry %q duplicates entry %q (names are compared case-insensitively)", zf.Name, prev)
		}
		if other, clash := seen[seenKey{strings.ToLower(canonical), !isDir}]; clash {
			return nil, newError(CodePathConflict, "entry %q conflicts with %q: the same path cannot be both a file and a directory", zf.Name, other)
		}
		seen[key] = canonical
		if isDir {
			scan.dirs = append(scan.dirs, canonical)
			continue
		}
		if canonical == manifestEntryName {
			if manifestFile != nil {
				return nil, newError(CodeDuplicateEntry, "archive contains more than one %s", manifestEntryName)
			}
			manifestFile = zf
			scan.manifestFile = zf
		} else {
			scan.gameFiles[canonical] = zf
			fileLower[strings.ToLower(canonical)] = canonical
		}
		if zf.UncompressedSize64 > 0 {
			un := int64(zf.UncompressedSize64)
			if un > l.MaxTotalBytes-scan.totalUnpacked {
				return nil, newError(CodeLimitExceeded, "total uncompressed size exceeds the limit of %d bytes", l.MaxTotalBytes)
			}
			scan.totalUnpacked += un
			scan.totalPacked += int64(zf.CompressedSize64)
		}
	}
	if manifestFile == nil {
		return nil, newError(CodeInvalidArchive, "archive does not contain %s at its root", manifestEntryName)
	}
	if len(scan.gameFiles) == 0 {
		return nil, newError(CodeInvalidArchive, "archive does not contain any game/ files")
	}
	if scan.totalUnpacked > 0 && (scan.totalPacked == 0 || float64(scan.totalUnpacked)/float64(scan.totalPacked) > MaxTotalCompressionRatio) {
		ratio := math.Inf(1)
		if scan.totalPacked > 0 {
			ratio = float64(scan.totalUnpacked) / float64(scan.totalPacked)
		}
		return nil, newError(CodeLimitExceeded, "total compression ratio %.0f exceeds %d (unpacked %d bytes, packed %d bytes)", ratio, int(MaxTotalCompressionRatio), scan.totalUnpacked, scan.totalPacked)
	}
	// A file may not be the parent directory of another file.
	for lower, original := range fileLower {
		segs := strings.Split(lower, "/")
		for j := 1; j < len(segs); j++ {
			anc := strings.Join(segs[:j], "/")
			if other, ok := fileLower[anc]; ok {
				return nil, newError(CodePathConflict, "entry %q conflicts with file %q: a file cannot be a parent directory", original, other)
			}
		}
	}
	// Read and validate crewpack.json.
	maxManifest := MaxManifestBytes
	if maxManifest > l.MaxFileBytes {
		maxManifest = l.MaxFileBytes
	}
	data, err := readZipEntryBytes(manifestFile, maxManifest)
	if err != nil {
		return nil, err
	}
	scan.manifestData = data
	m, err := parseManifestJSON(data)
	if err != nil {
		return nil, err
	}
	scan.manifest = m
	// Manifest files must correspond exactly to archive game/ files.
	listed := make(map[string]FileEntry, len(m.Files))
	for i := range m.Files {
		f := m.Files[i]
		listed[f.Path] = f
		zf, ok := scan.gameFiles[f.Path]
		if !ok {
			return nil, newError(CodeMissingFile, "manifest lists %q but the archive does not contain it", f.Path)
		}
		if int64(zf.UncompressedSize64) != f.Size {
			return nil, newError(CodeSizeMismatch, "file %q: manifest size %d does not match archive entry size %d", f.Path, f.Size, zf.UncompressedSize64)
		}
	}
	extra := make([]string, 0)
	for p := range scan.gameFiles {
		if _, ok := listed[p]; !ok {
			extra = append(extra, p)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return nil, newError(CodeUnexpectedFile, "archive contains %d file(s) not listed in the manifest (first: %q)", len(extra), extra[0])
	}
	return scan, nil
}

func readZipEntryBytes(zf *zip.File, maxBytes int64) ([]byte, error) {
	if zf.UncompressedSize64 > uint64(maxBytes) {
		return nil, newError(CodeLimitExceeded, "entry %q: uncompressed size %d exceeds the limit %d", zf.Name, zf.UncompressedSize64, maxBytes)
	}
	rc, err := zf.Open()
	if err != nil {
		return nil, wrapError(CodeInvalidArchive, err, "cannot read entry %q: %v", zf.Name, err)
	}
	defer rc.Close()
	limit := maxBytes + 1
	data, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return nil, wrapError(CodeInvalidArchive, err, "cannot read entry %q: %v", zf.Name, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, newError(CodeLimitExceeded, "entry %q: uncompressed data exceeds the limit %d", zf.Name, maxBytes)
	}
	if uint64(len(data)) != zf.UncompressedSize64 {
		return nil, newError(CodeInvalidArchive, "entry %q: read %d bytes but header declares %d", zf.Name, len(data), zf.UncompressedSize64)
	}
	return data, nil
}

// hashZipEntry streams one entry and returns its size and SHA-256.
func hashZipEntry(zf *zip.File) (int64, string, error) {
	rc, err := zf.Open()
	if err != nil {
		return 0, "", wrapError(CodeInvalidArchive, err, "cannot open entry %q: %v", zf.Name, err)
	}
	defer rc.Close()
	h := sha256.New()
	n, err := io.Copy(h, rc)
	if err != nil {
		if errors.Is(err, zip.ErrChecksum) {
			return 0, "", wrapError(CodeChecksumMismatch, err, "entry %q: zip CRC or size check failed", zf.Name)
		}
		return 0, "", wrapError(CodeInvalidArchive, err, "entry %q: %v", zf.Name, err)
	}
	if uint64(n) != zf.UncompressedSize64 {
		return 0, "", newError(CodeSizeMismatch, "entry %q: read %d bytes but header declares %d", zf.Name, n, zf.UncompressedSize64)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func verifyPayloadHashes(scan *archiveScan) error {
	for i := range scan.manifest.Files {
		f := scan.manifest.Files[i]
		zf := scan.gameFiles[f.Path]
		if zf == nil {
			return newError(CodeMissingFile, "manifest lists %q but the archive does not contain it", f.Path)
		}
		n, sum, err := hashZipEntry(zf)
		if err != nil {
			return err
		}
		if n != f.Size {
			return newError(CodeSizeMismatch, "file %q: manifest size %d does not match actual size %d", f.Path, f.Size, n)
		}
		if sum != f.SHA256 {
			return newError(CodeChecksumMismatch, "file %q: sha256 mismatch: manifest %s, archive %s", f.Path, f.SHA256, sum)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Build
// ---------------------------------------------------------------------------

// Build scans gameDir and writes a CrewPack zip to outZip: crewpack.json
// first, then every game/ file in sorted path order, all deflated with a
// fixed timestamp (reproducible output for identical manifest content). The
// returned archiveSHA256 is the SHA-256 of the complete zip file.
func Build(opts BuildOptions, gameDir, outZip string) (string, *Manifest, error) {
	if strings.TrimSpace(outZip) == "" {
		return "", nil, newError(CodeInvalidArgument, "output zip path is required")
	}
	absDir, err := filepath.Abs(gameDir)
	if err != nil {
		return "", nil, wrapError(CodeInvalidArgument, err, "invalid game directory %q: %v", gameDir, err)
	}
	manifest, err := ManifestFromDir(absDir, opts)
	if err != nil {
		return "", nil, err
	}
	absOut, err := filepath.Abs(outZip)
	if err != nil {
		return "", nil, wrapError(CodeInvalidArgument, err, "invalid output path %q: %v", outZip, err)
	}
	parent := filepath.Dir(absOut)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot create output directory %q: %v", parent, err)
	}
	tmp, err := os.CreateTemp(parent, filepath.Base(absOut)+".tmp-*")
	if err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot create temporary file in %q: %v", parent, err)
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			tmp.Close()
			os.Remove(tmpPath)
		}
	}()
	hasher := sha256.New()
	zw := zip.NewWriter(io.MultiWriter(tmp, hasher))
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot encode manifest: %v", err)
	}
	manifestJSON = append(manifestJSON, '\n')
	if err := writeZipBytes(zw, manifestEntryName, manifestJSON); err != nil {
		return "", nil, err
	}
	for i := range manifest.Files {
		fe := manifest.Files[i]
		rel := strings.TrimPrefix(fe.Path, gamePrefix)
		src := filepath.Join(absDir, filepath.FromSlash(rel))
		f, err := os.Open(src)
		if err != nil {
			return "", nil, wrapError(CodeIO, err, "cannot read %q: %v", rel, err)
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: fe.Path, Method: zip.Deflate, Modified: fixedZipTime})
		if err != nil {
			f.Close()
			return "", nil, wrapError(CodeIO, err, "cannot create zip entry %q: %v", fe.Path, err)
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(w, h), f)
		closeErr := f.Close()
		if copyErr != nil {
			return "", nil, wrapError(CodeIO, copyErr, "cannot write %q to archive: %v", fe.Path, copyErr)
		}
		if closeErr != nil {
			return "", nil, wrapError(CodeIO, closeErr, "cannot close %q: %v", rel, closeErr)
		}
		if n != fe.Size || hex.EncodeToString(h.Sum(nil)) != fe.SHA256 {
			return "", nil, newError(CodeFileChanged, "file %q changed while the archive was being built (size %d, expected %d)", rel, n, fe.Size)
		}
	}
	if err := zw.Close(); err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot finish zip archive: %v", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot sync archive: %v", err)
	}
	if err := tmp.Close(); err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot close archive: %v", err)
	}
	if err := os.Rename(tmpPath, absOut); err != nil {
		return "", nil, wrapError(CodeIO, err, "cannot move archive to %q: %v", absOut, err)
	}
	success = true
	return hex.EncodeToString(hasher.Sum(nil)), manifest, nil
}

func writeZipBytes(zw *zip.Writer, name string, data []byte) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: fixedZipTime})
	if err != nil {
		return wrapError(CodeIO, err, "cannot create zip entry %q: %v", name, err)
	}
	if _, err := io.Copy(w, bytes.NewReader(data)); err != nil {
		return wrapError(CodeIO, err, "cannot write zip entry %q: %v", name, err)
	}
	return nil
}

// WriteChecksumFile writes "<archiveSHA>  <basename>\n" to zipPath+".sha256"
// (the sidecar format from CONTRACT 3.1) and returns the checksum file path.
func WriteChecksumFile(zipPath, archiveSHA string) (string, error) {
	if !sha256Re.MatchString(archiveSHA) {
		return "", newError(CodeInvalidArgument, "invalid archive sha256 %q", archiveSHA)
	}
	sumPath := zipPath + ".sha256"
	content := archiveSHA + "  " + filepath.Base(zipPath) + "\n"
	if err := os.WriteFile(sumPath, []byte(content), 0o644); err != nil {
		return "", wrapError(CodeIO, err, "cannot write checksum file %q: %v", sumPath, err)
	}
	return sumPath, nil
}

// ---------------------------------------------------------------------------
// Inspect / Verify / Collect
// ---------------------------------------------------------------------------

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

// InspectArchive reads and validates crewpack.json from the archive and
// returns it together with the SHA-256 of the archive file. It performs only
// the structural checks needed to locate the manifest; use VerifyArchive for
// the full safety/hash verification.
func InspectArchive(zipPath string) (*Manifest, string, error) {
	zr, err := openZip(zipPath)
	if err != nil {
		return nil, "", err
	}
	defer zr.Close()
	var manifestFile *zip.File
	for _, zf := range zr.File {
		canonical, isDir, err := archiveEntryName(zf.Name, DefaultLimits())
		if err != nil {
			// Unsafe names below game/ are reported by VerifyArchive; only
			// the manifest entry is needed here.
			continue
		}
		if canonical == manifestEntryName && !isDir {
			if manifestFile != nil {
				return nil, "", newError(CodeDuplicateEntry, "archive contains more than one %s", manifestEntryName)
			}
			manifestFile = zf
		}
	}
	if manifestFile == nil {
		return nil, "", newError(CodeInvalidArchive, "archive does not contain %s at its root", manifestEntryName)
	}
	if manifestFile.Flags&0x1 != 0 || manifestFile.Flags&0x40 != 0 {
		return nil, "", newError(CodeEncryptedEntry, "entry %q: encrypted zip entries are not allowed", manifestFile.Name)
	}
	if manifestFile.Method != zip.Store && manifestFile.Method != zip.Deflate {
		return nil, "", newError(CodeUnsupportedEntry, "entry %q: unsupported compression method %d", manifestFile.Name, manifestFile.Method)
	}
	data, err := readZipEntryBytes(manifestFile, MaxManifestBytes)
	if err != nil {
		return nil, "", err
	}
	m, err := parseManifestJSON(data)
	if err != nil {
		return nil, "", err
	}
	sum, err := fileSHA256(zipPath)
	if err != nil {
		return nil, "", wrapError(CodeIO, err, "cannot hash archive %q: %v", zipPath, err)
	}
	return m, sum, nil
}

// VerifyArchive performs the complete read-only verification: entry
// structure and path safety, type/encryption checks, limits, duplicate and
// file/directory conflicts, manifest field validation, exact manifest <->
// archive file correspondence and every size/SHA-256.
func VerifyArchive(zipPath string, l Limits) (*Manifest, error) {
	zr, err := openZip(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	scan, err := scanArchive(zr, l.WithDefaults())
	if err != nil {
		return nil, err
	}
	if err := verifyPayloadHashes(scan); err != nil {
		return nil, err
	}
	return scan.manifest, nil
}

// CollectFiles returns the non-directory entry names of the archive in archive
// order (including "crewpack.json"). Intended for tests and diagnostics; it
// does not validate the archive.
func CollectFiles(zipPath string) ([]string, error) {
	zr, err := openZip(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	names := make([]string, 0, len(zr.File))
	for _, zf := range zr.File {
		if strings.HasSuffix(zf.Name, "/") {
			continue
		}
		names = append(names, zf.Name)
	}
	return names, nil
}

// ---------------------------------------------------------------------------
// Extraction
// ---------------------------------------------------------------------------

// ExtractArchive safely extracts a CrewPack into destDir: it verifies the
// archive (structure, safety rules, limits, manifest and all file hashes)
// while extracting into "<destDir>.partial-<rand>", then atomically renames
// the temporary directory to destDir. If destDir exists and replace is false
// it fails with dest_exists; when replace is true the old directory is moved
// aside to "<destDir>.old-<rand>" and removed after the new tree is in place.
// On failure the temporary directory is removed. No script or executable in
// the archive is ever run.
func ExtractArchive(zipPath, destDir string, l Limits, replace bool) (*Manifest, error) {
	return extractArchive(zipPath, destDir, l, replace, false)
}

// ExtractWithManifest behaves like ExtractArchive and additionally reads the
// extracted crewpack.json and every extracted game/ file back from disk to
// re-verify that the landed tree matches the manifest byte-for-byte.
func ExtractWithManifest(zipPath, destDir string, l Limits, replace bool) (*Manifest, error) {
	return extractArchive(zipPath, destDir, l, replace, true)
}

func extractArchive(zipPath, destDir string, l Limits, replace, strict bool) (*Manifest, error) {
	l = l.WithDefaults()
	if strings.TrimSpace(destDir) == "" {
		return nil, newError(CodeInvalidArgument, "destination directory is required")
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return nil, wrapError(CodeInvalidArgument, err, "invalid destination %q: %v", destDir, err)
	}
	destExists := false
	if _, err := os.Lstat(absDest); err == nil {
		destExists = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, wrapError(CodeIO, err, "cannot inspect destination %q: %v", destDir, err)
	}
	if destExists && !replace {
		return nil, newError(CodeDestExists, "destination %q already exists (use --replace to overwrite)", absDest)
	}
	zr, err := openZip(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	scan, err := scanArchive(zr, l)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(absDest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, wrapError(CodeIO, err, "cannot create destination parent directory %q: %v", parent, err)
	}
	suffix, err := randSuffix()
	if err != nil {
		return nil, wrapError(CodeIO, err, "cannot generate temporary name: %v", err)
	}
	tempDir := absDest + ".partial-" + suffix
	if err := os.Mkdir(tempDir, 0o755); err != nil {
		return nil, wrapError(CodeIO, err, "cannot create temporary directory %q: %v", tempDir, err)
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(tempDir)
		}
	}()
	if err := extractInto(scan, tempDir); err != nil {
		return nil, err
	}
	if strict {
		if err := verifyExtractedTree(tempDir, scan.manifest); err != nil {
			return nil, err
		}
	}
	// Commit atomically.
	if destExists {
		oldSuffix, err := randSuffix()
		if err != nil {
			return nil, wrapError(CodeIO, err, "cannot generate backup name: %v", err)
		}
		oldDir := absDest + ".old-" + oldSuffix
		if err := os.Rename(absDest, oldDir); err != nil {
			return nil, wrapError(CodeIO, err, "cannot move existing destination %q aside: %v", absDest, err)
		}
		if err := os.Rename(tempDir, absDest); err != nil {
			restoreErr := os.Rename(oldDir, absDest)
			if restoreErr != nil {
				return nil, wrapError(CodeIO, err, "cannot move extracted tree into %q (%v); restoring the previous directory also failed (%v); previous directory is at %q", absDest, err, restoreErr, oldDir)
			}
			return nil, wrapError(CodeIO, err, "cannot move extracted tree into %q: %v", absDest, err)
		}
		committed = true
		_ = os.RemoveAll(oldDir)
	} else {
		if err := os.Rename(tempDir, absDest); err != nil {
			return nil, wrapError(CodeIO, err, "cannot move extracted tree into %q: %v", absDest, err)
		}
		committed = true
	}
	return scan.manifest, nil
}

func extractInto(scan *archiveScan, tempDir string) error {
	// Manifest first.
	manifestTarget := filepath.Join(tempDir, manifestEntryName)
	if err := os.WriteFile(manifestTarget, scan.manifestData, 0o644); err != nil {
		return wrapError(CodeIO, err, "cannot write %s: %v", manifestEntryName, err)
	}
	// Explicit (empty) directory entries are recreated as directories.
	sort.Strings(scan.dirs)
	for _, d := range scan.dirs {
		target, err := safeJoin(tempDir, d)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return wrapError(CodeIO, err, "cannot create directory %q: %v", d, err)
		}
	}
	// Game files in manifest order.
	for i := range scan.manifest.Files {
		fe := scan.manifest.Files[i]
		zf := scan.gameFiles[fe.Path]
		if zf == nil {
			return newError(CodeMissingFile, "manifest lists %q but the archive does not contain it", fe.Path)
		}
		target, err := safeJoin(tempDir, fe.Path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return wrapError(CodeIO, err, "cannot create directory for %q: %v", fe.Path, err)
		}
		if err := extractZipEntry(zf, target, fe); err != nil {
			return err
		}
	}
	return nil
}

// safeJoin joins an already validated slash path onto root and double checks
// that the result stays inside root.
func safeJoin(root, slashPath string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(slashPath))
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", newError(CodeUnsafePath, "path %q escapes the destination", slashPath)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", newError(CodeUnsafePath, "path %q escapes the destination", slashPath)
	}
	return target, nil
}

func extractZipEntry(zf *zip.File, target string, fe FileEntry) error {
	rc, err := zf.Open()
	if err != nil {
		return wrapError(CodeInvalidArchive, err, "cannot open entry %q: %v", fe.Path, err)
	}
	defer rc.Close()
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return wrapError(CodeIO, err, "cannot create %q: %v", fe.Path, err)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), rc)
	closeErr := f.Close()
	if copyErr != nil {
		if errors.Is(copyErr, zip.ErrChecksum) {
			return wrapError(CodeChecksumMismatch, copyErr, "entry %q: zip CRC or size check failed", fe.Path)
		}
		return wrapError(CodeInvalidArchive, copyErr, "cannot extract %q: %v", fe.Path, copyErr)
	}
	if closeErr != nil {
		return wrapError(CodeIO, closeErr, "cannot close %q: %v", fe.Path, closeErr)
	}
	if uint64(n) != zf.UncompressedSize64 {
		return newError(CodeSizeMismatch, "file %q: extracted %d bytes but header declares %d", fe.Path, n, zf.UncompressedSize64)
	}
	if n != fe.Size {
		return newError(CodeSizeMismatch, "file %q: manifest size %d does not match extracted size %d", fe.Path, fe.Size, n)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != fe.SHA256 {
		return newError(CodeChecksumMismatch, "file %q: sha256 mismatch: manifest %s, archive %s", fe.Path, fe.SHA256, sum)
	}
	return nil
}

// verifyExtractedTree re-reads the extracted tree and checks it matches the
// manifest exactly (used by ExtractWithManifest).
func verifyExtractedTree(tempDir string, m *Manifest) error {
	data, err := os.ReadFile(filepath.Join(tempDir, manifestEntryName))
	if err != nil {
		return wrapError(CodeIO, err, "cannot read extracted %s: %v", manifestEntryName, err)
	}
	onDisk, err := parseManifestJSON(data)
	if err != nil {
		return err
	}
	if len(onDisk.Files) != len(m.Files) {
		return newError(CodeInvalidArchive, "extracted manifest lists %d files, expected %d", len(onDisk.Files), len(m.Files))
	}
	gameDir := filepath.Join(tempDir, "game")
	actual := make(map[string]struct{}, len(m.Files))
	err = filepath.WalkDir(gameDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(tempDir, p)
		if err != nil {
			return err
		}
		actual[filepath.ToSlash(rel)] = struct{}{}
		return nil
	})
	if err != nil {
		return wrapError(CodeIO, err, "cannot scan extracted game/: %v", err)
	}
	if len(actual) != len(m.Files) {
		return newError(CodeInvalidArchive, "extracted tree contains %d files under game/, manifest lists %d", len(actual), len(m.Files))
	}
	for i := range m.Files {
		fe := m.Files[i]
		if _, ok := actual[fe.Path]; !ok {
			return newError(CodeMissingFile, "extracted tree is missing %q", fe.Path)
		}
		target, err := safeJoin(tempDir, fe.Path)
		if err != nil {
			return err
		}
		st, err := os.Lstat(target)
		if err != nil {
			return wrapError(CodeIO, err, "cannot stat extracted %q: %v", fe.Path, err)
		}
		if !st.Mode().IsRegular() {
			return newError(CodeUnsupportedEntry, "extracted %q is not a regular file", fe.Path)
		}
		if st.Size() != fe.Size {
			return newError(CodeSizeMismatch, "extracted %q has size %d, manifest says %d", fe.Path, st.Size(), fe.Size)
		}
		sum, err := fileSHA256(target)
		if err != nil {
			return wrapError(CodeIO, err, "cannot hash extracted %q: %v", fe.Path, err)
		}
		if sum != fe.SHA256 {
			return newError(CodeChecksumMismatch, "extracted %q sha256 %s does not match manifest %s", fe.Path, sum, fe.SHA256)
		}
	}
	if _, err := os.Stat(filepath.Join(gameDir, filepath.FromSlash(m.Launch.Executable))); err != nil {
		return newError(CodeExecutableMissing, "launch executable %q is missing from the extracted tree: %v", m.Launch.Executable, err)
	}
	return nil
}
