package gateway

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// ErrPipeUnsupported is returned by ListenLocal for pipe:// addresses until a
// native Win32 named-pipe listener is wired.
var ErrPipeUnsupported = errors.New("gateway: pipe:// listener is not supported on this platform")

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
// local Unix socket, loopback TCP address, or pipe:// local syntax is
// permitted. Wildcard (0.0.0.0, ::) and other non-loopback addresses are
// rejected unless AllowRemote is set and authentication is enabled. Note that
// ListenLocal currently returns ErrPipeUnsupported for pipe:// until a native
// Win32 named-pipe listener is implemented.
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
		if strings.TrimSpace(strings.TrimPrefix(addr, "pipe://")) == "" {
			return fmt.Errorf("gateway: pipe listen path is required")
		}
		return nil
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
// DefaultListenAddr. A unix:// address removes a stale socket file first.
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
		if err := removeStaleSocket(path); err != nil {
			return nil, err
		}
		return net.Listen("unix", path)
	case strings.HasPrefix(cfg.Addr, "pipe://"):
		return nil, fmt.Errorf("%w: %q", ErrPipeUnsupported, cfg.Addr)
	default:
		return net.Listen("tcp", cfg.Addr)
	}
}

func removeStaleSocket(path string) error {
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
	return os.Remove(path)
}
