package engine

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/telemetry"
	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// telemetryTimeLayout is the fixed-width UTC timestamp layout the store uses.
const telemetryTimeLayout = "2006-01-02T15:04:05.000000Z"

// IngestTelemetry validates a run record and stores it idempotently: a run
// whose stored row already matches writes nothing and emits no event.
func (e *engine) IngestTelemetry(ctx context.Context, rec protocol.RunTelemetry) (IngestSummary, error) {
	summary, err := e.telemetry.IngestTelemetry(ctx, rec)
	if err != nil {
		return IngestSummary{}, err
	}
	return ingestSummaryFromTelemetry(summary), nil
}

// ingestSummaryFromTelemetry converts an ingest summary.
func ingestSummaryFromTelemetry(summary telemetry.IngestSummary) IngestSummary {
	return IngestSummary{
		RunID:     summary.RunID,
		Created:   summary.Created,
		Updated:   summary.Updated,
		Unchanged: summary.Unchanged,
	}
}

// IngestJSONLFile imports newline-delimited run telemetry from one file. A
// line that cannot be decoded or fails validation is reported while the rest of
// the file is still imported.
func (e *engine) IngestJSONLFile(ctx context.Context, path string) (BatchReport, error) {
	report, err := e.telemetry.IngestJSONLFile(ctx, path)
	if err != nil {
		return batchReportFromTelemetry(report), err
	}
	return batchReportFromTelemetry(report), nil
}

// IngestRotated imports a rotated log set: path plus the older generations
// path.1 through path.N, read oldest first.
func (e *engine) IngestRotated(ctx context.Context, path string, generations int) (BatchReport, error) {
	report, err := e.telemetry.IngestRotated(ctx, path, generations)
	if err != nil {
		return batchReportFromTelemetry(report), err
	}
	return batchReportFromTelemetry(report), nil
}

// batchReportFromTelemetry converts a JSONL batch report.
func batchReportFromTelemetry(report telemetry.BatchReport) BatchReport {
	converted := BatchReport{
		Files:     report.Files,
		Lines:     report.Lines,
		Created:   report.Created,
		Updated:   report.Updated,
		Unchanged: report.Unchanged,
		Failed:    report.Failed,
	}
	if len(report.Errors) > 0 {
		converted.Errors = make([]LineError, 0, len(report.Errors))
		for _, item := range report.Errors {
			converted.Errors = append(converted.Errors, LineError{
				File: item.File,
				Line: item.Line,
				Err:  item.Err,
			})
		}
	}
	return converted
}

// AppendTranscript stores one transcript chunk and keeps the full-text index in
// sync. Re-appending an identical chunk writes nothing.
func (e *engine) AppendTranscript(ctx context.Context, chunk protocol.TranscriptChunk) error {
	return e.telemetry.AppendTranscript(ctx, chunk)
}

// SearchTranscripts finds transcript chunks matching the query, best match
// first, ranked by FTS5 BM25.
func (e *engine) SearchTranscripts(ctx context.Context, in TranscriptSearchInput) ([]TranscriptHit, error) {
	hits, err := e.telemetry.SearchTranscripts(ctx, telemetry.TranscriptQuery{
		Query:          in.Query,
		Source:         in.Source,
		SessionID:      in.SessionID,
		ProjectID:      in.ProjectID,
		WorkID:         in.WorkID,
		Role:           in.Role,
		Limit:          in.Limit,
		HighlightOpen:  in.HighlightOpen,
		HighlightClose: in.HighlightClose,
		SnippetTokens:  in.SnippetTokens,
	})
	if err != nil {
		return nil, err
	}
	converted := make([]TranscriptHit, 0, len(hits))
	for _, hit := range hits {
		converted = append(converted, TranscriptHit{
			Rank:         hit.Rank,
			TranscriptID: hit.TranscriptID,
			SessionID:    hit.SessionID,
			ProjectID:    hit.ProjectID,
			WorkID:       hit.WorkID,
			Source:       hit.Source,
			Role:         hit.Role,
			Content:      hit.Content,
			Snippet:      hit.Snippet,
			Relevance:    hit.Relevance,
			CreatedAt:    hit.CreatedAt,
		})
	}
	return converted, nil
}

// transcriptPageSize is the number of chunks ListTranscripts returns when the
// caller does not cap it.
const transcriptPageSize = 200

// ListTranscripts returns the stored transcript chunks matching the filter,
// oldest first. It is the read path behind transcript lookups by identifier,
// session or project.
func (e *engine) ListTranscripts(ctx context.Context, in TranscriptListInput) ([]TranscriptRecord, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = transcriptPageSize
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}

	clauses := make([]string, 0, 6)
	args := make([]any, 0, 8)
	add := func(column, value string) {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			clauses = append(clauses, column+" = ?")
			args = append(args, trimmed)
		}
	}
	add("transcript_id", in.TranscriptID)
	add("session_id", in.SessionID)
	add("project_id", in.ProjectID)
	add("work_id", in.WorkID)
	add("source", in.Source)
	add("role", in.Role)

	query := `SELECT transcript_id, session_id, project_id, work_id, source, role, content, created_at FROM transcripts`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY created_at ASC, transcript_id ASC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := e.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("engine: list transcripts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]TranscriptRecord, 0, limit)
	for rows.Next() {
		record, err := scanTranscriptRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("engine: list transcripts: %w", err)
	}
	return records, nil
}

// scanTranscriptRecord reads one transcripts row. The nullable identifier
// columns are read as text with a zero value when absent.
func scanTranscriptRecord(rows *sql.Rows) (TranscriptRecord, error) {
	var (
		record    TranscriptRecord
		projectID sql.NullString
		workID    sql.NullString
		createdAt string
	)
	if err := rows.Scan(
		&record.TranscriptID,
		&record.SessionID,
		&projectID,
		&workID,
		&record.Source,
		&record.Role,
		&record.Content,
		&createdAt,
	); err != nil {
		return TranscriptRecord{}, fmt.Errorf("engine: scan transcript: %w", err)
	}
	record.ProjectID = projectID.String
	record.WorkID = workID.String
	parsed, err := parseTelemetryTime(createdAt)
	if err != nil {
		return TranscriptRecord{}, err
	}
	record.CreatedAt = parsed
	return record, nil
}

// parseTelemetryTime parses a stored timestamp, accepting both the fixed-width
// storage layout and RFC 3339.
func parseTelemetryTime(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{telemetryTimeLayout, time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("engine: invalid timestamp %q", raw)
}

// telemetryFilter converts a run filter.
func telemetryFilter(filter RunFilter) telemetry.TelemetryFilter {
	return telemetry.TelemetryFilter{
		RunID:     filter.RunID,
		ProjectID: filter.ProjectID,
		WorkID:    filter.WorkID,
		SessionID: filter.SessionID,
		Role:      filter.Role,
		Model:     filter.Model,
		Harness:   filter.Harness,
		Since:     filter.Since,
		Until:     filter.Until,
		Limit:     filter.Limit,
		Offset:    filter.Offset,
	}
}

// evalMeta converts caller metadata keyed by run id.
func evalMeta(meta map[string]RunMeta) map[string]telemetry.EvalMeta {
	converted := make(map[string]telemetry.EvalMeta, len(meta))
	for runID, entry := range meta {
		converted[runID] = telemetry.EvalMeta{
			Tags:    entry.Tags,
			Risk:    entry.Risk,
			Outcome: entry.Outcome,
		}
	}
	return converted
}

// Scorecard scores the stored runs against the five dimensions: first pass
// success, diff hygiene, stability, efficiency and cost against latency.
func (e *engine) Scorecard(ctx context.Context, in ScorecardInput) (eval.Scorecard, error) {
	records, err := e.telemetry.EvalRecords(ctx, telemetryFilter(in.Filter), evalMeta(in.Meta))
	if err != nil {
		return eval.Scorecard{}, err
	}
	return eval.Score(records, eval.Selection{
		Role:  in.Role,
		Model: in.Model,
		Tags:  in.Tags,
	})
}

// RecommendModel ranks the models that executed runs of a role and tech stack,
// which is the routing question asked before dispatching work.
func (e *engine) RecommendModel(ctx context.Context, in RecommendInput) ([]eval.Candidate, error) {
	records, err := e.telemetry.EvalRecords(ctx, telemetryFilter(in.Filter), evalMeta(in.Meta))
	if err != nil {
		return nil, err
	}
	return eval.RecommendModel(records, in.Role, in.Tags)
}
