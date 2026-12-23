// Package sandboxtest provides filesystem probes that lifecycle tests of the
// packages owning a sandbox runner use to observe the tool cache the runner
// holds, without reaching into the sandbox package internals.
package sandboxtest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

const (
	toolCacheLocksDirName = ".locks"
	toolCacheTmpAliasName = ".tmp-alias"
)

// lockProbeSupported reports whether LockHeld can observe held locks on this
// platform.
func lockProbeSupported() bool {
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
		return true
	}
	return false
}

// AssertReleased fails t when a recorded /tmp TMPDIR alias still exists or a
// tool cache lock below cacheRoot can no longer be taken exclusively, which
// proves a runner did not release the cache it owned.
func AssertReleased(t *testing.T, cacheRoot string, aliases []string) {
	t.Helper()
	if runtime.GOOS == "darwin" && len(aliases) == 0 {
		t.Fatal("no tmp alias was recorded for the run")
	}
	for _, alias := range aliases {
		if _, err := os.Lstat(alias); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("tmp alias %q still exists after the run: %v", alias, err)
		}
	}
	if !lockProbeSupported() {
		return
	}
	locks, err := LockFiles(cacheRoot)
	if err != nil {
		t.Fatalf("list tool cache locks: %v", err)
	}
	if len(locks) == 0 {
		t.Fatalf("no tool cache lock files below %q", cacheRoot)
	}
	for _, lock := range locks {
		held, err := LockHeld(lock)
		if err != nil {
			t.Fatalf("probe tool cache lock %q: %v", lock, err)
		}
		if held {
			t.Errorf("tool cache lock %q is still held after the run", lock)
		}
	}
}

// AssertHeld fails t when a recorded /tmp TMPDIR alias was removed or no tool
// cache lock below cacheRoot is still held, which proves a runner released a
// cache another runner still shares.
func AssertHeld(t *testing.T, cacheRoot string, aliases []string) {
	t.Helper()
	if runtime.GOOS == "darwin" && len(aliases) == 0 {
		t.Fatal("no tmp alias was recorded for the run")
	}
	for _, alias := range aliases {
		if _, err := os.Lstat(alias); err != nil {
			t.Errorf("tmp alias %q was removed while the cache is still in use: %v", alias, err)
		}
	}
	if !lockProbeSupported() {
		return
	}
	locks, err := LockFiles(cacheRoot)
	if err != nil {
		t.Fatalf("list tool cache locks: %v", err)
	}
	if len(locks) == 0 {
		t.Fatalf("no tool cache lock files below %q", cacheRoot)
	}
	held := false
	for _, lock := range locks {
		isHeld, err := LockHeld(lock)
		if err != nil {
			t.Fatalf("probe tool cache lock %q: %v", lock, err)
		}
		if isHeld {
			held = true
		}
	}
	if !held {
		t.Errorf("no tool cache lock below %q is held while a runner is still active", cacheRoot)
	}
}

// TmpAliases returns the short TMPDIR links recorded by the per-project tool
// caches directly below cacheRoot.
func TmpAliases(cacheRoot string) ([]string, error) {
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return nil, err
	}
	var aliases []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cacheRoot, name, toolCacheTmpAliasName))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if alias := strings.TrimSpace(string(data)); alias != "" {
			aliases = append(aliases, alias)
		}
	}
	sort.Strings(aliases)
	return aliases, nil
}

// LockFiles returns the tool cache lock files below cacheRoot.
func LockFiles(cacheRoot string) ([]string, error) {
	dir := filepath.Join(cacheRoot, toolCacheLocksDirName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var locks []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".lock") {
			continue
		}
		locks = append(locks, filepath.Join(dir, name))
	}
	sort.Strings(locks)
	return locks, nil
}
