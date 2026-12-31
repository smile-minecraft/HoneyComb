// Package telemetry ingests WorkBee run telemetry into HiveWork's SQLite
// store, indexes agent transcripts for full-text search, and exposes the
// queries the scorecard engine reads from.
//
// The store owns the schema; this package owns the write and read paths. Every
// write commits its row and its event_log record in a single transaction so
// that subscribers only ever observe telemetry that is really stored.
package telemetry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Event kinds appended to the event log by this package.
const (
	// EventTelemetryIngested is emitted when a run is stored for the first
	// time, or when a previously stored run reports new state.
	EventTelemetryIngested = "telemetry.ingested"
	// EventTranscriptAppended is emitted when a transcript chunk is stored for
	// the first time, or when a stored chunk reports new content.
	EventTranscriptAppended = "transcript.appended"
)

// eventActor is recorded as the actor of events appended by this package,
// which carry no caller identity of their own.
const eventActor = "hivework"

// timeLayout is the fixed-width UTC timestamp layout used by the store.
// Fixed width keeps lexicographic ordering identical to chronological
// ordering, so range filters on started_at compare as text.
const timeLayout = "2006-01-02T15:04:05.000000Z"

// alternateLayout is accepted when parsing timestamps read back from the
// store. It keeps the package resilient to rows written with a coarser
// precision while always writing the fixed-width layout itself.
const alternateLayout = time.RFC3339Nano

// defaultPageSize is the number of rows a read returns when the caller does
// not cap it.
const defaultPageSize = 500

// emptyJSONObject is the raw_json default for a record that carries no raw
// payload.
const emptyJSONObject = "{}"

// Sentinel errors returned by this package. Callers compare them with
// errors.Is.
var (
	// ErrInvalidArgument is returned when an argument fails validation.
	ErrInvalidArgument = errors.New("telemetry: invalid argument")
	// ErrEmptyQuery is returned by SearchTranscripts when the query holds no
	// searchable token.
	ErrEmptyQuery = errors.New("telemetry: empty search query")
)

// Ingester writes and reads run telemetry and transcripts for one store.
type Ingester struct {
	store *store.Store
}

// New returns an Ingester bound to s.
func New(s *store.Store) (*Ingester, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidArgument)
	}
	return &Ingester{store: s}, nil
}

// Ingester satisfies the telemetry sink the protocol defines, so a collector
// can hand it to a component that only knows the interface.
var _ protocol.TelemetrySink = (*Ingester)(nil)

// RecordTelemetry stores rec and discards the summary of what changed, which
// is the error-only shape protocol.TelemetrySink expects.
func (i *Ingester) RecordTelemetry(ctx context.Context, rec protocol.RunTelemetry) error {
	_, err := i.IngestTelemetry(ctx, rec)
	return err
}

// IngestSummary reports what one IngestTelemetry call changed.
type IngestSummary struct {
	// RunID is the run that was written, normalised as it was stored.
	RunID string
	// Created is true when the run had no stored row before the call.
	Created bool
	// Updated is true when a stored row differed and was rewritten.
	Updated bool
	// Unchanged is true when the stored row already matched the record, which
	// makes the call a no-op.
	Unchanged bool
}

// Applied reports whether the call wrote to the store.
func (s IngestSummary) Applied() bool { return s.Created || s.Updated }

// writeAction is the outcome of writing one telemetry record inside a
// transaction.
type writeAction int

const (
	writeUnchanged writeAction = iota
	writeCreated
	writeUpdated
)

// IngestTelemetry validates rec and stores it idempotently. The telemetry row
// and its event_log record commit in the same transaction.
//
// Re-ingesting a run with unchanged content writes nothing and emits no event,
// so a replayed JSONL file or a retried collector cannot duplicate history. A
// run whose content changed since the last ingest — typically because the run
// finished and filled in its end time, stop reason and counters — rewrites the
// row and emits an event describing the change.
//
// IngestedAt is the one field filled in for the caller: when it is zero the
// current time is used, so a collector does not have to stamp the record. A
// MaxSteps of 0 is stored as-is, which the protocol defines as a run without a
// step limit.
func (i *Ingester) IngestTelemetry(ctx context.Context, rec protocol.RunTelemetry) (IngestSummary, error) {
	ingestedAtOmitted := rec.IngestedAt.IsZero()
	normalized, err := normalizeTelemetry(rec)
	if err != nil {
		return IngestSummary{}, err
	}

	summary := IngestSummary{RunID: normalized.RunID}
	err = i.store.WithTx(ctx, func(tx *sql.Tx) error {
		action, err := i.ingestTx(ctx, tx, normalized, ingestedAtOmitted)
		if err != nil {
			return err
		}
		switch action {
		case writeCreated:
			summary.Created = true
		case writeUpdated:
			summary.Updated = true
		default:
			summary.Unchanged = true
		}
		return nil
	})
	if err != nil {
		return IngestSummary{}, err
	}
	return summary, nil
}

// ingestTx writes one normalised record inside tx and appends its event.
// When the caller omitted IngestedAt and a row already exists, the stored
// timestamp is preserved before comparison so replays stay idempotent.
func (i *Ingester) ingestTx(ctx context.Context, tx *sql.Tx, rec protocol.RunTelemetry, ingestedAtOmitted bool) (writeAction, error) {
	existing, err := getTelemetryTx(ctx, tx, rec.RunID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := insertTelemetryTx(ctx, tx, rec); err != nil {
			return writeUnchanged, err
		}
		return writeCreated, i.appendEvent(ctx, tx, evTelemetry(rec, "created"))
	case err != nil:
		return writeUnchanged, err
	}

	if ingestedAtOmitted {
		rec.IngestedAt = existing.IngestedAt
	}
	same, err := sameTelemetry(existing, rec)
	if err != nil {
		return writeUnchanged, err
	}
	if same {
		return writeUnchanged, nil
	}
	if err := updateTelemetryTx(ctx, tx, rec); err != nil {
		return writeUnchanged, err
	}
	return writeUpdated, i.appendEvent(ctx, tx, evTelemetry(rec, "updated"))
}

// appendEvent writes ev to the event log inside tx.
func (i *Ingester) appendEvent(ctx context.Context, tx *sql.Tx, ev store.EventRecord) error {
	if err := i.store.AppendEventTx(ctx, tx, &ev); err != nil {
		return fmt.Errorf("telemetry: append event %q: %w", ev.Kind, err)
	}
	return nil
}

// telemetryEventPayload is the event body of a telemetry write. It carries the
// routing-relevant fields so that a subscriber can react without reading the
// row back.
type telemetryEventPayload struct {
	RunID     string `json:"run_id"`
	Action    string `json:"action"`
	SessionID string `json:"session_id"`
	ProjectID string `json:"project_id"`
	WorkID    string `json:"work_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Role      string `json:"role"`
}

// evTelemetry builds the event record for a telemetry write.
func evTelemetry(rec protocol.RunTelemetry, action string) store.EventRecord {
	payload := telemetryEventPayload{
		RunID:     rec.RunID,
		Action:    action,
		SessionID: rec.SessionID,
		ProjectID: rec.ProjectID,
		WorkID:    rec.WorkID,
		Model:     rec.Model,
		Role:      rec.Role,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		// The payload is a struct of strings, so marshalling cannot fail.
		body = []byte(emptyJSONObject)
	}
	return store.EventRecord{
		ProjectID: rec.ProjectID,
		WorkID:    rec.WorkID,
		SessionID: rec.SessionID,
		Kind:      EventTelemetryIngested,
		Actor:     eventActor,
		Payload:   string(body),
	}
}

// normalizeTelemetry validates rec and fills in the fields the store derives
// itself, so that the value written equals the value a later read returns.
//
// Timestamps are truncated to microseconds because that is the precision the
// store keeps; without the truncation a re-ingest of the same record would
// look like a change and break idempotency.
func normalizeTelemetry(rec protocol.RunTelemetry) (protocol.RunTelemetry, error) {
	rec.RunID = strings.TrimSpace(rec.RunID)
	rec.SessionID = strings.TrimSpace(rec.SessionID)
	rec.ProjectID = strings.TrimSpace(rec.ProjectID)
	rec.Role = strings.TrimSpace(rec.Role)
	if rec.IngestedAt.IsZero() {
		rec.IngestedAt = time.Now()
	}
	rec.StartedAt = truncateMicro(rec.StartedAt)
	rec.IngestedAt = truncateMicro(rec.IngestedAt)
	if rec.EndedAt != nil {
		ended := truncateMicro(*rec.EndedAt)
		rec.EndedAt = &ended
	}

	if err := rec.Validate(); err != nil {
		return protocol.RunTelemetry{}, fmt.Errorf("%w: %s", ErrInvalidArgument, err)
	}

	if len(rec.RawJSON) == 0 {
		rec.RawJSON = json.RawMessage(emptyJSONObject)
	}
	if !json.Valid(rec.RawJSON) {
		return protocol.RunTelemetry{}, fmt.Errorf("%w: rawJson must be valid JSON", ErrInvalidArgument)
	}
	return rec, nil
}

// truncateMicro rounds a timestamp to the microsecond precision the store
// keeps and forces UTC, so a value written and read back compares equal.
func truncateMicro(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

// sameTelemetry reports whether two records describe the same run state.
//
// The comparison is made over the canonical JSON encoding of both records
// rather than a hand-written field list, so a column added to the protocol
// cannot be forgotten here and silently weaken idempotency.
func sameTelemetry(a, b protocol.RunTelemetry) (bool, error) {
	left, err := json.Marshal(a)
	if err != nil {
		return false, fmt.Errorf("telemetry: encode stored run %q: %w", a.RunID, err)
	}
	right, err := json.Marshal(b)
	if err != nil {
		return false, fmt.Errorf("telemetry: encode run %q: %w", b.RunID, err)
	}
	return string(left) == string(right), nil
}

// telemetryColumns lists every run_telemetry column in the order used by the
// insert, update and select statements.
const telemetryColumns = `run_id, session_id, project_id, work_id, worktree_path,
	branch_name, harness, harness_version, model, role, prompt_prefix_hash,
	started_at, ended_at, duration_ms, stop_reason, base_commit, completed_commit,
	steps, max_steps, input_tokens, cache_read_tokens, cache_write_tokens,
	output_tokens, estimated_cost_usd, prefix_drift_count, broker_cache_hits,
	broker_cache_misses, broker_cache_rejections, codemode_search_calls,
	codemode_exec_calls, codemode_host_calls, preflight_rejects, sandbox_oom_kills,
	sandbox_timeouts, output_spill_count, policy_denies, loop_breaker_trips,
	compaction_count, exec_queue_wait_ms, ram_throttle_ms, raw_json, ingested_at`

// telemetryColumnCount is the number of columns in telemetryColumns.
const telemetryColumnCount = 42

// telemetryArgs renders rec as the positional arguments of telemetryColumns.
//
// Optional text columns are written as NULL when empty so that an absent
// identifier stays absent instead of becoming an empty string that no caller
// can tell apart from a real value.
func telemetryArgs(rec protocol.RunTelemetry) []any {
	return []any{
		rec.RunID,
		rec.SessionID,
		rec.ProjectID,
		nullable(rec.WorkID),
		nullable(rec.WorktreePath),
		nullable(rec.BranchName),
		nullable(rec.Harness),
		nullable(rec.HarnessVersion),
		nullable(rec.Model),
		rec.Role,
		nullable(rec.PromptPrefixHash),
		formatTime(rec.StartedAt),
		nullable(formatTimePtr(rec.EndedAt)),
		rec.DurationMs,
		nullable(rec.StopReason),
		nullable(rec.BaseCommit),
		nullable(rec.CompletedCommit),
		rec.Steps,
		rec.MaxSteps,
		rec.InputTokens,
		rec.CacheReadTokens,
		rec.CacheWriteTokens,
		rec.OutputTokens,
		rec.EstimatedCostUSD,
		rec.PrefixDriftCount,
		rec.BrokerCacheHits,
		rec.BrokerCacheMisses,
		rec.BrokerCacheRejections,
		rec.CodemodeSearchCalls,
		rec.CodemodeExecCalls,
		rec.CodemodeHostCalls,
		rec.PreflightRejects,
		rec.SandboxOOMKills,
		rec.SandboxTimeouts,
		rec.OutputSpillCount,
		rec.PolicyDenies,
		rec.LoopBreakerTrips,
		rec.CompactionCount,
		rec.ExecQueueWaitMs,
		rec.RAMThrottleMs,
		string(rec.RawJSON),
		formatTime(rec.IngestedAt),
	}
}

// insertTelemetryTx inserts a new run_telemetry row.
func insertTelemetryTx(ctx context.Context, tx *sql.Tx, rec protocol.RunTelemetry) error {
	query := "INSERT INTO run_telemetry (" + telemetryColumns + ") VALUES (" +
		placeholders(telemetryColumnCount) + ")"
	if _, err := tx.ExecContext(ctx, query, telemetryArgs(rec)...); err != nil {
		return fmt.Errorf("telemetry: insert run %q: %w", rec.RunID, err)
	}
	return nil
}

// updateTelemetryTx rewrites every mutable column of a stored run.
func updateTelemetryTx(ctx context.Context, tx *sql.Tx, rec protocol.RunTelemetry) error {
	assignments := commonColumns(telemetryColumns)
	query := "UPDATE run_telemetry SET " + assignments + " WHERE run_id = ?"
	args := append(telemetryArgs(rec)[1:], rec.RunID)
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("telemetry: update run %q: %w", rec.RunID, err)
	}
	return nil
}

// getTelemetryTx reads one stored run. It returns sql.ErrNoRows when the run
// has not been ingested.
func getTelemetryTx(ctx context.Context, tx *sql.Tx, runID string) (protocol.RunTelemetry, error) {
	query := "SELECT " + telemetryColumns + " FROM run_telemetry WHERE run_id = ?"
	row := tx.QueryRowContext(ctx, query, runID)
	rec, err := scanTelemetry(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.RunTelemetry{}, err
		}
		return protocol.RunTelemetry{}, fmt.Errorf("telemetry: read run %q: %w", runID, err)
	}
	return rec, nil
}

// scanTelemetry maps one run_telemetry row, which must come from a
// telemetryColumns select, back into a protocol record.
func scanTelemetry(row rowScanner) (protocol.RunTelemetry, error) {
	var (
		rec protocol.RunTelemetry
		// Every optional text column is nullable in the schema: a legacy row
		// imported with an empty source column stores NULL there, so it is
		// scanned through sql.NullString and read as an empty value.
		sessionID        sql.NullString
		projectID        sql.NullString
		workID           sql.NullString
		worktreePath     sql.NullString
		branchName       sql.NullString
		harness          sql.NullString
		harnessVersion   sql.NullString
		model            sql.NullString
		role             sql.NullString
		promptPrefixHash sql.NullString
		startedAt        sql.NullString
		endedAt          sql.NullString
		stopReason       sql.NullString
		baseCommit       sql.NullString
		completedCommit  sql.NullString
		rawJSON          string
		ingestedAt       string
	)
	if err := row.Scan(
		&rec.RunID,
		&sessionID,
		&projectID,
		&workID,
		&worktreePath,
		&branchName,
		&harness,
		&harnessVersion,
		&model,
		&role,
		&promptPrefixHash,
		&startedAt,
		&endedAt,
		&rec.DurationMs,
		&stopReason,
		&baseCommit,
		&completedCommit,
		&rec.Steps,
		&rec.MaxSteps,
		&rec.InputTokens,
		&rec.CacheReadTokens,
		&rec.CacheWriteTokens,
		&rec.OutputTokens,
		&rec.EstimatedCostUSD,
		&rec.PrefixDriftCount,
		&rec.BrokerCacheHits,
		&rec.BrokerCacheMisses,
		&rec.BrokerCacheRejections,
		&rec.CodemodeSearchCalls,
		&rec.CodemodeExecCalls,
		&rec.CodemodeHostCalls,
		&rec.PreflightRejects,
		&rec.SandboxOOMKills,
		&rec.SandboxTimeouts,
		&rec.OutputSpillCount,
		&rec.PolicyDenies,
		&rec.LoopBreakerTrips,
		&rec.CompactionCount,
		&rec.ExecQueueWaitMs,
		&rec.RAMThrottleMs,
		&rawJSON,
		&ingestedAt,
	); err != nil {
		return protocol.RunTelemetry{}, err
	}

	rec.SessionID = sessionID.String
	rec.ProjectID = projectID.String
	rec.Role = role.String
	rec.WorkID = workID.String
	rec.WorktreePath = worktreePath.String
	rec.BranchName = branchName.String
	rec.Harness = harness.String
	rec.HarnessVersion = harnessVersion.String
	rec.Model = model.String
	rec.PromptPrefixHash = promptPrefixHash.String
	rec.StopReason = stopReason.String
	rec.BaseCommit = baseCommit.String
	rec.CompletedCommit = completedCommit.String
	rec.RawJSON = json.RawMessage(rawJSON)

	// A NULL started_at imports as the zero time: the run is recorded, its
	// start was simply never captured.
	if startedAt.Valid && startedAt.String != "" {
		started, err := parseTime(startedAt.String)
		if err != nil {
			return protocol.RunTelemetry{}, err
		}
		rec.StartedAt = started
	}

	ingested, err := parseTime(ingestedAt)
	if err != nil {
		return protocol.RunTelemetry{}, err
	}
	rec.IngestedAt = ingested

	if endedAt.Valid && endedAt.String != "" {
		ended, err := parseTime(endedAt.String)
		if err != nil {
			return protocol.RunTelemetry{}, err
		}
		rec.EndedAt = &ended
	}
	return rec, nil
}

// TelemetryFilter narrows ListTelemetry. Empty fields match every row.
type TelemetryFilter struct {
	// RunID, ProjectID, WorkID, SessionID, Role, Model and Harness match
	// exactly when set.
	RunID     string
	ProjectID string
	WorkID    string
	SessionID string
	Role      string
	Model     string
	Harness   string
	// Since is an inclusive lower bound on started_at. A zero value does not
	// filter.
	Since time.Time
	// Until is an exclusive upper bound on started_at. A zero value does not
	// filter.
	Until time.Time
	// Limit caps the number of rows. Non-positive values use the default page
	// size.
	Limit int
	// Offset skips that many rows of the ordered result.
	Offset int
}

// where renders the filter as a SQL boolean expression together with its
// positional arguments.
func (f TelemetryFilter) where() (string, []any) {
	clauses := make([]string, 0, 9)
	args := make([]any, 0, 9)
	add := func(clause, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		clauses = append(clauses, clause)
		args = append(args, value)
	}
	add("run_id = ?", f.RunID)
	add("project_id = ?", f.ProjectID)
	add("work_id = ?", f.WorkID)
	add("session_id = ?", f.SessionID)
	add("role = ?", f.Role)
	add("model = ?", f.Model)
	add("harness = ?", f.Harness)
	if !f.Since.IsZero() {
		clauses = append(clauses, "started_at >= ?")
		args = append(args, formatTime(f.Since))
	}
	if !f.Until.IsZero() {
		clauses = append(clauses, "started_at < ?")
		args = append(args, formatTime(f.Until))
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// ListTelemetry returns the stored runs that match filter, oldest first.
//
// Rows are ordered by started_at and then by run_id, so the result order is
// stable and a scorecard computed from it does not depend on insertion order.
func (i *Ingester) ListTelemetry(ctx context.Context, filter TelemetryFilter) ([]protocol.RunTelemetry, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultPageSize
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	where, args := filter.where()
	query := "SELECT " + telemetryColumns + " FROM run_telemetry" + where +
		" ORDER BY started_at ASC, run_id ASC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := i.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("telemetry: list runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]protocol.RunTelemetry, 0, limit)
	for rows.Next() {
		rec, err := scanTelemetry(rows)
		if err != nil {
			return nil, fmt.Errorf("telemetry: scan run: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: list runs: %w", err)
	}
	return records, nil
}

// CountTelemetry returns the number of stored runs matching filter.
func (i *Ingester) CountTelemetry(ctx context.Context, filter TelemetryFilter) (int, error) {
	where, args := filter.where()
	var count int
	query := "SELECT count(*) FROM run_telemetry" + where
	if err := i.store.ReadDB().QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("telemetry: count runs: %w", err)
	}
	return count, nil
}

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// nullable maps the empty string to SQL NULL so that absent identifiers are
// stored as absent instead of as an empty string.
func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// formatTime renders a timestamp in the fixed-width storage layout.
func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// formatTimePtr renders an optional timestamp, returning the empty string for
// a missing one.
func formatTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return formatTime(*t)
}

// parseTime parses a stored timestamp, accepting the fixed-width layout first
// and a general RFC 3339 stamp as a fallback for rows written by another tool.
func parseTime(value string) (time.Time, error) {
	parsed, err := time.Parse(timeLayout, value)
	if err != nil {
		parsed, err = time.Parse(alternateLayout, value)
		if err != nil {
			return time.Time{}, fmt.Errorf("telemetry: invalid timestamp %q: %w", value, err)
		}
	}
	return parsed.UTC(), nil
}

// placeholders renders n comma-separated SQL placeholders.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// commonColumns renders every column of a column list after the leading key as
// an assignment list for an UPDATE statement.
func commonColumns(columns string) string {
	parts := strings.Split(columns, ",")
	assignments := make([]string, 0, len(parts))
	for _, part := range parts[1:] {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		assignments = append(assignments, name+" = ?")
	}
	return strings.Join(assignments, ", ")
}
