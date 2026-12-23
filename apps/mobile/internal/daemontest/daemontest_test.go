package daemontest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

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

	touchBinary(filepath.Join(dir, "honeycombd"))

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
