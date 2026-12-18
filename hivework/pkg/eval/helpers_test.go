package eval

import (
	"math"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// runSpec describes one evaluation record in a compact form so that a test only
// spells out the run characteristics it cares about.
type runSpec struct {
	runID string
	role  string
	model string
	tags  []string
	risk  string

	verdict         string
	attempts        int
	verifiedGreen   bool
	scopeViolations int
	bypasses        int
	stalled         bool

	steps           int64
	maxSteps        int64
	durationMs      int64
	inputTokens     int64
	cacheReadTokens int64
	costUSD         float64
	prefixDrift     int64
	loopBreaker     int64
	oomKills        int64
	timeouts        int64
	policyDenies    int64
	preflight       int64
	codemodeSearch  int64
	codemodeExec    int64
	codemodeHost    int64
}

// baseline returns a healthy worker run: it passed on its first submission
// with green verification, reused a warm prompt cache, leaned on CodeMode
// instead of the host shell and triggered no incident counter at all.
func baseline(runID, role, model string) runSpec {
	return runSpec{
		runID:           runID,
		role:            role,
		model:           model,
		verdict:         VerdictApprove,
		attempts:        1,
		verifiedGreen:   true,
		steps:           10,
		maxSteps:        50,
		durationMs:      60_000,
		inputTokens:     1000,
		cacheReadTokens: 9000,
		costUSD:         0.10,
		codemodeSearch:  2,
		codemodeExec:    3,
	}
}

// with applies a mutation to the spec and returns it, which keeps test tables
// readable.
func (s runSpec) with(mutate func(*runSpec)) runSpec {
	if mutate != nil {
		mutate(&s)
	}
	return s
}

// record converts the spec into an evaluation record with fixed timestamps, so
// that the records of one test never differ only by when they were built.
func (s runSpec) record() Record {
	started := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	return Record{
		RunID: s.runID,
		Tags:  s.tags,
		Risk:  s.risk,
		Telemetry: protocol.RunTelemetry{
			RunID:               s.runID,
			SessionID:           "session-alpha",
			ProjectID:           "project-alpha",
			WorkID:              "work-alpha",
			Model:               s.model,
			Role:                s.role,
			StartedAt:           started,
			DurationMs:          s.durationMs,
			Steps:               s.steps,
			MaxSteps:            s.maxSteps,
			InputTokens:         s.inputTokens,
			CacheReadTokens:     s.cacheReadTokens,
			EstimatedCostUSD:    s.costUSD,
			PrefixDriftCount:    s.prefixDrift,
			LoopBreakerTrips:    s.loopBreaker,
			SandboxOOMKills:     s.oomKills,
			SandboxTimeouts:     s.timeouts,
			PolicyDenies:        s.policyDenies,
			PreflightRejects:    s.preflight,
			CodemodeSearchCalls: s.codemodeSearch,
			CodemodeExecCalls:   s.codemodeExec,
			CodemodeHostCalls:   s.codemodeHost,
			IngestedAt:          started.Add(time.Minute),
		},
		Outcome: Outcome{
			Attempts:        s.attempts,
			Verdict:         s.verdict,
			VerifiedGreen:   s.verifiedGreen,
			ScopeViolations: s.scopeViolations,
			Bypasses:        s.bypasses,
			Stalled:         s.stalled,
		},
	}
}

// recordsOf builds the evaluation records of the given specs.
func recordsOf(specs ...runSpec) []Record {
	out := make([]Record, 0, len(specs))
	for _, spec := range specs {
		out = append(out, spec.record())
	}
	return out
}

// assertNear fails when got differs from want by more than tol.
func assertNear(t *testing.T, label string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %g, want %g (tolerance %g)", label, got, want, tol)
	}
}

// assertFinite fails when v is not a finite number.
func assertFinite(t *testing.T, label string, v float64) {
	t.Helper()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		t.Fatalf("%s = %g, want a finite number", label, v)
	}
}
