package eval

import (
	"sort"
	"strings"
)

// Candidate is one model ranked for a requested role and tech stack.
type Candidate struct {
	// Rank is the position in the recommendation, starting at 1 for the best
	// candidate.
	Rank int `json:"rank"`
	// Model is the model the candidate describes.
	Model string `json:"model"`
	// Role is the normalised role the ranking was requested for.
	Role string `json:"role"`
	// Score is the weighted total of the candidate in [0, 100].
	Score float64 `json:"score"`
	// CI is the conservative interval of Score.
	CI ConfidenceInterval `json:"ci"`
	// Samples is the number of runs the candidate was scored on.
	Samples int `json:"samples"`
	// Dimensions holds the per-dimension detail behind Score.
	Dimensions []Dimension `json:"dimensions"`
}

// Score computes the scorecard of the runs selected by sel using the built-in
// recommender settings.
func Score(records []Record, sel Selection) (Scorecard, error) {
	return DefaultRecommender().Score(records, sel)
}

// RecommendModel ranks every model present in records for the requested role
// and tech stack using the built-in recommender settings.
func RecommendModel(records []Record, role string, tags []string) ([]Candidate, error) {
	return DefaultRecommender().RecommendModel(records, role, tags)
}

// RecommendModel ranks every model present in records for the requested role
// and tech stack.
//
// A run is eligible when it executed under role and shares at least one tag
// with tags; an empty role or an empty tag list matches every run. Eligible
// runs are grouped by model, runs without a model name are skipped because
// nothing can be routed to them, and a group smaller than MinSamples is not
// ranked because a scorecard built from it would be noise.
//
// Cost and latency stay comparative: the percentiles behind the cost dimension
// are computed over every record handed to the recommender, not only over the
// runs of one model, so a model is always ranked against its peers.
//
// The result is ordered by descending score, breaking ties on the lower
// confidence bound and then on the model name, so the ordering is stable
// across calls. It is empty when no model has enough runs.
func (r Recommender) RecommendModel(records []Record, role string, tags []string) ([]Candidate, error) {
	weights, err := r.weightsFor(role)
	if err != nil {
		return nil, err
	}
	cfg := r.resolve()

	preps, _, _ := prepareSet(records)

	sel := Selection{Role: role, Tags: tags}
	groups := make(map[string][]prepared)
	for _, p := range preps {
		if p.model == "" || !sel.matches(p) {
			continue
		}
		groups[p.model] = append(groups[p.model], p)
	}

	candidates := make([]Candidate, 0, len(groups))
	for model, group := range groups {
		if len(group) < cfg.minSamples {
			continue
		}
		dims := buildDimensions(group, weights, cfg)
		total, ci := totalScore(dims, cfg.confidence, len(group))
		candidates = append(candidates, Candidate{
			Model:      model,
			Role:       normalizeRole(role),
			Score:      total,
			CI:         ci,
			Samples:    len(group),
			Dimensions: dims,
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		if left.CI.Low != right.CI.Low {
			return left.CI.Low > right.CI.Low
		}
		return left.Model < right.Model
	})
	for i := range candidates {
		candidates[i].Rank = i + 1
	}
	return candidates, nil
}

// BestModel returns the top ranked candidate for a role and tech stack, and
// whether any model was eligible for ranking.
func BestModel(candidates []Candidate) (Candidate, bool) {
	if len(candidates) == 0 {
		return Candidate{}, false
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.Rank != 0 && c.Rank < best.Rank {
			best = c
		}
	}
	return best, true
}

// Models returns the ranked model names of a recommendation, which is the
// shape a routing table needs.
func Models(candidates []Candidate) []string {
	models := make([]string, 0, len(candidates))
	for _, c := range candidates {
		models = append(models, strings.TrimSpace(c.Model))
	}
	return models
}
