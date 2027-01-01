package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMigrateIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("first Migrate(): %v", err)
	}
	schemaBefore := dumpSchema(ctx, t, s)

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate(): %v", err)
	}
	schemaAfter := dumpSchema(ctx, t, s)

	if schemaBefore != schemaAfter {
		t.Fatalf("schema changed on the second Migrate()\nbefore:\n%s\nafter:\n%s", schemaBefore, schemaAfter)
	}
	if got := countRows(t, s, "schema_migrations"); got != len(migrations) {
		t.Fatalf("schema_migrations rows = %d, want %d, one per declared migration", got, len(migrations))
	}

	var version int
	var name string
	if err := s.ReadDB().QueryRowContext(ctx, `SELECT version, name FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version, &name); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if want := migrations[len(migrations)-1].version; version != want {
		t.Fatalf("schema_migrations version = %d, want %d", version, want)
	}
	if name == "" {
		t.Fatal("schema_migrations name is empty")
	}
}

// dumpSchema renders every schema object so two runs can be compared.
func dumpSchema(ctx context.Context, t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.ReadDB().QueryContext(ctx, `
		SELECT type, name, COALESCE(sql, '') FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%'
		ORDER BY type, name
	`)
	if err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var sb strings.Builder
	for rows.Next() {
		var kind, name, ddl string
		if err := rows.Scan(&kind, &name, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		fmt.Fprintf(&sb, "%s %s %s\n", kind, name, ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	return sb.String()
}

func TestMigrateCreatesExpectedSchemaObjects(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	present := map[string]string{}
	rows, err := s.ReadDB().QueryContext(ctx, `SELECT type, name FROM sqlite_master`)
	if err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		present[name] = kind
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}

	wantTables := []string{
		"schema_migrations",
		"domains",
		"projects",
		"project_worktrees",
		"work_items",
		"work_dependencies",
		"evidence",
		"signals",
		"knowledge_entries",
		"knowledge_fts",
		"knowledge_vectors",
		"knowledge_revisions",
		"event_log",
		"run_telemetry",
		"transcripts",
		"transcripts_fts",
	}
	for _, table := range wantTables {
		if kind, ok := present[table]; !ok {
			t.Errorf("table %q is missing", table)
		} else if kind != "table" {
			t.Errorf("object %q is a %q, want table", table, kind)
		}
	}

	wantIndexes := []string{
		"idx_event_log_seq",
		"idx_event_log_created_at",
		"idx_work_items_project_status",
		"idx_knowledge_entries_layer_project_status",
		"idx_run_telemetry_project_work",
		"idx_transcripts_session_project",
	}
	for _, index := range wantIndexes {
		if kind, ok := present[index]; !ok {
			t.Errorf("index %q is missing", index)
		} else if kind != "index" {
			t.Errorf("object %q is a %q, want index", index, kind)
		}
	}

	wantTriggers := []string{
		"knowledge_entries_fts_insert",
		"knowledge_entries_fts_delete",
		"knowledge_entries_fts_update",
		"transcripts_fts_insert",
		"transcripts_fts_delete",
		"transcripts_fts_update",
	}
	for _, trigger := range wantTriggers {
		if kind, ok := present[trigger]; !ok {
			t.Errorf("trigger %q is missing", trigger)
		} else if kind != "trigger" {
			t.Errorf("object %q is a %q, want trigger", trigger, kind)
		}
	}
}

func TestStrictTablesAreStrict(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	strict := map[string]bool{}
	rows, err := s.ReadDB().QueryContext(ctx, `PRAGMA table_list`)
	if err != nil {
		t.Fatalf("PRAGMA table_list: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			schema, name, kind string
			ncol, wr, isStrict int
		)
		if err := rows.Scan(&schema, &name, &kind, &ncol, &wr, &isStrict); err != nil {
			t.Fatalf("scan table_list: %v", err)
		}
		strict[name] = isStrict == 1
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("PRAGMA table_list: %v", err)
	}

	for _, table := range []string{
		"domains",
		"projects",
		"project_worktrees",
		"work_items",
		"work_dependencies",
		"evidence",
		"signals",
		"knowledge_entries",
		"knowledge_vectors",
		"knowledge_revisions",
		"event_log",
		"run_telemetry",
		"transcripts",
	} {
		if ok, found := strict[table]; !found {
			t.Errorf("table %q not reported by PRAGMA table_list", table)
		} else if !ok {
			t.Errorf("table %q is not STRICT", table)
		}
	}
}

func TestStrictTablesRejectWrongTypes(t *testing.T) {
	s := newEventTestStore(t)

	// run_telemetry.duration_ms is INTEGER; STRICT rejects a non-numeric text.
	execSQLExpectError(t, s,
		`INSERT INTO run_telemetry (run_id, duration_ms, ingested_at) VALUES (?, ?, ?)`,
		"run-1", "not-a-number", formatTime(time.Now()),
	)
	// duration_ms also has a CHECK (duration_ms >= 0).
	execSQLExpectError(t, s,
		`INSERT INTO run_telemetry (run_id, duration_ms, ingested_at) VALUES (?, ?, ?)`,
		"run-2", -1, formatTime(time.Now()),
	)
	execSQL(t, s,
		`INSERT INTO run_telemetry (run_id, duration_ms, ingested_at) VALUES (?, ?, ?)`,
		"run-3", 15, formatTime(time.Now()),
	)
	if got := countRows(t, s, "run_telemetry"); got != 1 {
		t.Fatalf("run_telemetry rows = %d, want 1", got)
	}
}

func TestWorkItemConstraints(t *testing.T) {
	s := newEventTestStore(t)
	_, project := seedRegistry(t, s)
	stamp := formatTime(time.Now())

	insert := `INSERT INTO work_items (work_id, project_id, kind, work_type, title, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

	execSQL(t, s, insert, "work-1", project.ProjectID, "task", "feature", "Valid", "open", stamp, stamp)

	execSQLExpectError(t, s, insert, "work-bad-status", project.ProjectID, "task", "feature", "Bad status", "finished", stamp, stamp)
	execSQLExpectError(t, s, insert, "work-bad-kind", project.ProjectID, "epic", "feature", "Bad kind", "open", stamp, stamp)
	execSQLExpectError(t, s, insert, "work-bad-type", project.ProjectID, "task", "spike", "Bad type", "open", stamp, stamp)
	execSQLExpectError(t, s, insert, "work-bad-project", "proj-missing", "task", "feature", "Bad project", "open", stamp, stamp)

	// Duplicate primary key is rejected.
	execSQLExpectError(t, s, insert, "work-1", project.ProjectID, "task", "feature", "Duplicate", "open", stamp, stamp)

	if got := countRows(t, s, "work_items"); got != 1 {
		t.Fatalf("work_items rows = %d, want 1", got)
	}
}

func TestWorkDependencyConstraints(t *testing.T) {
	s := newEventTestStore(t)
	_, project := seedRegistry(t, s)
	stamp := formatTime(time.Now())

	insertWork := `INSERT INTO work_items (work_id, project_id, kind, title, created_at, updated_at)
		VALUES (?, ?, 'task', ?, ?, ?)`
	execSQL(t, s, insertWork, "work-1", project.ProjectID, "First", stamp, stamp)
	execSQL(t, s, insertWork, "work-2", project.ProjectID, "Second", stamp, stamp)

	insertDep := `INSERT INTO work_dependencies (work_id, depends_on_work_id, created_at) VALUES (?, ?, ?)`
	execSQL(t, s, insertDep, "work-2", "work-1", stamp)
	// A work item cannot depend on itself.
	execSQLExpectError(t, s, insertDep, "work-1", "work-1", stamp)
	// Unknown work items are rejected by the foreign keys.
	execSQLExpectError(t, s, insertDep, "work-2", "work-missing", stamp)
	// The same edge cannot be recorded twice.
	execSQLExpectError(t, s, insertDep, "work-2", "work-1", stamp)

	if got := countRows(t, s, "work_dependencies"); got != 1 {
		t.Fatalf("work_dependencies rows = %d, want 1", got)
	}
}

func TestSignalContentLengthConstraint(t *testing.T) {
	s := newEventTestStore(t)
	stamp := formatTime(time.Now())

	insert := `INSERT INTO signals (signal_id, kind, content, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`
	execSQL(t, s, insert, "sig-max", "lesson", strings.Repeat("a", 2000), stamp, stamp)
	execSQLExpectError(t, s, insert, "sig-too-long", "lesson", strings.Repeat("a", 2001), stamp, stamp)

	if got := countRows(t, s, "signals"); got != 1 {
		t.Fatalf("signals rows = %d, want 1", got)
	}
}

func TestForeignKeyActions(t *testing.T) {
	s := newEventTestStore(t)
	stamp := formatTime(time.Now())

	// A project needs an existing domain.
	execSQLExpectError(t, s,
		`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, created_at, updated_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"proj-orphan", "dom-missing", "/tmp/orphan/.git", "/tmp/orphan", "orphan", stamp, stamp, stamp,
	)

	domain, project := seedRegistry(t, s)

	// Deleting a domain that still owns projects is restricted.
	execSQLExpectError(t, s, `DELETE FROM domains WHERE domain_id = ?`, domain.DomainID)

	// Deleting a project cascades to its work items and evidence.
	execSQL(t, s, `INSERT INTO work_items (work_id, project_id, kind, title, created_at, updated_at) VALUES (?, ?, 'task', ?, ?, ?)`,
		"work-1", project.ProjectID, "First", stamp, stamp)
	execSQL(t, s, `INSERT INTO evidence (evidence_id, project_id, work_id, kind, created_at) VALUES (?, ?, ?, ?, ?)`,
		"ev-1", project.ProjectID, "work-1", "test", stamp)

	execSQL(t, s, `DELETE FROM projects WHERE project_id = ?`, project.ProjectID)

	if got := countRows(t, s, "work_items"); got != 0 {
		t.Fatalf("work_items after cascade = %d, want 0", got)
	}
	if got := countRows(t, s, "evidence"); got != 0 {
		t.Fatalf("evidence after cascade = %d, want 0", got)
	}
	// The domain can now be deleted.
	execSQL(t, s, `DELETE FROM domains WHERE domain_id = ?`, domain.DomainID)
}

func TestKnowledgeFTSSynchronisesWithWrites(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	stamp := formatTime(time.Now())

	execSQL(t, s, `
		INSERT INTO knowledge_entries (knowledge_id, layer, kind, type, title, description, body, tags, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		"kn-1", "project", "decision", "rule", "Durable WAL settings",
		"Journal mode must stay in wal", "Keep foreign_keys enabled on every connection",
		`["sqlite"]`, stamp, stamp,
	)

	search := func(query string) []string {
		t.Helper()
		rows, err := s.ReadDB().QueryContext(ctx, `SELECT knowledge_id FROM knowledge_fts WHERE knowledge_fts MATCH ? ORDER BY knowledge_id`, query)
		if err != nil {
			t.Fatalf("fts search %q: %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatalf("scan fts row: %v", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("fts search %q: %v", query, err)
		}
		return ids
	}

	if got := search("foreign_keys"); len(got) != 1 || got[0] != "kn-1" {
		t.Fatalf("search(foreign_keys) = %v, want [kn-1]", got)
	}
	if got := search("compaction"); len(got) != 0 {
		t.Fatalf("search(compaction) = %v, want none", got)
	}

	// Updating the row re-indexes it: the old text disappears, the new text
	// is searchable.
	execSQL(t, s, `
		UPDATE knowledge_entries
		SET title = ?, description = ?, body = ?, updated_at = ?
		WHERE knowledge_id = ?
	`, "Compaction policy", "Compaction runs when idle", "Durable WAL settings remain unchanged", stamp, "kn-1")

	if got := search("foreign_keys"); len(got) != 0 {
		t.Fatalf("search(foreign_keys) after update = %v, want none", got)
	}
	if got := search("compaction"); len(got) != 1 || got[0] != "kn-1" {
		t.Fatalf("search(compaction) after update = %v, want [kn-1]", got)
	}

	// Deleting the row removes it from the index as well.
	execSQL(t, s, `DELETE FROM knowledge_entries WHERE knowledge_id = ?`, "kn-1")
	if got := search("compaction"); len(got) != 0 {
		t.Fatalf("search(compaction) after delete = %v, want none", got)
	}
}

func TestTranscriptFTSSynchronisesWithWrites(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	stamp := formatTime(time.Now())

	execSQL(t, s, `
		INSERT INTO transcripts (transcript_id, session_id, project_id, source, role, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "tr-1", "sess-1", "proj-1", "worker", "assistant", "worker noticed a busy_timeout regression", stamp)

	execSQL(t, s, `
		INSERT INTO transcripts (transcript_id, session_id, source, role, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, "tr-2", "sess-1", "worker", "assistant", "unrelated chatter about the weather", stamp)

	search := func(query string) []string {
		t.Helper()
		rows, err := s.ReadDB().QueryContext(ctx, `SELECT transcript_id FROM transcripts_fts WHERE transcripts_fts MATCH ? ORDER BY transcript_id`, query)
		if err != nil {
			t.Fatalf("fts search %q: %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatalf("scan fts row: %v", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("fts search %q: %v", query, err)
		}
		return ids
	}

	if got := search("regression"); len(got) != 1 || got[0] != "tr-1" {
		t.Fatalf("search(regression) = %v, want [tr-1]", got)
	}
	if got := search("weather"); len(got) != 1 || got[0] != "tr-2" {
		t.Fatalf("search(weather) = %v, want [tr-2]", got)
	}

	execSQL(t, s, `UPDATE transcripts SET content = ? WHERE transcript_id = ?`, "worker fixed the busy_timeout regression", "tr-1")
	if got := search("fixed"); len(got) != 1 || got[0] != "tr-1" {
		t.Fatalf("search(fixed) after update = %v, want [tr-1]", got)
	}

	execSQL(t, s, `DELETE FROM transcripts WHERE transcript_id = ?`, "tr-2")
	if got := search("weather"); len(got) != 0 {
		t.Fatalf("search(weather) after delete = %v, want none", got)
	}
}

func TestEventLogSequenceSurvivesDeletes(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	appendEvent := func(kind string) int64 {
		t.Helper()
		ev := EventRecord{Kind: kind}
		if err := s.WithTx(ctx, func(tx *sql.Tx) error { return s.AppendEventTx(ctx, tx, &ev) }); err != nil {
			t.Fatalf("append %q: %v", kind, err)
		}
		return ev.Seq
	}

	if seq := appendEvent("test.one"); seq != 1 {
		t.Fatalf("first seq = %d, want 1", seq)
	}
	execSQL(t, s, `DELETE FROM event_log`)
	if seq := appendEvent("test.two"); seq != 2 {
		t.Fatalf("seq after delete = %d, want 2", seq)
	}
}
