package eval

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestRecommendModelRanksByScore(t *testing.T) {
	records := recordsOf(
		baseline("run-a1", protocol.RunRoleWorker, "model-a"),
		baseline("run-a2", protocol.RunRoleWorker, "model-a"),
		baseline("run-b1", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) {
			s.verdict = VerdictReject
			s.attempts = 3
			s.scopeViolations = 1
			s.policyDenies = 4
		}),
		baseline("run-b2", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) {
			s.verdict = VerdictReject
			s.attempts = 2
		}),
	)

	candidates, err := RecommendModel(records, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("RecommendModel() returned %d candidates, want 2", len(candidates))
	}

	best, worst := candidates[0], candidates[1]
	if best.Model != "model-a" || worst.Model != "model-b" {
		t.Fatalf("order = [%s, %s], want [model-a, model-b]", best.Model, worst.Model)
	}
	if best.Rank != 1 || worst.Rank != 2 {
		t.Fatalf("ranks = [%d, %d], want [1, 2]", best.Rank, worst.Rank)
	}
	if best.Score <= worst.Score {
		t.Fatalf("model-a scored %g, want more than the %g of model-b", best.Score, worst.Score)
	}

	for _, candidate := range candidates {
		if candidate.Samples != 2 {
			t.Fatalf("%s samples = %d, want 2", candidate.Model, candidate.Samples)
		}
		if candidate.Role != protocol.RunRoleWorker {
			t.Fatalf("%s role = %q, want %q", candidate.Model, candidate.Role, protocol.RunRoleWorker)
		}
		if len(candidate.Dimensions) != dimensionCount {
			t.Fatalf("%s has %d dimensions, want %d", candidate.Model, len(candidate.Dimensions), dimensionCount)
		}
		if candidate.Score < 0 || candidate.Score > 100 {
			t.Fatalf("%s score %g leaves the 0-100 range", candidate.Model, candidate.Score)
		}
		if !candidate.CI.Contains(candidate.Score) {
			t.Fatalf("%s interval [%g, %g] does not contain its score %g",
				candidate.Model, candidate.CI.Low, candidate.CI.High, candidate.Score)
		}
		if candidate.CI.Samples != candidate.Samples {
			t.Fatalf("%s CI.Samples = %d, want %d", candidate.Model, candidate.CI.Samples, candidate.Samples)
		}
		var weighted float64
		for _, dim := range candidate.Dimensions {
			weighted += dim.Weight * dim.Score
		}
		assertNear(t, candidate.Model+" weighted total", candidate.Score, weighted, 1e-9)
	}
}

func TestRecommendModelHonoursMinSamples(t *testing.T) {
	records := recordsOf(
		baseline("run-a1", protocol.RunRoleWorker, "model-a"),
		baseline("run-a2", protocol.RunRoleWorker, "model-a"),
		baseline("run-c1", protocol.RunRoleWorker, "model-c"),
	)

	tests := []struct {
		name       string
		minSamples int
		want       []string
	}{
		{name: "zero value ranks every model with a run", minSamples: 0, want: []string{"model-a", "model-c"}},
		{name: "negative value is treated as one", minSamples: -4, want: []string{"model-a", "model-c"}},
		{name: "two runs required drops the single run model", minSamples: 2, want: []string{"model-a"}},
		{name: "three runs required leaves nothing", minSamples: 3, want: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates, err := Recommender{MinSamples: tt.minSamples}.
				RecommendModel(records, protocol.RunRoleWorker, nil)
			if err != nil {
				t.Fatalf("RecommendModel() = %v", err)
			}
			got := Models(candidates)
			if len(got) != len(tt.want) {
				t.Fatalf("candidates = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("candidates = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestRecommendModelTieBreakIsStable(t *testing.T) {
	// Both models have identical runs, identical cost and identical latency, so
	// the tie must break on the model name instead of on map iteration order.
	records := recordsOf(
		baseline("run-b1", protocol.RunRoleWorker, "model-b"),
		baseline("run-a1", protocol.RunRoleWorker, "model-a"),
		baseline("run-b2", protocol.RunRoleWorker, "model-b"),
		baseline("run-a2", protocol.RunRoleWorker, "model-a"),
	)

	first, err := RecommendModel(records, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if got := Models(first); len(got) != 2 || got[0] != "model-a" || got[1] != "model-b" {
		t.Fatalf("order = %v, want [model-a model-b]", got)
	}
	assertNear(t, "tied scores", first[0].Score, first[1].Score, 1e-12)

	for i := 0; i < 8; i++ {
		again, err := RecommendModel(records, protocol.RunRoleWorker, nil)
		if err != nil {
			t.Fatalf("RecommendModel() = %v", err)
		}
		if got := Models(again); len(got) != 2 || got[0] != "model-a" || got[1] != "model-b" {
			t.Fatalf("order changed on call %d: %v", i, got)
		}
	}
}

func TestRecommendModelFiltersByRoleAndTags(t *testing.T) {
	records := recordsOf(
		baseline("run-a1", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.tags = []string{"go", "sqlite"} }),
		baseline("run-a2", protocol.RunRoleWorker, "model-a").with(func(s *runSpec) { s.tags = []string{"go"} }),
		baseline("run-r1", protocol.RunRoleReviewer, "model-r").with(func(s *runSpec) { s.tags = []string{"go"} }),
		baseline("run-r2", protocol.RunRoleReviewer, "model-r").with(func(s *runSpec) { s.tags = []string{"go"} }),
		baseline("run-t1", protocol.RunRoleWorker, "model-t").with(func(s *runSpec) { s.tags = []string{"typescript"} }),
		baseline("run-t2", protocol.RunRoleWorker, "model-t").with(func(s *runSpec) { s.tags = []string{"typescript"} }),
	)

	tests := []struct {
		name string
		role string
		tags []string
		want []string
	}{
		{name: "worker runs only", role: protocol.RunRoleWorker, want: []string{"model-a", "model-t"}},
		{name: "reviewer runs only", role: protocol.RunRoleReviewer, want: []string{"model-r"}},
		{name: "empty role covers every role", role: "", want: []string{"model-a", "model-r", "model-t"}},
		{name: "go tag keeps the go models", role: protocol.RunRoleWorker, tags: []string{"go"}, want: []string{"model-a"}},
		{name: "tag lookup ignores casing", role: protocol.RunRoleWorker, tags: []string{"SQLITE"}, want: []string{"model-a"}},
		{name: "unrelated tag leaves nothing", role: protocol.RunRoleWorker, tags: []string{"rust"}, want: []string{}},
		{name: "typescript tag picks the frontend model", role: protocol.RunRoleWorker, tags: []string{"typescript"}, want: []string{"model-t"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates, err := RecommendModel(records, tt.role, tt.tags)
			if err != nil {
				t.Fatalf("RecommendModel() = %v", err)
			}
			got := Models(candidates)
			if len(got) != len(tt.want) {
				t.Fatalf("candidates = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("candidates = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestRecommendModelSkipsUnattributedRuns(t *testing.T) {
	records := recordsOf(
		baseline("run-a1", protocol.RunRoleWorker, "model-a"),
		baseline("run-a2", protocol.RunRoleWorker, "model-a"),
		baseline("run-x1", protocol.RunRoleWorker, ""),
		baseline("run-x2", protocol.RunRoleWorker, ""),
	)

	candidates, err := RecommendModel(records, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	got := Models(candidates)
	if len(got) != 1 || got[0] != "model-a" {
		t.Fatalf("candidates = %v, want [model-a]", got)
	}
	if candidates[0].Samples != 2 {
		t.Fatalf("samples = %d, want 2", candidates[0].Samples)
	}
}

func TestRecommendModelEmptyInput(t *testing.T) {
	candidates, err := RecommendModel(nil, protocol.RunRoleWorker, []string{"go"})
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("RecommendModel(nil) returned %d candidates, want 0", len(candidates))
	}
	if _, ok := BestModel(candidates); ok {
		t.Fatal("BestModel() reported a best model for an empty ranking")
	}
	if got := Models(candidates); len(got) != 0 {
		t.Fatalf("Models() = %v, want no models", got)
	}
}

func TestRecommendModelReportsInvalidWeights(t *testing.T) {
	records := recordsOf(baseline("run-a1", protocol.RunRoleWorker, "model-a"))

	_, err := Recommender{Weights: map[string]Weights{
		protocol.RunRoleWorker: {FirstPass: 0.2, Hygiene: 0.2},
	}}.RecommendModel(records, protocol.RunRoleWorker, nil)
	if !errors.Is(err, ErrInvalidWeights) {
		t.Fatalf("RecommendModel() = %v, want it to wrap ErrInvalidWeights", err)
	}
}

func TestRecommendModelMatchesZeroValueRecommender(t *testing.T) {
	records := recordsOf(
		baseline("run-a1", protocol.RunRoleWorker, "model-a"),
		baseline("run-b1", protocol.RunRoleWorker, "model-b").with(func(s *runSpec) { s.stalled = true }),
	)

	fromFunction, err := RecommendModel(records, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	fromType, err := Recommender{}.RecommendModel(records, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("Recommender{}.RecommendModel() = %v", err)
	}
	if len(fromFunction) != len(fromType) {
		t.Fatalf("candidate counts differ: %d vs %d", len(fromFunction), len(fromType))
	}
	for i := range fromFunction {
		if fromFunction[i].Model != fromType[i].Model {
			t.Fatalf("model %d differs: %q vs %q", i, fromFunction[i].Model, fromType[i].Model)
		}
		assertNear(t, "score", fromFunction[i].Score, fromType[i].Score, 1e-12)
	}
	defaults := DefaultRecommender()
	if len(defaults.Weights) != 0 || defaults.MinSamples != 0 || defaults.PriorStrength != 0 || defaults.Confidence != 0 {
		t.Fatalf("DefaultRecommender() = %+v, want a zero valued recommender", defaults)
	}
}

func TestBestModelAndModels(t *testing.T) {
	candidates := []Candidate{
		{Rank: 2, Model: "model-b"},
		{Rank: 1, Model: "model-a"},
	}
	best, ok := BestModel(candidates)
	if !ok {
		t.Fatal("BestModel() reported no candidate")
	}
	if best.Model != "model-a" {
		t.Fatalf("BestModel() = %q, want model-a", best.Model)
	}

	// Models preserves the ranking order it is given and trims padding.
	ordered := []Candidate{{Rank: 1, Model: "model-a"}, {Rank: 2, Model: " model-b "}}
	if got := Models(ordered); len(got) != 2 || got[0] != "model-a" || got[1] != "model-b" {
		t.Fatalf("Models() = %v, want [model-a model-b]", got)
	}
}

func TestScoreConvenienceMatchesRecommender(t *testing.T) {
	records := recordsOf(baseline("run-a1", protocol.RunRoleWorker, "model-a"))
	sel := Selection{Role: protocol.RunRoleWorker, Model: "model-a"}

	convenience, err := Score(records, sel)
	if err != nil {
		t.Fatalf("Score() = %v", err)
	}
	fromType, err := DefaultRecommender().Score(records, sel)
	if err != nil {
		t.Fatalf("Recommender.Score() = %v", err)
	}
	assertNear(t, "score", convenience.Score, fromType.Score, 1e-12)
	if convenience.Samples != fromType.Samples {
		t.Fatalf("samples differ: %d vs %d", convenience.Samples, fromType.Samples)
	}
}
