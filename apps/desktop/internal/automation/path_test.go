package automation

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSocketPathLivesInTheDataDirectory(t *testing.T) {
	dir := t.TempDir()
	got := SocketPath(dir)
	if want := filepath.Join(dir, SocketName); got != want {
		t.Errorf("SocketPath(%q) = %q, want %q", dir, got, want)
	}
	if got := SocketPath(""); got != "" {
		t.Errorf("SocketPath of no data directory = %q, want no socket", got)
	}
}

func TestPrepareSocketDirKeepsTheDirectoryPrivate(t *testing.T) {
	dir := t.TempDir()
	socketDir := filepath.Join(dir, "runtime")
	// A directory another account made wide open is narrowed, not trusted.
	if err := os.Mkdir(socketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(socketDir, SocketName)
	if err := PrepareSocketDir(path); err != nil {
		t.Fatalf("PrepareSocketDir: %v", err)
	}
	info, err := os.Stat(socketDir)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX permission bits: os.Chmod only toggles the read-only
	// attribute there, so the directory mode is not something this platform can
	// assert.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != DirMode {
			t.Errorf("socket directory is %o, want %o: another account must not reach the socket", perm, DirMode)
		}
	}
	// A directory that is already private is left alone, so the sockets of the
	// app that live beside this one keep their mode.
	if err := PrepareSocketDir(path); err != nil {
		t.Fatalf("PrepareSocketDir on a private directory: %v", err)
	}
	if info, err = os.Stat(socketDir); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != DirMode {
			t.Errorf("socket directory after a second call is %o, want %o", perm, DirMode)
		}
	}
}

func TestPrepareSocketDirMakesAMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "run", SocketName)
	if err := PrepareSocketDir(path); err != nil {
		t.Fatalf("PrepareSocketDir: %v", err)
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits; see the test above.
		if perm := info.Mode().Perm(); perm != DirMode {
			t.Errorf("socket directory is %o, want %o", perm, DirMode)
		}
	}
	if err := PrepareSocketDir(""); err == nil {
		t.Error("PrepareSocketDir of no path should fail: there is no directory to keep private")
	}
}

func TestVerifySocketRejectsWhatIsNotASocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), SocketName)
	if err := os.WriteFile(path, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := VerifySocket(path)
	if err == nil {
		t.Fatal("VerifySocket accepted a plain file as the socket of the app")
	}
	if !strings.Contains(err.Error(), "is not a socket") {
		t.Errorf("VerifySocket error = %v, want it to say the file is no socket", err)
	}
	if err := VerifySocket(filepath.Join(t.TempDir(), "absent.sock")); err == nil {
		t.Error("VerifySocket accepted a path nothing listens on")
	}
}

// TestVerifySocketAcceptsAUserOnlySocket drives the real thing: a Unix domain
// socket the user alone can open, in a directory the user alone can enter. A
// sandbox that refuses AF_UNIX sockets cannot make one, and says so.
func TestVerifySocketAcceptsAUserOnlySocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the user-only socket is a POSIX permission contract, which Windows does not have")
	}
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, DirMode); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, SocketName)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("this machine cannot open a Unix socket here: %v", err)
	}
	defer listener.Close()
	if err := os.Chmod(path, SocketMode); err != nil {
		t.Fatal(err)
	}
	if err := VerifySocket(path); err != nil {
		t.Fatalf("VerifySocket of a 0600 socket in a 0700 directory: %v", err)
	}
	// A socket anyone on the machine can reach is refused.
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	err = VerifySocket(path)
	if err == nil {
		t.Fatal("VerifySocket accepted a socket every account can open")
	}
	if !strings.Contains(err.Error(), "want 600") {
		t.Errorf("VerifySocket error = %v, want it to name the mode the socket must have", err)
	}
	if err := os.Chmod(path, SocketMode); err != nil {
		t.Fatal(err)
	}
	// So is a private socket in a directory others can walk into.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifySocket(path); err == nil {
		t.Error("VerifySocket accepted a socket in a directory another account can enter")
	}
}

func TestVerifySocketReportsAPermissionError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent", SocketName)
	err := VerifySocket(path)
	if err == nil {
		t.Fatal("VerifySocket accepted a path that does not exist")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("VerifySocket error = %v, want it to wrap the missing file", err)
	}
}
