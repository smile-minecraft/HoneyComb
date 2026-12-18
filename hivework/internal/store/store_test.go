package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// openTestStore opens a store in a fresh temporary directory.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	return openTestStoreAt(t, filepath.Join(t.TempDir(), "hivework.db"))
}

// openTestStoreAt opens a store at path and registers Close as cleanup.
func openTestStoreAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close(): %v", err)
		}
	})
	return s
}

// newEventTestStore returns an opened and migrated store.
func newEventTestStore(t *testing.T) *Store {
	t.Helper()
	s := openTestStore(t)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	return s
}

// execSQL runs a statement on the write handle and fails the test on error.
func execSQL(t *testing.T, s *Store, query string, args ...any) sql.Result {
	t.Helper()
	res, err := s.DB().ExecContext(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
	return res
}

// execSQLExpectError runs a statement that must be rejected and returns the
// database error.
func execSQLExpectError(t *testing.T, s *Store, query string, args ...any) error {
	t.Helper()
	if _, err := s.DB().ExecContext(context.Background(), query, args...); err != nil {
		return err
	}
	t.Fatalf("exec %q: expected a constraint error, got none", query)
	return nil
}

func countRows(t *testing.T, s *Store, table string) int {
	t.Helper()
	var count int
	if err := s.ReadDB().QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

// seedRegistry creates one domain and one project used by schema tests.
func seedRegistry(t *testing.T, s *Store) (Domain, Project) {
	t.Helper()
	ctx := context.Background()
	domain, err := s.EnsureDomain(ctx, Domain{DomainID: "dom-1", Slug: "hivework", Name: "HiveWork"})
	if err != nil {
		t.Fatalf("EnsureDomain(): %v", err)
	}
	project, err := s.RegisterProject(ctx, Project{
		ProjectID: "proj-1",
		DomainID:  domain.DomainID,
		CommonDir: "/tmp/hivework/.git",
		RootPath:  "/tmp/hivework",
		Name:      "hivework",
	})
	if err != nil {
		t.Fatalf("RegisterProject(): %v", err)
	}
	return domain, project
}

func TestOpenAppliesConnectionPragmas(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	writeConn, err := s.DB().Conn(ctx)
	if err != nil {
		t.Fatalf("write Conn(): %v", err)
	}
	defer func() { _ = writeConn.Close() }()

	readConnOne, err := s.ReadDB().Conn(ctx)
	if err != nil {
		t.Fatalf("read Conn() #1: %v", err)
	}
	defer func() { _ = readConnOne.Close() }()

	readConnTwo, err := s.ReadDB().Conn(ctx)
	if err != nil {
		t.Fatalf("read Conn() #2: %v", err)
	}
	defer func() { _ = readConnTwo.Close() }()

	for name, conn := range map[string]*sql.Conn{
		"write": writeConn,
		"read1": readConnOne,
		"read2": readConnTwo,
	} {
		var journalMode string
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatalf("%s journal_mode: %v", name, err)
		}
		if journalMode != "wal" {
			t.Fatalf("%s journal_mode = %q, want wal", name, journalMode)
		}

		var foreignKeys int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatalf("%s foreign_keys: %v", name, err)
		}
		if foreignKeys != 1 {
			t.Fatalf("%s foreign_keys = %d, want 1", name, foreignKeys)
		}

		var busyTimeout int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
			t.Fatalf("%s busy_timeout: %v", name, err)
		}
		if busyTimeout != busyTimeoutMS {
			t.Fatalf("%s busy_timeout = %d, want %d", name, busyTimeout, busyTimeoutMS)
		}
	}
}

func TestOpenCreatesParentDirectories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deeper", "hivework.db")

	s := openTestStoreAt(t, path)
	if s.Path() != path {
		t.Fatalf("Path() = %q, want %q", s.Path(), path)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatalf("Stat(%q): %v", path, err)
	} else if info.IsDir() {
		t.Fatalf("Stat(%q): got a directory", path)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	if countRows(t, s, "schema_migrations") == 0 {
		t.Fatal("migrations were not recorded in schema_migrations")
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatalf("Stat(%q): %v", path, err)
	} else if info.Size() == 0 {
		t.Fatalf("Stat(%q): database file is empty", path)
	}
}

func TestOpenRejectsBlankPath(t *testing.T) {
	for _, path := range []string{"", "   "} {
		if _, err := Open(context.Background(), path); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("Open(%q) error = %v, want ErrInvalidArgument", path, err)
		}
	}
}

func TestCloseIsIdempotentAndBlocksWrites(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	if err := s.Close(); err != nil {
		t.Fatalf("first Close(): %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close(): %v", err)
	}
	if err := s.Migrate(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Migrate() after Close() error = %v, want ErrClosed", err)
	}
	if err := s.WithTx(ctx, func(*sql.Tx) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("WithTx() after Close() error = %v, want ErrClosed", err)
	}
	if _, err := s.Subscribe(ctx, 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("Subscribe() after Close() error = %v, want ErrClosed", err)
	}
}

func TestWithTxCommitsAndRollsBack(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	stamp := formatTime(time.Now())
	insert := `INSERT INTO domains (domain_id, slug, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`

	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, insert, "dom-a", "alpha", "Alpha", stamp, stamp)
		return err
	}); err != nil {
		t.Fatalf("WithTx() commit: %v", err)
	}
	if got := countRows(t, s, "domains"); got != 1 {
		t.Fatalf("domains after commit = %d, want 1", got)
	}

	sentinel := errors.New("rollback please")
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, insert, "dom-b", "beta", "Beta", stamp, stamp); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WithTx() rollback error = %v, want %v", err, sentinel)
	}
	if got := countRows(t, s, "domains"); got != 1 {
		t.Fatalf("domains after rollback = %d, want 1", got)
	}
}

func TestWithTxRejectsInvalidCalls(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	if err := s.WithTx(ctx, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("WithTx(nil) error = %v, want ErrInvalidArgument", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.WithTx(cancelled, func(*sql.Tx) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("WithTx(cancelled) error = %v, want context.Canceled", err)
	}
}

func TestConcurrentWritersAndReaders(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)
	seedRegistry(t, s)

	const (
		writers        = 6
		writesPerWrite = 10
		readers        = 4
		readsPerReader = 25
	)

	errCh := make(chan error, writers+readers)
	var wg sync.WaitGroup

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < writesPerWrite; i++ {
				ev := EventRecord{Kind: "test.concurrent"}
				err := s.WithTx(ctx, func(tx *sql.Tx) error {
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO signals (signal_id, kind, content, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
						"sig-"+string(rune('a'+w))+"-"+string(rune('a'+i)), "lesson", "payload", formatTime(time.Now()), formatTime(time.Now()),
					); err != nil {
						return err
					}
					return s.AppendEventTx(ctx, tx, &ev)
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < readsPerReader; i++ {
				if _, err := s.ListDomains(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := s.ListEventsAfter(ctx, 0, 25); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent access: %v", err)
	}

	if got, want := countRows(t, s, "signals"), writers*writesPerWrite; got != want {
		t.Fatalf("signals = %d, want %d", got, want)
	}
	// Two registry events from seeding plus one per write transaction.
	if got, want := countRows(t, s, "event_log"), writers*writesPerWrite+2; got != want {
		t.Fatalf("event_log = %d, want %d", got, want)
	}
}
