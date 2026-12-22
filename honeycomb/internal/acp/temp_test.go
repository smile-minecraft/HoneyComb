package acp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// seedIsolationEntry creates one entry below root and stamps its modification
// time, so a sweep test never depends on the wall clock.
func seedIsolationEntry(t *testing.T, root, name string, dir bool, modTime time.Time) string {
	t.Helper()
	path := filepath.Join(root, name)
	if dir {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatalf("MkdirAll(%q) = %v", name, err)
		}
	} else {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) = %v", name, err)
		}
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("Chtimes(%q) = %v", name, err)
	}
	return path
}

// TestPrepareIsolationTempRootSweepsOnlyStaleLeftovers pins the retention rule of
// a host owned temp root: the leftover directories of a killed provider are
// removed, every entry that is still fresh or that this package did not create
// stays, and the root itself is created owner-only.
func TestPrepareIsolationTempRootSweepsOnlyStaleLeftovers(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tmp")
	now := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

	// The nested configuration is written before the directory is stamped, so the
	// directory of a killed provider really looks 25 hours old.
	stale := filepath.Join(mustTempRoot(t, root), IsolationTempPrefix+"stale")
	nested := filepath.Join(stale, "mcp-servers.json")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatalf("MkdirAll(stale) = %v", err)
	}
	if err := os.WriteFile(nested, []byte("{}"), 0o600); err != nil {
		t.Fatalf("WriteFile(nested) = %v", err)
	}
	staleAge := now.Add(-25 * time.Hour)
	if err := os.Chtimes(stale, staleAge, staleAge); err != nil {
		t.Fatalf("Chtimes(stale) = %v", err)
	}
	fresh := seedIsolationEntry(t, root, IsolationTempPrefix+"fresh", true, now.Add(-time.Hour))
	foreignDir := seedIsolationEntry(t, root, "other-cache", true, now.Add(-72*time.Hour))
	foreignFile := seedIsolationEntry(t, root, "notes.txt", false, now.Add(-72*time.Hour))
	staleFile := seedIsolationEntry(t, root, IsolationTempPrefix+"file", false, now.Add(-72*time.Hour))

	// A symlink that carries the prefix and points at a directory outside root
	// is neither followed nor removed, so the sweep can never reach its target.
	outside := seedIsolationEntry(t, t.TempDir(), "outside", true, now.Add(-72*time.Hour))
	link := filepath.Join(root, IsolationTempPrefix+"link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("Symlink() = %v", err)
	}

	if err := PrepareIsolationTempRoot(root, IsolationTempRetention, now); err != nil {
		t.Fatalf("PrepareIsolationTempRoot() = %v", err)
	}

	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the stale leftover error = %v, want ErrNotExist", err)
	}
	if _, err := os.Stat(nested); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the nested config error = %v, want ErrNotExist", err)
	}
	for _, kept := range []string{fresh, foreignDir, foreignFile, staleFile, link, outside} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("stat %q = %v, want the entry kept", filepath.Base(kept), err)
		}
	}

	// A root the host creates itself is owner-only, so no other account of the
	// machine reads the isolated MCP configuration of a provider.
	created := filepath.Join(t.TempDir(), "provided-tmp")
	if err := PrepareIsolationTempRoot(created, IsolationTempRetention, now); err != nil {
		t.Fatalf("PrepareIsolationTempRoot(created) = %v", err)
	}
	info, err := os.Stat(created)
	if err != nil {
		t.Fatalf("stat the created temp root: %v", err)
	}
	// Windows has no POSIX permission bits; the temp root is a fresh
	// directory inside the user's temp directory.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != IsolationTempRootPerm {
			t.Errorf("temp root mode = %o, want %o", perm, IsolationTempRootPerm)
		}
	}
}

// TestSweepIsolationTempReportsWhatItRemoved pins the reported count and that a
// missing root is not an error: a host may sweep before it creates its root.
func TestSweepIsolationTempReportsWhatItRemoved(t *testing.T) {
	now := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	root := mustTempRoot(t, filepath.Join(t.TempDir(), "tmp"))
	seedIsolationEntry(t, root, IsolationTempPrefix+"one", true, now.Add(-48*time.Hour))
	seedIsolationEntry(t, root, IsolationTempPrefix+"two", true, now.Add(-25*time.Hour))
	seedIsolationEntry(t, root, IsolationTempPrefix+"three", true, now.Add(-time.Minute))

	if removed := SweepIsolationTemp(root, IsolationTempRetention, now); removed != 2 {
		t.Errorf("SweepIsolationTemp() = %d, want the two stale leftovers", removed)
	}
	if removed := SweepIsolationTemp(filepath.Join(t.TempDir(), "missing"), IsolationTempRetention, now); removed != 0 {
		t.Errorf("SweepIsolationTemp(missing root) = %d, want 0", removed)
	}
}

// TestPrepareIsolationTempRootReportsAnUnusableRoot pins that a root the host
// cannot create is reported, so the host stops instead of isolating into
// os.TempDir() behind the operator's back.
func TestPrepareIsolationTempRootReportsAnUnusableRoot(t *testing.T) {
	base := t.TempDir()
	blocked := filepath.Join(base, "tmp")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile() = %v", err)
	}
	if err := PrepareIsolationTempRoot(blocked, IsolationTempRetention, time.Now()); err == nil {
		t.Fatal("PrepareIsolationTempRoot() = nil, want an error for a root that is not a directory")
	}
}

// mustTempRoot creates a directory and returns it, so a test can seed entries
// before the host owns the root.
func mustTempRoot(t *testing.T, root string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) = %v", root, err)
	}
	return root
}
