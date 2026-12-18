// Package eval implements HiveWork's automated run scorecard.
//
// The package turns run telemetry plus the review outcome of each run into a
// weighted 0-100 score over five dimensions, and ranks models for routing
// decisions. It depends only on the Go standard library and pkg/protocol, so
// any component that holds run records can reuse it without opening the
// SQLite store.
//
// Scoring is deliberately explicit rather than tuned: every dimension reduces
// each run to a bounded score in [0, 1], averages those scores, shrinks the
// average towards a neutral prior so that tiny samples cannot dominate, and
// reports a Wilson interval around the shrunk estimate.
package eval

import (
	"math"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Scorecard dimension keys. They are stable identifiers used as map keys, in
// JSON output and in ordering.
const (
	// DimFirstPass is the share of runs accepted on their first submission
	// with green verification.
	DimFirstPass = "first_pass"
	// DimHygiene is the share of runs that stayed inside their scope and did
	// not trigger policy, preflight or bypass counters.
	DimHygiene = "hygiene"
	// DimStability is the share of runs that finished without hitting a loop
	// breaker, an out-of-memory kill, a sandbox timeout or a stall.
	DimStability = "stability"
	// DimEfficiency rewards prompt cache reuse and effective CodeMode use and
	// penalises prompt prefix drift.
	DimEfficiency = "efficiency"
	// DimCostLatency compares unit cost and latency against runs of the same
	// role and risk.
	DimCostLatency = "cost_latency"
)

// dimensionCount is the number of scorecard dimensions.
const dimensionCount = 5

// Indices into the per-run score array, in canonical dimension order.
const (
	idxFirstPass = iota
	idxHygiene
	idxStability
	idxEfficiency
	idxCostLatency
)

// dimensionKeys lists every dimension in canonical presentation order. The
// indices above must stay aligned with it.
var dimensionKeys = [dimensionCount]string{
	DimFirstPass,
	DimHygiene,
	DimStability,
	DimEfficiency,
	DimCostLatency,
}

// Per-run penalty units. A run score for a penalised dimension is
// 1 / (1 + penalty), so a penalty of 0 scores 1, a penalty of 1 scores 0.5 and
// further incidents degrade the score smoothly instead of saturating it.
const (
	// A file written outside the declared scope breaks the task contract, so
	// it costs as much as a deliberate bypass of a guard rail.
	scopeViolationPenalty = 1.0
	bypassPenalty         = 1.0
	// A policy denial and a preflight rejection both stop the run before it
	// does damage, so they cost much less than an escaped violation.
	policyDenyPenalty      = 0.25
	preflightRejectPenalty = 0.1

	// A loop breaker trip or an out-of-memory kill destroys the run's work,
	// while a sandbox timeout usually costs one retry.
	loopBreakerPenalty = 1.0
	oomKillPenalty     = 1.0
	timeoutPenalty     = 0.5
	stalledPenalty     = 1.0

	// Efficiency adjustments. The cache ratio is the whole signal, drift can
	// erase at most half of it, and effective CodeMode use adds a bounded
	// bonus on top.
	prefixDriftPenalty    = 0.5
	codemodeSearchBonus   = 0.05
	codemodeExecBonus     = 0.05
	codemodeHostlessBonus = 0.05

	// Cost and latency carry equal shares of the cost dimension.
	costShare    = 0.5
	latencyShare = 0.5
)

// Review verdicts recorded in Outcome.Verdict.
const (
	// VerdictApprove is the verdict of a review that accepted a submission.
	VerdictApprove = "approve"
	// VerdictReject is the verdict of a review that sent a submission back.
	VerdictReject = "reject"
)

// Outcome holds the review and verification result of one run. The zero value
// means the run carries no recorded outcome yet, which excludes it from the
// first-pass dimension without discarding the rest of its telemetry.
type Outcome struct {
	// Attempts is the number of submissions the run needed before the work
	// was accepted. One means the first submission was accepted.
	Attempts int `json:"attempts"`
	// Verdict is the final review verdict: VerdictApprove, VerdictReject, or
	// empty when the run was never reviewed.
	Verdict string `json:"verdict"`
	// VerifiedGreen reports whether the run's verification evidence passed
	// without a rejected attempt.
	VerifiedGreen bool `json:"verifiedGreen"`
	// ScopeViolations counts files the run wrote outside its declared scope.
	ScopeViolations int `json:"scopeViolations"`
	// Bypasses counts guard rail suppressions the run added by hand, such as a
	// disabled linter or a skipped test.
	Bypasses int `json:"bypasses"`
	// Stalled reports whether the run stopped making progress and was stalled
	// out before it finished.
	Stalled bool `json:"stalled"`
}

// Reviewed reports whether the run carries any review outcome data. Runs
// without one contribute no evidence to the first-pass dimension.
func (o Outcome) Reviewed() bool { return o.Verdict != "" || o.Attempts > 0 }

// FirstPass reports whether the run was accepted on its first submission with
// green verification.
func (o Outcome) FirstPass() bool {
	return o.Verdict == VerdictApprove && o.VerifiedGreen && o.Attempts <= 1
}

// Record is one evaluated run: the telemetry WorkBee emitted for the run plus
// the review outcome and grouping metadata that telemetry does not carry.
type Record struct {
	// RunID identifies the run. It is only used for diagnostics; records are
	// never joined by identifier inside this package.
	RunID string `json:"runId"`
	// Tags is the tech stack the run touched, for example "go" or "sqlite".
	// Tags are compared case-insensitively.
	Tags []string `json:"tags,omitempty"`
	// Risk groups the run for cost comparison, for example "low", "normal"
	// or "high". An empty risk forms its own group.
	Risk string `json:"risk,omitempty"`
	// Telemetry is the per-run observability record.
	Telemetry protocol.RunTelemetry `json:"telemetry"`
	// Outcome is the review and verification result of the run.
	Outcome Outcome `json:"outcome"`
}

// Role returns the role the run executed under.
func (r Record) Role() string { return normalizeRole(r.Telemetry.Role) }

// Model returns the model the run executed with.
func (r Record) Model() string { return strings.TrimSpace(r.Telemetry.Model) }

// Selection narrows the runs a scorecard is computed from. An empty field
// matches every run, and a non-empty Tags requires the run to share at least
// one tag with the selection.
type Selection struct {
	Role  string
	Model string
	Tags  []string
}

// matches reports whether rec belongs to the selection.
func (s Selection) matches(rec prepared) bool {
	if role := normalizeRole(s.Role); role != "" && rec.role != role {
		return false
	}
	if model := strings.TrimSpace(s.Model); model != "" && rec.model != model {
		return false
	}
	return matchTags(s.Tags, rec.tags)
}

// Dimension is the scorecard entry of one of the five weighted dimensions.
type Dimension struct {
	// Key is the stable dimension identifier.
	Key string `json:"key"`
	// Weight is the share of the total score this dimension carries.
	Weight float64 `json:"weight"`
	// Score is the shrunk 0-100 estimate used by the weighted total.
	Score float64 `json:"score"`
	// Raw is the unsmoothed 0-100 mean over the contributing runs. It is 0
	// when no run contributed.
	Raw float64 `json:"raw"`
	// CI is the confidence interval of Score, on the same 0-100 scale.
	CI ConfidenceInterval `json:"ci"`
	// Samples is the number of runs that contributed to this dimension.
	Samples int `json:"samples"`
	// Detail exposes the counters the dimension was derived from. Negative
	// counters are clamped before they reach it.
	Detail map[string]float64 `json:"detail,omitempty"`
}

// Scorecard is the weighted evaluation of one model, role and tech stack.
type Scorecard struct {
	// Role is the normalised run role the scorecard was computed for.
	Role string `json:"role"`
	// Model is the model the scorecard was computed for. It is empty when the
	// scorecard covers several models at once.
	Model string `json:"model,omitempty"`
	// Tags is the normalised tech stack that was selected for.
	Tags []string `json:"tags,omitempty"`
	// Weights is the weight profile that was applied.
	Weights Weights `json:"weights"`
	// Score is the weighted total in [0, 100].
	Score float64 `json:"score"`
	// CI is the conservative interval of Score: the weighted sum of the
	// dimension intervals. The dimensions are driven by the same runs, so
	// summing their intervals assumes the worst correlated case instead of
	// pretending the dimensions are independent.
	CI ConfidenceInterval `json:"ci"`
	// Samples is the number of runs that took part in the scorecard.
	Samples int `json:"samples"`
	// Dimensions holds every dimension in canonical order.
	Dimensions []Dimension `json:"dimensions"`
	// Anomalies counts the corrupted telemetry fields that were clamped, over
	// the whole input slice rather than only the selected runs.
	Anomalies int `json:"anomalies"`
	// Excluded counts the runs dropped from the whole input slice because a
	// required field was not a finite number.
	Excluded int `json:"excluded"`
}

// Dimension returns the named dimension of the scorecard.
func (s Scorecard) Dimension(key string) (Dimension, bool) {
	for _, d := range s.Dimensions {
		if d.Key == key {
			return d, true
		}
	}
	return Dimension{}, false
}

// Recommender scores runs and ranks models for routing decisions. The zero
// value is ready to use and applies the built-in per-role weight profiles with
// prior shrinkage enabled.
type Recommender struct {
	// Weights overrides the built-in per-role profiles. Keys are matched
	// case-insensitively; roles that are absent fall back to
	// DefaultWeights(role). An invalid profile is reported as an error instead
	// of being normalised silently.
	Weights map[string]Weights `json:"weights,omitempty"`
	// MinSamples is the fewest runs a model needs to be ranked. Zero or a
	// negative value requires a single run.
	MinSamples int `json:"minSamples,omitempty"`
	// PriorStrength is the number of neutral pseudo-observations mixed into
	// each dimension mean. Zero and a negative value both select the built-in
	// default, so the zero valued Recommender shrinks as documented; a
	// positive value replaces it.
	PriorStrength float64 `json:"priorStrength,omitempty"`
	// Confidence is the interval confidence level in (0, 1). Non-positive or
	// out-of-range values select the built-in default of 0.95.
	Confidence float64 `json:"confidence,omitempty"`
}

// DefaultRecommender returns a recommender with the built-in settings.
func DefaultRecommender() Recommender { return Recommender{} }

// settings is Recommender with every knob resolved to a usable value.
type settings struct {
	minSamples    int
	priorStrength float64
	confidence    float64
}

// resolve fills in the defaults of a zero-valued Recommender.
func (r Recommender) resolve() settings {
	cfg := settings{
		minSamples:    r.MinSamples,
		priorStrength: r.PriorStrength,
		confidence:    r.Confidence,
	}
	if cfg.minSamples < 1 {
		cfg.minSamples = 1
	}
	if cfg.priorStrength <= 0 || math.IsNaN(cfg.priorStrength) {
		cfg.priorStrength = defaultPriorStrength
	}
	if math.IsNaN(cfg.confidence) || cfg.confidence <= 0 || cfg.confidence >= 1 {
		cfg.confidence = defaultConfidence
	}
	return cfg
}

// weightsFor returns the weight profile for a role, preferring an override
// configured on the recommender.
func (r Recommender) weightsFor(role string) (Weights, error) {
	if len(r.Weights) > 0 {
		normalized := normalizeRole(role)
		for key, w := range r.Weights {
			if normalizeRole(key) != normalized {
				continue
			}
			if err := w.Validate(); err != nil {
				return Weights{}, err
			}
			return w, nil
		}
	}
	return DefaultWeights(role), nil
}

// Score computes the scorecard of the runs selected by sel. Runs that do not
// match the selection are still used as the reference group for the cost and
// latency percentiles, so a model is always compared against its peers.
func (r Recommender) Score(records []Record, sel Selection) (Scorecard, error) {
	weights, err := r.weightsFor(sel.Role)
	if err != nil {
		return Scorecard{}, err
	}
	cfg := r.resolve()

	preps, anomalies, excluded := prepareSet(records)
	selected := make([]prepared, 0, len(preps))
	for _, p := range preps {
		if sel.matches(p) {
			selected = append(selected, p)
		}
	}

	card := Scorecard{
		Role:      normalizeRole(sel.Role),
		Model:     strings.TrimSpace(sel.Model),
		Tags:      normalizeTags(sel.Tags),
		Weights:   weights,
		Samples:   len(selected),
		Anomalies: anomalies,
		Excluded:  excluded,
	}
	card.Dimensions = buildDimensions(selected, weights, cfg)
	card.Score, card.CI = totalScore(card.Dimensions, cfg.confidence, len(selected))
	return card, nil
}

// totalScore combines the dimension scores with their weights and returns the
// weighted total together with its conservative interval.
func totalScore(dims []Dimension, confidence float64, samples int) (float64, ConfidenceInterval) {
	var total, low, high float64
	for _, d := range dims {
		total += d.Weight * d.Score
		low += d.Weight * d.CI.Low
		high += d.Weight * d.CI.High
	}
	return total, ConfidenceInterval{
		Low:     clampScore(low),
		High:    clampScore(high),
		Level:   confidence,
		Samples: samples,
	}
}

// clampScore bounds a score to the 0-100 range, mapping NaN to 0.
func clampScore(v float64) float64 {
	switch {
	case math.IsNaN(v), v < 0:
		return 0
	case v > 100:
		return 100
	default:
		return v
	}
}
