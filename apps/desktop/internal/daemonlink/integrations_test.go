package daemonlink_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestIntegrationClientMethods pins the catalog and plugin client wrappers: the
// method names, the payloads sent and the results decoded.
func TestIntegrationClientMethods(t *testing.T) {
	seen := map[string]map[string]any{}
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		params := map[string]any{}
		if len(rpc.Params) > 0 {
			_ = json.Unmarshal(rpc.Params, &params)
		}
		seen[rpc.Method] = params
		switch rpc.Method {
		case daemonlink.MethodSubscriptionsCatalog:
			return map[string]any{
				"source": "models.dev",
				"providers": []any{map[string]any{
					"id": "openai-codex", "name": "OpenAI Codex", "kind": "openai-codex",
					"baseUrl": "https://chatgpt.com/backend-api/codex", "wireProtocol": "openai-responses",
					"authType": "subscription", "authPolicy": "oauth_direct_and_acp",
					"protocols": []string{"openai-responses"},
					"models":    []any{map[string]any{"id": "gpt-5-codex", "displayName": "GPT-5 Codex", "contextWindow": 400000}},
				}},
			}
		case daemonlink.MethodPluginsMagpieStatus:
			return map[string]any{
				"planId": "magpie-local", "endpoint": "https://magpie.example", "reachable": true,
				"state": "online", "gatewayName": "magpie", "version": "0.9.1", "gatewayState": "ok",
				"keyHeld": false, "modelCount": 3, "groupCount": 1, "quotaCount": 2,
			}
		case daemonlink.MethodPluginsMagpieQuotas:
			return map[string]any{
				"planId": "magpie-local", "endpoint": "https://magpie.example", "reachable": true,
				"state": "online", "kept": true, "asOf": "2026-03-01T12:00:00Z",
				"quotas": []any{map[string]any{
					"provider": "openai", "name": "ChatGPT Pro", "plan": "pro",
					"windows": []any{map[string]any{"window": "5h", "remaining": 250, "limit": 1000}},
				}},
			}
		case daemonlink.MethodPluginsCCSwitchInspect:
			return map[string]any{
				"pluginId": "ccswitch", "configDir": "/tmp/cc-switch", "totalProviders": 2,
				"importableCount": 1, "acpOnlyCount": 1, "oauthDirectAndAcpCount": 0,
				"candidates": []any{map[string]any{
					"id": "claude-claude-official", "providerId": "claude-official", "appType": "claude",
					"name": "Claude Official", "policy": "acp_only", "importable": false,
				}},
			}
		case daemonlink.MethodPluginsCCSwitchImport:
			return map[string]any{
				"includeSecrets": false,
				"counts":         map[string]any{"importable": 1, "imported": 0, "skipped": 1, "needsSecret": 1},
				"providers": []any{map[string]any{
					"id": "claude-claude-gateway", "providerId": "claude-gateway", "appType": "claude",
					"name": "Anthropic Gateway", "policy": "direct_key", "maskedKey": "sk-ant-****",
				}},
				"skipped": []any{map[string]any{
					"id": "claude-claude-official", "providerId": "claude-official", "policy": "acp_only",
				}},
			}
		default:
			return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
		}
	})
	ctx := daemontestContext(t)

	providers, err := link.SubscriptionsCatalog(ctx, "codex", "oauth_direct_and_acp")
	if err != nil {
		t.Fatalf("SubscriptionsCatalog() error = %v", err)
	}
	if len(providers) != 1 || providers[0].ID != "openai-codex" || providers[0].AuthPolicy != daemonlink.AuthPolicyOAuthDirectACP {
		t.Fatalf("catalog = %+v, want the codex provider", providers)
	}
	if seen[daemonlink.MethodSubscriptionsCatalog]["query"] != "codex" ||
		seen[daemonlink.MethodSubscriptionsCatalog]["authPolicy"] != "oauth_direct_and_acp" {
		t.Errorf("catalog params = %v, want the query and authPolicy filters", seen[daemonlink.MethodSubscriptionsCatalog])
	}

	status, err := link.MagpieStatus(ctx, "magpie-local")
	if err != nil {
		t.Fatalf("MagpieStatus() error = %v", err)
	}
	if !status.Reachable || status.ModelCount != 3 || status.GroupCount != 1 || status.QuotaCount != 2 {
		t.Errorf("status = %+v, want reachable 3 models 1 group 2 quotas", status)
	}
	if seen[daemonlink.MethodPluginsMagpieStatus]["planId"] != "magpie-local" {
		t.Errorf("magpie status params = %v, want the plan id", seen[daemonlink.MethodPluginsMagpieStatus])
	}

	quotas, err := link.MagpieQuotas(ctx, "")
	if err != nil {
		t.Fatalf("MagpieQuotas() error = %v", err)
	}
	if !quotas.Kept || len(quotas.Quotas) != 1 || quotas.Quotas[0].Provider != "openai" {
		t.Errorf("quotas = %+v, want one kept openai quota", quotas)
	}
	if len(quotas.Quotas[0].Windows) != 1 || quotas.Quotas[0].Windows[0].Window != "5h" {
		t.Errorf("quota windows = %+v, want the 5h window", quotas.Quotas[0].Windows)
	}
	if _, present := seen[daemonlink.MethodPluginsMagpieQuotas]["planId"]; present {
		t.Errorf("magpie quotas params = %v, want no plan filter", seen[daemonlink.MethodPluginsMagpieQuotas])
	}

	snapshot, err := link.CCSwitchInspect(ctx, "/tmp/cc-switch", "", "")
	if err != nil {
		t.Fatalf("CCSwitchInspect() error = %v", err)
	}
	if snapshot.TotalProviders != 2 || snapshot.ACPOnlyCount != 1 || len(snapshot.Candidates) != 1 {
		t.Errorf("snapshot = %+v, want two providers and one acp_only candidate", snapshot)
	}
	if seen[daemonlink.MethodPluginsCCSwitchInspect]["configDir"] != "/tmp/cc-switch" {
		t.Errorf("inspect params = %v, want the injected folder", seen[daemonlink.MethodPluginsCCSwitchInspect])
	}

	imported, err := link.CCSwitchImport(ctx, daemonlink.CCSwitchImportRequest{ConfigDir: "/tmp/cc-switch"})
	if err != nil {
		t.Fatalf("CCSwitchImport() error = %v", err)
	}
	if imported.IncludeSecrets || imported.Counts.Imported != 0 || len(imported.Providers) != 1 || len(imported.Skipped) != 1 {
		t.Errorf("import = %+v, want a secret-free preview", imported)
	}
	if truthy, ok := seen[daemonlink.MethodPluginsCCSwitchImport]["includeSecrets"].(bool); ok && truthy {
		t.Errorf("import params = %v, want includeSecrets false by default", seen[daemonlink.MethodPluginsCCSwitchImport])
	}
}

// TestResolvedAuthPolicyAndProtocolDecoding covers the plan helpers: the stored
// policy wins, the kind derives one otherwise, and the Protocol alias reads.
func TestResolvedAuthPolicyAndProtocolDecoding(t *testing.T) {
	cases := []struct {
		name string
		plan daemonlink.SubscriptionPlan
		want string
	}{
		{"stored acp_only", daemonlink.SubscriptionPlan{AuthPolicy: daemonlink.AuthPolicyACPOnly}, daemonlink.AuthPolicyACPOnly},
		{"codex kind", daemonlink.SubscriptionPlan{Kind: "openai-codex"}, daemonlink.AuthPolicyOAuthDirectACP},
		{"chatgpt kind", daemonlink.SubscriptionPlan{Kind: "openai-chatgpt"}, daemonlink.AuthPolicyOAuthDirectACP},
		{"google ai plan kind", daemonlink.SubscriptionPlan{Kind: "google-ai-plan"}, daemonlink.AuthPolicyACPOnly},
		{"legacy openai", daemonlink.SubscriptionPlan{Kind: "openai"}, daemonlink.AuthPolicyDirectKey},
		{"invalid stored policy", daemonlink.SubscriptionPlan{Kind: "openai-codex", AuthPolicy: "bogus"}, daemonlink.AuthPolicyOAuthDirectACP},
	}
	for _, tc := range cases {
		if got := tc.plan.ResolvedAuthPolicy(); got != tc.want {
			t.Errorf("%s: ResolvedAuthPolicy() = %q, want %q", tc.name, got, tc.want)
		}
	}
	if !(daemonlink.SubscriptionPlan{Kind: "google-ai-plan"}).IsACPOnly() {
		t.Error("google-ai-plan IsACPOnly() = false, want true")
	}
	if (daemonlink.SubscriptionPlan{Kind: "openai"}).IsACPOnly() {
		t.Error("openai IsACPOnly() = true, want false")
	}
	if got := (daemonlink.SubscriptionPlan{WireProtocol: "openai"}).ResolvedProtocol(); got != "openai" {
		t.Errorf("ResolvedProtocol() = %q, want openai", got)
	}
	if got := (daemonlink.SubscriptionPlan{Protocol: "anthropic"}).ResolvedProtocol(); got != "anthropic" {
		t.Errorf("ResolvedProtocol() alias = %q, want anthropic", got)
	}

	var decoded daemonlink.SubscriptionPlan
	raw := `{"id":"codex-plan","kind":"openai-codex","authPolicy":"oauth_direct_and_acp","zdr":true,"protocol":"openai-responses","wireProtocol":"openai-responses"}`
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode plan error = %v", err)
	}
	if decoded.AuthPolicy != daemonlink.AuthPolicyOAuthDirectACP || !decoded.ZDR || decoded.Protocol != "openai-responses" {
		t.Errorf("decoded plan = %+v, want authPolicy, zdr and protocol", decoded)
	}
	if !strings.EqualFold(decoded.ResolvedAuthPolicy(), daemonlink.AuthPolicyOAuthDirectACP) {
		t.Errorf("decoded ResolvedAuthPolicy() = %q", decoded.ResolvedAuthPolicy())
	}
}
