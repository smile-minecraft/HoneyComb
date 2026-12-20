package llm

import (
	"strings"
	"sync"
)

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

// pricingCatalogGuard serializes access to the Models.dev catalog PricingFor
// consults before the static table, so a caller may swap it while other
// goroutines price a request.
var pricingCatalogGuard struct {
	mu      sync.RWMutex
	catalog *ModelsDevCatalog
}

// SetDefaultPricingCatalog installs the Models.dev catalog PricingFor consults
// before the static price table. A nil catalog resets it to
// DefaultModelsDevSeed, which is what a fresh process uses. It is safe to call
// concurrently with PricingFor.
func SetDefaultPricingCatalog(c *ModelsDevCatalog) {
	pricingCatalogGuard.mu.Lock()
	defer pricingCatalogGuard.mu.Unlock()
	if c == nil {
		pricingCatalogGuard.catalog = defaultModelsDevSeedCatalog()
		return
	}
	pricingCatalogGuard.catalog = c
}

// defaultPricingCatalog returns the catalog PricingFor consults first.
func defaultPricingCatalog() *ModelsDevCatalog {
	pricingCatalogGuard.mu.RLock()
	defer pricingCatalogGuard.mu.RUnlock()
	if pricingCatalogGuard.catalog != nil {
		return pricingCatalogGuard.catalog
	}
	return defaultModelsDevSeedCatalog()
}

// PricingFor returns the list price of model.
//
// The Models.dev catalog is consulted first, so a provider price published by
// the catalog supersedes the static table. The static table still answers for
// models the catalog does not publish, and it also wins when it matches a
// strictly longer model ID than the catalog does: the catalog keys prices by
// base model, so "gpt-4.1" would otherwise swallow the cheaper
// gpt-4.1-mini-2025-04-14 snapshot. Both sources match an exact model ID first
// and then the longest model ID that prefixes the request, so dated snapshots
// such as claude-sonnet-4-5-20250929 price like their base model.
func PricingFor(model string) (Pricing, bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return Pricing{}, false
	}
	catalogPrice, catalogKey, catalogOK := catalogPriceFor(defaultPricingCatalog(), "", name)
	staticKey, staticPrice, staticOK := staticPriceFor(name)
	switch {
	case catalogOK && staticOK:
		if len(staticKey) > len(catalogKey) {
			return staticPrice, true
		}
		return catalogPrice, true
	case catalogOK:
		return catalogPrice, true
	case staticOK:
		return staticPrice, true
	default:
		return Pricing{}, false
	}
}

// PricingForProvider returns the list price of a model of one provider. The
// catalog entry of providerID answers first; when the catalog does not publish
// the provider or the model, the lookup falls back to PricingFor so a provider
// the catalog does not know still gets the static table price. An empty
// providerID behaves like PricingFor.
func PricingForProvider(providerID, model string) (Pricing, bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return Pricing{}, false
	}
	if provider := strings.TrimSpace(providerID); provider != "" {
		if price, ok := CatalogPricingFor(defaultPricingCatalog(), provider, name); ok {
			return price, true
		}
	}
	return PricingFor(name)
}

// staticPriceFor resolves name against the static price table and reports the
// table key that matched.
func staticPriceFor(name string) (string, Pricing, bool) {
	if price, ok := pricingTable[name]; ok {
		return name, price, true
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
		return "", Pricing{}, false
	}
	return bestKey, bestPrice, true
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
