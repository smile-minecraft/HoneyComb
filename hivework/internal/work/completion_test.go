package work

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func completionReport(work Work, evidence Evidence, passed bool) protocol.CompletionReport {
	return protocol.CompletionReport{
		ID:         "report-1",
		DispatchID: "dispatch-1",
		WorkID:     work.WorkID,
		ProjectID:  work.ProjectID,
		Tier:       protocol.TierSubagent,
		Role:       protocol.RoleWorker,
		Worker:     testActor,
		Outcome:    protocol.CompletionOutcomeSucceeded,
		Summary:    "delivered the change",
		FilesModified: []protocol.ModifiedFile{{
			Path:      "hivework/internal/work/completion.go",
			Change:    protocol.FileChangeAdded,
			Additions: 12,
		}},
		ScopePaths: []string{"hivework/**"},
		VerifyRuns: []protocol.VerifyRunReference{{
			EvidenceID:   evidence.EvidenceID,
			Runner:       "script",
			Passed:       passed,
			ServerIssued: true,
			RecordedAt:   evidence.CreatedAt,
		}},
		CreatedAt: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
	}
}

func TestReportCompletionRecordsServerIssuedEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "completion", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "completion worker")
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	report := completionReport(verified.Work, verified.Evidence, true)

	result, err := f.svc.ReportCompletion(f.ctx, CompletionInput{
		WorkID:          created.WorkID,
		ExpectedVersion: verified.Work.Version,
		Actor:           testActor,
		Report:          report,
	})
	if err != nil {
		t.Fatalf("ReportCompletion() error = %v", err)
	}
	if result.Evidence.Kind != EvidenceCompletion {
		t.Fatalf("evidence kind = %q, want %q", result.Evidence.Kind, EvidenceCompletion)
	}
	if !result.Evidence.ServerIssued {
		t.Fatal("completion evidence must be server issued")
	}
	if got := stringify(result.Evidence.Details["dispatch_id"]); got != "dispatch-1" {
		t.Fatalf("evidence dispatch_id = %q, want dispatch-1", got)
	}
	if result.Work.Version != verified.Work.Version+1 {
		t.Fatalf("work version = %d, want %d", result.Work.Version, verified.Work.Version+1)
	}
	if got := f.countEvents(created.WorkID, EventWorkCompletionReported); got != 1 {
		t.Fatalf("work.completion_reported events = %d, want 1", got)
	}
	rows := f.evidenceRows(created.WorkID)
	if len(rows) == 0 || rows[len(rows)-1].Kind != EvidenceCompletion {
		t.Fatalf("evidence rows = %+v, want the completion row last", rows)
	}
}

func TestReportCompletionRefusesUnknownOrMisquotedEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "completion evidence", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "completion worker")
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})

	unknown := completionReport(verified.Work, verified.Evidence, true)
	unknown.VerifyRuns[0].EvidenceID = "ev-does-not-exist"
	if _, err := f.svc.ReportCompletion(f.ctx, CompletionInput{WorkID: created.WorkID, ExpectedVersion: verified.Work.Version, Actor: testActor, Report: unknown}); err == nil {
		t.Fatal("a report quoting unknown evidence must be refused")
	}

	misquoted := completionReport(verified.Work, verified.Evidence, true)
	misquoted.VerifyRuns[0].ServerIssued = false
	if _, err := f.svc.ReportCompletion(f.ctx, CompletionInput{WorkID: created.WorkID, ExpectedVersion: verified.Work.Version, Actor: testActor, Report: misquoted}); err == nil {
		t.Fatal("a report disagreeing with the server about the evidence must be refused")
	}
	if got := f.countEvents(created.WorkID, EventWorkCompletionReported); got != 0 {
		t.Fatalf("work.completion_reported events = %d, want 0 after refused reports", got)
	}
}

func TestReportCompletionRefusesFilesOutsideScope(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "completion scope", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "completion worker")
	f.git.setDiff(cleanDiff())
	verified := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	report := completionReport(verified.Work, verified.Evidence, true)
	report.FilesModified = append(report.FilesModified, protocol.ModifiedFile{
		Path: "apps/desktop/src/leak.ts", Change: protocol.FileChangeModified, Additions: 1,
	})
	_, err := f.svc.ReportCompletion(f.ctx, CompletionInput{
		WorkID:          created.WorkID,
		ExpectedVersion: verified.Work.Version,
		Actor:           testActor,
		Report:          report,
	})
	structured := expectCode(t, err, CodeScopeViolation)
	if structured.Details["out_of_scope"] == nil {
		t.Fatalf("details = %+v, want the out of scope files named", structured.Details)
	}
}

func TestReportCompletionRefusesUnpassedVerificationClaimedAsPassed(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "completion failed verify", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "completion worker")
	f.git.setDiff(cleanDiff())
	failed := f.verifyWith(claimed, CommandResult{ExitCode: 1, Stderr: "boom"}, VerifyInput{})
	report := completionReport(failed.Work, failed.Evidence, false)
	report.Outcome = protocol.CompletionOutcomeFailed
	report.VerifyRuns[0].Passed = true
	report.VerifyRuns[0].ExitCode = nil
	if _, err := f.svc.ReportCompletion(f.ctx, CompletionInput{
		WorkID:          created.WorkID,
		ExpectedVersion: failed.Work.Version,
		Actor:           testActor,
		Report:          report,
	}); err == nil {
		t.Fatal("a report claiming a failed verification passed must be refused")
	}
}
