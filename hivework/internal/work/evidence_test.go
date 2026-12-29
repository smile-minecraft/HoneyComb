package work

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestInsertEvidenceInputsStoresCallerEvidence drives the evidence writer
// directly to pin the row level defaults: the kind is trimmed, an empty actor
// falls back to the request actor, and caller evidence is never server issued.
func TestInsertEvidenceInputsStoresCallerEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "evidence writer"})
	w := f.reload(created.WorkID)

	var inserted []Evidence
	err := f.store.WithTx(f.ctx, func(tx *sql.Tx) error {
		rows, err := f.svc.insertEvidenceInputs(f.ctx, tx, &w, f.clock.Now(), testActor, []EvidenceInput{
			{
				Kind:    "  " + EvidenceRuling + "  ",
				Summary: "scope override granted",
				Details: map[string]any{"topic": TopicScopeOverride},
			},
			{
				Kind:     EvidenceReview,
				Actor:    "  " + testReviewer + "  ",
				Summary:  "verdict recorded",
				ExitCode: intPtr(0),
				Details:  map[string]any{"verdict": VerdictApprove},
			},
		}, false)
		if err != nil {
			return err
		}
		inserted = rows
		return nil
	})
	if err != nil {
		t.Fatalf("insertEvidenceInputs() error = %v", err)
	}
	if len(inserted) != 2 {
		t.Fatalf("insertEvidenceInputs() inserted %d rows, want 2", len(inserted))
	}

	first := inserted[0]
	if first.Kind != EvidenceRuling {
		t.Errorf("kind = %q, want the trimmed %q", first.Kind, EvidenceRuling)
	}
	if first.Actor != testActor {
		t.Errorf("actor = %q, want the request actor %q", first.Actor, testActor)
	}
	if first.ProjectID != w.ProjectID || first.WorkID != w.WorkID {
		t.Errorf("row scope = (%q, %q), want (%q, %q)", first.ProjectID, first.WorkID, w.ProjectID, w.WorkID)
	}
	if first.ServerIssued {
		t.Error("server_issued = true, want false for caller supplied evidence")
	}
	if !strings.HasPrefix(first.EvidenceID, "ev-") {
		t.Errorf("evidence id = %q, want an ev- prefixed identifier", first.EvidenceID)
	}
	if !first.CreatedAt.Equal(f.clock.Now().UTC().Truncate(time.Microsecond)) {
		t.Errorf("created_at = %v, want the service clock", first.CreatedAt)
	}
	if first.Details["topic"] != TopicScopeOverride {
		t.Errorf("details = %v, want the ruling topic", first.Details)
	}

	second := inserted[1]
	if second.Actor != testReviewer {
		t.Errorf("actor = %q, want the trimmed explicit actor %q", second.Actor, testReviewer)
	}
	if second.ExitCode == nil || *second.ExitCode != 0 {
		t.Errorf("exit_code = %v, want an explicit zero", second.ExitCode)
	}
	if first.EvidenceID == second.EvidenceID {
		t.Errorf("both rows share the evidence id %q", first.EvidenceID)
	}

	stored := f.evidenceRows(created.WorkID)
	if len(stored) != 2 {
		t.Fatalf("listEvidence() returned %d rows, want 2", len(stored))
	}
	if stored[0].Details["topic"] != TopicScopeOverride {
		t.Errorf("stored details = %v, want the ruling topic", stored[0].Details)
	}
	if stored[1].ExitCode == nil || *stored[1].ExitCode != 0 {
		t.Errorf("stored exit_code = %v, want 0", stored[1].ExitCode)
	}
	if stored[1].DurationMS != nil {
		t.Errorf("stored duration_ms = %v, want nil when the caller did not set it", *stored[1].DurationMS)
	}
}

// TestInsertEvidenceInputsRejectsEmptyKind pins the boundary: a row without a
// kind is rejected and the surrounding transaction commits nothing.
func TestInsertEvidenceInputsRejectsEmptyKind(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "evidence kind required"})
	w := f.reload(created.WorkID)

	err := f.store.WithTx(f.ctx, func(tx *sql.Tx) error {
		_, err := f.svc.insertEvidenceInputs(f.ctx, tx, &w, f.clock.Now(), testActor, []EvidenceInput{
			{Kind: EvidenceHandoff, Summary: "first row is valid"},
			{Kind: "   ", Summary: "second row has no kind"},
		}, false)
		return err
	})
	expectCode(t, err, CodeInvalidArgument)
	if got := f.countRows("evidence"); got != 0 {
		t.Fatalf("evidence rows = %d, want 0 after a rejected batch", got)
	}
}

// TestInsertEvidenceRowDefaultsIdentifierAndTimestamp covers the single row
// writer used by the verification and review paths.
func TestInsertEvidenceRowDefaultsIdentifierAndTimestamp(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "row defaults"})
	w := f.reload(created.WorkID)

	row := Evidence{
		ProjectID: w.ProjectID,
		WorkID:    w.WorkID,
		Kind:      EvidenceVerify,
		Actor:     testActor,
		Summary:   "server issued verification",
	}
	if err := f.store.WithTx(f.ctx, func(tx *sql.Tx) error {
		return f.svc.insertEvidenceRow(f.ctx, tx, &row)
	}); err != nil {
		t.Fatalf("insertEvidenceRow() error = %v", err)
	}
	if !strings.HasPrefix(row.EvidenceID, "ev-") {
		t.Errorf("evidence id = %q, want an ev- prefixed identifier", row.EvidenceID)
	}
	if want := f.clock.Now().UTC().Truncate(time.Microsecond); !row.CreatedAt.Equal(want) {
		t.Errorf("created_at = %v, want %v", row.CreatedAt, want)
	}
	if row.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at location = %v, want UTC", row.CreatedAt.Location())
	}

	stored := f.evidenceRows(created.WorkID)
	if len(stored) != 1 {
		t.Fatalf("listEvidence() returned %d rows, want 1", len(stored))
	}
	if stored[0].EvidenceID != row.EvidenceID {
		t.Errorf("stored evidence id = %q, want %q", stored[0].EvidenceID, row.EvidenceID)
	}
}

// TestInsertEvidenceRowRejectsEmptyKind pins the guard on the single row writer.
func TestInsertEvidenceRowRejectsEmptyKind(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "row kind required"})
	w := f.reload(created.WorkID)

	err := f.store.WithTx(f.ctx, func(tx *sql.Tx) error {
		return f.svc.insertEvidenceRow(f.ctx, tx, &Evidence{ProjectID: w.ProjectID, WorkID: w.WorkID, Kind: "  "})
	})
	expectCode(t, err, CodeInvalidArgument)
	if got := f.countRows("evidence"); got != 0 {
		t.Fatalf("evidence rows = %d, want 0 after a rejected row", got)
	}
}

// TestListEvidenceOrdersChronologically checks that the rows come back ordered
// by created_at regardless of the order they were written in.
func TestListEvidenceOrdersChronologically(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "evidence order"})
	w := f.reload(created.WorkID)

	stamp := func(hour int) time.Time {
		return time.Date(2026, 2, 3, hour, 0, 0, 0, time.UTC)
	}
	written := []time.Time{stamp(3), stamp(1), stamp(2)}
	err := f.store.WithTx(f.ctx, func(tx *sql.Tx) error {
		for i, createdAt := range written {
			row := Evidence{
				ProjectID: w.ProjectID,
				WorkID:    w.WorkID,
				Kind:      EvidenceRuling,
				Actor:     testActor,
				Summary:   fmt.Sprintf("row-%d", i),
				CreatedAt: createdAt,
			}
			if err := f.svc.insertEvidenceRow(f.ctx, tx, &row); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insertEvidenceRow() error = %v", err)
	}

	rows := f.evidenceRows(created.WorkID)
	if len(rows) != len(written) {
		t.Fatalf("listEvidence() returned %d rows, want %d", len(rows), len(written))
	}
	wantOrder := []time.Time{stamp(1), stamp(2), stamp(3)}
	for i, want := range wantOrder {
		if !rows[i].CreatedAt.Equal(want) {
			t.Fatalf("row %d created_at = %v, want %v (rows = %v)", i, rows[i].CreatedAt, want, rows)
		}
	}
	// A work item without evidence returns an empty slice rather than nil.
	other := f.create(CreateInput{Title: "no evidence"})
	if got := f.evidenceRows(other.WorkID); len(got) != 0 {
		t.Fatalf("listEvidence() on a fresh work item returned %d rows, want 0", len(got))
	}
}

// TestUpdateWorkStoresCallerEvidence covers the public path: evidence attached
// to an update is persisted in the same transaction as the field patch, and it
// is never marked server issued.
func TestUpdateWorkStoresCallerEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "attach evidence"})

	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Title:           stringPtr("attach evidence (updated)"),
		Evidence: []EvidenceInput{{
			Kind:    EvidenceHandoff,
			Summary: "handing the worktree over",
			Details: map[string]any{"note": "resume from the failing test"},
		}},
	})
	if err != nil {
		t.Fatalf("UpdateWork() error = %v", err)
	}

	rows := f.evidenceRows(created.WorkID)
	if len(rows) != 1 {
		t.Fatalf("evidence rows = %d, want 1", len(rows))
	}
	if rows[0].Kind != EvidenceHandoff {
		t.Errorf("kind = %q, want %q", rows[0].Kind, EvidenceHandoff)
	}
	if rows[0].Actor != testActor {
		t.Errorf("actor = %q, want %q", rows[0].Actor, testActor)
	}
	if rows[0].ServerIssued {
		t.Error("server_issued = true, want false for caller supplied evidence")
	}
	if rows[0].Details["note"] != "resume from the failing test" {
		t.Errorf("details = %v, want the handoff note", rows[0].Details)
	}
	if rows[0].WorkID != created.WorkID {
		t.Errorf("work id = %q, want %q", rows[0].WorkID, created.WorkID)
	}

	detail, err := f.svc.GetWork(f.ctx, created.WorkID)
	if err != nil {
		t.Fatalf("GetWork() error = %v", err)
	}
	if len(detail.Evidence) != 1 {
		t.Fatalf("GetWork() evidence rows = %d, want 1", len(detail.Evidence))
	}
	if detail.Work.Version != updated.Version {
		t.Errorf("version = %d, want %d", detail.Work.Version, updated.Version)
	}
}

// TestUpdateWorkRejectedRequestCommitsNoEvidence checks the atomicity contract:
// a rejected update leaves neither the row nor its evidence behind.
func TestUpdateWorkRejectedRequestCommitsNoEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "evidence rollback"})

	_, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version + 5,
		Actor:           testActor,
		Evidence:        []EvidenceInput{{Kind: EvidenceRuling, Summary: "stale version"}},
	})
	expectCode(t, err, CodeVersionConflict)
	if got := f.countRows("evidence"); got != 0 {
		t.Fatalf("evidence rows = %d, want 0 after a version conflict", got)
	}

	_, err = f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
		Evidence:        []EvidenceInput{{Kind: "", Summary: "no kind"}},
	})
	expectCode(t, err, CodeInvalidArgument)
	if got := f.countRows("evidence"); got != 0 {
		t.Fatalf("evidence rows = %d, want 0 after a rejected evidence kind", got)
	}

	reloaded := f.reload(created.WorkID)
	if reloaded.Version != created.Version {
		t.Errorf("version = %d, want the untouched %d", reloaded.Version, created.Version)
	}
}

// stubRowScanner feeds fixed column values to scanEvidence so its NULL and
// timestamp handling can be exercised without a database row.
type stubRowScanner struct {
	values []any
	err    error
}

// Scan copies the canned values into the destinations scanEvidence asked for.
func (s stubRowScanner) Scan(dest ...any) error {
	if s.err != nil {
		return s.err
	}
	if len(dest) != len(s.values) {
		return fmt.Errorf("stubRowScanner: %d destinations, %d values", len(dest), len(s.values))
	}
	for i, value := range s.values {
		switch target := dest[i].(type) {
		case *string:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("stubRowScanner: column %d is %T, want string", i, value)
			}
			*target = text
		case *sql.NullString:
			text, ok := value.(sql.NullString)
			if !ok {
				return fmt.Errorf("stubRowScanner: column %d is %T, want sql.NullString", i, value)
			}
			*target = text
		case *sql.NullInt64:
			number, ok := value.(sql.NullInt64)
			if !ok {
				return fmt.Errorf("stubRowScanner: column %d is %T, want sql.NullInt64", i, value)
			}
			*target = number
		case *int:
			number, ok := value.(int)
			if !ok {
				return fmt.Errorf("stubRowScanner: column %d is %T, want int", i, value)
			}
			*target = number
		default:
			return fmt.Errorf("stubRowScanner: unsupported destination %T at column %d", dest[i], i)
		}
	}
	return nil
}

// evidenceRowValues returns one full row of evidence columns in the order
// scanEvidence reads them.
func evidenceRowValues() []any {
	return []any{
		"ev-1",
		testProjectID,
		sql.NullString{String: "work-1", Valid: true},
		EvidenceRuling,
		testActor,
		"model-alpha",
		"scope override granted",
		"go test ./...",
		"ok",
		sql.NullString{String: "/tmp/evidence.txt", Valid: true},
		sql.NullInt64{Int64: 0, Valid: true},
		sql.NullInt64{Int64: 1250, Valid: true},
		"hash-1",
		0,
		`{"topic":"scope-override"}`,
		"2026-01-02T03:04:05.000000Z",
	}
}

// TestScanEvidenceReadsEveryColumn pins the column order and the optional
// column decoding.
func TestScanEvidenceReadsEveryColumn(t *testing.T) {
	row, err := scanEvidence(stubRowScanner{values: evidenceRowValues()})
	if err != nil {
		t.Fatalf("scanEvidence() error = %v", err)
	}
	if row.EvidenceID != "ev-1" || row.ProjectID != testProjectID || row.WorkID != "work-1" {
		t.Errorf("identifiers = (%q, %q, %q), want the scanned values", row.EvidenceID, row.ProjectID, row.WorkID)
	}
	if row.Kind != EvidenceRuling || row.Actor != testActor || row.ActorModel != "model-alpha" {
		t.Errorf("attribution = (%q, %q, %q), want the scanned values", row.Kind, row.Actor, row.ActorModel)
	}
	if row.Summary != "scope override granted" || row.Command != "go test ./..." || row.Output != "ok" {
		t.Errorf("payload = (%q, %q, %q), want the scanned values", row.Summary, row.Command, row.Output)
	}
	if row.OutputPath != "/tmp/evidence.txt" {
		t.Errorf("output_path = %q, want %q", row.OutputPath, "/tmp/evidence.txt")
	}
	if row.ExitCode == nil || *row.ExitCode != 0 {
		t.Errorf("exit_code = %v, want an explicit zero", row.ExitCode)
	}
	if row.DurationMS == nil || *row.DurationMS != 1250 {
		t.Errorf("duration_ms = %v, want 1250", row.DurationMS)
	}
	if row.WorktreeHash != "hash-1" {
		t.Errorf("worktree_hash = %q, want hash-1", row.WorktreeHash)
	}
	if row.ServerIssued {
		t.Error("server_issued = true, want false for a stored zero")
	}
	if row.Details["topic"] != TopicScopeOverride {
		t.Errorf("details = %v, want the decoded ruling topic", row.Details)
	}
	if want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC); !row.CreatedAt.Equal(want) {
		t.Errorf("created_at = %v, want %v", row.CreatedAt, want)
	}
}

// TestScanEvidenceHandlesNullColumns checks that absent optional values decode
// to zero values instead of failing the scan.
func TestScanEvidenceHandlesNullColumns(t *testing.T) {
	values := evidenceRowValues()
	values[2] = sql.NullString{}
	values[9] = sql.NullString{}
	values[10] = sql.NullInt64{}
	values[11] = sql.NullInt64{}
	values[13] = 1
	values[14] = ""

	row, err := scanEvidence(stubRowScanner{values: values})
	if err != nil {
		t.Fatalf("scanEvidence() error = %v", err)
	}
	if row.WorkID != "" {
		t.Errorf("work id = %q, want empty for a NULL column", row.WorkID)
	}
	if row.OutputPath != "" {
		t.Errorf("output_path = %q, want empty for a NULL column", row.OutputPath)
	}
	if row.ExitCode != nil {
		t.Errorf("exit_code = %v, want nil for a NULL column", row.ExitCode)
	}
	if row.DurationMS != nil {
		t.Errorf("duration_ms = %v, want nil for a NULL column", row.DurationMS)
	}
	if !row.ServerIssued {
		t.Error("server_issued = false, want true for a stored one")
	}
	if len(row.Details) != 0 {
		t.Errorf("details = %v, want an empty map for an empty column", row.Details)
	}
}

// TestScanEvidenceRejectsMalformedTimestamp pins the error boundary: a corrupt
// created_at fails the scan instead of yielding a zero time.
func TestScanEvidenceRejectsMalformedTimestamp(t *testing.T) {
	values := evidenceRowValues()
	values[15] = "not-a-timestamp"
	if _, err := scanEvidence(stubRowScanner{values: values}); err == nil {
		t.Fatal("scanEvidence() with a malformed created_at must fail")
	}
}

// TestScanEvidencePropagatesScanError checks that a driver error is returned
// unchanged.
func TestScanEvidencePropagatesScanError(t *testing.T) {
	sentinel := errors.New("driver exploded")
	if _, err := scanEvidence(stubRowScanner{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("scanEvidence() error = %v, want %v", err, sentinel)
	}
	// A row with the wrong number of columns must not silently succeed either.
	if _, err := scanEvidence(stubRowScanner{values: evidenceRowValues()[:4]}); err == nil {
		t.Fatal("scanEvidence() with too few columns must fail")
	}
}

// TestEvidenceDetailsRoundTrip pins the JSON helpers the evidence table relies
// on, including their behaviour on unusable input.
func TestEvidenceDetailsRoundTrip(t *testing.T) {
	if got := encodeDetails(nil); got != "{}" {
		t.Errorf("encodeDetails(nil) = %q, want {}", got)
	}
	if got := encodeDetails(map[string]any{}); got != "{}" {
		t.Errorf("encodeDetails(empty) = %q, want {}", got)
	}
	if got := encodeDetails(map[string]any{"bad": func() {}}); got != "{}" {
		t.Errorf("encodeDetails(unmarshalable) = %q, want {}", got)
	}

	encoded := encodeDetails(map[string]any{"topic": TopicDiffHygiene, "count": 2})
	decoded := decodeDetails(encoded)
	if decoded["topic"] != TopicDiffHygiene {
		t.Errorf("decoded topic = %v, want %q", decoded["topic"], TopicDiffHygiene)
	}
	if decoded["count"] != float64(2) {
		t.Errorf("decoded count = %v, want 2", decoded["count"])
	}

	for _, raw := range []string{"", "   ", "null", "not json", "[]"} {
		if got := decodeDetails(raw); got == nil || len(got) != 0 {
			t.Errorf("decodeDetails(%q) = %v, want an empty non-nil map", raw, got)
		}
	}
}
