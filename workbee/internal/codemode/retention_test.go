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

	expiredLog := writeSpillFileForTest(t, dir, "codemode-100-1.log", old)
	expiredJSON := writeSpillFileForTest(t, dir, "codemode-300-3.json", old)
	freshLog := writeSpillFileForTest(t, dir, "codemode-200-2.log", fresh)
	freshJSON := writeSpillFileForTest(t, dir, "codemode-250-2.json", fresh)
	foreign := writeSpillFileForTest(t, dir, "notes.log", old)
	foreignJSON := writeSpillFileForTest(t, dir, "notes.json", old)
	foreignName := writeSpillFileForTest(t, dir, "codemode-400-4.txt", old)

	subdir := filepath.Join(dir, "codemode-500-5.log")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatalf("chtimes subdir: %v", err)
	}

	links := make([]string, 0, 2)
	for _, name := range []string{"codemode-600-6.log", "codemode-700-7.json"} {
		link := filepath.Join(dir, name)
		if err := os.Symlink(foreign, link); err != nil {
			continue
		}
		if err := os.Chtimes(link, old, old); err != nil {
			t.Fatalf("chtimes link %s: %v", name, err)
		}
		links = append(links, link)
	}

	removed := pruneExpiredSpillLogs(dir, now)
	if removed != 2 {
		t.Fatalf("pruneExpiredSpillLogs removed %d files, want 2", removed)
	}
	for _, gone := range []string{expiredLog, expiredJSON} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, err = %v", gone, err)
		}
	}
	kept := []string{freshLog, freshJSON, foreign, foreignJSON, foreignName, subdir}
	kept = append(kept, links...)
	for _, path := range kept {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("expected %s to exist: %v", path, err)
		}
	}
}

func TestNewExecutorPrunesExpiredSpillLogs(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-spillRetention - time.Hour)
	fresh := time.Now().Add(-time.Hour)

	expired := writeSpillFileForTest(t, dir, "codemode-1-1.log", old)
	expiredJSON := writeSpillFileForTest(t, dir, "codemode-3-3.json", old)
	kept := writeSpillFileForTest(t, dir, "codemode-2-2.log", fresh)

	if _, err := New(&fakeHost{}, Config{SpillDir: dir}); err != nil {
		t.Fatalf("New error: %v", err)
	}

	for _, gone := range []string{expired, expiredJSON} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, err = %v", gone, err)
		}
	}
	if _, err := os.Lstat(kept); err != nil {
		t.Fatalf("expected %s to exist: %v", kept, err)
	}
}
