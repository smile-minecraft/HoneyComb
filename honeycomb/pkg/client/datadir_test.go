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
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive := filepath.Join(root, "drive")
	linked := filepath.Join(root, "linked")
	link(t, filepath.Join(drive, "data"), linked)
	second := filepath.Join(root, "second")
	link(t, linked, second)
	for path, named := range map[string]string{
		linked:                          linked,
		filepath.Join(linked, "deeper"): linked,
		second:                          second,
	} {
		err := MakeDataDir(path)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("MakeDataDir(%s) = %v, want a missing target", path, err)
		}
		for _, want := range []string{named + " is a link", drive + " is missing"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("MakeDataDir(%s) = %q, want it to say %q", path, err, want)
			}
		}
	}
	if _, err := os.Lstat(drive); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the missing folder was created: %v", err)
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
	if err := MakeDataDir(loop); err == nil || strings.Contains(err.Error(), "not there") {
		t.Errorf("MakeDataDir over a loop = %v, want the plain reason", err)
	}
}
