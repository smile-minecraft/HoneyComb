package sandbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeSpillLog creates a regular file inside dir and stamps it with mtime.
func writeSpillLog(t *testing.T, dir, name string, mtime time.Time) string {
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

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func mustBeGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, err = %v", path, err)
	}
}

func TestPruneExpiredSpillLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-spillRetention - time.Hour)
	fresh := now.Add(-time.Hour)

	expiredStdout := writeSpillLog(t, dir, "workbee-stdout-100.log", old)
	expiredStderr := writeSpillLog(t, dir, "workbee-stderr-200.log", old)
	freshStdout := writeSpillLog(t, dir, "workbee-stdout-300.log", fresh)
	foreignName := writeSpillLog(t, dir, "notes.txt", old)
	foreignExt := writeSpillLog(t, dir, "workbee-stdout-400.txt", old)
	childTemp := writeSpillLog(t, dir, "child-temp-500.log", old)

	subdir := filepath.Join(dir, "workbee-stdout-600.log")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatalf("chtimes subdir: %v", err)
	}

	link := filepath.Join(dir, "workbee-stderr-700.log")
	linked := false
	if err := os.Symlink(foreignName, link); err == nil {
		linked = true
		if err := os.Chtimes(link, old, old); err != nil {
			t.Fatalf("chtimes link: %v", err)
		}
	}

	removed := pruneExpiredSpillLogs(dir, now)
	if removed != 2 {
		t.Fatalf("pruneExpiredSpillLogs removed %d files, want 2", removed)
	}
	mustBeGone(t, expiredStdout)
	mustBeGone(t, expiredStderr)
	for _, kept := range []string{freshStdout, foreignName, foreignExt, childTemp, subdir} {
		mustExist(t, kept)
	}
	if linked {
		mustExist(t, link)
	}
}

func TestNewRunnerPrunesExpiredSpillLogs(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()
	old := time.Now().Add(-spillRetention - time.Hour)
	fresh := time.Now().Add(-time.Hour)

	expired := writeSpillLog(t, spill, "workbee-stdout-1.log", old)
	kept := writeSpillLog(t, spill, "workbee-stderr-2.log", fresh)

	if _, err := NewRunner(Config{Policy: Policy{
		Role:         RoleWorker,
		WorktreeRoot: root,
		SpillDir:     spill,
	}}); err != nil {
		t.Fatalf("NewRunner error: %v", err)
	}

	mustBeGone(t, expired)
	mustExist(t, kept)
}
