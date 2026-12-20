package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// requireInvalidSubscription fails the test unless err wraps
// ErrInvalidSubscription and mentions want.
func requireInvalidSubscription(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, ErrInvalidSubscription) {
		t.Fatalf("error = %v, want ErrInvalidSubscription", err)
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to mention %q", err, want)
	}
}

func TestSubscriptionPlanValidate(t *testing.T) {
	t.Parallel()

	valid := []SubscriptionPlan{
		{ID: "openai-main", Kind: SubscriptionOpenAI, APIKey: "sk-test"},
		{ID: "anthropic-main", Kind: SubscriptionAnthropic, APIKey: "sk-ant", Models: []ModelDescriptor{{ID: "claude-sonnet-4-5"}}},
		{ID: "gemini-main", Kind: SubscriptionGemini, APIKey: "gem", WireProtocol: ProviderOpenAI},
		{ID: "openrouter-main", Kind: SubscriptionOpenRouter, AccessToken: "or"},
		{ID: "deepseek-main", Kind: SubscriptionDeepSeek, APIKey: "ds"},
		{ID: "copilot-main", Kind: SubscriptionCopilot, AccessToken: "gho"},
		{ID: "opencode-go-main", Kind: SubscriptionOpenCodeGo, APIKey: "oc-token"},
		{ID: "command-code-main", Kind: SubscriptionCommandCode, APIKey: "cc-token"},
		{ID: "openkodo-main", Kind: SubscriptionOpenKodo, AccessToken: "ok-token"},
		{ID: "magpie-main", Kind: SubscriptionMagpie, BaseURL: "https://magpie.example/v1", APIKey: "magpie"},
		{ID: "custom-local", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:8080/v1"},
	}
	for _, plan := range valid {
		if err := plan.Validate(); err != nil {
			t.Errorf("plan %q Validate() = %v, want nil", plan.ID, err)
		}
	}

	invalid := []struct {
		name string
		plan SubscriptionPlan
		want string
	}{
		{
			name: "missing plan id",
			plan: SubscriptionPlan{Kind: SubscriptionOpenAI, APIKey: "sk-test"},
			want: "plan id is required",
		},
		{
			name: "missing kind",
			plan: SubscriptionPlan{ID: "openai-main", APIKey: "sk-test"},
			want: "kind is required",
		},
		{
			name: "unsupported kind",
			plan: SubscriptionPlan{ID: "bedrock-main", Kind: SubscriptionKind("bedrock"), APIKey: "aws"},
			want: "unsupported kind",
		},
		{
			name: "unsupported wire protocol",
			plan: SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI, WireProtocol: Provider("grpc"), APIKey: "sk-test"},
			want: "unsupported wire protocol",
		},
		{
			name: "magpie without base url",
			plan: SubscriptionPlan{ID: "magpie-main", Kind: SubscriptionMagpie, APIKey: "magpie"},
			want: "base url is required",
		},
		{
			name: "custom without base url",
			plan: SubscriptionPlan{ID: "custom-local", Kind: SubscriptionCustom},
			want: "base url is required",
		},
		{
			name: "relative base url",
			plan: SubscriptionPlan{ID: "magpie-main", Kind: SubscriptionMagpie, BaseURL: "magpie.example/v1", APIKey: "magpie"},
			want: "absolute http(s) url",
		},
		{
			name: "vendor kind without credential",
			plan: SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI},
			want: "apiKey or accessToken is required",
		},
		{
			name: "duplicate model",
			plan: SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI, APIKey: "sk-test", Models: []ModelDescriptor{{ID: "gpt-4o"}, {ID: " gpt-4o "}}},
			want: "duplicate model",
		},
		{
			name: "blank model id",
			plan: SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI, APIKey: "sk-test", Models: []ModelDescriptor{{DisplayName: "GPT-4o"}}},
			want: "model id is required",
		},
	}
	for _, testCase := range invalid {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			requireInvalidSubscription(t, testCase.plan.Validate(), testCase.want)
		})
	}
}

func TestSubscriptionCatalogUpsertNormalizesPlan(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	err := catalog.Upsert(SubscriptionPlan{
		ID:      " openai-main ",
		Kind:    SubscriptionOpenAI,
		APIKey:  " sk-test ",
		Enabled: true,
		Models:  []ModelDescriptor{{ID: " gpt-4o "}, {ID: "group/workbee"}},
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	plan, ok := catalog.Plan("openai-main")
	if !ok {
		t.Fatal("Plan(openai-main) not found after Upsert")
	}
	if plan.Name != "openai-main" {
		t.Errorf("Name = %q, want the plan ID", plan.Name)
	}
	if plan.WireProtocol != ProviderOpenAI {
		t.Errorf("WireProtocol = %q, want %q", plan.WireProtocol, ProviderOpenAI)
	}
	if plan.BaseURL != defaultOpenAIBaseURL {
		t.Errorf("BaseURL = %q, want %q", plan.BaseURL, defaultOpenAIBaseURL)
	}
	if plan.APIKey != "sk-test" {
		t.Errorf("APIKey = %q, want the trimmed key", plan.APIKey)
	}
	if len(plan.Models) != 2 {
		t.Fatalf("models = %d, want 2", len(plan.Models))
	}
	first := plan.Models[0]
	if first.ID != "gpt-4o" || first.DisplayName != "gpt-4o" {
		t.Errorf("model 0 = %+v, want trimmed gpt-4o with its display name", first)
	}
	if first.PlanID != "openai-main" || first.PlanName != "openai-main" {
		t.Errorf("model 0 plan = %q/%q, want the owning plan", first.PlanID, first.PlanName)
	}
	if first.Kind != SubscriptionOpenAI || first.WireProtocol != ProviderOpenAI {
		t.Errorf("model 0 kind = %q/%q, want the owning plan vendor", first.Kind, first.WireProtocol)
	}
	if first.IsGroup {
		t.Error("model 0 IsGroup = true, want false for a plain model ID")
	}
	if !plan.Models[1].IsGroup {
		t.Error("model 1 IsGroup = false, want true for group/workbee")
	}
}

func TestSubscriptionCatalogResolveModel(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	plans := []SubscriptionPlan{
		{
			ID:           "openai-main",
			Name:         "OpenAI Token Plan",
			Kind:         SubscriptionOpenAI,
			APIKey:       "sk-openai",
			Enabled:      true,
			ExtraHeaders: http.Header{"X-Tenant": []string{"bee"}},
			Models:       []ModelDescriptor{{ID: "gpt-4o"}},
		},
		{
			ID:      "anthropic-main",
			Kind:    SubscriptionAnthropic,
			APIKey:  "sk-ant",
			Enabled: true,
			Models:  []ModelDescriptor{{ID: "claude-sonnet-4-5"}},
		},
		{
			ID:      "deepseek-main",
			Kind:    SubscriptionDeepSeek,
			APIKey:  "sk-deepseek",
			Enabled: true,
			Models:  []ModelDescriptor{{ID: "deepseek-chat"}},
		},
		{
			ID:          "copilot-main",
			Kind:        SubscriptionCopilot,
			AccessToken: "gho-token",
			Enabled:     true,
			Models:      []ModelDescriptor{{ID: "gpt-4.1"}},
		},
	}
	for _, plan := range plans {
		if err := catalog.Upsert(plan); err != nil {
			t.Fatalf("Upsert(%s): %v", plan.ID, err)
		}
	}

	cases := []struct {
		modelID      string
		wantPlanID   string
		wantProvider Provider
		wantBaseURL  string
		wantAPIKey   string
	}{
		{"gpt-4o", "openai-main", ProviderOpenAI, defaultOpenAIBaseURL, "sk-openai"},
		{"claude-sonnet-4-5", "anthropic-main", ProviderAnthropic, defaultAnthropicBaseURL, "sk-ant"},
		{"deepseek-chat", "deepseek-main", ProviderOpenAI, defaultDeepSeekBaseURL, "sk-deepseek"},
		{"gpt-4.1", "copilot-main", ProviderOpenAI, defaultCopilotBaseURL, "gho-token"},
	}
	for _, testCase := range cases {
		model, opts, err := catalog.ResolveModel(testCase.modelID)
		if err != nil {
			t.Fatalf("ResolveModel(%q): %v", testCase.modelID, err)
		}
		if model.ID != testCase.modelID {
			t.Errorf("ResolveModel(%q) model = %q, want the resolved model ID", testCase.modelID, model.ID)
		}
		if model.PlanID != testCase.wantPlanID {
			t.Errorf("ResolveModel(%q) plan = %q, want %q", testCase.modelID, model.PlanID, testCase.wantPlanID)
		}
		if opts.Provider != testCase.wantProvider {
			t.Errorf("ResolveModel(%q) provider = %q, want %q", testCase.modelID, opts.Provider, testCase.wantProvider)
		}
		if opts.BaseURL != testCase.wantBaseURL {
			t.Errorf("ResolveModel(%q) baseURL = %q, want %q", testCase.modelID, opts.BaseURL, testCase.wantBaseURL)
		}
		if opts.APIKey != testCase.wantAPIKey {
			t.Errorf("ResolveModel(%q) apiKey = %q, want %q", testCase.modelID, opts.APIKey, testCase.wantAPIKey)
		}
	}

	_, opts, err := catalog.ResolveModel("gpt-4o")
	if err != nil {
		t.Fatalf("ResolveModel(gpt-4o): %v", err)
	}
	if got := opts.Headers.Get("X-Tenant"); got != "bee" {
		t.Errorf("extra header X-Tenant = %q, want bee", got)
	}
	opts.Headers.Set("X-Tenant", "mutated")
	_, again, err := catalog.ResolveModel("gpt-4o")
	if err != nil {
		t.Fatalf("ResolveModel(gpt-4o) second call: %v", err)
	}
	if got := again.Headers.Get("X-Tenant"); got != "bee" {
		t.Errorf("extra header after mutating a previous copy = %q, want bee", got)
	}
}

func TestSubscriptionCatalogResolveModelQualifiedID(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	for _, plan := range []SubscriptionPlan{
		{
			ID:      "aaa-first",
			Kind:    SubscriptionCustom,
			BaseURL: "http://127.0.0.1:9001/v1",
			Enabled: true,
			Models:  []ModelDescriptor{{ID: "shared-model"}},
		},
		{
			ID:      "zzz-second",
			Kind:    SubscriptionCustom,
			BaseURL: "http://127.0.0.1:9002/v1",
			Enabled: true,
			Models:  []ModelDescriptor{{ID: "shared-model"}},
		},
	} {
		if err := catalog.Upsert(plan); err != nil {
			t.Fatalf("Upsert(%s): %v", plan.ID, err)
		}
	}

	model, opts, err := catalog.ResolveModel("shared-model")
	if err != nil {
		t.Fatalf("ResolveModel(shared-model): %v", err)
	}
	if model.PlanID != "aaa-first" || opts.BaseURL != "http://127.0.0.1:9001/v1" {
		t.Errorf("unqualified resolve = %q/%q, want the first enabled plan in ID order", model.PlanID, opts.BaseURL)
	}

	model, opts, err = catalog.ResolveModel("zzz-second/shared-model")
	if err != nil {
		t.Fatalf("ResolveModel(zzz-second/shared-model): %v", err)
	}
	if model.PlanID != "zzz-second" || opts.BaseURL != "http://127.0.0.1:9002/v1" {
		t.Errorf("qualified resolve = %q/%q, want the named plan", model.PlanID, opts.BaseURL)
	}

	if _, _, err := catalog.ResolveModel("unknown-plan/shared-model"); !errors.Is(err, ErrUnknownModel) {
		t.Errorf("ResolveModel(unknown-plan/shared-model) error = %v, want ErrUnknownModel", err)
	}
}

func TestSubscriptionCatalogResolveModelErrors(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	for _, plan := range []SubscriptionPlan{
		{ID: "disabled-plan", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:9003/v1", Enabled: false, Models: []ModelDescriptor{{ID: "disabled-model"}}},
		{ID: "enabled-plan", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:9004/v1", Enabled: true, Models: []ModelDescriptor{{ID: "enabled-model"}}},
	} {
		if err := catalog.Upsert(plan); err != nil {
			t.Fatalf("Upsert(%s): %v", plan.ID, err)
		}
	}

	for _, modelID := range []string{"missing-model", "disabled-model", " ", "disabled-plan/disabled-model"} {
		if _, _, err := catalog.ResolveModel(modelID); !errors.Is(err, ErrUnknownModel) {
			t.Errorf("ResolveModel(%q) error = %v, want ErrUnknownModel", modelID, err)
		}
	}

	var nilCatalog *SubscriptionCatalog
	if _, _, err := nilCatalog.ResolveModel("enabled-model"); !errors.Is(err, ErrUnknownModel) {
		t.Errorf("nil catalog ResolveModel error = %v, want ErrUnknownModel", err)
	}
}

func TestSubscriptionCatalogPlansAndModels(t *testing.T) {
	t.Parallel()

	catalog := &SubscriptionCatalog{}
	for _, plan := range []SubscriptionPlan{
		{ID: "b-plan", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:9011/v1", Enabled: true, Models: []ModelDescriptor{{ID: "m1"}, {ID: "m2"}}},
		{ID: "a-plan", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:9012/v1", Enabled: true, Models: []ModelDescriptor{{ID: "m1"}, {ID: "m3"}}},
		{ID: "c-plan", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:9013/v1", Enabled: false, Models: []ModelDescriptor{{ID: "m9"}}},
	} {
		if err := catalog.Upsert(plan); err != nil {
			t.Fatalf("Upsert(%s): %v", plan.ID, err)
		}
	}

	plans := catalog.Plans()
	if len(plans) != 3 {
		t.Fatalf("Plans() = %d plans, want 3 including the disabled one", len(plans))
	}
	for index, want := range []string{"a-plan", "b-plan", "c-plan"} {
		if plans[index].ID != want {
			t.Errorf("Plans()[%d].ID = %q, want %q", index, plans[index].ID, want)
		}
	}
	plans[0].Models[0].DisplayName = "mutated"
	if plan, ok := catalog.Plan("a-plan"); ok {
		if plan.Models[0].DisplayName == "mutated" {
			t.Error("Plans() aliases the stored plan; mutating the copy changed the catalog")
		}
	} else {
		t.Fatal("Plan(a-plan) missing after Plans()")
	}

	models := catalog.Models()
	wantOrder := []struct {
		id     string
		planID string
	}{
		{"m1", "a-plan"},
		{"m3", "a-plan"},
		{"m2", "b-plan"},
	}
	if len(models) != len(wantOrder) {
		t.Fatalf("Models() = %d models, want %d enabled models", len(models), len(wantOrder))
	}
	for index, want := range wantOrder {
		if models[index].ID != want.id || models[index].PlanID != want.planID {
			t.Errorf("Models()[%d] = %q/%q, want %q/%q", index, models[index].ID, models[index].PlanID, want.id, want.planID)
		}
	}
}

func TestSubscriptionCatalogRemove(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI, APIKey: "sk-test", Models: []ModelDescriptor{{ID: "gpt-4o"}}}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if err := catalog.Remove("openai-main"); err != nil {
		t.Fatalf("Remove(openai-main): %v", err)
	}
	if len(catalog.Plans()) != 0 {
		t.Errorf("Plans() = %d, want 0 after Remove", len(catalog.Plans()))
	}
	if err := catalog.Remove("openai-main"); !errors.Is(err, ErrUnknownSubscription) {
		t.Errorf("Remove(missing) error = %v, want ErrUnknownSubscription", err)
	}
	var nilCatalog *SubscriptionCatalog
	if err := nilCatalog.Remove("openai-main"); !errors.Is(err, ErrUnknownSubscription) {
		t.Errorf("nil catalog Remove error = %v, want ErrUnknownSubscription", err)
	}
}

func TestSubscriptionCatalogImportJSON(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		document string
		check    func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan)
	}{
		{
			name: "single plan object",
			document: `{
				"id": "openai-main",
				"name": "OpenAI Token Plan",
				"kind": "openai",
				"apiKey": "sk-openai",
				"models": ["gpt-4o", {"id": "o3", "displayName": "o3 mini", "contextWindow": 200000, "supportsThinking": true}]
			}`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 1 {
					t.Fatalf("imported = %d plans, want 1", len(imported))
				}
				plan := imported[0]
				if !plan.Enabled {
					t.Error("Enabled = false, want imported plans enabled by default")
				}
				if plan.Name != "OpenAI Token Plan" || plan.BaseURL != defaultOpenAIBaseURL {
					t.Errorf("plan = %q/%q, want the imported name and the OpenAI default endpoint", plan.Name, plan.BaseURL)
				}
				if len(plan.Models) != 2 {
					t.Fatalf("models = %d, want 2", len(plan.Models))
				}
				second := plan.Models[1]
				if second.ID != "o3" || second.DisplayName != "o3 mini" || second.ContextWindow != 200000 || !second.SupportsThinking {
					t.Errorf("model 1 = %+v, want o3 with its declared metadata", second)
				}
			},
		},
		{
			name: "plan array with several vendors",
			document: `[
				{"id": "openai-main", "kind": "openai", "apiKey": "sk-openai", "models": ["gpt-4o"]},
				{"id": "anthropic-main", "kind": "anthropic", "apiKey": "sk-ant", "models": ["claude-sonnet-4-5"]},
				{"id": "gemini-main", "kind": "gemini", "apiKey": "gem", "models": ["gemini-2.5-pro"]}
			]`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 3 {
					t.Fatalf("imported = %d plans, want 3", len(imported))
				}
				for _, testCase := range []struct {
					modelID    string
					want       Provider
					wantAPIKey string
				}{
					{"gpt-4o", ProviderOpenAI, "sk-openai"},
					{"claude-sonnet-4-5", ProviderAnthropic, "sk-ant"},
					{"gemini-2.5-pro", ProviderGemini, "gem"},
				} {
					_, opts, err := catalog.ResolveModel(testCase.modelID)
					if err != nil {
						t.Fatalf("ResolveModel(%q): %v", testCase.modelID, err)
					}
					if opts.Provider != testCase.want || opts.APIKey != testCase.wantAPIKey {
						t.Errorf("ResolveModel(%q) = %q/%q, want %q/%q", testCase.modelID, opts.Provider, opts.APIKey, testCase.want, testCase.wantAPIKey)
					}
				}
			},
		},
		{
			name: "subscriptions wrapper",
			document: `{"subscriptions": [
				{"id": "openrouter-main", "kind": "openrouter", "apiKey": "or-key", "models": ["anthropic/claude-sonnet-4.5"]}
			]}`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 1 {
					t.Fatalf("imported = %d plans, want 1", len(imported))
				}
				_, opts, err := catalog.ResolveModel("anthropic/claude-sonnet-4.5")
				if err != nil {
					t.Fatalf("ResolveModel: %v", err)
				}
				if opts.BaseURL != defaultOpenRouterBaseURL || opts.APIKey != "or-key" {
					t.Errorf("resolved options = %q/%q, want the OpenRouter default endpoint", opts.BaseURL, opts.APIKey)
				}
			},
		},
		{
			name: "magpie gateway configuration",
			document: `{
				"baseUrl": "https://magpie.example/v1",
				"apiKey": "magpie-key",
				"models": ["group/workbee", {"id": "gpt-4o-mini", "contextWindow": 128000}]
			}`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 1 {
					t.Fatalf("imported = %d plans, want 1", len(imported))
				}
				plan := imported[0]
				if plan.ID != "magpie-magpie.example" {
					t.Errorf("ID = %q, want magpie-magpie.example", plan.ID)
				}
				if plan.Kind != SubscriptionMagpie || plan.WireProtocol != ProviderOpenAI {
					t.Errorf("kind = %q/%q, want the Magpie gateway on the OpenAI protocol", plan.Kind, plan.WireProtocol)
				}
				if plan.BaseURL != "https://magpie.example/v1" || plan.APIKey != "magpie-key" {
					t.Errorf("endpoint = %q/%q, want the configured gateway", plan.BaseURL, plan.APIKey)
				}
				model, opts, err := catalog.ResolveModel("group/workbee")
				if err != nil {
					t.Fatalf("ResolveModel(group/workbee): %v", err)
				}
				if !model.IsGroup || model.Kind != SubscriptionMagpie {
					t.Errorf("group model = %+v, want a Magpie group descriptor", model)
				}
				if opts.BaseURL != "https://magpie.example/v1" || opts.APIKey != "magpie-key" {
					t.Errorf("group model options = %+v, want the gateway endpoint and key", opts)
				}
				minimodel, _, err := catalog.ResolveModel("gpt-4o-mini")
				if err != nil {
					t.Fatalf("ResolveModel(gpt-4o-mini): %v", err)
				}
				if minimodel.ContextWindow != 128000 {
					t.Errorf("gpt-4o-mini context window = %d, want 128000", minimodel.ContextWindow)
				}
			},
		},
		{
			name: "snake case plan with header and keyed models",
			document: `{
				"id": "work-gateway",
				"name": "Work Gateway",
				"kind": "magpie",
				"base_url": "https://gateway.example/v1/",
				"api_key": "primary-key",
				"token": "fallback-token",
				"headers": {"X-Tenant": "bee"},
				"models": {"group/workbee": {"displayName": "WorkBee"}, "gpt-4o": {}}
			}`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 1 {
					t.Fatalf("imported = %d plans, want 1", len(imported))
				}
				plan := imported[0]
				if plan.BaseURL != "https://gateway.example/v1" {
					t.Errorf("BaseURL = %q, want the trailing slash trimmed", plan.BaseURL)
				}
				if plan.APIKey != "primary-key" || plan.AccessToken != "fallback-token" {
					t.Errorf("credentials = %q/%q, want the primary key with the token kept", plan.APIKey, plan.AccessToken)
				}
				if got := plan.ExtraHeaders.Get("X-Tenant"); got != "bee" {
					t.Errorf("ExtraHeaders X-Tenant = %q, want bee", got)
				}
				if len(plan.Models) != 2 {
					t.Fatalf("models = %d, want 2", len(plan.Models))
				}
				if plan.Models[0].ID != "gpt-4o" || plan.Models[1].ID != "group/workbee" {
					t.Errorf("models = %q/%q, want the keyed models in sorted order", plan.Models[0].ID, plan.Models[1].ID)
				}
				if plan.Models[1].DisplayName != "WorkBee" || !plan.Models[1].IsGroup {
					t.Errorf("group model = %+v, want the declared display name and the group marker", plan.Models[1])
				}
			},
		},
		{
			name: "custom endpoint with token and disabled flag",
			document: `[
				{"id": "custom-local", "kind": "custom", "baseUrl": "http://127.0.0.1:8080/v1", "models": ["local-model"]},
				{"id": "retired-plan", "kind": "openai", "apiKey": "sk-old", "enabled": false, "models": ["gpt-3.5-turbo"]}
			]`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 2 {
					t.Fatalf("imported = %d plans, want 2", len(imported))
				}
				if !imported[0].Enabled {
					t.Error("custom-local Enabled = false, want true")
				}
				if imported[1].Enabled {
					t.Error("retired-plan Enabled = true, want false")
				}
				model, opts, err := catalog.ResolveModel("local-model")
				if err != nil {
					t.Fatalf("ResolveModel(local-model): %v", err)
				}
				if opts.BaseURL != "http://127.0.0.1:8080/v1" || opts.APIKey != "" {
					t.Errorf("custom options = %q/%q, want the local endpoint without a credential", opts.BaseURL, opts.APIKey)
				}
				if model.PlanID != "custom-local" {
					t.Errorf("model plan = %q, want custom-local", model.PlanID)
				}
				if _, _, err := catalog.ResolveModel("gpt-3.5-turbo"); !errors.Is(err, ErrUnknownModel) {
					t.Errorf("ResolveModel of a disabled plan model error = %v, want ErrUnknownModel", err)
				}
			},
		},
		{
			name:     "vendor kind alias",
			document: `{"id": "compat", "kind": "openai-compatible", "baseUrl": "http://127.0.0.1:9500/v1", "apiKey": "k", "models": ["local-model"]}`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 1 {
					t.Fatalf("imported = %d plans, want 1", len(imported))
				}
				if imported[0].Kind != SubscriptionCustom || imported[0].WireProtocol != ProviderOpenAI {
					t.Errorf("plan = %q/%q, want the openai-compatible alias read as an OpenAI protocol custom plan", imported[0].Kind, imported[0].WireProtocol)
				}
			},
		},
		{
			name: "coding scheme subscriptions",
			document: `[
				{"id": "opencode-go", "kind": "opencode-go", "apiKey": "oc-token", "models": ["grok-code"]},
				{"id": "command-code", "kind": "commandcode-plan", "apiKey": "cc-token", "models": ["command-code-1"]},
				{"id": "openkodo", "kind": "open-kodo", "apiKey": "ok-token", "models": ["kodo-1"]}
			]`,
			check: func(t *testing.T, catalog *SubscriptionCatalog, imported []SubscriptionPlan) {
				if len(imported) != 3 {
					t.Fatalf("imported = %d plans, want 3", len(imported))
				}
				for _, testCase := range []struct {
					planID   string
					wantKind SubscriptionKind
					wantURL  string
					modelID  string
					protocol Provider
				}{
					{"opencode-go", SubscriptionOpenCodeGo, defaultOpenCodeGoBaseURL, "grok-code", ProviderOpenAI},
					{"command-code", SubscriptionCommandCode, defaultCommandCodeBaseURL, "command-code-1", ProviderOpenAI},
					{"openkodo", SubscriptionOpenKodo, defaultOpenKodoBaseURL, "kodo-1", ProviderOpenAIResponses},
				} {
					plan, ok := catalog.Plan(testCase.planID)
					if !ok {
						t.Fatalf("imported plan %q not found", testCase.planID)
					}
					if plan.Kind != testCase.wantKind || plan.WireProtocol != testCase.protocol {
						t.Errorf("plan %q = %q/%q, want the scheme kind on the %s protocol", testCase.planID, plan.Kind, plan.WireProtocol, testCase.protocol)
					}
					if plan.BaseURL != testCase.wantURL {
						t.Errorf("plan %q BaseURL = %q, want %q", testCase.planID, plan.BaseURL, testCase.wantURL)
					}
					if plan.AuthType != AuthTypeSubscription {
						t.Errorf("plan %q AuthType = %q, want %q", testCase.planID, plan.AuthType, AuthTypeSubscription)
					}
					_, opts, err := catalog.ResolveModel(testCase.modelID)
					if err != nil {
						t.Fatalf("ResolveModel(%q): %v", testCase.modelID, err)
					}
					if opts.BaseURL != testCase.wantURL || opts.Provider != testCase.protocol {
						t.Errorf("ResolveModel(%q) = %q/%q, want %q/%q", testCase.modelID, opts.BaseURL, opts.Provider, testCase.wantURL, testCase.protocol)
					}
				}
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			catalog := NewSubscriptionCatalog()
			imported, err := catalog.ImportJSON([]byte(testCase.document))
			if err != nil {
				t.Fatalf("ImportJSON: %v", err)
			}
			testCase.check(t, catalog, imported)
		})
	}
}

func TestSubscriptionCatalogImportJSONRejectsInvalidDocument(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		document string
		want     string
	}{
		{name: "empty", document: "  ", want: "empty subscription document"},
		{name: "scalar", document: `"openai-main"`, want: "json object or array"},
		{name: "truncated object", document: `{"id":`, want: "decode json object"},
		{name: "empty array", document: `[]`, want: "declares no subscriptions"},
		{name: "unsupported kind", document: `[{"id": "bedrock-main", "kind": "bedrock", "apiKey": "aws"}]`, want: "unsupported kind"},
		{name: "unsupported wire protocol", document: `{"id": "grpc-main", "kind": "custom", "wireProtocol": "grpc", "baseUrl": "http://127.0.0.1:8080/v1"}`, want: "unsupported wire protocol"},
		{name: "models not a list", document: `{"id": "openai-main", "kind": "openai", "apiKey": "sk", "models": 7}`, want: "models must be an array or object"},
		{name: "model entry not a string or object", document: `{"id": "openai-main", "kind": "openai", "apiKey": "sk", "models": [7]}`, want: "model entries must be strings or objects"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			catalog := NewSubscriptionCatalog()
			if _, err := catalog.ImportJSON([]byte(testCase.document)); err == nil {
				t.Fatal("ImportJSON error = nil, want a rejection")
			} else if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("ImportJSON error = %q, want it to mention %q", err, testCase.want)
			}
		})
	}

	t.Run("atomic validation", func(t *testing.T) {
		t.Parallel()
		catalog := NewSubscriptionCatalog()
		document := `{"subscriptions": [
			{"id": "openai-main", "kind": "openai", "apiKey": "sk", "models": ["gpt-4o"]},
			{"id": "broken-plan", "kind": "magpie", "apiKey": "key"}
		]}`
		if _, err := catalog.ImportJSON([]byte(document)); !errors.Is(err, ErrInvalidSubscription) {
			t.Fatalf("ImportJSON error = %v, want ErrInvalidSubscription", err)
		}
		if plans := catalog.Plans(); len(plans) != 0 {
			t.Errorf("Plans() = %d, want an untouched catalog after a rejected document", len(plans))
		}
	})

	t.Run("nil catalog", func(t *testing.T) {
		t.Parallel()
		var nilCatalog *SubscriptionCatalog
		if _, err := nilCatalog.ImportJSON([]byte(`{"id": "openai-main", "kind": "openai", "apiKey": "sk"}`)); !errors.Is(err, ErrInvalidSubscription) {
			t.Errorf("nil catalog ImportJSON error = %v, want ErrInvalidSubscription", err)
		}
	})
}

// modelListServer serves a model list at /v1/models and records every request.
type modelListServer struct {
	server  *httptest.Server
	mu      sync.Mutex
	paths   []string
	headers []http.Header
}

// newModelListServer starts a server that answers path with status and body.
func newModelListServer(t *testing.T, path string, status int, body string) *modelListServer {
	t.Helper()
	fake := &modelListServer{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.paths = append(fake.paths, r.URL.Path)
		fake.headers = append(fake.headers, r.Header.Clone())
		fake.mu.Unlock()
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// requestedPaths returns the paths the server answered, in order.
func (f *modelListServer) requestedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

// requestHeaders returns the headers of every answered request, in order.
func (f *modelListServer) requestHeaders() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers...)
}

func TestSubscriptionCatalogDiscoverModels(t *testing.T) {
	t.Parallel()

	const modelsBody = `{"object":"list","data":[
		{"id": "group/workbee", "object": "model"},
		{"id": "gpt-4o-mini", "object": "model", "context_window": 128000, "thinking": true},
		{"id": "gpt-4o-mini", "object": "model"}
	]}`
	fake := newModelListServer(t, "/v1/models", http.StatusOK, modelsBody)

	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "magpie-main",
		Kind:    SubscriptionMagpie,
		BaseURL: fake.server.URL,
		APIKey:  "magpie-key",
		Enabled: true,
		Models:  []ModelDescriptor{{ID: "declared-model"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	discovered, err := catalog.DiscoverModels(context.Background(), "magpie-main", fake.server.Client())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}

	paths := fake.requestedPaths()
	if len(paths) != 2 || paths[0] != "/models" || paths[1] != "/v1/models" {
		t.Fatalf("requested paths = %v, want the /models probe followed by the /v1/models fallback", paths)
	}
	for _, header := range fake.requestHeaders() {
		if got := header.Get("Authorization"); got != "Bearer magpie-key" {
			t.Errorf("Authorization = %q, want the plan bearer token", got)
		}
		if got := header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q, want application/json", got)
		}
	}

	wantIDs := []string{"declared-model", "group/workbee", "gpt-4o-mini"}
	if len(discovered) != len(wantIDs) {
		t.Fatalf("discovered = %d models, want %d", len(discovered), len(wantIDs))
	}
	for index, want := range wantIDs {
		if discovered[index].ID != want {
			t.Fatalf("discovered[%d] = %q, want %q", index, discovered[index].ID, want)
		}
	}
	group := discovered[1]
	if !group.IsGroup {
		t.Error("group/workbee IsGroup = false, want true")
	}
	if group.PlanID != "magpie-main" || group.PlanName != "magpie-main" || group.Kind != SubscriptionMagpie || group.WireProtocol != ProviderOpenAI {
		t.Errorf("group descriptor = %+v, want it filled from the owning plan", group)
	}
	mini := discovered[2]
	if mini.ContextWindow != 128000 || !mini.SupportsThinking {
		t.Errorf("gpt-4o-mini = %+v, want the discovered context window and thinking support", mini)
	}

	catalogPlan, ok := catalog.Plan("magpie-main")
	if !ok {
		t.Fatal("Plan(magpie-main) missing after discovery")
	}
	if len(catalogPlan.Models) != len(wantIDs) {
		t.Errorf("catalog models = %d, want the discovered list stored", len(catalogPlan.Models))
	}
	resolved, opts, err := catalog.ResolveModel("group/workbee")
	if err != nil {
		t.Fatalf("ResolveModel(group/workbee): %v", err)
	}
	if resolved.PlanID != "magpie-main" || opts.BaseURL != fake.server.URL || opts.APIKey != "magpie-key" {
		t.Errorf("ResolveModel(group/workbee) = %+v/%+v, want the discovered Magpie model", resolved, opts)
	}
}

func TestSubscriptionCatalogDiscoverModelsV1BaseURL(t *testing.T) {
	t.Parallel()

	fake := newModelListServer(t, "/v1/models", http.StatusOK, `{"models": ["group/workbee"]}`)
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "magpie-v1",
		Kind:    SubscriptionMagpie,
		BaseURL: fake.server.URL + "/v1",
		APIKey:  "magpie-key",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	discovered, err := catalog.DiscoverModels(context.Background(), "magpie-v1", fake.server.Client())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(discovered) != 1 || discovered[0].ID != "group/workbee" || !discovered[0].IsGroup {
		t.Fatalf("discovered = %+v, want the single group/workbee model", discovered)
	}
	if paths := fake.requestedPaths(); len(paths) != 1 || paths[0] != "/v1/models" {
		t.Errorf("requested paths = %v, want a single /v1/models request", paths)
	}
}

func TestSubscriptionCatalogDiscoverModelsErrors(t *testing.T) {
	t.Parallel()

	t.Run("unknown plan", func(t *testing.T) {
		t.Parallel()
		catalog := NewSubscriptionCatalog()
		if _, err := catalog.DiscoverModels(context.Background(), "missing-plan", nil); !errors.Is(err, ErrUnknownSubscription) {
			t.Fatalf("DiscoverModels error = %v, want ErrUnknownSubscription", err)
		}
		if _, err := catalog.DiscoverModels(context.Background(), " ", nil); !errors.Is(err, ErrUnknownSubscription) {
			t.Fatalf("DiscoverModels blank plan error = %v, want ErrUnknownSubscription", err)
		}
		var nilCatalog *SubscriptionCatalog
		if _, err := nilCatalog.DiscoverModels(context.Background(), "magpie-main", nil); !errors.Is(err, ErrUnknownSubscription) {
			t.Fatalf("nil catalog DiscoverModels error = %v, want ErrUnknownSubscription", err)
		}
	})

	t.Run("server failure keeps the catalog", func(t *testing.T) {
		t.Parallel()
		fake := newModelListServer(t, "/v1/models", http.StatusUnauthorized, `{"error": {"message": "bad key", "type": "auth"}}`)
		catalog := NewSubscriptionCatalog()
		if err := catalog.Upsert(SubscriptionPlan{
			ID:      "magpie-main",
			Kind:    SubscriptionMagpie,
			BaseURL: fake.server.URL,
			APIKey:  "wrong-key",
			Enabled: true,
			Models:  []ModelDescriptor{{ID: "declared-model"}},
		}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}

		if _, err := catalog.DiscoverModels(context.Background(), "magpie-main", fake.server.Client()); err == nil {
			t.Fatal("DiscoverModels error = nil, want the server failure")
		} else if !strings.Contains(err.Error(), "status 401") {
			t.Fatalf("DiscoverModels error = %q, want it to mention status 401", err)
		}
		plan, ok := catalog.Plan("magpie-main")
		if !ok || len(plan.Models) != 1 || plan.Models[0].ID != "declared-model" {
			t.Errorf("plan models = %+v, want the declared model untouched after a failed discovery", plan.Models)
		}
	})

	t.Run("malformed model list", func(t *testing.T) {
		t.Parallel()
		fake := newModelListServer(t, "/v1/models", http.StatusOK, `{"data": 7}`)
		catalog := NewSubscriptionCatalog()
		if err := catalog.Upsert(SubscriptionPlan{
			ID:      "magpie-main",
			Kind:    SubscriptionMagpie,
			BaseURL: fake.server.URL,
			APIKey:  "magpie-key",
			Enabled: true,
		}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
		if _, err := catalog.DiscoverModels(context.Background(), "magpie-main", fake.server.Client()); err == nil {
			t.Fatal("DiscoverModels error = nil, want a decode failure")
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()
		fake := newModelListServer(t, "/v1/models", http.StatusOK, `{"data": []}`)
		catalog := NewSubscriptionCatalog()
		if err := catalog.Upsert(SubscriptionPlan{
			ID:      "magpie-main",
			Kind:    SubscriptionMagpie,
			BaseURL: fake.server.URL,
			APIKey:  "magpie-key",
			Enabled: true,
		}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := catalog.DiscoverModels(ctx, "magpie-main", fake.server.Client()); err == nil {
			t.Fatal("DiscoverModels error = nil, want the cancellation error")
		}
	})
}

func TestSubscriptionCatalogClientForModel(t *testing.T) {
	t.Parallel()

	server, captured := captureServer(t, []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"content":"Hello"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"content":" from Magpie"},"finish_reason":"stop"}]}`),
		dataFrame("[DONE]"),
	})

	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:           "magpie-main",
		Kind:         SubscriptionMagpie,
		BaseURL:      server.URL + "/v1",
		APIKey:       "magpie-key",
		ExtraHeaders: http.Header{"X-Tenant": []string{"bee"}},
		Enabled:      true,
		Models:       []ModelDescriptor{{ID: "group/workbee"}, {ID: "gpt-4o"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	client, model, err := catalog.ClientForModel("group/workbee", server.Client())
	if err != nil {
		t.Fatalf("ClientForModel: %v", err)
	}
	if model.ID != "group/workbee" || !model.IsGroup {
		t.Errorf("model = %+v, want the group/workbee descriptor", model)
	}
	if client.Provider() != ProviderOpenAI {
		t.Errorf("client provider = %q, want %q", client.Provider(), ProviderOpenAI)
	}

	events := streamEvents(t, client, StreamRequest{
		Model:    model.ID,
		Messages: []Message{TextMessage(RoleUser, "say hello")},
	})
	if got := textOf(events); got != "Hello from Magpie" {
		t.Errorf("text = %q, want %q", got, "Hello from Magpie")
	}

	request := <-captured
	if request.Path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", request.Path)
	}
	if got := request.Headers.Get("Authorization"); got != "Bearer magpie-key" {
		t.Errorf("Authorization = %q, want the plan bearer token", got)
	}
	if got := request.Headers.Get("X-Tenant"); got != "bee" {
		t.Errorf("X-Tenant = %q, want the plan extra header", got)
	}
	var body openAIRequest
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body.Model != "group/workbee" {
		t.Errorf("request model = %q, want group/workbee", body.Model)
	}

	if _, _, err := catalog.ClientForModel("missing-model", server.Client()); !errors.Is(err, ErrUnknownModel) {
		t.Errorf("ClientForModel(missing-model) error = %v, want ErrUnknownModel", err)
	}
}

func TestSubscriptionCatalogConcurrentUse(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:           "openai-main",
		Kind:         SubscriptionOpenAI,
		APIKey:       "sk-openai",
		ExtraHeaders: http.Header{"X-Seed": []string{"1"}},
		Enabled:      true,
		Models:       []ModelDescriptor{{ID: "gpt-4o"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < 25; round++ {
				if err := catalog.Upsert(SubscriptionPlan{
					ID:           "openai-main",
					Kind:         SubscriptionOpenAI,
					APIKey:       "sk-openai",
					ExtraHeaders: http.Header{"X-Seed": []string{"1"}},
					Enabled:      true,
					Models:       []ModelDescriptor{{ID: "gpt-4o"}},
				}); err != nil {
					t.Errorf("Upsert: %v", err)
					return
				}
				_ = catalog.Plans()
				_ = catalog.Models()
				if _, _, err := catalog.ResolveModel("gpt-4o"); err != nil {
					t.Errorf("ResolveModel: %v", err)
					return
				}
				if plan, ok := catalog.Plan("openai-main"); ok {
					plan.Models[0].DisplayName = "mutated"
					plan.ExtraHeaders.Set("X-Race", "1")
				}
			}
		}(worker)
	}
	wg.Wait()

	for _, model := range catalog.Models() {
		if model.DisplayName == "mutated" {
			t.Errorf("model %q display name = %q, want the stored name; copies must not alias the catalog", model.ID, model.DisplayName)
		}
	}
	if plan, ok := catalog.Plan("openai-main"); ok && plan.ExtraHeaders.Get("X-Race") != "" {
		t.Error("extra headers leaked from a caller copy into the catalog")
	}
}

func TestSubscriptionCatalogReviewRegressions(t *testing.T) {
	t.Parallel()

	// 1. Exact OpenRouter slash-ID match beats planID/modelID shorthand.
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "openai",
		Kind:    SubscriptionOpenAI,
		APIKey:  "sk-openai",
		Enabled: true,
		Models:  []ModelDescriptor{{ID: "gpt-4o"}},
	}); err != nil {
		t.Fatalf("Upsert openai: %v", err)
	}
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "openrouter",
		Kind:    SubscriptionOpenRouter,
		APIKey:  "sk-openrouter",
		Enabled: true,
		Models:  []ModelDescriptor{{ID: "openai/gpt-4o"}},
	}); err != nil {
		t.Fatalf("Upsert openrouter: %v", err)
	}
	resolved, opts, err := catalog.ResolveModel("openai/gpt-4o")
	if err != nil {
		t.Fatalf("ResolveModel(openai/gpt-4o): %v", err)
	}
	if resolved.PlanID != "openrouter" || opts.APIKey != "sk-openrouter" {
		t.Fatalf("ResolveModel(openai/gpt-4o) routed to %+v / key=%q, want openrouter", resolved, opts.APIKey)
	}

	// 2. Gemini discovery strips "models/" prefix, maps inputTokenLimit, and preserves multi-value ExtraHeaders.
	fake := newModelListServer(t, "/v1beta/models", http.StatusOK,
		`{"models":[{"name":"models/gemini-2.5-pro","displayName":"Gemini 2.5 Pro","inputTokenLimit":1048576}]}`)
	if err := catalog.Upsert(SubscriptionPlan{
		ID:           "gemini-main",
		Kind:         SubscriptionGemini,
		BaseURL:      fake.server.URL + "/v1beta",
		APIKey:       "gk-test",
		ExtraHeaders: http.Header{"X-Tag": []string{"first", "second"}},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("Upsert gemini: %v", err)
	}
	discovered, err := catalog.DiscoverModels(context.Background(), "gemini-main", fake.server.Client())
	if err != nil {
		t.Fatalf("DiscoverModels(gemini-main): %v", err)
	}
	if len(discovered) != 1 || discovered[0].ID != "gemini-2.5-pro" || discovered[0].ContextWindow != 1048576 {
		t.Fatalf("gemini discovered = %+v, want ID=gemini-2.5-pro ContextWindow=1048576", discovered)
	}
	hdrs := fake.requestHeaders()
	if len(hdrs) != 1 || len(hdrs[0].Values("X-Tag")) != 2 {
		t.Fatalf("multi-value ExtraHeaders = %v, want both values preserved", hdrs)
	}
}

// TestSubscriptionPlanAuthType pins the subscription-or-API-key classification:
// an explicit auth type wins, an unknown one is refused, and a plan that names
// none is inferred from its kind and credential shape, so plans written before
// the field existed keep classifying the same way.
func TestSubscriptionPlanAuthType(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		plan SubscriptionPlan
		want SubscriptionAuthType
	}{
		{"openai api key", SubscriptionPlan{ID: "openai-main", Kind: SubscriptionOpenAI, APIKey: "sk-test"}, AuthTypeAPIKey},
		{"anthropic api key", SubscriptionPlan{ID: "anthropic-main", Kind: SubscriptionAnthropic, APIKey: "sk-ant"}, AuthTypeAPIKey},
		{"gemini api key", SubscriptionPlan{ID: "gemini-main", Kind: SubscriptionGemini, APIKey: "gem-key"}, AuthTypeAPIKey},
		{"openrouter api key", SubscriptionPlan{ID: "openrouter-main", Kind: SubscriptionOpenRouter, APIKey: "or-key"}, AuthTypeAPIKey},
		{"deepseek api key", SubscriptionPlan{ID: "deepseek-main", Kind: SubscriptionDeepSeek, APIKey: "ds-key"}, AuthTypeAPIKey},
		{"custom api key", SubscriptionPlan{ID: "custom-local", Kind: SubscriptionCustom, BaseURL: "http://127.0.0.1:8080/v1", APIKey: "local-key"}, AuthTypeAPIKey},
		{"magpie gateway", SubscriptionPlan{ID: "magpie-main", Kind: SubscriptionMagpie, BaseURL: "https://magpie.example/v1", APIKey: "magpie-key"}, AuthTypeAPIKey},
		{"magpie gateway with only a token", SubscriptionPlan{ID: "magpie-token", Kind: SubscriptionMagpie, BaseURL: "https://magpie.example/v1", AccessToken: "gw-token"}, AuthTypeAPIKey},
		{"copilot token", SubscriptionPlan{ID: "copilot-main", Kind: SubscriptionCopilot, AccessToken: "gho-test"}, AuthTypeSubscription},
		{"opencode go plan", SubscriptionPlan{ID: "opencode-go-main", Kind: SubscriptionOpenCodeGo, APIKey: "oc-token"}, AuthTypeSubscription},
		{"command code plan", SubscriptionPlan{ID: "command-code-main", Kind: SubscriptionCommandCode, APIKey: "cc-token"}, AuthTypeSubscription},
		{"openkodo plan", SubscriptionPlan{ID: "openkodo-main", Kind: SubscriptionOpenKodo, AccessToken: "ok-token"}, AuthTypeSubscription},
		{"access token only", SubscriptionPlan{ID: "token-plan", Kind: SubscriptionOpenAI, AccessToken: "token"}, AuthTypeSubscription},
		{"explicit subscription beats kind", SubscriptionPlan{ID: "openai-plan", Kind: SubscriptionOpenAI, APIKey: "sk-test", AuthType: AuthTypeSubscription}, AuthTypeSubscription},
		{"explicit api key is normalized", SubscriptionPlan{ID: "magpie-key", Kind: SubscriptionMagpie, BaseURL: "https://magpie.example/v1", APIKey: "k", AuthType: SubscriptionAuthType(" API_KEY ")}, AuthTypeAPIKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			catalog := NewSubscriptionCatalog()
			plan := tc.plan
			plan.Enabled = true
			plan.Models = []ModelDescriptor{{ID: "test-model"}}
			if err := catalog.Upsert(plan); err != nil {
				t.Fatalf("Upsert: %v", err)
			}
			stored, ok := catalog.Plan(plan.ID)
			if !ok {
				t.Fatalf("stored plan %q not found", plan.ID)
			}
			if stored.AuthType != tc.want {
				t.Errorf("plan AuthType = %q, want %q", stored.AuthType, tc.want)
			}
			models := catalog.Models()
			if len(models) != 1 || models[0].AuthType != tc.want {
				t.Errorf("models = %+v, want the single model classified %q from its plan", models, tc.want)
			}
		})
	}

	bad := SubscriptionPlan{ID: "bad-auth", Kind: SubscriptionOpenAI, APIKey: "sk-test", AuthType: SubscriptionAuthType("oauth")}
	requireInvalidSubscription(t, bad.Validate(), "auth type")
	if err := NewSubscriptionCatalog().Upsert(bad); !errors.Is(err, ErrInvalidSubscription) {
		t.Errorf("Upsert with authType oauth error = %v, want ErrInvalidSubscription", err)
	}
}

// TestSubscriptionCatalogImportJSONAuthType pins the auth type spellings an
// imported document may carry (authType, auth_type and category), the Magpie
// gateway default, which is an API key, and inference for documents that name
// none.
func TestSubscriptionCatalogImportJSONAuthType(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		document string
		wantID   string
		want     SubscriptionAuthType
	}{
		{"authType field", `{"id":"openai-main","kind":"openai","apiKey":"sk","authType":"api_key","models":["gpt-4o"]}`, "openai-main", AuthTypeAPIKey},
		{"auth_type spelling", `{"id":"token-plan","kind":"openai","accessToken":"tok","auth_type":"subscription","models":["gpt-4o"]}`, "token-plan", AuthTypeSubscription},
		{"category field", `{"id":"cat-plan","kind":"anthropic","apiKey":"sk","category":"subscription","models":["claude-sonnet"]}`, "cat-plan", AuthTypeSubscription},
		{"no auth type infers api key", `{"id":"openai-legacy","kind":"openai","apiKey":"sk","models":["gpt-4o"]}`, "openai-legacy", AuthTypeAPIKey},
		{"magpie config defaults api key", `{"baseUrl":"https://magpie.example/v1","apiKey":"k","models":["group/auto"]}`, "", AuthTypeAPIKey},
		{"magpie config with only a token defaults api key", `{"baseUrl":"https://magpie.example/v1","accessToken":"gw-token","models":["group/auto"]}`, "", AuthTypeAPIKey},
		{"magpie config explicit auth type", `{"id":"magpie-key","baseUrl":"https://magpie.example/v1","apiKey":"k","authType":"api_key","models":["group/auto"]}`, "magpie-key", AuthTypeAPIKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			catalog := NewSubscriptionCatalog()
			imported, err := catalog.ImportJSON([]byte(tc.document))
			if err != nil {
				t.Fatalf("ImportJSON: %v", err)
			}
			if len(imported) != 1 {
				t.Fatalf("imported = %d plans, want 1", len(imported))
			}
			plan := imported[0]
			if tc.wantID != "" {
				plan, _ = catalog.Plan(tc.wantID)
			}
			if plan.AuthType != tc.want {
				t.Errorf("imported AuthType = %q, want %q", plan.AuthType, tc.want)
			}
			models := catalog.Models()
			if len(models) != 1 || models[0].AuthType != tc.want {
				t.Errorf("models = %+v, want the single model classified %q", models, tc.want)
			}
		})
	}

	catalog := NewSubscriptionCatalog()
	if _, err := catalog.ImportJSON([]byte(`{"id":"bad-auth","kind":"openai","apiKey":"sk","authType":"oauth","models":["gpt-4o"]}`)); !errors.Is(err, ErrInvalidSubscription) {
		t.Errorf("ImportJSON with authType oauth error = %v, want ErrInvalidSubscription", err)
	}
}

// TestSubscriptionCatalogDiscoverModelsCarriesAuthType pins that models found
// through discovery carry the classification of the plan that served them.
func TestSubscriptionCatalogDiscoverModelsCarriesAuthType(t *testing.T) {
	t.Parallel()

	fake := newModelListServer(t, "/v1/models", http.StatusOK, `{"object":"list","data":[{"id":"gpt-4o-mini","object":"model"}]}`)
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "openai-main",
		Kind:    SubscriptionOpenAI,
		BaseURL: fake.server.URL,
		APIKey:  "sk-test",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	discovered, err := catalog.DiscoverModels(context.Background(), "openai-main", fake.server.Client())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(discovered) != 1 || discovered[0].AuthType != AuthTypeAPIKey {
		t.Fatalf("discovered = %+v, want the single model classified api_key", discovered)
	}
}

// TestSubscriptionSchemeKindDefaults pins the three coding scheme vendors:
// each defaults to its own wire protocol on its own endpoint (OpenAI chat
// completions for OpenCode Go and Command Code, the OpenAI Responses API for
// OpenKodo), validates without a declared endpoint, classifies as a
// subscription, and is reachable through the spellings people write for it.
func TestSubscriptionSchemeKindDefaults(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		kind     SubscriptionKind
		baseURL  string
		protocol Provider
		aliases  []string
	}{
		{"OpenCode Go", SubscriptionOpenCodeGo, "https://opencode.ai/inference/go/openai/v1", ProviderOpenAI, []string{"opencodego", "opencode-go", "open-code", "OpenCode Go"}},
		{"Command Code", SubscriptionCommandCode, "https://api.commandcode.ai/provider/v1", ProviderOpenAI, []string{"commandcode", "command-code", "commandcode-plan"}},
		{"OpenKodo", SubscriptionOpenKodo, "https://api.openkodo.dev/v1", ProviderOpenAIResponses, []string{"openkodo", "open-kodo", "Open Kodo"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			if !testCase.kind.valid() {
				t.Fatalf("kind %q is not a supported subscription kind", testCase.kind)
			}
			if got := testCase.kind.wireProtocol(); got != testCase.protocol {
				t.Errorf("wireProtocol = %q, want %q", got, testCase.protocol)
			}
			if got := testCase.kind.baseURL(); got != testCase.baseURL {
				t.Errorf("baseURL = %q, want %q", got, testCase.baseURL)
			}
			plan := SubscriptionPlan{ID: "plan-" + string(testCase.kind), Kind: testCase.kind, APIKey: "plan-token"}
			normalized, err := plan.normalized()
			if err != nil {
				t.Fatalf("normalized() = %v, want the plan valid", err)
			}
			if normalized.BaseURL != testCase.baseURL || normalized.WireProtocol != testCase.protocol {
				t.Errorf("normalized plan = %q/%q, want the %s default endpoint on the %s protocol", normalized.BaseURL, normalized.WireProtocol, testCase.name, testCase.protocol)
			}
			if normalized.AuthType != AuthTypeSubscription {
				t.Errorf("normalized AuthType = %q, want %q", normalized.AuthType, AuthTypeSubscription)
			}
			if got := inferSubscriptionAuthType(testCase.kind, "plan-token", "plan-token"); got != AuthTypeSubscription {
				t.Errorf("inferSubscriptionAuthType(%q) = %q, want %q", testCase.kind, got, AuthTypeSubscription)
			}
			for _, alias := range testCase.aliases {
				if got := parseSubscriptionKind(alias); got != testCase.kind {
					t.Errorf("parseSubscriptionKind(%q) = %q, want %q", alias, got, testCase.kind)
				}
			}
		})
	}
}

// subscriptionRequestRecord is what one request a subscription client sent
// carried.
type subscriptionRequestRecord struct {
	path          string
	authorization string
	headers       http.Header
}

// subscriptionEndpoint records every request it serves and answers each with
// the same frames.
type subscriptionEndpoint struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []subscriptionRequestRecord
}

func newSubscriptionEndpoint(t *testing.T, frames []string) *subscriptionEndpoint {
	t.Helper()
	endpoint := &subscriptionEndpoint{}
	endpoint.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		endpoint.mu.Lock()
		endpoint.requests = append(endpoint.requests, subscriptionRequestRecord{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			headers:       r.Header.Clone(),
		})
		endpoint.mu.Unlock()
		writeFrames(w, frames...)
	}))
	t.Cleanup(endpoint.server.Close)
	return endpoint
}

func (e *subscriptionEndpoint) recorded() []subscriptionRequestRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]subscriptionRequestRecord(nil), e.requests...)
}

// responseStreamFrames is a minimal completed Responses API stream.
func responseStreamFrames() []string {
	return []string{
		eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"hello"}`),
		eventFrame("response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message"}],"usage":{"input_tokens":10,"output_tokens":2}}}`),
	}
}

// chatStreamFrames is a minimal completed chat completions stream.
func chatStreamFrames() []string {
	return []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"role":"assistant","content":"hello"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
		dataFrame("[DONE]"),
	}
}

// rotatingTokenSource hands out the token it currently holds, which is what a
// single flight refresh leaves behind for the next request.
type rotatingTokenSource struct {
	mu      sync.Mutex
	current string
	calls   int
}

func (s *rotatingTokenSource) Token(context.Context) (CodexToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return CodexToken{AccessToken: s.current, TokenType: "Bearer"}, nil
}

func (s *rotatingTokenSource) set(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = token
}

func (s *rotatingTokenSource) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// subscriptionModelsDevFixture publishes a provider the built-in subscription
// vocabulary does not know, in the layout the catalog parses.
const subscriptionModelsDevFixture = `{
  "groq": {
    "id": "groq",
    "name": "Groq",
    "api": "https://api.groq.example/v1",
    "models": {
      "llama-4-scout": {
        "id": "llama-4-scout",
        "name": "Llama 4 Scout",
        "reasoning": true,
        "cost": {"input": 0.11, "output": 0.34},
        "limit": {"context": 131072, "output": 8192}
      },
      "llama-4-maverick": {
        "id": "llama-4-maverick",
        "name": "Llama 4 Maverick",
        "cost": {"input": 0.27, "output": 0.85},
        "limit": {"context": 131072}
      }
    }
  }
}`

// TestSubscriptionCatalogModelsDevProviderKinds checks that a provider the
// Models.dev catalog publishes is a usable plan kind, that it brings its
// endpoint, protocol, credential classification and models with it, and that a
// kind no catalog claims still needs its own endpoint.
func TestSubscriptionCatalogModelsDevProviderKinds(t *testing.T) {
	t.Parallel()

	catalog := NewSubscriptionCatalog()
	catalog.SetModelsDevCatalog(mustParseModelsDevCatalog(t, subscriptionModelsDevFixture))
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "groq-main",
		Kind:    SubscriptionKind("groq"),
		APIKey:  "gsk-test",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	plan, ok := catalog.Plan("groq-main")
	if !ok {
		t.Fatal("Plan(groq-main) missing after Upsert")
	}
	if plan.Kind != SubscriptionKind("groq") {
		t.Errorf("Kind = %q, want groq", plan.Kind)
	}
	if plan.BaseURL != "https://api.groq.example/v1" {
		t.Errorf("BaseURL = %q, want the catalog endpoint", plan.BaseURL)
	}
	if plan.WireProtocol != ProviderOpenAI {
		t.Errorf("WireProtocol = %q, want %q", plan.WireProtocol, ProviderOpenAI)
	}
	if plan.AuthType != AuthTypeAPIKey {
		t.Errorf("AuthType = %q, want %q", plan.AuthType, AuthTypeAPIKey)
	}
	if plan.AuthPolicy != CatalogAuthDirectKey {
		t.Errorf("AuthPolicy = %q, want %q", plan.AuthPolicy, CatalogAuthDirectKey)
	}
	if len(plan.Models) != 2 {
		t.Fatalf("Models = %d, want the two catalog models", len(plan.Models))
	}
	model, opts, err := catalog.ResolveModel("llama-4-scout")
	if err != nil {
		t.Fatalf("ResolveModel(llama-4-scout): %v", err)
	}
	if model.ContextWindow != 131072 || !model.SupportsThinking {
		t.Errorf("llama-4-scout = %+v, want the catalog context window and thinking support", model)
	}
	if model.PlanID != "groq-main" || model.Kind != SubscriptionKind("groq") || model.WireProtocol != ProviderOpenAI {
		t.Errorf("llama-4-scout descriptor = %+v, want it filled from the owning plan", model)
	}
	if opts.BaseURL != "https://api.groq.example/v1" || opts.Provider != ProviderOpenAI || opts.APIKey != "gsk-test" {
		t.Errorf("ResolveModel options = %+v, want the catalog endpoint on the OpenAI protocol", opts)
	}
	if _, _, err := catalog.ResolveModel("groq-main/llama-4-maverick"); err != nil {
		t.Errorf("ResolveModel(groq-main/llama-4-maverick) = %v, want the qualified ID to resolve", err)
	}

	// Without the catalog the same kind is refused rather than guessed.
	plain := NewSubscriptionCatalog()
	plain.SetModelsDevCatalog(mustParseModelsDevCatalog(t, `{"other": {"id": "other", "name": "Other", "api": "https://api.other.example/v1", "models": {}}}`))
	requireInvalidSubscription(t, plain.Upsert(SubscriptionPlan{
		ID:     "groq-main",
		Kind:   SubscriptionKind("groq"),
		APIKey: "gsk-test",
	}), "unsupported kind")

	// An unlisted slug that names its own endpoint is accepted like custom is.
	if err := plain.Upsert(SubscriptionPlan{
		ID:      "own-gateway",
		Kind:    SubscriptionKind("my-gateway-acme"),
		BaseURL: "https://gw.acme.example/v1",
		APIKey:  "gw-key",
		Models:  []ModelDescriptor{{ID: "acme-chat"}},
	}); err != nil {
		t.Fatalf("Upsert(own-gateway) = %v, want an unlisted slug with an endpoint accepted", err)
	}
	ownPlan, _ := plain.Plan("own-gateway")
	if ownPlan.WireProtocol != ProviderOpenAI || ownPlan.AuthType != AuthTypeAPIKey {
		t.Errorf("own-gateway = %q/%q, want the OpenAI protocol and an API key", ownPlan.WireProtocol, ownPlan.AuthType)
	}
	// A kind that is not a slug is not a provider ID at all.
	requireInvalidSubscription(t, plain.Upsert(SubscriptionPlan{
		ID:      "bad-kind",
		Kind:    SubscriptionKind("My Gateway!"),
		BaseURL: "https://gw.acme.example/v1",
		APIKey:  "gw-key",
	}), "unsupported kind")
	if isValidProviderSlug("My Gateway!") || isValidProviderSlug("-leading") || isValidProviderSlug("") {
		t.Error("isValidProviderSlug accepted a value that is not a provider slug")
	}
	if !isValidProviderSlug("alibaba-coding-plan") || !isValidProviderSlug("z.ai") {
		t.Error("isValidProviderSlug rejected a catalog provider ID")
	}
}

// TestSubscriptionCatalogRefusesACPOnlyPlans checks that an ACP only
// subscription never becomes a direct client.
func TestSubscriptionCatalogRefusesACPOnlyPlans(t *testing.T) {
	t.Parallel()

	seed := DefaultModelsDevSeed()
	provider, ok := seed.Provider("google-ai-plan")
	if !ok {
		t.Fatal("seed is missing google-ai-plan")
	}
	if provider.AuthPolicy != CatalogAuthACPOnly {
		t.Fatalf("google-ai-plan AuthPolicy = %q, want %q", provider.AuthPolicy, CatalogAuthACPOnly)
	}

	plans := []SubscriptionPlan{
		{
			ID:          "google-plan",
			Kind:        SubscriptionKind("google-ai-plan"),
			AccessToken: "google-token",
			Models:      []ModelDescriptor{{ID: "gemini-2.5-pro"}},
		},
		{
			ID:         "openai-acp",
			Kind:       SubscriptionOpenAI,
			APIKey:     "sk-acp",
			AuthPolicy: CatalogAuthACPOnly,
			Models:     []ModelDescriptor{{ID: "gpt-5"}},
		},
	}
	for _, plan := range plans {
		if err := plan.Validate(); !errors.Is(err, ErrACPOnlySubscription) {
			t.Errorf("Validate(%q) = %v, want ErrACPOnlySubscription", plan.ID, err)
		}
		catalog := NewSubscriptionCatalog()
		if err := catalog.Upsert(plan); !errors.Is(err, ErrACPOnlySubscription) {
			t.Errorf("Upsert(%q) = %v, want ErrACPOnlySubscription", plan.ID, err)
		}
		if _, stored := catalog.Plan(plan.ID); stored {
			t.Errorf("plan %q was stored even though it is ACP only", plan.ID)
		}
	}

	// A plan that reached the catalog another way is still refused when it
	// resolves, so neither ResolveModel nor ClientForModel hands out a client.
	catalog := NewSubscriptionCatalog()
	descriptor := ModelDescriptor{
		ID:           "gpt-5",
		PlanID:       "hand-written",
		PlanName:     "hand-written",
		Kind:         SubscriptionOpenAI,
		WireProtocol: ProviderOpenAI,
		AuthType:     AuthTypeAPIKey,
	}
	catalog.plans["hand-written"] = SubscriptionPlan{
		ID:           "hand-written",
		Kind:         SubscriptionOpenAI,
		BaseURL:      "https://api.openai.com/v1",
		WireProtocol: ProviderOpenAI,
		AuthType:     AuthTypeAPIKey,
		AuthPolicy:   CatalogAuthACPOnly,
		Enabled:      true,
		Models:       []ModelDescriptor{descriptor},
	}
	if _, _, err := catalog.ResolveModel("gpt-5"); !errors.Is(err, ErrACPOnlySubscription) {
		t.Errorf("ResolveModel(gpt-5) = %v, want ErrACPOnlySubscription", err)
	}
	if _, _, err := catalog.ClientForModel("gpt-5", nil); !errors.Is(err, ErrACPOnlySubscription) {
		t.Errorf("ClientForModel(gpt-5) = %v, want ErrACPOnlySubscription", err)
	}
}

// TestSubscriptionCatalogCodexTokenSourceRefresh checks that an OAuth
// subscription keeps working across a refresh: the token a source hands out is
// read per request, so the next request after a refresh carries the new value.
func TestSubscriptionCatalogCodexTokenSourceRefresh(t *testing.T) {
	t.Parallel()

	endpoint := newSubscriptionEndpoint(t, responseStreamFrames())
	source := &rotatingTokenSource{current: "codex-access-1"}

	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:          "openai-codex",
		Kind:        SubscriptionKind("openai-codex"),
		BaseURL:     endpoint.server.URL,
		TokenSource: source,
		Enabled:     true,
		Models:      []ModelDescriptor{{ID: "gpt-5-codex"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	plan, ok := catalog.Plan("openai-codex")
	if !ok {
		t.Fatal("Plan(openai-codex) missing after Upsert")
	}
	if plan.WireProtocol != ProviderOpenAIResponses {
		t.Errorf("WireProtocol = %q, want %q", plan.WireProtocol, ProviderOpenAIResponses)
	}
	if plan.AuthPolicy != CatalogAuthOAuthDirectAndACP {
		t.Errorf("AuthPolicy = %q, want %q", plan.AuthPolicy, CatalogAuthOAuthDirectAndACP)
	}
	if plan.AuthType != AuthTypeSubscription {
		t.Errorf("AuthType = %q, want %q", plan.AuthType, AuthTypeSubscription)
	}

	client, model, err := catalog.ClientForModel("gpt-5-codex", endpoint.server.Client())
	if err != nil {
		t.Fatalf("ClientForModel(gpt-5-codex): %v", err)
	}
	if model.WireProtocol != ProviderOpenAIResponses || model.Kind != SubscriptionKind("openai-codex") {
		t.Errorf("descriptor = %+v, want the plan protocol and kind", model)
	}
	request := StreamRequest{Model: "gpt-5-codex", Messages: []Message{TextMessage(RoleUser, "say hi")}}
	if got := textOf(streamEvents(t, client, request)); got != "hello" {
		t.Errorf("first stream text = %q, want hello", got)
	}

	// A refresh between requests must reach the next request.
	source.set("codex-access-2")
	if got := textOf(streamEvents(t, client, request)); got != "hello" {
		t.Errorf("second stream text = %q, want hello", got)
	}

	recorded := endpoint.recorded()
	if len(recorded) != 2 {
		t.Fatalf("recorded = %d requests, want 2", len(recorded))
	}
	if recorded[0].path != "/responses" {
		t.Errorf("path = %q, want /responses", recorded[0].path)
	}
	if recorded[0].authorization != "Bearer codex-access-1" {
		t.Errorf("first Authorization = %q, want the first access token", recorded[0].authorization)
	}
	if recorded[1].authorization != "Bearer codex-access-2" {
		t.Errorf("second Authorization = %q, want the refreshed access token", recorded[1].authorization)
	}
	if got := source.callCount(); got != 2 {
		t.Errorf("token source calls = %d, want one per request", got)
	}
}

// TestSubscriptionCommandCodeZDRHeader checks that a ZDR Command Code plan
// sends the zero data retention marker and that a plan without ZDR does not.
func TestSubscriptionCommandCodeZDRHeader(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name        string
		zdr         bool
		wantPresent bool
	}{
		{name: "ZDR", zdr: true, wantPresent: true},
		{name: "no ZDR", zdr: false, wantPresent: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			endpoint := newSubscriptionEndpoint(t, chatStreamFrames())
			catalog := NewSubscriptionCatalog()
			if err := catalog.Upsert(SubscriptionPlan{
				ID:      "command-code",
				Kind:    SubscriptionCommandCode,
				BaseURL: endpoint.server.URL,
				APIKey:  "cmd-key",
				ZDR:     testCase.zdr,
				Enabled: true,
				Models:  []ModelDescriptor{{ID: "command-code-1"}},
			}); err != nil {
				t.Fatalf("Upsert: %v", err)
			}

			client, _, err := catalog.ClientForModel("command-code-1", endpoint.server.Client())
			if err != nil {
				t.Fatalf("ClientForModel: %v", err)
			}
			request := StreamRequest{Model: "command-code-1", Messages: []Message{TextMessage(RoleUser, "hi")}}
			if got := textOf(streamEvents(t, client, request)); got != "hello" {
				t.Errorf("stream text = %q, want hello", got)
			}

			recorded := endpoint.recorded()
			if len(recorded) != 1 {
				t.Fatalf("recorded = %d requests, want 1", len(recorded))
			}
			if recorded[0].authorization != "Bearer cmd-key" {
				t.Errorf("Authorization = %q, want the plan credential", recorded[0].authorization)
			}
			got := recorded[0].headers.Get(CommandCodeZDRHeader)
			if testCase.wantPresent && got != "true" {
				t.Errorf("%s = %q, want true", CommandCodeZDRHeader, got)
			}
			if !testCase.wantPresent && got != "" {
				t.Errorf("%s = %q, want the header absent", CommandCodeZDRHeader, got)
			}
		})
	}
}

// TestSubscriptionOpenKodoProtocolSelection checks that an OpenKodo plan
// speaks the Responses API by default and honours a protocol override.
func TestSubscriptionOpenKodoProtocolSelection(t *testing.T) {
	t.Parallel()

	endpoint := newSubscriptionEndpoint(t, responseStreamFrames())
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "openkodo",
		Kind:    SubscriptionOpenKodo,
		BaseURL: endpoint.server.URL,
		APIKey:  "kodo-key",
		Enabled: true,
		Models:  []ModelDescriptor{{ID: "kodo-1"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	model, opts, err := catalog.ResolveModel("kodo-1")
	if err != nil {
		t.Fatalf("ResolveModel(kodo-1): %v", err)
	}
	if model.WireProtocol != ProviderOpenAIResponses || opts.Provider != ProviderOpenAIResponses {
		t.Fatalf("OpenKodo protocol = %q/%q, want %q", model.WireProtocol, opts.Provider, ProviderOpenAIResponses)
	}
	client, _, err := catalog.ClientForModel("kodo-1", endpoint.server.Client())
	if err != nil {
		t.Fatalf("ClientForModel(kodo-1): %v", err)
	}
	request := StreamRequest{Model: "kodo-1", Messages: []Message{TextMessage(RoleUser, "hi")}}
	if got := textOf(streamEvents(t, client, request)); got != "hello" {
		t.Errorf("stream text = %q, want hello", got)
	}
	recorded := endpoint.recorded()
	if len(recorded) != 1 || recorded[0].path != "/responses" {
		t.Fatalf("recorded = %+v, want one request on /responses", recorded)
	}

	// A plan that prefers chat completions says so, and the override is what
	// the client speaks.
	chatEndpoint := newSubscriptionEndpoint(t, chatStreamFrames())
	chatCatalog := NewSubscriptionCatalog()
	if err := chatCatalog.Upsert(SubscriptionPlan{
		ID:       "openkodo-chat",
		Kind:     SubscriptionOpenKodo,
		BaseURL:  chatEndpoint.server.URL,
		APIKey:   "kodo-key",
		Protocol: "openai",
		Enabled:  true,
		Models:   []ModelDescriptor{{ID: "kodo-1"}},
	}); err != nil {
		t.Fatalf("Upsert(openkodo-chat): %v", err)
	}
	chatPlan, _ := chatCatalog.Plan("openkodo-chat")
	if chatPlan.WireProtocol != ProviderOpenAI {
		t.Errorf("overridden WireProtocol = %q, want %q", chatPlan.WireProtocol, ProviderOpenAI)
	}
	chatClient, _, err := chatCatalog.ClientForModel("kodo-1", chatEndpoint.server.Client())
	if err != nil {
		t.Fatalf("ClientForModel(openkodo-chat): %v", err)
	}
	if got := textOf(streamEvents(t, chatClient, StreamRequest{Model: "kodo-1", Messages: []Message{TextMessage(RoleUser, "hi")}})); got != "hello" {
		t.Errorf("stream text = %q, want hello", got)
	}
	chatRecorded := chatEndpoint.recorded()
	if len(chatRecorded) != 1 || chatRecorded[0].path != "/chat/completions" {
		t.Fatalf("recorded = %+v, want one request on /chat/completions", chatRecorded)
	}

	// The Anthropic messages protocol is an override as well, and a wire
	// protocol set directly wins over the kind default.
	overrides := []struct {
		plan SubscriptionPlan
		want Provider
	}{
		{SubscriptionPlan{ID: "kodo-anthropic", Kind: SubscriptionOpenKodo, BaseURL: "https://api.openkodo.dev/v1", APIKey: "kodo-key", Protocol: "anthropic"}, ProviderAnthropic},
		{SubscriptionPlan{ID: "kodo-wire", Kind: SubscriptionOpenKodo, BaseURL: "https://api.openkodo.dev/v1", APIKey: "kodo-key", WireProtocol: ProviderOpenAI}, ProviderOpenAI},
	}
	for _, testCase := range overrides {
		overridden, err := testCase.plan.normalized()
		if err != nil {
			t.Fatalf("normalized(%q) = %v, want the override accepted", testCase.plan.ID, err)
		}
		if overridden.WireProtocol != testCase.want {
			t.Errorf("%q WireProtocol = %q, want %q", testCase.plan.ID, overridden.WireProtocol, testCase.want)
		}
	}
	requireInvalidSubscription(t, SubscriptionPlan{
		ID:       "kodo-bogus",
		Kind:     SubscriptionOpenKodo,
		APIKey:   "kodo-key",
		Protocol: "carrier-pigeon",
	}.Validate(), "unsupported wire protocol")
}

// TestSubscriptionPlanReasoningFieldPassthrough checks that the reasoning field
// hint of a plan reaches the client and changes which delta field is read.
func TestSubscriptionPlanReasoningFieldPassthrough(t *testing.T) {
	t.Parallel()

	endpoint := newSubscriptionEndpoint(t, []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"reasoning":"deliberating"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"content":"answer"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
		dataFrame("[DONE]"),
	})
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:             "gateway",
		Kind:           SubscriptionMagpie,
		BaseURL:        endpoint.server.URL,
		APIKey:         "gw-key",
		ReasoningField: "reasoning",
		Enabled:        true,
		Models:         []ModelDescriptor{{ID: "gw-model"}},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if _, opts, err := catalog.ResolveModel("gw-model"); err != nil {
		t.Fatalf("ResolveModel(gw-model): %v", err)
	} else if opts.ReasoningField != "reasoning" {
		t.Errorf("options ReasoningField = %q, want reasoning", opts.ReasoningField)
	}

	client, _, err := catalog.ClientForModel("gw-model", endpoint.server.Client())
	if err != nil {
		t.Fatalf("ClientForModel(gw-model): %v", err)
	}
	events := streamEvents(t, client, StreamRequest{Model: "gw-model", Messages: []Message{TextMessage(RoleUser, "think")}})
	if got := thinkingOf(events); got != "deliberating" {
		t.Errorf("thinking = %q, want the reasoning delta", got)
	}
	if got := textOf(events); got != "answer" {
		t.Errorf("text = %q, want the answer delta", got)
	}
}

// TestSubscriptionCatalogDiscoverModelsEnrichesVendorModels checks that the
// models a coding scheme endpoint lists are filled in from its vendor profile.
func TestSubscriptionCatalogDiscoverModelsEnrichesVendorModels(t *testing.T) {
	t.Parallel()

	fake := newModelListServer(t, "/v1/models", http.StatusOK, `{"data":[{"id":"deepseek-v4"},{"id":"kodo-custom"}]}`)
	catalog := NewSubscriptionCatalog()
	if err := catalog.Upsert(SubscriptionPlan{
		ID:      "openkodo",
		Kind:    SubscriptionOpenKodo,
		BaseURL: fake.server.URL,
		APIKey:  "kodo-key",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	discovered, err := catalog.DiscoverModels(context.Background(), "openkodo", fake.server.Client())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("discovered = %d models, want 2", len(discovered))
	}
	known := discovered[0]
	if known.ID != "deepseek-v4" {
		t.Fatalf("discovered[0] = %q, want deepseek-v4", known.ID)
	}
	if known.DisplayName != "DeepSeek V4" {
		t.Errorf("deepseek-v4 DisplayName = %q, want the vendor profile name", known.DisplayName)
	}
	if known.ContextWindow != 262144 || !known.SupportsThinking {
		t.Errorf("deepseek-v4 = %+v, want the vendor profile context window and thinking support", known)
	}
	if known.Kind != SubscriptionOpenKodo || known.WireProtocol != ProviderOpenAIResponses {
		t.Errorf("deepseek-v4 = %q/%q, want the OpenKodo plan on the Responses API", known.Kind, known.WireProtocol)
	}
	if known.AuthType != AuthTypeSubscription {
		t.Errorf("deepseek-v4 AuthType = %q, want %q", known.AuthType, AuthTypeSubscription)
	}
	unknown := discovered[1]
	if unknown.DisplayName != "Kodo Custom" {
		t.Errorf("kodo-custom DisplayName = %q, want the humanised name", unknown.DisplayName)
	}
	if unknown.WireProtocol != ProviderOpenAIResponses {
		t.Errorf("kodo-custom WireProtocol = %q, want %q", unknown.WireProtocol, ProviderOpenAIResponses)
	}
}
