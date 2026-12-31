package storagegov

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotateLogFileKeepsGenerations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write log: %v", err)
		}
	}
	write(strings.Repeat("a", 2048))
	rotated, err := RotateLogFile(path, 1024, 2)
	if err != nil || !rotated {
		t.Fatalf("RotateLogFile() = %v, %v; want a rotation", rotated, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the oversized log must be renamed away: %v", err)
	}
	for round := 0; round < 3; round++ {
		write(strings.Repeat("b", 2048))
		rotated, err := RotateLogFile(path, 1024, 2)
		if err != nil || !rotated {
			t.Fatalf("round %d: RotateLogFile() = %v, %v; want a rotation", round, rotated, err)
		}
	}
	generations := LogGenerations(path)
	if len(generations) != 2 {
		t.Fatalf("generations = %v, want exactly 2 kept", generations)
	}
	small := filepath.Join(dir, "small.log")
	if err := os.WriteFile(small, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotated, err = RotateLogFile(small, 1024, 2)
	if err != nil || rotated {
		t.Fatalf("a small log must not rotate: %v, %v", rotated, err)
	}
}

func TestPruneFilesRemovesAgedAndOldestFiles(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	aged := filepath.Join(root, "old.txt")
	fresh := filepath.Join(root, "fresh.txt")
	writeFileAt(t, aged, strings.Repeat("x", 32), now.Add(-48*time.Hour))
	writeFileAt(t, fresh, strings.Repeat("y", 32), now.Add(-time.Hour))
	freed, err := PruneFiles(root, now, 24*time.Hour, 1024)
	if err != nil {
		t.Fatalf("PruneFiles() = %v", err)
	}
	if freed != 32 {
		t.Fatalf("PruneFiles freed %d bytes, want 32", freed)
	}
	if _, err := os.Stat(aged); !os.IsNotExist(err) {
		t.Fatalf("aged file must be removed: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh file must be kept: %v", err)
	}
	if _, err := PruneFiles(filepath.Join(root, "missing"), now, time.Hour, 1024); err != nil {
		t.Fatalf("PruneFiles() on a missing root = %v", err)
	}
}

func TestPruneStaleDirsKeepsActiveConnectorBackups(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	active := filepath.Join(root, "connector-a")
	stale := filepath.Join(root, "connector-b")
	freshDir := filepath.Join(root, "connector-c")
	writeFileAt(t, filepath.Join(active, "backup.bin"), "a", now.Add(-90*24*time.Hour))
	writeFileAt(t, filepath.Join(stale, "backup.bin"), "bbbb", now.Add(-90*24*time.Hour))
	writeFileAt(t, filepath.Join(freshDir, "backup.bin"), "cc", now.Add(-time.Hour))
	for _, dir := range []string{active, stale, freshDir} {
		if err := os.Chtimes(dir, now.Add(-90*24*time.Hour), now.Add(-90*24*time.Hour)); err != nil {
			t.Fatalf("chtimes %s: %v", dir, err)
		}
	}
	if err := os.Chtimes(freshDir, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	freed, err := PruneStaleDirs(root, map[string]bool{"connector-a": true}, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("PruneStaleDirs() = %v", err)
	}
	if freed != 4 {
		t.Fatalf("PruneStaleDirs freed %d bytes, want 4", freed)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("the active connector backup must be kept: %v", err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("a fresh backup must be kept: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the stale backup must be removed: %v", err)
	}
}
