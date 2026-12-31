package skillplacement

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Digest is the stable fingerprint of one skill package.
type Digest struct {
	// Sum is the digest rendered as "sha256:<hex>".
	Sum string
	// Files is the number of regular files that entered the digest.
	Files int
	// Bytes is the total size of those files.
	Bytes int64
	// Skipped lists entries that were deliberately left out, with the reason.
	Skipped []string
}

// PackageDigest computes the digest of a skill package directory. The digest
// covers every regular file below root, in sorted relative path order, together
// with its permission bits and its content. Sorting makes the value stable
// across platforms and filesystems that return directory entries in a different
// order.
//
// A tree that breaks a scan limit fails the whole call: a digest that silently
// covered only part of a package would not be worth storing.
func PackageDigest(root string) (Digest, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return Digest{}, fmt.Errorf("skillplacement: resolve package root: %w", err)
	}
	info, err := os.Stat(rootAbs)
	if err != nil {
		return Digest{}, fmt.Errorf("skillplacement: stat package root: %w", err)
	}
	if !info.IsDir() {
		return Digest{}, fmt.Errorf("skillplacement: %s is not a directory", rootAbs)
	}

	var (
		skipped []string
		paths   []string
		entries int
	)
	walkErr := filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == rootAbs {
			return nil
		}
		entries++
		if entries > MaxScanEntries {
			return fmt.Errorf("%w: %s holds more than %d entries", ErrScanLimit, rootAbs, MaxScanEntries)
		}
		rel, relErr := filepath.Rel(rootAbs, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		depth := strings.Count(rel, "/") + 1
		if skip, skipSubtree, reason := packageEntrySkip(rootAbs, path, entry); skip {
			skipped = append(skipped, rel+": "+reason)
			if skipSubtree {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if depth >= MaxScanDepth {
				return fmt.Errorf("%w: %s nests deeper than %d levels", ErrScanDepth, rel, MaxScanDepth)
			}
			return nil
		}
		if depth > MaxScanDepth {
			return fmt.Errorf("%w: %s nests deeper than %d levels", ErrScanDepth, rel, MaxScanDepth)
		}
		paths = append(paths, rel)
		return nil
	})
	if walkErr != nil {
		return Digest{}, walkErr
	}

	sort.Strings(paths)
	hash := sha256.New()
	fmt.Fprintf(hash, "skillplacement/package/v1\x00%d\x00", len(paths))
	digest := Digest{Files: len(paths), Skipped: skipped}
	for _, rel := range paths {
		full := filepath.Join(rootAbs, filepath.FromSlash(rel))
		entryInfo, statErr := os.Lstat(full)
		if statErr != nil {
			return Digest{}, fmt.Errorf("skillplacement: stat %s: %w", rel, statErr)
		}
		if !entryInfo.Mode().IsRegular() {
			// The tree changed between the walk and the read.
			digest.Files--
			digest.Skipped = append(digest.Skipped, rel+": no longer a regular file")
			continue
		}
		if entryInfo.Size() > MaxFileBytes {
			return Digest{}, fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, rel, MaxFileBytes)
		}
		data, readErr := os.ReadFile(full)
		if readErr != nil {
			return Digest{}, fmt.Errorf("skillplacement: read %s: %w", rel, readErr)
		}
		if len(data) > MaxFileBytes {
			return Digest{}, fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, rel, MaxFileBytes)
		}
		fmt.Fprintf(hash, "file\x00%s\x00%04o\x00%d\x00", rel, entryInfo.Mode().Perm(), len(data))
		hash.Write(data)
		hash.Write([]byte{0})
		digest.Bytes += int64(len(data))
	}
	digest.Sum = "sha256:" + hex.EncodeToString(hash.Sum(nil))
	return digest, nil
}

// packageEntrySkip reports whether a directory entry is left out of a skill
// package. It is the one rule a digest and a copy both follow, so a copy always
// reproduces exactly what the digest measured: a link is never part of a package
// and neither is a dependency tree or a dot directory. skipSubtree reports that
// everything below the entry is left out as well.
func packageEntrySkip(root, path string, entry fs.DirEntry) (skip, skipSubtree bool, reason string) {
	if entry.Type()&os.ModeSymlink != 0 {
		if escapesRoot(root, path) {
			return true, false, "link escapes the package root"
		}
		return true, false, "links are not part of a package"
	}
	if entry.IsDir() {
		if skipDirectoryName(entry.Name()) {
			return true, true, "skipped directory"
		}
		return false, false, ""
	}
	if !entry.Type().IsRegular() {
		return true, false, "not a regular file"
	}
	return false, false, ""
}

// escapesRoot reports whether a link leaves the tree it lives in. A link that
// cannot be resolved at all is treated as escaping, so a dangling link is never
// followed.
func escapesRoot(root, path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	return !withinRoot(root, resolved)
}

// withinRoot reports whether path sits strictly inside root.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}
