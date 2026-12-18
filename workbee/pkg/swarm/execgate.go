package swarm

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ExecGate bounds how many heavy commands may run at the same time.
//
// A bee that needs to run a heavy command acquires a permit first. The permit
// queue wait is reported by Acquire and counted in the gate snapshot, so a
// saturated broker shows up as a rising ExecGateSnapshot.QueueWaitMs instead of
// a silent slowdown.
//
// ExecGate is safe for concurrent use by any number of goroutines.
type ExecGate struct {
	slots    chan struct{}
	capacity int

	mu           sync.Mutex
	inUse        int
	peak         int
	queued       int
	acquires     int64
	queueWait    time.Duration
	maxQueueWait time.Duration
}

// NewExecGate builds a gate that admits at most capacity commands at once.
func NewExecGate(capacity int) *ExecGate {
	if capacity <= 0 {
		capacity = MaxHeavyExec
	}
	return &ExecGate{slots: make(chan struct{}, capacity), capacity: capacity}
}

// Capacity reports how many heavy commands may run at once.
func (g *ExecGate) Capacity() int { return g.capacity }

// ExecPermit is one acquired heavy exec slot. Release is idempotent.
type ExecPermit struct {
	gate *ExecGate
	once sync.Once
}

// Release returns the permit to the gate. Calling it twice is a no-op.
func (p *ExecPermit) Release() {
	if p == nil || p.gate == nil {
		return
	}
	p.once.Do(func() {
		g := p.gate
		g.mu.Lock()
		if g.inUse > 0 {
			g.inUse--
		}
		g.mu.Unlock()
		<-g.slots
	})
}

// Acquire takes one heavy exec permit. It returns the permit and how long the
// call waited for it. When ctx is done while waiting, no permit is held and the
// error wraps ErrExecQueue.
func (g *ExecGate) Acquire(ctx context.Context) (*ExecPermit, time.Duration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrExecQueue, err)
	}
	started := time.Now()

	select {
	case g.slots <- struct{}{}:
		waited := time.Since(started)
		g.recordAcquire(waited)
		return &ExecPermit{gate: g}, waited, nil
	default:
	}

	g.mu.Lock()
	g.queued++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		if g.queued > 0 {
			g.queued--
		}
		g.mu.Unlock()
	}()

	select {
	case g.slots <- struct{}{}:
		waited := time.Since(started)
		g.recordAcquire(waited)
		return &ExecPermit{gate: g}, waited, nil
	case <-ctx.Done():
		return nil, time.Since(started), fmt.Errorf("%w: %v", ErrExecQueue, ctx.Err())
	}
}

// recordAcquire updates the counters once a permit is held.
func (g *ExecGate) recordAcquire(waited time.Duration) {
	g.mu.Lock()
	g.inUse++
	g.acquires++
	if g.inUse > g.peak {
		g.peak = g.inUse
	}
	if waited < 0 {
		waited = 0
	}
	g.queueWait += waited
	if waited > g.maxQueueWait {
		g.maxQueueWait = waited
	}
	g.mu.Unlock()
}

// ExecGateSnapshot is a point in time view of one gate.
type ExecGateSnapshot struct {
	Capacity       int     `json:"capacity"`
	InUse          int     `json:"inUse"`
	Peak           int     `json:"peak"`
	Queued         int     `json:"queued"`
	Acquires       int64   `json:"acquires"`
	QueueWaitMs    int64   `json:"queueWaitMs"`
	MaxQueueWaitMs int64   `json:"maxQueueWaitMs"`
	Utilization    float64 `json:"utilization"`
}

// Snapshot reports the current gate counters.
func (g *ExecGate) Snapshot() ExecGateSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	utilization := 0.0
	if g.capacity > 0 {
		utilization = float64(g.inUse) / float64(g.capacity)
	}
	return ExecGateSnapshot{
		Capacity:       g.capacity,
		InUse:          g.inUse,
		Peak:           g.peak,
		Queued:         g.queued,
		Acquires:       g.acquires,
		QueueWaitMs:    g.queueWait.Milliseconds(),
		MaxQueueWaitMs: g.maxQueueWait.Milliseconds(),
		Utilization:    utilization,
	}
}
