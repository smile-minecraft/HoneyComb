// Package store implements HiveWork's SQLite persistence layer.
//
// The package owns four concerns:
//
//   - connection setup, pragmas and transaction handling (store.go),
//   - idempotent schema migrations (migrations.go),
//   - the event log together with its subscription stream (events.go),
//   - registry CRUD for domains, projects and worktrees (registry.go).
//
// Every business write goes through WithTx and commits its event_log records
// in the same transaction, so subscribers only ever observe committed state.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" database/sql driver
)

const (
	// driverName is the database/sql driver registered by modernc.org/sqlite.
	driverName = "sqlite"

	// busyTimeoutMS is how long a connection waits for a contended lock
	// before SQLite reports SQLITE_BUSY.
	busyTimeoutMS = 5000

	// timeLayout is a fixed-width UTC timestamp layout. Fixed width keeps
	// lexicographic ordering identical to chronological ordering.
	timeLayout = "2006-01-02T15:04:05.000000Z"

	// defaultPageSize is the page size used when replaying the event log.
	defaultPageSize = 500

	// minReadConns is the lower bound for the read pool size.
	minReadConns = 4

	// defaultCloseDrainTimeout bounds how long Close waits after closing the
	// pools for connections that were already in use to be released and
	// closed. It exceeds busyTimeoutMS so a statement that is waiting on a
	// SQLite lock can finish, roll back and hand its connection back.
	defaultCloseDrainTimeout = 10 * time.Second
)

// Sentinel errors returned by store operations. Callers compare them with
// errors.Is.
var (
	// ErrClosed is returned when the store has already been closed.
	ErrClosed = errors.New("store: closed")
	// ErrNotFound is returned when a requested row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrInvalidArgument is returned when an argument fails validation.
	ErrInvalidArgument = errors.New("store: invalid argument")
	// ErrConflict is returned when a write would violate a uniqueness rule.
	ErrConflict = errors.New("store: conflict")
	// ErrUnmanagedTx is returned by AppendEventTx for transactions that were
	// not created by WithTx and therefore cannot be published on commit.
	ErrUnmanagedTx = errors.New("store: transaction is not managed by WithTx")
	// ErrCloseTimeout is returned by Close when connections were still in use
	// after the close drain timeout, which means the database file may still
	// be held open.
	ErrCloseTimeout = errors.New("store: close timed out")
)

// Store is a handle to a single SQLite database file.
//
// Reads are served from a small read pool so concurrent readers do not block
// each other. Writes are serialized: one connection, immediate transactions
// and an in-process mutex held for the whole transaction. That makes the
// event_log sequence order identical to the publication order seen by
// subscribers.
type Store struct {
	path    string
	writeDB *sql.DB
	readDB  *sql.DB
	hub     *eventHub

	// writeConns and readConns count the driver connections of each pool
	// until they are really closed.
	writeConns *connectionTracker
	readConns  *connectionTracker
	// closeDrainTimeout bounds how long Close waits for in-use connections
	// to be released and closed. Zero uses defaultCloseDrainTimeout.
	closeDrainTimeout time.Duration

	// writeMu serializes write transactions end to end, including the
	// post-commit event publication.
	writeMu sync.Mutex

	// mu guards closed, txEvents and the close handshake. closeDone is
	// created by the first Close call and closed after every connection is
	// closed; concurrent and repeated Close calls wait for it and report
	// closeErr.
	mu        sync.Mutex
	closed    bool
	closeDone chan struct{}
	closeErr  error
	txEvents  map[*sql.Tx][]EventRecord
}

// Open opens the SQLite database stored at dbPath, creating the file and its
// parent directories when they are missing.
//
// Every connection is configured with journal_mode=WAL, foreign_keys=ON and
// busy_timeout=5000. Write transactions additionally use BEGIN IMMEDIATE so a
// transaction that later writes never has to upgrade a read lock.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalidArgument)
	}
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("store: resolve database path %q: %w", dbPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, fmt.Errorf("store: create database directory: %w", err)
	}

	writeDB, writeConns, err := openTrackedDB("write", writeDSN(abs))
	if err != nil {
		return nil, fmt.Errorf("store: open write handle: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)

	readConnLimit := runtime.NumCPU()
	if readConnLimit < minReadConns {
		readConnLimit = minReadConns
	}
	readDB, readConns, err := openTrackedDB("read", readDSN(abs))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: open read handle: %w", err)
	}
	readDB.SetMaxOpenConns(readConnLimit)
	readDB.SetMaxIdleConns(readConnLimit)
	readDB.SetConnMaxLifetime(0)

	s := &Store{
		path:              abs,
		writeDB:           writeDB,
		readDB:            readDB,
		hub:               newEventHub(),
		writeConns:        writeConns,
		readConns:         readConns,
		closeDrainTimeout: defaultCloseDrainTimeout,
		txEvents:          make(map[*sql.Tx][]EventRecord),
	}

	if err := s.verifyPragmas(ctx); err != nil {
		_ = writeDB.Close()
		_ = readDB.Close()
		return nil, err
	}
	return s, nil
}

// writeDSN builds the connection URI for the single writer connection.
func writeDSN(path string) string {
	return dsn(path, []string{
		"busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")",
		"journal_mode(WAL)",
		"foreign_keys(ON)",
	}, "immediate")
}

// readDSN builds the connection URI for read-only pool connections.
func readDSN(path string) string {
	return dsn(path, []string{
		"busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")",
		"foreign_keys(ON)",
	}, "")
}

// dsn renders a file: URI with repeated _pragma query parameters, which
// modernc.org/sqlite applies to every new connection.
func dsn(path string, pragmas []string, txLock string) string {
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	if txLock != "" {
		q.Set("_txlock", txLock)
	}
	// SQLite reads a file: URI as a URI path, so a Windows path has to be
	// slash-normalised and rooted ("file:///C:/...") and a UNC share has to be
	// the URI host ("file://server/share"). Backslashes or a bare drive-letter
	// path make SQLite resolve something else and fail to open the database.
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

// verifyPragmas confirms that a freshly opened connection on both handles
// really runs with WAL, foreign key enforcement and the busy timeout.
func (s *Store) verifyPragmas(ctx context.Context) error {
	for _, handle := range []struct {
		name string
		db   *sql.DB
	}{
		{name: "write", db: s.writeDB},
		{name: "read", db: s.readDB},
	} {
		if err := checkPragmas(ctx, handle.db, handle.name); err != nil {
			return err
		}
	}
	return nil
}

func checkPragmas(ctx context.Context, db *sql.DB, handle string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: acquire %s connection: %w", handle, err)
	}
	defer func() { _ = conn.Close() }()

	var journalMode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		return fmt.Errorf("store: read journal_mode on %s handle: %w", handle, err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		return fmt.Errorf("store: %s handle journal_mode is %q, want wal", handle, journalMode)
	}

	var foreignKeys int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fmt.Errorf("store: read foreign_keys on %s handle: %w", handle, err)
	}
	if foreignKeys != 1 {
		return fmt.Errorf("store: %s handle foreign_keys is %d, want 1", handle, foreignKeys)
	}

	var busyTimeout int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		return fmt.Errorf("store: read busy_timeout on %s handle: %w", handle, err)
	}
	if busyTimeout != busyTimeoutMS {
		return fmt.Errorf("store: %s handle busy_timeout is %d, want %d", handle, busyTimeout, busyTimeoutMS)
	}
	return nil
}

// Path returns the absolute database file path.
func (s *Store) Path() string { return s.path }

// DB returns the write handle. It is safe to use for reads as well, but it
// has a single connection, so hot read paths should use ReadDB.
func (s *Store) DB() *sql.DB { return s.writeDB }

// ReadDB returns the read pool handle. Callers must not write through it.
func (s *Store) ReadDB() *sql.DB { return s.readDB }

// Close releases the database handles and terminates active subscriptions.
// Close is idempotent; concurrent and repeated calls wait for the same
// teardown and report its result.
//
// database/sql stops handing out connections as soon as DB.Close returns, but
// it does not wait for connections that are already in use: an open Rows, a
// running transaction or a rollback database/sql performs asynchronously when
// a context ends keeps the SQLite file open until that work hands the
// connection back. Close therefore waits, bounded by the close drain timeout,
// until both pools have closed every connection, so once Close returns (nil)
// no descriptor to the database file survives.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closeDone != nil {
		done := s.closeDone
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	done := make(chan struct{})
	s.closeDone = done
	s.closed = true
	s.mu.Unlock()

	s.hub.close()
	closeErr := errors.Join(s.readDB.Close(), s.writeDB.Close())
	timeout := s.closeDrainTimeout
	if timeout <= 0 {
		timeout = defaultCloseDrainTimeout
	}
	if err := waitConnectionsClosed(timeout, s.readConns, s.writeConns); err != nil {
		closeErr = errors.Join(closeErr, err)
	}

	s.mu.Lock()
	s.closeErr = closeErr
	s.mu.Unlock()
	close(done)
	return closeErr
}

// WithTx runs fn inside a write transaction.
//
// Write transactions are serialized. Events appended with AppendEventTx inside
// fn are published to subscribers only after the commit succeeds, so a
// rolled back transaction writes no event_log rows and notifies nobody.
func (s *Store) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if fn == nil {
		return fmt.Errorf("%w: nil transaction function", ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if err := s.checkOpen(); err != nil {
		return err
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin transaction: %w", err)
	}

	s.mu.Lock()
	s.txEvents[tx] = nil
	s.mu.Unlock()

	committed := false
	defer func() {
		if committed {
			return
		}
		// Rollback is a no-op when the transaction already failed to commit.
		_ = tx.Rollback()
		s.forgetTx(tx)
	}()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit transaction: %w", err)
	}
	committed = true

	s.hub.publish(s.forgetTx(tx))
	return nil
}

// checkOpen reports ErrClosed once the store has been closed.
func (s *Store) checkOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return nil
}

// forgetTx removes the buffered events of tx and returns them.
func (s *Store) forgetTx(tx *sql.Tx) []EventRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	events := s.txEvents[tx]
	delete(s.txEvents, tx)
	return events
}

// nowStamp returns the current UTC time together with its stored form. The
// time is truncated to microseconds so that parsing the stored text yields the
// exact same instant.
func nowStamp() (time.Time, string) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return now, formatTime(now)
}

// formatTime renders a timestamp in the fixed-width storage layout.
func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// parseTime parses a stored timestamp.
func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: invalid timestamp %q: %w", s, err)
	}
	return t.UTC(), nil
}

// newEventID returns a random RFC 4122 version 4 identifier.
func newEventID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("store: generate event id: %w", err)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// nullable maps the empty string to SQL NULL so that absent identifiers are
// stored as NULL instead of an empty string.
func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
