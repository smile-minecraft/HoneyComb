package eval

import (
	"math"
	"testing"
)

func TestNormalQuantile(t *testing.T) {
	tests := []struct {
		name       string
		confidence float64
		want       float64
	}{
		{name: "two sided 95 percent", confidence: 0.95, want: 1.959963985},
		{name: "two sided 90 percent", confidence: 0.90, want: 1.644853627},
		{name: "two sided 99 percent", confidence: 0.99, want: 2.575829304},
		{name: "zero confidence falls back to the default", confidence: 0, want: 1.959963985},
		{name: "negative confidence falls back to the default", confidence: -1, want: 1.959963985},
		{name: "full confidence falls back to the default", confidence: 1, want: 1.959963985},
		{name: "not a number falls back to the default", confidence: math.NaN(), want: 1.959963985},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertNear(t, "normalQuantile", normalQuantile(tt.confidence), tt.want, 1e-5)
		})
	}
}

func TestWilsonIntervalExactValues(t *testing.T) {
	tests := []struct {
		name       string
		estimate   float64
		samples    int
		confidence float64
		wantLow    float64
		wantHigh   float64
	}{
		{
			name:       "half of one hundred observations",
			estimate:   0.5,
			samples:    100,
			confidence: 0.95,
			wantLow:    40.3832,
			wantHigh:   59.6168,
		},
		{
			name:       "two thirds from a single observation",
			estimate:   2.0 / 3.0,
			samples:    1,
			confidence: 0.95,
			wantLow:    9.4186,
			wantHigh:   97.4664,
		},
		{
			name:       "two percent from one hundred observations",
			estimate:   0.02,
			samples:    100,
			confidence: 0.95,
			wantLow:    0.5502,
			wantHigh:   7.0012,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ci := wilsonInterval(tt.estimate, tt.samples, tt.confidence)
			assertNear(t, "low", ci.Low, tt.wantLow, 0.01)
			assertNear(t, "high", ci.High, tt.wantHigh, 0.01)
			if ci.Samples != tt.samples {
				t.Fatalf("ci.Samples = %d, want %d", ci.Samples, tt.samples)
			}
			assertNear(t, "level", ci.Level, tt.confidence, 1e-12)
		})
	}
}

func TestWilsonIntervalProperties(t *testing.T) {
	tests := []struct {
		name     string
		estimate float64
		samples  int
	}{
		{name: "no samples", estimate: 0.5, samples: 0},
		{name: "negative samples", estimate: 0.5, samples: -3},
		{name: "certain success", estimate: 1, samples: 5},
		{name: "certain failure", estimate: 0, samples: 5},
		{name: "out of range estimate above", estimate: 4, samples: 7},
		{name: "out of range estimate below", estimate: -4, samples: 7},
		{name: "not a number estimate", estimate: math.NaN(), samples: 7},
		{name: "midpoint", estimate: 0.5, samples: 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ci := wilsonInterval(tt.estimate, tt.samples, defaultConfidence)
			assertFinite(t, "low", ci.Low)
			assertFinite(t, "high", ci.High)
			if ci.Low < 0 || ci.High > 100 {
				t.Fatalf("interval [%g, %g] leaves the 0-100 range", ci.Low, ci.High)
			}
			if ci.Low > ci.High {
				t.Fatalf("interval [%g, %g] is inverted", ci.Low, ci.High)
			}
			if tt.samples <= 0 {
				assertNear(t, "low with no samples", ci.Low, 0, 1e-12)
				assertNear(t, "high with no samples", ci.High, 100, 1e-12)
				if ci.Samples != 0 {
					t.Fatalf("ci.Samples = %d, want 0", ci.Samples)
				}
				return
			}
			// A clamped estimate is always bracketed by its interval, up to
			// the rounding of a boundary that lands exactly on zero.
			estimate := clamp01(tt.estimate) * 100
			if estimate < ci.Low-1e-9 || estimate > ci.High+1e-9 {
				t.Fatalf("interval [%g, %g] does not contain the estimate %g", ci.Low, ci.High, estimate)
			}
		})
	}
}

func TestWilsonIntervalNarrowsWithSamples(t *testing.T) {
	previous := 100.0
	for _, samples := range []int{2, 5, 20, 80, 320} {
		width := wilsonInterval(0.7, samples, defaultConfidence).Width()
		if width >= previous {
			t.Fatalf("width at %d samples = %g, want it narrower than %g", samples, width, previous)
		}
		previous = width
	}
}

func TestShrink(t *testing.T) {
	tests := []struct {
		name     string
		mean     float64
		samples  int
		prior    float64
		strength float64
		want     float64
	}{
		{name: "single perfect observation", mean: 1, samples: 1, prior: 0.5, strength: 2, want: 2.0 / 3.0},
		{name: "single average observation", mean: 0.5, samples: 1, prior: 0.5, strength: 2, want: 0.5},
		{name: "single failing observation", mean: 0, samples: 1, prior: 0.5, strength: 2, want: 1.0 / 3.0},
		{name: "hundred perfect observations", mean: 1, samples: 100, prior: 0.5, strength: 2, want: 101.0 / 102.0},
		{name: "no samples yields the prior", mean: 0, samples: 0, prior: 0.5, strength: 2, want: 0.5},
		{name: "no samples and no prior strength", mean: 0, samples: 0, prior: 0.25, strength: 0, want: 0.25},
		{name: "zero strength disables shrinkage", mean: 0.8, samples: 5, prior: 0.5, strength: 0, want: 0.8},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shrink(tt.mean, tt.samples, tt.prior, tt.strength)
			assertNear(t, "shrink", got, tt.want, 1e-12)
			if got < math.Min(tt.mean, tt.prior)-1e-12 || got > math.Max(tt.mean, tt.prior)+1e-12 {
				t.Fatalf("shrink = %g is outside the range spanned by mean %g and prior %g", got, tt.mean, tt.prior)
			}
		})
	}
}

func TestPercentileRanks(t *testing.T) {
	tests := []struct {
		name   string
		values []float64
		want   []float64
	}{
		{name: "no values", values: nil, want: []float64{}},
		{name: "single value is neutral", values: []float64{7}, want: []float64{0.5}},
		{name: "ascending values", values: []float64{10, 20, 30}, want: []float64{0, 0.5, 1}},
		{name: "descending values", values: []float64{30, 20, 10}, want: []float64{1, 0.5, 0}},
		{name: "all values equal", values: []float64{5, 5, 5}, want: []float64{0.5, 0.5, 0.5}},
		{name: "ties share the average rank", values: []float64{1, 2, 2, 3}, want: []float64{0, 0.5, 0.5, 1}},
		// A NaN is ranked neutrally and is skipped when the other values are
		// ranked, so it still occupies a slot in the span.
		{name: "not a number is neutral", values: []float64{1, math.NaN(), 3}, want: []float64{0, 0.5, 0.5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := percentileRanks(tt.values)
			if len(got) != len(tt.want) {
				t.Fatalf("percentileRanks(%v) has %d entries, want %d", tt.values, len(got), len(tt.want))
			}
			for i := range tt.want {
				assertNear(t, "rank", got[i], tt.want[i], 1e-9)
			}
		})
	}
}

func TestClamp01(t *testing.T) {
	tests := []struct {
		name string
		in   float64
		want float64
	}{
		{name: "not a number", in: math.NaN(), want: 0},
		{name: "negative infinity", in: math.Inf(-1), want: 0},
		{name: "positive infinity", in: math.Inf(1), want: 1},
		{name: "below zero", in: -0.5, want: 0},
		{name: "above one", in: 1.5, want: 1},
		{name: "inside the range", in: 0.4, want: 0.4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertNear(t, "clamp01", clamp01(tt.in), tt.want, 1e-12)
		})
	}
}

func TestNonNegativeSanitisesAndCounts(t *testing.T) {
	anomalies := 0
	if got := nonNegative(7, &anomalies); got != 7 {
		t.Fatalf("nonNegative(7) = %d, want 7", got)
	}
	if anomalies != 0 {
		t.Fatalf("anomalies = %d after a valid counter, want 0", anomalies)
	}
	if got := nonNegative(-7, &anomalies); got != 0 {
		t.Fatalf("nonNegative(-7) = %d, want 0", got)
	}
	if anomalies != 1 {
		t.Fatalf("anomalies = %d after a negative counter, want 1", anomalies)
	}
	if got := nonNegativeFloat(-0.5, &anomalies); got != 0 {
		t.Fatalf("nonNegativeFloat(-0.5) = %g, want 0", got)
	}
	if anomalies != 2 {
		t.Fatalf("anomalies = %d after a negative float, want 2", anomalies)
	}
}
