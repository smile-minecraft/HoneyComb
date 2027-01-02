package debugprof

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Names and modes of the profiling socket inside a data directory.
const (
	// DirName is the directory inside a data directory that holds the socket.
	// Start creates it 0700, so no other user of the computer can reach the
	// socket inside it.
	DirName = "debug"
	// DefaultFileName is the socket file name inside DirName.
	DefaultFileName = "pprof.sock"
	// SocketPerm is the mode of the socket file itself: only its owner may
	// connect.
	SocketPerm os.FileMode = 0o600
	// DirPerm is the mode of the directory Start creates for the socket.
	DirPerm os.FileMode = 0o700
)

// probeTimeout bounds the connection attempt that decides whether a socket
// file an earlier boot left behind is stale.
const probeTimeout = 500 * time.Millisecond

// ErrSocketInUse reports a profiling socket another process is serving. It is
// a refusal to take the socket over, not a stale file.
var ErrSocketInUse = errors.New("debugprof: the profiling socket is served by another process")

// DefaultSocketPath reports where the profiler listens when a data directory
// is all the caller names. The hc CLI derives the same path, so a daemon
// started with -debug-profile-socket left at its default is reachable without
// a flag.
func DefaultSocketPath(dataDir string) string {
	return filepath.Join(dataDir, DirName, DefaultFileName)
}

// ValidateSocketPath reports whether path may hold the profiling socket. The
// profiler listens on a unix domain socket only, so a TCP address, a URL, an
// empty path and a relative path are all refused here, before anything binds.
func ValidateSocketPath(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("debugprof: a unix socket path is required")
	}
	if strings.Contains(trimmed, "://") {
		return fmt.Errorf("debugprof: %q is a URL, not a filesystem path: the profiler listens on a unix domain socket only", path)
	}
	// A host:port pair is what someone writes when they expect a TCP listener,
	// which this package never opens. A path that starts with the separator is
	// a path even when it holds a colon, and a Windows path starts with a drive
	// letter and a colon that SplitHostPort would read as host:port, so only
	// the other forms are refused.
	if filepath.VolumeName(trimmed) == "" {
		if _, port, err := net.SplitHostPort(trimmed); err == nil && port != "" && !strings.HasPrefix(trimmed, string(os.PathSeparator)) && !strings.HasPrefix(trimmed, "/") {
			return fmt.Errorf("debugprof: %q is a TCP address, not a unix socket path: the profiler never listens on TCP", path)
		}
	}
	if !filepath.IsAbs(trimmed) {
		return fmt.Errorf("debugprof: %q must be an absolute path to a unix socket", path)
	}
	if strings.ContainsRune(trimmed, 0) {
		return fmt.Errorf("debugprof: %q holds a NUL byte", path)
	}
	if err := checkSocketPathLength(trimmed, runtime.GOOS); err != nil {
		return err
	}
	return nil
}

func checkSocketPathLength(path, goos string) error {
	var maxBytes int
	switch goos {
	case "darwin":
		maxBytes = 103
	case "linux", "windows":
		maxBytes = 107
	default:
		return nil
	}
	if len(path) > maxBytes {
		return fmt.Errorf("debugprof: socket path %q is too long (%d bytes; maximum %d on %s)", path, len(path), maxBytes, goos)
	}
	return nil
}

// prepareDir makes sure the directory of the socket exists and that only its
// owner reaches it. A directory this call creates is 0700. An existing
// directory that grants anything to group or others is refused, because
// another user of the computer could then replace the socket inside it with a
// listener of their own. A sticky directory such as /tmp is the one shared
// directory accepted: it stops another user from replacing the file, and the
// socket file itself is 0600.
func prepareDir(path string) error {
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("debugprof: stat %q: %w", dir, err)
		}
		if err := os.MkdirAll(dir, DirPerm); err != nil {
			return fmt.Errorf("debugprof: create %q: %w", dir, err)
		}
		if info, err = os.Stat(dir); err != nil {
			return fmt.Errorf("debugprof: stat %q: %w", dir, err)
		}
	}
	if !info.IsDir() {
		return fmt.Errorf("debugprof: %q is not a directory", dir)
	}
	if runtime.GOOS == "windows" {
		// Windows goes by the ACL of the directory.
		return nil
	}
	mode := info.Mode()
	if mode&os.ModeSticky != 0 {
		return nil
	}
	if perm := mode.Perm(); perm&0o077 != 0 {
		return fmt.Errorf("debugprof: the directory %q of the profiling socket is %#o, which lets other users reach it; use a directory only its owner may enter, such as %s inside the data directory",
			dir, perm, DirName)
	}
	return nil
}

// clearStaleSocket removes a socket file only when nobody serves it. A socket
// that answers a probe belongs to a live server and is reported as
// ErrSocketInUse, so a second process never steals a profiling socket. A
// refused connection means the process that created the file is gone, so the
// file is removed; any other probe failure leaves the answer unknown and the
// file untouched.
func clearStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("debugprof: stat %q: %w", path, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("debugprof: refusing to replace %q, which is not a socket", path)
	}
	if err := probeSocket(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// probeSocket dials a socket file to learn whether a live server owns it. Only
// a refused connection declares the file stale: a successful connection means
// a serving process, and a timeout or permission error leaves the question
// open, which is reported instead of guessed.
func probeSocket(path string) error {
	conn, err := net.DialTimeout("unix", path, probeTimeout)
	if err != nil {
		if socketRefused(err) || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("debugprof: probe socket %q: %w", path, err)
	}
	_ = conn.Close()
	return fmt.Errorf("%w: %q", ErrSocketInUse, path)
}

// listenUnix binds the profiling socket and returns it with the identity of
// the file it created. The file is created 0600 and the mode is read back, so
// an umask or a filesystem that widened it is reported instead of trusted. The
// listener is told not to unlink the path itself: the owner of the listener
// removes the file it created and leaves a file another process put in its
// place alone.
func listenUnix(path string) (net.Listener, os.FileInfo, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, fmt.Errorf("debugprof: listen on %q: %w", path, err)
	}
	unixLn, ok := ln.(*net.UnixListener)
	if !ok {
		_ = ln.Close()
		return nil, nil, fmt.Errorf("debugprof: listen on %q: unexpected listener type %T", path, ln)
	}
	unixLn.SetUnlinkOnClose(false)
	if err := protectSocket(path); err != nil {
		_ = unixLn.Close()
		_ = os.Remove(path)
		return nil, nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		_ = unixLn.Close()
		_ = os.Remove(path)
		return nil, nil, fmt.Errorf("debugprof: stat the new socket %q: %w", path, err)
	}
	return unixLn, info, nil
}

// protectSocket makes the socket file readable by its owner alone and reads
// the mode back, so the caller knows the file is 0600 instead of assuming it.
func protectSocket(path string) error {
	if runtime.GOOS == "windows" {
		// Windows goes by the ACL of the directory.
		return nil
	}
	if err := os.Chmod(path, SocketPerm); err != nil {
		return fmt.Errorf("debugprof: protect the socket %q: %w", path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("debugprof: stat the socket %q: %w", path, err)
	}
	if perm := info.Mode().Perm(); perm != SocketPerm {
		return fmt.Errorf("debugprof: the socket %q is %#o, want %#o", path, perm, SocketPerm)
	}
	return nil
}
