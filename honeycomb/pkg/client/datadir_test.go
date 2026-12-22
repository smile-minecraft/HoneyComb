package client

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// link creates a symbolic link, which Windows allows only some accounts.
func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

func TestMakeDataDirCreatesAndKeepsAFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	for range 2 {
		if err := MakeDataDir(dir); err != nil {
			t.Fatalf("MakeDataDir = %v", err)
		}
	}
	linked := filepath.Join(t.TempDir(), "linked")
	link(t, dir, linked)
	for _, path := range []string{linked, filepath.Join(linked, "below")} {
		if err := MakeDataDir(path); err != nil {
			t.Errorf("MakeDataDir(%s) = %v, want a link that leads somewhere to work", path, err)
		}
	}
}

// TestMakeDataDirNamesABrokenLink covers a data directory on a drive that is
// not connected: the error names the link and what is missing, and nothing is
// created in its place.
func TestMakeDataDirNamesABrokenLink(t *testing.T) {
	root := t.TempDir()
	drive := filepath.Join(root, "drive")
	missing := filepath.Join(drive, "data")
	linked := filepath.Join(root, "linked")
	link(t, missing, linked)
	second := filepath.Join(root, "second")
	link(t, linked, second)
	relative := filepath.Join(root, "relative")
	link(t, filepath.Join("drive", "data"), relative)
	expectBrokenLink(t, linked, linked, missing)
	expectBrokenLink(t, filepath.Join(linked, "deeper"), linked, missing)
	expectBrokenLink(t, second, second, missing)
	expectBrokenLink(t, relative, relative, missing)
	if _, err := os.Lstat(drive); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the missing folder was created: %v", err)
	}
}

// expectBrokenLink checks that the data directory path is refused because
// linked leads to missing.
func expectBrokenLink(t *testing.T, path, linked, missing string) {
	t.Helper()
	err := MakeDataDir(path)
	want := linked + " is a link to " + missing + ", which is not there"
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), want) {
		t.Errorf("MakeDataDir(%s) = %v, want it to say %q", path, err, want)
	}
}

func TestMakeDataDirKeepsOtherReasons(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MakeDataDir(file); err == nil || strings.Contains(err.Error(), "link") {
		t.Errorf("MakeDataDir over a file = %v, want the plain reason", err)
	}
	loop := filepath.Join(t.TempDir(), "loop")
	link(t, loop, loop)
	if err := MakeDataDir(loop); err == nil || strings.Contains(err.Error(), "is a link to") {
		t.Errorf("MakeDataDir over a loop = %v, want the plain reason", err)
	}
}
