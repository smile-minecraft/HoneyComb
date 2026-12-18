package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// subscribeBuffer is the number of already-replayed events the caller may be
// slow to consume before the delivery goroutine blocks. Nothing is dropped:
// events queue inside the subscription until the consumer or the context
// catches up.
const subscribeBuffer = 64

// EventRecord is one row of the append-only event log.
type EventRecord struct {
	Seq       int64
	EventID   string
	DomainID  string
	ProjectID string
	WorkID    string
	SessionID string
	Kind      string
	Actor     string
	Payload   string
	CreatedAt time.Time
}

// AppendEventTx writes ev to the event log inside tx and fills in the assigned
// sequence number.
//
// The transaction must have been created by WithTx: WithTx publishes the
// appended events to subscribers after the commit succeeds, and discards them
// when the transaction rolls back.
func (s *Store) AppendEventTx(ctx context.Context, tx *sql.Tx, ev *EventRecord) error {
	if tx == nil {
		return fmt.Errorf("%w: nil transaction", ErrInvalidArgument)
	}
	if ev == nil {
		return fmt.Errorf("%w: nil event", ErrInvalidArgument)
	}
	if strings.TrimSpace(ev.Kind) == "" {
		return fmt.Errorf("%w: event kind is required", ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	payload := ev.Payload
	if payload == "" {
		payload = "{}"
	}
	if !json.Valid([]byte(payload)) {
		return fmt.Errorf("%w: event payload must be valid JSON", ErrInvalidArgument)
	}

	s.mu.Lock()
	_, managed := s.txEvents[tx]
	s.mu.Unlock()
	if !managed {
		return ErrUnmanagedTx
	}

	eventID := ev.EventID
	if eventID == "" {
		id, err := newEventID()
		if err != nil {
			return err
		}
		eventID = id
	}
	createdAt := ev.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	createdAt = createdAt.UTC().Truncate(time.Microsecond)
	stamp := formatTime(createdAt)

	res, err := tx.ExecContext(ctx, `
		INSERT INTO event_log (event_id, domain_id, project_id, work_id, session_id, kind, actor, payload, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		eventID,
		nullable(ev.DomainID),
		nullable(ev.ProjectID),
		nullable(ev.WorkID),
		nullable(ev.SessionID),
		ev.Kind,
		ev.Actor,
		payload,
		stamp,
	)
	if err != nil {
		return fmt.Errorf("store: append event %q: %w", ev.Kind, err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("store: append event %q: %w", ev.Kind, err)
	}

	ev.Seq = seq
	ev.EventID = eventID
	ev.Payload = payload
	ev.CreatedAt, err = parseTime(stamp)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.txEvents[tx] = append(s.txEvents[tx], *ev)
	s.mu.Unlock()
	return nil
}

// ListEventsAfter returns committed events with a sequence number greater than
// afterSeq, in ascending sequence order. A non-positive limit uses
// defaultPageSize.
func (s *Store) ListEventsAfter(ctx context.Context, afterSeq int64, limit int) ([]EventRecord, error) {
	if limit <= 0 {
		limit = defaultPageSize
	}
	return queryEventsAfter(ctx, s.readDB, afterSeq, limit)
}

func queryEventsAfter(ctx context.Context, db *sql.DB, afterSeq int64, limit int) ([]EventRecord, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT seq, event_id, domain_id, project_id, work_id, session_id, kind, actor, payload, created_at
		FROM event_log
		WHERE seq > ?
		ORDER BY seq ASC
		LIMIT ?
	`, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list events after seq %d: %w", afterSeq, err)
	}
	defer func() { _ = rows.Close() }()

	var events []EventRecord
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list events after seq %d: %w", afterSeq, err)
	}
	return events, nil
}

func scanEvent(row rowScanner) (EventRecord, error) {
	var (
		ev        EventRecord
		domainID  sql.NullString
		projectID sql.NullString
		workID    sql.NullString
		sessionID sql.NullString
		createdAt string
	)
	if err := row.Scan(
		&ev.Seq,
		&ev.EventID,
		&domainID,
		&projectID,
		&workID,
		&sessionID,
		&ev.Kind,
		&ev.Actor,
		&ev.Payload,
		&createdAt,
	); err != nil {
		return EventRecord{}, err
	}
	ev.DomainID = domainID.String
	ev.ProjectID = projectID.String
	ev.WorkID = workID.String
	ev.SessionID = sessionID.String

	parsed, err := parseTime(createdAt)
	if err != nil {
		return EventRecord{}, err
	}
	ev.CreatedAt = parsed
	return ev, nil
}

// Subscribe replays every committed event with a sequence number greater than
// afterSeq and then streams newly committed events.
//
// The returned channel yields events in strictly increasing sequence order
// without gaps or duplicates, and is closed when ctx is cancelled, when the
// store is closed, or when the subscription fails. The backlog is read after
// the subscription is registered, so no event committed around the call is
// missed; events that appear in both the backlog and the live queue are
// suppressed by sequence number.
func (s *Store) Subscribe(ctx context.Context, afterSeq int64) (<-chan EventRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.checkOpen(); err != nil {
		return nil, err
	}

	sub, err := s.hub.subscribe()
	if err != nil {
		return nil, err
	}

	backlog, err := s.replayAfter(ctx, afterSeq)
	if err != nil {
		s.hub.unsubscribe(sub)
		return nil, err
	}

	out := make(chan EventRecord, subscribeBuffer)
	go s.deliver(ctx, sub, out, afterSeq, backlog)
	return out, nil
}

// replayAfter reads every committed event with seq > afterSeq page by page.
func (s *Store) replayAfter(ctx context.Context, afterSeq int64) ([]EventRecord, error) {
	var all []EventRecord
	cursor := afterSeq
	for {
		page, err := queryEventsAfter(ctx, s.readDB, cursor, defaultPageSize)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return all, nil
		}
		all = append(all, page...)
		cursor = page[len(page)-1].Seq
		if len(page) < defaultPageSize {
			return all, nil
		}
	}
}

// deliver forwards the backlog and then the live queue onto out until ctx is
// cancelled or the subscription is closed. out is always closed on return.
func (s *Store) deliver(ctx context.Context, sub *subscription, out chan<- EventRecord, lastSeq int64, backlog []EventRecord) {
	defer close(out)
	defer s.hub.unsubscribe(sub)

	send := func(ev EventRecord) bool {
		if ev.Seq <= lastSeq {
			return true
		}
		select {
		case out <- ev:
			lastSeq = ev.Seq
			return true
		case <-ctx.Done():
			return false
		}
	}
	flush := func(batch []EventRecord) bool {
		for _, ev := range batch {
			if !send(ev) {
				return false
			}
		}
		return true
	}

	if !flush(backlog) {
		return
	}

	for {
		if batch := sub.drain(); len(batch) > 0 {
			if !flush(batch) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-sub.wake:
		case <-sub.done:
			// The store is closing: emit what is already queued, then stop.
			flush(sub.drain())
			return
		}
	}
}

// eventHub fans committed events out to the active subscriptions. Writers are
// serialized by Store.WithTx, so events are pushed in strictly increasing
// sequence order.
type eventHub struct {
	mu     sync.Mutex
	subs   map[*subscription]struct{}
	closed bool
}

func newEventHub() *eventHub {
	return &eventHub{subs: make(map[*subscription]struct{})}
}

func (h *eventHub) subscribe() (*subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	sub := newSubscription()
	h.subs[sub] = struct{}{}
	return sub, nil
}

func (h *eventHub) unsubscribe(sub *subscription) {
	h.mu.Lock()
	delete(h.subs, sub)
	h.mu.Unlock()
	sub.close()
}

func (h *eventHub) publish(events []EventRecord) {
	if len(events) == 0 {
		return
	}
	h.mu.Lock()
	targets := make([]*subscription, 0, len(h.subs))
	for sub := range h.subs {
		targets = append(targets, sub)
	}
	h.mu.Unlock()

	for _, sub := range targets {
		for _, ev := range events {
			sub.push(ev)
		}
	}
}

func (h *eventHub) close() {
	h.mu.Lock()
	h.closed = true
	targets := make([]*subscription, 0, len(h.subs))
	for sub := range h.subs {
		targets = append(targets, sub)
	}
	h.subs = make(map[*subscription]struct{})
	h.mu.Unlock()

	for _, sub := range targets {
		sub.close()
	}
}

// subscription buffers the events published to one subscriber. The queue is
// unbounded so a slow consumer never loses an event; wake carries a single
// token telling the delivery goroutine to drain the queue.
type subscription struct {
	mu     sync.Mutex
	queue  []EventRecord
	closed bool

	wake chan struct{}
	done chan struct{}
}

func newSubscription() *subscription {
	return &subscription{
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

func (s *subscription) push(ev EventRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.queue = append(s.queue, ev)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *subscription) drain() []EventRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil
	}
	batch := s.queue
	s.queue = nil
	return batch
}

// close marks the subscription closed and wakes the delivery goroutine. It is
// safe to call more than once.
func (s *subscription) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.done)
}
