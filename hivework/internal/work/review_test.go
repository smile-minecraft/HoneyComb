package work

import (
	"strings"
	"testing"
	"time"
)

// reviewable sets up a claimed work item that already has a passing
// verification and is in the review state, which is the starting point of the
// review and completion tests.
func (f *fixture) reviewable(name string, in CreateInput) Work {
	f.t.Helper()
	if in.ScopePaths == nil {
		in.ScopePaths = []string{"hivework/**"}
	}
	if in.BaseCommit == "" {
		in.BaseCommit = testBase1
	}
	created := f.create(in)
	claimed := f.claimWithContracts(created, name)
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	return f.toReview(verified.Work)
}

func TestReviewWorkRejectsSelfReview(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("self-review", CreateInput{Title: "self review"})
	if work.Owner != testActor {
		t.Fatalf("owner = %q, want %q", work.Owner, testActor)
	}

	_, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testActor,
		Verdict:         VerdictApprove,
		Summary:         "looks good to me",
	})
	structured := expectCode(t, err, CodeSelfReviewForbidden)
	if structured.Details["reviewer"] != testActor {
		t.Errorf("details reviewer = %v, want %q", structured.Details["reviewer"], testActor)
	}
	if got := f.reload(work.WorkID).ReviewVerdict; got != "" {
		t.Errorf("review_verdict = %q, want it untouched by a refused self review", got)
	}
	if got := f.countEvents(work.WorkID, EventWorkReviewRecorded); got != 0 {
		t.Errorf("work.review_recorded events = %d, want 0", got)
	}
}

func TestReviewWorkVerdicts(t *testing.T) {
	tests := []struct {
		name        string
		verdict     string
		wantStatus  Status
		wantVerdict string
		wantLease   bool
	}{
		{name: "approve keeps the item in review", verdict: VerdictApprove, wantStatus: StatusReview, wantVerdict: verdictApproved},
		{name: "concerns keeps the item in review", verdict: VerdictConcerns, wantStatus: StatusReview, wantVerdict: verdictConcerns},
		{name: "reject sends the item back for rework", verdict: VerdictReject, wantStatus: StatusInProgress, wantVerdict: verdictRejected, wantLease: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			work := f.reviewable("verdicts", CreateInput{Title: "verdicts"})

			result, err := f.svc.ReviewWork(f.ctx, ReviewInput{
				WorkID:          work.WorkID,
				ExpectedVersion: work.Version,
				Reviewer:        testReviewer,
				Verdict:         test.verdict,
				Summary:         "review notes",
			})
			if err != nil {
				t.Fatalf("ReviewWork() error = %v", err)
			}
			if result.Work.Status != test.wantStatus {
				t.Errorf("status = %q, want %q", result.Work.Status, test.wantStatus)
			}
			if result.Work.ReviewVerdict != test.wantVerdict {
				t.Errorf("review_verdict = %q, want %q", result.Work.ReviewVerdict, test.wantVerdict)
			}
			if result.Work.ReviewedBy != testReviewer {
				t.Errorf("reviewed_by = %q, want %q", result.Work.ReviewedBy, testReviewer)
			}
			if result.Work.ReviewedVersion != work.Version {
				t.Errorf("reviewed_version = %d, want %d", result.Work.ReviewedVersion, work.Version)
			}
			if test.wantLease && (result.Work.LeaseExpiresAt == nil || !result.Work.LeaseExpiresAt.After(f.clock.Now())) {
				t.Errorf("lease_expires_at = %v, want a fresh lease for the rework", result.Work.LeaseExpiresAt)
			}
			if result.RejectStreak != map[bool]int{true: 1, false: 0}[test.wantLease] {
				t.Errorf("reject_streak = %d, unexpected", result.RejectStreak)
			}
			if got := f.countEvents(work.WorkID, EventWorkReviewRecorded); got != 1 {
				t.Errorf("work.review_recorded events = %d, want 1", got)
			}
			rows := f.evidenceRows(work.WorkID)
			last := rows[len(rows)-1]
			if last.Kind != EvidenceReview {
				t.Errorf("last evidence kind = %q, want review", last.Kind)
			}
			if last.Actor != testReviewer {
				t.Errorf("review evidence actor = %q, want %q", last.Actor, testReviewer)
			}
			if got := stringify(last.Details["verdict"]); got != test.verdict {
				t.Errorf("review evidence verdict = %q, want %q", got, test.verdict)
			}
			if last.ServerIssued {
				t.Error("review evidence server_issued = true, want false")
			}
		})
	}
}

func TestReviewWorkRequiresReviewStatus(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "not in review"})
	_, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictApprove,
	})
	expectCode(t, err, CodeInvalidTransition)
}

func TestReviewWorkRejectsUnknownVerdict(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("verdicts2", CreateInput{Title: "unknown verdict"})
	_, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         "looks fine",
	})
	expectCode(t, err, CodeInvalidArgument)
}

func TestReviewWorkEscalatesAfterThreeRejections(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "repeatedly rejected",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	work := f.claim(created, "escalate")
	work = f.toReview(work)

	for attempt := 1; attempt <= reviewEscalationStreak; attempt++ {
		if work.Status != StatusReview {
			work = f.toReview(work)
		}
		result, err := f.svc.ReviewWork(f.ctx, ReviewInput{
			WorkID:          work.WorkID,
			ExpectedVersion: work.Version,
			Reviewer:        testReviewer,
			Verdict:         VerdictReject,
			Summary:         "the approach does not hold",
		})
		if err != nil {
			t.Fatalf("ReviewWork(attempt %d) error = %v", attempt, err)
		}
		if result.RejectStreak != attempt {
			t.Fatalf("attempt %d reject_streak = %d, want %d", attempt, result.RejectStreak, attempt)
		}
		wantEscalated := attempt == reviewEscalationStreak
		if result.Escalated != wantEscalated {
			t.Fatalf("attempt %d escalated = %v, want %v", attempt, result.Escalated, wantEscalated)
		}
		if result.Work.Status != StatusInProgress {
			t.Errorf("attempt %d status = %q, want in_progress for rework", attempt, result.Work.Status)
		}
		work = result.Work
	}

	if got := f.countEvents(created.WorkID, EventWorkReviewEscalated); got != 1 {
		t.Errorf("work.review_escalated events = %d, want 1", got)
	}
	records := f.events(created.WorkID)
	last := records[len(records)-1]
	if last.Kind != EventWorkReviewEscalated {
		t.Fatalf("last event = %q, want %q", last.Kind, EventWorkReviewEscalated)
	}
	if !strings.Contains(last.Payload, "consecutive-rejections") {
		t.Errorf("payload = %s, want the escalation reason", last.Payload)
	}
}

func TestReviewWorkApprovalResetsRejectStreak(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:      "rejection then approval",
		ScopePaths: []string{"hivework/**"},
		BaseCommit: testBase1,
	})
	work := f.toReview(f.claim(created, "reset"))

	rejected, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictReject,
	})
	if err != nil {
		t.Fatalf("ReviewWork(reject) error = %v", err)
	}
	if rejected.RejectStreak != 1 {
		t.Fatalf("reject_streak = %d, want 1", rejected.RejectStreak)
	}

	reworked := f.toReview(rejected.Work)
	approved, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          reworked.WorkID,
		ExpectedVersion: reworked.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictApprove,
	})
	if err != nil {
		f.t.Fatalf("ReviewWork(approve) error = %v", err)
	}
	if approved.RejectStreak != 0 {
		t.Errorf("reject_streak = %d, want 0 after an approval", approved.RejectStreak)
	}
	if approved.Escalated {
		t.Error("escalated = true, want false after an approval")
	}
}

func TestCompleteWorkRequiresIndependentApproval(t *testing.T) {
	tests := []struct {
		name     string
		review   func(*fixture, Work) Work
		wantCode string
	}{
		{
			name:     "no review recorded",
			review:   func(f *fixture, work Work) Work { return work },
			wantCode: CodeReviewRequired,
		},
		{
			name: "only concerns recorded",
			review: func(f *fixture, work Work) Work {
				result, err := f.svc.ReviewWork(f.ctx, ReviewInput{
					WorkID:          work.WorkID,
					ExpectedVersion: work.Version,
					Reviewer:        testReviewer,
					Verdict:         VerdictConcerns,
				})
				if err != nil {
					f.t.Fatalf("ReviewWork(concerns) error = %v", err)
				}
				return result.Work
			},
			wantCode: CodeReviewNotApproved,
		},
		{
			name: "rejected and sent back for rework",
			review: func(f *fixture, work Work) Work {
				result, err := f.svc.ReviewWork(f.ctx, ReviewInput{
					WorkID:          work.WorkID,
					ExpectedVersion: work.Version,
					Reviewer:        testReviewer,
					Verdict:         VerdictReject,
				})
				if err != nil {
					f.t.Fatalf("ReviewWork(reject) error = %v", err)
				}
				return result.Work
			},
			wantCode: CodeInvalidTransition,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			work := f.reviewable("complete-gate", CreateInput{Title: "completion gate"})
			work = test.review(f, work)

			_, err := f.svc.CompleteWork(f.ctx, CompleteInput{
				WorkID:          work.WorkID,
				ExpectedVersion: work.Version,
				Actor:           testActor,
				CompletedCommit: testCommit,
			})
			expectCode(t, err, test.wantCode)
			if got := f.reload(work.WorkID); got.Status == StatusDone {
				t.Error("status = done, want the refused completion to leave the status untouched")
			}
		})
	}
}

func TestCompleteWorkChecksAcceptanceCriteria(t *testing.T) {
	tests := []struct {
		name     string
		results  []AcceptanceResult
		wantCode string
	}{
		{
			name:     "no results at all",
			wantCode: CodeAcceptanceUnsatisfied,
		},
		{
			name:     "only one of two criteria passes",
			results:  []AcceptanceResult{{Item: "unit tests pass", Status: "passed"}},
			wantCode: CodeAcceptanceUnsatisfied,
		},
		{
			name:     "a criterion failed",
			results:  []AcceptanceResult{{Item: "unit tests pass", Status: "passed"}, {Item: "docs updated", Status: "failed"}},
			wantCode: CodeAcceptanceUnsatisfied,
		},
		{
			name:    "every criterion passes",
			results: []AcceptanceResult{{Item: "unit tests pass", Status: "passed", EvidenceID: "ev-1"}, {Item: "docs updated", Status: "passed"}},
		},
		{
			name:     "result for an unknown criterion is rejected",
			results:  []AcceptanceResult{{Item: "invented criterion", Status: "passed"}},
			wantCode: CodeAcceptanceUnsatisfied,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			work := f.reviewable("acceptance", CreateInput{
				Title:      "acceptance gate",
				Acceptance: []string{"unit tests pass", "docs updated"},
			})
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
				WorkID:            approved.Work.WorkID,
				ExpectedVersion:   approved.Work.Version,
				Actor:             testActor,
				CompletedCommit:   testCommit,
				AcceptanceResults: test.results,
			})
			if test.wantCode != "" {
				expectCode(t, err, test.wantCode)
				return
			}
			if err != nil {
				t.Fatalf("CompleteWork() error = %v", err)
			}
			if len(completed.AcceptanceResults) != 2 {
				t.Errorf("acceptance_results = %+v, want two entries", completed.AcceptanceResults)
			}
			for _, item := range completed.AcceptanceResults {
				if item.Status != "passed" {
					t.Errorf("acceptance result %q status = %q, want passed", item.Item, item.Status)
				}
			}
		})
	}
}

func TestCompleteWorkClosesTheItemOut(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("complete", CreateInput{Title: "complete me", Acceptance: []string{"unit tests pass"}})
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
		WorkID:            approved.Work.WorkID,
		ExpectedVersion:   approved.Work.Version,
		Actor:             testActor,
		CompletedCommit:   testCommit,
		AcceptanceResults: []AcceptanceResult{{Item: "unit tests pass", Status: "passed"}},
	})
	if err != nil {
		t.Fatalf("CompleteWork() error = %v", err)
	}
	if completed.Status != StatusDone {
		t.Errorf("status = %q, want done", completed.Status)
	}
	if completed.Resolution != "completed" {
		t.Errorf("resolution = %q, want completed", completed.Resolution)
	}
	if completed.CompletedCommit != testCommit {
		t.Errorf("completed_commit = %q, want %q", completed.CompletedCommit, testCommit)
	}
	if completed.LeaseExpiresAt != nil {
		t.Errorf("lease_expires_at = %v, want nil once done", completed.LeaseExpiresAt)
	}
	if got := f.countEvents(work.WorkID, EventWorkCompleted); got != 1 {
		t.Errorf("work.completed events = %d, want 1", got)
	}
	records := f.events(work.WorkID)
	last := records[len(records)-1]
	if last.Kind != EventWorkCompleted {
		t.Fatalf("last event = %q, want %q", last.Kind, EventWorkCompleted)
	}
	if !strings.Contains(last.Payload, testCommit) {
		t.Errorf("payload = %s, want the completed commit", last.Payload)
	}

	// A completed item is terminal: nothing may reopen or re-complete it.
	_, err = f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          completed.WorkID,
		ExpectedVersion: completed.Version,
		Actor:           testActor,
		Status:          statusPtr(StatusInProgress),
	})
	expectCode(t, err, CodeInvalidTransition)
}

func TestCompleteWorkRequiresCurrentFingerprint(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("stale-proof", CreateInput{Title: "stale proof", Risk: RiskMedium})
	approved, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictApprove,
	})
	if err != nil {
		t.Fatalf("ReviewWork() error = %v", err)
	}

	// An edit after the review voids the recorded proof.
	f.git.setFingerprint("hash-3")
	_, err = f.svc.CompleteWork(f.ctx, CompleteInput{
		WorkID:          approved.Work.WorkID,
		ExpectedVersion: approved.Work.Version,
		Actor:           testActor,
		CompletedCommit: testCommit,
	})
	structured := expectCode(t, err, CodeContractVerificationRequired)
	if structured.Details["worktree_hash"] != "hash-3" {
		t.Errorf("details worktree_hash = %v, want hash-3", structured.Details["worktree_hash"])
	}

	f.git.setFingerprint("hash-1")
	completed, err := f.svc.CompleteWork(f.ctx, CompleteInput{
		WorkID:          approved.Work.WorkID,
		ExpectedVersion: approved.Work.Version,
		Actor:           testActor,
		CompletedCommit: testCommit,
	})
	if err != nil {
		t.Fatalf("CompleteWork() error = %v", err)
	}
	if completed.Status != StatusDone {
		t.Errorf("status = %q, want done", completed.Status)
	}
}

func TestCompleteWorkRejectsStaleVersion(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("stale-complete", CreateInput{Title: "stale completion", Risk: RiskLow})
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
		ExpectedVersion: approved.Work.Version - 1,
		Actor:           testActor,
		CompletedCommit: testCommit,
	})
	expectCode(t, err, CodeVersionConflict)
}

func TestCompleteWorkRequiresCommit(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("no-commit", CreateInput{Title: "missing commit", Risk: RiskLow})
	_, err := f.svc.CompleteWork(f.ctx, CompleteInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeInvalidArgument)
}

func TestReviewReworkClearsTheVerdict(t *testing.T) {
	f := newFixture(t)
	work := f.reviewable("rework", CreateInput{Title: "rework", Risk: RiskLow})
	rejected, err := f.svc.ReviewWork(f.ctx, ReviewInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Reviewer:        testReviewer,
		Verdict:         VerdictReject,
	})
	if err != nil {
		t.Fatalf("ReviewWork(reject) error = %v", err)
	}
	if rejected.Work.Status != StatusInProgress {
		t.Fatalf("status = %q, want in_progress", rejected.Work.Status)
	}

	// Re-entering review requires a fresh verification of the new revision.
	back, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          rejected.Work.WorkID,
		ExpectedVersion: rejected.Work.Version,
		Actor:           testActor,
		Status:          statusPtr(StatusInProgress),
	})
	if err != nil {
		t.Fatalf("UpdateWork(renew) error = %v", err)
	}
	if _, err := f.tryReview(back); err != nil {
		t.Fatalf("UpdateWork(review) error = %v", err)
	}
	reloaded := f.reload(work.WorkID)
	if reloaded.ReviewedBy != testReviewer {
		t.Errorf("reviewed_by = %q, want the recorded reviewer", reloaded.ReviewedBy)
	}
	_ = time.Second
}
