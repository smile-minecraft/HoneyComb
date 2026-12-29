package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeBotBackend is an in-process BotToolBackend. It records every call so a
// test can assert what the broker asked for and, just as importantly, that a
// refused call never reached the backend.
type fakeBotBackend struct {
	mu           sync.Mutex
	projects     []BotProject
	summaries    map[string]BotProjectSummary
	draftStatus  string
	ignoreDomain bool
	listDomains  []string
	calls        []string
	drafts       []BotPlanDraft
	listErr      error
	summaryErr   error
	draftErr     error
	seq          int
}

func newFakeBotBackend() *fakeBotBackend {
	return &fakeBotBackend{
		projects: []BotProject{
			{ProjectID: "alpha", DomainID: "work", Name: "Alpha", Summary: "first project"},
			{ProjectID: "beta", DomainID: "work", Name: "Beta", Summary: "second project"},
			{ProjectID: "gamma", DomainID: "study", Name: "Gamma", Summary: "other domain"},
		},
		summaries: map[string]BotProjectSummary{
			"alpha": {ProjectID: "alpha", DomainID: "work", Name: "Alpha", OpenWork: 3, ActiveWork: 1, ReviewWork: 2},
			"beta":  {ProjectID: "beta", DomainID: "work", Name: "Beta", OpenWork: 1},
			"gamma": {ProjectID: "gamma", DomainID: "study", Name: "Gamma", OpenWork: 5},
		},
	}
}

func (f *fakeBotBackend) ListProjects(_ context.Context, domainID string) ([]BotProject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "ListProjects")
	f.listDomains = append(f.listDomains, domainID)
	if f.listErr != nil {
		return nil, f.listErr
	}
	if domainID == "" || f.ignoreDomain {
		return append([]BotProject(nil), f.projects...), nil
	}
	out := make([]BotProject, 0, len(f.projects))
	for _, project := range f.projects {
		if project.DomainID == domainID {
			out = append(out, project)
		}
	}
	return out, nil
}

func (f *fakeBotBackend) ProjectSummary(_ context.Context, projectID string) (BotProjectSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "ProjectSummary")
	if f.summaryErr != nil {
		return BotProjectSummary{}, f.summaryErr
	}
	summary, ok := f.summaries[projectID]
	if !ok {
		return BotProjectSummary{}, fmt.Errorf("unknown project %q", projectID)
	}
	return summary, nil
}

func (f *fakeBotBackend) CreatePlanDraft(_ context.Context, draft BotPlanDraft) (BotPlanDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "CreatePlanDraft")
	if f.draftErr != nil {
		return BotPlanDraft{}, f.draftErr
	}
	f.seq++
	draft.DraftID = fmt.Sprintf("draft-%d", f.seq)
	if f.draftStatus != "" {
		draft.Status = f.draftStatus
	}
	f.drafts = append(f.drafts, draft)
	return draft, nil
}

func (f *fakeBotBackend) recordedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeBotBackend) recordedDomains() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.listDomains...)
}

func (f *fakeBotBackend) recordedDrafts() []BotPlanDraft {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]BotPlanDraft(nil), f.drafts...)
}

// newBotFirewall builds a firewall with the bot tools registered over backend.
func newBotFirewall(t *testing.T, backend BotToolBackend) *Firewall {
	t.Helper()
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if err := RegisterBotTools(fw, backend); err != nil {
		t.Fatalf("RegisterBotTools: %v", err)
	}
	return fw
}

// exposedNames lists the tool names one session sees.
func exposedNames(t *testing.T, fw *Firewall, sess SessionContext) []string {
	t.Helper()
	tools, err := fw.ListTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// requireBotPolicyDenial asserts that err is a policy denial naming tool and role.
func requireBotPolicyDenial(t *testing.T, err error, tool, role string) {
	t.Helper()
	var policyErr *PolicyError
	if !errors.As(err, &policyErr) {
		t.Fatalf("err = %v, want a *PolicyError", err)
	}
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("err = %v, want it to wrap ErrPolicyDenied", err)
	}
	if policyErr.Tool != tool {
		t.Errorf("policy error tool = %q, want %q", policyErr.Tool, tool)
	}
	if policyErr.Server != BuiltinServer {
		t.Errorf("policy error server = %q, want %q", policyErr.Server, BuiltinServer)
	}
	if policyErr.Role != role {
		t.Errorf("policy error role = %q, want %q", policyErr.Role, role)
	}
	if strings.TrimSpace(policyErr.Reason) == "" {
		t.Error("policy error carries no reason")
	}
}

// decodeBotResult decodes the JSON payload of one bot tool result.
func decodeBotResult(t *testing.T, result ToolResult, out any) {
	t.Helper()
	if result.IsError {
		t.Fatalf("result = %+v, want success", result)
	}
	if len(result.Content) != 1 {
		t.Fatalf("content = %+v, want one text block", result.Content)
	}
	if err := json.Unmarshal([]byte(result.Content[0].Text), out); err != nil {
		t.Fatalf("decode result %q: %v", result.Content[0].Text, err)
	}
}

func TestRegisterBotToolsRequiresFirewallAndBackend(t *testing.T) {
	t.Parallel()
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if err := RegisterBotTools(nil, newFakeBotBackend()); err == nil {
		t.Fatal("RegisterBotTools(nil firewall) = nil, want an error")
	}
	if err := RegisterBotTools(fw, nil); err == nil {
		t.Fatal("RegisterBotTools(nil backend) = nil, want an error")
	}
	if err := RegisterBotTools(fw, newFakeBotBackend()); err != nil {
		t.Fatalf("RegisterBotTools: %v", err)
	}
}

// A bot session reaches the three tools whether or not it carries a domain
// binding, and the write surface stays out of its catalog either way.
func TestBotToolsExposedForZeroDomainAndScopedSessions(t *testing.T) {
	t.Parallel()
	fw := newBotFirewall(t, newFakeBotBackend())
	cases := []struct {
		name string
		sess SessionContext
	}{
		{name: "zero domain", sess: SessionContext{Actor: "bot-agent", Role: protocol.RunRoleBot}},
		{name: "domain scoped", sess: SessionContext{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issued := mustIssue(t, fw, tc.sess)
			names := exposedNames(t, fw, issued)
			for _, want := range []string{BotToolListProjects, BotToolProjectSummary, BotToolEscalatePlan} {
				if !containsName(names, want) {
					t.Fatalf("catalog = %v, want %q", names, want)
				}
			}
			for _, writeTool := range []string{"hivework_work_update", "hivework_work_complete", "hivework_evidence_add"} {
				if containsName(names, writeTool) {
					t.Fatalf("catalog = %v, must not carry the write tool %q", names, writeTool)
				}
			}
		})
	}
}

// The zero-domain default lists every project, and no argument an agent sends
// can change the scope the broker resolves from the session.
func TestBotListProjectsZeroDomainListsEveryProject(t *testing.T) {
	t.Parallel()
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	bot := mustIssue(t, fw, SessionContext{Actor: "bot-agent", Role: protocol.RunRoleBot})

	result, err := fw.CallTool(context.Background(), bot, BotToolListProjects, map[string]any{
		"domainId":  "study",
		"botId":     "bot-someone-else",
		"projectId": "alpha",
		"actor":     "forged-actor",
	})
	if err != nil {
		t.Fatalf("CallTool(list_projects): %v", err)
	}
	var listing botProjectList
	decodeBotResult(t, result, &listing)
	if listing.Scope != BotProjectScopeAll {
		t.Errorf("scope = %q, want %q", listing.Scope, BotProjectScopeAll)
	}
	if listing.DomainID != "" {
		t.Errorf("domainId = %q, want an empty zero-domain value", listing.DomainID)
	}
	if listing.Total != 3 || len(listing.Projects) != 3 {
		t.Fatalf("listing = %+v, want all three projects", listing)
	}
	wantIDs := []string{"alpha", "beta", "gamma"}
	for i, want := range wantIDs {
		if listing.Projects[i].ProjectID != want {
			t.Errorf("projects[%d] = %q, want %q", i, listing.Projects[i].ProjectID, want)
		}
	}
	if domains := backend.recordedDomains(); len(domains) != 1 || domains[0] != "" {
		t.Fatalf("backend received domains %v, want one empty zero-domain request", domains)
	}
}

// A domain-bound bot lists only its own domain, a forged domainId is ignored,
// and a backend that ignores the domain it was handed still cannot leak.
func TestBotListProjectsDomainScopedFiltersAndIgnoresForgery(t *testing.T) {
	t.Parallel()
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	bot := mustIssue(t, fw, SessionContext{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot})

	result, err := fw.CallTool(context.Background(), bot, BotToolListProjects, map[string]any{
		"domainId": "study",
		"botId":    "bot-other",
	})
	if err != nil {
		t.Fatalf("CallTool(list_projects): %v", err)
	}
	var listing botProjectList
	decodeBotResult(t, result, &listing)
	if listing.Scope != BotProjectScopeDomain || listing.DomainID != "work" {
		t.Fatalf("listing scope = %q domain = %q, want the session domain", listing.Scope, listing.DomainID)
	}
	if listing.Total != 2 {
		t.Fatalf("total = %d, want 2: %+v", listing.Total, listing.Projects)
	}
	for _, project := range listing.Projects {
		if project.DomainID != "work" {
			t.Errorf("project %+v leaked from another domain", project)
		}
	}
	if domains := backend.recordedDomains(); len(domains) != 1 || domains[0] != "work" {
		t.Fatalf("backend received domains %v, want the session domain", domains)
	}

	// A backend that hands back every project regardless of the domain it was
	// given is filtered again by the broker.
	leaky := newFakeBotBackend()
	leaky.ignoreDomain = true
	leakyFW := newBotFirewall(t, leaky)
	leakyBot := mustIssue(t, leakyFW, SessionContext{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot})
	leakyResult, err := leakyFW.CallTool(context.Background(), leakyBot, BotToolListProjects, nil)
	if err != nil {
		t.Fatalf("CallTool(list_projects) over leaky backend: %v", err)
	}
	var leakyListing botProjectList
	decodeBotResult(t, leakyResult, &leakyListing)
	if leakyListing.Total != 2 {
		t.Fatalf("total = %d, want the two in-domain projects: %+v", leakyListing.Total, leakyListing.Projects)
	}
	for _, project := range leakyListing.Projects {
		if project.DomainID != "work" {
			t.Errorf("project %+v leaked past the broker filter", project)
		}
	}
}

func TestBotProjectSummaryEnforcesSessionScope(t *testing.T) {
	t.Parallel()
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	ctx := context.Background()

	zeroBot := mustIssue(t, fw, SessionContext{Actor: "bot-agent", Role: protocol.RunRoleBot})
	result, err := fw.CallTool(ctx, zeroBot, BotToolProjectSummary, map[string]any{"projectId": "gamma"})
	if err != nil {
		t.Fatalf("zero-domain summary: %v", err)
	}
	var summary BotProjectSummary
	decodeBotResult(t, result, &summary)
	if summary.ProjectID != "gamma" || summary.DomainID != "study" || summary.OpenWork != 5 {
		t.Fatalf("summary = %+v, want the gamma record", summary)
	}

	scopedBot := mustIssue(t, fw, SessionContext{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot})
	result, err = fw.CallTool(ctx, scopedBot, BotToolProjectSummary, map[string]any{"projectId": "alpha"})
	if err != nil {
		t.Fatalf("in-domain summary: %v", err)
	}
	var inDomain BotProjectSummary
	decodeBotResult(t, result, &inDomain)
	if inDomain.ProjectID != "alpha" || inDomain.ReviewWork != 2 {
		t.Fatalf("summary = %+v, want the alpha record", inDomain)
	}

	// Another domain is refused, and a forged domainId argument does not move
	// the session into it.
	for _, args := range []map[string]any{
		{"projectId": "gamma"},
		{"projectId": "gamma", "domainId": "study", "botId": "bot-other"},
	} {
		_, err := fw.CallTool(ctx, scopedBot, BotToolProjectSummary, args)
		requireBotPolicyDenial(t, err, BotToolProjectSummary, protocol.RunRoleBot)
	}

	// A session bound to a project may not read another project.
	boundBot := mustIssue(t, fw, SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "bot-agent", Role: protocol.RunRoleBot})
	_, err = fw.CallTool(ctx, boundBot, BotToolProjectSummary, map[string]any{"projectId": "beta"})
	requireBotPolicyDenial(t, err, BotToolProjectSummary, protocol.RunRoleBot)

	// A host that reports no domain cannot be read by a domain-bound session.
	backend.summaries["beta"] = BotProjectSummary{ProjectID: "beta", Name: "Beta"}
	_, err = fw.CallTool(ctx, scopedBot, BotToolProjectSummary, map[string]any{"projectId": "beta"})
	requireBotPolicyDenial(t, err, BotToolProjectSummary, protocol.RunRoleBot)
}

// Every role other than the bot role is refused an escalation, and a refusal
// never reaches the backend.
func TestBotEscalatePlanRefusesNonBotRoles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		sess SessionContext
	}{
		{name: "lead", sess: SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "lead-agent", Role: protocol.RunRoleLead}},
		{name: "worker", sess: SessionContext{DomainID: "work", ProjectID: "alpha", WorkID: "task-1", Actor: "worker-agent", Role: protocol.RunRoleWorker}},
		{name: "reviewer", sess: SessionContext{DomainID: "work", ProjectID: "alpha", WorkID: "task-1", Actor: "reviewer-agent", Role: protocol.RunRoleReviewer}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newFakeBotBackend()
			fw := newBotFirewall(t, backend)
			issued := mustIssue(t, fw, tc.sess)
			_, err := fw.CallTool(context.Background(), issued, BotToolEscalatePlan, map[string]any{
				"projectId": "alpha",
				"title":     "plan from a non-bot role",
				"rationale": "should never be drafted",
			})
			requireBotPolicyDenial(t, err, BotToolEscalatePlan, tc.sess.Role)
			if drafts := backend.recordedDrafts(); len(drafts) != 0 {
				t.Fatalf("drafts = %+v, want none", drafts)
			}
			for _, call := range backend.recordedCalls() {
				if call == "CreatePlanDraft" {
					t.Fatal("the backend was asked to draft a plan for a non-bot role")
				}
			}
		})
	}
}

// A bot escalation always produces a draft pending human confirmation. No
// argument and no backend answer can approve, schedule or dispatch it.
func TestBotEscalatePlanDraftsPendingHumanConfirmation(t *testing.T) {
	t.Parallel()
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	bot := mustIssue(t, fw, SessionContext{Actor: "bot-agent", Role: protocol.RunRoleBot})

	result, err := fw.CallTool(context.Background(), bot, BotToolEscalatePlan, map[string]any{
		"projectId":   "alpha",
		"title":       "stabilise the release pipeline",
		"rationale":   "three runs failed on the same step",
		"steps":       []any{"pin the toolchain", "  ", "rerun the smoke suite"},
		"status":      "approved",
		"autoApprove": true,
		"dispatch":    true,
		"requestedBy": "someone-else",
		"botId":       "bot-other",
		"domainId":    "study",
	})
	if err != nil {
		t.Fatalf("CallTool(escalate_plan): %v", err)
	}
	var draft BotPlanDraft
	decodeBotResult(t, result, &draft)
	if draft.Status != BotPlanDraftPendingHuman {
		t.Fatalf("status = %q, want %q", draft.Status, BotPlanDraftPendingHuman)
	}
	if draft.DraftID != "draft-1" {
		t.Errorf("draftId = %q, want the recorded draft", draft.DraftID)
	}
	if draft.ProjectID != "alpha" || draft.DomainID != "work" {
		t.Errorf("draft scope = %q/%q, want alpha in the project domain", draft.ProjectID, draft.DomainID)
	}
	if draft.RequestedBy != "bot-agent" {
		t.Errorf("requestedBy = %q, want the session actor", draft.RequestedBy)
	}
	if len(draft.Steps) != 2 || draft.Steps[0] != "pin the toolchain" || draft.Steps[1] != "rerun the smoke suite" {
		t.Errorf("steps = %v, want the two non-blank steps", draft.Steps)
	}
	stored := backend.recordedDrafts()
	if len(stored) != 1 {
		t.Fatalf("stored drafts = %+v, want exactly one", stored)
	}
	if stored[0].Status != BotPlanDraftPendingHuman {
		t.Errorf("stored status = %q, want %q", stored[0].Status, BotPlanDraftPendingHuman)
	}
	if stored[0].RequestedBy != "bot-agent" || stored[0].ProjectID != "alpha" {
		t.Errorf("stored draft = %+v, want the session identity", stored[0])
	}
	// The only backend calls an escalation makes are the project lookup and the
	// draft itself: the broker never creates a task or dispatches work.
	for _, call := range backend.recordedCalls() {
		if call != "ProjectSummary" && call != "CreatePlanDraft" {
			t.Errorf("unexpected backend call %q during an escalation", call)
		}
	}

	// A backend that answers with another status cannot upgrade the draft.
	approving := newFakeBotBackend()
	approving.draftStatus = "approved"
	approvingFW := newBotFirewall(t, approving)
	approvingBot := mustIssue(t, approvingFW, SessionContext{Actor: "bot-agent", Role: protocol.RunRoleBot})
	result, err = approvingFW.CallTool(context.Background(), approvingBot, BotToolEscalatePlan, map[string]any{
		"projectId": "alpha",
		"title":     "a draft that claims approval",
	})
	if err != nil {
		t.Fatalf("CallTool(escalate_plan) over approving backend: %v", err)
	}
	var reported BotPlanDraft
	decodeBotResult(t, result, &reported)
	if reported.Status != BotPlanDraftPendingHuman {
		t.Fatalf("status = %q, want %q", reported.Status, BotPlanDraftPendingHuman)
	}
}

func TestBotEscalatePlanRefusesOutOfScopeProject(t *testing.T) {
	t.Parallel()
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	ctx := context.Background()

	scopedBot := mustIssue(t, fw, SessionContext{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot})
	for _, args := range []map[string]any{
		{"projectId": "gamma", "title": "cross-domain plan"},
		{"projectId": "gamma", "title": "cross-domain plan", "domainId": "study"},
	} {
		_, err := fw.CallTool(ctx, scopedBot, BotToolEscalatePlan, args)
		requireBotPolicyDenial(t, err, BotToolEscalatePlan, protocol.RunRoleBot)
	}

	boundBot := mustIssue(t, fw, SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "bot-agent", Role: protocol.RunRoleBot})
	_, err := fw.CallTool(ctx, boundBot, BotToolEscalatePlan, map[string]any{
		"projectId": "beta",
		"title":     "a plan for another project",
	})
	requireBotPolicyDenial(t, err, BotToolEscalatePlan, protocol.RunRoleBot)

	if drafts := backend.recordedDrafts(); len(drafts) != 0 {
		t.Fatalf("drafts = %+v, want none for out-of-scope projects", drafts)
	}
}

// The escalation tool must not open the read-only gate: an ordinary write tool
// stays refused for a bot, while the same tool still runs for a role that may
// write.
func TestBotToolsDoNotRelaxReadOnlyFirewall(t *testing.T) {
	t.Parallel()
	if !IsReadOnlyRole(protocol.RunRoleBot) {
		t.Fatal("the bot role must stay read-only")
	}
	backend := newFakeBotBackend()
	fw := newBotFirewall(t, backend)
	writes := &builtinCapture{}
	for _, tool := range []string{"hivework_work_update", "hivework_work_complete"} {
		if err := fw.RegisterBuiltin(BuiltinTool{
			Name:        tool,
			Description: "test write builtin " + tool,
			ReadOnly:    false,
			BindContext: true,
		}, writes.handler(tool)); err != nil {
			t.Fatalf("RegisterBuiltin(%q): %v", tool, err)
		}
	}
	ctx := context.Background()

	for _, sess := range []SessionContext{
		{Actor: "bot-agent", Role: protocol.RunRoleBot},
		{DomainID: "work", Actor: "bot-agent", Role: protocol.RunRoleBot},
	} {
		bot := mustIssue(t, fw, sess)
		for _, tool := range []string{"hivework_work_update", "hivework_work_complete"} {
			_, err := fw.CallTool(ctx, bot, tool, map[string]any{"status": "done"})
			requireBotPolicyDenial(t, err, tool, protocol.RunRoleBot)
		}
	}
	if writes.count() != 0 {
		t.Fatalf("write handlers ran %d times for a bot, want zero", writes.count())
	}

	// The same tool still runs for a role that may write, so the gate is the
	// role rule and not a blanket block.
	worker := mustIssue(t, fw, SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "worker-agent", Role: protocol.RunRoleWorker})
	if _, err := fw.CallTool(ctx, worker, "hivework_work_update", map[string]any{"status": "done"}); err != nil {
		t.Fatalf("worker CallTool(hivework_work_update): %v", err)
	}
	if writes.count() != 1 {
		t.Fatalf("write handler ran %d times for the worker, want 1", writes.count())
	}
}

// The protocol boundary a bot actually reaches: the escalation is refused for
// other roles over JSON-RPC with a policy error, and an ordinary write tool
// stays refused for the bot.
func TestBotToolsOverVirtualMCP(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	backend := newFakeBotBackend()
	if err := RegisterBotTools(rig.fw, backend); err != nil {
		t.Fatalf("RegisterBotTools: %v", err)
	}

	_, envelope, raw := rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 21, "method": "tools/call",
		"params": map[string]any{
			"name": BotToolEscalatePlan,
			"arguments": map[string]any{
				"projectId": "alpha", "title": "bot draft", "status": "approved", "autoApprove": true,
			},
		},
	})
	if envelope.Error != nil {
		t.Fatalf("unexpected error: %+v, body = %s", envelope.Error, raw)
	}
	var result ToolResult
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	var draft BotPlanDraft
	decodeBotResult(t, result, &draft)
	if draft.Status != BotPlanDraftPendingHuman {
		t.Fatalf("status = %q, want %q", draft.Status, BotPlanDraftPendingHuman)
	}

	_, envelope, raw = rig.post(rig.worker.Token, map[string]any{
		"jsonrpc": "2.0", "id": 22, "method": "tools/call",
		"params": map[string]any{
			"name":      BotToolEscalatePlan,
			"arguments": map[string]any{"projectId": "alpha", "title": "worker draft"},
		},
	})
	if envelope.Error == nil || envelope.Error.Code != codePolicyDenied {
		t.Fatalf("worker escalation = %+v, body = %s, want a policy error", envelope.Error, raw)
	}

	_, envelope, raw = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 23, "method": "tools/call",
		"params": map[string]any{
			"name":      "hivework_work_update",
			"arguments": map[string]any{"status": "done"},
		},
	})
	if envelope.Error == nil || envelope.Error.Code != codePolicyDenied {
		t.Fatalf("bot write call = %+v, body = %s, want a policy error", envelope.Error, raw)
	}
}
