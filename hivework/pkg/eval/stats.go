package eval

import "math"

// Statistical helpers shared by the scorecard dimensions.
//
// Every dimension aggregates a bounded per-run score in the [0, 1] range. The
// sample sizes are small by nature: a role and tech stack rarely accumulates
// more than a handful of runs, and a brand new model may have none. Two
// safeguards keep the reported numbers honest in that regime:
//
//   - prior shrinkage mixes the observed mean towards a neutral prior so that
//     one lucky run cannot produce a perfect score, and
//   - the reported interval is a Wilson score interval, which stays inside the
//     bounded range and keeps a usable width when the sample is tiny.
const (
	// neutralMean is the prior value every shrunk dimension is pulled
	// towards. It is the midpoint of the dimension range, so a dimension
	// without evidence scores neither well nor badly.
	neutralMean = 0.5

	// defaultPriorStrength is the number of pseudo-observations taken from
	// neutralMean when a dimension mean is shrunk. A single observation is
	// pulled two thirds of the way to the neutral mean, while a hundred
	// observations are moved by about two percent.
	defaultPriorStrength = 2.0

	// defaultConfidence is the two-sided confidence level used when the caller
	// does not configure one.
	defaultConfidence = 0.95

	// maxNormalQuantile bounds the bisection search for the inverse normal
	// cumulative distribution function. A confidence of 1-1e-9 is reached far
	// below this bound.
	maxNormalQuantile = 8.0

	// quantileIterations is the number of bisection steps used to invert the
	// error function. The search interval is narrowed by 2^64 after that many
	// steps, which is well past float64 resolution.
	quantileIterations = 64
)

// ConfidenceInterval is a two-sided interval around a score, expressed on the
// same 0-100 scale as the score itself.
type ConfidenceInterval struct {
	// Low and High bracket the estimated score.
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	// Level is the confidence level of the interval, for example 0.95.
	Level float64 `json:"level"`
	// Samples is the number of observations behind the interval.
	Samples int `json:"samples"`
}

// Width returns the distance between High and Low.
func (c ConfidenceInterval) Width() float64 { return c.High - c.Low }

// Contains reports whether score falls inside the interval.
func (c ConfidenceInterval) Contains(score float64) bool {
	return score >= c.Low && score <= c.High
}

// normalQuantile returns the z value at which the standard normal cumulative
// distribution function reaches confidence, so that P(-z <= Z <= z) equals
// confidence.
//
// The inverse error function has no closed form, so the quantile is found by
// bisecting math.Erf, which is exact enough for an interval bound and keeps
// the package on the standard library. A confidence outside (0, 1) is treated
// as the default level.
func normalQuantile(confidence float64) float64 {
	if math.IsNaN(confidence) || confidence <= 0 || confidence >= 1 {
		confidence = defaultConfidence
	}
	low, high := 0.0, maxNormalQuantile
	for i := 0; i < quantileIterations; i++ {
		mid := (low + high) / 2
		if math.Erf(mid/math.Sqrt2) < confidence {
			low = mid
		} else {
			high = mid
		}
	}
	return (low + high) / 2
}

// wilsonInterval returns the Wilson score interval for a bounded estimate in
// the [0, 1] range, scaled to 0-100.
//
// The interval is centred on the reported estimate, which for this package is
// the shrunk dimension mean, and uses non-negative samples as the observation
// count. A non-positive sample count carries no information at all, so the
// interval covers the whole 0-100 range.
func wilsonInterval(estimate float64, samples int, confidence float64) ConfidenceInterval {
	if samples <= 0 {
		return ConfidenceInterval{Low: 0, High: 100, Level: confidence, Samples: 0}
	}
	p := clamp01(estimate)
	n := float64(samples)
	z := normalQuantile(confidence)
	z2 := z * z
	denom := 1 + z2/n
	center := (p + z2/(2*n)) / denom
	half := (z / denom) * math.Sqrt(p*(1-p)/n+z2/(4*n*n))
	return ConfidenceInterval{
		Low:     clamp01(center-half) * 100,
		High:    clamp01(center+half) * 100,
		Level:   confidence,
		Samples: samples,
	}
}

// shrink mixes an observed mean towards prior with priorStrength
// pseudo-observations. A non-positive priorStrength disables shrinkage and
// returns the observed mean unchanged, or prior when there are no samples.
func shrink(mean float64, samples int, prior, priorStrength float64) float64 {
	if samples <= 0 {
		return prior
	}
	if priorStrength <= 0 {
		return mean
	}
	n := float64(samples)
	return (mean*n + prior*priorStrength) / (n + priorStrength)
}

// clamp01 bounds v to the [0, 1] range, mapping NaN to 0.
func clamp01(v float64) float64 {
	switch {
	case math.IsNaN(v), v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

// percentileRanks returns the position of every value inside values, scaled to
// [0, 1], where the smallest value ranks 0 and the largest ranks 1.
//
// Equal values share the average of the ranks they span, so two runs with the
// same cost never rank arbitrarily against each other. A group with a single
// value ranks it 0.5 because there is nothing to compare it with, and a NaN
// value is likewise ranked 0.5 instead of silently sorting to one end.
func percentileRanks(values []float64) []float64 {
	ranks := make([]float64, len(values))
	if len(values) == 0 {
		return ranks
	}
	if len(values) == 1 {
		ranks[0] = 0.5
		return ranks
	}
	span := float64(len(values) - 1)
	for i, v := range values {
		if math.IsNaN(v) {
			ranks[i] = 0.5
			continue
		}
		less, equal := 0, 0
		for _, other := range values {
			switch {
			case math.IsNaN(other):
			case other < v:
				less++
			case other == v:
				equal++
			}
		}
		ranks[i] = (float64(less) + float64(equal-1)/2) / span
	}
	return ranks
}

// nonNegative converts a counter eligible for sanitising into a value that is
// safe to aggregate. A negative counter is a corrupted record rather than a
// small measurement, so it is clamped to zero and counted as an anomaly.
func nonNegative(value int64, anomalies *int) int64 {
	if value < 0 {
		*anomalies++
		return 0
	}
	return value
}

// nonNegativeFloat is the floating point counterpart of nonNegative.
func nonNegativeFloat(value float64, anomalies *int) float64 {
	if value < 0 {
		*anomalies++
		return 0
	}
	return value
}
