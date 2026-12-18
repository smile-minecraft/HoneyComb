package llm

import (
	"math"
	"testing"
)

func TestPricingFor(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		model     string
		want      Pricing
		wantFound bool
	}{
		{
			name:      "exact openai model",
			model:     "gpt-4.1",
			want:      Pricing{InputPerMTok: 2.00, CacheReadPerMTok: 0.50, OutputPerMTok: 8.00},
			wantFound: true,
		},
		{
			name:      "longest prefix wins",
			model:     "gpt-4.1-mini-2025-04-14",
			want:      Pricing{InputPerMTok: 0.40, CacheReadPerMTok: 0.10, OutputPerMTok: 1.60},
			wantFound: true,
		},
		{
			name:      "dated anthropic snapshot",
			model:     "claude-sonnet-4-5-20250929",
			want:      Pricing{InputPerMTok: 3.00, CacheReadPerMTok: 0.30, CacheWritePerMTok: 3.75, OutputPerMTok: 15.00},
			wantFound: true,
		},
		{
			name:      "case and space insensitive",
			model:     "  Gemini-2.5-Flash-001 ",
			want:      Pricing{InputPerMTok: 0.30, CacheReadPerMTok: 0.03, OutputPerMTok: 2.50},
			wantFound: true,
		},
		{
			name:      "unknown model",
			model:     "mystery-model-1",
			wantFound: false,
		},
		{
			name:      "empty model",
			model:     "   ",
			wantFound: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := PricingFor(tc.model)
			if ok != tc.wantFound {
				t.Fatalf("PricingFor(%q) found = %t, want %t", tc.model, ok, tc.wantFound)
			}
			if !ok {
				return
			}
			if got != tc.want {
				t.Errorf("PricingFor(%q) = %+v, want %+v", tc.model, got, tc.want)
			}
		})
	}
}

func TestEstimateCostUSD(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		model string
		usage Usage
		want  float64
	}{
		{
			name:  "openai with cached prompt tokens",
			model: "gpt-4.1",
			usage: Usage{InputTokens: 1_000_000, CacheReadTokens: 500_000, OutputTokens: 100_000},
			want:  1.00 + 0.25 + 0.80,
		},
		{
			name:  "anthropic snapshot with cache read and write",
			model: "claude-sonnet-4-5-20250929",
			usage: Usage{InputTokens: 1_000_000, CacheReadTokens: 200_000, CacheWriteTokens: 100_000, OutputTokens: 50_000},
			want:  2.10 + 0.06 + 0.375 + 0.75,
		},
		{
			name:  "gemini flash with cached content",
			model: "gemini-2.5-flash-001",
			usage: Usage{InputTokens: 2_000_000, CacheReadTokens: 1_000_000, OutputTokens: 500_000},
			want:  0.30 + 0.03 + 1.25,
		},
		{
			name:  "longest prefix selects the mini price",
			model: "gpt-4.1-mini-2025-04-14",
			usage: Usage{InputTokens: 1_000_000},
			want:  0.40,
		},
		{
			name:  "cached tokens cannot exceed input tokens",
			model: "gpt-4o-mini",
			usage: Usage{InputTokens: 100, CacheReadTokens: 500},
			want:  500 * 0.075 / 1_000_000,
		},
		{
			name:  "zero usage",
			model: "gpt-4.1",
			usage: Usage{},
			want:  0,
		},
		{
			name:  "unknown model estimates zero",
			model: "mystery-model-1",
			usage: Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := EstimateCostUSD(tc.model, tc.usage)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("EstimateCostUSD(%q, %+v) = %v, want %v", tc.model, tc.usage, got, tc.want)
			}
		})
	}
}

func TestUsageHelpers(t *testing.T) {
	t.Parallel()

	usage := Usage{InputTokens: 1_000_000, CacheReadTokens: 200_000, CacheWriteTokens: 100_000, OutputTokens: 50_000}
	if got := usage.UncachedInputTokens(); got != 700_000 {
		t.Errorf("UncachedInputTokens() = %d, want 700000", got)
	}
	if got := usage.TotalTokens(); got != 1_050_000 {
		t.Errorf("TotalTokens() = %d, want 1050000", got)
	}
	if usage.IsZero() {
		t.Error("IsZero() = true, want false")
	}

	overdrawn := Usage{InputTokens: 10, CacheReadTokens: 40}
	if got := overdrawn.UncachedInputTokens(); got != 0 {
		t.Errorf("UncachedInputTokens() with overdrawn cache = %d, want 0", got)
	}

	if !(Usage{}).IsZero() {
		t.Error("zero Usage reported IsZero() = false")
	}
}
