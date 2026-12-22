package gateway

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrAddressInUse is returned by ListenLocal for a unix socket another process
// serves. It is a refusal to take the socket over, not a stale file: the daemon
// that already answers on it keeps serving.
var ErrAddressInUse = errors.New("gateway: unix socket is served by another process")

// socketProbeTimeout bounds the connection attempt that decides whether an
// existing socket file is stale.
const socketProbeTimeout = 500 * time.Millisecond

// ListenConfig describes where the gateway may listen. The zero value binds
// loopback TCP only; anything reachable from the network requires an
// explicit AllowRemote opt-in together with enabled authentication.
type ListenConfig struct {
	Addr        string
	AllowRemote bool
	AuthEnabled bool
}

// DefaultListenAddr is the loopback TCP address used when none is given.
const DefaultListenAddr = "127.0.0.1:0"

// ValidateListenAddr enforces the gateway safety rule: by default only a
// local unix domain socket or loopback TCP address is permitted. Wildcard
// (0.0.0.0, ::) and other non-loopback addresses are rejected unless
// AllowRemote is set and authentication is enabled. Windows serves the same
// unix domain sockets since Windows 10 1803, so pipe:// is not a listen scheme
// and is rejected with a message naming the supported forms.
func ValidateListenAddr(cfg ListenConfig) error {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return fmt.Errorf("gateway: listen address is required")
	}
	if strings.HasPrefix(addr, "unix://") {
		if strings.TrimSpace(strings.TrimPrefix(addr, "unix://")) == "" {
			return fmt.Errorf("gateway: unix listen path is required")
		}
		return nil
	}
	if strings.HasPrefix(addr, "pipe://") {
		return fmt.Errorf("gateway: pipe:// listen addresses are not supported: %q "+
			"(use unix://<path> or a loopback TCP address)", addr)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("gateway: invalid listen address %q: %w", addr, err)
	}
	if isLocalHost(host) {
		return nil
	}
	if cfg.AllowRemote && cfg.AuthEnabled {
		return nil
	}
	return fmt.Errorf("gateway: refusing non-loopback listen address %q "+
		"(requires AllowRemote and enabled auth)", addr)
}

func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// ListenLocal validates cfg and opens its listener. An empty address means
// DefaultListenAddr. A unix:// address removes a stale socket file first, but
// never one another process is serving: that socket is reported as
// ErrAddressInUse. The returned unix listener removes its own socket file on
// Close and leaves a path another process took over alone.
func ListenLocal(cfg ListenConfig) (net.Listener, error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		cfg.Addr = DefaultListenAddr
	}
	if err := ValidateListenAddr(cfg); err != nil {
		return nil, err
	}

	switch {
	case strings.HasPrefix(cfg.Addr, "unix://"):
		path := strings.TrimPrefix(cfg.Addr, "unix://")
		if err := clearStaleSocket(path); err != nil {
			return nil, err
		}
		return listenUnixSocket(path)
	default:
		return net.Listen("tcp", cfg.Addr)
	}
}

// clearStaleSocket removes a socket file only when nobody serves it. A socket
// that answers a probe belongs to a live server and is reported as
// ErrAddressInUse, so a second daemon never steals a working control plane. A
// refused connection means the process that created the file is gone, so the
// file is removed; any other probe failure leaves the answer unknown and the
// file untouched.
func clearStaleSocket(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("gateway: refusing to replace non-socket file %q", path)
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if _, err := os.Stat(dir); err != nil {
			return err
		}
	}
	if err := probeSocket(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// probeSocket dials a socket file to learn whether a live server owns it. Only a
// refused connection declares the file stale: a successful connection means a
// serving process, and a timeout or permission error leaves the question open,
// which is reported instead of guessed.
func probeSocket(path string) error {
	conn, err := net.DialTimeout("unix", path, socketProbeTimeout)
	if err != nil {
		if socketRefused(err) || errors.Is(err, syscall.ENOENT) {
			return nil
		}
		return fmt.Errorf("gateway: probe socket %q: %w", path, err)
	}
	_ = conn.Close()
	return fmt.Errorf("%w: %q", ErrAddressInUse, path)
}

// listenUnixSocket opens path and returns a listener that owns the socket file
// it created.
func listenUnixSocket(path string) (net.Listener, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	unixLn, ok := ln.(*net.UnixListener)
	if !ok {
		_ = ln.Close()
		return nil, fmt.Errorf("gateway: listen %q: unexpected listener type %T", path, ln)
	}
	// The file the listener just created is the only one it may remove, so its
	// identity is captured here and compared again on Close. Go would unlink the
	// path unconditionally on Close, which is what let a stopped daemon delete
	// the socket a running one had bound in its place.
	info, err := os.Lstat(path)
	if err != nil {
		_ = unixLn.Close()
		return nil, fmt.Errorf("gateway: stat the new socket %q: %w", path, err)
	}
	// Whoever can connect is the local operator, so only the owner may, wherever
	// the socket is and whatever the umask says. Windows goes by the ACL of the
	// directory.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = unixLn.Close()
			return nil, fmt.Errorf("gateway: protect the new socket %q: %w", path, err)
		}
	}
	unixLn.SetUnlinkOnClose(false)
	return &unixSocketListener{UnixListener: unixLn, path: path, info: info}, nil
}

// unixSocketListener is a unix listener that removes its own socket file on
// Close and never touches a file another process put in its place.
type unixSocketListener struct {
	*net.UnixListener
	path string
	info os.FileInfo

	once sync.Once
	err  error
}

// Close closes the listener and removes the socket file it created. The path is
// removed only while it still names that file, so a socket another process took
// over survives. Close is idempotent and reports the first outcome.
func (l *unixSocketListener) Close() error {
	l.once.Do(func() {
		l.err = l.UnixListener.Close()
		current, statErr := os.Lstat(l.path)
		if statErr != nil || !os.SameFile(l.info, current) {
			return
		}
		if removeErr := os.Remove(l.path); removeErr != nil && !os.IsNotExist(removeErr) {
			if l.err == nil {
				l.err = removeErr
			}
			return
		}
	})
	return l.err
}
