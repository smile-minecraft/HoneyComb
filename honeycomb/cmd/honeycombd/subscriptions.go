package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Gateway events the subscription read models publish, so a shell refetches its
// plan list and its WorkBee model picker without polling.
const (
	eventSubscriptionsChanged = "subscriptions.changed"
	eventWorkBeeModelChanged  = "workbee.model.changed"
)

// Subscription plan kinds honeycombd stores. They are the vendor set of the
// WorkBee subscription catalog, repeated here because the daemon may not import
// a WorkBee internal package.
const (
	subscriptionKindMagpie     = "magpie"
	subscriptionKindOpenAI     = "openai"
	subscriptionKindAnthropic  = "anthropic"
	subscriptionKindGemini     = "gemini"
	subscriptionKindOpenRouter = "openrouter"
	subscriptionKindDeepSeek   = "deepseek"
	subscriptionKindCopilot    = "copilot"
	// The coding scheme subscriptions: OpenCode Go, Command Code and OpenKodo.
	subscriptionKindOpenCodeGo  = "opencodego"
	subscriptionKindCommandCode = "commandcode"
	subscriptionKindOpenKodo    = "openkodo"
	subscriptionKindCustom      = "custom"
)

// Subscription auth types honeycombd stores. A plan is either a scheme
// subscription credential or a direct vendor or gateway API key (a Magpie
// gateway is addressed with its API key); plans persisted before this
// classification existed carry no authType and are classified by kind.
const (
	subscriptionAuthTypeSubscription = "subscription"
	subscriptionAuthTypeAPIKey       = "api_key"
)

// Subscription auth policies a plan is classified by: a direct key, a dual
// OAuth-and-ACP track, or an ACP only consumer subscription that must never be
// stored as a direct credential.
const (
	subscriptionAuthPolicyDirectKey      = "direct_key"
	subscriptionAuthPolicyOAuthDirectACP = "oauth_direct_and_acp"
	subscriptionAuthPolicyACPOnly        = "acp_only"
)

// commandCodeZDRHeader asks the Command Code endpoint to keep no request data.
const commandCodeZDRHeader = "X-Command-Code-ZDR"

// Wire protocols a subscription plan speaks.
const (
	wireProtocolOpenAI          = "openai"
	wireProtocolAnthropic       = "anthropic"
	wireProtocolGemini          = "gemini"
	wireProtocolOpenAIResponses = "openai-responses"
)

// Default endpoints of the hosted kinds. Magpie and custom plans have no default
// and must carry their base URL.
const (
	subscriptionOpenAIBaseURL     = "https://api.openai.com/v1"
	subscriptionAnthropicBaseURL  = "https://api.anthropic.com/v1"
	subscriptionGeminiBaseURL     = "https://generativelanguage.googleapis.com/v1beta"
	subscriptionOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	subscriptionDeepSeekBaseURL   = "https://api.deepseek.com/v1"
	subscriptionCopilotBaseURL    = "https://api.githubcopilot.com"

	// Endpoints of the coding scheme subscriptions.
	subscriptionOpenCodeGoBaseURL  = "https://opencode.ai/inference/go/openai/v1"
	subscriptionCommandCodeBaseURL = "https://api.commandcode.ai/provider/v1"
	subscriptionOpenKodoBaseURL    = "https://api.openkodo.dev/v1"
)

// subscriptionModelGroupPrefix is the Magpie convention that marks a model which
// fans out to several upstream models.
const subscriptionModelGroupPrefix = "group/"

// anthropicVersion is the API version every Anthropic request carries.
const anthropicVersion = "2023-06-01"

// subscriptionDiscoveryTimeout bounds one model discovery request when the
// daemon has no injected HTTP client.
const subscriptionDiscoveryTimeout = 30 * time.Second

// maxSubscriptionDiscoveryBytes caps how much of a model discovery response is
// read, so a hostile or broken endpoint cannot exhaust daemon memory.
const maxSubscriptionDiscoveryBytes = 4 << 20

// storedModelDescriptor is one model a plan declares. The plan identity a read
// reports it under is re-derived on every call, so it is not stored.
type storedModelDescriptor struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName,omitempty"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
	IsGroup          bool   `json:"isGroup,omitempty"`
}

// storedSubscriptionPlan is one persisted token plan, API key or Magpie gateway.
// The credential is stored so the daemon can call the provider; no read model
// ever carries it, only a masked preview.
type storedSubscriptionPlan struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Kind         string `json:"kind"`
	WireProtocol string `json:"wireProtocol,omitempty"`
	AuthType     string `json:"authType,omitempty"`
	AuthPolicy   string `json:"authPolicy,omitempty"`
	ZDR          bool   `json:"zdr,omitempty"`
	// Protocol mirrors WireProtocol so a plan persisted with either spelling
	// reads the same; WireProtocol stays the source of truth.
	Protocol     string                  `json:"protocol,omitempty"`
	BaseURL      string                  `json:"baseUrl,omitempty"`
	APIKey       string                  `json:"apiKey,omitempty"`
	AccessToken  string                  `json:"accessToken,omitempty"`
	ExtraHeaders map[string]string       `json:"extraHeaders,omitempty"`
	Models       []storedModelDescriptor `json:"models,omitempty"`
	Enabled      bool                    `json:"enabled,omitempty"`
	DefaultModel string                  `json:"defaultModel,omitempty"`
	// CredentialStored records that settings.json expects the credential of
	// this plan in the encrypted credential store. It carries no secret and
	// lets reads flag needs_reentry when the master key is unavailable.
	CredentialStored bool `json:"credentialStored,omitempty"`
}

// credential returns the credential the plan authenticates with.
func (p storedSubscriptionPlan) credential() string {
	if key := strings.TrimSpace(p.APIKey); key != "" {
		return key
	}
	return strings.TrimSpace(p.AccessToken)
}

// wireProtocol returns the protocol the plan speaks, falling back to the
// Protocol alias and then to the default of its kind.
func (p storedSubscriptionPlan) wireProtocol() string {
	if protocol := strings.TrimSpace(p.WireProtocol); protocol != "" {
		return protocol
	}
	if protocol := strings.TrimSpace(p.Protocol); protocol != "" {
		return protocol
	}
	return subscriptionDefaultWireProtocol(p.Kind)
}

// subscriptionAuthPolicyOf reports the credential policy of a plan: the stored
// policy when it is valid, otherwise the catalog policy of its kind.
func subscriptionAuthPolicyOf(plan storedSubscriptionPlan) string {
	if policy := strings.ToLower(strings.TrimSpace(plan.AuthPolicy)); validSubscriptionAuthPolicy(policy) {
		return policy
	}
	return subscriptionDefaultAuthPolicy(plan.Kind)
}

// subscriptionDefaultAuthPolicy reports the policy a kind is classified by when
// the plan does not override it. Providers the catalog knows publish their own
// policy; every other kind is a direct key.
func subscriptionDefaultAuthPolicy(kind string) string {
	if provider, ok := catalogProviderByID(kind); ok && validSubscriptionAuthPolicy(provider.AuthPolicy) {
		return provider.AuthPolicy
	}
	return subscriptionAuthPolicyDirectKey
}

// validSubscriptionAuthPolicy reports whether policy is one the daemon knows.
func validSubscriptionAuthPolicy(policy string) bool {
	switch policy {
	case subscriptionAuthPolicyDirectKey, subscriptionAuthPolicyOAuthDirectACP, subscriptionAuthPolicyACPOnly:
		return true
	default:
		return false
	}
}

// validProviderSlug reports whether kind is a Models.dev provider identifier:
// a lower case slug starting with a letter or digit.
func validProviderSlug(kind string) bool {
	if kind == "" || len(kind) > 96 {
		return false
	}
	for i, r := range kind {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			continue
		case i > 0 && (r == '.' || r == '_' || r == '-'):
			continue
		default:
			return false
		}
	}
	return true
}

// clone returns a deep copy of the plan.
func (p storedSubscriptionPlan) clone() storedSubscriptionPlan {
	out := p
	out.ExtraHeaders = copyStringMap(p.ExtraHeaders)
	if p.Models != nil {
		out.Models = append([]storedModelDescriptor(nil), p.Models...)
	}
	return out
}

// cloneStoredPlans copies every plan, including its models and headers.
func cloneStoredPlans(in []storedSubscriptionPlan) []storedSubscriptionPlan {
	if in == nil {
		return nil
	}
	out := make([]storedSubscriptionPlan, len(in))
	for i, plan := range in {
		out[i] = plan.clone()
	}
	return out
}

// validSubscriptionKind reports whether kind is a vendor honeycombd stores.
func validSubscriptionKind(kind string) bool {
	switch kind {
	case subscriptionKindMagpie, subscriptionKindOpenAI, subscriptionKindAnthropic, subscriptionKindGemini,
		subscriptionKindOpenRouter, subscriptionKindDeepSeek, subscriptionKindCopilot, subscriptionKindOpenCodeGo,
		subscriptionKindCommandCode, subscriptionKindOpenKodo, subscriptionKindCustom:
		return true
	}
	// Every Models.dev provider identifier is a valid kind; the plan needs a
	// base URL unless the catalog seed carries its default endpoint.
	return validProviderSlug(kind)
}

// subscriptionDefaultWireProtocol returns the protocol a kind speaks unless the
// plan overrides it.
func subscriptionDefaultWireProtocol(kind string) string {
	switch kind {
	case subscriptionKindAnthropic:
		return wireProtocolAnthropic
	case subscriptionKindGemini:
		return wireProtocolGemini
	case subscriptionKindOpenAI, subscriptionKindOpenRouter, subscriptionKindDeepSeek,
		subscriptionKindCopilot, subscriptionKindOpenCodeGo, subscriptionKindCommandCode,
		subscriptionKindOpenKodo, subscriptionKindMagpie, subscriptionKindCustom:
		return wireProtocolOpenAI
	}
	if provider, ok := catalogProviderByID(kind); ok && validWireProtocol(provider.WireProtocol) {
		return provider.WireProtocol
	}
	return wireProtocolOpenAI
}

// subscriptionDefaultBaseURL returns the well known endpoint of kind, or an
// empty string when the kind has none.
func subscriptionDefaultBaseURL(kind string) string {
	switch kind {
	case subscriptionKindOpenAI:
		return subscriptionOpenAIBaseURL
	case subscriptionKindAnthropic:
		return subscriptionAnthropicBaseURL
	case subscriptionKindGemini:
		return subscriptionGeminiBaseURL
	case subscriptionKindOpenRouter:
		return subscriptionOpenRouterBaseURL
	case subscriptionKindDeepSeek:
		return subscriptionDeepSeekBaseURL
	case subscriptionKindCopilot:
		return subscriptionCopilotBaseURL
	case subscriptionKindOpenCodeGo:
		return subscriptionOpenCodeGoBaseURL
	case subscriptionKindCommandCode:
		return subscriptionCommandCodeBaseURL
	case subscriptionKindOpenKodo:
		return subscriptionOpenKodoBaseURL
	}
	if provider, ok := catalogProviderByID(kind); ok {
		return provider.BaseURL
	}
	return ""
}

// validWireProtocol reports whether protocol is one the daemon can speak.
func validWireProtocol(protocol string) bool {
	switch protocol {
	case wireProtocolOpenAI, wireProtocolAnthropic, wireProtocolGemini, wireProtocolOpenAIResponses:
		return true
	default:
		return false
	}
}

// inferSubscriptionAuthType classifies a plan that names no auth type: the
// coding scheme kinds (Copilot, OpenCode Go, Command Code and OpenKodo) are
// subscriptions, as is any plan carrying only an access token. A Magpie
// gateway is addressed with an API key, so it is an API key plan even when the
// document carries only an access token; every other kind carries a direct
// vendor API key.
func inferSubscriptionAuthType(kind, apiKey, accessToken string) string {
	switch kind {
	case subscriptionKindCopilot, subscriptionKindOpenCodeGo, subscriptionKindCommandCode, subscriptionKindOpenKodo:
		return subscriptionAuthTypeSubscription
	case subscriptionKindMagpie:
		return subscriptionAuthTypeAPIKey
	}
	if provider, ok := catalogProviderByID(kind); ok && (provider.AuthType == subscriptionAuthTypeSubscription || provider.AuthType == subscriptionAuthTypeAPIKey) {
		return provider.AuthType
	}
	if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(accessToken) != "" {
		return subscriptionAuthTypeSubscription
	}
	return subscriptionAuthTypeAPIKey
}

// subscriptionAuthTypeOf reports the classification of a stored plan: its
// explicit auth type when it carries a valid one, otherwise the inferred
// classification. Read models use it so a plan persisted before the field
// existed still reports a classification.
func subscriptionAuthTypeOf(plan storedSubscriptionPlan) string {
	switch authType := strings.ToLower(strings.TrimSpace(plan.AuthType)); authType {
	case subscriptionAuthTypeSubscription, subscriptionAuthTypeAPIKey:
		return authType
	}
	return inferSubscriptionAuthType(plan.Kind, plan.APIKey, plan.AccessToken)
}

// isGroupModelID reports whether id names a Magpie group model.
func isGroupModelID(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), subscriptionModelGroupPrefix)
}

// isAbsoluteHTTPURL reports whether raw is an absolute http or https URL.
func isAbsoluteHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https")
}

// normalizeSubscriptionPlan validates plan and fills the defaults its kind
// implies. A plan without a credential, endpoint or usable model list is
// refused, so nothing unusable is ever persisted.
func normalizeSubscriptionPlan(plan storedSubscriptionPlan) (storedSubscriptionPlan, error) {
	out := plan.clone()
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		return storedSubscriptionPlan{}, errors.New("subscription id is required")
	}
	out.Kind = strings.TrimSpace(out.Kind)
	if out.Kind == "" {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: kind is required", out.ID)
	}
	if !validSubscriptionKind(out.Kind) {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: unsupported kind %q", out.ID, out.Kind)
	}
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = out.ID
	}
	out.APIKey = strings.TrimSpace(out.APIKey)
	out.AccessToken = strings.TrimSpace(out.AccessToken)
	out.AuthType = strings.ToLower(strings.TrimSpace(out.AuthType))
	switch out.AuthType {
	case "", subscriptionAuthTypeSubscription, subscriptionAuthTypeAPIKey:
	default:
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: unsupported authType %q", out.ID, out.AuthType)
	}
	out.AuthPolicy = strings.ToLower(strings.TrimSpace(out.AuthPolicy))
	if out.AuthPolicy == "" {
		out.AuthPolicy = subscriptionDefaultAuthPolicy(out.Kind)
	}
	if !validSubscriptionAuthPolicy(out.AuthPolicy) {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: unsupported authPolicy %q", out.ID, out.AuthPolicy)
	}
	if out.AuthPolicy == subscriptionAuthPolicyACPOnly && out.credential() != "" {
		// An ACP only consumer subscription never stores a direct credential.
		// The one exception is a person who explicitly overrides the plan with
		// their own API key, which turns it into a direct_key plan; an OAuth
		// token is always refused.
		if out.AuthType == subscriptionAuthTypeAPIKey && out.APIKey != "" && out.AccessToken == "" {
			out.AuthPolicy = subscriptionAuthPolicyDirectKey
		} else {
			return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: %s is ACP only, so sign in through an ACP agent instead of storing a direct credential", out.ID, out.Kind)
		}
	}
	out.WireProtocol = strings.TrimSpace(out.WireProtocol)
	if out.WireProtocol == "" {
		out.WireProtocol = strings.TrimSpace(out.Protocol)
	}
	if out.WireProtocol == "" {
		out.WireProtocol = subscriptionDefaultWireProtocol(out.Kind)
	}
	if !validWireProtocol(out.WireProtocol) {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: unsupported wire protocol %q", out.ID, out.WireProtocol)
	}
	out.Protocol = out.WireProtocol
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.BaseURL == "" {
		out.BaseURL = subscriptionDefaultBaseURL(out.Kind)
	}
	if out.BaseURL == "" && out.AuthPolicy != subscriptionAuthPolicyACPOnly {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: base url is required for %s", out.ID, out.Kind)
	}
	if out.BaseURL != "" && !isAbsoluteHTTPURL(out.BaseURL) {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: base url %q must be an absolute http(s) url", out.ID, out.BaseURL)
	}
	if out.credential() == "" && out.Kind != subscriptionKindCustom && out.AuthPolicy != subscriptionAuthPolicyACPOnly {
		return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: apiKey or accessToken is required for %s", out.ID, out.Kind)
	}
	if out.AuthType == "" {
		out.AuthType = inferSubscriptionAuthType(out.Kind, out.APIKey, out.AccessToken)
	}
	out.DefaultModel = strings.TrimSpace(out.DefaultModel)

	models := make([]storedModelDescriptor, 0, len(out.Models))
	seen := make(map[string]struct{}, len(out.Models))
	for _, model := range out.Models {
		descriptor, err := normalizeStoredModel(out.ID, model)
		if err != nil {
			return storedSubscriptionPlan{}, err
		}
		if _, ok := seen[descriptor.ID]; ok {
			return storedSubscriptionPlan{}, fmt.Errorf("subscription %q: duplicate model %q", out.ID, descriptor.ID)
		}
		seen[descriptor.ID] = struct{}{}
		models = append(models, descriptor)
	}
	out.Models = models
	if out.credential() != "" {
		out.CredentialStored = true
	}
	return out, nil
}

// normalizeStoredModel trims one declared model and applies its defaults.
func normalizeStoredModel(planID string, model storedModelDescriptor) (storedModelDescriptor, error) {
	out := model
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		return storedModelDescriptor{}, fmt.Errorf("subscription %q: model id is required", planID)
	}
	out.DisplayName = strings.TrimSpace(out.DisplayName)
	if out.DisplayName == "" {
		out.DisplayName = out.ID
	}
	out.IsGroup = out.IsGroup || isGroupModelID(out.ID)
	if out.ContextWindow < 0 {
		out.ContextWindow = 0
	}
	return out, nil
}

// maskCredential reduces a credential to a masked hint a read model may carry.
// A short credential is reported as "configured" instead of being truncated
// into something that would still be a leak.
func maskCredential(credential string) string {
	trimmed := strings.TrimSpace(credential)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 12 {
		return "configured"
	}
	return trimmed[:3] + "..." + trimmed[len(trimmed)-4:]
}

// subscriptionPlanInfo builds the read model of one plan. The credential never
// leaves the daemon: only HasCredential and a masked preview are reported.
func subscriptionPlanInfo(plan storedSubscriptionPlan) client.SubscriptionPlanInfo {
	credential := plan.credential()
	credentialState := client.CredentialStateNone
	if credential != "" {
		credentialState = client.CredentialStateStored
	} else if plan.CredentialStored {
		credentialState = client.CredentialStateNeedsReentry
	}
	return client.SubscriptionPlanInfo{
		ID:                plan.ID,
		Name:              plan.Name,
		Kind:              plan.Kind,
		WireProtocol:      plan.wireProtocol(),
		AuthType:          subscriptionAuthTypeOf(plan),
		AuthPolicy:        subscriptionAuthPolicyOf(plan),
		ZDR:               plan.ZDR,
		Protocol:          plan.wireProtocol(),
		BaseURL:           plan.BaseURL,
		Models:            planModelInfos(plan),
		Enabled:           plan.Enabled,
		DefaultModel:      plan.DefaultModel,
		HasCredential:     credential != "",
		CredentialPreview: maskCredential(credential),
		CredentialState:   credentialState,
	}
}

// subscriptionPlanInfos builds the read models of every plan in id order.
func subscriptionPlanInfos(plans []storedSubscriptionPlan) []client.SubscriptionPlanInfo {
	sorted := sortStoredPlans(plans)
	out := make([]client.SubscriptionPlanInfo, 0, len(sorted))
	for _, plan := range sorted {
		out = append(out, subscriptionPlanInfo(plan))
	}
	return out
}

// planModelInfos reports the models one plan declares.
func planModelInfos(plan storedSubscriptionPlan) []client.ModelInfo {
	out := make([]client.ModelInfo, 0, len(plan.Models))
	for _, model := range plan.Models {
		out = append(out, subscriptionModelInfo(plan, model))
	}
	return out
}

// subscriptionModelInfo builds the read model of one model of one plan.
func subscriptionModelInfo(plan storedSubscriptionPlan, model storedModelDescriptor) client.ModelInfo {
	display := model.DisplayName
	if strings.TrimSpace(display) == "" {
		display = model.ID
	}
	return client.ModelInfo{
		ID:               model.ID,
		DisplayName:      display,
		PlanID:           plan.ID,
		PlanName:         plan.Name,
		Kind:             plan.Kind,
		WireProtocol:     plan.wireProtocol(),
		AuthType:         subscriptionAuthTypeOf(plan),
		ContextWindow:    model.ContextWindow,
		SupportsThinking: model.SupportsThinking,
		IsGroup:          model.IsGroup || isGroupModelID(model.ID),
	}
}

// sortStoredPlans returns a copy of plans ordered by id.
func sortStoredPlans(plans []storedSubscriptionPlan) []storedSubscriptionPlan {
	out := cloneStoredPlans(plans)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// findStoredPlan returns the index of the plan stored under id.
func findStoredPlan(plans []storedSubscriptionPlan, id string) (int, bool) {
	for i, plan := range plans {
		if plan.ID == id {
			return i, true
		}
	}
	return 0, false
}

// replaceStoredPlan returns plans with plan stored under its id, keeping the
// position of a plan it replaces.
func replaceStoredPlan(plans []storedSubscriptionPlan, plan storedSubscriptionPlan) []storedSubscriptionPlan {
	out := cloneStoredPlans(plans)
	if index, ok := findStoredPlan(out, plan.ID); ok {
		out[index] = plan.clone()
		return out
	}
	return append(out, plan.clone())
}

// resolveSubscriptionModel reports the enabled plan and the model that offer
// model. An exact model id match wins over a "planID/modelID" pair, so a vendor
// prefixed id such as "openai/gpt-4o" is never hijacked by a plan named
// "openai".
func resolveSubscriptionModel(plans []storedSubscriptionPlan, model string) (storedSubscriptionPlan, storedModelDescriptor, bool) {
	id := strings.TrimSpace(model)
	if id == "" {
		return storedSubscriptionPlan{}, storedModelDescriptor{}, false
	}
	sorted := sortStoredPlans(plans)
	for _, plan := range sorted {
		if !plan.Enabled {
			continue
		}
		for _, declared := range plan.Models {
			if declared.ID == id {
				return plan, declared, true
			}
		}
	}
	planID, rest, ok := strings.Cut(id, "/")
	if !ok {
		return storedSubscriptionPlan{}, storedModelDescriptor{}, false
	}
	for _, plan := range sorted {
		if !plan.Enabled || plan.ID != planID {
			continue
		}
		for _, declared := range plan.Models {
			if declared.ID == rest {
				return plan, declared, true
			}
		}
	}
	return storedSubscriptionPlan{}, storedModelDescriptor{}, false
}

// enabledSubscriptionModels lists every model of the enabled plans once, ordered
// by model id. The first enabled plan in id order wins, so the answer is stable.
func enabledSubscriptionModels(plans []storedSubscriptionPlan) []client.ModelInfo {
	sorted := sortStoredPlans(plans)
	out := make([]client.ModelInfo, 0)
	seen := make(map[string]struct{})
	for _, plan := range sorted {
		if !plan.Enabled {
			continue
		}
		for _, model := range plan.Models {
			if _, ok := seen[model.ID]; ok {
				continue
			}
			seen[model.ID] = struct{}{}
			out = append(out, subscriptionModelInfo(plan, model))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// workBeeModelState reports the selection together with the plan that offers it.
// A selection no enabled plan offers keeps its model id and reports no plan.
func workBeeModelState(plans []storedSubscriptionPlan, selection string) client.WorkBeeModelState {
	id := strings.TrimSpace(selection)
	if id == "" {
		return client.WorkBeeModelState{}
	}
	plan, _, ok := resolveSubscriptionModel(plans, id)
	if !ok {
		return client.WorkBeeModelState{Model: id}
	}
	return client.WorkBeeModelState{Model: id, PlanID: plan.ID}
}

// registerSubscriptionMethods installs the subscription reads on both listeners
// and every write on the trusted local one: a write carries credentials, so a
// paired device never reaches it.
func (d *Daemon) registerSubscriptionMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodSubscriptionsList:   d.handleSubscriptionsList,
		client.MethodSubscriptionsModels: d.handleSubscriptionModels,
		client.MethodWorkBeeModelGet:     d.handleWorkBeeModelGet,
		client.MethodCredentialsStatus:   d.handleCredentialsStatus,
	}
	writes := map[string]gateway.RPCHandlerFunc{
		client.MethodSubscriptionsUpsert:   d.handleSubscriptionUpsert,
		client.MethodSubscriptionsImport:   d.handleSubscriptionImport,
		client.MethodSubscriptionsDelete:   d.handleSubscriptionDelete,
		client.MethodSubscriptionsDiscover: d.handleSubscriptionDiscover,
		client.MethodWorkBeeModelSet:       d.handleWorkBeeModelSet,
	}
	for name, handler := range reads {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range writes {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleSubscriptionsList answers subscriptions.list with every stored plan in
// id order, each credential masked.
func (d *Daemon) handleSubscriptionsList(_ context.Context, _ json.RawMessage) (any, error) {
	return subscriptionPlanInfos(d.settings.Subscriptions()), nil
}

// handleCredentialsStatus answers credentials.status: where the master key is
// stored and whether stored credentials need to be entered again.
func (d *Daemon) handleCredentialsStatus(_ context.Context, _ json.RawMessage) (any, error) {
	if d.secrets == nil {
		return client.CredentialStoreStatus{
			Backend: string(secretstore.BackendKeychain),
			State:   string(secretstore.StateReady),
			Ready:   true,
		}, nil
	}
	if d.settings != nil {
		if err := d.settings.RefreshSecrets(); err != nil {
			return nil, internalError(err)
		}
	} else if !d.secrets.Status().Ready {
		d.secrets.Refresh()
	}
	status := d.secrets.Status()
	return client.CredentialStoreStatus{
		Backend:      string(status.Backend),
		Fallback:     status.Fallback,
		State:        string(status.State),
		Ready:        status.Ready,
		NeedsReentry: status.NeedsReentry,
		Message:      status.Message,
	}, nil
}

// handleSubscriptionUpsert answers subscriptions.upsert: it validates and stores
// one plan, keeping the stored credential when the caller sends none.
func (d *Daemon) handleSubscriptionUpsert(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SubscriptionUpsertParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, invalidParams("id is required")
	}
	var updated storedSubscriptionPlan
	var rpcErr error
	if err := d.settings.Update(func(state *settingsState) error {
		plan, err := subscriptionPlanFromUpsert(state.Subscriptions, id, p)
		if err != nil {
			rpcErr = invalidParams("%v", err)
			return rpcErr
		}
		state.Subscriptions = replaceStoredPlan(state.Subscriptions, plan)
		updated = plan
		return nil
	}); err != nil {
		if rpcErr != nil {
			return nil, rpcErr
		}
		return nil, internalError(err)
	}
	info := subscriptionPlanInfo(updated)
	d.publish(eventSubscriptionsChanged, info)
	return info, nil
}

// subscriptionPlanFromUpsert merges the payload of subscriptions.upsert into the
// stored plan and validates the result. A field the payload leaves empty keeps
// the stored value, which is how a credential survives an edit of the endpoint,
// the name or the model list.
func subscriptionPlanFromUpsert(plans []storedSubscriptionPlan, id string, p client.SubscriptionUpsertParams) (storedSubscriptionPlan, error) {
	plan := storedSubscriptionPlan{ID: id}
	stored := false
	if index, ok := findStoredPlan(plans, id); ok {
		plan = plans[index].clone()
		stored = true
	}
	plan.ID = id
	if value := strings.TrimSpace(p.Name); value != "" {
		plan.Name = value
	}
	if value := strings.TrimSpace(p.Kind); value != "" {
		plan.Kind = value
	}
	if value := strings.TrimSpace(p.AuthType); value != "" {
		plan.AuthType = value
	}
	if value := strings.TrimSpace(p.WireProtocol); value != "" {
		plan.WireProtocol = value
	}
	if value := strings.TrimSpace(p.Protocol); value != "" {
		plan.WireProtocol = value
		plan.Protocol = value
	}
	if value := strings.TrimSpace(p.AuthPolicy); value != "" {
		plan.AuthPolicy = value
	}
	plan.ZDR = p.ZDR
	if value := strings.TrimSpace(p.BaseURL); value != "" {
		plan.BaseURL = value
	}
	newAPIKey := strings.TrimSpace(p.APIKey)
	newAccessToken := strings.TrimSpace(p.AccessToken)
	switch {
	case newAPIKey != "" && newAccessToken != "":
		plan.APIKey = newAPIKey
		plan.AccessToken = newAccessToken
	case newAPIKey != "":
		plan.APIKey = newAPIKey
		plan.AccessToken = ""
	case newAccessToken != "":
		plan.AccessToken = newAccessToken
		plan.APIKey = ""
	}
	if len(p.ExtraHeaders) > 0 {
		plan.ExtraHeaders = copyStringMap(p.ExtraHeaders)
	}
	if value := strings.TrimSpace(p.DefaultModel); value != "" {
		plan.DefaultModel = value
	}
	if len(p.Models) > 0 {
		plan.Models = storedModelsFromInfo(p.Models)
	}
	switch {
	case p.Enabled != nil:
		plan.Enabled = *p.Enabled
	case !stored:
		plan.Enabled = true
	}
	return normalizeSubscriptionPlan(plan)
}

// storedModelsFromInfo converts the models of a write payload into their stored
// form.
func storedModelsFromInfo(models []client.ModelInfo) []storedModelDescriptor {
	out := make([]storedModelDescriptor, 0, len(models))
	for _, model := range models {
		out = append(out, storedModelDescriptor{
			ID:               model.ID,
			DisplayName:      model.DisplayName,
			ContextWindow:    model.ContextWindow,
			SupportsThinking: model.SupportsThinking,
			IsGroup:          model.IsGroup || isGroupModelID(model.ID),
		})
	}
	return out
}

// handleSubscriptionImport answers subscriptions.import: it decodes, validates
// and stores every plan of a document in one write, so a failing document leaves
// the stored plans untouched.
func (d *Daemon) handleSubscriptionImport(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		RawJSON string `json:"rawJson"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(p.RawJSON)
	if raw == "" {
		return nil, invalidParams("rawJson is required")
	}
	parsed, err := parseSubscriptionDocument([]byte(raw))
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	if len(parsed) == 0 {
		return nil, invalidParams("the document declares no subscriptions")
	}
	normalized := make([]storedSubscriptionPlan, 0, len(parsed))
	for _, plan := range parsed {
		checked, err := normalizeSubscriptionPlan(plan)
		if err != nil {
			return nil, invalidParams("%v", err)
		}
		normalized = append(normalized, checked)
	}
	var out []client.SubscriptionPlanInfo
	if err := d.settings.Update(func(state *settingsState) error {
		plans := state.Subscriptions
		for _, plan := range normalized {
			plans = replaceStoredPlan(plans, plan)
		}
		state.Subscriptions = plans
		out = subscriptionPlanInfos(plans)
		return nil
	}); err != nil {
		return nil, internalError(err)
	}
	d.publish(eventSubscriptionsChanged, out)
	return out, nil
}

// handleSubscriptionDelete answers subscriptions.delete: it drops one plan and
// clears the WorkBee selection when no enabled plan offers that model anymore.
func (d *Daemon) handleSubscriptionDelete(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, invalidParams("id is required")
	}
	var (
		prevSelection string
		nextSelection string
		modelState    client.WorkBeeModelState
		rpcErr        error
	)
	if err := d.settings.Update(func(state *settingsState) error {
		index, ok := findStoredPlan(state.Subscriptions, id)
		if !ok {
			rpcErr = notFound("subscription %q is not stored", id)
			return rpcErr
		}
		remaining := append(cloneStoredPlans(state.Subscriptions[:index]), cloneStoredPlans(state.Subscriptions[index+1:])...)
		prevSelection = strings.TrimSpace(state.WorkBeeModel)
		nextSelection = prevSelection
		modelState = workBeeModelState(remaining, prevSelection)
		if prevSelection != "" && modelState.PlanID == "" {
			nextSelection = ""
			modelState = client.WorkBeeModelState{}
		}
		state.Subscriptions = remaining
		state.WorkBeeModel = nextSelection
		return nil
	}); err != nil {
		if rpcErr != nil {
			return nil, rpcErr
		}
		return nil, internalError(err)
	}
	d.publish(eventSubscriptionsChanged, map[string]any{"deleted": id})
	if nextSelection != prevSelection {
		d.publish(eventWorkBeeModelChanged, modelState)
	}
	return client.SubscriptionDeleteResult{OK: true, ID: id, WorkBeeModel: nextSelection}, nil
}

// handleSubscriptionDiscover answers subscriptions.discover: it asks the
// provider of one plan for its model list, merges the answer into the plan and
// persists the result.
func (d *Daemon) handleSubscriptionDiscover(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		PlanID string `json:"planId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	planID := strings.TrimSpace(p.PlanID)
	if planID == "" {
		return nil, invalidParams("planId is required")
	}
	plans := d.settings.Subscriptions()
	index, ok := findStoredPlan(plans, planID)
	if !ok {
		return nil, notFound("subscription %q is not stored", planID)
	}
	plan := plans[index].clone()
	discovered, err := d.discoverSubscriptionModels(ctx, plan)
	if err != nil {
		return nil, internalError(err)
	}
	var mergedPlan storedSubscriptionPlan
	var rpcErr error
	if err := d.settings.Update(func(state *settingsState) error {
		idx, exists := findStoredPlan(state.Subscriptions, planID)
		if !exists {
			rpcErr = notFound("subscription %q is not stored", planID)
			return rpcErr
		}
		fresh := state.Subscriptions[idx].clone()
		fresh.Models = mergeDiscoveredModels(fresh, discovered)
		state.Subscriptions = replaceStoredPlan(state.Subscriptions, fresh)
		mergedPlan = fresh
		return nil
	}); err != nil {
		if rpcErr != nil {
			return nil, rpcErr
		}
		return nil, internalError(err)
	}
	d.publish(eventSubscriptionsChanged, subscriptionPlanInfo(mergedPlan))
	return planModelInfos(mergedPlan), nil
}

// handleSubscriptionModels answers subscriptions.models with every model of the
// enabled plans.
func (d *Daemon) handleSubscriptionModels(_ context.Context, _ json.RawMessage) (any, error) {
	return enabledSubscriptionModels(d.settings.Subscriptions()), nil
}

// handleWorkBeeModelGet answers workbee.model.get with the stored selection.
func (d *Daemon) handleWorkBeeModelGet(_ context.Context, _ json.RawMessage) (any, error) {
	plans := d.settings.Subscriptions()
	return workBeeModelState(plans, d.settings.WorkBeeModel()), nil
}

// handleWorkBeeModelSet answers workbee.model.set: an empty model resets the
// selection, anything else must be a model an enabled plan offers.
func (d *Daemon) handleWorkBeeModelSet(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Model string `json:"model"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	selection := strings.TrimSpace(p.Model)
	var (
		modelState client.WorkBeeModelState
		rpcErr     error
	)
	if err := d.settings.Update(func(state *settingsState) error {
		if selection == "" {
			state.WorkBeeModel = ""
			modelState = client.WorkBeeModelState{}
			return nil
		}
		plan, _, ok := resolveSubscriptionModel(state.Subscriptions, selection)
		if !ok {
			rpcErr = invalidParams("model %q is not offered by an enabled subscription", selection)
			return rpcErr
		}
		if plan.AuthPolicy == subscriptionAuthPolicyACPOnly {
			rpcErr = invalidParams("%s has no API key for WorkBee: the plan only works with its own agent", plan.Name)
			return rpcErr
		}
		state.WorkBeeModel = selection
		modelState = client.WorkBeeModelState{Model: selection, PlanID: plan.ID}
		return nil
	}); err != nil {
		if rpcErr != nil {
			return nil, rpcErr
		}
		return nil, internalError(err)
	}
	d.publish(eventWorkBeeModelChanged, modelState)
	return modelState, nil
}

// discoverSubscriptionModels asks the provider of plan for its model list. A
// provider that does not serve GET /models answers 404 or 405, so the /v1
// variant is tried next.
func (d *Daemon) discoverSubscriptionModels(ctx context.Context, plan storedSubscriptionPlan) ([]storedModelDescriptor, error) {
	endpoints := modelDiscoveryURLs(plan.BaseURL)
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("subscription %q has no base url to discover models from", plan.ID)
	}
	httpClient := d.discoveryClient()
	var lastErr error
	for i, endpoint := range endpoints {
		models, retry, err := fetchSubscriptionModels(ctx, httpClient, plan, endpoint)
		if err == nil {
			return models, nil
		}
		lastErr = err
		if !retry || i == len(endpoints)-1 {
			break
		}
	}
	return nil, lastErr
}

// discoveryClient returns the HTTP client model discovery uses. A test injects
// d.httpClient so discovery never leaves the process.
func (d *Daemon) discoveryClient() *http.Client {
	if d.httpClient != nil {
		return d.httpClient
	}
	return &http.Client{Timeout: subscriptionDiscoveryTimeout}
}

// modelDiscoveryURLs returns the endpoints that may serve the model list of a
// plan. A base url that already ends in a version segment is asked once, so
// /v1/models never becomes /v1/v1/models.
func modelDiscoveryURLs(baseURL string) []string {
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

// fetchSubscriptionModels performs one discovery request. It reports retry when
// the endpoint does not serve the model list, which is what tells the caller to
// try the next endpoint.
func fetchSubscriptionModels(ctx context.Context, httpClient *http.Client, plan storedSubscriptionPlan, endpoint string) ([]storedModelDescriptor, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, fmt.Errorf("discovery of %s: build the request: %w", plan.ID, err)
	}
	req.Header.Set("Accept", "application/json")
	applySubscriptionHeaders(req.Header, plan)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("discovery of %s: %w", plan.ID, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxSubscriptionDiscoveryBytes))
		_ = resp.Body.Close()
	}()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionDiscoveryBytes))
	if err != nil {
		return nil, false, fmt.Errorf("discovery of %s: read the response: %w", plan.ID, err)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return nil, true, fmt.Errorf("discovery of %s: %s answered %d", plan.ID, endpoint, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("discovery of %s: %s answered %d", plan.ID, endpoint, resp.StatusCode)
	}
	models, err := parseDiscoveredModels(body, plan)
	if err != nil {
		return nil, false, err
	}
	return models, false, nil
}

// applySubscriptionHeaders sets the authentication and extra headers the plan
// prescribes. The credential is never logged, only sent.
func applySubscriptionHeaders(header http.Header, plan storedSubscriptionPlan) {
	for name, value := range plan.ExtraHeaders {
		if strings.TrimSpace(name) == "" {
			continue
		}
		header.Set(name, value)
	}
	// A zero data retention Command Code plan adds the header unless the plan
	// already carries its own safety header, which is never overwritten.
	if plan.Kind == subscriptionKindCommandCode && plan.ZDR && header.Get(commandCodeZDRHeader) == "" {
		header.Set(commandCodeZDRHeader, "true")
	}
	credential := plan.credential()
	if credential == "" {
		return
	}
	switch plan.wireProtocol() {
	case wireProtocolAnthropic:
		header.Set("anthropic-version", anthropicVersion)
		header.Set("x-api-key", credential)
	case wireProtocolGemini:
		header.Set("x-goog-api-key", credential)
	default:
		header.Set("Authorization", "Bearer "+credential)
	}
}

// parseDiscoveredModels decodes a model discovery response. OpenAI compatible
// gateways answer {"data":[...]}, Gemini answers {"models":[...]}, and some
// gateways answer a bare array.
func parseDiscoveredModels(body []byte, plan storedSubscriptionPlan) ([]storedModelDescriptor, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("discovery of %s: the response is empty", plan.ID)
	}
	if trimmed[0] == '[' {
		return discoveredModelsFromList(trimmed, plan)
	}
	fields, err := decodeSubscriptionFields(trimmed)
	if err != nil {
		return nil, fmt.Errorf("discovery of %s: %w", plan.ID, err)
	}
	for _, key := range []string{"data", "models"} {
		nested, ok := fields.raw(key)
		if !ok {
			continue
		}
		return discoveredModelsFromList(nested, plan)
	}
	return nil, fmt.Errorf("discovery of %s: the response lists no models", plan.ID)
}

// discoveredModelsFromList converts one discovered model list, skipping entries
// that carry no usable id.
func discoveredModelsFromList(raw []byte, plan storedSubscriptionPlan) ([]storedModelDescriptor, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("discovery of %s: the model list must be an array", plan.ID)
	}
	out := make([]storedModelDescriptor, 0, len(entries))
	for _, entry := range entries {
		model, ok := discoveredModelFromEntry(entry, plan)
		if !ok {
			continue
		}
		out = append(out, model)
	}
	return out, nil
}

// discoveredModelFromEntry decodes one discovered model. A Gemini list names a
// model as "models/gemini-2.0-flash" and advertises its context size as
// inputTokenLimit, so both are normalized here.
func discoveredModelFromEntry(raw json.RawMessage, plan storedSubscriptionPlan) (storedModelDescriptor, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return storedModelDescriptor{}, false
	}
	if trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return storedModelDescriptor{}, false
		}
		return finishDiscoveredModel(id, "", 0, false, plan)
	}
	fields, err := decodeSubscriptionFields(trimmed)
	if err != nil {
		return storedModelDescriptor{}, false
	}
	id := fields.text("id", "name", "model", "slug")
	display := fields.text("displayName", "display", "title")
	contextWindow := fields.integer("inputTokenLimit", "contextWindow", "contextLength", "contextSize", "maxInputTokens")
	thinking := fields.boolean("supportsThinking", "supportsReasoning", "reasoning")
	return finishDiscoveredModel(id, display, contextWindow, thinking, plan)
}

// finishDiscoveredModel normalizes one discovered model and reports whether it
// carries an id worth storing.
func finishDiscoveredModel(id, display string, contextWindow int, thinking bool, plan storedSubscriptionPlan) (storedModelDescriptor, bool) {
	trimmed := strings.TrimSpace(id)
	if plan.wireProtocol() == wireProtocolGemini {
		trimmed = strings.TrimPrefix(trimmed, "models/")
	}
	if trimmed == "" {
		return storedModelDescriptor{}, false
	}
	descriptor := storedModelDescriptor{
		ID:               trimmed,
		DisplayName:      strings.TrimSpace(display),
		ContextWindow:    contextWindow,
		SupportsThinking: thinking,
	}
	if descriptor.DisplayName == "" {
		descriptor.DisplayName = trimmed
	}
	if descriptor.ContextWindow < 0 {
		descriptor.ContextWindow = 0
	}
	descriptor.IsGroup = isGroupModelID(descriptor.ID)
	return descriptor, true
}

// mergeDiscoveredModels folds the discovered models into the ones a plan already
// declares. A declared model keeps its position and its own display name, and
// only fills the facts the provider advertises, so an operator's edit survives a
// refresh.
func mergeDiscoveredModels(plan storedSubscriptionPlan, discovered []storedModelDescriptor) []storedModelDescriptor {
	out := make([]storedModelDescriptor, 0, len(plan.Models)+len(discovered))
	index := make(map[string]int, len(plan.Models))
	for _, model := range plan.Models {
		index[model.ID] = len(out)
		out = append(out, model)
	}
	for _, found := range discovered {
		position, ok := index[found.ID]
		if !ok {
			index[found.ID] = len(out)
			out = append(out, found)
			continue
		}
		merged := out[position]
		if merged.DisplayName == "" || merged.DisplayName == merged.ID {
			if found.DisplayName != "" {
				merged.DisplayName = found.DisplayName
			}
		}
		if merged.ContextWindow == 0 {
			merged.ContextWindow = found.ContextWindow
		}
		if found.SupportsThinking {
			merged.SupportsThinking = true
		}
		merged.IsGroup = merged.IsGroup || found.IsGroup
		out[position] = merged
	}
	return out
}

// subscriptionFields indexes a decoded JSON object by normalized key, so an
// imported document may spell a field baseUrl, base_url or BaseURL.
type subscriptionFields map[string]json.RawMessage

// decodeSubscriptionFields decodes a JSON object into its normalized fields.
func decodeSubscriptionFields(raw []byte) (subscriptionFields, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("decode the subscription document: %w", err)
	}
	fields := make(subscriptionFields, len(object))
	for key, value := range object {
		fields[normalizeSubscriptionKey(key)] = value
	}
	return fields, nil
}

// normalizeSubscriptionKey lowercases a field name and drops its separators.
func normalizeSubscriptionKey(key string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(key)) {
		switch r {
		case '_', '-', ' ', '.', '/':
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// raw returns the value of the first key the object carries.
func (f subscriptionFields) raw(keys ...string) (json.RawMessage, bool) {
	for _, key := range keys {
		if value, ok := f[normalizeSubscriptionKey(key)]; ok {
			return value, true
		}
	}
	return nil, false
}

// text returns the string value of the first key the object carries.
func (f subscriptionFields) text(keys ...string) string {
	value, ok := f.raw(keys...)
	if !ok {
		return ""
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

// integer returns the numeric value of the first key the object carries. A key
// that is absent or is not a number reads as zero.
func (f subscriptionFields) integer(keys ...string) int {
	value, ok := f.raw(keys...)
	if !ok {
		return 0
	}
	var number json.Number
	if err := json.Unmarshal(value, &number); err != nil {
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return 0
		}
		number = json.Number(strings.TrimSpace(text))
	}
	parsed, err := strconv.Atoi(number.String())
	if err != nil {
		asFloat, floatErr := strconv.ParseFloat(number.String(), 64)
		if floatErr != nil {
			return 0
		}
		parsed = int(asFloat)
	}
	return parsed
}

// boolean returns the boolean value of the first key the object carries. A key
// that is absent or is not a boolean reads as false.
func (f subscriptionFields) boolean(keys ...string) bool {
	value, ok := f.raw(keys...)
	if !ok {
		return false
	}
	var flag bool
	if err := json.Unmarshal(value, &flag); err != nil {
		return false
	}
	return flag
}

// enabled reports the enabled flag of a document. A document that omits it
// declares an enabled plan.
func (f subscriptionFields) enabled() bool {
	if _, ok := f.raw("enabled", "active"); !ok {
		return true
	}
	return f.boolean("enabled", "active")
}

// models decodes the declared models, which may be plain ids or model objects.
func (f subscriptionFields) models() ([]storedModelDescriptor, error) {
	value, ok := f.raw("models")
	if !ok {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, errors.New("models must be a list of model ids or model objects")
	}
	out := make([]storedModelDescriptor, 0, len(entries))
	for _, entry := range entries {
		descriptor, ok := declaredModelFromEntry(entry)
		if !ok {
			return nil, errors.New("every declared model must be a model id or a model object with an id")
		}
		out = append(out, descriptor)
	}
	return out, nil
}

// declaredModelFromEntry decodes one declared model of an import document. An
// entry without an id is reported, because a document that lists nothing usable
// should be refused instead of silently stored.
func declaredModelFromEntry(raw json.RawMessage) (storedModelDescriptor, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return storedModelDescriptor{}, false
	}
	if trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return storedModelDescriptor{}, false
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return storedModelDescriptor{}, false
		}
		return storedModelDescriptor{ID: id, DisplayName: id, IsGroup: isGroupModelID(id)}, true
	}
	fields, err := decodeSubscriptionFields(trimmed)
	if err != nil {
		return storedModelDescriptor{}, false
	}
	id := strings.TrimSpace(fields.text("id", "model", "name", "slug"))
	if id == "" {
		return storedModelDescriptor{}, false
	}
	descriptor := storedModelDescriptor{
		ID:               id,
		DisplayName:      fields.text("displayName", "display", "title"),
		ContextWindow:    fields.integer("inputTokenLimit", "contextWindow", "contextLength", "contextSize", "maxInputTokens"),
		SupportsThinking: fields.boolean("supportsThinking", "supportsReasoning", "reasoning"),
		IsGroup:          isGroupModelID(id),
	}
	if descriptor.DisplayName == "" {
		descriptor.DisplayName = id
	}
	return descriptor, true
}

// headers decodes the extra request headers of a plan, which may be an object of
// strings or a list of name and value records.
func (f subscriptionFields) headers() (map[string]string, error) {
	value, ok := f.raw("extraHeaders", "headers")
	if !ok {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var records []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, errors.New("extraHeaders must be an object of strings or a list of name and value records")
		}
		out := make(map[string]string, len(records))
		for _, record := range records {
			name := strings.TrimSpace(record.Name)
			if name == "" {
				continue
			}
			out[name] = record.Value
		}
		return out, nil
	}
	var values map[string]any
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return nil, errors.New("extraHeaders must be an object of strings or a list of name and value records")
	}
	out := make(map[string]string, len(values))
	for key, raw := range values {
		name := strings.TrimSpace(key)
		if name == "" {
			continue
		}
		switch typed := raw.(type) {
		case string:
			out[name] = typed
		case float64:
			out[name] = strconv.FormatFloat(typed, 'f', -1, 64)
		case bool:
			out[name] = strconv.FormatBool(typed)
		default:
			return nil, fmt.Errorf("extraHeaders %q must be a string", name)
		}
	}
	return out, nil
}

// parseSubscriptionDocument decodes any supported import document:
//
//   - one plan object, for example {"id":"openai","kind":"openai","apiKey":"...","models":["gpt-4o"]}
//   - an array of plan objects
//   - a wrapper object, for example {"subscriptions":[...]} or {"plans":[...]}
//   - a Magpie configuration, for example {"baseUrl":"https://magpie.example","apiKey":"...","models":["group/workbee"]}
func parseSubscriptionDocument(raw []byte) ([]storedSubscriptionPlan, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("the subscription document is empty")
	}
	switch trimmed[0] {
	case '[':
		return parseSubscriptionPlanList(trimmed)
	case '{':
		fields, err := decodeSubscriptionFields(trimmed)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"subscriptions", "plans"} {
			if nested, ok := fields.raw(key); ok {
				return parseSubscriptionDocument(nested)
			}
		}
		if nested, ok := fields.raw("subscription"); ok {
			plan, err := parseSubscriptionPlanObject(nested)
			if err != nil {
				return nil, err
			}
			return []storedSubscriptionPlan{plan}, nil
		}
		if looksLikeMagpieDocument(fields) {
			plan, err := parseMagpieDocument(fields)
			if err != nil {
				return nil, err
			}
			return []storedSubscriptionPlan{plan}, nil
		}
		plan, err := parseSubscriptionPlanObject(trimmed)
		if err != nil {
			return nil, err
		}
		return []storedSubscriptionPlan{plan}, nil
	default:
		return nil, errors.New("the subscription document must be a JSON object or array")
	}
}

// parseSubscriptionPlanList decodes an array of plan objects.
func parseSubscriptionPlanList(raw []byte) ([]storedSubscriptionPlan, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, errors.New("the subscription list must be an array of plan objects")
	}
	out := make([]storedSubscriptionPlan, 0, len(entries))
	for _, entry := range entries {
		trimmed := bytes.TrimSpace(entry)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			continue
		}
		if trimmed[0] != '{' {
			return nil, errors.New("every subscription in the list must be a JSON object")
		}
		plan, err := parseSubscriptionPlanObject(trimmed)
		if err != nil {
			return nil, err
		}
		out = append(out, plan)
	}
	return out, nil
}

// looksLikeMagpieDocument reports whether a document is a Magpie configuration:
// it names an endpoint and carries no vendor kind.
func looksLikeMagpieDocument(fields subscriptionFields) bool {
	if _, ok := fields.raw("kind", "provider", "type"); ok {
		return false
	}
	if _, ok := fields.raw("baseUrl", "url", "endpoint", "gateway"); !ok {
		return false
	}
	_, hasModels := fields.raw("models")
	_, hasCredential := fields.raw("apiKey", "key", "accessToken", "token", "bearerToken")
	return hasModels || hasCredential
}

// parseMagpieDocument decodes a Magpie configuration. A configuration without an
// explicit id is imported as magpie-<host>.
func parseMagpieDocument(fields subscriptionFields) (storedSubscriptionPlan, error) {
	models, err := fields.models()
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	headers, err := fields.headers()
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	baseURL := fields.text("baseUrl", "url", "endpoint", "gateway")
	authType := strings.ToLower(strings.TrimSpace(fields.text("authType", "auth_type", "category")))
	if authType == "" {
		// A Magpie configuration carries the gateway API key, so a document
		// that names no auth type is an API key plan.
		authType = subscriptionAuthTypeAPIKey
	}
	plan := storedSubscriptionPlan{
		ID:           fields.text("id", "planId"),
		Name:         fields.text("name", "title"),
		Kind:         subscriptionKindMagpie,
		WireProtocol: parseSubscriptionWireProtocol(fields.text("wireProtocol", "protocol", "wire")),
		BaseURL:      baseURL,
		APIKey:       fields.text("apiKey", "key"),
		AccessToken:  fields.text("accessToken", "token", "bearerToken"),
		AuthType:     authType,
		ExtraHeaders: headers,
		Models:       models,
		Enabled:      fields.enabled(),
		DefaultModel: fields.text("defaultModel", "defaultModelId", "model"),
	}
	if plan.ID == "" {
		plan.ID = magpiePlanID(baseURL)
	}
	return plan, nil
}

// magpiePlanID derives the plan id of a Magpie gateway from its host.
func magpiePlanID(baseURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" {
		return subscriptionKindMagpie
	}
	return subscriptionKindMagpie + "-" + strings.ReplaceAll(parsed.Host, ":", "-")
}

// parseSubscriptionPlanObject decodes one plan object.
func parseSubscriptionPlanObject(raw json.RawMessage) (storedSubscriptionPlan, error) {
	fields, err := decodeSubscriptionFields(raw)
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	models, err := fields.models()
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	headers, err := fields.headers()
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	return storedSubscriptionPlan{
		ID:           fields.text("id", "planId", "slug"),
		Name:         fields.text("name", "title", "label"),
		Kind:         parseSubscriptionKind(fields.text("kind", "provider", "type")),
		WireProtocol: parseSubscriptionWireProtocol(fields.text("wireProtocol", "protocol", "wire")),
		AuthPolicy:   parseSubscriptionAuthPolicy(fields.text("authPolicy", "policy")),
		ZDR:          fields.boolean("zdr", "zeroDataRetention", "zero_data_retention"),
		BaseURL:      fields.text("baseUrl", "url", "endpoint"),
		APIKey:       fields.text("apiKey", "key"),
		AccessToken:  fields.text("accessToken", "token", "bearerToken"),
		AuthType:     fields.text("authType", "auth_type", "category"),
		ExtraHeaders: headers,
		Models:       models,
		Enabled:      fields.enabled(),
		DefaultModel: fields.text("defaultModel", "defaultModelId", "model"),
	}, nil
}

// parseSubscriptionKind normalizes the vendor name of a document, accepting the
// spellings people actually write.
func parseSubscriptionKind(value string) string {
	switch normalized := normalizeSubscriptionKey(value); normalized {
	case "openaicompatible":
		return subscriptionKindCustom
	case "claude":
		return subscriptionKindAnthropic
	case "google", "googlegemini":
		return subscriptionKindGemini
	case "github", "githubcopilot":
		return subscriptionKindCopilot
	case "opencode", "opencodego":
		return subscriptionKindOpenCodeGo
	case "commandcode", "commandcodeplan":
		return subscriptionKindCommandCode
	case "openkodo":
		return subscriptionKindOpenKodo
	default:
		return normalized
	}
}

// parseSubscriptionWireProtocol normalizes a wire protocol name. An unknown name
// is returned as is, so the validation of the plan refuses it.
func parseSubscriptionWireProtocol(value string) string {
	switch normalized := normalizeSubscriptionKey(value); normalized {
	case "":
		return ""
	case "openai", "openaicompatible", "chatcompletions":
		return wireProtocolOpenAI
	case "openairesponses", "responses", "openairesponse":
		return wireProtocolOpenAIResponses
	case "anthropic", "claude", "messages":
		return wireProtocolAnthropic
	case "gemini", "google", "googlegemini":
		return wireProtocolGemini
	default:
		return normalized
	}
}

// parseSubscriptionAuthPolicy normalizes an auth policy name. An unknown name
// is returned as is, so the plan validation refuses it.
func parseSubscriptionAuthPolicy(value string) string {
	switch normalized := normalizeSubscriptionKey(value); normalized {
	case "":
		return ""
	case "directkey", "apikey", "key":
		return subscriptionAuthPolicyDirectKey
	case "oauthdirectandacp", "oauthdirectacp", "oauthandacp", "directandacp", "oauth":
		return subscriptionAuthPolicyOAuthDirectACP
	case "acponly", "acp":
		return subscriptionAuthPolicyACPOnly
	default:
		return normalized
	}
}
