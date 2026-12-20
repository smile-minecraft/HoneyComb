package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins/ccswitch"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins/magpie"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// catalogSource names the provider catalog the daemon answers from. It mirrors
// the Models.dev catalog seed the WorkBee side carries, repeated here because
// the daemon may not import a WorkBee internal package.
const catalogSource = "models.dev"

// catalogSeedProvider is one provider of the Models.dev catalog seed.
type catalogSeedProvider struct {
	ID           string
	Name         string
	BaseURL      string
	WireProtocol string
	AuthType     string
	AuthPolicy   string
	Protocols    []string
	Env          []string
	DocURL       string
	Models       []catalogSeedModel
}

// catalogSeedModel is one model a catalog provider publishes.
type catalogSeedModel struct {
	ID               string
	DisplayName      string
	ContextWindow    int
	SupportsThinking bool
}

// subscriptionCatalogSeed mirrors the Models.dev provider seed: the direct
// vendors, the Codex dual-track providers, the ACP only Google AI Plan, the
// coding plan subscriptions and the two local gateways.
var subscriptionCatalogSeed = []catalogSeedProvider{
	{
		ID:           subscriptionKindOpenAI,
		Name:         "OpenAI",
		BaseURL:      subscriptionOpenAIBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Env:          []string{"OPENAI_API_KEY"},
		DocURL:       "https://platform.openai.com/docs",
		Models: []catalogSeedModel{
			{ID: "gpt-5", DisplayName: "GPT-5", ContextWindow: 400000, SupportsThinking: true},
			{ID: "gpt-5-mini", DisplayName: "GPT-5 mini", ContextWindow: 400000, SupportsThinking: true},
			{ID: "gpt-4.1", DisplayName: "GPT-4.1", ContextWindow: 1047576},
		},
	},
	{
		ID:           subscriptionKindAnthropic,
		Name:         "Anthropic",
		BaseURL:      subscriptionAnthropicBaseURL,
		WireProtocol: wireProtocolAnthropic,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Env:          []string{"ANTHROPIC_API_KEY"},
		DocURL:       "https://docs.anthropic.com",
		Models: []catalogSeedModel{
			{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", ContextWindow: 200000, SupportsThinking: true},
			{ID: "claude-opus-4-1", DisplayName: "Claude Opus 4.1", ContextWindow: 200000, SupportsThinking: true},
		},
	},
	{
		ID:           subscriptionKindGemini,
		Name:         "Google Gemini",
		BaseURL:      subscriptionGeminiBaseURL,
		WireProtocol: wireProtocolGemini,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Env:          []string{"GEMINI_API_KEY"},
		DocURL:       "https://ai.google.dev",
		Models: []catalogSeedModel{
			{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", ContextWindow: 1048576, SupportsThinking: true},
			{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash", ContextWindow: 1048576, SupportsThinking: true},
		},
	},
	{
		ID:           subscriptionKindDeepSeek,
		Name:         "DeepSeek",
		BaseURL:      subscriptionDeepSeekBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Env:          []string{"DEEPSEEK_API_KEY"},
		DocURL:       "https://api-docs.deepseek.com",
		Models: []catalogSeedModel{
			{ID: "deepseek-chat", DisplayName: "DeepSeek Chat", ContextWindow: 128000},
			{ID: "deepseek-reasoner", DisplayName: "DeepSeek Reasoner", ContextWindow: 128000, SupportsThinking: true},
		},
	},
	{
		ID:           subscriptionKindOpenRouter,
		Name:         "OpenRouter",
		BaseURL:      subscriptionOpenRouterBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Env:          []string{"OPENROUTER_API_KEY"},
		DocURL:       "https://openrouter.ai/docs",
	},
	{
		// OpenAI Codex is a dual track provider: a person signs in with OAuth
		// and may either call it directly or through the Codex ACP agent.
		ID:           "openai-codex",
		Name:         "OpenAI Codex",
		BaseURL:      "https://chatgpt.com/backend-api/codex",
		WireProtocol: wireProtocolOpenAIResponses,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyOAuthDirectACP,
		Protocols:    []string{wireProtocolOpenAIResponses},
		Env:          []string{"OPENAI_API_KEY"},
		DocURL:       "https://developers.openai.com/codex",
	},
	{
		ID:           "openai-chatgpt",
		Name:         "OpenAI ChatGPT",
		BaseURL:      "https://chatgpt.com/backend-api",
		WireProtocol: wireProtocolOpenAIResponses,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyOAuthDirectACP,
		Protocols:    []string{wireProtocolOpenAIResponses},
		Env:          []string{"OPENAI_API_KEY"},
		DocURL:       "https://platform.openai.com/docs",
	},
	{
		// Google AI Plan is a consumer subscription Google only allows its own
		// client to call, so the seed publishes no direct endpoint: the plan is
		// ACP only and must never store a direct credential.
		ID:         "google-ai-plan",
		Name:       "Google AI Plan",
		AuthType:   subscriptionAuthTypeSubscription,
		AuthPolicy: subscriptionAuthPolicyACPOnly,
		DocURL:     "https://one.google.com/about/ai-premium",
		Models: []catalogSeedModel{
			{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", ContextWindow: 1048576, SupportsThinking: true},
			{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash", ContextWindow: 1048576, SupportsThinking: true},
		},
	},
	{
		ID:           "github-copilot",
		Name:         "GitHub Copilot",
		BaseURL:      subscriptionCopilotBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://docs.github.com/copilot",
	},
	{
		ID:           "opencode-go",
		Name:         "OpenCode Go",
		BaseURL:      subscriptionOpenCodeGoBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://opencode.ai/docs",
	},
	{
		ID:           subscriptionKindCommandCode,
		Name:         "Command Code",
		BaseURL:      subscriptionCommandCodeBaseURL,
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Protocols:    []string{wireProtocolOpenAI},
		DocURL:       "https://commandcode.ai",
	},
	{
		// OpenKodo speaks three wire protocols; the catalog recommends the
		// responses protocol while keeping openai and anthropic switchable.
		ID:           subscriptionKindOpenKodo,
		Name:         "OpenKodo",
		BaseURL:      subscriptionOpenKodoBaseURL,
		WireProtocol: wireProtocolOpenAIResponses,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		Protocols:    []string{wireProtocolOpenAIResponses, wireProtocolOpenAI, wireProtocolAnthropic},
		DocURL:       "https://openkodo.dev/docs",
	},
	{
		ID:           "alibaba-coding-plan",
		Name:         "Alibaba Coding Plan",
		BaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://help.aliyun.com/zh/model-studio/",
	},
	{
		ID:           "kimi-code-plan-global",
		Name:         "Kimi Code Plan",
		BaseURL:      "https://api.moonshot.ai/v1",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://platform.moonshot.ai/docs",
	},
	{
		ID:           "minimax-coding-plan",
		Name:         "MiniMax Coding Plan",
		BaseURL:      "https://api.minimax.io/v1",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://www.minimax.io/platform/document",
	},
	{
		ID:           "zai-coding-plan",
		Name:         "Z.ai Coding Plan",
		BaseURL:      "https://api.z.ai/api/coding/paas/v4",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://docs.z.ai",
	},
	{
		ID:           "tencent-coding-plan",
		Name:         "Tencent Coding Plan",
		BaseURL:      "https://api.hunyuan.cloud.tencent.com/v1",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://cloud.tencent.com/document/product/1729",
	},
	{
		ID:           "volcengine-coding-plan",
		Name:         "Volcengine Coding Plan",
		BaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeSubscription,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://www.volcengine.com/docs/82379",
	},
	{
		ID:           subscriptionKindMagpie,
		Name:         "Magpie Gateway",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		DocURL:       "https://magpie.gateway/docs",
	},
	{
		ID:           subscriptionKindCustom,
		Name:         "Custom endpoint",
		WireProtocol: wireProtocolOpenAI,
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
	},
}

// catalogProviderIndex indexes the seed by provider identifier.
var catalogProviderIndex = func() map[string]catalogSeedProvider {
	index := make(map[string]catalogSeedProvider, len(subscriptionCatalogSeed))
	for _, provider := range subscriptionCatalogSeed {
		index[provider.ID] = provider
	}
	return index
}()

// catalogProviderByID returns the catalog seed entry of kind.
func catalogProviderByID(kind string) (catalogSeedProvider, bool) {
	provider, ok := catalogProviderIndex[strings.TrimSpace(kind)]
	return provider, ok
}

// catalogProviderInfo converts one seed provider into the read model.
func catalogProviderInfo(provider catalogSeedProvider) client.CatalogProviderInfo {
	models := make([]client.CatalogModelInfo, 0, len(provider.Models))
	for _, model := range provider.Models {
		models = append(models, client.CatalogModelInfo{
			ID:               model.ID,
			DisplayName:      model.DisplayName,
			ContextWindow:    model.ContextWindow,
			SupportsThinking: model.SupportsThinking,
		})
	}
	envelope := append([]string(nil), provider.Env...)
	protocols := append([]string(nil), provider.Protocols...)
	return client.CatalogProviderInfo{
		ID:           provider.ID,
		Name:         provider.Name,
		Kind:         provider.ID,
		BaseURL:      provider.BaseURL,
		WireProtocol: provider.WireProtocol,
		AuthType:     provider.AuthType,
		AuthPolicy:   provider.AuthPolicy,
		Protocols:    protocols,
		Env:          envelope,
		DocURL:       provider.DocURL,
		Models:       models,
	}
}

// catalogProviders lists the seed providers matching the optional query and
// auth policy filters.
func catalogProviders(query, authPolicy string) []client.CatalogProviderInfo {
	needle := strings.ToLower(strings.TrimSpace(query))
	policy := strings.ToLower(strings.TrimSpace(authPolicy))
	out := make([]client.CatalogProviderInfo, 0, len(subscriptionCatalogSeed))
	for _, provider := range subscriptionCatalogSeed {
		info := catalogProviderInfo(provider)
		if policy != "" && strings.ToLower(info.AuthPolicy) != policy {
			continue
		}
		if needle != "" && !catalogProviderMatches(info, needle) {
			continue
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// catalogProviderMatches reports whether a provider matches a lower case query
// over its id, name, kind, env names and model ids.
func catalogProviderMatches(provider client.CatalogProviderInfo, needle string) bool {
	for _, field := range []string{provider.ID, provider.Name, provider.Kind, provider.DocURL} {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	for _, env := range provider.Env {
		if strings.Contains(strings.ToLower(env), needle) {
			return true
		}
	}
	for _, model := range provider.Models {
		if strings.Contains(strings.ToLower(model.ID), needle) {
			return true
		}
	}
	return false
}

// registerIntegrationMethods installs the catalog read on both listeners and
// the plugin methods on the local one only: a Magpie probe reaches the local
// gateway and a CC Switch import reads a local folder and can store
// credentials, so a paired device never reaches them.
func (d *Daemon) registerIntegrationMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodSubscriptionsCatalog: d.handleSubscriptionCatalog,
	}
	localOnly := map[string]gateway.RPCHandlerFunc{
		client.MethodPluginsMagpieStatus:    d.handleMagpieStatus,
		client.MethodPluginsMagpieQuotas:    d.handleMagpieQuotas,
		client.MethodPluginsCCSwitchInspect: d.handleCCSwitchInspect,
		client.MethodPluginsCCSwitchImport:  d.handleCCSwitchImport,
	}
	for name, handler := range reads {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range localOnly {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleSubscriptionCatalog answers subscriptions.catalog: the Models.dev
// provider catalog, filtered by the optional query and auth policy.
func (d *Daemon) handleSubscriptionCatalog(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SubscriptionCatalogParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	policy := strings.ToLower(strings.TrimSpace(p.AuthPolicy))
	if policy != "" && !validSubscriptionAuthPolicy(policy) {
		return nil, invalidParams("unsupported authPolicy %q", p.AuthPolicy)
	}
	return client.SubscriptionCatalog{
		Source:    catalogSource,
		Providers: catalogProviders(p.Query, policy),
	}, nil
}

// magpieGatewayPlan resolves the Magpie gateway plan a plugin method targets: the
// named plan when the caller sends one, otherwise the first enabled Magpie plan
// with a base URL. A missing gateway is not an error, the read models report the
// unconfigured state instead.
func (d *Daemon) magpieGatewayPlan(planID string) (storedSubscriptionPlan, bool, error) {
	plans := d.settings.Subscriptions()
	id := strings.TrimSpace(planID)
	if id != "" {
		index, ok := findStoredPlan(plans, id)
		if !ok {
			return storedSubscriptionPlan{}, false, invalidParams("subscription %q does not exist", id)
		}
		plan := plans[index]
		if plan.Kind != subscriptionKindMagpie {
			return storedSubscriptionPlan{}, false, invalidParams("subscription %q is not a Magpie gateway", id)
		}
		if strings.TrimSpace(plan.BaseURL) == "" {
			return storedSubscriptionPlan{}, false, invalidParams("subscription %q has no Magpie gateway base URL", id)
		}
		return plan, true, nil
	}
	for _, plan := range sortStoredPlans(plans) {
		if plan.Kind != subscriptionKindMagpie {
			continue
		}
		if strings.TrimSpace(plan.BaseURL) == "" {
			continue
		}
		if !plan.Enabled {
			continue
		}
		return plan, true, nil
	}
	return storedSubscriptionPlan{}, false, nil
}

// newMagpieClient builds a Magpie plugin client for one gateway plan, reusing
// the daemon HTTP client when a test injected one.
func (d *Daemon) newMagpieClient(plan storedSubscriptionPlan) (*magpie.Client, error) {
	if d.httpClient != nil {
		return magpie.NewClient(plan.BaseURL, plan.credential(), magpie.WithHTTPClient(d.httpClient))
	}
	return magpie.NewClient(plan.BaseURL, plan.credential())
}

// handleMagpieStatus answers plugins.magpie.status: it probes GET /api/hello,
// reads the model inventory and the cached quotas and renders the scrubbed UI
// snapshot. The gateway key never leaves the daemon.
func (d *Daemon) handleMagpieStatus(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.MagpieStatusParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	plan, ok, err := d.magpieGatewayPlan(p.PlanID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if !ok {
		out := client.MagpieStatus{State: "unconfigured", UpdatedAt: now}
		return out, nil
	}
	credential := plan.credential()
	out := client.MagpieStatus{
		PlanID:    plan.ID,
		Endpoint:  safeGatewayEndpoint(plan.BaseURL),
		State:     string(magpie.GatewayUnknown),
		UpdatedAt: now,
	}
	gatewayClient, err := d.newMagpieClient(plan)
	if err != nil {
		out.State = string(magpie.GatewayOffline)
		out.Error = redactSecret(err.Error(), credential)
		return out, nil
	}
	hello, helloErr := gatewayClient.Hello(ctx)
	if helloErr != nil {
		out.State = string(magpie.GatewayOffline)
		out.Error = redactSecret(helloErr.Error(), credential)
		snapshot := magpie.BuildSurfaceSnapshot(magpie.SurfaceInput{
			State:      magpie.GatewayOffline,
			GatewayURL: plan.BaseURL,
			UpdatedAt:  now,
			Secrets:    secretsOf(credential),
		})
		out.Snapshot = &snapshot
		return out, nil
	}
	out.Reachable = true
	out.State = string(magpie.GatewayOnline)
	if hello != nil {
		out.GatewayName = hello.Name
		out.Version = hello.Version
		out.GatewayState = hello.Status
		out.KeyHeld = hello.KeyHeld
	}
	var models []magpie.Model
	if list, modelsErr := gatewayClient.Models(ctx, ""); modelsErr == nil && list != nil {
		models = list.Data
		out.ModelCount = len(list.Data)
		out.GroupCount = list.GroupCount()
	}
	var quotas []magpie.QuotaEntry
	if report, quotaErr := gatewayClient.QuotasCached(ctx); quotaErr == nil && report != nil {
		quotas = report.Quotas
		out.QuotaCount = len(report.Quotas)
	}
	snapshot := magpie.BuildSurfaceSnapshot(magpie.SurfaceInput{
		State:      magpie.GatewayOnline,
		GatewayURL: plan.BaseURL,
		Hello:      hello,
		Models:     models,
		Quotas:     quotas,
		UpdatedAt:  now,
		Secrets:    secretsOf(credential),
	})
	out.Snapshot = &snapshot
	return out, nil
}

// handleMagpieQuotas answers plugins.magpie.quotas: the cached quota view the
// Magpie gateway keeps, read through the plugin client with kept=1 so polling
// never reaches an upstream vendor API.
func (d *Daemon) handleMagpieQuotas(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.MagpieStatusParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	plan, ok, err := d.magpieGatewayPlan(p.PlanID)
	if err != nil {
		return nil, err
	}
	out := client.MagpieQuotas{Quotas: []client.MagpieQuotaEntry{}, Kept: true}
	if !ok {
		out.State = "unconfigured"
		return out, nil
	}
	credential := plan.credential()
	out.PlanID = plan.ID
	out.Endpoint = safeGatewayEndpoint(plan.BaseURL)
	out.State = string(magpie.GatewayUnknown)
	gatewayClient, err := d.newMagpieClient(plan)
	if err != nil {
		out.State = string(magpie.GatewayOffline)
		out.Error = redactSecret(err.Error(), credential)
		return out, nil
	}
	report, err := gatewayClient.QuotasCached(ctx)
	if err != nil {
		out.State = string(magpie.GatewayOffline)
		out.Error = redactSecret(err.Error(), credential)
		return out, nil
	}
	out.Reachable = true
	out.State = string(magpie.GatewayOnline)
	if report != nil {
		out.Kept = report.Kept
		out.AsOf = timestampText(report.AsOf)
		for _, entry := range report.Quotas {
			out.Quotas = append(out.Quotas, magpieQuotaEntry(entry, credential))
		}
	}
	return out, nil
}

// magpieQuotaEntry maps one plugin quota entry into the read model, redacting
// the gateway key from every text field.
func magpieQuotaEntry(entry magpie.QuotaEntry, credential string) client.MagpieQuotaEntry {
	out := client.MagpieQuotaEntry{
		Provider: redactSecret(entry.Provider, credential),
		Name:     redactSecret(entry.Name, credential),
		Plan:     redactSecret(entry.Plan, credential),
		Kind:     redactSecret(entry.Kind, credential),
		AsOf:     timestampText(entry.AsOf),
		Error:    redactSecret(entry.Error, credential),
	}
	for _, window := range entry.Windows {
		out.Windows = append(out.Windows, client.MagpieQuotaWindow{
			Window:    redactSecret(window.Window, credential),
			Used:      window.Used,
			Remaining: window.Remaining,
			Limit:     window.Limit,
			ResetsAt:  timestampText(window.ResetsAt),
			Unlimited: window.Unlimited,
			Display:   redactSecret(window.Display, credential),
			Unit:      redactSecret(window.Unit, credential),
		})
	}
	if entry.Balance != nil {
		out.Balance = &client.MagpieQuotaBalance{
			Amount:    entry.Balance.Amount,
			Remaining: entry.Balance.Remaining,
			Used:      entry.Balance.Used,
			Limit:     entry.Balance.Limit,
			Unit:      redactSecret(entry.Balance.Unit, credential),
			Display:   redactSecret(entry.Balance.Display, credential),
			Unlimited: entry.Balance.Unlimited,
		}
	}
	return out
}

// timestampText renders a Magpie timestamp as RFC 3339, or empty when the
// gateway reported none.
func timestampText(ts magpie.Timestamp) string {
	if ts.IsZero() {
		return ""
	}
	return ts.UTC().Format(time.RFC3339)
}

// secretsOf lists the opaque values a snapshot must redact.
func secretsOf(credential string) []string {
	if strings.TrimSpace(credential) == "" {
		return nil
	}
	return []string{credential}
}

// redactSecret removes the gateway key from a text before it leaves the daemon.
func redactSecret(text, credential string) string {
	trimmed := strings.TrimSpace(credential)
	if trimmed == "" {
		return text
	}
	return strings.ReplaceAll(text, trimmed, "[redacted]")
}

// safeGatewayEndpoint strips any credential, query or fragment from a gateway
// URL so a read model may display the endpoint safely.
func safeGatewayEndpoint(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}

// handleCCSwitchInspect answers plugins.ccswitch.inspect: it reads one injected
// CC Switch data folder and returns the scrubbed preview snapshot and candidate
// list. It never returns credential material.
func (d *Daemon) handleCCSwitchInspect(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.CCSwitchInspectParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	reader, err := ccSwitchReader(p.ConfigDir, p.HomeDir)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	snapshot, err := reader.Inspect(ctx, ccswitch.SnapshotOptions{Title: strings.TrimSpace(p.Title)})
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	return ccSwitchSnapshotInfo(snapshot), nil
}

// ccSwitchReader builds the CC Switch reader for one injected folder. The
// folder is always supplied by the caller, so the daemon never falls back to a
// real home directory.
func ccSwitchReader(configDir, homeDir string) (*ccswitch.Reader, error) {
	dir := strings.TrimSpace(configDir)
	if dir == "" {
		return nil, errors.New("cc switch config directory is required")
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("cc switch config directory %q must be an absolute path", configDir)
	}
	home := strings.TrimSpace(homeDir)
	if home != "" && !filepath.IsAbs(home) {
		return nil, fmt.Errorf("cc switch home directory %q must be an absolute path", homeDir)
	}
	return ccswitch.NewReader(ccswitch.Options{ConfigDir: dir, HomeDir: home})
}

// ccSwitchSnapshotInfo maps the plugin snapshot into the read model.
func ccSwitchSnapshotInfo(snapshot ccswitch.SurfaceSnapshot) client.CCSwitchSnapshot {
	out := client.CCSwitchSnapshot{
		PluginID:               snapshot.PluginID,
		Title:                  snapshot.Title,
		GeneratedAt:            snapshot.GeneratedAt,
		ConfigDir:              snapshot.ConfigDir,
		TotalProviders:         snapshot.TotalProviders,
		ImportableCount:        snapshot.ImportableCount,
		OAuthDirectAndACPCount: snapshot.OAuthDirectAndACPCount,
		ACPOnlyCount:           snapshot.ACPOnlyCount,
		FailoverQueueCount:     snapshot.FailoverQueueCount,
		Candidates:             []client.CCSwitchCandidate{},
		Sources:                append([]string(nil), snapshot.Sources...),
		Warnings:               append([]string(nil), snapshot.Warnings...),
		Nodes:                  append([]protocol.DeclarativeUINode(nil), snapshot.Nodes...),
	}
	for _, current := range snapshot.CurrentProviders {
		out.CurrentProviders = append(out.CurrentProviders, client.CCSwitchCurrentProvider{
			AppType:      current.AppType,
			ProviderID:   current.ProviderID,
			ProviderName: current.Name,
			Policy:       string(current.Policy),
		})
	}
	for _, candidate := range snapshot.Candidates {
		out.Candidates = append(out.Candidates, client.CCSwitchCandidate{
			ID:              candidate.ID,
			ProviderID:      candidate.ProviderID,
			AppType:         candidate.AppType,
			Name:            candidate.Name,
			Policy:          string(candidate.Policy),
			Importable:      candidate.Importable,
			Category:        candidate.Category,
			BaseURL:         candidate.BaseURL,
			MaskedKey:       candidate.MaskedKey,
			IsCurrent:       candidate.IsCurrent,
			InFailoverQueue: candidate.InFailoverQueue,
			Reason:          candidate.Reason,
			Guidance:        candidate.Guidance,
		})
	}
	for _, section := range snapshot.Sections {
		mapped := client.CCSwitchSection{ID: section.ID, Title: section.Title}
		for _, row := range section.Rows {
			mapped.Rows = append(mapped.Rows, client.CCSwitchRow{Label: row.Label, Value: row.Value, Tone: row.Tone})
		}
		out.Sections = append(out.Sections, mapped)
	}
	return out
}

// handleCCSwitchImport answers plugins.ccswitch.import: it builds the import
// bundle for one injected CC Switch folder and stores its direct key providers
// as subscription plans. IncludeSecrets defaults to false, so an import without
// the opt in stores nothing, and an acp_only subscription is always refused.
func (d *Daemon) handleCCSwitchImport(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.CCSwitchImportParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	reader, err := ccSwitchReader(p.ConfigDir, p.HomeDir)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	set, err := reader.LoadProviders(ctx)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	candidates := make([]ccswitch.ImportCandidate, 0, len(set.Records))
	for _, record := range set.Records {
		candidates = append(candidates, ccswitch.Convert(record))
	}
	bundle, err := ccswitch.BuildImportBundle(candidates, ccswitch.ExportOptions{
		IncludeSecrets: p.IncludeSecrets,
		Apps:           append([]string(nil), p.Apps...),
	})
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	result := client.CCSwitchImportResult{
		IncludeSecrets: bundle.IncludeSecrets,
		Counts: client.CCSwitchImportCounts{
			Importable:     len(bundle.Providers),
			Skipped:        len(bundle.Skipped),
			OAuthDirectACP: bundle.Counts.OAuthDirectAndACP,
			ACPOnly:        bundle.Counts.ACPOnly,
		},
	}
	for _, provider := range bundle.Providers {
		result.Providers = append(result.Providers, client.CCSwitchBundleProvider{
			ID:          provider.ID,
			ProviderID:  provider.ProviderID,
			AppType:     provider.AppType,
			Name:        provider.Name,
			Policy:      string(provider.Policy),
			BaseURL:     provider.BaseURL,
			KeySource:   provider.KeySource,
			MaskedKey:   provider.MaskedKey,
			NeedsSecret: provider.RequiresSecret,
		})
	}
	for _, skipped := range bundle.Skipped {
		result.Skipped = append(result.Skipped, client.CCSwitchSkippedProvider{
			ID:         skipped.ID,
			ProviderID: skipped.ProviderID,
			AppType:    skipped.AppType,
			Name:       skipped.Name,
			Policy:     string(skipped.Policy),
			Reason:     skipped.Reason,
			Guidance:   skipped.Guidance,
		})
	}
	plans, needsSecret, skippedPlans := ccSwitchImportPlans(bundle.Providers, p.IncludeSecrets)
	result.Counts.NeedsSecret = needsSecret
	for _, reason := range skippedPlans {
		result.Skipped = append(result.Skipped, reason)
	}
	result.Counts.Skipped = len(result.Skipped)
	if len(plans) == 0 {
		return result, nil
	}
	stored, err := d.storeImportedPlans(plans)
	if err != nil {
		return nil, internalError(err)
	}
	result.Counts.Imported = len(stored)
	result.Stored = stored
	return result, nil
}

// ccSwitchImportPlans converts the direct_key providers of a bundle into
// subscription plans. A provider that carries no secret, or whose policy is not
// direct_key, is never stored: an acp_only subscription is always refused.
func ccSwitchImportPlans(providers []ccswitch.ImportProvider, includeSecrets bool) ([]storedSubscriptionPlan, int, []client.CCSwitchSkippedProvider) {
	plans := make([]storedSubscriptionPlan, 0, len(providers))
	needsSecret := 0
	var skipped []client.CCSwitchSkippedProvider
	for _, provider := range providers {
		if provider.Policy != ccswitch.AuthPolicyDirectKey {
			skipped = append(skipped, client.CCSwitchSkippedProvider{
				ID:         provider.ID,
				ProviderID: provider.ProviderID,
				AppType:    provider.AppType,
				Name:       provider.Name,
				Policy:     string(provider.Policy),
				Reason:     "only direct_key providers are imported",
				Guidance:   "use an ACP agent for this subscription",
			})
			continue
		}
		apiKey := strings.TrimSpace(provider.APIKey)
		if !includeSecrets || apiKey == "" {
			needsSecret++
			continue
		}
		plan, err := ccSwitchProviderPlan(provider, apiKey)
		if err != nil {
			skipped = append(skipped, client.CCSwitchSkippedProvider{
				ID:         provider.ID,
				ProviderID: provider.ProviderID,
				AppType:    provider.AppType,
				Name:       provider.Name,
				Policy:     string(provider.Policy),
				Reason:     redactSecret(err.Error(), apiKey),
				Guidance:   "check the provider endpoint in CC Switch before importing it",
			})
			continue
		}
		plans = append(plans, plan)
	}
	return plans, needsSecret, skipped
}

// ccSwitchProviderPlan maps one direct_key bundle provider into a plan. The
// plan id is prefixed so an imported provider never collides with a hand made
// plan, and the kind follows the tool the provider belongs to.
func ccSwitchProviderPlan(provider ccswitch.ImportProvider, apiKey string) (storedSubscriptionPlan, error) {
	input := storedSubscriptionPlan{
		ID:           ccSwitchPlanID(provider),
		Name:         provider.Name,
		Kind:         ccSwitchKind(provider.AppType),
		WireProtocol: ccSwitchWireProtocol(provider.AppType),
		AuthType:     subscriptionAuthTypeAPIKey,
		AuthPolicy:   subscriptionAuthPolicyDirectKey,
		BaseURL:      provider.BaseURL,
		APIKey:       apiKey,
		Enabled:      true,
	}
	plan, err := normalizeSubscriptionPlan(input)
	if err != nil {
		return storedSubscriptionPlan{}, err
	}
	return plan, nil
}

// ccSwitchPlanID derives the stable plan id of an imported provider.
func ccSwitchPlanID(provider ccswitch.ImportProvider) string {
	id := sanitizePlanIDPart(provider.ID)
	if id == "" {
		id = sanitizePlanIDPart(provider.AppType + "-" + provider.ProviderID)
	}
	if id == "" {
		id = "provider"
	}
	return "ccswitch-" + id
}

// sanitizePlanIDPart reduces a name to the characters a plan id allows.
func sanitizePlanIDPart(raw string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			out.WriteRune(r)
		default:
			out.WriteRune('-')
		}
	}
	return strings.Trim(out.String(), "-._")
}

// ccSwitchKind maps a CC Switch tool type to the daemon kind it imports as.
func ccSwitchKind(appType string) string {
	switch ccswitch.NormalizeAppType(appType) {
	case "claude":
		return subscriptionKindAnthropic
	case "gemini":
		return subscriptionKindGemini
	case "codex":
		return subscriptionKindOpenAI
	default:
		return subscriptionKindCustom
	}
}

// ccSwitchWireProtocol maps a CC Switch tool type to its wire protocol.
func ccSwitchWireProtocol(appType string) string {
	switch ccswitch.NormalizeAppType(appType) {
	case "claude":
		return wireProtocolAnthropic
	case "gemini":
		return wireProtocolGemini
	default:
		return wireProtocolOpenAI
	}
}

// storeImportedPlans stores every imported plan in one settings update and
// publishes each stored plan.
func (d *Daemon) storeImportedPlans(plans []storedSubscriptionPlan) ([]client.SubscriptionPlanInfo, error) {
	stored := make([]storedSubscriptionPlan, 0, len(plans))
	if err := d.settings.Update(func(state *settingsState) error {
		for _, plan := range plans {
			state.Subscriptions = replaceStoredPlan(state.Subscriptions, plan)
			stored = append(stored, plan)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	infos := make([]client.SubscriptionPlanInfo, 0, len(stored))
	for _, plan := range stored {
		info := subscriptionPlanInfo(plan)
		infos = append(infos, info)
		d.publish(eventSubscriptionsChanged, info)
	}
	return infos, nil
}
