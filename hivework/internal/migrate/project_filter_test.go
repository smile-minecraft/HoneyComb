package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// projectDomainsDDL adds the legacy domain table the project fixtures register
// their projects in, so no imported row falls back to the default domain.
const projectDomainsDDL = `CREATE TABLE domains (
	domain_id TEXT PRIMARY KEY,
	slug TEXT,
	name TEXT,
	description TEXT,
	bot_profile TEXT,
	created_at TEXT,
	updated_at TEXT
)`

// legacyStamp is the timestamp every fixture row carries.
const legacyStamp = "2026-01-02T03:04:05Z"

// projectLegacyDB builds a legacy database with one domain, the shared schema
// and the rows given.
func projectLegacyDB(t *testing.T, statements ...string) string {
	t.Helper()
	all := []string{
		projectDomainsDDL,
		fmt.Sprintf(`INSERT INTO domains (domain_id, slug, name, description, bot_profile, created_at, updated_at)
			VALUES ('dom-work', 'work', 'Work', '', '', '%s', '%s')`, legacyStamp, legacyStamp),
	}
	all = append(all, legacySchema()...)
	return legacyDB(t, append(all, statements...)...)
}

// projectRowStatement registers one legacy project.
func projectRowStatement(projectID, commonDir, rootPath, name string) string {
	return fmt.Sprintf(`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at)
		VALUES ('%s', 'dom-work', '%s', '%s', '%s', 'lead', '%s', '%s')`,
		projectID, commonDir, rootPath, name, legacyStamp, legacyStamp)
}

// projectRows returns the rows of one legacy project: the project itself, its
// worktree, work item, evidence, project scoped knowledge, signal, telemetry run
// and event, so a test can assert that all of them follow the project.
func projectRows(key, projectID, commonDir, rootPath, name string) []string {
	workID := "work-" + key
	return []string{
		projectRowStatement(projectID, commonDir, rootPath, name),
		fmt.Sprintf(`INSERT INTO project_worktrees (worktree_id, project_id, worktree_path, branch_name, base_commit, created_at, updated_at)
			VALUES ('wt-%s', '%s', '/srv/%s/wt', 'feat/%s', '1111111111111111111111111111111111111111', '%s', '%s')`,
			key, projectID, key, key, legacyStamp, legacyStamp),
		fmt.Sprintf(`INSERT INTO work_items (work_id, project_id, title, work_type, objective, status, owner, risk, scope_paths, acceptance_criteria, base_commit, version, created_at, updated_at)
			VALUES ('%s', '%s', 'Work %s', 'feature', 'ship %s', 'open', '', 'medium', '["hivework/**"]', '["tests pass"]', '1111111111111111111111111111111111111111', 1, '%s', '%s')`,
			workID, projectID, key, key, legacyStamp, legacyStamp),
		fmt.Sprintf(`INSERT INTO evidence (evidence_id, work_id, kind, summary, payload, created_at)
			VALUES ('ev-%s', '%s', 'verification', 'suite %s passed', '{"passed":true}', '%s')`,
			key, workID, key, legacyStamp),
		fmt.Sprintf(`INSERT INTO knowledge_entries (knowledge_id, layer, domain_id, project_id, kind, type, title, description, body, status, pinned, tags, scope_paths, created_by, updated_by, current_version, created_at, updated_at)
			VALUES ('kn-%s', 'project', 'dom-work', '%s', 'memory', 'decision', 'Decision %s', 'why %s', 'body %s', 'active', 0, '["legacy"]', '["hivework/**"]', 'lead', 'lead', 1, '%s', '%s')`,
			key, projectID, key, key, key, legacyStamp, legacyStamp),
		fmt.Sprintf(`INSERT INTO knowledge_revisions (knowledge_id, version, title, description, body, change_note, author, created_at)
			VALUES ('kn-%s', 1, 'Decision %s', 'why %s', 'body %s', 'initial', 'lead', '%s')`,
			key, key, key, key, legacyStamp),
		fmt.Sprintf(`INSERT INTO signals (id, scope, domain_id, project_id, kind, severity, status, content, actor, work_id, created_at, updated_at)
			VALUES ('sig-%s', 'project', 'dom-work', '%s', 'lesson', 'info', 'open', 'Lesson %s.', 'worker-1', '%s', '%s', '%s')`,
			key, projectID, key, workID, legacyStamp, legacyStamp),
		fmt.Sprintf(`INSERT INTO run_telemetry (run_id, session_id, project_id, work_id, harness, model, role, started_at, duration_ms, steps, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens, estimated_cost_usd, raw_json)
			VALUES ('run-%s', 'sess-%s', '%s', '%s', 'legacy', 'model-alpha', 'worker', '%s', 90000, 12, 1200, 800, 100, 900, 0.42, '{"note":"legacy"}')`,
			key, key, projectID, workID, legacyStamp),
		fmt.Sprintf(`INSERT INTO events (event_id, domain_id, project_id, work_id, session_id, kind, actor, payload, created_at)
			VALUES ('evt-%s', 'dom-work', '%s', '%s', 'sess-%s', 'work.created', 'lead', '{"workId":"%s","status":"open"}', '%s')`,
			key, projectID, workID, key, workID, legacyStamp),
	}
}

// globalKnowledgeStatement registers a memory entry that belongs to no project,
// so a test can prove a project filter leaves global knowledge alone.
const globalKnowledgeStatement = `INSERT INTO knowledge_entries (knowledge_id, layer, domain_id, project_id, kind, type, title, description, body, status, pinned, tags, scope_paths, created_by, updated_by, current_version, created_at, updated_at)
	VALUES ('kn-global', 'global', NULL, NULL, 'memory', 'decision', 'Global decision', 'why global', 'global body', 'active', 0, '["global"]', '["**"]', 'lead', 'lead', 1, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`

// countMatching counts the rows one query matches in the target database.
func countMatching(t *testing.T, path, query string, args ...any) int {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(path))
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = db.Close() }()
	var count int
	if err := db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return count
}

// projectFixtureStatements returns the rows of a legacy database that describes
// the Studio and Legacy repositories, one after the other.
func studioAndLegacyRows() []string {
	return append(
		projectRows("studio", "proj-studio", "/srv/studio/.git", "/srv/studio", "Studio"),
		projectRows("legacy", "proj-legacy", "/srv/legacy/.git", "/srv/legacy", "Legacy")...,
	)
}

// seedStudioTarget migrates a legacy database that registers the Studio project
// into target, so the target already knows it.
func seedStudioTarget(t *testing.T, target, projectID string) {
	t.Helper()
	seed := projectLegacyDB(t, projectRowStatement(projectID, "/srv/studio/.git", "/srv/studio", "Studio"))
	if _, err := Migrate(context.Background(), Options{
		SourcePath: seed,
		TargetPath: target,
		DomainSlug: "work",
	}); err != nil {
		t.Fatalf("Migrate(seed) = %v", err)
	}
}

func TestMigrateAlignsLegacyProjectWithTargetProjectByPath(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hivework.db")
	seedStudioTarget(t, target, "proj-target")
	source := projectLegacyDB(t, studioAndLegacyRows()...)

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate failed %d rows: %v", report.Failed, report.Warnings)
	}
	if got := countRows(t, target, "projects"); got != 2 {
		t.Fatalf("projects = %d, want 2 (proj-target and proj-legacy)", got)
	}
	if got := report.Table("projects"); got.Migrated != 1 || got.Skipped != 1 {
		t.Fatalf("projects report = %+v, want one project imported and one aligned", got)
	}
	if got := targetValue(t, target,
		`SELECT target_id FROM id_mappings WHERE source_table = 'projects' AND source_id = ?`, "proj-studio"); got != "proj-target" {
		t.Fatalf("id mapping for proj-studio = %q, want proj-target", got)
	}
	aligned := []struct {
		table string
		query string
	}{
		{"project_worktrees", `SELECT project_id FROM project_worktrees WHERE worktree_path = '/srv/studio/wt'`},
		{"work_items", `SELECT project_id FROM work_items WHERE work_id = 'work-studio'`},
		{"evidence", `SELECT project_id FROM evidence WHERE evidence_id = 'ev-studio'`},
		{"knowledge_entries", `SELECT project_id FROM knowledge_entries WHERE knowledge_id = 'kn-studio'`},
		{"signals", `SELECT project_id FROM signals WHERE signal_id = 'sig-studio'`},
		{"run_telemetry", `SELECT project_id FROM run_telemetry WHERE run_id = 'run-studio'`},
		{"event_log", `SELECT project_id FROM event_log WHERE event_id = 'evt-studio'`},
	}
	for _, check := range aligned {
		if got := targetValue(t, target, check.query); got != "proj-target" {
			t.Fatalf("%s of the aligned project = %q, want proj-target", check.table, got)
		}
	}
	if got := targetValue(t, target, `SELECT layer FROM knowledge_entries WHERE knowledge_id = 'kn-studio'`); got != "project" {
		t.Fatalf("kn-studio layer = %q, want project", got)
	}
	if got := targetValue(t, target, `SELECT project_id FROM work_items WHERE work_id = 'work-legacy'`); got != "proj-legacy" {
		t.Fatalf("work-legacy project = %q, want proj-legacy", got)
	}

	// Replaying the same source against the aligned target writes nothing.
	replay, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
	})
	if err != nil {
		t.Fatalf("Migrate(replay) = %v", err)
	}
	if replay.Migrated != 0 {
		t.Fatalf("replay migrated %d rows, want 0", replay.Migrated)
	}
	if got := countRows(t, target, "projects"); got != 2 {
		t.Fatalf("projects after replay = %d, want 2", got)
	}
}

func TestMigrateExistingProjectsOnlySkipsUnknownProjects(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hivework.db")
	seedStudioTarget(t, target, "proj-studio")
	statements := append(studioAndLegacyRows(), globalKnowledgeStatement)
	source := projectLegacyDB(t, statements...)

	report, err := Migrate(context.Background(), Options{
		SourcePath:           source,
		TargetPath:           target,
		DomainSlug:           "work",
		ExistingProjectsOnly: true,
	})
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate failed %d rows: %v", report.Failed, report.Warnings)
	}
	if got := countRows(t, target, "projects"); got != 1 {
		t.Fatalf("projects = %d, want only the project the target already had", got)
	}
	for _, table := range []string{"project_worktrees", "work_items", "evidence", "signals", "run_telemetry"} {
		if got := countRows(t, target, table); got != 1 {
			t.Fatalf("%s rows = %d, want only the rows of the project the target already has", table, got)
		}
	}
	if got := countMatching(t, target, `SELECT COUNT(*) FROM event_log WHERE event_id = ?`, "evt-legacy"); got != 0 {
		t.Fatalf("event_log kept %d rows of the skipped project, want 0", got)
	}
	if got := countMatching(t, target, `SELECT COUNT(*) FROM event_log WHERE event_id = ?`, "evt-studio"); got != 1 {
		t.Fatalf("event_log rows of the kept project = %d, want 1", got)
	}
	// The knowledge and signals of the skipped project are neither imported nor
	// pushed down into the global layer, while genuinely global knowledge stays.
	if got := countMatching(t, target, `SELECT COUNT(*) FROM knowledge_entries WHERE knowledge_id = ?`, "kn-legacy"); got != 0 {
		t.Fatalf("knowledge entries of the skipped project = %d, want 0", got)
	}
	if got := targetValue(t, target, `SELECT layer FROM knowledge_entries WHERE knowledge_id = 'kn-studio'`); got != "project" {
		t.Fatalf("kn-studio layer = %q, want project", got)
	}
	if got := targetValue(t, target, `SELECT layer FROM knowledge_entries WHERE knowledge_id = 'kn-global'`); got != "global" {
		t.Fatalf("kn-global layer = %q, want global", got)
	}
	if got := countMatching(t, target, `SELECT COUNT(*) FROM signals WHERE signal_id = ?`, "sig-legacy"); got != 0 {
		t.Fatalf("signals of the skipped project = %d, want 0", got)
	}
	if got := report.Table("work_items").Skipped; got != 1 {
		t.Fatalf("work items skipped = %d, want the one work item of the skipped project", got)
	}
	if !warningsContain(report.Warnings, "proj-legacy") {
		t.Fatalf("warnings %v do not explain the skipped project", report.Warnings)
	}
}

// warningsContain reports whether one warning mentions needle.
func warningsContain(warnings []string, needle string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, needle) {
			return true
		}
	}
	return false
}

func TestMigrateProjectFiltersSelectNamedProjects(t *testing.T) {
	statements := append(studioAndLegacyRows(),
		projectRows("other", "proj-other", "/srv/other/.git", "/srv/other", "Other")...)
	source := projectLegacyDB(t, statements...)

	cases := []struct {
		name    string
		filters []string
		want    []string
	}{
		{name: "by project id", filters: []string{"proj-legacy"}, want: []string{"work-legacy"}},
		{name: "by project name", filters: []string{"Other"}, want: []string{"work-other"}},
		{name: "by project path", filters: []string{"/srv/studio/"}, want: []string{"work-studio"}},
		{name: "by several names", filters: []string{"proj-studio", "Legacy"}, want: []string{"work-studio", "work-legacy"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "hivework.db")
			report, err := Migrate(context.Background(), Options{
				SourcePath:     source,
				TargetPath:     target,
				DomainSlug:     "work",
				ProjectFilters: testCase.filters,
			})
			if err != nil {
				t.Fatalf("Migrate = %v", err)
			}
			if report.Failed != 0 {
				t.Fatalf("Migrate failed %d rows: %v", report.Failed, report.Warnings)
			}
			if got := countRows(t, target, "projects"); got != len(testCase.want) {
				t.Fatalf("projects = %d, want %d", got, len(testCase.want))
			}
			for _, workID := range testCase.want {
				if got := countMatching(t, target,
					`SELECT COUNT(*) FROM work_items WHERE work_id = ?`, workID); got != 1 {
					t.Fatalf("work item %q rows = %d, want 1", workID, got)
				}
			}
			for _, table := range []string{"work_items", "knowledge_entries", "signals", "run_telemetry", "evidence", "project_worktrees"} {
				if got := countRows(t, target, table); got != len(testCase.want) {
					t.Fatalf("%s rows = %d, want %d", table, got, len(testCase.want))
				}
			}
		})
	}
}

func TestMigrateExistingOnlyAndProjectFilterIntersect(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hivework.db")
	seedStudioTarget(t, target, "proj-studio")
	source := projectLegacyDB(t, studioAndLegacyRows()...)

	report, err := Migrate(context.Background(), Options{
		SourcePath:           source,
		TargetPath:           target,
		DomainSlug:           "work",
		ExistingProjectsOnly: true,
		ProjectFilters:       []string{"proj-studio", "proj-legacy"},
	})
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("Migrate failed %d rows: %v", report.Failed, report.Warnings)
	}
	if got := countRows(t, target, "projects"); got != 1 {
		t.Fatalf("projects = %d, want only proj-studio", got)
	}
	if got := countMatching(t, target, `SELECT COUNT(*) FROM work_items WHERE work_id = ?`, "work-studio"); got != 1 {
		t.Fatalf("work-studio rows = %d, want 1", got)
	}
	if got := countMatching(t, target, `SELECT COUNT(*) FROM work_items WHERE work_id = ?`, "work-legacy"); got != 0 {
		t.Fatalf("work-legacy rows = %d, want 0: the target does not have that project", got)
	}
}

func TestMigrateDryRunKnowsTheProjectsItWouldImport(t *testing.T) {
	source := projectLegacyDB(t, studioAndLegacyRows()...)
	target := filepath.Join(t.TempDir(), "hivework.db")

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("dry run failed %d rows: %v", report.Failed, report.Warnings)
	}
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "unknown project") || strings.Contains(warning, "imported at the global layer") {
			t.Fatalf("dry run warned %q, want the planned projects to be known", warning)
		}
	}
	if got := report.Table("projects").Migrated; got != 2 {
		t.Fatalf("dry run projects migrated = %d, want 2", got)
	}
	if got := report.Table("knowledge_entries").Migrated; got != 2 {
		t.Fatalf("dry run knowledge entries migrated = %d, want the two project scoped entries", got)
	}
	if got := report.Table("signals").Migrated; got != 2 {
		t.Fatalf("dry run signals migrated = %d, want the two project scoped signals", got)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dry run created the target database: %v", err)
	}
}

func TestMigrateDryRunAlignsWithAnExistingProject(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hivework.db")
	seedStudioTarget(t, target, "proj-target")
	source := projectLegacyDB(t, studioAndLegacyRows()...)

	report, err := Migrate(context.Background(), Options{
		SourcePath: source,
		TargetPath: target,
		DomainSlug: "work",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if report.Failed != 0 {
		t.Fatalf("dry run failed %d rows: %v", report.Failed, report.Warnings)
	}
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "unknown project") || strings.Contains(warning, "imported at the global layer") {
			t.Fatalf("dry run warned %q, want the aligned project to be known", warning)
		}
	}
	if got := report.Table("projects"); got.Migrated != 1 || got.Skipped != 1 {
		t.Fatalf("dry run projects report = %+v, want one project to align and one to import", got)
	}
	if got := countRows(t, target, "projects"); got != 1 {
		t.Fatalf("projects in the target after a dry run = %d, want the one project it already had", got)
	}
	if got := countRows(t, target, "work_items"); got != 0 {
		t.Fatalf("work items in the target after a dry run = %d, want 0", got)
	}
}
