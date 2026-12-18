package telemetry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// defaultSnippetTokens is the number of tokens a search snippet keeps around
// the best match.
const defaultSnippetTokens = 16

// defaultHighlightOpen and defaultHighlightClose wrap the matched terms inside
// a snippet. Brackets are used instead of markup so that a snippet stays
// readable in a terminal, a log line and a plain text API response alike.
const (
	defaultHighlightOpen  = "["
	defaultHighlightClose = "]"
)

// AppendTranscript stores one transcript chunk and keeps the full-text index
// in sync.
//
// The transcripts_fts virtual table is an external content table that the
// store migration keeps synchronised with transcripts through its insert,
// delete and update triggers, so the chunk and its index entry are written in
// the same transaction and no separate indexing step can be missed.
//
// Re-appending a chunk with identical content writes nothing and emits no
// event. Re-appending a chunk whose content or metadata changed rewrites the
// row, which makes the update trigger replace the stale index entry.
func (i *Ingester) AppendTranscript(ctx context.Context, chunk protocol.TranscriptChunk) error {
	chunk.TranscriptID = strings.TrimSpace(chunk.TranscriptID)
	chunk.SessionID = strings.TrimSpace(chunk.SessionID)
	chunk.ProjectID = strings.TrimSpace(chunk.ProjectID)
	chunk.WorkID = strings.TrimSpace(chunk.WorkID)
	chunk.Source = strings.TrimSpace(chunk.Source)
	chunk.Role = strings.TrimSpace(chunk.Role)
	chunk.CreatedAt = truncateMicro(chunk.CreatedAt)
	if err := chunk.Validate(); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidArgument, err)
	}

	return i.store.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := getTranscriptTx(ctx, tx, chunk.TranscriptID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if err := insertTranscriptTx(ctx, tx, chunk); err != nil {
				return err
			}
			return i.appendEvent(ctx, tx, evTranscript(chunk, "appended"))
		case err != nil:
			return err
		}
		if existing.matches(chunk) {
			return nil
		}
		if err := updateTranscriptTx(ctx, tx, chunk); err != nil {
			return err
		}
		return i.appendEvent(ctx, tx, evTranscript(chunk, "updated"))
	})
}

// matches reports whether a stored chunk already holds exactly what an append
// would write, which makes the append a no-op.
func (r transcriptRow) matches(chunk protocol.TranscriptChunk) bool {
	return r.content == chunk.Content &&
		r.sessionID == chunk.SessionID &&
		r.projectID == chunk.ProjectID &&
		r.workID == chunk.WorkID &&
		r.source == chunk.Source &&
		r.role == chunk.Role &&
		r.createdAt == formatTime(chunk.CreatedAt)
}

// transcriptEventPayload is the event body of a transcript write.
type transcriptEventPayload struct {
	TranscriptID string `json:"transcript_id"`
	Action       string `json:"action"`
	SessionID    string `json:"session_id"`
	ProjectID    string `json:"project_id"`
	WorkID       string `json:"work_id,omitempty"`
	Source       string `json:"source,omitempty"`
	Role         string `json:"role,omitempty"`
}

// evTranscript builds the event record for a transcript write.
func evTranscript(chunk protocol.TranscriptChunk, action string) store.EventRecord {
	payload := transcriptEventPayload{
		TranscriptID: chunk.TranscriptID,
		Action:       action,
		SessionID:    chunk.SessionID,
		ProjectID:    chunk.ProjectID,
		WorkID:       chunk.WorkID,
		Source:       chunk.Source,
		Role:         chunk.Role,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		// The payload is a struct of strings, so marshalling cannot fail.
		body = []byte(emptyJSONObject)
	}
	return store.EventRecord{
		ProjectID: chunk.ProjectID,
		WorkID:    chunk.WorkID,
		SessionID: chunk.SessionID,
		Kind:      EventTranscriptAppended,
		Actor:     eventActor,
		Payload:   string(body),
	}
}

// TranscriptQuery narrows a full-text transcript search.
type TranscriptQuery struct {
	// Query is the raw search text. FTS5 syntax is escaped, so operators and
	// column filters are matched literally: "error: eof" searches for those
	// tokens instead of filtering on a column. A term ending in "*" is treated
	// as a prefix query. An empty query, or one that holds no searchable
	// token, is rejected with ErrEmptyQuery.
	Query string
	// Source, SessionID, ProjectID, WorkID and Role filter the hits exactly
	// when set. Source names the harness a transcript came from.
	Source    string
	SessionID string
	ProjectID string
	WorkID    string
	Role      string
	// Limit caps the number of hits. Non-positive values use the default page
	// size.
	Limit int
	// HighlightOpen and HighlightClose wrap the matched terms inside Snippet.
	// Empty values use "[" and "]".
	HighlightOpen  string
	HighlightClose string
	// SnippetTokens is the number of tokens Snippet keeps around the best
	// match. Non-positive values use a small default.
	SnippetTokens int
}

// TranscriptHit is one transcript chunk that matched a search.
type TranscriptHit struct {
	// Rank is the position of the hit in the result, starting at 1 for the
	// most relevant match.
	Rank int `json:"rank"`
	// TranscriptID, SessionID, ProjectID, WorkID, Source and Role identify the
	// chunk and the run that produced it.
	TranscriptID string `json:"transcriptId"`
	SessionID    string `json:"sessionId"`
	ProjectID    string `json:"projectId,omitempty"`
	WorkID       string `json:"workId,omitempty"`
	Source       string `json:"source"`
	Role         string `json:"role"`
	// Content is the full stored chunk.
	Content string `json:"content"`
	// Snippet is a short extract of Content around the best match with the
	// matched terms wrapped in the configured highlight markers.
	Snippet string `json:"snippet"`
	// Relevance is the raw BM25 relevance of the match. Lower is better,
	// which is why results are ordered by ascending relevance.
	Relevance float64   `json:"relevance"`
	CreatedAt time.Time `json:"createdAt"`
}

// SearchTranscripts finds transcript chunks matching req, best match first.
//
// Ordering uses FTS5's BM25 ranking, so a chunk that mentions the terms more
// often and in a shorter document ranks above one that merely contains them,
// and ties break on the transcript identifier to keep the order stable.
func (i *Ingester) SearchTranscripts(ctx context.Context, req TranscriptQuery) ([]TranscriptHit, error) {
	match := escapeFTS5(req.Query)
	if match == "" {
		return nil, ErrEmptyQuery
	}

	open := req.HighlightOpen
	if open == "" {
		open = defaultHighlightOpen
	}
	closeMark := req.HighlightClose
	if closeMark == "" {
		closeMark = defaultHighlightClose
	}
	tokens := req.SnippetTokens
	if tokens <= 0 {
		tokens = defaultSnippetTokens
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultPageSize
	}

	// The snippet arguments belong to the select list, so they are collected
	// before the where arguments and the statement is assembled in the same
	// order.
	clauses := []string{"transcripts_fts MATCH ?"}
	args := make([]any, 0, 10)
	args = append(args, open, closeMark, tokens, match)
	add := func(clause, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		clauses = append(clauses, clause)
		args = append(args, value)
	}
	add("t.source = ?", req.Source)
	add("t.session_id = ?", req.SessionID)
	add("t.project_id = ?", req.ProjectID)
	add("t.work_id = ?", req.WorkID)
	add("t.role = ?", req.Role)
	args = append(args, limit)

	query := `
		SELECT t.transcript_id, t.session_id, t.project_id, t.work_id, t.source, t.role,
		       t.content, t.created_at, bm25(transcripts_fts) AS relevance,
		       snippet(transcripts_fts, 1, ?, ?, ' ... ', ?) AS summary
		FROM transcripts_fts
		JOIN transcripts AS t ON t.rowid = transcripts_fts.rowid
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY relevance ASC, t.transcript_id ASC
		LIMIT ?`

	rows, err := i.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("telemetry: search transcripts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	hits := make([]TranscriptHit, 0, limit)
	for rows.Next() {
		var (
			hit       TranscriptHit
			projectID sql.NullString
			workID    sql.NullString
			createdAt string
		)
		if err := rows.Scan(
			&hit.TranscriptID,
			&hit.SessionID,
			&projectID,
			&workID,
			&hit.Source,
			&hit.Role,
			&hit.Content,
			&createdAt,
			&hit.Relevance,
			&hit.Snippet,
		); err != nil {
			return nil, fmt.Errorf("telemetry: scan transcript hit: %w", err)
		}
		hit.ProjectID = projectID.String
		hit.WorkID = workID.String
		hit.CreatedAt, err = parseTime(createdAt)
		if err != nil {
			return nil, err
		}
		hit.Rank = len(hits) + 1
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: search transcripts: %w", err)
	}
	return hits, nil
}

// CountTranscripts returns the number of stored transcript chunks matching the
// identifiers of req. The search text is ignored.
func (i *Ingester) CountTranscripts(ctx context.Context, req TranscriptQuery) (int, error) {
	clauses := make([]string, 0, 5)
	args := make([]any, 0, 5)
	add := func(clause, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		clauses = append(clauses, clause)
		args = append(args, value)
	}
	add("source = ?", req.Source)
	add("session_id = ?", req.SessionID)
	add("project_id = ?", req.ProjectID)
	add("work_id = ?", req.WorkID)
	add("role = ?", req.Role)

	query := "SELECT count(*) FROM transcripts"
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	var count int
	if err := i.store.ReadDB().QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("telemetry: count transcripts: %w", err)
	}
	return count, nil
}

// CheckTranscriptIndex verifies that the transcripts_fts index still agrees
// with the transcripts table.
//
// Two independent things are checked. The FTS5 integrity-check command
// re-tokenises the external content and compares it with the stored index,
// which catches a corrupted or stale index entry. That command does not notice
// a document whose index entry is simply missing, so the number of indexed
// documents is then compared against the number of stored chunks, which
// catches a write that skipped the index entirely.
//
// It returns nil when both agree and an error describing the drift otherwise,
// which is what a test or a health probe needs after a write path changed.
func (i *Ingester) CheckTranscriptIndex(ctx context.Context) error {
	if _, err := i.store.DB().ExecContext(ctx,
		"INSERT INTO transcripts_fts (transcripts_fts) VALUES ('integrity-check')",
	); err != nil {
		return fmt.Errorf("telemetry: transcript index is out of sync: %w", err)
	}

	readDB := i.store.ReadDB()
	var indexed, stored int
	if err := readDB.QueryRowContext(ctx, "SELECT count(*) FROM transcripts_fts_docsize").Scan(&indexed); err != nil {
		return fmt.Errorf("telemetry: count indexed transcripts: %w", err)
	}
	if err := readDB.QueryRowContext(ctx, "SELECT count(*) FROM transcripts").Scan(&stored); err != nil {
		return fmt.Errorf("telemetry: count stored transcripts: %w", err)
	}
	if indexed != stored {
		return fmt.Errorf("telemetry: transcript index is out of sync: %d documents indexed, %d stored", indexed, stored)
	}
	return nil
}

// escapeFTS5 renders a user query as a safe FTS5 MATCH expression.
//
// The query is split on whitespace into terms and each term becomes a quoted
// FTS5 string, where the only special character is the double quote itself.
// Column filters, boolean operators, parentheses, NEAR and punctuation are
// therefore matched literally instead of being interpreted, and no input can
// change the shape of the expression. The quoted terms are joined by
// whitespace, which FTS5 reads as an implicit AND, so every term has to occur
// in the chunk. A trailing "*" is kept outside the quotes as a prefix
// operator. Terms without a letter, digit or underscore are dropped, because
// the tokenizer indexes nothing for them and FTS5 rejects a phrase that holds
// no token.
func escapeFTS5(query string) string {
	terms := strings.Fields(query)
	parts := make([]string, 0, len(terms))
	for _, term := range terms {
		prefix := strings.HasSuffix(term, "*")
		body := strings.TrimSuffix(term, "*")
		if !tokenizable(body) {
			continue
		}
		quoted := quoteFTS5(body)
		if prefix {
			quoted += "*"
		}
		parts = append(parts, quoted)
	}
	return strings.Join(parts, " ")
}

// quoteFTS5 wraps a term in an FTS5 string, escaping embedded quotes.
func quoteFTS5(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

// tokenizable reports whether a term holds a character the tokenizer indexes.
func tokenizable(term string) bool {
	return strings.IndexFunc(term, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
	}) >= 0
}

// transcriptRow is the stored state of one chunk, used to decide whether an
// append is a no-op.
type transcriptRow struct {
	content   string
	sessionID string
	projectID string
	workID    string
	source    string
	role      string
	createdAt string
}

// getTranscriptTx reads the stored chunk with the given identifier. It returns
// sql.ErrNoRows when the chunk has not been appended yet.
func getTranscriptTx(ctx context.Context, tx *sql.Tx, transcriptID string) (transcriptRow, error) {
	var (
		row       transcriptRow
		projectID sql.NullString
		workID    sql.NullString
	)
	err := tx.QueryRowContext(ctx, `
		SELECT content, session_id, project_id, work_id, source, role, created_at
		FROM transcripts
		WHERE transcript_id = ?
	`, transcriptID).Scan(
		&row.content,
		&row.sessionID,
		&projectID,
		&workID,
		&row.source,
		&row.role,
		&row.createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return transcriptRow{}, err
		}
		return transcriptRow{}, fmt.Errorf("telemetry: read transcript %q: %w", transcriptID, err)
	}
	row.projectID = projectID.String
	row.workID = workID.String
	return row, nil
}

// insertTranscriptTx stores a new chunk. The insert trigger on transcripts
// indexes it in transcripts_fts in the same statement.
func insertTranscriptTx(ctx context.Context, tx *sql.Tx, chunk protocol.TranscriptChunk) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO transcripts (transcript_id, session_id, project_id, work_id, source, role, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		chunk.TranscriptID,
		chunk.SessionID,
		nullable(chunk.ProjectID),
		nullable(chunk.WorkID),
		chunk.Source,
		chunk.Role,
		chunk.Content,
		formatTime(chunk.CreatedAt),
	); err != nil {
		return fmt.Errorf("telemetry: insert transcript %q: %w", chunk.TranscriptID, err)
	}
	return nil
}

// updateTranscriptTx rewrites a stored chunk. The update trigger replaces the
// stale index entry with the new content.
func updateTranscriptTx(ctx context.Context, tx *sql.Tx, chunk protocol.TranscriptChunk) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE transcripts
		SET session_id = ?, project_id = ?, work_id = ?, source = ?, role = ?, content = ?, created_at = ?
		WHERE transcript_id = ?
	`,
		chunk.SessionID,
		nullable(chunk.ProjectID),
		nullable(chunk.WorkID),
		chunk.Source,
		chunk.Role,
		chunk.Content,
		formatTime(chunk.CreatedAt),
		chunk.TranscriptID,
	); err != nil {
		return fmt.Errorf("telemetry: update transcript %q: %w", chunk.TranscriptID, err)
	}
	return nil
}
