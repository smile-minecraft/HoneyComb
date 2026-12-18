package eval

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrInvalidWeights is returned when a weight profile is not a valid
// distribution over the five scorecard dimensions.
var ErrInvalidWeights = errors.New("eval: invalid dimension weights")

// weightTolerance is the slack allowed when comparing a weight sum against 1.
// Float64 addition of five decimals drifts by a few units in the last place.
const weightTolerance = 1e-9

// Weights holds the relative importance of the five scorecard dimensions.
// Every field must lie in [0, 1] and the five fields must sum to 1.
type Weights struct {
	FirstPass   float64 `json:"firstPass"`
	Hygiene     float64 `json:"hygiene"`
	Stability   float64 `json:"stability"`
	Efficiency  float64 `json:"efficiency"`
	CostLatency float64 `json:"costLatency"`
}

// Sum returns the total weight of the profile.
func (w Weights) Sum() float64 {
	return w.FirstPass + w.Hygiene + w.Stability + w.Efficiency + w.CostLatency
}

// Validate reports whether every weight is a probability in [0, 1] and the
// profile sums to 1. The returned error wraps ErrInvalidWeights.
func (w Weights) Validate() error {
	for _, entry := range w.entries() {
		switch {
		case math.IsNaN(entry.value) || math.IsInf(entry.value, 0):
			return fmt.Errorf("%w: %s weight is not a finite number", ErrInvalidWeights, entry.key)
		case entry.value < 0:
			return fmt.Errorf("%w: %s weight %g is negative", ErrInvalidWeights, entry.key, entry.value)
		case entry.value > 1:
			return fmt.Errorf("%w: %s weight %g exceeds 1", ErrInvalidWeights, entry.key, entry.value)
		}
	}
	if sum := w.Sum(); math.Abs(sum-1) > weightTolerance {
		return fmt.Errorf("%w: weights sum to %g, want 1", ErrInvalidWeights, sum)
	}
	return nil
}

// weight returns the weight of one dimension key, or 0 for an unknown key.
func (w Weights) weight(key string) float64 {
	switch key {
	case DimFirstPass:
		return w.FirstPass
	case DimHygiene:
		return w.Hygiene
	case DimStability:
		return w.Stability
	case DimEfficiency:
		return w.Efficiency
	case DimCostLatency:
		return w.CostLatency
	default:
		return 0
	}
}

// weightEntry pairs a dimension key with its weight.
type weightEntry struct {
	key   string
	value float64
}

// entries returns the five weights in canonical dimension order.
func (w Weights) entries() []weightEntry {
	return []weightEntry{
		{key: DimFirstPass, value: w.FirstPass},
		{key: DimHygiene, value: w.Hygiene},
		{key: DimStability, value: w.Stability},
		{key: DimEfficiency, value: w.Efficiency},
		{key: DimCostLatency, value: w.CostLatency},
	}
}

// weightProfiles are the built-in per-role weight profiles. The worker profile
// is the baseline: a run is only useful when it lands on the first attempt, so
// first-pass rate carries the most weight, while cost and latency stay a
// tie-breaker rather than the primary objective.
var weightProfiles = map[string]Weights{
	// A worker run is judged mostly on landing the work in one attempt.
	protocol.RunRoleWorker: {
		FirstPass:   0.35,
		Hygiene:     0.20,
		Stability:   0.20,
		Efficiency:  0.15,
		CostLatency: 0.10,
	},
	// A reviewer is judged on the quality of its verdict, so both the
	// first-pass outcome and staying inside its scope matter most.
	protocol.RunRoleReviewer: {
		FirstPass:   0.30,
		Hygiene:     0.30,
		Stability:   0.15,
		Efficiency:  0.15,
		CostLatency: 0.10,
	},
	// A lead spends most of its budget on coordination, where cost and
	// latency matter more than for a worker.
	protocol.RunRoleLead: {
		FirstPass:   0.30,
		Hygiene:     0.25,
		Stability:   0.20,
		Efficiency:  0.10,
		CostLatency: 0.15,
	},
	// A bot is unattended, so staying reliable without a human to restart it
	// outweighs efficiency.
	protocol.RunRoleBot: {
		FirstPass:   0.35,
		Hygiene:     0.20,
		Stability:   0.25,
		Efficiency:  0.10,
		CostLatency: 0.10,
	},
}

// DefaultWeights returns the built-in weight profile for a run role. An
// unknown or empty role falls back to the worker baseline.
func DefaultWeights(role string) Weights {
	if w, ok := weightProfiles[normalizeRole(role)]; ok {
		return w
	}
	return weightProfiles[protocol.RunRoleWorker]
}

// WeightProfiles returns a copy of every built-in profile keyed by run role,
// so that callers can inspect the defaults without mutating them.
func WeightProfiles() map[string]Weights {
	profiles := make(map[string]Weights, len(weightProfiles))
	for role, w := range weightProfiles {
		profiles[role] = w
	}
	return profiles
}

// normalizeRole lowercases and trims a run role so that lookups do not depend
// on the caller's casing.
func normalizeRole(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}
