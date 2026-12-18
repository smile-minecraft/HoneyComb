package eval

import (
	"errors"
	"math"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestDefaultWeightsPerRole(t *testing.T) {
	worker := Weights{FirstPass: 0.35, Hygiene: 0.20, Stability: 0.20, Efficiency: 0.15, CostLatency: 0.10}

	tests := []struct {
		name string
		role string
		want Weights
	}{
		{name: "worker baseline", role: protocol.RunRoleWorker, want: worker},
		{
			name: "reviewer leans on verdict quality and hygiene",
			role: protocol.RunRoleReviewer,
			want: Weights{FirstPass: 0.30, Hygiene: 0.30, Stability: 0.15, Efficiency: 0.15, CostLatency: 0.10},
		},
		{
			name: "lead cares more about cost",
			role: protocol.RunRoleLead,
			want: Weights{FirstPass: 0.30, Hygiene: 0.25, Stability: 0.20, Efficiency: 0.10, CostLatency: 0.15},
		},
		{
			name: "bot prioritises staying reliable",
			role: protocol.RunRoleBot,
			want: Weights{FirstPass: 0.35, Hygiene: 0.20, Stability: 0.25, Efficiency: 0.10, CostLatency: 0.10},
		},
		{name: "unknown role falls back to the worker baseline", role: "observer", want: worker},
		{name: "empty role falls back to the worker baseline", role: "", want: worker},
		{name: "role lookup ignores casing and padding", role: "  WORKER  ", want: worker},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultWeights(tt.role)
			if err := got.Validate(); err != nil {
				t.Fatalf("DefaultWeights(%q).Validate() = %v", tt.role, err)
			}
			assertNear(t, "sum", got.Sum(), 1, weightTolerance)
			if got != tt.want {
				t.Fatalf("DefaultWeights(%q) = %+v, want %+v", tt.role, got, tt.want)
			}
		})
	}
}

func TestWeightProfilesCoverEveryProtocolRole(t *testing.T) {
	profiles := WeightProfiles()
	for _, role := range protocol.RunRoleValues() {
		profile, ok := profiles[role]
		if !ok {
			t.Fatalf("WeightProfiles() has no entry for role %q", role)
		}
		if err := profile.Validate(); err != nil {
			t.Fatalf("profile for role %q does not validate: %v", role, err)
		}
		assertNear(t, "sum for "+role, profile.Sum(), 1, weightTolerance)
		if got := DefaultWeights(role); got != profile {
			t.Fatalf("DefaultWeights(%q) = %+v, want %+v", role, got, profile)
		}
	}

	// The returned map is a copy, so a caller cannot rewrite the defaults.
	profiles[protocol.RunRoleWorker] = Weights{}
	if got := DefaultWeights(protocol.RunRoleWorker); got.FirstPass != 0.35 {
		t.Fatalf("mutating WeightProfiles() changed the worker baseline: %+v", got)
	}
}

func TestWeightsValidate(t *testing.T) {
	tests := []struct {
		name    string
		weights Weights
		wantErr bool
	}{
		{name: "worker baseline", weights: DefaultWeights(protocol.RunRoleWorker)},
		{name: "all weight on one dimension", weights: Weights{FirstPass: 1}},
		{name: "distribution spread over all five", weights: Weights{0.2, 0.2, 0.2, 0.2, 0.2}},
		{name: "sum below one", weights: Weights{FirstPass: 0.5, Hygiene: 0.3}, wantErr: true},
		{name: "sum above one", weights: Weights{FirstPass: 0.6, Hygiene: 0.5}, wantErr: true},
		{name: "negative weight that still sums to one", weights: Weights{FirstPass: -0.1, Hygiene: 0.6, Stability: 0.5}, wantErr: true},
		{name: "weight above one", weights: Weights{FirstPass: 1.5, Hygiene: -0.5}, wantErr: true},
		{name: "not a number", weights: Weights{FirstPass: math.NaN(), Hygiene: 0.5, Stability: 0.5}, wantErr: true},
		{name: "infinity", weights: Weights{FirstPass: math.Inf(1)}, wantErr: true},
		{name: "zero vector", weights: Weights{}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.weights.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want an error")
				}
				if !errors.Is(err, ErrInvalidWeights) {
					t.Fatalf("Validate() = %v, want it to wrap ErrInvalidWeights", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestWeightsLookupByDimensionKey(t *testing.T) {
	weights := DefaultWeights(protocol.RunRoleWorker)
	tests := []struct {
		key  string
		want float64
	}{
		{key: DimFirstPass, want: 0.35},
		{key: DimHygiene, want: 0.20},
		{key: DimStability, want: 0.20},
		{key: DimEfficiency, want: 0.15},
		{key: DimCostLatency, want: 0.10},
		{key: "unknown", want: 0},
		{key: "", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			assertNear(t, "weight("+tt.key+")", weights.weight(tt.key), tt.want, 1e-12)
		})
	}

	total := 0.0
	for _, entry := range weights.entries() {
		assertNear(t, "entry "+entry.key, entry.value, weights.weight(entry.key), 1e-12)
		total += entry.value
	}
	assertNear(t, "entries total", total, 1, weightTolerance)
	if len(weights.entries()) != len(dimensionKeys) {
		t.Fatalf("entries() = %d weights, want %d", len(weights.entries()), len(dimensionKeys))
	}
	for i, entry := range weights.entries() {
		if entry.key != dimensionKeys[i] {
			t.Fatalf("entries()[%d].key = %q, want %q", i, entry.key, dimensionKeys[i])
		}
	}
}

func TestRecommenderWeightsOverride(t *testing.T) {
	records := recordsOf(baseline("run-1", protocol.RunRoleWorker, "model-a"))

	t.Run("valid override is applied", func(t *testing.T) {
		override := Weights{FirstPass: 0.5, Hygiene: 0.5}
		card, err := Recommender{Weights: map[string]Weights{protocol.RunRoleWorker: override}}.
			Score(records, Selection{Role: protocol.RunRoleWorker})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		if card.Weights != override {
			t.Fatalf("card.Weights = %+v, want %+v", card.Weights, override)
		}
		// Only the first-pass and hygiene dimensions carry weight, so the
		// total is their average.
		firstPass, _ := card.Dimension(DimFirstPass)
		hygiene, _ := card.Dimension(DimHygiene)
		assertNear(t, "score", card.Score, (firstPass.Score+hygiene.Score)/2, 1e-9)
	})

	t.Run("role key lookup ignores casing", func(t *testing.T) {
		override := Weights{CostLatency: 1}
		card, err := Recommender{Weights: map[string]Weights{"WORKER": override}}.
			Score(records, Selection{Role: "Worker"})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		if card.Weights != override {
			t.Fatalf("card.Weights = %+v, want %+v", card.Weights, override)
		}
	})

	t.Run("invalid override is reported instead of normalised", func(t *testing.T) {
		_, err := Recommender{Weights: map[string]Weights{protocol.RunRoleWorker: {FirstPass: 0.5}}}.
			Score(records, Selection{Role: protocol.RunRoleWorker})
		if err == nil {
			t.Fatal("Score() = nil error, want an error")
		}
		if !errors.Is(err, ErrInvalidWeights) {
			t.Fatalf("Score() = %v, want it to wrap ErrInvalidWeights", err)
		}
	})

	t.Run("roles without an override keep the built-in profile", func(t *testing.T) {
		card, err := Recommender{Weights: map[string]Weights{protocol.RunRoleLead: Weights{FirstPass: 1}}}.
			Score(records, Selection{Role: protocol.RunRoleWorker})
		if err != nil {
			t.Fatalf("Score() = %v", err)
		}
		if want := DefaultWeights(protocol.RunRoleWorker); card.Weights != want {
			t.Fatalf("card.Weights = %+v, want %+v", card.Weights, want)
		}
	})
}
