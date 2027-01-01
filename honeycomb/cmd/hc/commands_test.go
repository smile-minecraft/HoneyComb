package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestCommands pins the output and the exit code of every hc command against a
// scripted daemon, so no test needs a socket or a binary.
func TestCommands(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
		wantJSON   bool
		wantCalls  []string
		seed       func(t *testing.T, fake *fakeDaemon)
	}{
		{
			name:       "status prints the health summary",
			args:       []string{"status"},
			wantCode:   exitOK,
			wantStdout: []string{"daemon   ok", "version  1.2.3", "protocol " + protocol.Version, "uptime   42s", "unread   3"},
		},
		{
			name:     "status --json prints one document",
			args:     []string{"status", "--json"},
			wantCode: exitOK,
			wantJSON: true,
		},
		{
			name:       "status reports an unhealthy daemon",
			args:       []string{"status"},
			wantCode:   exitError,
			wantStderr: []string{"not healthy"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodSystemHealth, client.HealthStatus{Status: "starting"})
			},
		},
		{
			name:       "status reports a daemon it cannot reach",
			args:       []string{"status"},
			wantCode:   exitError,
			wantStderr: []string{"query the daemon"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodSystemHealth, errors.New("dial unix: no such file"))
			},
		},
		{
			name:       "pair prints the code and the device",
			args:       []string{"pair", "--name", "phone"},
			wantCode:   exitOK,
			wantStdout: []string{"pairing code 12345678", "device       phone", "valid for", "one-time code"},
			wantCalls:  []string{client.MethodPairingCreate},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPairingCreate, pairingAnswer{
					Code:       "12345678",
					DeviceName: "phone",
					ExpiresAt:  timeFixture.Add(5 * 60 * 1000 * 1000 * 1000),
				})
			},
		},
		{
			name:       "pair prints the address a device dials",
			args:       []string{"pair", "--name", "phone"},
			wantCode:   exitOK,
			wantStdout: []string{"pairing code 12345678", "address      192.168.1.20:7727", "one-time code"},
			wantCalls:  []string{client.MethodPairingCreate, client.MethodPairingHint},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPairingCreate, pairingAnswer{
					Code:       "12345678",
					DeviceName: "phone",
					ExpiresAt:  timeFixture,
				})
				fake.seed(t, client.MethodPairingHint, client.PairingHint{
					PairingAddress: "192.168.1.20:7727",
					ListenAddress:  "127.0.0.1:7727",
					Listening:      true,
				})
			},
		},
		{
			name:       "pair prints no address when the daemon has none",
			args:       []string{"pair", "--name", "phone"},
			wantCode:   exitOK,
			wantStdout: []string{"pairing code 12345678"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPairingCreate, pairingAnswer{
					Code:       "12345678",
					DeviceName: "phone",
					ExpiresAt:  timeFixture,
				})
				fake.seed(t, client.MethodPairingHint, client.PairingHint{Listening: false})
			},
		},
		{
			name:     "pair --json prints one document",
			args:     []string{"pair", "--name", "phone", "--json"},
			wantCode: exitOK,
			wantJSON: true,
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPairingCreate, pairingAnswer{
					Code:       "12345678",
					DeviceName: "phone",
					ExpiresAt:  timeFixture,
				})
			},
		},
		{
			name:       "pair reports a refused code",
			args:       []string{"pair"},
			wantCode:   exitError,
			wantStderr: []string{"mint a pairing code"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodPairingCreate, &client.RPCError{Code: -32603, Message: "entropy is unavailable"})
			},
		},
		{
			name:       "revoke needs a device id",
			args:       []string{"revoke"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one device id"},
		},
		{
			name:       "revoke reports the revoked device",
			args:       []string{"revoke", "dev-1"},
			wantCode:   exitOK,
			wantStdout: []string{"revoked dev-1"},
			wantCalls:  []string{client.MethodPairingRevoke},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPairingRevoke, map[string]any{"ok": true})
			},
		},
		{
			name:       "revoke reports a failed revocation",
			args:       []string{"revoke", "dev-missing"},
			wantCode:   exitError,
			wantStderr: []string{"revoke dev-missing"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodPairingRevoke, &client.RPCError{Code: -32004, Message: "device not found"})
			},
		},
		{
			name:       "plugin list prints a table",
			args:       []string{"plugin", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"ID", "notes", "enabled", "1.0.0", "user"},
			wantCalls:  []string{client.MethodPluginList},
		},
		{
			name:     "plugin list --json prints one document",
			args:     []string{"plugin", "list", "--json"},
			wantCode: exitOK,
			wantJSON: true,
		},
		{
			name:       "plugin list reports an empty installation",
			args:       []string{"plugin", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"no plugins installed"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPluginList, pluginAnswer{})
			},
		},
		{
			name:       "plugin enable reports the plugin",
			args:       []string{"plugin", "enable", "notes"},
			wantCode:   exitOK,
			wantStdout: []string{"enabled plugin notes", "notes"},
			wantCalls:  []string{client.MethodPluginEnable},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPluginEnable, pluginAnswer{OK: true, ID: "notes", Plugins: []pluginSummary{{ID: "notes", State: "enabled", Version: "1.0.0", Source: "user"}}})
			},
		},
		{
			name:       "plugin disable reports the plugin",
			args:       []string{"plugin", "disable", "notes"},
			wantCode:   exitOK,
			wantStdout: []string{"disabled plugin notes"},
			wantCalls:  []string{client.MethodPluginDisable},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPluginDisable, pluginAnswer{OK: true, ID: "notes", Plugins: []pluginSummary{{ID: "notes", State: "disabled", Version: "1.0.0", Source: "user"}}})
			},
		},
		{
			name:      "plugin enable takes --json after the id",
			args:      []string{"plugin", "enable", "notes", "--json"},
			wantCode:  exitOK,
			wantJSON:  true,
			wantCalls: []string{client.MethodPluginEnable},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodPluginEnable, pluginAnswer{OK: true, ID: "notes", Plugins: []pluginSummary{{ID: "notes", State: "enabled", Version: "1.0.0", Source: "user"}}})
			},
		},
		{
			name:       "plugin enable needs an id",
			args:       []string{"plugin", "enable"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one plugin id"},
		},
		{
			name:       "plugin rejects an unknown subcommand",
			args:       []string{"plugin", "uninstall"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown plugin subcommand"},
		},
		{
			name:       "plugin needs a subcommand",
			args:       []string{"plugin"},
			wantCode:   exitUsage,
			wantStderr: []string{"plugin needs a subcommand"},
		},
		{
			name:       "theme get prints the active theme",
			args:       []string{"theme", "get"},
			wantCode:   exitOK,
			wantStdout: []string{"theme honeycomb-dark", "available honeycomb-dark, honeycomb-light"},
			wantCalls:  []string{client.MethodThemeGet},
		},
		{
			name:       "theme set prints the new theme",
			args:       []string{"theme", "set", "honeycomb-light"},
			wantCode:   exitOK,
			wantStdout: []string{"theme set to honeycomb-light", "available"},
			wantCalls:  []string{client.MethodThemeSet},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodThemeSet, themeAnswer{ID: "honeycomb-light", Available: []string{"honeycomb-dark", "honeycomb-light"}})
			},
		},
		{
			name:       "theme set reports an unknown theme",
			args:       []string{"theme", "set", "neon"},
			wantCode:   exitError,
			wantStderr: []string{"theme set"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodThemeSet, &client.RPCError{Code: -32602, Message: "theme \"neon\" is unknown"})
			},
		},
		{
			name:       "theme set needs an id",
			args:       []string{"theme", "set"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one theme id"},
		},
		{
			name:       "theme needs a subcommand",
			args:       []string{"theme"},
			wantCode:   exitUsage,
			wantStderr: []string{"theme needs a subcommand"},
		},
		{
			name:       "version prints the CLI and the protocol",
			args:       []string{"version"},
			wantCode:   exitOK,
			wantStdout: []string{"hc " + version, "protocol " + protocol.Version},
		},
		{
			name:     "version --json prints one document",
			args:     []string{"version", "--json"},
			wantCode: exitOK,
			wantJSON: true,
		},
		{
			name:       "an unknown command is a usage error",
			args:       []string{"frobnicate"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown command", "usage: hc"},
		},
		{
			name:       "no command is a usage error",
			args:       []string{},
			wantCode:   exitUsage,
			wantStderr: []string{"usage: hc"},
		},
		{
			name:       "help prints the overview",
			args:       []string{"help"},
			wantCode:   exitOK,
			wantStdout: []string{"usage: hc", "pair", "plugin", "theme"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			if tc.seed != nil {
				tc.seed(t, fake)
			}
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d\nstdout: %s\nstderr: %s", tc.args, code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
				}
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want it to hold %q", stderr.String(), want)
				}
			}
			if tc.wantJSON {
				if !json.Valid(stdout.Bytes()) {
					t.Fatalf("stdout = %q, want one valid JSON document", stdout.String())
				}
				var document map[string]json.RawMessage
				if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
					t.Fatalf("decode stdout: %v", err)
				}
				if len(document) == 0 {
					t.Fatalf("stdout = %q, want a populated document", stdout.String())
				}
			}
			for _, want := range tc.wantCalls {
				if !containsCall(fake.calls, want) {
					t.Fatalf("calls = %v, want %s", fake.calls, want)
				}
			}
		})
	}
}

// containsCall reports whether calls holds method.
func containsCall(calls []string, method string) bool {
	for _, call := range calls {
		if call == method {
			return true
		}
	}
	return false
}

// TestCommandsReleaseTheirClient proves a command that talks to the daemon
// closes its client, so a script never leaks a connection.
func TestCommandsReleaseTheirClient(t *testing.T) {
	for _, args := range [][]string{
		{"status"},
		{"pair", "--name", "phone"},
		{"revoke", "dev-1"},
		{"plugin", "list"},
		{"theme", "get"},
	} {
		fake := newFakeDaemon(t)
		fake.seed(t, client.MethodPairingCreate, pairingAnswer{Code: "12345678", DeviceName: "phone", ExpiresAt: timeFixture})
		fake.seed(t, client.MethodPairingRevoke, map[string]any{"ok": true})
		c, _, _ := newTestCLI(fake)
		if code := c.run(args); code != exitOK {
			t.Fatalf("run(%v) = %d, want 0", args, code)
		}
		if !fake.closed {
			t.Fatalf("run(%v) left the client open", args)
		}
	}
}

// TestCommandsSendTheDocumentedParams pins the request payloads, which the
// daemon validates.
func TestCommandsSendTheDocumentedParams(t *testing.T) {
	fake := newFakeDaemon(t)
	fake.seed(t, client.MethodPairingCreate, pairingAnswer{Code: "12345678", DeviceName: "phone", ExpiresAt: timeFixture})
	fake.seed(t, client.MethodPairingRevoke, map[string]any{"ok": true})
	fake.seed(t, client.MethodPluginEnable, pluginAnswer{OK: true, ID: "notes"})
	fake.seed(t, client.MethodThemeSet, themeAnswer{ID: "honeycomb-light"})
	c, _, _ := newTestCLI(fake)

	for _, args := range [][]string{
		{"pair", "--name", " phone "},
		{"revoke", " dev-1 "},
		{"plugin", "enable", " notes "},
		{"theme", "set", " honeycomb-light "},
	} {
		if code := c.run(args); code != exitOK {
			t.Fatalf("run(%v) = %d, want 0", args, code)
		}
	}

	checks := map[string]string{
		client.MethodPairingCreate: `"name":"phone"`,
		client.MethodPairingRevoke: `"deviceId":"dev-1"`,
		client.MethodPluginEnable:  `"id":"notes"`,
		client.MethodThemeSet:      `"id":"honeycomb-light"`,
	}
	for method, want := range checks {
		raw, ok := fake.params[method]
		if !ok {
			t.Fatalf("no params were sent for %s", method)
		}
		if !strings.Contains(string(raw), want) {
			t.Fatalf("%s params = %s, want it to hold %s", method, raw, want)
		}
	}
}

// TestStatusJSONCarriesTheBadge pins the shape of the status document.
func TestStatusJSONCarriesTheBadge(t *testing.T) {
	fake := newFakeDaemon(t)
	c, stdout, stderr := newTestCLI(fake)
	if code := c.run([]string{"status", "--json"}); code != exitOK {
		t.Fatalf("run(status --json) = %d, want 0: %s", code, stderr.String())
	}
	var document statusAnswer
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !document.Health.Healthy() || document.Health.Version != "1.2.3" {
		t.Fatalf("health = %+v, want the scripted daemon", document.Health)
	}
	if document.Badge == nil || document.Badge.TotalUnread != 3 {
		t.Fatalf("badge = %+v, want three unread notifications", document.Badge)
	}
	if document.Socket == "" {
		t.Fatal("socket is empty, want the resolved socket path")
	}
}
