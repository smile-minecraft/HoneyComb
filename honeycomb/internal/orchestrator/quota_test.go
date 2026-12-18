package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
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
