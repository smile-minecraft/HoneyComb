package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateListenAddr(t *testing.T) {
	cases := []struct {
		name    string
		cfg     ListenConfig
		wantErr bool
	}{
		{name: "loopback v4", cfg: ListenConfig{Addr: "127.0.0.1:8080"}},
		{name: "loopback v6", cfg: ListenConfig{Addr: "[::1]:8080"}},
		{name: "localhost", cfg: ListenConfig{Addr: "localhost:8080"}},
		{name: "unix socket", cfg: ListenConfig{Addr: "unix:///tmp/honeycomb.sock"}},
		{name: "wildcard v4 rejected", cfg: ListenConfig{Addr: "0.0.0.0:8080"}, wantErr: true},
		{name: "wildcard v6 rejected", cfg: ListenConfig{Addr: "[::]:8080"}, wantErr: true},
		{name: "lan address rejected", cfg: ListenConfig{Addr: "192.168.1.10:8080"}, wantErr: true},
		{name: "remote without auth rejected", cfg: ListenConfig{Addr: "192.168.1.10:8080", AllowRemote: true}, wantErr: true},
		{name: "remote with auth opted in", cfg: ListenConfig{Addr: "192.168.1.10:8080", AllowRemote: true, AuthEnabled: true}},
		{name: "wildcard with auth opted in", cfg: ListenConfig{Addr: "0.0.0.0:8080", AllowRemote: true, AuthEnabled: true}},
		{name: "empty rejected", cfg: ListenConfig{Addr: ""}, wantErr: true},
		{name: "garbage rejected", cfg: ListenConfig{Addr: "not-an-address"}, wantErr: true},
		{name: "unix without path rejected", cfg: ListenConfig{Addr: "unix://"}, wantErr: true},
		{name: "pipe rejected", cfg: ListenConfig{Addr: "pipe://honeycomb"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateListenAddr(tc.cfg)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateListenAddr(%+v) = nil, want error", tc.cfg)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateListenAddr(%+v) = %v, want nil", tc.cfg, err)
			}
		})
	}
}

func TestListenLocalLoopbackAndUnix(t *testing.T) {
	l, err := ListenLocal(ListenConfig{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	_ = l.Close()

	if _, err := ListenLocal(ListenConfig{Addr: "0.0.0.0:0"}); err == nil {
		t.Fatalf("ListenLocal(0.0.0.0) succeeded, want refusal")
	}

	sock := shortSocketPath(t)
	ul, err := ListenLocal(ListenConfig{Addr: "unix://" + sock})
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	_ = ul.Close()

	if _, err := ListenLocal(ListenConfig{Addr: "pipe://honeycomb"}); err == nil ||
		!strings.Contains(err.Error(), "pipe://") || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("ListenLocal(pipe://) err = %v, want a clear unsupported-scheme refusal", err)
	}
}

// TestListenLocalLeavesANonSocketFileAlone proves a regular file at the socket
// path is never removed to make room for the listener.
func TestListenLocalLeavesANonSocketFileAlone(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(plain, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenLocal(ListenConfig{Addr: "unix://" + plain}); err == nil {
		t.Fatal("ListenLocal replaced a regular file")
	}
	if raw, err := os.ReadFile(plain); err != nil || string(raw) != "keep me" {
		t.Fatalf("the regular file was touched: %q, %v", raw, err)
	}
}
