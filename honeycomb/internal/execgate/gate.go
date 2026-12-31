// Package execgate bounds how many heavy commands may run at the same time
// across every agent and worker of one daemon.
//
// A compile, a test suite or a server side verification run takes a slot from
// the gate before it starts. The gate admits at most limit jobs at once, it can
// be retuned at runtime with SetLimit, and it reports a point in time snapshot
// of its capacity, occupancy, peak, queue depth and accumulated queue wait, so
// a saturated host shows up as a rising QueueWaitMs instead of a silent
// slowdown.
//
// A host may install a memory probe with SetMemoryCheck. While the probe
// reports a memory low-water state the gate keeps exactly one baseline slot
// open: the first heavy job still runs, and every additional concurrent job
// waits until the pressure clears. The baseline slot is what keeps a single
// verification from deadlocking on a host that is already short of memory.
//
// Gate is safe for concurrent use by any number of goroutines. A nil *Gate is
// usable and admits every caller immediately.
package execgate

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// DefaultLimit is the capacity New and SetLimit fall back to when they are
// handed a non-positive limit.
const DefaultLimit = 2

// baselineSlots is how many slots stay open while the host is below its memory
// low-water mark. One baseline slot is what keeps a single heavy job running
// instead of stalling behind the throttle.
const baselineSlots = 1

// ErrCanceled is wrapped by every Acquire that gives up because its context was
// done before a slot became free. The caller holds no slot when it is returned.
var ErrCanceled = errors.New("execgate: acquire canceled")

// MemoryCheck reports whether the host is in a memory low-water state. A true
// answer means only the baseline slot stays open.
type MemoryCheck func() bool

// Gate is the daemon wide heavy execution gate. The zero value is usable and
// behaves like a gate built by New with DefaultLimit.
type Gate struct {
	mu sync.Mutex

	limit     int
	inUse     int
	peak      int
	queued    int
	acquires  int64
	queueWait time.Duration
	maxWait   time.Duration
	throttled int64

	memoryCheck MemoryCheck

	// Tickets give the waiters one arrival order: serving is the lowest ticket
	// that has neither been admitted nor abandoned, so a waiter is admitted
	// only once it reaches the head of the queue. abandoned records the
	// tickets whose caller stopped waiting, which skipAbandonedLocked consumes.
	nextTicket uint64
	serving    uint64
	abandoned  map[uint64]struct{}

	// waiters is closed and replaced on every state change, which wakes each
	// waiter so it can re-check admission.
	waiters chan struct{}
}

// New builds a gate that admits at most limit heavy jobs at once. A
// non-positive limit falls back to DefaultLimit.
//
// The gate it builds is also published as Process: a machine runs one daemon
// and that daemon builds one gate at boot, so every component of the process
// that is handed no gate of its own queues behind this one.
func New(limit int) *Gate {
	gate := &Gate{
		limit:     normalizeLimit(limit),
		abandoned: make(map[uint64]struct{}),
		waiters:   make(chan struct{}),
	}
	PublishProcess(gate)
	return gate
}

// Snapshot is a point in time view of one gate.
type Snapshot struct {
	// Capacity is how many heavy jobs the gate admits at once.
	Capacity int `json:"capacity"`
	// InUse is how many heavy jobs hold a slot right now.
	InUse int `json:"inUse"`
	// Peak is the highest InUse ever observed.
	Peak int `json:"peak"`
	// Queued is how many callers wait for a slot right now.
	Queued int `json:"queued"`
	// Acquires counts the slots handed out so far.
	Acquires int64 `json:"acquires"`
	// QueueWaitMs is the total time callers spent waiting for a slot.
	QueueWaitMs int64 `json:"queueWaitMs"`
	// MaxQueueWaitMs is the longest single wait for a slot.
	MaxQueueWaitMs int64 `json:"maxQueueWaitMs"`
	// MemoryThrottled counts the acquisitions the memory guard held back.
	MemoryThrottled int64 `json:"memoryThrottled"`
	// MemoryLow reports whether the memory probe reads low right now.
	MemoryLow bool `json:"memoryLow"`
}

// Limit reports the capacity the gate currently admits.
func (g *Gate) Limit() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.capacityLocked()
}

// SetLimit retunes the capacity of the gate at runtime. A non-positive limit
// falls back to DefaultLimit. Raising the limit wakes the waiting callers so
// the freed capacity is used at once; lowering it never cancels a job that
// already holds a slot, those callers simply finish before new ones enter.
func (g *Gate) SetLimit(limit int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.limit = normalizeLimit(limit)
	g.broadcastLocked()
	g.mu.Unlock()
}

// SetMemoryCheck installs the memory probe that guards admission. A nil check
// disables the guard. Installing or clearing one wakes the waiting callers so
// they re-check admission immediately.
func (g *Gate) SetMemoryCheck(check MemoryCheck) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.memoryCheck = check
	g.broadcastLocked()
	g.mu.Unlock()
}

// Acquire takes one heavy execution slot and returns the function that gives it
// back. The release function is idempotent and safe to call from any goroutine.
//
// The label names the job for whoever reads a stuck goroutine dump; it never
// changes admission. When the context is done while the caller waits, Acquire
// returns no slot and an error wrapping ErrCanceled.
//
// A nil gate admits every caller immediately and returns a no-op release.
func (g *Gate) Acquire(ctx context.Context, label string) (func(), error) {
	if g == nil {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCanceled, labelName(label), err)
	}

	g.mu.Lock()
	ticket := g.nextTicket
	g.nextTicket++
	g.mu.Unlock()

	started := time.Now()
	queued := false
	throttled := false
	for {
		low := g.memoryLow()

		g.mu.Lock()
		if ticket == g.serving && g.admitLocked(low) {
			waited := time.Since(started)
			if waited < 0 {
				waited = 0
			}
			if queued {
				queued = false
				if g.queued > 0 {
					g.queued--
				}
			}
			g.inUse++
			g.acquires++
			if g.inUse > g.peak {
				g.peak = g.inUse
			}
			g.queueWait += waited
			if waited > g.maxWait {
				g.maxWait = waited
			}
			// The head of the queue has been served: hand the queue on so the
			// next caller can check admission as well.
			g.serving++
			g.skipAbandonedLocked()
			g.broadcastLocked()
			g.mu.Unlock()
			return g.releaseFunc(), nil
		}
		if low && ticket == g.serving && !throttled {
			// The memory guard is what keeps the job at the head of the queue
			// waiting, so the snapshot reports the pressure it caused.
			g.throttled++
			throttled = true
		}
		if !queued {
			queued = true
			g.queued++
		}
		wait := g.waiters
		if wait == nil {
			wait = make(chan struct{})
			g.waiters = wait
		}
		g.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			g.abandon(ticket, queued)
			return nil, fmt.Errorf("%w: %s: %v", ErrCanceled, labelName(label), ctx.Err())
		}
	}
}

// Snapshot reports the current counters of the gate. A nil gate reports a zero
// snapshot.
func (g *Gate) Snapshot() Snapshot {
	if g == nil {
		return Snapshot{}
	}
	low := g.memoryLow()
	g.mu.Lock()
	defer g.mu.Unlock()
	return Snapshot{
		Capacity:        g.capacityLocked(),
		InUse:           g.inUse,
		Peak:            g.peak,
		Queued:          g.queued,
		Acquires:        g.acquires,
		QueueWaitMs:     g.queueWait.Milliseconds(),
		MaxQueueWaitMs:  g.maxWait.Milliseconds(),
		MemoryThrottled: g.throttled,
		MemoryLow:       low,
	}
}

// --- internals -------------------------------------------------------------

// releaseFunc builds the idempotent release of one admission.
func (g *Gate) releaseFunc() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			if g.inUse > 0 {
				g.inUse--
			}
			g.broadcastLocked()
			g.mu.Unlock()
		})
	}
}

// abandon records that one caller stopped waiting for its ticket.
func (g *Gate) abandon(ticket uint64, queued bool) {
	g.mu.Lock()
	if queued && g.queued > 0 {
		g.queued--
	}
	if g.abandoned == nil {
		g.abandoned = make(map[uint64]struct{})
	}
	g.abandoned[ticket] = struct{}{}
	g.skipAbandonedLocked()
	g.broadcastLocked()
	g.mu.Unlock()
}

// admitLocked reports whether a caller at the head of the queue may take a slot
// right now.
func (g *Gate) admitLocked(low bool) bool {
	if low && g.inUse >= baselineSlots {
		return false
	}
	return g.inUse < g.capacityLocked()
}

// memoryLow runs the installed memory probe outside the lock, so a host probe
// that reads the operating system never stalls the gate.
func (g *Gate) memoryLow() bool {
	g.mu.Lock()
	check := g.memoryCheck
	g.mu.Unlock()
	if check == nil {
		return false
	}
	return check()
}

// capacityLocked reports the effective capacity. A zero value gate never went
// through New, so it falls back to the default.
func (g *Gate) capacityLocked() int {
	if g.limit <= 0 {
		return DefaultLimit
	}
	return g.limit
}

// skipAbandonedLocked advances the queue head past the tickets whose caller
// stopped waiting.
func (g *Gate) skipAbandonedLocked() {
	for {
		if _, ok := g.abandoned[g.serving]; !ok {
			return
		}
		delete(g.abandoned, g.serving)
		g.serving++
	}
}

// broadcastLocked wakes every waiter by replacing the channel they wait on. The
// caller must hold the gate mutex.
func (g *Gate) broadcastLocked() {
	if g.waiters != nil {
		close(g.waiters)
	}
	g.waiters = make(chan struct{})
}

// normalizeLimit maps a non-positive limit onto the default capacity.
func normalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	return limit
}

// labelName keeps the error readable when the caller passes no label.
func labelName(label string) string {
	if label == "" {
		return "job"
	}
	return label
}
