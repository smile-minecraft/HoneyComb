package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestLongDataDirectoryNeedsShortSocket(t *testing.T) {
	dir := filepath.Join(shortSocketDir(t), strings.Repeat("x", 110))
	cfg := Config{DataDir: dir}
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v, want to allow construction before binding", err)
	}
	t.Cleanup(func() { _ = daemon.Close(testContext(t)) })
	if err := daemon.Start(startContext(t)); !errors.Is(err, client.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "HONEYCOMB_SOCKET") {
		t.Fatalf("Start() with default socket error = %v, want the socket override", err)
	}
	cfg.SocketPath = filepath.Join(shortSocketDir(t), testSocketName)
	short, err := New(cfg)
	if err != nil {
		t.Fatalf("New() with explicit socket error = %v", err)
	}
	t.Cleanup(func() { _ = short.Close(testContext(t)) })
	if err := short.Start(startContext(t)); err != nil {
		t.Fatalf("Start() with explicit socket error = %v", err)
	}
}

// testTimeout bounds every wait of the suite.
const testTimeout = 5 * time.Second

// testContext builds the bounded context of one test call.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

// startTimeout bounds one daemon start. Opening the data directory runs the
// sqlite migration and the knowledge snapshot setup, which a busy Windows
// runner can stretch past testTimeout; ordinary waits keep their shorter bound.
const startTimeout = 30 * time.Second

// startContext builds the bounded context of one daemon start. It stays
// bounded, so a daemon that never starts fails the test instead of hanging it.
func startContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	t.Cleanup(cancel)
	return ctx
}

// remoteTimeout bounds the calls a test makes over the paired-device listener.
// A paired device reads the list of sessions through the authenticated
// listener, which a busy machine answers slower than one call of the local
// socket, and a test that pairs and reads has several of those in a row.
const remoteTimeout = 30 * time.Second

// remoteContext builds the bounded context of a test that reads through the
// paired-device listener. It stays bounded, so a listener that never answers
// fails the test instead of hanging it.
func remoteContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	t.Cleanup(cancel)
	return ctx
}

// testTime is the fixed clock the suite runs on.
var testTime = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

// testSocketName is the short socket file name the tests use, so the whole path
// stays well inside the macOS limit of 104 bytes even under a deep temporary
// root.
const testSocketName = "hc.sock"

// shortSocketDir returns a directory whose path is short enough to hold a unix
// socket. The macOS limit of 104 bytes is why the tests do not keep the socket
// inside the data directory they hand the daemon.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hcd-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// testDaemon is one running daemon plus a client of it.
type testDaemon struct {
	daemon *Daemon
	socket string
	dir    string
	client *client.LocalClient
}

// startTestDaemon starts a daemon in a fresh data directory and connects a
// local client to its unix socket.
func startTestDaemon(t *testing.T, mutate func(*Config)) *testDaemon {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := daemon.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })
	return &testDaemon{daemon: daemon, socket: daemon.SocketPath(), dir: dir, client: local}
}

// TestDaemonKeepsWorktreesAndACPTempInsideTheDataDir pins the data directory rule
// of a running daemon: the task worktree root and the ACP isolation temp root are
// derived from the data directory, created before the runtime opens, and the
// isolation leftovers of an earlier boot are swept while every other entry of the
// temp root stays.
func TestDaemonKeepsWorktreesAndACPTempInsideTheDataDir(t *testing.T) {
	dir := t.TempDir()
	tmpDir := filepath.Join(dir, tmpDirName)
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(tmp) error = %v", err)
	}
	now := time.Now()
	entries := map[string]time.Duration{
		acp.IsolationTempPrefix + "stale": 25 * time.Hour,
		acp.IsolationTempPrefix + "fresh": time.Hour,
		"other-cache":                     48 * time.Hour,
	}
	for name, age := range entries {
		path := filepath.Join(tmpDir, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatalf("MkdirAll(%q) error = %v", name, err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatalf("Chtimes(%q) error = %v", name, err)
		}
	}

	daemon, err := New(Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = daemon.Close(context.Background()) })

	if got, want := daemon.WorktreeRoot(), filepath.Join(dir, worktreesDirName); got != want {
		t.Fatalf("WorktreeRoot() = %q, want %q", got, want)
	}
	if got := daemon.ACPIsolationTempDir(); got != tmpDir {
		t.Fatalf("ACPIsolationTempDir() = %q, want %q", got, tmpDir)
	}
	info, err := os.Stat(daemon.WorktreeRoot())
	if err != nil {
		t.Fatalf("stat the worktree root: %v", err)
	}
	// Windows has no POSIX permission bits; the directory lives under the
	// private data directory.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o750 {
			t.Errorf("worktree root mode = %o, want 750", perm)
		}
	}

	// The runtime the daemon opened carries the same root, so the lead derives
	// every task worktree below it.
	rt := daemon.Runtime()
	if rt == nil {
		t.Fatal("Runtime() is nil after Start")
	}
	if got := rt.WorktreeRoot(); got != daemon.WorktreeRoot() {
		t.Fatalf("runtime worktree root = %q, want %q", got, daemon.WorktreeRoot())
	}

	if _, err := os.Stat(filepath.Join(tmpDir, acp.IsolationTempPrefix+"stale")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat the stale isolation leftover error = %v, want ErrNotExist", err)
	}
	for _, kept := range []string{acp.IsolationTempPrefix + "fresh", "other-cache"} {
		if _, err := os.Stat(filepath.Join(tmpDir, kept)); err != nil {
			t.Errorf("stat %q = %v, want the entry kept", kept, err)
		}
	}
}

// writeTestSettings seeds settings.json before a daemon loads it.
func writeTestSettings(t *testing.T, dir string, state settingsState) {
	t.Helper()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("encode settings: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFileName), raw, 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
}

// writeTestNotifications leaves unread notifications behind, as an earlier
// daemon would.
func writeTestNotifications(t *testing.T, dir string, unread ...client.NotificationPush) {
	t.Helper()
	feed, err := loadNotifications(filepath.Join(dir, notificationsFileName), time.Now)
	if err != nil {
		t.Fatalf("loadNotifications() error = %v", err)
	}
	for _, in := range unread {
		if _, err := feed.Push(in); err != nil {
			t.Fatalf("Push() error = %v", err)
		}
	}
}

// TestDaemonServesTheDesktopControlPlaneOverAUnixSocket pins the four methods
// the desktop shell calls first, against a real daemon on a real unix socket.
func TestDaemonServesTheDesktopControlPlaneOverAUnixSocket(t *testing.T) {
	dir := t.TempDir()
	writeTestNotifications(t, dir,
		client.NotificationPush{Title: "One", Domain: "work"}, client.NotificationPush{Title: "Two", Domain: "work"},
		client.NotificationPush{Title: "Three", Domain: "work"}, client.NotificationPush{Title: "Four", Domain: "life"})
	daemon, err := New(Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = daemon.Close(context.Background()) })
	ctx := testContext(t)

	info, err := os.Stat(daemon.SocketPath())
	if err != nil {
		t.Fatalf("stat the socket: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode = %v, want a unix socket", info.Mode())
	}

	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	defer func() { _ = local.Close() }()

	// system.health
	health, err := local.Health(ctx)
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !health.Healthy() || health.Status != "ok" {
		t.Fatalf("health = %+v, want an ok daemon", health)
	}
	if health.ProtocolVersion != protocol.Version || health.Version != "test" {
		t.Fatalf("health versions = %+v, want protocol %s and version test", health, protocol.Version)
	}
	if health.UptimeSeconds < 0 || health.StartedAt.IsZero() {
		t.Fatalf("health uptime = %v startedAt = %v, want a started daemon", health.UptimeSeconds, health.StartedAt)
	}
	if health.ListenAddr != daemon.SocketPath() {
		t.Fatalf("health listenAddr = %q, want %q", health.ListenAddr, daemon.SocketPath())
	}

	// notifications.badge_state
	badge, err := local.NotificationBadge(ctx)
	if err != nil {
		t.Fatalf("NotificationBadge() error = %v", err)
	}
	if badge.TotalUnread != 4 || badge.ByDomain["work"] != 3 {
		t.Fatalf("badge = %+v, want the persisted projection", badge)
	}

	// notifications.mark_read
	if err := local.MarkRead(ctx, client.ReadAck{Count: 1, Domain: "work"}); err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	after, err := local.NotificationBadge(ctx)
	if err != nil {
		t.Fatalf("NotificationBadge() after MarkRead error = %v", err)
	}
	if after.TotalUnread != 3 || after.ByDomain["work"] != 2 {
		t.Fatalf("badge after MarkRead = %+v, want three unread and two in work", after)
	}

	// work.list
	works, err := local.WorkList(ctx, client.WorkFilter{})
	if err != nil {
		t.Fatalf("WorkList() error = %v", err)
	}
	if len(works) != 0 {
		t.Fatalf("WorkList() = %+v, want no work item in a fresh workspace", works)
	}
	if _, err := local.WorkList(ctx, client.WorkFilter{Statuses: []string{"in_progress"}, Limit: 5}); err != nil {
		t.Fatalf("WorkList() with a filter error = %v", err)
	}

	// gateway.ping, the liveness probe of the gateway itself.
	if _, err := local.Call(ctx, client.MethodPing, nil); err != nil {
		t.Fatalf("gateway.ping error = %v", err)
	}
}

// TestMarkReadPersistsAcrossRestart proves an acknowledgement survives a
// daemon restart, which is what makes the desktop badge stable.
func TestMarkReadPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	writeTestNotifications(t, dir, client.NotificationPush{Title: "One"}, client.NotificationPush{Title: "Two"})

	socket := filepath.Join(shortSocketDir(t), testSocketName)
	first, err := New(Config{DataDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := first.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ctx := testContext(t)
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: first.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	if err := local.MarkRead(ctx, client.ReadAck{Count: 2}); err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	_ = local.Close()
	if err := first.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	second, err := New(Config{DataDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatalf("New() after restart error = %v", err)
	}
	if err := second.Start(startContext(t)); err != nil {
		t.Fatalf("Start() after restart error = %v", err)
	}
	defer func() { _ = second.Close(context.Background()) }()

	badge := second.currentBadge()
	if badge.TotalUnread != 0 {
		t.Fatalf("badge after restart = %+v, want no unread notification", badge)
	}
}

// TestRuntimeEventsReachClientsAndResumeFromLastSeq pins the event bridge: a
// runtime event reaches a client through the gateway event log, and a client
// that already saw sequence one resumes after it.
func TestRuntimeEventsReachClientsAndResumeFromLastSeq(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	rt := started.daemon.Runtime()
	if rt == nil {
		t.Fatal("Runtime() = nil, want the opened runtime")
	}

	for _, id := range []string{"ev-1", "ev-2"} {
		err := rt.EventSink().EmitEvent(ctx, protocol.Event{
			EventID:   id,
			Kind:      "work.updated",
			ProjectID: "proj-1",
			Payload:   json.RawMessage(`{"workId":"work-1"}`),
			CreatedAt: testTime,
		})
		if err != nil {
			t.Fatalf("EmitEvent(%s) error = %v", id, err)
		}
	}

	events := waitForEvents(t, ctx, started.client, 2)
	if events[0].Seq != 1 || events[1].Seq != 2 {
		t.Fatalf("event sequences = %d,%d, want 1,2", events[0].Seq, events[1].Seq)
	}
	if events[0].Type != "work.updated" {
		t.Fatalf("event type = %q, want work.updated", events[0].Type)
	}
	if !json.Valid(events[0].Payload) {
		t.Fatalf("event payload = %s, want JSON", events[0].Payload)
	}

	resumed, err := started.client.ListEvents(ctx, 1)
	if err != nil {
		t.Fatalf("ListEvents(1) error = %v", err)
	}
	if len(resumed) != 1 || resumed[0].Seq != 2 {
		t.Fatalf("ListEvents(1) = %+v, want only sequence two", resumed)
	}

	stream, err := started.client.Subscribe(ctx, 2)
	if err != nil {
		t.Fatalf("Subscribe(2) error = %v", err)
	}
	if err := rt.EventSink().EmitEvent(ctx, protocol.Event{
		EventID:   "ev-3",
		Kind:      "work.completed",
		Payload:   json.RawMessage(`{}`),
		CreatedAt: testTime,
	}); err != nil {
		t.Fatalf("EmitEvent(ev-3) error = %v", err)
	}
	select {
	case ev, ok := <-stream:
		if !ok {
			t.Fatal("the event stream closed before delivering the live event")
		}
		if ev.Seq != 3 || ev.Type != "work.completed" {
			t.Fatalf("live event = %+v, want sequence three", ev)
		}
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for the live event")
	}
}

// waitForEvents polls the gateway event log until it holds want events.
func waitForEvents(t *testing.T, ctx context.Context, local *client.LocalClient, want int) []client.Event {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	var last []client.Event
	for {
		events, err := local.ListEvents(ctx, 0)
		if err != nil {
			t.Fatalf("ListEvents(0) error = %v", err)
		}
		if len(events) >= want {
			return events
		}
		last = events
		if time.Now().After(deadline) {
			t.Fatalf("ListEvents(0) = %d events (%+v), want %d", len(events), last, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestAuthenticatedListenerNeedsADeviceTokenAndServesTheReadOnlySubset pins the
// security boundary: the TCP listener refuses an unauthenticated caller, a
// paired device reads the daemon, and it may not mint pairing codes.
func TestAuthenticatedListenerNeedsADeviceTokenAndServesTheReadOnlySubset(t *testing.T) {
	started := startTestDaemon(t, func(cfg *Config) {
		cfg.Address = "127.0.0.1:0"
	})
	ctx := testContext(t)
	address := started.daemon.Address()
	if address == "" {
		t.Fatal("Address() is empty, want the loopback listener")
	}

	anonymous, err := client.NewLocalClient(client.LocalConfig{Address: address})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	defer func() { _ = anonymous.Close() }()
	if _, err := anonymous.Health(ctx); err == nil {
		t.Fatal("Health() over the authenticated listener succeeded without a token")
	}

	// pairing.create is only reachable on the trusted local socket.
	raw, err := started.client.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "phone"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := json.Unmarshal(raw, &code); err != nil {
		t.Fatalf("decode the pairing code: %v", err)
	}
	if len(code.Code) != 8 {
		t.Fatalf("pairing code = %q, want eight digits", code.Code)
	}
	exchangeRaw, err := started.client.Call(ctx, client.MethodPairingExchange, map[string]string{
		"code": code.Code, "deviceName": "phone",
	})
	if err != nil {
		t.Fatalf("pairing.exchange error = %v", err)
	}
	var exchanged struct {
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(exchangeRaw, &exchanged); err != nil {
		t.Fatalf("decode the device token: %v", err)
	}
	if exchanged.Token == "" || exchanged.DeviceID == "" {
		t.Fatalf("pairing.exchange = %s, want a token and a device id", exchangeRaw)
	}

	paired, err := client.NewLocalClient(client.LocalConfig{Address: address, Token: exchanged.Token})
	if err != nil {
		t.Fatalf("NewLocalClient() with a token error = %v", err)
	}
	defer func() { _ = paired.Close() }()
	health, err := paired.Health(ctx)
	if err != nil {
		t.Fatalf("Health() with a device token error = %v", err)
	}
	if !health.Healthy() {
		t.Fatalf("health = %+v, want an ok daemon", health)
	}
	if _, err := paired.WorkList(ctx, client.WorkFilter{}); err != nil {
		t.Fatalf("WorkList() with a device token error = %v", err)
	}
	if _, err := paired.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "laptop"}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("pairing.create over the authenticated listener error = %v, want a refusal", err)
	}
}

// TestAddressWildcardIsRefused proves a daemon cannot be exposed on 0.0.0.0.
func TestAddressWildcardIsRefused(t *testing.T) {
	daemon, err := New(Config{
		DataDir:    t.TempDir(),
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Address:    "0.0.0.0:7727",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	err = daemon.Start(startContext(t))
	if err == nil {
		_ = daemon.Close(context.Background())
		t.Fatal("Start() with a wildcard address succeeded, want a refusal")
	}
	if _, statErr := os.Stat(daemon.SocketPath()); !os.IsNotExist(statErr) {
		t.Fatalf("the refused daemon left the socket behind: %v", statErr)
	}
}

// TestStartTwiceReportsAlreadyRunning pins the guard against starting one
// daemon twice.
func TestStartTwiceReportsAlreadyRunning(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	if err := started.daemon.Start(ctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Start() error = %v, want %v", err, ErrAlreadyRunning)
	}
}

// TestCloseStopsEverythingAndIsIdempotent proves a closed daemon removes its
// socket, refuses a late Start and closes twice cleanly.
func TestCloseStopsEverythingAndIsIdempotent(t *testing.T) {
	daemon, err := New(Config{
		DataDir:    t.TempDir(),
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ctx := testContext(t)
	socket := daemon.SocketPath()
	if err := daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("stat the socket after Close = %v, want it removed", err)
	}
	if err := daemon.Close(ctx); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if err := daemon.Start(ctx); !errors.Is(err, ErrDaemonClosed) {
		t.Fatalf("Start() after Close error = %v, want %v", err, ErrDaemonClosed)
	}
}

func TestDaemonCloseDoesNotRemoveAnotherDaemonsSocket(t *testing.T) {
	started := startTestDaemon(t, nil)
	liveSocket := started.daemon.SocketPath()

	rejected, err := New(Config{
		DataDir:    t.TempDir(),
		SocketPath: liveSocket,
		Address:    "0.0.0.0:7727",
	})
	if err != nil {
		t.Fatalf("New(rejected) error = %v", err)
	}
	if err := rejected.Start(startContext(t)); err == nil {
		_ = rejected.Close(testContext(t))
		t.Fatal("Start(rejected) succeeded, want wildcard address refusal")
	}

	if _, err := os.Lstat(liveSocket); err != nil {
		t.Fatalf("live socket %q vanished after rejected daemon closed: %v", liveSocket, err)
	}
	health, err := started.client.Health(testContext(t))
	if err != nil || !health.Healthy() {
		t.Fatalf("live daemon Health() = (%+v, %v), want healthy", health, err)
	}
}

// leaveStaleSocket binds path and closes the listener while keeping the socket
// file behind, which is the state a daemon killed with SIGKILL leaves.
func leaveStaleSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("bind the socket to be left behind: %v", err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener type = %T, want *net.UnixListener", ln)
	}
	ul.SetUnlinkOnClose(false)
	if err := ul.Close(); err != nil {
		t.Fatalf("close the listener that is left behind: %v", err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("leftover socket file = (%v, %v), want a socket file", info, err)
	}
}

// TestSecondDaemonOnTheSameSocketIsRefused proves a second daemon started on a
// socket another daemon serves is refused, and that the refusal leaves the
// serving daemon and its socket untouched.
func TestSecondDaemonOnTheSameSocketIsRefused(t *testing.T) {
	started := startTestDaemon(t, nil)
	liveSocket := started.daemon.SocketPath()

	second, err := New(Config{DataDir: t.TempDir(), SocketPath: liveSocket, Version: "test"})
	if err != nil {
		t.Fatalf("New() of the second daemon error = %v", err)
	}
	if err := second.Start(startContext(t)); !errors.Is(err, gateway.ErrAddressInUse) {
		_ = second.Close(context.Background())
		t.Fatalf("Start() of a second daemon on %q error = %v, want gateway.ErrAddressInUse", liveSocket, err)
	}
	if err := second.Close(testContext(t)); err != nil {
		t.Fatalf("Close() of the refused daemon error = %v", err)
	}

	if _, err := os.Lstat(liveSocket); err != nil {
		t.Fatalf("live socket %q vanished after the refused second daemon: %v", liveSocket, err)
	}
	health, err := started.client.Health(testContext(t))
	if err != nil || !health.Healthy() {
		t.Fatalf("the first daemon Health() = (%+v, %v) after the refused second daemon, want healthy", health, err)
	}
}

// TestSecondDaemonOnTheSameDataDirIsRefused proves one data directory belongs to
// one daemon: the refusal arrives before the database of the running daemon is
// opened, even when the second daemon asks for another socket.
func TestSecondDaemonOnTheSameDataDirIsRefused(t *testing.T) {
	started := startTestDaemon(t, nil)
	dbPath := filepath.Join(started.dir, databaseFileName)
	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat the database of the running daemon: %v", err)
	}

	second, err := New(Config{
		DataDir:    started.dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	})
	if err == nil {
		_ = second.Close(context.Background())
		t.Fatalf("New() in the data directory of a running daemon succeeded, want ErrDataDirInUse")
	}
	if !errors.Is(err, ErrDataDirInUse) {
		t.Fatalf("New() in the data directory of a running daemon error = %v, want ErrDataDirInUse", err)
	}
	if second != nil {
		t.Fatalf("New() = (%v, %v), want no daemon next to the refusal", second, err)
	}

	after, statErr := os.Stat(dbPath)
	if statErr != nil {
		t.Fatalf("stat the database after the refused daemon: %v", statErr)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatalf("the database moved to (%v, %d bytes) from (%v, %d bytes): the refused daemon opened it",
			after.ModTime(), after.Size(), before.ModTime(), before.Size())
	}
	if _, statErr := os.Lstat(filepath.Join(started.dir, dataLockFileName)); statErr != nil {
		t.Fatalf("stat the lock of the running daemon: %v", statErr)
	}
}

// TestStartSurvivesALeftoverSocketAndLockFile proves the leftovers of a daemon
// killed with SIGKILL do not block the next start: a socket file nobody serves
// and a lock file nobody holds both clear on their own.
func TestStartSurvivesALeftoverSocketAndLockFile(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(shortSocketDir(t), testSocketName)
	leaveStaleSocket(t, socket)
	if err := os.WriteFile(filepath.Join(dir, dataLockFileName), []byte("leftover\n"), 0o600); err != nil {
		t.Fatalf("write the leftover lock file: %v", err)
	}

	daemon, err := New(Config{DataDir: dir, SocketPath: socket, Version: "test"})
	if err != nil {
		t.Fatalf("New() over the leftovers error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		_ = daemon.Close(context.Background())
		t.Fatalf("Start() over the leftovers error = %v", err)
	}
	t.Cleanup(func() { _ = daemon.Close(context.Background()) })

	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	defer func() { _ = local.Close() }()
	health, err := local.Health(testContext(t))
	if err != nil || !health.Healthy() {
		t.Fatalf("Health() after the leftovers = (%+v, %v), want healthy", health, err)
	}
}

// TestCloseRemovesTheSocketAndTheDataDirectoryReopens proves a clean shutdown
// leaves no socket file and frees the data directory for the next daemon.
func TestCloseRemovesTheSocketAndTheDataDirectoryReopens(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(shortSocketDir(t), testSocketName)

	first, err := New(Config{DataDir: dir, SocketPath: socket, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := first.Start(startContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := first.Close(testContext(t)); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("stat the socket after Close = %v, want it removed", err)
	}

	second, err := New(Config{DataDir: dir, SocketPath: socket, Version: "test"})
	if err != nil {
		t.Fatalf("New() after the shutdown error = %v", err)
	}
	if err := second.Start(startContext(t)); err != nil {
		_ = second.Close(context.Background())
		t.Fatalf("Start() after the shutdown error = %v", err)
	}
	defer func() { _ = second.Close(context.Background()) }()

	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	defer func() { _ = local.Close() }()
	health, err := local.Health(testContext(t))
	if err != nil || !health.Healthy() {
		t.Fatalf("Health() after the restart = (%+v, %v), want healthy", health, err)
	}
}

// TestDaemonCloseKeepsASocketAnotherDaemonTookOver proves a shutdown removes
// only the socket file the daemon created: a path another daemon took over
// survives.
func TestDaemonCloseKeepsASocketAnotherDaemonTookOver(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	socket := started.daemon.SocketPath()

	if err := os.Remove(socket); err != nil {
		t.Fatalf("remove the socket path before the takeover: %v", err)
	}
	replacement, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("bind the replacement socket: %v", err)
	}
	replacementUnix, ok := replacement.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener type = %T, want *net.UnixListener", replacement)
	}
	replacementUnix.SetUnlinkOnClose(false)
	t.Cleanup(func() {
		_ = replacementUnix.Close()
		_ = os.Remove(socket)
	})

	if err := started.daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	info, err := os.Lstat(socket)
	if err != nil {
		t.Fatalf("the replacement socket vanished after the daemon closed: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("replacement path mode = %v, want a socket", info.Mode())
	}
}

// TestOnlyTheOwnerReachesTheDaemon starts a daemon on a data directory an
// earlier version left open to the group.
func TestOnlyTheOwnerReachesTheDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows goes by the ACL of the profile")
	}
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	td := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	for path, want := range map[string]os.FileMode{dir: 0o700, td.socket: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("mode of %s = %o, want %o", path, got, want)
		}
	}
}
