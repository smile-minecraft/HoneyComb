package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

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
func (f *fakeDaemon) WorkList(ctx context.Context, filter client.WorkFilter) ([]client.Work, error) {
	if _, err := f.Call(ctx, client.MethodWorkList, filter); err != nil {
		return nil, err
	}
	return []client.Work{}, nil
}

// UsageSnapshot answers gateway.usageSnapshot.
func (f *fakeDaemon) UsageSnapshot(context.Context, string) (protocol.UsageAndContextSnapshot, error) {
	return protocol.UsageAndContextSnapshot{}, errors.New("hc: usage is not part of the CLI")
}

// PlanHexMap answers gateway.planHexMap.
func (f *fakeDaemon) PlanHexMap(context.Context, string) (protocol.PlanHexMapSnapshot, error) {
	return protocol.PlanHexMapSnapshot{}, errors.New("hc: the hex map is not part of the CLI")
}

// ActivePlanHexMap answers gateway.activePlanHexMap.
func (f *fakeDaemon) ActivePlanHexMap(context.Context, string) (protocol.PlanHexMapSnapshot, error) {
	return protocol.PlanHexMapSnapshot{}, errors.New("hc: the hex map is not part of the CLI")
}

// Close marks the fake closed, which proves a command releases its client.
func (f *fakeDaemon) Close() error {
	f.closed = true
	return nil
}

// callInto sends one capability method through the scripted table and decodes
// its result into out.
func (f *fakeDaemon) callInto(ctx context.Context, method string, params any, out any) error {
	raw, err := f.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// MCPList answers mcp.list.
func (f *fakeDaemon) MCPList(ctx context.Context) ([]client.ManagedMCPServerView, error) {
	var out []client.ManagedMCPServerView
	return out, f.callInto(ctx, client.MethodMCPList, nil, &out)
}

// MCPUpsert answers mcp.upsert.
func (f *fakeDaemon) MCPUpsert(ctx context.Context, server client.MCPServerUpsert) (client.ManagedMCPServerView, error) {
	var out client.ManagedMCPServerView
	return out, f.callInto(ctx, client.MethodMCPUpsert, server, &out)
}

// MCPRemove answers mcp.remove.
func (f *fakeDaemon) MCPRemove(ctx context.Context, id string) error {
	_, err := f.Call(ctx, client.MethodMCPRemove, map[string]string{"id": id})
	return err
}

// MCPTest answers mcp.test.
func (f *fakeDaemon) MCPTest(ctx context.Context, id string) (client.MCPTestResult, error) {
	var out client.MCPTestResult
	return out, f.callInto(ctx, client.MethodMCPTest, map[string]string{"id": id}, &out)
}

// SkillList answers skill.list.
func (f *fakeDaemon) SkillList(ctx context.Context, params client.SkillListParams) ([]client.SkillSummary, error) {
	var out []client.SkillSummary
	return out, f.callInto(ctx, client.MethodSkillList, params, &out)
}

// SkillUpsert answers skill.upsert.
func (f *fakeDaemon) SkillUpsert(ctx context.Context, skill client.SkillUpsert) (client.SkillDetail, error) {
	var out client.SkillDetail
	return out, f.callInto(ctx, client.MethodSkillUpsert, skill, &out)
}

// SkillRemove answers skill.remove.
func (f *fakeDaemon) SkillRemove(ctx context.Context, name string) error {
	_, err := f.Call(ctx, client.MethodSkillRemove, map[string]string{"name": name})
	return err
}

// SkillSync answers skill.sync.
func (f *fakeDaemon) SkillSync(ctx context.Context, params client.SkillSyncParams) ([]client.SkillSyncAccountStatus, error) {
	var out []client.SkillSyncAccountStatus
	return out, f.callInto(ctx, client.MethodSkillSync, params, &out)
}

// CapabilityBindingsGet answers capability.bindings.get.
func (f *fakeDaemon) CapabilityBindingsGet(ctx context.Context) (client.CapabilityBindings, error) {
	var out client.CapabilityBindings
	return out, f.callInto(ctx, client.MethodCapabilityBindingsGet, nil, &out)
}

// CapabilityBindingsSet answers capability.bindings.set.
func (f *fakeDaemon) CapabilityBindingsSet(ctx context.Context, bindings client.CapabilityBindings) (client.CapabilityBindings, error) {
	var out client.CapabilityBindings
	return out, f.callInto(ctx, client.MethodCapabilityBindingsSet, bindings, &out)
}

// CapabilityImportPreview answers capability.import.preview.
func (f *fakeDaemon) CapabilityImportPreview(ctx context.Context, params client.CapabilityImportPreviewParams) (client.CapabilityImportPreviewResult, error) {
	var out client.CapabilityImportPreviewResult
	return out, f.callInto(ctx, client.MethodCapabilityImportPreview, params, &out)
}

// CapabilityImportApply answers capability.import.apply.
func (f *fakeDaemon) CapabilityImportApply(ctx context.Context, params client.CapabilityImportApplyParams) (client.CapabilityImportApplyResult, error) {
	var out client.CapabilityImportApplyResult
	return out, f.callInto(ctx, client.MethodCapabilityImportApply, params, &out)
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
