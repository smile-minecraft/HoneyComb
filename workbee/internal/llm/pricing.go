package llm

import "strings"

// Pricing lists USD prices per million tokens for one model.
type Pricing struct {
	// InputPerMTok is the price of uncached prompt tokens.
	InputPerMTok float64
	// CacheReadPerMTok is the price of prompt tokens served from the cache.
	CacheReadPerMTok float64
	// CacheWritePerMTok is the price of prompt tokens written to the cache.
	CacheWritePerMTok float64
	// OutputPerMTok is the price of completion tokens.
	OutputPerMTok float64
}

// pricingTable maps a normalized model prefix to its published list price.
// Providers price dated snapshot models identically, so PricingFor matches the
// longest table key that prefixes the requested model.
var pricingTable = map[string]Pricing{
	"gpt-4.1":      {InputPerMTok: 2.00, CacheReadPerMTok: 0.50, OutputPerMTok: 8.00},
	"gpt-4.1-mini": {InputPerMTok: 0.40, CacheReadPerMTok: 0.10, OutputPerMTok: 1.60},
	"gpt-4.1-nano": {InputPerMTok: 0.10, CacheReadPerMTok: 0.025, OutputPerMTok: 0.40},
	"gpt-4o":       {InputPerMTok: 2.50, CacheReadPerMTok: 1.25, OutputPerMTok: 10.00},
	"gpt-4o-mini":  {InputPerMTok: 0.15, CacheReadPerMTok: 0.075, OutputPerMTok: 0.60},

	"claude-sonnet-4-5": {InputPerMTok: 3.00, CacheReadPerMTok: 0.30, CacheWritePerMTok: 3.75, OutputPerMTok: 15.00},
	"claude-haiku-4-5":  {InputPerMTok: 1.00, CacheReadPerMTok: 0.10, CacheWritePerMTok: 1.25, OutputPerMTok: 5.00},
	"claude-opus-4-1":   {InputPerMTok: 15.00, CacheReadPerMTok: 1.50, CacheWritePerMTok: 18.75, OutputPerMTok: 75.00},
	"claude-3-5-haiku":  {InputPerMTok: 0.80, CacheReadPerMTok: 0.08, CacheWritePerMTok: 1.00, OutputPerMTok: 4.00},

	"gemini-2.5-pro":        {InputPerMTok: 1.25, CacheReadPerMTok: 0.31, OutputPerMTok: 10.00},
	"gemini-2.5-flash":      {InputPerMTok: 0.30, CacheReadPerMTok: 0.03, OutputPerMTok: 2.50},
	"gemini-2.5-flash-lite": {InputPerMTok: 0.10, CacheReadPerMTok: 0.01, OutputPerMTok: 0.40},
	"gemini-2.0-flash":      {InputPerMTok: 0.10, CacheReadPerMTok: 0.025, OutputPerMTok: 0.40},
}

// PricingFor returns the list price of model. It matches an exact table entry
// first and then the longest table key that prefixes model, so dated snapshots
// such as claude-sonnet-4-5-20250929 price like their base model.
func PricingFor(model string) (Pricing, bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return Pricing{}, false
	}
	if price, ok := pricingTable[name]; ok {
		return price, true
	}
	var (
		bestKey   string
		bestPrice Pricing
	)
	for key, price := range pricingTable {
		if len(key) > len(bestKey) && strings.HasPrefix(name, key) {
			bestKey, bestPrice = key, price
		}
	}
	if bestKey == "" {
		return Pricing{}, false
	}
	return bestPrice, true
}

// EstimateCostUSD returns the estimated request cost in USD for model and
// usage. Cached prompt tokens are charged at the cache rate and excluded from
// the input rate. Models without a known price estimate to zero.
func EstimateCostUSD(model string, usage Usage) float64 {
	price, ok := PricingFor(model)
	if !ok {
		return 0
	}
	const perMillion = 1_000_000.0
	total := float64(usage.UncachedInputTokens()) * price.InputPerMTok
	total += float64(usage.CacheReadTokens) * price.CacheReadPerMTok
	total += float64(usage.CacheWriteTokens) * price.CacheWritePerMTok
	total += float64(usage.OutputTokens) * price.OutputPerMTok
	return total / perMillion
}
