package work

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// storageTimeLayout is the fixed-width UTC timestamp layout used by the
// database, so that lexicographic ordering matches chronological ordering.
const storageTimeLayout = "2006-01-02T15:04:05.000000Z"

// defaultListLimit caps ListWork when no limit is given.
const defaultListLimit = 100

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// dbtx is the statement surface shared by *sql.DB and *sql.Tx, which lets the
// read helpers serve both in-transaction and out-of-transaction callers.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// workColumns lists the work_items columns in the order scanWork reads them.
const workColumns = `work_id, project_id, kind, work_type, title, status, resolution, owner, priority, plan_id,
	objective, non_goals, context_refs, scope_paths, acceptance, acceptance_frozen, risk, require_repro,
	worktree_path, branch_name, base_commit, completed_commit, worker_session_id, lease_expires_at,
	max_verify_attempts, verify_attempts, last_error_sig, same_error_streak, review_verdict, reviewed_by,
	reviewed_version, acceptance_results, version, created_at, updated_at, created_by, updated_by`

// evidenceColumns lists the evidence columns in the order scanEvidence reads
// them.
const evidenceColumns = `evidence_id, project_id, work_id, kind, actor, actor_model, summary, command,
	output, output_path, exit_code, duration_ms, worktree_hash, server_issued, details_json, created_at`

// Service is the HiveWork work-item service. It owns the state machine, the
// dependency graph, lease based claims, ready selection, the verification
// chain and the review gates.
type Service struct {
	store    *store.Store
	clock    Clock
	git      GitInspector
	runner   CommandRunner
	errorSig func(string) string
	newID    func(prefix string) (string, error)
}

// Option configures a Service at construction time.
type Option func(*Service)

// WithClock replaces the clock used for lease expiry and evidence ordering.
func WithClock(clock Clock) Option {
	return func(s *Service) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithGitInspector replaces the repository inspector used by the gates.
func WithGitInspector(inspector GitInspector) Option {
	return func(s *Service) {
		if inspector != nil {
			s.git = inspector
		}
	}
}

// WithCommandRunner replaces the command runner used to execute verification
// contracts.
func WithCommandRunner(runner CommandRunner) Option {
	return func(s *Service) {
		if runner != nil {
			s.runner = runner
		}
	}
}

// WithErrorSignature replaces the function that derives a stable signature from
// verification output, which loopBreaker compares between attempts.
func WithErrorSignature(derive func(string) string) Option {
	return func(s *Service) {
		if derive != nil {
			s.errorSig = derive
		}
	}
}

// WithIDGenerator replaces the identifier generator used for evidence rows.
func WithIDGenerator(generate func(prefix string) (string, error)) Option {
	return func(s *Service) {
		if generate != nil {
			s.newID = generate
		}
	}
}

// New builds a Service over an already migrated store.
func New(st *store.Store, opts ...Option) (*Service, error) {
	if st == nil {
		return nil, newError(CodeInvalidArgument, "store is required", nil)
	}
	svc := &Service{store: st}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	if svc.clock == nil {
		svc.clock = systemClock{}
	}
	if svc.runner == nil {
		svc.runner = execRunner{}
	}
	if svc.git == nil {
		svc.git = newFingerprintInspector(svc.runner)
	}
	if svc.errorSig == nil {
		svc.errorSig = defaultErrorSignature
	}
	if svc.newID == nil {
		svc.newID = newPrefixedID
	}
	return svc, nil
}

// Store exposes the underlying store, which callers use to read the event log.
func (s *Service) Store() *store.Store { return s.store }

// Clock reports the service clock, which tests use to advance deterministic
// time.
func (s *Service) Clock() Clock { return s.clock }

// now returns the current time truncated to the storage resolution so that a
// value round-trips through the database unchanged.
func (s *Service) now() time.Time {
	return s.clock.Now().UTC().Truncate(time.Microsecond)
}

// formatStamp renders a timestamp in the fixed-width storage layout.
func formatStamp(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format(storageTimeLayout)
}

// parseStamp parses a stored timestamp.
func parseStamp(raw string) (time.Time, error) {
	parsed, err := time.Parse(storageTimeLayout, raw)
	if err != nil {
		// Older imports preserved millisecond or RFC 3339 timestamps from legacy rows.
		parsed, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}, fmt.Errorf("work: invalid timestamp %q: %w", raw, err)
		}
	}
	return parsed.UTC(), nil
}

// newPrefixedID returns prefix plus a random RFC 4122 version 4 identifier.
func newPrefixedID(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("work: generate identifier: %w", err)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s%x-%x-%x-%x-%x", prefix, buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// scanWork reads one work_items row.
func scanWork(row rowScanner) (Work, error) {
	var (
		w                                 Work
		status                            string
		nonGoals, contextRefs, scopePaths string
		acceptance, acceptanceResults     string
		resolution, owner, planID         sql.NullString
		worktreePath, branchName          sql.NullString
		baseCommit, completedCommit       sql.NullString
		workerSession, leaseExpiresAt     sql.NullString
		lastErrorSig, reviewVerdict       sql.NullString
		reviewedBy                        sql.NullString
		maxVerifyAttempts                 sql.NullInt64
		acceptanceFrozen, requireRepro    int
		createdAt, updatedAt              string
	)
	if err := row.Scan(
		&w.WorkID,
		&w.ProjectID,
		&w.Kind,
		&w.WorkType,
		&w.Title,
		&status,
		&resolution,
		&owner,
		&w.Priority,
		&planID,
		&w.Objective,
		&nonGoals,
		&contextRefs,
		&scopePaths,
		&acceptance,
		&acceptanceFrozen,
		&w.Risk,
		&requireRepro,
		&worktreePath,
		&branchName,
		&baseCommit,
		&completedCommit,
		&workerSession,
		&leaseExpiresAt,
		&maxVerifyAttempts,
		&w.VerifyAttempts,
		&lastErrorSig,
		&w.SameErrorStreak,
		&reviewVerdict,
		&reviewedBy,
		&w.ReviewedVersion,
		&acceptanceResults,
		&w.Version,
		&createdAt,
		&updatedAt,
		&w.CreatedBy,
		&w.UpdatedBy,
	); err != nil {
		return Work{}, err
	}

	w.Status = Status(status)
	w.Resolution = resolution.String
	w.Owner = owner.String
	w.ParentID = planID.String
	w.NonGoals = decodeStringList(nonGoals)
	w.ContextRefs = decodeStringList(contextRefs)
	w.ScopePaths = decodeStringList(scopePaths)
	w.Acceptance = decodeStringList(acceptance)
	w.AcceptanceFrozen = acceptanceFrozen == 1
	w.RequireRepro = requireRepro == 1
	w.WorktreePath = worktreePath.String
	w.BranchName = branchName.String
	w.BaseCommit = baseCommit.String
	w.CompletedCommit = completedCommit.String
	w.WorkerSessionID = workerSession.String
	w.LastErrorSig = lastErrorSig.String
	w.ReviewVerdict = reviewVerdict.String
	w.ReviewedBy = reviewedBy.String
	w.AcceptanceResults = decodeAcceptanceResults(acceptanceResults)
	w.DependsOn = []string{}

	if maxVerifyAttempts.Valid {
		value := int(maxVerifyAttempts.Int64)
		w.MaxVerifyAttempts = &value
	}
	if leaseExpiresAt.Valid && leaseExpiresAt.String != "" {
		parsed, err := parseStamp(leaseExpiresAt.String)
		if err != nil {
			return Work{}, err
		}
		w.LeaseExpiresAt = &parsed
	}
	created, err := parseStamp(createdAt)
	if err != nil {
		return Work{}, err
	}
	updated, err := parseStamp(updatedAt)
	if err != nil {
		return Work{}, err
	}
	w.CreatedAt = created
	w.UpdatedAt = updated
	return w, nil
}

// loadWork reads one work item including its dependency edges.
func loadWork(ctx context.Context, q dbtx, workID string) (*Work, error) {
	if strings.TrimSpace(workID) == "" {
		return nil, newError(CodeInvalidArgument, "work id is required", nil)
	}
	row := q.QueryRowContext(ctx, "SELECT "+workColumns+" FROM work_items WHERE work_id = ?", workID)
	work, err := scanWork(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, newError(CodeNotFound, "work item not found", map[string]any{"work_id": workID})
		}
		return nil, fmt.Errorf("work: load work item %q: %w", workID, err)
	}
	dependsOn, err := loadDependencies(ctx, q, workID)
	if err != nil {
		return nil, err
	}
	work.DependsOn = dependsOn
	return &work, nil
}

// loadDependencies returns the ids workID depends on.
func loadDependencies(ctx context.Context, q dbtx, workID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT depends_on_work_id FROM work_dependencies WHERE work_id = ? ORDER BY depends_on_work_id", workID)
	if err != nil {
		return nil, fmt.Errorf("work: load dependencies of %q: %w", workID, err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("work: scan dependency of %q: %w", workID, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read dependencies of %q: %w", workID, err)
	}
	return ids, nil
}

// loadDependents returns the ids of work items that depend on workID.
func loadDependents(ctx context.Context, q dbtx, workID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT work_id FROM work_dependencies WHERE depends_on_work_id = ? ORDER BY work_id", workID)
	if err != nil {
		return nil, fmt.Errorf("work: load dependents of %q: %w", workID, err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("work: scan dependent of %q: %w", workID, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read dependents of %q: %w", workID, err)
	}
	return ids, nil
}

// nullableText stores the empty string as SQL NULL, matching the schema's
// convention for absent identifiers and timestamps.
func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// nullableInt stores a nil pointer as SQL NULL.
func nullableInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// nullableStamp renders an optional timestamp.
func nullableStamp(value *time.Time) any {
	if value == nil {
		return nil
	}
	return formatStamp(*value)
}

// boolToInt renders a boolean as the integer the STRICT schema stores.
func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// insertWork writes a new work_items row.
func insertWork(ctx context.Context, tx dbtx, w *Work) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO work_items (
			work_id, project_id, kind, work_type, title, status, resolution, owner, priority, plan_id,
			objective, non_goals, context_refs, scope_paths, acceptance, acceptance_frozen, risk, require_repro,
			worktree_path, branch_name, base_commit, completed_commit, worker_session_id, lease_expires_at,
			max_verify_attempts, verify_attempts, last_error_sig, same_error_streak, review_verdict, reviewed_by,
			reviewed_version, acceptance_results, version, created_at, updated_at, created_by, updated_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		w.WorkID,
		w.ProjectID,
		w.Kind,
		w.WorkType,
		w.Title,
		string(w.Status),
		nullableText(w.Resolution),
		nullableText(w.Owner),
		w.Priority,
		nullableText(w.ParentID),
		w.Objective,
		encodeStringList(w.NonGoals),
		encodeStringList(w.ContextRefs),
		encodeStringList(w.ScopePaths),
		encodeStringList(w.Acceptance),
		boolToInt(w.AcceptanceFrozen),
		w.Risk,
		boolToInt(w.RequireRepro),
		nullableText(w.WorktreePath),
		nullableText(w.BranchName),
		nullableText(w.BaseCommit),
		nullableText(w.CompletedCommit),
		nullableText(w.WorkerSessionID),
		nullableStamp(w.LeaseExpiresAt),
		nullableInt(w.MaxVerifyAttempts),
		w.VerifyAttempts,
		nullableText(w.LastErrorSig),
		w.SameErrorStreak,
		nullableText(w.ReviewVerdict),
		nullableText(w.ReviewedBy),
		w.ReviewedVersion,
		encodeAcceptanceResults(w.AcceptanceResults),
		w.Version,
		formatStamp(w.CreatedAt),
		formatStamp(w.UpdatedAt),
		w.CreatedBy,
		w.UpdatedBy,
	)
	if err != nil {
		return fmt.Errorf("work: insert work item %q: %w", w.WorkID, err)
	}
	return nil
}

// updateWork persists every mutable column of w under the expected version.
// A zero row count means another writer won the race, reported as
// VERSION_CONFLICT.
func updateWork(ctx context.Context, tx dbtx, w *Work, expectedVersion int) error {
	result, err := tx.ExecContext(ctx, `
		UPDATE work_items SET
			work_type = ?, title = ?, status = ?, resolution = ?, owner = ?, priority = ?, plan_id = ?,
			objective = ?, non_goals = ?, context_refs = ?, scope_paths = ?, acceptance = ?, acceptance_frozen = ?,
			risk = ?, require_repro = ?, worktree_path = ?, branch_name = ?, base_commit = ?, completed_commit = ?,
			worker_session_id = ?, lease_expires_at = ?, max_verify_attempts = ?, verify_attempts = ?,
			last_error_sig = ?, same_error_streak = ?, review_verdict = ?, reviewed_by = ?, reviewed_version = ?,
			acceptance_results = ?, version = ?, updated_at = ?, updated_by = ?
		WHERE work_id = ? AND version = ?
	`,
		w.WorkType,
		w.Title,
		string(w.Status),
		nullableText(w.Resolution),
		nullableText(w.Owner),
		w.Priority,
		nullableText(w.ParentID),
		w.Objective,
		encodeStringList(w.NonGoals),
		encodeStringList(w.ContextRefs),
		encodeStringList(w.ScopePaths),
		encodeStringList(w.Acceptance),
		boolToInt(w.AcceptanceFrozen),
		w.Risk,
		boolToInt(w.RequireRepro),
		nullableText(w.WorktreePath),
		nullableText(w.BranchName),
		nullableText(w.BaseCommit),
		nullableText(w.CompletedCommit),
		nullableText(w.WorkerSessionID),
		nullableStamp(w.LeaseExpiresAt),
		nullableInt(w.MaxVerifyAttempts),
		w.VerifyAttempts,
		nullableText(w.LastErrorSig),
		w.SameErrorStreak,
		nullableText(w.ReviewVerdict),
		nullableText(w.ReviewedBy),
		w.ReviewedVersion,
		encodeAcceptanceResults(w.AcceptanceResults),
		w.Version,
		formatStamp(w.UpdatedAt),
		w.UpdatedBy,
		w.WorkID,
		expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("work: update work item %q: %w", w.WorkID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("work: update work item %q: %w", w.WorkID, err)
	}
	if affected != 1 {
		return newError(CodeVersionConflict, "work item was modified by another writer", map[string]any{
			"work_id":          w.WorkID,
			"expected_version": expectedVersion,
		})
	}
	return nil
}

// appendEvent records one event_log row inside the transaction, which
// publishes it after the commit succeeds.
func (s *Service) appendEvent(ctx context.Context, tx *sql.Tx, w *Work, kind, actor, sessionID string, payload map[string]any, now time.Time) error {
	details := make(map[string]any, len(payload)+3)
	for key, value := range payload {
		details[key] = value
	}
	details["work_id"] = w.WorkID
	details["project_id"] = w.ProjectID
	if _, ok := details["status"]; !ok {
		details["status"] = string(w.Status)
	}
	if _, ok := details["version"]; !ok {
		details["version"] = w.Version
	}

	record := &store.EventRecord{
		ProjectID: w.ProjectID,
		WorkID:    w.WorkID,
		SessionID: sessionID,
		Kind:      kind,
		Actor:     actor,
		Payload:   encodeDetails(details),
		CreatedAt: now,
	}
	if err := s.store.AppendEventTx(ctx, tx, record); err != nil {
		return fmt.Errorf("work: append event %q: %w", kind, err)
	}
	return nil
}

// CreateInput describes a new work item.
type CreateInput struct {
	WorkID            string
	ProjectID         string
	Kind              string
	WorkType          string
	Title             string
	Objective         string
	NonGoals          []string
	ContextRefs       []string
	ScopePaths        []string
	Acceptance        []string
	Risk              string
	Priority          string
	ParentID          string
	RequireRepro      *bool
	MaxVerifyAttempts *int
	BaseCommit        string
	DependsOn         []string
	Actor             string
}

// CreateWork inserts a work item in the open state at version 1, together with
// its dependency edges and a work.created event.
func (s *Service) CreateWork(ctx context.Context, in CreateInput) (Work, error) {
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return Work{}, newError(CodeInvalidArgument, "actor is required", nil)
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		return Work{}, newError(CodeInvalidArgument, "project_id is required", nil)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Work{}, newError(CodeInvalidArgument, "title is required", nil)
	}

	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = KindTask
	}
	if kind != KindTask && kind != KindPlan {
		return Work{}, newError(CodeInvalidArgument, "unknown work kind "+quote(kind), map[string]any{"kind": kind})
	}
	workType := strings.TrimSpace(in.WorkType)
	if workType == "" {
		workType = WorkTypeFeature
	}
	if !validWorkType(workType) {
		return Work{}, newError(CodeInvalidArgument, "unknown work type "+quote(workType), map[string]any{"work_type": workType})
	}
	priority := strings.TrimSpace(in.Priority)
	if priority == "" {
		priority = PriorityNormal
	}
	if !validPriority(priority) {
		return Work{}, newError(CodeInvalidArgument, "unknown priority "+quote(priority), map[string]any{"priority": priority})
	}
	risk := strings.ToLower(strings.TrimSpace(in.Risk))
	if !validRisk(risk) {
		return Work{}, newError(CodeInvalidArgument, "unknown risk level "+quote(risk), map[string]any{"risk": risk})
	}
	if in.MaxVerifyAttempts != nil && *in.MaxVerifyAttempts < 1 {
		return Work{}, newError(CodeInvalidArgument, "max_verify_attempts must be at least 1", map[string]any{"max_verify_attempts": *in.MaxVerifyAttempts})
	}

	workID := strings.TrimSpace(in.WorkID)
	if workID == "" {
		generated, err := s.newID("work-")
		if err != nil {
			return Work{}, err
		}
		workID = generated
	}

	requireRepro := false
	if in.RequireRepro != nil {
		requireRepro = *in.RequireRepro
	} else if workType == WorkTypeBugfix {
		requireRepro = true
	}

	baseCommit, err := validateCommitSHA(baseCommitField, in.BaseCommit)
	if err != nil {
		return Work{}, err
	}

	now := s.now()
	work := &Work{
		WorkID:            workID,
		ProjectID:         in.ProjectID,
		Kind:              kind,
		WorkType:          workType,
		Title:             title,
		Status:            StatusOpen,
		Priority:          priority,
		ParentID:          strings.TrimSpace(in.ParentID),
		Objective:         in.Objective,
		NonGoals:          sortedUnique(in.NonGoals),
		ContextRefs:       sortedUnique(in.ContextRefs),
		ScopePaths:        sortedUnique(in.ScopePaths),
		Acceptance:        uniquePreservingOrder(in.Acceptance),
		Risk:              risk,
		RequireRepro:      requireRepro,
		BaseCommit:        baseCommit,
		MaxVerifyAttempts: in.MaxVerifyAttempts,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
		CreatedBy:         actor,
		UpdatedBy:         actor,
		DependsOn:         []string{},
	}

	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		var projectMarker int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM projects WHERE project_id = ?", in.ProjectID).Scan(&projectMarker); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return newError(CodeNotFound, "project not found", map[string]any{"project_id": in.ProjectID})
			}
			return fmt.Errorf("work: check project %q: %w", in.ProjectID, err)
		}
		if work.ParentID != "" {
			if _, err := loadWork(ctx, tx, work.ParentID); err != nil {
				return err
			}
		}
		if err := insertWork(ctx, tx, work); err != nil {
			return err
		}
		if err := s.applyDependencyEdges(ctx, tx, work, actor, now, in.DependsOn, nil); err != nil {
			return err
		}
		return s.appendEvent(ctx, tx, work, EventWorkCreated, actor, "", map[string]any{
			"title":         work.Title,
			"work_type":     work.WorkType,
			"require_repro": work.RequireRepro,
		}, now)
	})
	if err != nil {
		return Work{}, err
	}
	return *work, nil
}

// Field names used when a commit object id fails validation.
const (
	baseCommitField      = "base_commit"
	completedCommitField = "completed_commit"
)

// validateCommitSHA accepts an empty value or a full lowercase/uppercase hex
// commit object ID (40 chars for SHA-1, 64 chars for SHA-256). Symbolic refs
// such as HEAD, revision expressions, and flag-like values are rejected so
// callers cannot pin a commit to a moving or unverified target. field names the
// value in the error, so base_commit and completed_commit share one rule.
func validateCommitSHA(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	invalid := func() error {
		return newError(CodeInvalidArgument, field+" must be a full 40- or 64-character hex commit SHA", map[string]any{field: trimmed})
	}
	if len(trimmed) != 40 && len(trimmed) != 64 {
		return "", invalid()
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return "", invalid()
		}
	}
	return strings.ToLower(trimmed), nil
}

// GetWork returns a work item with its dependency edges and evidence.
func (s *Service) GetWork(ctx context.Context, workID string) (WorkDetail, error) {
	work, err := loadWork(ctx, s.store.ReadDB(), workID)
	if err != nil {
		return WorkDetail{}, err
	}
	dependents, err := loadDependents(ctx, s.store.ReadDB(), workID)
	if err != nil {
		return WorkDetail{}, err
	}
	evidence, err := listEvidence(ctx, s.store.ReadDB(), workID)
	if err != nil {
		return WorkDetail{}, err
	}
	return WorkDetail{
		Work:       *work,
		DependsOn:  work.DependsOn,
		Dependents: dependents,
		Evidence:   evidence,
	}, nil
}

// ListInput filters ListWork.
type ListInput struct {
	Offset    int
	ProjectID string
	ParentID  string
	Owner     string
	Statuses  []Status
	Limit     int
}

// ListWork returns work items ordered by creation time then id.
func (s *Service) ListWork(ctx context.Context, in ListInput) ([]Work, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	var (
		clauses []string
		args    []any
	)
	if in.ProjectID != "" {
		clauses = append(clauses, "project_id = ?")
		args = append(args, in.ProjectID)
	}
	if in.ParentID != "" {
		clauses = append(clauses, "plan_id = ?")
		args = append(args, in.ParentID)
	}
	if in.Owner != "" {
		clauses = append(clauses, "owner = ?")
		args = append(args, in.Owner)
	}
	if len(in.Statuses) > 0 {
		placeholders := make([]string, 0, len(in.Statuses))
		for _, status := range in.Statuses {
			if !status.Valid() {
				return nil, newError(CodeInvalidArgument, "unknown work status "+quote(string(status)), map[string]any{"status": string(status)})
			}
			placeholders = append(placeholders, "?")
			args = append(args, string(status))
		}
		clauses = append(clauses, "status IN ("+strings.Join(placeholders, ", ")+")")
	}

	query := "SELECT " + workColumns + " FROM work_items"
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	if in.Offset < 0 {
		return nil, newError(CodeInvalidArgument, "offset must be non-negative", nil)
	}
	query += " ORDER BY created_at, work_id LIMIT ? OFFSET ?"
	args = append(args, limit, in.Offset)

	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("work: list work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	works := []Work{}
	for rows.Next() {
		work, err := scanWork(rows)
		if err != nil {
			return nil, fmt.Errorf("work: scan work item: %w", err)
		}
		works = append(works, work)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read work items: %w", err)
	}
	for i := range works {
		deps, err := loadDependencies(ctx, s.store.ReadDB(), works[i].WorkID)
		if err != nil {
			return nil, err
		}
		works[i].DependsOn = deps
	}
	return works, nil
}

// uniquePreservingOrder trims and de-duplicates items while keeping the
// caller's ordering, which acceptance criteria rely on.
func uniquePreservingOrder(items []string) []string {
	seen := make(map[string]bool, len(items))
	unique := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		unique = append(unique, trimmed)
	}
	return unique
}

// validWorkType reports whether the work type is known.
func validWorkType(value string) bool {
	switch value {
	case WorkTypeFeature, WorkTypeBugfix, WorkTypeRefactor, WorkTypeDocs, WorkTypeChore:
		return true
	default:
		return false
	}
}

// validPriority reports whether the priority is known.
func validPriority(value string) bool {
	switch value {
	case PriorityLow, PriorityNormal, PriorityHigh:
		return true
	default:
		return false
	}
}

// validRisk reports whether the risk level is known. The empty level means the
// caller did not classify the work and is treated as low risk.
func validRisk(value string) bool {
	switch value {
	case "", RiskLow, RiskMedium, RiskHigh, RiskCritical:
		return true
	default:
		return false
	}
}
