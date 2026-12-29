package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hiveWorkFixture is a real HiveWork engine in a temporary directory together
// with the adapter that serves the hivework_* tools from it. Nothing is read
// from or written to the user's home directory.
type hiveWorkFixture struct {
	t        *testing.T
	ctx      context.Context
	engine   engine.Engine
	adapter  *HiveWorkAdapter
	domain   engine.Domain
	projects map[string]engine.Project
}

// newHiveWorkFixture opens an engine over a temporary database and registers
// two projects so a cross-project refusal has somewhere to point.
func newHiveWorkFixture(t *testing.T) *hiveWorkFixture {
	t.Helper()
	ctx := context.Background()
	eng, err := engine.Open(ctx, filepath.Join(t.TempDir(), "hivework.db"))
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	domain, err := eng.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: "capbroker", Name: "Capbroker"})
	if err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	fixture := &hiveWorkFixture{
		t:        t,
		ctx:      ctx,
		engine:   eng,
		adapter:  NewHiveWorkHandlers(eng),
		domain:   domain,
		projects: make(map[string]engine.Project),
	}
	for _, projectID := range []string{"proj-alpha", "proj-beta"} {
		root := filepath.Join(t.TempDir(), projectID)
		project, err := eng.RegisterProject(ctx, engine.RegisterProjectInput{
			ProjectID: projectID,
			DomainID:  domain.ID,
			CommonDir: filepath.Join(root, ".git"),
			RootPath:  root,
			Name:      projectID,
		})
		if err != nil {
			t.Fatalf("RegisterProject(%q) = %v", projectID, err)
		}
		fixture.projects[projectID] = project
	}
	return fixture
}

// session builds a session context bound to one project and actor.
func (f *hiveWorkFixture) session(role, projectID, actor, workID string) SessionContext {
	return SessionContext{
		Actor:     actor,
		Role:      role,
		ProjectID: projectID,
		DomainID:  f.domain.ID,
		WorkID:    workID,
	}
}

// lead is the Lead session of one project.
func (f *hiveWorkFixture) lead(projectID string) SessionContext {
	return f.session(protocol.RunRoleLead, projectID, "lead-1", "")
}

// call runs one adapter tool with the session binding the firewall would have
// applied.
func (f *hiveWorkFixture) call(sess SessionContext, tool string, args map[string]any) (ToolResult, error) {
	f.t.Helper()
	handler := f.adapter.handler(tool)
	if handler == nil {
		f.t.Fatalf("adapter has no handler for %q", tool)
	}
	if args == nil {
		args = map[string]any{}
	}
	bound := bindSessionContext(sess, args)
	return handler(f.ctx, sess, bound)
}

// createWork creates one work item through the adapter and fails the test when
// the call does not succeed.
func (f *hiveWorkFixture) createWork(sess SessionContext, args map[string]any) engine.Work {
	f.t.Helper()
	result, err := f.call(sess, HiveWorkToolWorkCreate, args)
	if err != nil {
		f.t.Fatalf("hivework_work_create(%v) = %v", args, err)
	}
	var created engine.Work
	decodeHiveWorkResult(f.t, result, &created)
	if created.WorkID == "" {
		f.t.Fatalf("hivework_work_create returned no work id")
	}
	return created
}

// ready polls ready work through the adapter.
func (f *hiveWorkFixture) ready(sess SessionContext, args map[string]any) engine.ReadyResult {
	f.t.Helper()
	result, err := f.call(sess, HiveWorkToolWorkReady, args)
	if err != nil {
		f.t.Fatalf("hivework_work_ready(%v) = %v", args, err)
	}
	var ready engine.ReadyResult
	decodeHiveWorkResult(f.t, result, &ready)
	return ready
}

// decodeHiveWorkResult reads the JSON document a tool answered with.
func decodeHiveWorkResult(t *testing.T, result ToolResult, dst any) {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool result is an error: %+v", result.Content)
	}
	if len(result.Content) == 0 {
		t.Fatal("tool result carries no content")
	}
	if err := json.Unmarshal([]byte(result.Content[0].Text), dst); err != nil {
		t.Fatalf("decode tool result %q: %v", result.Content[0].Text, err)
	}
}

// workIDs lists the identifiers of a work slice.
func workIDs(items []engine.Work) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.WorkID)
	}
	sort.Strings(ids)
	return ids
}

// schemaProperties decodes the input schema of one builtin tool and returns its
// declared property names.
func schemaProperties(t *testing.T, tool BuiltinTool) map[string]struct{} {
	t.Helper()
	var schema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("tool %q has an invalid input schema: %v", tool.Name, err)
	}
	if schema.Type != "object" {
		t.Fatalf("tool %q schema type = %q, want object", tool.Name, schema.Type)
	}
	properties := make(map[string]struct{}, len(schema.Properties))
	for name := range schema.Properties {
		properties[name] = struct{}{}
	}
	return properties
}

// writeToolNames lists the adapter tools that write state.
func writeToolNames() []string {
	names := make([]string, 0, 8)
	for _, spec := range hiveWorkToolSpecs() {
		if !spec.ReadOnly {
			names = append(names, spec.Name)
		}
	}
	return names
}

// --- tool surface ---------------------------------------------------------

func TestLeadHiveWorkToolsCoverSwarmPlanning(t *testing.T) {
	t.Parallel()
	tools := LeadHiveWorkTools()
	if len(tools) != 2 {
		t.Fatalf("LeadHiveWorkTools() returned %d tools, want 2", len(tools))
	}
	byName := make(map[string]BuiltinTool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	create, ok := byName[HiveWorkToolWorkCreate]
	if !ok {
		t.Fatalf("LeadHiveWorkTools() is missing %q", HiveWorkToolWorkCreate)
	}
	if create.ReadOnly {
		t.Error("hivework_work_create must be registered as a write tool")
	}
	createProps := schemaProperties(t, create)
	for _, name := range []string{"title", "kind", "workType", "objective", "nonGoals", "scopePaths", "acceptance", "risk", "priority", "parentId", "dependsOn"} {
		if _, present := createProps[name]; !present {
			t.Errorf("hivework_work_create schema is missing %q", name)
		}
	}
	if _, present := createProps["projectId"]; present {
		t.Error("hivework_work_create must not take the project from the arguments")
	}

	ready, ok := byName[HiveWorkToolWorkReady]
	if !ok {
		t.Fatalf("LeadHiveWorkTools() is missing %q", HiveWorkToolWorkReady)
	}
	if !ready.ReadOnly {
		t.Error("hivework_work_ready must be registered as a read-only tool")
	}
	readyProps := schemaProperties(t, ready)
	for _, name := range []string{"parentId", "limit", "disjointBatch", "excludeConflicting"} {
		if _, present := readyProps[name]; !present {
			t.Errorf("hivework_work_ready schema is missing %q", name)
		}
	}
}

func TestHiveWorkAdapterServesEveryToolWithASchemaAndHandler(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	tools := fixture.adapter.Tools()
	if len(tools) != 11 {
		t.Fatalf("adapter serves %d tools, want 11", len(tools))
	}
	handlers := fixture.adapter.Handlers()
	seen := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		if _, duplicate := seen[tool.Name]; duplicate {
			t.Fatalf("tool %q is described twice", tool.Name)
		}
		seen[tool.Name] = struct{}{}
		if !strings.HasPrefix(tool.Name, "hivework_") {
			t.Errorf("tool %q is not in the hivework_ namespace", tool.Name)
		}
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("tool %q has no description", tool.Name)
		}
		schemaProperties(t, tool)
		if handlers[tool.Name] == nil {
			t.Errorf("tool %q has no handler", tool.Name)
		}
	}
	for _, name := range []string{
		HiveWorkToolWorkCreate, HiveWorkToolWorkReady, HiveWorkToolWorkGet, HiveWorkToolWorkList,
		HiveWorkToolWorkUpdate, HiveWorkToolWorkComplete, HiveWorkToolKnowledgeSearch,
		HiveWorkToolEvidenceAdd, HiveWorkToolRulingRecord, HiveWorkToolSignalNote, HiveWorkToolHandoffWrite,
	} {
		if _, ok := seen[name]; !ok {
			t.Errorf("adapter does not serve %q", name)
		}
	}
	if fixture.adapter.handler("hivework_unknown") != nil {
		t.Error("handler() returned a handler for an unknown tool")
	}
}

// --- swarm planning -------------------------------------------------------

func TestHiveWorkAdapterPlansSwarmAndSelectsDisjointBatch(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	lead := fixture.lead("proj-alpha")

	plan := fixture.createWork(lead, map[string]any{
		"kind":       "plan",
		"title":      "Ship the HiveWork adapter",
		"objective":  "plan a high fan-out swarm",
		"scopePaths": []string{"honeycomb/**"},
		"acceptance": []string{"adapter tests pass"},
	})
	if plan.Kind != "plan" || plan.Status != "open" || plan.Version != 1 {
		t.Fatalf("plan = %+v, want an open plan at version 1", plan)
	}
	if plan.ProjectID != "proj-alpha" || plan.CreatedBy != "lead-1" {
		t.Fatalf("plan project/creator = %q/%q, want proj-alpha/lead-1", plan.ProjectID, plan.CreatedBy)
	}

	alpha := fixture.createWork(lead, map[string]any{
		"title":      "Adapter slice",
		"parentId":   plan.WorkID,
		"priority":   "high",
		"scopePaths": []string{"honeycomb/internal/capbroker/hivework_adapter.go"},
		"acceptance": []string{"adapter tests pass"},
	})
	beta := fixture.createWork(lead, map[string]any{
		"title":      "Adapter test slice",
		"parentId":   plan.WorkID,
		"scopePaths": []string{"honeycomb/internal/capbroker/hivework_adapter_test.go"},
		"acceptance": []string{"adapter tests pass"},
	})
	overlapping := fixture.createWork(lead, map[string]any{
		"title":      "Second adapter slice",
		"parentId":   plan.WorkID,
		"scopePaths": []string{"honeycomb/internal/capbroker/hivework_adapter.go"},
		"acceptance": []string{"adapter tests pass"},
	})
	for _, child := range []engine.Work{alpha, beta, overlapping} {
		if child.ParentID != plan.WorkID {
			t.Fatalf("child %q parent = %q, want %q", child.WorkID, child.ParentID, plan.WorkID)
		}
	}

	// The disjoint batch may run in parallel: it holds the two items whose
	// scopes do not overlap and withholds the third.
	batch := fixture.ready(lead, map[string]any{"parentId": plan.WorkID, "disjointBatch": true})
	if len(batch.Ready) != 3 {
		t.Fatalf("ready = %v, want the three children", workIDs(batch.Ready))
	}
	wantBatch := []string{alpha.WorkID, beta.WorkID}
	sort.Strings(wantBatch)
	if got := workIDs(batch.Batch); len(got) != 2 || got[0] != wantBatch[0] || got[1] != wantBatch[1] {
		t.Fatalf("batch = %v, want %v", got, wantBatch)
	}
	if batch.Batch[0].WorkID == overlapping.WorkID || batch.Batch[1].WorkID == overlapping.WorkID {
		t.Fatalf("batch = %v, want the overlapping item withheld", workIDs(batch.Batch))
	}

	// Without disjointBatch the engine answers no batch at all.
	plain := fixture.ready(lead, map[string]any{"parentId": plan.WorkID})
	if len(plain.Batch) != 0 {
		t.Fatalf("batch without disjointBatch = %v, want empty", workIDs(plain.Batch))
	}

	// Once one slice is in flight, the item that overlaps it is withheld from
	// the ready list with the reason spelled out.
	claimResult, err := fixture.call(lead, HiveWorkToolWorkUpdate, map[string]any{
		"workId":       alpha.WorkID,
		"status":       "in_progress",
		"owner":        "worker-a",
		"branchName":   "feat/adapter-slice",
		"worktreePath": "/tmp/worktrees/adapter-slice",
	})
	if err != nil {
		t.Fatalf("hivework_work_update(claim) = %v", err)
	}
	var claimed engine.Work
	decodeHiveWorkResult(t, claimResult, &claimed)
	if claimed.Status != "in_progress" || claimed.Owner != "worker-a" {
		t.Fatalf("claimed = %+v, want in_progress owned by worker-a", claimed)
	}

	conflicting := fixture.ready(lead, map[string]any{"parentId": plan.WorkID, "excludeConflicting": true})
	if got := workIDs(conflicting.Ready); len(got) != 1 || got[0] != beta.WorkID {
		t.Fatalf("ready with excludeConflicting = %v, want only %q", got, beta.WorkID)
	}
	if len(conflicting.Excluded) != 1 {
		t.Fatalf("excluded = %+v, want one withheld candidate", conflicting.Excluded)
	}
	if conflicting.Excluded[0].WorkID != overlapping.WorkID {
		t.Fatalf("excluded work = %q, want %q", conflicting.Excluded[0].WorkID, overlapping.WorkID)
	}
	if conflicting.Excluded[0].Reason != "scope-conflict" {
		t.Fatalf("excluded reason = %q, want scope-conflict", conflicting.Excluded[0].Reason)
	}
	if conflicting.Excluded[0].ConflictingWorkID != alpha.WorkID {
		t.Fatalf("conflicting work = %q, want %q", conflicting.Excluded[0].ConflictingWorkID, alpha.WorkID)
	}
}

// --- lifecycle ------------------------------------------------------------

func TestHiveWorkAdapterReadsAndUpdatesWork(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	lead := fixture.lead("proj-alpha")

	created := fixture.createWork(lead, map[string]any{
		"title":      "Read and update",
		"objective":  "exercise the lifecycle tools",
		"scopePaths": []string{"honeycomb/internal/capbroker/**"},
		"acceptance": []string{"tests pass"},
		"risk":       "medium",
	})

	// work_get returns the item with its evidence log.
	getResult, err := fixture.call(lead, HiveWorkToolWorkGet, map[string]any{"workId": created.WorkID})
	if err != nil {
		t.Fatalf("hivework_work_get = %v", err)
	}
	var detail engine.WorkDetail
	decodeHiveWorkResult(t, getResult, &detail)
	if detail.Work.WorkID != created.WorkID || detail.Work.Title != "Read and update" {
		t.Fatalf("detail = %+v, want the created work item", detail.Work)
	}
	if len(detail.Evidence) != 0 {
		t.Fatalf("evidence = %+v, want none yet", detail.Evidence)
	}

	// work_list returns the project's work, filtered by status when asked.
	listResult, err := fixture.call(lead, HiveWorkToolWorkList, map[string]any{"statuses": []string{"open"}})
	if err != nil {
		t.Fatalf("hivework_work_list = %v", err)
	}
	var listed struct {
		Work []engine.Work `json:"work"`
	}
	decodeHiveWorkResult(t, listResult, &listed)
	if len(listed.Work) != 1 || listed.Work[0].WorkID != created.WorkID {
		t.Fatalf("list = %v, want the created work item", workIDs(listed.Work))
	}
	closedResult, err := fixture.call(lead, HiveWorkToolWorkList, map[string]any{"statuses": []string{"done"}})
	if err != nil {
		t.Fatalf("hivework_work_list(done) = %v", err)
	}
	var closed struct {
		Work []engine.Work `json:"work"`
	}
	decodeHiveWorkResult(t, closedResult, &closed)
	if len(closed.Work) != 0 {
		t.Fatalf("list(done) = %v, want no work items", workIDs(closed.Work))
	}

	// A plain update bumps the version without needing the caller to know it.
	updateResult, err := fixture.call(lead, HiveWorkToolWorkUpdate, map[string]any{
		"workId": created.WorkID,
		"title":  "Read and update, revised",
	})
	if err != nil {
		t.Fatalf("hivework_work_update = %v", err)
	}
	var updated engine.Work
	decodeHiveWorkResult(t, updateResult, &updated)
	if updated.Title != "Read and update, revised" || updated.Version != created.Version+1 {
		t.Fatalf("updated = %+v, want the new title at version %d", updated, created.Version+1)
	}
	if updated.UpdatedBy != "lead-1" {
		t.Fatalf("updated_by = %q, want the session actor", updated.UpdatedBy)
	}

	// A stale expectedVersion is refused by the optimistic lock.
	if _, err := fixture.call(lead, HiveWorkToolWorkUpdate, map[string]any{
		"workId":          created.WorkID,
		"expectedVersion": created.Version,
		"title":           "stale write",
	}); err == nil {
		t.Fatal("hivework_work_update with a stale version = nil, want a version conflict")
	}

	// Completion runs the engine's gates: an open item cannot be closed out.
	if _, err := fixture.call(lead, HiveWorkToolWorkComplete, map[string]any{
		"workId":          created.WorkID,
		"completedCommit": strings.Repeat("a", 40),
		"resolution":      "landed",
	}); err == nil || !strings.Contains(err.Error(), "review") {
		t.Fatalf("hivework_work_complete on an open item = %v, want the review gate", err)
	}

	// Cancelling through the same tool is an allowed transition.
	cancelResult, err := fixture.call(lead, HiveWorkToolWorkUpdate, map[string]any{
		"workId":     created.WorkID,
		"status":     "cancelled",
		"resolution": "superseded",
	})
	if err != nil {
		t.Fatalf("hivework_work_update(cancel) = %v", err)
	}
	var cancelled engine.Work
	decodeHiveWorkResult(t, cancelResult, &cancelled)
	if cancelled.Status != "cancelled" {
		t.Fatalf("status = %q, want cancelled", cancelled.Status)
	}
}

// --- evidence, rulings, handoffs, signals and memory ----------------------

func TestHiveWorkAdapterRecordsEvidenceRulingsHandoffsSignalsAndMemory(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	lead := fixture.lead("proj-alpha")
	work := fixture.createWork(lead, map[string]any{
		"title":      "Annotate this work",
		"acceptance": []string{"annotations land"},
	})

	if _, err := fixture.call(lead, HiveWorkToolEvidenceAdd, map[string]any{
		"workId":   work.WorkID,
		"kind":     "verify",
		"summary":  "go test -race ./honeycomb/internal/capbroker/... passed",
		"command":  "go test -race ./honeycomb/internal/capbroker/...",
		"output":   "ok",
		"actor":    "spoofed-actor",
		"work_id":  work.WorkID,
		"actor_id": "ignored",
	}); err != nil {
		t.Fatalf("hivework_evidence_add = %v", err)
	}
	if _, err := fixture.call(lead, HiveWorkToolRulingRecord, map[string]any{
		"workId":   work.WorkID,
		"category": "scope-override",
		"summary":  "the adapter may touch the test file too",
	}); err != nil {
		t.Fatalf("hivework_ruling_record = %v", err)
	}
	if _, err := fixture.call(lead, HiveWorkToolHandoffWrite, map[string]any{
		"workId":  work.WorkID,
		"summary": "the next session finishes the wiring",
		"next":    "wire the adapter into NewVirtualMCP",
	}); err != nil {
		t.Fatalf("hivework_handoff_write = %v", err)
	}

	detail, err := fixture.engine.GetWork(fixture.ctx, work.WorkID)
	if err != nil {
		t.Fatalf("GetWork() = %v", err)
	}
	kinds := make(map[string]engine.Evidence, len(detail.Evidence))
	for _, row := range detail.Evidence {
		kinds[row.Kind] = row
		if row.Actor != "lead-1" {
			t.Errorf("evidence %q actor = %q, want the session actor", row.EvidenceID, row.Actor)
		}
	}
	if len(kinds) != 3 {
		t.Fatalf("evidence kinds = %v, want verify, ruling and handoff", kinds)
	}
	ruling, ok := kinds["ruling"]
	if !ok {
		t.Fatal("no ruling evidence row was stored")
	}
	if ruling.Details["topic"] != "scope-override" {
		t.Errorf("ruling topic = %v, want scope-override", ruling.Details["topic"])
	}
	handoff, ok := kinds["handoff"]
	if !ok {
		t.Fatal("no handoff evidence row was stored")
	}
	if handoff.Details["next"] != "wire the adapter into NewVirtualMCP" {
		t.Errorf("handoff next = %v, want the recorded instruction", handoff.Details["next"])
	}

	// A signal is project scoped and carries the session identity.
	signalResult, err := fixture.call(lead, HiveWorkToolSignalNote, map[string]any{
		"workId":  work.WorkID,
		"kind":    "lesson",
		"content": "the firewall binds the session identity before the adapter runs",
	})
	if err != nil {
		t.Fatalf("hivework_signal_note = %v", err)
	}
	var signal protocol.Signal
	decodeHiveWorkResult(t, signalResult, &signal)
	if signal.Scope != protocol.SignalScopeProject || signal.ProjectID != "proj-alpha" {
		t.Fatalf("signal scope = %q/%q, want a project signal of proj-alpha", signal.Scope, signal.ProjectID)
	}
	if signal.Actor != "lead-1" || signal.WorkID != work.WorkID {
		t.Fatalf("signal actor/work = %q/%q, want lead-1/%q", signal.Actor, signal.WorkID, work.WorkID)
	}

	// Memory is searched inside the session project only.
	writeEntry := func(projectID, title string) protocol.KnowledgeEntry {
		entry, err := fixture.engine.WriteKnowledge(fixture.ctx, protocol.KnowledgeEntry{
			Layer:       protocol.KnowledgeLayerProject,
			DomainID:    fixture.domain.ID,
			ProjectID:   projectID,
			Kind:        protocol.KnowledgeKindMemory,
			Type:        protocol.KnowledgeDecision,
			Title:       title,
			Description: "why " + title,
			Body:        "sqlite serialises the writer",
			ScopePaths:  []string{"honeycomb/**"},
			Tags:        []string{"sqlite"},
			CreatedBy:   "lead-1",
			UpdatedBy:   "lead-1",
		})
		if err != nil {
			t.Fatalf("WriteKnowledge(%q) = %v", title, err)
		}
		return entry
	}
	alphaEntry := writeEntry("proj-alpha", "Alpha keeps one sqlite writer")
	betaEntry := writeEntry("proj-beta", "Beta keeps one sqlite writer")

	searchResult, err := fixture.call(lead, HiveWorkToolKnowledgeSearch, map[string]any{"text": "sqlite"})
	if err != nil {
		t.Fatalf("hivework_knowledge_search = %v", err)
	}
	var hits struct {
		Hits []engine.KnowledgeHit `json:"hits"`
	}
	decodeHiveWorkResult(t, searchResult, &hits)
	found := make(map[string]bool, len(hits.Hits))
	for _, hit := range hits.Hits {
		found[hit.Entry.KnowledgeID] = true
	}
	if !found[alphaEntry.KnowledgeID] {
		t.Errorf("search missed the project entry %q", alphaEntry.KnowledgeID)
	}
	if found[betaEntry.KnowledgeID] {
		t.Errorf("search leaked the entry %q of another project", betaEntry.KnowledgeID)
	}
}

// --- cross-project defence ------------------------------------------------

func TestHiveWorkAdapterRefusesCrossProjectAccess(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	alphaLead := fixture.lead("proj-alpha")
	betaLead := fixture.lead("proj-beta")

	betaWork := fixture.createWork(betaLead, map[string]any{
		"title":      "Beta work",
		"scopePaths": []string{"beta/**"},
	})
	if betaWork.ProjectID != "proj-beta" {
		t.Fatalf("beta work project = %q, want proj-beta", betaWork.ProjectID)
	}

	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"get", HiveWorkToolWorkGet, map[string]any{"workId": betaWork.WorkID}},
		{"update", HiveWorkToolWorkUpdate, map[string]any{"workId": betaWork.WorkID, "title": "hijacked"}},
		{"complete", HiveWorkToolWorkComplete, map[string]any{"workId": betaWork.WorkID, "resolution": "stolen", "completedCommit": strings.Repeat("b", 40)}},
		{"evidence", HiveWorkToolEvidenceAdd, map[string]any{"workId": betaWork.WorkID, "kind": "note", "summary": "planted"}},
		{"ruling", HiveWorkToolRulingRecord, map[string]any{"workId": betaWork.WorkID, "category": "scope-override", "summary": "planted"}},
		{"handoff", HiveWorkToolHandoffWrite, map[string]any{"workId": betaWork.WorkID, "summary": "planted"}},
		{"signal", HiveWorkToolSignalNote, map[string]any{"workId": betaWork.WorkID, "kind": "lesson", "content": "planted"}},
		{"create under a foreign parent", HiveWorkToolWorkCreate, map[string]any{"title": "child of beta", "parentId": betaWork.WorkID}},
		{"create with a foreign dependency", HiveWorkToolWorkCreate, map[string]any{"title": "depends on beta", "dependsOn": []string{betaWork.WorkID}}},
		{"create for a foreign project", HiveWorkToolWorkCreate, map[string]any{"title": "beta work", "projectId": "proj-beta"}},
		{"ready for a foreign project", HiveWorkToolWorkReady, map[string]any{"projectId": "proj-beta", "disjointBatch": true}},
		{"ready under a foreign parent", HiveWorkToolWorkReady, map[string]any{"parentId": betaWork.WorkID}},
		{"list a foreign project", HiveWorkToolWorkList, map[string]any{"projectId": "proj-beta"}},
		{"list under a foreign parent", HiveWorkToolWorkList, map[string]any{"parentId": betaWork.WorkID}},
	}
	for _, test := range cases {
		result, err := fixture.call(alphaLead, test.tool, test.args)
		if err == nil {
			t.Errorf("%s: %s succeeded with %+v, want a scope denial", test.name, test.tool, result)
			continue
		}
		if !errors.Is(err, ErrHiveWorkScopeDenied) {
			t.Errorf("%s: %s error = %v, want ErrHiveWorkScopeDenied", test.name, test.tool, err)
		}
		if !errors.Is(err, ErrPolicyDenied) {
			t.Errorf("%s: %s error = %v, want the policy-denied sentinel", test.name, test.tool, err)
		}
	}

	// The beta work item is untouched by every refused call.
	after, err := fixture.engine.GetWork(fixture.ctx, betaWork.WorkID)
	if err != nil {
		t.Fatalf("GetWork(beta) = %v", err)
	}
	if after.Work.Version != betaWork.Version || after.Work.Title != betaWork.Title || after.Work.Status != betaWork.Status {
		t.Fatalf("beta work = %+v, want it unchanged", after.Work)
	}
	if len(after.Evidence) != 0 {
		t.Fatalf("beta evidence = %+v, want none", after.Evidence)
	}
	signals, err := fixture.engine.ListSignals(fixture.ctx, engine.SignalListInput{ProjectID: "proj-beta"})
	if err != nil {
		t.Fatalf("ListSignals(proj-beta) = %v", err)
	}
	if len(signals) != 0 {
		t.Fatalf("signals on proj-beta = %+v, want none", signals)
	}
	alphaWork, err := fixture.engine.ListWork(fixture.ctx, engine.ListWorkInput{ProjectID: "proj-alpha"})
	if err != nil {
		t.Fatalf("ListWork(proj-alpha) = %v", err)
	}
	if len(alphaWork) != 0 {
		t.Fatalf("work created for proj-alpha = %v, want none", workIDs(alphaWork))
	}
}

func TestHiveWorkAdapterRequiresAProjectBinding(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	unbound := SessionContext{Actor: "lead-1", Role: protocol.RunRoleLead}
	if err := unbound.Validate(); err != nil {
		t.Fatalf("the fixture session is not valid: %v", err)
	}
	for _, tool := range []string{HiveWorkToolWorkCreate, HiveWorkToolWorkReady, HiveWorkToolWorkList, HiveWorkToolKnowledgeSearch} {
		_, err := fixture.call(unbound, tool, map[string]any{"title": "no project"})
		if err == nil || !errors.Is(err, ErrHiveWorkScopeDenied) {
			t.Errorf("%s with an unbound session = %v, want ErrHiveWorkScopeDenied", tool, err)
		}
	}
}

// --- role defence ---------------------------------------------------------

func TestHiveWorkAdapterRefusesWriteToolsForReadOnlyRoles(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	lead := fixture.lead("proj-alpha")
	work := fixture.createWork(lead, map[string]any{
		"title":      "Role gate",
		"acceptance": []string{"roles stay read-only"},
	})

	writeArgs := map[string]map[string]any{
		HiveWorkToolWorkCreate:   {"title": "bot work"},
		HiveWorkToolWorkUpdate:   {"workId": work.WorkID, "title": "bot edit"},
		HiveWorkToolWorkComplete: {"workId": work.WorkID, "resolution": "bot", "completedCommit": strings.Repeat("c", 40)},
		HiveWorkToolEvidenceAdd:  {"workId": work.WorkID, "kind": "note", "summary": "bot evidence"},
		HiveWorkToolRulingRecord: {"workId": work.WorkID, "category": "scope-override", "summary": "bot ruling"},
		HiveWorkToolSignalNote:   {"workId": work.WorkID, "kind": "lesson", "content": "bot signal"},
		HiveWorkToolHandoffWrite: {"workId": work.WorkID, "summary": "bot handoff"},
	}
	writes := writeToolNames()
	if len(writes) != len(writeArgs) {
		t.Fatalf("write tools = %v, want the %d cases the test drives", writes, len(writeArgs))
	}

	for _, role := range []string{protocol.RunRoleBot, protocol.RunRoleReviewer} {
		sess := fixture.session(role, "proj-alpha", role+"-1", "")
		for _, tool := range writes {
			args, ok := writeArgs[tool]
			if !ok {
				t.Fatalf("the test has no arguments for the write tool %q", tool)
			}
			_, err := fixture.call(sess, tool, args)
			if err == nil {
				t.Errorf("role %q called %q, want a policy refusal", role, tool)
				continue
			}
			var policyErr *PolicyError
			if !errors.As(err, &policyErr) {
				t.Errorf("role %q called %q: error = %v, want a *PolicyError", role, tool, err)
				continue
			}
			if policyErr.Tool != tool || policyErr.Role != role {
				t.Errorf("policy error = %+v, want tool %q and role %q", policyErr, tool, role)
			}
			if !errors.Is(err, ErrPolicyDenied) {
				t.Errorf("role %q called %q: error = %v, want the policy-denied sentinel", role, tool, err)
			}
		}

		// The read tools stay available to a read-only role.
		if _, err := fixture.call(sess, HiveWorkToolWorkGet, map[string]any{"workId": work.WorkID}); err != nil {
			t.Errorf("role %q reading work = %v, want success", role, err)
		}
		if _, err := fixture.call(sess, HiveWorkToolWorkReady, map[string]any{}); err != nil {
			t.Errorf("role %q polling ready work = %v, want success", role, err)
		}
		if _, err := fixture.call(sess, HiveWorkToolKnowledgeSearch, map[string]any{"text": "anything"}); err != nil {
			t.Errorf("role %q searching memory = %v, want success", role, err)
		}
	}

	// Nothing a read-only role attempted reached the database.
	after, err := fixture.engine.GetWork(fixture.ctx, work.WorkID)
	if err != nil {
		t.Fatalf("GetWork() = %v", err)
	}
	if after.Work.Version != work.Version || after.Work.Title != work.Title {
		t.Fatalf("work = %+v, want it unchanged", after.Work)
	}
	if len(after.Evidence) != 0 {
		t.Fatalf("evidence = %+v, want none", after.Evidence)
	}
	items, err := fixture.engine.ListWork(fixture.ctx, engine.ListWorkInput{ProjectID: "proj-alpha"})
	if err != nil {
		t.Fatalf("ListWork() = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("work items = %v, want only the one the lead created", workIDs(items))
	}
	signals, err := fixture.engine.ListSignals(fixture.ctx, engine.SignalListInput{ProjectID: "proj-alpha"})
	if err != nil {
		t.Fatalf("ListSignals() = %v", err)
	}
	if len(signals) != 0 {
		t.Fatalf("signals = %+v, want none", signals)
	}
}

// --- failure modes --------------------------------------------------------

func TestHiveWorkAdapterFailsClosedWithoutAnEngine(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	sess := fixture.lead("proj-alpha")

	adapters := map[string]*HiveWorkAdapter{
		"nil engine":  NewHiveWorkHandlers(nil),
		"zero value":  {},
		"nil adapter": nil,
	}
	for name, adapter := range adapters {
		for _, tool := range []string{HiveWorkToolWorkCreate, HiveWorkToolWorkReady, HiveWorkToolWorkGet, HiveWorkToolSignalNote} {
			var handler BuiltinHandler
			if adapter == nil {
				handler = (&HiveWorkAdapter{}).handler(tool)
			} else {
				handler = adapter.handler(tool)
			}
			if handler == nil {
				t.Fatalf("%s: no handler for %q", name, tool)
			}
			if _, err := handler(fixture.ctx, sess, map[string]any{"title": "no engine"}); !errors.Is(err, ErrHiveWorkEngineMissing) {
				t.Errorf("%s: %s error = %v, want ErrHiveWorkEngineMissing", name, tool, err)
			}
		}
	}
}

// --- firewall depth -------------------------------------------------------

func TestHiveWorkAdapterRegistersOnFirewallWithRoleGate(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	opts := []FirewallOption{WithSessionRegistry(NewSessionRegistry())}
	for _, tool := range fixture.adapter.Tools() {
		opts = append(opts, WithBuiltin(tool, fixture.adapter.handler(tool.Name)))
	}
	fw, err := NewFirewall(nil, opts...)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	lead, err := fw.IssueSession(fixture.lead("proj-alpha"))
	if err != nil {
		t.Fatalf("IssueSession(lead): %v", err)
	}
	bot, err := fw.IssueSession(fixture.session(protocol.RunRoleBot, "proj-alpha", "bot-1", ""))
	if err != nil {
		t.Fatalf("IssueSession(bot): %v", err)
	}

	// The firewall refuses the write for a bot before the adapter runs.
	var policyErr *PolicyError
	if _, err := fw.CallTool(fixture.ctx, bot, HiveWorkToolWorkCreate, map[string]any{"title": "bot work"}); !errors.As(err, &policyErr) {
		t.Fatalf("bot hivework_work_create = %v, want a *PolicyError", err)
	}
	if fw.PolicyDenies() == 0 {
		t.Error("the firewall recorded no policy denial for the bot write")
	}

	// The listed surface of a bot hides the write tools and keeps the reads.
	botTools, err := fw.ListTools(fixture.ctx, bot)
	if err != nil {
		t.Fatalf("ListTools(bot): %v", err)
	}
	listed := make(map[string]bool, len(botTools))
	for _, tool := range botTools {
		listed[tool.Name] = true
	}
	if listed[HiveWorkToolWorkCreate] {
		t.Error("tools/list for a bot exposed hivework_work_create")
	}
	if !listed[HiveWorkToolWorkReady] || !listed[HiveWorkToolWorkGet] {
		t.Error("tools/list for a bot is missing the read-only HiveWork tools")
	}

	// A lead creates work through the firewall. The session identity wins over
	// the identity arguments an agent sends.
	result, err := fw.CallTool(fixture.ctx, lead, HiveWorkToolWorkCreate, map[string]any{
		"title":      "lead work",
		"actor":      "spoofed-actor",
		"project_id": "proj-beta",
	})
	if err != nil {
		t.Fatalf("lead hivework_work_create = %v", err)
	}
	var created engine.Work
	decodeHiveWorkResult(t, result, &created)
	if created.CreatedBy != "lead-1" {
		t.Errorf("created_by = %q, want the session actor lead-1", created.CreatedBy)
	}
	if created.ProjectID != "proj-alpha" {
		t.Errorf("project = %q, want the session project proj-alpha", created.ProjectID)
	}
	if _, err := fw.CallTool(fixture.ctx, lead, HiveWorkToolWorkReady, map[string]any{"disjointBatch": true}); err != nil {
		t.Fatalf("lead hivework_work_ready = %v", err)
	}
}
