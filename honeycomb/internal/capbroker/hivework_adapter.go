package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The broker-owned HiveWork tools. The default builtin set in firewall.go
// carries the read and write core; this adapter adds the two tools a Lead needs
// to plan a high fan-out swarm, work creation and the ready-work poll with its
// greedy disjoint batch, and serves the whole family from a real engine.
const (
	// HiveWorkToolWorkCreate creates a work item for the session project.
	HiveWorkToolWorkCreate = "hivework_work_create"
	// HiveWorkToolWorkReady polls ready work and its disjoint parallel batch.
	HiveWorkToolWorkReady = "hivework_work_ready"
	// HiveWorkToolWorkGet reads one work item with its evidence.
	HiveWorkToolWorkGet = "hivework_work_get"
	// HiveWorkToolWorkList lists the work items of the session project.
	HiveWorkToolWorkList = "hivework_work_list"
	// HiveWorkToolWorkUpdate applies a partial work item update.
	HiveWorkToolWorkUpdate = "hivework_work_update"
	// HiveWorkToolWorkComplete closes a reviewed work item out.
	HiveWorkToolWorkComplete = "hivework_work_complete"
	// HiveWorkToolKnowledgeSearch searches the three layer memory base.
	HiveWorkToolKnowledgeSearch = "hivework_knowledge_search"
	// HiveWorkToolEvidenceAdd attaches a verification evidence row.
	HiveWorkToolEvidenceAdd = "hivework_evidence_add"
	// HiveWorkToolRulingRecord records a ruling that waives one gate.
	HiveWorkToolRulingRecord = "hivework_ruling_record"
	// HiveWorkToolSignalNote records a signal for later triage.
	HiveWorkToolSignalNote = "hivework_signal_note"
	// HiveWorkToolHandoffWrite writes a handoff note on a work item.
	HiveWorkToolHandoffWrite = "hivework_handoff_write"
)

// HiveWork evidence kinds the adapter writes. They mirror the kinds the
// HiveWork work service recognises, so a ruling or a handoff recorded through
// the broker waives the same gate as one recorded in process.
const (
	hiveWorkEvidenceRuling  = "ruling"
	hiveWorkEvidenceHandoff = "handoff"
)

// Errors reported by the HiveWork adapter.
var (
	// ErrHiveWorkEngineMissing is returned when the adapter has no engine to
	// serve a call from.
	ErrHiveWorkEngineMissing = errors.New("capbroker: hivework adapter has no engine")
	// ErrHiveWorkScopeDenied is wrapped by every refusal that would step
	// outside the session's project binding.
	ErrHiveWorkScopeDenied = errors.New("capbroker: hivework scope denied")
)

// HiveWorkAdapter serves the broker-owned hivework_* tools from a real HiveWork
// engine.
//
// The adapter is the second half of the firewall's defence in depth. The
// firewall decides whether a role may call a tool at all and rewrites the
// identity arguments from the session context; the adapter refuses again, and
// adds the checks the firewall cannot make on its own: a call is bound to the
// project of its session, and every work item, parent, dependency or evidence
// row it touches must live in that project. A session therefore cannot read,
// claim, complete or annotate the work of another project even when it knows
// the identifier.
type HiveWorkAdapter struct {
	eng engine.Engine
}

// NewHiveWorkHandlers returns the adapter that serves the broker-owned
// hivework_* tools from eng.
//
// The engine is taken as the engine.Engine interface, the type every other
// HiveWork consumer in this repository wires, so a host passes the value
// engine.Open returned without taking its address. A nil engine is accepted:
// every handler then fails closed with ErrHiveWorkEngineMissing instead of
// panicking, which lets a host register the tool surface before its database is
// open.
func NewHiveWorkHandlers(eng engine.Engine) *HiveWorkAdapter {
	return &HiveWorkAdapter{eng: eng}
}

// Tools returns the builtin descriptions of every tool this adapter serves,
// ready to be registered on a firewall with WithBuiltin.
func (a *HiveWorkAdapter) Tools() []BuiltinTool { return hiveWorkToolSpecs() }

// Handlers returns one handler per tool name, keyed like the descriptions
// Tools returns.
func (a *HiveWorkAdapter) Handlers() map[string]BuiltinHandler {
	specs := hiveWorkToolSpecs()
	handlers := make(map[string]BuiltinHandler, len(specs))
	for _, spec := range specs {
		handlers[spec.Name] = a.handler(spec.Name)
	}
	return handlers
}

// handler returns the BuiltinHandler of one tool name, or nil when the adapter
// does not serve that tool.
func (a *HiveWorkAdapter) handler(name string) BuiltinHandler {
	if _, ok := hiveWorkToolSpec(name); !ok {
		return nil
	}
	return func(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
		return a.call(ctx, name, sess, args)
	}
}

// LeadHiveWorkTools returns the two HiveWork tools a Lead needs to plan a high
// fan-out swarm and that the default builtin set does not carry: work creation
// and the ready-work poll, which reports the greedy mutually disjoint batch a
// dispatcher may run in parallel.
func LeadHiveWorkTools() []BuiltinTool {
	specs := hiveWorkToolSpecs()
	out := make([]BuiltinTool, 0, 2)
	for _, spec := range specs {
		switch spec.Name {
		case HiveWorkToolWorkCreate, HiveWorkToolWorkReady:
			out = append(out, spec)
		}
	}
	return out
}

// call runs one HiveWork tool under the session binding.
func (a *HiveWorkAdapter) call(ctx context.Context, name string, sess SessionContext, args map[string]any) (ToolResult, error) {
	spec, known := hiveWorkToolSpec(name)
	if !known {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
	}
	if a == nil || a.eng == nil {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrHiveWorkEngineMissing, name)
	}
	if err := sess.Validate(); err != nil {
		return ToolResult{}, err
	}
	// Defence in depth: the firewall already refuses a write tool for a
	// read-only role. The adapter refuses it again so that a host which
	// registers these handlers without the firewall cannot widen a bot's or a
	// reviewer's reach by accident.
	if !spec.ReadOnly && IsReadOnlyRole(sess.Role) {
		return ToolResult{}, &PolicyError{
			Tool:   name,
			Server: BuiltinServer,
			Role:   sess.Role,
			Reason: fmt.Sprintf("role %q is read-only and tool %q writes state", sess.Role, name),
		}
	}
	scope, err := newHiveWorkScope(name, sess, args)
	if err != nil {
		return ToolResult{}, err
	}
	switch name {
	case HiveWorkToolWorkCreate:
		return a.workCreate(ctx, scope, args)
	case HiveWorkToolWorkReady:
		return a.workReady(ctx, name, scope, args)
	case HiveWorkToolWorkGet:
		return a.workGet(ctx, name, scope, args)
	case HiveWorkToolWorkList:
		return a.workList(ctx, name, scope, args)
	case HiveWorkToolWorkUpdate:
		return a.workUpdate(ctx, name, scope, args)
	case HiveWorkToolWorkComplete:
		return a.workComplete(ctx, name, scope, args)
	case HiveWorkToolKnowledgeSearch:
		return a.knowledgeSearch(ctx, scope, args)
	case HiveWorkToolEvidenceAdd:
		return a.evidenceAdd(ctx, name, scope, args)
	case HiveWorkToolRulingRecord:
		return a.rulingRecord(ctx, name, scope, args)
	case HiveWorkToolSignalNote:
		return a.signalNote(ctx, name, scope, args)
	case HiveWorkToolHandoffWrite:
		return a.handoffWrite(ctx, name, scope, args)
	default:
		return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
	}
}

// --- session binding ------------------------------------------------------

// hiveWorkScope is the identity one HiveWork call runs under. Every field comes
// from the session context, never from an argument.
type hiveWorkScope struct {
	projectID string
	actor     string
	workID    string
}

// newHiveWorkScope binds one call to its session and refuses an argument that
// names another project.
func newHiveWorkScope(tool string, sess SessionContext, args map[string]any) (hiveWorkScope, error) {
	projectID := strings.TrimSpace(sess.ProjectID)
	if projectID == "" {
		return hiveWorkScope{}, scopeDenied(tool, "session %q has no project binding", sess.Actor)
	}
	if requested := argString(args, "projectId", "project_id"); requested != "" && requested != projectID {
		return hiveWorkScope{}, scopeDenied(tool, "project %q is outside the session project %q", requested, projectID)
	}
	workID := argString(args, "workId", "work_id")
	if workID == "" {
		workID = strings.TrimSpace(sess.WorkID)
	}
	return hiveWorkScope{
		projectID: projectID,
		actor:     strings.TrimSpace(sess.Actor),
		workID:    workID,
	}, nil
}

// scopeDenied builds the refusal for an argument that would step outside the
// session binding. It wraps the firewall's policy-denied sentinel so the
// virtual MCP endpoint reports a policy denial instead of an internal error.
func scopeDenied(tool, format string, args ...any) error {
	return fmt.Errorf("%w: %w: %s: %s",
		ErrPolicyDenied, ErrHiveWorkScopeDenied, tool, fmt.Sprintf(format, args...))
}

// requireWork loads one work item and refuses it when it belongs to another
// project. It is the cross-project guard every work-scoped tool runs first.
func (a *HiveWorkAdapter) requireWork(ctx context.Context, tool string, scope hiveWorkScope, workID string) (engine.WorkDetail, error) {
	if workID == "" {
		return engine.WorkDetail{}, fmt.Errorf("%s: a work item id is required", tool)
	}
	detail, err := a.eng.GetWork(ctx, workID)
	if err != nil {
		return engine.WorkDetail{}, err
	}
	if detail.Work.ProjectID != scope.projectID {
		return engine.WorkDetail{}, scopeDenied(tool, "work item %q belongs to project %q, not %q",
			workID, detail.Work.ProjectID, scope.projectID)
	}
	return detail, nil
}

// requireReference refuses a parent or dependency edge that points at the work
// of another project. An empty identifier is not a reference and passes.
func (a *HiveWorkAdapter) requireReference(ctx context.Context, tool string, scope hiveWorkScope, workID, field string) error {
	if strings.TrimSpace(workID) == "" {
		return nil
	}
	if _, err := a.requireWork(ctx, tool, scope, workID); err != nil {
		if errors.Is(err, ErrHiveWorkScopeDenied) {
			return err
		}
		return fmt.Errorf("%s: %s %q: %w", tool, field, workID, err)
	}
	return nil
}

// --- arguments ------------------------------------------------------------

// hiveWorkArgAlias maps the snake_case spelling of one HiveWork argument onto
// the camelCase name the engine decodes. The default builtin schemas in
// firewall.go and the session binder name their fields in snake_case, so both
// spellings reach the adapter and both mean the same argument.
type hiveWorkArgAlias struct {
	snake string
	camel string
}

// hiveWorkArgAliases lists every accepted snake_case alias.
var hiveWorkArgAliases = []hiveWorkArgAlias{
	{snake: "work_id", camel: "workId"},
	{snake: "project_id", camel: "projectId"},
	{snake: "parent_id", camel: "parentId"},
	{snake: "work_type", camel: "workType"},
	{snake: "scope_paths", camel: "scopePaths"},
	{snake: "non_goals", camel: "nonGoals"},
	{snake: "context_refs", camel: "contextRefs"},
	{snake: "base_commit", camel: "baseCommit"},
	{snake: "depends_on", camel: "dependsOn"},
	{snake: "require_repro", camel: "requireRepro"},
	{snake: "max_verify_attempts", camel: "maxVerifyAttempts"},
	{snake: "expected_version", camel: "expectedVersion"},
	{snake: "completed_commit", camel: "completedCommit"},
	{snake: "acceptance_results", camel: "acceptanceResults"},
	{snake: "actor_model", camel: "actorModel"},
	{snake: "output_path", camel: "outputPath"},
	{snake: "lease_ttl_seconds", camel: "leaseTtlSeconds"},
	{snake: "add_depends_on", camel: "addDependsOn"},
	{snake: "remove_depends_on", camel: "removeDependsOn"},
	{snake: "worker_session_id", camel: "workerSessionId"},
	{snake: "worktree_path", camel: "worktreePath"},
	{snake: "branch_name", camel: "branchName"},
	{snake: "disjoint_batch", camel: "disjointBatch"},
	{snake: "exclude_conflicting", camel: "excludeConflicting"},
	{snake: "include_retired", camel: "includeRetired"},
	{snake: "query", camel: "text"},
}

// hiveWorkArgs normalises an argument map into the camelCase shape the engine
// decodes and stamps the session identity over it, so a forged actor or project
// can never reach the engine.
func hiveWorkArgs(scope hiveWorkScope, args map[string]any) map[string]any {
	normalized := make(map[string]any, len(args)+4)
	for key, value := range args {
		normalized[key] = value
	}
	for _, alias := range hiveWorkArgAliases {
		if _, present := normalized[alias.camel]; present {
			continue
		}
		if value, ok := normalized[alias.snake]; ok {
			normalized[alias.camel] = value
		}
	}
	normalized["projectId"] = scope.projectID
	normalized["actor"] = scope.actor
	return normalized
}

// decodeHiveWorkArgs decodes an argument map into a typed engine input.
func decodeHiveWorkArgs(args map[string]any, dst any) error {
	encoded, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("capbroker: encoding hivework arguments: %w", err)
	}
	if err := json.Unmarshal(encoded, dst); err != nil {
		return fmt.Errorf("capbroker: invalid hivework arguments: %w", err)
	}
	return nil
}

// argString returns the first non-empty string among the named arguments.
func argString(args map[string]any, names ...string) string {
	for _, name := range names {
		raw, ok := args[name]
		if !ok || raw == nil {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// firstNonEmpty returns the first argument that carries text.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// --- tool handlers --------------------------------------------------------

// workCreate creates a work item for the session project. The project and the
// actor come from the session, the parent and every dependency edge must
// resolve inside the same project.
func (a *HiveWorkAdapter) workCreate(ctx context.Context, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.CreateWorkInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.ProjectID = scope.projectID
	in.Actor = scope.actor
	if err := a.requireReference(ctx, HiveWorkToolWorkCreate, scope, in.ParentID, "parentId"); err != nil {
		return ToolResult{}, err
	}
	for _, dependency := range in.DependsOn {
		if err := a.requireReference(ctx, HiveWorkToolWorkCreate, scope, dependency, "dependsOn"); err != nil {
			return ToolResult{}, err
		}
	}
	created, err := a.eng.CreateWork(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(created)
}

// workReady polls the ready work of the session project. With disjointBatch
// set the engine also answers the greedy mutually disjoint batch a dispatcher
// may run in parallel, and withholds candidates whose scope overlaps work in
// flight.
func (a *HiveWorkAdapter) workReady(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.ReadyWorkInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.ProjectID = scope.projectID
	if err := a.requireReference(ctx, tool, scope, in.ParentID, "parentId"); err != nil {
		return ToolResult{}, err
	}
	result, err := a.eng.ReadyWork(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(result)
}

// workGet reads one work item of the session project.
func (a *HiveWorkAdapter) workGet(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	detail, err := a.requireWork(ctx, tool, scope, scope.workID)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(detail)
}

// workList lists the work items of the session project.
func (a *HiveWorkAdapter) workList(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.ListWorkInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.ProjectID = scope.projectID
	if err := a.requireReference(ctx, tool, scope, in.ParentID, "parentId"); err != nil {
		return ToolResult{}, err
	}
	items, err := a.eng.ListWork(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(map[string]any{"work": items})
}

// workUpdate applies a partial update to one work item of the session project.
// A missing expectedVersion is filled from the stored version so the optimistic
// lock still rejects a concurrent writer.
func (a *HiveWorkAdapter) workUpdate(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.UpdateWorkInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.Actor = scope.actor
	if in.WorkID == "" {
		in.WorkID = scope.workID
	}
	detail, err := a.requireWork(ctx, tool, scope, in.WorkID)
	if err != nil {
		return ToolResult{}, err
	}
	if in.ExpectedVersion <= 0 {
		in.ExpectedVersion = detail.Work.Version
	}
	for i := range in.Evidence {
		in.Evidence[i].Actor = scope.actor
	}
	for _, dependency := range in.AddDependsOn {
		if err := a.requireReference(ctx, tool, scope, dependency, "addDependsOn"); err != nil {
			return ToolResult{}, err
		}
	}
	updated, err := a.eng.UpdateWork(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(updated)
}

// workComplete closes one work item of the session project out. The engine
// enforces the review, verification and acceptance gates; the adapter only
// binds the actor and the version.
func (a *HiveWorkAdapter) workComplete(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.CompleteWorkInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.Actor = scope.actor
	if in.WorkID == "" {
		in.WorkID = scope.workID
	}
	detail, err := a.requireWork(ctx, tool, scope, in.WorkID)
	if err != nil {
		return ToolResult{}, err
	}
	if in.ExpectedVersion <= 0 {
		in.ExpectedVersion = detail.Work.Version
	}
	completed, err := a.eng.CompleteWork(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(completed)
}

// evidenceAdd attaches one evidence row to a work item of the session project.
// The row actor is the session actor: a caller supplied identity is discarded.
func (a *HiveWorkAdapter) evidenceAdd(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in struct {
		WorkID          string         `json:"workId"`
		Kind            string         `json:"kind"`
		Summary         string         `json:"summary"`
		Command         string         `json:"command"`
		Output          string         `json:"output"`
		OutputPath      string         `json:"outputPath"`
		ActorModel      string         `json:"actorModel"`
		Details         map[string]any `json:"details"`
		ExpectedVersion int            `json:"expectedVersion"`
	}
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		return ToolResult{}, fmt.Errorf("%s: evidence kind is required", tool)
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return ToolResult{}, fmt.Errorf("%s: evidence summary is required", tool)
	}
	updated, err := a.appendEvidence(ctx, tool, scope, in.WorkID, in.ExpectedVersion, engine.EvidenceInput{
		Kind:       kind,
		Actor:      scope.actor,
		ActorModel: in.ActorModel,
		Summary:    summary,
		Command:    in.Command,
		Output:     in.Output,
		OutputPath: in.OutputPath,
		Details:    in.Details,
	})
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(map[string]any{"work": updated})
}

// rulingRecord records a ruling evidence row. The category names the gate the
// ruling waives and is stored as the ruling topic, so the work service honours
// it exactly like a ruling recorded in process.
func (a *HiveWorkAdapter) rulingRecord(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in struct {
		WorkID          string `json:"workId"`
		Category        string `json:"category"`
		Summary         string `json:"summary"`
		ExpectedVersion int    `json:"expectedVersion"`
	}
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	category := strings.TrimSpace(in.Category)
	if category == "" {
		return ToolResult{}, fmt.Errorf("%s: ruling category is required", tool)
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return ToolResult{}, fmt.Errorf("%s: ruling summary is required", tool)
	}
	updated, err := a.appendEvidence(ctx, tool, scope, in.WorkID, in.ExpectedVersion, engine.EvidenceInput{
		Kind:    hiveWorkEvidenceRuling,
		Actor:   scope.actor,
		Summary: summary,
		Details: map[string]any{"topic": category},
	})
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(map[string]any{"work": updated})
}

// handoffWrite records a handoff evidence row for the next session that claims
// the work item.
func (a *HiveWorkAdapter) handoffWrite(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in struct {
		WorkID          string `json:"workId"`
		Summary         string `json:"summary"`
		Next            string `json:"next"`
		BranchName      string `json:"branchName"`
		WorktreePath    string `json:"worktreePath"`
		ExpectedVersion int    `json:"expectedVersion"`
	}
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return ToolResult{}, fmt.Errorf("%s: handoff summary is required", tool)
	}
	details := map[string]any{}
	if next := strings.TrimSpace(in.Next); next != "" {
		details["next"] = next
	}
	if branch := strings.TrimSpace(in.BranchName); branch != "" {
		details["branch_name"] = branch
	}
	if worktree := strings.TrimSpace(in.WorktreePath); worktree != "" {
		details["worktree_path"] = worktree
	}
	if len(details) == 0 {
		details = nil
	}
	updated, err := a.appendEvidence(ctx, tool, scope, in.WorkID, in.ExpectedVersion, engine.EvidenceInput{
		Kind:    hiveWorkEvidenceHandoff,
		Actor:   scope.actor,
		Summary: summary,
		Details: details,
	})
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(map[string]any{"work": updated})
}

// appendEvidence attaches one evidence row to a work item of the session
// project under the optimistic lock.
func (a *HiveWorkAdapter) appendEvidence(ctx context.Context, tool string, scope hiveWorkScope, workID string, expectedVersion int, evidence engine.EvidenceInput) (engine.Work, error) {
	if workID == "" {
		workID = scope.workID
	}
	detail, err := a.requireWork(ctx, tool, scope, workID)
	if err != nil {
		return engine.Work{}, err
	}
	version := expectedVersion
	if version <= 0 {
		version = detail.Work.Version
	}
	evidence.Actor = scope.actor
	return a.eng.UpdateWork(ctx, engine.UpdateWorkInput{
		WorkID:          workID,
		ExpectedVersion: version,
		Actor:           scope.actor,
		Evidence:        []engine.EvidenceInput{evidence},
	})
}

// signalNote records a project scoped signal for later triage. The scope, the
// project and the actor are fixed by the session; only the work item it relates
// to may come from the arguments, and it must belong to the session project.
func (a *HiveWorkAdapter) signalNote(ctx context.Context, tool string, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Severity string `json:"severity"`
		Summary  string `json:"summary"`
		Content  string `json:"content"`
		WorkID   string `json:"workId"`
	}
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	content := firstNonEmpty(in.Content, in.Summary)
	if content == "" {
		return ToolResult{}, fmt.Errorf("%s: signal content is required", tool)
	}
	kind := firstNonEmpty(in.Kind, string(protocol.SignalKindOther))
	workID := firstNonEmpty(in.WorkID, scope.workID)
	if workID != "" {
		if _, err := a.requireWork(ctx, tool, scope, workID); err != nil {
			return ToolResult{}, err
		}
	}
	stored, err := a.eng.RecordSignal(ctx, protocol.Signal{
		ID:        strings.TrimSpace(in.ID),
		Scope:     protocol.SignalScopeProject,
		ProjectID: scope.projectID,
		Kind:      protocol.SignalKind(kind),
		Content:   content,
		Status:    protocol.SignalStatusOpen,
		Severity:  protocol.SignalSeverity(firstNonEmpty(in.Severity, string(protocol.SignalSeverityInfo))),
		WorkID:    workID,
		Actor:     scope.actor,
	})
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(stored)
}

// knowledgeSearch searches the memory base from the session project. The
// project scope comes from the session, so a session cannot read the memory of
// another project.
func (a *HiveWorkAdapter) knowledgeSearch(ctx context.Context, scope hiveWorkScope, args map[string]any) (ToolResult, error) {
	var in engine.KnowledgeSearchInput
	if err := decodeHiveWorkArgs(hiveWorkArgs(scope, args), &in); err != nil {
		return ToolResult{}, err
	}
	in.ProjectID = scope.projectID
	if in.Layer == "" {
		in.Layer = protocol.KnowledgeLayerProject
	}
	hits, err := a.eng.SearchKnowledge(ctx, in)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(map[string]any{"hits": hits})
}

// --- tool descriptions ----------------------------------------------------

// hiveWorkToolSpecs returns the builtin descriptions of every tool the adapter
// serves.
//
// The schemas name their fields in camelCase, the shape the HiveWork engine
// itself decodes, and the handlers accept the snake_case aliases the default
// builtin set uses, so a session keeps working while a host replaces the
// default registrations with the adapter. projectId and actor are never read
// from the arguments: the handler overwrites both from the session context.
func hiveWorkToolSpecs() []BuiltinTool {
	return []BuiltinTool{
		{
			Name:        HiveWorkToolWorkCreate,
			Description: "Create a work item in the open state at version 1 for the session project. The item carries its objective, what it must not do, the paths it may touch, its acceptance criteria, its risk and its dependency edges. Creating work does not claim it.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkCreateSchema),
		},
		{
			Name:        HiveWorkToolWorkReady,
			Description: "Poll the ready work of the session project: the items whose dependencies are all done, the greedy mutually disjoint batch a dispatcher may run in parallel, the withheld candidates with the reason each was withheld, the expired leases and any dependency cycles.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkReadySchema),
		},
		{
			Name:        HiveWorkToolWorkGet,
			Description: "Read one work item of the session project with its dependency edges, its dependents and its evidence log.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkGetSchema),
		},
		{
			Name:        HiveWorkToolWorkList,
			Description: "List the work items of the session project, optionally narrowed to one parent, one owner or a set of statuses.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkListSchema),
		},
		{
			Name:        HiveWorkToolWorkUpdate,
			Description: "Apply a partial update to one work item of the session project under the optimistic lock, optionally attaching evidence, dependency edges or a status transition.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkUpdateSchema),
		},
		{
			Name:        HiveWorkToolWorkComplete,
			Description: "Close one work item of the session project out with its resolution, its completed commit and the outcome of every acceptance criterion. Completion is terminal and the engine enforces the review and verification gates.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkWorkCompleteSchema),
		},
		{
			Name:        HiveWorkToolKnowledgeSearch,
			Description: "Search the three layer memory base from the session project: keyword ranking and the vector channel fused into one ranked list, inheriting the wider layers next to the project.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkKnowledgeSearchSchema),
		},
		{
			Name:        HiveWorkToolEvidenceAdd,
			Description: "Attach one evidence row to a work item of the session project. The row actor is the session actor.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkEvidenceAddSchema),
		},
		{
			Name:        HiveWorkToolRulingRecord,
			Description: "Record a ruling on a work item of the session project. The category names the gate the ruling waives, such as acceptance-change, contract-override, repro-override, diff-hygiene or scope-override.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkRulingRecordSchema),
		},
		{
			Name:        HiveWorkToolSignalNote,
			Description: "Record a project scoped signal for later triage: a correction, a failure, a fix, a review rejection, a lesson or anything else the lead should see.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkSignalNoteSchema),
		},
		{
			Name:        HiveWorkToolHandoffWrite,
			Description: "Write a handoff note on a work item of the session project for the next session that claims it.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(hiveWorkHandoffWriteSchema),
		},
	}
}

// hiveWorkToolSpec returns the description of one HiveWork tool.
func hiveWorkToolSpec(name string) (BuiltinTool, bool) {
	for _, spec := range hiveWorkToolSpecs() {
		if spec.Name == name {
			return spec, true
		}
	}
	return BuiltinTool{}, false
}

// The JSON schemas of the HiveWork tools. Arrays of strings share one shape and
// the enums mirror the values the HiveWork work service accepts.
const (
	hiveWorkStringArray = `{"type":"array","items":{"type":"string"}}`

	hiveWorkWorkCreateSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string","description":"Identifier to use instead of a generated one."},` +
		`"kind":{"type":"string","enum":["task","plan"],"description":"Work item kind: task or plan."},` +
		`"workType":{"type":"string","enum":["feature","bugfix","refactor","docs","chore"]},` +
		`"title":{"type":"string","description":"One line title."},` +
		`"objective":{"type":"string"},` +
		`"nonGoals":` + hiveWorkStringArray + `,` +
		`"contextRefs":` + hiveWorkStringArray + `,` +
		`"scopePaths":{"type":"array","items":{"type":"string"},"description":"Glob patterns of the paths the work may touch."},` +
		`"acceptance":` + hiveWorkStringArray + `,` +
		`"risk":{"type":"string","enum":["low","medium","high","critical"]},` +
		`"priority":{"type":"string","enum":["low","normal","high"]},` +
		`"parentId":{"type":"string","description":"Parent plan of this task."},` +
		`"dependsOn":` + hiveWorkStringArray + `,` +
		`"requireRepro":{"type":"boolean"},` +
		`"maxVerifyAttempts":{"type":"integer"},` +
		`"baseCommit":{"type":"string"}` +
		`},"required":["title"]}`

	hiveWorkWorkReadySchema = `{"type":"object","properties":{` +
		`"parentId":{"type":"string","description":"Restrict to the tasks of one plan."},` +
		`"limit":{"type":"integer","description":"Maximum number of ready work items."},` +
		`"excludeConflicting":{"type":"boolean","description":"Withhold ready items whose scope overlaps an item in progress."},` +
		`"disjointBatch":{"type":"boolean","description":"Also return the greedy mutually disjoint batch a dispatcher may run in parallel."}` +
		`}}`

	hiveWorkWorkGetSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string","description":"Work item identifier."}` +
		`},"required":["workId"]}`

	hiveWorkWorkListSchema = `{"type":"object","properties":{` +
		`"parentId":{"type":"string"},` +
		`"owner":{"type":"string"},` +
		`"statuses":{"type":"array","items":{"type":"string","enum":["open","in_progress","blocked","review","done","cancelled"]}},` +
		`"limit":{"type":"integer"}` +
		`}}`

	hiveWorkWorkUpdateSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"expectedVersion":{"type":"integer"},` +
		`"title":{"type":"string"},` +
		`"objective":{"type":"string"},` +
		`"nonGoals":` + hiveWorkStringArray + `,` +
		`"contextRefs":` + hiveWorkStringArray + `,` +
		`"scopePaths":` + hiveWorkStringArray + `,` +
		`"acceptance":` + hiveWorkStringArray + `,` +
		`"risk":{"type":"string","enum":["low","medium","high","critical"]},` +
		`"priority":{"type":"string","enum":["low","normal","high"]},` +
		`"workType":{"type":"string","enum":["feature","bugfix","refactor","docs","chore"]},` +
		`"requireRepro":{"type":"boolean"},` +
		`"maxVerifyAttempts":{"type":"integer"},` +
		`"status":{"type":"string","enum":["open","in_progress","blocked","review","done","cancelled"]},` +
		`"resolution":{"type":"string"},` +
		`"owner":{"type":"string"},` +
		`"worktreePath":{"type":"string"},` +
		`"branchName":{"type":"string"},` +
		`"workerSessionId":{"type":"string"},` +
		`"leaseTtlSeconds":{"type":"integer"},` +
		`"takeover":{"type":"boolean"},` +
		`"refreshBaseCommit":{"type":"boolean"},` +
		`"evidence":{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string"},"summary":{"type":"string"},"command":{"type":"string"},"output":{"type":"string"},"outputPath":{"type":"string"},"details":{"type":"object"}}}},` +
		`"addDependsOn":` + hiveWorkStringArray + `,` +
		`"removeDependsOn":` + hiveWorkStringArray + `` +
		`}}`

	hiveWorkWorkCompleteSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"expectedVersion":{"type":"integer"},` +
		`"completedCommit":{"type":"string","description":"Commit that landed the change."},` +
		`"resolution":{"type":"string","description":"How the work was resolved."},` +
		`"acceptanceResults":{"type":"array","items":{"type":"object","properties":{"item":{"type":"string"},"status":{"type":"string"},"evidenceId":{"type":"string"},"note":{"type":"string"}},"required":["item","status"]}}` +
		`},"required":["completedCommit","resolution"]}`

	hiveWorkKnowledgeSearchSchema = `{"type":"object","properties":{` +
		`"text":{"type":"string","description":"Keyword query."},` +
		`"limit":{"type":"integer"},` +
		`"inherit":{"type":"boolean","description":"Also search the wider layers the project inherits from."},` +
		`"kinds":{"type":"array","items":{"type":"string","enum":["memory","skill","document"]}},` +
		`"types":{"type":"array","items":{"type":"string","enum":["decision","reference","lesson","pitfall","preference","document"]}},` +
		`"tags":` + hiveWorkStringArray + `,` +
		`"includeRetired":{"type":"boolean"}` +
		`}}`

	hiveWorkEvidenceAddSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"expectedVersion":{"type":"integer"},` +
		`"kind":{"type":"string","description":"Evidence kind, for example verify, repro, note, ruling or handoff."},` +
		`"summary":{"type":"string"},` +
		`"command":{"type":"string"},` +
		`"output":{"type":"string"},` +
		`"outputPath":{"type":"string"},` +
		`"details":{"type":"object"}` +
		`},"required":["kind","summary"]}`

	hiveWorkRulingRecordSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"expectedVersion":{"type":"integer"},` +
		`"category":{"type":"string","description":"Gate the ruling waives."},` +
		`"summary":{"type":"string","description":"Why the gate is waived."}` +
		`},"required":["category","summary"]}`

	hiveWorkSignalNoteSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"kind":{"type":"string","enum":["correction","failure","fix","review-reject","lesson","other"]},` +
		`"severity":{"type":"string","enum":["info","warning","error"]},` +
		`"content":{"type":"string","description":"What the signal says."},` +
		`"summary":{"type":"string","description":"Alias of content."}` +
		`},"required":["content"]}`

	hiveWorkHandoffWriteSchema = `{"type":"object","properties":{` +
		`"workId":{"type":"string"},` +
		`"expectedVersion":{"type":"integer"},` +
		`"summary":{"type":"string","description":"What the next session must know."},` +
		`"next":{"type":"string","description":"What the next session should do first."},` +
		`"branchName":{"type":"string"},` +
		`"worktreePath":{"type":"string"}` +
		`},"required":["summary"]}`
)
