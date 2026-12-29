package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// requireDaemonTerminal skips a test on a computer that can not open a terminal
// at all, such as a sandbox without /dev/ptmx. Everything the test proves after
// this point needs a real shell of this computer to drive.
func requireDaemonTerminal(t *testing.T, d *Daemon) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the terminal of this test is a POSIX shell")
	}
	session, err := d.pty.Start(pty.StartRequest{Command: defaultShell(), Dir: t.TempDir()})
	if err != nil {
		t.Skipf("this computer can not open a terminal: %v", err)
	}
	_ = session.Close()
}

// dialTerminalStream dials /pty/{id} of the remote listener with the token of a
// paired device and returns the HTTP answer of the gateway. A gateway that
// hands out a stream fails the test: none of its callers has a terminal it may
// attach to.
func dialTerminalStream(t *testing.T, address, token, id string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, resp, err := websocket.Dial(ctx, "ws://"+address+"/pty/"+id, &websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		_ = conn.CloseNow()
		t.Fatalf("a paired device attached to the terminal %q", id)
	}
	if resp == nil {
		t.Fatalf("dialling the terminal %q answered nothing: %v", id, err)
	}
	return resp.StatusCode
}

// ptyCollector drains a terminal stream in the background, so a test waits for
// the output it looks for instead of blocking on Read for ever.
type ptyCollector struct {
	stream *client.PTYStream

	mu     sync.Mutex
	output strings.Builder
	events []client.PTYEvent
	done   chan struct{}
}

// collectPTY starts draining a terminal stream.
func collectPTY(stream *client.PTYStream) *ptyCollector {
	collector := &ptyCollector{stream: stream, done: make(chan struct{})}
	go func() {
		defer close(collector.done)
		buf := make([]byte, 4096)
		for {
			n, err := stream.Read(buf)
			if n > 0 {
				collector.mu.Lock()
				collector.output.Write(buf[:n])
				collector.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for event := range stream.Events() {
			collector.mu.Lock()
			collector.events = append(collector.events, event)
			collector.mu.Unlock()
		}
	}()
	return collector
}

// text reports what the terminal wrote so far.
func (c *ptyCollector) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.output.String()
}

// waitFor waits until the terminal wrote one of the wanted texts, or fails the
// test with what it wrote instead.
func (c *ptyCollector) waitFor(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(testTimeout * 4)
	for {
		output := c.text()
		for _, text := range want {
			if strings.Contains(output, text) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal wrote %q, want it to name %q", output, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// remoteTerminalFixture is a paired device with one registered project and one
// session of it, ready to ask for a terminal.
type remoteTerminalFixture struct {
	harness   *remoteHarness
	remote    *client.RemoteClient
	paired    client.PairingResult
	projectID string
	session   client.Session
	root      string
}

// newRemoteTerminalFixture registers a project, opens a session of it and pairs
// one device with the daemon.
func newRemoteTerminalFixture(t *testing.T) *remoteTerminalFixture {
	t.Helper()
	h := newRemoteHarness(t, t.TempDir())
	root := projectFolder(t, "garden")
	projectID := registerRemoteProject(t, h, "garden", root)
	session := newProjectSession(t, h, projectID, "Beds")
	paired, remote := h.pair("phone")
	return &remoteTerminalFixture{
		harness: h, remote: remote, paired: paired,
		projectID: projectID, session: session, root: root,
	}
}

// TestPairedDeviceNamesNoTerminalOfItsOwn proves the rules a paired device is
// held to before any shell starts: it names no folder, no command, no argument,
// no environment, no account and no target it did not resolve, it opens no
// terminal of a project this daemon does not know, and it neither reaches nor
// closes a terminal another device started. None of this needs a shell of this
// computer, so it runs everywhere.
func TestPairedDeviceNamesNoTerminalOfItsOwn(t *testing.T) {
	f := newRemoteTerminalFixture(t)
	ctx := testContext(t)

	for _, tc := range []struct {
		what  string
		start client.PTYStart
	}{
		{"a folder of its own", client.PTYStart{Dir: f.root}},
		{"a session and a folder", client.PTYStart{SessionID: f.session.ID, Dir: f.root}},
		{"a command of its own", client.PTYStart{ProjectID: f.projectID, Command: "/bin/sh"}},
		{"arguments of its own", client.PTYStart{ProjectID: f.projectID, Args: []string{"-c", "id"}}},
		{"an environment of its own", client.PTYStart{ProjectID: f.projectID, Env: map[string]string{"SHELL": "/bin/echo"}}},
		{"an account of the computer", client.PTYStart{ProjectID: f.projectID, AccountID: "acc-1"}},
		{"no target at all", client.PTYStart{}},
		{"a project and a session", client.PTYStart{ProjectID: f.projectID, SessionID: f.session.ID}},
	} {
		if _, err := f.remote.StartPTY(ctx, tc.start); rpcCode(err) != codeInvalidParams {
			t.Errorf("pty.start with %s error = %v, want invalid params", tc.what, err)
		}
	}
	if _, err := f.remote.StartPTY(ctx, client.PTYStart{ProjectID: "proj-nope"}); rpcCode(err) != codeNotFound {
		t.Errorf("pty.start in an unregistered project error = %v, want not found", err)
	}
	if _, err := f.remote.StartPTY(ctx, client.PTYStart{SessionID: "sess-nope"}); rpcCode(err) != codeNotFound {
		t.Errorf("pty.start of an unknown session error = %v, want not found", err)
	}

	// A terminal another device started, and a terminal of this computer, do
	// not exist for this device: neither its stream nor its close is served to
	// one that did not start it.
	f.harness.daemon.rememberRemoteTerminal("pty-other", "dev_other")
	if _, err := f.remote.Call(ctx, client.MethodPTYClose, map[string]string{"id": "pty-other"}); rpcCode(err) != codeNotFound {
		t.Errorf("pty.close of a terminal of another device error = %v, want not found", err)
	}
	if device := f.harness.daemon.remoteTerminalDevice("pty-other"); device != "dev_other" {
		t.Errorf("a refused pty.close left the terminal of another device at %q", device)
	}
	if _, err := f.remote.Call(ctx, client.MethodPTYClose, map[string]string{"id": "pty-local"}); rpcCode(err) != codeNotFound {
		t.Errorf("pty.close of a terminal this device never started error = %v, want not found", err)
	}
	for _, id := range []string{"pty-other", "pty-local"} {
		if code := dialTerminalStream(t, f.harness.address, f.paired.Token, id); code != http.StatusNotFound {
			t.Errorf("the stream of %q answered %d, want 404", id, code)
		}
	}
	// The daemon still has no record of a terminal this device never started.
	if device := f.harness.daemon.remoteTerminalDevice("pty-local"); device != "" {
		t.Errorf("a refused close recorded the terminal %q for device %q", "pty-local", device)
	}
}

// TestRemotePTYProviderServesNoTerminalWithoutADevice proves the provider of
// the authenticated listener answers nothing for an unscoped lookup or a device
// that does not own the terminal.
func TestRemotePTYProviderServesNoTerminalWithoutADevice(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	provider := remotePTYProvider{d: h.daemon}
	if _, ok := provider.Session(""); ok {
		t.Error("the provider served the empty id")
	}
	if _, ok := provider.Session("pty-local"); ok {
		t.Error("the provider served a terminal via unscoped Session()")
	}
	h.daemon.rememberRemoteTerminal("pty-owned", "dev_owner")
	if _, ok := provider.Session("pty-owned"); ok {
		t.Error("the provider served a recorded terminal via unscoped Session()")
	}
	if _, ok := provider.SessionFor(gateway.LocalIdentity(), "pty-owned"); ok {
		t.Error("the provider served a device terminal to local identity")
	}
	if _, ok := provider.SessionFor(gateway.DeviceIdentity("dev_other", "tablet"), "pty-owned"); ok {
		t.Error("the provider served a terminal to another paired device")
	}
}

// TestPairedDeviceDrivesATerminalOfARegisteredProject proves the terminal a
// paired device may have: the daemon starts the shell of this computer in the
// folder of a registered project or of a session of one, the device types into
// it, resizes it, reads its output and closes it.
func TestPairedDeviceDrivesATerminalOfARegisteredProject(t *testing.T) {
	f := newRemoteTerminalFixture(t)
	requireDaemonTerminal(t, f.harness.daemon)
	ctx := testContext(t)

	// The terminal of a registered project runs the shell of this computer in
	// the folder of that project.
	stream, started, err := f.remote.OpenPTY(ctx, client.PTYStart{ProjectID: f.projectID, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("pty.start over the remote listener error = %v", err)
	}
	defer stream.Close()
	if started.ID == "" || started.Path != "/pty/"+started.ID {
		t.Fatalf("pty.start = %+v, want the stream of the terminal it started", started)
	}
	collector := collectPTY(stream)
	if err := stream.Write([]byte("pwd\n")); err != nil {
		t.Fatalf("writing to the terminal error = %v", err)
	}
	realRoot, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatalf("resolve the folder of the project: %v", err)
	}
	collector.waitFor(t, f.root, realRoot)

	if err := stream.Write([]byte("echo pty-round-trip\n")); err != nil {
		t.Fatalf("writing to the terminal error = %v", err)
	}
	collector.waitFor(t, "pty-round-trip")

	if err := stream.Resize(120, 40); err != nil {
		t.Fatalf("resize of the terminal error = %v", err)
	}
	if err := stream.Write([]byte("stty size\n")); err != nil {
		t.Fatalf("writing to the terminal error = %v", err)
	}
	collector.waitFor(t, "40 120")

	// The device closes the terminal it started, and only once.
	if err := f.remote.ClosePTY(ctx, started.ID); err != nil {
		t.Fatalf("pty.close error = %v", err)
	}
	select {
	case <-collector.done:
	case <-time.After(testTimeout * 2):
		t.Error("the stream of a terminal that ended stayed open")
	}
	if _, err := f.remote.Call(ctx, client.MethodPTYClose, map[string]string{"id": started.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("second pty.close error = %v, want not found", err)
	}
	if device := f.harness.daemon.remoteTerminalDevice(started.ID); device != "" {
		t.Errorf("the closed terminal is still recorded for device %q", device)
	}

	// A terminal of a session opens in the folder of that session and is closed
	// as well.
	sessionStream, sessionTerminal, err := f.remote.OpenPTY(ctx, client.PTYStart{SessionID: f.session.ID})
	if err != nil {
		t.Fatalf("pty.start of a session over the remote listener error = %v", err)
	}
	defer sessionStream.Close()
	if err := f.remote.ClosePTY(ctx, sessionTerminal.ID); err != nil {
		t.Fatalf("pty.close of a session terminal error = %v", err)
	}
}

// TestAnotherPairedDeviceCannotCloseATerminal proves a terminal belongs to the
// device that started it: a second paired device can neither attach to its
// live /pty/{id} WebSocket nor close it, and the terminal keeps working for its
// owner alone.
func TestAnotherPairedDeviceCannotCloseATerminal(t *testing.T) {
	f := newRemoteTerminalFixture(t)
	requireDaemonTerminal(t, f.harness.daemon)
	ctx := testContext(t)
	tabletPaired, tablet := f.harness.pair("tablet")

	stream, started, err := f.remote.OpenPTY(ctx, client.PTYStart{ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("pty.start over the remote listener error = %v", err)
	}
	defer stream.Close()
	collector := collectPTY(stream)

	// Dialing the live /pty/{id} with another paired device's token must return
	// 404 Not Found and never attach to the owner's shell.
	if code := dialTerminalStream(t, f.harness.address, tabletPaired.Token, started.ID); code != http.StatusNotFound {
		t.Fatalf("another paired device dialing live /pty/%s answered %d, want 404", started.ID, code)
	}
	if _, err := tablet.Call(ctx, client.MethodPTYClose, map[string]string{"id": started.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("pty.close of a terminal of another device error = %v, want not found", err)
	}
	if err := stream.Write([]byte("echo still-mine\n")); err != nil {
		t.Fatalf("writing to the terminal after a refused attach/close error = %v", err)
	}
	collector.waitFor(t, "still-mine")
	if err := f.remote.ClosePTY(ctx, started.ID); err != nil {
		t.Fatalf("pty.close of its own terminal error = %v", err)
	}
}

// TestRevokingADeviceEndsItsTerminalStream proves revocation reaches the
// terminal of a device: the stream it holds is closed at once, the shell behind
// it is closed with it and its token opens no further terminal.
func TestRevokingADeviceEndsItsTerminalStream(t *testing.T) {
	f := newRemoteTerminalFixture(t)
	requireDaemonTerminal(t, f.harness.daemon)
	ctx := testContext(t)

	stream, started, err := f.remote.OpenPTY(ctx, client.PTYStart{ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("pty.start over the remote listener error = %v", err)
	}
	defer stream.Close()
	collector := collectPTY(stream)
	if err := stream.Write([]byte("echo before-revoke\n")); err != nil {
		t.Fatalf("writing to the terminal error = %v", err)
	}
	collector.waitFor(t, "before-revoke")

	if _, err := f.harness.local.Call(ctx, client.MethodPairingRevoke, map[string]string{"deviceId": f.paired.DeviceID}); err != nil {
		t.Fatalf("pairing.revoke error = %v", err)
	}
	select {
	case <-collector.done:
	case <-time.After(testTimeout * 2):
		t.Fatal("a revoked device kept its terminal stream open")
	}
	if _, _, err := f.remote.OpenPTY(ctx, client.PTYStart{ProjectID: f.projectID}); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("pty.start after the revocation error = %v, want ErrUnauthorized", err)
	}
	// The shell behind the stream is closed with the device: nobody is left who
	// may reach it.
	if err := f.harness.daemon.pty.Close(started.ID); err == nil {
		t.Error("the terminal of a revoked device is still running")
	}
	if device := f.harness.daemon.remoteTerminalDevice(started.ID); device != "" {
		t.Errorf("a revoked device still holds the terminal %q", started.ID)
	}
}

// TestRevokingADeviceForgetsTheTerminalsItStarted proves the bookkeeping of a
// revocation: the terminals of the revoked device are dropped and the terminals
// of every other device stay where they are. It needs no shell of this
// computer.
func TestRevokingADeviceForgetsTheTerminalsItStarted(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)
	phone, _ := h.pair("phone")
	tablet, _ := h.pair("tablet")
	h.daemon.rememberRemoteTerminal("pty-phone", phone.DeviceID)
	h.daemon.rememberRemoteTerminal("pty-tablet", tablet.DeviceID)

	if _, err := h.local.Call(ctx, client.MethodPairingRevoke, map[string]string{"deviceId": phone.DeviceID}); err != nil {
		t.Fatalf("pairing.revoke error = %v", err)
	}
	if device := h.daemon.remoteTerminalDevice("pty-phone"); device != "" {
		t.Errorf("the terminal of the revoked device is still recorded for %q", device)
	}
	if device := h.daemon.remoteTerminalDevice("pty-tablet"); device != tablet.DeviceID {
		t.Errorf("the terminal of another device = %q, want it to stay with %q", device, tablet.DeviceID)
	}
}

// TestRemotePTYStartMissingProjectFolderLeaksNoPath proves that if a registered
// project folder disappears on disk, a paired device receives an error without
// revealing the host filesystem path.
func TestRemotePTYStartMissingProjectFolderLeaksNoPath(t *testing.T) {
	f := newRemoteTerminalFixture(t)
	ctx := testContext(t)
	if err := os.RemoveAll(f.root); err != nil {
		t.Fatalf("RemoveAll(%q) error = %v", f.root, err)
	}
	_, err := f.remote.StartPTY(ctx, client.PTYStart{ProjectID: f.projectID})
	if err == nil {
		t.Fatal("pty.start succeeded after the project folder was removed")
	}
	if strings.Contains(err.Error(), f.root) {
		t.Fatalf("pty.start error leaked host path %q: %v", f.root, err)
	}
}
