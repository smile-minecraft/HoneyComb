package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validDomain() Domain {
	return Domain{
		ID:          "dom_work",
		Slug:        "work",
		Name:        "Work",
		Description: "Professional assistant domain",
		BotProfile:  json.RawMessage(`{"tier":"bot","model":"example"}`),
		CreatedAt:   refTime(),
		UpdatedAt:   refTime(),
	}
}

func validProject() Project {
	return Project{
		ID:          "prj_honeycomb",
		DomainID:    "dom_work",
		CommonDir:   "/repo/.git",
		RootPath:    "/repo",
		Name:        "HoneyComb",
		LeadProfile: json.RawMessage(`{"tier":"lead"}`),
		CreatedAt:   refTime(),
		UpdatedAt:   refTime(),
		LastSeenAt:  refTimePtr(),
	}
}

func validWorktree() Worktree {
	return Worktree{
		ProjectID:    "prj_honeycomb",
		WorktreePath: "/worktrees/honeycomb-1",
		BranchName:   "feat/protocol-contracts",
		GitDir:       "/repo/.git/worktrees/honeycomb-1",
		CreatedAt:    refTime(),
		LastSeenAt:   refTimePtr(),
	}
}

func validReviewRecord() ReviewRecord {
	return ReviewRecord{
		Verdict:         VerdictApprove,
		Reviewer:        "reviewer-1",
		Note:            "contracts look consistent",
		ReviewedAt:      refTime(),
		ReviewedVersion: 3,
	}
}

func validAcceptanceResults() AcceptanceResults {
	return AcceptanceResults{
		RecordedBy: "reviewer-1",
		RecordedAt: refTime(),
		Items: []AcceptanceItemResult{
			{Criterion: "contracts compile", Met: true, EvidenceIDs: []string{"evi_1", "evi_2"}},
			{Criterion: "tests pass", Met: true},
		},
	}
}

func validWorkItem() WorkItem {
	resolution := WorkResolutionCompleted
	return WorkItem{
		ID:                "wrk_item",
		ProjectID:         "prj_honeycomb",
		Kind:              WorkKindTask,
		WorkType:          WorkTypeFeature,
		Title:             "Define shared contracts",
		Status:            WorkStatusReview,
		Resolution:        &resolution,
		Owner:             "worker-1",
		Priority:          PriorityHigh,
		PlanID:            "wrk_plan",
		Objective:         "Freeze the shared protocol",
		NonGoals:          []string{"no storage logic"},
		ContextRefs:       []string{"docs/architecture.md"},
		ScopePaths:        []string{"pkg/protocol/**"},
		Acceptance:        []string{"contracts compile"},
		AcceptanceFrozen:  true,
		Risk:              RiskHigh,
		RequireRepro:      true,
		WorktreePath:      "/worktrees/honeycomb-1",
		BranchName:        "feat/protocol-contracts",
		BaseCommit:        "3f95a95c92f32945c55d5c0179054863d63cb20d",
		CompletedCommit:   "82d1fa508fc6e809dc405e102df3092d8be61d1a",
		WorkerSessionID:   "session-1",
		LeaseExpiresAt:    refTimePtr(),
		MaxVerifyAttempts: 3,
		VerifyAttempts:    1,
		LastErrorSig:      "vet: unused variable",
		SameErrorStreak:   2,
		Review:            newReviewRecordPtr(),
		AcceptanceResults: newAcceptanceResultsPtr(),
		Version:           4,
		CreatedAt:         refTime(),
		UpdatedAt:         refTime(),
		CreatedBy:         "lead-1",
		UpdatedBy:         "worker-1",
	}
}

func newReviewRecordPtr() *ReviewRecord {
	record := validReviewRecord()
	return &record
}

func newAcceptanceResultsPtr() *AcceptanceResults {
	results := validAcceptanceResults()
	return &results
}

func validEvidence() Evidence {
	exitCode := 0
	return Evidence{
		ID:           "evi_1",
		ProjectID:    "prj_honeycomb",
		WorkID:       "wrk_item",
		Kind:         EvidenceTest,
		Actor:        "worker-1",
		ActorModel:   "example-model",
		Summary:      "go test ./pkg/protocol/... passed",
		Command:      "go test ./pkg/protocol/...",
		Output:       "ok",
		OutputPath:   ".tmp/verify.log",
		ExitCode:     &exitCode,
		DurationMs:   1200,
		WorktreeHash: "blake3:abc",
		ServerIssued: true,
		DetailsJSON:  json.RawMessage(`{"runner":"go test"}`),
		CreatedAt:    refTime(),
	}
}

func validRuling() Ruling {
	return Ruling{
		Category:  RulingDiffHygiene,
		Reason:    "test fixture files live next to the contracts",
		Actor:     "worker-1",
		CreatedAt: refTime(),
	}
}

func validKnowledgeEntry() KnowledgeEntry {
	return KnowledgeEntry{
		ID:             7,
		KnowledgeID:    "kn_protocol",
		Layer:          KnowledgeLayerProject,
		DomainID:       "dom_work",
		ProjectID:      "prj_honeycomb",
		Kind:           KnowledgeKindMemory,
		Type:           KnowledgeDecision,
		Title:          "Protocol contract rules",
		Description:    "Rules that keep the shared contracts stable",
		Body:           "Contracts stay dependency free.",
		ScopePaths:     []string{"pkg/protocol/**"},
		Tags:           []string{"protocol", "contract"},
		Pinned:         true,
		Status:         KnowledgeStatusActive,
		CurrentVersion: 2,
		CreatedAt:      refTime(),
		UpdatedAt:      refTime(),
		CreatedBy:      "lead-1",
		UpdatedBy:      "lead-1",
	}
}

func validSignal() Signal {
	return Signal{
		ID:        "sig_1",
		Scope:     SignalScopeProject,
		DomainID:  "dom_work",
		ProjectID: "prj_honeycomb",
		Kind:      SignalKindLesson,
		Content:   "Run gofmt before go vet to keep the cache warm.",
		Status:    SignalStatusOpen,
		Severity:  SignalSeverityInfo,
		WorkID:    "wrk_item",
		Actor:     "worker-1",
		CreatedAt: refTime(),
		UpdatedAt: refTime(),
	}
}

func validApprovalCard() ApprovalCard {
	score := 0.75
	return ApprovalCard{
		ID:        "apr_1",
		Kind:      ApprovalPRMerge,
		Status:    ApprovalStatusPending,
		DomainID:  "dom_work",
		ProjectID: "prj_honeycomb",
		WorkID:    "wrk_item",
		Title:     "Merge protocol contracts",
		Summary:   "All checks are green.",
		DiffURL:   "https://example.test/pr/1",
		Score:     &score,
		Actions: []ApprovalAction{
			{ID: "merge", Label: "Merge", Style: ApprovalActionPrimary},
			{ID: "reject", Label: "Reject", Style: ApprovalActionDanger},
		},
		CreatedBy: "lead-1",
		CreatedAt: refTime(),
		ExpiresAt: refTimePtr(),
	}
}

func TestDomainRecord(t *testing.T) {
	t.Run("valid record round trips", func(t *testing.T) {
		domain := validDomain()
		requireValid(t, domain.Validate())
		out := assertJSONRoundTrip(t, domain)
		requireValid(t, out.Validate())
		if out.Slug != domain.Slug || out.Name != domain.Name {
			t.Fatalf("round trip = %+v, want %+v", out, domain)
		}
	})

	cases := []struct {
		name        string
		mutate      func(*Domain)
		constraints []string
		field       string
	}{
		{name: "missing id", mutate: func(d *Domain) { d.ID = "" }, field: "id"},
		{name: "missing slug", mutate: func(d *Domain) { d.Slug = " " }, field: "slug"},
		{name: "missing name", mutate: func(d *Domain) { d.Name = "" }, field: "name"},
		{name: "broken bot profile", mutate: func(d *Domain) { d.BotProfile = json.RawMessage("{") }, field: "botProfile"},
		{name: "missing createdAt", mutate: func(d *Domain) { d.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updatedAt", mutate: func(d *Domain) { d.UpdatedAt = time.Time{} }, field: "updatedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			domain := validDomain()
			tc.mutate(&domain)
			requireFieldViolation(t, domain.Validate(), tc.field)
		})
	}
}

func TestProjectRecord(t *testing.T) {
	t.Run("valid record round trips", func(t *testing.T) {
		project := validProject()
		requireValid(t, project.Validate())
		out := assertJSONRoundTrip(t, project)
		requireValid(t, out.Validate())
		if out.LastSeenAt == nil || !out.LastSeenAt.Equal(*project.LastSeenAt) {
			t.Fatalf("lastSeenAt round trip = %v", out.LastSeenAt)
		}
	})

	cases := []struct {
		name   string
		mutate func(*Project)
		field  string
	}{
		{name: "missing id", mutate: func(p *Project) { p.ID = "" }, field: "id"},
		{name: "missing domainId", mutate: func(p *Project) { p.DomainID = "" }, field: "domainId"},
		{name: "missing rootPath", mutate: func(p *Project) { p.RootPath = "" }, field: "rootPath"},
		{name: "missing name", mutate: func(p *Project) { p.Name = "" }, field: "name"},
		{name: "broken lead profile", mutate: func(p *Project) { p.LeadProfile = json.RawMessage("[") }, field: "leadProfile"},
		{name: "missing createdAt", mutate: func(p *Project) { p.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updatedAt", mutate: func(p *Project) { p.UpdatedAt = time.Time{} }, field: "updatedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := validProject()
			tc.mutate(&project)
			requireFieldViolation(t, project.Validate(), tc.field)
		})
	}
}

func TestWorktreeRecord(t *testing.T) {
	t.Run("valid record round trips", func(t *testing.T) {
		worktree := validWorktree()
		requireValid(t, worktree.Validate())
		out := assertJSONRoundTrip(t, worktree)
		requireValid(t, out.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*Worktree)
		field  string
	}{
		{name: "missing projectId", mutate: func(w *Worktree) { w.ProjectID = "" }, field: "projectId"},
		{name: "missing worktreePath", mutate: func(w *Worktree) { w.WorktreePath = "" }, field: "worktreePath"},
		{name: "missing branchName", mutate: func(w *Worktree) { w.BranchName = "" }, field: "branchName"},
		{name: "missing createdAt", mutate: func(w *Worktree) { w.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			worktree := validWorktree()
			tc.mutate(&worktree)
			requireFieldViolation(t, worktree.Validate(), tc.field)
		})
	}
}

func TestReviewRecordValidate(t *testing.T) {
	t.Run("valid record round trips", func(t *testing.T) {
		record := validReviewRecord()
		requireValid(t, record.Validate())
		out := assertJSONRoundTrip(t, record)
		requireValid(t, out.Validate())
		if out.Verdict != VerdictApprove {
			t.Fatalf("verdict round trip = %q", out.Verdict)
		}
	})

	cases := []struct {
		name   string
		mutate func(*ReviewRecord)
		field  string
	}{
		{name: "invalid verdict", mutate: func(r *ReviewRecord) { r.Verdict = "lgtm" }, field: "verdict"},
		{name: "empty verdict", mutate: func(r *ReviewRecord) { r.Verdict = "" }, field: "verdict"},
		{name: "missing reviewer", mutate: func(r *ReviewRecord) { r.Reviewer = "" }, field: "reviewer"},
		{name: "missing reviewedAt", mutate: func(r *ReviewRecord) { r.ReviewedAt = time.Time{} }, field: "reviewedAt"},
		{name: "zero reviewedVersion", mutate: func(r *ReviewRecord) { r.ReviewedVersion = 0 }, field: "reviewedVersion"},
		{name: "negative reviewedVersion", mutate: func(r *ReviewRecord) { r.ReviewedVersion = -1 }, field: "reviewedVersion"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := validReviewRecord()
			tc.mutate(&record)
			requireFieldViolation(t, record.Validate(), tc.field)
		})
	}
}

func TestAcceptanceResultsValidate(t *testing.T) {
	t.Run("valid results round trip", func(t *testing.T) {
		results := validAcceptanceResults()
		requireValid(t, results.Validate())
		out := assertJSONRoundTrip(t, results)
		requireValid(t, out.Validate())
		if len(out.Items) != len(results.Items) {
			t.Fatalf("items round trip = %d, want %d", len(out.Items), len(results.Items))
		}
	})

	cases := []struct {
		name   string
		mutate func(*AcceptanceResults)
		field  string
	}{
		{name: "missing recordedBy", mutate: func(a *AcceptanceResults) { a.RecordedBy = "" }, field: "recordedBy"},
		{name: "missing recordedAt", mutate: func(a *AcceptanceResults) { a.RecordedAt = time.Time{} }, field: "recordedAt"},
		{name: "no items", mutate: func(a *AcceptanceResults) { a.Items = nil }, field: "items"},
		{name: "missing criterion", mutate: func(a *AcceptanceResults) { a.Items[0].Criterion = "" }, field: "items[0].criterion"},
		{name: "empty evidence id", mutate: func(a *AcceptanceResults) { a.Items[0].EvidenceIDs = []string{"evi_1", " "} }, field: "items[0].evidenceIds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results := validAcceptanceResults()
			tc.mutate(&results)
			requireFieldViolation(t, results.Validate(), tc.field)
		})
	}
}

func TestWorkItemValidate(t *testing.T) {
	t.Run("valid item round trips", func(t *testing.T) {
		item := validWorkItem()
		requireValid(t, item.Validate())
		out := assertJSONRoundTrip(t, item)
		requireValid(t, out.Validate())
		if out.Version != item.Version || out.Title != item.Title {
			t.Fatalf("round trip = %+v, want %+v", out, item)
		}
	})

	t.Run("json keys follow the work_items columns", func(t *testing.T) {
		raw, err := json.Marshal(validWorkItem())
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		keys := []string{
			"id", "projectId", "kind", "workType", "title", "status", "resolution",
			"owner", "priority", "planId", "objective", "nonGoals", "contextRefs",
			"scopePaths", "acceptance", "acceptanceFrozen", "risk", "requireRepro",
			"worktreePath", "branchName", "baseCommit", "completedCommit",
			"workerSessionId", "leaseExpiresAt", "maxVerifyAttempts", "verifyAttempts",
			"lastErrorSig", "sameErrorStreak", "review", "acceptanceResults",
			"version", "createdAt", "updatedAt", "createdBy", "updatedBy",
		}
		for _, key := range keys {
			if _, ok := decoded[key]; !ok {
				t.Fatalf("marshalled work item is missing the %q key", key)
			}
		}
	})

	t.Run("minimal open item is valid", func(t *testing.T) {
		item := WorkItem{
			ID:        "wrk_min",
			ProjectID: "prj_honeycomb",
			Kind:      WorkKindTask,
			WorkType:  WorkTypeChore,
			Title:     "Minimal item",
			Status:    WorkStatusOpen,
			Priority:  PriorityNormal,
			Risk:      RiskLow,
			Version:   1,
			CreatedAt: refTime(),
			UpdatedAt: refTime(),
			CreatedBy: "lead-1",
			UpdatedBy: "lead-1",
		}
		requireValid(t, item.Validate())
		assertJSONRoundTrip(t, item)
	})

	cases := []struct {
		name   string
		mutate func(*WorkItem)
		field  string
	}{
		{name: "missing id", mutate: func(w *WorkItem) { w.ID = "" }, field: "id"},
		{name: "missing projectId", mutate: func(w *WorkItem) { w.ProjectID = "" }, field: "projectId"},
		{name: "invalid kind", mutate: func(w *WorkItem) { w.Kind = "epic" }, field: "kind"},
		{name: "invalid work type", mutate: func(w *WorkItem) { w.WorkType = "spike" }, field: "workType"},
		{name: "missing title", mutate: func(w *WorkItem) { w.Title = "  " }, field: "title"},
		{name: "invalid status", mutate: func(w *WorkItem) { w.Status = "merged" }, field: "status"},
		{name: "invalid resolution", mutate: func(w *WorkItem) { bad := WorkResolution("halfway"); w.Resolution = &bad }, field: "resolution"},
		{name: "invalid priority", mutate: func(w *WorkItem) { w.Priority = "critical" }, field: "priority"},
		{name: "empty scope path entry", mutate: func(w *WorkItem) { w.ScopePaths = []string{"pkg/protocol/**", ""} }, field: "scopePaths"},
		{name: "invalid risk", mutate: func(w *WorkItem) { w.Risk = "extreme" }, field: "risk"},
		{name: "negative maxVerifyAttempts", mutate: func(w *WorkItem) { w.MaxVerifyAttempts = -1 }, field: "maxVerifyAttempts"},
		{name: "negative verifyAttempts", mutate: func(w *WorkItem) { w.VerifyAttempts = -1 }, field: "verifyAttempts"},
		{name: "negative sameErrorStreak", mutate: func(w *WorkItem) { w.SameErrorStreak = -2 }, field: "sameErrorStreak"},
		{name: "invalid review verdict", mutate: func(w *WorkItem) { w.Review.Verdict = "maybe" }, field: "review.verdict"},
		{name: "review without reviewer", mutate: func(w *WorkItem) { w.Review.Reviewer = "" }, field: "review.reviewer"},
		{name: "results without recordedBy", mutate: func(w *WorkItem) { w.AcceptanceResults.RecordedBy = "" }, field: "acceptanceResults.recordedBy"},
		{name: "results without items", mutate: func(w *WorkItem) { w.AcceptanceResults.Items = nil }, field: "acceptanceResults.items"},
		{name: "zero version", mutate: func(w *WorkItem) { w.Version = 0 }, field: "version"},
		{name: "missing createdAt", mutate: func(w *WorkItem) { w.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updatedAt", mutate: func(w *WorkItem) { w.UpdatedAt = time.Time{} }, field: "updatedAt"},
		{name: "missing createdBy", mutate: func(w *WorkItem) { w.CreatedBy = "" }, field: "createdBy"},
		{name: "missing updatedBy", mutate: func(w *WorkItem) { w.UpdatedBy = "" }, field: "updatedBy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := validWorkItem()
			tc.mutate(&item)
			requireFieldViolation(t, item.Validate(), tc.field)
		})
	}

	t.Run("negative duration is rejected", func(t *testing.T) {
		evidence := validEvidence()
		evidence.DurationMs = -1
		requireFieldViolation(t, evidence.Validate(), "durationMs")
	})
}

func TestEvidenceValidate(t *testing.T) {
	t.Run("valid evidence round trips", func(t *testing.T) {
		evidence := validEvidence()
		requireValid(t, evidence.Validate())
		out := assertJSONRoundTrip(t, evidence)
		requireValid(t, out.Validate())
		if out.ExitCode == nil || *out.ExitCode != 0 {
			t.Fatalf("exit code round trip = %v", out.ExitCode)
		}
	})

	t.Run("every evidence kind is accepted", func(t *testing.T) {
		for _, kind := range EvidenceKindValues() {
			t.Run(string(kind), func(t *testing.T) {
				evidence := validEvidence()
				evidence.Kind = kind
				requireValid(t, evidence.Validate())
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*Evidence)
		field  string
	}{
		{name: "missing id", mutate: func(e *Evidence) { e.ID = "" }, field: "id"},
		{name: "missing projectId", mutate: func(e *Evidence) { e.ProjectID = "" }, field: "projectId"},
		{name: "invalid kind", mutate: func(e *Evidence) { e.Kind = "comment" }, field: "kind"},
		{name: "missing actor", mutate: func(e *Evidence) { e.Actor = "" }, field: "actor"},
		{name: "missing summary", mutate: func(e *Evidence) { e.Summary = "" }, field: "summary"},
		{name: "negative duration", mutate: func(e *Evidence) { e.DurationMs = -5 }, field: "durationMs"},
		{name: "broken details", mutate: func(e *Evidence) { e.DetailsJSON = json.RawMessage("{oops") }, field: "detailsJson"},
		{name: "missing createdAt", mutate: func(e *Evidence) { e.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evidence := validEvidence()
			tc.mutate(&evidence)
			requireFieldViolation(t, evidence.Validate(), tc.field)
		})
	}
}

func TestRulingValidate(t *testing.T) {
	t.Run("valid ruling round trips", func(t *testing.T) {
		ruling := validRuling()
		requireValid(t, ruling.Validate())
		out := assertJSONRoundTrip(t, ruling)
		requireValid(t, out.Validate())
	})

	t.Run("every ruling category is accepted", func(t *testing.T) {
		for _, category := range RulingCategoryValues() {
			t.Run(string(category), func(t *testing.T) {
				ruling := validRuling()
				ruling.Category = category
				requireValid(t, ruling.Validate())
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*Ruling)
		field  string
	}{
		{name: "invalid category", mutate: func(r *Ruling) { r.Category = "vibes" }, field: "category"},
		{name: "empty category", mutate: func(r *Ruling) { r.Category = "" }, field: "category"},
		{name: "missing reason", mutate: func(r *Ruling) { r.Reason = "" }, field: "reason"},
		{name: "missing actor", mutate: func(r *Ruling) { r.Actor = "" }, field: "actor"},
		{name: "missing createdAt", mutate: func(r *Ruling) { r.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ruling := validRuling()
			tc.mutate(&ruling)
			requireFieldViolation(t, ruling.Validate(), tc.field)
		})
	}
}

func TestKnowledgeEntryValidate(t *testing.T) {
	t.Run("valid entry round trips", func(t *testing.T) {
		entry := validKnowledgeEntry()
		requireValid(t, entry.Validate())
		out := assertJSONRoundTrip(t, entry)
		requireValid(t, out.Validate())
		if out.ID != entry.ID || out.KnowledgeID != entry.KnowledgeID {
			t.Fatalf("round trip = %+v, want %+v", out, entry)
		}
	})

	t.Run("global layer needs no scope ids", func(t *testing.T) {
		entry := validKnowledgeEntry()
		entry.Layer = KnowledgeLayerGlobal
		entry.DomainID = ""
		entry.ProjectID = ""
		requireValid(t, entry.Validate())
	})

	t.Run("domain layer needs a domain id", func(t *testing.T) {
		entry := validKnowledgeEntry()
		entry.Layer = KnowledgeLayerDomain
		entry.ProjectID = ""
		requireValid(t, entry.Validate())

		entry.DomainID = ""
		requireFieldViolation(t, entry.Validate(), "domainId")
	})

	cases := []struct {
		name   string
		mutate func(*KnowledgeEntry)
		field  string
	}{
		{name: "zero id", mutate: func(k *KnowledgeEntry) { k.ID = 0 }, field: "id"},
		{name: "negative id", mutate: func(k *KnowledgeEntry) { k.ID = -1 }, field: "id"},
		{name: "missing knowledgeId", mutate: func(k *KnowledgeEntry) { k.KnowledgeID = "" }, field: "knowledgeId"},
		{name: "invalid layer", mutate: func(k *KnowledgeEntry) { k.Layer = "team" }, field: "layer"},
		{name: "project layer without project id", mutate: func(k *KnowledgeEntry) { k.ProjectID = "" }, field: "projectId"},
		{name: "invalid kind", mutate: func(k *KnowledgeEntry) { k.Kind = "note" }, field: "kind"},
		{name: "invalid type", mutate: func(k *KnowledgeEntry) { k.Type = "rumour" }, field: "type"},
		{name: "missing title", mutate: func(k *KnowledgeEntry) { k.Title = "" }, field: "title"},
		{name: "empty tag", mutate: func(k *KnowledgeEntry) { k.Tags = []string{"protocol", ""} }, field: "tags"},
		{name: "invalid status", mutate: func(k *KnowledgeEntry) { k.Status = "draft" }, field: "status"},
		{name: "zero currentVersion", mutate: func(k *KnowledgeEntry) { k.CurrentVersion = 0 }, field: "currentVersion"},
		{name: "missing createdAt", mutate: func(k *KnowledgeEntry) { k.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updatedAt", mutate: func(k *KnowledgeEntry) { k.UpdatedAt = time.Time{} }, field: "updatedAt"},
		{name: "missing createdBy", mutate: func(k *KnowledgeEntry) { k.CreatedBy = "" }, field: "createdBy"},
		{name: "missing updatedBy", mutate: func(k *KnowledgeEntry) { k.UpdatedBy = "" }, field: "updatedBy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := validKnowledgeEntry()
			tc.mutate(&entry)
			requireFieldViolation(t, entry.Validate(), tc.field)
		})
	}
}

func TestSignalValidate(t *testing.T) {
	t.Run("valid signal round trips", func(t *testing.T) {
		signal := validSignal()
		requireValid(t, signal.Validate())
		out := assertJSONRoundTrip(t, signal)
		requireValid(t, out.Validate())
		if out.Content != signal.Content {
			t.Fatalf("content round trip = %q", out.Content)
		}
	})

	t.Run("content length boundary", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
			bad     bool
		}{
			{name: "empty", content: "", bad: true},
			{name: "single rune", content: "x", bad: false},
			{name: "ascii limit", content: strings.Repeat("a", MaxSignalContentRunes), bad: false},
			{name: "ascii over limit", content: strings.Repeat("a", MaxSignalContentRunes+1), bad: true},
			{name: "multibyte at limit", content: strings.Repeat("\u871c", MaxSignalContentRunes), bad: false},
			{name: "multibyte over limit", content: strings.Repeat("\u871c", MaxSignalContentRunes+1), bad: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				signal := validSignal()
				signal.Content = tc.content
				err := signal.Validate()
				if !tc.bad {
					requireValid(t, err)
					assertJSONRoundTrip(t, signal)
					return
				}
				if tc.content == "" {
					requireFieldViolation(t, err, "content")
					return
				}
				ve := requireFieldViolation(t, err, "content")
				if !strings.Contains(ve.Error(), "at most") {
					t.Fatalf("error should mention the rune limit, got: %v", ve.Error())
				}
			})
		}
	})

	t.Run("scope coherence", func(t *testing.T) {
		global := validSignal()
		global.Scope = SignalScopeGlobal
		global.DomainID = ""
		global.ProjectID = ""
		requireValid(t, global.Validate())

		domainSignal := validSignal()
		domainSignal.Scope = SignalScopeDomain
		requireValid(t, domainSignal.Validate())
		domainSignal.DomainID = ""
		requireFieldViolation(t, domainSignal.Validate(), "domainId")
	})

	cases := []struct {
		name   string
		mutate func(*Signal)
		field  string
	}{
		{name: "missing id", mutate: func(s *Signal) { s.ID = "" }, field: "id"},
		{name: "invalid scope", mutate: func(s *Signal) { s.Scope = "team" }, field: "scope"},
		{name: "project scope without project id", mutate: func(s *Signal) { s.ProjectID = "" }, field: "projectId"},
		{name: "invalid kind", mutate: func(s *Signal) { s.Kind = "praise" }, field: "kind"},
		{name: "invalid status", mutate: func(s *Signal) { s.Status = "archived" }, field: "status"},
		{name: "invalid severity", mutate: func(s *Signal) { s.Severity = "fatal" }, field: "severity"},
		{name: "missing createdAt", mutate: func(s *Signal) { s.CreatedAt = time.Time{} }, field: "createdAt"},
		{name: "missing updatedAt", mutate: func(s *Signal) { s.UpdatedAt = time.Time{} }, field: "updatedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signal := validSignal()
			tc.mutate(&signal)
			requireFieldViolation(t, signal.Validate(), tc.field)
		})
	}
}

func TestApprovalCardValidate(t *testing.T) {
	t.Run("pending card round trips", func(t *testing.T) {
		card := validApprovalCard()
		requireValid(t, card.Validate())
		out := assertJSONRoundTrip(t, card)
		requireValid(t, out.Validate())
		if out.Score == nil || *out.Score != *card.Score {
			t.Fatalf("score round trip = %v", out.Score)
		}
	})

	t.Run("resolved card needs a resolution timestamp", func(t *testing.T) {
		card := validApprovalCard()
		card.Status = ApprovalStatusApproved
		card.ResolvedBy = "human-1"
		card.ResolvedAction = "merge"
		requireFieldViolation(t, card.Validate(), "resolvedAt")

		resolvedAt := refTimePtr()
		card.ResolvedAt = resolvedAt
		requireValid(t, card.Validate())
		assertJSONRoundTrip(t, card)
	})

	t.Run("pending card must not carry a resolution timestamp", func(t *testing.T) {
		card := validApprovalCard()
		card.ResolvedAt = refTimePtr()
		requireFieldViolation(t, card.Validate(), "resolvedAt")
	})

	t.Run("resolution before creation is rejected", func(t *testing.T) {
		card := validApprovalCard()
		card.Status = ApprovalStatusRejected
		earlier := refTime().Add(-time.Hour)
		card.ResolvedAt = &earlier
		requireFieldViolation(t, card.Validate(), "resolvedAt")
	})

	cases := []struct {
		name   string
		mutate func(*ApprovalCard)
		field  string
	}{
		{name: "missing id", mutate: func(c *ApprovalCard) { c.ID = "" }, field: "id"},
		{name: "invalid kind", mutate: func(c *ApprovalCard) { c.Kind = "high_five" }, field: "kind"},
		{name: "invalid status", mutate: func(c *ApprovalCard) { c.Status = "deferred" }, field: "status"},
		{name: "missing title", mutate: func(c *ApprovalCard) { c.Title = "" }, field: "title"},
		{name: "invalid action style", mutate: func(c *ApprovalCard) { c.Actions[1].Style = "ghost" }, field: "actions[1].style"},
		{name: "action without label", mutate: func(c *ApprovalCard) { c.Actions[0].Label = "" }, field: "actions[0].label"},
		{name: "action without id", mutate: func(c *ApprovalCard) { c.Actions[0].ID = "" }, field: "actions[0].id"},
		{name: "missing createdBy", mutate: func(c *ApprovalCard) { c.CreatedBy = "" }, field: "createdBy"},
		{name: "missing createdAt", mutate: func(c *ApprovalCard) { c.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := validApprovalCard()
			tc.mutate(&card)
			requireFieldViolation(t, card.Validate(), tc.field)
		})
	}
}

func TestDomainEnums(t *testing.T) {
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "WorkKind", check: func(t *testing.T) {
			assertEnumAccessors(t, workKinds, WorkKindValues, WorkKind.IsValid, WorkKind.Validate)
		}},
		{name: "WorkType", check: func(t *testing.T) {
			assertEnumAccessors(t, workTypes, WorkTypeValues, WorkType.IsValid, WorkType.Validate)
		}},
		{name: "WorkStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, workStatuses, WorkStatusValues, WorkStatus.IsValid, WorkStatus.Validate)
		}},
		{name: "WorkResolution", check: func(t *testing.T) {
			assertEnumAccessors(t, workResolutions, WorkResolutionValues, WorkResolution.IsValid, WorkResolution.Validate)
		}},
		{name: "RiskLevel", check: func(t *testing.T) {
			assertEnumAccessors(t, riskLevels, RiskLevelValues, RiskLevel.IsValid, RiskLevel.Validate)
		}},
		{name: "ReviewVerdict", check: func(t *testing.T) {
			assertEnumAccessors(t, reviewVerdicts, ReviewVerdictValues, ReviewVerdict.IsValid, ReviewVerdict.Validate)
		}},
		{name: "EvidenceKind", check: func(t *testing.T) {
			assertEnumAccessors(t, evidenceKinds, EvidenceKindValues, EvidenceKind.IsValid, EvidenceKind.Validate)
		}},
		{name: "RulingCategory", check: func(t *testing.T) {
			assertEnumAccessors(t, rulingCategories, RulingCategoryValues, RulingCategory.IsValid, RulingCategory.Validate)
		}},
		{name: "KnowledgeLayer", check: func(t *testing.T) {
			assertEnumAccessors(t, knowledgeLayers, KnowledgeLayerValues, KnowledgeLayer.IsValid, KnowledgeLayer.Validate)
		}},
		{name: "KnowledgeKind", check: func(t *testing.T) {
			assertEnumAccessors(t, knowledgeKinds, KnowledgeKindValues, KnowledgeKind.IsValid, KnowledgeKind.Validate)
		}},
		{name: "KnowledgeType", check: func(t *testing.T) {
			assertEnumAccessors(t, knowledgeTypes, KnowledgeTypeValues, KnowledgeType.IsValid, KnowledgeType.Validate)
		}},
		{name: "KnowledgeStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, knowledgeStatuses, KnowledgeStatusValues, KnowledgeStatus.IsValid, KnowledgeStatus.Validate)
		}},
		{name: "SignalScope", check: func(t *testing.T) {
			assertEnumAccessors(t, signalScopes, SignalScopeValues, SignalScope.IsValid, SignalScope.Validate)
		}},
		{name: "SignalStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, signalStatuses, SignalStatusValues, SignalStatus.IsValid, SignalStatus.Validate)
		}},
		{name: "SignalSeverity", check: func(t *testing.T) {
			assertEnumAccessors(t, signalSeverities, SignalSeverityValues, SignalSeverity.IsValid, SignalSeverity.Validate)
		}},
		{name: "SignalKind", check: func(t *testing.T) {
			assertEnumAccessors(t, signalKinds, SignalKindValues, SignalKind.IsValid, SignalKind.Validate)
		}},
		{name: "ApprovalKind", check: func(t *testing.T) {
			assertEnumAccessors(t, approvalKinds, ApprovalKindValues, ApprovalKind.IsValid, ApprovalKind.Validate)
		}},
		{name: "ApprovalStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, approvalStatuses, ApprovalStatusValues, ApprovalStatus.IsValid, ApprovalStatus.Validate)
		}},
		{name: "ApprovalActionStyle", check: func(t *testing.T) {
			assertEnumAccessors(t, approvalActionStyles, ApprovalActionStyleValues,
				ApprovalActionStyle.IsValid, ApprovalActionStyle.Validate)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}
}
