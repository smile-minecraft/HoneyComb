package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/embeddedbee"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// budgetDaemon starts a daemon whose data directory holds no resource budget yet,
// so the defaults of the protocol are what this boot applies.
func budgetDaemon(t *testing.T) *agentDaemon {
	t.Helper()
	return &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
}

// readFreeMemory hands the governor a reading of the machine memory a test
// controls, so the low watermark is proven without a real out of memory.
func readFreeMemory(g *resourceGovernor, free, total uint64) {
	g.mu.Lock()
	g.freeMemory = func() (uint64, error) { return free, nil }
	g.totalMemory = func() (uint64, error) { return total, nil }
	g.mu.Unlock()
}

// TestResourceBudgetIsStoredAppliedAndAnnounced pins the whole road of a budget:
// read over the local socket, written, enforced by the pieces of this computer,
// announced to a shell that listens, and in settings.json for the next boot.
func TestResourceBudgetIsStoredAppliedAndAnnounced(t *testing.T) {
	d := budgetDaemon(t)
	ctx := testContext(t)

	// A data directory nobody has written a budget into applies the default one,
	// and the answer names the bounds every field is held to.
	var view client.ResourceBudgetView
	d.call(client.MethodResourceBudgetGet, map[string]any{}, &view)
	if !reflect.DeepEqual(view.Policy, protocol.DefaultResourceBudgetPolicy()) {
		t.Fatalf("resource.budget.get = %+v, want the default budget", view.Policy)
	}
	if view.Limits.MinSeconds <= 0 || view.Limits.MaxSeconds < view.Limits.MinSeconds ||
		view.Limits.MinToolResultBytes <= 0 || view.Limits.MaxToolResultBytes < view.Limits.MinToolResultBytes {
		t.Fatalf("resource.budget.get carries the bounds %+v, want every bound", view.Limits)
	}

	// A budget the protocol accepts is stored, enforced and announced.
	want := protocol.DefaultResourceBudgetPolicy()
	want.UpstreamMCPIdleSeconds = 120
	want.MaxToolResultBytes = 8192
	want.LeadIdleSeconds, want.SubagentIdleSeconds, want.EphemeralIdleSeconds = 1800, 600, 120
	want.GlobalHeavyExecSlots = 3
	want.ToolchainJobsPerAgent = 4
	want.CleanWorktreeTTLSeconds = 900
	var stored client.ResourceBudgetView
	d.call(client.MethodResourceBudgetSet, want, &stored)
	if !reflect.DeepEqual(stored.Policy, want.Normalize()) {
		t.Fatalf("resource.budget.set = %+v, want %+v", stored.Policy, want.Normalize())
	}
	if got := d.daemon.governor.policy(); !reflect.DeepEqual(got, want.Normalize()) {
		t.Fatalf("the governor enforces %+v, want %+v", got, want.Normalize())
	}
	// The one gate every heavy command of this computer passes holds the slots
	// the budget names.
	if got := d.daemon.execGate.Limit(); got != want.GlobalHeavyExecSlots {
		t.Fatalf("the heavy execution gate holds %d slots, want %d", got, want.GlobalHeavyExecSlots)
	}
	if got := d.daemon.governor.spillDir(); !strings.HasSuffix(got, filepath.Join(tmpDirName, capSpillDirName)) {
		t.Fatalf("the spill folder = %q, want it below the temp folder of the data directory", got)
	}
	if got := d.daemon.governor.toolCacheDir(); !strings.HasSuffix(got, toolCacheDirName) {
		t.Fatalf("the shared toolchain cache = %q, want it below the data directory", got)
	}

	// A shell that listens hears the change it did not make.
	events := waitForEvents(t, ctx, d.client, 1)
	announced := false
	for _, ev := range events {
		if ev.Type == client.EventResourceBudgetChanged {
			announced = true
		}
	}
	if !announced {
		t.Fatalf("events = %+v, want a %s event", events, client.EventResourceBudgetChanged)
	}

	// The budget is in settings.json, so a reboot applies it again.
	raw, err := os.ReadFile(filepath.Join(d.dir, settingsFileName))
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var written settingsState
	if err := json.Unmarshal(raw, &written); err != nil {
		t.Fatalf("decode settings.json: %v", err)
	}
	if written.ResourceBudget == nil {
		t.Fatalf("settings.json = %s, want the written budget", raw)
	}
	if got := written.ResourceBudget.Normalize(); !reflect.DeepEqual(got, want.Normalize()) {
		t.Fatalf("the budget in settings.json = %+v, want %+v", got, want.Normalize())
	}
	again := reopen(t, d)
	if got := again.daemon.governor.policy(); !reflect.DeepEqual(got, want.Normalize()) {
		t.Fatalf("the budget of the next boot = %+v, want %+v", got, want.Normalize())
	}
	if got := again.daemon.execGate.Limit(); got != want.GlobalHeavyExecSlots {
		t.Fatalf("the gate of the next boot holds %d slots, want %d", got, want.GlobalHeavyExecSlots)
	}
}

// TestResourceBudgetSetRefusesABudgetOutOfBounds proves a budget the protocol
// does not accept is refused with the name of the field and changes nothing.
func TestResourceBudgetSetRefusesABudgetOutOfBounds(t *testing.T) {
	d := budgetDaemon(t)

	cases := []struct {
		name   string
		mutate func(*protocol.ResourceBudgetPolicy)
		field  string
	}{
		{name: "ratio above its ceiling", field: "minFreeMemoryRatio", mutate: func(p *protocol.ResourceBudgetPolicy) {
			p.MinFreeMemoryRatio = 0.9
		}},
		{name: "negative idle timeout", field: "leadIdleSeconds", mutate: func(p *protocol.ResourceBudgetPolicy) {
			p.LeadIdleSeconds = -5
		}},
		{name: "tool result above its ceiling", field: "maxToolResultBytes", mutate: func(p *protocol.ResourceBudgetPolicy) {
			p.MaxToolResultBytes = protocol.MaxToolResultBytesCeiling * 4
		}},
		{name: "no heavy slot at all", field: "globalHeavyExecSlots", mutate: func(p *protocol.ResourceBudgetPolicy) {
			p.GlobalHeavyExecSlots = -1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			budget := protocol.DefaultResourceBudgetPolicy()
			tc.mutate(&budget)
			err := d.try(client.MethodResourceBudgetSet, budget, nil)
			if !errors.Is(err, client.ErrRPC) {
				t.Fatalf("resource.budget.set error = %v, want a refusal", err)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("the refusal = %v, want it to name %q", err, tc.field)
			}
		})
	}

	// Nothing of the refused budgets was stored, and nothing was applied.
	var view client.ResourceBudgetView
	d.call(client.MethodResourceBudgetGet, map[string]any{}, &view)
	if !reflect.DeepEqual(view.Policy, protocol.DefaultResourceBudgetPolicy()) {
		t.Fatalf("the budget after four refusals = %+v, want the default one", view.Policy)
	}
}

// TestResourceBudgetSetStaysOnTheTrustedLocalSocket proves a paired device reads
// the budget and what this computer holds, and may change neither.
func TestResourceBudgetSetStaysOnTheTrustedLocalSocket(t *testing.T) {
	started := startTestDaemon(t, func(cfg *Config) { cfg.Address = "127.0.0.1:0" })
	ctx := testContext(t)
	address := started.daemon.Address()
	if address == "" {
		t.Fatal("Address() is empty, want the loopback listener")
	}
	raw, err := started.client.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "phone"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := json.Unmarshal(raw, &code); err != nil {
		t.Fatalf("decode the pairing code: %v", err)
	}
	exchangedRaw, err := started.client.Call(ctx, client.MethodPairingExchange, map[string]string{
		"code": code.Code, "deviceName": "phone",
	})
	if err != nil {
		t.Fatalf("pairing.exchange error = %v", err)
	}
	var exchanged struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(exchangedRaw, &exchanged); err != nil {
		t.Fatalf("decode the device token: %v", err)
	}
	paired, err := client.NewLocalClient(client.LocalConfig{Address: address, Token: exchanged.Token})
	if err != nil {
		t.Fatalf("NewLocalClient() with a token error = %v", err)
	}
	defer func() { _ = paired.Close() }()

	// A paired device reads both, and the reading is the budget of this data
	// directory.
	read, err := paired.Call(ctx, client.MethodResourceBudgetGet, map[string]any{})
	if err != nil {
		t.Fatalf("resource.budget.get over a paired device error = %v", err)
	}
	var view client.ResourceBudgetView
	if err := json.Unmarshal(read, &view); err != nil {
		t.Fatalf("decode the budget: %v", err)
	}
	if !reflect.DeepEqual(view.Policy, protocol.DefaultResourceBudgetPolicy()) {
		t.Fatalf("the budget a paired device reads = %+v, want the default one", view.Policy)
	}
	statusRaw, err := paired.Call(ctx, client.MethodResourceStatus, map[string]any{})
	if err != nil {
		t.Fatalf("resource.status over a paired device error = %v", err)
	}
	var status client.ResourceStatus
	if err := json.Unmarshal(statusRaw, &status); err != nil {
		t.Fatalf("decode the status: %v", err)
	}
	if status.VirtualMCPHTTPAddr == "" {
		t.Fatal("resource.status over a paired device names no virtual MCP endpoint")
	}

	// The write is refused: it stays on the trusted local socket alone.
	budget := protocol.DefaultResourceBudgetPolicy()
	budget.GlobalHeavyExecSlots = 2
	if _, err := paired.Call(ctx, client.MethodResourceBudgetSet, budget); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("resource.budget.set over a paired device error = %v, want a refusal", err)
	}
	if got := started.daemon.resourceBudget(); !reflect.DeepEqual(got, protocol.DefaultResourceBudgetPolicy()) {
		t.Fatalf("the budget after the refused write = %+v, want the default one", got)
	}
}

// TestResourceStatusReportsWhatThisDaemonHolds pins the status a shell renders:
// the budget, the endpoints and the counting of what the daemon runs.
func TestResourceStatusReportsWhatThisDaemonHolds(t *testing.T) {
	d := budgetDaemon(t)
	var status client.ResourceStatus
	d.call(client.MethodResourceStatus, map[string]any{}, &status)

	if !reflect.DeepEqual(status.Policy, protocol.DefaultResourceBudgetPolicy()) {
		t.Fatalf("resource.status carries the budget %+v, want the default one", status.Policy)
	}
	if status.VirtualMCPHTTPAddr == "" {
		t.Fatal("resource.status names no loopback HTTP virtual MCP, want the shared endpoint")
	}
	if !status.EmbeddedWorkBeeEnabled {
		t.Fatal("resource.status reports the in-process WorkBee off, want it on by default")
	}
	if want := protocol.DefaultResourceBudgetPolicy().GlobalHeavyExecSlots; status.ExecGateCapacity != want {
		t.Fatalf("resource.status reports %d heavy slots, want %d", status.ExecGateCapacity, want)
	}
	if status.ExecGateInUse != 0 || status.ExecGateQueued != 0 {
		t.Fatalf("resource.status reports %d in use and %d queued, want both zero", status.ExecGateInUse, status.ExecGateQueued)
	}
	if status.PooledMCPServers != 0 || status.HealthyMCPServers != 0 {
		t.Fatalf("resource.status reports %d pooled and %d healthy MCP servers, want none yet",
			status.PooledMCPServers, status.HealthyMCPServers)
	}
}

// TestGovernorKeepsTheBudgetOnTheSpillFolder proves the firewall shortens a tool
// result at the bound the budget names and writes the rest into the spill folder
// inside the data directory of this boot.
func TestGovernorKeepsTheBudgetOnTheSpillFolder(t *testing.T) {
	d := budgetDaemon(t)
	ctx := testContext(t)

	budget := protocol.DefaultResourceBudgetPolicy()
	budget.MaxToolResultBytes = 1024
	d.call(client.MethodResourceBudgetSet, budget, nil)

	full := strings.Repeat("roses-are-red\n", 4096)
	if err := d.daemon.firewall.RegisterBuiltin(capbroker.BuiltinTool{
		Name: "hivework_big_output", Description: "a fixture that answers more than the budget forwards", ReadOnly: true,
	}, func(context.Context, capbroker.SessionContext, map[string]any) (capbroker.ToolResult, error) {
		return capbroker.TextResult(full), nil
	}); err != nil {
		t.Fatalf("RegisterBuiltin() error = %v", err)
	}
	session, err := d.daemon.firewall.IssueSession(capbroker.SessionContext{
		Actor: "session:test", Role: protocol.RunRoleWorker, ProjectID: d.project.ID,
	})
	if err != nil {
		t.Fatalf("IssueSession() error = %v", err)
	}
	result, err := d.daemon.firewall.CallTool(ctx, session, "hivework_big_output", nil)
	if err != nil {
		t.Fatalf("CallTool() error = %v", err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("the result holds %d blocks, want one", len(result.Content))
	}
	forwarded := result.Content[0].Text
	if len(forwarded) >= len(full) {
		t.Fatalf("the forwarded result holds %d bytes, want less than the %d of the tool", len(forwarded), len(full))
	}
	if !strings.Contains(forwarded, capSpillDirName) {
		t.Fatalf("the forwarded result names no spill file: %q", forwarded)
	}
	entries, err := os.ReadDir(d.daemon.governor.spillDir())
	if err != nil {
		t.Fatalf("read the spill folder: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("the spill folder holds %d files, want the one the broker wrote", len(entries))
	}
	spilled, err := os.ReadFile(filepath.Join(d.daemon.governor.spillDir(), entries[0].Name()))
	if err != nil {
		t.Fatalf("read the spill file: %v", err)
	}
	if string(spilled) != full {
		t.Fatalf("the spill file holds %d bytes, want the %d the tool answered", len(spilled), len(full))
	}
}

// TestGovernorDefersHeavyCommandsWhenMemoryIsLow pins the low memory watermark of
// the budget: the one gate every heavy command passes reads low, and the heavy
// work of this computer is deferred instead of failing the machine.
func TestGovernorDefersHeavyCommandsWhenMemoryIsLow(t *testing.T) {
	d := budgetDaemon(t)
	governor := d.daemon.governor
	gate := d.daemon.execGate

	// A machine with room to spare is never low.
	readFreeMemory(governor, 6<<30, 8<<30)
	governor.apply(governor.policy())
	if governor.memoryLow() {
		t.Fatal("memoryLow() with six of eight gigabytes free = true, want false")
	}
	if snapshot := gate.Snapshot(); snapshot.MemoryLow {
		t.Fatalf("the heavy execution gate reads low with memory to spare: %+v", snapshot)
	}

	// A machine at the edge reports low, and so does the gate every heavy command
	// of every agent passes.
	readFreeMemory(governor, 1<<20, 8<<30)
	governor.apply(governor.policy())
	if !governor.memoryLow() {
		t.Fatal("memoryLow() with one mebibyte of eight gigabytes free = false, want true")
	}
	if snapshot := gate.Snapshot(); !snapshot.MemoryLow {
		t.Fatalf("the heavy execution gate reads %+v, want it low", snapshot)
	}

	// A machine whose memory can not be read is never held to a watermark on a
	// guess: heavy work goes ahead. The total memory of a boot whose reading never
	// answered is the one this asks about, so the cached answer of the reading
	// above is dropped.
	readFreeMemory(governor, 0, 0)
	governor.total.Store(0)
	governor.apply(governor.policy())
	if governor.memoryLow() {
		t.Fatal("memoryLow() of a machine whose memory can not be read = true, want false")
	}
}

// TestGovernorTakesBackACleanExpiredSubagentWorktree pins the third walk of the
// governor: a working copy a swarm handed out, that is clean and that the clean
// copy time to live of the budget has passed by, is given back to the machine.
func TestGovernorTakesBackACleanExpiredSubagentWorktree(t *testing.T) {
	ctx := testContext(t)
	d := startGardenDaemon(t, nil)
	child, folder := dispatchedWorkingCopy(t, d)

	// The copy of a task that has just started is younger than the time to live of
	// the budget, so it is left where it is.
	governor := d.daemon.governor
	if reaped := governor.reapWorktrees(ctx); reaped != 0 {
		t.Fatalf("reapWorktrees() of a fresh machine = %d, want none", reaped)
	}
	if _, err := os.Lstat(folder); err != nil {
		t.Fatalf("the working copy of a fresh task is gone: %v", err)
	}

	// Once nobody needs it any more (idle agent process already released and TTL
	// elapsed), the governor gives the copy back.
	if evicted := d.daemon.agents.EvictIdleLRU(1); evicted != 1 {
		t.Fatalf("EvictIdleLRU(1) = %d, want the idle subagent process released", evicted)
	}
	if reaped := reapAgedWorktrees(t, ctx, d, governor, child.ID); reaped != 1 {
		t.Fatalf("reapWorktrees() = %d, want the one clean copy", reaped)
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Fatalf("the working copy of a finished task is still there: %v", err)
	}
	if got := governor.status().ReapedWorktrees; got != 1 {
		t.Fatalf("resource.status reports %d copies taken back, want one", got)
	}
	// The conversation keeps naming its copy: a copy that is gone is a state this
	// daemon knows, and the agent of that session refuses to start in it instead
	// of falling back to the folder of the user.
	record, ok := d.daemon.sessions.Find(child.ID)
	if !ok || record.Session.Worktree == nil {
		t.Fatalf("the working copy of the session was forgotten: %+v", record.Session.Worktree)
	}
}

// TestGovernorKeepsAWorkingCopyWithWork proves the red line of the governor: a
// copy that holds anything at all is never given back, neither a change no
// commit holds, nor a file git does not follow, nor a commit no remote has.
func TestGovernorKeepsAWorkingCopyWithWork(t *testing.T) {
	ctx := testContext(t)
	cases := []struct {
		name   string
		spread func(t *testing.T, folder string)
	}{
		{name: "an uncommitted change", spread: func(t *testing.T, folder string) {
			t.Helper()
			writeIn(t, folder, "roses.txt", "not red any more\n")
		}},
		{name: "an untracked file", spread: func(t *testing.T, folder string) {
			t.Helper()
			writeIn(t, folder, "lilies.txt", "white\n")
		}},
		{name: "an ignored file", spread: func(t *testing.T, folder string) {
			t.Helper()
			writeIn(t, folder, ".gitignore", ".env\n")
			commitIn(t, folder, "follow no secrets")
			writeIn(t, folder, ".env", "token=not-a-real-one\n")
		}},
		{name: "an unpushed commit", spread: func(t *testing.T, folder string) {
			t.Helper()
			writeIn(t, folder, "tulips.txt", "yellow\n")
			commitIn(t, folder, "plant tulips locally")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := startGardenDaemon(t, nil)
			child, folder := dispatchedWorkingCopy(t, d)
			tc.spread(t, folder)
			ageSession(t, d, child.ID, time.Duration(d.daemon.governor.policy().CleanWorktreeTTLSeconds+600)*time.Second)
			if reaped := d.daemon.governor.reapWorktrees(ctx); reaped != 0 {
				t.Fatalf("reapWorktrees() = %d, want the copy of %s kept", reaped, tc.name)
			}
			if _, err := os.Lstat(folder); err != nil {
				t.Fatalf("the working copy of %s is gone: %v", tc.name, err)
			}
		})
	}
}

// TestSwarmReadOnlyTasksNeedNoWorkingCopyAndCollideWithNobody pins a batch of
// tasks that only read: the daemon refuses them no scope paths, hands them no
// working copy of their own, lets two of them read the same file, and marks the
// conversations read-only so their agents can change nothing.
func TestSwarmReadOnlyTasksNeedNoWorkingCopyAndCollideWithNobody(t *testing.T) {
	d := startGardenDaemon(t, nil)
	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	batch := dispatchToolsOf(d, caller)["start_swarm_batch"]
	if _, err := swarmTool(t, batch, map[string]any{
		"agent":    "tester",
		"own_copy": true,
		"tasks": []map[string]any{
			{"task": "say the roses are red", "scope_paths": []string{"roses.txt"}, "read_only": true},
			{"task": "say the roses are wet", "scope_paths": []string{"roses.txt"}, "read_only": true},
		},
	}); err != nil {
		t.Fatalf("a batch of two tasks that both read roses.txt was refused: %v", err)
	}

	children := d.daemon.sessions.Children(lead.ID)
	if len(children) != 2 {
		t.Fatalf("the lead has %d children, want the two read-only tasks", len(children))
	}
	for _, child := range children {
		d.rest(child.ID)
		record, ok := d.daemon.sessions.Find(child.ID)
		if !ok {
			t.Fatalf("the conversation %s of a read-only task is gone", child.ID)
		}
		if record.Session.Worktree != nil {
			t.Fatalf("the read-only task %s was given the working copy %+v, want none", child.ID, record.Session.Worktree)
		}
		if !d.daemon.sessionIsReadOnly(child.ID) {
			t.Fatalf("the conversation %s of a read-only task is not marked read-only", child.ID)
		}
	}
}

// dispatchedWorkingCopy starts a swarm task that owns a working copy of the
// garden project and answers the conversation it runs in and the folder it got.
func dispatchedWorkingCopy(t *testing.T, d *agentDaemon) (client.Session, string) {
	t.Helper()
	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	batch := dispatchToolsOf(d, caller)["start_swarm_batch"]
	if _, err := swarmTool(t, batch, map[string]any{
		"agent": "tester", "own_copy": true,
		"tasks": []map[string]any{{"task": "say the roses are red", "scope_paths": []string{"roses.txt"}}},
	}); err != nil {
		t.Fatalf("start_swarm_batch error = %v", err)
	}
	var child client.Session
	d.until("the task to open a conversation of its own", func() bool {
		children := d.daemon.sessions.Children(lead.ID)
		if len(children) != 1 {
			return false
		}
		child = children[0]
		return true
	})
	// The task is done with its copy when its agent rests.
	d.rest(child.ID)
	record, ok := d.daemon.sessions.Find(child.ID)
	if !ok || record.Session.Worktree == nil {
		t.Fatalf("the task %s got no working copy: %+v", child.ID, record.Session.Worktree)
	}
	return child, record.Session.Worktree.Path
}

// ageSession moves the clock of one conversation back by age, so the governor
// reads it as one nobody touched for that long.
func ageSession(t *testing.T, d *agentDaemon, sessionID string, age time.Duration) {
	t.Helper()
	if err := d.daemon.sessions.update(sessionID, func(record *sessionRecord) {
		record.Session.UpdatedAt = time.Now().Add(-age)
	}); err != nil {
		t.Fatalf("age the conversation %s: %v", sessionID, err)
	}
}

// reapAgedWorktrees ages one conversation past the clean worktree TTL and lets
// the governor take its copy back.
//
// A message the agent of the task delivers in the same moment stamps the
// conversation again, and a conversation stamped now is not expired: which of
// the two wins is not what this test is about, so the aging is repeated while the
// governor still reads the conversation as fresh.
func reapAgedWorktrees(t *testing.T, ctx context.Context, d *agentDaemon, governor *resourceGovernor, sessionID string) int {
	t.Helper()
	age := time.Duration(governor.policy().CleanWorktreeTTLSeconds+600) * time.Second
	reaped := 0
	for attempt := 0; attempt < 5; attempt++ {
		ageSession(t, d, sessionID, age)
		reaped = governor.reapWorktrees(ctx)
		if reaped > 0 {
			return reaped
		}
	}
	return reaped
}

// writeIn writes a file into a folder of this test.
func writeIn(t *testing.T, folder, name, text string) {
	t.Helper()
	path := filepath.Join(folder, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// idleTimeoutOf is what a launch of this conversation tells its agent to rest
// after, so a test reads the tier the budget hands out.
func idleTimeoutOf(t *testing.T, d *agentDaemon, sessionID string) time.Duration {
	t.Helper()
	if _, ok := d.daemon.sessions.Find(sessionID); !ok {
		t.Fatalf("the conversation %s is not stored", sessionID)
	}
	return d.daemon.idleTimeoutFor(agentsession.Session{ID: sessionID})
}

// TestGovernorHandsOutATieredIdleTimeout pins the three tiers of the idle
// timeout: the conversation the user opened keeps its process longest, a
// subagent less, and a task a swarm handed out for one answer the shortest.
func TestGovernorHandsOutATieredIdleTimeout(t *testing.T) {
	d := startGardenDaemon(t, nil)
	lead := d.open("Plan the garden")
	if got, want := idleTimeoutOf(t, d, lead.ID), protocol.DefaultLeadIdleSeconds*time.Second; got != want {
		t.Fatalf("the idle timeout of a lead = %v, want %v", got, want)
	}
	child, _ := dispatchedWorkingCopy(t, d)
	if got, want := idleTimeoutOf(t, d, child.ID), protocol.DefaultEphemeralIdleSeconds*time.Second; got != want {
		t.Fatalf("the idle timeout of a task that was asked one thing = %v, want %v", got, want)
	}
	// Once a follow-up message arrives, the child becomes a multi-turn subagent
	// and earns the SubagentIdleSeconds tier.
	var sent client.SessionMessage
	d.call(client.MethodSessionSend, client.SessionSend{SessionID: child.ID, Text: "also check the lilies"}, &sent)
	d.rest(child.ID)
	if got, want := idleTimeoutOf(t, d, child.ID), protocol.DefaultSubagentIdleSeconds*time.Second; got != want {
		t.Fatalf("the idle timeout of a multi-turn subagent = %v, want %v", got, want)
	}
}

// TestGovernorRunsWorkBeeInsideThisProcessWithoutAnExecutable pins the embedded
// WorkBee: on a machine that has no WorkBee executable, a session of WorkBee runs
// over the bridge inside this process - no child process, no refusal for a
// missing executable - and a budget that turns the embedded WorkBee off asks for
// an executable again, as every boot did before.
func TestGovernorRunsWorkBeeInsideThisProcessWithoutAnExecutable(t *testing.T) {
	d := budgetDaemon(t)
	ctx := testContext(t)
	// This machine has no WorkBee executable.
	d.daemon.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }

	// This boot runs WorkBee inside this process, so a session of it is accepted
	// and names the agent that runs.
	if !d.daemon.workBeeRunsInProcess() {
		t.Fatal("workBeeRunsInProcess() = false, want WorkBee inside this process")
	}
	if err := d.daemon.checkSessionAgent(workBeeAgentID); err != nil {
		t.Fatalf("checkSessionAgent(workbee) = %v, want a session without an executable", err)
	}
	caps, err := d.daemon.agentFor(workBeeAgentID)
	if err != nil {
		t.Fatalf("agentFor(workbee) = %v, want the agent that runs inside this process", err)
	}
	if caps.ID != workBeeAgentID {
		t.Fatalf("agentFor(workbee) = %q, want %q", caps.ID, workBeeAgentID)
	}

	// A budget that turns the embedded WorkBee off asks for an executable again.
	off := protocol.DefaultResourceBudgetPolicy()
	disabled := false
	off.InProcessWorkBee = &disabled
	var view client.ResourceBudgetView
	d.call(client.MethodResourceBudgetSet, off, &view)
	if d.daemon.workBeeRunsInProcess() {
		t.Fatal("workBeeRunsInProcess() = true, want it off for a budget that turned it off")
	}
	if err := d.daemon.checkSessionAgent(workBeeAgentID); err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("checkSessionAgent(workbee) = %v, want the missing executable it always reported", err)
	}

	// Back on, with the bridge this boot would have opened.
	on := protocol.DefaultResourceBudgetPolicy()
	d.call(client.MethodResourceBudgetSet, on, &view)
	broker, err := d.daemon.newWorkBeeBroker(swarm.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("newWorkBeeBroker() = %v", err)
	}
	bridge, err := embeddedbee.New(embeddedbee.Config{Broker: broker, DataDir: filepath.Join(t.TempDir(), workBeeDirName)})
	if err != nil {
		t.Fatalf("embeddedbee.New() = %v", err)
	}
	d.daemon.mu.Lock()
	d.daemon.embeddedWorkBee = bridge
	d.daemon.mu.Unlock()
	t.Cleanup(func() {
		d.daemon.mu.Lock()
		d.daemon.embeddedWorkBee = nil
		d.daemon.mu.Unlock()
		_ = bridge.Close(context.Background())
		_ = broker.Close(context.Background())
	})

	// The conversation itself: an ACP client of WorkBee that the options of this
	// daemon start inside this process instead of as a child process.
	live, err := acp.Start(ctx, caps, acp.AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}, d.daemon.agentClientOptions()...)
	if err != nil {
		t.Fatalf("starting the embedded WorkBee = %v", err)
	}
	t.Cleanup(func() { _ = live.Close() })
	if _, err := live.Initialize(ctx); err != nil {
		t.Fatalf("initialize of the embedded WorkBee = %v", err)
	}
	if _, err := live.NewSession(ctx); err != nil {
		t.Fatalf("new session of the embedded WorkBee = %v", err)
	}
	if sessions := d.daemon.embeddedWorkBeeSessions(); sessions != 1 {
		t.Fatalf("embedded WorkBee sessions = %d, want the one conversation of this test", sessions)
	}
}

// writeSharedToolCache lays down one shared toolchain cache the governor may
// reclaim, the way toolcacheenv.Prepare writes it.
func writeSharedToolCache(t *testing.T, root, key string, used time.Time) string {
	t.Helper()
	dir := filepath.Join(root, key)
	if err := os.MkdirAll(filepath.Join(dir, "gocache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".honeycomb-toolcache"), []byte("honeycomb toolcacheenv v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gocache", "entry.bin"), []byte("built"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".last-used"), []byte(used.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestGovernorGivesBackTheSharedToolCachesItNoLongerNeeds proves one walk of the
// governor reclaims the shared toolchain cache of a project nobody touched for
// long, and keeps the one that is still in use: a daemon that ran for weeks must
// not hold every toolchain it ever prepared.
func TestGovernorGivesBackTheSharedToolCachesItNoLongerNeeds(t *testing.T) {
	d := budgetDaemon(t)
	ctx := testContext(t)
	governor := d.daemon.governor
	root := governor.toolCacheDir()
	now := governor.clock()

	stale := writeSharedToolCache(t, root, "old-project-aaaaaaaaaaaa", now.Add(-30*24*time.Hour))
	fresh := writeSharedToolCache(t, root, "fresh-project-bbbbbbbbbbbb", now.Add(-time.Hour))

	governor.walk(ctx)

	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("the stale shared tool cache survived a walk: %v", err)
	}
	if _, err := os.Lstat(fresh); err != nil {
		t.Fatalf("the shared tool cache still in use was removed: %v", err)
	}
}

// budgetWriteParams is one resource.budget.set of a caller that read a version:
// the budget itself plus the version it expects the daemon to hold.
type budgetWriteParams struct {
	protocol.ResourceBudgetPolicy
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// TestResourceBudgetWriteRefusesAStaleVersion proves two writers that each change
// one field of one budget do not lose each other's change: a write that expects a
// version the daemon no longer holds is refused, and the change is repeated on
// the budget that is stored now.
func TestResourceBudgetWriteRefusesAStaleVersion(t *testing.T) {
	d := budgetDaemon(t)
	ctx := testContext(t)

	var read client.ResourceBudgetView
	d.call(client.MethodResourceBudgetGet, map[string]any{}, &read)
	version := read.Version

	// Two writers read the same budget and each changes one field of it.
	writerA := read.Policy
	writerA.UpstreamMCPIdleSeconds = 111
	writerB := read.Policy
	writerB.LeadIdleSeconds = 777

	var first client.ResourceBudgetView
	d.call(client.MethodResourceBudgetSet, budgetWriteParams{ResourceBudgetPolicy: writerA, ExpectedVersion: &version}, &first)
	if first.Version != version+1 {
		t.Fatalf("version after a write = %d, want %d", first.Version, version+1)
	}

	// The second writer still expects the version it read, so its write is
	// refused instead of overwriting the field the first writer changed.
	stale := version
	_, err := d.client.Call(ctx, client.MethodResourceBudgetSet, budgetWriteParams{ResourceBudgetPolicy: writerB, ExpectedVersion: &stale})
	if err == nil {
		t.Fatal("a write that expected an old version was accepted")
	}
	if code := rpcCode(err); code != client.CodeRefused {
		t.Fatalf("error code = %d, want %d: %v", code, client.CodeRefused, err)
	}

	var afterRefusal client.ResourceBudgetView
	d.call(client.MethodResourceBudgetGet, map[string]any{}, &afterRefusal)
	if afterRefusal.Policy.UpstreamMCPIdleSeconds != 111 {
		t.Fatalf("the budget after the refused write = %+v, want the accepted change kept", afterRefusal.Policy)
	}
	if afterRefusal.Policy.LeadIdleSeconds != read.Policy.LeadIdleSeconds {
		t.Fatalf("lead idle seconds = %d, want the refused change not applied", afterRefusal.Policy.LeadIdleSeconds)
	}

	// Reading the budget again and repeating the change lands both changes.
	repeated := afterRefusal.Policy
	repeated.LeadIdleSeconds = 777
	currentVersion := afterRefusal.Version
	var second client.ResourceBudgetView
	d.call(client.MethodResourceBudgetSet, budgetWriteParams{ResourceBudgetPolicy: repeated, ExpectedVersion: &currentVersion}, &second)
	if second.Policy.LeadIdleSeconds != 777 || second.Policy.UpstreamMCPIdleSeconds != 111 {
		t.Fatalf("budget after the repeated change = %+v, want both fields", second.Policy)
	}
	if second.Version != currentVersion+1 {
		t.Fatalf("version = %d, want %d", second.Version, currentVersion+1)
	}
}

// TestWorktreeCleanupProtectsTheRealHome pins the sleep safe list the worktree
// cleanup builds: it names the private folders of the home directory of this
// machine, not an empty home, so a reclamation never walks into them.
func TestWorktreeCleanupProtectsTheRealHome(t *testing.T) {
	dataDir := t.TempDir()
	paths := worktreeSleepSafePaths(dataDir)
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("os.UserHomeDir() = %q, %v, want the home of this machine", home, err)
	}
	for _, name := range []string{".ssh", ".gnupg", ".aws", ".config", ".kube", ".docker"} {
		want := filepath.Join(home, name)
		if !slices.Contains(paths, want) {
			t.Fatalf("sleep safe list = %v, want the home entry %q", paths, want)
		}
	}
	for _, name := range []string{"secretstore", ".honeycomb-secrets"} {
		want := filepath.Join(dataDir, name)
		if !slices.Contains(paths, want) {
			t.Fatalf("sleep safe list = %v, want the data directory entry %q", paths, want)
		}
	}
}
