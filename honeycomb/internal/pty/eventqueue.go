package pty

import "sync"

// Bounds on what a session buffers while its consumer is not reading. Output
// beyond them is dropped and counted, never queued without limit, so a chatty
// terminal cannot grow the daemon's memory.
const (
	// maxQueuedOutputBytes caps the terminal output waiting to be delivered.
	maxQueuedOutputBytes = 256 << 10
	// maxQueuedEvents caps the number of waiting events: title events carry no
	// payload bytes but still cost a slot.
	maxQueuedEvents = 1024
	// eventsChannelBuffer is how many events a session hands a consumer before
	// the delivery goroutine waits for it to catch up.
	eventsChannelBuffer = 64
)

// eventQueue is the bounded FIFO between the goroutine reading the terminal and
// the goroutine feeding a session's events channel.
//
// The reader never waits for the consumer: it pushes without blocking, and when
// the queue is full the event is dropped and its output bytes are counted. The
// next event the pump takes reports those bytes (see eventQueue.take), so a lost
// gap is always visible to the consumer instead of looking like silence. The
// exit event is exempt from the bound and is never dropped.
type eventQueue struct {
	mu      sync.Mutex
	items   []Event
	bytes   int
	dropped int64
	sealed  bool
	ready   chan struct{}
}

func newEventQueue() *eventQueue {
	return &eventQueue{ready: make(chan struct{}, 1)}
}

// push appends ev, or drops it when the queue is full. It reports whether the
// event was queued. An EventExit is always queued.
func (q *eventQueue) push(ev Event) bool {
	q.mu.Lock()
	full := len(q.items) >= maxQueuedEvents || q.bytes+len(ev.Data) > maxQueuedOutputBytes
	if ev.Kind != EventExit && full {
		q.dropped += int64(len(ev.Data))
		q.mu.Unlock()
		q.signal()
		return false
	}
	q.items = append(q.items, ev)
	q.bytes += len(ev.Data)
	q.mu.Unlock()
	q.signal()
	return true
}

// take removes the next queued event. dropped is the number of output bytes
// discarded since the previous take, and reset by it. ok reports whether an
// event was removed, and sealed reports whether the queue is sealed and empty,
// so nothing more will ever arrive. Both come from the same lock: an event
// pushed just before the seal can therefore never be missed.
func (q *eventQueue) take() (ev Event, dropped int64, ok, sealed bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	dropped = q.dropped
	q.dropped = 0
	if len(q.items) == 0 {
		return Event{}, dropped, false, q.sealed
	}
	ev = q.items[0]
	q.items = q.items[1:]
	q.bytes -= len(ev.Data)
	if q.bytes < 0 {
		q.bytes = 0
	}
	return ev, dropped, true, false
}

// seal marks the queue as complete: once it drains, no further event arrives.
func (q *eventQueue) seal() {
	q.mu.Lock()
	q.sealed = true
	q.mu.Unlock()
	q.signal()
}

// discard empties the queue and seals it. It returns the output bytes that were
// lost by giving up on delivery: both the bytes still queued and the bytes
// dropped earlier and not yet reported.
func (q *eventQueue) discard() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	var lost int64
	for _, ev := range q.items {
		lost += int64(len(ev.Data))
	}
	q.items = nil
	q.bytes = 0
	lost += q.dropped
	q.dropped = 0
	q.sealed = true
	return lost
}

// signal wakes the pump without ever blocking the pusher.
func (q *eventQueue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}
