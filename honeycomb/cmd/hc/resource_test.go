package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// resourceGateway serves the resource budget and live telemetry methods of
// honeycombd from memory over a loopback TCP address, so the CLI drives the real
// SDK client of the workspace without starting a daemon process and without
// binding a unix socket.
type resourceGateway struct {
	mu            sync.Mutex
	policy        protocol.ResourceBudgetPolicy
	status        client.ResourceStatus
	failures      map[string]error
	setCalls      int
	lastSetPolicy *protocol.ResourceBudgetPolicy
}

// resourceGatewaySnapshot is the state of the stand-in daemon after the CLI ran,
// copied under its lock so a test reads a consistent picture.
type resourceGatewaySnapshot struct {
	policy        protocol.ResourceBudgetPolicy
	status        client.ResourceStatus
	setCalls      int
	lastSetPolicy *protocol.ResourceBudgetPolicy
}

// defaultResourceStatus is the telemetry the stand-in daemon observes when a
// test does not seed another one.
func defaultResourceStatus() client.ResourceStatus {
	return client.ResourceStatus{
		Policy:                  protocol.DefaultResourceBudgetPolicy(),
		LiveAgentProcesses:      3,
		EmbeddedWorkBeeSessions: 2,
		EmbeddedWorkBeeEnabled:  true,
		VirtualMCPHTTPAddr:      "127.0.0.1:8899",
		PooledMCPServers:        4,
		HealthyMCPServers:       3,
		ExecGateCapacity:        4,
		ExecGateInUse:           1,
		ExecGateQueued:          2,
		FreeMemoryBytes:         3 * 1024 * 1024 * 1024,
		MemoryLowWatermark:      false,
		ReapedWorktrees:         12,
	}
}

// startResourceGateway serves the resource surface on a loopback TCP address
// and reports the address it bound.
func startResourceGateway(t *testing.T) (string, *resourceGateway) {
	t.Helper()
	state := &resourceGateway{
		policy:   protocol.DefaultResourceBudgetPolicy(),
		status:   defaultResourceStatus(),
		failures: map[string]error{},
	}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodResourceBudgetGet: state.handleBudgetGet,
		client.MethodResourceBudgetSet: state.handleBudgetSet,
		client.MethodResourceStatus:    state.handleStatus,
	}
	for name, handler := range methods {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: gateway.DefaultListenAddr})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String(), state
}

// seedPolicy stores the resource budget the daemon reports.
func (g *resourceGateway) seedPolicy(policy protocol.ResourceBudgetPolicy) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.policy = policy.Normalize()
}

// seedStatus stores the telemetry the daemon reports.
func (g *resourceGateway) seedStatus(status client.ResourceStatus) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status = status
}

// fail makes one method report err, so a test drives the failure path of the
// CLI without a broken transport.
func (g *resourceGateway) fail(method string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures[method] = err
}

// snapshot copies the state of the daemon for a test to assert on.
func (g *resourceGateway) snapshot() resourceGatewaySnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	return resourceGatewaySnapshot{
		policy:        g.policy,
		status:        g.status,
		setCalls:      g.setCalls,
		lastSetPolicy: g.lastSetPolicy,
	}
}

// budgetView is the answer of resource.budget.get with the bounds the daemon
// validates the budget against. The caller holds the lock of g.
func (g *resourceGateway) budgetView() client.ResourceBudgetView {
	return client.ResourceBudgetView{
		Policy: g.policy,
		Limits: client.DefaultResourceBudgetLimits(),
	}
}

// handleBudgetGet answers resource.budget.get.
func (g *resourceGateway) handleBudgetGet(context.Context, json.RawMessage) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodResourceBudgetGet]; err != nil {
		return nil, err
	}
	return g.budgetView(), nil
}

// handleBudgetSet answers resource.budget.set the way the daemon does: the
// budget is normalized before it is stored, and the stored budget is the answer.
func (g *resourceGateway) handleBudgetSet(_ context.Context, params json.RawMessage) (any, error) {
	var policy protocol.ResourceBudgetPolicy
	if err := json.Unmarshal(params, &policy); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodResourceBudgetSet]; err != nil {
		return nil, err
	}
	g.setCalls++
	stored := policy.Normalize()
	g.policy = stored
	g.lastSetPolicy = &stored
	return g.budgetView(), nil
}

// handleStatus answers resource.status with the telemetry the stand-in daemon
// observes right now.
func (g *resourceGateway) handleStatus(context.Context, json.RawMessage) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodResourceStatus]; err != nil {
		return nil, err
	}
	status := g.status
	status.Policy = g.policy
	return status, nil
}

// newResourceCLI builds a CLI whose daemon is the mock server on address. The
// socket path a command resolves is never dialled, so no unix socket is bound.
func newResourceCLI(t *testing.T, address string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dataDir := t.TempDir()
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout: stdout,
		stderr: stderr,
		dial: func(string, time.Duration) (client.HoneyCombClient, error) {
			return client.NewLocalClient(client.LocalConfig{Address: address, Timeout: 5 * time.Second})
		},
		lookupEnv: func(key string) string {
			if key == dataDirEnv {
				return dataDir
			}
			return ""
		},
		now:        func() time.Time { return timeFixture },
		timeout:    defaultTimeout,
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		probe:      func(string) bool { return false },
	}
	return c, stdout, stderr
}

// runResourceModule drives one command of the resource module against the mock
// daemon and reports its exit code with everything it printed.
func runResourceModule(t *testing.T, address string, args ...string) (int, string, string) {
	t.Helper()
	c, stdout, stderr := newResourceCLI(t, address)
	if len(args) == 0 || args[0] != "resource" {
		t.Fatalf("the resource module has no command %v", args)
	}
	command := append(append([]string{}, args...), "--socket", "resource-test.sock")
	code := c.runResourceCommand(command[1:])
	return code, stdout.String(), stderr.String()
}

// resourceSummaryLine renders one label and value pair the way the summaries of
// the module print it.
func resourceSummaryLine(label, value string) string {
	return fmt.Sprintf("%-*s %s", resourceLabelWidth, label, value)
}

// TestResourceStatusReportsLiveObservations pins the text summary of hc resource
// status: the observed counters and the budget the daemon throttles under.
func TestResourceStatusReportsLiveObservations(t *testing.T) {
	address, _ := startResourceGateway(t)

	code, stdout, stderr := runResourceModule(t, address, "resource", "status")
	if code != exitOK {
		t.Fatalf("resource status = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		resourceSummaryLine("live agent processes", "3"),
		resourceSummaryLine("embedded workbee", "yes, 2 sessions"),
		resourceSummaryLine("virtual mcp http", "127.0.0.1:8899"),
		resourceSummaryLine("pooled mcp servers", "4 pooled, 3 healthy"),
		resourceSummaryLine("exec gate slots", "1 in use, 4 capacity, 2 queued"),
		resourceSummaryLine("free memory", "3.00 GiB"),
		resourceSummaryLine("memory low watermark", "no"),
		resourceSummaryLine("reaped worktrees", "12"),
		"resource budget",
		resourceSummaryLine("lead idle seconds", "600"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resource status stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestResourceStatusPrintsADashWithoutAVirtualMCPServer pins that a daemon which
// serves no shared MCP server still prints a filled cell.
func TestResourceStatusPrintsADashWithoutAVirtualMCPServer(t *testing.T) {
	address, state := startResourceGateway(t)
	status := defaultResourceStatus()
	status.VirtualMCPHTTPAddr = ""
	status.MemoryLowWatermark = true
	status.FreeMemoryBytes = 512 * 1024 * 1024
	state.seedStatus(status)

	code, stdout, stderr := runResourceModule(t, address, "resource", "status")
	if code != exitOK {
		t.Fatalf("resource status = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		resourceSummaryLine("virtual mcp http", "-"),
		resourceSummaryLine("memory low watermark", "yes"),
		resourceSummaryLine("free memory", "512.0 MiB"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resource status stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestResourceStatusJSONPrintsTheObservedCounters pins the structured answer of
// hc resource status --json.
func TestResourceStatusJSONPrintsTheObservedCounters(t *testing.T) {
	address, _ := startResourceGateway(t)

	code, stdout, stderr := runResourceModule(t, address, "resource", "status", "--json")
	if code != exitOK {
		t.Fatalf("resource status --json = %d, want 0: %s", code, stderr)
	}
	var decoded client.ResourceStatus
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		t.Fatalf("resource status --json printed %q, want one JSON document: %v", stdout, err)
	}
	if decoded.LiveAgentProcesses != 3 || decoded.EmbeddedWorkBeeSessions != 2 {
		t.Errorf("decoded counters = %+v, want 3 agents and 2 embedded sessions", decoded)
	}
	if decoded.PooledMCPServers != 4 || decoded.HealthyMCPServers != 3 {
		t.Errorf("decoded MCP pool = %+v, want 4 pooled and 3 healthy", decoded)
	}
	if decoded.ExecGateCapacity != 4 || decoded.ExecGateInUse != 1 || decoded.ExecGateQueued != 2 {
		t.Errorf("decoded exec gate = %+v, want 1 of 4 slots in use and 2 queued", decoded)
	}
	if decoded.FreeMemoryBytes != 3*1024*1024*1024 {
		t.Errorf("decoded free memory = %d, want %d", decoded.FreeMemoryBytes, uint64(3*1024*1024*1024))
	}
	if decoded.ReapedWorktrees != 12 {
		t.Errorf("decoded reaped worktrees = %d, want 12", decoded.ReapedWorktrees)
	}
	if decoded.Policy.LeadIdleSeconds != protocol.DefaultLeadIdleSeconds {
		t.Errorf("decoded budget = %+v, want the budget the daemon applies", decoded.Policy)
	}
}

// TestResourceBudgetGetReportsTheStoredBudget pins the text summary of hc
// resource budget get, including the bounds the daemon validates against.
func TestResourceBudgetGetReportsTheStoredBudget(t *testing.T) {
	address, state := startResourceGateway(t)
	seeded := protocol.DefaultResourceBudgetPolicy()
	seeded.LeadIdleSeconds = 900
	seeded.GlobalHeavyExecSlots = 8
	seeded.MinFreeMemoryRatio = 0.25
	seeded.ShareToolchainCache = resourceFlagBool(false)
	state.seedPolicy(seeded)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "get")
	if code != exitOK {
		t.Fatalf("resource budget get = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		resourceSummaryLine("upstream mcp idle seconds", "300"),
		resourceSummaryLine("max tool result bytes", "32768"),
		resourceSummaryLine("lead idle seconds", "900"),
		resourceSummaryLine("subagent idle seconds", "30"),
		resourceSummaryLine("ephemeral idle seconds", "10"),
		resourceSummaryLine("global heavy exec slots", "8"),
		resourceSummaryLine("toolchain jobs per agent", "2"),
		resourceSummaryLine("min free memory ratio", "0.25"),
		resourceSummaryLine("clean worktree ttl seconds", "120"),
		resourceSummaryLine("share toolchain cache", "no"),
		resourceSummaryLine("prefer http virtual mcp", "yes"),
		resourceSummaryLine("in process workbee", "yes"),
		resourceSummaryLine("limits", "seconds 1-86400, tool result bytes 1-1048576, "+
			"heavy exec slots 1-32, toolchain jobs 1-16, free memory ratio 0.05-0.5"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resource budget get stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestResourceBudgetGetJSONPrintsTheView pins the structured answer of
// hc resource budget get --json.
func TestResourceBudgetGetJSONPrintsTheView(t *testing.T) {
	address, state := startResourceGateway(t)
	seeded := protocol.DefaultResourceBudgetPolicy()
	seeded.EphemeralIdleSeconds = 45
	state.seedPolicy(seeded)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "get", "--json")
	if code != exitOK {
		t.Fatalf("resource budget get --json = %d, want 0: %s", code, stderr)
	}
	var view client.ResourceBudgetView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("resource budget get --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy.EphemeralIdleSeconds != 45 {
		t.Errorf("decoded budget = %+v, want the stored ephemeral idle timeout", view.Policy)
	}
	if view.Limits.MaxSeconds != protocol.MaxResourceSeconds {
		t.Errorf("decoded limits = %+v, want the bounds of the protocol package", view.Limits)
	}
	if view.Limits.MinFreeMemoryRatio != protocol.MinFreeMemoryRatio {
		t.Errorf("decoded limits = %+v, want the free memory ratio bounds", view.Limits)
	}
}

// TestResourceBudgetSetKeepsTheFieldsItWasNotGiven pins that one flag never
// resets the budget fields the user left alone.
func TestResourceBudgetSetKeepsTheFieldsItWasNotGiven(t *testing.T) {
	address, state := startResourceGateway(t)
	seeded := protocol.DefaultResourceBudgetPolicy()
	seeded.LeadIdleSeconds = 900
	seeded.UpstreamMCPIdleSeconds = 120
	seeded.GlobalHeavyExecSlots = 8
	seeded.ShareToolchainCache = resourceFlagBool(true)
	state.seedPolicy(seeded)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "set",
		"--subagent-idle-seconds", "45", "--share-toolchain-cache=false")
	if code != exitOK {
		t.Fatalf("resource budget set = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "saved resource budget") {
		t.Errorf("resource budget set stdout = %q, want it to name the stored budget", stdout)
	}
	if want := resourceSummaryLine("subagent idle seconds", "45"); !strings.Contains(stdout, want) {
		t.Errorf("resource budget set stdout = %q, want it to hold %q", stdout, want)
	}

	snap := state.snapshot()
	if snap.setCalls != 1 {
		t.Fatalf("the daemon stored %d budgets, want 1", snap.setCalls)
	}
	stored := snap.policy
	if stored.SubagentIdleSeconds != 45 {
		t.Errorf("stored subagent idle timeout = %d, want 45", stored.SubagentIdleSeconds)
	}
	if stored.LeadIdleSeconds != 900 {
		t.Errorf("stored lead idle timeout = %d, want the seeded 900", stored.LeadIdleSeconds)
	}
	if stored.UpstreamMCPIdleSeconds != 120 {
		t.Errorf("stored upstream MCP idle timeout = %d, want the seeded 120", stored.UpstreamMCPIdleSeconds)
	}
	if stored.GlobalHeavyExecSlots != 8 {
		t.Errorf("stored heavy exec slots = %d, want the seeded 8", stored.GlobalHeavyExecSlots)
	}
	if stored.ShareToolchainCacheEnabled() {
		t.Error("stored share toolchain cache = true, want the explicit false")
	}
	if !stored.PreferHTTPVirtualMCPEnabled() || !stored.InProcessWorkBeeEnabled() {
		t.Errorf("stored flags = %+v, want the seeded optimizations kept on", stored)
	}
	if stored.MaxToolResultBytes != protocol.DefaultMaxToolResultBytes {
		t.Errorf("stored tool result budget = %d, want the default %d",
			stored.MaxToolResultBytes, protocol.DefaultMaxToolResultBytes)
	}
}

// TestResourceBudgetSetJSONPrintsTheStoredBudget pins the structured answer of
// hc resource budget set --json.
func TestResourceBudgetSetJSONPrintsTheStoredBudget(t *testing.T) {
	address, state := startResourceGateway(t)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "set",
		"--global-heavy-exec-slots", "6", "--min-free-memory-ratio", "0.2", "--json")
	if code != exitOK {
		t.Fatalf("resource budget set --json = %d, want 0: %s", code, stderr)
	}
	var view client.ResourceBudgetView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("resource budget set --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy.GlobalHeavyExecSlots != 6 {
		t.Errorf("decoded heavy exec slots = %d, want 6", view.Policy.GlobalHeavyExecSlots)
	}
	if view.Policy.MinFreeMemoryRatio != 0.2 {
		t.Errorf("decoded free memory ratio = %v, want 0.2", view.Policy.MinFreeMemoryRatio)
	}
	if snap := state.snapshot(); snap.policy.GlobalHeavyExecSlots != 6 {
		t.Errorf("stored heavy exec slots = %d, want 6", snap.policy.GlobalHeavyExecSlots)
	}
}

// TestResourceBudgetSetRejectsBadCommandLines pins that an illegal flag, a
// value outside the bounds of the protocol package and a missing flag are usage
// errors that never reach the daemon.
func TestResourceBudgetSetRejectsBadCommandLines(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no flag", []string{"resource", "budget", "set"}, "needs at least one of"},
		{"unknown flag", []string{"resource", "budget", "set", "--lead-idle-seconds", "60", "--nope", "1"},
			"nope"},
		{"positional argument", []string{"resource", "budget", "set", "--lead-idle-seconds", "60", "extra"},
			"takes no positional argument"},
		{"non numeric value", []string{"resource", "budget", "set", "--lead-idle-seconds", "soon"},
			"lead-idle-seconds"},
		{"heavy exec slots above the ceiling", []string{"resource", "budget", "set",
			"--global-heavy-exec-slots", "99"}, "globalHeavyExecSlots"},
		{"free memory ratio above the ceiling", []string{"resource", "budget", "set",
			"--min-free-memory-ratio", "0.9"}, "minFreeMemoryRatio"},
		{"negative idle timeout", []string{"resource", "budget", "set",
			"--lead-idle-seconds", "-5"}, "leadIdleSeconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address, state := startResourceGateway(t)
			code, stdout, stderr := runResourceModule(t, address, tc.args...)
			if code != exitUsage {
				t.Fatalf("%v = %d, want the usage exit code %d: %s", tc.args, code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to hold %q", stderr, tc.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a usage error", stdout)
			}
			if snap := state.snapshot(); snap.setCalls != 0 {
				t.Fatalf("the daemon stored %d budgets, want none", snap.setCalls)
			}
		})
	}
}

// TestResourceCommandsRejectBadSubcommands pins the usage text of a command line
// that names no subcommand or an unknown one.
func TestResourceCommandsRejectBadSubcommands(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no subcommand", []string{"resource"}, "resource needs a subcommand: status or budget"},
		{"flag first", []string{"resource", "--json"}, "resource needs a subcommand: status or budget"},
		{"unknown subcommand", []string{"resource", "threads"}, "unknown resource subcommand"},
		{"no budget subcommand", []string{"resource", "budget"}, "resource budget needs a subcommand"},
		{"unknown budget subcommand", []string{"resource", "budget", "clear"},
			"unknown resource budget subcommand"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := startResourceGateway(t)
			code, stdout, stderr := runResourceModule(t, address, tc.args...)
			if code != exitUsage {
				t.Fatalf("%v = %d, want the usage exit code %d: %s", tc.args, code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to hold %q", stderr, tc.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a usage error", stdout)
			}
		})
	}
}

// TestResourceCommandsRejectPositionalArguments pins that the read commands of
// the module take no positional argument.
func TestResourceCommandsRejectPositionalArguments(t *testing.T) {
	cases := [][]string{
		{"resource", "status", "now"},
		{"resource", "budget", "get", "everything"},
		{"resource", "budget", "reset", "all"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			address, _ := startResourceGateway(t)
			code, stdout, stderr := runResourceModule(t, address, args...)
			if code != exitUsage {
				t.Fatalf("%v = %d, want the usage exit code %d: %s", args, code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, "takes no positional argument") {
				t.Errorf("stderr = %q, want it to name the positional argument", stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a usage error", stdout)
			}
		})
	}
}

// TestResourceBudgetResetRestoresTheDefaults pins that hc resource budget reset
// stores the default budget of the protocol package.
func TestResourceBudgetResetRestoresTheDefaults(t *testing.T) {
	address, state := startResourceGateway(t)
	seeded := protocol.ResourceBudgetPolicy{
		UpstreamMCPIdleSeconds:  900,
		MaxToolResultBytes:      4096,
		LeadIdleSeconds:         1800,
		SubagentIdleSeconds:     300,
		EphemeralIdleSeconds:    120,
		GlobalHeavyExecSlots:    1,
		ToolchainJobsPerAgent:   8,
		MinFreeMemoryRatio:      0.4,
		CleanWorktreeTTLSeconds: 600,
		ShareToolchainCache:     resourceFlagBool(false),
		PreferHTTPVirtualMCP:    resourceFlagBool(false),
		InProcessWorkBee:        resourceFlagBool(false),
	}
	state.seedPolicy(seeded)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "reset")
	if code != exitOK {
		t.Fatalf("resource budget reset = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "reset the resource budget to the defaults") {
		t.Errorf("resource budget reset stdout = %q, want it to name the reset", stdout)
	}
	for _, want := range []string{
		resourceSummaryLine("lead idle seconds", "600"),
		resourceSummaryLine("share toolchain cache", "yes"),
		resourceSummaryLine("in process workbee", "yes"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resource budget reset stdout = %q, want it to hold %q", stdout, want)
		}
	}

	snap := state.snapshot()
	if snap.setCalls != 1 {
		t.Fatalf("the daemon stored %d budgets, want 1", snap.setCalls)
	}
	if diff := resourcePolicyDiff(snap.policy, protocol.DefaultResourceBudgetPolicy()); diff != "" {
		t.Errorf("stored budget differs from the default: %s", diff)
	}
}

// TestResourceBudgetResetJSONPrintsTheDefaults pins the structured answer of
// hc resource budget reset --json.
func TestResourceBudgetResetJSONPrintsTheDefaults(t *testing.T) {
	address, state := startResourceGateway(t)
	seeded := protocol.DefaultResourceBudgetPolicy()
	seeded.LeadIdleSeconds = 1800
	state.seedPolicy(seeded)

	code, stdout, stderr := runResourceModule(t, address, "resource", "budget", "reset", "--json")
	if code != exitOK {
		t.Fatalf("resource budget reset --json = %d, want 0: %s", code, stderr)
	}
	var view client.ResourceBudgetView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("resource budget reset --json printed %q, want one JSON document: %v", stdout, err)
	}
	if diff := resourcePolicyDiff(view.Policy.Normalize(), protocol.DefaultResourceBudgetPolicy()); diff != "" {
		t.Errorf("decoded budget differs from the default: %s", diff)
	}
	if view.Limits.MaxGlobalHeavyExecSlots != protocol.MaxGlobalHeavyExecSlots {
		t.Errorf("decoded limits = %+v, want the bounds of the protocol package", view.Limits)
	}
}

// resourcePolicyDiff reports the fields two budgets disagree on, so a failing
// assertion names them instead of printing two structs.
func resourcePolicyDiff(got, want protocol.ResourceBudgetPolicy) string {
	got = got.Normalize()
	want = want.Normalize()
	fields := []struct {
		name string
		got  int
		want int
	}{
		{"upstreamMcpIdleSeconds", got.UpstreamMCPIdleSeconds, want.UpstreamMCPIdleSeconds},
		{"maxToolResultBytes", got.MaxToolResultBytes, want.MaxToolResultBytes},
		{"leadIdleSeconds", got.LeadIdleSeconds, want.LeadIdleSeconds},
		{"subagentIdleSeconds", got.SubagentIdleSeconds, want.SubagentIdleSeconds},
		{"ephemeralIdleSeconds", got.EphemeralIdleSeconds, want.EphemeralIdleSeconds},
		{"globalHeavyExecSlots", got.GlobalHeavyExecSlots, want.GlobalHeavyExecSlots},
		{"toolchainJobsPerAgent", got.ToolchainJobsPerAgent, want.ToolchainJobsPerAgent},
		{"cleanWorktreeTtlSeconds", got.CleanWorktreeTTLSeconds, want.CleanWorktreeTTLSeconds},
	}
	var diffs []string
	for _, field := range fields {
		if field.got != field.want {
			diffs = append(diffs, fmt.Sprintf("%s = %d, want %d", field.name, field.got, field.want))
		}
	}
	if got.MinFreeMemoryRatio != want.MinFreeMemoryRatio {
		diffs = append(diffs, fmt.Sprintf("minFreeMemoryRatio = %v, want %v",
			got.MinFreeMemoryRatio, want.MinFreeMemoryRatio))
	}
	flags := []struct {
		name string
		got  bool
		want bool
	}{
		{"shareToolchainCache", got.ShareToolchainCacheEnabled(), want.ShareToolchainCacheEnabled()},
		{"preferHttpVirtualMcp", got.PreferHTTPVirtualMCPEnabled(), want.PreferHTTPVirtualMCPEnabled()},
		{"inProcessWorkBee", got.InProcessWorkBeeEnabled(), want.InProcessWorkBeeEnabled()},
	}
	for _, flag := range flags {
		if flag.got != flag.want {
			diffs = append(diffs, fmt.Sprintf("%s = %t, want %t", flag.name, flag.got, flag.want))
		}
	}
	return strings.Join(diffs, "; ")
}

// TestResourceCommandsReportDaemonFailures pins that a failing daemon method is
// reported on stderr with its own message and the exit code of a failure.
func TestResourceCommandsReportDaemonFailures(t *testing.T) {
	failure := &client.RPCError{Code: -32603, Message: "the resource governor is unavailable"}
	cases := []struct {
		name   string
		method string
		args   []string
		want   string
	}{
		{"resource status", client.MethodResourceStatus, []string{"resource", "status"},
			"read the resource status"},
		{"budget get", client.MethodResourceBudgetGet, []string{"resource", "budget", "get"},
			"read the resource budget"},
		{"budget set", client.MethodResourceBudgetSet, []string{"resource", "budget", "set",
			"--lead-idle-seconds", "60"}, "write the resource budget"},
		{"budget reset", client.MethodResourceBudgetSet, []string{"resource", "budget", "reset"},
			"reset the resource budget"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address, state := startResourceGateway(t)
			state.fail(tc.method, failure)
			code, stdout, stderr := runResourceModule(t, address, tc.args...)
			if code != exitError {
				t.Fatalf("%v = %d, want the failure exit code %d", tc.args, code, exitError)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to hold %q", stderr, tc.want)
			}
			if !strings.Contains(stderr, failure.Message) {
				t.Errorf("stderr = %q, want it to hold the daemon message %q", stderr, failure.Message)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a failed call", stdout)
			}
		})
	}
}

// TestResourceCommandsNeedADaemonWithTheResourceSurface pins that a client of an
// older SDK is refused with a described error instead of a panic.
func TestResourceCommandsNeedADaemonWithTheResourceSurface(t *testing.T) {
	cases := []struct {
		name string
		run  func(*cli) int
	}{
		{"resource status", func(c *cli) int { return c.runResourceCommand([]string{"status"}) }},
		{"budget get", func(c *cli) int { return c.runResourceCommand([]string{"budget", "get"}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, stderr := newTestCLI(newFakeDaemon(t))
			c.dial = func(string, time.Duration) (client.HoneyCombClient, error) {
				return &plainDaemon{}, nil
			}
			if code := tc.run(c); code != exitError {
				t.Fatalf("%s = %d, want %d", tc.name, code, exitError)
			}
			if !strings.Contains(stderr.String(), "does not serve the resource surface") {
				t.Fatalf("stderr = %q, want a described failure", stderr.String())
			}
		})
	}
}

// TestResourceCommandsReportAMissingSocket pins that an unreachable daemon is a
// described failure and not a silent success.
func TestResourceCommandsReportAMissingSocket(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nothing.sock")
	c, stdout, stderr := newSocketCLI(t, missing)
	if code := c.runResourceCommand([]string{"status", "--socket", missing}); code != exitError {
		t.Fatalf("resource status = %d, want %d", code, exitError)
	}
	if stdout.String() != "" {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	if !strings.Contains(stderr.String(), "hc: ") {
		t.Errorf("stderr = %q, want a described failure", stderr.String())
	}
}
