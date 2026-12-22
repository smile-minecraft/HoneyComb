package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShellPathReadsPastStartupNoise(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the user PATH is not read from a shell on Windows")
	}
	shell := filepath.Join(t.TempDir(), "shell")
	script := "#!/bin/sh\necho 'welcome back'\nPATH=/opt/tools:/usr/bin\nshift\neval \"$1\"\necho bye\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := shellPath(shell); got != "/opt/tools:/usr/bin" {
		t.Errorf("shellPath = %q", got)
	}
	for _, broken := range []string{"", "zsh", "/no/such/shell", "/usr/bin/false"} {
		if got := shellPath(broken); got != "" {
			t.Errorf("shellPath(%q) = %q", broken, got)
		}
	}
}

func TestMergePathKeepsTheOrderAndAddsWhatIsMissing(t *testing.T) {
	present, missing := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	separator := string(filepath.ListSeparator)
	got := mergePath(strings.Join([]string{"/usr/bin", "/bin"}, separator), []string{"/bin", present, "relative", missing, present})
	if want := strings.Join([]string{"/usr/bin", "/bin", present}, separator); got != want {
		t.Errorf("mergePath = %q, want %q", got, want)
	}
}

func TestOwnDirectoryIsSearchedLast(t *testing.T) {
	first := t.TempDir()
	t.Setenv("PATH", first)
	adoptOwnPath()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		t.Fatal(err)
	}
	if got, want := os.Getenv("PATH"), first+string(filepath.ListSeparator)+filepath.Dir(self); got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
}
