package client

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// DefaultTimeout bounds one JSON-RPC request when a config leaves it zero. One
// request is not one lookup: dispatching a swarm hands out every task it names,
// which copies a working directory per task, so a bound that fits a single call
// would cut a batch that is still working.
const DefaultTimeout = 60 * time.Second

// DefaultRPCAddress is the loopback port honeycombd prefers.
const DefaultRPCAddress = "127.0.0.1:7727"

// loopbackHosts are the host names a local client accepts besides a loopback IP.
var loopbackHosts = map[string]bool{
	"localhost": true,
	"127.0.0.1": true,
	"::1":       true,
}

// validateSocketPath checks a unix socket path.
func validateSocketPath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("%w: socket path is required", ErrInvalidConfig)
	}
	if !isAbsoluteSocketPath(trimmed) {
		return "", fmt.Errorf("%w: socket path %q must be absolute", ErrInvalidConfig, path)
	}
	if err := CheckSocketPathLength(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

// CheckSocketPathLength checks the byte limit for a named Unix socket on the
// host. Call it after resolving the path to the form passed to the OS.
func CheckSocketPathLength(path string) error {
	return checkSocketPathLength(path, runtime.GOOS)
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
		return fmt.Errorf("%w: socket path %q is too long (%d bytes; maximum %d on %s); set HONEYCOMB_SOCKET to a shorter absolute path in a private directory", ErrInvalidConfig, path, len(path), maxBytes, goos)
	}
	return nil
}

// isAbsoluteSocketPath reports a socket path that names a place on this host:
// a POSIX path, or on Windows a drive path, a rooted path or a UNC share.
func isAbsoluteSocketPath(path string) bool {
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") {
		return true
	}
	if len(path) >= 3 && path[1] == ':' && path[2] == '\\' {
		c := path[0]
		return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
	}
	return false
}

// isLoopbackHost reports whether a host names this machine.
func isLoopbackHost(host string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(host))
	trimmed = strings.Trim(trimmed, "[]")
	if trimmed == "" {
		return false
	}
	if loopbackHosts[trimmed] {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

// httpBaseFromAddress normalises a loopback address into the http base URL a
// local client posts to. It rejects any non-loopback host, which is what keeps
// the local client off a public plaintext port.
func httpBaseFromAddress(address string) (string, error) {
	trimmed := strings.TrimSpace(address)
	if trimmed == "" {
		return "", fmt.Errorf("%w: address is required", ErrInvalidConfig)
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if parsed.Scheme != "http" {
		return "", fmt.Errorf("%w: local address %q must use http", ErrInsecureEndpoint, address)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("%w: address %q has no host", ErrInvalidConfig, address)
	}
	host := parsed.Hostname()
	if !isLoopbackHost(host) {
		return "", fmt.Errorf("%w: local address %q must be a loopback host", ErrInsecureEndpoint, address)
	}
	if parsed.Port() == "" {
		return "", fmt.Errorf("%w: address %q needs a port", ErrInvalidConfig, address)
	}
	return "http://" + parsed.Host, nil
}

// wsBaseFromHTTP turns an http base URL into the ws URL of the event stream.
func wsBaseFromHTTP(base string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	scheme := ""
	switch parsed.Scheme {
	case "http":
		scheme = "ws"
	case "https":
		scheme = "wss"
	default:
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInvalidConfig, parsed.Scheme)
	}
	return scheme + "://" + parsed.Host + "/ws", nil
}

// remoteBaseFromURL normalises and validates the base URL of a remote daemon.
// A remote daemon is reached over TLS only, unless the caller opts into a
// loopback daemon explicitly, which keeps a plaintext public endpoint from ever
// being dialled.
func remoteBaseFromURL(raw string, allowInsecureLoopback bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: base url is required", ErrInvalidConfig)
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("%w: base url %q has no host", ErrInvalidConfig, raw)
	}
	switch parsed.Scheme {
	case "https", "wss":
		parsed.Scheme = "https"
	case "http", "ws":
		if !allowInsecureLoopback || !isLoopbackHost(parsed.Hostname()) {
			return "", fmt.Errorf("%w: %q needs https", ErrInsecureEndpoint, raw)
		}
		parsed.Scheme = "http"
	default:
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInvalidConfig, parsed.Scheme)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// httpClientFor builds the HTTP client of one endpoint. A nil override yields a
// client with the request timeout applied.
func httpClientFor(override *http.Client, timeout time.Duration) *http.Client {
	if override != nil {
		return override
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &http.Client{Timeout: timeout}
}

// ReconnectPolicy controls how a streaming client retries the event stream.
type ReconnectPolicy struct {
	// MinDelay is the first backoff delay. Zero selects 100ms.
	MinDelay time.Duration
	// MaxDelay caps the backoff. Zero selects 30s.
	MaxDelay time.Duration
	// MaxAttempts bounds the retries. Zero retries until the context is done.
	MaxAttempts int
}

// delay reports the backoff of one attempt.
func (p ReconnectPolicy) delay(attempt int) time.Duration {
	minDelay := p.MinDelay
	if minDelay <= 0 {
		minDelay = 100 * time.Millisecond
	}
	maxDelay := p.MaxDelay
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	if attempt < 1 {
		attempt = 1
	}
	delay := minDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= maxDelay {
			return maxDelay
		}
	}
	return delay
}

// exhausted reports whether a policy gives up after attempt retries.
func (p ReconnectPolicy) exhausted(attempt int) bool {
	return p.MaxAttempts > 0 && attempt >= p.MaxAttempts
}
