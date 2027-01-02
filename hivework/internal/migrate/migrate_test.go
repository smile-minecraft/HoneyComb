package migrate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// legacyDB builds a synthetic legacy database in a temporary directory and
// returns its path.
func legacyDB(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer func() { _ = db.Close() }()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("exec %q: %v", statement, err)
		}
	}
	return path
}

// legacySchema creates the legacy tables the importer reads.
func legacySchema() []string {
	return []string{
		`CREATE TABLE projects (
			project_id TEXT PRIMARY KEY,
			domain_id TEXT,
			common_dir TEXT,
			root_path TEXT,
			name TEXT,
			lead_profile TEXT,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE project_worktrees (
			worktree_id TEXT PRIMARY KEY,
			project_id TEXT,
			worktree_path TEXT,
			branch_name TEXT,
			base_commit TEXT,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE work_items (
			work_id TEXT PRIMARY KEY,
			project_id TEXT,
			title TEXT,
			work_type TEXT,
			objective TEXT,
			status TEXT,
			owner TEXT,
			risk TEXT,
			scope_paths TEXT,
			acceptance_criteria TEXT,
			base_commit TEXT,
			branch_name TEXT,
			worktree_path TEXT,
			lease_expires_at TEXT,
			version INTEGER,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE work_dependencies (
			work_id TEXT,
			depends_on_work_id TEXT,
			created_at TEXT
		)`,
		`CREATE TABLE evidence (
			evidence_id TEXT PRIMARY KEY,
			work_id TEXT,
			kind TEXT,
			summary TEXT,
			payload TEXT,
			created_at TEXT
		)`,
		`CREATE TABLE knowledge_entries (
			knowledge_id TEXT PRIMARY KEY,
			layer TEXT,
			domain_id TEXT,
			project_id TEXT,
			kind TEXT,
			type TEXT,
			title TEXT,
			description TEXT,
			body TEXT,
			status TEXT,
			pinned INTEGER,
			tags TEXT,
			scope_paths TEXT,
			created_by TEXT,
			updated_by TEXT,
			current_version INTEGER,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE knowledge_revisions (
			knowledge_id TEXT,
			version INTEGER,
			title TEXT,
			description TEXT,
			body TEXT,
			change_note TEXT,
			author TEXT,
			created_at TEXT
		)`,
		`CREATE TABLE signals (
			id TEXT PRIMARY KEY,
			scope TEXT,
			domain_id TEXT,
			project_id TEXT,
			kind TEXT,
			severity TEXT,
			status TEXT,
			content TEXT,
			actor TEXT,
			work_id TEXT,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE run_telemetry (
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
		)`,
		`CREATE TABLE transcripts (
			transcript_id TEXT,
			chunk_seq INTEGER,
			session_id TEXT,
			project_id TEXT,
			source TEXT,
			role TEXT,
			content TEXT,
			created_at TEXT
		)`,
		`CREATE TABLE events (
			event_id TEXT PRIMARY KEY,
			domain_id TEXT,
			project_id TEXT,
			work_id TEXT,
			session_id TEXT,
			kind TEXT,
			actor TEXT,
			payload TEXT,
			created_at TEXT
		)`,
	}
}

// legacyFixture returns the rows of a synthetic legacy database.
func legacyFixture() []string {
	return append(legacySchema(),
		`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at)
		VALUES ('proj-legacy', 'dom-work', '/tmp/repo/.git', '/tmp/repo', 'legacy project', 'lead', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO project_worktrees (worktree_id, project_id, worktree_path, branch_name, base_commit, created_at, updated_at)
		VALUES ('wt-1', 'proj-legacy', '/tmp/worktree', 'feat/legacy', '1111111111111111111111111111111111111111', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO work_items (work_id, project_id, title, work_type, objective, status, owner, risk, scope_paths, acceptance_criteria, base_commit, version, created_at, updated_at)
		VALUES ('work-legacy-1', 'proj-legacy', 'First legacy work', 'feature', 'ship the first item', 'open', '', 'medium',
			'["hivework/**"]', '["tests pass"]', '1111111111111111111111111111111111111111', 1, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO work_items (work_id, project_id, title, work_type, objective, status, owner, risk, scope_paths, acceptance_criteria, base_commit, version, created_at, updated_at)
		VALUES ('work-legacy-2', 'proj-legacy', 'Second legacy work', 'bugfix', 'fix the second item', 'in_progress', 'worker-1', 'low',
			'["hivework/pkg/**"]', '["tests pass"]', '2222222222222222222222222222222222222222', 2, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO work_dependencies (work_id, depends_on_work_id, created_at)
		VALUES ('work-legacy-2', 'work-legacy-1', '2026-01-02T03:04:05Z')`,
		`INSERT INTO evidence (evidence_id, work_id, kind, summary, payload, created_at)
		VALUES ('ev-legacy-1', 'work-legacy-1', 'verification', 'unit suite passed', '{"passed":true}', '2026-01-02T03:04:05Z')`,

		`INSERT INTO knowledge_entries (knowledge_id, layer, domain_id, project_id, kind, type, title, description, body, status, pinned, tags, scope_paths, created_by, updated_by, current_version, created_at, updated_at)
		VALUES ('kn-legacy-1', 'domain', 'dom-work', NULL, 'memory', 'decision', 'Legacy decision', 'why the legacy decision exists',
			'The legacy decision body.', 'active', 0, '["legacy"]', '["hivework/**"]', 'lead', 'lead', 1,
			'2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO knowledge_revisions (knowledge_id, version, title, description, body, change_note, author, created_at)
		VALUES ('kn-legacy-1', 1, 'Legacy decision', 'why the legacy decision exists', 'The legacy decision body.', 'initial', 'lead', '2026-01-02T03:04:05Z')`,
		`INSERT INTO signals (id, scope, domain_id, project_id, kind, severity, status, content, actor, work_id, created_at, updated_at)
		VALUES ('sig-legacy-1', 'domain', 'dom-work', NULL, 'lesson', 'info', 'open', 'Legacy lesson learned.', 'worker-1', 'work-legacy-1', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO run_telemetry (run_id, session_id, project_id, work_id, harness, model, role, started_at, duration_ms, steps, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens, estimated_cost_usd, raw_json)
		VALUES ('run-legacy-1', 'sess-legacy', 'proj-legacy', 'work-legacy-1', 'legacy', 'model-alpha', 'worker',
			'2026-01-02T03:04:05Z', 90000, 12, 1200, 800, 100, 900, 0.42, '{"note":"legacy"}')`,
		`INSERT INTO transcripts (transcript_id, chunk_seq, session_id, project_id, source, role, content, created_at)
		VALUES ('tx-legacy-1', 0, 'sess-legacy', 'proj-legacy', 'legacy', 'assistant', 'Legacy transcript chunk about sqlite migrations.', '2026-01-02T03:04:05Z')`,
		`INSERT INTO events (event_id, domain_id, project_id, work_id, session_id, kind, actor, payload, created_at)
		VALUES ('evt-legacy-1', 'dom-work', 'proj-legacy', 'work-legacy-1', 'sess-legacy', 'work.created', 'lead',
			'{"workId":"work-legacy-1","status":"open"}', '2026-01-02T03:04:06Z')`,
		`INSERT INTO events (event_id, domain_id, project_id, work_id, session_id, kind, actor, payload, created_at)
		VALUES ('evt-legacy-2', 'dom-work', 'proj-legacy', 'work-legacy-2', 'sess-legacy-2', 'work.updated', 'worker-1',
			'{"from":"open","to":"in_progress","nested":{"attempt":2}}', '2026-01-02T03:04:07Z')`,
	)
}

// countRows counts the rows of a table in the target database.
func countRows(t *testing.T, path, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(path))
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = db.Close() }()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

// targetValue reads one text column from the target database.
func targetValue(t *testing.T, path, query string, args ...any) string {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(path))
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = db.Close() }()
	var value sql.NullString
	if err := db.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value.String
}

func TestMigrateImportsLegacyRows(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if report.DryRun {
		t.Fatal("Migrate() reported a dry run")
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate() failed rows = %d, warnings = %v", report.Failed, report.Warnings)
	}
	if report.Migrated == 0 {
		t.Fatalf("Migrate() migrated %d rows, want more than zero", report.Migrated)
	}

	if got := countRows(t, target, "projects"); got != 1 {
		t.Fatalf("projects rows = %d, want 1", got)
	}
	if got := countRows(t, target, "work_items"); got != 2 {
		t.Fatalf("work_items rows = %d, want 2", got)
	}
	if got := countRows(t, target, "work_dependencies"); got != 1 {
		t.Fatalf("work_dependencies rows = %d, want 1", got)
	}
	if got := countRows(t, target, "evidence"); got != 1 {
		t.Fatalf("evidence rows = %d, want 1", got)
	}
	if got := countRows(t, target, "knowledge_entries"); got != 1 {
		t.Fatalf("knowledge_entries rows = %d, want 1", got)
	}
	if got := countRows(t, target, "knowledge_revisions"); got < 1 {
		t.Fatalf("knowledge_revisions rows = %d, want at least 1", got)
	}
	if got := countRows(t, target, "signals"); got != 1 {
		t.Fatalf("signals rows = %d, want 1", got)
	}
	if got := countRows(t, target, "run_telemetry"); got != 1 {
		t.Fatalf("run_telemetry rows = %d, want 1", got)
	}
	if got := countRows(t, target, "transcripts"); got != 1 {
		t.Fatalf("transcripts rows = %d, want 1", got)
	}
	if got := countRows(t, target, "event_log"); got < 3 {
		t.Fatalf("event_log rows = %d, want the 2 legacy events plus migration events", got)
	}
	if got := countRows(t, target, "id_mappings"); got < 5 {
		t.Fatalf("id_mappings rows = %d, want one per migrated row", got)
	}

	title := targetValue(t, target, "SELECT title FROM work_items WHERE work_id = ?", "work-legacy-1")
	if title != "First legacy work" {
		t.Fatalf("migrated work title = %q, want %q", title, "First legacy work")
	}
	domainID := targetValue(t, target, "SELECT domain_id FROM projects WHERE project_id = ?", "proj-legacy")
	if domainID != "dom-work" {
		t.Fatalf("migrated project domain = %q, want dom-work", domainID)
	}
	mapped := targetValue(t, target,
		"SELECT target_id FROM id_mappings WHERE source_table = ? AND source_id = ?",
		"work_items", "work-legacy-1")
	if mapped != "work-legacy-1" {
		t.Fatalf("id_mappings target for work-legacy-1 = %q, want work-legacy-1", mapped)
	}
}

func TestMigratePreservesLegacyExportLosslessly(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate() failed rows = %d, warnings = %v", report.Failed, report.Warnings)
	}
	for table, want := range map[string]int{
		"projects":          1,
		"project_worktrees": 1,
		"work_items":        2,
		"work_dependencies": 1,
		"evidence":          1,
		"knowledge_entries": 1,
		"signals":           1,
		"run_telemetry":     1,
		"transcripts":       1,
	} {
		if got := countRows(t, target, table); got != want {
			t.Fatalf("%s rows = %d, want %d", table, got, want)
		}
	}
	if got := countRows(t, target, "knowledge_revisions"); got < 1 {
		t.Fatalf("knowledge_revisions rows = %d, want at least 1", got)
	}

	checks := []struct {
		name  string
		query string
		args  []any
		want  string
	}{
		{"project name", "SELECT name FROM projects WHERE project_id = ?", []any{"proj-legacy"}, "legacy project"},
		{"work objective", "SELECT objective FROM work_items WHERE work_id = ?", []any{"work-legacy-2"}, "fix the second item"},
		{"work acceptance", "SELECT acceptance FROM work_items WHERE work_id = ?", []any{"work-legacy-1"}, `["tests pass"]`},
		{"event kind", "SELECT kind FROM event_log WHERE event_id = ?", []any{"evt-legacy-1"}, "work.created"},
		{"event actor", "SELECT actor FROM event_log WHERE event_id = ?", []any{"evt-legacy-2"}, "worker-1"},
		{"event work", "SELECT work_id FROM event_log WHERE event_id = ?", []any{"evt-legacy-2"}, "work-legacy-2"},
		{"event session", "SELECT session_id FROM event_log WHERE event_id = ?", []any{"evt-legacy-1"}, "sess-legacy"},
		{"event payload", "SELECT payload FROM event_log WHERE event_id = ?", []any{"evt-legacy-2"},
			`{"from":"open","nested":{"attempt":2},"to":"in_progress"}`},
		{"event timestamp", "SELECT created_at FROM event_log WHERE event_id = ?", []any{"evt-legacy-1"},
			"2026-01-02T03:04:06.000000Z"},
		{"evidence summary", "SELECT summary FROM evidence WHERE evidence_id = ?", []any{"ev-legacy-1"}, "unit suite passed"},
		{"evidence payload", "SELECT details_json FROM evidence WHERE evidence_id = ?", []any{"ev-legacy-1"}, `{"passed":true}`},
		{"knowledge title", "SELECT title FROM knowledge_entries WHERE knowledge_id = ?", []any{"kn-legacy-1"}, "Legacy decision"},
		{"knowledge body", "SELECT body FROM knowledge_entries WHERE knowledge_id = ?", []any{"kn-legacy-1"}, "The legacy decision body."},
		{"transcript content", "SELECT content FROM transcripts WHERE transcript_id = ?", []any{"tx-legacy-1"},
			"Legacy transcript chunk about sqlite migrations."},
	}
	for _, check := range checks {
		if got := targetValue(t, target, check.query, check.args...); got != check.want {
			t.Errorf("%s = %q, want %q", check.name, got, check.want)
		}
	}

	if got := countRows(t, target, "event_log"); got < 3 {
		t.Fatalf("event_log rows = %d, want the 2 legacy events plus migration events", got)
	}
	if got := targetValue(t, target,
		"SELECT target_id FROM id_mappings WHERE source_table = ? AND source_id = ?",
		"events", "evt-legacy-1"); got != "evt-legacy-1" {
		t.Fatalf("id_mappings target for evt-legacy-1 = %q, want evt-legacy-1", got)
	}
	if got := targetValue(t, target,
		"SELECT COUNT(*) FROM event_log WHERE event_id IN ('evt-legacy-1','evt-legacy-2')"); got != "2" {
		t.Fatalf("legacy event rows in event_log = %q, want 2", got)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	opts := Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}

	first, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(first) = %v", err)
	}
	counts := map[string]int{
		"projects":          countRows(t, target, "projects"),
		"work_items":        countRows(t, target, "work_items"),
		"evidence":          countRows(t, target, "evidence"),
		"knowledge_entries": countRows(t, target, "knowledge_entries"),
		"signals":           countRows(t, target, "signals"),
		"run_telemetry":     countRows(t, target, "run_telemetry"),
		"transcripts":       countRows(t, target, "transcripts"),
		"id_mappings":       countRows(t, target, "id_mappings"),
		"event_log":         countRows(t, target, "event_log"),
	}

	second, err := Migrate(context.Background(), opts)
	if err != nil {
		t.Fatalf("Migrate(second) = %v", err)
	}
	if second.Migrated != 0 {
		t.Fatalf("second run migrated %d rows, want 0", second.Migrated)
	}
	if second.Skipped == 0 {
		t.Fatal("second run reported no skipped rows")
	}
	if first.Migrated != second.Skipped+second.Failed {
		t.Fatalf("second run skipped %d and failed %d rows, want %d",
			second.Skipped, second.Failed, first.Migrated)
	}
	for table, want := range counts {
		if got := countRows(t, target, table); got != want {
			t.Fatalf("%s rows after the second run = %d, want %d", table, got, want)
		}
	}
}

func TestMigrateDryRunWritesNothing(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	dir := t.TempDir()
	target := filepath.Join(dir, "hivework.db")

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if !report.DryRun {
		t.Fatal("Migrate(dry run) did not report a dry run")
	}
	if report.Migrated == 0 {
		t.Fatal("Migrate(dry run) reported nothing to migrate")
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate(dry run) failed rows = %d, warnings = %v", report.Failed, report.Warnings)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("Migrate(dry run) created the target database: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the target directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Migrate(dry run) wrote %d files into the target directory", len(entries))
	}
}

func TestMigrateDryRunLeavesAnExistingTargetUntouched(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	opts := Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}

	if _, err := Migrate(context.Background(), opts); err != nil {
		t.Fatalf("Migrate(first) = %v", err)
	}
	before, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}

	dry := opts
	dry.DryRun = true
	report, err := Migrate(context.Background(), dry)
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if report.Migrated != 0 || report.Skipped == 0 {
		t.Fatalf("dry run over an imported target = %+v, want everything skipped", report)
	}
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("a dry run modified the existing target database")
	}
}

func TestMigrateRejectsBadOptions(t *testing.T) {
	source := legacyDB(t, legacyFixture()...)
	ctx := context.Background()

	if _, err := Migrate(ctx, Options{TargetPath: filepath.Join(t.TempDir(), "a.db")}); err == nil {
		t.Fatal("Migrate without a source must fail")
	}
	if _, err := Migrate(ctx, Options{SourcePath: source}); err == nil {
		t.Fatal("Migrate without a target must fail")
	}
	if _, err := Migrate(ctx, Options{SourcePath: source, TargetPath: source}); err == nil {
		t.Fatal("Migrate onto the source must fail")
	}
	if _, err := Migrate(ctx, Options{SourcePath: filepath.Join(t.TempDir(), "missing.db"), TargetPath: filepath.Join(t.TempDir(), "b.db")}); err == nil {
		t.Fatal("Migrate from a missing source must fail")
	}
}

func TestMigrateSpecialCharacterPaths(t *testing.T) {
	dir := t.TempDir()
	rawSource := legacyDB(t, legacyFixture()...)
	data, err := os.ReadFile(rawSource)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// A Windows file name cannot contain '?'; the other URI-significant
	// characters ('#', '%' and a space) stay to exercise the escaping there.
	suffix := "legacy#v1?copy%201.db"
	if runtime.GOOS == "windows" {
		suffix = "legacy#v1 copy%201.db"
	}
	source := filepath.Join(dir, suffix)
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatalf("write special source: %v", err)
	}
	target := filepath.Join(dir, strings.Replace(suffix, "legacy", "target", 1))

	dry, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if dry.Failed != 0 || dry.Migrated == 0 {
		t.Fatalf("dry run report = %+v, warnings=%v", dry, dry.Warnings)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run created target %q (err=%v)", target, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("dry run left unexpected files in %s: %v", dir, names)
	}

	first, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil || first.Failed != 0 || first.Migrated == 0 {
		t.Fatalf("first Migrate = (%+v, %v), warnings=%v", first, err, first.Warnings)
	}
	second, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil || second.Failed != 0 || second.Migrated != 0 || second.Skipped == 0 {
		t.Fatalf("second Migrate = (%+v, %v), warnings=%v", second, err, second.Warnings)
	}
}

func TestMigrateReplayAndDryRunWithNumericEntryIDs(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "numeric-legacy.db")
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatalf("open source: %v", err)
	}
	stmts := []string{
		`CREATE TABLE knowledge_entries (
			id INTEGER PRIMARY KEY,
			knowledge_id TEXT NOT NULL,
			layer TEXT NOT NULL,
			kind TEXT NOT NULL,
			type TEXT NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL,
			body TEXT NOT NULL,
			status TEXT NOT NULL,
			current_version INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE knowledge_revisions (
			entry_id INTEGER NOT NULL,
			version INTEGER NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL,
			body TEXT NOT NULL,
			updated_by TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE knowledge_vectors (
			entry_id INTEGER PRIMARY KEY,
			embed_model TEXT NOT NULL,
			dims INTEGER NOT NULL,
			vector_blob BLOB NOT NULL
		)`,
		`INSERT INTO knowledge_entries VALUES (7, 'kn-num-7', 'global', 'memory', 'lesson', 'Numeric id', 'desc', 'body', 'active', 2, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO knowledge_revisions VALUES (7, 1, 'Numeric id', 'desc', 'body v1', 'lead', '2026-01-02T03:04:05Z')`,
		`INSERT INTO knowledge_revisions VALUES (7, 2, 'Numeric id', 'desc', 'body v2', 'lead', '2026-01-02T03:04:05Z')`,
		// 2-dim little-endian float32 vector: [1.0, 0.0]
		`INSERT INTO knowledge_vectors VALUES (7, 'embed-test', 2, X'0000803F00000000')`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	_ = db.Close()

	target := filepath.Join(dir, "hivework.db")
	dry, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil || dry.Failed != 0 || dry.Migrated != 4 {
		t.Fatalf("dry run = (%+v, %v), warnings=%v; want 4 planned and 0 failed", dry, err, dry.Warnings)
	}

	first, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil || first.Failed != 0 || first.Migrated != 4 {
		t.Fatalf("first Migrate = (%+v, %v), warnings=%v; want 4 migrated and 0 failed", first, err, first.Warnings)
	}

	second, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil || second.Failed != 0 || second.Migrated != 0 || second.Skipped != 4 {
		t.Fatalf("second Migrate = (%+v, %v), warnings=%v; want 4 skipped and 0 failed", second, err, second.Warnings)
	}

	replayDry, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil || replayDry.Failed != 0 || replayDry.Migrated != 0 || replayDry.Skipped != 4 {
		t.Fatalf("replay dry run = (%+v, %v), warnings=%v; want 4 skipped and 0 failed", replayDry, err, replayDry.Warnings)
	}
}

func TestMigrateNormalizesLegacyLease(t *testing.T) {
	source := legacyDB(t, append(legacyFixture(), `UPDATE work_items SET lease_expires_at = '2026-01-02T03:04:05.097Z' WHERE work_id='work-legacy-2'`)...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	if _, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var stamp string
	if err := db.QueryRow(`SELECT lease_expires_at FROM work_items WHERE work_id='work-legacy-2'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	if stamp != "2026-01-02T03:04:05.097000Z" {
		t.Fatalf("lease timestamp = %q, want %q", stamp, "2026-01-02T03:04:05.097000Z")
	}

	parsed, ok := parseSourceTime("2026-01-02 03:04:05.097Z")
	if !ok || parsed.Format(storeTimeLayout) != "2026-01-02T03:04:05.097000Z" {
		t.Fatalf("space-separated Z timestamp = (%v, %v)", parsed, ok)
	}
	if _, ok := parseSourceTime("2026-not-a-timestamp"); ok {
		t.Fatal("parseSourceTime accepted a malformed date prefix as a unix timestamp")
	}
}

func TestMigrateSkipsWorkRowWithInvalidLease(t *testing.T) {
	source := legacyDB(t, append(legacyFixture(), `UPDATE work_items SET lease_expires_at = 'not-a-timestamp' WHERE work_id='work-legacy-2'`)...)
	target := filepath.Join(t.TempDir(), "hivework.db")
	report, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() error = %v, want per-row skip instead of aborting transaction", err)
	}
	if report.Failed == 0 || report.Migrated == 0 {
		t.Fatalf("report = %+v, want failed >= 1 and other rows migrated", report)
	}
}
