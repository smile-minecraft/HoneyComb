package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// SubscriptionKind identifies the vendor or gateway a token plan belongs to.
type SubscriptionKind string

// Supported subscription kinds. Every kind maps to a default wire protocol and
// endpoint so an imported plan only has to carry its credentials.
const (
	// SubscriptionMagpie is a Magpie API gateway: the person supplies the
	// gateway base URL and its API key, so a Magpie plan is classified as an
	// API key rather than a subscription. Magpie speaks the OpenAI wire
	// protocol, discovers models through GET /v1/models and addresses grouped
	// models as group/*.
	SubscriptionMagpie SubscriptionKind = "magpie"
	// SubscriptionOpenAI is an OpenAI API key or token plan.
	SubscriptionOpenAI SubscriptionKind = "openai"
	// SubscriptionAnthropic is an Anthropic Claude API key or token plan.
	SubscriptionAnthropic SubscriptionKind = "anthropic"
	// SubscriptionGemini is a Google Gemini API key or token plan.
	SubscriptionGemini SubscriptionKind = "gemini"
	// SubscriptionOpenRouter is an OpenRouter API key.
	SubscriptionOpenRouter SubscriptionKind = "openrouter"
	// SubscriptionDeepSeek is a DeepSeek API key.
	SubscriptionDeepSeek SubscriptionKind = "deepseek"
	// SubscriptionCopilot is a GitHub Copilot token plan.
	SubscriptionCopilot SubscriptionKind = "copilot"
	// SubscriptionOpenCodeGo is an OpenCode Go coding plan: a scheme
	// subscription whose token is used at the OpenCode Go inference endpoint.
	SubscriptionOpenCodeGo SubscriptionKind = "opencodego"
	// SubscriptionCommandCode is a Command Code coding plan.
	SubscriptionCommandCode SubscriptionKind = "commandcode"
	// SubscriptionOpenKodo is an OpenKodo coding plan.
	SubscriptionOpenKodo SubscriptionKind = "openkodo"
	// SubscriptionCustom is any self hosted endpoint that speaks one of the
	// supported wire protocols.
	SubscriptionCustom SubscriptionKind = "custom"
)

// SubscriptionAuthType separates a scheme subscription credential (a coding
// plan such as OpenCode Go, Command Code, OpenKodo or GitHub Copilot) from a
// direct vendor or gateway API key (OpenAI, Anthropic, Gemini, OpenRouter,
// DeepSeek, a Magpie gateway or a custom endpoint key).
// The zero value is not a classification: normalization infers it from the
// plan kind and credential shape, which keeps documents written before this
// field existed working unchanged.
type SubscriptionAuthType string

// The subscription auth types a plan may carry.
const (
	// AuthTypeSubscription marks a scheme subscription or token plan.
	AuthTypeSubscription SubscriptionAuthType = "subscription"
	// AuthTypeAPIKey marks a direct vendor API key or an API gateway key such
	// as the one a Magpie gateway is addressed with.
	AuthTypeAPIKey SubscriptionAuthType = "api_key"
)

// Default endpoints of the hosted subscription kinds. Magpie and custom plans
// have no default and must carry their base URL.
const (
	defaultOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	defaultDeepSeekBaseURL   = "https://api.deepseek.com/v1"
	defaultCopilotBaseURL    = "https://api.githubcopilot.com"

	// Endpoints of the coding scheme subscriptions.
	defaultOpenCodeGoBaseURL  = "https://opencode.ai/inference/go/openai/v1"
	defaultCommandCodeBaseURL = "https://api.commandcode.ai/provider/v1"
	defaultOpenKodoBaseURL    = "https://api.openkodo.dev/v1"
)

// modelGroupPrefix is the Magpie convention that marks a grouped model.
const modelGroupPrefix = "group/"

// modelDiscoveryTimeout bounds one model discovery request when the caller
// passes a nil HTTP client.
const modelDiscoveryTimeout = 30 * time.Second

// maxModelListBytes caps how much of a model discovery response is read.
const maxModelListBytes = 4 << 20

// Errors reported by the subscription catalog.
var (
	// ErrInvalidSubscription reports a plan or document the catalog cannot
	// store.
	ErrInvalidSubscription = errors.New("llm: invalid subscription")
	// ErrUnknownSubscription reports a plan ID the catalog does not hold.
	ErrUnknownSubscription = errors.New("llm: unknown subscription")
	// ErrUnknownModel reports a model ID no enabled subscription declares.
	ErrUnknownModel = errors.New("llm: unknown model")
	// ErrACPOnlySubscription reports a subscription whose credential may only
	// be used inside an ACP session. The vendor of such a plan does not allow a
	// third party client to call its models, so the catalog refuses to build a
	// direct client for it instead of sending a request the vendor rejects.
	ErrACPOnlySubscription = errors.New("llm: subscription requires ACP")
)

// subscriptionSlugPattern is the shape a provider ID may take before the
// catalog will resolve it. It matches the Models.dev provider IDs, which are
// lower case and may carry dots, underscores and hyphens.
var subscriptionSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// isValidProviderSlug reports whether value is a provider ID the catalog may
// look up and a caller may name as a plan kind.
func isValidProviderSlug(value string) bool {
	return subscriptionSlugPattern.MatchString(value)
}

// SubscriptionPlan is one imported token plan, API key or Magpie gateway
// configuration.
//
// A plan is active only when Enabled is true. ImportJSON enables the plans it
// reads unless the document sets enabled to false.
type SubscriptionPlan struct {
	// ID identifies the plan inside a SubscriptionCatalog.
	ID string
	// Name is the human readable plan name. It defaults to ID.
	Name string
	// Kind selects the vendor defaults for the endpoint and wire protocol.
	Kind SubscriptionKind
	// AuthType separates a scheme subscription from a direct vendor or gateway
	// API key. The zero value is inferred during normalization: Copilot,
	// OpenCode Go, Command Code, OpenKodo and access-token-only plans are
	// subscriptions, a Magpie gateway and every other kind are API keys.
	AuthType SubscriptionAuthType
	// WireProtocol overrides the protocol derived from Kind. One of
	// ProviderOpenAI, ProviderAnthropic or ProviderGemini.
	WireProtocol Provider
	// BaseURL overrides the endpoint. Nil falls back to the kind default, so
	// it is only required for Magpie and custom plans.
	BaseURL string
	// APIKey authenticates the plan. Vendor kinds require APIKey or
	// AccessToken.
	APIKey string
	// AccessToken is a bearer credential used when APIKey is empty, for
	// example a GitHub Copilot token.
	AccessToken string
	// ExtraHeaders are added to every request the plan's clients send.
	ExtraHeaders http.Header
	// Models lists the models the plan offers. Declared models are kept when
	// DiscoverModels refreshes the list.
	Models []ModelDescriptor
	// Enabled reports whether the plan may resolve models and build clients.
	Enabled bool
	// DefaultModel is an optional hint for callers that pick a first model.
	DefaultModel string
	// AuthPolicy classifies how the plan's credential may be used. The zero
	// value is a direct credential, which is what every plan written before the
	// field existed relied on, so it stays compatible: a direct key, a
	// subscription quota or an OAuth token are all sent by the client. An ACP
	// only policy is the exception and is refused, because the vendor does not
	// allow a third party client to call those models.
	AuthPolicy CatalogAuthPolicy
	// ZDR asks the vendor for zero data retention handling. It applies to the
	// Command Code plan, whose ZDR mode is a request header.
	ZDR bool
	// Protocol overrides the protocol the plan speaks, for a multi protocol
	// vendor such as OpenKodo. One of "openai-responses", "openai" or
	// "anthropic"; the zero value keeps the kind default.
	Protocol string
	// ReasoningField names the response delta field the vendor streams its
	// reasoning tokens in, for a model that publishes a compatibility name
	// instead of the built in "reasoning_content". The zero value keeps the
	// built in lookup.
	ReasoningField string
	// TokenSource supplies a bearer credential that the client refreshes before
	// every request, which is how an OAuth subscription such as the OpenAI
	// Codex plan stays usable across a token refresh. A plan that carries a
	// TokenSource may leave APIKey and AccessToken empty.
	TokenSource CodexTokenProvider
}

// ModelDescriptor describes one selectable model of a subscription.
type ModelDescriptor struct {
	// ID is the model identifier sent to the provider.
	ID string
	// DisplayName is the human readable model name. It defaults to ID.
	DisplayName string
	// PlanID and PlanName identify the owning subscription.
	PlanID   string
	PlanName string
	// Kind, WireProtocol and AuthType are the owning subscription's vendor,
	// protocol and subscription-or-API-key classification.
	Kind         SubscriptionKind
	WireProtocol Provider
	AuthType     SubscriptionAuthType
	// ContextWindow is the advertised context size in tokens. Zero means the
	// provider did not advertise one.
	ContextWindow int
	// SupportsThinking reports whether the model accepts reasoning requests.
	SupportsThinking bool
	// IsGroup reports a Magpie group/* model that fans out to several
	// upstream models.
	IsGroup bool
}

// Validate reports whether the plan carries everything needed to build a
// client. The check runs on the normalized plan, so defaults from Kind count as
// present.
func (p SubscriptionPlan) Validate() error {
	_, err := p.normalized()
	return err
}

// normalized returns a validated deep copy of p with defaults applied. The
// built-in Models.dev seed answers for provider kinds, so a plan validated
// outside a catalog resolves the same way it would inside one.
func (p SubscriptionPlan) normalized() (SubscriptionPlan, error) {
	return p.normalizedWith(defaultModelsDevSeedCatalog())
}

// normalizedWith returns a validated deep copy of p with defaults applied.
//
// A kind outside the built-in vocabulary is resolved against providers, the
// Models.dev catalog of the caller: the catalog entry of the provider supplies
// the endpoint, the wire protocol, the credential classification and, when the
// plan declares no models of its own, its model list. A kind no catalog entry
// claims is still accepted when it is a valid provider slug and the plan names
// its own endpoint, which is what the custom kind has always done.
func (p SubscriptionPlan) normalizedWith(providers *ModelsDevCatalog) (SubscriptionPlan, error) {
	plan := p.clone()
	plan.ID = strings.TrimSpace(plan.ID)
	if plan.ID == "" {
		return SubscriptionPlan{}, fmt.Errorf("%w: plan id is required", ErrInvalidSubscription)
	}
	plan.Kind = SubscriptionKind(strings.ToLower(strings.TrimSpace(string(plan.Kind))))
	if plan.Kind == "" {
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: kind is required", ErrInvalidSubscription, plan.ID)
	}
	// A provider the Models.dev catalog publishes is a plan kind of its own, so
	// a groq or an alibaba-coding-plan plan needs no separate vocabulary entry.
	var (
		provider CatalogProvider
		listed   bool
	)
	if !plan.Kind.valid() {
		provider, listed = providers.Provider(string(plan.Kind))
		if !listed && (!isValidProviderSlug(string(plan.Kind)) || strings.TrimSpace(plan.BaseURL) == "") {
			return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: unsupported kind %q", ErrInvalidSubscription, plan.ID, plan.Kind)
		}
	}
	plan.Name = strings.TrimSpace(plan.Name)
	if plan.Name == "" {
		plan.Name = plan.ID
	}
	plan.APIKey = strings.TrimSpace(plan.APIKey)
	plan.AccessToken = strings.TrimSpace(plan.AccessToken)
	plan.Protocol = strings.TrimSpace(plan.Protocol)
	plan.ReasoningField = strings.TrimSpace(plan.ReasoningField)

	plan.AuthPolicy = CatalogAuthPolicy(strings.ToLower(strings.TrimSpace(string(plan.AuthPolicy))))
	if plan.AuthPolicy == "" && listed {
		plan.AuthPolicy = provider.AuthPolicy
	}
	switch plan.AuthPolicy {
	case "", CatalogAuthDirectKey, CatalogAuthOAuthDirectAndACP, CatalogAuthACPOnly:
	default:
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: unsupported auth policy %q", ErrInvalidSubscription, plan.ID, plan.AuthPolicy)
	}
	if err := plan.directClientError(); err != nil {
		return SubscriptionPlan{}, err
	}

	if plan.WireProtocol == "" {
		switch {
		case plan.Protocol != "":
			protocol, ok := parsePlanProtocol(plan.Protocol)
			if !ok {
				return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: unsupported wire protocol %q", ErrInvalidSubscription, plan.ID, plan.Protocol)
			}
			plan.WireProtocol = protocol
		case listed && provider.WireProtocol != "":
			plan.WireProtocol = Provider(provider.WireProtocol)
		default:
			plan.WireProtocol = plan.Kind.wireProtocol()
		}
	}
	switch plan.WireProtocol {
	case ProviderOpenAI, ProviderOpenAIResponses, ProviderAnthropic, ProviderGemini:
	default:
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: unsupported wire protocol %q", ErrInvalidSubscription, plan.ID, plan.WireProtocol)
	}
	plan.BaseURL = strings.TrimRight(strings.TrimSpace(plan.BaseURL), "/")
	if plan.BaseURL == "" {
		plan.BaseURL = plan.Kind.baseURL()
	}
	if plan.BaseURL == "" && listed {
		plan.BaseURL = provider.BaseURL
	}
	if plan.BaseURL == "" {
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: base url is required for %s", ErrInvalidSubscription, plan.ID, plan.Kind)
	}
	if !isAbsoluteHTTPURL(plan.BaseURL) {
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: base url %q must be an absolute http(s) url", ErrInvalidSubscription, plan.ID, plan.BaseURL)
	}
	if plan.credential() == "" && plan.Kind != SubscriptionCustom && plan.TokenSource == nil {
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: apiKey or accessToken is required for %s", ErrInvalidSubscription, plan.ID, plan.Kind)
	}
	plan.AuthType = parseSubscriptionAuthType(string(plan.AuthType))
	switch plan.AuthType {
	case "":
		if listed && provider.AuthType != "" {
			plan.AuthType = SubscriptionAuthType(provider.AuthType)
		} else {
			plan.AuthType = inferSubscriptionAuthType(plan.Kind, plan.APIKey, plan.AccessToken)
		}
	case AuthTypeSubscription, AuthTypeAPIKey:
	default:
		return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: unsupported auth type %q", ErrInvalidSubscription, plan.ID, plan.AuthType)
	}
	plan.DefaultModel = strings.TrimSpace(plan.DefaultModel)

	declared := plan.Models
	if len(declared) == 0 && listed {
		// A plan that declares no model of its own offers what the catalog
		// publishes for its provider.
		declared = catalogModelDescriptors(provider)
	}
	models := make([]ModelDescriptor, 0, len(declared))
	seen := make(map[string]struct{}, len(declared))
	for _, model := range declared {
		descriptor, err := plan.normalizeModel(model)
		if err != nil {
			return SubscriptionPlan{}, err
		}
		if _, ok := seen[descriptor.ID]; ok {
			return SubscriptionPlan{}, fmt.Errorf("%w: plan %q: duplicate model %q", ErrInvalidSubscription, plan.ID, descriptor.ID)
		}
		seen[descriptor.ID] = struct{}{}
		models = append(models, descriptor)
	}
	plan.Models = models
	return plan, nil
}

// normalizeModel fills the subscription fields of one declared model.
func (p SubscriptionPlan) normalizeModel(model ModelDescriptor) (ModelDescriptor, error) {
	descriptor := model
	descriptor.ID = strings.TrimSpace(descriptor.ID)
	if descriptor.ID == "" {
		return ModelDescriptor{}, fmt.Errorf("%w: plan %q: model id is required", ErrInvalidSubscription, p.ID)
	}
	descriptor.DisplayName = strings.TrimSpace(descriptor.DisplayName)
	if descriptor.DisplayName == "" {
		descriptor.DisplayName = descriptor.ID
	}
	descriptor.PlanID = p.ID
	descriptor.PlanName = p.Name
	descriptor.Kind = p.Kind
	descriptor.WireProtocol = p.WireProtocol
	descriptor.AuthType = p.AuthType
	descriptor.IsGroup = descriptor.IsGroup || IsGroupModelID(descriptor.ID)
	if descriptor.ContextWindow < 0 {
		descriptor.ContextWindow = 0
	}
	return descriptor, nil
}

// clone returns a deep copy of p.
func (p SubscriptionPlan) clone() SubscriptionPlan {
	out := p
	out.ExtraHeaders = cloneHeader(p.ExtraHeaders)
	if p.Models != nil {
		out.Models = make([]ModelDescriptor, len(p.Models))
		copy(out.Models, p.Models)
	}
	return out
}

// credential returns the credential used to authenticate requests.
func (p SubscriptionPlan) credential() string {
	if p.APIKey != "" {
		return p.APIKey
	}
	return p.AccessToken
}

// directClientError reports whether the plan may build a direct client. A plan
// whose credential belongs to an ACP only subscription is refused: its vendor
// does not allow a third party client to call the models, so the only correct
// destination for that credential is an ACP session.
func (p SubscriptionPlan) directClientError() error {
	if p.AuthPolicy == CatalogAuthACPOnly {
		return fmt.Errorf("%w: plan %q (%s) may only be used through an ACP session", ErrACPOnlySubscription, p.ID, p.Kind)
	}
	return nil
}

// parsePlanProtocol maps a plan level protocol override, including the aliases
// people write for it, onto a Provider. The bool reports whether raw was
// recognised.
func parsePlanProtocol(raw string) (Provider, bool) {
	switch normalizeKey(raw) {
	case "openai", "openaicompatible", "openaichat", "chat", "completions", "chatcompletions":
		return ProviderOpenAI, true
	case "openairesponses", "responses", "responsesapi":
		return ProviderOpenAIResponses, true
	case "anthropic", "claude", "messages", "anthropicmessages":
		return ProviderAnthropic, true
	case "gemini", "google", "googlegemini", "generatecontent":
		return ProviderGemini, true
	default:
		return "", false
	}
}

// catalogModelDescriptors lists the models a Models.dev provider publishes as
// plan descriptors. The protocol, kind and plan identity are filled in by
// normalization, which owns them.
func catalogModelDescriptors(provider CatalogProvider) []ModelDescriptor {
	descriptors := make([]ModelDescriptor, 0, len(provider.Models))
	for _, model := range provider.Models {
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		descriptors = append(descriptors, ModelDescriptor{
			ID:               id,
			DisplayName:      strings.TrimSpace(model.Name),
			ContextWindow:    model.ContextWindow,
			SupportsThinking: model.SupportsThinking,
		})
	}
	return descriptors
}

// valid reports whether k is a supported subscription kind.
func (k SubscriptionKind) valid() bool {
	switch k {
	case SubscriptionMagpie, SubscriptionOpenAI, SubscriptionAnthropic, SubscriptionGemini,
		SubscriptionOpenRouter, SubscriptionDeepSeek, SubscriptionCopilot, SubscriptionOpenCodeGo,
		SubscriptionCommandCode, SubscriptionOpenKodo, SubscriptionCustom:
		return true
	default:
		return false
	}
}

// wireProtocol returns the default wire protocol of k.
func (k SubscriptionKind) wireProtocol() Provider {
	switch k {
	case SubscriptionAnthropic:
		return ProviderAnthropic
	case SubscriptionGemini:
		return ProviderGemini
	case SubscriptionOpenKodo:
		// OpenKodo recommends the Responses API, which is the protocol its
		// vendor profile pins. A plan that prefers chat completions or the
		// Anthropic messages protocol says so through Protocol.
		return defaultOpenKodoProtocol.Provider()
	default:
		return ProviderOpenAI
	}
}

// baseURL returns the default endpoint of k, or an empty string when the kind
// has no well known endpoint.
func (k SubscriptionKind) baseURL() string {
	switch k {
	case SubscriptionOpenAI:
		return defaultOpenAIBaseURL
	case SubscriptionAnthropic:
		return defaultAnthropicBaseURL
	case SubscriptionGemini:
		return defaultGeminiBaseURL
	case SubscriptionOpenRouter:
		return defaultOpenRouterBaseURL
	case SubscriptionDeepSeek:
		return defaultDeepSeekBaseURL
	case SubscriptionCopilot:
		return defaultCopilotBaseURL
	case SubscriptionOpenCodeGo:
		return defaultOpenCodeGoBaseURL
	case SubscriptionCommandCode:
		return defaultCommandCodeBaseURL
	case SubscriptionOpenKodo:
		return defaultOpenKodoBaseURL
	default:
		return ""
	}
}

// IsGroupModelID reports whether id names a Magpie group model.
func IsGroupModelID(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), modelGroupPrefix)
}

// isAbsoluteHTTPURL reports whether raw is an absolute http or https URL.
func isAbsoluteHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https")
}

// cloneHeader returns a deep copy of h.
func cloneHeader(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for key, values := range h {
		out[key] = append([]string(nil), values...)
	}
	return out
}

// SubscriptionCatalog holds the imported plans and resolves model IDs to
// clients. It is safe for concurrent use and its zero value is ready to use.
type SubscriptionCatalog struct {
	mu    sync.RWMutex
	plans map[string]SubscriptionPlan
	// modelsDev is the Models.dev catalog the catalog resolves the provider
	// kinds the built-in vocabulary does not know against. Nil uses the
	// built-in DefaultModelsDevSeed.
	modelsDev *ModelsDevCatalog
}

// NewSubscriptionCatalog returns an empty catalog.
func NewSubscriptionCatalog() *SubscriptionCatalog {
	return &SubscriptionCatalog{plans: map[string]SubscriptionPlan{}}
}

// SetModelsDevCatalog installs the Models.dev catalog the subscription catalog
// resolves a provider kind against, so an imported groq or
// alibaba-coding-plan plan picks up the endpoint, protocol, credential
// classification and models that catalog publishes. A nil catalog restores the
// built-in DefaultModelsDevSeed. It is safe to call while other goroutines read
// or write plans.
func (c *SubscriptionCatalog) SetModelsDevCatalog(providers *ModelsDevCatalog) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.modelsDev = providers
}

// modelsDevCatalog returns the Models.dev catalog the catalog resolves provider
// kinds against.
func (c *SubscriptionCatalog) modelsDevCatalog() *ModelsDevCatalog {
	if c == nil {
		return defaultModelsDevSeedCatalog()
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.modelsDev != nil {
		return c.modelsDev
	}
	return defaultModelsDevSeedCatalog()
}

// Upsert validates plan and stores it under its ID, replacing a previous plan
// with the same ID.
func (c *SubscriptionCatalog) Upsert(plan SubscriptionPlan) error {
	if c == nil {
		return fmt.Errorf("%w: catalog is nil", ErrInvalidSubscription)
	}
	normalized, err := plan.normalizedWith(c.modelsDevCatalog())
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plans == nil {
		c.plans = map[string]SubscriptionPlan{}
	}
	c.plans[normalized.ID] = normalized
	return nil
}

// Remove drops the plan with planID. It reports ErrUnknownSubscription when the
// catalog does not hold it.
func (c *SubscriptionCatalog) Remove(planID string) error {
	if c == nil {
		return fmt.Errorf("%w: catalog is nil", ErrUnknownSubscription)
	}
	id := strings.TrimSpace(planID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.plans[id]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSubscription, id)
	}
	delete(c.plans, id)
	return nil
}

// Plan returns a copy of the plan with planID.
func (c *SubscriptionCatalog) Plan(planID string) (SubscriptionPlan, bool) {
	if c == nil {
		return SubscriptionPlan{}, false
	}
	id := strings.TrimSpace(planID)
	c.mu.RLock()
	defer c.mu.RUnlock()
	plan, ok := c.plans[id]
	if !ok {
		return SubscriptionPlan{}, false
	}
	return plan.clone(), true
}

// Plans returns every imported plan, enabled or not, ordered by ID.
func (c *SubscriptionCatalog) Plans() []SubscriptionPlan {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := c.sortedPlanIDs()
	plans := make([]SubscriptionPlan, 0, len(ids))
	for _, id := range ids {
		plans = append(plans, c.plans[id].clone())
	}
	return plans
}

// Models returns every model the enabled plans declare, ordered by plan ID and
// declaration order. A model ID offered by several plans is reported once, from
// the first enabled plan that declares it in ID order.
func (c *SubscriptionCatalog) Models() []ModelDescriptor {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var models []ModelDescriptor
	seen := map[string]struct{}{}
	for _, id := range c.sortedPlanIDs() {
		plan := c.plans[id]
		if !plan.Enabled {
			continue
		}
		for _, model := range plan.Models {
			if _, ok := seen[model.ID]; ok {
				continue
			}
			seen[model.ID] = struct{}{}
			models = append(models, model)
		}
	}
	return models
}

// ResolveModel resolves modelID against the enabled plans and returns the
// model descriptor together with the options that build its client.
//
// A plan whose ID prefixes the model as "planID/modelID" is matched first, so
// two plans offering the same model ID stay reachable.
func (c *SubscriptionCatalog) ResolveModel(modelID string) (ModelDescriptor, Options, error) {
	if c == nil {
		return ModelDescriptor{}, Options{}, fmt.Errorf("%w: catalog is nil", ErrUnknownModel)
	}
	id := strings.TrimSpace(modelID)
	if id == "" {
		return ModelDescriptor{}, Options{}, fmt.Errorf("%w: model id is required", ErrUnknownModel)
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	// Prefer exact model ID matches across enabled plans before falling back to
	// planID/modelID disambiguation so vendor-prefixed IDs such as OpenRouter's
	// "openai/gpt-4o" never get hijacked by a plan named "openai".
	for _, planID := range c.sortedPlanIDs() {
		plan := c.plans[planID]
		if !plan.Enabled {
			continue
		}
		for _, model := range plan.Models {
			if model.ID != id {
				continue
			}
			if err := plan.directClientError(); err != nil {
				return ModelDescriptor{}, Options{}, err
			}
			return model, plan.options(), nil
		}
	}
	if planID, rest, ok := strings.Cut(id, "/"); ok {
		plan, exists := c.plans[planID]
		if exists && plan.Enabled {
			for _, model := range plan.Models {
				if model.ID != rest {
					continue
				}
				if err := plan.directClientError(); err != nil {
					return ModelDescriptor{}, Options{}, err
				}
				return model, plan.options(), nil
			}
		}
	}
	return ModelDescriptor{}, Options{}, fmt.Errorf("%w: %q", ErrUnknownModel, id)
}

// ClientForModel resolves modelID and builds a client for it. A nil httpClient
// uses the default transport. The ACP only guard of ResolveModel runs first, so
// a plan that may only be used through an ACP session never reaches a client.
func (c *SubscriptionCatalog) ClientForModel(modelID string, httpClient *http.Client) (Client, ModelDescriptor, error) {
	model, opts, err := c.ResolveModel(modelID)
	if err != nil {
		return nil, ModelDescriptor{}, err
	}
	opts.HTTPClient = httpClient
	client, err := NewClient(opts)
	if err != nil {
		return nil, ModelDescriptor{}, err
	}
	return client, model, nil
}

// ImportJSON imports one or more subscriptions from raw JSON and stores them
// in the catalog. Every plan is validated before anything is stored, so a
// failing document leaves the catalog untouched.
//
// Supported documents:
//
//   - a single plan object, e.g. {"id":"openai","kind":"openai","apiKey":"...","models":["gpt-4o"]}
//   - an array of plan objects
//   - a wrapper object, e.g. {"subscriptions":[...]} or {"plans":[...]}
//   - a Magpie configuration, e.g. {"baseUrl":"https://magpie.example","apiKey":"...","models":["group/workbee"]}
//
// Field names are matched case and separator insensitively, so baseUrl,
// base_url and BaseURL all decode the same field. A Magpie configuration
// without an explicit id is imported as magpie-<host>.
func (c *SubscriptionCatalog) ImportJSON(raw []byte) ([]SubscriptionPlan, error) {
	if c == nil {
		return nil, fmt.Errorf("%w: catalog is nil", ErrInvalidSubscription)
	}
	plans, err := parseSubscriptionDocument(raw)
	if err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return nil, fmt.Errorf("%w: document declares no subscriptions", ErrInvalidSubscription)
	}

	providers := c.modelsDevCatalog()
	imported := make([]SubscriptionPlan, 0, len(plans))
	for _, plan := range plans {
		normalized, err := plan.normalizedWith(providers)
		if err != nil {
			return nil, err
		}
		imported = append(imported, normalized)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plans == nil {
		c.plans = map[string]SubscriptionPlan{}
	}
	for _, plan := range imported {
		c.plans[plan.ID] = plan
	}

	out := make([]SubscriptionPlan, 0, len(imported))
	for _, plan := range imported {
		out = append(out, plan.clone())
	}
	return out, nil
}

// DiscoverModels lists the models a subscription exposes and stores them in the
// catalog. Magpie and every OpenAI-compatible endpoint answer GET <baseURL>/models
// with a model list; the conventional baseURL/models and baseURL/v1/models
// paths are probed in that order. Discovered models refresh the plan's model
// list without dropping models the plan declared itself.
func (c *SubscriptionCatalog) DiscoverModels(ctx context.Context, planID string, httpClient *http.Client) ([]ModelDescriptor, error) {
	if c == nil {
		return nil, fmt.Errorf("%w: catalog is nil", ErrUnknownSubscription)
	}
	id := strings.TrimSpace(planID)
	if id == "" {
		return nil, fmt.Errorf("%w: plan id is required", ErrUnknownSubscription)
	}
	plan, ok := c.Plan(id)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSubscription, id)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: modelDiscoveryTimeout}
	}

	discovered, err := fetchModelList(ctx, plan, httpClient)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	current, ok := c.plans[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSubscription, id)
	}
	current.Models = mergeDiscoveredModels(current, discovered)
	c.plans[id] = current

	updated := make([]ModelDescriptor, len(current.Models))
	copy(updated, current.Models)
	return updated, nil
}

// options builds the client options of the plan.
//
// The plan's credential becomes the API key of the client, a TokenSource, when
// the plan carries one, is handed to the client so every request picks up a
// refreshed access token, and the reasoning compatibility hint travels with the
// options so the adapter reads the reasoning delta the vendor streams. A
// Command Code plan with ZDR enabled also sends the zero data retention marker
// with every request.
func (p SubscriptionPlan) options() Options {
	headers := cloneHeader(p.ExtraHeaders)
	if p.Kind == SubscriptionCommandCode && p.ZDR {
		// CommandCodeHeaders builds the marker header from the vendor profile,
		// so the header name and value stay defined in one place.
		if headers == nil {
			headers = http.Header{}
		}
		for name, values := range CommandCodeHeaders(CommandCodeOptions{ZDR: true}) {
			for _, value := range values {
				headers.Set(name, value)
			}
		}
	}
	return Options{
		Provider:       p.WireProtocol,
		BaseURL:        p.BaseURL,
		APIKey:         p.credential(),
		Headers:        headers,
		ReasoningField: p.ReasoningField,
		TokenSource:    p.TokenSource,
	}
}

// sortedPlanIDs returns the plan IDs in ascending order. The caller holds the
// catalog lock.
func (c *SubscriptionCatalog) sortedPlanIDs() []string {
	ids := make([]string, 0, len(c.plans))
	for id := range c.plans {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// mergeDiscoveredModels folds discovered into the models a plan already holds.
func mergeDiscoveredModels(plan SubscriptionPlan, discovered []ModelDescriptor) []ModelDescriptor {
	out := make([]ModelDescriptor, 0, len(plan.Models)+len(discovered))
	index := make(map[string]int, len(plan.Models))
	for _, model := range plan.Models {
		index[model.ID] = len(out)
		out = append(out, model)
	}
	for _, found := range discovered {
		descriptor := found
		// A scheme subscription knows its own model metadata, so a discovered
		// entry is filled in from the vendor profile before the plan fields are
		// applied: the display name, context window and reasoning support the
		// endpoint did not advertise come from the profile, while the plan keeps
		// ownership of the kind, protocol and auth type.
		switch plan.Kind {
		case SubscriptionCommandCode:
			descriptor = EnrichCommandCodeModel(descriptor)
		case SubscriptionOpenKodo:
			descriptor = EnrichOpenKodoModel(descriptor)
		}
		descriptor.PlanID = plan.ID
		descriptor.PlanName = plan.Name
		descriptor.Kind = plan.Kind
		descriptor.WireProtocol = plan.WireProtocol
		descriptor.AuthType = plan.AuthType
		descriptor.IsGroup = descriptor.IsGroup || IsGroupModelID(descriptor.ID)
		position, ok := index[descriptor.ID]
		if !ok {
			index[descriptor.ID] = len(out)
			out = append(out, descriptor)
			continue
		}
		merged := out[position]
		if descriptor.DisplayName != "" && descriptor.DisplayName != descriptor.ID {
			merged.DisplayName = descriptor.DisplayName
		}
		if merged.DisplayName == "" {
			merged.DisplayName = descriptor.ID
		}
		if descriptor.ContextWindow > 0 {
			merged.ContextWindow = descriptor.ContextWindow
		}
		merged.SupportsThinking = merged.SupportsThinking || descriptor.SupportsThinking
		merged.IsGroup = merged.IsGroup || descriptor.IsGroup
		merged.AuthType = plan.AuthType
		out[position] = merged
	}
	return out
}

// fetchModelList probes the discovery endpoints of plan in order.
func fetchModelList(ctx context.Context, plan SubscriptionPlan, httpClient *http.Client) ([]ModelDescriptor, error) {
	endpoints := discoveryURLs(plan.BaseURL)
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("%w: plan %q: base url is required for discovery", ErrInvalidSubscription, plan.ID)
	}
	var lastErr error
	for _, endpoint := range endpoints {
		models, status, err := fetchModelListFrom(ctx, plan, endpoint, httpClient)
		if err == nil {
			return models, nil
		}
		lastErr = err
		if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

// discoveryURLs returns the candidate model list endpoints of baseURL.
func discoveryURLs(baseURL string) []string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil
	}
	endpoints := []string{base + "/models"}
	switch {
	case strings.HasSuffix(base, "/v1"), strings.HasSuffix(base, "/v1beta"), strings.HasSuffix(base, "/v1alpha"):
	default:
		endpoints = append(endpoints, base+"/v1/models")
	}
	return endpoints
}

// fetchModelListFrom performs one discovery request.
func fetchModelListFrom(ctx context.Context, plan SubscriptionPlan, endpoint string, httpClient *http.Client) ([]ModelDescriptor, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("llm: build model discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	for key, values := range plan.ExtraHeaders {
		req.Header.Del(key)
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	applyPlanCredential(req.Header, plan)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("llm: discover models from %s: %w", endpoint, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		apiErr := responseError(plan.WireProtocol, resp)
		return nil, resp.StatusCode, fmt.Errorf("llm: discover models from %s: %w", endpoint, apiErr)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxModelListBytes))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("llm: read model list from %s: %w", endpoint, err)
	}
	models, err := parseModelList(raw)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("llm: discover models from %s: %w", endpoint, err)
	}
	return models, resp.StatusCode, nil
}

// applyPlanCredential adds the credential headers of plan to header.
func applyPlanCredential(header http.Header, plan SubscriptionPlan) {
	credential := plan.credential()
	if credential == "" {
		return
	}
	switch plan.WireProtocol {
	case ProviderAnthropic:
		header.Set("anthropic-version", anthropicVersion)
		header.Set("x-api-key", credential)
	case ProviderGemini:
		header.Set("x-goog-api-key", credential)
	default:
		header.Set("Authorization", "Bearer "+credential)
	}
}

// parseSubscriptionDocument decodes any supported import document.
func parseSubscriptionDocument(raw []byte) ([]SubscriptionPlan, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty subscription document", ErrInvalidSubscription)
	}
	switch trimmed[0] {
	case '[':
		return parsePlanList(trimmed)
	case '{':
		fields, err := decodeFields(trimmed)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"subscriptions", "plans"} {
			if nested, ok := fields.raw(key); ok {
				return parseSubscriptionDocument(nested)
			}
		}
		if nested, ok := fields.raw("subscription"); ok {
			plan, err := parsePlanObject(nested)
			if err != nil {
				return nil, err
			}
			return []SubscriptionPlan{plan}, nil
		}
		if looksLikeMagpieConfig(fields) {
			plan, err := parseMagpieConfig(fields)
			if err != nil {
				return nil, err
			}
			return []SubscriptionPlan{plan}, nil
		}
		plan, err := parsePlanObject(trimmed)
		if err != nil {
			return nil, err
		}
		return []SubscriptionPlan{plan}, nil
	default:
		return nil, fmt.Errorf("%w: document must be a json object or array", ErrInvalidSubscription)
	}
}

// parsePlanList decodes a JSON array of plan objects.
func parsePlanList(raw []byte) ([]SubscriptionPlan, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: decode subscription list: %v", ErrInvalidSubscription, err)
	}
	plans := make([]SubscriptionPlan, 0, len(items))
	for index, item := range items {
		plan, err := parsePlanObject(item)
		if err != nil {
			return nil, fmt.Errorf("subscription %d: %w", index, err)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// looksLikeMagpieConfig reports a document that names no kind and reads as a
// Magpie gateway configuration.
func looksLikeMagpieConfig(fields objectFields) bool {
	for _, key := range []string{"kind", "provider", "type"} {
		if _, ok := fields.raw(key); ok {
			return false
		}
	}
	if _, ok := fields.raw("baseUrl"); ok {
		return true
	}
	_, ok := fields.raw("models")
	return ok
}

// parsePlanObject decodes one subscription plan object.
func parsePlanObject(raw []byte) (SubscriptionPlan, error) {
	fields, err := decodeFields(raw)
	if err != nil {
		return SubscriptionPlan{}, err
	}
	models, err := fields.models("models")
	if err != nil {
		return SubscriptionPlan{}, err
	}
	plan := SubscriptionPlan{
		ID:           fields.text("id", "planId", "slug"),
		Name:         fields.text("name", "title", "label"),
		Kind:         parseSubscriptionKind(fields.text("kind", "provider", "type")),
		WireProtocol: parseWireProtocol(fields.text("wireProtocol", "protocol", "wire")),
		BaseURL:      fields.text("baseUrl", "url", "endpoint"),
		APIKey:       fields.text("apiKey", "key"),
		AccessToken:  fields.text("accessToken", "token", "bearerToken"),
		AuthType:     parseSubscriptionAuthType(fields.text("authType", "auth_type", "category")),
		ExtraHeaders: fields.header("extraHeaders", "headers"),
		Models:       models,
		Enabled:      fields.enabled(),
		DefaultModel: fields.text("defaultModel", "defaultModelId", "model"),
	}
	return plan, nil
}

// parseMagpieConfig decodes a Magpie gateway configuration as one plan.
func parseMagpieConfig(fields objectFields) (SubscriptionPlan, error) {
	models, err := fields.models("models")
	if err != nil {
		return SubscriptionPlan{}, err
	}
	baseURL := fields.text("baseUrl", "url", "endpoint", "gateway")
	authType := parseSubscriptionAuthType(fields.text("authType", "auth_type", "category"))
	if authType == "" {
		// A Magpie configuration carries the gateway API key, so a document
		// that names no auth type is an API key plan.
		authType = AuthTypeAPIKey
	}
	plan := SubscriptionPlan{
		ID:           fields.text("id", "planId"),
		Name:         fields.text("name", "title"),
		Kind:         SubscriptionMagpie,
		WireProtocol: parseWireProtocol(fields.text("wireProtocol", "protocol", "wire")),
		BaseURL:      baseURL,
		APIKey:       fields.text("apiKey", "key"),
		AccessToken:  fields.text("accessToken", "token", "bearerToken"),
		AuthType:     authType,
		ExtraHeaders: fields.header("extraHeaders", "headers"),
		Models:       models,
		Enabled:      fields.enabled(),
		DefaultModel: fields.text("defaultModel", "defaultModelId", "model"),
	}
	if plan.ID == "" {
		plan.ID = magpiePlanID(baseURL)
	}
	if plan.Name == "" {
		plan.Name = "Magpie"
	}
	return plan, nil
}

// magpiePlanID derives a stable plan ID from a Magpie base URL.
func magpiePlanID(baseURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" {
		return "magpie"
	}
	return "magpie-" + parsed.Host
}

// parseSubscriptionKind normalizes a vendor name and its common aliases.
func parseSubscriptionKind(value string) SubscriptionKind {
	normalized := normalizeKey(value)
	switch normalized {
	case "openaicompatible":
		return SubscriptionCustom
	case "claude":
		return SubscriptionAnthropic
	case "google", "googlegemini":
		return SubscriptionGemini
	case "github", "githubcopilot":
		return SubscriptionCopilot
	case "opencode", "opencodego":
		return SubscriptionOpenCodeGo
	case "commandcode", "commandcodeplan":
		return SubscriptionCommandCode
	case "openkodo":
		return SubscriptionOpenKodo
	}
	// A value the vocabulary does not know is kept as the provider slug it
	// already is, so a provider the Models.dev catalog publishes
	// (alibaba-coding-plan, openai-codex, groq) stays addressable. A value that
	// is not a slug keeps the separator free spelling the aliases above use.
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if isValidProviderSlug(trimmed) {
		return SubscriptionKind(trimmed)
	}
	return SubscriptionKind(normalized)
}

// parseSubscriptionAuthType normalizes an auth type spelling. An unknown value
// is returned as written (trimmed and lowered) so plan validation can refuse
// it instead of silently reclassifying the plan.
func parseSubscriptionAuthType(value string) SubscriptionAuthType {
	return SubscriptionAuthType(strings.ToLower(strings.TrimSpace(value)))
}

// inferSubscriptionAuthType classifies a plan that names no auth type: the
// coding scheme kinds (Copilot, OpenCode Go, Command Code and OpenKodo) are
// subscriptions, as is any plan carrying only an access token. A Magpie
// gateway is an API key even when the document carries only an access token,
// and every other kind carries a direct vendor API key.
func inferSubscriptionAuthType(kind SubscriptionKind, apiKey, accessToken string) SubscriptionAuthType {
	switch kind {
	case SubscriptionCopilot, SubscriptionOpenCodeGo, SubscriptionCommandCode, SubscriptionOpenKodo:
		return AuthTypeSubscription
	case SubscriptionMagpie:
		return AuthTypeAPIKey
	}
	if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(accessToken) != "" {
		return AuthTypeSubscription
	}
	return AuthTypeAPIKey
}

// parseWireProtocol normalizes a wire protocol name.
func parseWireProtocol(value string) Provider {
	switch normalizeKey(value) {
	case "":
		return ""
	case "openai", "openaicompatible", "chatcompletions":
		return ProviderOpenAI
	case "openairesponses", "responses", "responsesapi":
		return ProviderOpenAIResponses
	case "anthropic", "claude", "messages":
		return ProviderAnthropic
	case "gemini", "google", "googlegemini":
		return ProviderGemini
	default:
		return Provider(strings.ToLower(strings.TrimSpace(value)))
	}
}

// parseModelList decodes a discovery response in any of the shapes providers
// use: a bare array, {"data":[...]}, {"models":[...]} or an object keyed by
// model ID.
func parseModelList(raw []byte) ([]ModelDescriptor, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty model list", ErrInvalidSubscription)
	}
	switch trimmed[0] {
	case '[':
		return parseModelEntries(trimmed)
	case '{':
		fields, err := decodeFields(trimmed)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"data", "models", "items", "result"} {
			if nested, ok := fields.raw(key); ok {
				return parseModelList(nested)
			}
		}
		return nil, fmt.Errorf("%w: model list object carries no data or models field", ErrInvalidSubscription)
	default:
		return nil, fmt.Errorf("%w: model list must be a json object or array", ErrInvalidSubscription)
	}
}

// parseModelEntries decodes an array of model references.
func parseModelEntries(raw []byte) ([]ModelDescriptor, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: decode model list: %v", ErrInvalidSubscription, err)
	}
	models := make([]ModelDescriptor, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for index, item := range items {
		model, err := parseModelRef(item, "")
		if err != nil {
			return nil, fmt.Errorf("model %d: %w", index, err)
		}
		if _, ok := seen[model.ID]; ok {
			continue
		}
		seen[model.ID] = struct{}{}
		models = append(models, model)
	}
	return models, nil
}

// parseModelRef decodes a model declared as a bare ID or as an object. When
// the entry carries no ID it falls back to fallbackID, which the map key of a
// keyed model list supplies.
func parseModelRef(raw json.RawMessage, fallbackID string) (ModelDescriptor, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		trimmed = nil
	}
	if trimmed == nil {
		id := strings.TrimSpace(fallbackID)
		if id == "" {
			return ModelDescriptor{}, fmt.Errorf("%w: model id is required", ErrInvalidSubscription)
		}
		return ModelDescriptor{ID: id, DisplayName: id, IsGroup: IsGroupModelID(id)}, nil
	}
	if trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return ModelDescriptor{}, fmt.Errorf("%w: decode model id: %v", ErrInvalidSubscription, err)
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return ModelDescriptor{}, fmt.Errorf("%w: model id is required", ErrInvalidSubscription)
		}
		return ModelDescriptor{ID: id, DisplayName: id, IsGroup: IsGroupModelID(id)}, nil
	}
	if trimmed[0] != '{' {
		return ModelDescriptor{}, fmt.Errorf("%w: model entries must be strings or objects", ErrInvalidSubscription)
	}
	fields, err := decodeFields(trimmed)
	if err != nil {
		return ModelDescriptor{}, err
	}
	id := fields.text("id", "model", "modelId", "name")
	if id == "" {
		id = strings.TrimSpace(fallbackID)
	}
	// Strip Gemini's resource prefix ("models/gemini-2.5-pro" -> "gemini-2.5-pro")
	// so discovered IDs work directly with the streaming endpoint.
	id = strings.TrimPrefix(id, "models/")
	if id == "" {
		return ModelDescriptor{}, fmt.Errorf("%w: model id is required", ErrInvalidSubscription)
	}
	displayName := fields.text("displayName", "title", "label")
	if displayName == "" {
		displayName = strings.TrimPrefix(fields.text("name"), "models/")
	}
	if displayName == "" {
		displayName = id
	}
	return ModelDescriptor{
		ID:               id,
		DisplayName:      displayName,
		ContextWindow:    fields.integer("contextWindow", "contextLength", "context", "maxInputTokens", "inputTokenLimit"),
		SupportsThinking: fields.boolean("supportsThinking", "thinking", "reasoning"),
		IsGroup:          fields.boolean("isGroup") || IsGroupModelID(id),
	}, nil
}

// objectFields indexes a JSON object by normalized keys so that camelCase,
// snake_case and kebab-case spellings of a field all resolve the same way.
type objectFields map[string]json.RawMessage

// decodeFields decodes a JSON object into an indexed field set.
func decodeFields(raw []byte) (objectFields, error) {
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, fmt.Errorf("%w: decode json object: %v", ErrInvalidSubscription, err)
	}
	fields := make(objectFields, len(generic))
	for key, value := range generic {
		fields[normalizeKey(key)] = value
	}
	return fields, nil
}

// normalizeKey lowercases key and drops separators so field names compare
// uniformly.
func normalizeKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(key)) {
		switch r {
		case '_', '-', ' ', '.', '/':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// raw returns the value of the first present key.
func (f objectFields) raw(keys ...string) (json.RawMessage, bool) {
	for _, key := range keys {
		value, ok := f[normalizeKey(key)]
		if ok {
			return value, true
		}
	}
	return nil, false
}

// text returns the first non-empty string value among keys.
func (f objectFields) text(keys ...string) string {
	for _, key := range keys {
		raw, ok := f[normalizeKey(key)]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			continue
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// integer returns the first integer value among keys, or zero.
func (f objectFields) integer(keys ...string) int {
	for _, key := range keys {
		raw, ok := f[normalizeKey(key)]
		if !ok {
			continue
		}
		var value int
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
		var floatValue float64
		if err := json.Unmarshal(raw, &floatValue); err == nil {
			return int(floatValue)
		}
	}
	return 0
}

// boolean reports whether any of keys is a JSON true.
func (f objectFields) boolean(keys ...string) bool {
	for _, key := range keys {
		raw, ok := f[normalizeKey(key)]
		if !ok {
			continue
		}
		var value bool
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return false
}

// enabled reports whether a plan document enables its plan. An absent flag
// enables the plan; an explicit enabled:false or disabled:true disables it.
func (f objectFields) enabled() bool {
	if f.boolean("disabled", "archived") {
		return false
	}
	raw, ok := f.raw("enabled", "active")
	if !ok {
		return true
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return true
	}
	return value
}

// header decodes a header map of string or string list values.
func (f objectFields) header(keys ...string) http.Header {
	for _, key := range keys {
		raw, ok := f[normalizeKey(key)]
		if !ok {
			continue
		}
		var single map[string]string
		if err := json.Unmarshal(raw, &single); err == nil {
			header := http.Header{}
			for name, value := range single {
				header.Set(name, value)
			}
			return header
		}
		var multi map[string][]string
		if err := json.Unmarshal(raw, &multi); err == nil {
			header := http.Header{}
			for name, values := range multi {
				for _, value := range values {
					header.Add(name, value)
				}
			}
			return header
		}
	}
	return nil
}

// models decodes a model declaration of a plan or gateway configuration.
func (f objectFields) models(key string) ([]ModelDescriptor, error) {
	raw, ok := f.raw(key)
	if !ok {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if trimmed[0] == '[' {
		return parseModelEntries(trimmed)
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: models must be an array or object", ErrInvalidSubscription)
	}
	var byID map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &byID); err != nil {
		return nil, fmt.Errorf("%w: decode models: %v", ErrInvalidSubscription, err)
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	models := make([]ModelDescriptor, 0, len(ids))
	for _, id := range ids {
		model, err := parseModelRef(byID[id], strings.TrimSpace(id))
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", id, err)
		}
		models = append(models, model)
	}
	return models, nil
}
