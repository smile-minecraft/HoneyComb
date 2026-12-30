package migrate

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// mappingSnapshot reads every id_mappings row in a stable order so two runs can
// be compared row by row, including the timestamp each mapping was recorded at.
func mappingSnapshot(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(path))
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT source_system, source_table, source_id, target_table, target_id, migrated_at
		FROM id_mappings ORDER BY source_system, source_table, source_id`)
	if err != nil {
		t.Fatalf("query id_mappings: %v", err)
	}
	defer func() { _ = rows.Close() }()
	snapshot := []string{}
	for rows.Next() {
		var sourceSystem, sourceTable, sourceID, targetTable, targetID, migratedAt string
		if err := rows.Scan(&sourceSystem, &sourceTable, &sourceID, &targetTable, &targetID, &migratedAt); err != nil {
			t.Fatalf("scan id_mappings: %v", err)
		}
		snapshot = append(snapshot, strings.Join([]string{
			sourceSystem, sourceTable, sourceID, targetTable, targetID, migratedAt,
		}, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read id_mappings: %v", err)
	}
	return snapshot
}

// appendLegacyRow writes one more row into an existing legacy database, which
// is how a replay with new source data is simulated.
func appendLegacyRow(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(statement); err != nil {
		t.Fatalf("exec %q: %v", statement, err)
	}
}

// importedTables lists every target table the legacy fixture populates.
var importedTables = []string{
	"projects",
	"work_items",
	"work_dependencies",
	"evidence",
	"knowledge_entries",
	"knowledge_revisions",
	"signals",
	"run_telemetry",
	"transcripts",
	"event_log",
	"id_mappings",
}

// TestMigrateReplayKeepsMappingsAndSkipsEveryRow replays one legacy source into
// the same target twice and pins the idempotency contract: the second run writes
// nothing, reports every row as skipped, and leaves the mapping table, the row
// counts and the stored timestamps exactly as the first run left them.
func TestMigrateReplayKeepsMappingsAndSkipsEveryRow(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	opts := Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}

	first, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(first) = %v", err)
	}
	if first.Failed != 0 {
		t.Fatalf("Migrate(first) failed rows = %d, warnings = %v", first.Failed, first.Warnings)
	}
	if first.Migrated == 0 {
		t.Fatal("Migrate(first) migrated no rows")
	}

	mappingsAfterFirst := mappingSnapshot(t, target)
	if len(mappingsAfterFirst) == 0 {
		t.Fatal("the first run recorded no id_mappings rows")
	}
	countsAfterFirst := make(map[string]int, len(importedTables))
	for _, table := range importedTables {
		countsAfterFirst[table] = countRows(t, target, table)
	}

	second, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(replay) = %v", err)
	}
	if second.DryRun {
		t.Error("Migrate(replay) reported a dry run")
	}
	if second.Migrated != 0 {
		t.Errorf("replay migrated %d rows, want 0", second.Migrated)
	}
	if second.Failed != 0 {
		t.Errorf("replay failed rows = %d, want 0", second.Failed)
	}
	if second.Skipped != first.Migrated {
		t.Errorf("replay skipped %d rows, want the %d rows the first run migrated", second.Skipped, first.Migrated)
	}
	if second.Scanned != first.Scanned {
		t.Errorf("replay scanned %d rows, want the %d the first run scanned", second.Scanned, first.Scanned)
	}
	for _, table := range second.Tables {
		if table.Migrated != 0 {
			t.Errorf("table %q (%q) migrated %d rows on the replay, want 0", table.SourceTable, table.TargetTable, table.Migrated)
		}
		if table.Failed != 0 {
			t.Errorf("table %q (%q) failed %d rows on the replay, want 0", table.SourceTable, table.TargetTable, table.Failed)
		}
	}

	// Nothing may be written a second time, including the mappings themselves.
	for _, table := range importedTables {
		if got := countRows(t, target, table); got != countsAfterFirst[table] {
			t.Errorf("%s rows after the replay = %d, want the untouched %d", table, got, countsAfterFirst[table])
		}
	}
	mappingsAfterSecond := mappingSnapshot(t, target)
	if len(mappingsAfterSecond) != len(mappingsAfterFirst) {
		t.Fatalf("id_mappings rows after the replay = %d, want %d", len(mappingsAfterSecond), len(mappingsAfterFirst))
	}
	for i := range mappingsAfterFirst {
		if mappingsAfterFirst[i] != mappingsAfterSecond[i] {
			t.Fatalf("id_mappings row %d = %q after the replay, want the unchanged %q", i, mappingsAfterSecond[i], mappingsAfterFirst[i])
		}
	}
}

// TestMigrateReplayImportsOnlyNewLegacyRows checks that a replay over a source
// that gained one row imports exactly that row and leaves the previously
// migrated rows and their mappings alone.
func TestMigrateReplayImportsOnlyNewLegacyRows(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	opts := Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}

	first, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(first) = %v", err)
	}
	workItemsBefore := countRows(t, target, "work_items")
	mappingsBefore := mappingSnapshot(t, target)

	appendLegacyRow(t, source, `INSERT INTO work_items (work_id, project_id, title, work_type, objective, status, owner, risk, scope_paths, acceptance_criteria, base_commit, version, created_at, updated_at)
		VALUES ('work-legacy-3', 'proj-legacy', 'Third legacy work', 'docs', 'document the replay', 'open', '', 'low',
			'["docs/**"]', '["docs updated"]', '3333333333333333333333333333333333333333', 1, '2026-01-03T03:04:05Z', '2026-01-03T03:04:05Z')`)

	report, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(replay) = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate(replay) failed rows = %d, warnings = %v", report.Failed, report.Warnings)
	}
	if report.Migrated == 0 {
		t.Fatal("Migrate(replay) migrated nothing, want the new legacy work item")
	}
	if got := countRows(t, target, "work_items"); got != workItemsBefore+1 {
		t.Fatalf("work_items rows after the replay = %d, want %d", got, workItemsBefore+1)
	}
	if title := targetValue(t, target, "SELECT title FROM work_items WHERE work_id = ?", "work-legacy-3"); title != "Third legacy work" {
		t.Errorf("migrated title = %q, want %q", title, "Third legacy work")
	}
	if title := targetValue(t, target, "SELECT title FROM work_items WHERE work_id = ?", "work-legacy-1"); title != "First legacy work" {
		t.Errorf("previously migrated title = %q, want the unchanged %q", title, "First legacy work")
	}
	if mapped := targetValue(t, target,
		"SELECT target_id FROM id_mappings WHERE source_table = ? AND source_id = ?", "work_items", "work-legacy-1"); mapped != "work-legacy-1" {
		t.Errorf("id_mappings target for work-legacy-1 = %q, want the unchanged work-legacy-1", mapped)
	}
	if mapped := targetValue(t, target,
		"SELECT target_id FROM id_mappings WHERE source_table = ? AND source_id = ?", "work_items", "work-legacy-3"); mapped != "work-legacy-3" {
		t.Errorf("id_mappings target for work-legacy-3 = %q, want work-legacy-3", mapped)
	}

	mappingsAfter := mappingSnapshot(t, target)
	if len(mappingsAfter) <= len(mappingsBefore) {
		t.Fatalf("id_mappings rows after the replay = %d, want more than %d", len(mappingsAfter), len(mappingsBefore))
	}
	for i := range mappingsBefore {
		if mappingsBefore[i] != mappingsAfter[i] {
			t.Fatalf("id_mappings row %d = %q after the replay, want the unchanged %q", i, mappingsAfter[i], mappingsBefore[i])
		}
	}
	if first.Migrated == 0 {
		t.Fatal("the first run migrated no rows")
	}
}

// TestMigrateReplayAfterDryRunMatchesAFreshImport pins that a dry run neither
// records mappings nor blocks the real run that follows it.
func TestMigrateReplayAfterDryRunMatchesAFreshImport(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	opts := Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}

	dry := opts
	dry.DryRun = true
	planned, err := Migrate(context.Background(), dry)
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if planned.Failed != 0 {
		t.Fatalf("Migrate(dry run) failed rows = %d, warnings = %v", planned.Failed, planned.Warnings)
	}

	real, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if real.Migrated != planned.Migrated {
		t.Errorf("real run migrated %d rows, want the %d the dry run planned", real.Migrated, planned.Migrated)
	}
	if real.Failed != 0 {
		t.Fatalf("Migrate() failed rows = %d, warnings = %v", real.Failed, real.Warnings)
	}

	replay, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(replay) = %v", err)
	}
	if replay.Migrated != 0 {
		t.Errorf("replay after a dry run migrated %d rows, want 0", replay.Migrated)
	}
	if replay.Skipped != real.Migrated {
		t.Errorf("replay skipped %d rows, want the %d rows the real run migrated", replay.Skipped, real.Migrated)
	}
}
