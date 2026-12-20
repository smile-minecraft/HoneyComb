package llm

import (
	"math"
	"testing"
)

// catalogPricingTestCatalog builds a small catalog covering exact IDs, dated
// snapshots, a "provider/model" reference, a cross provider lookup and a model
// the catalog lists without a price.
func catalogPricingTestCatalog() *ModelsDevCatalog {
	return NewModelsDevCatalog([]CatalogProvider{
		{
			ID: "alpha", Name: "Alpha",
			Models: []CatalogModel{
				{ID: "snapshot-model", Cost: Pricing{InputPerMTok: 1.00, OutputPerMTok: 2.00}},
			},
		},
		{
			ID: "beta", Name: "Beta",
			Models: []CatalogModel{
				{ID: "snapshot-model-2025", Cost: Pricing{InputPerMTok: 5.00, OutputPerMTok: 6.00}},
			},
		},
		{
			ID: "anthropic", Name: "Anthropic",
			Models: []CatalogModel{
				{ID: "claude-sonnet-4-5", Cost: Pricing{InputPerMTok: 3.00, CacheReadPerMTok: 0.30, CacheWritePerMTok: 3.75, OutputPerMTok: 15.00}},
				{ID: "claude-haiku-4-5", Cost: Pricing{InputPerMTok: 1.00, CacheReadPerMTok: 0.10, CacheWritePerMTok: 1.25, OutputPerMTok: 5.00}},
			},
		},
		{
			ID: "openai", Name: "OpenAI",
			Models: []CatalogModel{
				{ID: "gpt-5", Cost: Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, OutputPerMTok: 10.00}},
				{ID: "gpt-5-mini", Cost: Pricing{InputPerMTok: 0.25, CacheReadPerMTok: 0.025, OutputPerMTok: 2.00}},
			},
		},
		{
			ID: "deepseek", Name: "DeepSeek",
			Models: []CatalogModel{
				{ID: "deepseek-chat", Cost: Pricing{InputPerMTok: 0.28, CacheReadPerMTok: 0.028, OutputPerMTok: 0.42}},
			},
		},
		{
			ID: "freebie", Name: "Freebie",
			Models: []CatalogModel{{ID: "free-model"}},
		},
	})
}

// pricingEqual compares two prices with a tolerance that hides float noise.
func pricingEqual(a, b Pricing) bool {
	const tolerance = 1e-9
	return math.Abs(a.InputPerMTok-b.InputPerMTok) < tolerance &&
		math.Abs(a.CacheReadPerMTok-b.CacheReadPerMTok) < tolerance &&
		math.Abs(a.CacheWritePerMTok-b.CacheWritePerMTok) < tolerance &&
		math.Abs(a.OutputPerMTok-b.OutputPerMTok) < tolerance
}

// TestCatalogPricingFor checks every lookup shape and failure mode.
func TestCatalogPricingFor(t *testing.T) {
	catalog := catalogPricingTestCatalog()

	gpt5 := Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, OutputPerMTok: 10.00}
	gpt5Mini := Pricing{InputPerMTok: 0.25, CacheReadPerMTok: 0.025, OutputPerMTok: 2.00}
	sonnet := Pricing{InputPerMTok: 3.00, CacheReadPerMTok: 0.30, CacheWritePerMTok: 3.75, OutputPerMTok: 15.00}
	haiku := Pricing{InputPerMTok: 1.00, CacheReadPerMTok: 0.10, CacheWritePerMTok: 1.25, OutputPerMTok: 5.00}
	deepseek := Pricing{InputPerMTok: 0.28, CacheReadPerMTok: 0.028, OutputPerMTok: 0.42}
	beta := Pricing{InputPerMTok: 5.00, OutputPerMTok: 6.00}
	alpha := Pricing{InputPerMTok: 1.00, OutputPerMTok: 2.00}

	cases := []struct {
		name       string
		providerID string
		modelID    string
		want       Pricing
		found      bool
	}{
		{"exact", "openai", "gpt-5", gpt5, true},
		{"case insensitive", "OpenAI", "GPT-5", gpt5, true},
		{"padded", " openai ", " gpt-5 ", gpt5, true},
		{"dated snapshot", "anthropic", "claude-sonnet-4-5-20250929", sonnet, true},
		{"longest prefix wins", "openai", "gpt-5-mini-20250901", gpt5Mini, true},
		{"other snapshot", "anthropic", "claude-haiku-4-5-20251015", haiku, true},
		{"provider model ref", "", "anthropic/claude-sonnet-4-5", sonnet, true},
		{"provider model ref snapshot", "", "openai/gpt-5-mini-20250901", gpt5Mini, true},
		{"provider model ref of another provider", "", "anthropic/claude-haiku-4-5", haiku, true},
		{"cross provider", "", "deepseek-chat", deepseek, true},
		{"cross provider exact beats prefix", "", "snapshot-model-2025", beta, true},
		{"scoped prefix", "alpha", "snapshot-model-2025", alpha, true},
		{"unpriced model", "freebie", "free-model", Pricing{}, false},
		{"unpriced cross provider", "", "free-model", Pricing{}, false},
		{"scoped lookup does not fall back", "openai", "deepseek-chat", Pricing{}, false},
		{"unknown provider", "missing", "gpt-5", Pricing{}, false},
		{"unknown model", "openai", "gpt-4o", Pricing{}, false},
		{"unknown provider prefix", "", "missing/gpt-5", Pricing{}, false},
		{"empty model", "openai", "", Pricing{}, false},
		{"empty provider and model", "", "", Pricing{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			price, ok := CatalogPricingFor(catalog, tc.providerID, tc.modelID)
			if ok != tc.found {
				t.Fatalf("CatalogPricingFor(%q, %q) found = %t, want %t", tc.providerID, tc.modelID, ok, tc.found)
			}
			if !pricingEqual(price, tc.want) {
				t.Fatalf("CatalogPricingFor(%q, %q) = %+v, want %+v", tc.providerID, tc.modelID, price, tc.want)
			}
		})
	}

	if _, ok := CatalogPricingFor(nil, "openai", "gpt-5"); ok {
		t.Error("a nil catalog reported a price")
	}

	// A catalog parsed from a document resolves priced models the same way.
	parsed, err := ParseModelsDevCatalog([]byte(modelsDevV1Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}
	parsedGPT5 := Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, CacheWritePerMTok: 0.5, OutputPerMTok: 10.00}
	if price, ok := CatalogPricingFor(parsed, "openai", "gpt-5-2025-08-07"); !ok || !pricingEqual(price, parsedGPT5) {
		t.Errorf("parsed catalog price = %+v (ok=%t), want %+v", price, ok, parsedGPT5)
	}
	if price, ok := CatalogPricingFor(parsed, "", "anthropic/claude-sonnet-4-5-20250929"); !ok || price.CacheWritePerMTok != 3.75 {
		t.Errorf("parsed catalog cross provider price = %+v (ok=%t)", price, ok)
	}
}

// TestCatalogPricingEstimateCostUSD checks the cost arithmetic, including the
// cached prompt token split, and that the dynamic estimate matches the static
// table for a model both publish.
func TestCatalogPricingEstimateCostUSD(t *testing.T) {
	catalog := catalogPricingTestCatalog()

	// 1M prompt tokens of which 200k were cache reads and 100k cache writes,
	// plus 500k completion tokens.
	usage := Usage{
		InputTokens:      1_000_000,
		CacheReadTokens:  200_000,
		CacheWriteTokens: 100_000,
		OutputTokens:     500_000,
	}

	cases := []struct {
		name       string
		providerID string
		modelID    string
		usage      Usage
		want       float64
	}{
		// 700k uncached at 1.25, 200k cache reads at 0.125, free cache writes,
		// 500k output at 10.
		{"openai gpt-5", "openai", "gpt-5", usage, 0.875 + 0.025 + 0 + 5.0},
		// 700k uncached at 3, 200k at 0.3, 100k cache writes at 3.75, 500k at 15.
		{"anthropic sonnet", "anthropic", "claude-sonnet-4-5", usage, 2.1 + 0.06 + 0.375 + 7.5},
		{"dated snapshot", "anthropic", "claude-sonnet-4-5-20250929", usage, 2.1 + 0.06 + 0.375 + 7.5},
		{"cross provider", "", "deepseek-chat", Usage{InputTokens: 1000, OutputTokens: 100}, 0.00028 + 0.000042},
		{"provider model ref", "", "anthropic/claude-haiku-4-5", Usage{InputTokens: 2000, OutputTokens: 500}, 0.002 + 0.0025},
		{"cached only", "openai", "gpt-5", Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000}, 0.125},
		{"zero usage", "openai", "gpt-5", Usage{}, 0},
		{"unknown model", "openai", "gpt-4o", usage, 0},
		{"unpriced model", "freebie", "free-model", usage, 0},
		{"unknown provider", "missing", "gpt-5", usage, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EstimateCatalogCostUSD(catalog, tc.providerID, tc.modelID, tc.usage)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("EstimateCatalogCostUSD(%q, %q) = %v, want %v", tc.providerID, tc.modelID, got, tc.want)
			}
		})
	}

	if got := EstimateCatalogCostUSD(nil, "openai", "gpt-5", usage); got != 0 {
		t.Errorf("nil catalog estimate = %v, want 0", got)
	}

	// The seed catalog and the static table must agree for a model both
	// publish, so a Wave 2 caller can fall back in either direction.
	seed := DefaultModelsDevSeed()
	shared := Usage{InputTokens: 12_000, CacheReadTokens: 4_000, OutputTokens: 3_000}
	static := EstimateCostUSD("gpt-4.1", shared)
	dynamic := EstimateCatalogCostUSD(seed, "openai", "gpt-4.1", shared)
	if static == 0 {
		t.Fatal("the static price table lost gpt-4.1")
	}
	if math.Abs(static-dynamic) > 1e-9 {
		t.Errorf("seed estimate %v disagrees with the static estimate %v", dynamic, static)
	}
}
