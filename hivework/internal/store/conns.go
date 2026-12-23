package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"
)

// connectionTracker counts the driver connections of one pool that still
// exist: a connection is counted from the moment the connector starts opening
// it until the driver connection's Close has returned. Waiting for the count
// to reach zero therefore means every SQLite file handle owned by the pool is
// released, not merely that database/sql stopped handing out connections.
type connectionTracker struct {
	name  string
	mu    sync.Mutex
	open  int
	empty chan struct{} // closed while open == 0
}

func newConnectionTracker(name string) *connectionTracker {
	t := &connectionTracker{name: name, empty: make(chan struct{})}
	// Nothing is open yet.
	close(t.empty)
	return t
}

func (t *connectionTracker) opened() {
	t.mu.Lock()
	if t.open == 0 {
		t.empty = make(chan struct{})
	}
	t.open++
	t.mu.Unlock()
}

func (t *connectionTracker) closed() {
	t.mu.Lock()
	t.open--
	if t.open < 0 {
		t.mu.Unlock()
		panic("store: connection tracker " + t.name + " went below zero")
	}
	if t.open == 0 {
		close(t.empty)
	}
	t.mu.Unlock()
}

func (t *connectionTracker) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open
}

// wait blocks until no connection is open or the deadline passes.
func (t *connectionTracker) wait(deadline time.Time) error {
	t.mu.Lock()
	if t.open == 0 {
		t.mu.Unlock()
		return nil
	}
	empty := t.empty
	t.mu.Unlock()

	remaining := time.Until(deadline)
	if remaining <= 0 {
		return fmt.Errorf("%w: %d %s connection(s) still open", ErrCloseTimeout, t.count(), t.name)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-empty:
		return nil
	case <-timer.C:
		if n := t.count(); n > 0 {
			return fmt.Errorf("%w: %d %s connection(s) still open", ErrCloseTimeout, n, t.name)
		}
		return nil
	}
}

// waitConnectionsClosed waits for every tracker to reach zero open
// connections, sharing one deadline across all pools.
func waitConnectionsClosed(timeout time.Duration, trackers ...*connectionTracker) error {
	deadline := time.Now().Add(timeout)
	for _, tracker := range trackers {
		if tracker == nil {
			continue
		}
		if err := tracker.wait(deadline); err != nil {
			return err
		}
	}
	return nil
}

// driverConn is the complete set of driver interfaces modernc.org/sqlite's
// connection implements. Keeping all of them visible on the tracked wrapper
// matters: database/sql only interrupts a running SQLite statement when the
// driver connection implements driver.QueryerContext or
// driver.ExecerContext, and it only forwards begin options, prepare context
// and Ping through driver.ConnBeginTx, driver.ConnPrepareContext and
// driver.Pinger.
type driverConn interface {
	driver.Conn
	driver.Execer
	driver.Queryer
	driver.Pinger
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.SessionResetter
	driver.Validator
}

// trackedConnector behaves like database/sql's own dsn connector, opening the
// driver with the same DSN, while accounting every connection it hands out
// until the connection's Close returns.
type trackedConnector struct {
	driver  driver.Driver
	dsn     string
	tracker *connectionTracker
}

func (c *trackedConnector) Connect(context.Context) (driver.Conn, error) {
	c.tracker.opened()
	raw, err := c.driver.Open(c.dsn)
	if err != nil {
		c.tracker.closed()
		return nil, err
	}
	conn, ok := raw.(driverConn)
	if !ok {
		closeErr := raw.Close()
		c.tracker.closed()
		if closeErr != nil {
			return nil, fmt.Errorf("store: sqlite connection does not implement the tracked driver interfaces (closing it: %w)", closeErr)
		}
		return nil, errors.New("store: sqlite connection does not implement the tracked driver interfaces")
	}
	return &trackedConn{driverConn: conn, tracker: c.tracker}, nil
}

func (c *trackedConnector) Driver() driver.Driver { return c.driver }

// trackedConn forwards the driver connection interfaces untouched; it only
// wraps Close so the tracker slot is released after the underlying Close
// returned.
type trackedConn struct {
	driverConn
	tracker *connectionTracker

	closeOnce sync.Once
	closeErr  error
}

func (c *trackedConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.driverConn.Close()
		c.tracker.closed()
	})
	return c.closeErr
}

// openTrackedDB opens a database/sql pool whose driver connections are
// tracked by a connectionTracker.
func openTrackedDB(name, dsn string) (*sql.DB, *connectionTracker, error) {
	// sql.Open resolves the registered driver for the DSN without connecting.
	bootstrap, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, nil, err
	}
	registered := bootstrap.Driver()
	_ = bootstrap.Close()

	tracker := newConnectionTracker(name)
	db := sql.OpenDB(&trackedConnector{driver: registered, dsn: dsn, tracker: tracker})
	return db, tracker, nil
}
