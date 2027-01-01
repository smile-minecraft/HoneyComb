package main

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// gatewayHarness is a daemon that serves the local socket alone, so a test can
// switch the listener of paired devices on and off while it runs.
type gatewayHarness struct {
	t      *testing.T
	dir    string
	daemon *Daemon
	local  *client.LocalClient
}

// newGatewayHarness starts one daemon in dir without an -addr flag and connects
// a local client to its unix socket.
func newGatewayHarness(t *testing.T, dir string) *gatewayHarness {
	t.Helper()
	for name, value := range agenttest.Env("") {
		t.Setenv(name, value)
	}
	daemon, err := New(Config{
		DataDir:      dir,
		SocketPath:   filepath.Join(shortSocketDir(t), testSocketName),
		Version:      "test",
		DefaultAgent: "tester",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	declareTestAgent(t, daemon)
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	h := &gatewayHarness{t: t, dir: dir, daemon: daemon, local: local}
	t.Cleanup(h.close)
	return h
}

// close stops the daemon and its local client. It is safe to call twice, so a
// test can restart the daemon in the same directory before the cleanup runs.
func (h *gatewayHarness) close() {
	if h.local != nil {
		_ = h.local.Close()
		h.local = nil
	}
	if h.daemon != nil {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := h.daemon.Close(ctx); err != nil {
			h.t.Errorf("Close() error = %v", err)
		}
		h.daemon = nil
	}
}

// freeLoopbackAddr reserves a loopback address nobody serves, so a test can
// name the port the daemon binds without guessing one.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on a free loopback port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close the probe listener: %v", err)
	}
	return addr
}

// storedRemoteGateway reports what the settings file of one data directory holds.
func storedRemoteGateway(t *testing.T, dir string) remoteGatewaySettings {
	t.Helper()
	store, err := loadSettings(filepath.Join(dir, settingsFileName))
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	return store.RemoteGateway()
}

// daemonReportedNoError proves the listener that was stopped on purpose left
// nothing on the error channel of the daemon.
func daemonReportedNoError(t *testing.T, d *Daemon) {
	t.Helper()
	// serve returns as soon as the listener lets go, so give it a moment to
	// report anything it would have reported.
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-d.Errors():
		if err != nil {
			t.Fatalf("the daemon reported a listener that was stopped on purpose: %v", err)
		}
	default:
	}
}

// TestRemoteGatewayIsOffUntilItIsSwitchedOn is the switch of the listener of
// paired devices: a fresh data directory serves no listener at all, an address
// outside loopback is refused, and a switch on and off leaves the daemon and
// its error channel calm.
func TestRemoteGatewayIsOffUntilItIsSwitchedOn(t *testing.T) {
	h := newGatewayHarness(t, t.TempDir())
	ctx := testContext(t)

	status, err := h.local.RemoteGatewayGet(ctx)
	if err != nil {
		t.Fatalf("remoteGateway.get error = %v", err)
	}
	if status.Enabled || status.Listening || status.ListenAddr != "" || status.ManagedByFlag {
		t.Fatalf("the remote listener of a fresh data directory = %+v, want it off", status)
	}
	if status.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("the address a fresh data directory reports = %q, want %q", status.Address, DefaultRemoteGatewayAddress)
	}
	if got := h.daemon.Address(); got != "" {
		t.Fatalf("Address() = %q, want no remote listener", got)
	}

	// An address reachable from the network is refused, and so is a unix
	// socket: the listener of paired devices is a loopback TCP one.
	for _, addr := range []string{"0.0.0.0:7799", "::", "192.168.1.20:7799", "unix:///tmp/honeycombd.sock"} {
		if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err == nil {
			t.Errorf("remoteGateway.set accepted %q", addr)
		} else if code := rpcCode(err); code != client.CodeInvalidParams {
			t.Errorf("remoteGateway.set of %q error = %v, want invalid-params", addr, err)
		}
		if got := h.daemon.Address(); got != "" {
			t.Fatalf("a refused switch left the daemon serving %q", got)
		}
	}
	if stored := storedRemoteGateway(t, h.dir); stored.Enabled || stored.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("a refused switch was stored = %+v, want the setting untouched", stored)
	}

	// Switching the listener on binds the address and stores it.
	addr := freeLoopbackAddr(t)
	status, err = h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr})
	if err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}
	if !status.Enabled || !status.Listening || status.ListenAddr != addr || status.Address != addr || status.ManagedByFlag {
		t.Fatalf("remoteGateway.set status = %+v, want a listener on %s", status, addr)
	}
	if got := h.daemon.Address(); got != addr {
		t.Fatalf("Address() = %q, want %q", got, addr)
	}
	if stored := storedRemoteGateway(t, h.dir); !stored.Enabled || stored.Address != addr {
		t.Fatalf("the stored setting = %+v, want the listener on %s", stored, addr)
	}

	// Switching it off lets go of the port without a word on the error channel.
	status, err = h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: false})
	if err != nil {
		t.Fatalf("remoteGateway.set(off) error = %v", err)
	}
	if status.Enabled || status.Listening || status.ListenAddr != "" {
		t.Fatalf("remoteGateway.set(off) status = %+v, want no listener", status)
	}
	if status.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("the address of a switched off listener = %q, want %q", status.Address, DefaultRemoteGatewayAddress)
	}
	if got := h.daemon.Address(); got != "" {
		t.Fatalf("Address() after switching the listener off = %q, want none", got)
	}
	daemonReportedNoError(t, h.daemon)
	probe, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port %s is still bound after switching the listener off: %v", addr, err)
	}
	_ = probe.Close()
	if stored := storedRemoteGateway(t, h.dir); stored.Enabled {
		t.Fatalf("the stored setting = %+v, want the listener off", stored)
	}
}

// TestRemoteGatewayServesAPairedDeviceAfterAHotSwitch is the whole point of the
// switch: a listener that was off starts serving a phone without a restart, a
// listener switched off stops serving at once, and the next boot brings the
// listener back from the stored setting.
func TestRemoteGatewayServesAPairedDeviceAfterAHotSwitch(t *testing.T) {
	dir := t.TempDir()
	h := newGatewayHarness(t, dir)
	ctx := testContext(t)

	var project struct {
		ID string `json:"id"`
	}
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": projectFolder(t, "garden")})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}

	addr := freeLoopbackAddr(t)
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}

	// A phone pairs over the listener that was switched on while the daemon ran.
	raw, err = h.local.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "phone"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := callUnmarshal(raw, &code); err != nil {
		t.Fatal(err)
	}
	anon, err := client.NewLocalClient(client.LocalConfig{Address: addr})
	if err != nil {
		t.Fatalf("anonymous loopback client error = %v", err)
	}
	paired, err := anon.PairingExchange(ctx, code.Code, "phone")
	_ = anon.Close()
	if err != nil {
		t.Fatalf("pairing.exchange over the listener that was switched on error = %v", err)
	}
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               "http://" + addr,
		Token:                 paired.Token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	projects, err := remote.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("remote project.list = %+v, %v", projects, err)
	}

	// Switching the listener off takes the address away from the phone at once.
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: false}); err != nil {
		t.Fatalf("remoteGateway.set(off) error = %v", err)
	}
	daemonReportedNoError(t, h.daemon)
	if _, err := remote.Projects(ctx); err == nil {
		t.Fatal("a phone still reached the daemon after the listener was switched off")
	}

	// The next boot serves the listener again from the stored setting, and the
	// device that paired before keeps its token.
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}
	h.close()

	restarted := newGatewayHarness(t, dir)
	status, err := restarted.local.RemoteGatewayGet(ctx)
	if err != nil {
		t.Fatalf("remoteGateway.get after the restart error = %v", err)
	}
	if !status.Enabled || !status.Listening || status.ListenAddr != addr {
		t.Fatalf("the remote listener after the restart = %+v, want the stored %s", status, addr)
	}
	again, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               "http://" + addr,
		Token:                 paired.Token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if projects, err := again.Projects(ctx); err != nil || len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("remote project.list after the restart = %+v, %v", projects, err)
	}
}

// TestRemoteGatewayFlagOwnsTheListener pins the rule of the -addr flag: a daemon
// started with it serves that address for its whole boot, and the switch refuses
// to move a listener that is not its own to move.
func TestRemoteGatewayFlagOwnsTheListener(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)

	status, err := h.local.RemoteGatewayGet(ctx)
	if err != nil {
		t.Fatalf("remoteGateway.get error = %v", err)
	}
	if !status.ManagedByFlag || !status.Listening || status.ListenAddr != h.address {
		t.Fatalf("the remote listener of a daemon started with -addr = %+v, want %s", status, h.address)
	}
	if !status.Enabled || status.Address != "127.0.0.1:0" {
		t.Fatalf("the reported setting of a daemon started with -addr = %+v", status)
	}

	for _, update := range []client.RemoteGatewayUpdate{
		{Enabled: false},
		{Enabled: true, Address: freeLoopbackAddr(t)},
	} {
		_, err := h.local.RemoteGatewaySet(ctx, update)
		if err == nil {
			t.Fatalf("remoteGateway.set(%+v) moved a listener the -addr flag owns", update)
		}
		if !strings.Contains(err.Error(), "-addr") {
			t.Errorf("remoteGateway.set error = %v, want it to name the -addr flag", err)
		}
	}

	// The listener of the flag is untouched and nothing was stored.
	if got := h.daemon.Address(); got != h.address {
		t.Fatalf("Address() = %q, want the unchanged %q", got, h.address)
	}
	if stored := storedRemoteGateway(t, h.dir); stored.Enabled {
		t.Fatalf("a refused switch was stored = %+v, want the setting untouched", stored)
	}
	_, remote := h.pair("phone")
	if _, err := remote.Sessions(ctx, ""); err != nil {
		t.Fatalf("the listener of the -addr flag stopped serving: %v", err)
	}
}

// TestRemoteGatewayRefusesAnAddressAnotherProgramHolds proves a switch that can
// not bind keeps the listener that already works, and reports why.
func TestRemoteGatewayRefusesAnAddressAnotherProgramHolds(t *testing.T) {
	h := newGatewayHarness(t, t.TempDir())
	ctx := testContext(t)

	addr := freeLoopbackAddr(t)
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: addr}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}

	// Another program takes the second address, so the daemon can not serve it.
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on a second loopback port: %v", err)
	}
	defer func() { _ = held.Close() }()
	busy := held.Addr().String()

	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: busy}); err == nil {
		t.Fatalf("remoteGateway.set moved the listener to the address %s another program holds", busy)
	}
	status, err := h.local.RemoteGatewayGet(ctx)
	if err != nil {
		t.Fatalf("remoteGateway.get error = %v", err)
	}
	if !status.Listening || status.ListenAddr != addr {
		t.Fatalf("the remote listener after a refused switch = %+v, want the unchanged %s", status, addr)
	}
	if stored := storedRemoteGateway(t, h.dir); !stored.Enabled || stored.Address != addr {
		t.Fatalf("the stored setting after a refused switch = %+v, want the unchanged %s", stored, addr)
	}
	daemonReportedNoError(t, h.daemon)
}

// TestRemoteGatewayMovesToAnotherLoopbackAddress pins the third thing the
// switch does: it moves a listener that already serves one address to another
// one, and the old address stops answering.
func TestRemoteGatewayMovesToAnotherLoopbackAddress(t *testing.T) {
	h := newGatewayHarness(t, t.TempDir())
	ctx := testContext(t)

	first := freeLoopbackAddr(t)
	if _, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: first}); err != nil {
		t.Fatalf("remoteGateway.set error = %v", err)
	}
	second := freeLoopbackAddr(t)
	status, err := h.local.RemoteGatewaySet(ctx, client.RemoteGatewayUpdate{Enabled: true, Address: second})
	if err != nil {
		t.Fatalf("remoteGateway.set to the second address error = %v", err)
	}
	if !status.Listening || status.ListenAddr != second || status.Address != second {
		t.Fatalf("the moved remote listener = %+v, want %s", status, second)
	}
	daemonReportedNoError(t, h.daemon)
	probe, err := net.Listen("tcp", first)
	if err != nil {
		t.Fatalf("the old address %s is still bound after the move: %v", first, err)
	}
	_ = probe.Close()
}

// connectedClientRecord is one line of the gateway.clients answer.
type connectedClientRecord struct {
	Scope     string `json:"scope"`
	ClientID  string `json:"clientId"`
	Kind      string `json:"kind"`
	Transport string `json:"transport"`
	DeviceID  string `json:"deviceId"`
}

// One daemon serves several clients at the same time. The studio, the command
// line, the lead agent of a project and a paired phone all reach it at once,
// each is resolved to its own caller scope, and gateway.clients lists every one
// of them. The phone is refused that list, because a paired device is held to
// its allow-list.
func TestSeveralClientsShareOneDaemonAtOnce(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)

	callers := []struct {
		name  string
		scope protocol.CallerScope
		id    string
	}{
		{"studio", protocol.CallerScopeLocalStudio, "studio-window"},
		{"cli", protocol.CallerScopeLocalCLI, "hc"},
		{"lead agent", protocol.CallerScopeLocalLeadAgent, "lead"},
	}
	for _, tc := range callers {
		local, err := client.NewLocalClient(client.LocalConfig{
			SocketPath:  h.daemon.SocketPath(),
			CallerScope: tc.scope,
			ClientID:    tc.id,
			SessionID:   "session-" + tc.id,
		})
		if err != nil {
			t.Fatalf("NewLocalClient(%s) error = %v", tc.name, err)
		}
		t.Cleanup(func() { _ = local.Close() })
		if _, err := local.Health(ctx); err != nil {
			t.Fatalf("the %s calling system.health error = %v", tc.name, err)
		}
	}

	paired, remote := h.pair("phone")
	if _, err := remote.Health(ctx); err != nil {
		t.Fatalf("the paired phone calling system.health error = %v", err)
	}

	raw, err := h.local.Call(ctx, client.MethodClientsList, map[string]any{})
	if err != nil {
		t.Fatalf("clients.list error = %v", err)
	}
	var connected []connectedClientRecord
	if err := callUnmarshal(raw, &connected); err != nil {
		t.Fatalf("decode the connected clients: %v", err)
	}
	byScope := map[string][]connectedClientRecord{}
	for _, one := range connected {
		byScope[one.Scope] = append(byScope[one.Scope], one)
	}
	for _, tc := range callers {
		listed := byScope[string(tc.scope)]
		found := false
		for _, one := range listed {
			if one.ClientID == tc.id && one.Transport == "local" && one.DeviceID == "" {
				found = true
			}
		}
		if !found {
			t.Errorf("the %s (client %q) is not listed with scope %q: %+v", tc.name, tc.id, tc.scope, connected)
		}
	}
	phones := byScope[string(protocol.CallerScopePairedMobile)]
	if len(phones) != 1 {
		t.Fatalf("paired clients = %+v, want the one phone", phones)
	}
	if phones[0].DeviceID != paired.DeviceID || phones[0].Transport != "paired" {
		t.Fatalf("the paired client = %+v, want device %q on the paired transport", phones[0], paired.DeviceID)
	}

	// A phone is held to the allow-list, so the list of the clients of this
	// computer stays on the trusted local socket.
	if _, err := remote.Call(ctx, client.MethodClientsList, map[string]any{}); err == nil {
		t.Fatal("a paired device listed the clients of this computer")
	}
	if _, err := remote.Call(ctx, "gateway.clients", map[string]any{}); err == nil {
		t.Fatal("a paired device listed the clients of the gateway it arrived through")
	}
}
