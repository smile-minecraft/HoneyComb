package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestLeadDispatchStartsWorkerInIsolatedWorktree pins the L2 dispatch path: a
// ready item is polled in one disjoint batch and turned into a task-scoped worker
// that runs inside its own worktree and its own scope.
func TestLeadDispatchStartsWorkerInIsolatedWorktree(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()

	status, err := lead.Dispatch(ctx)
	if err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	if status.Dispatched != 1 {
		t.Errorf("Dispatched = %d, want 1", status.Dispatched)
	}
	if status.State != LeadStateWorking {
		t.Errorf("State = %q, want %q while a run is in flight", status.State, LeadStateWorking)
	}
	if status.ActiveRuns != 1 && len(status.Tasks) != 1 {
		t.Errorf("status = %+v, want one task in flight", status)
	}
	if len(status.Tasks) != 1 {
		t.Fatalf("Tasks = %d, want 1", len(status.Tasks))
	}
	task := status.Tasks[0]
	if task.WorkID != "work-1" || task.Phase != phaseWorking || task.Attempt != 1 {
		t.Errorf("task = %+v, want the first worker attempt of work-1", task)
	}
	wantWorktree := filepath.Join(env.worktree, "proj-1", "work-1")
	if task.WorktreePath != wantWorktree {
		t.Errorf("WorktreePath = %q, want %q", task.WorktreePath, wantWorktree)
	}

	polls := env.work.readyInputs()
	if len(polls) != 1 {
		t.Fatalf("ReadyWork calls = %d, want 1", len(polls))
	}
	if !polls[0].DisjointBatch {
		t.Error("ReadyWork was polled without DisjointBatch, want one disjoint batch")
	}
	if polls[0].ProjectID != "proj-1" {
		t.Errorf("ReadyWork project = %q, want proj-1", polls[0].ProjectID)
	}

	env.launcher.awaitRun(t, 0)
	specs := env.launcher.launched()
	if len(specs) != 1 {
		t.Fatalf("launched %d runs, want 1", len(specs))
	}
	spec := specs[0]
	if spec.Role != protocol.RoleWorker {
		t.Errorf("Role = %q, want %q", spec.Role, protocol.RoleWorker)
	}
	if spec.WorkID != "work-1" || spec.ProjectID != "proj-1" {
		t.Errorf("spec = %+v, want the work item of the project", spec)
	}
	if spec.WorktreePath != wantWorktree {
		t.Errorf("spec.WorktreePath = %q, want %q", spec.WorktreePath, wantWorktree)
	}
	if len(spec.ScopePaths) != 1 || spec.ScopePaths[0] != "honeycomb/internal/orchestrator/**" {
		t.Errorf("spec.ScopePaths = %v, want the scope of the work item", spec.ScopePaths)
	}
	if spec.Model == "" || spec.Instance == "" || spec.Instance == spec.Model {
		t.Errorf("spec model/instance = %q/%q, want a named instance of the model", spec.Model, spec.Instance)
	}
	if !strings.Contains(spec.Prompt, "work-1") || !strings.Contains(spec.Prompt, "the tests of work-1 pass") {
		t.Errorf("prompt = %q, want the work item and its acceptance criteria", spec.Prompt)
	}
}

// TestLeadStartsHeterogeneousReviewerAndRecordsApproval pins the review path: a
// finished worker run is reviewed by a different model in a different instance,
// and an approval is recorded in HiveWork against the work item.
func TestLeadStartsHeterogeneousReviewerAndRecordsApproval(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	worker := env.launcher.awaitRun(t, 0)
	worker.complete(SubagentResult{
		State:         RunCompleted,
		FinalMessage:  "implemented the channel",
		ModifiedFiles: []string{"honeycomb/internal/orchestrator/lead.go"},
	})
	reviewer := env.launcher.awaitRun(t, 1)

	specs := env.launcher.launched()
	workerSpec, reviewerSpec := specs[0], specs[1]
	if reviewerSpec.Role != protocol.RoleReviewer {
		t.Errorf("Role = %q, want %q", reviewerSpec.Role, protocol.RoleReviewer)
	}
	if reviewerSpec.Model == workerSpec.Model {
		t.Errorf("reviewer model = %q, want a model that differs from the worker model", reviewerSpec.Model)
	}
	if reviewerSpec.Instance == workerSpec.Instance {
		t.Errorf("reviewer instance = %q, want an instance of its own", reviewerSpec.Instance)
	}
	if reviewerSpec.WorktreePath != workerSpec.WorktreePath {
		t.Errorf("reviewer worktree = %q, want the worker worktree %q", reviewerSpec.WorktreePath, workerSpec.WorktreePath)
	}
	if reviewerSpec.RunID == workerSpec.RunID {
		t.Errorf("reviewer run id = %q, want a run id of its own", reviewerSpec.RunID)
	}
	if !strings.Contains(reviewerSpec.Prompt, "work-1") {
		t.Errorf("prompt = %q, want the reviewed work item", reviewerSpec.Prompt)
	}

	reviewer.complete(SubagentResult{State: RunCompleted, Verdict: VerdictApprove, FinalMessage: "looks correct"})
	status := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Completed == 1 && len(s.Tasks) == 0
	})
	if status.State != LeadStateIdle {
		t.Errorf("State = %q, want %q once the work item was approved", status.State, LeadStateIdle)
	}
	if status.Rejected != 0 || status.Escalated != 0 {
		t.Errorf("status = %+v, want no rejection and no escalation", status)
	}

	reviews := env.work.reviewInputs()
	if len(reviews) != 1 {
		t.Fatalf("ReviewWork calls = %d, want 1", len(reviews))
	}
	if reviews[0].Verdict != "approve" {
		t.Errorf("Verdict = %q, want approve", reviews[0].Verdict)
	}
	if reviews[0].WorkID != "work-1" {
		t.Errorf("WorkID = %q, want work-1", reviews[0].WorkID)
	}
	if reviews[0].Reviewer != reviewerSpec.Instance {
		t.Errorf("Reviewer = %q, want the reviewer instance %q", reviews[0].Reviewer, reviewerSpec.Instance)
	}
	if !strings.Contains(reviews[0].Summary, "looks correct") {
		t.Errorf("Summary = %q, want the reviewer message", reviews[0].Summary)
	}
	detail, err := env.work.GetWork(ctx, "work-1")
	if err != nil {
		t.Fatalf("GetWork() = %v", err)
	}
	if detail.Work.ReviewVerdict != "approve" {
		t.Errorf("recorded verdict = %q, want approve", detail.Work.ReviewVerdict)
	}
	if len(env.sup.AlertsByKind(EventLeadEscalated)) != 0 {
		t.Error("an approved work item must not be escalated to a human")
	}
}

// TestLeadPausesAfterThreeConsecutiveRejects pins the circuit breaker of the L2
// tier: three rejections in a row stop the work item, keep its worktree and hand
// the decision to the human and to the bot that owns the domain.
func TestLeadPausesAfterThreeConsecutiveRejects(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()

	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := lead.Dispatch(ctx); err != nil {
			t.Fatalf("attempt %d: Dispatch() = %v", attempt, err)
		}
		worker := env.launcher.awaitRun(t, (attempt-1)*2)
		worker.complete(SubagentResult{State: RunCompleted, FinalMessage: "patch attempt"})
		reviewer := env.launcher.awaitRun(t, (attempt-1)*2+1)
		reviewer.complete(SubagentResult{
			State:        RunCompleted,
			Verdict:      VerdictReject,
			FinalMessage: "the patch still fails its test",
		})
		env.awaitLead(ctx, lead, func(s LeadStatus) bool {
			return s.RejectStreaks["work-1"] == attempt
		})
		alerts := env.sup.AlertsByKind(EventLeadEscalated)
		if attempt < DefaultMaxReviewRejects && len(alerts) != 0 {
			t.Fatalf("attempt %d: escalated %d times, want none before the third rejection", attempt, len(alerts))
		}
	}

	status, err := lead.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if got := status.Paused["work-1"]; got != ReasonReviewRejects {
		t.Errorf("Paused[work-1] = %q, want %q", got, ReasonReviewRejects)
	}
	if status.Rejected != 3 || status.Escalated != 1 {
		t.Errorf("status = %+v, want three rejections and one escalation", status)
	}
	if len(status.Tasks) != 0 {
		t.Errorf("Tasks = %d, want the paused task to leave the lead", len(status.Tasks))
	}
	if status.State != LeadStateIdle {
		t.Errorf("State = %q, want %q with nothing in flight", status.State, LeadStateIdle)
	}

	alerts := env.sup.AlertsByKind(EventLeadEscalated)
	if len(alerts) != 1 {
		t.Fatalf("escalation alerts = %d, want 1", len(alerts))
	}
	alert := alerts[0]
	if alert.Severity != SeverityCritical {
		t.Errorf("Severity = %q, want %q", alert.Severity, SeverityCritical)
	}
	if alert.WorkID != "work-1" || alert.DomainID != "work" {
		t.Errorf("alert = %+v, want the work item and its domain", alert)
	}
	if !strings.Contains(alert.Message, "rejected 3 times in a row") {
		t.Errorf("Message = %q, want the reject streak", alert.Message)
	}
	if got, ok := alert.Detail["reason"].(string); !ok || got != ReasonReviewRejects {
		t.Errorf("Detail[reason] = %v, want %q", alert.Detail["reason"], ReasonReviewRejects)
	}
	wantWorktree := filepath.Join(env.worktree, "proj-1", "work-1")
	if got, ok := alert.Detail["worktreePath"].(string); !ok || got != wantWorktree {
		t.Errorf("Detail[worktreePath] = %v, want %q", alert.Detail["worktreePath"], wantWorktree)
	}
	if env.events.count(EventReviewRejected) != 3 {
		t.Errorf("published %d rejection events, want 3", env.events.count(EventReviewRejected))
	}
	if env.events.count(EventLeadEscalated) != 1 {
		t.Errorf("published %d escalation events, want 1", env.events.count(EventLeadEscalated))
	}

	// The escalation reaches the L1 bot of the domain, so the bot tier sees the
	// same decision the human sees.
	env.awaitBot(ctx, env.bot("work"), func(s BotStatus) bool {
		for _, notice := range s.Notices {
			if notice.Kind == EventLeadEscalated && notice.WorkID == "work-1" {
				return true
			}
		}
		return false
	})

	// A paused item is not dispatched again, so a stopped task cannot spin.
	again, err := lead.Dispatch(ctx)
	if err != nil {
		t.Fatalf("Dispatch() after the pause = %v", err)
	}
	if again.Dispatched != 3 {
		t.Errorf("Dispatched = %d, want the paused item to stay out of the batch", again.Dispatched)
	}
	if runs := env.launcher.runCount(); runs != 6 {
		t.Errorf("launched %d runs, want 6 and no retry of the paused item", runs)
	}
}

// TestLeadPausesOnLoopBreaker pins that a worker run which tripped its loop
// breaker stops the work item immediately instead of buying another attempt.
func TestLeadPausesOnLoopBreaker(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	worker := env.launcher.awaitRun(t, 0)
	worker.complete(SubagentResult{
		State:        RunFailed,
		LoopBreaker:  true,
		StopReason:   "stalled",
		StopDetail:   "the run stopped making progress",
		FinalMessage: "stuck on the same error",
	})
	status := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonLoopBreaker
	})
	if status.Escalated != 1 {
		t.Errorf("Escalated = %d, want 1", status.Escalated)
	}
	if runs := env.launcher.runCount(); runs != 1 {
		t.Errorf("launched %d runs, want no reviewer after a broken loop", runs)
	}
	if reviews := env.work.reviewInputs(); len(reviews) != 0 {
		t.Errorf("ReviewWork calls = %d, want none for a blocked run", len(reviews))
	}

	alerts := env.sup.AlertsByKind(EventLeadEscalated)
	if len(alerts) != 1 {
		t.Fatalf("escalation alerts = %d, want 1", len(alerts))
	}
	if alerts[0].Severity != SeverityCritical {
		t.Errorf("Severity = %q, want %q", alerts[0].Severity, SeverityCritical)
	}
	if !strings.Contains(alerts[0].Message, "loop breaker") {
		t.Errorf("Message = %q, want the loop breaker", alerts[0].Message)
	}
	if got, ok := alerts[0].Detail["reason"].(string); !ok || got != ReasonLoopBreaker {
		t.Errorf("Detail[reason] = %v, want %q", alerts[0].Detail["reason"], ReasonLoopBreaker)
	}
	if got, ok := alerts[0].Detail["stopReason"].(string); !ok || got != "stalled" {
		t.Errorf("Detail[stopReason] = %v, want stalled", alerts[0].Detail["stopReason"])
	}
}

// TestLeadRefusesReviewerOnTheAuthorModel pins the heterogeneous review rule when
// no other model is available: the review is refused, the work item is paused and
// nothing is approved by its own author.
func TestLeadRefusesReviewerOnTheAuthorModel(t *testing.T) {
	env := newTestEnv(t, func(c *Config) {
		c.ReviewerModels = []string{DefaultWorkerModel}
	})
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	worker := env.launcher.awaitRun(t, 0)
	worker.complete(SubagentResult{State: RunCompleted, FinalMessage: "patch attempt"})

	status := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonReviewerHeterogeneity
	})
	if status.Escalated != 1 || status.Completed != 0 {
		t.Errorf("status = %+v, want one escalation and no completion", status)
	}
	if runs := env.launcher.runCount(); runs != 1 {
		t.Errorf("launched %d runs, want the review to be refused before it starts", runs)
	}
	if reviews := env.work.reviewInputs(); len(reviews) != 0 {
		t.Errorf("ReviewWork calls = %d, want no verdict from a refused reviewer", len(reviews))
	}

	alerts := env.sup.AlertsByKind(EventLeadEscalated)
	if len(alerts) != 1 {
		t.Fatalf("escalation alerts = %d, want 1", len(alerts))
	}
	if !strings.Contains(alerts[0].Message, "review of work-1 was refused") {
		t.Errorf("Message = %q, want the refused review", alerts[0].Message)
	}
	if got, ok := alerts[0].Detail["workerModel"].(string); !ok || got != DefaultWorkerModel {
		t.Errorf("Detail[workerModel] = %v, want %q", alerts[0].Detail["workerModel"], DefaultWorkerModel)
	}
	if got, ok := alerts[0].Detail["reason"].(string); !ok || got != ReasonReviewerHeterogeneity {
		t.Errorf("Detail[reason] = %v, want %q", alerts[0].Detail["reason"], ReasonReviewerHeterogeneity)
	}
}

// TestLeadFreezesWhenIdleAndWakesOnMessage pins the on-demand lifecycle of an L2
// lead: it sleeps after its idle timeout and the next channel message wakes it.
func TestLeadFreezesWhenIdleAndWakesOnMessage(t *testing.T) {
	env := newTestEnv(t, func(c *Config) { c.IdleTimeout = 20 * time.Millisecond })
	ctx := testContext(t)
	lead := env.lead()

	// Every status read refreshes the idle timer of a live actor, so the test
	// waits out the timeout before it looks at the lead.
	time.Sleep(200 * time.Millisecond)
	frozen, err := lead.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if frozen.State != LeadStateFrozen {
		t.Fatalf("State = %q, want %q after the idle timeout", frozen.State, LeadStateFrozen)
	}
	if frozen.FrozenAt == nil {
		t.Fatal("FrozenAt is nil, want the timestamp the lead went to sleep")
	}

	woken, err := lead.Wake(ctx, BotMessage{BotName: "Work Bot", Badge: BadgeBot, Text: "anything pending?"})
	if err != nil {
		t.Fatalf("Wake() = %v", err)
	}
	if woken.State != LeadStateIdle {
		t.Errorf("State = %q, want %q right after the wake", woken.State, LeadStateIdle)
	}
	if woken.FrozenAt != nil {
		t.Errorf("FrozenAt = %v, want a woken lead that is not frozen", woken.FrozenAt)
	}
	if len(woken.Messages) != 1 || woken.Messages[0].Text != "anything pending?" {
		t.Errorf("Messages = %+v, want the wake message", woken.Messages)
	}

	// With nothing in flight the lead goes back to sleep.
	time.Sleep(200 * time.Millisecond)
	again, err := lead.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if again.State != LeadStateFrozen {
		t.Errorf("State = %q, want the lead to freeze again once nothing is in flight", again.State)
	}
}

// TestLeadStaysAwakeWhileARunIsInFlight pins that the idle timeout never freezes a
// lead that is supervising a running task.
func TestLeadStaysAwakeWhileARunIsInFlight(t *testing.T) {
	env := newTestEnv(t, func(c *Config) { c.IdleTimeout = 20 * time.Millisecond })
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	env.launcher.awaitRun(t, 0)

	time.Sleep(60 * time.Millisecond)
	status, err := lead.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.State != LeadStateWorking {
		t.Errorf("State = %q, want %q while a run is in flight", status.State, LeadStateWorking)
	}
	if status.FrozenAt != nil {
		t.Errorf("FrozenAt = %v, want no freeze while a run is in flight", status.FrozenAt)
	}
}

func TestLeadRefusesWhitespacePaddedAuthorModel(t *testing.T) {
	env := newTestEnv(t, func(c *Config) {
		c.ReviewerModels = []string{"  " + DefaultWorkerModel + "  ", strings.ToUpper(DefaultWorkerModel)}
	})
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	worker := env.launcher.awaitRun(t, 0)
	worker.complete(SubagentResult{State: RunCompleted, FinalMessage: "patch attempt"})

	status := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonReviewerHeterogeneity
	})
	if status.Escalated != 1 || status.Completed != 0 {
		t.Errorf("status = %+v, want one escalation and no completion", status)
	}
	if runs := env.launcher.runCount(); runs != 1 {
		t.Errorf("launched %d runs, want padded/cased author model refused", runs)
	}
}

type stubGitInspector struct{}

func (stubGitInspector) UpstreamBase(context.Context, string) (string, error) {
	return "1111111111111111111111111111111111111111", nil
}
func (stubGitInspector) Fingerprint(context.Context, string) (string, error) {
	return "fp-clean", nil
}
func (stubGitInspector) Diff(context.Context, string, string) (string, error) {
	return "", nil
}
func (stubGitInspector) IsAncestor(context.Context, string, string, string) (bool, error) {
	return true, nil
}

func TestLeadAdvancesRealEngineWorkItemAndPausesOnRefusedApproval(t *testing.T) {
	ctx := engineContext(t)
	dbPath := filepath.Join(t.TempDir(), "hivework.db")
	eng, err := hive.Open(ctx, dbPath, hive.WithGitInspector(stubGitInspector{}))
	if err != nil {
		t.Fatalf("hive.Open() = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.EnsureDomain(ctx, hive.EnsureDomainInput{DomainID: "work", Slug: "work", Name: "Work"}); err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	repoDir := t.TempDir()
	if _, err := eng.RegisterProject(ctx, hive.RegisterProjectInput{
		ProjectID: "proj-1", DomainID: "work", Name: "Project 1", CommonDir: repoDir, RootPath: repoDir,
	}); err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	created, err := eng.CreateWork(ctx, hive.CreateWorkInput{
		ProjectID: "proj-1", Kind: "task", Title: "Real engine item", Risk: "low", Actor: "lead",
		BaseCommit: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}

	launcher := newFakeLauncher()
	sup, err := NewSupervisor(ctx, Config{
		Work:             eng,
		Launcher:         launcher,
		DefaultProjectID: "proj-1",
		WorktreeRoot:     t.TempDir(),
		WorkerModels:     []string{DefaultWorkerModel},
		ReviewerModels:   []string{DefaultReviewerModel},
	})
	if err != nil {
		t.Fatalf("NewSupervisor() = %v", err)
	}
	t.Cleanup(func() { _ = sup.Close(context.Background()) })

	lead, err := sup.ProjectLead("proj-1", "work")
	if err != nil {
		t.Fatalf("ProjectLead() = %v", err)
	}
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	worker := launcher.awaitRun(t, 0)
	mid, err := eng.GetWork(ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork(mid) = %v", err)
	}
	if mid.Work.Status != "in_progress" {
		t.Fatalf("status after dispatch = %q, want in_progress", mid.Work.Status)
	}
	worker.complete(SubagentResult{State: RunCompleted, FinalMessage: "implemented"})

	reviewer := launcher.awaitRun(t, 1)
	reviewer.complete(SubagentResult{State: RunCompleted, Verdict: VerdictApprove, FinalMessage: "looks good"})

	deadline := time.Now().Add(engineSettleTimeout)
	for time.Now().Before(deadline) {
		status, err := lead.Status(ctx)
		if err != nil {
			t.Fatalf("Status() = %v", err)
		}
		if status.Completed == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	after, err := eng.GetWork(ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork(after) = %v", err)
	}
	if after.Work.Status != "review" || after.Work.ReviewVerdict != "approved" {
		st, _ := lead.Status(ctx)
		t.Fatalf("real engine work = (status=%q, verdict=%q), lead=%+v, alerts=%+v", after.Work.Status, after.Work.ReviewVerdict, st, sup.Alerts())
	}

	// Refused approval must pause instead of incrementing Completed and re-dispatching.
	env := newTestEnv(t, nil)
	env.work.reviewErr = errors.New("state transition refused")
	env.readyWork("work-refused")
	fakeLead := env.lead()
	if _, err := fakeLead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch(refused) = %v", err)
	}
	env.launcher.awaitRun(t, 0).complete(SubagentResult{State: RunCompleted, FinalMessage: "done"})
	env.launcher.awaitRun(t, 1).complete(SubagentResult{State: RunCompleted, Verdict: VerdictApprove, FinalMessage: "ok"})
	pausedStatus := env.awaitLead(ctx, fakeLead, func(s LeadStatus) bool {
		return s.Paused["work-refused"] == "review_record_failed"
	})
	if pausedStatus.Completed != 0 || pausedStatus.Escalated != 1 {
		t.Fatalf("paused status = %+v, want Completed=0 Escalated=1", pausedStatus)
	}
}

func TestSupervisorProjectLeadAndCloseHaveNoWaitGroupRace(t *testing.T) {
	for i := 0; i < 40; i++ {
		env := newTestEnv(t, nil)
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, _ = env.sup.ProjectLead("proj-race-"+string(rune('a'+idx)), "work")
			}(g)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = env.sup.Close(context.Background())
		}()
		wg.Wait()
	}
}

type hangingResultRun struct {
	done chan struct{}
}

func (r *hangingResultRun) RunID() string                { return "run-hang" }
func (r *hangingResultRun) Done() <-chan struct{}        { return r.done }
func (r *hangingResultRun) Cancel(context.Context) error { return nil }
func (r *hangingResultRun) Progress(context.Context) SubagentProgress {
	return SubagentProgress{}
}
func (r *hangingResultRun) Result() SubagentResult {
	panic("Result must not be read before Done is closed")
}

type hangingLauncher struct{ run *hangingResultRun }

func (l hangingLauncher) Launch(context.Context, SubagentSpec) (SubagentRun, error) {
	return l.run, nil
}

func TestSubagentCancelGraceTimeoutDoesNotReadRunningResult(t *testing.T) {
	hanging := &hangingResultRun{done: make(chan struct{})}
	sup, err := NewSupervisor(testContext(t), Config{
		Work:     newFakeWork(),
		Launcher: hangingLauncher{run: hanging},
	})
	if err != nil {
		t.Fatalf("NewSupervisor() = %v", err)
	}
	t.Cleanup(func() { _ = sup.Close(context.Background()) })

	actor := &subagent{
		sup: sup,
		spec: SubagentSpec{
			RunID: "run-hang", ProjectID: "proj-1", WorkID: "work-1",
			Role: protocol.RoleWorker, Model: DefaultWorkerModel, Instance: "inst-1",
		},
		cancelGrace: 10 * time.Millisecond,
	}
	runCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	result := actor.execute(runCtx)
	if result.State != RunCanceled {
		t.Fatalf("result.State = %q, want %q", result.State, RunCanceled)
	}
	if !strings.Contains(result.StopDetail, "grace period") {
		t.Fatalf("result.StopDetail = %q, want grace period message", result.StopDetail)
	}
}

func TestLeadRealEngineReopensOnRejectAndFailure(t *testing.T) {
	ctx := engineContext(t)
	dbPath := filepath.Join(t.TempDir(), "hivework.db")
	eng, err := hive.Open(ctx, dbPath, hive.WithGitInspector(stubGitInspector{}))
	if err != nil {
		t.Fatalf("hive.Open() = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.EnsureDomain(ctx, hive.EnsureDomainInput{DomainID: "work", Slug: "work", Name: "Work"}); err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	repoDir := t.TempDir()
	if _, err := eng.RegisterProject(ctx, hive.RegisterProjectInput{
		ProjectID: "proj-1", DomainID: "work", Name: "Project 1", CommonDir: repoDir, RootPath: repoDir,
	}); err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	created, err := eng.CreateWork(ctx, hive.CreateWorkInput{
		ProjectID: "proj-1", Kind: "task", Title: "Retryable item", Risk: "low", Actor: "lead",
		BaseCommit: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}

	launcher := newFakeLauncher()
	sup, err := NewSupervisor(ctx, Config{
		Work:             eng,
		Launcher:         launcher,
		DefaultProjectID: "proj-1",
		WorktreeRoot:     t.TempDir(),
		WorkerModels:     []string{DefaultWorkerModel},
		ReviewerModels:   []string{DefaultReviewerModel},
		MaxReviewRejects: 3,
	})
	if err != nil {
		t.Fatalf("NewSupervisor() = %v", err)
	}
	t.Cleanup(func() { _ = sup.Close(context.Background()) })

	lead, err := sup.ProjectLead("proj-1", "work")
	if err != nil {
		t.Fatalf("ProjectLead() = %v", err)
	}
	waitIdle := func(want func(LeadStatus) bool) LeadStatus {
		deadline := time.Now().Add(engineSettleTimeout)
		for time.Now().Before(deadline) {
			st, err := lead.Status(ctx)
			if err != nil {
				t.Fatalf("Status() = %v", err)
			}
			if want(st) {
				return st
			}
			time.Sleep(10 * time.Millisecond)
		}
		st, _ := lead.Status(ctx)
		t.Fatalf("timed out waiting for lead state, got %+v", st)
		return LeadStatus{}
	}

	// Worker failure reopens the item so the next Dispatch re-launches it.
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch(0) = %v", err)
	}
	launcher.awaitRun(t, 0).complete(SubagentResult{State: RunFailed, Error: "transient crash"})
	waitIdle(func(s LeadStatus) bool { return s.ActiveRuns == 0 && len(s.Tasks) == 0 })
	afterFail, err := eng.GetWork(ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork(afterFail) = %v", err)
	}
	if afterFail.Work.Status != "open" {
		t.Fatalf("status after worker failure = %q, want open", afterFail.Work.Status)
	}

	// Three consecutive rejections reopen between attempts 1 and 2, then pause on 3.
	runIdx := 1
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := lead.Dispatch(ctx); err != nil {
			t.Fatalf("Dispatch(%d) = %v", attempt, err)
		}
		launcher.awaitRun(t, runIdx).complete(SubagentResult{State: RunCompleted, FinalMessage: "patch"})
		runIdx++
		launcher.awaitRun(t, runIdx).complete(SubagentResult{State: RunCompleted, Verdict: VerdictReject, FinalMessage: "needs rework"})
		runIdx++
		wantRejected := attempt
		waitIdle(func(s LeadStatus) bool { return s.Rejected == wantRejected && s.ActiveRuns == 0 })
		after, err := eng.GetWork(ctx, created.WorkID)
		if err != nil {
			t.Fatalf("GetWork(attempt %d) = %v", attempt, err)
		}
		if attempt < 3 && after.Work.Status != "open" {
			t.Fatalf("status after reject %d = %q, want open", attempt, after.Work.Status)
		}
	}
	final := waitIdle(func(s LeadStatus) bool {
		return s.Paused[created.WorkID] == ReasonReviewRejects
	})
	if final.Rejected != 3 || final.Escalated != 1 {
		t.Fatalf("final status = %+v, want Rejected=3 Escalated=1", final)
	}
}

// TestMessageLogRollsOverAtCapacity pins the rolling buffer of the lead message
// log: past its capacity the oldest messages leave and the newest stay in
// arrival order, so the log cannot grow with the age of the project.
func TestMessageLogRollsOverAtCapacity(t *testing.T) {
	log := newMessageLog(DefaultLeadMessageCap)
	overflow := 25
	for i := 0; i < DefaultLeadMessageCap+overflow; i++ {
		log.push(BotMessage{Text: fmt.Sprintf("message %d", i)})
	}

	got := log.snapshot()
	if len(got) != DefaultLeadMessageCap {
		t.Fatalf("retained messages = %d, want the cap %d", len(got), DefaultLeadMessageCap)
	}
	for i, msg := range got {
		want := fmt.Sprintf("message %d", overflow+i)
		if msg.Text != want {
			t.Fatalf("messages[%d] = %q, want %q: the log must drop the oldest entries first", i, msg.Text, want)
		}
	}
}

// TestMessageLogResizeKeepsNewestMessages pins that changing the capacity keeps
// the newest retained messages in arrival order.
func TestMessageLogResizeKeepsNewestMessages(t *testing.T) {
	log := newMessageLog(5)
	for i := 0; i < 5; i++ {
		log.push(BotMessage{Text: fmt.Sprintf("message %d", i)})
	}

	log.resize(3)
	shrunk := log.snapshot()
	if len(shrunk) != 3 {
		t.Fatalf("retained messages = %d, want 3 after the resize", len(shrunk))
	}
	for i, want := range []string{"message 2", "message 3", "message 4"} {
		if shrunk[i].Text != want {
			t.Errorf("messages[%d] = %q, want %q", i, shrunk[i].Text, want)
		}
	}

	log.resize(8)
	grown := log.snapshot()
	if len(grown) != 3 {
		t.Fatalf("retained messages = %d, want the three kept messages", len(grown))
	}
	if grown[0].Text != "message 2" || grown[2].Text != "message 4" {
		t.Errorf("messages = %+v, want the kept messages in arrival order", grown)
	}

	log.resize(0)
	if got := len(log.snapshot()); got != 3 {
		t.Errorf("retained messages = %d, want the three kept messages after restoring the default cap", got)
	}
}

// TestLeadCapsChannelMessagesAtTheConfiguredCap pins that the message log a lead
// reports keeps the newest channel messages once the log passes its cap.
func TestLeadCapsChannelMessagesAtTheConfiguredCap(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	lead := env.lead()

	configured, err := lead.SetMessageCap(ctx, 2)
	if err != nil {
		t.Fatalf("SetMessageCap() = %v", err)
	}
	if len(configured.Messages) != 0 {
		t.Fatalf("Messages = %+v, want an empty log before any message", configured.Messages)
	}

	for i := 0; i < 4; i++ {
		if _, err := lead.Wake(ctx, BotMessage{
			BotName: "Work Bot",
			Badge:   BadgeBot,
			Text:    fmt.Sprintf("message %d", i),
		}); err != nil {
			t.Fatalf("Wake(%d) = %v", i, err)
		}
	}

	status, err := lead.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if len(status.Messages) != 2 {
		t.Fatalf("Messages = %d, want the configured cap 2", len(status.Messages))
	}
	if status.Messages[0].Text != "message 2" || status.Messages[1].Text != "message 3" {
		t.Errorf("Messages = %+v, want the two newest messages in arrival order", status.Messages)
	}
}

// TestLeadApproveDropsTheStreakOfTheSettledWorkItem pins that an approval removes
// the streak entry of the settled work item instead of leaving a zero behind in
// the snapshot the app renders.
func TestLeadApproveDropsTheStreakOfTheSettledWorkItem(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()

	// The first review rejects the patch, which puts work-1 in the streak map.
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	env.launcher.awaitRun(t, 0).complete(SubagentResult{State: RunCompleted, FinalMessage: "patch attempt"})
	env.launcher.awaitRun(t, 1).complete(SubagentResult{
		State:        RunCompleted,
		Verdict:      VerdictReject,
		FinalMessage: "the patch still fails its test",
	})
	rejected := env.awaitLead(ctx, lead, func(s LeadStatus) bool { return s.RejectStreaks["work-1"] == 1 })
	if rejected.RejectStreaks["work-1"] != 1 {
		t.Fatalf("RejectStreaks = %v, want the first rejection of work-1", rejected.RejectStreaks)
	}

	// The reworked patch is approved, which settles work-1.
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() after the reject = %v", err)
	}
	env.launcher.awaitRun(t, 2).complete(SubagentResult{State: RunCompleted, FinalMessage: "patch attempt 2"})
	env.launcher.awaitRun(t, 3).complete(SubagentResult{
		State:        RunCompleted,
		Verdict:      VerdictApprove,
		FinalMessage: "looks correct now",
	})
	approved := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Completed == 1 && len(s.Tasks) == 0
	})
	if streak, ok := approved.RejectStreaks["work-1"]; ok {
		t.Errorf("RejectStreaks[work-1] = %d, want the entry of the settled work item to be removed", streak)
	}
	if len(approved.RejectStreaks) != 0 {
		t.Errorf("RejectStreaks = %v, want an empty streak map once every work item settled", approved.RejectStreaks)
	}
}
