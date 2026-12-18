package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// signalColumns lists the signals columns in scanSignal order.
const signalColumns = `signal_id, scope, domain_id, project_id, kind, content, status, severity, work_id, actor, created_at, updated_at`

// defaultSignalLimit is the page size of ListSignals when the caller passes no
// limit.
const defaultSignalLimit = 100

// SignalQuery selects signals for ListSignals.
type SignalQuery struct {
	// Scope selects the layers to read; an empty layer reads the project layer.
	Scope     protocol.SignalScope
	DomainID  string
	ProjectID string
	// Inherit includes the layers above the selected one.
	Inherit bool
	// Statuses, Kinds and Severities narrow the candidates; a nil slice means no
	// constraint.
	Statuses   []protocol.SignalStatus
	Kinds      []protocol.SignalKind
	Severities []protocol.SignalSeverity
	// WorkID keeps only the signals captured while working on one work item.
	WorkID string
	Limit  int
}

// RecordSignal stores one signal and records signal.recorded.
//
// The scope follows the same coherence rules as a knowledge entry: a global
// signal must not carry a domain or project id, a domain signal must carry an
// existing domain and no project, and a project signal must carry an existing
// project, whose domain id is filled in. Content is trimmed, must not be empty
// and may hold at most protocol.MaxSignalContentRunes runes, which is the limit
// the signals table enforces.
func (s *Service) RecordSignal(ctx context.Context, in protocol.Signal) (protocol.Signal, error) {
	scope := in.Scope
	if scope == "" {
		return protocol.Signal{}, fmt.Errorf("%w: signal scope is required", store.ErrInvalidArgument)
	}
	if err := scope.Validate(); err != nil {
		return protocol.Signal{}, fmt.Errorf("%w: scope: %v", store.ErrInvalidArgument, err)
	}
	if err := in.Kind.Validate(); err != nil {
		return protocol.Signal{}, fmt.Errorf("%w: kind: %v", store.ErrInvalidArgument, err)
	}

	content := strings.TrimSpace(in.Content)
	if content == "" {
		return protocol.Signal{}, fmt.Errorf("%w: signal content is required", store.ErrInvalidArgument)
	}
	if runes := utf8.RuneCountInString(content); runes > protocol.MaxSignalContentRunes {
		return protocol.Signal{}, fmt.Errorf("%w: signal content must be at most %d runes (got %d)",
			store.ErrInvalidArgument, protocol.MaxSignalContentRunes, runes)
	}

	status := in.Status
	if status == "" {
		status = protocol.SignalStatusOpen
	}
	if err := status.Validate(); err != nil {
		return protocol.Signal{}, fmt.Errorf("%w: status: %v", store.ErrInvalidArgument, err)
	}
	severity := in.Severity
	if severity == "" {
		severity = protocol.SignalSeverityInfo
	}
	if err := severity.Validate(); err != nil {
		return protocol.Signal{}, fmt.Errorf("%w: severity: %v", store.ErrInvalidArgument, err)
	}

	signalID := strings.TrimSpace(in.ID)
	if signalID == "" {
		generated, err := newID("sig")
		if err != nil {
			return protocol.Signal{}, err
		}
		signalID = generated
	}
	actor := actorOrDefault(in.Actor)
	workID := strings.TrimSpace(in.WorkID)

	var stored protocol.Signal
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		// Signals and knowledge entries share the three level names, so the
		// scope rules are the same and are enforced by one implementation.
		domainID, projectID, err := resolveWriteScope(ctx, tx, protocol.KnowledgeLayer(scope), in.DomainID, in.ProjectID, "signal")
		if err != nil {
			return err
		}

		existing, err := signalExists(ctx, tx, signalID)
		switch {
		case err != nil:
			return err
		case existing:
			return fmt.Errorf("%w: signal %q already exists", store.ErrConflict, signalID)
		}

		now, stamp := nowStamp()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO signals (
				signal_id, scope, domain_id, project_id, kind, content,
				status, severity, work_id, actor, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			signalID, string(scope), nullable(domainID), nullable(projectID),
			string(in.Kind), content, string(status), string(severity),
			nullable(workID), actor, stamp, stamp,
		); err != nil {
			return fmt.Errorf("knowledge: record signal %q: %w", signalID, err)
		}

		stored = protocol.Signal{
			ID:        signalID,
			Scope:     scope,
			DomainID:  domainID,
			ProjectID: projectID,
			Kind:      in.Kind,
			Content:   content,
			Status:    status,
			Severity:  severity,
			WorkID:    workID,
			Actor:     actor,
			CreatedAt: now,
			UpdatedAt: now,
		}
		return s.appendEvent(ctx, tx, EventSignalRecorded, actor, domainID, projectID, map[string]any{
			"signal_id": signalID,
			"scope":     string(scope),
			"kind":      string(in.Kind),
			"severity":  string(severity),
			"status":    string(status),
			"work_id":   workID,
		})
	})
	if err != nil {
		return protocol.Signal{}, err
	}
	return stored, nil
}

// GetSignal loads one signal by id.
func (s *Service) GetSignal(ctx context.Context, signalID string) (protocol.Signal, error) {
	signalID = strings.TrimSpace(signalID)
	if signalID == "" {
		return protocol.Signal{}, fmt.Errorf("%w: signal_id is required", store.ErrInvalidArgument)
	}
	row := s.store.ReadDB().QueryRowContext(ctx,
		`SELECT `+signalColumns+` FROM signals WHERE signal_id = ?`, signalID)
	signal, err := scanSignal(row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return protocol.Signal{}, fmt.Errorf("%w: signal %q", store.ErrNotFound, signalID)
	case err != nil:
		return protocol.Signal{}, fmt.Errorf("knowledge: get signal %q: %w", signalID, err)
	default:
		return signal, nil
	}
}

// ListSignals returns the signals matching q ordered by most recent update.
func (s *Service) ListSignals(ctx context.Context, q SignalQuery) ([]protocol.Signal, error) {
	clauses, args, err := buildSignalClauses(ctx, s.store.ReadDB(), q)
	if err != nil {
		return nil, err
	}

	query := `SELECT ` + qualifiedColumns(signalColumns, "s") + ` FROM signals AS s` + whereFromClauses(clauses)
	query += " ORDER BY s.updated_at DESC, s.signal_id ASC LIMIT ?"
	args = append(args, normalizeLimit(q.Limit, defaultSignalLimit))

	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("knowledge: list signals: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var signals []protocol.Signal
	for rows.Next() {
		signal, err := scanSignal(rows)
		if err != nil {
			return nil, fmt.Errorf("knowledge: scan signal: %w", err)
		}
		signals = append(signals, signal)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: list signals: %w", err)
	}
	return signals, nil
}

// UpdateSignalStatus moves a signal along the triage lifecycle and records the
// transition. Setting the status a signal already has is a no-op that emits no
// event.
//
// The actor of the transition is recorded on the event; the actor column of the
// signals table keeps the identity that captured the signal.
func (s *Service) UpdateSignalStatus(ctx context.Context, signalID string, status protocol.SignalStatus, actor string) (protocol.Signal, error) {
	signalID = strings.TrimSpace(signalID)
	if signalID == "" {
		return protocol.Signal{}, fmt.Errorf("%w: signal_id is required", store.ErrInvalidArgument)
	}
	if err := status.Validate(); err != nil {
		return protocol.Signal{}, fmt.Errorf("%w: status: %v", store.ErrInvalidArgument, err)
	}
	actor = actorOrDefault(actor)

	var stored protocol.Signal
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := scanSignal(tx.QueryRowContext(ctx,
			`SELECT `+signalColumns+` FROM signals WHERE signal_id = ?`, signalID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: signal %q", store.ErrNotFound, signalID)
			}
			return fmt.Errorf("knowledge: load signal %q: %w", signalID, err)
		}
		if current.Status == status {
			stored = current
			return nil
		}

		now, stamp := nowStamp()
		if _, err := tx.ExecContext(ctx,
			`UPDATE signals SET status = ?, updated_at = ? WHERE signal_id = ?`,
			string(status), stamp, signalID,
		); err != nil {
			return fmt.Errorf("knowledge: update status of signal %q: %w", signalID, err)
		}

		stored = current
		stored.Status = status
		stored.UpdatedAt = now
		return s.appendEvent(ctx, tx, EventSignalStatusChanged, actor, current.DomainID, current.ProjectID, map[string]any{
			"signal_id":       signalID,
			"scope":           string(current.Scope),
			"status":          string(status),
			"previous_status": string(current.Status),
		})
	})
	if err != nil {
		return protocol.Signal{}, err
	}
	return stored, nil
}

// signalExists reports whether a signal id is already taken.
func signalExists(ctx context.Context, q queryRower, signalID string) (bool, error) {
	var found string
	err := q.QueryRowContext(ctx, `SELECT signal_id FROM signals WHERE signal_id = ?`, signalID).Scan(&found)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("knowledge: look up signal %q: %w", signalID, err)
	default:
		return true, nil
	}
}

// buildSignalClauses renders the WHERE clauses of a signal query.
func buildSignalClauses(ctx context.Context, q queryRower, query SignalQuery) ([]string, []any, error) {
	scope := query.Scope
	if scope == "" {
		scope = protocol.SignalScopeProject
	}
	if err := scope.Validate(); err != nil {
		return nil, nil, fmt.Errorf("%w: scope: %v", store.ErrInvalidArgument, err)
	}
	clauses, args, err := buildLayerClauses(ctx, q, layerColumns{
		layer:   "s.scope",
		domain:  "s.domain_id",
		project: "s.project_id",
	}, protocol.KnowledgeLayer(scope), query.DomainID, query.ProjectID, query.Inherit)
	if err != nil {
		return nil, nil, err
	}

	if len(query.Statuses) > 0 {
		values := make([]string, 0, len(query.Statuses))
		for _, status := range query.Statuses {
			if err := status.Validate(); err != nil {
				return nil, nil, fmt.Errorf("%w: status filter: %v", store.ErrInvalidArgument, err)
			}
			values = append(values, string(status))
		}
		clause, clauseArgs := inClause("s.status", values)
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}
	if len(query.Kinds) > 0 {
		values := make([]string, 0, len(query.Kinds))
		for _, kind := range query.Kinds {
			if err := kind.Validate(); err != nil {
				return nil, nil, fmt.Errorf("%w: kind filter: %v", store.ErrInvalidArgument, err)
			}
			values = append(values, string(kind))
		}
		clause, clauseArgs := inClause("s.kind", values)
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}
	if len(query.Severities) > 0 {
		values := make([]string, 0, len(query.Severities))
		for _, severity := range query.Severities {
			if err := severity.Validate(); err != nil {
				return nil, nil, fmt.Errorf("%w: severity filter: %v", store.ErrInvalidArgument, err)
			}
			values = append(values, string(severity))
		}
		clause, clauseArgs := inClause("s.severity", values)
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}
	if workID := strings.TrimSpace(query.WorkID); workID != "" {
		clauses = append(clauses, "s.work_id = ?")
		args = append(args, workID)
	}
	return clauses, args, nil
}

// scanSignal reads one signals row in signalColumns order.
func scanSignal(row rowScanner) (protocol.Signal, error) {
	var (
		signal    protocol.Signal
		scope     string
		domainID  sql.NullString
		projectID sql.NullString
		kind      string
		status    string
		severity  string
		workID    sql.NullString
		createdAt string
		updatedAt string
	)
	if err := row.Scan(
		&signal.ID,
		&scope,
		&domainID,
		&projectID,
		&kind,
		&signal.Content,
		&status,
		&severity,
		&workID,
		&signal.Actor,
		&createdAt,
		&updatedAt,
	); err != nil {
		return protocol.Signal{}, err
	}

	signal.Scope = protocol.SignalScope(scope)
	signal.DomainID = domainID.String
	signal.ProjectID = projectID.String
	signal.Kind = protocol.SignalKind(kind)
	signal.Status = protocol.SignalStatus(status)
	signal.Severity = protocol.SignalSeverity(severity)
	signal.WorkID = workID.String

	var err error
	if signal.CreatedAt, err = parseTime(createdAt); err != nil {
		return protocol.Signal{}, err
	}
	if signal.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return protocol.Signal{}, err
	}
	return signal, nil
}
