package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// closeEarlyReturnWindow is how long a Close call that must block is observed
// before the test accepts that it is really waiting for an in-use connection.
const closeEarlyReturnWindow = 200 * time.Millisecond

func startClose(s *Store) <-chan error {
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	return done
}

func assertCloseBlocks(t *testing.T, label string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s returned while a connection was still in use (err = %v)", label, err)
	case <-time.After(closeEarlyReturnWindow):
	}
}

func awaitClose(t *testing.T, label string, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return after the in-use connection was released", label)
		return nil
	}
}

// A read transaction holds its pooled connection until it ends. Close must
// not return before that connection is released and closed, otherwise the
// SQLite file stays open behind Close.
func TestCloseWaitsForAnInFlightReadTransaction(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	tx, err := s.ReadDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(): %v", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM domains").Scan(&count); err != nil {
		t.Fatalf("query in read transaction: %v", err)
	}

	first := startClose(s)
	assertCloseBlocks(t, "first Close()", first)
	second := startClose(s)
	assertCloseBlocks(t, "second Close()", second)

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	if err := awaitClose(t, "first Close()", first); err != nil {
		t.Fatalf("first Close(): %v", err)
	}
	if err := awaitClose(t, "second Close()", second); err != nil {
		t.Fatalf("second Close(): %v", err)
	}
	if got := s.ReadDB().Stats().OpenConnections; got != 0 {
		t.Fatalf("read pool still has %d open connections after Close", got)
	}
	if got := s.DB().Stats().OpenConnections; got != 0 {
		t.Fatalf("write pool still has %d open connections after Close", got)
	}
}

// A write transaction holds the single writer connection until it commits or
// rolls back. Close must wait for it and then refuse new transactions.
func TestCloseWaitsForAnInFlightWriteTransaction(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	started := make(chan struct{})
	release := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- s.WithTx(ctx, func(*sql.Tx) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	closed := startClose(s)
	assertCloseBlocks(t, "Close()", closed)

	close(release)
	select {
	case err := <-txDone:
		if err != nil {
			t.Fatalf("WithTx(): %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WithTx() did not finish after release")
	}
	if err := awaitClose(t, "Close()", closed); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if got := s.DB().Stats().OpenConnections; got != 0 {
		t.Fatalf("write pool still has %d open connections after Close", got)
	}
	if err := s.WithTx(ctx, func(*sql.Tx) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("WithTx() after Close = %v, want ErrClosed", err)
	}
}

// A long query on the read pool must see context cancellation while SQLite is
// still stepping it. If the tracked connection hid the driver's context-aware
// query interface, database/sql would run the statement with a background
// context, the cancellation would never interrupt SQLite, and Close would
// block behind the stuck query.
func TestReadQueryObservesContextCancellation(t *testing.T) {
	s := newEventTestStore(t)

	const endless = `WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM seq) SELECT count(*) FROM seq`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		var n int64
		close(started)
		result <- s.ReadDB().QueryRowContext(ctx, endless).Scan(&n)
	}()
	<-started
	// Let SQLite start stepping the endless query before the context ends.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("endless query returned without an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("query did not stop within 2s of context cancellation")
	}

	if err := awaitClose(t, "Close()", startClose(s)); err != nil {
		t.Fatalf("Close() after a cancelled query: %v", err)
	}
	if got := s.ReadDB().Stats().OpenConnections; got != 0 {
		t.Fatalf("read pool still has %d open connections after Close", got)
	}
}

// Close must stay bounded when a connection is never released, and repeated
// calls must report the same failed teardown instead of pretending success.
func TestCloseTimesOutWhenAConnectionStaysInUse(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "hivework.db"))
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}

	tx, err := s.ReadDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(): %v", err)
	}
	s.closeDrainTimeout = 100 * time.Millisecond

	start := time.Now()
	err = s.Close()
	elapsed := time.Since(start)
	if !errors.Is(err, ErrCloseTimeout) {
		t.Fatalf("Close() = %v, want ErrCloseTimeout", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Close() took %s, want it bounded near the 100ms drain timeout", elapsed)
	}
	if again := s.Close(); !errors.Is(again, ErrCloseTimeout) {
		t.Fatalf("second Close() = %v, want the same ErrCloseTimeout", again)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	if got := s.ReadDB().Stats().OpenConnections; got != 0 {
		t.Fatalf("read pool still has %d open connections after the transaction ended", got)
	}
}
