package orchestrator

import (
	"sync"
	"time"
)

// QuotaScope names the breadth of one quota bucket.
type QuotaScope string

const (
	// QuotaScopeTask watches the resources of a single L3 run.
	QuotaScopeTask QuotaScope = "task"
	// QuotaScopeProject watches the resources of one project.
	QuotaScopeProject QuotaScope = "project"
	// QuotaScopeWorkspace watches the resources of the whole workspace.
	QuotaScopeWorkspace QuotaScope = "workspace"
)

// QuotaDimension names the measurement that tripped a bucket limit.
type QuotaDimension string

const (
	// QuotaDimensionNone reports a bucket that is inside its limits.
	QuotaDimensionNone QuotaDimension = ""
	// QuotaDimensionTokens reports the token limit.
	QuotaDimensionTokens QuotaDimension = "tokens"
	// QuotaDimensionCost reports the estimated cost limit in USD.
	QuotaDimensionCost QuotaDimension = "cost_usd"
	// QuotaDimensionDuration reports the execution time limit.
	QuotaDimensionDuration QuotaDimension = "duration"
)

// QuotaLimits bounds the tokens, the estimated cost in USD and the execution
// time of one bucket. A zero value dimension is unlimited.
type QuotaLimits struct {
	MaxTokens   int64
	MaxCostUSD  float64
	MaxDuration time.Duration
}

// unlimited reports whether the limits bound nothing at all.
func (l QuotaLimits) unlimited() bool {
	return l.MaxTokens <= 0 && l.MaxCostUSD <= 0 && l.MaxDuration <= 0
}

// QuotaUsage is the running total of one bucket.
type QuotaUsage struct {
	Tokens   int64
	CostUSD  float64
	Duration time.Duration
}

// QuotaBucket tracks the tokens, the estimated cost and the execution time of
// one task, one project or the whole workspace against a fixed set of limits.
//
// A bucket is safe for concurrent use because several L3 runs of one project
// charge the project bucket and the workspace bucket at the same time. Execution
// time of a run that is still in flight is measured from the injected clock
// between Begin and End, so a test can fast-forward the clock and observe the
// bucket trip while the run is still executing.
//
// A bucket with a positive Period bounds its counters to a repeating window: the
// first use after a window boundary zeroes the counters and clears the sticky
// exceeded state, so a daily token budget starts over on the next day. Period
// must be set before the bucket is shared; NewPeriodicQuotaBucket builds a
// bucket that is ready to share.
type QuotaBucket struct {
	name   string
	scope  QuotaScope
	limits QuotaLimits
	now    func() time.Time

	// Period is the length of the window the counters belong to. Zero leaves the
	// counters unbounded in time, so they accumulate for the life of the bucket.
	Period time.Duration

	mu          sync.Mutex
	windowStart time.Time
	tokens      int64
	costUSD     float64
	duration    time.Duration
	active      map[string]time.Time
	exceeded    QuotaDimension
}

// NewQuotaBucket builds a bucket named name whose counters are unbounded in
// time. A nil clock selects time.Now.
func NewQuotaBucket(name string, scope QuotaScope, limits QuotaLimits, now func() time.Time) *QuotaBucket {
	return NewPeriodicQuotaBucket(name, scope, limits, 0, now)
}

// NewPeriodicQuotaBucket builds a bucket named name whose counters are bound to
// a repeating window of period, for example a single day for a daily token
// budget. A nil clock selects time.Now; a period of zero or less leaves the
// counters unbounded in time, exactly like NewQuotaBucket.
func NewPeriodicQuotaBucket(name string, scope QuotaScope, limits QuotaLimits, period time.Duration, now func() time.Time) *QuotaBucket {
	if now == nil {
		now = time.Now
	}
	return &QuotaBucket{
		name:   name,
		scope:  scope,
		limits: limits,
		now:    now,
		Period: period,
		active: make(map[string]time.Time),
	}
}

// Name reports the bucket name.
func (b *QuotaBucket) Name() string { return b.name }

// Scope reports the breadth the bucket watches.
func (b *QuotaBucket) Scope() QuotaScope { return b.scope }

// Limits reports the configured limits.
func (b *QuotaBucket) Limits() QuotaLimits { return b.limits }

// Begin records the start of one in-flight execution so its elapsed time counts
// towards the duration limit while it runs. An empty id is ignored.
func (b *QuotaBucket) Begin(id string) {
	if id == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.now()
	b.rollLocked(at)
	if _, exists := b.active[id]; exists {
		return
	}
	b.active[id] = at
}

// End retires the in-flight execution started by Begin and charges its measured
// duration. A negative duration charges nothing.
func (b *QuotaBucket) End(id string, measured time.Duration) {
	if id == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.now()
	b.rollLocked(at)
	started, tracked := b.active[id]
	delete(b.active, id)
	if measured <= 0 {
		return
	}
	// A tracked execution may have started in a previous window: the roll moved
	// its marker to the start of the current one, so only the part of the
	// measurement that falls inside the window is charged.
	if tracked {
		if within := at.Sub(started); within >= 0 && within < measured {
			measured = within
		}
	}
	b.duration += measured
}

// Charge adds the finished tokens and the estimated cost of a completed run.
func (b *QuotaBucket) Charge(tokens int64, costUSD float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollLocked(b.now())
	if tokens > 0 {
		b.tokens += tokens
	}
	if costUSD > 0 {
		b.costUSD += costUSD
	}
}

// Observe folds pending into the usage, records the first dimension that is over
// its limit and reports that dimension. pending carries the measurements of the
// run that is being watched which are not charged yet; its Duration is added on
// top of the elapsed time of every in-flight execution tracked by Begin and End.
func (b *QuotaBucket) Observe(pending QuotaUsage) (QuotaUsage, QuotaDimension, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.now()
	b.rollLocked(at)
	usage := b.usageLocked(pending, at)
	dimension := b.trippedLocked(usage)
	if dimension != QuotaDimensionNone && b.exceeded == QuotaDimensionNone {
		b.exceeded = dimension
	}
	return usage, dimension, dimension != QuotaDimensionNone
}

// Usage reports the current totals including the elapsed time of every in-flight
// execution.
func (b *QuotaBucket) Usage() QuotaUsage {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.now()
	b.rollLocked(at)
	return b.usageLocked(QuotaUsage{}, at)
}

// Exceeded reports the dimension that tripped the bucket, if one did.
func (b *QuotaBucket) Exceeded() (QuotaDimension, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollLocked(b.now())
	return b.exceeded, b.exceeded != QuotaDimensionNone
}

// Reset zeroes the counters and the sticky exceeded state and opens a new
// window at the current time of the injected clock. Executions that are still
// in flight keep their marker, so their elapsed time counts from the reset on.
func (b *QuotaBucket) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.startWindowLocked(b.now())
}

// WindowStart reports the start of the window the counters belong to. It is the
// zero time for a bucket without a period that was never used.
func (b *QuotaBucket) WindowStart() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollLocked(b.now())
	return b.windowStart
}

// rollLocked opens a new window when the injected clock crossed the period of
// the bucket, so the budget of a bucket that carries a period starts over at the
// first use after the boundary. A bucket without a period keeps its counters for
// its whole life.
func (b *QuotaBucket) rollLocked(at time.Time) {
	if b.Period <= 0 {
		return
	}
	if b.windowStart.IsZero() {
		b.windowStart = at
		return
	}
	elapsed := at.Sub(b.windowStart)
	if elapsed < b.Period {
		return
	}
	// The new window keeps the boundaries of the period, so a bucket that is
	// polled rarely rolls on the same instants as one that is polled often.
	b.startWindowLocked(b.windowStart.Add(elapsed / b.Period * b.Period))
}

// startWindowLocked zeroes the counters and the sticky exceeded state and makes
// at the start of the current window. In-flight executions keep their marker but
// count from the start of the window, so the elapsed time of a previous window
// is never charged to the next one.
func (b *QuotaBucket) startWindowLocked(at time.Time) {
	b.windowStart = at
	b.tokens = 0
	b.costUSD = 0
	b.duration = 0
	b.exceeded = QuotaDimensionNone
	for id, started := range b.active {
		if started.Before(at) {
			b.active[id] = at
		}
	}
}

// usageLocked folds the finished counters, the pending measurements and the live
// elapsed time of every in-flight execution into one usage.
func (b *QuotaBucket) usageLocked(pending QuotaUsage, at time.Time) QuotaUsage {
	out := QuotaUsage{
		Tokens:   b.tokens + maxInt64(pending.Tokens, 0),
		CostUSD:  b.costUSD + maxFloat64(pending.CostUSD, 0),
		Duration: b.duration + maxDuration(pending.Duration, 0),
	}
	for _, started := range b.active {
		if elapsed := at.Sub(started); elapsed > 0 {
			out.Duration += elapsed
		}
	}
	return out
}

// trippedLocked reports the first dimension that is over its limit.
func (b *QuotaBucket) trippedLocked(usage QuotaUsage) QuotaDimension {
	if b.limits.MaxTokens > 0 && usage.Tokens > b.limits.MaxTokens {
		return QuotaDimensionTokens
	}
	if b.limits.MaxCostUSD > 0 && usage.CostUSD > b.limits.MaxCostUSD {
		return QuotaDimensionCost
	}
	if b.limits.MaxDuration > 0 && usage.Duration > b.limits.MaxDuration {
		return QuotaDimensionDuration
	}
	return QuotaDimensionNone
}

// maxInt64 returns the larger of a and b.
func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// maxFloat64 returns the larger of a and b.
func maxFloat64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// maxDuration returns the larger of a and b.
func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
