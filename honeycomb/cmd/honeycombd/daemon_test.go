package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTimeout bounds every wait of the suite.
const testTimeout = 5 * time.Second

// testContext builds the bounded context of one test call.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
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
	if err := daemon.Start(testContext(t)); err != nil {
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
	ctx := testContext(t)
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
	if err := daemon.Start(ctx); err != nil {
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
	if perm := info.Mode().Perm(); perm != 0o750 {
		t.Errorf("worktree root mode = %o, want 750", perm)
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

// TestDaemonServesTheDesktopControlPlaneOverAUnixSocket pins the four methods
// the desktop shell calls first, against a real daemon on a real unix socket.
func TestDaemonServesTheDesktopControlPlaneOverAUnixSocket(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	writeTestSettings(t, dir, settingsState{
		Theme: DefaultThemeID,
		Badge: &protocol.NotificationBadgeState{
			TotalUnread: 4,
			ByDomain:    map[string]int64{"work": 3, "life": 1},
			UpdatedAt:   testTime,
		},
	})
	daemon, err := New(Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = daemon.Close(context.Background()) })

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

// TestMarkReadPersistsAcrossRestart proves the badge projection survives a
// daemon restart, which is what makes the desktop badge stable.
func TestMarkReadPersistsAcrossRestart(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	writeTestSettings(t, dir, settingsState{
		Theme: DefaultThemeID,
		Badge: &protocol.NotificationBadgeState{TotalUnread: 2, UpdatedAt: testTime},
	})

	socket := filepath.Join(shortSocketDir(t), testSocketName)
	first, err := New(Config{DataDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := first.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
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
	if err := second.Start(ctx); err != nil {
		t.Fatalf("Start() after restart error = %v", err)
	}
	defer func() { _ = second.Close(context.Background()) }()

	badge := second.currentBadge()
	if badge.TotalUnread != 0 {
		t.Fatalf("badge after restart = %+v, want no unread notification", badge)
	}
	stored := second.settings.Badge()
	if stored.TotalUnread != 0 {
		t.Fatalf("stored badge after restart = %+v, want the acknowledged state", stored)
	}
}

// TestRuntimeEventsReachClientsAndResumeFromLastSeq pins the event bridge: a
// runtime event reaches a client through the gateway event log, and a client
// that already saw sequence one resumes after it.
func TestRuntimeEventsReachClientsAndResumeFromLastSeq(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)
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
	ctx := testContext(t)
	started := startTestDaemon(t, func(cfg *Config) {
		cfg.Address = "127.0.0.1:0"
	})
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
	err = daemon.Start(testContext(t))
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
	ctx := testContext(t)
	started := startTestDaemon(t, nil)
	if err := started.daemon.Start(ctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Start() error = %v, want %v", err, ErrAlreadyRunning)
	}
}

// TestCloseStopsEverythingAndIsIdempotent proves a closed daemon removes its
// socket, refuses a late Start and closes twice cleanly.
func TestCloseStopsEverythingAndIsIdempotent(t *testing.T) {
	ctx := testContext(t)
	daemon, err := New(Config{
		DataDir:    t.TempDir(),
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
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
	ctx := testContext(t)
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
	if err := rejected.Start(ctx); err == nil {
		_ = rejected.Close(ctx)
		t.Fatal("Start(rejected) succeeded, want wildcard address refusal")
	}

	if _, err := os.Lstat(liveSocket); err != nil {
		t.Fatalf("live socket %q vanished after rejected daemon closed: %v", liveSocket, err)
	}
	health, err := started.client.Health(ctx)
	if err != nil || !health.Healthy() {
		t.Fatalf("live daemon Health() = (%+v, %v), want healthy", health, err)
	}
}
