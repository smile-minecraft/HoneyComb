package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mcpstdio"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/promptprelude"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// This file rehearses a high fan-out swarm end to end: one lead conversation
// plans sixteen work items whose scopes touch nothing of each other, hands the
// whole wave out in one start_swarm_batch call, converges it with wait_tasks,
// and every worker of the wave carries the Prelude and the language reminder of
// the user.

// swarmFanOut is the width of the wave these tests rehearse.
const swarmFanOut = protocol.DefaultWorkBeePerSession

// swarmCallTimeout bounds one tool call of the dispatch server that starts or
// waits for a whole wave of agents.
const swarmCallTimeout = 90 * time.Second

// swarmScopes names one folder per worker of a wave, so no two of them touch the
// same file.
func swarmScopes(prefix string, n int) []string {
	scopes := make([]string, 0, n)
	for i := range n {
		scopes = append(scopes, fmt.Sprintf("%s-%02d/**", prefix, i))
	}
	return scopes
}

// swarmLanguageSentence is the reminder a Prelude carries for one answer
// language: only the language is the user's choice, the English rule for code,
// commands and repository artifacts never moves.
func swarmLanguageSentence(label string) string {
	return "Communicate with the user and write explanations/reports in " + label +
		"; keep code, shell commands, file paths, identifiers, git commit messages, and PR titles/bodies in English."
}

// swarmUseLanguage stores the language the user asked their agents to answer in.
func swarmUseLanguage(t *testing.T, d *agentDaemon, language string) {
	t.Helper()
	policy := protocol.DefaultPromptInjectionPolicy()
	policy.ResponseLanguage = language
	if _, err := d.client.SetPromptSettings(testContext(t), policy); err != nil {
		t.Fatalf("SetPromptSettings(%q) error = %v", language, err)
	}
}

// swarmLaunchOf renders the launch of one conversation the way the session
// manager does when the agent of that conversation starts.
func swarmLaunchOf(t *testing.T, d *agentDaemon, sessionID string) agentsession.Launch {
	t.Helper()
	record, ok := d.daemon.sessions.Find(sessionID)
	if !ok {
		t.Fatalf("session %q is unknown to the store", sessionID)
	}
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       record.Session.Agent,
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		t.Fatalf("launchFor(%q) error = %v", sessionID, err)
	}
	return launch
}

// swarmPrelude reports the context block one conversation is handed in front of
// its first message.
func swarmPrelude(t *testing.T, d *agentDaemon, sessionID string) string {
	t.Helper()
	launch := swarmLaunchOf(t, d, sessionID)
	defer swarmEndLaunch(launch)
	return launch.Prelude
}

// swarmEndLaunch releases the resources of a launch a test only rendered.
func swarmEndLaunch(launch agentsession.Launch) {
	if launch.Ended != nil {
		launch.Ended()
	}
}

// swarmBridge starts the capability bridge of one conversation over the token
// its launch hands out, the way the agent of that conversation reaches it.
func swarmBridge(t *testing.T, d *agentDaemon, sessionID string) *capBridge {
	t.Helper()
	launch := swarmLaunchOf(t, d, sessionID)
	// The token the bridge speaks with lives as long as the launch, so it is
	// given back when the test is over and not before.
	t.Cleanup(func() { swarmEndLaunch(launch) })
	spec, ok := capServerOf(launch)
	if !ok {
		t.Fatalf("the launch of %q carries no capability bridge: %v", sessionID, launch.MCPServers)
	}
	bridge := startCapBridge(t, spec.Env[capTokenEnv], d.socket)
	bridge.call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "swarm-e2e", "version": "1.0.0"},
	})
	bridge.notify("notifications/initialized")
	return bridge
}

// swarmFirstLine is the first line of a builtin skill body, which a load of that
// skill answers with.
func swarmFirstLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// swarmRecordedPrompts reads every prompt the test agents were handed, out of
// the log an agent writes as it starts a turn. A line of that log is the process
// id, the conversation of the agent and the prompt as a quoted string.
func swarmRecordedPrompts(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the prompt log: %v", err)
	}
	prompts := make([]string, 0, 4)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		_, rest, ok := strings.Cut(line, " ")
		if !ok {
			t.Fatalf("the prompt log line = %q", line)
		}
		_, quoted, ok := strings.Cut(rest, " ")
		if !ok {
			t.Fatalf("the prompt log line = %q", line)
		}
		prompt, err := strconv.Unquote(quoted)
		if err != nil {
			t.Fatalf("the prompt log line = %q", line)
		}
		prompts = append(prompts, prompt)
	}
	return prompts
}

// swarmTool calls one tool of the dispatch server the way the agent of a
// conversation does, with a wait long enough for a wave of sixteen agents.
func swarmTool(t *testing.T, tool mcpstdio.Tool, arguments map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatalf("marshal the arguments of %s: %v", tool.Name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), swarmCallTimeout)
	defer cancel()
	text, err := tool.Call(ctx, raw)
	facts, _, _ := strings.Cut(text, "\n\nAnother agent wrote")
	return facts, err
}

// TestLeadOpensOutOfTheBoxWithPreludeAndBuiltinSkills is the opening of the
// rehearsal: a lead conversation opened on a daemon that configures nothing at
// all is handed the capability bridge, the default Prelude in the language the
// user asked for and the index of the five builtin skills, and none of it
// reaches the transcript the user reads.
func TestLeadOpensOutOfTheBoxWithPreludeAndBuiltinSkills(t *testing.T) {
	d := startAgentDaemon(t)
	// Nothing is configured: no capabilities.json names a server for the daemon.
	if _, err := os.Stat(filepath.Join(d.dir, capabilitiesFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the daemon of the test holds a capabilities file: %v", err)
	}
	lead := d.open("Plan the garden")
	launch := swarmLaunchOf(t, d, lead.ID)
	names := make([]string, 0, len(launch.MCPServers))
	for _, spec := range launch.MCPServers {
		names = append(names, spec.Name)
	}
	swarmEndLaunch(launch)
	if !slices.Contains(names, capServerName) {
		t.Fatalf("the launch of a lead mounts %v, want %q out of the box", names, capServerName)
	}

	// The default Prelude: the English context block, the swarm capacity, the
	// rules of a lead, the skill index and the reminder that follows the
	// language of the user's own message.
	prelude := swarmPrelude(t, d, lead.ID)
	for _, want := range []string{
		promptprelude.ContextOpenTag,
		promptprelude.ContextCloseTag,
		"## Role: lead",
		"## Swarm capacity",
		"WorkBee slots: up to 16/session, 24 overall; peer agents: 4/session, 8 overall.",
		"## Collaboration rules",
		"## Skill index",
		"## Response language",
		"the user's message language",
	} {
		if !strings.Contains(prelude, want) {
			t.Errorf("the default Prelude of a lead is missing %q:\n%s", want, prelude)
		}
	}
	// The catalog behind that index carries all five system builtin skills:
	// the lead role sees the whole set, and the index itself is never cut.
	builtins := capbroker.DefaultBuiltinSkills()
	if len(builtins) != 5 {
		t.Fatalf("the broker ships %d builtin skills, want 5", len(builtins))
	}
	index := d.daemon.previewSkills(protocol.RunRoleLead, lead.ProjectID)
	if index.Truncated {
		t.Errorf("the skill catalog of a lead was cut at %d tokens, want the whole catalog", index.Tokens)
	}
	catalogued := make([]string, 0, len(index.Manifests))
	for _, manifest := range index.Manifests {
		catalogued = append(catalogued, manifest.Name)
	}
	for _, builtin := range builtins {
		if !slices.Contains(catalogued, builtin.Name) {
			t.Errorf("the skill catalog of a lead is missing the builtin %q: %v", builtin.Name, catalogued)
		}
	}
	// The index of the Prelude names the two skills the rules of a lead point
	// at; the rest of the catalog follows inside the Prelude budget.
	for _, want := range []string{capbroker.LeadProtocolSkillName, capbroker.SwarmDecomposeSkillName} {
		if !strings.Contains(prelude, want) {
			t.Errorf("the skill index of a lead is missing %q:\n%s", want, prelude)
		}
	}

	// The language the user chose rides along, in the two languages the
	// settings screen offers first.
	for _, language := range []struct {
		value string
		label string
	}{
		{protocol.ResponseLanguageTraditionalChinese, "Traditional Chinese (Taiwan)"},
		{protocol.ResponseLanguageEnglish, "English"},
	} {
		swarmUseLanguage(t, d, language.value)
		got := swarmPrelude(t, d, lead.ID)
		if want := swarmLanguageSentence(language.label); !strings.Contains(got, want) {
			t.Errorf("the Prelude of a conversation set to %q is missing %q:\n%s", language.value, want, got)
		}
	}

	// Every builtin skill is served by the bridge of the conversation itself,
	// with no skill store on disk behind it.
	swarmUseLanguage(t, d, protocol.ResponseLanguageTraditionalChinese)
	bridge := swarmBridge(t, d, lead.ID)
	for _, builtin := range builtins {
		loaded := bridge.toolText(bridge.call("tools/call", map[string]any{
			"name":      capbroker.SkillToolName,
			"arguments": map[string]any{"name": builtin.Name},
		}))
		if first := swarmFirstLine(builtin.Content); !strings.Contains(loaded, first) {
			t.Errorf("honeycomb_skill_load(%q) = %q, want the body of the builtin skill", builtin.Name, loaded)
		}
	}

	// What the agent reads and what the user reads are two different things:
	// the Prelude reaches the agent in front of its first message and never
	// lands in the transcript of the conversation.
	logPath := filepath.Join(t.TempDir(), "prompts.log")
	for name, value := range agenttest.Env(logPath) {
		t.Setenv(name, value)
	}
	const first = "say the beds are ready"
	d.send(lead.ID, first)
	d.rest(lead.ID)
	delivered := swarmRecordedPrompts(t, logPath)
	if len(delivered) == 0 {
		t.Fatal("the agent of a lead was handed no prompt")
	}
	if !strings.Contains(delivered[0], promptprelude.ContextOpenTag) {
		t.Errorf("the agent of a lead was handed no Prelude: %q", delivered[0])
	}
	if want := swarmLanguageSentence("Traditional Chinese (Taiwan)"); !strings.Contains(delivered[0], want) {
		t.Errorf("the agent of a lead was handed no language reminder: %q", delivered[0])
	}
	messages, err := d.daemon.sessions.Messages(lead.ID, 100)
	if err != nil {
		t.Fatalf("the transcript of a lead = %v", err)
	}
	for _, message := range messages {
		if strings.Contains(message.Text, promptprelude.ContextOpenTag) {
			t.Errorf("the transcript of the conversation holds the Prelude: %+v", message)
		}
	}
	if len(messages) == 0 || messages[0].Role != client.SessionRoleUser || messages[0].Text != first {
		t.Fatalf("the transcript of the conversation = %+v, want the message the user wrote first", messages)
	}
}

// TestLeadPlansSixteenDisjointWorkItemsThroughHiveWorkTools is the planning half
// of the rehearsal: the lead writes sixteen work items whose scopes touch nothing
// of each other through hivework_work_create, and one
// hivework_work_ready(disjointBatch: true) call hands the whole wave back.
func TestLeadPlansSixteenDisjointWorkItemsThroughHiveWorkTools(t *testing.T) {
	d := swarmDaemon(t)
	lead := d.open("Plan the garden")
	bridge := swarmBridge(t, d, lead.ID)
	scopes := swarmScopes("swarm/worker", swarmFanOut)
	created := make([]string, 0, swarmFanOut)
	for i, scope := range scopes {
		answer := bridge.toolText(bridge.call("tools/call", map[string]any{
			"name": capbroker.HiveWorkToolWorkCreate,
			"arguments": map[string]any{
				"title":      fmt.Sprintf("Worker %02d", i),
				"scopePaths": []string{scope},
			},
		}))
		var work struct {
			WorkID     string   `json:"workId"`
			Title      string   `json:"title"`
			ScopePaths []string `json:"scopePaths"`
		}
		if err := json.Unmarshal([]byte(answer), &work); err != nil {
			t.Fatalf("hivework_work_create = %q, %v", answer, err)
		}
		if work.WorkID == "" || len(work.ScopePaths) != 1 || work.ScopePaths[0] != scope {
			t.Fatalf("the work item %d = %+v, want the scope %q it was created with", i, work, scope)
		}
		created = append(created, work.WorkID)
	}

	ready := bridge.toolText(bridge.call("tools/call", map[string]any{
		"name":      capbroker.HiveWorkToolWorkReady,
		"arguments": map[string]any{"disjointBatch": true},
	}))
	var poll struct {
		Batch []struct {
			WorkID     string   `json:"workId"`
			ScopePaths []string `json:"scopePaths"`
		} `json:"batch"`
		Excluded []struct {
			WorkID string `json:"workId"`
			Reason string `json:"reason"`
		} `json:"excluded"`
	}
	if err := json.Unmarshal([]byte(ready), &poll); err != nil {
		t.Fatalf("hivework_work_ready = %q, %v", ready, err)
	}
	if len(poll.Excluded) != 0 {
		t.Errorf("the ready poll withheld %+v, want every item of the wave", poll.Excluded)
	}
	if len(poll.Batch) != swarmFanOut {
		t.Fatalf("the disjoint batch holds %d work items, want %d: %s", len(poll.Batch), swarmFanOut, ready)
	}
	batched := make([]string, 0, len(poll.Batch))
	for _, work := range poll.Batch {
		batched = append(batched, work.WorkID)
	}
	for _, id := range created {
		if !slices.Contains(batched, id) {
			t.Errorf("the disjoint batch omitted the work item %q", id)
		}
	}
	// No two items of the batch claim the same path.
	claimed := map[string]string{}
	for _, work := range poll.Batch {
		for _, scope := range work.ScopePaths {
			if other, taken := claimed[scope]; taken {
				t.Errorf("the work items %q and %q both claim %q", other, work.WorkID, scope)
			}
			claimed[scope] = work.WorkID
		}
	}
}

// TestSwarmStartsSixteenWorkBeesInOneBatchAndWaitsForThem is the dispatching half
// of the rehearsal: the lead hands the wave to start_swarm_batch, the batch is
// refused whole while two of its tasks would write the same file, sixteen
// WorkBees start in parallel once the scopes are disjoint, wait_tasks converges
// the wave in both modes, and every worker inherits the language reminder of the
// user.
func TestSwarmStartsSixteenWorkBeesInOneBatchAndWaitsForThem(t *testing.T) {
	d := swarmDaemon(t)
	swarmUseLanguage(t, d, protocol.ResponseLanguageTraditionalChinese)
	parent := d.callerOf(d.open("Plan the garden"))
	tools := dispatchToolsOf(d, parent)
	batch, ok := tools["start_swarm_batch"]
	if !ok {
		t.Fatal("the dispatch server offers no start_swarm_batch")
	}
	wait, ok := tools["wait_tasks"]
	if !ok {
		t.Fatal("the dispatch server offers no wait_tasks")
	}
	scopes := swarmScopes("swarm/worker", swarmFanOut)

	// Two tasks of one batch that would write the same file: nothing starts,
	// and the refusal names the scope they share.
	shared := []map[string]any{
		{"task": "say worker 00 is done", "scope_paths": []string{scopes[0]}},
		{"task": "say worker 01 is done", "scope_paths": []string{scopes[0]}},
	}
	if _, err := swarmTool(t, batch, map[string]any{
		"agent": workBeeAgentID, "own_copy": false, "tasks": shared,
	}); err == nil {
		t.Fatal("a batch of two tasks that share a scope started")
	} else if !strings.Contains(err.Error(), scopes[0]) {
		t.Errorf("the refusal = %v, want it to name the shared scope %q", err, scopes[0])
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Fatalf("a refused batch left %+v behind, want nothing", children)
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 || usage.WorkBee.Running != 0 {
		t.Fatalf("a refused batch holds %+v, want nothing", usage.WorkBee)
	}

	// Sixteen tasks that touch nothing of each other start in one call.
	tasks := make([]map[string]any, 0, swarmFanOut)
	for i, scope := range scopes {
		tasks = append(tasks, map[string]any{
			"task":        fmt.Sprintf("say worker %02d is done", i),
			"scope_paths": []string{scope},
		})
	}
	facts, err := swarmTool(t, batch, map[string]any{
		"agent": workBeeAgentID, "own_copy": false, "tasks": tasks,
	})
	if err != nil {
		t.Fatalf("start_swarm_batch = %v", err)
	}
	var started swarmBatchResult
	if err := json.Unmarshal([]byte(facts), &started); err != nil {
		t.Fatalf("the answer of start_swarm_batch = %q, %v", facts, err)
	}
	if len(started.Tasks) != swarmFanOut || len(started.Failed) != 0 {
		t.Fatalf("start_swarm_batch started %d tasks and refused %d, want the whole wave of %d",
			len(started.Tasks), len(started.Failed), swarmFanOut)
	}
	if started.Pool.WorkBee.LimitPerSession != protocol.DefaultWorkBeePerSession {
		t.Errorf("the WorkBee pool allows %d tasks of one conversation, want %d",
			started.Pool.WorkBee.LimitPerSession, protocol.DefaultWorkBeePerSession)
	}
	ids := make([]string, 0, swarmFanOut)
	for _, task := range started.Tasks {
		if task.Agent != workBeeAgentID {
			t.Errorf("the task %d runs on %q, want %q", task.Index, task.Agent, workBeeAgentID)
		}
		ids = append(ids, task.TaskID)
	}

	// mode any returns as soon as one task of the wave has settled.
	waited, err := swarmTool(t, wait, map[string]any{"task_ids": ids, "mode": "any", "wait_seconds": 60})
	if err != nil {
		t.Fatalf("wait_tasks(mode: any) = %v", err)
	}
	var first swarmWaitResult
	if err := json.Unmarshal([]byte(waited), &first); err != nil {
		t.Fatalf("the answer of wait_tasks(mode: any) = %q, %v", waited, err)
	}
	if first.Mode != "any" || !first.Settled {
		t.Errorf("wait_tasks(mode: any) = %+v, want a settled wait", first)
	}
	if len(first.Tasks) != swarmFanOut {
		t.Errorf("wait_tasks(mode: any) watched %d tasks, want %d", len(first.Tasks), swarmFanOut)
	}
	settled := 0
	for _, task := range first.Tasks {
		if task.Status != taskRunning {
			settled++
		}
	}
	if settled == 0 {
		t.Errorf("wait_tasks(mode: any) answered with none of the wave settled: %+v", first.Tasks)
	}

	// mode all returns once every one of them has settled.
	all, err := swarmTool(t, wait, map[string]any{"task_ids": ids, "mode": "all", "wait_seconds": 60})
	if err != nil {
		t.Fatalf("wait_tasks(mode: all) = %v", err)
	}
	var wave swarmWaitResult
	if err := json.Unmarshal([]byte(all), &wave); err != nil {
		t.Fatalf("the answer of wait_tasks(mode: all) = %q, %v", all, err)
	}
	if wave.Mode != "all" || !wave.Settled || len(wave.Running) != 0 {
		t.Fatalf("wait_tasks(mode: all) = %+v, want a settled wave", wave)
	}
	if len(wave.Tasks) != swarmFanOut {
		t.Fatalf("wait_tasks(mode: all) watched %d tasks, want %d", len(wave.Tasks), swarmFanOut)
	}
	for _, task := range wave.Tasks {
		if task.Status != taskDone {
			t.Errorf("the task %s ended %+v, want it done", task.TaskID, task)
		}
	}

	// Every worker of the wave inherits the language reminder of the user.
	reminder := swarmLanguageSentence("Traditional Chinese (Taiwan)")
	for _, task := range wave.Tasks {
		prelude := swarmPrelude(t, d, task.TaskID)
		for _, want := range []string{
			promptprelude.ContextOpenTag,
			"## Role: worker",
			"## Response language",
			reminder,
		} {
			if !strings.Contains(prelude, want) {
				t.Errorf("the Prelude of the worker %s is missing %q:\n%s", task.TaskID, want, prelude)
			}
		}
		if strings.Contains(prelude, "## Swarm capacity") {
			t.Errorf("the Prelude of the worker %s names the swarm capacity:\n%s", task.TaskID, prelude)
		}
	}
}

// TestSwarmKeepsThePeerPoolAtFourAndEightWhileWorkBeesRun pins that the two
// pools count apart: a full wave of sixteen WorkBees leaves the heavy peer
// agents their own four slots in one conversation and eight across all of them.
func TestSwarmKeepsThePeerPoolAtFourAndEightWhileWorkBeesRun(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", swarmFanOut),
	})
	if len(wave.Tasks) != swarmFanOut {
		t.Fatalf("the wave started %d WorkBees, want %d", len(wave.Tasks), swarmFanOut)
	}
	d.swarmRunning(swarmPoolWorkBee, swarmFanOut)

	// The heavy peers of the same conversation have four slots of their own.
	peers := swarmMustStart(t, parent, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("tester", "peer", protocol.DefaultPeerPerSession),
	})
	if len(peers.Tasks) != protocol.DefaultPeerPerSession {
		t.Fatalf("the peer wave started %d tasks, want %d", len(peers.Tasks), protocol.DefaultPeerPerSession)
	}
	d.swarmRunning(swarmPoolPeer, protocol.DefaultPeerPerSession)
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Running != swarmFanOut || usage.Peer.Running != protocol.DefaultPeerPerSession {
		t.Fatalf("the pools hold %+v, want %d WorkBees and %d peers working",
			usage, swarmFanOut, protocol.DefaultPeerPerSession)
	}
	_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Agent: "tester", Text: "hang", ScopePaths: []string{"peer/more/**"}},
	}})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), "peer pool") {
		t.Errorf("a fifth peer task of one conversation = %v, want a refusal that names the peer pool", err)
	}

	// A second conversation fills the peer pool to eight, and a third one is
	// turned down whatever the WorkBee pool still allows.
	second := d.callerOf(d.open("Water the beds"))
	swarmMustStart(t, second, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("tester", "peer-two", protocol.DefaultPeerPerSession),
	})
	d.swarmRunning(swarmPoolPeer, protocol.DefaultPeerOverall)
	third := d.callerOf(d.open("Trim the hedge"))
	_, err = swarmStart(t, third, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Agent: "tester", Text: "hang", ScopePaths: []string{"peer/three/**"}},
	}})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), "all conversations together") {
		t.Errorf("a ninth peer task = %v, want a refusal that names the whole peer pool", err)
	}
	// The WorkBee pool of the third conversation is untouched by that refusal.
	more := swarmMustStart(t, third, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Agent: workBeeAgentID, Text: "hang", ScopePaths: []string{"three/worker/**"}},
	}})
	if len(more.Tasks) != 1 {
		t.Fatalf("the third conversation started %d WorkBees, want the one it asked for", len(more.Tasks))
	}
}

// TestSwarmPairedDeviceCannotWritePromptOrQuota pins the edge of the remote
// gateway: a paired device reads the prompt policy, previews a Prelude and reads
// the swarm quota, and writes none of them.
func TestSwarmPairedDeviceCannotWritePromptOrQuota(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)
	_, remote := h.pair("phone")

	// The read models of the prompt settings and the swarm quota are served.
	settings, err := remote.PromptSettings(ctx)
	if err != nil {
		t.Fatalf("prompt.settings.get over the remote gateway error = %v", err)
	}
	if settings.Policy.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("the policy a paired device reads = %+v, want the default one", settings.Policy)
	}
	preview, err := remote.PreviewPrompt(ctx, client.PromptPreviewRequest{Role: protocol.RunRoleLead})
	if err != nil {
		t.Fatalf("prompt.preview over the remote gateway error = %v", err)
	}
	if !strings.Contains(preview.Rendered, promptprelude.ContextOpenTag) {
		t.Errorf("the Prelude a paired device previewed = %q, want the context block", preview.Rendered)
	}
	quota, err := remote.DispatchQuota(ctx)
	if err != nil {
		t.Fatalf("dispatch.quota.get over the remote gateway error = %v", err)
	}
	if quota.Policy.WorkBeePerSession != protocol.DefaultWorkBeePerSession || quota.Policy.PeerPerSession != protocol.DefaultPeerPerSession {
		t.Errorf("the quota a paired device reads = %+v, want the default one", quota.Policy)
	}

	// Writing either of them stays on the trusted local socket.
	policy := protocol.DefaultPromptInjectionPolicy()
	policy.ResponseLanguage = protocol.ResponseLanguageTraditionalChinese
	for _, tc := range []struct {
		method string
		params any
	}{
		{client.MethodPromptSettingsSet, policy},
		{client.MethodDispatchQuotaSet, protocol.SwarmConcurrencyPolicy{
			WorkBeePerSession: 1, WorkBeeOverall: 1, PeerPerSession: 1, PeerOverall: 1,
		}},
	} {
		_, err := remote.Call(ctx, tc.method, tc.params)
		var rpcErr *client.RPCError
		if err == nil || !errors.As(err, &rpcErr) || rpcErr.Code != client.CodeMethodNotFound {
			t.Errorf("%s over the remote gateway error = %v, want method-not-found", tc.method, err)
		}
	}

	// Neither write reached the daemon: the local socket still reads the
	// defaults, and the device that was turned down keeps reading.
	after, err := h.local.PromptSettings(ctx)
	if err != nil {
		t.Fatalf("prompt.settings.get error = %v", err)
	}
	if after.Policy.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("a paired device changed the policy to %+v", after.Policy)
	}
	localQuota, err := h.local.DispatchQuota(ctx)
	if err != nil {
		t.Fatalf("dispatch.quota.get error = %v", err)
	}
	if localQuota.Policy.WorkBeePerSession != protocol.DefaultWorkBeePerSession ||
		localQuota.Policy.PeerPerSession != protocol.DefaultPeerPerSession {
		t.Errorf("a paired device changed the quota to %+v", localQuota.Policy)
	}
	if _, err := remote.DispatchQuota(ctx); err != nil {
		t.Errorf("a refused call broke the paired device: %v", err)
	}
}
