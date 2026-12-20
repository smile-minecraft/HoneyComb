package llm

import "strings"

// CatalogPricingFor returns the published list price of a model in catalog.
//
// providerID may be empty, in which case modelID is searched across every
// provider. A modelID written as "provider/model" is split into its parts when
// the catalog knows that provider. Matching prefers an exact model ID and then
// the longest model ID that prefixes the requested one, so dated snapshots
// such as claude-sonnet-4-5-20250929 inherit the price of claude-sonnet-4-5.
//
// The boolean reports whether a model with at least one non zero price was
// found. Catalog entries without a price are skipped so a caller can fall back
// to the static price table instead of estimating a paid request at zero.
func CatalogPricingFor(catalog *ModelsDevCatalog, providerID, modelID string) (Pricing, bool) {
	if catalog == nil {
		return Pricing{}, false
	}
	provider := strings.ToLower(strings.TrimSpace(providerID))
	model := strings.ToLower(strings.TrimSpace(modelID))
	if model == "" {
		return Pricing{}, false
	}
	if provider == "" {
		if splitProvider, splitModel, ok := splitCatalogModelRef(model); ok {
			if _, found := catalog.Provider(splitProvider); found {
				provider, model = splitProvider, splitModel
			}
		}
	}
	if provider != "" {
		entry, ok := catalog.Provider(provider)
		if !ok {
			return Pricing{}, false
		}
		return matchCatalogPrice(entry.Models, model)
	}
	return matchCatalogPriceAnyProvider(catalog, model)
}

// EstimateCatalogCostUSD returns the estimated request cost in USD for the
// catalog model named by providerID and modelID. It mirrors EstimateCostUSD:
// cached prompt tokens are charged at the cache rate and excluded from the
// input rate, and a model without a known price estimates to zero.
func EstimateCatalogCostUSD(catalog *ModelsDevCatalog, providerID, modelID string, usage Usage) float64 {
	price, ok := CatalogPricingFor(catalog, providerID, modelID)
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

// matchCatalogPriceAnyProvider resolves a model across every provider. An
// exact model ID wins over a snapshot prefix and, among equally good matches,
// the provider that sorts first wins so the result is deterministic.
func matchCatalogPriceAnyProvider(catalog *ModelsDevCatalog, model string) (Pricing, bool) {
	providers := catalog.Providers()
	for _, provider := range providers {
		for _, entry := range provider.Models {
			id := strings.ToLower(strings.TrimSpace(entry.ID))
			if id == "" || entry.Cost.isZero() {
				continue
			}
			if id == model {
				return entry.Cost, true
			}
		}
	}
	for _, provider := range providers {
		if price, ok := matchCatalogPricePrefix(provider.Models, model); ok {
			return price, true
		}
	}
	return Pricing{}, false
}

// matchCatalogPrice resolves model inside one provider's model list.
func matchCatalogPrice(models []CatalogModel, model string) (Pricing, bool) {
	var best Pricing
	bestLength := 0
	for _, entry := range models {
		id := strings.ToLower(strings.TrimSpace(entry.ID))
		if id == "" || entry.Cost.isZero() {
			continue
		}
		if id == model {
			return entry.Cost, true
		}
		if len(id) > bestLength && strings.HasPrefix(model, id) {
			bestLength, best = len(id), entry.Cost
		}
	}
	if bestLength == 0 {
		return Pricing{}, false
	}
	return best, true
}

// matchCatalogPricePrefix resolves model against the longest model ID that
// prefixes it.
func matchCatalogPricePrefix(models []CatalogModel, model string) (Pricing, bool) {
	var best Pricing
	bestLength := 0
	for _, entry := range models {
		id := strings.ToLower(strings.TrimSpace(entry.ID))
		if id == "" || entry.Cost.isZero() || len(id) <= bestLength {
			continue
		}
		if strings.HasPrefix(model, id) {
			bestLength, best = len(id), entry.Cost
		}
	}
	if bestLength == 0 {
		return Pricing{}, false
	}
	return best, true
}

// splitCatalogModelRef splits a "provider/model" reference. It reports false
// when the reference carries no provider prefix.
func splitCatalogModelRef(ref string) (provider, model string, ok bool) {
	prefix, rest, found := strings.Cut(ref, "/")
	if !found {
		return "", "", false
	}
	prefix = strings.TrimSpace(prefix)
	rest = strings.TrimSpace(rest)
	if prefix == "" || rest == "" {
		return "", "", false
	}
	return prefix, rest, true
}

// isZero reports whether the pricing carries no published price at all.
func (p Pricing) isZero() bool {
	return p.InputPerMTok == 0 &&
		p.CacheReadPerMTok == 0 &&
		p.CacheWritePerMTok == 0 &&
		p.OutputPerMTok == 0
}
