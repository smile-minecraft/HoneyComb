package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// CatalogAuthPolicy classifies how a provider from the Models.dev catalog may
// be authenticated. The classification is what lets a caller route a model to
// a direct client, to an ACP session, or to both.
type CatalogAuthPolicy string

// The catalog auth policies a provider may be classified as.
const (
	// CatalogAuthDirectKey marks a provider a client addresses with a
	// credential it owns: a vendor API key, an API gateway key or a
	// coding/token plan credential.
	CatalogAuthDirectKey CatalogAuthPolicy = "direct_key"
	// CatalogAuthOAuthDirectAndACP marks a provider that exposes both a
	// direct OAuth client and an ACP session. Only the OpenAI Codex and
	// ChatGPT subscription backends are classified this way.
	CatalogAuthOAuthDirectAndACP CatalogAuthPolicy = "oauth_direct_and_acp"
	// CatalogAuthACPOnly marks a consumer subscription that must be driven
	// through an ACP session because the vendor does not allow third party
	// clients to call its models directly. Google AI Plan is the reference
	// example.
	CatalogAuthACPOnly CatalogAuthPolicy = "acp_only"
)

// Wire protocols a catalog entry may declare. The first three mirror the
// Provider constants the client adapters implement; openai-responses names the
// OpenAI Responses API, which is a distinct protocol from chat completions.
const (
	catalogWireOpenAI          = string(ProviderOpenAI)
	catalogWireAnthropic       = string(ProviderAnthropic)
	catalogWireGemini          = string(ProviderGemini)
	catalogWireOpenAIResponses = "openai-responses"
)

// Credential shapes a catalog provider may declare. They reuse the
// SubscriptionAuthType vocabulary so a catalog entry can seed a plan.
const (
	catalogAuthTypeAPIKey       = string(AuthTypeAPIKey)
	catalogAuthTypeSubscription = string(AuthTypeSubscription)
)

// Source versions reported on catalog providers and catalogs.
const (
	catalogSourceV1   = "v1"
	catalogSourceV2   = "v2"
	catalogSourceSeed = "seed"
)

// Default relative paths below a provider base URL per wire protocol. Gemini
// builds its endpoint from the model name, so the placeholder marks the call
// shape rather than a literal URL suffix.
const (
	catalogPathOpenAI          = "/chat/completions"
	catalogPathOpenAIResponses = "/responses"
	catalogPathAnthropic       = "/messages"
	catalogPathGemini          = "/models/{model}:streamGenerateContent"
)

// subscriptionPlanMarkers are the provider ID or name fragments that mark a
// coding or token plan instead of a plain vendor API key. The credential is
// still used directly, but it authenticates a subscription quota rather than a
// metered key.
var subscriptionPlanMarkers = []string{
	"coding-plan",
	"token-plan",
	"step-plan",
	"code-plan",
	"opencode-go",
	"github-copilot",
}

// Errors reported by the Models.dev catalog parser and loader.
var (
	// ErrInvalidModelsDevCatalog reports a catalog document that cannot be
	// decoded into providers and models.
	ErrInvalidModelsDevCatalog = errors.New("llm: invalid models.dev catalog")
	// ErrModelsDevResponseTooLarge reports a catalog response larger than the
	// loader cap.
	ErrModelsDevResponseTooLarge = errors.New("llm: models.dev response too large")
	// ErrModelsDevStatus reports an unexpected HTTP status from the catalog
	// endpoint.
	ErrModelsDevStatus = errors.New("llm: models.dev request failed")
)

// errModelsDevCacheMiss reports that the loader has no readable cache file.
var errModelsDevCacheMiss = errors.New("llm: models.dev cache miss")

// CatalogProvider is one provider entry of a Models.dev catalog document.
type CatalogProvider struct {
	// ID is the provider identifier, for example "openai" or "openai-codex".
	ID string
	// Name is the human readable provider name.
	Name string
	// Env lists the environment variables the vendor convention reads an API
	// key from.
	Env []string
	// BaseURL is the endpoint every model of the provider defaults to.
	BaseURL string
	// WireProtocol is one of "openai", "anthropic", "gemini" or
	// "openai-responses". It is empty when the provider has no protocol a
	// third party client may speak directly.
	WireProtocol string
	// APIPath is the request path appended to BaseURL for the wire protocol.
	APIPath string
	// DocURL points at the vendor documentation.
	DocURL string
	// AuthType is "api_key" or "subscription".
	AuthType string
	// AuthPolicy classifies how the provider may be authenticated.
	AuthPolicy CatalogAuthPolicy
	// SourceVersion reports the document layout the entry was read from: "v1",
	// "v2" or "seed" for the built-in fallback catalog.
	SourceVersion string
	// Models lists the models the provider publishes.
	Models []CatalogModel
}

// CatalogModel is one model entry of a Models.dev catalog document.
type CatalogModel struct {
	// ID is the model identifier inside its provider.
	ID string
	// Name is the human readable model name.
	Name string
	// ProviderID owns the model.
	ProviderID string
	// BaseURL overrides the provider endpoint when the model has its own.
	BaseURL string
	// APIPath is the request path appended to BaseURL.
	APIPath string
	// WireProtocol is the protocol an adapter must speak to call the model. An
	// empty WireProtocol means the model is not directly callable and only
	// reachable through the vendor's own agent or ACP session.
	WireProtocol string
	// ReasoningField names the response field the model streams its reasoning
	// tokens in, when the provider documents one.
	ReasoningField string
	// ContextWindow is the total prompt plus completion token window.
	ContextWindow int
	// MaxInputTokens is the prompt token cap, zero when unpublished.
	MaxInputTokens int
	// MaxOutputTokens is the completion token cap, zero when unpublished.
	MaxOutputTokens int
	// SupportsThinking reports whether the model emits reasoning content.
	SupportsThinking bool
	// SupportsTools reports whether the model accepts tool definitions.
	SupportsTools bool
	// Cost is the list price of the model in USD per million tokens.
	Cost Pricing
	// ReleaseDate is the vendor release date, ISO 8601 when published.
	ReleaseDate string
	// Family groups related model revisions, for example "claude-4".
	Family string
}

// ModelsDevCatalog is a concurrency safe, read only view of a Models.dev
// catalog document or of the built-in seed catalog.
type ModelsDevCatalog struct {
	mu        sync.RWMutex
	source    string
	providers map[string]CatalogProvider
	order     []string
}

// NewModelsDevCatalog builds a catalog from providers. Entries without an ID
// are dropped and the first entry wins on duplicate IDs. Providers are
// normalized: identity, credential classification and model inheritance are
// filled in so callers can rely on every field.
func NewModelsDevCatalog(providers []CatalogProvider) *ModelsDevCatalog {
	catalog := &ModelsDevCatalog{providers: make(map[string]CatalogProvider, len(providers))}
	for _, provider := range providers {
		normalized := normalizeCatalogProvider(provider)
		if normalized.ID == "" {
			continue
		}
		if _, exists := catalog.providers[normalized.ID]; exists {
			continue
		}
		catalog.providers[normalized.ID] = normalized
		catalog.order = append(catalog.order, normalized.ID)
	}
	sort.Strings(catalog.order)
	return catalog
}

// SourceVersion reports which document layout the catalog was built from:
// "v1", "v2", "seed", or empty for an empty catalog.
func (c *ModelsDevCatalog) SourceVersion() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.source
}

// SetSourceVersion labels the catalog layout. It exists for the parser and
// the seed builder, which run before the catalog is shared.
func (c *ModelsDevCatalog) setSourceVersion(source string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.source = source
}

// Provider returns the provider with the given ID.
func (c *ModelsDevCatalog) Provider(id string) (CatalogProvider, bool) {
	if c == nil {
		return CatalogProvider{}, false
	}
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" {
		return CatalogProvider{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	provider, ok := c.providers[key]
	if !ok {
		return CatalogProvider{}, false
	}
	return cloneCatalogProvider(provider), true
}

// Providers returns every provider ordered by ID.
func (c *ModelsDevCatalog) Providers() []CatalogProvider {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	providers := make([]CatalogProvider, 0, len(c.order))
	for _, id := range c.order {
		providers = append(providers, cloneCatalogProvider(c.providers[id]))
	}
	return providers
}

// Model returns the model modelID of provider providerID. The lookup is case
// insensitive but exact: dated snapshots are resolved by CatalogPricingFor.
func (c *ModelsDevCatalog) Model(providerID, modelID string) (CatalogModel, bool) {
	provider, ok := c.Provider(providerID)
	if !ok {
		return CatalogModel{}, false
	}
	wanted := strings.ToLower(strings.TrimSpace(modelID))
	if wanted == "" {
		return CatalogModel{}, false
	}
	for _, model := range provider.Models {
		if strings.ToLower(strings.TrimSpace(model.ID)) == wanted {
			return model, true
		}
	}
	return CatalogModel{}, false
}

// Search returns every model whose provider ID, provider name, model ID, model
// name or family contains query, ordered by provider and then model. An empty
// query returns every model.
func (c *ModelsDevCatalog) Search(query string) []CatalogModel {
	if c == nil {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	c.mu.RLock()
	defer c.mu.RUnlock()
	var matches []CatalogModel
	for _, id := range c.order {
		provider := c.providers[id]
		providerMatched := needle == "" ||
			strings.Contains(strings.ToLower(provider.ID), needle) ||
			strings.Contains(strings.ToLower(provider.Name), needle)
		for _, model := range provider.Models {
			if !providerMatched && !catalogModelMatches(model, needle) {
				continue
			}
			matches = append(matches, model)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].ProviderID != matches[j].ProviderID {
			return matches[i].ProviderID < matches[j].ProviderID
		}
		return matches[i].ID < matches[j].ID
	})
	return matches
}

// FilterByAuthPolicy returns the providers classified with policy, ordered by
// ID.
func (c *ModelsDevCatalog) FilterByAuthPolicy(policy CatalogAuthPolicy) []CatalogProvider {
	if c == nil {
		return nil
	}
	var providers []CatalogProvider
	for _, provider := range c.Providers() {
		if provider.AuthPolicy == policy {
			providers = append(providers, provider)
		}
	}
	return providers
}

// catalogModelMatches reports whether any searchable model field contains
// needle.
func catalogModelMatches(model CatalogModel, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(model.ID), needle) ||
		strings.Contains(strings.ToLower(model.Name), needle) ||
		strings.Contains(strings.ToLower(model.Family), needle)
}

// cloneCatalogProvider copies the slices of provider so a caller cannot mutate
// catalog state.
func cloneCatalogProvider(provider CatalogProvider) CatalogProvider {
	cloned := provider
	if len(provider.Env) > 0 {
		cloned.Env = append([]string(nil), provider.Env...)
	}
	if len(provider.Models) > 0 {
		cloned.Models = append([]CatalogModel(nil), provider.Models...)
	}
	return cloned
}

// normalizeCatalogProvider fills in the derived fields of provider so callers
// can rely on identity, credential classification and model defaults.
func normalizeCatalogProvider(provider CatalogProvider) CatalogProvider {
	provider.ID = strings.ToLower(strings.TrimSpace(provider.ID))
	if provider.ID == "" {
		return CatalogProvider{}
	}
	provider.Name = strings.TrimSpace(provider.Name)
	if provider.Name == "" {
		provider.Name = provider.ID
	}
	provider.BaseURL = strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
	provider.DocURL = strings.TrimSpace(provider.DocURL)
	provider.WireProtocol = normalizeWireProtocol(provider.WireProtocol)
	provider.APIPath = strings.TrimSpace(provider.APIPath)
	if provider.APIPath == "" {
		provider.APIPath = defaultAPIPath(provider.WireProtocol)
	}
	provider.Env = normalizeEnvList(provider.Env)

	policy, authType := classifyCatalogAuthPolicy(provider.ID, provider.Name)
	if provider.AuthPolicy == "" {
		provider.AuthPolicy = policy
	}
	if provider.AuthType == "" {
		if provider.AuthPolicy == CatalogAuthACPOnly || provider.AuthPolicy == CatalogAuthOAuthDirectAndACP {
			provider.AuthType = catalogAuthTypeSubscription
		} else {
			provider.AuthType = authType
		}
	}
	if provider.SourceVersion == "" {
		provider.SourceVersion = catalogSourceSeed
	}

	models := make([]CatalogModel, 0, len(provider.Models))
	seen := make(map[string]struct{}, len(provider.Models))
	for _, model := range provider.Models {
		normalized := normalizeCatalogModel(provider, model)
		if normalized.ID == "" {
			continue
		}
		key := strings.ToLower(normalized.ID)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		models = append(models, normalized)
	}
	provider.Models = models
	return provider
}

// normalizeCatalogModel fills in the fields a model inherits from its
// provider. The wire protocol is never inherited: an empty protocol marks a
// model that may not be called directly, and the parser has already resolved
// the protocol of the models that have one.
func normalizeCatalogModel(provider CatalogProvider, model CatalogModel) CatalogModel {
	model.ID = strings.TrimSpace(model.ID)
	if model.ID == "" {
		return CatalogModel{ID: ""}
	}
	model.Name = strings.TrimSpace(model.Name)
	if model.Name == "" {
		model.Name = model.ID
	}
	model.ProviderID = provider.ID
	model.BaseURL = strings.TrimRight(strings.TrimSpace(model.BaseURL), "/")
	if model.BaseURL == "" {
		model.BaseURL = provider.BaseURL
	}
	model.WireProtocol = normalizeWireProtocol(model.WireProtocol)
	model.APIPath = strings.TrimSpace(model.APIPath)
	if model.WireProtocol == "" {
		model.APIPath = ""
	} else if model.APIPath == "" {
		model.APIPath = defaultAPIPath(model.WireProtocol)
	}
	model.ReasoningField = strings.TrimSpace(model.ReasoningField)
	model.ReleaseDate = strings.TrimSpace(model.ReleaseDate)
	model.Family = strings.TrimSpace(model.Family)
	return model
}

// normalizeEnvList trims, deduplicates and orders the environment variable
// names a provider declares.
func normalizeEnvList(env []string) []string {
	if len(env) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(env))
	out := make([]string, 0, len(env))
	for _, name := range env {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// classifyCatalogAuthPolicy maps a provider ID and name onto its auth policy
// and credential type.
//
// The OpenAI Codex and ChatGPT subscription backends accept a direct OAuth
// client as well as an ACP session. Google AI Plan is ACP only because Google
// does not allow third party clients to call those models. Coding and token
// plans keep a direct credential but authenticate a quota rather than a
// metered key, and every other provider is a plain API key.
func classifyCatalogAuthPolicy(providerID, name string) (CatalogAuthPolicy, string) {
	id := strings.ToLower(strings.TrimSpace(providerID))
	label := strings.ToLower(strings.TrimSpace(name))
	for _, candidate := range []string{id, label} {
		switch candidate {
		case "openai-codex", "openai-chatgpt":
			return CatalogAuthOAuthDirectAndACP, catalogAuthTypeSubscription
		case "google-ai-plan":
			return CatalogAuthACPOnly, catalogAuthTypeSubscription
		}
	}
	for _, marker := range subscriptionPlanMarkers {
		if strings.Contains(id, marker) || strings.Contains(label, marker) {
			return CatalogAuthDirectKey, catalogAuthTypeSubscription
		}
	}
	return CatalogAuthDirectKey, catalogAuthTypeAPIKey
}

// normalizeWireProtocol canonicalizes a protocol name. Unknown protocols
// normalize to the empty string, which marks a model no adapter can call.
func normalizeWireProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case catalogWireOpenAI, "openai-compatible", "openai-completions", "chat-completions", "chat_completions":
		return catalogWireOpenAI
	case catalogWireAnthropic, "messages", "anthropic-messages":
		return catalogWireAnthropic
	case catalogWireGemini, "generate-content", "google":
		return catalogWireGemini
	case catalogWireOpenAIResponses, "responses", "openai_responses", "openai-response":
		return catalogWireOpenAIResponses
	default:
		return ""
	}
}

// defaultAPIPath returns the request path a wire protocol appends to its base
// URL.
func defaultAPIPath(protocol string) string {
	switch protocol {
	case catalogWireOpenAI:
		return catalogPathOpenAI
	case catalogWireOpenAIResponses:
		return catalogPathOpenAIResponses
	case catalogWireAnthropic:
		return catalogPathAnthropic
	case catalogWireGemini:
		return catalogPathGemini
	default:
		return ""
	}
}

// protocolForNPM maps a Models.dev v1 npm package name onto a wire protocol.
// Anthropic and Google have dedicated SDKs, and every other package speaks the
// OpenAI compatible protocol.
func protocolForNPM(npm string) string {
	name := strings.ToLower(strings.TrimSpace(npm))
	if name == "" {
		return ""
	}
	switch {
	case strings.Contains(name, "anthropic"):
		return catalogWireAnthropic
	case strings.Contains(name, "google"):
		return catalogWireGemini
	default:
		return catalogWireOpenAI
	}
}

// rawModelsDevProvider mirrors the provider object shared by both document
// layouts. The api field is a string in v1 and may be an object in v2.
type rawModelsDevProvider struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Env     []string        `json:"env"`
	NPM     string          `json:"npm"`
	API     json.RawMessage `json:"api"`
	BaseURL string          `json:"base_url"`
	Doc     string          `json:"doc"`
	Models  json.RawMessage `json:"models"`
}

// rawModelsDevModel mirrors a model object of either layout. Fields that only
// one layout publishes stay zero for the other.
type rawModelsDevModel struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	API            json.RawMessage `json:"api"`
	RecommendedAPI string          `json:"recommended_api"`
	Compatibility  struct {
		ReasoningField string `json:"reasoning_field"`
	} `json:"compatibility"`
	Capabilities   map[string]json.RawMessage `json:"capabilities"`
	Reasoning      *bool                      `json:"reasoning"`
	ToolCall       *bool                      `json:"tool_call"`
	ReasoningField string                     `json:"reasoning_field"`
	Cost           json.RawMessage            `json:"cost"`
	Limit          struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
	ReleaseDate string `json:"release_date"`
	Family      string `json:"family"`
}

// rawCatalogModelEntry pairs a decoded model object with the key it was stored
// under, so a document that keys models by ID without repeating it still
// yields an ID.
type rawCatalogModelEntry struct {
	key  string
	body json.RawMessage
}

// isV2 reports whether the model object uses the experimental v2 layout. The
// per model api map, the recommended api, the compatibility block and the
// nested text cost all exist only in v2.
func (m rawModelsDevModel) isV2() bool {
	if strings.TrimSpace(m.RecommendedAPI) != "" {
		return true
	}
	if strings.TrimSpace(m.Compatibility.ReasoningField) != "" {
		return true
	}
	if body := bytes.TrimSpace(m.API); len(body) > 0 && body[0] == '{' {
		return true
	}
	if body := bytes.TrimSpace(m.Cost); len(body) > 0 && body[0] == '{' {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err == nil {
			if _, ok := fields["text"]; ok {
				return true
			}
		}
	}
	return false
}

// supportsThinking reports whether the model emits reasoning content.
func (m rawModelsDevModel) supportsThinking() bool {
	if m.Reasoning != nil && *m.Reasoning {
		return true
	}
	return capabilityFlag(m.Capabilities, "reasoning", "thinking", "reasoning_content")
}

// supportsTools reports whether the model accepts tool definitions.
func (m rawModelsDevModel) supportsTools() bool {
	if m.ToolCall != nil && *m.ToolCall {
		return true
	}
	return capabilityFlag(m.Capabilities, "tool_call", "tools", "function_calling", "tool_use")
}

// reasoningField returns the documented reasoning field of the model.
func (m rawModelsDevModel) reasoningField() string {
	if field := strings.TrimSpace(m.Compatibility.ReasoningField); field != "" {
		return field
	}
	return strings.TrimSpace(m.ReasoningField)
}

// catalogWireEndpoint is one protocol a v2 model offers.
type catalogWireEndpoint struct {
	api      string
	protocol string
	path     string
	baseURL  string
	// reasoningField is the reasoning delta field the protocol documents in
	// its compatibility block. It is only used when the model itself publishes
	// no reasoning field, so the selected protocol supplies the hint.
	reasoningField string
}

// catalogV2APIs lists the v2 api keys the client adapters can speak, in the
// order a model without a recommendation prefers them: the native protocols
// first, then the OpenAI compatible ones.
var catalogV2APIs = []struct {
	api      string
	protocol string
}{
	{"messages", catalogWireAnthropic},
	{"generate-content", catalogWireGemini},
	{"chat-completions", catalogWireOpenAI},
	{"responses", catalogWireOpenAIResponses},
}

// ParseModelsDevCatalog decodes a Models.dev catalog document. It detects the
// layout of every provider, so a v1 api.json, the experimental v2 api.json and
// a mixed document all decode into the same CatalogProvider and CatalogModel
// vocabulary.
func ParseModelsDevCatalog(data []byte) (*ModelsDevCatalog, error) {
	body := bytes.TrimSpace(data)
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: empty document", ErrInvalidModelsDevCatalog)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(body, &document); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidModelsDevCatalog, err)
	}
	if len(document) == 0 {
		return nil, fmt.Errorf("%w: document declares no providers", ErrInvalidModelsDevCatalog)
	}

	keys := make([]string, 0, len(document))
	for key := range document {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	providers := make([]CatalogProvider, 0, len(keys))
	source := ""
	for _, key := range keys {
		raw := bytes.TrimSpace(document[key])
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		provider, version, ok := parseModelsDevProvider(key, raw)
		if !ok {
			continue
		}
		providers = append(providers, provider)
		if version == catalogSourceV2 {
			source = catalogSourceV2
		} else if source == "" {
			source = version
		}
	}
	if len(providers) == 0 {
		return nil, fmt.Errorf("%w: no provider could be decoded", ErrInvalidModelsDevCatalog)
	}

	catalog := NewModelsDevCatalog(providers)
	catalog.setSourceVersion(source)
	return catalog, nil
}

// parseModelsDevProvider decodes one provider object and reports the document
// layout it uses.
func parseModelsDevProvider(key string, raw []byte) (CatalogProvider, string, bool) {
	var decoded rawModelsDevProvider
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return CatalogProvider{}, "", false
	}
	id := strings.ToLower(strings.TrimSpace(decoded.ID))
	if id == "" {
		id = strings.ToLower(strings.TrimSpace(key))
	}
	if id == "" {
		return CatalogProvider{}, "", false
	}

	protocol := protocolForNPM(decoded.NPM)
	provider := CatalogProvider{
		ID:            id,
		Name:          strings.TrimSpace(decoded.Name),
		Env:           decoded.Env,
		BaseURL:       parseCatalogBaseURL(decoded.API, decoded.BaseURL),
		WireProtocol:  protocol,
		DocURL:        strings.TrimSpace(decoded.Doc),
		SourceVersion: catalogSourceV1,
	}
	models, version := parseModelsDevModels(provider, decoded.NPM, decoded.Models)
	provider.Models = models
	provider.SourceVersion = version
	return provider, version, true
}

// parseModelsDevModels decodes the model collection of a provider. Both
// layouts may store models either as an object keyed by model ID or as an
// array of model objects.
func parseModelsDevModels(provider CatalogProvider, npm string, raw json.RawMessage) ([]CatalogModel, string) {
	version := catalogSourceV1
	entries := decodeRawCatalogModels(raw)
	models := make([]CatalogModel, 0, len(entries))
	for _, entry := range entries {
		var decoded rawModelsDevModel
		if err := json.Unmarshal(entry.body, &decoded); err != nil {
			continue
		}
		if decoded.isV2() {
			version = catalogSourceV2
		}
		model, ok := buildCatalogModel(provider, npm, entry, decoded)
		if !ok {
			continue
		}
		models = append(models, model)
	}
	return models, version
}

// decodeRawCatalogModels normalizes the two model collection shapes into
// ordered entries.
func decodeRawCatalogModels(raw json.RawMessage) []rawCatalogModelEntry {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return nil
	}
	switch body[0] {
	case '{':
		var byID map[string]json.RawMessage
		if err := json.Unmarshal(body, &byID); err != nil {
			return nil
		}
		keys := make([]string, 0, len(byID))
		for key := range byID {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		entries := make([]rawCatalogModelEntry, 0, len(keys))
		for _, key := range keys {
			value := bytes.TrimSpace(byID[key])
			if len(value) == 0 || value[0] != '{' {
				continue
			}
			entries = append(entries, rawCatalogModelEntry{key: key, body: value})
		}
		return entries
	case '[':
		var list []json.RawMessage
		if err := json.Unmarshal(body, &list); err != nil {
			return nil
		}
		entries := make([]rawCatalogModelEntry, 0, len(list))
		for _, value := range list {
			trimmed := bytes.TrimSpace(value)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				continue
			}
			entries = append(entries, rawCatalogModelEntry{body: trimmed})
		}
		return entries
	default:
		return nil
	}
}

// buildCatalogModel converts one decoded model into the unified catalog shape.
func buildCatalogModel(provider CatalogProvider, npm string, entry rawCatalogModelEntry, decoded rawModelsDevModel) (CatalogModel, bool) {
	id := strings.TrimSpace(decoded.ID)
	if id == "" {
		id = strings.TrimSpace(entry.key)
	}
	if id == "" {
		return CatalogModel{}, false
	}
	model := CatalogModel{
		ID:               id,
		Name:             strings.TrimSpace(decoded.Name),
		ProviderID:       provider.ID,
		BaseURL:          provider.BaseURL,
		ReasoningField:   decoded.reasoningField(),
		ContextWindow:    decoded.Limit.Context,
		MaxInputTokens:   decoded.Limit.Input,
		MaxOutputTokens:  decoded.Limit.Output,
		SupportsThinking: decoded.supportsThinking(),
		SupportsTools:    decoded.supportsTools(),
		Cost:             parseCatalogModelCost(decoded.Cost),
		ReleaseDate:      strings.TrimSpace(decoded.ReleaseDate),
		Family:           strings.TrimSpace(decoded.Family),
	}

	// A v2 model lists every protocol it offers. Prefer the recommended one
	// when an adapter speaks it, then the native protocols, and leave the model
	// without a wire protocol when only a proprietary protocol such as
	// "interactions" is offered.
	if endpoints, ok := parseCatalogV2API(decoded.API); ok {
		wire, supported := selectCatalogWire(endpoints, decoded.RecommendedAPI)
		if !supported {
			return model, true
		}
		model.WireProtocol = wire.protocol
		model.APIPath = wire.path
		if model.APIPath == "" {
			model.APIPath = defaultAPIPath(wire.protocol)
		}
		if model.ReasoningField == "" {
			model.ReasoningField = wire.reasoningField
		}
		if wire.baseURL != "" {
			model.BaseURL = wire.baseURL
		}
		return model, true
	}

	protocol := protocolForNPM(npm)
	if protocol == "" {
		protocol = provider.WireProtocol
	}
	if protocol == "" {
		return model, true
	}
	model.WireProtocol = protocol
	model.APIPath = defaultAPIPath(protocol)
	return model, true
}

// parseCatalogV2API decodes the per model api map of a v2 model. It reports
// false when the model has no api map, which is how v1 models look.
func parseCatalogV2API(raw json.RawMessage) (map[string]catalogWireEndpoint, bool) {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || body[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, false
	}
	endpoints := make(map[string]catalogWireEndpoint, len(fields))
	for key, value := range fields {
		api := strings.ToLower(strings.TrimSpace(key))
		if api == "" {
			continue
		}
		endpoint := catalogWireEndpoint{api: api}
		for _, candidate := range catalogV2APIs {
			if candidate.api == api {
				endpoint.protocol = candidate.protocol
				break
			}
		}
		detail := bytes.TrimSpace(value)
		if len(detail) > 0 && detail[0] == '{' {
			var fields struct {
				Path     string `json:"path"`
				BaseURL  string `json:"base_url"`
				URL      string `json:"url"`
				Endpoint string `json:"endpoint"`
				// The live v2 document keeps the compatibility block inside each
				// api object, so a model that publishes no reasoning field of
				// its own inherits the one its selected protocol documents.
				Compatibility struct {
					ReasoningField string `json:"reasoning_field"`
				} `json:"compatibility"`
			}
			if err := json.Unmarshal(detail, &fields); err == nil {
				endpoint.path = strings.TrimSpace(fields.Path)
				endpoint.baseURL = strings.TrimRight(
					firstNonEmptyString(fields.BaseURL, fields.URL, fields.Endpoint), "/")
				endpoint.reasoningField = strings.TrimSpace(fields.Compatibility.ReasoningField)
			}
		}
		endpoints[api] = endpoint
	}
	return endpoints, true
}

// selectCatalogWire picks the protocol to call a v2 model with. The
// recommendation wins when the model actually offers it, otherwise the native
// protocols win over the OpenAI compatible ones. A model that only offers
// proprietary protocols reports no wire, which marks it as not directly
// callable.
func selectCatalogWire(endpoints map[string]catalogWireEndpoint, recommended string) (catalogWireEndpoint, bool) {
	choice := strings.ToLower(strings.TrimSpace(recommended))
	if choice != "" {
		for _, candidate := range catalogV2APIs {
			if candidate.api != choice {
				continue
			}
			if endpoint, ok := endpoints[choice]; ok {
				if endpoint.protocol == "" {
					endpoint.protocol = candidate.protocol
				}
				return endpoint, true
			}
			break
		}
	}
	for _, candidate := range catalogV2APIs {
		if endpoint, ok := endpoints[candidate.api]; ok && endpoint.protocol != "" {
			return endpoint, true
		}
	}
	return catalogWireEndpoint{}, false
}

// parseCatalogModelCost decodes the cost block of either layout into a
// Pricing. The v1 layout publishes flat per million token prices; the v2
// layout nests them under a text modality with a price and a cache block.
func parseCatalogModelCost(raw json.RawMessage) Pricing {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || body[0] != '{' {
		return Pricing{}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return Pricing{}
	}
	if text, ok := fields["text"]; ok {
		return parseCatalogV2Cost(text)
	}
	return Pricing{
		InputPerMTok:      priceValue(fields["input"]),
		CacheReadPerMTok:  priceValue(firstRaw(fields, "cache_read", "cacheRead")),
		CacheWritePerMTok: priceValue(firstRaw(fields, "cache_write", "cacheWrite")),
		OutputPerMTok:     priceValue(fields["output"]),
	}
}

// parseCatalogV2Cost decodes the v2 cost.text block.
func parseCatalogV2Cost(raw json.RawMessage) Pricing {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || body[0] != '{' {
		return Pricing{}
	}
	var text map[string]json.RawMessage
	if err := json.Unmarshal(body, &text); err != nil {
		return Pricing{}
	}
	input := text["input"]
	cacheRead, cacheWrite := catalogV2CachePrice(input)
	if cacheRead == 0 {
		cacheRead = priceValue(firstRaw(text, "cache_read", "cacheRead"))
	}
	if cacheWrite == 0 {
		cacheWrite = priceValue(firstRaw(text, "cache_write", "cacheWrite"))
	}
	return Pricing{
		InputPerMTok:      priceValue(input),
		CacheReadPerMTok:  cacheRead,
		CacheWritePerMTok: cacheWrite,
		OutputPerMTok:     priceValue(text["output"]),
	}
}

// catalogV2CachePrice decodes the v2 cache read and write prices nested inside
// a text input price.
func catalogV2CachePrice(input json.RawMessage) (read float64, write float64) {
	body := bytes.TrimSpace(input)
	if len(body) == 0 || body[0] != '{' {
		return 0, 0
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return 0, 0
	}
	cacheRaw, ok := fields["cache"]
	if !ok {
		return 0, 0
	}
	var cache map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(cacheRaw), &cache); err != nil {
		return 0, 0
	}
	return priceValue(cache["read"]), priceValue(cache["write"])
}

// priceValue decodes a price that may be a number, a numeric string or an
// object. An object price is read from its canonical keys in order and falls
// back to the cheapest declared tier, which is how the v2 cache write tiers
// ("5m" and "1h") are priced.
func priceValue(raw json.RawMessage) float64 {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return 0
	}
	switch body[0] {
	case '"':
		var text string
		if err := json.Unmarshal(body, &text); err != nil {
			return 0
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil || parsed < 0 {
			return 0
		}
		return parsed
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return 0
		}
		for _, key := range []string{"price", "5m", "default", "standard"} {
			value, ok := fields[key]
			if !ok {
				continue
			}
			if price := priceValue(value); price > 0 {
				return price
			}
		}
		cheapest := 0.0
		for _, value := range fields {
			price := priceValue(value)
			if price <= 0 {
				continue
			}
			if cheapest == 0 || price < cheapest {
				cheapest = price
			}
		}
		return cheapest
	default:
		var number float64
		if err := json.Unmarshal(body, &number); err != nil || number < 0 {
			return 0
		}
		return number
	}
}

// parseCatalogBaseURL reads a provider base URL from a string, from an object
// that carries it, or from the fallback field.
func parseCatalogBaseURL(raw json.RawMessage, fallback string) string {
	body := bytes.TrimSpace(raw)
	switch {
	case len(body) == 0 || bytes.Equal(body, []byte("null")):
	case body[0] == '"':
		var value string
		if err := json.Unmarshal(body, &value); err == nil {
			if trimmed := strings.TrimRight(strings.TrimSpace(value), "/"); trimmed != "" {
				return trimmed
			}
		}
	case body[0] == '{':
		var fields struct {
			BaseURL  string `json:"base_url"`
			URL      string `json:"url"`
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal(body, &fields); err == nil {
			if value := firstNonEmptyString(fields.BaseURL, fields.URL, fields.Endpoint); value != "" {
				return value
			}
		}
	}
	return strings.TrimRight(strings.TrimSpace(fallback), "/")
}

// capabilityFlag reports whether any of the named capability keys is set.
func capabilityFlag(capabilities map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		value, ok := capabilities[key]
		if !ok {
			continue
		}
		if rawFlag(value) {
			return true
		}
	}
	return false
}

// rawFlag decodes a capability that may be a boolean, a string or an object
// with a supported flag.
func rawFlag(raw json.RawMessage) bool {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return false
	}
	switch body[0] {
	case 't':
		return true
	case 'f':
		return false
	case '"':
		var text string
		if err := json.Unmarshal(body, &text); err != nil {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "yes", "supported", "enabled":
			return true
		default:
			return false
		}
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return false
		}
		for _, key := range []string{"supported", "enabled", "default", "available", "value"} {
			if value, ok := fields[key]; ok && rawFlag(value) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// firstRaw returns the first present key of fields.
func firstRaw(fields map[string]json.RawMessage, keys ...string) json.RawMessage {
	for _, key := range keys {
		if value, ok := fields[key]; ok {
			return value
		}
	}
	return nil
}

// firstNonEmptyString returns the first trimmed non empty candidate.
func firstNonEmptyString(candidates ...string) string {
	for _, candidate := range candidates {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// Default Models.dev catalog endpoints. The experimental v2 endpoint is the
// only one that lists the subscription providers, so it has to opt in to them.
const (
	// ModelsDevV1URL is the stable v1 catalog.
	ModelsDevV1URL = "https://models.dev/api.json"
	// ModelsDevV2URL is the experimental v2 catalog with the subscription
	// providers explicitly included.
	ModelsDevV2URL = "https://models.dev/experimental/v2.0/api.json?include=openai-codex,openai-chatgpt,google-ai-plan"

	// DefaultModelsDevTimeout bounds one catalog download.
	DefaultModelsDevTimeout = 20 * time.Second
	// DefaultModelsDevMaxBytes caps how much of a catalog response is read.
	DefaultModelsDevMaxBytes = 32 << 20
	// DefaultModelsDevCacheTTL bounds how long a cached catalog is trusted
	// before it is revalidated.
	DefaultModelsDevCacheTTL = 12 * time.Hour

	// modelsDevCacheDir and modelsDevCacheFile locate the disk cache below the
	// user cache directory when the caller leaves ModelsDevLoader.CachePath
	// empty.
	modelsDevCacheDir  = "honeycomb"
	modelsDevCacheFile = "models.dev.json"

	// modelsDevBodyDrainBytes caps how much of a response body is read when it
	// is drained for connection reuse. A response the loader acts on has
	// already been read in full, so the cap only bounds a body the loader
	// ignores, which is the one an error response carries.
	modelsDevBodyDrainBytes = 4096
)

// DefaultModelsDevCachePath returns the per user cache file the loader uses
// when a caller does not set CachePath. It reports an empty string when the
// platform exposes no cache directory, which leaves caching disabled.
func DefaultModelsDevCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, modelsDevCacheDir, modelsDevCacheFile)
}

// ModelsDevCachePathIn returns the models.dev cache file below cacheDir, so a
// caller that owns a cache directory, such as the cache directory WorkBee
// derives from its data root, keeps the catalog off the system disk. An empty
// cacheDir keeps the per user default of DefaultModelsDevCachePath.
func ModelsDevCachePathIn(cacheDir string) string {
	dir := strings.TrimSpace(cacheDir)
	if dir == "" {
		return DefaultModelsDevCachePath()
	}
	return filepath.Join(dir, modelsDevCacheFile)
}

// modelsDevCacheEntry is the on disk cache document. The catalog body is kept
// inside the same file as its ETag and fetch time so one rename publishes a
// consistent cache.
type modelsDevCacheEntry struct {
	ETag      string          `json:"etag,omitempty"`
	URL       string          `json:"url,omitempty"`
	FetchedAt time.Time       `json:"fetched_at"`
	Body      json.RawMessage `json:"body"`
}

// ModelsDevLoader downloads, caches and parses a Models.dev catalog.
//
// The zero value is usable: it downloads ModelsDevV1URL with a bounded timeout
// and keeps no disk cache. Set ExperimentalV2 to read the layout that carries
// the subscription providers, and CachePath to enable the disk cache.
type ModelsDevLoader struct {
	// URL overrides the catalog endpoint. Empty selects ModelsDevV2URL when
	// ExperimentalV2 is set and ModelsDevV1URL otherwise.
	URL string
	// ExperimentalV2 opts in to the experimental v2 endpoint.
	ExperimentalV2 bool
	// HTTPClient overrides the HTTP client used for downloads.
	HTTPClient *http.Client
	// Timeout bounds one download. The zero value uses
	// DefaultModelsDevTimeout.
	Timeout time.Duration
	// MaxBytes caps the decoded response size. The zero value uses
	// DefaultModelsDevMaxBytes.
	MaxBytes int64
	// CachePath is the JSON file that holds the last downloaded catalog, its
	// ETag and its fetch time. Empty disables the disk cache.
	CachePath string
	// CacheTTL bounds how long a cached catalog is reused without touching the
	// network. The zero value uses DefaultModelsDevCacheTTL; a negative value
	// always revalidates.
	CacheTTL time.Duration
	// Now overrides the clock. Nil uses time.Now.
	Now func() time.Time
	// Seed builds the fallback catalog used when no download and no cache is
	// available. Nil uses DefaultModelsDevSeed.
	Seed func() *ModelsDevCatalog
}

// Endpoint reports the catalog URL the loader downloads.
func (l *ModelsDevLoader) Endpoint() string {
	if l == nil {
		return ModelsDevV1URL
	}
	if endpoint := strings.TrimSpace(l.URL); endpoint != "" {
		return endpoint
	}
	if l.ExperimentalV2 {
		return ModelsDevV2URL
	}
	return ModelsDevV1URL
}

// Fetch downloads the catalog and refreshes the disk cache.
//
// The request carries If-None-Match when the cache holds an ETag for the same
// endpoint, and a 304 response reuses the cached document. A response larger
// than MaxBytes is rejected before it is decoded.
func (l *ModelsDevLoader) Fetch(ctx context.Context) (*ModelsDevCatalog, error) {
	endpoint := l.Endpoint()

	// A cache that cannot be read is never fatal: the download simply replaces
	// it.
	cached, cacheErr := l.readCache()
	if cacheErr != nil {
		cached = modelsDevCacheEntry{}
	}

	timeout := l.Timeout
	if timeout <= 0 {
		timeout = DefaultModelsDevTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("llm: build models.dev request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "honeycomb-llm-catalog")
	if cached.ETag != "" && cached.URL == endpoint && len(cached.Body) > 0 {
		request.Header.Set("If-None-Match", cached.ETag)
	}

	client := l.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("llm: fetch models.dev catalog: %w", err)
	}
	defer func() {
		// The body is drained so the connection can be reused, but only up to a
		// small cap: a server that answers with an endless body must not be
		// able to keep the reader busy, and the payload is already decoded.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, modelsDevBodyDrainBytes))
		_ = response.Body.Close()
	}()

	switch response.StatusCode {
	case http.StatusNotModified:
		if len(cached.Body) == 0 {
			return nil, fmt.Errorf("%w: 304 without a cached catalog", ErrModelsDevStatus)
		}
		catalog, err := ParseModelsDevCatalog(cached.Body)
		if err != nil {
			return nil, err
		}
		// The endpoint confirmed the cached document is still current, so the
		// reuse counts as a successful refresh: a stale FetchedAt would make
		// every later call revalidate again. The write is best effort for the
		// same reason the download's write is.
		cached.FetchedAt = l.now()
		_ = l.writeCache(cached)
		return catalog, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("%w: status %d", ErrModelsDevStatus, response.StatusCode)
	}

	limit := l.MaxBytes
	if limit <= 0 {
		limit = DefaultModelsDevMaxBytes
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("llm: read models.dev catalog: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrModelsDevResponseTooLarge, limit)
	}

	catalog, err := ParseModelsDevCatalog(body)
	if err != nil {
		return nil, err
	}

	entry := modelsDevCacheEntry{
		ETag:      strings.TrimSpace(response.Header.Get("ETag")),
		URL:       endpoint,
		FetchedAt: l.now(),
		Body:      json.RawMessage(bytes.TrimSpace(body)),
	}
	// Caching is best effort: the caller already holds a decoded catalog, so a
	// cache write failure must not discard it.
	_ = l.writeCache(entry)
	return catalog, nil
}

// Load returns the best catalog available: a fresh disk cache, a download
// revalidated against the cached ETag, a stale but readable cache, or the
// built-in seed. The catalog is never nil; the error reports why a download
// did not supply it.
func (l *ModelsDevLoader) Load(ctx context.Context) (*ModelsDevCatalog, error) {
	entry, cacheErr := l.readCache()
	if cacheErr == nil && l.cacheFresh(entry) {
		if catalog, err := ParseModelsDevCatalog(entry.Body); err == nil {
			return catalog, nil
		}
	}

	catalog, fetchErr := l.Fetch(ctx)
	if fetchErr == nil {
		return catalog, nil
	}
	if cacheErr == nil {
		if fallback, err := ParseModelsDevCatalog(entry.Body); err == nil {
			return fallback, fetchErr
		}
	}
	return l.seedCatalog(), fetchErr
}

// cacheFresh reports whether the cached entry is still inside CacheTTL.
func (l *ModelsDevLoader) cacheFresh(entry modelsDevCacheEntry) bool {
	if l.CacheTTL < 0 {
		return false
	}
	ttl := l.CacheTTL
	if ttl == 0 {
		ttl = DefaultModelsDevCacheTTL
	}
	if entry.FetchedAt.IsZero() || len(entry.Body) == 0 {
		return false
	}
	age := l.now().Sub(entry.FetchedAt)
	return age >= 0 && age < ttl
}

// seedCatalog builds the fallback catalog.
func (l *ModelsDevLoader) seedCatalog() *ModelsDevCatalog {
	if l != nil && l.Seed != nil {
		if catalog := l.Seed(); catalog != nil {
			return catalog
		}
	}
	return DefaultModelsDevSeed()
}

// readCache reads the on disk cache. A missing file reports
// errModelsDevCacheMiss; a corrupt file reports a wrapped
// ErrInvalidModelsDevCatalog.
func (l *ModelsDevLoader) readCache() (modelsDevCacheEntry, error) {
	if l == nil {
		return modelsDevCacheEntry{}, errModelsDevCacheMiss
	}
	path := strings.TrimSpace(l.CachePath)
	if path == "" {
		return modelsDevCacheEntry{}, errModelsDevCacheMiss
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return modelsDevCacheEntry{}, errModelsDevCacheMiss
		}
		return modelsDevCacheEntry{}, fmt.Errorf("llm: read models.dev cache: %w", err)
	}
	var entry modelsDevCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return modelsDevCacheEntry{}, fmt.Errorf("%w: cache %s: %v", ErrInvalidModelsDevCatalog, path, err)
	}
	if len(bytes.TrimSpace(entry.Body)) == 0 {
		return modelsDevCacheEntry{}, fmt.Errorf("%w: cache %s has no catalog body", ErrInvalidModelsDevCatalog, path)
	}
	return entry, nil
}

// writeCache stores entry atomically: the payload is written to a temporary
// file in the target directory and renamed over the cache, so a crash never
// leaves a truncated document behind.
func (l *ModelsDevLoader) writeCache(entry modelsDevCacheEntry) error {
	if l == nil {
		return nil
	}
	path := strings.TrimSpace(l.CachePath)
	if path == "" {
		return nil
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("llm: encode models.dev cache: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("llm: create models.dev cache directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".modelsdev-cache-*.tmp")
	if err != nil {
		return fmt.Errorf("llm: create models.dev cache file: %w", err)
	}
	tempName := temp.Name()
	cleanup := func(err error) error {
		_ = os.Remove(tempName)
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return cleanup(fmt.Errorf("llm: write models.dev cache: %w", err))
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return cleanup(fmt.Errorf("llm: sync models.dev cache: %w", err))
	}
	if err := temp.Close(); err != nil {
		return cleanup(fmt.Errorf("llm: close models.dev cache: %w", err))
	}
	if err := os.Rename(tempName, path); err != nil {
		return cleanup(fmt.Errorf("llm: replace models.dev cache: %w", err))
	}
	return nil
}

// now reports the loader clock.
func (l *ModelsDevLoader) now() time.Time {
	if l != nil && l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// DefaultModelsDevSeed returns the built-in fallback catalog: a small curated
// subset of the public Models.dev catalog covering the providers HoneyComb
// addresses directly and the subscription plans it routes through an ACP
// session. It keeps a first launch and an offline start working; the
// downloaded catalog always wins.
func DefaultModelsDevSeed() *ModelsDevCatalog {
	providers := []CatalogProvider{
		{
			ID:      "openai",
			Name:    "OpenAI",
			Env:     []string{childenv.OpenAIAPIKey},
			BaseURL: "https://api.openai.com/v1",
			DocURL:  "https://platform.openai.com/docs",
			Models: []CatalogModel{
				{
					ID: "gpt-5", Name: "GPT-5", Family: "gpt-5",
					ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-08-07",
					Cost: Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, OutputPerMTok: 10.00},
				},
				{
					ID: "gpt-5-mini", Name: "GPT-5 mini", Family: "gpt-5",
					ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-08-07",
					Cost: Pricing{InputPerMTok: 0.25, CacheReadPerMTok: 0.025, OutputPerMTok: 2.00},
				},
				{
					ID: "gpt-4.1", Name: "GPT-4.1", Family: "gpt-4.1",
					ContextWindow: 1047576, MaxInputTokens: 1047576, MaxOutputTokens: 32768,
					SupportsTools: true, ReleaseDate: "2025-04-14",
					Cost: Pricing{InputPerMTok: 2.00, CacheReadPerMTok: 0.50, OutputPerMTok: 8.00},
				},
			},
		},
		{
			ID:      "anthropic",
			Name:    "Anthropic",
			Env:     []string{childenv.AnthropicAPIKey},
			BaseURL: "https://api.anthropic.com/v1",
			DocURL:  "https://docs.anthropic.com",
			Models: []CatalogModel{
				{
					ID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5", Family: "claude-4",
					ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-09-29",
					Cost: Pricing{InputPerMTok: 3.00, CacheReadPerMTok: 0.30, CacheWritePerMTok: 3.75, OutputPerMTok: 15.00},
				},
				{
					ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Family: "claude-4",
					ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-10-15",
					Cost: Pricing{InputPerMTok: 1.00, CacheReadPerMTok: 0.10, CacheWritePerMTok: 1.25, OutputPerMTok: 5.00},
				},
				{
					ID: "claude-opus-4-1", Name: "Claude Opus 4.1", Family: "claude-4",
					ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 32000,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-08-05",
					Cost: Pricing{InputPerMTok: 15.00, CacheReadPerMTok: 1.50, CacheWritePerMTok: 18.75, OutputPerMTok: 75.00},
				},
			},
		},
		{
			ID:      "google",
			Name:    "Google",
			Env:     []string{childenv.GeminiAPIKey, childenv.GoogleGenerativeAIAPIKey},
			BaseURL: "https://generativelanguage.googleapis.com/v1beta",
			DocURL:  "https://ai.google.dev/gemini-api/docs",
			Models: []CatalogModel{
				{
					ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Family: "gemini-2.5",
					ContextWindow: 1048576, MaxInputTokens: 1048576, MaxOutputTokens: 65536,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-06-17",
					Cost: Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.31, OutputPerMTok: 10.00},
				},
				{
					ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", Family: "gemini-2.5",
					ContextWindow: 1048576, MaxInputTokens: 1048576, MaxOutputTokens: 65536,
					SupportsThinking: true, SupportsTools: true, ReleaseDate: "2025-06-17",
					Cost: Pricing{InputPerMTok: 0.30, CacheReadPerMTok: 0.03, OutputPerMTok: 2.50},
				},
			},
		},
		{
			ID:      "deepseek",
			Name:    "DeepSeek",
			Env:     []string{childenv.DeepSeekAPIKey},
			BaseURL: "https://api.deepseek.com/v1",
			DocURL:  "https://api-docs.deepseek.com",
			Models: []CatalogModel{
				{
					ID: "deepseek-chat", Name: "DeepSeek Chat", Family: "deepseek",
					ContextWindow: 128000, MaxOutputTokens: 8192, SupportsTools: true,
					ReleaseDate: "2025-08-21",
					Cost:        Pricing{InputPerMTok: 0.28, CacheReadPerMTok: 0.028, OutputPerMTok: 0.42},
				},
				{
					ID: "deepseek-reasoner", Name: "DeepSeek Reasoner", Family: "deepseek",
					ContextWindow: 128000, MaxOutputTokens: 8192, SupportsThinking: true, SupportsTools: true,
					ReleaseDate: "2025-08-21",
					Cost:        Pricing{InputPerMTok: 0.28, CacheReadPerMTok: 0.028, OutputPerMTok: 0.42},
				},
			},
		},
		{
			ID:      "openrouter",
			Name:    "OpenRouter",
			Env:     []string{childenv.OpenRouterAPIKey},
			BaseURL: "https://openrouter.ai/api/v1",
			DocURL:  "https://openrouter.ai/docs",
		},
		{
			ID:           "openai-codex",
			Name:         "OpenAI Codex",
			BaseURL:      "https://chatgpt.com/backend-api/codex",
			WireProtocol: catalogWireOpenAIResponses,
			DocURL:       "https://developers.openai.com/codex",
		},
		{
			ID:           "openai-chatgpt",
			Name:         "OpenAI ChatGPT",
			BaseURL:      "https://chatgpt.com/backend-api",
			WireProtocol: catalogWireOpenAIResponses,
			DocURL:       "https://platform.openai.com/docs",
		},
		{
			// Google AI Plan models are ACP only: Google does not allow a third
			// party client to call them directly, so the seed publishes no wire
			// protocol for the provider or its models.
			ID:     "google-ai-plan",
			Name:   "Google AI Plan",
			DocURL: "https://one.google.com/about/ai-premium",
		},
		{
			ID:      "github-copilot",
			Name:    "GitHub Copilot",
			BaseURL: "https://api.githubcopilot.com",
			DocURL:  "https://docs.github.com/copilot",
		},
		{
			ID:      "opencode-go",
			Name:    "OpenCode Go",
			BaseURL: defaultOpenCodeGoBaseURL,
			DocURL:  "https://opencode.ai/docs",
		},
		{
			// Command Code is a coding scheme whose credential authenticates a
			// subscription quota, so the seed classifies the credential itself
			// rather than relying on a plan name marker.
			ID:       "commandcode",
			Name:     "Command Code",
			BaseURL:  defaultCommandCodeBaseURL,
			DocURL:   "https://docs.commandcode.ai",
			AuthType: catalogAuthTypeSubscription,
		},
		{
			ID:      "alibaba-coding-plan",
			Name:    "Alibaba Coding Plan",
			BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DocURL:  "https://help.aliyun.com/zh/model-studio",
		},
		{
			ID:      "kimi-code-plan-global",
			Name:    "Kimi Code Plan (Global)",
			BaseURL: "https://api.moonshot.ai/v1",
			DocURL:  "https://platform.moonshot.ai/docs",
		},
		{
			ID:      "minimax-coding-plan",
			Name:    "MiniMax Coding Plan",
			BaseURL: "https://api.minimax.io/v1",
			DocURL:  "https://platform.minimax.io/docs",
		},
		{
			ID:      "zai-coding-plan",
			Name:    "Z.ai Coding Plan",
			BaseURL: "https://api.z.ai/api/coding/paas/v4",
			DocURL:  "https://docs.z.ai",
		},
		{
			ID:      "tencent-coding-plan",
			Name:    "Tencent Coding Plan",
			BaseURL: "https://api.hunyuan.cloud.tencent.com/v1",
			DocURL:  "https://cloud.tencent.com/document/product/1729",
		},
		{
			ID:      "volcengine-coding-plan",
			Name:    "Volcengine Coding Plan",
			BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			DocURL:  "https://www.volcengine.com/docs/82379",
		},
	}

	for index := range providers {
		provider := &providers[index]
		provider.SourceVersion = catalogSourceSeed
		provider.WireProtocol = normalizeWireProtocol(provider.WireProtocol)
		if provider.WireProtocol == "" {
			provider.WireProtocol = catalogWireOpenAI
		}
		if provider.ID == "google-ai-plan" {
			provider.WireProtocol = ""
		}
		provider.APIPath = defaultAPIPath(provider.WireProtocol)
		for modelIndex := range provider.Models {
			model := &provider.Models[modelIndex]
			model.ProviderID = provider.ID
			if model.Name == "" {
				model.Name = model.ID
			}
			model.WireProtocol = provider.WireProtocol
			model.APIPath = defaultAPIPath(model.WireProtocol)
			if model.BaseURL == "" {
				model.BaseURL = provider.BaseURL
			}
		}
	}

	catalog := NewModelsDevCatalog(providers)
	catalog.setSourceVersion(catalogSourceSeed)
	return catalog
}

// The built-in seed is immutable once it is published, so one instance serves
// every caller that installs no catalog of its own. Building it costs a few
// hundred allocations, which is why the shared instance is built lazily.
var (
	defaultSeedOnce    sync.Once
	defaultSeedCatalog *ModelsDevCatalog
)

// defaultModelsDevSeedCatalog returns the shared DefaultModelsDevSeed catalog.
func defaultModelsDevSeedCatalog() *ModelsDevCatalog {
	defaultSeedOnce.Do(func() {
		defaultSeedCatalog = DefaultModelsDevSeed()
	})
	return defaultSeedCatalog
}
