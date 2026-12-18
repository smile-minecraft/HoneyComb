package remote

import (
	"errors"
	"net/url"
	"testing"
)

// embeddedCredentialsURL builds an endpoint that carries a user info section.
// ValidateEndpoint must reject it because the pairing credential is supplied
// separately and never embedded in the address.
func embeddedCredentialsURL() string {
	parsed := url.URL{
		Scheme: "https",
		Host:   "broker.example",
		User:   url.UserPassword("pairing-session", "test"),
	}
	return parsed.String()
}

func TestValidateEndpoint(t *testing.T) {
	loopbackPolicy := Policy{AllowInsecureLoopback: true}
	cases := []struct {
		name         string
		raw          string
		policy       Policy
		wantErr      error
		wantSecure   bool
		wantLoopback bool
		wantScheme   string
		wantHost     string
	}{
		{
			name: "tailscale https endpoint", raw: "https://honeycomb.tailnet-1a2b.ts.net",
			wantSecure: true, wantScheme: "https", wantHost: "honeycomb.tailnet-1a2b.ts.net",
		},
		{
			name: "tailscale wss endpoint", raw: "wss://honeycomb.tailnet-1a2b.ts.net/stream",
			wantSecure: true, wantScheme: "wss", wantHost: "honeycomb.tailnet-1a2b.ts.net",
		},
		{
			name: "https endpoint with port", raw: "https://100.64.0.7:8443",
			wantSecure: true, wantScheme: "https", wantHost: "100.64.0.7",
		},
		{
			name: "scheme is case folded", raw: "HTTPS://broker.example",
			wantSecure: true, wantScheme: "https", wantHost: "broker.example",
		},
		{
			name: "https loopback stays tls", raw: "https://127.0.0.1:8443",
			wantSecure: true, wantLoopback: true, wantScheme: "https", wantHost: "127.0.0.1",
		},
		{
			name: "plaintext http on a private host", raw: "http://honeycomb.tailnet-1a2b.ts.net",
			wantErr: ErrInsecureEndpoint,
		},
		{
			name: "plaintext ws on a private host", raw: "ws://100.64.0.7:8443",
			wantErr: ErrInsecureEndpoint,
		},
		{
			name: "plaintext ws on a private host with loopback policy", raw: "ws://100.64.0.7:8443",
			policy: loopbackPolicy, wantErr: ErrInsecureEndpoint,
		},
		{
			name: "loopback http needs the opt in", raw: "http://127.0.0.1:8443",
			wantErr: ErrInsecureEndpoint,
		},
		{
			name: "loopback ws needs the opt in", raw: "ws://[::1]:8443/stream",
			wantErr: ErrInsecureEndpoint,
		},
		{
			name: "loopback http with the opt in", raw: "http://127.0.0.1:8443",
			policy: loopbackPolicy, wantLoopback: true, wantScheme: "http", wantHost: "127.0.0.1",
		},
		{
			name: "loopback ipv6 ws with the opt in", raw: "ws://[::1]:8443/stream",
			policy: loopbackPolicy, wantLoopback: true, wantScheme: "ws", wantHost: "::1",
		},
		{
			name: "embedded credentials", raw: embeddedCredentialsURL(),
			wantErr: ErrInvalidEndpoint,
		},
		{name: "empty address", raw: "   ", wantErr: ErrInvalidEndpoint},
		{name: "missing host", raw: "https://", wantErr: ErrInvalidEndpoint},
		{name: "bare host without scheme", raw: "broker.example", wantErr: ErrInvalidEndpoint},
		{name: "unsupported scheme", raw: "ftp://broker.example", wantErr: ErrInvalidEndpoint},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, err := ValidateEndpoint(tc.raw, tc.policy)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ValidateEndpoint(%q) error = %v, want %v", tc.raw, err, tc.wantErr)
				}
				if !endpoint.IsZero() {
					t.Fatalf("ValidateEndpoint(%q) returned %q despite the error", tc.raw, endpoint.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateEndpoint(%q) unexpected error: %v", tc.raw, err)
			}
			if endpoint.IsZero() {
				t.Fatalf("ValidateEndpoint(%q) returned a zero endpoint", tc.raw)
			}
			if endpoint.Secure != tc.wantSecure {
				t.Errorf("Secure = %t, want %t", endpoint.Secure, tc.wantSecure)
			}
			if endpoint.Loopback != tc.wantLoopback {
				t.Errorf("Loopback = %t, want %t", endpoint.Loopback, tc.wantLoopback)
			}
			if endpoint.URL.Scheme != tc.wantScheme {
				t.Errorf("scheme = %q, want %q", endpoint.URL.Scheme, tc.wantScheme)
			}
			if endpoint.URL.Hostname() != tc.wantHost {
				t.Errorf("host = %q, want %q", endpoint.URL.Hostname(), tc.wantHost)
			}
		})
	}
}

func TestEndpointStreamURLCarriesLastSeq(t *testing.T) {
	loopbackPolicy := Policy{AllowInsecureLoopback: true}
	cases := []struct {
		name    string
		raw     string
		policy  Policy
		lastSeq int64
		want    string
	}{
		{
			name: "first subscription has no last_seq", raw: "wss://broker.tailnet.ts.net/stream",
			lastSeq: 0, want: "https://broker.tailnet.ts.net/stream",
		},
		{
			name: "reconnect asks for replay", raw: "wss://broker.tailnet.ts.net/stream",
			lastSeq: 42, want: "https://broker.tailnet.ts.net/stream?last_seq=42",
		},
		{
			name: "https endpoint keeps its path", raw: "https://broker.tailnet.ts.net/companion/events",
			lastSeq: 7, want: "https://broker.tailnet.ts.net/companion/events?last_seq=7",
		},
		{
			name: "existing query parameters are kept", raw: "https://broker.tailnet.ts.net/stream?stream=plans",
			lastSeq: 3, want: "https://broker.tailnet.ts.net/stream?last_seq=3&stream=plans",
		},
		{
			name: "loopback ws maps to http", raw: "ws://127.0.0.1:8443/stream",
			policy: loopbackPolicy, lastSeq: 5, want: "http://127.0.0.1:8443/stream?last_seq=5",
		},
		{
			name: "negative sequence is not attached", raw: "https://broker.tailnet.ts.net/stream",
			lastSeq: -1, want: "https://broker.tailnet.ts.net/stream",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, err := ValidateEndpoint(tc.raw, tc.policy)
			if err != nil {
				t.Fatalf("ValidateEndpoint(%q): %v", tc.raw, err)
			}
			streamURL := endpoint.StreamURL(tc.lastSeq)
			if got := streamURL.String(); got != tc.want {
				t.Fatalf("StreamURL(%d) = %q, want %q", tc.lastSeq, got, tc.want)
			}
		})
	}
}
