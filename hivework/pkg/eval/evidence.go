package eval

import (
	"math"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// prepared is one run after sanitising and per-dimension scoring. The
// raw counters are kept alongside the scores so that the reported dimension
// detail can expose exactly where a score came from.
type prepared struct {
	rec   Record
	model string
	role  string
	risk  string
	tags  []string
	score [dimensionCount]float64

	reviewed  bool
	firstPass bool

	// Hygiene counters.
	scopeViolations  int64
	bypasses         int64
	policyDenies     int64
	preflightRejects int64
	hygienePenalty   float64

	// Stability counters.
	loopBreakerTrips int64
	oomKills         int64
	sandboxTimeouts  int64
	stalled          bool
	stabilityPenalty float64

	// Efficiency counters.
	inputTokens     int64
	cacheReadTokens int64
	cacheRatio      float64
	prefixDrift     int64
	steps           int64
	driftRatio      float64
	codemodeBonus   float64

	// Cost and latency counters.
	costUSD     float64
	costPerStep float64
	msPerStep   float64
	costRank    float64
	latencyRank float64

	anomalies int
}

// prepareSet sanitises and scores every run in records, then assigns the cost
// and latency percentiles.
//
// The percentiles are computed over the whole slice because cost only means
// something relative to comparable work: a run is ranked against every run of
// the same role and risk that was handed to the recommender, no matter which
// model executed it. It returns the prepared runs, the number of corrupted
// counters that were clamped and the number of runs that were dropped.
func prepareSet(records []Record) ([]prepared, int, int) {
	preps := make([]prepared, 0, len(records))
	anomalies, excluded := 0, 0
	for _, rec := range records {
		p, found, ok := prepareRecord(rec)
		anomalies += found
		if !ok {
			excluded++
			continue
		}
		preps = append(preps, p)
	}
	assignCostScores(preps)
	return preps, anomalies, excluded
}

// prepareRecord sanitises one run and derives its per-dimension scores.
//
// The second result is the number of corrupted fields found. The third result
// is false when the run has to be dropped because a field it cannot be scored
// without is not a finite number; a run with a non-finite cost would otherwise
// poison every average and percentile it entered.
func prepareRecord(rec Record) (prepared, int, bool) {
	anomalies := 0

	cost := rec.Telemetry.EstimatedCostUSD
	if math.IsNaN(cost) || math.IsInf(cost, 0) {
		return prepared{}, 1, false
	}
	cost = nonNegativeFloat(cost, &anomalies)

	p := prepared{
		rec:   rec,
		model: rec.Model(),
		role:  rec.Role(),
		risk:  normalizeRisk(rec.Risk),
		tags:  normalizeTags(rec.Tags),
	}

	// Counters come straight from the telemetry record. A hand-built record
	// may carry negative values, so every counter is clamped and counted as
	// an anomaly instead of shrinking the score from below.
	steps := nonNegative(rec.Telemetry.Steps, &anomalies)
	durationMs := nonNegative(rec.Telemetry.DurationMs, &anomalies)
	inputTokens := nonNegative(rec.Telemetry.InputTokens, &anomalies)
	cacheReadTokens := nonNegative(rec.Telemetry.CacheReadTokens, &anomalies)
	p.inputTokens = inputTokens
	p.cacheReadTokens = cacheReadTokens
	p.steps = steps
	p.prefixDrift = nonNegative(rec.Telemetry.PrefixDriftCount, &anomalies)
	p.loopBreakerTrips = nonNegative(rec.Telemetry.LoopBreakerTrips, &anomalies)
	p.oomKills = nonNegative(rec.Telemetry.SandboxOOMKills, &anomalies)
	p.sandboxTimeouts = nonNegative(rec.Telemetry.SandboxTimeouts, &anomalies)
	p.policyDenies = nonNegative(rec.Telemetry.PolicyDenies, &anomalies)
	p.preflightRejects = nonNegative(rec.Telemetry.PreflightRejects, &anomalies)
	p.scopeViolations = nonNegative(int64(rec.Outcome.ScopeViolations), &anomalies)
	p.bypasses = nonNegative(int64(rec.Outcome.Bypasses), &anomalies)
	p.stalled = rec.Outcome.Stalled
	p.costUSD = cost

	// A run counts as reviewed once it carries a verdict or an attempt count.
	// A negative attempt count is corrupted data and is clamped, so that it
	// cannot be read as a suspiciously good first attempt.
	outcome := rec.Outcome
	if outcome.Attempts < 0 {
		anomalies++
		outcome.Attempts = 0
	}
	p.reviewed = outcome.Reviewed()
	p.firstPass = p.reviewed && outcome.FirstPass()
	p.score[idxFirstPass] = 0
	if p.firstPass {
		p.score[idxFirstPass] = 1
	}

	// Hygiene: staying inside the declared scope and respecting the guard
	// rails is the whole point, so escaped and deliberate breaches weigh most.
	p.hygienePenalty = float64(p.scopeViolations)*scopeViolationPenalty +
		float64(p.bypasses)*bypassPenalty +
		float64(p.policyDenies)*policyDenyPenalty +
		float64(p.preflightRejects)*preflightRejectPenalty
	p.score[idxHygiene] = decayScore(p.hygienePenalty)

	// Stability: a run that has to be rescued has produced nothing, while a
	// sandbox timeout usually costs a single retry.
	p.stabilityPenalty = float64(p.loopBreakerTrips)*loopBreakerPenalty +
		float64(p.oomKills)*oomKillPenalty +
		float64(p.sandboxTimeouts)*timeoutPenalty
	if p.stalled {
		p.stabilityPenalty += stalledPenalty
	}
	p.score[idxStability] = decayScore(p.stabilityPenalty)

	// Efficiency: the prompt cache ratio is the primary signal, prefix drift
	// erodes it in proportion to how hard the run worked, and effective
	// CodeMode use earns a bounded bonus on top.
	if total := float64(inputTokens) + float64(cacheReadTokens); total > 0 {
		p.cacheRatio = float64(cacheReadTokens) / total
	}
	stepBase := math.Max(float64(steps), 1)
	p.driftRatio = float64(p.prefixDrift) / stepBase
	p.codemodeBonus = codemodeBonus(rec.Telemetry)
	p.score[idxEfficiency] = clamp01(p.cacheRatio -
		prefixDriftPenalty*math.Min(p.driftRatio, 1) +
		p.codemodeBonus)

	// Cost and latency are per step so that a short run is not rewarded over
	// a long one for finishing sooner. The percentiles are filled in by
	// assignCostScores once every peer is known.
	p.costPerStep = p.costUSD / stepBase
	p.msPerStep = float64(durationMs) / stepBase

	p.anomalies = anomalies
	return p, anomalies, true
}

// decayScore maps a non-negative incident penalty onto [0, 1]. Zero incidents
// score 1, one incident unit scores 0.5, and further incidents keep reducing
// the score smoothly instead of saturating at zero.
func decayScore(penalty float64) float64 {
	if penalty <= 0 || math.IsNaN(penalty) {
		return 1
	}
	return 1 / (1 + penalty)
}

// codemodeBonus rewards a run that reached for CodeMode instead of driving the
// host directly. Each of the three signals is worth the same small amount, so
// the bonus stays a tie-breaker and never dominates the cache ratio.
func codemodeBonus(rec protocol.RunTelemetry) float64 {
	search := rec.CodemodeSearchCalls
	exec := rec.CodemodeExecCalls
	bonus := 0.0
	if search > 0 {
		bonus += codemodeSearchBonus
	}
	if exec > 0 {
		bonus += codemodeExecBonus
	}
	if (search > 0 || exec > 0) && rec.CodemodeHostCalls == 0 {
		bonus += codemodeHostlessBonus
	}
	return bonus
}

// assignCostScores fills in the cost and latency scores of every prepared run.
//
// Runs are grouped by role and risk because a high-risk task legitimately
// costs more than a low-risk one. Inside a group the cheapest and the fastest
// run rank 0, the most expensive and the slowest rank 1, and the cost score is
// the complementary rank. A group with a single run has nothing to compare
// against and scores the neutral midpoint.
func assignCostScores(preps []prepared) {
	groups := make(map[string][]int, len(preps))
	for i := range preps {
		key := preps[i].role + "\x00" + preps[i].risk
		groups[key] = append(groups[key], i)
	}
	for _, members := range groups {
		costs := make([]float64, len(members))
		latencies := make([]float64, len(members))
		for j, i := range members {
			costs[j] = preps[i].costPerStep
			latencies[j] = preps[i].msPerStep
		}
		costRanks := percentileRanks(costs)
		latencyRanks := percentileRanks(latencies)
		for j, i := range members {
			preps[i].costRank = costRanks[j]
			preps[i].latencyRank = latencyRanks[j]
			preps[i].score[idxCostLatency] = clamp01(
				costShare*(1-costRanks[j]) + latencyShare*(1-latencyRanks[j]))
		}
	}
}

// buildDimensions aggregates the prepared runs into the five weighted
// dimensions in canonical order.
func buildDimensions(preps []prepared, weights Weights, cfg settings) []Dimension {
	dims := make([]Dimension, 0, dimensionCount)
	for index, key := range dimensionKeys {
		samples, mean, detail := dimensionEvidence(preps, index)
		raw := 0.0
		if samples > 0 {
			raw = clamp01(mean) * 100
		}
		shrunk := clamp01(shrink(clamp01(mean), samples, neutralMean, cfg.priorStrength))
		dims = append(dims, Dimension{
			Key:     key,
			Weight:  weights.weight(key),
			Score:   shrunk * 100,
			Raw:     raw,
			CI:      wilsonInterval(shrunk, samples, cfg.confidence),
			Samples: samples,
			Detail:  detail,
		})
	}
	return dims
}

// dimensionEvidence returns the sample count, the unsmoothed mean in [0, 1]
// and the counters behind one dimension.
func dimensionEvidence(preps []prepared, index int) (int, float64, map[string]float64) {
	switch index {
	case idxFirstPass:
		return firstPassEvidence(preps)
	case idxHygiene:
		return hygieneEvidence(preps)
	case idxStability:
		return stabilityEvidence(preps)
	case idxEfficiency:
		return efficiencyEvidence(preps)
	case idxCostLatency:
		return costEvidence(preps)
	default:
		return 0, 0, nil
	}
}

// averageScore returns the sample count and the mean of one per-run score
// dimension.
func averageScore(preps []prepared, index int) (int, float64) {
	if len(preps) == 0 {
		return 0, 0
	}
	sum := 0.0
	for _, p := range preps {
		sum += p.score[index]
	}
	return len(preps), sum / float64(len(preps))
}

// firstPassEvidence counts the reviewed runs and the runs accepted on their
// first submission. Unreviewed runs carry no evidence for this dimension, so
// they neither help nor hurt it.
func firstPassEvidence(preps []prepared) (int, float64, map[string]float64) {
	reviewed := 0
	successes := 0.0
	for _, p := range preps {
		if !p.reviewed {
			continue
		}
		reviewed++
		successes += p.score[idxFirstPass]
	}
	mean := 0.0
	if reviewed > 0 {
		mean = successes / float64(reviewed)
	}
	return reviewed, mean, map[string]float64{
		"reviewed_runs":   float64(reviewed),
		"first_pass_runs": successes,
		"first_pass_rate": mean,
	}
}

// hygieneEvidence totals the hygiene counters of the selected runs.
func hygieneEvidence(preps []prepared) (int, float64, map[string]float64) {
	samples, mean := averageScore(preps, idxHygiene)
	var scope, bypass, denies, preflight, penalty float64
	for _, p := range preps {
		scope += float64(p.scopeViolations)
		bypass += float64(p.bypasses)
		denies += float64(p.policyDenies)
		preflight += float64(p.preflightRejects)
		penalty += p.hygienePenalty
	}
	detail := map[string]float64{
		"scope_violations":  scope,
		"bypasses":          bypass,
		"policy_denies":     denies,
		"preflight_rejects": preflight,
		"penalty_total":     penalty,
		"penalty_per_run":   perRun(penalty, samples),
	}
	return samples, mean, detail
}

// stabilityEvidence totals the reliability counters of the selected runs.
func stabilityEvidence(preps []prepared) (int, float64, map[string]float64) {
	samples, mean := averageScore(preps, idxStability)
	var loop, oom, timeout, penalty, stalled float64
	for _, p := range preps {
		loop += float64(p.loopBreakerTrips)
		oom += float64(p.oomKills)
		timeout += float64(p.sandboxTimeouts)
		penalty += p.stabilityPenalty
		if p.stalled {
			stalled++
		}
	}
	detail := map[string]float64{
		"loop_breaker_trips": loop,
		"sandbox_oom_kills":  oom,
		"sandbox_timeouts":   timeout,
		"stalled_runs":       stalled,
		"penalty_total":      penalty,
		"penalty_per_run":    perRun(penalty, samples),
	}
	return samples, mean, detail
}

// efficiencyEvidence totals the token and prompt cache counters of the selected
// runs. The cache ratio is reported over the totals while the score averages
// the per-run ratios, so one large run cannot drown out the others.
func efficiencyEvidence(preps []prepared) (int, float64, map[string]float64) {
	samples, mean := averageScore(preps, idxEfficiency)
	var input, cacheRead, drift, steps, bonus float64
	for _, p := range preps {
		input += float64(p.inputTokens)
		cacheRead += float64(p.cacheReadTokens)
		drift += float64(p.prefixDrift)
		steps += float64(p.steps)
		bonus += p.codemodeBonus
	}
	ratio := 0.0
	if total := input + cacheRead; total > 0 {
		ratio = cacheRead / total
	}
	driftRatio := 0.0
	if steps > 0 {
		driftRatio = drift / steps
	}
	detail := map[string]float64{
		"input_tokens":           input,
		"cache_read_tokens":      cacheRead,
		"cache_hit_ratio":        ratio,
		"prefix_drift_count":     drift,
		"prefix_drift_ratio":     driftRatio,
		"codemode_bonus_total":   bonus,
		"codemode_bonus_per_run": perRun(bonus, samples),
	}
	return samples, mean, detail
}

// costEvidence totals the unit cost and latency of the selected runs along
// with the average percentile rank they reached inside their peer group.
func costEvidence(preps []prepared) (int, float64, map[string]float64) {
	samples, mean := averageScore(preps, idxCostLatency)
	var cost, costPerStep, msPerStep, costRank, latencyRank float64
	for _, p := range preps {
		cost += p.costUSD
		costPerStep += p.costPerStep
		msPerStep += p.msPerStep
		costRank += p.costRank
		latencyRank += p.latencyRank
	}
	detail := map[string]float64{
		"total_cost_usd":     cost,
		"cost_per_step_usd":  perRun(costPerStep, samples),
		"ms_per_step":        perRun(msPerStep, samples),
		"cost_percentile":    perRun(costRank, samples),
		"latency_percentile": perRun(latencyRank, samples),
	}
	return samples, mean, detail
}

// perRun divides total by count, returning 0 when nothing contributed.
func perRun(total float64, count int) float64 {
	if count <= 0 {
		return 0
	}
	return total / float64(count)
}

// normalizeRisk lowercases and trims a risk label so that grouping is not
// sensitive to the caller's casing.
func normalizeRisk(risk string) string {
	return strings.ToLower(strings.TrimSpace(risk))
}

// normalizeTags lowercases, trims and deduplicates a tech stack while keeping
// the caller's order. Empty tags are dropped.
func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		normalized := strings.ToLower(strings.TrimSpace(tag))
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// matchTags reports whether a run is relevant to a requested tech stack. An
// empty request matches every run; otherwise the run must share at least one
// tag with the request, because a run that only touched the same language is
// still evidence for that language.
func matchTags(request, have []string) bool {
	want := normalizeTags(request)
	if len(want) == 0 {
		return true
	}
	if len(have) == 0 {
		return false
	}
	index := make(map[string]struct{}, len(have))
	for _, tag := range have {
		index[tag] = struct{}{}
	}
	for _, tag := range want {
		if _, ok := index[tag]; ok {
			return true
		}
	}
	return false
}
