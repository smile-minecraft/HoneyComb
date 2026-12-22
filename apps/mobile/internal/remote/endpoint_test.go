package remote

import (
	"errors"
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
