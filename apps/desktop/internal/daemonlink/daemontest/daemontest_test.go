package daemontest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoveStaleTempsKeepsFreshAndInstalled(t *testing.T) {
	dir := t.TempDir()
	old := writeTemp(t, dir, "honeycombd-old.tmp", 2*time.Hour)
	fresh := writeTemp(t, dir, "honeycombd-fresh.tmp", 0)
	installed := writeTemp(t, dir, "honeycombd", 2*time.Hour)

	removeStaleTemps(dir)

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("stale temp file %s still exists: %v", old, err)
	}
	for _, keep := range []string{fresh, installed} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("%s should have been kept: %v", keep, err)
		}
	}
}

func TestReserveBuildPathIsUniqueAndInDir(t *testing.T) {
	dir := t.TempDir()
	first, err := reserveBuildPath(dir)
	if err != nil {
		t.Fatalf("reserve first path: %v", err)
	}
	second, err := reserveBuildPath(dir)
	if err != nil {
		t.Fatalf("reserve second path: %v", err)
	}
	if first == second {
		t.Fatalf("both builds reserved the same path %s", first)
	}
	for _, path := range []string{first, second} {
		if filepath.Dir(path) != dir {
			t.Errorf("%s is not in %s", path, dir)
		}
		name := filepath.Base(path)
		if !strings.HasPrefix(name, binaryName+"-") || !strings.HasSuffix(name, ".tmp") {
			t.Errorf("%s is not a honeycombd temp file", name)
		}
	}
	removeTemp(first)
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("removeTemp left %s behind: %v", first, err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Errorf("removeTemp touched the other build file %s: %v", second, err)
	}
}

func writeTemp(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if age > 0 {
		stamp := time.Now().Add(-age)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatalf("age %s: %v", path, err)
		}
	}
	return path
}
