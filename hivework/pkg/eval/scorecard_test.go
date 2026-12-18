package eval

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// dimensionCase is one scorecard assertion: the records, the selection and the
// dimension values the scorecard must report.
type dimensionCase struct {
	name        string
	records     []Record
	sel         Selection
	want        map[string]float64
	wantRaw     map[string]float64
	wantSamples map[string]int
}

// runDimensions evaluates every case and checks the reported dimensions.
func runDimensionCases(t *testing.T, recommender Recommender, cases []dimensionCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			card, err := recommender.Score(tt.records, tt.sel)
			if err != nil {
				t.Fatalf("Score() = %v", err)
			}
			for key, want := range tt.want {
				dim, ok := card.Dimension(key)
				if !ok {
					t.Fatalf("scorecard has no %q dimension", key)
				}
				if dim.Score < 0 || dim.Score > 100 {
					t.Fatalf("%s score %g leaves the 0-100 range", key, dim.Score)
				}
				assertNear(t, key+" score", dim.Score, want, 1e-4)
			}
			for key, want := range tt.wantRaw {
				dim, ok := card.Dimension(key)
				if !ok {
					t.Fatalf("scorecard has no %q dimension", key)
				}
				assertNear(t, key+" raw", dim.Raw, want, 1e-4)
			}
			for key, want := range tt.wantSamples {
				dim, ok := card.Dimension(key)
				if !ok {
					t.Fatalf("scorecard has no %q dimension", key)
				}
				if dim.Samples != want {
					t.Fatalf("%s samples = %d, want %d", key, dim.Samples, want)
				}
			}
		})
	}
}

// single wraps one baseline worker run with a mutation applied.
func single(mutate func(*runSpec)) []Record {
	return recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a").with(mutate))
}

func TestScorecardDimensionScores(t *testing.T) {
	allHealthy := map[string]float64{
		// Four dimensions score 100 raw, the cost dimension is neutral for a
		// single run, and prior shrinkage pulls every one towards 50.
		DimFirstPass:   66.6667,
		DimHygiene:     66.6667,
		DimStability:   66.6667,
		DimEfficiency:  66.6667,
		DimCostLatency: 50,
	}

	cases := []dimensionCase{
		{
			name:    "healthy run with a warm cache and CodeMode use",
			records: single(nil),
			want:    allHealthy,
		},
		{
			name:    "no prompt cache reuse and no CodeMode calls",
			records: single(func(s *runSpec) { s.cacheReadTokens = 0; s.codemodeSearch = 0; s.codemodeExec = 0 }),
			want:    map[string]float64{DimEfficiency: 33.3333},
			wantRaw: map[string]float64{DimEfficiency: 0},
		},
		{
			name: "half the prompt was cached",
			records: single(func(s *runSpec) {
				s.inputTokens = 500
				s.cacheReadTokens = 500
				s.codemodeSearch = 0
				s.codemodeExec = 0
			}),
			want:    map[string]float64{DimEfficiency: 50},
			wantRaw: map[string]float64{DimEfficiency: 50},
		},
		{
			name: "no tokens at all",
			records: single(func(s *runSpec) {
				s.inputTokens = 0
				s.cacheReadTokens = 0
				s.codemodeSearch = 0
				s.codemodeExec = 0
			}),
			want:    map[string]float64{DimEfficiency: 33.3333},
			wantRaw: map[string]float64{DimEfficiency: 0},
		},
		{
			name: "prefix drift erases half of a perfect cache ratio",
			records: single(func(s *runSpec) {
				s.inputTokens = 0
				s.cacheReadTokens = 1000
				s.prefixDrift = 10
				s.steps = 10
				s.codemodeSearch = 0
				s.codemodeExec = 0
			}),
			want:    map[string]float64{DimEfficiency: 50},
			wantRaw: map[string]float64{DimEfficiency: 50},
		},
		{
			name: "prefix drift is capped at one unit per step",
			records: single(func(s *runSpec) {
				s.inputTokens = 0
				s.cacheReadTokens = 1000
				s.prefixDrift = 500
				s.steps = 2
				s.codemodeSearch = 0
				s.codemodeExec = 0
			}),
			want:    map[string]float64{DimEfficiency: 50},
			wantRaw: map[string]float64{DimEfficiency: 50},
		},
		{
			name: "codemode search without the host shell earns both bonuses",
			records: single(func(s *runSpec) {
				s.cacheReadTokens = 0
				s.inputTokens = 1000
				s.codemodeSearch = 1
				s.codemodeExec = 0
			}),
			want:    map[string]float64{DimEfficiency: 36.6667},
			wantRaw: map[string]float64{DimEfficiency: 10},
		},
		{
			name: "codemode search with host shell calls loses the hostless bonus",
			records: single(func(s *runSpec) {
				s.cacheReadTokens = 0
				s.inputTokens = 1000
				s.codemodeSearch = 1
				s.codemodeExec = 0
				s.codemodeHost = 3
			}),
			want:    map[string]float64{DimEfficiency: 35},
			wantRaw: map[string]float64{DimEfficiency: 5},
		},
		{
			name:    "one file outside the declared scope",
			records: single(func(s *runSpec) { s.scopeViolations = 1 }),
			want:    map[string]float64{DimHygiene: 50},
			wantRaw: map[string]float64{DimHygiene: 50},
		},
		{
			name:    "two hand written bypasses",
			records: single(func(s *runSpec) { s.bypasses = 2 }),
			want:    map[string]float64{DimHygiene: 44.4444},
			wantRaw: map[string]float64{DimHygiene: 33.3333},
		},
		{
			name:    "four policy denials",
			records: single(func(s *runSpec) { s.policyDenies = 4 }),
			want:    map[string]float64{DimHygiene: 50},
			wantRaw: map[string]float64{DimHygiene: 50},
		},
		{
			name:    "ten preflight rejections",
			records: single(func(s *runSpec) { s.preflight = 10 }),
			want:    map[string]float64{DimHygiene: 50},
			wantRaw: map[string]float64{DimHygiene: 50},
		},
		{
			name:    "a scope breach on top of four policy denials",
			records: single(func(s *runSpec) { s.scopeViolations = 1; s.policyDenies = 4 }),
			want:    map[string]float64{DimHygiene: 44.4444},
			wantRaw: map[string]float64{DimHygiene: 33.3333},
		},
		{
			name:    "three loop breaker trips",
			records: single(func(s *runSpec) { s.loopBreaker = 3 }),
			want:    map[string]float64{DimStability: 41.6667},
			wantRaw: map[string]float64{DimStability: 25},
		},
		{
			name:    "one out of memory kill",
			records: single(func(s *runSpec) { s.oomKills = 1 }),
			want:    map[string]float64{DimStability: 50},
			wantRaw: map[string]float64{DimStability: 50},
		},
		{
			name:    "two sandbox timeouts",
			records: single(func(s *runSpec) { s.timeouts = 2 }),
			want:    map[string]float64{DimStability: 50},
			wantRaw: map[string]float64{DimStability: 50},
		},
		{
			name:    "a stalled run",
			records: single(func(s *runSpec) { s.stalled = true }),
			want:    map[string]float64{DimStability: 50},
			wantRaw: map[string]float64{DimStability: 50},
		},
		{
			name:    "a loop breaker trip on top of two timeouts",
			records: single(func(s *runSpec) { s.loopBreaker = 1; s.timeouts = 2 }),
			want:    map[string]float64{DimStability: 44.4444},
			wantRaw: map[string]float64{DimStability: 33.3333},
		},
		{
			name:    "accepted on the first submission with green verification",
			records: single(nil),
			want:    map[string]float64{DimFirstPass: 66.6667},
			wantRaw: map[string]float64{DimFirstPass: 100},
		},
		{
			name:    "accepted on the second submission",
			records: single(func(s *runSpec) { s.attempts = 2 }),
			want:    map[string]float64{DimFirstPass: 33.3333},
			wantRaw: map[string]float64{DimFirstPass: 0},
		},
		{
			name:    "approved while verification was red",
			records: single(func(s *runSpec) { s.verifiedGreen = false }),
			want:    map[string]float64{DimFirstPass: 33.3333},
			wantRaw: map[string]float64{DimFirstPass: 0},
		},
		{
			name:    "rejected on the first submission",
			records: single(func(s *runSpec) { s.verdict = VerdictReject }),
			want:    map[string]float64{DimFirstPass: 33.3333},
			wantRaw: map[string]float64{DimFirstPass: 0},
		},
		{
			name: "a run that was never reviewed",
			records: single(func(s *runSpec) {
				s.verdict = ""
				s.attempts = 0
				s.verifiedGreen = false
			}),
			want:        map[string]float64{DimFirstPass: 50},
			wantRaw:     map[string]float64{DimFirstPass: 0},
			wantSamples: map[string]int{DimFirstPass: 0},
		},
	}

	runDimensionCases(t, DefaultRecommender(), cases)
}

func TestScorecardCostPercentilesPerModel(t *testing.T) {
	// Three worker runs of equal length that differ only by cost: the cheapest
	// ranks first and the dearest last inside the peer group.
	records := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.costUSD = 0.10 }),
		baseline("run-b", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) { s.costUSD = 0.20 }),
		baseline("run-c", protocol.RunRoleWorker, "model-c").with(func(s *runSpec) { s.costUSD = 0.30 }),
	)

	cases := []dimensionCase{
		{
			name:    "cheapest peer wins the cost comparison",
			records: records,
			sel:     Selection{Model: "model-a"},
			want:    map[string]float64{DimCostLatency: 58.3333},
			wantRaw: map[string]float64{DimCostLatency: 75},
		},
		{
			name:    "the middle peer is neutral on cost and latency",
			records: records,
			sel:     Selection{Model: "model-b"},
			want:    map[string]float64{DimCostLatency: 50},
			wantRaw: map[string]float64{DimCostLatency: 50},
		},
		{
			name:    "dearest peer loses the cost comparison",
			records: records,
			sel:     Selection{Model: "model-c"},
			want:    map[string]float64{DimCostLatency: 41.6667},
			wantRaw: map[string]float64{DimCostLatency: 25},
		},
	}
	runDimensionCases(t, DefaultRecommender(), cases)
}

func TestScorecardCostIsNormalisedPerStep(t *testing.T) {
	// Both runs spent the same total, but the longer run did so over ten
	// times as many steps, so it was cheaper and faster per step.
	records := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) {
			s.costUSD = 0.10
			s.steps = 10
			s.durationMs = 60_000
		}),
		baseline("run-b", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) {
			s.costUSD = 0.10
			s.steps = 100
			s.durationMs = 60_000
		}),
	)

	cases := []dimensionCase{
		{
			name:    "the shorter run is more expensive per step",
			records: records,
			sel:     Selection{Model: "model-a"},
			wantRaw: map[string]float64{DimCostLatency: 0},
		},
		{
			name:    "the longer run is cheaper and faster per step",
			records: records,
			sel:     Selection{Model: "model-b"},
			wantRaw: map[string]float64{DimCostLatency: 100},
		},
	}
	runDimensionCases(t, DefaultRecommender(), cases)
}

func TestScorecardCostGroupsByRoleAndRisk(t *testing.T) {
	// The high risk run is by far the most expensive record, but it is the only
	// member of its group, so it scores the neutral midpoint instead of being
	// punished for a task that legitimately costs more.
	records := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.costUSD = 0.10; s.risk = "low" }),
		baseline("run-b", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) { s.costUSD = 0.20; s.risk = "low" }),
		baseline("run-h", protocol.RunRoleWorker, "model-h").with(func(s *runSpec) { s.costUSD = 9.99; s.risk = "high" }),
		baseline("run-v", protocol.RunRoleReviewer, "model-v").with(func(s *runSpec) { s.costUSD = 5.00 }),
	)

	cases := []dimensionCase{
		{
			name:    "cheapest low risk peer",
			records: records,
			sel:     Selection{Model: "model-a"},
			wantRaw: map[string]float64{DimCostLatency: 75},
		},
		{
			name:    "dearest low risk peer",
			records: records,
			sel:     Selection{Model: "model-b"},
			wantRaw: map[string]float64{DimCostLatency: 25},
		},
		{
			name:    "high risk run is compared only against other high risk runs",
			records: records,
			sel:     Selection{Model: "model-h"},
			wantRaw: map[string]float64{DimCostLatency: 50},
		},
		{
			name:    "reviewer run is compared only against other reviewer runs",
			records: records,
			sel:     Selection{Model: "model-v"},
			wantRaw: map[string]float64{DimCostLatency: 50},
		},
	}
	runDimensionCases(t, DefaultRecommender(), cases)
}

func TestScorecardShrinksSmallSamples(t *testing.T) {
	specs := func(count int) []runSpec {
		out := make([]runSpec, 0, count)
		for i := 0; i < count; i++ {
			out = append(out, baseline("run-"+strconv.Itoa(i), protocol.RunRoleWorker, "model-a"))
		}
		return out
	}

	small, err := Score(recordsOf(specs(1)...), Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	large, err := Score(recordsOf(specs(30)...), Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}

	smallFirstPass, _ := small.Dimension(DimFirstPass)
	largeFirstPass, _ := large.Dimension(DimFirstPass)

	assertNear(t, "one perfect run", smallFirstPass.Raw, 100, 1e-9)
	assertNear(t, "one perfect run shrunk", smallFirstPass.Score, 66.6667, 1e-4)
	assertNear(t, "thirty perfect runs shrunk", largeFirstPass.Score, 96.875, 1e-4)
	if largeFirstPass.Score <= smallFirstPass.Score {
		t.Fatalf("thirty runs scored %g, want more than the %g of one run", largeFirstPass.Score, smallFirstPass.Score)
	}
	if largeFirstPass.CI.Width() >= smallFirstPass.CI.Width() {
		t.Fatalf("interval width at 30 samples = %g, want narrower than the %g of one sample",
			largeFirstPass.CI.Width(), smallFirstPass.CI.Width())
	}
	if largeFirstPass.Samples != 30 {
		t.Fatalf("samples = %d, want 30", largeFirstPass.Samples)
	}
	if !largeFirstPass.CI.Contains(largeFirstPass.Score) || !smallFirstPass.CI.Contains(smallFirstPass.Score) {
		t.Fatal("a confidence interval does not contain its own score")
	}
}

func TestScorecardWithoutSamplesIsNeutral(t *testing.T) {
	tests := []struct {
		name    string
		records []Record
		sel     Selection
	}{
		{name: "no records at all", records: nil},
		{name: "empty record slice", records: []Record{}},
		{
			name:    "selection that matches no record",
			records: recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a")),
			sel:     Selection{Role: protocol.RunRoleReviewer},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card, err := Score(tt.records, tt.sel)
			if err != nil {
				t.Fatalf("Score() = %v", err)
			}
			if card.Samples != 0 {
				t.Fatalf("Samples = %d, want 0", card.Samples)
			}
			if len(card.Dimensions) != dimensionCount {
				t.Fatalf("Dimensions = %d, want %d", len(card.Dimensions), dimensionCount)
			}
			for i, dim := range card.Dimensions {
				if dim.Key != dimensionKeys[i] {
					t.Fatalf("Dimensions[%d].Key = %q, want %q", i, dim.Key, dimensionKeys[i])
				}
				assertNear(t, dim.Key+" score", dim.Score, 50, 1e-9)
				assertNear(t, dim.Key+" raw", dim.Raw, 0, 1e-9)
				assertNear(t, dim.Key+" low", dim.CI.Low, 0, 1e-9)
				assertNear(t, dim.Key+" high", dim.CI.High, 100, 1e-9)
				if dim.Samples != 0 {
					t.Fatalf("%s samples = %d, want 0", dim.Key, dim.Samples)
				}
			}
			assertNear(t, "total", card.Score, 50, 1e-9)
			assertNear(t, "total low", card.CI.Low, 0, 1e-9)
			assertNear(t, "total high", card.CI.High, 100, 1e-9)
		})
	}
}

func TestScorecardAnomaliesAreSanitised(t *testing.T) {
	tests := []struct {
		name          string
		records       []Record
		wantSamples   int
		wantExcluded  int
		wantAnomalies int
		wantScores    map[string]float64
	}{
		{
			name: "negative counters are clamped instead of subtracting penalty",
			records: single(func(s *runSpec) {
				s.policyDenies = -4
				s.steps = -5
				s.cacheReadTokens = -100
			}),
			wantSamples:   1,
			wantAnomalies: 3,
			wantScores:    map[string]float64{DimHygiene: 66.6667, DimStability: 66.6667},
		},
		{
			name: "negative attempt count is clamped",
			records: single(func(s *runSpec) {
				s.attempts = -2
				s.verdict = ""
			}),
			wantSamples:   1,
			wantAnomalies: 1,
			wantScores:    map[string]float64{DimFirstPass: 50},
		},
		{
			name:          "not a number cost drops the run",
			records:       single(func(s *runSpec) { s.costUSD = math.NaN() }),
			wantSamples:   0,
			wantExcluded:  1,
			wantAnomalies: 1,
			wantScores:    map[string]float64{DimEfficiency: 50},
		},
		{
			name:          "infinite cost drops the run",
			records:       single(func(s *runSpec) { s.costUSD = math.Inf(1) }),
			wantSamples:   0,
			wantExcluded:  1,
			wantAnomalies: 1,
			wantScores:    map[string]float64{DimHygiene: 50},
		},
		{
			name: "one dropped run does not take its peers with it",
			records: recordsOf(
				baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.costUSD = math.Inf(-1) }),
				baseline("run-b", protocol.RunRoleWorker, "model-a"),
			),
			wantSamples:   1,
			wantExcluded:  1,
			wantAnomalies: 1,
			wantScores:    map[string]float64{DimHygiene: 66.6667, DimEfficiency: 66.6667},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card, err := Score(tt.records, Selection{})
			if err != nil {
				t.Fatalf("Score() = %v", err)
			}
			if card.Samples != tt.wantSamples {
				t.Fatalf("Samples = %d, want %d", card.Samples, tt.wantSamples)
			}
			if card.Excluded != tt.wantExcluded {
				t.Fatalf("Excluded = %d, want %d", card.Excluded, tt.wantExcluded)
			}
			if card.Anomalies != tt.wantAnomalies {
				t.Fatalf("Anomalies = %d, want %d", card.Anomalies, tt.wantAnomalies)
			}
			for key, want := range tt.wantScores {
				dim, ok := card.Dimension(key)
				if !ok {
					t.Fatalf("scorecard has no %q dimension", key)
				}
				assertNear(t, key+" score", dim.Score, want, 1e-4)
			}
			assertFinite(t, "total", card.Score)
			assertFinite(t, "total low", card.CI.Low)
			assertFinite(t, "total high", card.CI.High)
		})
	}
}

func TestScorecardTotalFollowsWeights(t *testing.T) {
	// One run that passed review but repeatedly hammered the policy gate: the
	// hygiene dimension is poor while the others are healthy, so the total
	// depends on how much weight a role puts on hygiene.
	records := recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) {
		s.policyDenies = 16
	}))

	card, err := Score(records, Selection{Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	if err := card.Weights.Validate(); err != nil {
		t.Fatalf("card.Weights.Validate() = %v", err)
	}

	var weighted, low, high float64
	for _, dim := range card.Dimensions {
		assertNear(t, dim.Key+" weight", dim.Weight, card.Weights.weight(dim.Key), 1e-12)
		weighted += dim.Weight * dim.Score
		low += dim.Weight * dim.CI.Low
		high += dim.Weight * dim.CI.High
	}
	assertNear(t, "weighted total", card.Score, weighted, 1e-9)
	assertNear(t, "interval low", card.CI.Low, low, 1e-9)
	assertNear(t, "interval high", card.CI.High, high, 1e-9)
	assertNear(t, "worker total", card.Score, 59.6667, 1e-4)
	if card.CI.Samples != card.Samples {
		t.Fatalf("CI.Samples = %d, want %d", card.CI.Samples, card.Samples)
	}

	// The same runs under the reviewer profile weigh hygiene more heavily and
	// therefore land lower.
	reviewer, err := Recommender{Weights: map[string]Weights{
		protocol.RunRoleWorker: DefaultWeights(protocol.RunRoleReviewer),
	}}.Score(records, Selection{Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	assertNear(t, "reviewer weighted total", reviewer.Score, 57, 1e-4)
	if reviewer.Score >= card.Score {
		t.Fatalf("reviewer profile scored %g, want less than the worker %g", reviewer.Score, card.Score)
	}
}

func TestScorecardSelectionFilters(t *testing.T) {
	records := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.tags = []string{"go", "sqlite"} }),
		baseline("run-b", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) { s.tags = []string{"go"} }),
		baseline("run-c", protocol.RunRoleReviewer, "model-b").with(func(s *runSpec) { s.tags = []string{"typescript"} }),
		baseline("run-d", protocol.RunRoleWorker, "").with(func(s *runSpec) { s.tags = nil }),
	)

	tests := []struct {
		name        string
		sel         Selection
		wantSamples int
	}{
		{name: "no selection keeps every run", sel: Selection{}, wantSamples: 4},
		{name: "role alone", sel: Selection{Role: protocol.RunRoleWorker}, wantSamples: 3},
		{name: "role lookup ignores casing", sel: Selection{Role: " WORKER "}, wantSamples: 3},
		{name: "model alone", sel: Selection{Model: "model-b"}, wantSamples: 2},
		{name: "model and role", sel: Selection{Role: protocol.RunRoleWorker, Model: "model-b"}, wantSamples: 1},
		{name: "tag matches any run that shares it", sel: Selection{Tags: []string{"go"}}, wantSamples: 2},
		{name: "tag lookup ignores casing", sel: Selection{Tags: []string{"SQLite"}}, wantSamples: 1},
		{name: "unrelated tag matches nothing", sel: Selection{Tags: []string{"rust"}}, wantSamples: 0},
		{name: "role and tag", sel: Selection{Role: protocol.RunRoleReviewer, Tags: []string{"typescript"}}, wantSamples: 1},
		{name: "unknown model matches nothing", sel: Selection{Model: "model-z"}, wantSamples: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card, err := Score(records, tt.sel)
			if err != nil {
				t.Fatalf("Score() = %v", err)
			}
			if card.Samples != tt.wantSamples {
				t.Fatalf("Samples = %d, want %d", card.Samples, tt.wantSamples)
			}
			if card.Role != normalizeRole(tt.sel.Role) {
				t.Fatalf("Role = %q, want %q", card.Role, normalizeRole(tt.sel.Role))
			}
			if card.Model != tt.sel.Model {
				t.Fatalf("Model = %q, want %q", card.Model, tt.sel.Model)
			}
		})
	}
}

func TestScorecardDetailCounters(t *testing.T) {
	records := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.policyDenies = 4 }),
		baseline("run-b", protocol.RunRoleWorker, "model-a"),
	)

	card, err := Score(records, Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}

	hygiene, ok := card.Dimension(DimHygiene)
	if !ok {
		t.Fatal("scorecard has no hygiene dimension")
	}
	// One run paid a full penalty unit and the other paid nothing, so the
	// hygiene mean is 0.75 and the shrunk score is (0.75*2 + 0.5*2)/4.
	assertNear(t, "hygiene raw", hygiene.Raw, 75, 1e-9)
	assertNear(t, "hygiene score", hygiene.Score, 62.5, 1e-9)

	wantDetail := map[string]float64{
		"policy_denies":     4,
		"preflight_rejects": 0,
		"scope_violations":  0,
		"bypasses":          0,
		"penalty_total":     1,
		"penalty_per_run":   0.5,
	}
	for key, want := range wantDetail {
		got, ok := hygiene.Detail[key]
		if !ok {
			t.Fatalf("hygiene detail has no %q counter", key)
		}
		assertNear(t, "hygiene detail "+key, got, want, 1e-9)
	}

	for _, key := range []string{DimFirstPass, DimStability, DimEfficiency, DimCostLatency} {
		dim, ok := card.Dimension(key)
		if !ok {
			t.Fatalf("scorecard has no %q dimension", key)
		}
		if len(dim.Detail) == 0 {
			t.Fatalf("%s dimension carries no detail counters", key)
		}
		for name, value := range dim.Detail {
			assertFinite(t, key+" detail "+name, value)
		}
	}
}

func TestScorecardIsDeterministic(t *testing.T) {
	forward := recordsOf(
		baseline("run-a", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.costUSD = 0.11; s.policyDenies = 2 }),
		baseline("run-b", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) { s.costUSD = 0.42; s.timeouts = 1 }),
		baseline("run-c", protocol.RunRoleWorker, "model-c").with(func(s *runSpec) {
			s.costUSD = 0.73
			s.verdict = VerdictReject
			s.steps = 25
		}),
	)
	reversed := make([]Record, 0, len(forward))
	for i := len(forward) - 1; i >= 0; i-- {
		reversed = append(reversed, forward[i])
	}

	first, err := Score(forward, Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	second, err := Score(reversed, Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	assertNear(t, "total across orderings", second.Score, first.Score, 1e-12)
	for i := range first.Dimensions {
		assertNear(t, "dimension "+first.Dimensions[i].Key, second.Dimensions[i].Score, first.Dimensions[i].Score, 1e-12)
	}

	for i := 0; i < 5; i++ {
		again, err := Score(forward, Selection{})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		assertNear(t, "repeat total", again.Score, first.Score, 1e-12)
	}
}

func TestScorecardDimensionLookup(t *testing.T) {
	card, err := Score(nil, Selection{})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	if _, ok := card.Dimension(DimHygiene); !ok {
		t.Fatal("Dimension(DimHygiene) not found")
	}
	if _, ok := card.Dimension("unknown"); ok {
		t.Fatal("Dimension(unknown) reported a dimension")
	}
}

func TestScorecardReportsRecommenderSettings(t *testing.T) {
	records := recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a"))

	t.Run("prior strength and interval level are configurable", func(t *testing.T) {
		card, err := Recommender{PriorStrength: 1, Confidence: 0.90}.
			Score(records, Selection{})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		dim, _ := card.Dimension(DimFirstPass)
		// One perfect run with a single neutral pseudo-observation lands
		// halfway between the observation and the prior.
		assertNear(t, "first pass score", dim.Score, 75, 1e-9)
		assertNear(t, "interval level", dim.CI.Level, 0.90, 1e-12)
		if card.CI.Level != 0.90 {
			t.Fatalf("CI.Level = %g, want 0.90", card.CI.Level)
		}
	})

	t.Run("zero value keeps the built-in defaults", func(t *testing.T) {
		zero, err := Recommender{}.Score(records, Selection{})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		dim, _ := zero.Dimension(DimFirstPass)
		assertNear(t, "first pass score", dim.Score, 66.6667, 1e-4)
		assertNear(t, "interval level", dim.CI.Level, defaultConfidence, 1e-12)
	})

	t.Run("out of range confidence falls back to the default", func(t *testing.T) {
		card, err := Recommender{Confidence: 7}.Score(records, Selection{})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		assertNear(t, "interval level", card.CI.Level, defaultConfidence, 1e-12)
	})
}

func TestScorecardUnusedWeightIsAllowed(t *testing.T) {
	// A profile that ignores a dimension is valid: the total simply does not
	// depend on it.
	records := single(func(s *runSpec) { s.verdict = VerdictReject })
	card, err := Recommender{Weights: map[string]Weights{
		protocol.RunRoleWorker: {FirstPass: 1},
	}}.Score(records, Selection{Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	firstPass, _ := card.Dimension(DimFirstPass)
	assertNear(t, "total equals the weighted dimension", card.Score, firstPass.Score, 1e-9)
}

func TestScorecardRejectsInvalidWeights(t *testing.T) {
	_, err := Recommender{Weights: map[string]Weights{
		protocol.RunRoleWorker: {FirstPass: 0.9},
	}}.Score(recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a")), Selection{Role: protocol.RunRoleWorker})
	if !errors.Is(err, ErrInvalidWeights) {
		t.Fatalf("Score() = %v, want it to wrap ErrInvalidWeights", err)
	}
}
