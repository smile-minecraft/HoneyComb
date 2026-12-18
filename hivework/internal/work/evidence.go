package work

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// insertEvidenceInputs stores caller supplied evidence rows. Caller evidence is
// never marked server issued: only VerifyRun can assert that a suite passed.
func (s *Service) insertEvidenceInputs(ctx context.Context, tx dbtx, w *Work, now time.Time, actor string, inputs []EvidenceInput, serverIssued bool) ([]Evidence, error) {
	inserted := make([]Evidence, 0, len(inputs))
	for _, input := range inputs {
		kind := strings.TrimSpace(input.Kind)
		if kind == "" {
			return nil, newError(CodeInvalidArgument, "evidence kind is required", map[string]any{"work_id": w.WorkID})
		}
		rowActor := strings.TrimSpace(input.Actor)
		if rowActor == "" {
			rowActor = actor
		}
		evidence := Evidence{
			ProjectID:    w.ProjectID,
			WorkID:       w.WorkID,
			Kind:         kind,
			Actor:        rowActor,
			ActorModel:   input.ActorModel,
			Summary:      input.Summary,
			Command:      input.Command,
			Output:       input.Output,
			OutputPath:   input.OutputPath,
			ExitCode:     input.ExitCode,
			ServerIssued: serverIssued,
			Details:      input.Details,
			CreatedAt:    now,
		}
		if err := s.insertEvidenceRow(ctx, tx, &evidence); err != nil {
			return nil, err
		}
		inserted = append(inserted, evidence)
	}
	return inserted, nil
}

// insertEvidenceRow writes one evidence row, assigning an identifier when the
// caller did not.
func (s *Service) insertEvidenceRow(ctx context.Context, tx dbtx, ev *Evidence) error {
	if strings.TrimSpace(ev.Kind) == "" {
		return newError(CodeInvalidArgument, "evidence kind is required", nil)
	}
	if ev.EvidenceID == "" {
		id, err := s.newID("ev-")
		if err != nil {
			return err
		}
		ev.EvidenceID = id
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = s.now()
	}
	ev.CreatedAt = ev.CreatedAt.UTC().Truncate(time.Microsecond)

	_, err := tx.ExecContext(ctx, `
		INSERT INTO evidence (
			evidence_id, project_id, work_id, kind, actor, actor_model, summary, command,
			output, output_path, exit_code, duration_ms, worktree_hash, server_issued, details_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		ev.EvidenceID,
		ev.ProjectID,
		nullableText(ev.WorkID),
		ev.Kind,
		ev.Actor,
		ev.ActorModel,
		ev.Summary,
		ev.Command,
		ev.Output,
		ev.OutputPath,
		nullableInt(ev.ExitCode),
		nullableInt(ev.DurationMS),
		ev.WorktreeHash,
		boolToInt(ev.ServerIssued),
		encodeDetails(ev.Details),
		formatStamp(ev.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("work: insert evidence %q: %w", ev.EvidenceID, err)
	}
	return nil
}

// listEvidence returns the evidence of a work item in chronological order.
func listEvidence(ctx context.Context, q dbtx, workID string) ([]Evidence, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+evidenceColumns+" FROM evidence WHERE work_id = ? ORDER BY created_at, rowid",
		workID,
	)
	if err != nil {
		return nil, fmt.Errorf("work: list evidence of %q: %w", workID, err)
	}
	defer func() { _ = rows.Close() }()

	evidence := []Evidence{}
	for rows.Next() {
		item, err := scanEvidence(rows)
		if err != nil {
			return nil, err
		}
		evidence = append(evidence, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("work: read evidence of %q: %w", workID, err)
	}
	return evidence, nil
}

// scanEvidence reads one evidence row.
func scanEvidence(row rowScanner) (Evidence, error) {
	var (
		item                   Evidence
		workID, outputPath     sql.NullString
		exitCode, durationMS   sql.NullInt64
		serverIssued           int
		detailsJSON, createdAt string
	)
	if err := row.Scan(
		&item.EvidenceID,
		&item.ProjectID,
		&workID,
		&item.Kind,
		&item.Actor,
		&item.ActorModel,
		&item.Summary,
		&item.Command,
		&item.Output,
		&outputPath,
		&exitCode,
		&durationMS,
		&item.WorktreeHash,
		&serverIssued,
		&detailsJSON,
		&createdAt,
	); err != nil {
		return Evidence{}, err
	}
	item.WorkID = workID.String
	item.OutputPath = outputPath.String
	item.ServerIssued = serverIssued == 1
	item.Details = decodeDetails(detailsJSON)
	if exitCode.Valid {
		value := int(exitCode.Int64)
		item.ExitCode = &value
	}
	if durationMS.Valid {
		value := int(durationMS.Int64)
		item.DurationMS = &value
	}
	parsed, err := parseStamp(createdAt)
	if err != nil {
		return Evidence{}, err
	}
	item.CreatedAt = parsed
	return item, nil
}
