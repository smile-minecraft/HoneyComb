package remote

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestValidateEndpointAcceptsTLSAnywhere(t *testing.T) {
	cases := []string{
		"https://hive.example:7788",
		"wss://hive.example:7788/companion",
		"HTTPS://Hive.Example/path",
	}
	for _, raw := range cases {
		endpoint, err := ValidateEndpoint(raw, Policy{})
		if err != nil {
			t.Fatalf("ValidateEndpoint(%q) error = %v", raw, err)
		}
		if !endpoint.Secure {
			t.Errorf("ValidateEndpoint(%q).Secure = false, want true", raw)
		}
		if endpoint.Loopback {
			t.Errorf("ValidateEndpoint(%q).Loopback = true, want false", raw)
		}
	}
}

func TestValidateEndpointRejectsPlaintextOutsideLoopback(t *testing.T) {
	for _, raw := range []string{"http://hive.example:7788", "ws://192.168.1.20:7788", "http://10.0.0.5"} {
		_, err := ValidateEndpoint(raw, Policy{AllowInsecureLoopback: true})
		if !errors.Is(err, ErrInsecureEndpoint) {
			t.Errorf("ValidateEndpoint(%q) error = %v, want %v", raw, err, ErrInsecureEndpoint)
		}
	}
}

func TestValidateEndpointGatesLoopbackWithThePolicy(t *testing.T) {
	cases := []string{"http://127.0.0.1:7788", "http://[::1]:7788", "ws://127.0.0.1:7788"}
	for _, raw := range cases {
		if _, err := ValidateEndpoint(raw, Policy{}); !errors.Is(err, ErrInsecureEndpoint) {
			t.Errorf("ValidateEndpoint(%q) without policy error = %v, want %v", raw, err, ErrInsecureEndpoint)
		}
		endpoint, err := ValidateEndpoint(raw, Policy{AllowInsecureLoopback: true})
		if err != nil {
			t.Fatalf("ValidateEndpoint(%q) with policy error = %v", raw, err)
		}
		if endpoint.Secure || !endpoint.Loopback {
			t.Errorf("ValidateEndpoint(%q) = secure %v loopback %v, want secure false loopback true", raw, endpoint.Secure, endpoint.Loopback)
		}
	}
}

// TestValidateEndpointAcceptsTheLoopbackHostName covers the host a browser
// names the loopback by: the companion web page is served on the origin of the
// daemon, and a browser reports that origin as http://localhost:<port> as often
// as by address. It is a loopback host like 127.0.0.1, so the policy that opens
// a loopback test endpoint opens it too.
func TestValidateEndpointAcceptsTheLoopbackHostName(t *testing.T) {
	for _, raw := range []string{"http://localhost:7788", "ws://localhost:7788"} {
		if _, err := ValidateEndpoint(raw, Policy{}); !errors.Is(err, ErrInsecureEndpoint) {
			t.Errorf("ValidateEndpoint(%q) without policy error = %v, want %v", raw, err, ErrInsecureEndpoint)
		}
		endpoint, err := ValidateEndpoint(raw, Policy{AllowInsecureLoopback: true})
		if err != nil {
			t.Fatalf("ValidateEndpoint(%q) with policy error = %v", raw, err)
		}
		if endpoint.Secure || !endpoint.Loopback {
			t.Errorf("ValidateEndpoint(%q) = secure %v loopback %v, want secure false loopback true", raw, endpoint.Secure, endpoint.Loopback)
		}
	}
}

// TestSameOriginCoversTheOriginOfThePage proves the browser exemption of
// ValidateEndpoint: a plaintext endpoint that is the origin the page was served
// from is the daemon the page talks to, and the ws form of that origin is the
// same origin. Nothing else becomes plaintext, and a native build, which has no
// page, takes no exemption at all.
func TestSameOriginCoversTheOriginOfThePage(t *testing.T) {
	const origin = "http://127.0.0.1:7788"
	accepted := []string{
		"http://127.0.0.1:7788",
		"http://127.0.0.1:7788/",
		"HTTP://127.0.0.1:7788",
		"ws://127.0.0.1:7788",
	}
	for _, raw := range accepted {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) error = %v", raw, err)
		}
		if !sameOrigin(parsed, origin) {
			t.Errorf("sameOrigin(%q, %q) = false, want true", raw, origin)
		}
	}
	refused := []string{
		"http://127.0.0.1:7789",
		"http://127.0.0.1",
		"http://localhost:7788",
		"http://192.168.1.20:7788",
		"https://127.0.0.1:7788",
	}
	for _, raw := range refused {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) error = %v", raw, err)
		}
		if sameOrigin(parsed, origin) {
			t.Errorf("sameOrigin(%q, %q) = true, want false", raw, origin)
		}
	}
	if sameOrigin(&url.URL{Scheme: "http", Host: "127.0.0.1:7788"}, "") {
		t.Error("sameOrigin() accepted a page with no origin")
	}
	if got := pageOrigin(); got != "" {
		t.Errorf("pageOrigin() = %q on a native build, want empty", got)
	}
}

// TestSameOriginIgnoresTheDefaultPortOfTheScheme keeps the browser exemption
// from depending on how a browser writes an origin: it leaves the default port
// of the scheme out, and an endpoint that spells it out is the same origin.
func TestSameOriginIgnoresTheDefaultPortOfTheScheme(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		origin string
	}{
		{raw: "http://hive.example:80", origin: "http://hive.example"},
		{raw: "ws://hive.example:80", origin: "http://hive.example"},
		{raw: "https://hive.example:443", origin: "https://hive.example"},
		{raw: "wss://hive.example:443", origin: "https://hive.example"},
	} {
		parsed, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) error = %v", tc.raw, err)
		}
		if !sameOrigin(parsed, tc.origin) {
			t.Errorf("sameOrigin(%q, %q) = false, want true", tc.raw, tc.origin)
		}
	}
	if sameOrigin(&url.URL{Scheme: "http", Host: "hive.example:8080"}, "http://hive.example") {
		t.Error("sameOrigin() ignored a port that is not the default of its scheme")
	}
}

func TestValidateEndpointRejectsCredentialsAndMalformedAddresses(t *testing.T) {
	for _, raw := range []string{
		"",
		"   ",
		"https://",
		"https://user:not-a-real-pass@hive.example:7788",
		"wss://user@hive.example/ws",
		"ftp://hive.example",
		"hive.example:7788",
		"://bad",
	} {
		_, err := ValidateEndpoint(raw, Policy{AllowInsecureLoopback: true})
		if !errors.Is(err, ErrInvalidEndpoint) {
			t.Errorf("ValidateEndpoint(%q) error = %v, want %v", raw, err, ErrInvalidEndpoint)
		}
		if err != nil && strings.Contains(err.Error(), "not-a-real-pass") {
			t.Errorf("ValidateEndpoint(%q) leaked the credential: %v", raw, err)
		}
	}
}

func TestGatewayRoutesStayOnTheValidatedOrigin(t *testing.T) {
	endpoint, err := ValidateEndpoint("wss://hive.example:7788/some/path?token=leak#frag", Policy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	if got := endpoint.HTTPBase(); got != "https://hive.example:7788" {
		t.Errorf("HTTPBase() = %q, want the origin", got)
	}
	rpc := endpoint.RPCURL()
	if rpc.String() != "https://hive.example:7788/rpc" {
		t.Errorf("RPCURL() = %q, want %q", rpc.String(), "https://hive.example:7788/rpc")
	}
	socket := endpoint.SocketURL(0)
	if socket.String() != "wss://hive.example:7788/ws" {
		t.Errorf("SocketURL(0) = %q, want %q", socket.String(), "wss://hive.example:7788/ws")
	}
	if socket.RawQuery != "" {
		t.Errorf("SocketURL(0) query = %q, want empty", socket.RawQuery)
	}
}

func TestSocketURLCarriesLastSeq(t *testing.T) {
	endpoint, err := ValidateEndpoint("https://hive.example:7788", Policy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint() error = %v", err)
	}
	got := endpoint.SocketURL(42)
	if got.Scheme != "wss" {
		t.Errorf("SocketURL(42).Scheme = %q, want wss", got.Scheme)
	}
	if got.Query().Get(LastSeqParam) != "42" {
		t.Errorf("SocketURL(42) = %q, want %s=42", got.String(), LastSeqParam)
	}
	if zero := endpoint.SocketURL(0); zero.Query().Get(LastSeqParam) != "" {
		t.Errorf("SocketURL(0) = %q, want no %s", zero.String(), LastSeqParam)
	}
	loopback, err := ValidateEndpoint("http://127.0.0.1:7788", Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint(loopback) error = %v", err)
	}
	if got := loopback.SocketURL(0); got.Scheme != "ws" {
		t.Errorf("loopback SocketURL().Scheme = %q, want ws", got.Scheme)
	}
}

func TestCanonicalOriginPreservesIPv6BracketsAndRejectsSpoofedOrigins(t *testing.T) {
	if got := canonicalOrigin("http", "[::1]:80"); got != "http://[::1]" {
		t.Errorf("canonicalOrigin(http, [::1]:80) = %q, want http://[::1]", got)
	}
	if got := canonicalOrigin("https", "[::1]:443"); got != "https://[::1]" {
		t.Errorf("canonicalOrigin(https, [::1]:443) = %q, want https://[::1]", got)
	}
	parsed, err := url.Parse("http://[::1]:80")
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if !sameOrigin(parsed, "http://[::1]") {
		t.Error("sameOrigin(http://[::1]:80, http://[::1]) = false, want true")
	}
	for _, spoof := range []string{
		"http://localhost:7788.evil.com",
		"http://localhost.evil.com:7788",
		"http://localhost:7788@evil.com",
	} {
		if u, err := url.Parse(spoof); err == nil && sameOrigin(u, "http://localhost:7788") {
			t.Errorf("sameOrigin(%q, http://localhost:7788) = true, want false", spoof)
		}
		if _, err := ValidateEndpoint(spoof, Policy{}); err == nil {
			t.Errorf("ValidateEndpoint(%q) succeeded, want rejection", spoof)
		}
	}
	if u, _ := url.Parse("http://localhost:7788"); sameOrigin(u, "null") {
		t.Error("sameOrigin with opaque null origin = true, want false")
	}
}
