package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// legacySnapshotSchema is the memory schema of the newer legacy export: the
// entry carries no body, and every version keeps its content in an external
// snapshot file named by snapshot_path with the checksum of that file.
func legacySnapshotSchema() []string {
	return []string{
		`CREATE TABLE knowledge_entries (
			id INTEGER PRIMARY KEY,
			knowledge_id TEXT NOT NULL,
			layer TEXT NOT NULL,
			project_id TEXT,
			kind TEXT NOT NULL,
			type TEXT NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL,
			pinned INTEGER NOT NULL DEFAULT 0,
			source TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'active',
			current_version INTEGER NOT NULL,
			version INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			created_by TEXT NOT NULL,
			updated_by TEXT NOT NULL,
			scope_paths TEXT NOT NULL DEFAULT '[]'
		)`,
		`CREATE TABLE knowledge_versions (
			entry_id INTEGER NOT NULL,
			version INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			bytes INTEGER NOT NULL,
			snapshot_path TEXT NOT NULL,
			actor TEXT NOT NULL,
			reason TEXT,
			source_signal_ids TEXT NOT NULL DEFAULT '[]',
			created_at TEXT NOT NULL,
			PRIMARY KEY (entry_id, version)
		)`,
	}
}

// writeSnapshot writes one legacy snapshot file and returns its path, checksum
// and size.
func writeSnapshot(t *testing.T, dir, name, body string) (string, string, int) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write snapshot %s: %v", path, err)
	}
	sum := sha256.Sum256([]byte(body))
	return path, hex.EncodeToString(sum[:]), len(body)
}

// snapshotEntryRow renders one legacy entry row statement.
func snapshotEntryRow(id int, knowledgeID, title, description string, currentVersion int) string {
	return `INSERT INTO knowledge_entries (id, knowledge_id, layer, project_id, kind, type,
			title, description, pinned, source, tags, status, current_version, version,
			created_at, updated_at, created_by, updated_by, scope_paths)
		VALUES (` + strconv.Itoa(id) + `, '` + knowledgeID + `', 'global', NULL, 'memory', 'lesson',
			'` + title + `', '` + description + `', 0, 'test', '[]', 'active', ` +
		strconv.Itoa(currentVersion) + `, 1, '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z', 'lead', 'lead', '[]')`
}

// snapshotVersionRow renders one legacy version row statement.
func snapshotVersionRow(entryID, version int, sha, path, createdAt string, size int) string {
	return `INSERT INTO knowledge_versions (entry_id, version, sha256, bytes, snapshot_path, actor, reason, source_signal_ids, created_at)
		VALUES (` + strconv.Itoa(entryID) + `, ` + strconv.Itoa(version) + `, '` + sha + `', ` + strconv.Itoa(size) +
		`, '` + path + `', 'lead', NULL, '[]', '` + createdAt + `')`
}

// TestMigrateRestoresSnapshotContent covers the memory import of a legacy
// database whose version content lives in external snapshot files: the entry
// body and every version snapshot must be restored from those files, with the
// recorded checksum verified, instead of being imported empty.
func TestMigrateRestoresSnapshotContent(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "knowledge-store")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatalf("create snapshot dir: %v", err)
	}
	v1Path, v1SHA, v1Size := writeSnapshot(t, store, "v1.md", "Body of version one.\n")
	v2Path, v2SHA, v2Size := writeSnapshot(t, store, "v2.md", "Body of version two.\n")
	tamperedPath, _, tamperedSize := writeSnapshot(t, store, "tampered.md", "Body that no checksum matches.\n")

	source := legacyDB(t, append(legacySnapshotSchema(),
		snapshotEntryRow(1, "kn-snap", "Snapshot entry", "description of the snapshot entry", 2),
		snapshotVersionRow(1, 1, v1SHA, v1Path, "2026-01-02T03:04:05Z", v1Size),
		snapshotVersionRow(1, 2, v2SHA, v2Path, "2026-01-03T03:04:05Z", v2Size),
		snapshotEntryRow(2, "kn-bad-sha", "Checksum entry", "description of the checksum entry", 1),
		snapshotVersionRow(2, 1, strings.Repeat("0", 64), tamperedPath, "2026-01-02T03:04:05Z", tamperedSize),
	)...)
	target := filepath.Join(dir, "hivework.db")

	report, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if !warningsContain(report.Warnings, "kn-bad-sha") || !warningsContain(report.Warnings, "sha256") {
		t.Fatalf("warnings = %v, want one naming the checksum mismatch of kn-bad-sha", report.Warnings)
	}

	if got := targetValue(t, target, "SELECT body FROM knowledge_entries WHERE knowledge_id = ?", "kn-snap"); got != "Body of version two.\n" {
		t.Fatalf("entry body = %q, want the content of the current version snapshot", got)
	}
	if got := targetValue(t, target, "SELECT body FROM knowledge_entries WHERE knowledge_id = ?", "kn-bad-sha"); got != "" {
		t.Fatalf("entry body of the mismatching snapshot = %q, want empty", got)
	}

	rowID := targetValue(t, target, "SELECT CAST(id AS TEXT) FROM knowledge_entries WHERE knowledge_id = ?", "kn-snap")
	if got := targetValue(t, target, "SELECT title FROM knowledge_revisions WHERE entry_id = ? AND version = ?", rowID, 1); got != "Snapshot entry" {
		t.Fatalf("revision v1 title = %q, want the entry title", got)
	}
	if got := targetValue(t, target, "SELECT body FROM knowledge_revisions WHERE entry_id = ? AND version = ?", rowID, 1); got != "Body of version one.\n" {
		t.Fatalf("revision v1 body = %q, want the restore from the v1 snapshot", got)
	}
	if got := targetValue(t, target, "SELECT body FROM knowledge_revisions WHERE entry_id = ? AND version = ?", rowID, 2); got != "Body of version two.\n" {
		t.Fatalf("revision v2 body = %q, want the restore from the v2 snapshot", got)
	}
	if got := targetValue(t, target, "SELECT CAST(created_at AS TEXT) FROM knowledge_revisions WHERE entry_id = ? AND version = ?", rowID, 2); got != "2026-01-03T03:04:05.000000Z" {
		t.Fatalf("revision v2 created_at = %q, want the legacy timestamp", got)
	}

	// A version whose snapshot cannot be trusted is not written as an empty
	// revision: it is reported as a failed row instead.
	badRow := targetValue(t, target, "SELECT CAST(id AS TEXT) FROM knowledge_entries WHERE knowledge_id = ?", "kn-bad-sha")
	if got := targetValue(t, target, "SELECT title FROM knowledge_revisions WHERE entry_id = ? AND version = ?", badRow, 1); got != "Checksum entry" {
		t.Fatalf("revision of the mismatching snapshot = %q, want the synthesized baseline of the entry", got)
	}
	if got := targetValue(t, target, "SELECT body FROM knowledge_revisions WHERE entry_id = ? AND version = ?", badRow, 1); got != "" {
		t.Fatalf("revision body of the mismatching snapshot = %q, want empty", got)
	}
	if versions := report.Table("knowledge_versions"); versions.Failed != 1 {
		t.Fatalf("knowledge_versions report = %+v, want the mismatching snapshot counted once as failed", versions)
	}
}

// TestMigrateReportsMissingSnapshotFile pins that a snapshot file that is not
// on disk is named in a warning instead of being imported as an empty body.
func TestMigrateReportsMissingSnapshotFile(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone", "v1.md")

	source := legacyDB(t, append(legacySnapshotSchema(),
		snapshotEntryRow(1, "kn-missing", "Missing snapshot entry", "description", 1),
		snapshotVersionRow(1, 1, strings.Repeat("a", 64), missing, "2026-01-02T03:04:05Z", 10),
	)...)
	target := filepath.Join(dir, "hivework.db")

	report, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if !warningsContain(report.Warnings, missing) {
		t.Fatalf("warnings = %v, want one naming the missing snapshot %s", report.Warnings, missing)
	}
	if versions := report.Table("knowledge_versions"); versions.Failed != 1 {
		t.Fatalf("knowledge_versions report = %+v, want the unreadable snapshot counted once as failed", versions)
	}
	if got := targetValue(t, target, "SELECT title FROM knowledge_entries WHERE knowledge_id = ?", "kn-missing"); got != "Missing snapshot entry" {
		t.Fatalf("entry title = %q, want the legacy title even when the body is unreadable", got)
	}
}

// TestMigrateDryRunMatchesRealRunWithDuplicateKnowledgeIDs covers a legacy
// export whose knowledge_entries holds two rows with the same knowledge_id,
// while the versions only name their entry by legacy row id. A dry run must
// report the same outcome as the run that follows it instead of failing on the
// versions of the skipped duplicate.
func TestMigrateDryRunMatchesRealRunWithDuplicateKnowledgeIDs(t *testing.T) {
	dir := t.TempDir()
	v1Path, v1SHA, v1Size := writeSnapshot(t, dir, "dup-v1.md", "Duplicate body.\n")

	source := legacyDB(t, append(legacySnapshotSchema(),
		snapshotEntryRow(1, "kn-dup", "Duplicate entry", "description of the duplicate", 1),
		snapshotVersionRow(1, 1, v1SHA, v1Path, "2026-01-02T03:04:05Z", v1Size),
		snapshotEntryRow(2, "kn-dup", "Duplicate entry", "description of the duplicate", 1),
		snapshotVersionRow(2, 1, v1SHA, v1Path, "2026-01-02T03:04:05Z", v1Size),
	)...)
	target := filepath.Join(dir, "hivework.db")

	dry, err := Migrate(context.Background(), Options{
		SourcePath: source, TargetPath: target, DomainSlug: "work", DryRun: true,
	})
	if err != nil {
		t.Fatalf("Migrate(dry run) = %v", err)
	}
	if dry.Failed != 0 {
		t.Fatalf("Migrate(dry run) failed rows = %d, warnings = %v", dry.Failed, dry.Warnings)
	}

	real, err := Migrate(context.Background(), Options{SourcePath: source, TargetPath: target, DomainSlug: "work"})
	if err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if real.Failed != 0 {
		t.Fatalf("Migrate() failed rows = %d, warnings = %v", real.Failed, real.Warnings)
	}

	for _, table := range []string{"knowledge_entries", "knowledge_versions"} {
		want, got := real.Table(table), dry.Table(table)
		if got.Scanned != want.Scanned || got.Migrated != want.Migrated || got.Skipped != want.Skipped || got.Failed != want.Failed {
			t.Fatalf("%s report: dry run %+v, real run %+v; want the same counts", table, got, want)
		}
	}
	if dry.Scanned != real.Scanned || dry.Migrated != real.Migrated || dry.Skipped != real.Skipped || dry.Failed != real.Failed {
		t.Fatalf("totals: dry run %+v, real run %+v; want the same counts", dry, real)
	}
	if versions := real.Table("knowledge_versions"); versions.Skipped != 1 {
		t.Fatalf("knowledge_versions report = %+v, want the duplicate version counted as skipped", versions)
	}
}
