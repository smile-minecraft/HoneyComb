package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/runtime"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// botOpenRuntime opens a HiveWork runtime over the data directory of a test
// daemon, so the escalation loop runs against a real engine without a socket.
func botOpenRuntime(t *testing.T, daemon *Daemon, dir string) *runtime.Runtime {
	t.Helper()
	ctx := testContext(t)
	brokerDir := filepath.Join(dir, brokerDirName)
	if err := os.MkdirAll(brokerDir, 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.MkdirAll(daemon.WorktreeRoot(), 0o750); err != nil {
		t.Fatalf("MkdirAll() of the worktree root error = %v", err)
	}
	rt, err := runtime.Open(ctx, runtime.Config{
		DBPath:     filepath.Join(dir, "hivework.db"),
		DataDir:    brokerDir,
		Now:        daemon.now,
		Firewall:   daemon.firewall,
		VirtualMCP: daemon.virtualMCP,
		Supervisor: runtime.SupervisorConfig{WorktreeRoot: daemon.WorktreeRoot()},
	})
	if err != nil {
		t.Fatalf("runtime.Open() error = %v", err)
	}
	daemon.rt = rt
	return rt
}

// botRegisterProject registers one project of a test computer, together with
// the domain it belongs to: HiveWork refuses a project of an unknown domain.
func botRegisterProject(t *testing.T, rt *runtime.Runtime, projectID, domainID string) {
	t.Helper()
	ctx := testContext(t)
	if _, err := rt.Engine().EnsureDomain(ctx, engine.EnsureDomainInput{
		DomainID: domainID, Slug: domainID, Name: displayName(domainID),
	}); err != nil {
		t.Fatalf("EnsureDomain(%q) error = %v", domainID, err)
	}
	root := t.TempDir()
	project, err := rt.Engine().RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: projectID, DomainID: domainID, Name: "Garden", RootPath: root, CommonDir: root,
	})
	if err != nil {
		t.Fatalf("RegisterProject() error = %v", err)
	}
	if project.ID != projectID {
		t.Fatalf("RegisterProject() = %q, want %q", project.ID, projectID)
	}
}

// TestBotEscalationApprovalCreatesThePlanAndWakesTheLead pins the L1 to L2 loop:
// a bot asks, a person approves, the daemon creates the HiveWork plan of the
// target project and hands it to the lead of that project as a message of the
// bot, and every shell is told about it.
func TestBotEscalationApprovalCreatesThePlanAndWakesTheLead(t *testing.T) {
	ctx := testContext(t)
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")

	created := botCreate(t, daemon, client.BotCreateParams{
		Name: "Gardener", Domain: "garden", SystemPrompt: "You tend the garden.",
	})
	raised, ok := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID:    created.ID,
		Title:    "Plant the tomatoes",
		Question: "May I plant the tomatoes in the south bed?",
		Context:  "the south bed is empty and the season is right",
		Options:  []string{"approve", "reject"},
	}).(botEscalationAnswer)
	if !ok {
		t.Fatalf("bot.escalate answered %T, want an escalation", raised)
	}
	if raised.ID == "" || raised.Status != client.BotEscalationPending {
		t.Fatalf("bot.escalate = %+v, want a pending escalation with an id", raised)
	}
	if raised.SessionID != created.SessionID {
		t.Errorf("escalation session = %q, want the session of the bot %q", raised.SessionID, created.SessionID)
	}

	// The bot reports that it waits for a person while the request is open.
	waiting := botInvoke(t, daemon.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if waiting.Status != client.BotStatusAwaitingDecision {
		t.Errorf("Status while an escalation is open = %q, want %q", waiting.Status, client.BotStatusAwaitingDecision)
	}
	listed := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{BotID: created.ID}).([]botEscalationAnswer)
	if len(listed) != 1 || listed[0].ID != raised.ID {
		t.Fatalf("bot.escalation.list = %+v, want the one escalation that was raised", listed)
	}

	decided := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationApprove, Note: "the south bed is free",
	}).(botEscalationAnswer)
	if decided.Status != client.BotEscalationApproved || decided.Decision != client.BotEscalationApprove {
		t.Fatalf("bot.escalation.decide = %+v, want an approved escalation", decided)
	}
	if decided.Note != "the south bed is free" || decided.DecidedAt == nil {
		t.Errorf("the answer of the person = %q at %v, want the note and the time kept", decided.Note, decided.DecidedAt)
	}
	if decided.PlanID == "" || decided.LeadSessionID == "" {
		t.Fatalf("an approved escalation = %+v, want the plan and the session of the lead", decided)
	}

	// The plan of the target project exists in HiveWork.
	detail, err := rt.Engine().GetWork(ctx, decided.PlanID)
	if err != nil {
		t.Fatalf("GetWork(%q) error = %v, want the plan of the approval", decided.PlanID, err)
	}
	if detail.Work.ProjectID != "proj-1" || detail.Work.Kind != escalationPlanKind {
		t.Errorf("plan = %+v, want a %q of project %q", detail.Work, escalationPlanKind, "proj-1")
	}
	if detail.Work.Title != "Plant the tomatoes" || detail.Work.Objective != "May I plant the tomatoes in the south bed?" {
		t.Errorf("plan = %+v, want the title and the question of the escalation", detail.Work)
	}
	if detail.Work.CreatedBy != botActor(created.ID) {
		t.Errorf("plan actor = %q, want %q", detail.Work.CreatedBy, botActor(created.ID))
	}

	// The lead of the project was woken by a message of the bot that named the
	// plan a person approved.
	lead, ok := daemon.sessions.Find(decided.LeadSessionID)
	if !ok {
		t.Fatalf("the session %q of the lead was not stored", decided.LeadSessionID)
	}
	if lead.Session.ProjectID != "proj-1" || lead.Session.IsBot() {
		t.Errorf("lead session = %+v, want a session of project %q that is no bot", lead.Session, "proj-1")
	}
	messages, err := daemon.sessions.Messages(decided.LeadSessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("transcript of the lead = %+v, want the handoff of the bot", messages)
	}
	if messages[0].Role != client.SessionRoleBot || messages[0].Author != "Gardener" {
		t.Errorf("handoff = %+v, want a message of the bot named Gardener", messages[0])
	}
	if !strings.Contains(messages[0].Text, decided.PlanID) {
		t.Errorf("handoff text = %q, want it to name the plan %q", messages[0].Text, decided.PlanID)
	}

	// The bot stops waiting and every shell was told what happened.
	idle := botInvoke(t, daemon.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if idle.Status != client.BotStatusIdle {
		t.Errorf("Status after the answer = %q, want %q", idle.Status, client.BotStatusIdle)
	}
	types := botEventTypes(t, daemon, 0)
	botWantEvent(t, types, client.EventBotEscalationCreated)
	botWantEvent(t, types, client.EventBotEscalationDecided)
	botWantEvent(t, types, client.EventBotUpdated)
}

// TestBotEscalationRejectClosesTheRequestWithoutAPlan proves a rejection closes
// nothing but the request: no plan of any project is created and the lead of the
// project is not woken.
func TestBotEscalationRejectClosesTheRequestWithoutAPlan(t *testing.T) {
	ctx := testContext(t)
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})
	raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant the tomatoes?",
	}).(botEscalationAnswer)

	decided := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationReject, Note: "not this season",
	}).(botEscalationAnswer)
	if decided.Status != client.BotEscalationRejected || decided.PlanID != "" || decided.LeadSessionID != "" {
		t.Fatalf("a rejected escalation = %+v, want no plan and no session", decided)
	}
	works, err := rt.Engine().ListWork(ctx, engine.ListWorkInput{ProjectID: "proj-1"})
	if err != nil {
		t.Fatalf("ListWork() error = %v", err)
	}
	if len(works) != 0 {
		t.Errorf("work items of the project = %+v, want none for a rejected escalation", works)
	}
	if sessions := daemon.sessions.List("proj-1"); len(sessions) != 0 {
		t.Errorf("sessions of the project = %+v, want none for a rejected escalation", sessions)
	}
	botWantEvent(t, botEventTypes(t, daemon, 0), client.EventBotEscalationDecided)
}

// TestBotEscalationDecideRefusesASecondAnswerAndAnUnknownDecision pins the
// refusals of bot.escalation.decide: a person answers a request once, and only
// with a decision this daemon knows.
func TestBotEscalationDecideRefusesASecondAnswerAndAnUnknownDecision(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})
	raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant the tomatoes?",
	}).(botEscalationAnswer)

	unknown := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: "maybe",
	})
	if botRPCCode(t, unknown) != codeInvalidParams {
		t.Errorf("an unknown decision error = %v, want an invalid-params", unknown)
	}
	missing := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: "esc-not-there", Decision: client.BotEscalationReject,
	})
	if botRPCCode(t, missing) != codeNotFound {
		t.Errorf("an unknown escalation error = %v, want a not-found", missing)
	}

	botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationReject,
	})
	second := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationApprove,
	})
	if botRPCCode(t, second) != codeRefused {
		t.Errorf("a second answer error = %v, want a refusal", second)
	}
	kept := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{}).([]botEscalationAnswer)
	if len(kept) != 1 || kept[0].Status != client.BotEscalationRejected {
		t.Fatalf("bot.escalation.list = %+v, want the first answer kept", kept)
	}
}

// TestBotEscalationApproveWithoutATargetProjectIsRefused proves the daemon never
// guesses where a plan belongs: an approval of an escalation whose project can
// not be named is refused, and the request keeps waiting for a person.
func TestBotEscalationApproveWithoutATargetProjectIsRefused(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")
	botRegisterProject(t, rt, "proj-2", "garden")
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})
	raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant the tomatoes?",
	}).(botEscalationAnswer)

	refused := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationApprove,
	})
	if botRPCCode(t, refused) != codeInvalidParams {
		t.Errorf("an approval without a target project error = %v, want an invalid-params", refused)
	}
	kept := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{}).([]botEscalationAnswer)
	if len(kept) != 1 || kept[0].Status != client.BotEscalationPending {
		t.Fatalf("bot.escalation.list = %+v, want the request still waiting", kept)
	}
	works, err := rt.Engine().ListWork(testContext(t), engine.ListWorkInput{})
	if err != nil {
		t.Fatalf("ListWork() error = %v", err)
	}
	if len(works) != 0 {
		t.Errorf("work items = %+v, want none for a refused approval", works)
	}
}

// TestBotEscalationFromThePlanToolNamesTheProject pins the other way a bot asks:
// through the plan tool of the capability broker, which names the project. The
// tool creates no work item; a person approving the escalation creates the plan.
func TestBotEscalationFromThePlanToolNamesTheProject(t *testing.T) {
	ctx := testContext(t)
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})

	backend := botToolBackend{d: daemon}
	projects, err := backend.ListProjects(ctx, "garden")
	if err != nil {
		t.Fatalf("ListProjects() error = %v", err)
	}
	if len(projects) != 1 || projects[0].ProjectID != "proj-1" {
		t.Fatalf("ListProjects() = %+v, want the project of the domain", projects)
	}
	if other, err := backend.ListProjects(ctx, "life"); err != nil || len(other) != 0 {
		t.Fatalf("ListProjects() of another domain = %+v (%v), want none", other, err)
	}
	summary, err := backend.ProjectSummary(ctx, "proj-1")
	if err != nil {
		t.Fatalf("ProjectSummary() error = %v", err)
	}
	if summary.ProjectID != "proj-1" || summary.DomainID != "garden" || summary.OpenWork != 0 {
		t.Errorf("ProjectSummary() = %+v, want the project with no open work", summary)
	}

	draft, err := backend.CreatePlanDraft(ctx, capbroker.BotPlanDraft{
		ProjectID:   "proj-1",
		Title:       "Plant the tomatoes",
		Rationale:   "the south bed is empty",
		Steps:       []string{"dig the bed", "sow the seed"},
		RequestedBy: botActor(created.ID),
	})
	if err != nil {
		t.Fatalf("CreatePlanDraft() error = %v", err)
	}
	if draft.DraftID == "" || draft.Status != capbroker.BotPlanDraftPendingHuman {
		t.Fatalf("CreatePlanDraft() = %+v, want a draft waiting for a person", draft)
	}
	if works, err := rt.Engine().ListWork(ctx, engine.ListWorkInput{}); err != nil || len(works) != 0 {
		t.Fatalf("work items after a draft = %+v (%v), want none before a person approves", works, err)
	}

	decided := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: draft.DraftID, Decision: client.BotEscalationApprove,
	}).(botEscalationAnswer)
	if decided.PlanID == "" || decided.ProjectID != "proj-1" {
		t.Fatalf("the approval = %+v, want the plan of project %q", decided, "proj-1")
	}
	detail, err := rt.Engine().GetWork(ctx, decided.PlanID)
	if err != nil {
		t.Fatalf("GetWork() error = %v", err)
	}
	if detail.Work.ProjectID != "proj-1" || detail.Work.Title != "Plant the tomatoes" {
		t.Errorf("plan = %+v, want the draft the bot raised in project %q", detail.Work, "proj-1")
	}
}

// TestBotEscalateRefusesAForeignSessionAndAnUnknownBot pins what bot.escalate
// refuses: a request names a bot of this computer, and a session it names is the
// session of that bot.
func TestBotEscalateRefusesAForeignSessionAndAnUnknownBot(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})

	missing := botInvokeErr(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: "bot-not-there", Title: "Plant the tomatoes",
	})
	if botRPCCode(t, missing) != codeNotFound {
		t.Errorf("bot.escalate of an unknown bot error = %v, want a not-found", missing)
	}
	foreign := botInvokeErr(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, SessionID: "session-9", Title: "Plant the tomatoes",
	})
	if botRPCCode(t, foreign) != codeInvalidParams {
		t.Errorf("bot.escalate of a foreign session error = %v, want an invalid-params", foreign)
	}
	empty := botInvokeErr(t, daemon.handleBotEscalate, client.BotEscalateParams{BotID: created.ID})
	if botRPCCode(t, empty) != codeInvalidParams {
		t.Errorf("bot.escalate without a title or a question error = %v, want an invalid-params", empty)
	}
	if list := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{}).([]botEscalationAnswer); len(list) != 0 {
		t.Errorf("bot.escalation.list after refused requests = %+v, want none", list)
	}
}

// TestBotEscalationsAreDurableAcrossARestart proves the escalations a person
// still has to answer survive a restart of the daemon, and that the daemon seeds
// none of its own.
func TestBotEscalationsAreDurableAcrossARestart(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if list := botInvoke(t, first.handleBotEscalationList, client.BotEscalationListParams{}).([]botEscalationAnswer); len(list) != 0 {
		t.Fatalf("bot.escalation.list of a fresh data directory = %+v, want none", list)
	}
	created := botCreate(t, first, client.BotCreateParams{Name: "Gardener"})
	raised := botInvoke(t, first.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant the tomatoes?",
	}).(botEscalationAnswer)
	if err := first.Close(testContext(t)); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	second, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() of the same data directory error = %v", err)
	}
	cleanupDaemon(t, second)
	list := botInvoke(t, second.handleBotEscalationList, client.BotEscalationListParams{BotID: created.ID}).([]botEscalationAnswer)
	if len(list) != 1 || list[0].ID != raised.ID || list[0].Status != client.BotEscalationPending {
		t.Fatalf("bot.escalation.list after a restart = %+v, want the request still waiting", list)
	}
	waiting := botInvoke(t, second.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if waiting.Status != client.BotStatusAwaitingDecision {
		t.Errorf("Status after a restart = %q, want %q", waiting.Status, client.BotStatusAwaitingDecision)
	}
}

// TestBotDeleteClosesPendingEscalationsAndDecideRejectsBadNotes verifies that
// deleting a bot rejects its pending escalations so no orphaned pending item
// lingers, and that invalid UTF-8 / oversized decision notes are refused.
func TestBotDeleteClosesPendingEscalationsAndDecideRejectsBadNotes(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})
	raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant?",
	}).(botEscalationAnswer)

	if _, _, err := daemon.botEscalations.decide(raised.ID, client.BotEscalationReject, string([]byte{0xff, 0xfe})); !errors.Is(err, errEscalationInvalid) {
		t.Errorf("bad UTF-8 note store error = %v, want errEscalationInvalid", err)
	}
	oversized := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationReject, Note: strings.Repeat("a", maxEscalationTextBytes+1),
	})
	if botRPCCode(t, oversized) != codeInvalidParams {
		t.Errorf("oversized note error = %v, want invalid-params", oversized)
	}

	botInvoke(t, daemon.handleBotDelete, map[string]string{"id": created.ID})
	list := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{BotID: created.ID}).([]botEscalationAnswer)
	if len(list) != 1 || list[0].Status != client.BotEscalationRejected {
		t.Fatalf("escalations after bot.delete = %+v, want 1 rejected escalation", list)
	}
}
