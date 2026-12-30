package daemonlink_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// resourceRequests hands the requests a fake daemon received back to the test
// goroutine, so the assertions never touch a value the handler wrote.
func resourceRequests(capacity int) chan fakeRPC {
	return make(chan fakeRPC, capacity)
}

// TestResourceContractConstants pins the method and event names of the resource
// budget bridge, and fails unless every one of them is distinct.
func TestResourceContractConstants(t *testing.T) {
	constants := []struct {
		name string
		got  string
		want string
	}{
		{"MethodResourceBudgetGet", daemonlink.MethodResourceBudgetGet, "resource.budget.get"},
		{"MethodResourceBudgetSet", daemonlink.MethodResourceBudgetSet, "resource.budget.set"},
		{"MethodResourceStatus", daemonlink.MethodResourceStatus, "resource.status"},
		{"EventResourceBudgetChanged", daemonlink.EventResourceBudgetChanged, "resource.budget.changed"},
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

// TestResourceViewsMatchTheProtocolDefaults proves a daemon that holds no budget
// still yields the defaults and the bounds a settings screen renders, and that a
// bare answer is filled in the same way.
func TestResourceViewsMatchTheProtocolDefaults(t *testing.T) {
	view := daemonlink.DefaultResourceBudgetView()
	want := daemonlink.DefaultResourceBudgetLimits()
	if !reflect.DeepEqual(view.Limits, want) {
		t.Errorf("default limits = %+v, want %+v", view.Limits, want)
	}
	if want.MinSeconds != protocol.MinResourceSeconds || want.MaxSeconds != protocol.MaxResourceSeconds {
		t.Errorf("second bounds = %d..%d, want the protocol bounds", want.MinSeconds, want.MaxSeconds)
	}
	if want.MaxGlobalHeavyExecSlots != protocol.MaxGlobalHeavyExecSlots ||
		want.MinToolchainJobsPerAgent != protocol.MinToolchainJobsPerAgent {
		t.Errorf("limits = %+v, want the protocol bounds", want)
	}
	if got := view.Policy.GlobalHeavyExecSlots; got != protocol.DefaultGlobalHeavyExecSlots {
		t.Errorf("default global heavy exec slots = %d, want %d", got, protocol.DefaultGlobalHeavyExecSlots)
	}
	if !view.Policy.InProcessWorkBeeEnabled() || !view.Policy.ShareToolchainCacheEnabled() ||
		!view.Policy.PreferHTTPVirtualMCPEnabled() {
		t.Errorf("default policy = %+v, want every shared-resource switch on", view.Policy)
	}

	bare := daemonlink.ResourceBudgetView{}.Normalized()
	if !reflect.DeepEqual(bare, view) {
		t.Errorf("Normalized() of a bare view = %+v, want %+v", bare, view)
	}

	status := daemonlink.DefaultResourceStatus()
	if status.LiveAgentProcesses != 0 || status.EmbeddedWorkBeeSessions != 0 {
		t.Errorf("default status counters = %+v, want none observed", status)
	}
	if status.Policy.GlobalHeavyExecSlots != protocol.DefaultGlobalHeavyExecSlots {
		t.Errorf("default status policy = %+v, want the default budget", status.Policy)
	}
	if got := (daemonlink.ResourceStatus{}).Normalized(); !reflect.DeepEqual(got, status) {
		t.Errorf("Normalized() of a bare status = %+v, want %+v", got, status)
	}
}

// TestResourceBudgetViewJSONRoundTrip proves the wire shape of the budget view:
// the policy and the bounds survive a round trip through JSON under the names
// the daemon serves.
func TestResourceBudgetViewJSONRoundTrip(t *testing.T) {
	want := daemonlink.DefaultResourceBudgetView()
	want.Policy.SubagentIdleSeconds = 45
	want.Policy.GlobalHeavyExecSlots = 6
	want.Policy.ToolchainJobsPerAgent = 3
	want.Policy.InProcessWorkBee = promptBoolPtr(false)
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"subagentIdleSeconds":45`,
		`"globalHeavyExecSlots":6`,
		`"toolchainJobsPerAgent":3`,
		`"inProcessWorkBee":false`,
		`"minSeconds":1`,
		`"maxGlobalHeavyExecSlots":32`,
		`"minFreeMemoryRatio":0.05`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got daemonlink.ResourceBudgetView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

// TestResourceStatusJSONRoundTrip proves the wire shape of the live telemetry:
// every counter the settings screen shows survives a round trip through JSON
// under the names the daemon serves.
func TestResourceStatusJSONRoundTrip(t *testing.T) {
	want := daemonlink.DefaultResourceStatus()
	want.Policy.GlobalHeavyExecSlots = 5
	want.LiveAgentProcesses = 3
	want.EmbeddedWorkBeeSessions = 2
	want.EmbeddedWorkBeeEnabled = true
	want.VirtualMCPHTTPAddr = "127.0.0.1:7777"
	want.PooledMCPServers = 4
	want.HealthyMCPServers = 3
	want.ExecGateCapacity = 5
	want.ExecGateInUse = 2
	want.ExecGateQueued = 1
	want.FreeMemoryBytes = 6 << 30
	want.MemoryLowWatermark = true
	want.ReapedWorktrees = 7
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"liveAgentProcesses":3`,
		`"embeddedWorkBeeSessions":2`,
		`"embeddedWorkBeeEnabled":true`,
		`"virtualMcpHttpAddr":"127.0.0.1:7777"`,
		`"pooledMcpServers":4`,
		`"healthyMcpServers":3`,
		`"execGateCapacity":5`,
		`"execGateInUse":2`,
		`"execGateQueued":1`,
		`"freeMemoryBytes":6442450944`,
		`"memoryLowWatermark":true`,
		`"reapedWorktrees":7`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got daemonlink.ResourceStatus
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

// TestResourceBudgetReadsAndNormalizesTheAnswer checks that resource.budget.get
// carries no parameter and that a bare answer is completed by the bridge.
func TestResourceBudgetReadsAndNormalizesTheAnswer(t *testing.T) {
	requests := resourceRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"globalHeavyExecSlots":6},"limits":{"maxGlobalHeavyExecSlots":8}}`)
	})
	report, err := link.ResourceBudget(daemontestContext(t))
	if err != nil {
		t.Fatalf("ResourceBudget: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodResourceBudgetGet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodResourceBudgetGet)
	}
	if len(sent.Params) != 0 {
		t.Errorf("params = %s, want none", sent.Params)
	}
	if !report.Supported {
		t.Error("Supported = false, want true for a daemon that answered")
	}
	if got := report.View.Policy.GlobalHeavyExecSlots; got != 6 {
		t.Errorf("policy global heavy exec slots = %d, want 6", got)
	}
	if got := report.View.Limits.MaxGlobalHeavyExecSlots; got != 8 {
		t.Errorf("limit max global heavy exec slots = %d, want 8", got)
	}
	if got := report.View.Limits.MinSeconds; got != protocol.MinResourceSeconds {
		t.Errorf("limit min seconds = %d, want the protocol bound %d", got, protocol.MinResourceSeconds)
	}
	if report.View.Policy.InProcessWorkBee == nil || !report.View.Policy.InProcessWorkBeeEnabled() {
		t.Errorf("policy inProcessWorkBee = %v, want an explicit true", report.View.Policy.InProcessWorkBee)
	}
}

// TestResourceTelemetryReadsTheObservedCounters checks that resource.status
// carries no parameter and that the counters reach the caller unchanged.
func TestResourceTelemetryReadsTheObservedCounters(t *testing.T) {
	requests := resourceRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"liveAgentProcesses":3,"embeddedWorkBeeSessions":2,"pooledMcpServers":4,` +
			`"healthyMcpServers":3,"execGateCapacity":5,"execGateInUse":2,"execGateQueued":1,` +
			`"freeMemoryBytes":6442450944,"memoryLowWatermark":true,"reapedWorktrees":7}`)
	})
	report, err := link.ResourceTelemetry(daemontestContext(t))
	if err != nil {
		t.Fatalf("ResourceTelemetry: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodResourceStatus {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodResourceStatus)
	}
	if len(sent.Params) != 0 {
		t.Errorf("params = %s, want none", sent.Params)
	}
	if !report.Supported {
		t.Error("Supported = false, want true for a daemon that answered")
	}
	status := report.Status
	if status.LiveAgentProcesses != 3 || status.EmbeddedWorkBeeSessions != 2 {
		t.Errorf("agent counters = %+v, want the three processes and two embedded sessions", status)
	}
	if status.PooledMCPServers != 4 || status.HealthyMCPServers != 3 {
		t.Errorf("MCP counters = %+v, want four pooled and three healthy", status)
	}
	if status.ExecGateCapacity != 5 || status.ExecGateInUse != 2 || status.ExecGateQueued != 1 {
		t.Errorf("exec gate = %+v, want capacity five with two in use and one queued", status)
	}
	if status.FreeMemoryBytes != 6<<30 || !status.MemoryLowWatermark || status.ReapedWorktrees != 7 {
		t.Errorf("memory = %+v, want six gibibytes free under the watermark", status)
	}
	if got := status.Policy.GlobalHeavyExecSlots; got != protocol.DefaultGlobalHeavyExecSlots {
		t.Errorf("policy global heavy exec slots = %d, want the default %d", got, protocol.DefaultGlobalHeavyExecSlots)
	}
}

// TestSetResourceBudgetSendsTheNormalizedPolicy checks that resource.budget.set
// carries the policy itself, normalized before it leaves, and that the answer is
// reported as the daemon stores it.
func TestSetResourceBudgetSendsTheNormalizedPolicy(t *testing.T) {
	requests := resourceRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"subagentIdleSeconds":45,"globalHeavyExecSlots":2,` +
			`"toolchainJobsPerAgent":1,"inProcessWorkBee":false}}`)
	})
	view, err := link.ResourceBudgetSet(daemontestContext(t), protocol.ResourceBudgetPolicy{
		SubagentIdleSeconds:   45,
		GlobalHeavyExecSlots:  2,
		ToolchainJobsPerAgent: 1,
		InProcessWorkBee:      promptBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("ResourceBudgetSet: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodResourceBudgetSet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodResourceBudgetSet)
	}
	var policy protocol.ResourceBudgetPolicy
	if err := json.Unmarshal(sent.Params, &policy); err != nil {
		t.Fatalf("Unmarshal(resource.budget.set params) error = %v", err)
	}
	if policy.SubagentIdleSeconds != 45 || policy.GlobalHeavyExecSlots != 2 || policy.ToolchainJobsPerAgent != 1 {
		t.Errorf("sent policy = %+v, want the values the caller set", policy)
	}
	if policy.InProcessWorkBee == nil || policy.InProcessWorkBeeEnabled() {
		t.Errorf("sent inProcessWorkBee = %v, want an explicit false", policy.InProcessWorkBee)
	}
	if policy.ShareToolchainCache == nil || !policy.ShareToolchainCacheEnabled() {
		t.Errorf("sent shareToolchainCache = %v, want the default true", policy.ShareToolchainCache)
	}
	if policy.PreferHTTPVirtualMCP == nil || !policy.PreferHTTPVirtualMCPEnabled() {
		t.Errorf("sent preferHttpVirtualMcp = %v, want the default true", policy.PreferHTTPVirtualMCP)
	}
	if policy.CleanWorktreeTTLSeconds != protocol.DefaultCleanWorktreeTTLSeconds {
		t.Errorf("sent clean worktree TTL = %d, want the default %d",
			policy.CleanWorktreeTTLSeconds, protocol.DefaultCleanWorktreeTTLSeconds)
	}
	if got := view.Policy.GlobalHeavyExecSlots; got != 2 {
		t.Errorf("stored global heavy exec slots = %d, want 2", got)
	}
	if view.Limits.MaxSeconds != protocol.MaxResourceSeconds {
		t.Errorf("answer limits = %+v, want the protocol bounds", view.Limits)
	}
}

// TestResourceBudgetRefusesInvalidValuesBeforeTheRequestLeaves checks that a
// budget the daemon would refuse never reaches it: the protocol rules reject it
// first, and the refusal names the field.
func TestResourceBudgetRefusesInvalidValuesBeforeTheRequestLeaves(t *testing.T) {
	requests := resourceRequests(4)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage("{}")
	})
	cases := []struct {
		name   string
		policy protocol.ResourceBudgetPolicy
		field  string
	}{
		{"idle seconds below the floor", protocol.ResourceBudgetPolicy{SubagentIdleSeconds: -1}, "subagentIdleSeconds"},
		{"idle seconds above the ceiling", protocol.ResourceBudgetPolicy{SubagentIdleSeconds: protocol.MaxResourceSeconds + 1}, "subagentIdleSeconds"},
		{"heavy exec slots above the ceiling", protocol.ResourceBudgetPolicy{GlobalHeavyExecSlots: protocol.MaxGlobalHeavyExecSlots + 1}, "globalHeavyExecSlots"},
		{"jobs per agent above the ceiling", protocol.ResourceBudgetPolicy{ToolchainJobsPerAgent: protocol.MaxToolchainJobsPerAgent + 1}, "toolchainJobsPerAgent"},
	}
	for _, tc := range cases {
		if _, err := link.ResourceBudgetSet(daemontestContext(t), tc.policy); err == nil {
			t.Errorf("%s: ResourceBudgetSet accepted %+v", tc.name, tc.policy)
		} else if !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: error = %v, want it to name %s", tc.name, err, tc.field)
		}
	}
	if len(requests) != 0 {
		t.Errorf("the daemon received %d requests, want none of the refused budgets", len(requests))
	}
}

// TestOlderDaemonDegradesToTheDefaultResourcePolicy proves the bridge turns the
// method-not-found answer of a daemon that predates the resource control plane
// into the default policy instead of an error, so a window keeps working against
// an older honeycombd.
func TestOlderDaemonDegradesToTheDefaultResourcePolicy(t *testing.T) {
	link := fakeDaemon(t, func(fakeRPC) any {
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	ctx := daemontestContext(t)

	budget, err := link.ResourceBudget(ctx)
	if err != nil {
		t.Fatalf("ResourceBudget error = %v, want the default policy and no error", err)
	}
	if budget.Supported {
		t.Error("ResourceBudget Supported = true, want false for a daemon without the resource budget")
	}
	if !reflect.DeepEqual(budget.View, daemonlink.DefaultResourceBudgetView()) {
		t.Errorf("ResourceBudget view = %+v, want the default view", budget.View)
	}

	telemetry, err := link.ResourceTelemetry(ctx)
	if err != nil {
		t.Fatalf("ResourceTelemetry error = %v, want the default status and no error", err)
	}
	if telemetry.Supported {
		t.Error("ResourceTelemetry Supported = true, want false for a daemon without the resource telemetry")
	}
	if !reflect.DeepEqual(telemetry.Status, daemonlink.DefaultResourceStatus()) {
		t.Errorf("ResourceTelemetry status = %+v, want the default status", telemetry.Status)
	}

	// The raw readers keep reporting the answer, so a caller that has to tell an
	// older daemon apart still can.
	if _, err := link.ResourceBudgetGet(ctx); !daemonlink.IsMethodNotFound(err) {
		t.Errorf("ResourceBudgetGet error = %v, want a method-not-found answer", err)
	}
	if _, err := link.ResourceStatus(ctx); !daemonlink.IsMethodNotFound(err) {
		t.Errorf("ResourceStatus error = %v, want a method-not-found answer", err)
	}
}

// TestResourceBudgetEventsAreRecognized checks that only the budget change event
// asks for a fresh budget view.
func TestResourceBudgetEventsAreRecognized(t *testing.T) {
	if !daemonlink.IsResourceBudgetEvent(daemonlink.EventResourceBudgetChanged) {
		t.Error("IsResourceBudgetEvent(resource.budget.changed) = false, want true")
	}
	for _, event := range []string{
		"", "resource", "resource.budget", "resource.budget.changed.extra",
		"resource.status", "resource.budget.get", daemonlink.EventPromptSettingsChanged,
	} {
		if daemonlink.IsResourceBudgetEvent(event) {
			t.Errorf("IsResourceBudgetEvent(%q) = true, want false", event)
		}
	}
}
