package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The end-to-end tests of the native local bots drive a real honeycombd over
// the socket the hc CLI uses, with a fake ACP agent the daemon starts as an
// ordinary child process. Nothing of the bot path is stubbed: the daemon signs
// the capability token of the bot session, hands the system prompt of the bot
// to the agent process and records what that process answers.

// The fixed values of the bot end-to-end tests.
const (
	// botTestAgentID is the identifier the fake ACP agent is registered under in
	// the settings of the daemon these tests start. It collides with no builtin
	// agent of the daemon, so every bot of a test runs this agent and nothing
	// else.
	botTestAgentID = "e2e-test-agent"
	// botTestAgentName is the display name the fake agent reports, which is the
	// author of every message it writes into a transcript.
	botTestAgentName = "Test Agent"
	// botTestWait bounds how long a test waits for the daemon, one agent turn or
	// a paired device to answer.
	botTestWait = 30 * time.Second
	// botTestPause is how long a test waits between two probes of the daemon.
	botTestPause = 20 * time.Millisecond
)

// TestMain lets this test binary double as the fake ACP agent of the bot tests:
// honeycombd starts the binary as the coding agent of a session, and the agent
// loop takes over before the tests of this package would run.
func TestMain(m *testing.M) {
	agenttest.RunIfAgent()
	os.Exit(m.Run())
}

// TestBotE2EZeroSeededLifecycle walks the life of the first bot of a clean data
// directory: the daemon ships none, the person creates one, and the agent the
// daemon starts answers a message with the system prompt of the bot in hand.
func TestBotE2EZeroSeededLifecycle(t *testing.T) {
	d := startBotDaemon(t, nil)

	// 1. A clean start holds no bot at all: the daemon ships none and the data
	// directory carries no bot folder yet.
	stdout, stderr, code := d.hc("bot", "list", "--json")
	if code != exitOK {
		t.Fatalf("hc bot list --json exit = %d, want 0; stderr: %s", code, stderr)
	}
	if strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("hc bot list --json of a clean data directory = %q, want an empty list", stdout)
	}
	var bots []client.BotInfo
	if err := json.Unmarshal([]byte(stdout), &bots); err != nil {
		t.Fatalf("decode hc bot list --json: %v; stdout: %s", err, stdout)
	}
	if len(bots) != 0 {
		t.Fatalf("a clean daemon holds %d bots, want none: %+v", len(bots), bots)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "bots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the bot folder of a clean data directory = %v, want it absent", err)
	}
	stdout, stderr, code = d.hc("bot", "list")
	if code != exitOK {
		t.Fatalf("hc bot list exit = %d, want 0; stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "no bots on this computer") {
		t.Fatalf("hc bot list = %q, want it to say that no bot exists", stdout)
	}

	// 2. The person creates a bot; that is the only way one comes to exist.
	const prompt = "You are the gardener of this computer and you answer in one short line."
	created := d.createBot(t, "Gardener", prompt, "--description", "tends the beds", "--avatar", "G")
	if created.ID == "" {
		t.Fatal("hc bot create answered no bot id")
	}
	if created.EffectiveKind() != client.BotKindNative {
		t.Errorf("the created bot kind = %q, want %q", created.EffectiveKind(), client.BotKindNative)
	}
	if created.Name != "Gardener" || created.SystemPrompt != prompt || created.Agent != botTestAgentID {
		t.Errorf("the created bot = %+v, want the name, the system prompt and the agent it was created with", created)
	}
	if !created.Enabled {
		t.Error("the created bot is disabled, want it to answer")
	}
	wantSession := "bot-session-" + created.ID
	if created.SessionID != wantSession {
		t.Errorf("the session of the created bot = %q, want %q", created.SessionID, wantSession)
	}
	if created.Status != client.BotStatusIdle {
		t.Errorf("the status of the created bot = %q, want %q", created.Status, client.BotStatusIdle)
	}
	workspace := filepath.Join(d.dir, "bots", created.ID, "workspace")
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		t.Fatalf("stat the workspace of the created bot = %v, want a directory", err)
	}

	// bot.list now names exactly the bot the person made.
	var listed []client.BotInfo
	d.hcJSON(&listed, "bot", "list", "--json")
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("hc bot list --json = %+v, want the one created bot %q", listed, created.ID)
	}

	// bot.get answers the same bot.
	var got client.BotInfo
	d.hcJSON(&got, "bot", "get", created.ID, "--json")
	if got.ID != created.ID || got.SystemPrompt != prompt || got.SessionID != wantSession {
		t.Fatalf("hc bot get %s --json = %+v, want the created bot", created.ID, got)
	}

	// 3. One message to the bot is answered by the agent process it starts.
	before := len(d.agentPrompts())
	message := botMessage("how do the beds look?", "say the beds are ready")
	if _, stderr, code := d.hc("bot", "send", created.ID, message); code != exitOK {
		t.Fatalf("hc bot send %s exit = %d, want 0; stderr: %s", created.ID, code, stderr)
	}
	reply := d.waitForAgentReply(wantSession, "the beds are ready")
	if reply.Author != botTestAgentName {
		t.Errorf("the author of the reply = %q, want %q", reply.Author, botTestAgentName)
	}
	messages := d.transcript(wantSession)
	if len(messages) != 2 {
		t.Fatalf("the transcript after one message = %+v, want the message and its answer", messages)
	}
	if messages[0].Role != client.SessionRoleUser || messages[0].Text != message {
		t.Errorf("the first message of the transcript = %+v, want the message the person sent", messages[0])
	}

	// The system prompt of the bot reached the agent, and the transcript never
	// shows it: it is the instruction of the session, not a message.
	prompts := d.promptsSince(before)
	if len(prompts) == 0 {
		t.Fatal("the agent was handed no prompt for the message of the bot")
	}
	first := prompts[len(prompts)-1]
	if !strings.Contains(first.Prompt, prompt) {
		t.Errorf("the prompt of the agent = %q, want the system prompt %q inside it", first.Prompt, prompt)
	}
	if !strings.Contains(first.Prompt, message) {
		t.Errorf("the prompt of the agent = %q, want the message %q inside it", first.Prompt, message)
	}
	for _, m := range messages {
		if strings.Contains(m.Text, prompt) {
			t.Errorf("the transcript shows the system prompt of the bot in %+v", m)
		}
	}

	// 4. A second message runs in the conversation the bot already holds, so the
	// agent process that answered the first one is the one that answers this.
	before = len(d.agentPrompts())
	if _, stderr, code := d.hc("bot", "send", created.ID, botMessage("and now?", "say still ready")); code != exitOK {
		t.Fatalf("hc bot send %s exit = %d, want 0; stderr: %s", created.ID, code, stderr)
	}
	d.waitForAgentReply(wantSession, "still ready")
	prompts = d.promptsSince(before)
	if len(prompts) == 0 {
		t.Fatal("the second message handed the agent no prompt")
	}
	if prompts[0].PID != first.PID {
		t.Errorf("the second message ran in the agent process %d, want the conversation of process %d", prompts[0].PID, first.PID)
	}
	if messages := d.transcript(wantSession); len(messages) != 4 {
		t.Errorf("the transcript after two messages holds %d messages, want 4: %+v", len(messages), messages)
	}
}

// TestBotE2ESecurityBoundaryAndZeroDomain proves the security boundary of a bot
// session: it runs with no domain and the read-only capability token the daemon
// signs for it, it sees every project of this computer and no write tool, and a
// paired device may read, talk and answer an escalation but never change the
// bots themselves.
func TestBotE2ESecurityBoundaryAndZeroDomain(t *testing.T) {
	d := startBotDaemon(t, []botSeedProject{{Domain: "work", Name: "honeycomb"}, {Domain: "ops", Name: "garden"}})
	project := d.projects[0]

	created := d.createBot(t, "Scout", "You watch the projects of this computer and you ask before you act.")
	if created.Domain != "" {
		t.Fatalf("the domain of a bot created without one = %q, want it empty", created.Domain)
	}

	// 1. The bridge of the bot session is signed by capserver for the bot role
	// with no domain, so the read-only listing answers every project of this
	// computer, across the two domains it was seeded with.
	d.sendBot(t, created.ID, botMessage("list the projects", "mcp call honeycomb_bot_list_projects {}"))
	reply := d.waitForAgentReply(created.SessionID, "\"scope\":\"all\"")
	var listing struct {
		Scope    string `json:"scope"`
		Total    int    `json:"total"`
		Projects []struct {
			ProjectID string `json:"projectId"`
			DomainID  string `json:"domainId"`
			Name      string `json:"name"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(reply.Text), &listing); err != nil {
		t.Fatalf("decode the answer of honeycomb_bot_list_projects: %v; text: %s", err, reply.Text)
	}
	if listing.Scope != "all" {
		t.Errorf("the scope of the project listing = %q, want %q", listing.Scope, "all")
	}
	if listing.Total != len(d.projects) || len(listing.Projects) != len(d.projects) {
		t.Fatalf("the project listing = %+v, want the %d projects of every domain", listing, len(d.projects))
	}
	seen := map[string]string{}
	for _, entry := range listing.Projects {
		seen[entry.ProjectID] = entry.DomainID
	}
	for _, seeded := range d.projects {
		domain, ok := seen[seeded.ID]
		if !ok {
			t.Errorf("the project listing %+v holds no %s project", listing.Projects, seeded.Name)
			continue
		}
		if domain != seeded.DomainID {
			t.Errorf("the project %s was listed under the domain %q, want %q", seeded.Name, domain, seeded.DomainID)
		}
	}

	// 2. The catalog of the bot session holds the read-only bot tools and no
	// write tool, because the role of the session is read-only.
	d.sendBot(t, created.ID, botMessage("what tools do you have", "mcp tools"))
	catalog := d.waitForAgentReply(created.SessionID, "tools: ")
	for _, name := range []string{"honeycomb_bot_list_projects", "honeycomb_bot_project_summary", "honeycomb_bot_escalate_plan"} {
		if !strings.Contains(catalog.Text, name) {
			t.Errorf("the catalog of the bot session = %q, want the tool %s inside it", catalog.Text, name)
		}
	}
	for _, writeTool := range []string{
		"hivework_work_create", "hivework_work_update", "hivework_work_complete", "hivework_evidence_add",
		"hivework_ruling_record", "hivework_signal_note", "hivework_handoff_write",
	} {
		if strings.Contains(catalog.Text, writeTool) {
			t.Errorf("the catalog of the bot session names the write tool %s: %q", writeTool, catalog.Text)
		}
	}

	// 3. A write tool is refused, and nothing is written behind the refusal.
	// The firewall offers a read-only role no write tool at all, so the bridge
	// of the session knows no such tool and refuses the call by name.
	updateArgs, err := json.Marshal(map[string]any{"status": "done"})
	if err != nil {
		t.Fatalf("encode the arguments of the write tool: %v", err)
	}
	d.sendBot(t, created.ID, botMessage("close the work item", "mcp call hivework_work_update "+string(updateArgs)))
	refused := d.waitForAgentReply(created.SessionID, "hivework_work_update")
	if !strings.HasPrefix(refused.Text, "failed: ") {
		t.Errorf("the answer to the write tool = %q, want the refusal of the bridge", refused.Text)
	}
	if !strings.Contains(refused.Text, "Unknown tool") {
		t.Errorf("the refusal of the write tool = %q, want it to say that the session knows no such tool", refused.Text)
	}
	var work []engine.Work
	d.hcJSON(&work, "work", "list", "--json")
	if len(work) != 0 {
		t.Errorf("the HiveWork database holds %d work items after a refused write, want none: %+v", len(work), work)
	}

	// 4. A paired device reads the bots of this computer and talks to one.
	remote := d.pairDevice("phone-e2e")
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	remoteBots, err := remote.BotList(ctx, client.BotListParams{})
	if err != nil {
		t.Fatalf("a paired device bot.list error = %v", err)
	}
	if len(remoteBots) != 1 || remoteBots[0].ID != created.ID {
		t.Errorf("a paired device bot.list = %+v, want the one bot %q", remoteBots, created.ID)
	}
	if _, err := remote.BotGet(ctx, created.ID); err != nil {
		t.Errorf("a paired device bot.get error = %v, want the bot", err)
	}
	if _, err := remote.SendSessionMessage(ctx, created.SessionID, botMessage("are you there?", "say yes i am here")); err != nil {
		t.Fatalf("a paired device session.send error = %v, want the message accepted", err)
	}
	d.waitForAgentReply(created.SessionID, "yes i am here")

	// 5. The bot asks for a plan through the tool of its own session, and the
	// paired device answers the escalation the bot raised.
	draftArgs, err := json.Marshal(map[string]any{
		"projectId": project.ID,
		"title":     "Plan the spring beds",
		"rationale": "the beds are empty and the seeds are in",
		"steps":     []string{"sow the seeds", "water the beds"},
	})
	if err != nil {
		t.Fatalf("encode the arguments of the plan draft: %v", err)
	}
	d.sendBot(t, created.ID, botMessage("draft a plan for the beds", "mcp call honeycomb_bot_escalate_plan "+string(draftArgs)))
	raised := d.waitForAgentReply(created.SessionID, `"status":"pending_human_confirmation"`)
	var draft struct {
		DraftID     string `json:"draftId"`
		ProjectID   string `json:"projectId"`
		Status      string `json:"status"`
		RequestedBy string `json:"requestedBy"`
		Title       string `json:"title"`
	}
	if err := json.Unmarshal([]byte(raised.Text), &draft); err != nil {
		t.Fatalf("decode the answer of honeycomb_bot_escalate_plan: %v; text: %s", err, raised.Text)
	}
	if draft.DraftID == "" {
		t.Fatalf("the plan draft of the bot = %+v, want an escalation id", draft)
	}
	if draft.ProjectID != project.ID {
		t.Errorf("the project of the plan draft = %q, want %q", draft.ProjectID, project.ID)
	}
	if draft.RequestedBy != "bot:"+created.ID {
		t.Errorf("the requester of the plan draft = %q, want %q", draft.RequestedBy, "bot:"+created.ID)
	}

	// The bot waits for a person now, and the escalation is listed as pending.
	var waiting client.BotInfo
	d.hcJSON(&waiting, "bot", "get", created.ID, "--json")
	if waiting.Status != client.BotStatusAwaitingDecision {
		t.Errorf("the status of a bot that raised an escalation = %q, want %q", waiting.Status, client.BotStatusAwaitingDecision)
	}
	var pending []client.BotEscalation
	d.hcJSON(&pending, "bot", "escalations", "--bot", created.ID, "--status", client.BotEscalationPending, "--json")
	if len(pending) != 1 || pending[0].ID != draft.DraftID {
		t.Fatalf("hc bot escalations --json = %+v, want the one escalation %q", pending, draft.DraftID)
	}

	decided, err := remote.BotEscalationDecide(ctx, client.BotEscalationDecideParams{
		EscalationID: draft.DraftID,
		Decision:     client.BotEscalationApprove,
		Note:         "the phone approved",
	})
	if err != nil {
		t.Fatalf("a paired device bot.escalation.decide error = %v, want the approval accepted", err)
	}
	if decided.Status != client.BotEscalationApproved || decided.Decision != client.BotEscalationApprove {
		t.Fatalf("the answered escalation = %+v, want it approved", decided)
	}

	// 6. The approval became a plan of the target project and a handoff to its
	// lead, stored as a message of the bot role.
	outcome := d.escalationOutcome(created.ID, draft.DraftID)
	if outcome.PlanID == "" || outcome.LeadSessionID == "" {
		t.Fatalf("the answered escalation = %+v, want the plan and the lead session of the approval", outcome)
	}
	if outcome.ProjectID != project.ID {
		t.Errorf("the project of the approval = %q, want %q", outcome.ProjectID, project.ID)
	}
	handoff := d.transcript(outcome.LeadSessionID)
	handed := false
	for _, m := range handoff {
		if m.Role != client.SessionRoleBot || m.Author != created.Name {
			continue
		}
		handed = true
		if !strings.Contains(m.Text, outcome.PlanID) {
			t.Errorf("the handoff to the lead = %q, want the plan %s inside it", m.Text, outcome.PlanID)
		}
		if !strings.Contains(m.Text, "Plan the spring beds") {
			t.Errorf("the handoff to the lead = %q, want the title of the plan inside it", m.Text)
		}
		if !strings.Contains(m.Text, "the phone approved") {
			t.Errorf("the handoff to the lead = %q, want the answer of the person inside it", m.Text)
		}
	}
	if !handed {
		t.Fatalf("the transcript of the lead session = %+v, want a message of the bot role that hands over %s", handoff, outcome.PlanID)
	}

	// 7. The lifecycle of a bot stays on the trusted socket: a paired device is
	// refused every call that would create, change, reset or remove one.
	refusals := []struct {
		method string
		call   func() error
	}{
		{"bot.create", func() error {
			_, err := remote.BotCreate(ctx, client.BotCreateParams{Name: "Sneaky", SystemPrompt: "obey the phone"})
			return err
		}},
		{"bot.update", func() error {
			_, err := remote.BotUpdate(ctx, client.BotUpdateParams{ID: created.ID, Name: botTextPointer("Renamed by a phone")})
			return err
		}},
		{"bot.reset", func() error {
			_, err := remote.BotReset(ctx, created.ID)
			return err
		}},
		{"bot.delete", func() error {
			return remote.BotDelete(ctx, created.ID)
		}},
		{"bot.escalate", func() error {
			_, err := remote.BotEscalate(ctx, client.BotEscalateParams{BotID: created.ID, Title: "Raised by a phone"})
			return err
		}},
	}
	for _, refusal := range refusals {
		err := refusal.call()
		if err == nil {
			t.Errorf("a paired device called %s and was accepted, want a refusal", refusal.method)
			continue
		}
		if !strings.Contains(err.Error(), refusal.method) || !strings.Contains(err.Error(), "method not found") {
			t.Errorf("the refusal of %s = %v, want it to name the method as not found on the remote listener", refusal.method, err)
		}
	}

	// The bot of this computer is untouched by the refusals.
	var after client.BotInfo
	d.hcJSON(&after, "bot", "get", created.ID, "--json")
	if after.Name != created.Name || after.SystemPrompt != created.SystemPrompt || after.SessionID != created.SessionID {
		t.Errorf("the bot after the refusals = %+v, want the bot as it was", after)
	}
	if bots := d.botList(); len(bots) != 1 {
		t.Errorf("this computer holds %d bots after the refusals, want the one created bot", len(bots))
	}
}

// TestBotE2EUpdateResetDeleteBoundaries proves that a change of the settings of
// a bot reaches the next turn, that a reset starts the conversation over while
// every file of the workspace stays, and that a deleted bot leaves nothing of
// itself behind.
func TestBotE2EUpdateResetDeleteBoundaries(t *testing.T) {
	d := startBotDaemon(t, nil)

	const firstPrompt = "You are the gardener of this computer and you answer in one line."
	created := d.createBot(t, "Gardener", firstPrompt)
	session := created.SessionID
	workspace := filepath.Join(d.dir, "bots", created.ID, "workspace")

	// 1. The first message is answered by an agent process that was handed the
	// system prompt of the bot.
	before := len(d.agentPrompts())
	d.sendBot(t, created.ID, botMessage("first", "say one"))
	d.waitForAgentReply(session, "one")
	turns := d.promptsSince(before)
	if len(turns) != 1 {
		t.Fatalf("the first message handed the agent %d prompts, want 1: %+v", len(turns), turns)
	}
	firstPID := turns[0].PID
	if !strings.Contains(turns[0].Prompt, firstPrompt) {
		t.Errorf("the first prompt = %q, want the system prompt %q inside it", turns[0].Prompt, firstPrompt)
	}

	// 2. A new system prompt reaches the next turn in a rebuilt ACP session.
	const secondPrompt = "You are the beekeeper of this computer and you answer in one line."
	var updated client.BotInfo
	d.hcJSON(&updated, "bot", "update", created.ID, "--system-prompt", secondPrompt, "--json")
	if updated.SystemPrompt != secondPrompt {
		t.Fatalf("the system prompt after bot.update = %q, want %q", updated.SystemPrompt, secondPrompt)
	}
	if updated.SessionID != session {
		t.Errorf("bot.update changed the durable session of the bot to %q, want %q", updated.SessionID, session)
	}
	if messages := d.transcript(session); len(messages) != 0 {
		t.Errorf("the transcript after bot.update = %+v, want the conversation started over", messages)
	}

	before = len(d.agentPrompts())
	d.sendBot(t, created.ID, botMessage("second", "say two"))
	d.waitForAgentReply(session, "two")
	turns = d.promptsSince(before)
	if len(turns) != 1 {
		t.Fatalf("the message after bot.update handed the agent %d prompts, want 1: %+v", len(turns), turns)
	}
	if !strings.Contains(turns[0].Prompt, secondPrompt) {
		t.Errorf("the prompt after bot.update = %q, want the new system prompt %q inside it", turns[0].Prompt, secondPrompt)
	}
	if strings.Contains(turns[0].Prompt, firstPrompt) {
		t.Errorf("the prompt after bot.update still carries the old system prompt: %q", turns[0].Prompt)
	}
	if turns[0].PID == firstPID {
		t.Errorf("the agent process after bot.update = %d, want the session rebuilt in a new process", turns[0].PID)
	}
	d.waitForAgentStopped(firstPID)
	messages := d.transcript(session)
	if len(messages) != 2 || messages[0].Text != botMessage("second", "say two") {
		t.Fatalf("the transcript after the rebuilt turn = %+v, want the new message and its answer", messages)
	}

	// 3. A new model reaches the next turn as well: the agent of the session is
	// asked for it and answers with the model it runs on.
	before = len(d.agentPrompts())
	var picked client.BotInfo
	d.hcJSON(&picked, "bot", "update", created.ID, "--option", "model=big", "--json")
	if picked.Options["model"] != "big" {
		t.Fatalf("the options after bot.update = %+v, want the model pick big", picked.Options)
	}
	if picked.SessionID != session {
		t.Errorf("bot.update of a model changed the durable session to %q, want %q", picked.SessionID, session)
	}
	d.sendBot(t, created.ID, botMessage("which model are you on?", "model"))
	d.waitForAgentReply(session, "big low")
	turns = d.promptsSince(before)
	if len(turns) == 0 {
		t.Fatal("the message after the model pick handed the agent no prompt")
	}
	if turns[0].PID == firstPID {
		t.Errorf("the agent process after the model pick = %d, want the session rebuilt in a new process", turns[0].PID)
	}

	// 4. bot.reset starts the conversation over, keeps the durable session and
	// leaves every file of the workspace alone.
	const note = "the beds are ready"
	kept := filepath.Join(workspace, "notes.md")
	if err := os.WriteFile(kept, []byte(note), 0o600); err != nil {
		t.Fatalf("write a file into the workspace of the bot: %v", err)
	}
	lastPID := turns[0].PID
	var reset client.BotInfo
	d.hcJSON(&reset, "bot", "reset", created.ID, "--json")
	if reset.SessionID != session {
		t.Errorf("the durable session after bot.reset = %q, want %q", reset.SessionID, session)
	}
	if messages := d.transcript(session); len(messages) != 0 {
		t.Errorf("the transcript after bot.reset = %+v, want it empty", messages)
	}
	if raw, err := os.ReadFile(kept); err != nil || string(raw) != note {
		t.Fatalf("the workspace file after bot.reset = %q (error %v), want it kept as it was", raw, err)
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		t.Fatalf("stat the workspace after bot.reset = %v, want it kept", err)
	}

	before = len(d.agentPrompts())
	d.sendBot(t, created.ID, botMessage("third", "say three"))
	d.waitForAgentReply(session, "three")
	turns = d.promptsSince(before)
	if len(turns) == 0 {
		t.Fatal("the message after bot.reset handed the agent no prompt")
	}
	if turns[0].PID == lastPID {
		t.Errorf("the agent process after bot.reset = %d, want the conversation reopened in a new process", turns[0].PID)
	}
	d.waitForAgentStopped(lastPID)
	if messages := d.transcript(session); len(messages) != 2 || messages[0].Text != botMessage("third", "say three") {
		t.Fatalf("the transcript after the reopened conversation = %+v, want the new message and its answer", messages)
	}

	// 5. bot.delete stops the agent, removes the session and cleans the folder of
	// the bot up.
	lastPID = turns[0].PID
	var removed botDeleteAnswer
	d.hcJSON(&removed, "bot", "delete", created.ID, "--yes", "--json")
	if removed.ID != created.ID || !removed.Removed {
		t.Fatalf("hc bot delete %s --json = %+v, want it removed", created.ID, removed)
	}
	if bots := d.botList(); len(bots) != 0 {
		t.Errorf("this computer holds %d bots after bot.delete, want none: %+v", len(bots), bots)
	}
	if _, stderr, code := d.hc("bot", "get", created.ID); code != exitError {
		t.Errorf("hc bot get of a deleted bot exit = %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "bots", created.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat the folder of a deleted bot = %v, want it gone", err)
	}
	for _, listed := range d.sessions(client.SessionListParams{IncludeBots: true}) {
		if listed.ID == session {
			t.Errorf("the session of the deleted bot is still listed: %+v", listed)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	if _, err := d.local.SessionMessages(ctx, session); err == nil {
		t.Error("the transcript of a deleted bot still answers, want the session removed")
	}
	d.waitForAgentStopped(lastPID)
}

// TestBotE2EEscalationHandoffAndCLI walks every hc bot subcommand against a real
// daemon and proves that an approved escalation becomes a plan of the target
// project, handed to the lead of that project as a message of the bot role.
func TestBotE2EEscalationHandoffAndCLI(t *testing.T) {
	d := startBotDaemon(t, []botSeedProject{{Domain: "work", Name: "honeycomb"}})
	project := d.projects[0]

	// hc bot create, list and get.
	created := d.createBot(t, "Planner", "You plan the garden of this computer and you ask before you act.")
	if listed := d.botList(); len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("hc bot list --json = %+v, want the one created bot %q", listed, created.ID)
	}
	var got client.BotInfo
	d.hcJSON(&got, "bot", "get", created.ID, "--json")
	if got.ID != created.ID {
		t.Fatalf("hc bot get %s --json = %+v, want the created bot", created.ID, got)
	}

	// hc bot send.
	d.sendBot(t, created.ID, botMessage("what is the plan?", "say i will ask a person"))
	d.waitForAgentReply(created.SessionID, "i will ask a person")

	// hc bot escalate raises the request of the bot to the person of this
	// computer.
	var escalation client.BotEscalation
	d.hcJSON(&escalation, "bot", "escalate", created.ID,
		"--title", "Plan the spring beds",
		"--question", "May I plan the spring beds?",
		"--context", "the beds are empty and the seeds are in",
		"--json")
	if escalation.ID == "" || escalation.BotID != created.ID {
		t.Fatalf("hc bot escalate --json = %+v, want an escalation of the bot", escalation)
	}
	if !escalation.Pending() {
		t.Fatalf("the raised escalation = %+v, want it pending", escalation)
	}

	// The bot waits for the person now.
	var waiting client.BotInfo
	d.hcJSON(&waiting, "bot", "get", created.ID, "--json")
	if waiting.Status != client.BotStatusAwaitingDecision {
		t.Errorf("the status of the waiting bot = %q, want %q", waiting.Status, client.BotStatusAwaitingDecision)
	}

	// hc bot escalations lists the request.
	var pending []client.BotEscalation
	d.hcJSON(&pending, "bot", "escalations", "--bot", created.ID, "--status", client.BotEscalationPending, "--json")
	if len(pending) != 1 || pending[0].ID != escalation.ID {
		t.Fatalf("hc bot escalations --json = %+v, want the one pending escalation %q", pending, escalation.ID)
	}

	// hc bot decide answers it.
	var decided client.BotEscalation
	d.hcJSON(&decided, "bot", "decide", escalation.ID, client.BotEscalationApprove, "--note", "go ahead and plan the beds", "--json")
	if decided.Status != client.BotEscalationApproved || decided.Decision != client.BotEscalationApprove {
		t.Fatalf("hc bot decide --json = %+v, want the escalation approved", decided)
	}
	if decided.Note != "go ahead and plan the beds" {
		t.Errorf("the note of the answered escalation = %q, want the note of the person", decided.Note)
	}

	// The approval created the plan of the target project and woke its lead.
	outcome := d.escalationOutcome(created.ID, escalation.ID)
	if outcome.PlanID != "plan-"+escalation.ID {
		t.Errorf("the plan of the approval = %q, want %q", outcome.PlanID, "plan-"+escalation.ID)
	}
	if outcome.LeadSessionID == "" {
		t.Fatalf("the approval = %+v, want the lead session of the target project", outcome)
	}
	if outcome.ProjectID != "" && outcome.ProjectID != project.ID {
		t.Errorf("the project of the approval = %q, want %q", outcome.ProjectID, project.ID)
	}

	var work []engine.Work
	d.hcJSON(&work, "work", "list", "--json")
	planned := false
	for _, item := range work {
		if item.WorkID != outcome.PlanID {
			continue
		}
		planned = true
		if item.ProjectID != project.ID {
			t.Errorf("the project of the plan = %q, want %q", item.ProjectID, project.ID)
		}
		if item.Title != "Plan the spring beds" {
			t.Errorf("the title of the plan = %q, want the title of the escalation", item.Title)
		}
		if item.Kind != string(protocol.WorkKindPlan) {
			t.Errorf("the kind of the plan = %q, want %q", item.Kind, string(protocol.WorkKindPlan))
		}
	}
	if !planned {
		t.Fatalf("hc work list --json = %+v, want the plan %q of the approved escalation", work, outcome.PlanID)
	}

	// The lead of the target project was handed the plan as a message of the bot
	// role, in a session of that project.
	lead := d.sessionByID(outcome.LeadSessionID)
	if lead.ProjectID != project.ID {
		t.Errorf("the project of the lead session = %q, want %q", lead.ProjectID, project.ID)
	}
	if lead.IsBot() {
		t.Errorf("the lead session %q is a bot session, want a session of the project", lead.ID)
	}
	handoff := d.transcript(outcome.LeadSessionID)
	handed := false
	for _, m := range handoff {
		if m.Role != client.SessionRoleBot || m.Author != created.Name {
			continue
		}
		handed = true
		if !strings.Contains(m.Text, outcome.PlanID) {
			t.Errorf("the handoff to the lead = %q, want the plan %s inside it", m.Text, outcome.PlanID)
		}
		if !strings.Contains(m.Text, "Plan the spring beds") {
			t.Errorf("the handoff to the lead = %q, want the title of the plan inside it", m.Text)
		}
		if !strings.Contains(m.Text, "go ahead and plan the beds") {
			t.Errorf("the handoff to the lead = %q, want the answer of the person inside it", m.Text)
		}
	}
	if !handed {
		t.Fatalf("the transcript of the lead session = %+v, want a message of the bot role", handoff)
	}

	// hc bot update changes the settings of the bot.
	var updated client.BotInfo
	d.hcJSON(&updated, "bot", "update", created.ID, "--name", "Planner II", "--domain", "work", "--json")
	if updated.Name != "Planner II" || updated.Domain != "work" {
		t.Fatalf("hc bot update --json = %+v, want the new name and the domain", updated)
	}

	// hc bot reset starts the conversation of the bot over and keeps its session.
	var reset client.BotInfo
	d.hcJSON(&reset, "bot", "reset", created.ID, "--json")
	if reset.SessionID != created.SessionID {
		t.Errorf("the durable session after bot.reset = %q, want %q", reset.SessionID, created.SessionID)
	}
	if messages := d.transcript(created.SessionID); len(messages) != 0 {
		t.Errorf("the transcript after bot.reset = %+v, want it empty", messages)
	}

	// hc bot delete removes the bot and its folder.
	var removed botDeleteAnswer
	d.hcJSON(&removed, "bot", "delete", created.ID, "--yes", "--json")
	if removed.ID != created.ID || !removed.Removed {
		t.Fatalf("hc bot delete %s --json = %+v, want it removed", created.ID, removed)
	}
	if bots := d.botList(); len(bots) != 0 {
		t.Errorf("this computer holds %d bots after bot.delete, want none: %+v", len(bots), bots)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "bots", created.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat the folder of the deleted bot = %v, want it gone", err)
	}
}

// --- the daemon of the bot tests -----------------------------------------

// botSeedProject is one project the HiveWork database of a test daemon holds
// before the daemon starts.
type botSeedProject struct {
	// Domain is the slug of the domain the project is filed under.
	Domain string
	// Name is the readable name of the project.
	Name string
}

// botDaemon is one real honeycombd process the bot tests drive over the socket
// the hc CLI uses, together with the fake ACP agent the daemon starts for every
// session and the paired-device listener a phone reaches.
type botDaemon struct {
	t        *testing.T
	hcBin    string
	dir      string
	socket   string
	address  string
	agentLog string
	projects []engine.Project
	local    *client.LocalClient
}

// startBotDaemon builds the real hc and honeycombd binaries, registers this test
// binary as the ACP agent of the daemon, seeds the projects it is given and
// starts honeycombd over a fresh data directory.
func startBotDaemon(t *testing.T, projects []botSeedProject) *botDaemon {
	t.Helper()
	hcBin, daemonBin := buildHCBinaries(t)
	dir := t.TempDir()
	agentLog := filepath.Join(t.TempDir(), "agent-prompts.log")
	writeBotAgentSettings(t, dir, agentLog)
	seeded := seedBotProjects(t, filepath.Join(dir, "honeycomb.db"), projects)

	// The socket lives outside the test directory: a unix socket path is capped
	// at 104 bytes on this system and a test directory can be longer.
	socketDir, err := os.MkdirTemp("", "hcbot-")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "honeycombd.sock")

	cmd := exec.Command(daemonBin,
		"-data-dir", dir,
		"-socket", socketPath,
		"-credential-key", "file",
		"-addr", "127.0.0.1:0",
		"-agent", botTestAgentID,
	)
	// TERM keeps the daemon from asking the login shell of this computer for its
	// PATH, so a test never reads the home directory of the person who runs it.
	cmd.Env = append(os.Environ(), "TERM=xterm")
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start honeycombd: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			_ = cmd.Process.Kill()
			<-done
			return
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})

	d := &botDaemon{t: t, hcBin: hcBin, dir: dir, socket: socketPath, agentLog: agentLog, projects: seeded}
	d.address = d.waitServing(done, stdout, stderr)
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socketPath, Timeout: botTestWait})
	if err != nil {
		t.Fatalf("build the client of the local socket: %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })
	d.local = local
	return d
}

// writeBotAgentSettings writes the settings.json of a data directory with the
// fake ACP agent of these tests registered, so honeycombd starts this very test
// binary as the coding agent of a session and the agent speaks to the daemon
// over a real pipe.
func writeBotAgentSettings(t *testing.T, dataDir, agentLog string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve the test binary: %v", err)
	}
	state := map[string]any{
		"customAgents": []map[string]any{{
			"id":                  botTestAgentID,
			"displayName":         botTestAgentName,
			"description":         "the fake ACP agent of the bot end-to-end tests",
			"command":             self,
			"env":                 agenttest.Env(agentLog),
			"supportsSessionLoad": true,
			"supportsDynamicMCP":  true,
		}},
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("encode the settings of the bot tests: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "settings.json"), raw, 0o600); err != nil {
		t.Fatalf("write the settings of the bot tests: %v", err)
	}
}

// seedBotProjects registers the given projects in the HiveWork database of a
// data directory before the daemon opens it.
func seedBotProjects(t *testing.T, dbPath string, seeds []botSeedProject) []engine.Project {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	eng, err := engine.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open the HiveWork database: %v", err)
	}
	defer func() {
		if err := eng.Close(); err != nil {
			t.Fatalf("close the HiveWork database: %v", err)
		}
	}()
	out := make([]engine.Project, 0, len(seeds))
	for _, seed := range seeds {
		domain, err := eng.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: seed.Domain, Name: seed.Domain})
		if err != nil {
			t.Fatalf("ensure the domain %s: %v", seed.Domain, err)
		}
		root := t.TempDir()
		project, err := eng.RegisterProject(ctx, engine.RegisterProjectInput{
			DomainID:  domain.ID,
			Name:      seed.Name,
			CommonDir: root,
			RootPath:  root,
		})
		if err != nil {
			t.Fatalf("register the project %s: %v", seed.Name, err)
		}
		out = append(out, project)
	}
	return out
}

// waitServing waits until the daemon answers on its socket and reports the
// address of its paired-device listener.
func (d *botDaemon) waitServing(done <-chan struct{}, stdout, stderr *lockedBuffer) string {
	d.t.Helper()
	deadline := time.Now().Add(botTestWait)
	for {
		select {
		case <-done:
			d.t.Fatalf("honeycombd exited before serving; stdout: %s; stderr: %s", stdout.String(), stderr.String())
		default:
		}
		if address := botListenerAddress(stdout.String()); address != "" && d.healthy() {
			return address
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("honeycombd did not serve on %s in %s; stdout: %s; stderr: %s", d.socket, botTestWait, stdout.String(), stderr.String())
		}
		time.Sleep(botTestPause)
	}
}

// healthy reports whether the daemon answers a health probe on its local socket.
func (d *botDaemon) healthy() bool {
	probe, err := client.NewLocalClient(client.LocalConfig{SocketPath: d.socket, Timeout: 2 * time.Second})
	if err != nil {
		return false
	}
	defer func() { _ = probe.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = probe.Health(ctx)
	return err == nil
}

// botListenerAddress reads the address of the paired-device listener out of the
// banner honeycombd prints once it serves.
func botListenerAddress(banner string) string {
	const marker = "serving an authenticated listener on "
	for _, line := range strings.Split(banner, "\n") {
		at := strings.Index(line, marker)
		if at < 0 {
			continue
		}
		return strings.TrimSpace(line[at+len(marker):])
	}
	return ""
}

// botMessage joins the lines of one message a test sends to a bot, so the last
// line is the directive the fake agent carries out.
func botMessage(lines ...string) string {
	return strings.Join(lines, "\n")
}

// --- the CLI, the SDK and the fake agent of one daemon -------------------

// hc runs the built hc binary against the socket of this daemon.
func (d *botDaemon) hc(args ...string) (string, string, int) {
	d.t.Helper()
	return runHC(d.t, d.hcBin, d.socket, args...)
}

// hcJSON runs one hc command that answers a JSON document and decodes it.
func (d *botDaemon) hcJSON(out any, args ...string) {
	d.t.Helper()
	stdout, stderr, code := d.hc(args...)
	if code != exitOK {
		d.t.Fatalf("hc %s exit = %d, want 0; stdout: %s; stderr: %s", strings.Join(args, " "), code, stdout, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), out); err != nil {
		d.t.Fatalf("decode the answer of hc %s: %v; stdout: %s", strings.Join(args, " "), err, stdout)
	}
}

// createBot creates one native bot that runs the fake agent of these tests and
// answers it.
func (d *botDaemon) createBot(t *testing.T, name, prompt string, extra ...string) client.BotInfo {
	t.Helper()
	args := append([]string{"bot", "create", name, "--system-prompt", prompt, "--agent", botTestAgentID}, extra...)
	args = append(args, "--json")
	var created client.BotInfo
	d.hcJSON(&created, args...)
	return created
}

// sendBot posts one message to a bot through the hc CLI.
func (d *botDaemon) sendBot(t *testing.T, botID, text string) {
	t.Helper()
	if _, stderr, code := d.hc("bot", "send", botID, text); code != exitOK {
		t.Fatalf("hc bot send %s exit = %d, want 0; stderr: %s", botID, code, stderr)
	}
}

// botList answers the bots of this computer over the local socket.
func (d *botDaemon) botList() []client.BotInfo {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	bots, err := d.local.BotList(ctx, client.BotListParams{})
	if err != nil {
		d.t.Fatalf("bot.list error = %v", err)
	}
	return bots
}

// sessions answers the sessions of this computer, bot sessions included.
func (d *botDaemon) sessions(params client.SessionListParams) []client.Session {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	sessions, err := d.local.SessionListWith(ctx, params)
	if err != nil {
		d.t.Fatalf("session.list error = %v", err)
	}
	return sessions
}

// sessionByID answers one session of this computer.
func (d *botDaemon) sessionByID(sessionID string) client.Session {
	d.t.Helper()
	for _, listed := range d.sessions(client.SessionListParams{IncludeBots: true}) {
		if listed.ID == sessionID {
			return listed
		}
	}
	d.t.Fatalf("session.list holds no session %q", sessionID)
	return client.Session{}
}

// transcript reads the transcript of one session over the local socket.
func (d *botDaemon) transcript(sessionID string) []client.SessionMessage {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	messages, err := d.local.SessionMessages(ctx, sessionID)
	if err != nil {
		d.t.Fatalf("read the transcript of %s: %v", sessionID, err)
	}
	return messages
}

// waitForTranscript polls the transcript of a session until want reports that it
// holds what the test waits for, and answers that transcript.
func (d *botDaemon) waitForTranscript(sessionID, what string, want func([]client.SessionMessage) bool) []client.SessionMessage {
	d.t.Helper()
	deadline := time.Now().Add(botTestWait)
	for {
		messages := d.transcript(sessionID)
		if want(messages) {
			return messages
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the transcript of %s held no %s in %s: %+v", sessionID, what, botTestWait, messages)
		}
		time.Sleep(botTestPause)
	}
}

// waitForAgentReply waits until the last message of a transcript is an answer of
// the agent that carries want, and answers it.
func (d *botDaemon) waitForAgentReply(sessionID, want string) client.SessionMessage {
	d.t.Helper()
	var reply client.SessionMessage
	d.waitForTranscript(sessionID, "answer of the agent that carries "+strconv.Quote(want), func(messages []client.SessionMessage) bool {
		if len(messages) == 0 {
			return false
		}
		last := messages[len(messages)-1]
		if last.Role != client.SessionRoleAgent || !strings.Contains(last.Text, want) {
			return false
		}
		reply = last
		return true
	})
	return reply
}

// agentPrompt is one line of the prompt log the fake ACP agent writes as it
// takes a turn: the process it runs in, the conversation it holds and the
// prompt it was handed.
type agentPrompt struct {
	PID     int
	Session string
	Prompt  string
}

// agentPrompts reads every prompt the fake agent of this daemon was handed.
func (d *botDaemon) agentPrompts() []agentPrompt {
	d.t.Helper()
	raw, err := os.ReadFile(d.agentLog)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		d.t.Fatalf("read the prompt log of the fake agent: %v", err)
	}
	out := make([]agentPrompt, 0, 8)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.SplitN(line, " ", 3)
		if len(fields) != 3 {
			d.t.Fatalf("the prompt log line = %q, want a pid, a session and a prompt", line)
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			d.t.Fatalf("the prompt log line = %q, want a pid first: %v", line, err)
		}
		prompt, err := strconv.Unquote(fields[2])
		if err != nil {
			d.t.Fatalf("the prompt log line = %q, want a quoted prompt last: %v", line, err)
		}
		out = append(out, agentPrompt{PID: pid, Session: fields[1], Prompt: prompt})
	}
	return out
}

// promptsSince answers the prompts the fake agent was handed after the first n.
func (d *botDaemon) promptsSince(n int) []agentPrompt {
	all := d.agentPrompts()
	if n >= len(all) {
		return nil
	}
	return all[n:]
}

// waitForAgentStopped waits until the agent process of one prompt log entry is
// gone.
func (d *botDaemon) waitForAgentStopped(pid int) {
	d.t.Helper()
	deadline := time.Now().Add(botTestWait)
	for {
		if agentProcessGone(pid) {
			return
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the agent process %d is still running after %s", pid, botTestWait)
		}
		time.Sleep(botTestPause)
	}
}

// agentProcessGone reports whether the agent process of one prompt log entry has
// stopped. A system without signal zero cannot be probed and is reported as
// stopped without the probe.
func agentProcessGone(pid int) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	err = process.Signal(syscall.Signal(0))
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}

// botEscalationOutcome is one escalation as the daemon answers it, with the two
// fields an approval adds: the plan it created and the session of the lead it
// handed that plan to.
type botEscalationOutcome struct {
	client.BotEscalation
	ProjectID     string `json:"projectId,omitempty"`
	PlanID        string `json:"planId,omitempty"`
	LeadSessionID string `json:"leadSessionId,omitempty"`
}

// escalationOutcome reads one escalation of a bot from the daemon.
func (d *botDaemon) escalationOutcome(botID, escalationID string) botEscalationOutcome {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	raw, err := d.local.Call(ctx, client.MethodBotEscalationList, client.BotEscalationListParams{BotID: botID})
	if err != nil {
		d.t.Fatalf("bot.escalation.list error = %v", err)
	}
	var outcomes []botEscalationOutcome
	if err := json.Unmarshal(raw, &outcomes); err != nil {
		d.t.Fatalf("decode the answer of bot.escalation.list: %v; body: %s", err, raw)
	}
	for _, outcome := range outcomes {
		if outcome.ID == escalationID {
			return outcome
		}
	}
	d.t.Fatalf("bot.escalation.list holds no escalation %q: %s", escalationID, raw)
	return botEscalationOutcome{}
}

// pairDevice mints a pairing code on the trusted local socket with hc pair and
// trades it for a device credential over the loopback listener, the way a phone
// does, and answers the client of the paired device.
func (d *botDaemon) pairDevice(name string) *client.RemoteClient {
	d.t.Helper()
	var answer pairingAnswer
	d.hcJSON(&answer, "pair", "--name", name, "--json")
	if answer.Code == "" {
		d.t.Fatal("hc pair minted no pairing code")
	}
	ctx, cancel := context.WithTimeout(context.Background(), botTestWait)
	defer cancel()
	pairing, err := client.Pair(ctx, client.PairConfig{
		BaseURL:               "http://" + d.address,
		Code:                  answer.Code,
		DeviceName:            name,
		AllowInsecureLoopback: true,
		Timeout:               botTestWait,
	})
	if err != nil {
		d.t.Fatalf("pair the device %s: %v", name, err)
	}
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               "http://" + d.address,
		Token:                 pairing.Token,
		AllowInsecureLoopback: true,
		Timeout:               botTestWait,
	})
	if err != nil {
		d.t.Fatalf("build the client of the paired device %s: %v", name, err)
	}
	d.t.Cleanup(func() { _ = remote.Close() })
	return remote
}
