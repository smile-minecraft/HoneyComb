package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/serviceinstall"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The status of a home directory no service was installed in says so, and the
// command still succeeds: a person asking where the service stands is not an
// error.
func TestServiceCommandReportsAFreshHome(t *testing.T) {
	if serviceinstall.Detect() == serviceinstall.KindUnsupported {
		t.Fatalf("this platform (%s) has no per-user service manager the command can report", runtime.GOOS)
	}
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runServiceCommand([]string{
		"status",
		"-home", home,
		"-data-dir", filepath.Join(home, serviceinstall.DefaultDataDirName),
		"-binary", filepath.Join(home, "honeycombd"),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("service status = %d, want 0: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"service   not installed",
		"label     " + serviceinstall.DefaultLabel,
		"daemon    " + filepath.Join(home, "honeycombd"),
		"data dir  " + filepath.Join(home, serviceinstall.DefaultDataDirName),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout = %q, want it to contain %q", out, want)
		}
	}
	if !strings.Contains(out, home) {
		t.Errorf("stdout = %q, want the unit file of this home directory in it", out)
	}
}

// The same answer as one JSON document, which is what a screen reads.
func TestServiceCommandJSONStatus(t *testing.T) {
	if serviceinstall.Detect() == serviceinstall.KindUnsupported {
		t.Fatalf("this platform (%s) has no per-user service manager the command can report", runtime.GOOS)
	}
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runServiceCommand([]string{"status", "-json", "-home", home}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("service status --json = %d, want 0: %s", code, stderr.String())
	}
	var status serviceinstall.Status
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
		t.Fatalf("decode the status: %v (stdout = %q)", err, stdout.String())
	}
	if status.Installed || status.Loaded {
		t.Fatalf("status = %+v, want a home directory with no service", status)
	}
	if status.Kind != serviceinstall.Detect() {
		t.Fatalf("status kind = %q, want %q", status.Kind, serviceinstall.Detect())
	}
	if status.Label != serviceinstall.DefaultLabel {
		t.Fatalf("status label = %q, want %q", status.Label, serviceinstall.DefaultLabel)
	}
}

// A verb the command does not have, and a missing verb, are usage errors: they
// are refused with the exit code of a usage error, not reported as a failure of
// the service manager.
func TestServiceCommandUsage(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"no verb", nil},
		{"unknown verb", []string{"start"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := append(append([]string{}, tc.args...), "-home", t.TempDir())
			if code := runServiceCommand(args, &stdout, &stderr); code != 2 {
				t.Fatalf("service %v = %d, want 2: %s", tc.args, code, stderr.String())
			}
			if stderr.Len() == 0 {
				t.Fatal("stderr is empty, want the usage the caller has to see")
			}
		})
	}
}

// The address hint is refused at startup when it names no host a device could
// dial, so a wildcard never becomes what a screen tells a phone to use.
func TestPairingAddressHintRefusesAWildcard(t *testing.T) {
	t.Cleanup(func() { _ = setPairingAddressHint("") })
	if err := setPairingAddressHint("192.168.1.20"); err != nil {
		t.Fatalf("setPairingAddressHint() = %v, want nil", err)
	}
	for _, refused := range []string{"0.0.0.0:7727", "::", "*:7727", "http://192.168.1.20:7727", "192.168.1.20:0"} {
		if err := setPairingAddressHint(refused); err == nil {
			t.Fatalf("setPairingAddressHint(%q) = nil, want a refusal", refused)
		}
	}
	// A refused hint leaves the one this boot was started with alone.
	if got := pairingAddress(); got != "192.168.1.20" {
		t.Fatalf("pairingAddress() = %q, want the earlier hint", got)
	}
}

// The hint is what a phone is told to dial; the listener stays on the loopback
// address, and pairing.hint reports both so a screen can show the difference.
func TestPairingHintReportsTheAddressADeviceDials(t *testing.T) {
	t.Cleanup(func() { _ = setPairingAddressHint("") })
	if err := setPairingAddressHint("192.168.1.20"); err != nil {
		t.Fatalf("setPairingAddressHint() = %v", err)
	}
	h := newGatewayHarness(t, t.TempDir())
	ctx := testContext(t)
	addr := freeLoopbackAddr(t)
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}
	raw, err := h.local.Call(ctx, client.MethodPairingHint, map[string]any{})
	if err != nil {
		t.Fatalf("pairing.hint error = %v", err)
	}
	var hint client.PairingHint
	if err := json.Unmarshal(raw, &hint); err != nil {
		t.Fatalf("decode the pairing hint: %v", err)
	}
	port := addr[strings.LastIndex(addr, ":")+1:]
	if hint.PairingAddress != "192.168.1.20:"+port {
		t.Fatalf("pairing address = %q, want the hint with the port of the listener (%s)", hint.PairingAddress, port)
	}
	// The listener of paired devices is still loopback: the hint is a hint and
	// nothing was bound on it.
	if hint.ListenAddress != addr || !hint.Listening {
		t.Fatalf("hint = %+v, want the loopback listener %q reported as bound", hint, addr)
	}
	if !strings.HasPrefix(hint.ListenAddress, "127.0.0.1:") {
		t.Fatalf("listen address = %q, want a loopback address", hint.ListenAddress)
	}
	if hint.Note == "" {
		t.Error("the hint carries no note, want the sentence a screen shows beside a code")
	}
}
