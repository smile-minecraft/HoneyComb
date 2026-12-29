package work

import (
	"strings"
	"testing"
	"time"
)

// TestUpdateWorkValidatesArguments covers the request validation that runs
// before a transaction is opened: no malformed update may touch the row.
func TestUpdateWorkValidatesArguments(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "validated update"})

	base := func() UpdateInput {
		return UpdateInput{
			WorkID:          created.WorkID,
			ExpectedVersion: created.Version,
			Actor:           testActor,
		}
	}
	tests := []struct {
		name   string
		mutate func(*UpdateInput)
	}{
		{name: "work id is required", mutate: func(in *UpdateInput) { in.WorkID = "   " }},
		{name: "expected version is required", mutate: func(in *UpdateInput) { in.ExpectedVersion = 0 }},
		{name: "expected version must be positive", mutate: func(in *UpdateInput) { in.ExpectedVersion = -3 }},
		{name: "actor is required", mutate: func(in *UpdateInput) { in.Actor = "  " }},
		{name: "unknown status", mutate: func(in *UpdateInput) { in.Status = statusPtr(Status("shipped")) }},
		{
			name:   "lease ttl below the minimum",
			mutate: func(in *UpdateInput) { in.LeaseTTL = durationPtr(minLeaseTTL - time.Millisecond) },
		},
		{
			name:   "lease ttl above the maximum",
			mutate: func(in *UpdateInput) { in.LeaseTTL = durationPtr(maxLeaseTTL + time.Second) },
		},
		{name: "max verify attempts below one", mutate: func(in *UpdateInput) { in.MaxVerifyAttempts = intPtr(0) }},
		{name: "empty title", mutate: func(in *UpdateInput) { in.Title = stringPtr("   ") }},
		{name: "unknown priority", mutate: func(in *UpdateInput) { in.Priority = stringPtr("urgent") }},
		{name: "unknown work type", mutate: func(in *UpdateInput) { in.WorkType = stringPtr("spike") }},
		{name: "unknown risk level", mutate: func(in *UpdateInput) { in.Risk = stringPtr("extreme") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			tt.mutate(&in)
			_, err := f.svc.UpdateWork(f.ctx, in)
			expectCode(t, err, CodeInvalidArgument)
		})
	}

	reloaded := f.reload(created.WorkID)
	if reloaded.Version != created.Version {
		t.Errorf("version = %d, want the untouched %d", reloaded.Version, created.Version)
	}
	if got := f.countEvents(created.WorkID, EventWorkUpdated); got != 0 {
		t.Errorf("work.updated events = %d, want 0 after rejected updates", got)
	}
}

// TestUpdateWorkOptimisticLockRejectsEveryPatch checks that a stale
// expectedVersion rejects the whole request: field patches, evidence and
// events all roll back together.
func TestUpdateWorkOptimisticLockRejectsEveryPatch(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "optimistic lock",
		ScopePaths: []string{"hivework/**"},
		Acceptance: []string{"tests pass"},
	})

	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version + 1,
		Actor:           testActor,
		Title:           stringPtr("should not land"),
		ScopePaths:      stringsPtr([]string{"docs/**"}),
		Acceptance:      stringsPtr([]string{"something else"}),
		Evidence:        []EvidenceInput{{Kind: EvidenceRuling, Summary: "should not land"}},
		AddDependsOn:    []string{created.WorkID},
	})
	structured := expectCode(t, err, CodeVersionConflict)
	if structured.Details["current_version"] != created.Version {
		t.Errorf("details current_version = %v, want %d", structured.Details["current_version"], created.Version)
	}
	if structured.Details["expected_version"] != created.Version+1 {
		t.Errorf("details expected_version = %v, want %d", structured.Details["expected_version"], created.Version+1)
	}

	reloaded := f.reload(created.WorkID)
	if reloaded.Version != created.Version {
		t.Errorf("version = %d, want the untouched %d", reloaded.Version, created.Version)
	}
	if reloaded.Title != created.Title {
		t.Errorf("title = %q, want the untouched %q", reloaded.Title, created.Title)
	}
	if got, want := strings.Join(reloaded.ScopePaths, ","), "hivework/**"; got != want {
		t.Errorf("scope_paths = %q, want %q", got, want)
	}
	if got, want := strings.Join(reloaded.Acceptance, ","), "tests pass"; got != want {
		t.Errorf("acceptance = %q, want %q", got, want)
	}
	if got := f.countRows("evidence"); got != 0 {
		t.Errorf("evidence rows = %d, want 0 after a version conflict", got)
	}
	if got := f.countEvents(created.WorkID, EventWorkUpdated); got != 0 {
		t.Errorf("work.updated events = %d, want 0 after a version conflict", got)
	}
}

// TestUpdateWorkAppliesScalarPatches pins how each scalar patch is normalised
// and that the fields the request did not mention keep their stored value.
func TestUpdateWorkAppliesScalarPatches(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "patch me",
		Objective:  "original objective",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase0,
	})

	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:            created.WorkID,
		ExpectedVersion:   created.Version,
		Actor:             testActor,
		Title:             stringPtr("  renamed  "),
		Objective:         stringPtr("ship the tests"),
		NonGoals:          stringsPtr([]string{"b", "a", "b", "  "}),
		ContextRefs:       stringsPtr([]string{".project-doc/b.md", ".project-doc/a.md"}),
		ScopePaths:        stringsPtr([]string{"hivework/**", " hivework/** "}),
		Risk:              stringPtr("  HIGH "),
		Priority:          stringPtr(" high "),
		WorkType:          stringPtr(" chore "),
		RequireRepro:      boolPtr(false),
		MaxVerifyAttempts: intPtr(4),
		Resolution:        stringPtr("  done  "),
		WorktreePath:      stringPtr("  /tmp/wt  "),
		BranchName:        stringPtr(" feat/x "),
		WorkerSessionID:   stringPtr(" sess-1 "),
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}

	if updated.Title != "renamed" {
		t.Errorf("title = %q, want the trimmed value", updated.Title)
	}
	if updated.Objective != "ship the tests" {
		t.Errorf("objective = %q, want the patched value", updated.Objective)
	}
	if got, want := strings.Join(updated.NonGoals, ","), "a,b"; got != want {
		t.Errorf("non_goals = %q, want the sorted unique %q", got, want)
	}
	if got, want := strings.Join(updated.ContextRefs, ","), ".project-doc/a.md,.project-doc/b.md"; got != want {
		t.Errorf("context_refs = %q, want %q", got, want)
	}
	if got, want := strings.Join(updated.ScopePaths, ","), "hivework/**"; got != want {
		t.Errorf("scope_paths = %q, want the de-duplicated %q", got, want)
	}
	if updated.Risk != RiskHigh {
		t.Errorf("risk = %q, want the lower cased %q", updated.Risk, RiskHigh)
	}
	if updated.Priority != PriorityHigh {
		t.Errorf("priority = %q, want %q", updated.Priority, PriorityHigh)
	}
	if updated.WorkType != WorkTypeChore {
		t.Errorf("work_type = %q, want %q", updated.WorkType, WorkTypeChore)
	}
	if updated.RequireRepro {
		t.Error("require_repro = true, want the explicit false")
	}
	if updated.MaxVerifyAttempts == nil || *updated.MaxVerifyAttempts != 4 {
		t.Errorf("max_verify_attempts = %v, want 4", updated.MaxVerifyAttempts)
	}
	if updated.Resolution != "done" {
		t.Errorf("resolution = %q, want the trimmed value", updated.Resolution)
	}
	if updated.WorktreePath != "/tmp/wt" {
		t.Errorf("worktree_path = %q, want the trimmed value", updated.WorktreePath)
	}
	if updated.BranchName != "feat/x" {
		t.Errorf("branch_name = %q, want the trimmed value", updated.BranchName)
	}
	if updated.WorkerSessionID != "sess-1" {
		t.Errorf("worker_session_id = %q, want the trimmed value", updated.WorkerSessionID)
	}

	// Fields the request did not mention keep their stored value.
	if updated.Kind != KindTask {
		t.Errorf("kind = %q, want the untouched %q", updated.Kind, KindTask)
	}
	if updated.Status != StatusOpen {
		t.Errorf("status = %q, want the untouched %q", updated.Status, StatusOpen)
	}
	if updated.BaseCommit != testBase0 {
		t.Errorf("base_commit = %q, want the untouched %q", updated.BaseCommit, testBase0)
	}
	if len(updated.DependsOn) != 0 {
		t.Errorf("depends_on = %v, want no dependencies", updated.DependsOn)
	}
	if updated.Version != created.Version+1 {
		t.Errorf("version = %d, want %d", updated.Version, created.Version+1)
	}
	if got := f.countEvents(created.WorkID, EventWorkUpdated); got != 1 {
		t.Errorf("work.updated events = %d, want 1", got)
	}
}

// TestAcceptanceChangeAcceptsAnEarlierRuling covers the freeze path when the
// ruling was recorded by an earlier request rather than attached to the change.
func TestAcceptanceChangeAcceptsAnEarlierRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "earlier ruling", Acceptance: []string{"tests pass"}})
	claimed := f.claim(created, "earlier-ruling")
	if !claimed.AcceptanceFrozen {
		t.Fatal("acceptance_frozen = false, want true after the claim")
	}

	ruled, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Evidence: []EvidenceInput{{
			Kind:    EvidenceRuling,
			Summary: "criteria change agreed with the requester",
			Details: map[string]any{"topic": TopicAcceptanceChange},
		}},
	})
	if err != nil {
		t.Fatalf("UpdateWork(ruling) error = %v", err)
	}

	changed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          ruled.WorkID,
		ExpectedVersion: ruled.Version,
		Actor:           testActor,
		Acceptance:      stringsPtr([]string{"tests pass", "race detector clean"}),
	})
	if err != nil {
		t.Fatalf("UpdateWork(acceptance change) error = %v", err)
	}
	if got, want := strings.Join(changed.Acceptance, "|"), "tests pass|race detector clean"; got != want {
		t.Errorf("acceptance = %q, want %q", got, want)
	}
	if !changed.AcceptanceFrozen {
		t.Error("acceptance_frozen = false, want the criteria to stay frozen")
	}
}

// TestBaseBehindUpstreamIsResolvedByRefreshBaseCommit covers the mutation side
// of the BASE_BEHIND_UPSTREAM contract: the rejected review commits nothing,
// the refresh moves base_commit to the upstream merge-base, and the review is
// then accepted at the new version.
func TestBaseBehindUpstreamIsResolvedByRefreshBaseCommit(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "behind upstream",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "behind-upstream")

	f.git.setUpstream(testBase2)
	f.git.markAncestor(testBase1, testBase2)

	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeBaseBehindUpstream)
	if structured.Details["base_commit"] != testBase1 {
		t.Errorf("details base_commit = %v, want %s", structured.Details["base_commit"], testBase1)
	}
	if structured.Details["upstream_base"] != testBase2 {
		t.Errorf("details upstream_base = %v, want %s", structured.Details["upstream_base"], testBase2)
	}

	// The rejection must leave the row exactly as the claim left it.
	stale := f.reload(claimed.WorkID)
	if stale.Status != StatusInProgress {
		t.Errorf("status = %q, want the untouched %q", stale.Status, StatusInProgress)
	}
	if stale.Version != claimed.Version {
		t.Errorf("version = %d, want the untouched %d", stale.Version, claimed.Version)
	}
	if stale.BaseCommit != testBase1 {
		t.Errorf("base_commit = %q, want the untouched %s", stale.BaseCommit, testBase1)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 0 {
		t.Errorf("work.base_refreshed events = %d, want 0 before the refresh", got)
	}

	// A refresh under a stale version is still refused by the optimistic lock.
	_, err = f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version + 1,
		Actor:           testActor,
	})
	expectCode(t, err, CodeVersionConflict)

	refreshed, err := f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit() error = %v", err)
	}
	if refreshed.BaseCommit != testBase2 {
		t.Errorf("base_commit = %q, want %s", refreshed.BaseCommit, testBase2)
	}
	if refreshed.Version != claimed.Version+1 {
		t.Errorf("version = %d, want %d", refreshed.Version, claimed.Version+1)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 1 {
		t.Errorf("work.base_refreshed events = %d, want 1", got)
	}

	reviewed := f.toReview(refreshed)
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want %q after the refresh", reviewed.Status, StatusReview)
	}
}

// TestUpdateWorkRefreshesBaseAndTransitionsInOneCall pins that the gates run
// against the state produced by the patches of the same request: the refresh
// happens before the review gate, so one atomic call clears the rejection.
func TestUpdateWorkRefreshesBaseAndTransitionsInOneCall(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "single call",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "single-call")

	f.git.setUpstream(testBase2)
	f.git.markAncestor(testBase1, testBase2)

	status := StatusReview
	reviewed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:            claimed.WorkID,
		ExpectedVersion:   claimed.Version,
		Actor:             testActor,
		Status:            &status,
		RefreshBaseCommit: true,
	})
	if err != nil {
		t.Fatalf("UpdateWork(refresh + review) error = %v", err)
	}
	if reviewed.BaseCommit != testBase2 {
		t.Errorf("base_commit = %q, want %s", reviewed.BaseCommit, testBase2)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want %q", reviewed.Status, StatusReview)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 1 {
		t.Errorf("work.base_refreshed events = %d, want 1", got)
	}

	payload := ""
	for _, record := range f.events(claimed.WorkID) {
		if record.Kind == EventWorkBaseRefreshed {
			payload = record.Payload
		}
	}
	if !strings.Contains(payload, testBase1) || !strings.Contains(payload, testBase2) {
		t.Errorf("base refresh payload = %s, want the previous and the new base commit", payload)
	}
}

// TestRefreshBaseCommitFailureLeavesTheWorkUntouched checks that a git failure
// aborts the whole update rather than storing a half applied refresh.
func TestRefreshBaseCommitFailureLeavesTheWorkUntouched(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "refresh failure", BaseCommit: testBase0})
	claimed := f.claim(created, "refresh-failure")

	f.git.setUpstreamErr(newError(CodeFingerprintUnavailable, "no upstream ref for the worktree", nil))
	title := "should not land"
	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:            claimed.WorkID,
		ExpectedVersion:   claimed.Version,
		Actor:             testActor,
		Title:             &title,
		RefreshBaseCommit: true,
	})
	expectCode(t, err, CodeFingerprintUnavailable)

	reloaded := f.reload(claimed.WorkID)
	if reloaded.Version != claimed.Version {
		t.Errorf("version = %d, want the untouched %d", reloaded.Version, claimed.Version)
	}
	if reloaded.Title != claimed.Title {
		t.Errorf("title = %q, want the untouched %q", reloaded.Title, claimed.Title)
	}
	if reloaded.BaseCommit != testBase0 {
		t.Errorf("base_commit = %q, want the untouched %s", reloaded.BaseCommit, testBase0)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 0 {
		t.Errorf("work.base_refreshed events = %d, want 0 after a failed refresh", got)
	}
}

// TestRefreshBaseCommitIgnoresAnEmptyUpstreamBase covers the boundary where git
// reports nothing: the update still commits but base_commit does not move and
// no refresh event is emitted.
func TestRefreshBaseCommitIgnoresAnEmptyUpstreamBase(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "empty upstream", BaseCommit: testBase1})
	claimed := f.claim(created, "empty-upstream")
	f.git.setUpstream("   ")

	refreshed, err := f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit() error = %v", err)
	}
	if refreshed.BaseCommit != testBase1 {
		t.Errorf("base_commit = %q, want the untouched %s", refreshed.BaseCommit, testBase1)
	}
	if refreshed.Version != claimed.Version+1 {
		t.Errorf("version = %d, want %d", refreshed.Version, claimed.Version+1)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 0 {
		t.Errorf("work.base_refreshed events = %d, want 0 when the upstream base is empty", got)
	}
}

// TestDependencyEdgesRejectCyclesAndUnknownWork covers the edge guards: self
// dependencies, unknown targets, transitive cycles and the idempotent add and
// remove paths.
func TestDependencyEdgesRejectCyclesAndUnknownWork(t *testing.T) {
	f := newFixture(t)
	first := f.create(CreateInput{Title: "first"})
	second := f.create(CreateInput{Title: "second"})

	_, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          first.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: first.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeDependencyCycle)

	_, err = f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          first.WorkID,
		DependsOn:       "work-does-not-exist",
		ExpectedVersion: first.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeNotFound)
	if got := f.countRows("work_dependencies"); got != 0 {
		t.Fatalf("work_dependencies rows = %d, want 0 after rejected edges", got)
	}

	added, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          second.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: second.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("AddDependency() error = %v", err)
	}
	if got, want := strings.Join(added.DependsOn, ","), first.WorkID; got != want {
		t.Errorf("depends_on = %q, want %q", got, want)
	}
	if got := f.countEvents(second.WorkID, EventWorkDependencyAdded); got != 1 {
		t.Errorf("work.dependency_added events = %d, want 1", got)
	}

	// Re-adding the same edge is a no-op that emits no second event.
	repeated, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          second.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: added.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("AddDependency(repeat) error = %v", err)
	}
	if got := f.countEvents(second.WorkID, EventWorkDependencyAdded); got != 1 {
		t.Errorf("work.dependency_added events = %d, want 1 after a repeated add", got)
	}
	if got := f.countRows("work_dependencies"); got != 1 {
		t.Errorf("work_dependencies rows = %d, want 1", got)
	}

	// Closing the cycle transitively is refused.
	_, err = f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          first.WorkID,
		DependsOn:       second.WorkID,
		ExpectedVersion: first.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeDependencyCycle)

	removed, err := f.svc.RemoveDependency(f.ctx, DependencyInput{
		WorkID:          repeated.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: repeated.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RemoveDependency() error = %v", err)
	}
	if len(removed.DependsOn) != 0 {
		t.Errorf("depends_on = %v, want no dependencies after the removal", removed.DependsOn)
	}
	if got := f.countEvents(second.WorkID, EventWorkDependencyRemoved); got != 1 {
		t.Errorf("work.dependency_removed events = %d, want 1", got)
	}

	// Removing an edge that is not there emits nothing.
	again, err := f.svc.RemoveDependency(f.ctx, DependencyInput{
		WorkID:          removed.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: removed.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RemoveDependency(repeat) error = %v", err)
	}
	if got := f.countEvents(second.WorkID, EventWorkDependencyRemoved); got != 1 {
		t.Errorf("work.dependency_removed events = %d, want 1 after a repeated removal", got)
	}
	if got := f.countRows("work_dependencies"); got != 0 {
		t.Errorf("work_dependencies rows = %d, want 0", got)
	}
	if again.Version != removed.Version+1 {
		t.Errorf("version = %d, want %d", again.Version, removed.Version+1)
	}
}

// TestUpdateWorkRollsBackDependencyCycle checks that a rejected edge also rolls
// back the field patches of the same request.
func TestUpdateWorkRollsBackDependencyCycle(t *testing.T) {
	f := newFixture(t)
	first := f.create(CreateInput{Title: "first"})
	second := f.create(CreateInput{Title: "second"})

	linked, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          second.WorkID,
		DependsOn:       first.WorkID,
		ExpectedVersion: second.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("AddDependency() error = %v", err)
	}
	eventsBefore := f.countEvents(first.WorkID, EventWorkUpdated)

	_, err = f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          first.WorkID,
		ExpectedVersion: first.Version,
		Actor:           testActor,
		Title:           stringPtr("should not land"),
		AddDependsOn:    []string{linked.WorkID},
	})
	expectCode(t, err, CodeDependencyCycle)

	reloaded := f.reload(first.WorkID)
	if reloaded.Title != first.Title {
		t.Errorf("title = %q, want the untouched %q", reloaded.Title, first.Title)
	}
	if reloaded.Version != first.Version {
		t.Errorf("version = %d, want the untouched %d", reloaded.Version, first.Version)
	}
	if len(reloaded.DependsOn) != 0 {
		t.Errorf("depends_on = %v, want no dependencies", reloaded.DependsOn)
	}
	if got := f.countEvents(first.WorkID, EventWorkUpdated); got != eventsBefore {
		t.Errorf("work.updated events = %d, want the untouched %d", got, eventsBefore)
	}
	if got := f.countEvents(first.WorkID, EventWorkDependencyAdded); got != 0 {
		t.Errorf("work.dependency_added events = %d, want 0 after a rejected cycle", got)
	}
}
