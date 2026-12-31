package client

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestResourceBudgetContractConstants pins the method and event names of the
// resource budget and resource telemetry contract, and fails unless every one
// of them is distinct.
func TestResourceBudgetContractConstants(t *testing.T) {
	constants := []struct {
		name string
		got  string
		want string
	}{
		{"MethodResourceBudgetGet", MethodResourceBudgetGet, "resource.budget.get"},
		{"MethodResourceBudgetSet", MethodResourceBudgetSet, "resource.budget.set"},
		{"MethodResourceStatus", MethodResourceStatus, "resource.status"},
		{"EventResourceBudgetChanged", EventResourceBudgetChanged, "resource.budget.changed"},
	}
	seen := map[string]string{}
	for _, tc := range constants {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
		if other, dup := seen[tc.got]; dup {
			t.Errorf("%s reuses the name %q of %s", tc.name, tc.got, other)
		}
		seen[tc.got] = tc.name
	}
}

// TestResourceBudgetViewJSONAndNormalize proves the wire shape of the resource
// budget view: the policy and the bounds survive a round trip through JSON
// under the names the daemon serves, and a daemon answering with a bare policy
// still yields the defaults and the protocol bounds.
func TestResourceBudgetViewJSONAndNormalize(t *testing.T) {
	sharedCacheOff := false
	want := DefaultResourceBudgetView()
	want.Policy.UpstreamMCPIdleSeconds = 120
	want.Policy.GlobalHeavyExecSlots = 3
	want.Policy.ShareToolchainCache = &sharedCacheOff
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"policy":{"upstreamMcpIdleSeconds":120,"maxToolResultBytes":32768,"leadIdleSeconds":600,`,
		`"shareToolchainCache":false`, `"preferHttpVirtualMcp":true`, `"inProcessWorkBee":true`,
		`"limits":{"minSeconds":1,"maxSeconds":86400,"minToolResultBytes":1,"maxToolResultBytes":1048576,`,
		`"minGlobalHeavyExecSlots":1,"maxGlobalHeavyExecSlots":32`,
		`"minToolchainJobsPerAgent":1,"maxToolchainJobsPerAgent":16`,
		`"minFreeMemoryRatio":0.05,"maxFreeMemoryRatio":0.5}`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got ResourceBudgetView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}

	var bare ResourceBudgetView
	if err := json.Unmarshal([]byte(`{"policy":{"globalHeavyExecSlots":6}}`), &bare); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	normalized := bare.Normalized()
	if normalized.Policy.GlobalHeavyExecSlots != 6 {
		t.Errorf("global heavy exec slots = %d, want the served 6", normalized.Policy.GlobalHeavyExecSlots)
	}
	if normalized.Policy.UpstreamMCPIdleSeconds != protocol.DefaultUpstreamMCPIdleSeconds {
		t.Errorf("upstream mcp idle seconds = %d, want the default %d",
			normalized.Policy.UpstreamMCPIdleSeconds, protocol.DefaultUpstreamMCPIdleSeconds)
	}
	if normalized.Policy.ShareToolchainCache == nil || !normalized.Policy.ShareToolchainCacheEnabled() {
		t.Errorf("share toolchain cache = %v, want an explicit true", normalized.Policy.ShareToolchainCache)
	}
	if normalized.Policy.InProcessWorkBee == nil || !normalized.Policy.InProcessWorkBeeEnabled() {
		t.Errorf("in process workbee = %v, want an explicit true", normalized.Policy.InProcessWorkBee)
	}
	if !reflect.DeepEqual(normalized.Limits, DefaultResourceBudgetLimits()) {
		t.Errorf("limits = %+v, want the protocol bounds %+v", normalized.Limits, DefaultResourceBudgetLimits())
	}
	defaults := DefaultResourceBudgetView()
	if !reflect.DeepEqual(defaults.Normalized(), defaults) {
		t.Errorf("DefaultResourceBudgetView() is not normalized: %+v", defaults.Normalized())
	}
}

// TestResourceStatusJSONRoundTrip proves the wire shape of the live resource
// telemetry: the budget the daemon throttles under and every observed counter
// survive a round trip through JSON under the names the daemon serves.
func TestResourceStatusJSONRoundTrip(t *testing.T) {
	embeddedOff := false
	policy := protocol.DefaultResourceBudgetPolicy()
	policy.InProcessWorkBee = &embeddedOff
	want := ResourceStatus{
		Policy:                  policy,
		LiveAgentProcesses:      3,
		EmbeddedWorkBeeSessions: 2,
		EmbeddedWorkBeeEnabled:  false,
		VirtualMCPHTTPAddr:      "127.0.0.1:7728",
		PooledMCPServers:        5,
		HealthyMCPServers:       4,
		ExecGateCapacity:        4,
		ExecGateInUse:           2,
		ExecGateQueued:          1,
		FreeMemoryBytes:         8 << 30,
		MemoryLowWatermark:      true,
		ReapedWorktrees:         7,
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"policy":{"upstreamMcpIdleSeconds":300,"maxToolResultBytes":32768`,
		`"inProcessWorkBee":false`,
		`"liveAgentProcesses":3`, `"embeddedWorkBeeSessions":2`, `"embeddedWorkBeeEnabled":false`,
		`"virtualMcpHttpAddr":"127.0.0.1:7728"`, `"pooledMcpServers":5`, `"healthyMcpServers":4`,
		`"execGateCapacity":4`, `"execGateInUse":2`, `"execGateQueued":1`,
		`"freeMemoryBytes":8589934592`, `"memoryLowWatermark":true`, `"reapedWorktrees":7`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got ResourceStatus
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}

	// A daemon that answers the counters alone still reports the budget it
	// applies, and the counters it did report are left untouched.
	var bare ResourceStatus
	if err := json.Unmarshal([]byte(`{"liveAgentProcesses":1,"freeMemoryBytes":1048576}`), &bare); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	normalized := bare.Normalized()
	if !reflect.DeepEqual(normalized.Policy, protocol.DefaultResourceBudgetPolicy()) {
		t.Errorf("policy = %+v, want the default budget %+v", normalized.Policy,
			protocol.DefaultResourceBudgetPolicy())
	}
	if normalized.LiveAgentProcesses != 1 || normalized.FreeMemoryBytes != 1048576 {
		t.Errorf("counters = %+v, want the served ones", normalized)
	}
	if normalized.PooledMCPServers != 0 || normalized.ReapedWorktrees != 0 || normalized.MemoryLowWatermark {
		t.Errorf("counters = %+v, want the unreported ones left at zero", normalized)
	}
}

// resourceBoolValue returns a pointer to a copy of value, for the optional flags
// of a resource budget a test sets explicitly.
func resourceBoolValue(value bool) *bool {
	v := value
	return &v
}

// newResourceBudgetClient serves the given stub answers on a unix socket and
// returns the local client a test drives them through, with every parameter
// payload the daemon saw.
func newResourceBudgetClient(t *testing.T, results map[string]string) (*LocalClient, map[string]json.RawMessage) {
	t.Helper()
	server, seen := stubMethods(t, results)
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	return api, seen
}

// TestClientResourceBudgetAndStatusCalls pins the three methods the client
// sends, the budget it normalizes before sending, and the answers it decodes.
func TestClientResourceBudgetAndStatusCalls(t *testing.T) {
	api, seen := newResourceBudgetClient(t, map[string]string{
		MethodResourceBudgetGet: `{"policy":{"upstreamMcpIdleSeconds":120,"globalHeavyExecSlots":3,"shareToolchainCache":false,"preferHttpVirtualMcp":true,"inProcessWorkBee":true}}`,
		MethodResourceBudgetSet: `{"policy":{"upstreamMcpIdleSeconds":900,"maxToolResultBytes":65536,"leadIdleSeconds":600,"subagentIdleSeconds":30,"ephemeralIdleSeconds":10,"globalHeavyExecSlots":8,"toolchainJobsPerAgent":4,"minFreeMemoryRatio":0.2,"cleanWorktreeTtlSeconds":120,"shareToolchainCache":true,"preferHttpVirtualMcp":false,"inProcessWorkBee":true},"limits":{"minSeconds":1,"maxSeconds":86400,"minToolResultBytes":1,"maxToolResultBytes":1048576,"minGlobalHeavyExecSlots":1,"maxGlobalHeavyExecSlots":32,"minToolchainJobsPerAgent":1,"maxToolchainJobsPerAgent":16,"minFreeMemoryRatio":0.05,"maxFreeMemoryRatio":0.5}}`,
		MethodResourceStatus:    `{"policy":{"globalHeavyExecSlots":8},"liveAgentProcesses":3,"embeddedWorkBeeSessions":2,"embeddedWorkBeeEnabled":true,"virtualMcpHttpAddr":"127.0.0.1:7728","pooledMcpServers":5,"healthyMcpServers":4,"execGateCapacity":8,"execGateInUse":2,"execGateQueued":1,"freeMemoryBytes":8589934592,"memoryLowWatermark":true,"reapedWorktrees":7}`,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	budget, err := api.ResourceBudgetGet(ctx)
	if err != nil {
		t.Fatalf("ResourceBudgetGet() error = %v", err)
	}
	if budget.Policy.UpstreamMCPIdleSeconds != 120 || budget.Policy.GlobalHeavyExecSlots != 3 {
		t.Errorf("budget = %+v, want the served policy", budget.Policy)
	}
	if budget.Policy.ShareToolchainCacheEnabled() {
		t.Errorf("share toolchain cache = %v, want the served false", budget.Policy.ShareToolchainCache)
	}
	if budget.Policy.LeadIdleSeconds != protocol.DefaultLeadIdleSeconds {
		t.Errorf("lead idle seconds = %d, want the default %d", budget.Policy.LeadIdleSeconds,
			protocol.DefaultLeadIdleSeconds)
	}
	if !reflect.DeepEqual(budget.Limits, DefaultResourceBudgetLimits()) {
		t.Errorf("limits = %+v, want the protocol bounds the daemon left out", budget.Limits)
	}

	updated, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{
		UpstreamMCPIdleSeconds: 900,
		MaxToolResultBytes:     65536,
		GlobalHeavyExecSlots:   8,
		ToolchainJobsPerAgent:  4,
		MinFreeMemoryRatio:     0.2,
		PreferHTTPVirtualMCP:   resourceBoolValue(false),
	})
	if err != nil {
		t.Fatalf("ResourceBudgetSet() error = %v", err)
	}
	var sentBudget protocol.ResourceBudgetPolicy
	if err := json.Unmarshal(seen[MethodResourceBudgetSet], &sentBudget); err != nil {
		t.Fatalf("Unmarshal(resource.budget.set params) error = %v", err)
	}
	wantBudget := protocol.ResourceBudgetPolicy{
		UpstreamMCPIdleSeconds:  900,
		MaxToolResultBytes:      65536,
		LeadIdleSeconds:         protocol.DefaultLeadIdleSeconds,
		SubagentIdleSeconds:     protocol.DefaultSubagentIdleSeconds,
		EphemeralIdleSeconds:    protocol.DefaultEphemeralIdleSeconds,
		GlobalHeavyExecSlots:    8,
		ToolchainJobsPerAgent:   4,
		MinFreeMemoryRatio:      0.2,
		CleanWorktreeTTLSeconds: protocol.DefaultCleanWorktreeTTLSeconds,
		ShareToolchainCache:     resourceBoolValue(true),
		PreferHTTPVirtualMCP:    resourceBoolValue(false),
		InProcessWorkBee:        resourceBoolValue(true),
	}
	if !reflect.DeepEqual(sentBudget, wantBudget) {
		t.Errorf("resource.budget.set params = %+v, want the normalized budget %+v", sentBudget, wantBudget)
	}
	if updated.Policy.GlobalHeavyExecSlots != 8 || updated.Policy.PreferHTTPVirtualMCPEnabled() {
		t.Errorf("ResourceBudgetSet() = %+v, want the budget the daemon stored", updated.Policy)
	}

	status, err := api.ResourceStatus(ctx)
	if err != nil {
		t.Fatalf("ResourceStatus() error = %v", err)
	}
	if status.LiveAgentProcesses != 3 || status.EmbeddedWorkBeeSessions != 2 || !status.EmbeddedWorkBeeEnabled {
		t.Errorf("status = %+v, want the served agent and workbee counts", status)
	}
	if status.VirtualMCPHTTPAddr != "127.0.0.1:7728" {
		t.Errorf("virtual mcp http addr = %q, want the served address", status.VirtualMCPHTTPAddr)
	}
	if status.PooledMCPServers != 5 || status.HealthyMCPServers != 4 {
		t.Errorf("mcp servers = %d pooled, %d healthy, want 5 and 4", status.PooledMCPServers,
			status.HealthyMCPServers)
	}
	if status.ExecGateCapacity != 8 || status.ExecGateInUse != 2 || status.ExecGateQueued != 1 {
		t.Errorf("exec gate = %d capacity, %d in use, %d queued, want 8, 2 and 1",
			status.ExecGateCapacity, status.ExecGateInUse, status.ExecGateQueued)
	}
	if status.FreeMemoryBytes != 8589934592 || !status.MemoryLowWatermark || status.ReapedWorktrees != 7 {
		t.Errorf("status = %+v, want the served memory and reaped worktree counts", status)
	}
	if status.Policy.GlobalHeavyExecSlots != 8 {
		t.Errorf("status policy = %+v, want the served budget", status.Policy)
	}
	if status.Policy.LeadIdleSeconds != protocol.DefaultLeadIdleSeconds {
		t.Errorf("status policy lead idle seconds = %d, want the default %d", status.Policy.LeadIdleSeconds,
			protocol.DefaultLeadIdleSeconds)
	}
}

// TestClientResourceBudgetRejectsInvalidBudgetBeforeCalling proves the client
// refuses a budget the protocol rules reject, keeps the field errors reachable,
// and never sends such a value to the daemon.
func TestClientResourceBudgetRejectsInvalidBudgetBeforeCalling(t *testing.T) {
	api, seen := newResourceBudgetClient(t, map[string]string{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name string
		call func() error
	}{
		{"resource.budget.set above the heavy exec ceiling", func() error {
			_, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{
				GlobalHeavyExecSlots: protocol.MaxGlobalHeavyExecSlots + 1,
			})
			return err
		}},
		{"resource.budget.set with a tool result budget over the ceiling", func() error {
			_, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{
				MaxToolResultBytes: protocol.MaxToolResultBytesCeiling + 1,
			})
			return err
		}},
		{"resource.budget.set with a free memory ratio over the ceiling", func() error {
			_, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{
				MinFreeMemoryRatio: 0.9,
			})
			return err
		}},
		{"resource.budget.set with a negative idle timeout", func() error {
			_, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{
				LeadIdleSeconds: -1,
			})
			return err
		}},
	}
	for _, tc := range cases {
		err := tc.call()
		if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s error = %v, want ErrInvalidConfig", tc.name, err)
		}
		var validation *protocol.ValidationError
		if !errors.As(err, &validation) {
			t.Errorf("%s error = %v, want the field errors to stay reachable", tc.name, err)
		}
	}
	if len(seen) != 0 {
		t.Errorf("the daemon saw %d calls, want none: an invalid budget must not reach it", len(seen))
	}
}

// TestClientResourceBudgetReportsDaemonErrors proves a daemon that predates the
// contract answers method-not-found, and that the client hands the JSON-RPC
// error of every one of the three methods back to the caller.
func TestClientResourceBudgetReportsDaemonErrors(t *testing.T) {
	api, _ := newResourceBudgetClient(t, map[string]string{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	calls := []struct {
		name string
		call func() error
	}{
		{"resource.budget.get", func() error {
			_, err := api.ResourceBudgetGet(ctx)
			return err
		}},
		{"resource.budget.set", func() error {
			_, err := api.ResourceBudgetSet(ctx, protocol.DefaultResourceBudgetPolicy())
			return err
		}},
		{"resource.status", func() error {
			_, err := api.ResourceStatus(ctx)
			return err
		}},
	}
	for _, tc := range calls {
		err := tc.call()
		if err == nil {
			t.Fatalf("%s on a daemon without the method = nil, want a method error", tc.name)
		}
		requireRPCError(t, err, CodeMethodNotFound)
	}
}

// TestClientResourceBudgetSetAtSendsTheVersionItRead proves a versioned write
// carries the version the caller read, so the daemon can refuse a change another
// writer made in between, and that the answer names the version it now holds.
func TestClientResourceBudgetSetAtSendsTheVersionItRead(t *testing.T) {
	api, seen := newResourceBudgetClient(t, map[string]string{
		MethodResourceBudgetSet: `{"policy":{"upstreamMcpIdleSeconds":900},"version":8}`,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	updated, err := api.ResourceBudgetSetAt(ctx, protocol.ResourceBudgetPolicy{UpstreamMCPIdleSeconds: 900}, 7)
	if err != nil {
		t.Fatalf("ResourceBudgetSetAt() error = %v", err)
	}
	if updated.Version != 8 {
		t.Errorf("version = %d, want 8", updated.Version)
	}
	var params struct {
		UpstreamMCPIdleSeconds int    `json:"upstreamMcpIdleSeconds"`
		ExpectedVersion        *int64 `json:"expectedVersion"`
	}
	if err := json.Unmarshal(seen[MethodResourceBudgetSet], &params); err != nil {
		t.Fatalf("Unmarshal(resource.budget.set params) error = %v", err)
	}
	if params.UpstreamMCPIdleSeconds != 900 {
		t.Errorf("upstreamMcpIdleSeconds = %d, want the budget itself on the wire", params.UpstreamMCPIdleSeconds)
	}
	if params.ExpectedVersion == nil || *params.ExpectedVersion != 7 {
		t.Errorf("expectedVersion = %v, want the version the caller read", params.ExpectedVersion)
	}

	// An unversioned write carries no version at all, which is what a client that
	// predates the version sends.
	if _, err := api.ResourceBudgetSet(ctx, protocol.ResourceBudgetPolicy{UpstreamMCPIdleSeconds: 900}); err != nil {
		t.Fatalf("ResourceBudgetSet() error = %v", err)
	}
	var plain map[string]any
	if err := json.Unmarshal(seen[MethodResourceBudgetSet], &plain); err != nil {
		t.Fatalf("Unmarshal(resource.budget.set params) error = %v", err)
	}
	if _, present := plain["expectedVersion"]; present {
		t.Errorf("params = %v, want no expectedVersion on an unversioned write", plain)
	}
}
