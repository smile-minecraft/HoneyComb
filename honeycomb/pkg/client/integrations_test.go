package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestClientIntegrationMethods pins the method names and payloads the client
// sends for the catalog and plugin methods, and the results it decodes.
func TestClientIntegrationMethods(t *testing.T) {
	server, seen := stubMethods(t, map[string]string{
		MethodSubscriptionsCatalog:   `{"source":"models.dev","providers":[{"id":"openai-codex","name":"OpenAI Codex","kind":"openai-codex","baseUrl":"https://chatgpt.com/backend-api/codex","wireProtocol":"openai-responses","authType":"subscription","authPolicy":"oauth_direct_and_acp","protocols":["openai-responses"],"models":[{"id":"gpt-5-codex","displayName":"GPT-5 Codex","contextWindow":400000,"supportsThinking":true}]}]}`,
		MethodPluginsMagpieStatus:    `{"planId":"magpie-local","endpoint":"https://magpie.example","reachable":true,"state":"online","gatewayName":"magpie","version":"0.9.1","gatewayState":"ok","keyHeld":false,"modelCount":3,"groupCount":1,"quotaCount":2}`,
		MethodPluginsMagpieQuotas:    `{"planId":"magpie-local","endpoint":"https://magpie.example","reachable":true,"state":"online","kept":true,"asOf":"2026-03-01T12:00:00Z","quotas":[{"provider":"openai","name":"ChatGPT Pro","plan":"pro","windows":[{"window":"5h","remaining":250,"limit":1000,"resetsAt":"2026-03-01T15:00:00Z"}]}]}`,
		MethodPluginsCCSwitchInspect: `{"pluginId":"ccswitch","title":"CC Switch","generatedAt":"2026-03-01T12:00:00Z","configDir":"/tmp/cc-switch","totalProviders":2,"importableCount":1,"oauthDirectAndAcpCount":0,"acpOnlyCount":1,"failoverQueueCount":0,"candidates":[{"id":"claude-claude-official","providerId":"claude-official","appType":"claude","name":"Claude Official","policy":"acp_only","importable":false,"maskedKey":"sk-ant-****"}]}`,
		MethodPluginsCCSwitchImport:  `{"includeSecrets":false,"counts":{"importable":1,"imported":0,"skipped":1,"needsSecret":1,"oauthDirectAndAcp":0,"acpOnly":1},"providers":[{"id":"claude-claude-gateway","providerId":"claude-gateway","appType":"claude","name":"Anthropic Gateway","policy":"direct_key","baseUrl":"https://gateway.example.com/api","maskedKey":"sk-ant-****","needsSecret":true}],"skipped":[{"id":"claude-claude-official","providerId":"claude-official","appType":"claude","name":"Claude Official","policy":"acp_only","reason":"acp_only"}]}`,
	})
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	providers, err := api.SubscriptionCatalog(ctx, SubscriptionCatalogParams{Query: "codex", AuthPolicy: "oauth_direct_and_acp"})
	if err != nil {
		t.Fatalf("SubscriptionCatalog() error = %v", err)
	}
	if len(providers) != 1 || providers[0].ID != "openai-codex" || providers[0].AuthPolicy != SubscriptionAuthPolicyOAuthDirectACP {
		t.Fatalf("providers = %+v, want the codex catalog entry", providers)
	}
	if !strings.Contains(string(seen[MethodSubscriptionsCatalog]), `"query":"codex"`) ||
		!strings.Contains(string(seen[MethodSubscriptionsCatalog]), `"authPolicy":"oauth_direct_and_acp"`) {
		t.Errorf("catalog params = %s, want the query and authPolicy filters", seen[MethodSubscriptionsCatalog])
	}

	status, err := api.MagpieStatus(ctx, MagpieStatusParams{PlanID: "magpie-local"})
	if err != nil {
		t.Fatalf("MagpieStatus() error = %v", err)
	}
	if !status.Reachable || status.ModelCount != 3 || status.GroupCount != 1 || status.QuotaCount != 2 {
		t.Errorf("status = %+v, want reachable 3 models 1 group 2 quotas", status)
	}
	if !strings.Contains(string(seen[MethodPluginsMagpieStatus]), `"planId":"magpie-local"`) {
		t.Errorf("magpie status params = %s, want the plan id", seen[MethodPluginsMagpieStatus])
	}

	quotas, err := api.MagpieQuotas(ctx, MagpieStatusParams{})
	if err != nil {
		t.Fatalf("MagpieQuotas() error = %v", err)
	}
	if !quotas.Kept || len(quotas.Quotas) != 1 || quotas.Quotas[0].Provider != "openai" {
		t.Errorf("quotas = %+v, want one kept openai quota", quotas)
	}
	if len(quotas.Quotas[0].Windows) != 1 || quotas.Quotas[0].Windows[0].Window != "5h" {
		t.Errorf("quota windows = %+v, want the 5h window", quotas.Quotas[0].Windows)
	}

	snapshot, err := api.CCSwitchInspect(ctx, CCSwitchInspectParams{ConfigDir: "/tmp/cc-switch"})
	if err != nil {
		t.Fatalf("CCSwitchInspect() error = %v", err)
	}
	if snapshot.TotalProviders != 2 || snapshot.ACPOnlyCount != 1 || len(snapshot.Candidates) != 1 {
		t.Errorf("snapshot = %+v, want two providers and one acp_only candidate", snapshot)
	}
	if !strings.Contains(string(seen[MethodPluginsCCSwitchInspect]), `"configDir":"/tmp/cc-switch"`) {
		t.Errorf("inspect params = %s, want the injected folder", seen[MethodPluginsCCSwitchInspect])
	}

	imported, err := api.CCSwitchImport(ctx, CCSwitchImportParams{ConfigDir: "/tmp/cc-switch"})
	if err != nil {
		t.Fatalf("CCSwitchImport() error = %v", err)
	}
	if imported.IncludeSecrets || imported.Counts.Imported != 0 || len(imported.Providers) != 1 || len(imported.Skipped) != 1 {
		t.Errorf("import = %+v, want a secret-free preview", imported)
	}
	var params map[string]any
	if err := json.Unmarshal(seen[MethodPluginsCCSwitchImport], &params); err != nil {
		t.Fatalf("decode import params error = %v", err)
	}
	if truthy, ok := params["includeSecrets"].(bool); ok && truthy {
		t.Errorf("import params = %s, want includeSecrets absent or false", seen[MethodPluginsCCSwitchImport])
	}

	if _, err := api.CCSwitchInspect(ctx, CCSwitchInspectParams{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("CCSwitchInspect() without a folder error = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.CCSwitchImport(ctx, CCSwitchImportParams{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("CCSwitchImport() without a folder error = %v, want ErrInvalidConfig", err)
	}
}
