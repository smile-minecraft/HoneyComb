package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeDaemon is an offline HoneyCombClient that answers from a scripted table,
// so the CLI tests never touch a socket.
type fakeDaemon struct {
	// results maps a method name to the raw result payload.
	results map[string]json.RawMessage
	// failures maps a method name to the error the call reports.
	failures map[string]error
	// calls records the methods that were called, in order.
	calls []string
	// params records the payload of every call by method name.
	params map[string]json.RawMessage
	closed bool
}

// newFakeDaemon seeds a fake with a healthy daemon and an empty badge.
func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	fake := &fakeDaemon{
		results:  map[string]json.RawMessage{},
		failures: map[string]error{},
		params:   map[string]json.RawMessage{},
	}
	fake.seed(t, client.MethodSystemHealth, client.HealthStatus{
		Status:          "ok",
		OK:              true,
		Version:         "1.2.3",
		ProtocolVersion: protocol.Version,
		UptimeSeconds:   42,
	})
	fake.seed(t, client.MethodNotificationBadgeState, protocol.NotificationBadgeState{
		TotalUnread: 3,
		UpdatedAt:   timeFixture,
	})
	fake.seed(t, client.MethodThemeGet, themeAnswer{ID: installedThemeID, Available: []string{installedThemeID, "honeycomb-light"}})
	fake.seed(t, client.MethodPluginList, pluginAnswer{Plugins: []pluginSummary{{
		ID:      "notes",
		Name:    "Notes",
		Version: "1.0.0",
		Source:  "user",
		Runtime: "embedded",
		State:   "enabled",
	}}})
	return fake
}

// seed registers one scripted result.
func (f *fakeDaemon) seed(t *testing.T, method string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode the %s result: %v", method, err)
	}
	f.results[method] = raw
}

// fail makes one method report err.
func (f *fakeDaemon) fail(method string, err error) { f.failures[method] = err }

// Call answers one scripted method.
func (f *fakeDaemon) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	f.calls = append(f.calls, method)
	if params != nil {
		if raw, err := json.Marshal(params); err == nil {
			f.params[method] = raw
		}
	}
	if err, ok := f.failures[method]; ok {
		return nil, err
	}
	raw, ok := f.results[method]
	if !ok {
		return nil, &client.RPCError{Code: -32601, Message: "method not found: " + method}
	}
	return raw, nil
}

// Health answers system.health.
func (f *fakeDaemon) Health(ctx context.Context) (client.HealthStatus, error) {
	raw, err := f.Call(ctx, client.MethodSystemHealth, nil)
	if err != nil {
		return client.HealthStatus{}, err
	}
	var status client.HealthStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return client.HealthStatus{}, err
	}
	return status, nil
}

// ListEvents reports no event, which no CLI command asks for.
func (f *fakeDaemon) ListEvents(context.Context, int64) ([]client.Event, error) {
	return nil, nil
}

// Subscribe reports no stream, which no CLI command asks for.
func (f *fakeDaemon) Subscribe(context.Context, int64) (<-chan client.Event, error) {
	return nil, errors.New("hc: streaming is not part of the CLI")
}

// NotificationBadge answers notifications.badge_state.
func (f *fakeDaemon) NotificationBadge(ctx context.Context) (protocol.NotificationBadgeState, error) {
	raw, err := f.Call(ctx, client.MethodNotificationBadgeState, nil)
	if err != nil {
		return protocol.NotificationBadgeState{}, err
	}
	var badge protocol.NotificationBadgeState
	if err := json.Unmarshal(raw, &badge); err != nil {
		return protocol.NotificationBadgeState{}, err
	}
	return badge, nil
}

// MarkRead answers notifications.mark_read.
func (f *fakeDaemon) MarkRead(ctx context.Context, ack client.ReadAck) error {
	_, err := f.Call(ctx, client.MethodNotificationsMarkRead, ack)
	return err
}

// WorkList answers work.list.
func (f *fakeDaemon) WorkList(ctx context.Context, filter client.WorkFilter) ([]engine.Work, error) {
	if _, err := f.Call(ctx, client.MethodWorkList, filter); err != nil {
		return nil, err
	}
	return []engine.Work{}, nil
}

// UsageSnapshot answers gateway.usageSnapshot.
func (f *fakeDaemon) UsageSnapshot(context.Context, string) (protocol.UsageAndContextSnapshot, error) {
	return protocol.UsageAndContextSnapshot{}, errors.New("hc: usage is not part of the CLI")
}

// PlanHexMap answers gateway.planHexMap.
func (f *fakeDaemon) PlanHexMap(context.Context, string) (protocol.PlanHexMapSnapshot, error) {
	return protocol.PlanHexMapSnapshot{}, errors.New("hc: the hex map is not part of the CLI")
}

// Close marks the fake closed, which proves a command releases its client.
func (f *fakeDaemon) Close() error {
	f.closed = true
	return nil
}

// newTestCLI builds a CLI wired to fake, capturing its output.
func newTestCLI(fake *fakeDaemon) (*cli, *bytes.Buffer, *bytes.Buffer) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout: stdout,
		stderr: stderr,
		dial: func(string, time.Duration) (client.HoneyCombClient, error) {
			return fake, nil
		},
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		runDaemon: func(context.Context, string, []string) (int, error) {
			return exitOK, nil
		},
		probe:     func(string) bool { return false },
		lookupEnv: func(string) string { return "" },
		now:       func() time.Time { return timeFixture },
		timeout:   time.Second,
	}
	return c, stdout, stderr
}
