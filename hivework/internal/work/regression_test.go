package work

import (
	"strings"
	"testing"
)

// testCommit is a full lowercase SHA-1 object id, which is the only shape the
// completion gate accepts for completed_commit.
const testCommit = "abcdef0123456789abcdef0123456789abcdef01"

// TestSelectVerifyContractsWithEmptyChangedPaths covers a worktree whose diff
// against upstream is empty. The changed path set is known and empty, so path
// matching cannot select anything; selecting nothing would deadlock the
// completion gate, because a passing verification is required to finish a work
// item. Every contract is run instead, and a real diff still narrows the
// selection.
func TestSelectVerifyContractsWithEmptyChangedPaths(t *testing.T) {
	contracts := []VerifyContract{
		{ID: "unit", Paths: []string{"hivework/**"}, Command: []string{"go", "test", "./..."}},
		{ID: "ui", Paths: []string{"apps/**"}, Command: []string{"bun", "test"}},
	}

	selected, err := selectVerifyContracts(contracts, nil, true, nil)
	if err != nil {
		t.Fatalf("selectVerifyContracts(empty) error = %v", err)
	}
	if len(selected) != 2 {
		t.Fatalf("selected = %d contracts, want every contract when nothing changed", len(selected))
	}

	selected, err = selectVerifyContracts(contracts, []string{"hivework/internal/work/x.go"}, true, nil)
	if err != nil {
		t.Fatalf("selectVerifyContracts(diff) error = %v", err)
	}
	if len(selected) != 1 || selected[0].ID != "unit" {
		t.Fatalf("selected = %v, want only the covering contract", contractIDs(selected))
	}
}

// TestVerifyRunVerifiesACleanTreeInsteadOfRefusing reproduces the deadlock: a
// work item that already landed its change has an empty diff, and verification
// still has to produce a passing record so the item can be completed.
func TestVerifyRunVerifiesACleanTreeInsteadOfRefusing(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "clean tree", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "clean-tree")
	f.git.setDiff("")

	result := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if !result.Passed {
		t.Fatal("passed = false, want true")
	}
	if got := strings.Join(result.ContractIDs, ","); got != "unit" {
		t.Errorf("contract ids = %q, want unit", got)
	}
	if got := result.Evidence.Details["selection"]; got != verifySelectionNoChanges {
		t.Errorf("evidence details selection = %v, want %q", got, verifySelectionNoChanges)
	}
}

// TestLoadVerifyContractsReportsAMissingDeclaration keeps the declared flag
// false for a worktree that never declared contracts, so callers can tell a
// missing declaration from a declaration that covers nothing.
func TestLoadVerifyContractsReportsAMissingDeclaration(t *testing.T) {
	worktree := t.TempDir()
	contracts, declared, err := loadVerifyContracts(worktree)
	if err != nil {
		t.Fatalf("loadVerifyContracts() error = %v", err)
	}
	if declared {
		t.Error("declared = true, want false for a worktree without a declaration")
	}
	if len(contracts) != 0 {
		t.Errorf("contracts = %v, want none", contractIDs(contracts))
	}
}

// TestVerifyRunNamesTheMissingContractDeclaration reproduces an unusable
// worktree: without the declaration the run must say that the declaration is
// missing and how to produce it, instead of reporting that no contract applies.
func TestVerifyRunNamesTheMissingContractDeclaration(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no contracts", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claim(created, "no-contracts")
	f.git.setDiff(cleanDiff())

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	structured := expectCode(t, err, CodeVerificationUnavailable)
	if !strings.Contains(structured.Message, "declaration") {
		t.Errorf("message = %q, want it to name the missing declaration", structured.Message)
	}
	if declared, ok := structured.Details["declared"].(bool); !ok || declared {
		t.Errorf("details declared = %v, want false", structured.Details["declared"])
	}
	hint, _ := structured.Details["hint"].(string)
	if !strings.Contains(hint, verifyContractsFile) {
		t.Errorf("details hint = %q, want it to point at %s", hint, verifyContractsFile)
	}
}

// TestVerifyRunDistinguishesAnUncoveredChange keeps the two unusable states
// apart: a declaration exists, but no contract governs the changed path.
func TestVerifyRunDistinguishesAnUncoveredChange(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "uncovered", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("uncovered")
	f.writeContracts(worktree, `{
  "version": 1,
  "contracts": [
    {"id": "ui", "name": "ui suite", "paths": ["apps/**"], "command": ["bun", "test"]}
  ]
}`)
	claimed := f.claim(created, "uncovered")
	f.git.setDiff(cleanDiff())

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	structured := expectCode(t, err, CodeVerificationUnavailable)
	if declared, ok := structured.Details["declared"].(bool); !ok || !declared {
		t.Errorf("details declared = %v, want true because the file is readable", structured.Details["declared"])
	}
	if !strings.Contains(strings.ToLower(structured.Message), "changed") {
		t.Errorf("message = %q, want it to point at the changed paths", structured.Message)
	}
}

// TestCompleteWorkRequiresTheReviewedWorktree reproduces an approval that no
// longer describes the tree: the reviewer approved one worktree state, the
// worker then changed the tree and re-ran verification, and the approval must
// not carry over to the new state.
func TestCompleteWorkRequiresTheReviewedWorktree(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("review-binding", CreateInput{Title: "review binding", Risk: RiskMedium})
	approved, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictApprove,
	})
	if err != nil {
		t.Fatalf("ReviewWork() error = %v", err)
	}
	if approved.Evidence.WorktreeHash != "hash-1" {
		t.Errorf("review evidence worktree_hash = %q, want the fingerprint at review time", approved.Evidence.WorktreeHash)
	}

	// The worker edits the tree after the approval and re-runs verification, so
	// a passing record exists for the new fingerprint while the approval is
	// still bound to the old one.
	f.git.setFingerprint("hash-2")
	f.git.setDiff(cleanDiff())
	f.verifyWith(approved.Work, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})

	current := f.reload(work.WorkID)
	_, err = f.svc.CompleteWork(f.ctx, CompleteInput{
		WorkID:          current.WorkID,
		ExpectedVersion: current.Version,
		Actor:           testActor,
		CompletedCommit: testCommit,
	})
	structured := expectCode(t, err, CodeReviewStale)
	if structured.Details["reviewed_worktree_hash"] != "hash-1" {
		t.Errorf("details reviewed_worktree_hash = %v, want hash-1", structured.Details["reviewed_worktree_hash"])
	}
	if structured.Details["worktree_hash"] != "hash-2" {
		t.Errorf("details worktree_hash = %v, want hash-2", structured.Details["worktree_hash"])
	}
	if got := f.reload(work.WorkID); got.Status == StatusDone {
		t.Error("status = done, want the stale approval to leave the item in review")
	}
}

// TestCompleteWorkRequiresAFullCommitSHA reproduces a completion that stored a
// placeholder commit. The value is validated like base_commit.
func TestCompleteWorkRequiresAFullCommitSHA(t *testing.T) {
	malformed := []struct {
		name   string
		commit string
	}{
		{name: "abbreviated sha", commit: "abc1234"},
		{name: "symbolic ref", commit: "HEAD"},
		{name: "revision expression", commit: "main~1"},
		{name: "too short", commit: strings.Repeat("a", 39)},
		{name: "too long", commit: strings.Repeat("a", 41)},
		{name: "non hex", commit: strings.Repeat("z", 40)},
	}
	for _, test := range malformed {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			work := f.reviewable("bad-commit", CreateInput{Title: "bad commit", Risk: RiskLow})
			approved, err := f.svc.ReviewWork(f.ctx, ReviewInput{
				WorkID:          work.WorkID,
				ExpectedVersion: work.Version,
				Reviewer:        testReviewer,
				Verdict:         VerdictApprove,
			})
			if err != nil {
				t.Fatalf("ReviewWork() error = %v", err)
			}

			_, err = f.svc.CompleteWork(f.ctx, CompleteInput{
				WorkID:          approved.Work.WorkID,
				ExpectedVersion: approved.Work.Version,
				Actor:           testActor,
				CompletedCommit: test.commit,
			})
			structured := expectCode(t, err, CodeInvalidArgument)
			if structured.Details["completed_commit"] != test.commit {
				t.Errorf("details completed_commit = %v, want %q", structured.Details["completed_commit"], test.commit)
			}
			if got := f.reload(work.WorkID); got.Status == StatusDone {
				t.Error("status = done, want the refused completion to leave the item in review")
			}
		})
	}
}

// TestCompleteWorkNormalisesAnUppercaseCommitSHA keeps an uppercase object id
// acceptable and stores it lowercase, exactly like base_commit.
func TestCompleteWorkNormalisesAnUppercaseCommitSHA(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("upper-commit", CreateInput{Title: "upper commit", Risk: RiskLow})
	approved, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictApprove,
	})
	if err != nil {
		t.Fatalf("ReviewWork() error = %v", err)
	}

	completed, err := f.svc.CompleteWork(f.ctx, CompleteInput{
		WorkID:          approved.Work.WorkID,
		ExpectedVersion: approved.Work.Version,
		Actor:           testActor,
		CompletedCommit: strings.ToUpper(testCommit),
	})
	if err != nil {
		t.Fatalf("CompleteWork() error = %v", err)
	}
	if completed.CompletedCommit != testCommit {
		t.Errorf("completed_commit = %q, want %q", completed.CompletedCommit, testCommit)
	}
}

// TestReadyWorkSkipsPlans reproduces a dispatch poll that offered a plan for
// claiming: a plan groups tasks, it is never the unit of work.
func TestReadyWorkSkipsPlans(t *testing.T) {
	f := newFixture(t)
	plan := f.create(CreateInput{Title: "plan", Kind: KindPlan})
	task := f.create(CreateInput{Title: "task", ParentID: plan.WorkID})

	ready, err := f.svc.ReadyWork(f.ctx, ReadyInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ReadyWork() error = %v", err)
	}
	if len(ready.Ready) != 1 || ready.Ready[0].WorkID != task.WorkID {
		t.Fatalf("ready = %v, want only the task", readyIDs(ready.Ready))
	}
	for _, item := range ready.Batch {
		if item.Kind == KindPlan {
			t.Errorf("batch contains the plan %q, want tasks only", item.WorkID)
		}
	}
}

// readyIDs lists the identifiers of a ready selection for test messages.
func readyIDs(works []Work) []string {
	ids := make([]string, 0, len(works))
	for _, item := range works {
		ids = append(ids, item.WorkID)
	}
	return ids
}

// TestClaimRequiresEveryDependencyToBeDone reproduces a claim that ignored the
// dependency edges: the dependency gate has to answer with the pending ids
// instead of relying on work_ready being consulted.
func TestClaimRequiresEveryDependencyToBeDone(t *testing.T) {
	f := newFixture(t)
	first := f.create(CreateInput{Title: "first"})
	second := f.create(CreateInput{Title: "second", DependsOn: []string{first.WorkID}})

	worktree := f.worktree("dependency-claim")
	branch := "feat/dependency-claim"
	status := StatusInProgress
	claim := UpdateInput{
		WorkID:          second.WorkID,
		ExpectedVersion: second.Version,
		Actor:           testActor,
		Status:          &status,
		WorktreePath:    &worktree,
		BranchName:      &branch,
	}

	_, err := f.svc.UpdateWork(f.ctx, claim)
	structured := expectCode(t, err, CodeDependenciesUnsatisfied)
	unsatisfied := stringifyList(structured.Details["unsatisfied"])
	if len(unsatisfied) != 1 || unsatisfied[0] != first.WorkID {
		t.Errorf("details unsatisfied = %v, want [%s]", unsatisfied, first.WorkID)
	}
	if got := f.reload(second.WorkID); got.Status != StatusOpen || got.Owner != "" {
		t.Errorf("stored work = %+v, want the refused claim to leave it open and unowned", got)
	}
	if got := f.countEvents(second.WorkID, EventWorkClaimed); got != 0 {
		t.Errorf("work.claimed events = %d, want 0 after a refused claim", got)
	}

	// Once the dependency is done the same claim succeeds.
	if _, err := f.store.DB().ExecContext(f.ctx, "UPDATE work_items SET status = 'done' WHERE work_id = ?", first.WorkID); err != nil {
		t.Fatalf("mark dependency done error = %v", err)
	}
	claimed, err := f.svc.UpdateWork(f.ctx, claim)
	if err != nil {
		t.Fatalf("UpdateWork(claim) error = %v", err)
	}
	if claimed.Status != StatusInProgress || claimed.Owner != testActor {
		t.Errorf("claimed = %+v, want the item in progress for %q", claimed, testActor)
	}
}

// TestErrorDetailsRenderListsReadably keeps a list valued detail from being
// printed as an undelimited run of words.
func TestErrorDetailsRenderListsReadably(t *testing.T) {
	err := newError(CodeAcceptanceFrozen, "acceptance criteria are frozen", map[string]any{
		"accepted_now": []string{"A done", "A tested"},
		"requested":    []string{"sneaky new criterion"},
		"frozen":       true,
	})
	text := err.Error()
	if !strings.Contains(text, `requested=["sneaky new criterion"]`) {
		t.Errorf("error text = %q, want the list rendered as quoted items", text)
	}
	if !strings.Contains(text, `accepted_now=["A done" "A tested"]`) {
		t.Errorf("error text = %q, want every list item quoted", text)
	}
	if strings.Contains(text, "requested=[sneaky") {
		t.Errorf("error text = %q, want the undelimited form gone", text)
	}
}
