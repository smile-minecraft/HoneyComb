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

func TestEveryCheckoutHasItsOwnBinary(t *testing.T) {
	shared := t.TempDir()
	one, two := workspaceDir(shared, "/a/go.work"), workspaceDir(shared, "/b/go.work")
	if one == two || one != workspaceDir(shared, "/a/go.work") {
		t.Fatalf("directories %s and %s", one, two)
	}
	for _, dir := range []string{one, two} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	age(t, one, unusedAge+time.Hour)
	removeUnusedWorkspaces(shared)
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Errorf("the unused directory still exists: %v", err)
	}
	if _, err := os.Stat(two); err != nil {
		t.Errorf("the directory in use is gone: %v", err)
	}
}

func TestUnusedWorkspacesAreSweptAndTheSharedDirDated(t *testing.T) {
	shared := t.TempDir()
	old := filepath.Join(shared, "aaaa1111bbbb")
	used := filepath.Join(shared, "cccc2222dddd")
	for _, dir := range []string{old, used} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	age(t, old, unusedAge+time.Hour)
	age(t, used, unusedAge-time.Hour)
	age(t, shared, unusedAge+time.Hour)

	removeUnusedWorkspaces(shared)

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the directory unused for more than %s still exists: %v", unusedAge, err)
	}
	if _, err := os.Stat(used); err != nil {
		t.Errorf("the directory used within %s is gone: %v", unusedAge, err)
	}
	info, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s: %v", shared, err)
	}
	if time.Since(info.ModTime()) > time.Minute {
		t.Errorf("the shared directory is dated %s, want the time of the sweep", info.ModTime())
	}
}

func TestTouchBinaryDatesTheDirectoriesAbove(t *testing.T) {
	shared := t.TempDir()
	dir := filepath.Join(shared, "eeee3333ffff")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	age(t, dir, unusedAge+time.Hour)
	age(t, shared, unusedAge+time.Hour)

	touchBinary(filepath.Join(dir, binaryName))

	for _, path := range []string{dir, shared} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if time.Since(info.ModTime()) > time.Minute {
			t.Errorf("%s is dated %s, want the time of the use", path, info.ModTime())
		}
	}
}

// age moves the times of dir back by the given duration.
func age(t *testing.T, dir string, by time.Duration) {
	t.Helper()
	stamp := time.Now().Add(-by)
	if err := os.Chtimes(dir, stamp, stamp); err != nil {
		t.Fatalf("age %s: %v", dir, err)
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
