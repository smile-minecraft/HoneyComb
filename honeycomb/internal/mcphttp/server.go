// Package mcphttp serves a capbroker.VirtualMCP handler over a loopback-only
// HTTP listener so a same-host agent speaks Streamable HTTP MCP directly
// instead of spawning one stdio bridge process per session.
//
// The listener is locked to a loopback IP (127.0.0.1 or ::1) on a port the
// kernel picks, and every request that carries a browser Origin header is
// refused, so a page loaded in a local browser cannot probe the random port
// cross-site.
package mcphttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// defaultAddr is the listen address used when Start is called with an empty
// address: loopback only, with the kernel choosing a free port.
const defaultAddr = "127.0.0.1:0"

// What bounds one connection to the loopback listener.
const (
	// readHeaderTimeout bounds how long a client may take to send request headers.
	readHeaderTimeout = 10 * time.Second
	// readTimeout bounds how long one request may take to arrive whole, so a
	// connection that never finishes its body is closed instead of held.
	readTimeout = 30 * time.Second
	// writeTimeout bounds how long one answer may take to be written.
	writeTimeout = 60 * time.Second
	// idleTimeout closes a kept-alive connection nobody uses, so a local page
	// cannot hold sockets open for ever.
	idleTimeout = 60 * time.Second
	// maxHeaderBytes bounds the size of the request headers of one request.
	maxHeaderBytes = 64 << 10
)

// ErrNonLoopbackAddr is returned by Start for any listen address whose host is
// not a loopback IP address. The server never binds a wildcard, LAN or public
// interface.
var ErrNonLoopbackAddr = errors.New("mcphttp: refusing non-loopback listen address")

// Server is a running loopback HTTP server that fronts one MCP handler.
type Server struct {
	httpServer *http.Server
	listener   net.Listener
	addr       string

	once     sync.Once
	closeErr error

	// done is closed when the Serve goroutine has returned, so Close can wait
	// for it instead of returning while a connection may still be accepted.
	done chan struct{}
}

// Start validates addr, binds a loopback TCP listener and serves handler on it.
// An empty addr means 127.0.0.1:0. The host part of addr must be a loopback IP
// address (127.0.0.1 or ::1): wildcard addresses such as 0.0.0.0 or ::, a
// missing host such as :8080, LAN or public addresses and hostnames are all
// rejected before anything is bound.
func Start(addr string, handler http.Handler) (*Server, error) {
	if handler == nil {
		return nil, errors.New("mcphttp: handler is required")
	}
	listenAddr, err := loopbackListenAddr(addr)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("mcphttp: listen on %s: %w", listenAddr, err)
	}
	// The bound address is checked again so a listener that resolved to
	// anything other than loopback is closed instead of served.
	bound := ln.Addr().String()
	if err := validateLoopbackAddr(bound); err != nil {
		_ = ln.Close()
		return nil, err
	}
	s := &Server{
		listener: ln,
		addr:     bound,
		done:     make(chan struct{}),
	}
	s.httpServer = &http.Server{
		Handler:           s.guard(handler),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
	go func() {
		// Serve returns ErrServerClosed after Close and a listener error
		// otherwise; neither changes what the caller already received, so the
		// goroutine ends without reporting. Closing done last reports that
		// Serve can no longer accept a connection.
		defer close(s.done)
		_ = s.httpServer.Serve(ln)
	}()
	return s, nil
}

// Addr reports the address the server is bound to, including the port the
// kernel chose. An IPv6 loopback address is reported in its bracketed form.
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// EndpointURL returns the MCP endpoint URL for one session token. The token is
// path-escaped so a token carrying a slash or any other reserved character
// stays one path segment.
func (s *Server) EndpointURL(token string) string {
	if s == nil {
		return ""
	}
	return "http://" + s.addr + "/mcp/" + url.PathEscape(token)
}

// Close shuts the server down and releases the listener. It is safe to call
// more than once: every call after the first reports the outcome of the first.
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.once.Do(func() {
		err := s.httpServer.Shutdown(ctx)
		// Shutdown closes only the listeners it already tracks. When Close runs
		// before the Serve goroutine has registered the listener, Shutdown
		// finds nothing to close and Serve then returns ErrServerClosed without
		// closing the listener, which would leave the port accepting
		// connections. The listener is therefore closed here in every case;
		// net.ErrClosed only reports a listener that was already closed.
		if closeErr := s.listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) && err == nil {
			err = closeErr
		}
		if err != nil {
			// A shutdown the deadline cut short leaves connections open, so the
			// server is closed outright and the error is kept.
			_ = s.httpServer.Close()
			s.closeErr = err
		}
		// Serve returns once the listener is closed, so waiting for it here
		// guarantees that no connection is accepted after Close returns.
		<-s.done
	})
	return s.closeErr
}

// guard wraps handler with the cross-site boundary: a request that carries a
// browser Origin header, or that names a host this listener is not bound to, is
// refused, and every response, refused or not, is marked as uncacheable.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if len(r.Header.Values("Origin")) > 0 {
			http.Error(w, "mcphttp: browser Origin requests are not allowed", http.StatusForbidden)
			return
		}
		if !HostAllowed(s.addr, r.Host) {
			http.Error(w, "mcphttp: the request names a host this listener is not bound to", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HostAllowed reports whether the Host of a request names the listener at addr:
// the same IP and the same port. A page that reached the loopback port through a
// name of its own, which is how a DNS rebinding attack reaches a local server,
// sends a Host this listener never bound and is refused.
func HostAllowed(addr, host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	boundHost, boundPort, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(trimmed, addr) {
		return true
	}
	requestHost, requestPort, splitErr := net.SplitHostPort(trimmed)
	if splitErr != nil || requestPort != boundPort {
		return false
	}
	boundIP := net.ParseIP(boundHost)
	requestIP := net.ParseIP(requestHost)
	return boundIP != nil && requestIP != nil && boundIP.Equal(requestIP)
}

// loopbackListenAddr validates addr and returns the address to bind. An empty
// addr means defaultAddr.
func loopbackListenAddr(addr string) (string, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		trimmed = defaultAddr
	}
	if err := validateLoopbackAddr(trimmed); err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("mcphttp: invalid listen address %q: %w", addr, err)
	}
	if strings.TrimSpace(port) == "" {
		return "", fmt.Errorf("mcphttp: invalid listen address %q: port is required", addr)
	}
	return net.JoinHostPort(host, port), nil
}

// validateLoopbackAddr rejects any host:port whose host is not a loopback IP
// address. Hostnames are refused as well: a name that resolves today can
// resolve to another interface tomorrow, so only literal loopback IPs are
// accepted.
func validateLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("mcphttp: invalid listen address %q: %w", addr, err)
	}
	if host == "" {
		return fmt.Errorf("%w: %q has no host (use 127.0.0.1 or ::1)", ErrNonLoopbackAddr, addr)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("%w: %q is not a loopback IP address (use 127.0.0.1 or ::1)", ErrNonLoopbackAddr, host)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("%w: %q is not loopback (use 127.0.0.1 or ::1)", ErrNonLoopbackAddr, host)
	}
	return nil
}
