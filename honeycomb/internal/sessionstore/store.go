// Package sessionstore keeps the Studio sessions of one data directory.
//
// The store keeps two layers, each doing what it is good at:
//
//   - an SQLite index holds the metadata of every session and an FTS5
//     full-text index over the session titles and the transcripts, so listing
//     and searching never walk a transcript file;
//   - one append-only .jsonl transcript per session holds the messages, so
//     recording a message appends one line instead of rewriting a whole file.
//
// The transcripts are the source of truth for the messages and the index is the
// source of truth for the metadata. Message index entries can always be rebuilt
// from the transcripts, and Open rebuilds the entries of any session whose
// transcript and index disagree.
//
// A data directory written by an older daemon still holds sessions.json. Open
// imports it once, keeps it as sessions.json.bak so the directory can go back,
// and leaves enough behind to run the import a second time without changing
// anything.
package sessionstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// DefaultFlushDelay bounds how long an appended transcript line stays
	// unsynced while more lines keep arriving. A turn that streams hundreds of
	// messages therefore reaches the disk once, at the end of the burst, and a
	// message that is followed by silence is still flushed well inside a
	// second.
	DefaultFlushDelay = 150 * time.Millisecond

	// busyTimeoutMS is how long an index write waits for the writer lock.
	busyTimeoutMS = 5000

	// schemaVersion is the PRAGMA user_version of the index.
	schemaVersion = 1

	// legacyDigestKey records the SHA-256 of the sessions.json an import
	// consumed, which is what makes a second run a no-op.
	legacyDigestKey = "legacy_sessions_json_sha256"

	// nextIDKey holds the counter the daemon names sessions and messages with.
	nextIDKey = "next_id"

	// maxIdentifierRunes bounds the readable part of a transcript file name.
	maxFileNameRunes = 64
)

// Options configures a session store.
type Options struct {
	// IndexPath is the SQLite index file, usually <data-dir>/sessions.db.
	IndexPath string
	// TranscriptDir holds one append-only .jsonl transcript per session.
	TranscriptDir string
	// LegacyPath is the sessions.json an older data directory may still hold.
	// Empty disables the import.
	LegacyPath string
	// Now overrides the clock.
	Now func() time.Time
	// FlushDelay overrides DefaultFlushDelay.
	FlushDelay time.Duration
}

// Record is one session as the store keeps it: the session itself, the id of
// the agent conversation it resumes, and the working copy of another session it
// works in.
type Record struct {
	Session  client.Session `json:"session"`
	ResumeID string         `json:"resumeId,omitempty"`
	Shared   *SharedCopy    `json:"shared,omitempty"`
}

// SharedCopy is a working copy a session works in without owning it.
type SharedCopy struct {
	// Owner is the session the copy belongs to, which names its folder.
	Owner string                 `json:"owner"`
	Copy  client.SessionWorktree `json:"copy"`
}

// Snapshot is one stored session together with the transcript its .jsonl file
// holds and its persisted turn work groups.
type Snapshot struct {
	Record
	Messages   []client.SessionMessage
	WorkGroups []protocol.TurnWorkGroup
}

// Store keeps the sessions of one data directory.
type Store struct {
	opts Options

	// db is the index connection. It is opened once with the store and closed
	// with it: opening SQLite per operation made every session write pay for a
	// fresh connection, a WAL probe and a checkpoint on a slow disk, which
	// stretched a burst of messages past the timeouts of this machine.
	db *sql.DB

	// mu serializes every transcript write, so one session's transcript is
	// appended to by a single writer at a time and two messages can never
	// interleave on one line.
	mu sync.Mutex
	// fileMu guards the transcript files themselves. On Windows an open file
	// cannot be replaced or removed, so a read or a sync has to finish before a
	// rename or a remove touches the same transcript, and the writers queue
	// behind both.
	fileMu sync.RWMutex
	// dirty holds the transcripts that were appended to and not synced yet.
	dirty map[string]struct{}
	// timer arms the batch flush of dirty.
	timer *time.Timer
	// batches counts the fsync batches, which is what a test asks to prove a
	// burst of appends reached the disk once.
	batches atomic.Int64
	// closed reports that Close ran, so a timer that fires afterwards stops.
	closed atomic.Bool
}

// StoreMessage is the shape one transcript line has: the message itself. The
// line is written as one JSON object followed by a newline, so a transcript can
// be read one line at a time and appended to without touching what is there.
type StoreMessage = client.SessionMessage

// Open prepares a store: it creates the index when it is missing, imports a
// legacy sessions.json once, repairs the trailing partial line a crash may have
// left in a transcript, and rebuilds the message index of any session whose
// transcript and index disagree.
func Open(ctx context.Context, opts Options) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts.IndexPath = strings.TrimSpace(opts.IndexPath)
	opts.TranscriptDir = strings.TrimSpace(opts.TranscriptDir)
	if opts.IndexPath == "" {
		return nil, errors.New("sessionstore: index path is required")
	}
	if opts.TranscriptDir == "" {
		return nil, errors.New("sessionstore: transcript directory is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.FlushDelay <= 0 {
		opts.FlushDelay = DefaultFlushDelay
	}

	if err := os.MkdirAll(filepath.Dir(opts.IndexPath), 0o700); err != nil {
		return nil, fmt.Errorf("sessionstore: create index directory: %w", err)
	}
	if err := os.MkdirAll(opts.TranscriptDir, 0o700); err != nil {
		return nil, fmt.Errorf("sessionstore: create transcript directory: %w", err)
	}

	store := &Store{opts: opts, dirty: make(map[string]struct{})}
	db, err := sql.Open("sqlite", indexDSN(opts.IndexPath))
	if err != nil {
		return nil, fmt.Errorf("sessionstore: open index: %w", err)
	}
	db.SetMaxOpenConns(1)
	store.db = db
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.importLegacy(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.repairTranscripts(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.reindex(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close flushes what is still dirty, stops the flush timer and closes the
// index. It is safe to call more than once.
func (s *Store) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	paths := s.takeDirtyLocked()
	s.mu.Unlock()
	flushErr := s.flush(paths)
	var closeErr error
	if s.db != nil {
		closeErr = s.db.Close()
	}
	return errors.Join(flushErr, closeErr)
}

// Sessions returns every stored session, oldest first, each with the messages
// its transcript holds.
func (s *Store) Sessions(ctx context.Context) ([]Snapshot, error) {
	var snapshots []Snapshot
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `SELECT record_json FROM sessions ORDER BY ord`)
		if err != nil {
			return fmt.Errorf("sessionstore: read sessions: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return fmt.Errorf("sessionstore: read sessions: %w", err)
			}
			var record Record
			if err := json.Unmarshal([]byte(raw), &record); err != nil {
				return fmt.Errorf("sessionstore: decode session: %w", err)
			}
			snapshots = append(snapshots, Snapshot{Record: record})
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("sessionstore: read sessions: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range snapshots {
		messages, err := s.readTranscript(snapshots[i].Session.ID)
		if err != nil {
			return nil, err
		}
		snapshots[i].Messages = messages
		workGroups, err := s.readWorkGroups(snapshots[i].Session.ID)
		if err != nil {
			return nil, err
		}
		snapshots[i].WorkGroups = workGroups
	}
	return snapshots, nil
}

// Save writes the metadata of every record and the id counter in one
// transaction, so a session and the counter that names it can never disagree
// after a crash. A nextID of zero or less leaves the counter alone, and an
// existing session keeps its place in the order.
func (s *Store) Save(ctx context.Context, nextID int64, records ...Record) error {
	if len(records) == 0 && nextID <= 0 {
		return nil
	}
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if nextID > 0 {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO settings (key, value) VALUES (?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value
			`, nextIDKey, strconv.FormatInt(nextID, 10)); err != nil {
				return fmt.Errorf("sessionstore: save id counter: %w", err)
			}
		}
		for _, record := range records {
			if err := saveRecord(ctx, tx, record); err != nil {
				return err
			}
		}
		return nil
	})
}

// NextID reads the id counter. A store that was never written to reports zero.
func (s *Store) NextID(ctx context.Context) (int64, error) {
	var raw string
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, nextIDKey).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sessionstore: read id counter: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return parseCounter(raw)
}

// Delete removes a session: its metadata, its index entries and its transcript
// file. Deleting a session that is not there is not an error, so a repeated
// delete of the same session stays harmless.
func (s *Store) Delete(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("sessionstore: session id is required")
	}
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := deleteIndexedMessages(ctx, tx, sessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE session_id = ?`, sessionID); err != nil {
			return fmt.Errorf("sessionstore: delete session %q: %w", sessionID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions_fts WHERE session_id = ?`, sessionID); err != nil {
			return fmt.Errorf("sessionstore: delete session %q: %w", sessionID, err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	path := s.transcriptPath(sessionID)
	wgPath := s.workGroupsPath(sessionID)
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	s.mu.Lock()
	delete(s.dirty, path)
	s.mu.Unlock()
	if err := removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sessionstore: delete transcript of %q: %w", sessionID, err)
	}
	if err := removeFile(wgPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sessionstore: delete work groups of %q: %w", sessionID, err)
	}
	return nil
}

// Sync flushes every appended transcript now instead of waiting for the batch
// timer.
func (s *Store) Sync(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	paths := s.takeDirtyLocked()
	s.mu.Unlock()
	return s.flush(paths)
}

// SyncBatches reports how many fsync batches the store ran. One batch covers
// every transcript line appended since the last one.
func (s *Store) SyncBatches() int64 { return s.batches.Load() }

// saveRecord upserts the metadata of one session and its metadata index entry.
func saveRecord(ctx context.Context, tx *sql.Tx, record Record) error {
	id := strings.TrimSpace(record.Session.ID)
	if id == "" {
		return errors.New("sessionstore: session id is required")
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("sessionstore: encode session %q: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (ord, session_id, project_id, parent_id, kind, title, updated_at, search_text, record_json)
		VALUES ((SELECT COALESCE(MAX(ord), 0) + 1 FROM sessions), ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			project_id = excluded.project_id,
			parent_id = excluded.parent_id,
			kind = excluded.kind,
			title = excluded.title,
			updated_at = excluded.updated_at,
			search_text = excluded.search_text,
			record_json = excluded.record_json
	`, id, record.Session.ProjectID, record.Session.ParentID, record.Session.Kind, record.Session.Title,
		formatStamp(record.Session.UpdatedAt), searchText(record), string(raw)); err != nil {
		return fmt.Errorf("sessionstore: save session %q: %w", id, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions_fts WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("sessionstore: index session %q: %w", id, err)
	}
	if text := searchText(record); text != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions_fts (session_id, search_text) VALUES (?, ?)`, id, text); err != nil {
			return fmt.Errorf("sessionstore: index session %q: %w", id, err)
		}
	}
	return nil
}

// searchText is what a metadata search matches: the title together with the
// agent and the account of the session.
func searchText(record Record) string {
	parts := make([]string, 0, 3)
	for _, part := range []string{record.Session.Title, record.Session.Agent, record.Session.Account} {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " ")
}

// formatStamp renders a timestamp the way the index stores it: UTC in a fixed
// width layout, so two stamps compare in time order as text.
func formatStamp(stamp time.Time) string {
	if stamp.IsZero() {
		return ""
	}
	return stamp.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

// migrate creates the index schema and records the version it created.
func (s *Store) migrate(ctx context.Context) error {
	return s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		var version int
		if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return fmt.Errorf("sessionstore: read index version: %w", err)
		}
		if version > schemaVersion {
			return fmt.Errorf("sessionstore: index version %d is newer than this build understands (%d)", version, schemaVersion)
		}
		if version == schemaVersion {
			return nil
		}
		return s.withTxOn(ctx, db, func(ctx context.Context, tx *sql.Tx) error {
			for _, statement := range schemaStatements {
				if _, err := tx.ExecContext(ctx, statement); err != nil {
					return fmt.Errorf("sessionstore: create index schema: %w", err)
				}
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
				return fmt.Errorf("sessionstore: record index version: %w", err)
			}
			return nil
		})
	})
}

// ftsTokenizer is the tokenizer both full-text indexes run with: word
// boundaries from the Unicode tables, with diacritics folded so a search for
// "resume" also finds "résumé".
const ftsTokenizer = "unicode" + "61 remove_diacritics 2"

// schemaStatements build the index. The transcripts keep the message text, so
// the messages table holds only what a lookup and a delete need, and the FTS
// table holds what a search needs.
var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS sessions (
		ord INTEGER PRIMARY KEY,
		session_id TEXT NOT NULL UNIQUE,
		project_id TEXT NOT NULL DEFAULT '',
		parent_id TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT '',
		search_text TEXT NOT NULL DEFAULT '',
		transcript_bytes INTEGER NOT NULL DEFAULT 0,
		transcript_messages INTEGER NOT NULL DEFAULT 0,
		record_json TEXT NOT NULL DEFAULT '{}'
	) STRICT`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_project ON sessions (project_id)`,
	`CREATE TABLE IF NOT EXISTS messages (
		rowid INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL,
		message_id TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT '',
		author TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		UNIQUE (session_id, message_id)
	) STRICT`,
	`CREATE INDEX IF NOT EXISTS idx_messages_session ON messages (session_id)`,
	fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS sessions_fts USING fts5 (
		session_id UNINDEXED,
		search_text,
		tokenize = '%s'
	)`, ftsTokenizer),
	fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5 (
		author,
		text,
		session_id UNINDEXED,
		message_id UNINDEXED,
		role UNINDEXED,
		created_at UNINDEXED,
		tokenize = '%s'
	)`, ftsTokenizer),
	`CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	) STRICT`,
}

// withDB runs fn on the index connection the store opened. The connection is
// shared and takes one write at a time, so the transactions of the daemon queue
// on the pool instead of opening a fresh database for every message.
func (s *Store) withDB(ctx context.Context, fn func(context.Context, *sql.DB) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() {
		return ErrClosed
	}
	return fn(ctx, s.db)
}

// withTx runs fn inside a write transaction on its own connection.
func (s *Store) withTx(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	return s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		return s.withTxOn(ctx, db, fn)
	})
}

// withTxOn runs fn inside a write transaction on db.
func (s *Store) withTxOn(ctx context.Context, db *sql.DB, fn func(context.Context, *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sessionstore: begin: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sessionstore: commit: %w", err)
	}
	return nil
}

// indexDSN renders the file: URI of the index with the pragmas every connection
// runs with. SQLite reads a file: URI as a URI path, so a Windows path has to
// be slash-normalised and rooted and a UNC share has to be the URI host.
func indexDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(busyTimeoutMS)+")")
	q.Add("_pragma", "journal_mode(WAL)")
	// The index is derived from the transcripts and the metadata is written on
	// every change, so a commit reaches the disk with the next checkpoint
	// instead of syncing once per message.
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")

	slashed := filepath.ToSlash(path)
	u := url.URL{Scheme: "file", RawQuery: q.Encode()}
	if strings.HasPrefix(slashed, "//") {
		host, rest, _ := strings.Cut(strings.TrimPrefix(slashed, "//"), "/")
		u.Host = host
		u.Path = "/" + rest
	} else {
		if !strings.HasPrefix(slashed, "/") {
			slashed = "/" + slashed
		}
		u.Path = slashed
	}
	return u.String()
}

// digest is the SHA-256 of a file, hex encoded.
func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
