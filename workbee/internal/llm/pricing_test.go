package llm

import (
	"math"
	"sync"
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

// pricingCatalogFixture publishes a model the static table does not know and
// reprices a model the static table does. The prices are deliberately far from
// the static ones so a test cannot pass by accident.
const pricingCatalogFixture = `{
  "acme": {
    "id": "acme",
    "name": "Acme",
    "api": "https://api.acme.example/v1",
    "models": {
      "acme-model": {
        "id": "acme-model",
        "name": "Acme Model",
        "cost": {"input": 3.5, "output": 9.5, "cache_read": 1.25}
      }
    }
  },
  "anthropic": {
    "id": "anthropic",
    "name": "Anthropic",
    "api": "https://api.anthropic.com/v1",
    "models": {
      "claude-3-5-haiku": {
        "id": "claude-3-5-haiku",
        "name": "Claude 3.5 Haiku",
        "cost": {"input": 0.5, "output": 2, "cache_read": 0.05}
      }
    }
  }
}`

// TestPricingForCatalogPriority checks that a catalog installed through
// SetDefaultPricingCatalog answers first, and that resetting it restores the
// built-in seed.
func TestPricingForCatalogPriority(t *testing.T) {
	SetDefaultPricingCatalog(mustParseModelsDevCatalog(t, pricingCatalogFixture))
	t.Cleanup(func() { SetDefaultPricingCatalog(nil) })

	price, ok := PricingFor("acme-model")
	if !ok {
		t.Fatal("PricingFor(acme-model) = not found, want the catalog price")
	}
	want := Pricing{InputPerMTok: 3.5, CacheReadPerMTok: 1.25, OutputPerMTok: 9.5}
	if price != want {
		t.Errorf("PricingFor(acme-model) = %+v, want %+v", price, want)
	}
	if got := EstimateCostUSD("acme-model", Usage{InputTokens: 1_000_000}); math.Abs(got-3.5) > 1e-9 {
		t.Errorf("EstimateCostUSD(acme-model) = %v, want 3.5", got)
	}

	// A model both sources know takes the catalog price, because the catalog is
	// the live source the static table stands in for.
	overridden, ok := PricingFor("claude-3-5-haiku")
	if !ok {
		t.Fatal("PricingFor(claude-3-5-haiku) = not found, want the catalog price")
	}
	if overridden.InputPerMTok != 0.5 || overridden.OutputPerMTok != 2 {
		t.Errorf("PricingFor(claude-3-5-haiku) = %+v, want the catalog price", overridden)
	}

	// A provider the installed catalog does not publish still prices from the
	// static table, and a model neither source knows is still unknown.
	seedOnly, ok := PricingFor("gpt-4.1")
	if !ok || seedOnly.InputPerMTok != 2.00 {
		t.Errorf("PricingFor(gpt-4.1) = %+v (ok=%t), want the static table price", seedOnly, ok)
	}
	if _, ok := PricingFor("mystery-model-1"); ok {
		t.Error("PricingFor(mystery-model-1) = found, want unknown")
	}

	// Resetting restores the built-in seed, which no longer knows acme-model.
	SetDefaultPricingCatalog(nil)
	if _, ok := PricingFor("acme-model"); ok {
		t.Error("PricingFor(acme-model) = found after reset, want unknown")
	}
	if price, ok := PricingFor("claude-3-5-haiku"); !ok || price.InputPerMTok != 0.80 {
		t.Errorf("PricingFor(claude-3-5-haiku) after reset = %+v (ok=%t), want the static table price", price, ok)
	}
}

// TestPricingForKeepsStaticPrecision checks that a base model price the catalog
// publishes does not swallow a cheaper snapshot the static table knows better.
func TestPricingForKeepsStaticPrecision(t *testing.T) {
	// The built-in seed prices gpt-4.1, so the static table's gpt-4.1-mini entry
	// is what keeps the mini snapshot correct.
	price, ok := PricingFor("gpt-4.1-mini-2025-04-14")
	if !ok {
		t.Fatal("PricingFor(gpt-4.1-mini-2025-04-14) = not found")
	}
	if price.InputPerMTok != 0.40 {
		t.Errorf("PricingFor(gpt-4.1-mini-2025-04-14) = %+v, want the gpt-4.1-mini price", price)
	}
}

// TestPricingForProvider checks the provider qualified lookup and its fallback.
func TestPricingForProvider(t *testing.T) {
	SetDefaultPricingCatalog(mustParseModelsDevCatalog(t, pricingCatalogFixture))
	t.Cleanup(func() { SetDefaultPricingCatalog(nil) })

	price, ok := PricingForProvider("acme", "acme-model")
	if !ok || price.InputPerMTok != 3.5 {
		t.Errorf("PricingForProvider(acme, acme-model) = %+v (ok=%t), want the catalog price", price, ok)
	}
	if price, ok := PricingForProvider("acme", "gpt-4.1"); !ok || price.InputPerMTok != 2.00 {
		t.Errorf("PricingForProvider(acme, gpt-4.1) = %+v (ok=%t), want the fallback price", price, ok)
	}
	if price, ok := PricingForProvider("", "claude-3-5-haiku"); !ok || price.InputPerMTok != 0.5 {
		t.Errorf("PricingForProvider with no provider, claude-3-5-haiku = %+v (ok=%t), want the provider agnostic lookup", price, ok)
	}
	if _, ok := PricingForProvider("acme", ""); ok {
		t.Error("PricingForProvider with an empty model = found, want unknown")
	}
	if _, ok := PricingForProvider("acme", "mystery-model-1"); ok {
		t.Error("PricingForProvider(acme, mystery-model-1) = found, want unknown")
	}
}

// TestPricingCatalogConcurrentUse checks that swapping the catalog while other
// goroutines price a request is safe.
func TestPricingCatalogConcurrentUse(t *testing.T) {
	catalog := mustParseModelsDevCatalog(t, pricingCatalogFixture)
	SetDefaultPricingCatalog(catalog)
	t.Cleanup(func() { SetDefaultPricingCatalog(nil) })

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < 200; round++ {
				if worker%3 == 0 {
					if round%2 == 0 {
						SetDefaultPricingCatalog(catalog)
					} else {
						SetDefaultPricingCatalog(nil)
					}
					continue
				}
				if _, ok := PricingFor("gpt-4.1"); !ok {
					t.Error("PricingFor(gpt-4.1) = not found")
					return
				}
				if _, ok := PricingForProvider("anthropic", "claude-sonnet-4-5"); !ok {
					t.Error("PricingForProvider(anthropic, claude-sonnet-4-5) = not found")
					return
				}
			}
		}(worker)
	}
	wg.Wait()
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
