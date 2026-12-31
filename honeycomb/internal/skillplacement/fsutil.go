package skillplacement

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Staging and trash directories are named after the skill they belong to so a
// crash sweep can recognise them without a journal, and they are recognisable
// because the suffix is exactly the random hex this package generates.
const (
	stageMarker = ".hc-stage-"
	trashMarker = ".hc-trash-"
	suffixLen   = 12
)

// randomSuffix returns the random hex tail of a staging or trash directory.
func randomSuffix() string {
	buf := make([]byte, suffixLen/2)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is not a reason to stop placing skills; fall back
		// to a value that is still unique per call site.
		return hex.EncodeToString([]byte(fmt.Sprintf("%06d", os.Getpid())))[:suffixLen]
	}
	return hex.EncodeToString(buf)
}

// isScratchName reports whether a directory entry is a staging or trash
// directory this package created.
func isScratchName(name string) bool {
	for _, marker := range []string{stageMarker, trashMarker} {
		index := strings.Index(name, marker)
		if index < 0 {
			continue
		}
		suffix := name[index+len(marker):]
		if len(suffix) != suffixLen {
			return false
		}
		for i := 0; i < len(suffix); i++ {
			ch := suffix[i]
			if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
				return false
			}
		}
		return index > 0
	}
	return false
}

// copyTree copies a package directory, reproducing every regular file and its
// permission bits exactly so the copy digest equals the canonical digest. It
// leaves out exactly what PackageDigest leaves out, through the one rule both
// follow, so a copy can never hold less than the digest measured nor fail on an
// entry the digest never looked at. Every entry left out is reported as a
// warning.
func copyTree(src, dst string) ([]string, error) {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return nil, fmt.Errorf("skillplacement: create staging directory: %w", err)
	}
	srcAbs, absErr := filepath.Abs(src)
	if absErr != nil {
		return nil, fmt.Errorf("skillplacement: resolve %s: %w", src, absErr)
	}
	type dirMode struct {
		path string
		mode os.FileMode
	}
	dirs := make([]dirMode, 0, 4)
	warnings := make([]string, 0, 2)
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == src {
			return nil
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		out := filepath.Join(dst, rel)
		if skip, skipSubtree, reason := packageEntrySkip(srcAbs, path, entry); skip {
			warnings = append(warnings, fmt.Sprintf("%s: %s, the copy leaves it out", filepath.ToSlash(rel), reason))
			if skipSubtree {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if mkErr := os.MkdirAll(out, 0o755); mkErr != nil {
				return mkErr
			}
			info, infoErr := entry.Info()
			if infoErr != nil {
				return infoErr
			}
			dirs = append(dirs, dirMode{path: out, mode: info.Mode().Perm()})
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Size() > MaxFileBytes {
			return fmt.Errorf("%w: %s", ErrFileTooLarge, filepath.ToSlash(rel))
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if len(data) > MaxFileBytes {
			return fmt.Errorf("%w: %s", ErrFileTooLarge, filepath.ToSlash(rel))
		}
		if writeErr := os.WriteFile(out, data, 0o600); writeErr != nil {
			return writeErr
		}
		// WriteFile applies the process umask, so the mode is restored
		// explicitly; otherwise the copy digest would differ from the
		// canonical digest on any machine with a restrictive umask.
		if chmodErr := os.Chmod(out, info.Mode().Perm()); chmodErr != nil {
			return chmodErr
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Directory modes are applied deepest first so a read-only directory never
	// blocks the chmod of one of its children.
	for i := len(dirs) - 1; i >= 0; i-- {
		if chmodErr := os.Chmod(dirs[i].path, dirs[i].mode); chmodErr != nil {
			return nil, chmodErr
		}
	}
	return warnings, nil
}

// removeAllForce removes a path that this package owns. Links are removed
// without touching what they point at, and read-only content is made writable
// first so a protected canonical copy can still be cleaned up.
func removeAllForce(path string) error {
	if _, isLink := readAlias(path); isLink {
		return os.Remove(path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		if makeErr := makeWritableTree(path); makeErr != nil {
			return makeErr
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return removeErr
		}
		return nil
	}
	if makeErr := makeWritableTree(path); makeErr != nil {
		return makeErr
	}
	if removeErr := os.RemoveAll(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
		return removeErr
	}
	return nil
}

// sweepStaging removes staging and trash directories left behind by an
// interrupted run and returns the paths it removed.
func sweepStaging(targetDir string) ([]string, error) {
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("skillplacement: scan %s: %w", targetDir, err)
	}
	removed := make([]string, 0, 4)
	for _, entry := range entries {
		if !isScratchName(entry.Name()) {
			continue
		}
		full := filepath.Join(targetDir, entry.Name())
		if removeErr := removeAllForce(full); removeErr != nil {
			return removed, fmt.Errorf("skillplacement: remove stale %s: %w", full, removeErr)
		}
		removed = append(removed, full)
	}
	return removed, nil
}

// samePath compares two paths the way the host filesystem does.
func samePath(a, b string) bool {
	return samePathFold(filepath.Clean(a), filepath.Clean(b))
}
