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
type QuotaBucket struct {
	name   string
	scope  QuotaScope
	limits QuotaLimits
	now    func() time.Time

	mu       sync.Mutex
	tokens   int64
	costUSD  float64
	duration time.Duration
	active   map[string]time.Time
	exceeded QuotaDimension
}

// NewQuotaBucket builds a bucket named name. A nil clock selects time.Now.
func NewQuotaBucket(name string, scope QuotaScope, limits QuotaLimits, now func() time.Time) *QuotaBucket {
	if now == nil {
		now = time.Now
	}
	return &QuotaBucket{
		name:   name,
		scope:  scope,
		limits: limits,
		now:    now,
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
	if _, exists := b.active[id]; exists {
		return
	}
	b.active[id] = b.now()
}

// End retires the in-flight execution started by Begin and charges its measured
// duration. A negative duration charges nothing.
func (b *QuotaBucket) End(id string, measured time.Duration) {
	if id == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.active, id)
	if measured > 0 {
		b.duration += measured
	}
}

// Charge adds the finished tokens and the estimated cost of a completed run.
func (b *QuotaBucket) Charge(tokens int64, costUSD float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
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
	usage := b.usageLocked(pending, b.now())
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
	return b.usageLocked(QuotaUsage{}, b.now())
}

// Exceeded reports the dimension that tripped the bucket, if one did.
func (b *QuotaBucket) Exceeded() (QuotaDimension, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exceeded, b.exceeded != QuotaDimensionNone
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
