package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestSubscriptionCatalogListsModelsDevProviders pins subscriptions.catalog: it
// answers the Models.dev seed with policies, filters by query and auth policy
// and rejects an unknown policy.
func TestSubscriptionCatalogListsModelsDevProviders(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)

	providers, err := started.client.SubscriptionCatalog(ctx, client.SubscriptionCatalogParams{})
	if err != nil {
		t.Fatalf("subscriptions.catalog error = %v", err)
	}
	if len(providers) < 15 {
		t.Fatalf("catalog providers = %d, want the Models.dev seed", len(providers))
	}
	byID := map[string]client.CatalogProviderInfo{}
	for _, provider := range providers {
		byID[provider.ID] = provider
	}
	if got := byID["openai-codex"].AuthPolicy; got != client.SubscriptionAuthPolicyOAuthDirectACP {
		t.Errorf("openai-codex authPolicy = %q, want %q", got, client.SubscriptionAuthPolicyOAuthDirectACP)
	}
	if got := byID["openai-codex"].WireProtocol; got != "openai-responses" {
		t.Errorf("openai-codex wireProtocol = %q, want openai-responses", got)
	}
	if got := byID["google-ai-plan"].AuthPolicy; got != client.SubscriptionAuthPolicyACPOnly {
		t.Errorf("google-ai-plan authPolicy = %q, want %q", got, client.SubscriptionAuthPolicyACPOnly)
	}
	openKodo := byID["openkodo"]
	if openKodo.WireProtocol != "openai-responses" {
		t.Errorf("openkodo wireProtocol = %q, want openai-responses", openKodo.WireProtocol)
	}
	if got := strings.Join(openKodo.Protocols, ","); got != "openai-responses,openai,anthropic" {
		t.Errorf("openkodo protocols = %q, want openai-responses,openai,anthropic", got)
	}

	codex, err := started.client.SubscriptionCatalog(ctx, client.SubscriptionCatalogParams{Query: "CODEX"})
	if err != nil {
		t.Fatalf("subscriptions.catalog query error = %v", err)
	}
	if len(codex) == 0 {
		t.Fatal("subscriptions.catalog query codex returned nothing")
	}
	for _, provider := range codex {
		if !strings.Contains(strings.ToLower(provider.ID+provider.Name), "codex") {
			t.Errorf("query codex returned %q", provider.ID)
		}
	}

	acpOnly, err := started.client.SubscriptionCatalog(ctx, client.SubscriptionCatalogParams{AuthPolicy: client.SubscriptionAuthPolicyACPOnly})
	if err != nil {
		t.Fatalf("subscriptions.catalog authPolicy error = %v", err)
	}
	if len(acpOnly) != 1 || acpOnly[0].ID != "google-ai-plan" {
		t.Fatalf("acp_only providers = %+v, want google-ai-plan only", acpOnly)
	}

	if _, err := started.client.Call(ctx, client.MethodSubscriptionsCatalog, client.SubscriptionCatalogParams{AuthPolicy: "bogus"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.catalog with a bogus policy error = %v, want invalid params", err)
	}
}

// TestDynamicProviderPlansAndAuthPolicy pins plan creation from a Models.dev
// provider slug and the auth policy boundary: Codex is dual track, Google AI
// Plan is ACP only and never stores a direct credential.
func TestDynamicProviderPlansAndAuthPolicy(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)

	dynamic, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "acme-plan", Name: "Acme", Kind: "acme-llm", BaseURL: "https://acme.example/v1",
		APIKey: testAPIKey, Protocol: "openai",
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of a provider slug error = %v", err)
	}
	if dynamic.Kind != "acme-llm" || dynamic.WireProtocol != "openai" || dynamic.Protocol != "openai" {
		t.Errorf("dynamic plan = %+v, want kind acme-llm protocol openai", dynamic)
	}
	if dynamic.AuthPolicy != client.SubscriptionAuthPolicyDirectKey {
		t.Errorf("dynamic authPolicy = %q, want direct_key", dynamic.AuthPolicy)
	}
	if _, err := started.client.Call(ctx, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "acme-nourl", Kind: "acme-llm", APIKey: testAPIKey,
	}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("provider slug without a base url error = %v, want invalid params", err)
	}

	codex, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "codex-plan", Kind: "openai-codex", AccessToken: "codex-oauth-token",
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of openai-codex error = %v", err)
	}
	if codex.BaseURL != "https://chatgpt.com/backend-api/codex" || codex.WireProtocol != "openai-responses" {
		t.Errorf("codex plan = %+v, want codex default endpoint and responses protocol", codex)
	}
	if codex.AuthPolicy != client.SubscriptionAuthPolicyOAuthDirectACP || codex.AuthType != client.SubscriptionAuthTypeSubscription {
		t.Errorf("codex policy = %q authType = %q, want oauth_direct_and_acp subscription", codex.AuthPolicy, codex.AuthType)
	}

	acpOnly, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "google-plan", Kind: "google-ai-plan",
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of google-ai-plan error = %v", err)
	}
	if acpOnly.AuthPolicy != client.SubscriptionAuthPolicyACPOnly {
		t.Errorf("google-ai-plan authPolicy = %q, want acp_only", acpOnly.AuthPolicy)
	}
	if acpOnly.HasCredential {
		t.Errorf("google-ai-plan has a credential, want none")
	}
	if err := started.daemon.settings.Update(func(state *settingsState) error {
		for i := range state.Subscriptions {
			if state.Subscriptions[i].ID == "google-plan" {
				state.Subscriptions[i].Models = []storedModelDescriptor{{ID: "gemini-plan"}}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := started.client.SetWorkBeeModel(ctx, "google-plan/gemini-plan"); rpcCode(err) != codeInvalidParams || !strings.Contains(err.Error(), "no API key") {
		t.Errorf("workbee.model.set on a plan without a key = %v, want invalid params that say so", err)
	}
	if _, err := started.client.Call(ctx, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "google-oauth", Kind: "google-ai-plan", AccessToken: "google-oauth-token",
	}); rpcCode(err) != codeInvalidParams || !strings.Contains(err.Error(), "ACP only") {
		t.Fatalf("subscriptions.upsert of an acp_only token error = %v, want invalid params naming ACP only", err)
	}
	override, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "google-key", Kind: "google-ai-plan", BaseURL: "https://google-gateway.example/v1",
		APIKey: testAPIKey, AuthType: client.SubscriptionAuthTypeAPIKey,
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of an explicit api key override error = %v", err)
	}
	if override.AuthPolicy != client.SubscriptionAuthPolicyDirectKey || override.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Errorf("api key override = %+v, want direct_key api_key", override)
	}

	for _, provider := range []struct {
		id   string
		kind string
		body client.SubscriptionUpsertParams
	}{
		{"magpie-legacy", client.SubscriptionKindMagpie, client.SubscriptionUpsertParams{BaseURL: "https://magpie.example", APIKey: testAPIKey}},
		{"command-legacy", client.SubscriptionKindCommandCode, client.SubscriptionUpsertParams{APIKey: testAPIKey}},
		{"openkodo-legacy", client.SubscriptionKindOpenKodo, client.SubscriptionUpsertParams{APIKey: testAPIKey}},
		{"custom-legacy", client.SubscriptionKindCustom, client.SubscriptionUpsertParams{BaseURL: "https://custom.example/v1"}},
	} {
		params := provider.body
		params.ID = provider.id
		params.Kind = provider.kind
		if _, err := started.client.UpsertSubscription(ctx, params); err != nil {
			t.Errorf("subscriptions.upsert of %s error = %v", provider.kind, err)
		}
	}
}

// TestCommandCodeZDRAndOpenKodoProtocol pins the persisted ZDR and Protocol
// fields, the Command Code safety header and the OpenKodo protocol switch.
func TestCommandCodeZDRAndOpenKodoProtocol(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)

	command, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "command-zdr", Kind: client.SubscriptionKindCommandCode, APIKey: testAPIKey, ZDR: true,
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of commandcode error = %v", err)
	}
	if !command.ZDR {
		t.Errorf("commandcode plan ZDR = false, want true")
	}
	cleared, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "command-zdr", Kind: client.SubscriptionKindCommandCode, ZDR: false,
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert clearing ZDR error = %v", err)
	}
	if cleared.ZDR {
		t.Errorf("commandcode plan ZDR = true after clearing, want false")
	}

	openKodo, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "openkodo-plan", Kind: client.SubscriptionKindOpenKodo, APIKey: testAPIKey, Protocol: "anthropic",
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert of openkodo error = %v", err)
	}
	if openKodo.WireProtocol != "anthropic" || openKodo.Protocol != "anthropic" {
		t.Errorf("openkodo protocol = %+v, want anthropic", openKodo)
	}
	switched, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "openkodo-plan", Kind: client.SubscriptionKindOpenKodo, Protocol: "openai-responses",
	})
	if err != nil {
		t.Fatalf("subscriptions.upsert switching openkodo protocol error = %v", err)
	}
	if switched.WireProtocol != "openai-responses" {
		t.Errorf("openkodo protocol = %q, want openai-responses", switched.WireProtocol)
	}

	header := http.Header{}
	applySubscriptionHeaders(header, storedSubscriptionPlan{
		Kind: subscriptionKindCommandCode, ZDR: true, APIKey: testAPIKey,
	})
	if got := header.Get(commandCodeZDRHeader); got != "true" {
		t.Errorf("Command Code ZDR header = %q, want true", got)
	}
	custom := http.Header{}
	applySubscriptionHeaders(custom, storedSubscriptionPlan{
		Kind: subscriptionKindCommandCode, ZDR: true, APIKey: testAPIKey,
		ExtraHeaders: map[string]string{commandCodeZDRHeader: "strict"},
	})
	if got := custom.Get(commandCodeZDRHeader); got != "strict" {
		t.Errorf("Command Code custom safety header = %q, want strict", got)
	}
	plain := http.Header{}
	applySubscriptionHeaders(plain, storedSubscriptionPlan{
		Kind: subscriptionKindCommandCode, APIKey: testAPIKey,
	})
	if got := plain.Get(commandCodeZDRHeader); got != "" {
		t.Errorf("Command Code header without ZDR = %q, want empty", got)
	}
}

// TestLegacyPlanDerivesAuthPolicyAndProtocol proves a settings file that
// predates these fields still reads with derived defaults.
func TestLegacyPlanDerivesAuthPolicyAndProtocol(t *testing.T) {
	dir := t.TempDir()
	writeTestSettings(t, dir, settingsState{
		Subscriptions: []storedSubscriptionPlan{{
			ID: "legacy-openai", Name: "Legacy OpenAI", Kind: subscriptionKindOpenAI,
			APIKey: testAPIKey, BaseURL: subscriptionOpenAIBaseURL, Enabled: true,
		}},
	})
	started := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	plans, err := started.client.Subscriptions(testContext(t))
	if err != nil {
		t.Fatalf("subscriptions.list error = %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans = %d, want 1", len(plans))
	}
	plan := plans[0]
	if plan.AuthPolicy != client.SubscriptionAuthPolicyDirectKey || plan.Protocol != "openai" || plan.ZDR {
		t.Errorf("legacy plan = %+v, want direct_key openai without ZDR", plan)
	}
}

// TestMagpieStatusAndCachedQuotasThroughPlugin pins plugins.magpie.status and
// plugins.magpie.quotas against a fake Magpie gateway: the daemon probes
// /api/hello, reads the model inventory, requests kept=1 quotas and never
// returns the gateway key.
func TestMagpieStatusAndCachedQuotasThroughPlugin(t *testing.T) {
	const gatewayKey = "gw-secret-token-value"
	var mu sync.Mutex
	seenAuth := []string{}
	seenKept := ""
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, request.Header.Get("Authorization"))
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/hello":
			_, _ = io.WriteString(writer, `{"name":"magpie","version":"0.9.1","status":"ok","keyHeld":false,"features":["quotas"]}`)
		case "/v1/models":
			_, _ = io.WriteString(writer, `{"object":"list","data":[`+
				`{"id":"group/coding","owned_by":"magpie","display_name":"Coding Group"},`+
				`{"id":"claude-sonnet-4","owned_by":"anthropic","display_name":"Claude Sonnet 4"}]}`)
		case "/v1/magpie/quotas":
			mu.Lock()
			seenKept = request.URL.Query().Get("kept")
			mu.Unlock()
			_, _ = io.WriteString(writer, `{"asOf":"2026-03-01T12:00:00Z","kept":true,"quotas":[`+
				`{"provider":"openai","name":"ChatGPT Pro","plan":"pro","asOf":"2026-03-01T11:59:00Z",`+
				`"windows":[{"window":"5h","remaining":250,"limit":1000,"resetsAt":"2026-03-01T15:00:00Z"}],`+
				`"balance":{"amount":12.5,"unit":"USD"}}]}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	started := startTestDaemon(t, nil)
	ctx := testContext(t)

	before, err := started.client.MagpieStatus(ctx, client.MagpieStatusParams{})
	if err != nil {
		t.Fatalf("plugins.magpie.status without a gateway error = %v", err)
	}
	if before.State != "unconfigured" || before.Reachable {
		t.Errorf("status without a gateway = %+v, want unconfigured", before)
	}
	quotaBefore, err := started.client.MagpieQuotas(ctx, client.MagpieStatusParams{})
	if err != nil {
		t.Fatalf("plugins.magpie.quotas without a gateway error = %v", err)
	}
	if quotaBefore.State != "unconfigured" {
		t.Errorf("quotas without a gateway = %+v, want unconfigured", quotaBefore)
	}

	if _, err := started.client.UpsertSubscription(ctx, client.SubscriptionUpsertParams{
		ID: "magpie-local", Name: "Magpie Local", Kind: client.SubscriptionKindMagpie,
		BaseURL: server.URL, APIKey: gatewayKey,
	}); err != nil {
		t.Fatalf("subscriptions.upsert of a Magpie plan error = %v", err)
	}

	status, err := started.client.MagpieStatus(ctx, client.MagpieStatusParams{})
	if err != nil {
		t.Fatalf("plugins.magpie.status error = %v", err)
	}
	if !status.Reachable || status.State != "online" {
		t.Fatalf("status = %+v, want online", status)
	}
	if status.GatewayName != "magpie" || status.Version != "0.9.1" {
		t.Errorf("gateway = %q %q, want magpie 0.9.1", status.GatewayName, status.Version)
	}
	if status.ModelCount != 2 || status.GroupCount != 1 || status.QuotaCount != 1 {
		t.Errorf("counts = models %d groups %d quotas %d, want 2 1 1", status.ModelCount, status.GroupCount, status.QuotaCount)
	}
	rawStatus, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status error = %v", err)
	}
	if strings.Contains(string(rawStatus), gatewayKey) {
		t.Fatal("plugins.magpie.status leaked the gateway key")
	}

	quotas, err := started.client.MagpieQuotas(ctx, client.MagpieStatusParams{})
	if err != nil {
		t.Fatalf("plugins.magpie.quotas error = %v", err)
	}
	if !quotas.Reachable || !quotas.Kept || len(quotas.Quotas) != 1 {
		t.Fatalf("quotas = %+v, want one kept cached quota", quotas)
	}
	if quotas.Quotas[0].Provider != "openai" || len(quotas.Quotas[0].Windows) != 1 {
		t.Errorf("quota entry = %+v, want the openai window", quotas.Quotas[0])
	}
	rawQuotas, err := json.Marshal(quotas)
	if err != nil {
		t.Fatalf("marshal quotas error = %v", err)
	}
	if strings.Contains(string(rawQuotas), gatewayKey) {
		t.Fatal("plugins.magpie.quotas leaked the gateway key")
	}

	mu.Lock()
	defer mu.Unlock()
	if seenKept != "1" {
		t.Errorf("quota request kept = %q, want 1", seenKept)
	}
	if len(seenAuth) < 3 {
		t.Fatalf("gateway requests = %d, want hello, models and quotas", len(seenAuth))
	}
	for _, header := range seenAuth {
		if header != "Bearer "+gatewayKey {
			t.Errorf("Authorization = %q, want the gateway bearer token", header)
		}
	}
}

// ccSwitchConfigDir writes a small CC Switch data folder with one consumer
// subscription (acp_only) and one gateway API key (direct_key).
func ccSwitchConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	settings := map[string]any{
		"schema_version": 2,
		"current":        map[string]string{"claude": "claude-gateway"},
		"providers": map[string]any{
			"claude": map[string]any{
				"current": "claude-gateway",
				"providers": []any{
					map[string]any{
						"id": "claude-official", "app_type": "claude", "name": "Claude Official",
						"category": "official", "sort_index": 0,
						"settings_config": map[string]any{
							"oauthAccount": map[string]any{"emailAddress": "operator@example.com"},
							"env":          map[string]any{"ANTHROPIC_AUTH_TOKEN": "ant-oauth-secret-token"},
						},
					},
					map[string]any{
						"id": "claude-gateway", "app_type": "claude", "name": "Anthropic Gateway",
						"category": "third_party", "sort_index": 2,
						"settings_config": map[string]any{
							"env": map[string]any{
								"ANTHROPIC_API_KEY":  "ant-api-secret-key",
								"ANTHROPIC_BASE_URL": "https://gateway.example.com/api",
							},
						},
					},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		t.Fatalf("encode CC Switch settings error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), raw, 0o600); err != nil {
		t.Fatalf("write CC Switch settings error = %v", err)
	}
	return dir
}

// TestCCSwitchInspectAndImportRefusesACPOnly pins plugins.ccswitch.inspect and
// plugins.ccswitch.import: the preview never carries a plaintext secret, an
// import without the opt in stores nothing, and an ACP Only subscription is
// never stored as a direct credential.
func TestCCSwitchInspectAndImportRefusesACPOnly(t *testing.T) {
	dir := ccSwitchConfigDir(t)
	started := startTestDaemon(t, nil)
	ctx := testContext(t)

	snapshot, err := started.client.CCSwitchInspect(ctx, client.CCSwitchInspectParams{ConfigDir: dir})
	if err != nil {
		t.Fatalf("plugins.ccswitch.inspect error = %v", err)
	}
	if snapshot.TotalProviders != 2 || snapshot.ACPOnlyCount != 1 || snapshot.ImportableCount != 1 {
		t.Fatalf("snapshot counts = total %d importable %d acp %d, want 2 1 1",
			snapshot.TotalProviders, snapshot.ImportableCount, snapshot.ACPOnlyCount)
	}
	rawSnapshot, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot error = %v", err)
	}
	for _, secret := range []string{"ant-oauth-secret-token", "ant-api-secret-key"} {
		if strings.Contains(string(rawSnapshot), secret) {
			t.Fatalf("plugins.ccswitch.inspect leaked %q", secret)
		}
	}
	foundACPOnly := false
	foundGateway := false
	for _, candidate := range snapshot.Candidates {
		switch candidate.ProviderID {
		case "claude-official":
			foundACPOnly = candidate.Policy == client.SubscriptionAuthPolicyACPOnly && !candidate.Importable
		case "claude-gateway":
			foundGateway = candidate.Policy == client.SubscriptionAuthPolicyDirectKey && candidate.Importable
		}
	}
	if !foundACPOnly || !foundGateway {
		t.Fatalf("candidates = %+v, want the acp_only subscription and the direct key gateway", snapshot.Candidates)
	}

	preview, err := started.client.CCSwitchImport(ctx, client.CCSwitchImportParams{ConfigDir: dir})
	if err != nil {
		t.Fatalf("plugins.ccswitch.import preview error = %v", err)
	}
	if preview.IncludeSecrets {
		t.Errorf("preview includeSecrets = true, want false by default")
	}
	if preview.Counts.Imported != 0 || preview.Counts.NeedsSecret != 1 || len(preview.Stored) != 0 {
		t.Errorf("preview counts = %+v stored %d, want nothing imported and one needing secrets", preview.Counts, len(preview.Stored))
	}
	afterPreview, err := started.client.Subscriptions(ctx)
	if err != nil {
		t.Fatalf("subscriptions.list error = %v", err)
	}
	if len(afterPreview) != 0 {
		t.Fatalf("plans after a preview = %+v, want none", afterPreview)
	}

	imported, err := started.client.CCSwitchImport(ctx, client.CCSwitchImportParams{ConfigDir: dir, IncludeSecrets: true})
	if err != nil {
		t.Fatalf("plugins.ccswitch.import error = %v", err)
	}
	if imported.Counts.Imported != 1 || len(imported.Stored) != 1 {
		t.Fatalf("import result = %+v, want one stored plan", imported)
	}
	stored := imported.Stored[0]
	if stored.Kind != client.SubscriptionKindAnthropic || stored.BaseURL != "https://gateway.example.com/api" || !stored.HasCredential {
		t.Errorf("stored plan = %+v, want the anthropic gateway with a credential", stored)
	}
	if stored.AuthPolicy != client.SubscriptionAuthPolicyDirectKey {
		t.Errorf("stored plan authPolicy = %q, want direct_key", stored.AuthPolicy)
	}
	rawImport, err := json.Marshal(imported)
	if err != nil {
		t.Fatalf("marshal import result error = %v", err)
	}
	for _, secret := range []string{"ant-oauth-secret-token", "ant-api-secret-key"} {
		if strings.Contains(string(rawImport), secret) {
			t.Fatalf("plugins.ccswitch.import leaked %q", secret)
		}
	}
	plans, err := started.client.Subscriptions(ctx)
	if err != nil {
		t.Fatalf("subscriptions.list error = %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans after an import = %+v, want only the direct key provider", plans)
	}
	if strings.Contains(plans[0].ID, "claude-official") || plans[0].AuthPolicy == client.SubscriptionAuthPolicyACPOnly {
		t.Fatalf("an acp_only subscription was stored as a direct credential: %+v", plans[0])
	}
}

// TestCCSwitchRequiresAnInjectedAbsoluteFolder proves the plugin methods never
// fall back to a real home directory.
func TestCCSwitchRequiresAnInjectedAbsoluteFolder(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	if _, err := started.client.Call(ctx, client.MethodPluginsCCSwitchInspect, client.CCSwitchInspectParams{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("inspect without a folder error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(ctx, client.MethodPluginsCCSwitchInspect, client.CCSwitchInspectParams{ConfigDir: "relative/cc-switch"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("inspect with a relative folder error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(ctx, client.MethodPluginsCCSwitchImport, client.CCSwitchImportParams{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("import without a folder error = %v, want invalid params", err)
	}
}
