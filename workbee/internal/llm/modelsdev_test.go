package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

// modelsDevV1Fixture mirrors the stable api.json layout: a provider object per
// key with an npm package, a base URL and a model map keyed by model ID.
const modelsDevV1Fixture = `{
  "openai": {
    "id": "openai",
    "name": "OpenAI",
    "env": ["OPENAI_API_KEY"],
    "npm": "@ai-sdk/openai",
    "api": "https://api.openai.com/v1",
    "doc": "https://platform.openai.com/docs",
    "models": {
      "gpt-5": {
        "id": "gpt-5",
        "name": "GPT-5",
        "reasoning": true,
        "tool_call": true,
        "cost": {"input": 1.25, "output": 10, "cache_read": 0.125, "cache_write": 0.5},
        "limit": {"context": 400000, "input": 272000, "output": 128000},
        "release_date": "2025-08-07",
        "family": "gpt-5"
      }
    }
  },
  "anthropic": {
    "id": "anthropic",
    "name": "Anthropic",
    "env": ["ANTHROPIC_API_KEY"],
    "npm": "@ai-sdk/anthropic",
    "api": "https://api.anthropic.com/v1/",
    "models": {
      "claude-sonnet-4-5": {
        "id": "claude-sonnet-4-5",
        "name": "Claude Sonnet 4.5",
        "tool_call": true,
        "cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75},
        "limit": {"context": 200000, "output": 64000}
      }
    }
  },
  "google": {
    "id": "google",
    "name": "Google",
    "env": ["GEMINI_API_KEY", "GEMINI_API_KEY", ""],
    "npm": "@ai-sdk/google",
    "api": "https://generativelanguage.googleapis.com/v1beta",
    "models": [
      {
        "id": "gemini-2.5-pro",
        "name": "Gemini 2.5 Pro",
        "reasoning": true,
        "tool_call": true,
        "cost": {"input": 1.25, "output": 10, "cache_read": 0.31},
        "limit": {"context": 1048576, "output": 65536}
      }
    ]
  }
}`

// modelsDevV2Fixture mirrors the experimental v2 layout: a per model api map,
// a recommended api, a compatibility block, nested capabilities and a text
// cost with a cache block.
const modelsDevV2Fixture = `{
  "openai-codex": {
    "id": "openai-codex",
    "name": "OpenAI Codex",
    "env": ["CODEX_ACCESS_TOKEN"],
    "api": "https://chatgpt.com/backend-api/codex",
    "models": {
      "gpt-5-codex": {
        "id": "gpt-5-codex",
        "name": "GPT-5 Codex",
        "api": {
          "responses": {"path": "/responses"},
          "chat-completions": {"path": "/chat/completions"}
        },
        "recommended_api": "responses",
        "compatibility": {"reasoning_field": "reasoning_content"},
        "capabilities": {"reasoning": true, "tool_call": true},
        "cost": {
          "text": {
            "input": {"price": 1.25, "cache": {"read": 0.125, "write": {"5m": 1.5, "1h": 2.5}}},
            "output": {"price": 10}
          }
        },
        "limit": {"context": 400000, "input": 272000, "output": 128000},
        "release_date": "2025-09-15",
        "family": "gpt-5"
      }
    }
  },
  "google-ai-plan": {
    "id": "google-ai-plan",
    "name": "Google AI Plan",
    "models": [
      {
        "id": "gemini-2.5-pro",
        "name": "Gemini 2.5 Pro",
        "api": {"interactions": {"path": "/interactions"}},
        "recommended_api": "interactions",
        "cost": {
          "text": {
            "input": {"price": 1.25, "cache": {"read": 0.31, "write": 1.5}},
            "output": {"price": 10}
          }
        },
        "limit": {"context": 1048576}
      }
    ]
  },
  "acme-v2": {
    "id": "acme-v2",
    "name": "Acme v2",
    "api": "https://api.acme.example/v1",
    "models": [
      {
        "id": "acme-native",
        "name": "Acme Native",
        "api": {
          "chat-completions": {"path": "/chat/completions"},
          "messages": {"path": "/messages"}
        },
        "capabilities": {"thinking": {"supported": true}, "tool_call": {"supported": true}},
        "cost": {"text": {"input": {"price": 2, "cache": {"read": 0.2, "write": 2.5}}, "output": {"price": 8}}},
        "limit": {"context": 128000, "output": 16000}
      },
      {
        "id": "acme-compat",
        "name": "Acme Compatible",
        "api": {
          "responses": {"path": "/responses"},
          "chat-completions": {"base_url": "https://api.acme.example/v2"}
        },
        "cost": {"text": {"input": {"price": 0.5}, "output": {"price": 1.5}}}
      }
    ]
  }
}`

// modelsDevTestServer is a catalog endpoint that records every request.
type modelsDevTestServer struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
	body     string
	etag     string
	status   int
}

// newModelsDevTestServer starts a catalog endpoint. An empty etag disables
// conditional responses; a non zero status fails every request with it.
func newModelsDevTestServer(t *testing.T, body, etag string, status int) *modelsDevTestServer {
	t.Helper()
	fake := &modelsDevTestServer{body: body, etag: etag, status: status}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.requests = append(fake.requests, r.Header.Get("If-None-Match"))
		fake.mu.Unlock()

		if fake.status != 0 {
			w.WriteHeader(fake.status)
			return
		}
		if fake.etag != "" && r.Header.Get("If-None-Match") == fake.etag {
			w.Header().Set("ETag", fake.etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if fake.etag != "" {
			w.Header().Set("ETag", fake.etag)
		}
		_, _ = io.WriteString(w, fake.body)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// requestCount reports how many requests the endpoint served.
func (f *modelsDevTestServer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// lastIfNoneMatch reports the If-None-Match header of the last request.
func (f *modelsDevTestServer) lastIfNoneMatch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return ""
	}
	return f.requests[len(f.requests)-1]
}

// setStatus changes the status every further request fails with.
func (f *modelsDevTestServer) setStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

// TestModelsDevParseV1 checks the stable document layout.
func TestModelsDevParseV1(t *testing.T) {
	catalog, err := ParseModelsDevCatalog([]byte(modelsDevV1Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}
	if got := catalog.SourceVersion(); got != catalogSourceV1 {
		t.Errorf("SourceVersion() = %q, want %q", got, catalogSourceV1)
	}
	if got := len(catalog.Providers()); got != 3 {
		t.Fatalf("Providers() has %d entries, want 3", got)
	}

	openai, ok := catalog.Provider("openai")
	if !ok {
		t.Fatal("Provider(openai) missing")
	}
	if openai.WireProtocol != catalogWireOpenAI {
		t.Errorf("openai.WireProtocol = %q, want %q", openai.WireProtocol, catalogWireOpenAI)
	}
	if openai.APIPath != catalogPathOpenAI {
		t.Errorf("openai.APIPath = %q, want %q", openai.APIPath, catalogPathOpenAI)
	}
	if openai.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("openai.BaseURL = %q", openai.BaseURL)
	}
	if openai.DocURL != "https://platform.openai.com/docs" {
		t.Errorf("openai.DocURL = %q", openai.DocURL)
	}
	if openai.AuthPolicy != CatalogAuthDirectKey || openai.AuthType != catalogAuthTypeAPIKey {
		t.Errorf("openai auth = %q/%q, want %q/%q", openai.AuthPolicy, openai.AuthType, CatalogAuthDirectKey, catalogAuthTypeAPIKey)
	}
	if openai.SourceVersion != catalogSourceV1 {
		t.Errorf("openai.SourceVersion = %q, want %q", openai.SourceVersion, catalogSourceV1)
	}
	if len(openai.Env) != 1 || openai.Env[0] != "OPENAI_API_KEY" {
		t.Errorf("openai.Env = %v, want [OPENAI_API_KEY]", openai.Env)
	}

	gpt5, ok := catalog.Model("openai", "gpt-5")
	if !ok {
		t.Fatal("Model(openai, gpt-5) missing")
	}
	wantCost := Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, CacheWritePerMTok: 0.5, OutputPerMTok: 10}
	if gpt5.Cost != wantCost {
		t.Errorf("gpt-5 cost = %+v, want %+v", gpt5.Cost, wantCost)
	}
	if gpt5.ContextWindow != 400000 || gpt5.MaxInputTokens != 272000 || gpt5.MaxOutputTokens != 128000 {
		t.Errorf("gpt-5 limits = %d/%d/%d", gpt5.ContextWindow, gpt5.MaxInputTokens, gpt5.MaxOutputTokens)
	}
	if !gpt5.SupportsThinking || !gpt5.SupportsTools {
		t.Errorf("gpt-5 capabilities = thinking:%t tools:%t", gpt5.SupportsThinking, gpt5.SupportsTools)
	}
	if gpt5.ProviderID != "openai" {
		t.Errorf("gpt-5.ProviderID = %q, want openai", gpt5.ProviderID)
	}
	if gpt5.BaseURL != openai.BaseURL || gpt5.WireProtocol != catalogWireOpenAI {
		t.Errorf("gpt-5 endpoint = %q/%q, want inherited %q/%q", gpt5.BaseURL, gpt5.WireProtocol, openai.BaseURL, catalogWireOpenAI)
	}
	if gpt5.ReleaseDate != "2025-08-07" || gpt5.Family != "gpt-5" {
		t.Errorf("gpt-5 metadata = %q/%q", gpt5.ReleaseDate, gpt5.Family)
	}

	anthropic, ok := catalog.Provider("anthropic")
	if !ok {
		t.Fatal("Provider(anthropic) missing")
	}
	if anthropic.WireProtocol != catalogWireAnthropic {
		t.Errorf("anthropic.WireProtocol = %q, want %q", anthropic.WireProtocol, catalogWireAnthropic)
	}
	if anthropic.BaseURL != "https://api.anthropic.com/v1" {
		t.Errorf("anthropic.BaseURL = %q, want the trailing slash trimmed", anthropic.BaseURL)
	}
	claude, ok := catalog.Model("anthropic", "claude-sonnet-4-5")
	if !ok {
		t.Fatal("Model(anthropic, claude-sonnet-4-5) missing")
	}
	if claude.APIPath != catalogPathAnthropic {
		t.Errorf("claude.APIPath = %q, want %q", claude.APIPath, catalogPathAnthropic)
	}
	if claude.SupportsThinking {
		t.Error("claude reported thinking support that the document does not declare")
	}
	if claude.Cost.CacheWritePerMTok != 3.75 {
		t.Errorf("claude cache write price = %v, want 3.75", claude.Cost.CacheWritePerMTok)
	}

	google, ok := catalog.Provider("google")
	if !ok {
		t.Fatal("Provider(google) missing")
	}
	if google.WireProtocol != catalogWireGemini {
		t.Errorf("google.WireProtocol = %q, want %q", google.WireProtocol, catalogWireGemini)
	}
	if len(google.Env) != 1 || google.Env[0] != "GEMINI_API_KEY" {
		t.Errorf("google.Env = %v, want the duplicates and blanks dropped", google.Env)
	}
	gemini, ok := catalog.Model("google", "gemini-2.5-pro")
	if !ok {
		t.Fatal("Model(google, gemini-2.5-pro) missing from the array shaped model list")
	}
	if gemini.WireProtocol != catalogWireGemini || gemini.APIPath != catalogPathGemini {
		t.Errorf("gemini endpoint = %q/%q", gemini.WireProtocol, gemini.APIPath)
	}
	if gemini.ContextWindow != 1048576 || gemini.MaxOutputTokens != 65536 {
		t.Errorf("gemini limits = %d/%d", gemini.ContextWindow, gemini.MaxOutputTokens)
	}
}

// TestModelsDevParseV2 checks the experimental document layout, including the
// cache write tiers, the opt-in subscription providers and the proprietary
// protocol that keeps a model off the direct path.
func TestModelsDevParseV2(t *testing.T) {
	catalog, err := ParseModelsDevCatalog([]byte(modelsDevV2Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}
	if got := catalog.SourceVersion(); got != catalogSourceV2 {
		t.Errorf("SourceVersion() = %q, want %q", got, catalogSourceV2)
	}

	codex, ok := catalog.Provider("openai-codex")
	if !ok {
		t.Fatal("Provider(openai-codex) missing")
	}
	if codex.AuthPolicy != CatalogAuthOAuthDirectAndACP || codex.AuthType != catalogAuthTypeSubscription {
		t.Errorf("openai-codex auth = %q/%q, want %q/%q", codex.AuthPolicy, codex.AuthType, CatalogAuthOAuthDirectAndACP, catalogAuthTypeSubscription)
	}
	if codex.SourceVersion != catalogSourceV2 {
		t.Errorf("openai-codex.SourceVersion = %q, want %q", codex.SourceVersion, catalogSourceV2)
	}

	codexModel, ok := catalog.Model("openai-codex", "gpt-5-codex")
	if !ok {
		t.Fatal("Model(openai-codex, gpt-5-codex) missing")
	}
	if codexModel.WireProtocol != catalogWireOpenAIResponses {
		t.Errorf("gpt-5-codex.WireProtocol = %q, want the recommended %q", codexModel.WireProtocol, catalogWireOpenAIResponses)
	}
	if codexModel.APIPath != catalogPathOpenAIResponses {
		t.Errorf("gpt-5-codex.APIPath = %q, want %q", codexModel.APIPath, catalogPathOpenAIResponses)
	}
	if codexModel.BaseURL != "https://chatgpt.com/backend-api/codex" {
		t.Errorf("gpt-5-codex.BaseURL = %q", codexModel.BaseURL)
	}
	if codexModel.ReasoningField != "reasoning_content" {
		t.Errorf("gpt-5-codex.ReasoningField = %q, want reasoning_content", codexModel.ReasoningField)
	}
	if !codexModel.SupportsThinking || !codexModel.SupportsTools {
		t.Errorf("gpt-5-codex capabilities = thinking:%t tools:%t", codexModel.SupportsThinking, codexModel.SupportsTools)
	}
	wantCodexCost := Pricing{InputPerMTok: 1.25, CacheReadPerMTok: 0.125, CacheWritePerMTok: 1.5, OutputPerMTok: 10}
	if codexModel.Cost != wantCodexCost {
		t.Errorf("gpt-5-codex cost = %+v, want %+v", codexModel.Cost, wantCodexCost)
	}

	plan, ok := catalog.Provider("google-ai-plan")
	if !ok {
		t.Fatal("Provider(google-ai-plan) missing")
	}
	if plan.AuthPolicy != CatalogAuthACPOnly || plan.AuthType != catalogAuthTypeSubscription {
		t.Errorf("google-ai-plan auth = %q/%q, want %q/%q", plan.AuthPolicy, plan.AuthType, CatalogAuthACPOnly, catalogAuthTypeSubscription)
	}
	planModel, ok := catalog.Model("google-ai-plan", "gemini-2.5-pro")
	if !ok {
		t.Fatal("Model(google-ai-plan, gemini-2.5-pro) missing")
	}
	if planModel.WireProtocol != "" || planModel.APIPath != "" {
		t.Errorf("interactions only model = %q/%q, want no direct wire", planModel.WireProtocol, planModel.APIPath)
	}
	if planModel.Cost.InputPerMTok != 1.25 || planModel.Cost.OutputPerMTok != 10 {
		t.Errorf("google-ai-plan cost = %+v", planModel.Cost)
	}
	if planModel.Cost.CacheWritePerMTok != 1.5 {
		t.Errorf("google-ai-plan cache write = %v, want 1.5", planModel.Cost.CacheWritePerMTok)
	}

	// Without a recommendation the native protocols win over the OpenAI
	// compatible ones, and the fallback stays compatible.
	native, ok := catalog.Model("acme-v2", "acme-native")
	if !ok {
		t.Fatal("Model(acme-v2, acme-native) missing")
	}
	if native.WireProtocol != catalogWireAnthropic || native.APIPath != "/messages" {
		t.Errorf("acme-native = %q/%q, want the native anthropic protocol", native.WireProtocol, native.APIPath)
	}
	if !native.SupportsThinking || !native.SupportsTools {
		t.Errorf("acme-native capabilities = thinking:%t tools:%t, want the object form honoured", native.SupportsThinking, native.SupportsTools)
	}
	if native.Cost.CacheWritePerMTok != 2.5 {
		t.Errorf("acme-native cache write = %v, want the numeric form 2.5", native.Cost.CacheWritePerMTok)
	}

	compat, ok := catalog.Model("acme-v2", "acme-compat")
	if !ok {
		t.Fatal("Model(acme-v2, acme-compat) missing")
	}
	if compat.WireProtocol != catalogWireOpenAI {
		t.Errorf("acme-compat.WireProtocol = %q, want %q", compat.WireProtocol, catalogWireOpenAI)
	}
	if compat.APIPath != catalogPathOpenAI {
		t.Errorf("acme-compat.APIPath = %q, want the default %q", compat.APIPath, catalogPathOpenAI)
	}
	if compat.BaseURL != "https://api.acme.example/v2" {
		t.Errorf("acme-compat.BaseURL = %q, want the per model base URL", compat.BaseURL)
	}
	if compat.Cost.CacheReadPerMTok != 0 || compat.Cost.CacheWritePerMTok != 0 {
		t.Errorf("acme-compat cache prices = %+v, want zero", compat.Cost)
	}
}

// TestModelsDevAuthPolicyClassification checks every classification rule.
func TestModelsDevAuthPolicyClassification(t *testing.T) {
	cases := []struct {
		id       string
		name     string
		policy   CatalogAuthPolicy
		authType string
	}{
		{"openai-codex", "OpenAI Codex", CatalogAuthOAuthDirectAndACP, catalogAuthTypeSubscription},
		{"openai-chatgpt", "OpenAI ChatGPT", CatalogAuthOAuthDirectAndACP, catalogAuthTypeSubscription},
		{"google-ai-plan", "Google AI Plan", CatalogAuthACPOnly, catalogAuthTypeSubscription},
		{"alibaba-coding-plan", "Alibaba Coding Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"kimi-code-plan-global", "Kimi Code Plan (Global)", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"minimax-coding-plan", "MiniMax Coding Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"zai-coding-plan", "Z.ai Coding Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"tencent-coding-plan", "Tencent Coding Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"volcengine-coding-plan", "Volcengine Coding Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"opencode-go", "OpenCode Go", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"github-copilot", "GitHub Copilot", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"step-plan", "Step Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"acme-token-plan", "Acme Token Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"opencode-code-plan", "OpenCode Code Plan", CatalogAuthDirectKey, catalogAuthTypeSubscription},
		{"openai", "OpenAI", CatalogAuthDirectKey, catalogAuthTypeAPIKey},
		{"anthropic", "Anthropic", CatalogAuthDirectKey, catalogAuthTypeAPIKey},
		{"google", "Google", CatalogAuthDirectKey, catalogAuthTypeAPIKey},
		{"deepseek", "DeepSeek", CatalogAuthDirectKey, catalogAuthTypeAPIKey},
		{"openrouter", "OpenRouter", CatalogAuthDirectKey, catalogAuthTypeAPIKey},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			policy, authType := classifyCatalogAuthPolicy(tc.id, tc.name)
			if policy != tc.policy || authType != tc.authType {
				t.Fatalf("classifyCatalogAuthPolicy(%q, %q) = %q/%q, want %q/%q",
					tc.id, tc.name, policy, authType, tc.policy, tc.authType)
			}
			catalog := NewModelsDevCatalog([]CatalogProvider{{ID: tc.id, Name: tc.name}})
			provider, ok := catalog.Provider(tc.id)
			if !ok {
				t.Fatalf("Provider(%q) missing", tc.id)
			}
			if provider.AuthPolicy != tc.policy || provider.AuthType != tc.authType {
				t.Errorf("catalog provider auth = %q/%q, want %q/%q",
					provider.AuthPolicy, provider.AuthType, tc.policy, tc.authType)
			}
		})
	}
}

// TestModelsDevCatalogQueries checks the read API, including the ordering and
// the defensive copies it hands out.
func TestModelsDevCatalogQueries(t *testing.T) {
	catalog, err := ParseModelsDevCatalog([]byte(modelsDevV1Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}

	providers := catalog.Providers()
	if len(providers) != 3 {
		t.Fatalf("Providers() = %d entries, want 3", len(providers))
	}
	wantOrder := []string{"anthropic", "google", "openai"}
	for i, want := range wantOrder {
		if providers[i].ID != want {
			t.Fatalf("Providers()[%d] = %q, want %q", i, providers[i].ID, want)
		}
	}

	// The lookup is case insensitive and the returned copy must not alias the
	// catalog state.
	if _, ok := catalog.Provider("OpenAI"); !ok {
		t.Error("Provider(OpenAI) missed the case insensitive lookup")
	}
	if _, ok := catalog.Provider("missing"); ok {
		t.Error("Provider(missing) reported a provider that does not exist")
	}
	openai := providers[len(providers)-1]
	openai.Env[0] = "MUTATED"
	openai.Models[0].Cost.InputPerMTok = 999
	reloaded, _ := catalog.Provider("openai")
	if reloaded.Env[0] != "OPENAI_API_KEY" {
		t.Errorf("Env was aliased: %q", reloaded.Env[0])
	}
	if reloaded.Models[0].Cost.InputPerMTok == 999 {
		t.Error("Models was aliased by the returned provider")
	}

	if _, ok := catalog.Model("openai", "GPT-5"); !ok {
		t.Error("Model(openai, GPT-5) missed the case insensitive lookup")
	}
	if _, ok := catalog.Model("openai", "claude-sonnet-4-5"); ok {
		t.Error("Model returned a model of another provider")
	}
	if _, ok := catalog.Model("missing", "gpt-5"); ok {
		t.Error("Model reported a model of a missing provider")
	}

	all := catalog.Search("")
	if len(all) != 3 {
		t.Fatalf("Search(empty) = %d models, want 3", len(all))
	}
	if all[0].ProviderID != "anthropic" || all[0].ID != "claude-sonnet-4-5" {
		t.Errorf("Search(empty)[0] = %s/%s, want anthropic/claude-sonnet-4-5", all[0].ProviderID, all[0].ID)
	}
	if all[2].ProviderID != "openai" || all[2].ID != "gpt-5" {
		t.Errorf("Search(empty)[2] = %s/%s, want openai/gpt-5", all[2].ProviderID, all[2].ID)
	}
	claude := catalog.Search("CLAUDE")
	if len(claude) != 1 || claude[0].ID != "claude-sonnet-4-5" {
		t.Errorf("Search(CLAUDE) = %+v, want the anthropic model", claude)
	}
	byProvider := catalog.Search("google")
	if len(byProvider) != 1 || byProvider[0].ProviderID != "google" {
		t.Errorf("Search(google) = %+v, want the google model", byProvider)
	}
	if matches := catalog.Search("nothing-matches-this"); len(matches) != 0 {
		t.Errorf("Search(unknown) = %d matches, want 0", len(matches))
	}

	if direct := catalog.FilterByAuthPolicy(CatalogAuthDirectKey); len(direct) != 3 {
		t.Errorf("FilterByAuthPolicy(direct_key) = %d providers, want 3", len(direct))
	}
	if filtered := catalog.FilterByAuthPolicy(CatalogAuthACPOnly); len(filtered) != 0 {
		t.Errorf("FilterByAuthPolicy(acp_only) = %d providers, want 0", len(filtered))
	}

	v2Catalog, err := ParseModelsDevCatalog([]byte(modelsDevV2Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog(v2): %v", err)
	}
	acpOnly := v2Catalog.FilterByAuthPolicy(CatalogAuthACPOnly)
	if len(acpOnly) != 1 || acpOnly[0].ID != "google-ai-plan" {
		t.Errorf("FilterByAuthPolicy(acp_only) = %+v, want google-ai-plan", acpOnly)
	}
	dual := v2Catalog.FilterByAuthPolicy(CatalogAuthOAuthDirectAndACP)
	if len(dual) != 1 || dual[0].ID != "openai-codex" {
		t.Errorf("FilterByAuthPolicy(oauth_direct_and_acp) = %+v, want openai-codex", dual)
	}

	// A nil catalog answers safely.
	var nilCatalog *ModelsDevCatalog
	if _, ok := nilCatalog.Provider("openai"); ok {
		t.Error("nil catalog reported a provider")
	}
	if got := nilCatalog.Providers(); got != nil {
		t.Errorf("nil catalog Providers() = %v, want nil", got)
	}
	if got := nilCatalog.Search("gpt"); got != nil {
		t.Errorf("nil catalog Search() = %v, want nil", got)
	}
	if got := nilCatalog.SourceVersion(); got != "" {
		t.Errorf("nil catalog SourceVersion() = %q, want empty", got)
	}
	if got := nilCatalog.FilterByAuthPolicy(CatalogAuthDirectKey); got != nil {
		t.Errorf("nil catalog FilterByAuthPolicy() = %v, want nil", got)
	}
}

// TestModelsDevCatalogConcurrentReads exercises the read API from several
// goroutines so the race detector can prove it is safe to share.
func TestModelsDevCatalogConcurrentReads(t *testing.T) {
	catalog, err := ParseModelsDevCatalog([]byte(modelsDevV2Fixture))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 50; iteration++ {
				_, _ = catalog.Provider("openai-codex")
				_, _ = catalog.Model("acme-v2", "acme-native")
				_ = catalog.Providers()
				_ = catalog.Search("acme")
				_ = catalog.FilterByAuthPolicy(CatalogAuthACPOnly)
				_ = catalog.SourceVersion()
			}
		}()
	}
	wg.Wait()
}

// TestModelsDevParseRejectsInvalidDocuments checks the parser failure modes.
func TestModelsDevParseRejectsInvalidDocuments(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty", "   "},
		{"not json", "<html>"},
		{"not an object", "[1, 2, 3]"},
		{"no providers", "{}"},
		{"no provider object", `{"openai": 1, "anthropic": "x"}`},
		{"provider without an id", `{"": {}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseModelsDevCatalog([]byte(tc.body)); !errors.Is(err, ErrInvalidModelsDevCatalog) {
				t.Fatalf("ParseModelsDevCatalog(%s) error = %v, want ErrInvalidModelsDevCatalog", tc.name, err)
			}
		})
	}

	// A provider without models is still a usable entry.
	minimal := `{"openai": {"id": "openai", "name": "OpenAI", "api": "https://api.openai.com/v1"}}`
	catalog, err := ParseModelsDevCatalog([]byte(minimal))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog(minimal): %v", err)
	}
	provider, ok := catalog.Provider("openai")
	if !ok {
		t.Fatal("Provider(openai) missing")
	}
	if len(provider.Models) != 0 {
		t.Errorf("provider has %d models, want none", len(provider.Models))
	}
	if provider.SourceVersion != catalogSourceV1 {
		t.Errorf("SourceVersion = %q, want %q", provider.SourceVersion, catalogSourceV1)
	}
}

// TestModelsDevLoaderFetchCachesAndRevalidates checks the ETag handshake, the
// atomic cache file and the 304 reuse.
func TestModelsDevLoaderFetchCachesAndRevalidates(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "catalog-v1", 0)
	cacheDir := t.TempDir()
	cachePath := filepath.Join(cacheDir, "models.dev.json")
	loader := &ModelsDevLoader{URL: fake.server.URL, CachePath: cachePath, Timeout: 10 * time.Second}

	catalog, err := loader.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, ok := catalog.Provider("openai"); !ok {
		t.Fatal("Fetch returned a catalog without openai")
	}
	if got := fake.requestCount(); got != 1 {
		t.Fatalf("request count = %d, want 1", got)
	}
	if got := fake.lastIfNoneMatch(); got != "" {
		t.Errorf("first request If-None-Match = %q, want empty", got)
	}

	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "models.dev.json" {
		t.Fatalf("cache directory holds %d entries, want only models.dev.json", len(entries))
	}
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var entry modelsDevCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("decode cache entry: %v", err)
	}
	if entry.ETag != "catalog-v1" {
		t.Errorf("cache ETag = %q, want catalog-v1", entry.ETag)
	}
	if entry.URL != fake.server.URL {
		t.Errorf("cache URL = %q, want %q", entry.URL, fake.server.URL)
	}
	if entry.FetchedAt.IsZero() {
		t.Error("cache entry has no fetch time")
	}

	revalidated, err := loader.Fetch(context.Background())
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if got := fake.requestCount(); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
	if got := fake.lastIfNoneMatch(); got != "catalog-v1" {
		t.Errorf("second request If-None-Match = %q, want catalog-v1", got)
	}
	if _, ok := revalidated.Provider("anthropic"); !ok {
		t.Fatal("the 304 response did not reuse the cached catalog")
	}
}

// TestModelsDevLoaderDiskCacheHitAndExpiry checks that a fresh cache skips the
// network and that an expired cache revalidates.
func TestModelsDevLoaderDiskCacheHitAndExpiry(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "", 0)
	cachePath := filepath.Join(t.TempDir(), "models.dev.json")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	loader := &ModelsDevLoader{
		URL:       fake.server.URL,
		CachePath: cachePath,
		CacheTTL:  time.Hour,
		Now:       func() time.Time { return now },
	}

	first, err := loader.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := first.Provider("google"); !ok {
		t.Fatal("Load returned a catalog without google")
	}
	if got := fake.requestCount(); got != 1 {
		t.Fatalf("request count = %d, want 1", got)
	}

	// A second load inside the TTL must not reach the network.
	now = now.Add(30 * time.Minute)
	cached, err := loader.Load(context.Background())
	if err != nil {
		t.Fatalf("Load from cache: %v", err)
	}
	if len(cached.Providers()) != 3 {
		t.Errorf("cached catalog has %d providers, want 3", len(cached.Providers()))
	}
	if got := fake.requestCount(); got != 1 {
		t.Fatalf("request count after cached load = %d, want 1", got)
	}

	// Past the TTL the loader revalidates.
	now = now.Add(2 * time.Hour)
	if _, err := loader.Load(context.Background()); err != nil {
		t.Fatalf("Load after expiry: %v", err)
	}
	if got := fake.requestCount(); got != 2 {
		t.Fatalf("request count after expiry = %d, want 2", got)
	}

	// A negative TTL always revalidates.
	alwaysRevalidate := &ModelsDevLoader{
		URL:       fake.server.URL,
		CachePath: cachePath,
		CacheTTL:  -1,
		Now:       func() time.Time { return now },
	}
	if _, err := alwaysRevalidate.Load(context.Background()); err != nil {
		t.Fatalf("Load with negative TTL: %v", err)
	}
	if got := fake.requestCount(); got != 3 {
		t.Fatalf("request count with negative TTL = %d, want 3", got)
	}
}

// TestModelsDevLoaderRejectsOversizedResponse checks the response size cap.
func TestModelsDevLoaderRejectsOversizedResponse(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "", 0)
	cachePath := filepath.Join(t.TempDir(), "models.dev.json")
	loader := &ModelsDevLoader{
		URL:       fake.server.URL,
		CachePath: cachePath,
		MaxBytes:  128,
		Timeout:   10 * time.Second,
	}

	if _, err := loader.Fetch(context.Background()); !errors.Is(err, ErrModelsDevResponseTooLarge) {
		t.Fatalf("Fetch error = %v, want ErrModelsDevResponseTooLarge", err)
	}
	if _, err := os.Stat(cachePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an oversized response wrote a cache file: %v", err)
	}

	// Load falls back to the seed and reports the download failure.
	catalog, err := loader.Load(context.Background())
	if !errors.Is(err, ErrModelsDevResponseTooLarge) {
		t.Fatalf("Load error = %v, want ErrModelsDevResponseTooLarge", err)
	}
	if catalog.SourceVersion() != catalogSourceSeed {
		t.Errorf("Load fallback source = %q, want %q", catalog.SourceVersion(), catalogSourceSeed)
	}
}

// TestModelsDevLoaderFallsBackOnFailure checks the fallback ladder: a stale but
// readable cache wins over the seed, and a corrupt cache falls back to the
// seed with an error.
func TestModelsDevLoaderFallsBackOnFailure(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "", 0)
	cachePath := filepath.Join(t.TempDir(), "models.dev.json")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	loader := &ModelsDevLoader{
		URL:       fake.server.URL,
		CachePath: cachePath,
		CacheTTL:  time.Minute,
		Now:       func() time.Time { return now },
	}

	if _, err := loader.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	// Expire the cache and fail the endpoint: the stale cache still wins.
	now = now.Add(24 * time.Hour)
	fake.setStatus(http.StatusInternalServerError)
	stale, err := loader.Load(context.Background())
	if !errors.Is(err, ErrModelsDevStatus) {
		t.Fatalf("Load error = %v, want ErrModelsDevStatus", err)
	}
	if stale.SourceVersion() != catalogSourceV1 {
		t.Errorf("stale fallback source = %q, want %q", stale.SourceVersion(), catalogSourceV1)
	}
	if _, ok := stale.Provider("openai"); !ok {
		t.Error("stale fallback lost the catalog providers")
	}

	// A corrupt cache cannot be read at all, so the seed takes over.
	if err := os.WriteFile(cachePath, []byte("{ this is not json"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	corrupt, err := loader.Load(context.Background())
	if err == nil {
		t.Fatal("Load succeeded despite a corrupt cache and a failing endpoint")
	}
	if corrupt.SourceVersion() != catalogSourceSeed {
		t.Errorf("corrupt fallback source = %q, want %q", corrupt.SourceVersion(), catalogSourceSeed)
	}
	if _, ok := corrupt.Provider("openai"); !ok {
		t.Error("seed fallback lost the openai provider")
	}
}

// TestModelsDevLoaderRecoversFromCorruptCache checks that a corrupt cache never
// blocks a healthy download.
func TestModelsDevLoaderRecoversFromCorruptCache(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "etag-1", 0)
	cachePath := filepath.Join(t.TempDir(), "models.dev.json")
	if err := os.WriteFile(cachePath, []byte("not a cache document"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	loader := &ModelsDevLoader{URL: fake.server.URL, CachePath: cachePath, Timeout: 10 * time.Second}

	catalog, err := loader.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, ok := catalog.Provider("deepseek"); ok {
		t.Error("catalog has an unexpected provider")
	}
	if _, ok := catalog.Provider("openai"); !ok {
		t.Fatal("Fetch did not recover from the corrupt cache")
	}
	if got := fake.lastIfNoneMatch(); got != "" {
		t.Errorf("request If-None-Match = %q, want empty for a corrupt cache", got)
	}
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var entry modelsDevCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("the corrupt cache was not replaced: %v", err)
	}
	if entry.ETag != "etag-1" {
		t.Errorf("replaced cache ETag = %q, want etag-1", entry.ETag)
	}
}

// TestModelsDevLoaderEndpointSelection checks the endpoint defaults and the
// injected seed.
func TestModelsDevLoaderEndpointSelection(t *testing.T) {
	if got := (&ModelsDevLoader{}).Endpoint(); got != ModelsDevV1URL {
		t.Errorf("zero loader Endpoint() = %q, want %q", got, ModelsDevV1URL)
	}
	if got := (&ModelsDevLoader{ExperimentalV2: true}).Endpoint(); got != ModelsDevV2URL {
		t.Errorf("v2 loader Endpoint() = %q, want %q", got, ModelsDevV2URL)
	}
	if got := (&ModelsDevLoader{URL: "https://mirror.example/api.json"}).Endpoint(); got != "https://mirror.example/api.json" {
		t.Errorf("explicit Endpoint() = %q", got)
	}
	for _, want := range []string{"include=openai-codex", "openai-chatgpt", "google-ai-plan"} {
		if !strings.Contains(ModelsDevV2URL, want) {
			t.Errorf("ModelsDevV2URL = %q, want it to opt in to %q", ModelsDevV2URL, want)
		}
	}

	var seeded bool
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "", http.StatusBadGateway)
	loader := &ModelsDevLoader{
		URL: fake.server.URL,
		Seed: func() *ModelsDevCatalog {
			seeded = true
			return NewModelsDevCatalog([]CatalogProvider{{ID: "seed-only", Name: "Seed Only"}})
		},
	}
	catalog, err := loader.Load(context.Background())
	if !errors.Is(err, ErrModelsDevStatus) {
		t.Fatalf("Load error = %v, want ErrModelsDevStatus", err)
	}
	if !seeded {
		t.Error("Load did not use the injected seed")
	}
	if _, ok := catalog.Provider("seed-only"); !ok {
		t.Error("Load returned a catalog without the injected seed provider")
	}
}

// TestModelsDevSeedCatalog checks the built-in fallback catalog.
func TestModelsDevSeedCatalog(t *testing.T) {
	seed := DefaultModelsDevSeed()
	if got := seed.SourceVersion(); got != catalogSourceSeed {
		t.Errorf("seed SourceVersion() = %q, want %q", got, catalogSourceSeed)
	}

	required := []string{
		"openai", "anthropic", "google", "deepseek", "openrouter",
		"openai-codex", "openai-chatgpt", "google-ai-plan",
		"github-copilot", "opencode-go", "commandcode",
		"alibaba-coding-plan", "kimi-code-plan-global", "minimax-coding-plan",
		"zai-coding-plan", "tencent-coding-plan", "volcengine-coding-plan",
	}
	for _, id := range required {
		provider, ok := seed.Provider(id)
		if !ok {
			t.Errorf("seed is missing provider %q", id)
			continue
		}
		if provider.Name == "" {
			t.Errorf("seed provider %q has no name", id)
		}
		if provider.SourceVersion != catalogSourceSeed {
			t.Errorf("seed provider %q SourceVersion = %q, want %q", id, provider.SourceVersion, catalogSourceSeed)
		}
		if provider.AuthType == "" {
			t.Errorf("seed provider %q has no auth type", id)
		}
		if provider.AuthPolicy == "" {
			t.Errorf("seed provider %q has no auth policy", id)
		}
		for _, model := range provider.Models {
			if model.ProviderID != id {
				t.Errorf("seed model %s/%s has ProviderID %q", id, model.ID, model.ProviderID)
			}
			if model.BaseURL == "" {
				t.Errorf("seed model %s/%s has no base URL", id, model.ID)
			}
		}
	}

	policies := map[string]CatalogAuthPolicy{
		"openai":         CatalogAuthDirectKey,
		"anthropic":      CatalogAuthDirectKey,
		"openai-codex":   CatalogAuthOAuthDirectAndACP,
		"openai-chatgpt": CatalogAuthOAuthDirectAndACP,
		"google-ai-plan": CatalogAuthACPOnly,
		"github-copilot": CatalogAuthDirectKey,
		"opencode-go":    CatalogAuthDirectKey,
	}
	for id, want := range policies {
		provider, ok := seed.Provider(id)
		if !ok {
			t.Fatalf("Provider(%q) missing", id)
		}
		if provider.AuthPolicy != want {
			t.Errorf("%s AuthPolicy = %q, want %q", id, provider.AuthPolicy, want)
		}
	}
	for _, id := range []string{"openai-codex", "openai-chatgpt", "google-ai-plan", "opencode-go", "commandcode"} {
		provider, _ := seed.Provider(id)
		if provider.AuthType != catalogAuthTypeSubscription {
			t.Errorf("%s AuthType = %q, want %q", id, provider.AuthType, catalogAuthTypeSubscription)
		}
	}
	if provider, _ := seed.Provider("openai"); provider.AuthType != catalogAuthTypeAPIKey {
		t.Errorf("openai AuthType = %q, want %q", provider.AuthType, catalogAuthTypeAPIKey)
	}

	// The ACP only plan must not expose a direct wire protocol anywhere.
	plan, _ := seed.Provider("google-ai-plan")
	if plan.WireProtocol != "" || plan.APIPath != "" {
		t.Errorf("google-ai-plan endpoint = %q/%q, want no direct wire", plan.WireProtocol, plan.APIPath)
	}
	for _, model := range plan.Models {
		if model.WireProtocol != "" {
			t.Errorf("google-ai-plan model %s carries wire protocol %q", model.ID, model.WireProtocol)
		}
	}

	// A seeded model keeps its endpoint, its protocol and its price.
	gpt5, ok := seed.Model("openai", "gpt-5")
	if !ok {
		t.Fatal("seed Model(openai, gpt-5) missing")
	}
	if gpt5.WireProtocol != catalogWireOpenAI || gpt5.APIPath != catalogPathOpenAI {
		t.Errorf("seed gpt-5 endpoint = %q/%q", gpt5.WireProtocol, gpt5.APIPath)
	}
	if gpt5.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("seed gpt-5 base URL = %q", gpt5.BaseURL)
	}
	if gpt5.Cost.InputPerMTok != 1.25 || gpt5.Cost.OutputPerMTok != 10 {
		t.Errorf("seed gpt-5 cost = %+v", gpt5.Cost)
	}
	if price, ok := CatalogPricingFor(seed, "anthropic", "claude-sonnet-4-5"); !ok || price.CacheWritePerMTok != 3.75 {
		t.Errorf("seed anthropic price = %+v (ok=%t), want the cache write rate", price, ok)
	}
}

// mustParseModelsDevCatalog parses body or fails the test.
func mustParseModelsDevCatalog(t *testing.T, body string) *ModelsDevCatalog {
	t.Helper()
	catalog, err := ParseModelsDevCatalog([]byte(body))
	if err != nil {
		t.Fatalf("ParseModelsDevCatalog: %v", err)
	}
	return catalog
}

// modelsDevV2CompatibilityFixture mirrors the live v2 layout, where the
// compatibility block sits inside each api object instead of on the model.
const modelsDevV2CompatibilityFixture = `{
  "groq": {
    "id": "groq",
    "name": "Groq",
    "api": "https://api.groq.example/v1",
    "models": {
      "llama-4-scout": {
        "id": "llama-4-scout",
        "name": "Llama 4 Scout",
        "api": {
          "chat-completions": {
            "path": "/chat/completions",
            "compatibility": {"reasoning_field": "reasoning", "supports_store": false}
          }
        },
        "cost": {"text": {"input": {"price": 0.11}, "output": {"price": 0.34}}}
      },
      "llama-4-maverick": {
        "id": "llama-4-maverick",
        "name": "Llama 4 Maverick",
        "reasoning_field": "reasoning_content",
        "api": {
          "chat-completions": {
            "path": "/chat/completions",
            "compatibility": {"reasoning_field": "reasoning"}
          }
        },
        "cost": {"text": {"input": {"price": 0.27}, "output": {"price": 0.85}}}
      },
      "llama-4-guard": {
        "id": "llama-4-guard",
        "name": "Llama 4 Guard",
        "api": {
          "chat-completions": {
            "path": "/chat/completions",
            "compatibility": {"reasoning_field": "reasoning"}
          },
          "responses": {"path": "/responses"}
        },
        "recommended_api": "responses",
        "cost": {"text": {"input": {"price": 0.5}, "output": {"price": 1.5}}}
      }
    }
  }
}`

// TestModelsDevParseV2APICompatibilityReasoningField checks that a model with
// no reasoning field of its own inherits the one its selected api documents,
// while a model level field and a different selected api still win.
func TestModelsDevParseV2APICompatibilityReasoningField(t *testing.T) {
	catalog := mustParseModelsDevCatalog(t, modelsDevV2CompatibilityFixture)
	provider, ok := catalog.Provider("groq")
	if !ok {
		t.Fatal("catalog is missing the groq provider")
	}
	want := map[string]string{
		"llama-4-scout":    "reasoning",
		"llama-4-maverick": "reasoning_content",
		"llama-4-guard":    "",
	}
	if len(provider.Models) != len(want) {
		t.Fatalf("provider has %d models, want %d", len(provider.Models), len(want))
	}
	for _, model := range provider.Models {
		expected, listed := want[model.ID]
		if !listed {
			t.Fatalf("unexpected model %q", model.ID)
		}
		if model.ReasoningField != expected {
			t.Errorf("%s ReasoningField = %q, want %q", model.ID, model.ReasoningField, expected)
		}
		if model.WireProtocol == "" {
			t.Errorf("%s has no wire protocol", model.ID)
		}
	}
}

// TestModelsDevLoaderNotModifiedRefreshesFetchTime checks that an endpoint
// confirming the cached document with 304 counts as a refresh, so the cached
// entry stops looking stale and later loads stay inside the TTL.
func TestModelsDevLoaderNotModifiedRefreshesFetchTime(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, `"catalog-v1"`, 0)
	cachePath := filepath.Join(t.TempDir(), "models.dev.json")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	loader := &ModelsDevLoader{
		URL:       fake.server.URL,
		CachePath: cachePath,
		CacheTTL:  time.Hour,
		Now:       func() time.Time { return now },
	}

	if _, err := loader.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	stored, err := loader.readCache()
	if err != nil {
		t.Fatalf("readCache after Load: %v", err)
	}
	if !stored.FetchedAt.Equal(now) {
		t.Fatalf("cached FetchedAt = %s, want %s", stored.FetchedAt, now)
	}

	// Past the TTL the loader revalidates and the endpoint answers 304.
	now = now.Add(2 * time.Hour)
	revalidated, err := loader.Load(context.Background())
	if err != nil {
		t.Fatalf("Load after expiry: %v", err)
	}
	if got := fake.requestCount(); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
	if _, ok := revalidated.Provider("openai"); !ok {
		t.Fatal("revalidated catalog is missing openai")
	}
	stored, err = loader.readCache()
	if err != nil {
		t.Fatalf("readCache after 304: %v", err)
	}
	if !stored.FetchedAt.Equal(now) {
		t.Errorf("cached FetchedAt after 304 = %s, want %s", stored.FetchedAt, now)
	}

	// The refreshed timestamp keeps the next load inside the TTL.
	if _, err := loader.Load(context.Background()); err != nil {
		t.Fatalf("Load after refresh: %v", err)
	}
	if got := fake.requestCount(); got != 2 {
		t.Errorf("request count after refresh = %d, want 2", got)
	}
}

// countingRoundTripper answers every request with a canned response whose body
// counts how many bytes were read from it.
type countingRoundTripper struct {
	mu       sync.Mutex
	status   int
	body     *countingBody
	requests int
}

func (rt *countingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.requests++
	return &http.Response{
		StatusCode: rt.status,
		Header:     http.Header{},
		Body:       rt.body,
	}, nil
}

// countingBody serves a byte stream of a fixed size and records how much of it
// was read.
type countingBody struct {
	mu        sync.Mutex
	remaining int
	read      int
	closed    bool
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	size := len(p)
	if size > b.remaining {
		size = b.remaining
	}
	for index := 0; index < size; index++ {
		p[index] = 'x'
	}
	b.remaining -= size
	b.read += size
	return size, nil
}

func (b *countingBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

func (b *countingBody) readBytes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.read
}

func (b *countingBody) wasClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// TestModelsDevLoaderBoundsDrainedBody checks that a response the loader
// refuses to use is drained through a small cap, so a server that streams an
// endless body cannot keep the loader reading.
func TestModelsDevLoaderBoundsDrainedBody(t *testing.T) {
	body := &countingBody{remaining: 4 << 20}
	client := &http.Client{Transport: &countingRoundTripper{status: http.StatusInternalServerError, body: body}}
	loader := &ModelsDevLoader{
		URL:        "https://models.dev.example/api.json",
		CachePath:  filepath.Join(t.TempDir(), "models.dev.json"),
		HTTPClient: client,
	}

	if _, err := loader.Fetch(context.Background()); !errors.Is(err, ErrModelsDevStatus) {
		t.Fatalf("Fetch error = %v, want %v", err, ErrModelsDevStatus)
	}
	if read := body.readBytes(); read > modelsDevBodyDrainBytes {
		t.Errorf("drained %d bytes, want at most %d", read, modelsDevBodyDrainBytes)
	}
	if read := body.readBytes(); read == 0 {
		t.Error("response body was not drained at all")
	}
	if !body.wasClosed() {
		t.Error("response body was not closed")
	}
}

// TestModelsDevCachePathInUsesTheGivenCacheDirectory checks that a caller owned
// cache directory, such as the cache directory WorkBee derives from its data
// root, receives the catalog, and that an empty directory keeps the per user
// default.
func TestModelsDevCachePathInUsesTheGivenCacheDirectory(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	if got, want := ModelsDevCachePathIn(cacheDir), filepath.Join(cacheDir, "models.dev.json"); got != want {
		t.Fatalf("ModelsDevCachePathIn(%q) = %q, want %q", cacheDir, got, want)
	}
	if got, want := ModelsDevCachePathIn("   "), DefaultModelsDevCachePath(); got != want {
		t.Fatalf("ModelsDevCachePathIn(blank) = %q, want the default %q", got, want)
	}
}

// TestModelsDevLoaderWritesBelowTheDataRootCacheDirectory checks that a loader
// configured from one data root writes its catalog to <data>/cache and leaves
// the rest of the data root untouched.
func TestModelsDevLoaderWritesBelowTheDataRootCacheDirectory(t *testing.T) {
	fake := newModelsDevTestServer(t, modelsDevV1Fixture, "catalog-v1", 0)
	dataRoot := t.TempDir()
	layout, err := dataroot.Resolve(dataRoot)
	if err != nil {
		t.Fatalf("dataroot.Resolve: %v", err)
	}
	cachePath := ModelsDevCachePathIn(layout.CacheDir())
	if want := filepath.Join(dataRoot, "cache", "models.dev.json"); cachePath != want {
		t.Fatalf("cache path = %q, want %q", cachePath, want)
	}

	loader := &ModelsDevLoader{URL: fake.server.URL, CachePath: cachePath, Timeout: 10 * time.Second}
	if _, err := loader.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	entries, err := os.ReadDir(layout.CacheDir())
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", layout.CacheDir(), err)
	}
	if len(entries) != 1 || entries[0].Name() != "models.dev.json" {
		t.Fatalf("cache directory holds %d entries, want only models.dev.json", len(entries))
	}
	top, err := os.ReadDir(dataRoot)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dataRoot, err)
	}
	if len(top) != 1 || top[0].Name() != "cache" {
		t.Fatalf("data root holds %d entries, want only the cache directory", len(top))
	}
}
