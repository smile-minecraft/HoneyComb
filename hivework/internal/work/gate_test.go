package work

import (
	"strings"
	"testing"
)

// tryReview requests the review transition and returns the raw error, so gate
// tests can assert on the rejection code.
func (f *fixture) tryReview(work Work, evidence ...EvidenceInput) (Work, error) {
	f.t.Helper()
	status := StatusReview
	return f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           testActor,
		Status:          &status,
		Evidence:        evidence,
	})
}

// toReview moves a work item into review and fails the test when a gate
// refuses, which is the setup step of the review and completion tests.
func (f *fixture) toReview(work Work, evidence ...EvidenceInput) Work {
	f.t.Helper()
	updated, err := f.tryReview(work, evidence...)
	if err != nil {
		f.t.Fatalf("UpdateWork(review) error = %v", err)
	}
	return updated
}

func TestReviewGateRequiresVerificationForHighRisk(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "high risk",
		Risk:       RiskHigh,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "high-risk")

	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeContractVerificationRequired)
	if structured.Details["worktree_hash"] != "hash-1" {
		t.Errorf("details worktree_hash = %v, want hash-1", structured.Details["worktree_hash"])
	}
	if structured.Details["risk"] != RiskHigh {
		t.Errorf("details risk = %v, want high", structured.Details["risk"])
	}

	// Declaring a contract and running the server side verification unblocks
	// the gate.
	f.writeContracts(claimed.WorktreePath, unitContractsJSON)
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if !verified.Passed {
		t.Fatal("verification passed = false, want true")
	}
	reviewed := f.toReview(verified.Work)
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateInvalidatesEvidenceAfterEdit(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "fingerprint bound",
		Risk:       RiskMedium,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claimWithContracts(created, "fingerprint")
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if verified.WorktreeHash != "hash-1" {
		t.Fatalf("worktree_hash = %q, want hash-1", verified.WorktreeHash)
	}

	// Any edit after the run changes the fingerprint and voids the evidence.
	f.git.setFingerprint("hash-2")
	_, err := f.tryReview(verified.Work)
	structured := expectCode(t, err, CodeContractVerificationRequired)
	if structured.Details["worktree_hash"] != "hash-2" {
		t.Errorf("details worktree_hash = %v, want hash-2", structured.Details["worktree_hash"])
	}

	f.git.setFingerprint("hash-1")
	if _, err := f.tryReview(verified.Work); err != nil {
		t.Fatalf("UpdateWork(review) error = %v, want the recorded evidence to apply again", err)
	}
}

func TestReviewGateContractOverrideRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "override",
		Risk:       RiskCritical,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "override")

	_, err := f.tryReview(claimed)
	expectCode(t, err, CodeContractVerificationRequired)

	reviewed, err := f.tryReview(claimed, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "verification suite is unavailable on this host",
		Details: map[string]any{"topic": TopicContractOverride, "decision": "ship without the contract run", "cost_if_wrong": "a defect reaches main"},
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateReproChainRequiresAFailureFirst(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "bugfix needs a repro",
		WorkType:   WorkTypeBugfix,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	if !created.RequireRepro {
		t.Fatal("require_repro = false, want true for a bugfix")
	}
	claimed := f.claimWithContracts(created, "repro-only-pass")
	f.git.setDiff(cleanDiff())

	// A passing run alone is not a reproduction chain.
	passedOnly := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	_, err := f.tryReview(passedOnly.Work)
	structured := expectCode(t, err, CodeReproChainRequired)
	if structured.Details["worktree_hash"] != "hash-1" {
		t.Errorf("details worktree_hash = %v, want hash-1", structured.Details["worktree_hash"])
	}
}

func TestReviewGateReproChainAcceptsReproduceThenFix(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "bugfix with a repro",
		WorkType:   WorkTypeBugfix,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claimWithContracts(created, "repro-chain")
	f.git.setDiff(cleanDiff())

	failing := f.verifyWith(claimed, CommandResult{ExitCode: 1, Stdout: failingOutput}, VerifyInput{Kind: EvidenceRepro})
	if failing.Passed {
		t.Fatal("reproduction passed = true, want a failure")
	}
	if failing.WorktreeHash != "hash-1" {
		t.Fatalf("reproduction hash = %q, want hash-1", failing.WorktreeHash)
	}

	f.git.setFingerprint("hash-2")
	fixed := f.verifyWith(failing.Work, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if !fixed.Passed || fixed.WorktreeHash != "hash-2" {
		t.Fatalf("fixed run = %+v, want a pass on hash-2", fixed)
	}
	reviewed := f.toReview(fixed.Work)
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateReproChainNeedsDifferentTree(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "repro on the same tree proves nothing",
		WorkType:   WorkTypeBugfix,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claimWithContracts(created, "same-tree")
	f.git.setDiff(cleanDiff())

	failing := f.verifyWith(claimed, CommandResult{ExitCode: 1, Stdout: failingOutput}, VerifyInput{Kind: EvidenceRepro})
	passed := f.verifyWith(failing.Work, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if passed.WorktreeHash != failing.WorktreeHash {
		t.Fatalf("hashes differ = %q and %q, want the same tree", failing.WorktreeHash, passed.WorktreeHash)
	}
	_, err := f.tryReview(passed.Work)
	expectCode(t, err, CodeReproChainRequired)
}

func TestReviewGateReproOverrideRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "repro waived",
		WorkType:   WorkTypeBugfix,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claimWithContracts(created, "repro-override")
	f.git.setDiff(cleanDiff())
	passed := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})

	reviewed, err := f.tryReview(passed.Work, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "the defect is not reproducible in isolation",
		Details: map[string]any{"topic": TopicReproOverride, "rationale": "state corruption seen only in production"},
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateBaseBehindUpstream(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "stale base",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "stale-base")

	f.git.setUpstream(testBase2)
	f.git.markAncestor(testBase1, testBase2)
	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeBaseBehindUpstream)
	if structured.Details["upstream_base"] != testBase2 {
		t.Errorf("details upstream_base = %v, want %s", structured.Details["upstream_base"], testBase2)
	}
	if structured.Details["base_commit"] != testBase1 {
		t.Errorf("details base_commit = %v, want %s", structured.Details["base_commit"], testBase1)
	}

	refreshed, err := f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit() error = %v", err)
	}
	reviewed := f.toReview(refreshed)
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateRewrittenBaseIsNotBehind(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "divergent base",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "divergent")
	f.git.setUpstream(testBase2)
	// testBase1 is not an ancestor of testBase2, so the branch was rewritten rather
	// than left behind and the gate allows it.
	reviewed := f.toReview(claimed)
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateMissingBaseCommitIsTreatedAsBehind(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no base recorded", ScopePaths: []string{"hivework/**"}})
	claimed := f.claim(created, "no-base")
	f.git.setUpstream(testBase9)

	_, err := f.tryReview(claimed)
	expectCode(t, err, CodeBaseBehindUpstream)
}

func TestReviewGateHygieneViolationRequiresRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "bypass directive",
		ScopePaths: []string{"hivework/internal/work/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "hygiene")
	f.git.setDiff(diffFor("hivework/internal/work/service_test.go", "	//nolint:errcheck"))

	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeDiffHygieneViolation)
	violations, ok := structured.Details["violations"].([]HygieneViolation)
	if !ok || len(violations) != 1 {
		t.Fatalf("details violations = %v, want one violation", structured.Details["violations"])
	}
	if violations[0].Kind != "nolint" {
		t.Errorf("violation kind = %q, want nolint", violations[0].Kind)
	}

	reviewed, err := f.tryReview(claimed, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "the suppression is required by a third party generator",
		Details: map[string]any{"topic": TopicDiffHygiene, "decision": "accept the directive"},
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateScopeViolationRequiresRuling(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "out of scope change",
		ScopePaths: []string{"hivework/internal/work/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "scope")
	f.git.setDiff(diffFor("hivework/go.mod", "// module bump"))

	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeScopeViolation)
	outOfScope, ok := structured.Details["out_of_scope"].([]string)
	if !ok || len(outOfScope) != 1 || outOfScope[0] != "hivework/go.mod" {
		t.Fatalf("details out_of_scope = %v, want [hivework/go.mod]", structured.Details["out_of_scope"])
	}

	reviewed, err := f.tryReview(claimed, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "the module file must change with this work",
		Details: map[string]any{"topic": TopicScopeOverride, "decision": "extend the scope"},
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}
}

func TestReviewGateRequiresWorktreePath(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no worktree", ScopePaths: []string{"hivework/**"}})
	claimed, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Status:          statusPtr(StatusInProgress),
	})
	if err != nil {
		t.Fatalf("UpdateWork(claim) error = %v", err)
	}
	if claimed.WorktreePath != "" {
		t.Fatalf("worktree_path = %q, want empty", claimed.WorktreePath)
	}
	_, err = f.tryReview(claimed)
	expectCode(t, err, CodeInvalidArgument)
}

func TestReviewGateRulingTopicNormalisation(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "topic spellings",
		Risk:       RiskHigh,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "topics")

	reviewed, err := f.tryReview(claimed, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "override granted",
		Details: map[string]any{"topic": "Contract_Override"},
	})
	if err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	if reviewed.Status != StatusReview {
		t.Errorf("status = %q, want review", reviewed.Status)
	}

	// A ruling for a different gate must not waive this one.
	other := f.create(CreateInput{
		Title:      "unrelated ruling",
		Risk:       RiskHigh,
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	otherClaimed := f.claim(other, "unrelated")
	_, err = f.tryReview(otherClaimed, EvidenceInput{
		Kind:    EvidenceRuling,
		Summary: "something else entirely",
		Details: map[string]any{"topic": TopicDiffHygiene},
	})
	expectCode(t, err, CodeContractVerificationRequired)
}

func TestHygieneScanRejectsAddedGolangSkip(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "skipped test",
		ScopePaths: []string{"hivework/internal/work/**"},
		BaseCommit: testBase1,
	})
	claimed := f.claim(created, "skip")
	f.git.setDiff(diffFor("hivework/internal/work/service_test.go", `t.Skip("later")`))

	_, err := f.tryReview(claimed)
	structured := expectCode(t, err, CodeDiffHygieneViolation)
	violations, _ := structured.Details["violations"].([]HygieneViolation)
	if len(violations) != 1 || violations[0].Kind != "t-skip" {
		t.Fatalf("violations = %+v, want one t-skip violation", violations)
	}
	if !strings.Contains(violations[0].Text, "t.Skip") {
		t.Errorf("violation text = %q, want the added line", violations[0].Text)
	}
}

func TestCreateWorkValidatesBaseCommitSHA(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name      string
		base      string
		wantError bool
	}{
		{name: "empty allowed", base: ""},
		{name: "sha1 hex allowed", base: testBase1},
		{name: "sha1 uppercase normalized", base: strings.Repeat("A", 40)},
		{name: "sha256 hex allowed", base: strings.Repeat("b", 64)},
		{name: "symbolic HEAD rejected", base: "HEAD", wantError: true},
		{name: "branch ref rejected", base: "main", wantError: true},
		{name: "revision expression rejected", base: "HEAD~1", wantError: true},
		{name: "flag injection rejected", base: "--output=/tmp/x", wantError: true},
		{name: "short sha rejected", base: "deadbeef", wantError: true},
		{name: "non-hex rejected", base: "base-1", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			created, err := f.svc.CreateWork(f.ctx, CreateInput{
				ProjectID:  f.project,
				Title:      "base-" + tt.name,
				Actor:      testActor,
				BaseCommit: tt.base,
			})
			if tt.wantError {
				expectCode(t, err, CodeInvalidArgument)
				return
			}
			if err != nil {
				t.Fatalf("CreateWork(%q) error = %v", tt.base, err)
			}
			if created.BaseCommit != strings.ToLower(strings.TrimSpace(tt.base)) {
				t.Errorf("BaseCommit = %q, want %q", created.BaseCommit, strings.ToLower(strings.TrimSpace(tt.base)))
			}
		})
	}
}

func TestReviewGateScansUpstreamBaseWhenBaseCommitIsAhead(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "ahead base commit",
		ScopePaths: []string{"hivework/internal/work/**"},
		BaseCommit: testBase2,
	})
	claimed := f.claim(created, "ahead-base")

	f.git.setUpstream(testBase1)
	f.git.markAncestor(testBase1, testBase2)
	f.git.setDiff(diffFor("unrelated/secret.go", "package secret"))

	_, err := f.tryReview(claimed)
	expectCode(t, err, CodeScopeViolation)

	if len(f.git.diffCalls) == 0 || f.git.diffCalls[len(f.git.diffCalls)-1] != testBase1 {
		t.Fatalf("diff calls = %v, want last call against upstream base %s", f.git.diffCalls, testBase1)
	}
}

func TestReviewGateScansUpstreamBaseWhenBaseCommitIsDivergent(t *testing.T) {
	f := newFixture(t)
	orphanBase := strings.Repeat("c", 40)
	created := f.create(CreateInput{
		Title:      "divergent base commit",
		ScopePaths: []string{"hivework/internal/work/**"},
		BaseCommit: orphanBase,
	})
	claimed := f.claimWithContracts(created, "divergent-base")

	f.git.setUpstream(testBase1)
	// Neither commit is an ancestor of the other (orphan/divergent base).
	f.git.setDiff(diffFor("unrelated/secret.go", "package secret"))

	_, err := f.tryReview(claimed)
	expectCode(t, err, CodeScopeViolation)

	if len(f.git.diffCalls) == 0 || f.git.diffCalls[len(f.git.diffCalls)-1] != testBase1 {
		t.Fatalf("review diff calls = %v, want last call against upstream base %s", f.git.diffCalls, testBase1)
	}

	// VerifyRun must also diff against upstreamBase rather than the orphan base.
	f.git.diffCalls = nil
	f.runner.set(unitContractCommand, CommandResult{ExitCode: 0, Stdout: "ok"})
	f.git.setDiff(diffFor("hivework/internal/work/a.go", "package work"))
	if _, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	}); err != nil {
		t.Fatalf("VerifyRun() error = %v", err)
	}
	if len(f.git.diffCalls) == 0 || f.git.diffCalls[len(f.git.diffCalls)-1] != testBase1 {
		t.Fatalf("verify diff calls = %v, want last call against upstream base %s", f.git.diffCalls, testBase1)
	}
}
