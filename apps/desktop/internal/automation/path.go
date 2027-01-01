package automation

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvVar names the Unix domain socket MyGo's automation plugin listens on. An
// app whose environment has it opens the socket at that path once it is ready.
const EnvVar = "MYGO_AUTOMATION"

// SocketName is the file of the socket, inside the app's data directory.
const SocketName = "studio-automation.sock"

// The modes of the socket and of the directory it lives in: the user alone
// reads, writes or enters them. Nothing else on the machine can drive the
// window through the socket.
const (
	DirMode    os.FileMode = 0o700
	SocketMode os.FileMode = 0o600
)

// SocketPath is where the socket of the app whose data directory is dataDir
// lives: alongside the daemon's socket, inside the user's own directory. An
// empty dataDir is no app, and no socket.
func SocketPath(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, SocketName)
}

// PrepareSocketDir makes the directory of the socket one the user alone can
// enter, and narrows a directory that was wider. A directory that already
// belongs to the user stays as it is, so the app's other sockets are not moved.
func PrepareSocketDir(path string) error {
	if path == "" {
		return fmt.Errorf("automation: no socket path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("automation: make socket directory: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("automation: socket directory: %w", err)
	}
	if info.Mode().Perm() == DirMode {
		return nil
	}
	if err := os.Chmod(dir, DirMode); err != nil {
		return fmt.Errorf("automation: narrow socket directory: %w", err)
	}
	return nil
}

// VerifySocket reports what a driver may assume of a socket: that it is a
// socket, that it is the user's alone to open, and that the directory it lives
// in is the user's alone to enter. A path that is not a socket, as an app that
// has not opened one yet, is an error.
func VerifySocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("automation: socket %s: %w", path, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("automation: %s is not a socket", path)
	}
	if perm := info.Mode().Perm(); perm != SocketMode {
		return fmt.Errorf("automation: socket %s is %o, want %o", path, perm, SocketMode)
	}
	dir := filepath.Dir(path)
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("automation: socket directory %s: %w", dir, err)
	}
	if perm := dirInfo.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("automation: socket directory %s is %o, want no group or other access", dir, perm)
	}
	return nil
}
