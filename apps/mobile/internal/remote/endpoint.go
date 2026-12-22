package remote

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Loopback addresses are the only plaintext hosts that may be accepted, and
// only when Policy.AllowInsecureLoopback is set for local tests.
const (
	loopbackIPv4 = "127.0.0.1"
	loopbackIPv6 = "::1"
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
// value is the shipping default and rejects every plaintext endpoint.
type Policy struct {
	// AllowInsecureLoopback additionally accepts http:// and ws:// on the
	// loopback addresses 127.0.0.1 and ::1. It exists for loopback tests only.
	AllowInsecureLoopback bool
}

// Endpoint is a validated companion broker endpoint.
type Endpoint struct {
	// URL is the validated endpoint with its original scheme.
	URL url.URL
	// Secure reports whether the endpoint is protected by TLS.
	Secure bool
	// Loopback reports whether the endpoint host is a local loopback address.
	Loopback bool
}

// ValidateEndpoint parses raw and enforces the transport security policy.
//
// Only https:// and wss:// endpoints are accepted. Plaintext http:// and ws://
// endpoints are accepted only on a loopback host when the caller opts in with
// policy.AllowInsecureLoopback, which exists so loopback tests can run without
// TLS. Credentials embedded in the URL are always rejected because the pairing
// token is supplied separately and stays in memory.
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
		if !loopback {
			return Endpoint{}, fmt.Errorf("%w: %q must use https or wss", ErrInsecureEndpoint, trimmed)
		}
		if !policy.AllowInsecureLoopback {
			return Endpoint{}, fmt.Errorf("%w: %q is a loopback test endpoint and needs AllowInsecureLoopback", ErrInsecureEndpoint, trimmed)
		}
		return Endpoint{URL: *parsed, Loopback: true}, nil
	default:
		return Endpoint{}, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidEndpoint, parsed.Scheme)
	}
}

// isLoopbackHost reports whether host is an explicit loopback address.
func isLoopbackHost(host string) bool {
	return host == loopbackIPv4 || host == loopbackIPv6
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
