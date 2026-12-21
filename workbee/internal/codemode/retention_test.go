package codemode

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeSpillFileForTest creates a regular file inside dir and stamps it with mtime.
func writeSpillFileForTest(t *testing.T, dir, name string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("spill"), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", name, err)
	}
	return path
}

func TestPruneExpiredSpillLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-spillRetention - time.Hour)
	fresh := now.Add(-time.Hour)

	expired := writeSpillFileForTest(t, dir, "codemode-100-1.log", old)
	freshLog := writeSpillFileForTest(t, dir, "codemode-200-2.log", fresh)
	jsonSpill := writeSpillFileForTest(t, dir, "codemode-300-3.json", old)
	foreign := writeSpillFileForTest(t, dir, "notes.log", old)
	foreignName := writeSpillFileForTest(t, dir, "codemode-400-4.txt", old)

	subdir := filepath.Join(dir, "codemode-500-5.log")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatalf("chtimes subdir: %v", err)
	}

	link := filepath.Join(dir, "codemode-600-6.log")
	linked := false
	if err := os.Symlink(foreign, link); err == nil {
		linked = true
		if err := os.Chtimes(link, old, old); err != nil {
			t.Fatalf("chtimes link: %v", err)
		}
	}

	removed := pruneExpiredSpillLogs(dir, now)
	if removed != 1 {
		t.Fatalf("pruneExpiredSpillLogs removed %d files, want 1", removed)
	}
	if _, err := os.Lstat(expired); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, err = %v", expired, err)
	}
	for _, kept := range []string{freshLog, jsonSpill, foreign, foreignName, subdir} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("expected %s to exist: %v", kept, err)
		}
	}
	if linked {
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("expected symlink %s to exist: %v", link, err)
		}
	}
}

func TestNewExecutorPrunesExpiredSpillLogs(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-spillRetention - time.Hour)
	fresh := time.Now().Add(-time.Hour)

	expired := writeSpillFileForTest(t, dir, "codemode-1-1.log", old)
	kept := writeSpillFileForTest(t, dir, "codemode-2-2.log", fresh)

	if _, err := New(&fakeHost{}, Config{SpillDir: dir}); err != nil {
		t.Fatalf("New error: %v", err)
	}

	if _, err := os.Lstat(expired); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, err = %v", expired, err)
	}
	if _, err := os.Lstat(kept); err != nil {
		t.Fatalf("expected %s to exist: %v", kept, err)
	}
}
