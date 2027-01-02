package work

import (
	"strings"
	"testing"
)

func TestCreateWorkDefaults(t *testing.T) {
	f := newFixture(t)

	created, err := f.svc.CreateWork(f.ctx, CreateInput{
		ProjectID:   f.project,
		Title:       "  add work service  ",
		Objective:   "state machine",
		ScopePaths:  []string{"hivework/internal/work/**", "hivework/internal/work/**", " docs/** "},
		Acceptance:  []string{"b", "a", "b"},
		NonGoals:    []string{"editing go.mod"},
		Actor:       testActor,
		WorkType:    WorkTypeBugfix,
		ContextRefs: []string{".project-doc/spec.md"},
	})
	if err != nil {
		t.Fatalf("CreateWork() error = %v", err)
	}

	if created.Status != StatusOpen {
		t.Errorf("status = %q, want open", created.Status)
	}
	if created.Version != 1 {
		t.Errorf("version = %d, want 1", created.Version)
	}
	if created.Title != "add work service" {
		t.Errorf("title = %q, want trimmed", created.Title)
	}
	if created.Kind != KindTask {
		t.Errorf("kind = %q, want task", created.Kind)
	}
	if created.Priority != PriorityNormal {
		t.Errorf("priority = %q, want normal", created.Priority)
	}
	if !created.RequireRepro {
		t.Error("require_repro = false, want true for a bugfix")
	}
	if created.AcceptanceFrozen {
		t.Error("acceptance_frozen = true, want false while open")
	}
	if got, want := len(created.ScopePaths), 2; got != want {
		t.Errorf("scope_paths = %v (len %d), want %d deduplicated entries", created.ScopePaths, got, want)
	}
	if got, want := strings.Join(created.Acceptance, ","), "b,a"; got != want {
		t.Errorf("acceptance = %q, want %q preserving input order", got, want)
	}
	if got := f.eventKinds(created.WorkID); len(got) != 1 || got[0] != EventWorkCreated {
		t.Errorf("events = %v, want [%s]", got, EventWorkCreated)
	}

	detail, err := f.svc.GetWork(f.ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork() error = %v", err)
	}
	if len(detail.Evidence) != 0 {
		t.Errorf("evidence = %d rows, want 0", len(detail.Evidence))
	}
	if len(detail.Dependents) != 0 {
		t.Errorf("dependents = %v, want none", detail.Dependents)
	}
}

func TestCreateWorkRequireReproDefaults(t *testing.T) {
	tests := []struct {
		name     string
		workType string
		explicit *bool
		want     bool
	}{
		{name: "bugfix defaults to repro", workType: WorkTypeBugfix, want: true},
		{name: "feature defaults to no repro", workType: WorkTypeFeature, want: false},
		{name: "explicit opt out wins", workType: WorkTypeBugfix, explicit: boolPtr(false), want: false},
		{name: "explicit opt in wins", workType: WorkTypeDocs, explicit: boolPtr(true), want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			created, err := f.svc.CreateWork(f.ctx, CreateInput{
				ProjectID:    f.project,
				Title:        "repro default",
				WorkType:     test.workType,
				RequireRepro: test.explicit,
				Actor:        testActor,
			})
			if err != nil {
				t.Fatalf("CreateWork() error = %v", err)
			}
			if created.RequireRepro != test.want {
				t.Errorf("require_repro = %v, want %v", created.RequireRepro, test.want)
			}
		})
	}
}

func TestCreateWorkRejectsInvalidInput(t *testing.T) {
	base := CreateInput{ProjectID: testProjectID, Title: "valid", Actor: testActor}
	tests := []struct {
		name   string
		mutate func(*CreateInput)
		code   string
	}{
		{name: "missing actor", mutate: func(in *CreateInput) { in.Actor = "  " }, code: CodeInvalidArgument},
		{name: "missing project", mutate: func(in *CreateInput) { in.ProjectID = "" }, code: CodeInvalidArgument},
		{name: "missing title", mutate: func(in *CreateInput) { in.Title = "   " }, code: CodeInvalidArgument},
		{name: "unknown kind", mutate: func(in *CreateInput) { in.Kind = "epic" }, code: CodeInvalidArgument},
		{name: "unknown work type", mutate: func(in *CreateInput) { in.WorkType = "spike" }, code: CodeInvalidArgument},
		{name: "unknown priority", mutate: func(in *CreateInput) { in.Priority = "urgent" }, code: CodeInvalidArgument},
		{name: "unknown risk", mutate: func(in *CreateInput) { in.Risk = "extreme" }, code: CodeInvalidArgument},
		{name: "zero max verify attempts", mutate: func(in *CreateInput) { in.MaxVerifyAttempts = intPtr(0) }, code: CodeInvalidArgument},
		{name: "unknown dependency", mutate: func(in *CreateInput) { in.DependsOn = []string{"work-missing"} }, code: CodeNotFound},
		{name: "unknown parent", mutate: func(in *CreateInput) { in.ParentID = "work-missing" }, code: CodeNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			input := base
			input.ProjectID = f.project
			eventsBefore := f.countRows("event_log")
			test.mutate(&input)
			if _, err := f.svc.CreateWork(f.ctx, input); err != nil {
				expectCode(t, err, test.code)
			} else {
				t.Fatalf("CreateWork() error = nil, want code %s", test.code)
			}
			if rows := f.countRows("work_items"); rows != 0 {
				t.Errorf("work_items rows = %d, want 0 after a rejected create", rows)
			}
			if rows := f.countRows("event_log"); rows != eventsBefore {
				t.Errorf("event_log rows = %d, want %d after a rejected create", rows, eventsBefore)
			}
		})
	}
}

func TestCreateWorkRejectsUnknownProject(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.CreateWork(f.ctx, CreateInput{
		ProjectID: "proj-missing",
		Title:     "orphan",
		Actor:     testActor,
	})
	expectCode(t, err, CodeNotFound)
}

func TestUpdateWorkRejectsStaleVersion(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "optimistic lock"})

	title := "first writer wins"
	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Title:           &title,
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}
	if updated.Version != created.Version+1 {
		t.Fatalf("version = %d, want %d", updated.Version, created.Version+1)
	}

	stale := "stale writer"
	_, err = f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Title:           &stale,
	})
	structured := expectCode(t, err, CodeVersionConflict)
	if structured.Details["current_version"] != created.Version+1 {
		t.Errorf("details current_version = %v, want %d", structured.Details["current_version"], created.Version+1)
	}
	if got := f.reload(created.WorkID); got.Title != "first writer wins" {
		t.Errorf("title = %q, want the first writer's value", got.Title)
	}
}

func TestUpdateWorkRejectsMissingExpectedVersion(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "needs a version"})
	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{WorkID: created.WorkID, Actor: testActor, Title: stringPtr("x")})
	expectCode(t, err, CodeInvalidArgument)
}

func TestUpdateWorkRollsBackGateFailure(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "atomic gates", Risk: RiskHigh, BaseCommit: testBase1})
	claimed := f.claim(created, "atomic")

	eventsBefore := len(f.events(created.WorkID))
	evidenceBefore := f.countRows("evidence")

	status := StatusReview
	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Status:          &status,
		Title:           stringPtr("must not be persisted"),
		Evidence:        []EvidenceInput{{Kind: EvidenceVerify, Summary: "client asserted pass", ExitCode: intPtr(0)}},
	})
	expectCode(t, err, CodeContractVerificationRequired)

	if got := f.reload(claimed.WorkID); got.Version != claimed.Version {
		t.Errorf("version = %d, want %d after a rolled back gate", got.Version, claimed.Version)
	}
	if got := f.reload(claimed.WorkID).Title; got != "atomic gates" {
		t.Errorf("title = %q, want the round trip to be rolled back", got)
	}
	if got := len(f.events(created.WorkID)); got != eventsBefore {
		t.Errorf("events = %d, want %d after a rolled back gate", got, eventsBefore)
	}
	if got := f.countRows("evidence"); got != evidenceBefore {
		t.Errorf("evidence rows = %d, want %d after a rolled back gate", got, evidenceBefore)
	}
}

func TestUpdateWorkBumpsVersionAndEventOnce(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "version bump"})

	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:            created.WorkID,
		ExpectedVersion:   created.Version,
		Actor:             "worker-c",
		Objective:         stringPtr("tightened objective"),
		Priority:          stringPtr(PriorityHigh),
		Risk:              stringPtr("HIGH"),
		MaxVerifyAttempts: intPtr(4),
		NonGoals:          stringsPtr([]string{"b", "a", "b"}),
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}
	if updated.Version != 2 {
		t.Errorf("version = %d, want 2", updated.Version)
	}
	if updated.UpdatedBy != "worker-c" {
		t.Errorf("updated_by = %q, want worker-c", updated.UpdatedBy)
	}
	if updated.Risk != RiskHigh {
		t.Errorf("risk = %q, want normalised high", updated.Risk)
	}
	if updated.Priority != PriorityHigh {
		t.Errorf("priority = %q, want high", updated.Priority)
	}
	if updated.MaxVerifyAttempts == nil || *updated.MaxVerifyAttempts != 4 {
		t.Errorf("max_verify_attempts = %v, want 4", updated.MaxVerifyAttempts)
	}
	if got, want := strings.Join(updated.NonGoals, ","), "a,b"; got != want {
		t.Errorf("non_goals = %q, want %q", got, want)
	}
	if got := f.countEvents(created.WorkID, EventWorkUpdated); got != 1 {
		t.Errorf("work.updated events = %d, want 1", got)
	}
}

func TestListWorkFilters(t *testing.T) {
	f := newFixture(t)
	first := f.create(CreateInput{Title: "first", ScopePaths: []string{"a/**"}})
	second := f.create(CreateInput{Title: "second", ParentID: first.WorkID})
	claimed := f.claim(second, "second")

	all, err := f.svc.ListWork(f.ctx, ListInput{ProjectID: f.project})
	if err != nil {
		t.Fatalf("ListWork() error = %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListWork() returned %d items, want 2", len(all))
	}

	open, err := f.svc.ListWork(f.ctx, ListInput{Statuses: []Status{StatusOpen}})
	if err != nil {
		t.Fatalf("ListWork(open) error = %v", err)
	}
	if len(open) != 1 || open[0].WorkID != first.WorkID {
		t.Fatalf("ListWork(open) = %v, want only the first work item", open)
	}

	owned, err := f.svc.ListWork(f.ctx, ListInput{Owner: testActor})
	if err != nil {
		t.Fatalf("ListWork(owner) error = %v", err)
	}
	if len(owned) != 1 || owned[0].WorkID != claimed.WorkID {
		t.Fatalf("ListWork(owner) = %v, want only the claimed work item", owned)
	}

	children, err := f.svc.ListWork(f.ctx, ListInput{ParentID: first.WorkID})
	if err != nil {
		t.Fatalf("ListWork(parent) error = %v", err)
	}
	if len(children) != 1 || children[0].WorkID != second.WorkID {
		t.Fatalf("ListWork(parent) = %v, want only the child", children)
	}

	page, err := f.svc.ListWork(f.ctx, ListInput{Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].WorkID != all[1].WorkID {
		t.Fatalf("second page: %v %v", page, err)
	}

	_, err = f.svc.ListWork(f.ctx, ListInput{Offset: -1})
	expectCode(t, err, CodeInvalidArgument)

	limited, err := f.svc.ListWork(f.ctx, ListInput{Limit: 1})
	if err != nil {
		t.Fatalf("ListWork(limit) error = %v", err)
	}
	if len(limited) != 1 {
		t.Fatalf("ListWork(limit) returned %d items, want 1", len(limited))
	}

	_, err = f.svc.ListWork(f.ctx, ListInput{Statuses: []Status{"bogus"}})
	expectCode(t, err, CodeInvalidArgument)
}

func TestAddDependencyAndCycleGuard(t *testing.T) {
	f := newFixture(t)
	alpha := f.create(CreateInput{Title: "alpha"})
	beta := f.create(CreateInput{Title: "beta"})

	linked, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          beta.WorkID,
		DependsOn:       alpha.WorkID,
		ExpectedVersion: beta.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("AddDependency() error = %v", err)
	}
	if len(linked.DependsOn) != 1 || linked.DependsOn[0] != alpha.WorkID {
		t.Fatalf("depends_on = %v, want [%s]", linked.DependsOn, alpha.WorkID)
	}
	if got := f.countEvents(beta.WorkID, EventWorkDependencyAdded); got != 1 {
		t.Errorf("work.dependency_added events = %d, want 1", got)
	}

	// Adding the same edge again is a no-op that still bumps the version.
	repeated, err := f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          beta.WorkID,
		DependsOn:       alpha.WorkID,
		ExpectedVersion: linked.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("AddDependency(repeat) error = %v", err)
	}
	if got := f.countEvents(beta.WorkID, EventWorkDependencyAdded); got != 1 {
		t.Errorf("work.dependency_added events = %d, want 1 after a repeated edge", got)
	}

	_, err = f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          alpha.WorkID,
		DependsOn:       beta.WorkID,
		ExpectedVersion: alpha.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeDependencyCycle)

	_, err = f.svc.AddDependency(f.ctx, DependencyInput{
		WorkID:          alpha.WorkID,
		DependsOn:       alpha.WorkID,
		ExpectedVersion: alpha.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeDependencyCycle)

	removed, err := f.svc.RemoveDependency(f.ctx, DependencyInput{
		WorkID:          beta.WorkID,
		DependsOn:       alpha.WorkID,
		ExpectedVersion: repeated.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RemoveDependency() error = %v", err)
	}
	if len(removed.DependsOn) != 0 {
		t.Errorf("depends_on = %v, want none", removed.DependsOn)
	}
	if got := f.countEvents(beta.WorkID, EventWorkDependencyRemoved); got != 1 {
		t.Errorf("work.dependency_removed events = %d, want 1", got)
	}
}

func TestRefreshBaseCommit(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "base refresh", BaseCommit: testBase0})
	claimed := f.claim(created, "base")
	if claimed.BaseCommit != testBase0 {
		t.Fatalf("base_commit = %q, want %s", claimed.BaseCommit, testBase0)
	}

	f.git.setUpstream(testBase2)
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
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 1 {
		t.Errorf("work.base_refreshed events = %d, want 1", got)
	}
	refreshedEvent := ""
	for _, record := range f.events(claimed.WorkID) {
		if record.Kind == EventWorkBaseRefreshed {
			refreshedEvent = record.Payload
		}
	}
	if !strings.Contains(refreshedEvent, testBase2) {
		t.Errorf("base refresh payload = %s, want the new base commit", refreshedEvent)
	}

	// A second refresh on an unchanged upstream emits no extra event.
	again, err := f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          refreshed.WorkID,
		ExpectedVersion: refreshed.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit(repeat) error = %v", err)
	}
	if again.BaseCommit != testBase2 {
		t.Errorf("base_commit = %q, want %s", again.BaseCommit, testBase2)
	}
	if got := f.countEvents(claimed.WorkID, EventWorkBaseRefreshed); got != 1 {
		t.Errorf("work.base_refreshed events = %d, want 1 after an unchanged refresh", got)
	}
}

func TestRefreshBaseCommitWithoutWorktreeIsANoop(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no worktree", BaseCommit: testBase0})
	f.git.setUpstreamErr(newError(CodeFingerprintUnavailable, "no upstream ref found for worktree", nil))
	refreshed, err := f.svc.RefreshBaseCommit(f.ctx, RefreshBaseInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
	})
	if err != nil {
		t.Fatalf("RefreshBaseCommit() error = %v, want a no-op", err)
	}
	if refreshed.BaseCommit != testBase0 {
		t.Errorf("base_commit = %q, want the untouched value", refreshed.BaseCommit)
	}
	if got := f.countEvents(created.WorkID, EventWorkBaseRefreshed); got != 0 {
		t.Errorf("work.base_refreshed events = %d, want 0", got)
	}
	if calls := f.git.diffCalls; len(calls) != 0 {
		t.Errorf("git diff calls = %v, want none", calls)
	}
}

func TestImportedLeasePrecision(t *testing.T) {
	got, err := parseStamp("2026-12-18T17:53:21.097Z")
	if err != nil || formatStamp(got) != "2026-12-18T17:53:21.097000Z" {
		t.Fatalf("legacy lease: %v %v", got, err)
	}

	f := newFixture(t)
	created := f.create(CreateInput{Title: "legacy lease row"})
	if _, err := f.store.DB().ExecContext(f.ctx,
		`UPDATE work_items SET lease_expires_at = ? WHERE work_id = ?`,
		"2026-12-18T17:53:21.097Z", created.WorkID,
	); err != nil {
		t.Fatalf("update legacy lease: %v", err)
	}
	listed, err := f.svc.ListWork(f.ctx, ListInput{})
	if err != nil {
		t.Fatalf("ListWork() with legacy millisecond lease error = %v", err)
	}
	if len(listed) != 1 || listed[0].LeaseExpiresAt == nil || formatStamp(*listed[0].LeaseExpiresAt) != "2026-12-18T17:53:21.097000Z" {
		t.Fatalf("listed = %+v, want normalized lease", listed)
	}
}
