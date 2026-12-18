package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// appendEvent commits one event in its own transaction and returns the filled
// record.
func appendEvent(t *testing.T, s *Store, ev EventRecord) EventRecord {
	t.Helper()
	ctx := context.Background()
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.AppendEventTx(ctx, tx, &ev)
	}); err != nil {
		t.Fatalf("append event %q: %v", ev.Kind, err)
	}
	return ev
}

// readEvent waits for the next event on ch.
func readEvent(t *testing.T, ch <-chan EventRecord) EventRecord {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event stream closed while waiting for an event")
		}
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return EventRecord{}
}

// assertNoEvent fails when an event arrives within wait.
func assertNoEvent(t *testing.T, ch <-chan EventRecord, wait time.Duration) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event stream closed unexpectedly")
		}
		t.Fatalf("unexpected event on stream: %+v", ev)
	case <-time.After(wait):
	}
}

// waitClosed requires ch to be closed within timeout.
func waitClosed(t *testing.T, ch <-chan EventRecord, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for the event stream to close")
		}
	}
}

func TestAppendEventTxAssignsMonotonicSequences(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	var seqs []int64
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 3; i++ {
			ev := EventRecord{Kind: "test.batch", Actor: "tester", Payload: fmt.Sprintf(`{"index":%d}`, i)}
			if err := s.AppendEventTx(ctx, tx, &ev); err != nil {
				return err
			}
			seqs = append(seqs, ev.Seq)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithTx(): %v", err)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] <= seqs[i-1] {
			t.Fatalf("sequence numbers are not increasing: %v", seqs)
		}
	}

	later := appendEvent(t, s, EventRecord{Kind: "test.later"})
	if later.Seq <= seqs[len(seqs)-1] {
		t.Fatalf("seq after batch = %d, want > %d", later.Seq, seqs[len(seqs)-1])
	}

	events, err := s.ListEventsAfter(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("stored events = %d, want 4", len(events))
	}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d", i, ev.Seq, i+1)
		}
		if ev.EventID == "" {
			t.Fatalf("event %d has no event id", i)
		}
		if ev.CreatedAt.IsZero() {
			t.Fatalf("event %d has no created_at", i)
		}
	}
	if events[0].Actor != "tester" {
		t.Fatalf("event 0 actor = %q, want tester", events[0].Actor)
	}
	if events[0].Payload != `{"index":0}` {
		t.Fatalf("event 0 payload = %q", events[0].Payload)
	}
}

func TestAppendEventTxFillsDefaults(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	ev := EventRecord{Kind: "test.defaults", DomainID: "dom-1", ProjectID: "proj-1", WorkID: "work-1", SessionID: "sess-1"}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return s.AppendEventTx(ctx, tx, &ev) }); err != nil {
		t.Fatalf("AppendEventTx(): %v", err)
	}
	if ev.EventID == "" {
		t.Fatal("EventID was not generated")
	}
	if len(ev.EventID) != 36 {
		t.Fatalf("EventID %q is not a UUID", ev.EventID)
	}
	if ev.Payload != "{}" {
		t.Fatalf("Payload = %q, want {}", ev.Payload)
	}
	if ev.CreatedAt.IsZero() {
		t.Fatal("CreatedAt was not filled in")
	}
	if ev.Seq != 1 {
		t.Fatalf("Seq = %d, want 1", ev.Seq)
	}

	events, err := s.ListEventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("stored events = %d, want 1", len(events))
	}
	if events[0].DomainID != "dom-1" || events[0].ProjectID != "proj-1" ||
		events[0].WorkID != "work-1" || events[0].SessionID != "sess-1" {
		t.Fatalf("stored identifiers = %+v", events[0])
	}
}

func TestAppendEventTxValidatesInput(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	if err := s.AppendEventTx(ctx, nil, &EventRecord{Kind: "test"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("nil tx error = %v, want ErrInvalidArgument", err)
	}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.AppendEventTx(ctx, tx, nil)
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("nil event error = %v, want ErrInvalidArgument", err)
	}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.AppendEventTx(ctx, tx, &EventRecord{Kind: "  "})
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("blank kind error = %v, want ErrInvalidArgument", err)
	}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.AppendEventTx(ctx, tx, &EventRecord{Kind: "test", Payload: "{not json"})
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid payload error = %v, want ErrInvalidArgument", err)
	}
	if got := countRows(t, s, "event_log"); got != 0 {
		t.Fatalf("event_log rows = %d, want 0", got)
	}
}

func TestAppendEventTxRequiresWithTxTransaction(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	tx, err := s.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(): %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	ev := EventRecord{Kind: "test.unmanaged"}
	if err := s.AppendEventTx(ctx, tx, &ev); !errors.Is(err, ErrUnmanagedTx) {
		t.Fatalf("AppendEventTx on a raw transaction error = %v, want ErrUnmanagedTx", err)
	}
}

func TestAppendEventTxRejectsDuplicateEventID(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	first := EventRecord{EventID: "fixed-id", Kind: "test.first"}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return s.AppendEventTx(ctx, tx, &first) }); err != nil {
		t.Fatalf("first append: %v", err)
	}
	second := EventRecord{EventID: "fixed-id", Kind: "test.second"}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return s.AppendEventTx(ctx, tx, &second) }); err == nil {
		t.Fatal("duplicate event_id was accepted")
	}
	if got := countRows(t, s, "event_log"); got != 1 {
		t.Fatalf("event_log rows = %d, want 1", got)
	}
}

func TestRollbackDoesNotWriteOrPublishEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}

	first := appendEvent(t, s, EventRecord{Kind: "test.committed"})
	if got := readEvent(t, stream); got.Seq != first.Seq || got.Kind != "test.committed" {
		t.Fatalf("received %+v, want the committed event", got)
	}

	sentinel := errors.New("abort transaction")
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 2; i++ {
			ev := EventRecord{Kind: "test.rolled-back"}
			if err := s.AppendEventTx(ctx, tx, &ev); err != nil {
				return err
			}
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WithTx() error = %v, want %v", err, sentinel)
	}

	assertNoEvent(t, stream, 250*time.Millisecond)
	if got := countRows(t, s, "event_log"); got != 1 {
		t.Fatalf("event_log rows after rollback = %d, want 1", got)
	}

	second := appendEvent(t, s, EventRecord{Kind: "test.committed-again"})
	if second.Seq != first.Seq+1 {
		t.Fatalf("seq after rollback = %d, want %d (rolled back rows must not leave a gap)", second.Seq, first.Seq+1)
	}
	if got := readEvent(t, stream); got.Seq != second.Seq {
		t.Fatalf("received seq %d, want %d", got.Seq, second.Seq)
	}
}

func TestListEventsAfterRespectsCursorAndLimit(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	for i := 0; i < 5; i++ {
		appendEvent(t, s, EventRecord{Kind: "test.page"})
	}

	page, err := s.ListEventsAfter(ctx, 0, 2)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(page) != 2 || page[0].Seq != 1 || page[1].Seq != 2 {
		t.Fatalf("first page = %+v, want seq 1 and 2", page)
	}

	page, err = s.ListEventsAfter(ctx, 3, 10)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(page) != 2 || page[0].Seq != 4 || page[1].Seq != 5 {
		t.Fatalf("page after seq 3 = %+v, want seq 4 and 5", page)
	}

	page, err = s.ListEventsAfter(ctx, 5, 10)
	if err != nil {
		t.Fatalf("ListEventsAfter(): %v", err)
	}
	if len(page) != 0 {
		t.Fatalf("page after last seq = %+v, want empty", page)
	}
}

func TestSubscribeReplaysBacklogThenStreamsLive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	for i := 0; i < 3; i++ {
		appendEvent(t, s, EventRecord{Kind: "test.backlog", Payload: fmt.Sprintf(`{"i":%d}`, i)})
	}

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	for i := 0; i < 3; i++ {
		got := readEvent(t, stream)
		if got.Seq != int64(i+1) || got.Kind != "test.backlog" {
			t.Fatalf("backlog event %d = %+v, want seq %d", i, got, i+1)
		}
	}

	for i := 0; i < 2; i++ {
		ev := appendEvent(t, s, EventRecord{Kind: "test.live"})
		got := readEvent(t, stream)
		if got.Seq != ev.Seq || got.Kind != "test.live" {
			t.Fatalf("live event = %+v, want seq %d", got, ev.Seq)
		}
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestSubscribeHonoursAfterSeq(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	for i := 0; i < 5; i++ {
		appendEvent(t, s, EventRecord{Kind: "test.cursor"})
	}

	stream, err := s.Subscribe(ctx, 3)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	for _, want := range []int64{4, 5} {
		if got := readEvent(t, stream); got.Seq != want {
			t.Fatalf("received seq %d, want %d", got.Seq, want)
		}
	}

	next := appendEvent(t, s, EventRecord{Kind: "test.cursor"})
	if got := readEvent(t, stream); got.Seq != next.Seq {
		t.Fatalf("received seq %d, want %d", got.Seq, next.Seq)
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestSubscribeDuringConcurrentWritesHasNoGapsOrDuplicates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newEventTestStore(t)

	const (
		writers      = 3
		eventsEach   = 20
		totalEvents  = writers * eventsEach
		subscribeAtN = 5
	)

	errCh := make(chan error, writers)
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < eventsEach; i++ {
				ev := EventRecord{Kind: "test.race", Payload: fmt.Sprintf(`{"writer":%d,"i":%d}`, w, i)}
				if err := s.WithTx(ctx, func(tx *sql.Tx) error {
					return s.AppendEventTx(ctx, tx, &ev)
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	// Subscribe once some events are already committed but while writers are
	// still producing, so the stream has to stitch backlog and live events.
	deadline := time.Now().Add(10 * time.Second)
	for {
		committed, err := s.ListEventsAfter(ctx, 0, totalEvents)
		if err != nil {
			t.Fatalf("ListEventsAfter(): %v", err)
		}
		if len(committed) >= subscribeAtN {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the writers to start")
		}
		time.Sleep(time.Millisecond)
	}

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}

	received := make([]EventRecord, 0, totalEvents)
	for i := 0; i < totalEvents; i++ {
		received = append(received, readEvent(t, stream))
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("writer: %v", err)
	}

	payloads := make(map[string]struct{}, totalEvents)
	for i, ev := range received {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d", i, ev.Seq, i+1)
		}
		if _, dup := payloads[ev.Payload]; dup {
			t.Fatalf("payload %s was delivered twice", ev.Payload)
		}
		payloads[ev.Payload] = struct{}{}
	}
	if len(payloads) != totalEvents {
		t.Fatalf("distinct payloads = %d, want %d", len(payloads), totalEvents)
	}

	cancel()
	waitClosed(t, stream, 5*time.Second)
}

func TestSubscribeStopsWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := newEventTestStore(t)

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	cancel()
	waitClosed(t, stream, 5*time.Second)

	// Subscribing with an already cancelled context fails outright.
	if _, err := s.Subscribe(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Subscribe(cancelled) error = %v, want context.Canceled", err)
	}
}

func TestSubscribeStopsWhenStoreCloses(t *testing.T) {
	ctx := context.Background()
	s := newEventTestStore(t)

	stream, err := s.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(): %v", err)
	}
	appendEvent(t, s, EventRecord{Kind: "test.before-close"})

	if err := s.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	// The queued event is flushed before the stream is closed.
	if got := readEvent(t, stream); got.Kind != "test.before-close" {
		t.Fatalf("received %+v, want the queued event", got)
	}
	waitClosed(t, stream, 5*time.Second)
}
