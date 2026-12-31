package migrate

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/hivework/internal/telemetry"
)

// legacyTelemetrySchema is a legacy run telemetry table that predates several
// HiveWork columns and leaves every optional column nullable, which is how the
// older export spelled a run that never recorded them.
func legacyTelemetrySchema() string {
	return `CREATE TABLE run_telemetry (
		run_id TEXT PRIMARY KEY,
		session_id TEXT,
		project_id TEXT,
		work_id TEXT,
		harness TEXT,
		model TEXT,
		role TEXT,
		started_at TEXT,
		ended_at TEXT,
		duration_ms INTEGER,
		stop_reason TEXT,
		steps INTEGER,
		input_tokens INTEGER,
		cache_read_tokens INTEGER,
		cache_write_tokens INTEGER,
		output_tokens INTEGER,
		estimated_cost_usd REAL,
		raw_json TEXT
	)`
}

// telemetryInsert writes one legacy run row with the same column list.
const telemetryInsert = `INSERT INTO run_telemetry (
	run_id, session_id, project_id, work_id, harness, model, role, started_at, ended_at,
	duration_ms, stop_reason, steps, input_tokens, cache_read_tokens, cache_write_tokens,
	output_tokens, estimated_cost_usd, raw_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// TestMigrateNormalizesTelemetryRows pins three defects of the telemetry
// importer at once: a timestamp in a legacy spelling is normalized to the store
// layout, a timestamp that cannot be read becomes NULL with a warning instead
// of aborting the run, and a row whose duration_ms is negative is reported as a
// failed row instead of rolling the whole migration back.
func TestMigrateNormalizesTelemetryRows(t *testing.T) {
	source := legacyDB(t, legacyTelemetrySchema(),
		`INSERT INTO run_telemetry VALUES ('run-ok', NULL, NULL, NULL, 'legacy', 'model-alpha', 'worker',
			'2026-01-02 03:04:05', '2026-01-02T03:05:05Z', 60000, 'completed', 3, 100, 20, 10, 30, 0.5, '{"note":"legacy"}')`,
		`INSERT INTO run_telemetry VALUES ('run-negative', 'sess-2', NULL, NULL, 'legacy', 'model-alpha', 'worker',
			'2026-01-02T03:04:05Z', NULL, -5, 'completed', 1, 10, 0, 0, 0, 0.1, '{}')`,
		`INSERT INTO run_telemetry VALUES ('run-bad-stamp', 'sess-3', NULL, NULL, 'legacy', 'model-alpha', 'worker',
			'yesterday', NULL, 10, 'completed', 1, 10, 0, 0, 0, 0.1, '{}')`,
	)
	target := filepath.Join(t.TempDir(), "hivework.db")

	report, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	table := report.Table("run_telemetry")
	if table.Scanned != 3 || table.Migrated != 2 || table.Skipped != 0 || table.Failed != 1 {
		t.Fatalf("run_telemetry report = %+v, want 3 scanned, 2 migrated, 1 failed", table)
	}
	if !warningsContain(report.Warnings, "run-negative") || !warningsContain(report.Warnings, "duration_ms") {
		t.Fatalf("warnings = %v, want one naming the negative duration of run-negative", report.Warnings)
	}
	if got := countMatching(t, target, "SELECT COUNT(*) FROM run_telemetry WHERE run_id = ?", "run-negative"); got != 0 {
		t.Fatalf("rows imported with a negative duration = %d, want 0", got)
	}

	if got := targetValue(t, target, "SELECT started_at FROM run_telemetry WHERE run_id = ?", "run-ok"); got != "2026-01-02T03:04:05.000000Z" {
		t.Fatalf("started_at = %q, want the normalized store timestamp", got)
	}
	if got := targetValue(t, target, "SELECT ended_at FROM run_telemetry WHERE run_id = ?", "run-ok"); got != "2026-01-02T03:05:05.000000Z" {
		t.Fatalf("ended_at = %q, want the normalized store timestamp", got)
	}
	if got := targetValue(t, target, "SELECT started_at FROM run_telemetry WHERE run_id = ?", "run-bad-stamp"); got != "" {
		t.Fatalf("started_at of the unreadable stamp = %q, want NULL", got)
	}
	if !warningsContain(report.Warnings, "run-bad-stamp") {
		t.Fatalf("warnings = %v, want one naming the unreadable timestamp of run-bad-stamp", report.Warnings)
	}

	// The migrated rows stay readable: the columns the legacy row never filled
	// are NULL, and the telemetry reader must answer with the row instead of
	// failing on the NULL scan.
	ctx := context.Background()
	st, err := store.Open(ctx, target)
	if err != nil {
		t.Fatalf("store.Open(target): %v", err)
	}
	defer func() { _ = st.Close() }()
	ingester, err := telemetry.New(st)
	if err != nil {
		t.Fatalf("telemetry.New(): %v", err)
	}
	runs, err := ingester.ListTelemetry(ctx, telemetry.TelemetryFilter{RunID: "run-ok"})
	if err != nil {
		t.Fatalf("ListTelemetry(migrated run) = %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("ListTelemetry(migrated run) returned %d rows, want 1", len(runs))
	}
	if runs[0].SessionID != "" || runs[0].ProjectID != "" {
		t.Fatalf("migrated run = (%q, %q), want empty session and project", runs[0].SessionID, runs[0].ProjectID)
	}
	if runs[0].DurationMs != 60000 || runs[0].Steps != 3 {
		t.Fatalf("migrated run duration/steps = (%d, %d), want (60000, 3)", runs[0].DurationMs, runs[0].Steps)
	}
	if got := runs[0].StartedAt.UTC().Format("2006-01-02T15:04:05.000000Z"); got != "2026-01-02T03:04:05.000000Z" {
		t.Fatalf("migrated run startedAt = %q, want the normalized stamp", got)
	}
}
