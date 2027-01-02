package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s holds %q, want %q", filepath.Base(path), got, want)
	}
}

func TestWriteTextReplacesTheFileAndKeepsItsMode(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "bin", "run.sh")
	put(t, path, "old\n", 0o755)
	old := "old\n"
	if err := WriteText(root, "bin/run.sh", "new\r\n", &old); err != nil {
		t.Fatal(err)
	}
	holds(t, path, "new\r\n")
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("the mode is %v (%v)", info.Mode(), err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("the save left %d files behind", len(entries)-1)
	}
}

func TestWriteTextLeavesAFileThatChangedOnDisk(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	put(t, path, "theirs", 0o600)
	old := "old"
	if err := WriteText(root, "a.txt", "mine", &old); !errors.Is(err, ErrChangedOnDisk) {
		t.Fatalf("err = %v, want ErrChangedOnDisk", err)
	}
	holds(t, path, "theirs")
	if err := WriteText(root, "gone.txt", "mine", &old); !errors.Is(err, ErrChangedOnDisk) {
		t.Errorf("a deleted file: err = %v, want ErrChangedOnDisk", err)
	}
	if err := WriteText(root, "a.txt", "mine", nil); err != nil {
		t.Fatal(err)
	}
	holds(t, path, "mine")
}

func TestWriteTextStaysInsideTheRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "outside.txt")
	put(t, filepath.Join(root, "in.txt"), "in", 0o600)
	put(t, filepath.Join(root, ".git", "config"), "git", 0o600)
	put(t, outside, "out", 0o600)
	paths := []string{"../outside.txt", "a/../../outside.txt", outside, "", "."}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(parent, filepath.Join(root, "up")); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, "link.txt", "up/outside.txt")
	}
	for _, path := range paths {
		if err := WriteText(root, path, "owned", nil); err == nil {
			t.Errorf("WriteText(%q) was accepted", path)
		}
	}
	holds(t, outside, "out")
	if err := WriteText(root, ".git/config", "owned", nil); !errors.Is(err, ErrNotEditable) {
		t.Errorf("writing into .git: err = %v", err)
	}
	holds(t, filepath.Join(root, ".git", "config"), "git")
	if err := WriteText(root, "in.txt", "a\x00b", nil); err == nil {
		t.Error("binary text was accepted")
	}
	holds(t, filepath.Join(root, "in.txt"), "in")
}
