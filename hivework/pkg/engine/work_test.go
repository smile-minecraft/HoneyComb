package engine

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOpenRequiresDatabasePath(t *testing.T) {
	if _, err := Open(context.Background(), "  "); err == nil {
		t.Fatal("Open with an empty path must fail")
	}
}

func TestOpenDescribesEngine(t *testing.T) {
	h := newHarness(t)
	if got := h.engine.Path(); got != h.dbPath {
		t.Fatalf("Path() = %q, want %q", got, h.dbPath)
	}
	info := h.engine.Info()
	if strings.TrimSpace(info.Name) == "" || strings.TrimSpace(info.ProtocolVersion) == "" {
		t.Fatalf("Info() = %+v, want name and protocol version", info)
	}
}

func TestEnsureDomainIsIdempotent(t *testing.T) {
	h := newHarness(t)
	again, err := h.engine.EnsureDomain(h.ctx, EnsureDomainInput{Slug: "work", Name: "Work Renamed"})
	if err != nil {
		t.Fatalf("EnsureDomain(again) = %v", err)
	}
	if again.ID != h.domain.ID {
		t.Fatalf("EnsureDomain(again).ID = %q, want %q", again.ID, h.domain.ID)
	}
	if again.Name != "Work Renamed" {
		t.Fatalf("EnsureDomain(again).Name = %q, want %q", again.Name, "Work Renamed")
	}

	domains, err := h.engine.ListDomains(h.ctx)
	if err != nil {
		t.Fatalf("ListDomains() = %v", err)
	}
	if len(domains) != 1 {
		t.Fatalf("ListDomains() returned %d domains, want 1", len(domains))
	}
}

func TestRegisterProjectAndWorktree(t *testing.T) {
	h := newHarness(t)
	projects, err := h.engine.ListProjects(h.ctx)
	if err != nil {
		t.Fatalf("ListProjects() = %v", err)
	}
	if len(projects) != 1 || projects[0].ID != h.project.ID {
		t.Fatalf("ListProjects() = %+v, want the harness project", projects)
	}

	worktree, err := h.engine.RegisterWorktree(h.ctx, RegisterWorktreeInput{
		ProjectID:    h.project.ID,
		WorktreePath: h.workdir,
		BranchName:   "feat/alpha",
	})
	if err != nil {
		t.Fatalf("RegisterWorktree() = %v", err)
	}
	if worktree.WorktreePath != h.workdir {
		t.Fatalf("RegisterWorktree().WorktreePath = %q, want %q", worktree.WorktreePath, h.workdir)
	}
}

func TestWorkLifecycleReachesDone(t *testing.T) {
	h := newHarness(t)
	h.writeContracts(t)

	created := h.createWork(t, "Ship the engine API")
	if created.WorkID == "" {
		t.Fatal("CreateWork returned an empty work id")
	}
	if created.Status != "open" {
		t.Fatalf("created status = %q, want open", created.Status)
	}

	claimed := h.claim(t, created, "worker-1")
	if claimed.Status != "in_progress" {
		t.Fatalf("claimed status = %q, want in_progress", claimed.Status)
	}
	if claimed.Owner != "worker-1" {
		t.Fatalf("claimed owner = %q, want worker-1", claimed.Owner)
	}

	detail, err := h.engine.GetWork(h.ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork() = %v", err)
	}
	if detail.Work.WorkID != created.WorkID || len(detail.Evidence) != 0 {
		t.Fatalf("GetWork() = %+v, want the created work without evidence", detail)
	}

	listed, err := h.engine.ListWork(h.ctx, ListWorkInput{ProjectID: h.project.ID, Statuses: []string{"in_progress"}})
	if err != nil {
		t.Fatalf("ListWork() = %v", err)
	}
	if len(listed) != 1 || listed[0].WorkID != created.WorkID {
		t.Fatalf("ListWork() = %+v, want the claimed work", listed)
	}

	verified, err := h.engine.VerifyRun(h.ctx, VerifyRunInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           "worker-1",
		Contracts:       []string{"unit"},
	})
	if err != nil {
		t.Fatalf("VerifyRun() = %v", err)
	}
	if !verified.Passed || verified.ExitCode != 0 {
		t.Fatalf("VerifyRun() passed=%v exit=%d, want a green run", verified.Passed, verified.ExitCode)
	}
	if !verified.Evidence.ServerIssued {
		t.Fatal("VerifyRun() evidence must be marked server issued")
	}
	if len(verified.ContractIDs) != 1 || verified.ContractIDs[0] != "unit" {
		t.Fatalf("VerifyRun() contracts = %v, want [unit]", verified.ContractIDs)
	}

	reviewStatus := "review"
	submitted, err := h.engine.UpdateWork(h.ctx, UpdateWorkInput{
		WorkID:          verified.Work.WorkID,
		ExpectedVersion: verified.Work.Version,
		Actor:           "worker-1",
		Status:          &reviewStatus,
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) = %v", err)
	}
	if submitted.Status != "review" {
		t.Fatalf("submitted status = %q, want review", submitted.Status)
	}

	reviewed, err := h.engine.ReviewWork(h.ctx, ReviewWorkInput{
		WorkID:          submitted.WorkID,
		ExpectedVersion: submitted.Version,
		Reviewer:        "reviewer-1",
		Verdict:         "approve",
		Summary:         "looks good",
	})
	if err != nil {
		t.Fatalf("ReviewWork() = %v", err)
	}
	if reviewed.Verdict != "approve" {
		t.Fatalf("ReviewWork().Verdict = %q, want approve", reviewed.Verdict)
	}

	completed, err := h.engine.CompleteWork(h.ctx, CompleteWorkInput{
		WorkID:          reviewed.Work.WorkID,
		ExpectedVersion: reviewed.Work.Version,
		Actor:           "lead-1",
		CompletedCommit: "2222222222222222222222222222222222222222",
		AcceptanceResults: []AcceptanceResult{
			{Item: "tests pass", Status: "passed", EvidenceID: verified.Evidence.EvidenceID},
		},
	})
	if err != nil {
		t.Fatalf("CompleteWork() = %v", err)
	}
	if completed.Status != "done" {
		t.Fatalf("completed status = %q, want done", completed.Status)
	}
}

func TestVerifyRunReportsFailedContractsWithoutChangingStatus(t *testing.T) {
	h := newHarness(t)
	h.writeContracts(t)
	h.runner.failCommand("go", []string{"test", "./..."}, 1)

	created := h.createWork(t, "Break the build")
	claimed := h.claim(t, created, "worker-1")

	verified, err := h.engine.VerifyRun(h.ctx, VerifyRunInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           "worker-1",
		Contracts:       []string{"unit"},
	})
	if err != nil {
		t.Fatalf("VerifyRun() = %v", err)
	}
	if verified.Passed {
		t.Fatal("VerifyRun() must report a failing contract")
	}
	if verified.ExitCode == 0 {
		t.Fatal("VerifyRun() must report the failing exit code")
	}
	if verified.Work.Status != "in_progress" {
		t.Fatalf("VerifyRun() status = %q, want in_progress", verified.Work.Status)
	}
	if !verified.Evidence.ServerIssued {
		t.Fatal("VerifyRun() evidence must be marked server issued")
	}
}

func TestCompleteWorkRejectsSelfReview(t *testing.T) {
	h := newHarness(t)
	h.writeContracts(t)

	created := h.createWork(t, "Self reviewed work")
	claimed := h.claim(t, created, "worker-1")
	verified, err := h.engine.VerifyRun(h.ctx, VerifyRunInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           "worker-1",
		Contracts:       []string{"unit"},
	})
	if err != nil {
		t.Fatalf("VerifyRun() = %v", err)
	}
	reviewStatus := "review"
	submitted, err := h.engine.UpdateWork(h.ctx, UpdateWorkInput{
		WorkID:          verified.Work.WorkID,
		ExpectedVersion: verified.Work.Version,
		Actor:           "worker-1",
		Status:          &reviewStatus,
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) = %v", err)
	}
	if _, err := h.engine.ReviewWork(h.ctx, ReviewWorkInput{
		WorkID:          submitted.WorkID,
		ExpectedVersion: submitted.Version,
		Reviewer:        "worker-1",
		Verdict:         "approve",
	}); err == nil {
		t.Fatal("ReviewWork by the owner must fail")
	}
}

func TestRefreshBaseCommitRecordsTheMergeBase(t *testing.T) {
	h := newHarness(t)
	created := h.createWork(t, "Refresh the base commit")
	claimed := h.claim(t, created, "worker-1")

	refreshed, err := h.engine.RefreshBaseCommit(h.ctx, RefreshBaseInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           "worker-1",
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit() = %v", err)
	}
	if refreshed.BaseCommit != h.git.base {
		t.Fatalf("RefreshBaseCommit().BaseCommit = %q, want %q", refreshed.BaseCommit, h.git.base)
	}
}

func TestReadyWorkExcludesConflictingScopes(t *testing.T) {
	h := newHarness(t)
	first := h.createWork(t, "Touch the engine")
	second, err := h.engine.CreateWork(h.ctx, CreateWorkInput{
		ProjectID:  h.project.ID,
		Title:      "Touch the engine again",
		WorkType:   "feature",
		Objective:  "overlapping scope",
		ScopePaths: []string{"hivework/pkg/engine/**"},
		Acceptance: []string{"tests pass"},
		Risk:       "medium",
		Actor:      "lead",
	})
	if err != nil {
		t.Fatalf("CreateWork(second) = %v", err)
	}
	h.claim(t, first, "worker-1")

	ready, err := h.engine.ReadyWork(h.ctx, ReadyWorkInput{
		ProjectID:          h.project.ID,
		ExcludeConflicting: true,
	})
	if err != nil {
		t.Fatalf("ReadyWork() = %v", err)
	}
	for _, item := range ready.Ready {
		if item.WorkID == second.WorkID {
			t.Fatalf("ReadyWork() returned the conflicting work %s", second.WorkID)
		}
	}
	if len(ready.Excluded) == 0 {
		t.Fatal("ReadyWork() must report the conflicting work as excluded")
	}
	if ready.Excluded[0].WorkID != second.WorkID {
		t.Fatalf("ReadyWork().Excluded[0] = %+v, want %s", ready.Excluded[0], second.WorkID)
	}
}

func TestReadyWorkDisjointBatchAvoidsOverlap(t *testing.T) {
	h := newHarness(t)
	if _, err := h.engine.CreateWork(h.ctx, CreateWorkInput{
		ProjectID:  h.project.ID,
		Title:      "Alpha path",
		WorkType:   "feature",
		Objective:  "alpha",
		ScopePaths: []string{"hivework/pkg/engine/**"},
		Acceptance: []string{"tests pass"},
		Risk:       "low",
		Actor:      "lead",
	}); err != nil {
		t.Fatalf("CreateWork(alpha) = %v", err)
	}
	if _, err := h.engine.CreateWork(h.ctx, CreateWorkInput{
		ProjectID:  h.project.ID,
		Title:      "Beta path",
		WorkType:   "feature",
		Objective:  "beta",
		ScopePaths: []string{"hivework/pkg/engine/**"},
		Acceptance: []string{"tests pass"},
		Risk:       "low",
		Actor:      "lead",
	}); err != nil {
		t.Fatalf("CreateWork(beta) = %v", err)
	}
	if _, err := h.engine.CreateWork(h.ctx, CreateWorkInput{
		ProjectID:  h.project.ID,
		Title:      "Gamma path",
		WorkType:   "feature",
		Objective:  "gamma",
		ScopePaths: []string{"hivework/internal/mcpserver/**"},
		Acceptance: []string{"tests pass"},
		Risk:       "low",
		Actor:      "lead",
	}); err != nil {
		t.Fatalf("CreateWork(gamma) = %v", err)
	}

	ready, err := h.engine.ReadyWork(h.ctx, ReadyWorkInput{ProjectID: h.project.ID, DisjointBatch: true})
	if err != nil {
		t.Fatalf("ReadyWork() = %v", err)
	}
	if len(ready.Ready) != 3 {
		t.Fatalf("ReadyWork() returned %d ready items, want 3", len(ready.Ready))
	}
	if len(ready.Batch) != 2 {
		t.Fatalf("ReadyWork() batch = %+v, want two disjoint items", ready.Batch)
	}
	paths := map[string]bool{}
	for _, item := range ready.Batch {
		for _, scope := range item.ScopePaths {
			if paths[scope] {
				t.Fatalf("ReadyWork() batch repeats scope %q", scope)
			}
			paths[scope] = true
		}
	}
}

func TestReadyWorkReportsExpiredLeases(t *testing.T) {
	h := newHarness(t)
	created := h.createWork(t, "Abandoned work")
	h.claim(t, created, "worker-1")
	h.clock.Advance(10 * time.Minute)

	ready, err := h.engine.ReadyWork(h.ctx, ReadyWorkInput{ProjectID: h.project.ID})
	if err != nil {
		t.Fatalf("ReadyWork() = %v", err)
	}
	if len(ready.ExpiredLeases) == 0 {
		t.Fatal("ReadyWork() must report the expired lease")
	}
	if ready.ExpiredLeases[0].WorkID != created.WorkID {
		t.Fatalf("ReadyWork().ExpiredLeases[0] = %+v, want %s", ready.ExpiredLeases[0], created.WorkID)
	}
}

func TestSummaryCountsWorkByStatus(t *testing.T) {
	h := newHarness(t)
	created := h.createWork(t, "Counted work")
	h.claim(t, created, "worker-1")

	summary, err := h.engine.Summary(h.ctx, SummaryInput{ProjectID: h.project.ID})
	if err != nil {
		t.Fatalf("Summary() = %v", err)
	}
	if summary.TotalWork != 1 {
		t.Fatalf("Summary().TotalWork = %d, want 1", summary.TotalWork)
	}
	if summary.WorkCounts["in_progress"] != 1 {
		t.Fatalf("Summary().WorkCounts = %v, want one in_progress item", summary.WorkCounts)
	}
	if len(summary.InProgress) != 1 || summary.InProgress[0].WorkID != created.WorkID {
		t.Fatalf("Summary().InProgress = %+v, want the claimed work", summary.InProgress)
	}
	if len(summary.Domains) != 1 || len(summary.Projects) != 1 {
		t.Fatalf("Summary() domains=%d projects=%d, want one of each", len(summary.Domains), len(summary.Projects))
	}
}
