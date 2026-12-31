package migrate

import (
	"context"
	"path/filepath"
	"testing"
)

// TestRowJSONListReportsMalformedJSON pins that a JSON list column that holds
// broken JSON is reported instead of being silently replaced by an empty list:
// an empty list would drop the stored scope paths, tags or acceptance criteria
// without telling anyone.
func TestRowJSONListReportsMalformedJSON(t *testing.T) {
	record := row{"scope_paths": newValue(`["hivework/**, `)}
	got, err := record.jsonList("scope_paths")
	if err == nil {
		t.Fatalf("jsonList(malformed) = (%q, nil), want an error", got)
	}
	if got != "[]" {
		t.Fatalf("jsonList(malformed) = %q, want the empty list next to the error", got)
	}

	valid := row{"scope_paths": newValue(`["hivework/**"]`)}
	got, err = valid.jsonList("scope_paths")
	if err != nil {
		t.Fatalf("jsonList(valid array) = %v", err)
	}
	if got != `["hivework/**"]` {
		t.Fatalf("jsonList(valid array) = %q, want the stored array", got)
	}

	missing := row{}
	got, err = missing.jsonList("tags")
	if err != nil || got != "[]" {
		t.Fatalf("jsonList(absent column) = (%q, %v), want an empty list", got, err)
	}

	delimited := row{"tags": newValue("alpha, beta")}
	got, err = delimited.jsonList("tags")
	if err != nil {
		t.Fatalf("jsonList(delimited) = %v", err)
	}
	if got != `["alpha","beta"]` {
		t.Fatalf("jsonList(delimited) = %q, want the rendered list", got)
	}
}

// TestMigrateRejectsMalformedJSONListColumn covers the same defect on a real
// import: a legacy work item whose scope_paths column is broken JSON is counted
// as failed with a warning naming the column, instead of being imported with
// its scope paths silently dropped.
func TestMigrateRejectsMalformedJSONListColumn(t *testing.T) {
	source := legacyDB(t, append(legacySchema(),
		`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at)
		VALUES ('proj-legacy', 'dom-work', '/tmp/repo/.git', '/tmp/repo', 'legacy project', 'lead', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
		`INSERT INTO work_items (work_id, project_id, title, work_type, objective, status, owner, risk, scope_paths, acceptance_criteria, base_commit, version, created_at, updated_at)
		VALUES ('work-broken-json', 'proj-legacy', 'Broken list', 'feature', 'ship the item', 'open', '', 'medium',
			'["hivework/**, ', '["tests pass"]', '1111111111111111111111111111111111111111', 1, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
	)...)
	target := filepath.Join(t.TempDir(), "hivework.db")

	report, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if report.Failed != 1 {
		t.Fatalf("Migrate() failed rows = %d, want 1 (warnings = %v)", report.Failed, report.Warnings)
	}
	if !warningsContain(report.Warnings, "scope_paths") {
		t.Fatalf("warnings = %v, want one naming the broken column", report.Warnings)
	}
	if got := countMatching(t, target, "SELECT COUNT(*) FROM work_items WHERE work_id = ?", "work-broken-json"); got != 0 {
		t.Fatalf("work items imported with a broken list column = %d, want 0", got)
	}
}
