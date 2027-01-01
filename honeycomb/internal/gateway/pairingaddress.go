package gateway

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// A pairing address is the address a device is told to dial to reach this
// computer: a LAN address, a tailscale name or whatever the person configured.
// It is a hint for the screen that shows the pairing code and nothing else.
//
// The listener stays on the loopback address the gateway validated (see
// ListenLocal): the hint is never bound, never widened into the listen address
// and never added to the origin whitelist, so telling a phone which address to
// dial cannot make the daemon reachable from the network it sits on.
const pairingAddressHint = "this is the address a device dials; the daemon keeps listening on loopback only"

// ValidatePairingAddress checks the external address hint of a daemon. An empty
// hint means no hint was configured and is valid. Anything else must name a
// host a device could dial - a name or an address, with an optional port - and
// must never be a wildcard: "0.0.0.0" and "::" name no host at all, so a hint
// that carries one is a mistake the caller has to see instead of a screen that
// tells a phone to dial nothing.
func ValidatePairingAddress(addr string) error {
	_, _, err := splitPairingAddress(addr)
	return err
}

// NormalizePairingAddress returns the hint in host:port form, filling the port
// of defaultPort when the hint names none. An empty hint stays empty, which is
// what a daemon without one reports.
func NormalizePairingAddress(addr, defaultPort string) (string, error) {
	host, port, err := splitPairingAddress(addr)
	if err != nil {
		return "", err
	}
	if host == "" {
		return "", nil
	}
	if port == "" {
		port = strings.TrimSpace(defaultPort)
	}
	if port == "" {
		return "", fmt.Errorf("a pairing address needs a port: %q names none", strings.TrimSpace(addr))
	}
	if err := checkPort(port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, port), nil
}

// PairingAddressHint explains what a pairing address is, so a caller that shows
// one beside a pairing code can say what it means.
func PairingAddressHint() string { return pairingAddressHint }

// splitPairingAddress parses the hint into its host and its optional port.
func splitPairingAddress(addr string) (host, port string, err error) {
	raw := strings.TrimSpace(addr)
	if raw == "" {
		return "", "", nil
	}
	if strings.Contains(raw, "://") {
		return "", "", fmt.Errorf("a pairing address is a host with an optional port, not a URL: %q", raw)
	}
	if strings.ContainsAny(raw, "/?#@ ") {
		return "", "", fmt.Errorf("a pairing address is a host with an optional port: %q", raw)
	}
	if h, p, splitErr := net.SplitHostPort(raw); splitErr == nil {
		host, port = h, p
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host = raw[1 : len(raw)-1]
	} else {
		// A bare address or name, with no port at all. A name that carries a
		// colon is not one this hint can read, because it is neither a literal
		// IPv6 address nor host:port.
		if strings.Contains(raw, ":") && net.ParseIP(raw) == nil {
			return "", "", fmt.Errorf("a pairing address is a host with an optional port: %q", raw)
		}
		host = raw
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", "", fmt.Errorf("a pairing address needs a host: %q", raw)
	}
	if wildcardHost(host) {
		return "", "", fmt.Errorf("a pairing address names the host a device dials, not the wildcard %q", host)
	}
	if port != "" {
		if err := checkPort(port); err != nil {
			return "", "", err
		}
	}
	return host, port, nil
}

// wildcardHost reports whether host is an address that names no host a device
// could dial: the unspecified address of either family, or the "*" some
// interfaces accept for it.
func wildcardHost(host string) bool {
	trimmed := strings.Trim(host, "[]")
	if trimmed == "*" {
		return true
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		return ip.IsUnspecified()
	}
	return false
}

// checkPort holds the port of a hint to the range a TCP port can be dialled on.
func checkPort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 {
		return fmt.Errorf("a pairing address port is a number between 1 and 65535: %q", port)
	}
	return nil
}
