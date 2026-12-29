package orchestrator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestQuotaBucketTripsOnEachDimension pins the three limits of one bucket against
// an injected clock: tokens, estimated cost and execution time.
func TestQuotaBucketTripsOnEachDimension(t *testing.T) {
	cases := []struct {
		name      string
		limits    QuotaLimits
		pending   QuotaUsage
		advance   time.Duration
		want      QuotaDimension
		wantUnder QuotaUsage
	}{
		{
			name:      "tokens",
			limits:    QuotaLimits{MaxTokens: 100},
			pending:   QuotaUsage{Tokens: 101},
			want:      QuotaDimensionTokens,
			wantUnder: QuotaUsage{Tokens: 100},
		},
		{
			name:      "cost",
			limits:    QuotaLimits{MaxCostUSD: 2.5},
			pending:   QuotaUsage{CostUSD: 2.51},
			want:      QuotaDimensionCost,
			wantUnder: QuotaUsage{CostUSD: 2.5},
		},
		{
			name:      "duration",
			limits:    QuotaLimits{MaxDuration: time.Minute},
			advance:   61 * time.Second,
			want:      QuotaDimensionDuration,
			wantUnder: QuotaUsage{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newTestClock()
			bucket := NewQuotaBucket("task:run-1", QuotaScopeTask, tc.limits, clock.Now)

			if _, dimension, over := bucket.Observe(tc.wantUnder); over {
				t.Fatalf("Observe() tripped on %q while the usage was still inside the limit", dimension)
			}
			if _, over := bucket.Exceeded(); over {
				t.Fatal("Exceeded() reported a tripped bucket inside its limits")
			}

			bucket.Begin("run-1")
			clock.Advance(tc.advance)
			usage, dimension, over := bucket.Observe(tc.pending)
			if !over {
				t.Fatalf("Observe() reported no trip, want %q", tc.want)
			}
			if dimension != tc.want {
				t.Errorf("dimension = %q, want %q", dimension, tc.want)
			}
			if tc.advance > 0 && usage.Duration != tc.advance {
				t.Errorf("usage.Duration = %s, want the %s the clock advanced", usage.Duration, tc.advance)
			}
			stored, ok := bucket.Exceeded()
			if !ok || stored != tc.want {
				t.Errorf("Exceeded() = %q/%v, want the recorded %q", stored, ok, tc.want)
			}
		})
	}
}

// TestQuotaBucketAccumulatesAcrossRuns pins that a bucket adds up the finished
// runs of its scope: the second run trips the limit the first one stayed under.
func TestQuotaBucketAccumulatesAcrossRuns(t *testing.T) {
	clock := newTestClock()
	bucket := NewQuotaBucket("proj-1", QuotaScopeProject, QuotaLimits{MaxTokens: 1000, MaxCostUSD: 1}, clock.Now)

	bucket.Begin("run-1")
	clock.Advance(30 * time.Second)
	bucket.End("run-1", 30*time.Second)
	bucket.Charge(600, 0.6)

	usage, dimension, over := bucket.Observe(QuotaUsage{})
	if over {
		t.Fatalf("Observe() tripped on %q after one run, want the bucket inside its limits", dimension)
	}
	if usage.Tokens != 600 || usage.CostUSD != 0.6 || usage.Duration != 30*time.Second {
		t.Errorf("usage = %+v, want the finished run charged", usage)
	}

	bucket.Begin("run-2")
	clock.Advance(10 * time.Second)
	bucket.End("run-2", 10*time.Second)
	bucket.Charge(401, 0)

	usage, dimension, over = bucket.Observe(QuotaUsage{})
	if !over || dimension != QuotaDimensionTokens {
		t.Fatalf("Observe() = %q/%v, want the accumulated tokens to trip the bucket", dimension, over)
	}
	if usage.Tokens != 1001 || usage.Duration != 40*time.Second {
		t.Errorf("usage = %+v, want both runs charged", usage)
	}

	// A bucket with no limits bounds nothing.
	unlimited := NewQuotaBucket("workspace", QuotaScopeWorkspace, QuotaLimits{}, clock.Now)
	unlimited.Charge(1_000_000, 500)
	if _, dimension, over := unlimited.Observe(QuotaUsage{Tokens: 1_000_000}); over {
		t.Errorf("an unlimited bucket tripped on %q", dimension)
	}
}

// TestTaskQuotaCancelsTheRunAndKeepsItsWorktree pins the budget circuit breaker:
// a run that passes its task limit is canceled at once, its worktree stays on
// disk for the lead to inspect, and the decision is escalated.
func TestTaskQuotaCancelsTheRunAndKeepsItsWorktree(t *testing.T) {
	env := newTestEnv(t, func(c *Config) {
		c.TaskQuota = QuotaLimits{MaxTokens: 100}
	})
	ctx := testContext(t)
	env.readyWork("work-1")
	worktree := filepath.Join(env.worktree, "proj-1", "work-1")
	marker := filepath.Join(worktree, "partial-change.txt")
	if err := os.MkdirAll(worktree, 0o750); err != nil {
		t.Fatalf("MkdirAll() = %v", err)
	}
	if err := os.WriteFile(marker, []byte("work in progress"), 0o600); err != nil {
		t.Fatalf("WriteFile() = %v", err)
	}

	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	run := env.launcher.awaitRun(t, 0)
	run.setProgress(SubagentProgress{InputTokens: 80, OutputTokens: 40})

	waitFor(t, testTimeout, func() bool {
		canceled, _ := run.wasCanceled()
		return canceled
	})

	status := env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonQuotaExceeded
	})
	if status.Escalated != 1 {
		t.Errorf("Escalated = %d, want 1", status.Escalated)
	}
	if runs := env.launcher.runCount(); runs != 1 {
		t.Errorf("launched %d runs, want no reviewer for a canceled run", runs)
	}

	alerts := env.sup.AlertsByKind(EventQuotaExceeded)
	if len(alerts) != 1 {
		t.Fatalf("quota alerts = %d, want 1", len(alerts))
	}
	alert := alerts[0]
	if alert.Severity != SeverityCritical {
		t.Errorf("Severity = %q, want %q", alert.Severity, SeverityCritical)
	}
	if got, ok := alert.Detail["scope"].(string); !ok || got != string(QuotaScopeTask) {
		t.Errorf("Detail[scope] = %v, want %q", alert.Detail["scope"], QuotaScopeTask)
	}
	if got, ok := alert.Detail["dimension"].(string); !ok || got != string(QuotaDimensionTokens) {
		t.Errorf("Detail[dimension] = %v, want %q", alert.Detail["dimension"], QuotaDimensionTokens)
	}
	if got, ok := alert.Detail["worktreePath"].(string); !ok || got != worktree {
		t.Errorf("Detail[worktreePath] = %v, want %q", alert.Detail["worktreePath"], worktree)
	}

	escalations := env.sup.AlertsByKind(EventLeadEscalated)
	if len(escalations) != 1 {
		t.Fatalf("escalation alerts = %d, want 1", len(escalations))
	}
	if !strings.Contains(escalations[0].Message, "quota bucket canceled the worker run of work-1") {
		t.Errorf("Message = %q, want the canceled run named", escalations[0].Message)
	}
	if !strings.Contains(escalations[0].Message, worktree) {
		t.Errorf("Message = %q, want the kept worktree %q", escalations[0].Message, worktree)
	}

	// The evidence of the canceled run is still on disk.
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read the worktree marker after the cancel: %v", err)
	}
	if string(data) != "work in progress" {
		t.Errorf("worktree marker = %q, want the partial change left in place", data)
	}
}

// TestProjectQuotaTripsOnTheProjectBucket pins that the project bucket bounds the
// runs of one project: a run that exceeds the project cost limit of its own
// project is canceled and the bucket reports the tripped dimension.
func TestProjectQuotaTripsOnTheProjectBucket(t *testing.T) {
	env := newTestEnv(t, func(c *Config) {
		c.ProjectQuota = QuotaLimits{MaxCostUSD: 1}
	})
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	run := env.launcher.awaitRun(t, 0)
	run.setProgress(SubagentProgress{CostUSD: 1.5})

	waitFor(t, testTimeout, func() bool {
		canceled, _ := run.wasCanceled()
		return canceled
	})
	env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonQuotaExceeded
	})

	dimension, ok := env.sup.ProjectQuota("proj-1").Exceeded()
	if !ok || dimension != QuotaDimensionCost {
		t.Errorf("project bucket = %q/%v, want the cost dimension recorded", dimension, ok)
	}
	if _, ok := env.sup.WorkspaceQuota().Exceeded(); ok {
		t.Error("the workspace bucket tripped on a project limit, want the limits kept apart")
	}

	alerts := env.sup.AlertsByKind(EventQuotaExceeded)
	if len(alerts) != 1 {
		t.Fatalf("quota alerts = %d, want 1", len(alerts))
	}
	if got, ok := alerts[0].Detail["scope"].(string); !ok || got != string(QuotaScopeProject) {
		t.Errorf("Detail[scope] = %v, want %q", alerts[0].Detail["scope"], QuotaScopeProject)
	}
	if got, ok := alerts[0].Detail["dimension"].(string); !ok || got != string(QuotaDimensionCost) {
		t.Errorf("Detail[dimension] = %v, want %q", alerts[0].Detail["dimension"], QuotaDimensionCost)
	}
}

// TestWorkspaceQuotaTripsOnElapsedTime pins the whole-workspace limit against the
// injected clock: a run that keeps running past the workspace time limit is
// canceled while it is still executing.
func TestWorkspaceQuotaTripsOnElapsedTime(t *testing.T) {
	env := newTestEnv(t, func(c *Config) {
		c.WorkspaceQuota = QuotaLimits{MaxDuration: 60 * time.Second}
	})
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	run := env.launcher.awaitRun(t, 0)

	waitFor(t, testTimeout, func() bool {
		env.clock.Advance(30 * time.Second)
		canceled, _ := run.wasCanceled()
		return canceled
	})
	env.awaitLead(ctx, lead, func(s LeadStatus) bool {
		return s.Paused["work-1"] == ReasonQuotaExceeded
	})

	dimension, ok := env.sup.WorkspaceQuota().Exceeded()
	if !ok || dimension != QuotaDimensionDuration {
		t.Errorf("workspace bucket = %q/%v, want the duration dimension recorded", dimension, ok)
	}
	alerts := env.sup.AlertsByKind(EventQuotaExceeded)
	if len(alerts) != 1 {
		t.Fatalf("quota alerts = %d, want 1", len(alerts))
	}
	if got, ok := alerts[0].Detail["scope"].(string); !ok || got != string(QuotaScopeWorkspace) {
		t.Errorf("Detail[scope] = %v, want %q", alerts[0].Detail["scope"], QuotaScopeWorkspace)
	}
	if got, ok := alerts[0].Detail["dimension"].(string); !ok || got != string(QuotaDimensionDuration) {
		t.Errorf("Detail[dimension] = %v, want %q", alerts[0].Detail["dimension"], QuotaDimensionDuration)
	}
}

// TestQuotaBucketDailyWindowRollsOver pins the optional window of a bucket: a
// bucket that carries a one-day period bounds its counters to that day, so the
// daily token budget starts over on the next day and the sticky exceeded state of
// the previous day is cleared with it.
func TestQuotaBucketDailyWindowRollsOver(t *testing.T) {
	clock := newTestClock()
	bucket := NewPeriodicQuotaBucket("workspace", QuotaScopeWorkspace, QuotaLimits{MaxTokens: 1000}, 24*time.Hour, clock.Now)

	openedAt := clock.Now()
	if got := bucket.WindowStart(); !got.Equal(openedAt) {
		t.Fatalf("WindowStart() = %s, want the first use %s to open the window", got, openedAt)
	}

	bucket.Charge(900, 0)
	usage, dimension, over := bucket.Observe(QuotaUsage{})
	if over {
		t.Fatalf("Observe() tripped on %q while the day was inside its budget", dimension)
	}
	if usage.Tokens != 900 {
		t.Fatalf("usage.Tokens = %d, want the charged 900", usage.Tokens)
	}

	// The next charge passes the daily budget of the first day.
	bucket.Charge(200, 0)
	if _, dimension, over := bucket.Observe(QuotaUsage{}); !over || dimension != QuotaDimensionTokens {
		t.Fatalf("Observe() = %q/%v, want the day to trip on its tokens", dimension, over)
	}
	if _, ok := bucket.Exceeded(); !ok {
		t.Fatal("Exceeded() reported a bucket that passed its daily budget as inside its limits")
	}

	// The next day starts with an empty budget and without the sticky trip.
	clock.Advance(24 * time.Hour)
	if usage := bucket.Usage(); usage.Tokens != 0 || usage.CostUSD != 0 || usage.Duration != 0 {
		t.Errorf("Usage() = %+v on the next day, want the counters of the previous day gone", usage)
	}
	if dimension, ok := bucket.Exceeded(); ok {
		t.Errorf("Exceeded() = %q/%v on the next day, want the sticky trip cleared", dimension, ok)
	}
	if got := bucket.WindowStart(); !got.Equal(openedAt.Add(24 * time.Hour)) {
		t.Errorf("WindowStart() = %s, want the window aligned to the day boundary %s", got, openedAt.Add(24*time.Hour))
	}

	// A run of the new day that stays inside the budget is not canceled.
	if _, dimension, over := bucket.Observe(QuotaUsage{Tokens: 400}); over {
		t.Errorf("Observe() tripped on %q, want the new day to start over", dimension)
	}
}

// TestQuotaBucketWindowRecoversAfterTrip pins that a bucket which tripped stays
// tripped for the rest of its window and recovers on its own once the window
// rolls, without an explicit reset from the caller.
func TestQuotaBucketWindowRecoversAfterTrip(t *testing.T) {
	clock := newTestClock()
	bucket := NewPeriodicQuotaBucket("project:proj-1", QuotaScopeProject, QuotaLimits{MaxCostUSD: 5}, 24*time.Hour, clock.Now)

	if _, dimension, over := bucket.Observe(QuotaUsage{CostUSD: 6}); !over || dimension != QuotaDimensionCost {
		t.Fatalf("Observe() = %q/%v, want the day to trip on its cost", dimension, over)
	}
	clock.Advance(12 * time.Hour)
	if dimension, ok := bucket.Exceeded(); !ok || dimension != QuotaDimensionCost {
		t.Errorf("Exceeded() = %q/%v inside the tripped day, want the trip kept for the rest of the window", dimension, ok)
	}

	clock.Advance(12 * time.Hour)
	if _, dimension, over := bucket.Observe(QuotaUsage{CostUSD: 1}); over {
		t.Errorf("Observe() tripped on %q, want the rolled window to be inside its limit", dimension)
	}
	if dimension, ok := bucket.Exceeded(); ok {
		t.Errorf("Exceeded() = %q/%v after the roll, want the sticky trip cleared", dimension, ok)
	}
}

// TestQuotaBucketResetStartsTheWindowOver pins the explicit reset: it zeroes the
// counters and the sticky trip and opens the next window at the current instant,
// so a caller can clear a bucket without waiting for the window to roll.
func TestQuotaBucketResetStartsTheWindowOver(t *testing.T) {
	clock := newTestClock()
	bucket := NewPeriodicQuotaBucket("task:run-1", QuotaScopeTask, QuotaLimits{MaxTokens: 100}, time.Hour, clock.Now)
	bucket.Begin("run-1")
	bucket.Charge(150, 0.5)
	if _, dimension, over := bucket.Observe(QuotaUsage{}); !over || dimension != QuotaDimensionTokens {
		t.Fatalf("Observe() = %q/%v, want the bucket to trip before the reset", dimension, over)
	}

	clock.Advance(10 * time.Minute)
	bucket.Reset()

	if usage := bucket.Usage(); usage.Tokens != 0 || usage.CostUSD != 0 {
		t.Errorf("Usage() = %+v after Reset(), want the counters zeroed", usage)
	}
	if dimension, ok := bucket.Exceeded(); ok {
		t.Errorf("Exceeded() = %q/%v after Reset(), want the sticky trip cleared", dimension, ok)
	}
	if got := bucket.WindowStart(); !got.Equal(clock.Now()) {
		t.Errorf("WindowStart() = %s after Reset(), want the reset instant %s", got, clock.Now())
	}
	if _, dimension, over := bucket.Observe(QuotaUsage{Tokens: 50}); over {
		t.Errorf("Observe() tripped on %q after Reset(), want the fresh window inside its limit", dimension)
	}
}

// TestQuotaBucketWithoutPeriodKeepsItsCounters pins that a bucket without a
// period ignores the clock: its counters accumulate for its whole life.
func TestQuotaBucketWithoutPeriodKeepsItsCounters(t *testing.T) {
	clock := newTestClock()
	bucket := NewQuotaBucket("workspace", QuotaScopeWorkspace, QuotaLimits{MaxTokens: 1000}, clock.Now)
	bucket.Charge(900, 0)

	clock.Advance(72 * time.Hour)
	if usage := bucket.Usage(); usage.Tokens != 900 {
		t.Errorf("Usage().Tokens = %d after three days, want the charged 900 kept", usage.Tokens)
	}
	bucket.Charge(200, 0)
	if _, dimension, over := bucket.Observe(QuotaUsage{}); !over || dimension != QuotaDimensionTokens {
		t.Errorf("Observe() = %q/%v, want a bucket without a period to trip on its accumulated tokens", dimension, over)
	}
}

// TestQuotaBucketWindowClampsInFlightDuration pins that the elapsed time of a run
// that spans a window boundary is charged to the window it falls in, so the
// duration of a previous day is never counted twice.
func TestQuotaBucketWindowClampsInFlightDuration(t *testing.T) {
	clock := newTestClock()
	bucket := NewPeriodicQuotaBucket("workspace", QuotaScopeWorkspace, QuotaLimits{MaxDuration: 12 * time.Hour}, 24*time.Hour, clock.Now)

	bucket.Begin("run-1")
	clock.Advance(30 * time.Hour)

	if usage := bucket.Usage(); usage.Duration != 6*time.Hour {
		t.Errorf("Usage().Duration = %s, want the 6h of the run that fall in the new day", usage.Duration)
	}

	bucket.End("run-1", 30*time.Hour)
	if usage := bucket.Usage(); usage.Duration != 6*time.Hour {
		t.Errorf("Usage().Duration = %s after End(), want the 6h of the new day charged once", usage.Duration)
	}
	if _, dimension, over := bucket.Observe(QuotaUsage{}); over {
		t.Errorf("Observe() tripped on %q, want 6h inside the 12h daily budget", dimension)
	}
}

// TestPeriodicQuotaBucketIsSafeForConcurrentUse pins that the window roll and the
// counters stay consistent while several runs charge and measure one bucket at
// the same time.
func TestPeriodicQuotaBucketIsSafeForConcurrentUse(t *testing.T) {
	clock := newTestClock()
	bucket := NewPeriodicQuotaBucket("workspace", QuotaScopeWorkspace, QuotaLimits{MaxTokens: 1_000_000}, time.Hour, clock.Now)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("run-%d", i)
			bucket.Begin(id)
			for j := 0; j < 20; j++ {
				clock.Advance(time.Minute)
				bucket.Charge(10, 0.01)
				bucket.Observe(QuotaUsage{Tokens: 5})
				bucket.Usage()
				bucket.Exceeded()
			}
			bucket.End(id, 5*time.Minute)
		}(i)
	}
	wg.Wait()

	if _, dimension, over := bucket.Observe(QuotaUsage{}); over {
		t.Errorf("Observe() tripped on %q, want the charged usage inside the limit", dimension)
	}
}

// TestDefaultQuotaPollIntervalIsCoarse pins that the default poll interval stays
// coarse enough for many parallel runs to share the broker: every measurement of
// an in-flight run is a broker round trip, so a tight default starves the other
// callers of the broker lock, while a default of more than a second would leave
// a run that passed its budget running too long.
func TestDefaultQuotaPollIntervalIsCoarse(t *testing.T) {
	if DefaultQuotaPollInterval < 100*time.Millisecond {
		t.Errorf("DefaultQuotaPollInterval = %s, want a coarse default of at least 100ms", DefaultQuotaPollInterval)
	}
	if DefaultQuotaPollInterval > time.Second {
		t.Errorf("DefaultQuotaPollInterval = %s, want a tripped run stopped within a second", DefaultQuotaPollInterval)
	}
}
