package protocol

import (
	"strings"
	"testing"
)

// testCompletionReport returns a completion report that validates as it stands.
func testCompletionReport() CompletionReport {
	exit := 0
	return CompletionReport{
		ID:         "report_1",
		DispatchID: "disp_1",
		WorkID:     "work_1",
		ProjectID:  "proj_1",
		PlanID:     "plan_1",
		Tier:       TierSubagent,
		Role:       RoleWorker,
		Worker:     "workbee",
		SessionID:  "sess_1",
		Outcome:    CompletionOutcomeSucceeded,
		Summary:    "added the quota availability contract and its tests",
		FilesModified: []ModifiedFile{
			{Path: "pkg/protocol/quota.go", Change: FileChangeAdded, Additions: 210},
			{Path: "pkg/protocol/capabilities.go", Change: FileChangeModified, Additions: 30, Deletions: 4},
		},
		ScopePaths: []string{"pkg/protocol/**"},
		VerifyRuns: []VerifyRunReference{{
			EvidenceID:   "ev_1",
			Runner:       "script",
			Script:       "verify",
			Passed:       true,
			ExitCode:     &exit,
			ServerIssued: true,
			RecordedAt:   refTime(),
		}},
		BranchName:     "feat/schema-protocol-foundation",
		WorktreePath:   "/worktrees/honeycomb-1",
		HeadCommit:     "4dc2870b2590344ba81f5e86b385642170dc8084",
		PullRequestURL: "https://example.test/pr/1",
		FollowUps:      []string{"wire the storage governor in the daemon"},
		CreatedAt:      refTime(),
	}
}

func TestCompletionEnums(t *testing.T) {
	t.Run("CompletionOutcome", func(t *testing.T) {
		assertEnumAccessors(t, completionOutcomes, CompletionOutcomeValues,
			CompletionOutcome.IsValid, CompletionOutcome.Validate)
	})
	t.Run("FileChangeKind", func(t *testing.T) {
		assertEnumAccessors(t, fileChangeKinds, FileChangeKindValues,
			FileChangeKind.IsValid, FileChangeKind.Validate)
	})
}

func TestCompletionReportValidate(t *testing.T) {
	t.Run("a complete report validates", func(t *testing.T) {
		requireValid(t, testCompletionReport().Validate())
	})

	t.Run("the dispatch and the task are required", func(t *testing.T) {
		for _, field := range []string{"id", "dispatchId", "workId", "projectId", "worker", "summary"} {
			report := testCompletionReport()
			switch field {
			case "id":
				report.ID = ""
			case "dispatchId":
				report.DispatchID = ""
			case "workId":
				report.WorkID = ""
			case "projectId":
				report.ProjectID = ""
			case "worker":
				report.Worker = ""
			case "summary":
				report.Summary = ""
			}
			requireFieldViolation(t, report.Validate(), field)
		}
	})

	t.Run("an unknown outcome is refused", func(t *testing.T) {
		report := testCompletionReport()
		report.Outcome = "shipped"
		requireFieldViolation(t, report.Validate(), "outcome")
	})

	t.Run("a blocked run says what it waits for", func(t *testing.T) {
		report := testCompletionReport()
		report.Outcome = CompletionOutcomeBlocked
		requireFieldViolation(t, report.Validate(), "blockedReason")
		report.BlockedReason = "the migration needs a person to approve it"
		requireValid(t, report.Validate())
	})

	t.Run("a non blocked run carries no blocked reason", func(t *testing.T) {
		report := testCompletionReport()
		report.BlockedReason = "waiting"
		requireFieldViolation(t, report.Validate(), "blockedReason")
	})

	t.Run("a duplicate changed file is refused", func(t *testing.T) {
		report := testCompletionReport()
		report.FilesModified = append(report.FilesModified, ModifiedFile{
			Path: "pkg/protocol/quota.go", Change: FileChangeModified, Additions: 1,
		})
		requireFieldViolation(t, report.Validate(), "filesModified[2].path")
	})

	t.Run("a renamed file carries its previous path", func(t *testing.T) {
		report := testCompletionReport()
		report.FilesModified = []ModifiedFile{{Path: "pkg/protocol/quota_v2.go", Change: FileChangeRenamed}}
		requireFieldViolation(t, report.Validate(), "filesModified[0].previousPath")
		report.FilesModified[0].PreviousPath = "pkg/protocol/quota.go"
		requireValid(t, report.Validate())
	})

	t.Run("a file path must stay inside the worktree", func(t *testing.T) {
		report := testCompletionReport()
		report.FilesModified = []ModifiedFile{{Path: "../outside.go", Change: FileChangeModified}}
		requireFieldViolation(t, report.Validate(), "filesModified[0].path")
		report.FilesModified = []ModifiedFile{{Path: "/absolute/path.go", Change: FileChangeModified}}
		requireFieldViolation(t, report.Validate(), "filesModified[0].path")
	})

	t.Run("a duplicate verification run is refused", func(t *testing.T) {
		report := testCompletionReport()
		report.VerifyRuns = append(report.VerifyRuns, report.VerifyRuns[0])
		requireFieldViolation(t, report.Validate(), "verifyRuns[1].evidenceId")
	})

	t.Run("a passed verification run exited zero", func(t *testing.T) {
		failure := 1
		report := testCompletionReport()
		report.VerifyRuns[0].ExitCode = &failure
		requireFieldViolation(t, report.Validate(), "verifyRuns[0].exitCode")
		report = testCompletionReport()
		report.VerifyRuns[0].Passed = false
		report.VerifyRuns[0].ExitCode = &failure
		requireValid(t, report.Validate())
	})

	t.Run("a pull request link is an http url", func(t *testing.T) {
		report := testCompletionReport()
		report.PullRequestURL = "file:///etc/passwd"
		requireFieldViolation(t, report.Validate(), "pullRequestUrl")
	})

	t.Run("an empty follow up is refused", func(t *testing.T) {
		report := testCompletionReport()
		report.FollowUps = []string{"send the message"}
		_ = report
		report.FollowUps = []string{"   "}
		requireFieldViolation(t, report.Validate(), "followUps[0]")
	})

	t.Run("a report without a time is refused", func(t *testing.T) {
		report := testCompletionReport()
		report.CreatedAt = zeroRefTime()
		requireFieldViolation(t, report.Validate(), "createdAt")
	})
}

func TestCompletionReportScopeViolations(t *testing.T) {
	t.Run("files outside the scope are named", func(t *testing.T) {
		report := testCompletionReport()
		report.ScopePaths = []string{"pkg/protocol/**"}
		report.FilesModified = []ModifiedFile{
			{Path: "pkg/protocol/quota.go", Change: FileChangeModified},
			{Path: "honeycomb/internal/acp/registry.go", Change: FileChangeModified},
			{Path: "README.md", Change: FileChangeModified},
		}
		violations := report.ScopeViolations()
		if len(violations) != 2 {
			t.Fatalf("violations = %+v", violations)
		}
		if violations[0] != "README.md" || violations[1] != "honeycomb/internal/acp/registry.go" {
			t.Fatalf("violations should be sorted, got %+v", violations)
		}
	})

	t.Run("a named file or folder scope covers what it names", func(t *testing.T) {
		report := testCompletionReport()
		report.ScopePaths = []string{"docs/cli.md", "honeycomb/internal/acp"}
		report.FilesModified = []ModifiedFile{
			{Path: "docs/cli.md", Change: FileChangeModified},
			{Path: "docs/cli-two.md", Change: FileChangeModified},
			{Path: "honeycomb/internal/acp/registry.go", Change: FileChangeModified},
		}
		violations := report.ScopeViolations()
		if len(violations) != 1 || violations[0] != "docs/cli-two.md" {
			t.Fatalf("violations = %+v", violations)
		}
	})

	t.Run("a report without a declared scope has no violations", func(t *testing.T) {
		report := testCompletionReport()
		report.ScopePaths = nil
		if violations := report.ScopeViolations(); len(violations) != 0 {
			t.Fatalf("violations = %+v", violations)
		}
	})

	t.Run("a rename out of the scope is a violation", func(t *testing.T) {
		report := testCompletionReport()
		report.ScopePaths = []string{"pkg/protocol/**"}
		report.FilesModified = []ModifiedFile{{
			Path: "pkg/protocol/quota.go", PreviousPath: "internal/legacy/quota.go", Change: FileChangeRenamed,
		}}
		if violations := report.ScopeViolations(); len(violations) != 1 {
			t.Fatalf("violations = %+v", violations)
		}
	})
}

func TestCompletionReportVerifyPassed(t *testing.T) {
	t.Run("a passed server issued run is the evidence a review needs", func(t *testing.T) {
		report := testCompletionReport()
		if !report.VerifyPassed() {
			t.Fatalf("VerifyPassed() = false")
		}
	})

	t.Run("a run the caller issued itself is not evidence", func(t *testing.T) {
		report := testCompletionReport()
		report.VerifyRuns[0].ServerIssued = false
		if report.VerifyPassed() {
			t.Fatalf("a run the run itself issued should not count")
		}
	})

	t.Run("a failed run is not evidence", func(t *testing.T) {
		report := testCompletionReport()
		report.VerifyRuns[0].Passed = false
		if report.VerifyPassed() {
			t.Fatalf("a failed run should not count")
		}
	})

	t.Run("a report without a run has no evidence", func(t *testing.T) {
		report := testCompletionReport()
		report.VerifyRuns = nil
		if report.VerifyPassed() {
			t.Fatalf("a report without a verify run has no evidence")
		}
	})
}

func TestCompletionReportJSONRoundTrip(t *testing.T) {
	report := testCompletionReport()
	out := assertJSONRoundTrip(t, report)
	requireValid(t, out.Validate())
	if len(out.FilesModified) != len(report.FilesModified) {
		t.Fatalf("round trip lost files: %+v", out.FilesModified)
	}
	if !out.VerifyPassed() {
		t.Fatalf("round trip lost the verification run")
	}
	if out.DispatchID != report.DispatchID || out.WorkID != report.WorkID {
		t.Fatalf("round trip lost the dispatch link: %+v", out)
	}
}

func TestVerifyRunReferenceValidate(t *testing.T) {
	exit := 2
	t.Run("a failed run with a non zero exit validates", func(t *testing.T) {
		run := VerifyRunReference{
			EvidenceID: "ev_1",
			Runner:     "go-test",
			Passed:     false,
			ExitCode:   &exit,
			RecordedAt: refTime(),
		}
		requireValid(t, run.Validate())
	})

	t.Run("a failed run with a zero exit is refused", func(t *testing.T) {
		zero := 0
		run := VerifyRunReference{
			EvidenceID: "ev_1",
			Runner:     "go-test",
			Passed:     false,
			ExitCode:   &zero,
			RecordedAt: refTime(),
		}
		requireFieldViolation(t, run.Validate(), "exitCode")
	})

	t.Run("a run names its evidence and its runner", func(t *testing.T) {
		run := VerifyRunReference{Runner: "script", RecordedAt: refTime()}
		requireFieldViolation(t, run.Validate(), "evidenceId")
		run = VerifyRunReference{EvidenceID: "ev_1", RecordedAt: refTime()}
		requireFieldViolation(t, run.Validate(), "runner")
		run = VerifyRunReference{EvidenceID: "ev_1", Runner: "script"}
		requireFieldViolation(t, run.Validate(), "recordedAt")
	})
}

func TestModifiedFileValidate(t *testing.T) {
	t.Run("a previous path is only for a rename", func(t *testing.T) {
		file := ModifiedFile{Path: "a.go", Change: FileChangeModified, PreviousPath: "b.go"}
		requireFieldViolation(t, file.Validate(), "previousPath")
	})

	t.Run("line counts must not be negative", func(t *testing.T) {
		file := ModifiedFile{Path: "a.go", Change: FileChangeModified, Additions: -1}
		requireFieldViolation(t, file.Validate(), "additions")
		file = ModifiedFile{Path: "a.go", Change: FileChangeModified, Deletions: -1}
		requireFieldViolation(t, file.Validate(), "deletions")
	})

	t.Run("an unknown change kind is refused", func(t *testing.T) {
		file := ModifiedFile{Path: "a.go", Change: "touched"}
		requireFieldViolation(t, file.Validate(), "change")
	})

	t.Run("a path with surrounding whitespace is refused", func(t *testing.T) {
		file := ModifiedFile{Path: " a.go", Change: FileChangeModified}
		ve := requireFieldViolation(t, file.Validate(), "path")
		if !strings.Contains(ve.Fields[0].Message, "whitespace") {
			t.Fatalf("message = %q", ve.Fields[0].Message)
		}
	})
}
