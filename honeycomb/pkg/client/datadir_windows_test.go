package client

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestMakeDataDirKnowsJunctions covers the link that any Windows account may
// create, which is not a symbolic link.
func TestMakeDataDirKnowsJunctions(t *testing.T) {
	root := t.TempDir()
	drive, junction := filepath.Join(root, "drive"), filepath.Join(root, "junction")
	if err := os.Mkdir(drive, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, drive).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	below := filepath.Join(junction, "below")
	if err := MakeDataDir(below); err != nil {
		t.Fatalf("MakeDataDir behind a junction = %v", err)
	}
	if err := os.RemoveAll(drive); err != nil {
		t.Fatal(err)
	}
	expectBrokenLink(t, junction, junction, drive)
	expectBrokenLink(t, below, junction, drive)
	if _, err := os.Lstat(drive); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the missing folder was created: %v", err)
	}
}
