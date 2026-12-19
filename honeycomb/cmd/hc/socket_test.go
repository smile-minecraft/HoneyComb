package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testSocketPath returns a socket path short enough for a unix socket.
func testSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hcs-")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "hc.sock")
}

// startGatewayDaemon serves the control plane methods hc calls on a temporary
// unix socket, with no bot, no engine and no network.
func startGatewayDaemon(t *testing.T) (string, *gateway.PairingManager) {
	t.Helper()
	pairing := gateway.NewPairingManager()
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    pairing,
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodSystemHealth: func(context.Context, json.RawMessage) (any, error) {
			started := timeFixture.Add(-90 * time.Second)
			return map[string]any{
				"status":          "ok",
				"ok":              true,
				"protocolVersion": protocol.Version,
				"version":         "0.9.9",
				"uptimeSeconds":   90,
				"startedAt":       started,
			}, nil
		},
		client.MethodNotificationBadgeState: func(context.Context, json.RawMessage) (any, error) {
			return protocol.NotificationBadgeState{TotalUnread: 2, UpdatedAt: timeFixture}, nil
		},
		client.MethodPairingCreate: func(_ context.Context, params json.RawMessage) (any, error) {
			var p struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			code, expiresAt, err := pairing.CreatePairingCode(p.Name)
			if err != nil {
				return nil, err
			}
			return map[string]any{"code": code, "deviceName": p.Name, "expiresAt": expiresAt}, nil
		},
		client.MethodPluginList: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"plugins": []any{}}, nil
		},
		client.MethodThemeGet: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"id": installedThemeID, "available": []string{installedThemeID, "honeycomb-light"}}, nil
		},
	}
	for name, handler := range methods {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}

	socket := testSocketPath(t)
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: "unix://" + socket})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return socket, pairing
}

// TestCLITalksToARealGatewayOverAUnixSocket drives the real SDK client of the
// CLI against a real JSON-RPC gateway on a temporary unix socket.
func TestCLITalksToARealGatewayOverAUnixSocket(t *testing.T) {
	socket, pairing := startGatewayDaemon(t)
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout:     stdout,
		stderr:     stderr,
		dial:       dialDaemon,
		lookupEnv:  func(string) string { return "" },
		now:        func() time.Time { return timeFixture },
		timeout:    defaultTimeout,
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		probe:      daemonAnswers,
	}
	if !daemonAnswers(socket) {
		t.Fatal("daemonAnswers() = false, want a serving socket")
	}
	if daemonAnswers(filepath.Join(socket, "missing.sock")) {
		t.Fatal("daemonAnswers() of a missing socket = true, want false")
	}

	if code := c.run([]string{"status", "--socket", socket}); code != exitOK {
		t.Fatalf("run(status) = %d, want 0: %s", code, stderr.String())
	}
	for _, want := range []string{"daemon   ok", "version  0.9.9", "protocol " + protocol.Version, "uptime   1m30s", "unread   2"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := c.run([]string{"pair", "--name", "phone", "--socket", socket}); code != exitOK {
		t.Fatalf("run(pair) = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "pairing code ") || !strings.Contains(stdout.String(), "device       phone") {
		t.Fatalf("stdout = %q, want the pairing instructions", stdout.String())
	}
	if devices := pairing.ListDevices(); len(devices) != 0 {
		t.Fatalf("ListDevices() = %+v, want the code to stay unexchanged", devices)
	}

	stdout.Reset()
	stderr.Reset()
	if code := c.run([]string{"theme", "get", "--socket", socket}); code != exitOK {
		t.Fatalf("run(theme get) = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "theme "+installedThemeID) {
		t.Fatalf("stdout = %q, want the active theme", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := c.run([]string{"plugin", "list", "--socket", socket}); code != exitOK {
		t.Fatalf("run(plugin list) = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "no plugins installed") {
		t.Fatalf("stdout = %q, want the empty installation notice", stdout.String())
	}
}

// TestStatusAgainstAMissingSocket pins the failure path of a daemon that is not
// running: exit 1 and a described error, never a panic.
func TestStatusAgainstAMissingSocket(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout:    stdout,
		stderr:    stderr,
		dial:      dialDaemon,
		lookupEnv: func(string) string { return "" },
		now:       func() time.Time { return timeFixture },
		timeout:   time.Second,
	}
	missing := filepath.Join(t.TempDir(), "nothing.sock")
	if code := c.run([]string{"status", "--socket", missing}); code != exitError {
		t.Fatalf("run(status) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "query the daemon") {
		t.Fatalf("stderr = %q, want a described failure", stderr.String())
	}
}

// TestResolveSocketPrefersFlagThenEnvironmentThenDataDir pins the socket
// resolution order of every command.
func TestResolveSocketPrefersFlagThenEnvironmentThenDataDir(t *testing.T) {
	env := map[string]string{socketEnv: "/env/hc.sock", dataDirEnv: "/data/dir"}
	c := &cli{lookupEnv: func(key string) string { return env[key] }}
	if got := c.resolveSocket("/flag/hc.sock"); got != "/flag/hc.sock" {
		t.Fatalf("resolveSocket(flag) = %q, want the flag value", got)
	}
	if got := c.resolveSocket(""); got != "/env/hc.sock" {
		t.Fatalf("resolveSocket() = %q, want the environment value", got)
	}
	c = &cli{lookupEnv: func(key string) string { return map[string]string{dataDirEnv: "/data/dir"}[key] }}
	if got := c.resolveSocket(""); got != filepath.Join("/data/dir", socketFileName) {
		t.Fatalf("resolveSocket() = %q, want the socket inside the data directory", got)
	}
}
