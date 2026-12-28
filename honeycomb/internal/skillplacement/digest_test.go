package skillplacement

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writePackage creates a skill package under root and returns its directory.
func writePackage(t *testing.T, root, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create package %s: %v", name, err)
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("create %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return dir
}

// relaxTree restores write permission so a hardened tree can be removed by the
// test cleanup.
func relaxTree(t *testing.T, root string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			_ = os.Chmod(path, 0o755)
			return nil
		}
		_ = os.Chmod(path, 0o644)
		return nil
	})
}

func TestPackageDigestIsStableAndSensitive(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "alpha", map[string]string{
		"SKILL.md":     "---\nname: alpha\n---\nbody\n",
		"notes/one.md": "notes\n",
	})
	t.Cleanup(func() { relaxTree(t, root) })

	first, err := PackageDigest(dir)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	second, err := PackageDigest(dir)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if first.Sum != second.Sum {
		t.Fatalf("digest is not stable: %s != %s", first.Sum, second.Sum)
	}
	if !strings.HasPrefix(first.Sum, "sha256:") {
		t.Fatalf("digest %q is not a sha256 value", first.Sum)
	}
	if first.Files != 2 {
		t.Fatalf("files = %d, want 2", first.Files)
	}

	// Content changes the digest.
	if err := os.WriteFile(filepath.Join(dir, "notes", "one.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited, err := PackageDigest(dir)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if edited.Sum == first.Sum {
		t.Fatal("editing a file did not change the digest")
	}

	// Permission bits change the digest too (0o444 toggles the read-only bit on
	// Windows as well as POSIX mode bits on Unix).
	onePath := filepath.Join(dir, "notes", "one.md")
	if err := os.Chmod(onePath, 0o444); err != nil {
		t.Fatal(err)
	}
	permed, err := PackageDigest(dir)
	if chmodErr := os.Chmod(onePath, 0o644); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if permed.Sum == edited.Sum {
		t.Fatal("changing a file mode did not change the digest")
	}

	// A new file changes the digest.
	if err := os.WriteFile(filepath.Join(dir, "extra.md"), []byte("extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extended, err := PackageDigest(dir)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if extended.Sum == permed.Sum {
		t.Fatal("adding a file did not change the digest")
	}
}

func TestPackageDigestRejectsDeepTree(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "deep")
	path := deep
	for level := 1; level <= MaxScanDepth+1; level++ {
		path = filepath.Join(path, fmt.Sprintf("level%d", level))
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("deep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PackageDigest(deep); !errors.Is(err, ErrScanDepth) {
		t.Fatalf("PackageDigest error = %v, want %v", err, ErrScanDepth)
	}
}

func TestPackageDigestRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "big", map[string]string{})
	payload := make([]byte, MaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PackageDigest(dir); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("PackageDigest error = %v, want %v", err, ErrFileTooLarge)
	}
}

func TestPackageDigestRejectsTooManyEntries(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "crowded", map[string]string{})
	for i := 0; i <= MaxScanEntries; i++ {
		name := filepath.Join(dir, fmt.Sprintf("f%05d.txt", i))
		file, err := os.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if err := file.Close(); err != nil {
			t.Fatalf("close %s: %v", name, err)
		}
	}
	if _, err := PackageDigest(dir); !errors.Is(err, ErrScanLimit) {
		t.Fatalf("PackageDigest error = %v, want %v", err, ErrScanLimit)
	}
}

func TestPackageDigestSkipsLinks(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "linked", map[string]string{"SKILL.md": "body\n"})
	outside := writePackage(t, root, "outside", map[string]string{"secret.md": "secret\n"})
	if runtime.GOOS == "windows" {
		// The digest only ever sees real files; on Windows the link check is
		// exercised through the junction path instead.
		digest, err := PackageDigest(dir)
		if err != nil {
			t.Fatalf("PackageDigest: %v", err)
		}
		if digest.Files != 1 {
			t.Fatalf("files = %d, want 1", digest.Files)
		}
		return
	}
	if err := os.Symlink(filepath.Join(dir, "SKILL.md"), filepath.Join(dir, "inside.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	digest, err := PackageDigest(dir)
	if err != nil {
		t.Fatalf("PackageDigest: %v", err)
	}
	if digest.Files != 1 {
		t.Fatalf("files = %d, want 1: links must never enter the digest", digest.Files)
	}
	joined := strings.Join(digest.Skipped, "|")
	if !strings.Contains(joined, "inside.md") {
		t.Fatalf("skipped = %v, want the inner link reported", digest.Skipped)
	}
	if !strings.Contains(joined, "escape") || !strings.Contains(joined, "escapes") {
		t.Fatalf("skipped = %v, want the escaping link reported", digest.Skipped)
	}
}
