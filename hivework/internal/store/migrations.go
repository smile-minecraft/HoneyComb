package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migration describes one schema version.
type migration struct {
	version    int
	name       string
	statements []string
}

// migrations is the ordered list of schema migrations. Versions are applied
// once and recorded in schema_migrations, so Migrate can be called repeatedly.
var migrations = []migration{
	{version: 1, name: "initial schema", statements: migrationV1},
	{version: 2, name: "evidence output encoding and event log retention index", statements: migrationV2},
}

// Migrate applies every pending schema migration. It is idempotent: calling
// it on an up-to-date database is a no-op that still succeeds.
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if _, err := s.writeDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER NOT NULL PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at TEXT NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}

	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		applied, err := appliedVersions(ctx, tx)
		if err != nil {
			return err
		}
		for _, m := range migrations {
			if applied[m.version] {
				continue
			}
			for i, stmt := range m.statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("store: migration %d (%s) statement %d: %w", m.version, m.name, i, err)
				}
			}
			_, stamp := nowStamp()
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
				m.version, m.name, stamp,
			); err != nil {
				return fmt.Errorf("store: record migration %d (%s): %w", m.version, m.name, err)
			}
		}
		return nil
	}); err != nil {
		return err
	}

	// Switching a database to incremental auto-vacuum rewrites it once, so the
	// rebuild is only started when the file system can hold a second copy.
	// EnsureIncrementalAutoVacuum checks that, and a database that already runs
	// incrementally costs one pragma read and changes nothing.
	if _, err := s.EnsureIncrementalAutoVacuum(ctx, AutoVacuumOptions{}); err != nil {
		return fmt.Errorf("store: enable incremental auto-vacuum: %w", err)
	}
	return nil
}

// appliedVersions returns the set of schema versions already recorded.
func appliedVersions(ctx context.Context, tx *sql.Tx) (map[int]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("store: read schema_migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	applied := make(map[int]bool)
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("store: scan schema_migrations: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read schema_migrations: %w", err)
	}
	return applied, nil
}

// migrationV1 creates the complete HiveWork schema: STRICT tables, the FTS5
// virtual tables with their synchronisation triggers, and the key indexes.
var migrationV1 = []string{
	`
	CREATE TABLE IF NOT EXISTS domains (
		domain_id   TEXT NOT NULL PRIMARY KEY,
		slug        TEXT NOT NULL UNIQUE,
		name        TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		bot_profile TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL,
		updated_at  TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS projects (
		project_id   TEXT NOT NULL PRIMARY KEY,
		domain_id    TEXT NOT NULL REFERENCES domains (domain_id) ON DELETE RESTRICT,
		common_dir   TEXT NOT NULL UNIQUE,
		root_path    TEXT NOT NULL,
		name         TEXT NOT NULL,
		lead_profile TEXT NOT NULL DEFAULT '',
		created_at   TEXT NOT NULL,
		updated_at   TEXT NOT NULL,
		last_seen_at TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS project_worktrees (
		project_id    TEXT NOT NULL REFERENCES projects (project_id) ON DELETE CASCADE,
		worktree_path TEXT NOT NULL UNIQUE,
		branch_name   TEXT NOT NULL DEFAULT '',
		git_dir       TEXT NOT NULL DEFAULT '',
		created_at    TEXT NOT NULL,
		last_seen_at  TEXT NOT NULL,
		PRIMARY KEY (project_id, worktree_path)
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS work_items (
		work_id             TEXT NOT NULL PRIMARY KEY,
		project_id          TEXT NOT NULL REFERENCES projects (project_id) ON DELETE CASCADE,
		kind                TEXT NOT NULL CHECK (kind IN ('task', 'plan')),
		work_type           TEXT NOT NULL DEFAULT 'feature'
			CHECK (work_type IN ('feature', 'bugfix', 'refactor', 'docs', 'chore')),
		title               TEXT NOT NULL,
		status              TEXT NOT NULL DEFAULT 'open'
			CHECK (status IN ('open', 'in_progress', 'blocked', 'review', 'done', 'cancelled')),
		resolution          TEXT,
		owner               TEXT,
		priority            TEXT NOT NULL DEFAULT 'normal',
		plan_id             TEXT REFERENCES work_items (work_id) ON DELETE SET NULL,
		objective           TEXT NOT NULL DEFAULT '',
		non_goals           TEXT NOT NULL DEFAULT '[]',
		context_refs        TEXT NOT NULL DEFAULT '[]',
		scope_paths         TEXT NOT NULL DEFAULT '[]',
		acceptance          TEXT NOT NULL DEFAULT '[]',
		acceptance_frozen   INTEGER NOT NULL DEFAULT 0 CHECK (acceptance_frozen IN (0, 1)),
		risk                TEXT NOT NULL DEFAULT '',
		require_repro       INTEGER NOT NULL DEFAULT 0 CHECK (require_repro IN (0, 1)),
		worktree_path       TEXT,
		branch_name         TEXT,
		base_commit         TEXT,
		completed_commit    TEXT,
		worker_session_id   TEXT,
		lease_expires_at    TEXT,
		max_verify_attempts INTEGER,
		verify_attempts     INTEGER NOT NULL DEFAULT 0 CHECK (verify_attempts >= 0),
		last_error_sig      TEXT,
		same_error_streak   INTEGER NOT NULL DEFAULT 0 CHECK (same_error_streak >= 0),
		review_verdict      TEXT,
		reviewed_by         TEXT,
		reviewed_version    INTEGER NOT NULL DEFAULT 0 CHECK (reviewed_version >= 0),
		acceptance_results  TEXT NOT NULL DEFAULT '[]',
		version             INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
		created_at          TEXT NOT NULL,
		updated_at          TEXT NOT NULL,
		created_by          TEXT NOT NULL DEFAULT '',
		updated_by          TEXT NOT NULL DEFAULT ''
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS work_dependencies (
		work_id            TEXT NOT NULL REFERENCES work_items (work_id) ON DELETE CASCADE,
		depends_on_work_id TEXT NOT NULL REFERENCES work_items (work_id) ON DELETE CASCADE,
		created_at         TEXT NOT NULL,
		PRIMARY KEY (work_id, depends_on_work_id),
		CHECK (work_id <> depends_on_work_id)
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS evidence (
		evidence_id   TEXT NOT NULL PRIMARY KEY,
		project_id    TEXT NOT NULL REFERENCES projects (project_id) ON DELETE CASCADE,
		work_id       TEXT REFERENCES work_items (work_id) ON DELETE SET NULL,
		kind          TEXT NOT NULL,
		actor         TEXT NOT NULL DEFAULT '',
		actor_model   TEXT NOT NULL DEFAULT '',
		summary       TEXT NOT NULL DEFAULT '',
		command       TEXT NOT NULL DEFAULT '',
		output        TEXT NOT NULL DEFAULT '',
		output_path   TEXT NOT NULL DEFAULT '',
		exit_code     INTEGER,
		duration_ms   INTEGER CHECK (duration_ms IS NULL OR duration_ms >= 0),
		worktree_hash TEXT NOT NULL DEFAULT '',
		server_issued INTEGER NOT NULL DEFAULT 0 CHECK (server_issued IN (0, 1)),
		details_json  TEXT NOT NULL DEFAULT '{}',
		created_at    TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS signals (
		signal_id  TEXT NOT NULL PRIMARY KEY,
		scope      TEXT NOT NULL DEFAULT 'project',
		domain_id  TEXT,
		project_id TEXT,
		kind       TEXT NOT NULL,
		content    TEXT NOT NULL CHECK (length(content) <= 2000),
		status     TEXT NOT NULL DEFAULT 'open',
		severity   TEXT NOT NULL DEFAULT 'normal',
		work_id    TEXT,
		actor      TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS knowledge_entries (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		knowledge_id    TEXT NOT NULL UNIQUE,
		layer           TEXT NOT NULL,
		domain_id       TEXT,
		project_id      TEXT,
		kind            TEXT NOT NULL,
		type            TEXT NOT NULL,
		title           TEXT NOT NULL,
		description     TEXT NOT NULL DEFAULT '',
		body            TEXT NOT NULL DEFAULT '',
		scope_paths     TEXT NOT NULL DEFAULT '[]',
		tags            TEXT NOT NULL DEFAULT '[]',
		pinned          INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
		status          TEXT NOT NULL DEFAULT 'active',
		current_version INTEGER NOT NULL DEFAULT 1 CHECK (current_version >= 1),
		created_at      TEXT NOT NULL,
		updated_at      TEXT NOT NULL,
		created_by      TEXT NOT NULL DEFAULT '',
		updated_by      TEXT NOT NULL DEFAULT ''
	) STRICT
	`,

	`
	CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_fts USING fts5(
		knowledge_id UNINDEXED,
		title,
		description,
		body,
		tags,
		content='knowledge_entries',
		content_rowid='id'
	)
	`,

	`
	CREATE TABLE IF NOT EXISTS knowledge_vectors (
		entry_id    INTEGER NOT NULL PRIMARY KEY REFERENCES knowledge_entries (id) ON DELETE CASCADE,
		embed_model TEXT NOT NULL,
		dims        INTEGER NOT NULL CHECK (dims > 0),
		vector_blob BLOB NOT NULL,
		updated_at  TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS knowledge_revisions (
		entry_id    INTEGER NOT NULL REFERENCES knowledge_entries (id) ON DELETE CASCADE,
		version     INTEGER NOT NULL CHECK (version >= 1),
		title       TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		body        TEXT NOT NULL DEFAULT '',
		scope_paths TEXT NOT NULL DEFAULT '[]',
		tags        TEXT NOT NULL DEFAULT '[]',
		updated_by  TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL,
		PRIMARY KEY (entry_id, version)
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS event_log (
		seq        INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id   TEXT NOT NULL UNIQUE,
		domain_id  TEXT,
		project_id TEXT,
		work_id    TEXT,
		session_id TEXT,
		kind       TEXT NOT NULL,
		actor      TEXT NOT NULL DEFAULT '',
		payload    TEXT NOT NULL DEFAULT '{}',
		created_at TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS run_telemetry (
		run_id                  TEXT NOT NULL PRIMARY KEY,
		session_id              TEXT,
		project_id              TEXT,
		work_id                 TEXT,
		worktree_path           TEXT,
		branch_name             TEXT,
		harness                 TEXT,
		harness_version         TEXT,
		model                   TEXT,
		role                    TEXT,
		prompt_prefix_hash      TEXT,
		started_at              TEXT,
		ended_at                TEXT,
		duration_ms             INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
		stop_reason             TEXT,
		base_commit             TEXT,
		completed_commit        TEXT,
		steps                   INTEGER NOT NULL DEFAULT 0,
		max_steps               INTEGER NOT NULL DEFAULT 0,
		input_tokens            INTEGER NOT NULL DEFAULT 0,
		cache_read_tokens       INTEGER NOT NULL DEFAULT 0,
		cache_write_tokens      INTEGER NOT NULL DEFAULT 0,
		output_tokens           INTEGER NOT NULL DEFAULT 0,
		estimated_cost_usd      REAL NOT NULL DEFAULT 0,
		prefix_drift_count      INTEGER NOT NULL DEFAULT 0,
		broker_cache_hits       INTEGER NOT NULL DEFAULT 0,
		broker_cache_misses     INTEGER NOT NULL DEFAULT 0,
		broker_cache_rejections INTEGER NOT NULL DEFAULT 0,
		codemode_search_calls   INTEGER NOT NULL DEFAULT 0,
		codemode_exec_calls     INTEGER NOT NULL DEFAULT 0,
		codemode_host_calls     INTEGER NOT NULL DEFAULT 0,
		preflight_rejects       INTEGER NOT NULL DEFAULT 0,
		sandbox_oom_kills       INTEGER NOT NULL DEFAULT 0,
		sandbox_timeouts        INTEGER NOT NULL DEFAULT 0,
		output_spill_count      INTEGER NOT NULL DEFAULT 0,
		policy_denies           INTEGER NOT NULL DEFAULT 0,
		loop_breaker_trips      INTEGER NOT NULL DEFAULT 0,
		compaction_count        INTEGER NOT NULL DEFAULT 0,
		exec_queue_wait_ms      INTEGER NOT NULL DEFAULT 0,
		ram_throttle_ms         INTEGER NOT NULL DEFAULT 0,
		raw_json                TEXT NOT NULL DEFAULT '{}',
		ingested_at             TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE TABLE IF NOT EXISTS transcripts (
		transcript_id TEXT NOT NULL PRIMARY KEY,
		session_id    TEXT NOT NULL,
		project_id    TEXT,
		work_id       TEXT,
		source        TEXT NOT NULL DEFAULT '',
		role          TEXT NOT NULL DEFAULT '',
		content       TEXT NOT NULL,
		created_at    TEXT NOT NULL
	) STRICT
	`,

	`
	CREATE VIRTUAL TABLE IF NOT EXISTS transcripts_fts USING fts5(
		transcript_id UNINDEXED,
		content,
		content='transcripts',
		content_rowid='rowid'
	)
	`,

	// Key indexes. idx_event_log_seq mirrors the replay contract on the table
	// itself; the AUTOINCREMENT primary key already orders rows by seq.
	`CREATE INDEX IF NOT EXISTS idx_event_log_seq ON event_log (seq)`,
	`CREATE INDEX IF NOT EXISTS idx_event_log_project_seq ON event_log (project_id, seq)`,
	`CREATE INDEX IF NOT EXISTS idx_projects_domain ON projects (domain_id)`,
	`CREATE INDEX IF NOT EXISTS idx_project_worktrees_project ON project_worktrees (project_id)`,
	`CREATE INDEX IF NOT EXISTS idx_work_items_project_status ON work_items (project_id, status)`,
	`CREATE INDEX IF NOT EXISTS idx_work_dependencies_depends_on ON work_dependencies (depends_on_work_id)`,
	`CREATE INDEX IF NOT EXISTS idx_evidence_work ON evidence (work_id)`,
	`CREATE INDEX IF NOT EXISTS idx_knowledge_entries_layer_project_status
		ON knowledge_entries (layer, project_id, status)`,
	`CREATE INDEX IF NOT EXISTS idx_run_telemetry_project_work ON run_telemetry (project_id, work_id)`,
	`CREATE INDEX IF NOT EXISTS idx_transcripts_session_project ON transcripts (session_id, project_id)`,

	// FTS5 synchronisation triggers for knowledge_entries (external content).
	`
	CREATE TRIGGER IF NOT EXISTS knowledge_entries_fts_insert AFTER INSERT ON knowledge_entries BEGIN
		INSERT INTO knowledge_fts (rowid, knowledge_id, title, description, body, tags)
		VALUES (new.id, new.knowledge_id, new.title, new.description, new.body, new.tags);
	END
	`,
	`
	CREATE TRIGGER IF NOT EXISTS knowledge_entries_fts_delete AFTER DELETE ON knowledge_entries BEGIN
		INSERT INTO knowledge_fts (knowledge_fts, rowid, knowledge_id, title, description, body, tags)
		VALUES ('delete', old.id, old.knowledge_id, old.title, old.description, old.body, old.tags);
	END
	`,
	`
	CREATE TRIGGER IF NOT EXISTS knowledge_entries_fts_update AFTER UPDATE ON knowledge_entries BEGIN
		INSERT INTO knowledge_fts (knowledge_fts, rowid, knowledge_id, title, description, body, tags)
		VALUES ('delete', old.id, old.knowledge_id, old.title, old.description, old.body, old.tags);
		INSERT INTO knowledge_fts (rowid, knowledge_id, title, description, body, tags)
		VALUES (new.id, new.knowledge_id, new.title, new.description, new.body, new.tags);
	END
	`,

	// FTS5 synchronisation triggers for transcripts (external content).
	`
	CREATE TRIGGER IF NOT EXISTS transcripts_fts_insert AFTER INSERT ON transcripts BEGIN
		INSERT INTO transcripts_fts (rowid, transcript_id, content)
		VALUES (new.rowid, new.transcript_id, new.content);
	END
	`,
	`
	CREATE TRIGGER IF NOT EXISTS transcripts_fts_delete AFTER DELETE ON transcripts BEGIN
		INSERT INTO transcripts_fts (transcripts_fts, rowid, transcript_id, content)
		VALUES ('delete', old.rowid, old.transcript_id, old.content);
	END
	`,
	`
	CREATE TRIGGER IF NOT EXISTS transcripts_fts_update AFTER UPDATE ON transcripts BEGIN
		INSERT INTO transcripts_fts (transcripts_fts, rowid, transcript_id, content)
		VALUES ('delete', old.rowid, old.transcript_id, old.content);
		INSERT INTO transcripts_fts (rowid, transcript_id, content)
		VALUES (new.rowid, new.transcript_id, new.content);
	END
	`,
}

// migrationV2 adds what the slimming maintenance pass needs: the encoding of a
// compacted evidence output, and an index the retention trim can walk instead
// of scanning the rows it is about to delete.
//
// output_codec stays empty for a row that was never compacted, so every row
// written before this version reads back exactly as it did.
var migrationV2 = []string{
	`ALTER TABLE evidence ADD COLUMN output_codec TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE evidence ADD COLUMN output_bytes INTEGER NOT NULL DEFAULT 0`,
	`CREATE INDEX IF NOT EXISTS idx_event_log_created_at ON event_log (created_at)`,
}
