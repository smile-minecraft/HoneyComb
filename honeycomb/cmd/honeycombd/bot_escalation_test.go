package main

import (
	"errors"
	"fmt"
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
	if _, err := rt.Engine().EnsureDomain(testContext(t), engine.EnsureDomainInput{
		DomainID: domainID, Slug: domainID, Name: displayName(domainID),
	}); err != nil {
		t.Fatalf("EnsureDomain(%q) error = %v", domainID, err)
	}
	root := t.TempDir()
	project, err := rt.Engine().RegisterProject(testContext(t), engine.RegisterProjectInput{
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

	// The plan of the target project exists in HiveWork. The read is bounded on
	// its own: the requests of the person before it run on a loaded machine for
	// longer than one call may take, and a plan that was written is read here.
	detail, err := rt.Engine().GetWork(testContext(t), decided.PlanID)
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
	works, err := rt.Engine().ListWork(testContext(t), engine.ListWorkInput{ProjectID: "proj-1"})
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
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})

	backend := botToolBackend{d: daemon}
	projects, err := backend.ListProjects(testContext(t), "garden")
	if err != nil {
		t.Fatalf("ListProjects() error = %v", err)
	}
	if len(projects) != 1 || projects[0].ProjectID != "proj-1" {
		t.Fatalf("ListProjects() = %+v, want the project of the domain", projects)
	}
	if other, err := backend.ListProjects(testContext(t), "life"); err != nil || len(other) != 0 {
		t.Fatalf("ListProjects() of another domain = %+v (%v), want none", other, err)
	}
	summary, err := backend.ProjectSummary(testContext(t), "proj-1")
	if err != nil {
		t.Fatalf("ProjectSummary() error = %v", err)
	}
	if summary.ProjectID != "proj-1" || summary.DomainID != "garden" || summary.OpenWork != 0 {
		t.Errorf("ProjectSummary() = %+v, want the project with no open work", summary)
	}

	draft, err := backend.CreatePlanDraft(testContext(t), capbroker.BotPlanDraft{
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
	if works, err := rt.Engine().ListWork(testContext(t), engine.ListWorkInput{}); err != nil || len(works) != 0 {
		t.Fatalf("work items after a draft = %+v (%v), want none before a person approves", works, err)
	}

	decided := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: draft.DraftID, Decision: client.BotEscalationApprove,
	}).(botEscalationAnswer)
	if decided.PlanID == "" || decided.ProjectID != "proj-1" {
		t.Fatalf("the approval = %+v, want the plan of project %q", decided, "proj-1")
	}
	detail, err := rt.Engine().GetWork(testContext(t), decided.PlanID)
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
// TestBotEscalationPendingRequestsAreBoundedPerBot pins the bound on the requests
// one bot may leave waiting: a request a person still has to answer is never
// trimmed from the list, so the list of open requests of one bot is bounded when
// they are raised instead.
func TestBotEscalationPendingRequestsAreBoundedPerBot(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})
	for i := 0; i < maxPendingEscalationsPerBot; i++ {
		raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
			BotID: created.ID, Title: fmt.Sprintf("Water the bed %d", i), Question: "May I water it?",
		}).(botEscalationAnswer)
		if raised.Status != client.BotEscalationPending {
			t.Fatalf("escalation %d = %+v, want a pending escalation", i, raised)
		}
	}
	overflow := botInvokeErr(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Water one bed too many", Question: "May I water it?",
	})
	if botRPCCode(t, overflow) != codeRefused {
		t.Fatalf("the request over the bound error = %v, want a refusal", overflow)
	}
	if !strings.Contains(overflow.Error(), "waiting for a person") {
		t.Fatalf("the request over the bound error = %v, want it to name the open requests", overflow)
	}
	listed := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{BotID: created.ID}).([]botEscalationAnswer)
	if len(listed) != maxPendingEscalationsPerBot {
		t.Fatalf("open escalations = %d, want %d", len(listed), maxPendingEscalationsPerBot)
	}
	// A person who answers one of them makes room for the next request.
	botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: listed[0].ID, Decision: client.BotEscalationReject, Note: "not today",
	})
	if raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Water the bed again", Question: "May I water it?",
	}).(botEscalationAnswer); raised.Status != client.BotEscalationPending {
		t.Fatalf("the request after an answer = %+v, want a pending escalation", raised)
	}
}

// TestBotEscalationApprovalFinishesALinkThatWasNeverWritten pins the recovery of
// an approval whose plan and lead session never reached the store: answering the
// same request again finishes the link instead of refusing it and losing the
// plan the person approved.
func TestBotEscalationApprovalFinishesALinkThatWasNeverWritten(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	rt := botOpenRuntime(t, daemon, dir)
	botRegisterProject(t, rt, "proj-1", "garden")
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})
	raised := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, ProjectID: "proj-1", Title: "Plant the tomatoes", Question: "May I plant?",
	}).(botEscalationAnswer)
	approved := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationApprove, Note: "the south bed is free",
	}).(botEscalationAnswer)
	if approved.PlanID == "" || approved.LeadSessionID == "" {
		t.Fatalf("an approved escalation = %+v, want the plan and the lead session", approved)
	}

	// The link to the plan is lost, as it is when the daemon can not write the
	// outcome of a decision it already made.
	daemon.botEscalations.mu.Lock()
	for i := range daemon.botEscalations.state.Escalations {
		if daemon.botEscalations.state.Escalations[i].ID == raised.ID {
			daemon.botEscalations.state.Escalations[i].PlanID = ""
			daemon.botEscalations.state.Escalations[i].LeadSessionID = ""
		}
	}
	daemon.botEscalations.mu.Unlock()

	linked := botInvoke(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationApprove,
	}).(botEscalationAnswer)
	if linked.PlanID != approved.PlanID || linked.LeadSessionID != approved.LeadSessionID {
		t.Fatalf("the escalation after the second answer = %+v, want plan %q and lead %q",
			linked, approved.PlanID, approved.LeadSessionID)
	}
	if _, err := rt.Engine().GetWork(testContext(t), linked.PlanID); err != nil {
		t.Fatalf("GetWork(%q) error = %v, want the plan the person approved", linked.PlanID, err)
	}
	// A decision on an escalation that is already answered with its link stays a
	// refusal.
	if err := botInvokeErr(t, daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationReject,
	}); botRPCCode(t, err) != codeRefused {
		t.Errorf("a second decision error = %v, want a refusal", err)
	}
}

// TestBotDeleteAnnouncesADeletionWhoseEscalationsCouldNotBeClosed pins what a
// delete reports when the escalation store can not be written: the bot left the
// list, so the removal is still announced, and the store that kept its requests
// open is named instead of the answer staying silent.
func TestBotDeleteAnnouncesADeletionWhoseEscalationsCouldNotBeClosed(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})
	botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant?",
	})
	blocked := filepath.Join(dir, "blocked-escalations")
	if err := os.WriteFile(blocked, []byte("in the way"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	original := daemon.botEscalations.path
	daemon.botEscalations.path = filepath.Join(blocked, botEscalationsFileName)
	t.Cleanup(func() { daemon.botEscalations.path = original })

	before := int64(len(botEventTypes(t, daemon, 0)))
	botInvoke(t, daemon.handleBotDelete, map[string]string{"id": created.ID})

	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Fatalf("bot.list = %+v, want the bot gone", bots)
	}
	botWantEvent(t, botEventTypes(t, daemon, 0)[before:], client.EventBotDeleted)
	if !daemon.botEscalations.hasPending(created.ID) {
		t.Fatal("the escalation was closed although the store could not be written, want the rollback kept")
	}
}

// TestEscalationEngineFailureIsReportedAsInternal pins the classification of a
// failure behind an escalation: a request the HiveWork engine refuses stays an
// invalid-params answer, while a failure inside the engine is an internal error
// and never a mistake the caller made.
func TestEscalationEngineFailureIsReportedAsInternal(t *testing.T) {
	if code := botRPCCode(t, engineRefusalError(errors.New("INVALID_ARGUMENT: title is required"))); code != codeInvalidParams {
		t.Errorf("a refusal of the engine = %d, want invalid-params", code)
	}
	if code := botRPCCode(t, engineRefusalError(errors.New("NOT_FOUND: no such project"))); code != codeInvalidParams {
		t.Errorf("a project the engine does not know = %d, want invalid-params", code)
	}
	if code := botRPCCode(t, engineRefusalError(errors.New("database is locked"))); code != codeInternalError {
		t.Errorf("a failure inside the engine = %d, want an internal error", code)
	}
}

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
