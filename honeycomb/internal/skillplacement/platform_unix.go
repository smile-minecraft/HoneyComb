//go:build !windows

package skillplacement

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// createAlias links dest to target with a symbolic link that stores a relative
// path, so the link keeps resolving when the whole tree is moved or the data
// directory is reached through a different mount point.
func createAlias(dest, target string) error {
	rel, err := filepath.Rel(filepath.Dir(dest), target)
	if err != nil {
		return fmt.Errorf("skillplacement: resolve relative link target: %w", err)
	}
	if err := os.Symlink(rel, dest); err != nil {
		return fmt.Errorf("skillplacement: symlink %s: %w", dest, err)
	}
	return nil
}

// readAlias reports where a link points, resolved against the link's own
// directory.
func readAlias(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	target, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), true
}

// samePathFold compares two cleaned paths the way the host filesystem does.
func samePathFold(a, b string) bool {
	return a == b
}

// makeWritableTree clears read-only bits so a protected tree can be removed.
func makeWritableTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return os.Chmod(path, 0o755)
		}
		if entry.Type().IsRegular() {
			return os.Chmod(path, 0o644)
		}
		return nil
	})
}

// protectTree marks a canonical package read-only, so an isolated agent that
// reaches the store through a link cannot edit the master copy. Directories are
// hardened last, deepest first, so their children can still be chmodded.
func protectTree(root string) error {
	dirs := make([]string, 0, 8)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		return os.Chmod(path, 0o444)
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0o555); err != nil {
			return err
		}
	}
	return nil
}

// releaseTree gives a hardened package its write bits back so it can be
// updated. Directories are released first, parents before children.
func releaseTree(root string) error {
	if err := os.Chmod(root, 0o755); err != nil {
		return err
	}
	dirs := make([]string, 0, 8)
	files := make([]string, 0, 16)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			if path != root {
				dirs = append(dirs, path)
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := os.Chmod(dir, 0o755); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := os.Chmod(file, 0o644); err != nil {
			return err
		}
	}
	return nil
}
