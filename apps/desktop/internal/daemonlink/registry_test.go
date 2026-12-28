package daemonlink_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// fakeRPC is one JSON-RPC request a fake daemon received.
type fakeRPC struct {
	Method string
	Params json.RawMessage
}

// fakeDaemon starts an HTTP JSON-RPC server on loopback and dials it. The
// handler answers each request; returning nil answers a null result, and
// returning a *daemonlink.RPCError answers an error.
func fakeDaemon(t *testing.T, handle func(rpc fakeRPC) any) *daemonlink.Link {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer := handle(fakeRPC{Method: request.Method, Params: request.Params})
		payload := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch value := answer.(type) {
		case *daemonlink.RPCError:
			payload["error"] = value
		case error:
			payload["error"] = &daemonlink.RPCError{Code: -32603, Message: value.Error()}
		default:
			payload["result"] = answer
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("server port: %v", err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: "127.0.0.1", Port: port}, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// TestOlderDaemonDegradesToMethodNotFound checks that every new client method
// surfaces the daemon's method-not-found answer instead of failing the window.
func TestOlderDaemonDegradesToMethodNotFound(t *testing.T) {
	link := fakeDaemon(t, func(fakeRPC) any {
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	ctx := daemontestContext(t)
	checks := map[string]func() error{
		"acp.list":            func() error { _, err := link.ACPList(ctx); return err },
		"acp.registry.search": func() error { _, err := link.ACPSearchRegistry(ctx, "claude", nil, "", false, 5); return err },
		"acp.register": func() error {
			_, err := link.ACPRegisterCustom(ctx, daemonlink.ACPCustomAgent{ID: "mine", Command: "mine-acp"})
			return err
		},
		"acp.remove":         func() error { return link.ACPRemoveCustom(ctx, "mine") },
		"subscriptions.list": func() error { _, err := link.SubscriptionsList(ctx); return err },
		"subscriptions.upsert": func() error {
			_, err := link.SubscriptionsUpsert(ctx, daemonlink.SubscriptionPlan{ID: "magpie"})
			return err
		},
		"subscriptions.import":   func() error { _, err := link.SubscriptionsImport(ctx, "{}"); return err },
		"subscriptions.delete":   func() error { return link.SubscriptionsDelete(ctx, "magpie") },
		"subscriptions.discover": func() error { _, err := link.SubscriptionsDiscover(ctx, "magpie"); return err },
		"subscriptions.models":   func() error { _, err := link.SubscriptionsModels(ctx); return err },
		"workbee.model.get":      func() error { _, err := link.WorkBeeModelGet(ctx); return err },
		"workbee.model.set":      func() error { return link.WorkBeeModelSet(ctx, "group/auto") },
		"remoteGateway.get":      func() error { _, err := link.RemoteGatewayGet(ctx); return err },
		"remoteGateway.set": func() error {
			_, err := link.RemoteGatewaySet(ctx, daemonlink.RemoteGatewayUpdate{Enabled: true})
			return err
		},
		"pairing.create": func() error { _, err := link.PairingCreate(ctx, "Work Phone"); return err },
		"pairing.list":   func() error { _, err := link.PairingList(ctx); return err },
		"pairing.revoke": func() error { return link.PairingRevoke(ctx, "device-1") },
	}
	for name, call := range checks {
		err := call()
		if !daemonlink.IsMethodNotFound(err) {
			t.Errorf("%s error = %v, want a method-not-found answer", name, err)
		}
	}
}

// TestACPClientDecodesTheRegistryAndCustomAgents checks the ACP client methods
// against a daemon that answers both bare arrays and wrapped objects.
func TestACPClientDecodesTheRegistryAndCustomAgents(t *testing.T) {
	var seen []fakeRPC
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		seen = append(seen, rpc)
		switch rpc.Method {
		case daemonlink.MethodACPList:
			return map[string]any{"agents": []map[string]any{
				{"id": "claude-code", "displayName": "Claude Code", "command": "claude", "installed": true, "category": "core"},
				{"id": "opencode", "displayName": "OpenCode", "command": "opencode"},
			}}
		case daemonlink.MethodACPRegistrySearch:
			return []map[string]any{{"id": "amp", "displayName": "Amp", "command": "amp"}}
		case daemonlink.MethodACPRegister:
			return map[string]any{"agent": map[string]any{"id": "my-agent", "displayName": "My Agent", "command": "my-acp", "source": "custom"}}
		default:
			return nil
		}
	})
	ctx := daemontestContext(t)

	agents, err := link.ACPList(ctx)
	if err != nil {
		t.Fatalf("ACPList: %v", err)
	}
	if len(agents) != 2 || agents[0].Title() != "Claude Code" || !agents[0].Installed || agents[1].Installed {
		t.Fatalf("ACPList = %+v", agents)
	}

	results, err := link.ACPSearchRegistry(ctx, "  amp ", []string{"cli"}, "core", true, 4)
	if err != nil {
		t.Fatalf("ACPSearchRegistry: %v", err)
	}
	if len(results) != 1 || results[0].ID != "amp" {
		t.Fatalf("ACPSearchRegistry = %+v", results)
	}
	search := seen[len(seen)-1]
	if search.Method != daemonlink.MethodACPRegistrySearch {
		t.Fatalf("search method = %q", search.Method)
	}
	var query struct {
		Query         string   `json:"query"`
		Tags          []string `json:"tags"`
		Category      string   `json:"category"`
		InstalledOnly bool     `json:"installedOnly"`
		Limit         int      `json:"limit"`
	}
	if err := json.Unmarshal(search.Params, &query); err != nil {
		t.Fatalf("search params: %v", err)
	}
	if query.Query != "amp" || len(query.Tags) != 1 || query.Category != "core" || !query.InstalledOnly || query.Limit != 4 {
		t.Fatalf("search params = %+v", query)
	}

	agent, err := link.ACPRegisterCustom(ctx, daemonlink.ACPCustomAgent{ID: "my-agent", Command: "my-acp", Args: []string{"--stdio"}})
	if err != nil {
		t.Fatalf("ACPRegisterCustom: %v", err)
	}
	if agent.ID != "my-agent" || agent.Source != "custom" {
		t.Fatalf("ACPRegisterCustom = %+v", agent)
	}
	register := seen[len(seen)-1]
	var spec daemonlink.ACPCustomAgent
	if err := json.Unmarshal(register.Params, &spec); err != nil {
		t.Fatalf("register params: %v", err)
	}
	if spec.ID != "my-agent" || spec.Command != "my-acp" || len(spec.Args) != 1 || spec.Args[0] != "--stdio" {
		t.Fatalf("register params = %+v", spec)
	}

	if err := link.ACPRemoveCustom(ctx, "my-agent"); err != nil {
		t.Fatalf("ACPRemoveCustom: %v", err)
	}
	remove := seen[len(seen)-1]
	if remove.Method != daemonlink.MethodACPRemove || !strings.Contains(string(remove.Params), "my-agent") {
		t.Fatalf("remove params = %s", remove.Params)
	}
}

// TestSubscriptionClientReadsPlansAndModels checks the subscription and
// WorkBee model methods, including the key spellings a daemon may send.
func TestSubscriptionClientReadsPlansAndModels(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		switch rpc.Method {
		case daemonlink.MethodSubscriptionsList:
			return map[string]any{"plans": []map[string]any{{
				"id":           "magpie",
				"name":         "Magpie",
				"kind":         "magpie",
				"baseURL":      "https://magpie.example/v1",
				"apiKey":       "secret",
				"enabled":      true,
				"defaultModel": "group/auto",
			}}}
		case daemonlink.MethodSubscriptionsUpsert:
			return map[string]any{"plan": map[string]any{
				"id": "openai", "kind": "openai", "base_url": "https://api.openai.com/v1", "enabled": true,
			}}
		case daemonlink.MethodSubscriptionsImport:
			return []map[string]any{{"id": "imported", "kind": "magpie", "enabled": true}}
		case daemonlink.MethodSubscriptionsDiscover:
			return map[string]any{"models": []map[string]any{{"id": "group/auto", "isGroup": true, "planId": "magpie"}}}
		case daemonlink.MethodSubscriptionsModels:
			return []map[string]any{
				{"id": "gpt-5", "planId": "openai", "context_window": 400000},
			}
		case daemonlink.MethodWorkBeeModelGet:
			return map[string]any{"model": "group/auto", "planId": "magpie", "planName": "Magpie"}
		default:
			return nil
		}
	})
	ctx := daemontestContext(t)

	plans, err := link.SubscriptionsList(ctx)
	if err != nil {
		t.Fatalf("SubscriptionsList: %v", err)
	}
	if len(plans) != 1 || plans[0].BaseURL != "https://magpie.example/v1" || !plans[0].Enabled || plans[0].DefaultModel != "group/auto" {
		t.Fatalf("plans = %+v", plans)
	}

	saved, err := link.SubscriptionsUpsert(ctx, daemonlink.SubscriptionPlan{ID: "openai", Kind: "openai", Enabled: true})
	if err != nil {
		t.Fatalf("SubscriptionsUpsert: %v", err)
	}
	if saved.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("saved plan = %+v", saved)
	}

	imported, err := link.SubscriptionsImport(ctx, `{"plans":[]}`)
	if err != nil {
		t.Fatalf("SubscriptionsImport: %v", err)
	}
	if len(imported) != 1 || imported[0].ID != "imported" {
		t.Fatalf("imported = %+v", imported)
	}

	discovered, err := link.SubscriptionsDiscover(ctx, "magpie")
	if err != nil {
		t.Fatalf("SubscriptionsDiscover: %v", err)
	}
	if len(discovered) != 1 || !discovered[0].IsGroup || discovered[0].PlanID != "magpie" {
		t.Fatalf("discovered = %+v", discovered)
	}

	models, err := link.SubscriptionsModels(ctx)
	if err != nil {
		t.Fatalf("SubscriptionsModels: %v", err)
	}
	if len(models) != 1 || models[0].ContextWindow != 400000 || models[0].Title() != "gpt-5" {
		t.Fatalf("models = %+v", models)
	}

	current, err := link.WorkBeeModelGet(ctx)
	if err != nil {
		t.Fatalf("WorkBeeModelGet: %v", err)
	}
	if current.Model != "group/auto" || current.PlanName != "Magpie" {
		t.Fatalf("WorkBeeModelGet = %+v", current)
	}

	if err := link.WorkBeeModelSet(ctx, "gpt-5"); err != nil {
		t.Fatalf("WorkBeeModelSet: %v", err)
	}
}

// TestWorkBeeModelGetToleratesAnEmptySelection checks that a daemon with no
// selected model reads as an empty selection rather than an error.
func TestWorkBeeModelGetToleratesAnEmptySelection(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any { return nil })
	model, err := link.WorkBeeModelGet(daemontestContext(t))
	if err != nil {
		t.Fatalf("WorkBeeModelGet: %v", err)
	}
	if model.Model != "" {
		t.Fatalf("WorkBeeModelGet = %+v, want an empty selection", model)
	}
}

// daemontestContext returns a context with the timeout daemonlink calls use.
func daemontestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

// TestRegistryAndSubscriptionsAgainstRealDaemon proves the desktop client
// matches the real honeycombd wire contract for ACP agents, subscription JSON
// import (rawJson), and WorkBee model selection.
func TestRegistryAndSubscriptionsAgainstRealDaemon(t *testing.T) {
	daemon := daemontest.Start(t)
	link := dial(t, daemon.Socket)
	ctx := daemontest.Context(t)

	agents, err := link.ACPList(ctx)
	if err != nil {
		t.Fatalf("ACPList: %v", err)
	}
	foundClaude := false
	for _, a := range agents {
		if a.ID == "claude" {
			foundClaude = true
		}
	}
	if !foundClaude {
		t.Fatalf("ACPList missing standard claude agent: %+v", agents)
	}

	imported, err := link.SubscriptionsImport(ctx, `{"baseUrl":"https://magpie.example/v1","apiKey":"sk-magpie-integration-test","models":["group/workbee"]}`)
	if err != nil {
		t.Fatalf("SubscriptionsImport against real daemon: %v", err)
	}
	if len(imported) != 1 || !imported[0].HasCredential {
		t.Fatalf("imported plans = %+v, want 1 plan with HasCredential=true", imported)
	}

	models, err := link.SubscriptionsModels(ctx)
	if err != nil {
		t.Fatalf("SubscriptionsModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "group/workbee" {
		t.Fatalf("models = %+v, want group/workbee", models)
	}

	if err := link.WorkBeeModelSet(ctx, "group/workbee"); err != nil {
		t.Fatalf("WorkBeeModelSet: %v", err)
	}
	selected, err := link.WorkBeeModelGet(ctx)
	if err != nil {
		t.Fatalf("WorkBeeModelGet: %v", err)
	}
	if selected.Model != "group/workbee" {
		t.Fatalf("WorkBeeModelGet = %+v, want group/workbee", selected)
	}
}

// TestSubscriptionPlanAuthTypeDecoding pins authType decoding in both
// spellings and the classification helpers that fall back to inference for a
// daemon that predates the field.
func TestSubscriptionPlanAuthTypeDecoding(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		json string
		want string
	}{
		{"explicit subscription", `{"id":"openai-sub","kind":"openai","authType":"subscription"}`, daemonlink.AuthTypeSubscription},
		{"explicit api key", `{"id":"openai-api-key","kind":"openai","authType":"api_key"}`, daemonlink.AuthTypeAPIKey},
		{"auth_type spelling", `{"id":"openai-key","kind":"openai","auth_type":"api_key"}`, daemonlink.AuthTypeAPIKey},
		{"legacy magpie infers api key", `{"id":"magpie-main","kind":"magpie"}`, daemonlink.AuthTypeAPIKey},
		{"legacy magpie access token infers api key", `{"id":"magpie-token","kind":"magpie","accessToken":"gw-token"}`, daemonlink.AuthTypeAPIKey},
		{"legacy copilot infers subscription", `{"id":"copilot-main","kind":"copilot"}`, daemonlink.AuthTypeSubscription},
		{"legacy opencode go infers subscription", `{"id":"opencode-go","kind":"opencodego"}`, daemonlink.AuthTypeSubscription},
		{"legacy command code infers subscription", `{"id":"command-code","kind":"commandcode"}`, daemonlink.AuthTypeSubscription},
		{"legacy openkodo infers subscription", `{"id":"openkodo","kind":"openkodo"}`, daemonlink.AuthTypeSubscription},
		{"legacy openai infers api key", `{"id":"openai-legacy","kind":"openai"}`, daemonlink.AuthTypeAPIKey},
		{"legacy access token infers subscription", `{"id":"token-plan","kind":"custom","accessToken":"secret-token"}`, daemonlink.AuthTypeSubscription},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var plan daemonlink.SubscriptionPlan
			if err := json.Unmarshal([]byte(tc.json), &plan); err != nil {
				t.Fatalf("decode plan: %v", err)
			}
			if got := plan.ResolvedAuthType(); got != tc.want {
				t.Errorf("ResolvedAuthType = %q, want %q", got, tc.want)
			}
			if plan.IsAPIKey() != (tc.want == daemonlink.AuthTypeAPIKey) {
				t.Errorf("IsAPIKey = %v, want %v", plan.IsAPIKey(), tc.want == daemonlink.AuthTypeAPIKey)
			}
			if plan.IsSubscription() != (tc.want == daemonlink.AuthTypeSubscription) {
				t.Errorf("IsSubscription = %v, want %v", plan.IsSubscription(), tc.want == daemonlink.AuthTypeSubscription)
			}
		})
	}

	var explicit daemonlink.SubscriptionPlan
	if err := json.Unmarshal([]byte(`{"id":"openai-api-key","kind":"openai","authType":"api_key","hasCredential":true}`), &explicit); err != nil {
		t.Fatalf("decode explicit plan: %v", err)
	}
	if explicit.AuthType != daemonlink.AuthTypeAPIKey || !explicit.HasCredential {
		t.Errorf("explicit plan = %+v, want AuthType api_key with a credential", explicit)
	}

	var keyModel daemonlink.SubscriptionModel
	if err := json.Unmarshal([]byte(`{"id":"gpt-4o","kind":"openai","authType":"api_key"}`), &keyModel); err != nil {
		t.Fatalf("decode api key model: %v", err)
	}
	if !keyModel.IsAPIKey() || keyModel.ResolvedAuthType() != daemonlink.AuthTypeAPIKey {
		t.Errorf("api key model = %+v, want classification api_key", keyModel)
	}
	var legacyModel daemonlink.SubscriptionModel
	if err := json.Unmarshal([]byte(`{"id":"group/auto","kind":"magpie"}`), &legacyModel); err != nil {
		t.Fatalf("decode legacy model: %v", err)
	}
	if !legacyModel.IsAPIKey() || legacyModel.ResolvedAuthType() != daemonlink.AuthTypeAPIKey {
		t.Errorf("legacy model = %+v, want classification api_key inferred from magpie", legacyModel)
	}
}
