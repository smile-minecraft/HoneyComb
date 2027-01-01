package gateway

import (
	"strings"
	"testing"
)

// A pairing address is a hint a screen shows beside a pairing code, so it names
// a host a device could dial and never the wildcard that names no host at all.
func TestValidatePairingAddress(t *testing.T) {
	valid := []string{
		"",
		"   ",
		"192.168.1.20",
		"192.168.1.20:7727",
		"honeycomb.local:7727",
		"my-laptop.tailnet.ts.net",
		"100.64.1.7:7727",
		"fd00::1",
		"[fd00::1]:7727",
	}
	for _, addr := range valid {
		if err := ValidatePairingAddress(addr); err != nil {
			t.Errorf("ValidatePairingAddress(%q) = %v, want nil", addr, err)
		}
	}
	refused := []struct {
		addr string
		want string
	}{
		{"0.0.0.0", "wildcard"},
		{"0.0.0.0:7727", "wildcard"},
		{"::", "wildcard"},
		{"[::]:7727", "wildcard"},
		{"*", "wildcard"},
		{"*:7727", "wildcard"},
		{"http://192.168.1.20:7727", "not a URL"},
		{"192.168.1.20/lan", "host with an optional port"},
		{":7727", "needs a host"},
		{"192.168.1.20:0", "port"},
		{"192.168.1.20:70000", "port"},
		{"192.168.1.20:telnet", "port"},
		{"host name", "host with an optional port"},
	}
	for _, tc := range refused {
		err := ValidatePairingAddress(tc.addr)
		if err == nil {
			t.Errorf("ValidatePairingAddress(%q) = nil, want an error naming %q", tc.addr, tc.want)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ValidatePairingAddress(%q) = %v, want an error naming %q", tc.addr, err, tc.want)
		}
	}
}

func TestNormalizePairingAddress(t *testing.T) {
	cases := []struct {
		addr        string
		defaultPort string
		want        string
	}{
		{"192.168.1.20", "7727", "192.168.1.20:7727"},
		{"192.168.1.20:8080", "7727", "192.168.1.20:8080"},
		{"honeycomb.local", "7727", "honeycomb.local:7727"},
		{"fd00::1", "7727", "[fd00::1]:7727"},
		{"", "7727", ""},
	}
	for _, tc := range cases {
		got, err := NormalizePairingAddress(tc.addr, tc.defaultPort)
		if err != nil {
			t.Fatalf("NormalizePairingAddress(%q, %q) = %v", tc.addr, tc.defaultPort, err)
		}
		if got != tc.want {
			t.Errorf("NormalizePairingAddress(%q, %q) = %q, want %q", tc.addr, tc.defaultPort, got, tc.want)
		}
	}
	if _, err := NormalizePairingAddress("honeycomb.local", ""); err == nil {
		t.Error("NormalizePairingAddress with no port anywhere = nil error, want a refusal")
	}
}

// The hint is never a listener: the address a phone is told to dial would be
// refused as a listen address, because the daemon serves loopback alone.
func TestPairingAddressIsNotAListenAddress(t *testing.T) {
	hint := "192.168.1.20:7727"
	if err := ValidatePairingAddress(hint); err != nil {
		t.Fatalf("the hint %q is refused: %v", hint, err)
	}
	if err := ValidateListenAddr(ListenConfig{Addr: hint, AuthEnabled: true}); err == nil {
		t.Fatalf("ValidateListenAddr(%q) = nil, want a refusal: the hint must never be bound", hint)
	}
	if hint := PairingAddressHint(); hint == "" {
		t.Error("PairingAddressHint() is empty, want the sentence a screen shows beside a code")
	}
}
