package remote

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Loopback hosts are the only plaintext hosts that may be accepted, and only
// when Policy.AllowInsecureLoopback is set for local tests.
const (
	loopbackIPv4 = "127.0.0.1"
	loopbackIPv6 = "::1"
	// loopbackName is the loopback host a browser reports. The companion web
	// page is served on the origin the daemon listens on, and a browser names
	// that origin by host name as readily as by address.
	loopbackName = "localhost"
)

// Routes of the honeycombd gateway the companion talks to. The pairing
// endpoint already names the broker origin, so every route is resolved on that
// same origin and inherits its TLS policy: a plaintext endpoint is refused here
// exactly as it is for the event stream.
const (
	// RPCPath is the JSON-RPC route of the honeycombd gateway.
	RPCPath = "/rpc"
	// BootPath is the liveness probe that names the broker boot.
	BootPath = "/healthz"
	// SocketPath is the websocket event stream of the gateway.
	SocketPath = "/ws"
)

// Policy decides which companion endpoints the mobile client accepts. The zero
// value is the shipping default and rejects every plaintext endpoint that is
// not the origin of the page a browser companion was served from.
type Policy struct {
	// AllowInsecureLoopback additionally accepts http:// and ws:// on the
	// loopback hosts 127.0.0.1, ::1 and localhost. It exists for loopback tests
	// only.
	AllowInsecureLoopback bool
}

// Endpoint is a validated companion broker endpoint.
type Endpoint struct {
	// URL is the validated endpoint with its original scheme.
	URL url.URL
	// Secure reports whether the endpoint is protected by TLS.
	Secure bool
	// Loopback reports whether the endpoint host is a local loopback address
	// or the loopback host name localhost.
	Loopback bool
}

// ValidateEndpoint parses raw and enforces the transport security policy.
//
// Only https:// and wss:// endpoints are accepted, with two exceptions and no
// others. A plaintext http:// or ws:// endpoint on a loopback host is accepted
// when the caller opts in with policy.AllowInsecureLoopback, which exists so
// loopback tests can run without TLS. A plaintext endpoint that is the origin
// of the page a browser companion was served from is accepted as well, because
// the daemon that served the page is the daemon the page talks to and the
// browser already loaded it over that transport (see pageOrigin). Credentials
// embedded in the URL are always rejected because the pairing token is supplied
// separately and stays in memory.
//
// The pairing sheet and the session validate an address through this function
// alone, so the form never refuses an address the session would have accepted.
func ValidateEndpoint(raw string, policy Policy) (Endpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Endpoint{}, fmt.Errorf("%w: address is empty", ErrInvalidEndpoint)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return Endpoint{}, fmt.Errorf("%w: %v", ErrInvalidEndpoint, err)
	}
	if parsed.Host == "" {
		return Endpoint{}, fmt.Errorf("%w: %q has no host", ErrInvalidEndpoint, trimmed)
	}
	if parsed.User != nil {
		return Endpoint{}, fmt.Errorf("%w: the address must not embed credentials", ErrInvalidEndpoint)
	}

	scheme := strings.ToLower(parsed.Scheme)
	parsed.Scheme = scheme
	loopback := isLoopbackHost(parsed.Hostname())

	switch scheme {
	case "https", "wss":
		return Endpoint{URL: *parsed, Secure: true, Loopback: loopback}, nil
	case "http", "ws":
		switch {
		case loopback && policy.AllowInsecureLoopback:
			return Endpoint{URL: *parsed, Loopback: true}, nil
		case sameOrigin(parsed, pageOrigin()):
			return Endpoint{URL: *parsed, Loopback: loopback}, nil
		case loopback:
			return Endpoint{}, fmt.Errorf("%w: %q is a loopback test endpoint and needs AllowInsecureLoopback", ErrInsecureEndpoint, trimmed)
		default:
			return Endpoint{}, fmt.Errorf("%w: %q must use https or wss", ErrInsecureEndpoint, trimmed)
		}
	default:
		return Endpoint{}, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidEndpoint, parsed.Scheme)
	}
}

// isLoopbackHost reports whether host names this computer: one of the loopback
// addresses, or the loopback host name.
func isLoopbackHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case loopbackIPv4, loopbackIPv6, loopbackName:
		return true
	default:
		return false
	}
}

// sameOrigin reports whether the endpoint names origin, the origin of the page
// a browser companion was served from. A browser companion is served by the
// daemon it talks to: the page, the gateway routes and the event stream share
// one origin, so a plaintext endpoint that is that origin travels the transport
// the page itself arrived on. The ws and wss forms of an origin count as the
// same origin, because the gateway serves the stream on the origin the page came
// from. A native companion has no page, so origin is empty and it never takes
// this exemption.
func sameOrigin(parsed *url.URL, origin string) bool {
	if origin == "" || parsed == nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	}
	return strings.EqualFold(canonicalOrigin(scheme, parsed.Host), origin)
}

// canonicalOrigin renders one origin the way a browser reports it: in lower
// case and without the default port of its scheme.
func canonicalOrigin(scheme, host string) string {
	host = strings.ToLower(host)
	if name, port, err := net.SplitHostPort(host); err == nil {
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
			if strings.Contains(name, ":") {
				host = "[" + name + "]"
			} else {
				host = name
			}
		}
	}
	return scheme + "://" + host
}

// String returns the endpoint address.
func (e Endpoint) String() string { return e.URL.String() }

// IsZero reports whether the endpoint is unset.
func (e Endpoint) IsZero() bool { return e.URL.String() == "" }

// GatewayURL returns the route path on the broker origin. The wss and ws
// schemes map to https and http, because the gateway serves HTTP on the origin
// the stream is reached through. Credentials, query and fragment of the
// configured address never travel to another route.
func (e Endpoint) GatewayURL(path string) url.URL {
	target := e.URL
	switch strings.ToLower(target.Scheme) {
	case "wss":
		target.Scheme = "https"
	case "ws":
		target.Scheme = "http"
	}
	target.Path = path
	target.RawQuery = ""
	target.Fragment = ""
	target.User = nil
	return target
}

// HTTPBase returns the origin of the broker gateway, which is the base URL of
// the honeycombd client.
func (e Endpoint) HTTPBase() string {
	base := e.GatewayURL("")
	return base.String()
}

// RPCURL returns the gateway RPC route of the broker origin.
func (e Endpoint) RPCURL() url.URL { return e.GatewayURL(RPCPath) }

// SocketURL returns the websocket event stream address. When lastSeq is
// greater than zero it is attached as the last_seq query parameter, so the
// broker replays every event after that sequence number.
func (e Endpoint) SocketURL(lastSeq int64) url.URL {
	target := e.GatewayURL(SocketPath)
	switch strings.ToLower(e.URL.Scheme) {
	case "wss", "https":
		target.Scheme = "wss"
	case "ws", "http":
		target.Scheme = "ws"
	}
	if lastSeq > 0 {
		query := target.Query()
		query.Set(LastSeqParam, strconv.FormatInt(lastSeq, 10))
		target.RawQuery = query.Encode()
	}
	return target
}
