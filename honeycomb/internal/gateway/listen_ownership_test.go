package gateway

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// shortSocketPath returns a unix socket path short enough for the macOS limit of
// 104 bytes, inside a directory the test removes afterwards.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gws-")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "gw.sock")
}

// leaveStaleSocket binds path and closes the listener while keeping the socket
// file behind, which is the state a daemon killed with SIGKILL leaves.
func leaveStaleSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("bind the socket to be left behind: %v", err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener type = %T, want *net.UnixListener", ln)
	}
	ul.SetUnlinkOnClose(false)
	if err := ul.Close(); err != nil {
		t.Fatalf("close the listener that is left behind: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("leftover socket file = (%v, %v), want a socket file", info, err)
	}
}

// TestListenLocalRefusesASocketAnotherProcessServes proves a second listener
// never takes over a socket a live daemon is serving: the file survives and the
// served socket keeps answering.
func TestListenLocalRefusesASocketAnotherProcessServes(t *testing.T) {
	sock := shortSocketPath(t)
	live, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if err != nil {
		t.Fatalf("listen the socket served by the first listener: %v", err)
	}
	defer func() { _ = live.Close() }()

	second, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if !errors.Is(err, ErrAddressInUse) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("second ListenLocal on %q error = %v, want ErrAddressInUse", sock, err)
	}

	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatalf("dial the served socket after the refused listen: %v", err)
	}
	_ = conn.Close()
}

// TestListenLocalClearsAStaleSocketFile proves the file a killed daemon leaves
// behind does not stop the next daemon from serving the same path.
func TestListenLocalClearsAStaleSocketFile(t *testing.T) {
	sock := shortSocketPath(t)
	leaveStaleSocket(t, sock)

	ln, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if err != nil {
		t.Fatalf("listen over a stale socket file: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("close the listener that replaced the stale socket: %v", err)
	}
}

// TestListenLocalRemovesItsSocketOnClose proves a clean close leaves no socket
// file, so the next daemon finds a free path.
func TestListenLocalRemovesItsSocketOnClose(t *testing.T) {
	sock := shortSocketPath(t)
	ln, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if err != nil {
		t.Fatalf("listen the socket: %v", err)
	}
	if info, err := os.Lstat(sock); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket file = (%v, %v), want a socket file", info, err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("stat the socket after Close = %v, want it removed", err)
	}
}

// TestListenLocalCloseKeepsAReplacedSocket proves a closing listener removes
// only the socket file it created: a path another daemon took over survives.
func TestListenLocalCloseKeepsAReplacedSocket(t *testing.T) {
	sock := shortSocketPath(t)
	first, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if err != nil {
		t.Fatalf("listen the socket: %v", err)
	}

	// Another daemon takes the path over: it unlinks the file and binds its own
	// socket at the same path.
	if err := os.Remove(sock); err != nil {
		t.Fatalf("remove the socket path before the takeover: %v", err)
	}
	replacement, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("bind the replacement socket: %v", err)
	}
	replacementUnix, ok := replacement.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener type = %T, want *net.UnixListener", replacement)
	}
	replacementUnix.SetUnlinkOnClose(false)
	t.Cleanup(func() {
		_ = replacementUnix.Close()
		_ = os.Remove(sock)
	})

	if err := first.Close(); err != nil {
		t.Fatalf("Close() of the replaced listener error = %v", err)
	}
	info, err := os.Lstat(sock)
	if err != nil {
		t.Fatalf("the replacement socket vanished after the first listener closed: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("replacement path mode = %v, want a socket", info.Mode())
	}
}

// TestListenLocalRefusesANonSocketFileAtItsPath proves the refusal of an
// existing regular file is unchanged: the file is reported, never replaced.
func TestListenLocalRefusesANonSocketFileAtItsPath(t *testing.T) {
	sock := shortSocketPath(t)
	if err := os.WriteFile(sock, []byte("not a socket"), 0o600); err != nil {
		t.Fatalf("write the regular file at the socket path: %v", err)
	}
	if _, err := ListenLocal(ListenConfig{Addr: "unix://" + sock}); err == nil {
		t.Fatalf("ListenLocal over a regular file succeeded, want a refusal")
	}
	raw, err := os.ReadFile(sock)
	if err != nil || string(raw) != "not a socket" {
		t.Fatalf("the regular file became (%q, %v), want it untouched", raw, err)
	}
}
