package skillplacement

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStoreListsPackagesInNameOrder(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "beta", map[string]string{"SKILL.md": "beta\n"})
	writePackage(t, root, "alpha", map[string]string{"SKILL.md": "alpha\n"})
	writePackage(t, root, ".hidden", map[string]string{"SKILL.md": "hidden\n"})
	writePackage(t, root, "node_modules", map[string]string{"SKILL.md": "dep\n"})
	if err := os.WriteFile(filepath.Join(root, "loose.md"), []byte("loose\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relaxTree(t, root) })

	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	packages, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(packages) != 2 {
		t.Fatalf("packages = %d, want 2", len(packages))
	}
	if packages[0].Name != "alpha" || packages[1].Name != "beta" {
		t.Fatalf("packages = %v, want alpha then beta", []string{packages[0].Name, packages[1].Name})
	}
	for _, pkg := range packages {
		if !strings.HasPrefix(pkg.Digest, "sha256:") {
			t.Fatalf("package %s digest = %q", pkg.Name, pkg.Digest)
		}
		if pkg.Files != 1 {
			t.Fatalf("package %s files = %d, want 1", pkg.Name, pkg.Files)
		}
	}
}

func TestStoreListOnMissingRootIsEmpty(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	packages, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(packages) != 0 {
		t.Fatalf("packages = %d, want 0", len(packages))
	}
}

func TestStoreResolveRejectsBadNames(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "alpha", map[string]string{"SKILL.md": "alpha\n"})
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for _, name := range []string{"", "..", "../alpha", ".hidden", "a/b", "with space"} {
		if _, err := store.Resolve(name); !errors.Is(err, ErrSkillName) {
			t.Fatalf("Resolve(%q) error = %v, want %v", name, err, ErrSkillName)
		}
	}
	if _, err := store.Resolve("ghost"); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("Resolve(ghost) error = %v, want %v", err, ErrSkillNotFound)
	}
}

func TestStoreProtectPackageMakesItReadOnly(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "alpha", map[string]string{
		"SKILL.md":     "alpha\n",
		"notes/one.md": "note\n",
	})
	t.Cleanup(func() { relaxTree(t, root) })

	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.ProtectPackage("alpha"); err != nil {
		t.Fatalf("ProtectPackage: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("SKILL.md mode = %v, want read-only", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Join(dir, "notes"))
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm()&0o222 != 0 {
			t.Fatalf("notes mode = %v, want read-only", dirInfo.Mode().Perm())
		}
	}
	if err := store.ReleasePackage("alpha"); err != nil {
		t.Fatalf("ReleasePackage: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("updated\n"), 0o644); err != nil {
		t.Fatalf("released package is still not writable: %v", err)
	}
}

func TestReadOnlySourceIsNeverModified(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "alpha", map[string]string{"SKILL.md": "alpha\n"})
	t.Cleanup(func() { relaxTree(t, root) })

	store, err := NewReadOnlySource(root)
	if err != nil {
		t.Fatalf("NewReadOnlySource: %v", err)
	}
	if store.Managed() {
		t.Fatal("a read-only source must not be reported as managed")
	}
	if err := store.ProtectPackage("alpha"); err != nil {
		t.Fatalf("ProtectPackage on a read-only source: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Fatal("a read-only source must keep its permissions")
		}
	}
}
