package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// testAPIKey is a recognizable credential the tests check never leaks.
const testAPIKey = "sk-test-abcdefghijklmnop"

// subscriptionServer is an httptest server that serves one model discovery
// answer, refuses the paths it is told to, and records every request it saw.
type subscriptionServer struct {
	mu       sync.Mutex
	requests []*http.Request
	paths    []string
	refused  map[string]int
	status   int
	body     string
}

// newSubscriptionServer starts the discovery server and returns it with its
// client, so no request leaves the process.
func newSubscriptionServer(t *testing.T, status int, body string) (*subscriptionServer, *httptest.Server) {
	t.Helper()
	fake := &subscriptionServer{status: status, body: body, refused: map[string]int{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.requests = append(fake.requests, r.Clone(r.Context()))
		fake.paths = append(fake.paths, r.URL.Path)
		refusal, refused := fake.refused[r.URL.Path]
		fake.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if refused {
			w.WriteHeader(refusal)
			return
		}
		w.WriteHeader(fake.status)
		_, _ = w.Write([]byte(fake.body))
	}))
	t.Cleanup(server.Close)
	return fake, server
}

// refuse makes the server answer status for one path, which is how a gateway
// without /models behaves.
func (s *subscriptionServer) refuse(path string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refused[path] = status
}

// header reports the header of the first recorded request.
func (s *subscriptionServer) header(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return ""
	}
	return s.requests[0].Header.Get(name)
}

// requestPaths lists the request paths the server answered.
func (s *subscriptionServer) requestPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

// subscriptionByID finds one plan of subscriptions.list.
func subscriptionByID(plans []client.SubscriptionPlanInfo, id string) (client.SubscriptionPlanInfo, bool) {
	for _, plan := range plans {
		if plan.ID == id {
			return plan, true
		}
	}
	return client.SubscriptionPlanInfo{}, false
}

// TestSubscriptionListMasksCredentials pins the secret handling of every
// subscription read: the plan is reported, the credential never is.
func TestSubscriptionListMasksCredentials(t *testing.T) {
	started := startTestDaemon(t, nil)
	var stored client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID:      "openai-main",
		Name:    "OpenAI Main",
		Kind:    client.SubscriptionKindOpenAI,
		APIKey:  testAPIKey,
		Models:  []client.ModelInfo{{ID: "gpt-4o"}, {ID: "gpt-4o-mini"}},
		Enabled: nil,
	}, &stored)
	if !stored.HasCredential || stored.CredentialPreview != "sk-...mnop" {
		t.Fatalf("subscriptions.upsert = %+v, want a masked credential preview", stored)
	}
	if stored.Kind != client.SubscriptionKindOpenAI || stored.WireProtocol != "openai" {
		t.Fatalf("subscriptions.upsert kind = %q protocol = %q, want the openai defaults", stored.Kind, stored.WireProtocol)
	}
	if stored.BaseURL != "https://api.openai.com/v1" || !stored.Enabled {
		t.Fatalf("subscriptions.upsert base url = %q enabled = %v, want the kind default and an enabled plan", stored.BaseURL, stored.Enabled)
	}
	if len(stored.Models) != 2 || stored.Models[0].PlanID != "openai-main" || stored.Models[0].DisplayName != "gpt-4o" {
		t.Fatalf("subscriptions.upsert models = %+v, want the declared models", stored.Models)
	}

	raw, err := started.client.Call(testContext(t), client.MethodSubscriptionsList, nil)
	if err != nil {
		t.Fatalf("subscriptions.list error = %v", err)
	}
	if strings.Contains(string(raw), testAPIKey) {
		t.Fatalf("subscriptions.list leaked the raw credential: %s", raw)
	}
	var plans []client.SubscriptionPlanInfo
	if err := json.Unmarshal(raw, &plans); err != nil {
		t.Fatalf("decode subscriptions.list: %v", err)
	}
	if len(plans) != 1 || !plans[0].HasCredential {
		t.Fatalf("subscriptions.list = %+v, want the stored plan", plans)
	}
	if !strings.Contains(string(raw), "sk-...mnop") {
		t.Fatalf("subscriptions.list = %s, want the masked preview", raw)
	}

	// A short credential would still be a leak if it were truncated, so it is
	// reported as configured instead.
	var short client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "deepseek-short", Kind: client.SubscriptionKindDeepSeek, APIKey: "abc123",
	}, &short)
	if short.CredentialPreview != "configured" || !short.HasCredential {
		t.Fatalf("subscriptions.upsert of a short credential = %+v, want it reported as configured", short)
	}
	if strings.Contains(mustJSON(t, short), "abc123") {
		t.Fatalf("the short credential leaked into the read model: %s", mustJSON(t, short))
	}
}

// mustJSON encodes a value, which is how the tests look for a leaked secret.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode %+v: %v", value, err)
	}
	return string(raw)
}

// TestSubscriptionUpsertKeepsTheStoredCredential pins the update rule: an edit
// that sends no credential keeps the stored one, and a new plan must carry
// everything it needs.
func TestSubscriptionUpsertKeepsTheStoredCredential(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "anthropic-main", Kind: client.SubscriptionKindAnthropic, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "claude-sonnet"}},
	}, nil)

	var updated client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "anthropic-main", Name: "Anthropic Team", BaseURL: "https://anthropic.example/v1",
	}, &updated)
	if !updated.HasCredential || updated.CredentialPreview != "sk-...mnop" {
		t.Fatalf("subscriptions.upsert without a credential = %+v, want the stored one kept", updated)
	}
	if updated.Name != "Anthropic Team" || updated.BaseURL != "https://anthropic.example/v1" {
		t.Fatalf("subscriptions.upsert = %+v, want the edited fields", updated)
	}
	if len(updated.Models) != 1 || updated.Models[0].ID != "claude-sonnet" {
		t.Fatalf("subscriptions.upsert models = %+v, want the stored models kept", updated.Models)
	}
	if !updated.Enabled || updated.Kind != client.SubscriptionKindAnthropic {
		t.Fatalf("subscriptions.upsert = %+v, want the stored kind and state kept", updated)
	}

	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{ID: "bare", Kind: client.SubscriptionKindOpenAI}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.upsert without a credential error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{ID: "no-kind", APIKey: testAPIKey}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.upsert without a kind error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{ID: "weird", Kind: "not-a-vendor", APIKey: testAPIKey}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.upsert with an unknown kind error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{ID: "magpie-nourl", Kind: client.SubscriptionKindMagpie, APIKey: testAPIKey}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.upsert of a magpie plan without a base url error = %v, want invalid params", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "bad-url", Kind: client.SubscriptionKindCustom, BaseURL: "ftp://example.com",
	}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("subscriptions.upsert with a non http url error = %v, want invalid params", err)
	}
	var plans []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsList, nil, &plans)
	if len(plans) != 1 {
		t.Fatalf("subscriptions.list = %+v, want only the valid plan stored", plans)
	}
	if !containsType(eventTypes(t, started, 0), eventSubscriptionsChanged) {
		t.Fatal("subscriptions.upsert published no subscriptions.changed event")
	}
}

// TestSubscriptionImportDocuments pins every supported import document shape.
func TestSubscriptionImportDocuments(t *testing.T) {
	started := startTestDaemon(t, nil)

	var single []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"id":"openai-main","kind":"openai","apiKey":"` + testAPIKey + `","models":["gpt-4o"]}`,
	}, &single)
	if _, ok := subscriptionByID(single, "openai-main"); !ok {
		t.Fatalf("subscriptions.import of one plan = %+v, want it stored", single)
	}

	var list []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `[{"id":"claude-main","provider":"claude","apiKey":"` + testAPIKey + `","models":["claude-sonnet"]}]`,
	}, &list)
	claude, ok := subscriptionByID(list, "claude-main")
	if !ok || claude.Kind != client.SubscriptionKindAnthropic {
		t.Fatalf("subscriptions.import of a plan list = %+v, want the claude alias resolved", list)
	}

	var wrapped []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"subscriptions":[{"id":"or-main","kind":"openrouter","accessToken":"` + testAPIKey + `","models":["openai/gpt-4o"]}]}`,
	}, &wrapped)
	openRouter, ok := subscriptionByID(wrapped, "or-main")
	if !ok || openRouter.WireProtocol != "openai" || !openRouter.HasCredential {
		t.Fatalf("subscriptions.import of a wrapper document = %+v, want the openrouter plan", wrapped)
	}

	var magpie []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"baseUrl":"https://magpie.example/base","apiKey":"` + testAPIKey + `","models":["group/workbee","workbee-fast"]}`,
	}, &magpie)
	gateway, ok := subscriptionByID(magpie, "magpie-magpie.example")
	if !ok {
		t.Fatalf("subscriptions.import of a magpie configuration = %+v, want it under magpie-<host>", magpie)
	}
	if gateway.Kind != client.SubscriptionKindMagpie || gateway.BaseURL != "https://magpie.example/base" {
		t.Fatalf("the magpie plan = %+v, want its endpoint and kind", gateway)
	}
	if len(gateway.Models) != 2 || !gateway.Models[0].IsGroup || gateway.Models[1].IsGroup {
		t.Fatalf("the magpie models = %+v, want group/* marked as a group", gateway.Models)
	}

	before := len(magpie)
	for _, raw := range []string{
		"",
		"not json",
		`[{"id":"no-kind","apiKey":"` + testAPIKey + `"}]`,
		`{"subscriptions":[{"id":"ok","kind":"openai","apiKey":"` + testAPIKey + `"},{"id":"broken","kind":"openai"}]}`,
	} {
		if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsImport, map[string]string{"rawJson": raw}); rpcCode(err) != codeInvalidParams {
			t.Fatalf("subscriptions.import of %q error = %v, want invalid params", raw, err)
		}
	}
	var plans []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsList, nil, &plans)
	if len(plans) != before {
		t.Fatalf("subscriptions.list = %d plans, want the %d stored before the refused documents", len(plans), before)
	}
	if _, ok := subscriptionByID(plans, "ok"); ok {
		t.Fatal("a refused import stored the valid plan of its document")
	}
}

// TestSubscriptionModelsListOnlyEnabledPlans pins subscriptions.models: every
// enabled model once, sorted, and none of a disabled plan.
func TestSubscriptionModelsListOnlyEnabledPlans(t *testing.T) {
	started := startTestDaemon(t, nil)
	disabled := false
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-a", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}, {ID: "shared-model"}},
	}, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-b", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "shared-model"}, {ID: "banana-model"}},
	}, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-off", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey, Enabled: &disabled,
		Models: []client.ModelInfo{{ID: "hidden-model"}},
	}, nil)

	var models []client.ModelInfo
	call(t, started, client.MethodSubscriptionsModels, nil, &models)
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	if strings.Join(ids, ",") != "banana-model,gpt-4o,shared-model" {
		t.Fatalf("subscriptions.models = %v, want every enabled model once, sorted", ids)
	}
	shared, _ := subscriptionModelByID(models, "shared-model")
	if shared.PlanID != "plan-a" {
		t.Fatalf("shared-model planId = %q, want the first enabled plan in id order", shared.PlanID)
	}
}

// subscriptionModelByID finds one model of subscriptions.models.
func subscriptionModelByID(models []client.ModelInfo, id string) (client.ModelInfo, bool) {
	for _, model := range models {
		if model.ID == id {
			return model, true
		}
	}
	return client.ModelInfo{}, false
}

// TestWorkBeeModelSelection pins workbee.model.get and workbee.model.set,
// including the reset and the refusal of a model no plan offers.
func TestWorkBeeModelSelection(t *testing.T) {
	started := startTestDaemon(t, nil)
	var initial client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelGet, nil, &initial)
	if initial.Model != "" || initial.PlanID != "" {
		t.Fatalf("workbee.model.get on a clean directory = %+v, want no selection", initial)
	}
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai-main", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, nil)

	var selected client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelSet, map[string]string{"model": "gpt-4o"}, &selected)
	if selected.Model != "gpt-4o" || selected.PlanID != "openai-main" {
		t.Fatalf("workbee.model.set = %+v, want the plan that offers the model", selected)
	}
	if !containsType(eventTypes(t, started, 0), eventWorkBeeModelChanged) {
		t.Fatal("workbee.model.set published no workbee.model.changed event")
	}
	var fetched client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelGet, nil, &fetched)
	if fetched != selected {
		t.Fatalf("workbee.model.get = %+v, want %+v", fetched, selected)
	}
	if _, err := started.client.Call(testContext(t), client.MethodWorkBeeModelSet, map[string]string{"model": "not-a-model"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("workbee.model.set of an unknown model error = %v, want invalid params", err)
	}

	var reset client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelSet, map[string]string{"model": ""}, &reset)
	if reset.Model != "" || reset.PlanID != "" {
		t.Fatalf("workbee.model.set of an empty model = %+v, want the selection reset", reset)
	}
}

// TestWorkBeeModelSelectionAcceptsAPlanQualifiedModel pins the "planID/modelID"
// form: two plans may declare the same model id, and the qualified form names
// the plan that should serve it.
func TestWorkBeeModelSelectionAcceptsAPlanQualifiedModel(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-a", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-b", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, nil)

	var selected client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelSet, map[string]string{"model": "plan-b/gpt-4o"}, &selected)
	if selected.Model != "plan-b/gpt-4o" || selected.PlanID != "plan-b" {
		t.Fatalf("workbee.model.set = %+v, want the plan the qualified model names", selected)
	}
	if _, err := started.client.Call(testContext(t), client.MethodWorkBeeModelSet, map[string]string{"model": "plan-a/banana"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("workbee.model.set of a qualified unknown model error = %v, want invalid params", err)
	}
}

// TestSubscriptionDeleteClearsTheWorkBeeSelection pins subscriptions.delete: the
// plan goes, and the model selection goes with it only when no enabled plan
// offers that model anymore.
func TestSubscriptionDeleteClearsTheWorkBeeSelection(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-a", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, nil)
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "plan-b", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "banana-model"}},
	}, nil)

	call(t, started, client.MethodWorkBeeModelSet, map[string]string{"model": "gpt-4o"}, nil)
	var result client.SubscriptionDeleteResult
	call(t, started, client.MethodSubscriptionsDelete, map[string]string{"id": "plan-b"}, &result)
	if !result.OK || result.ID != "plan-b" || result.WorkBeeModel != "gpt-4o" {
		t.Fatalf("subscriptions.delete of another plan = %+v, want the selection kept", result)
	}

	call(t, started, client.MethodSubscriptionsDelete, map[string]string{"id": "plan-a"}, &result)
	if result.WorkBeeModel != "" {
		t.Fatalf("subscriptions.delete = %+v, want the selection cleared", result)
	}
	var state client.WorkBeeModelState
	call(t, started, client.MethodWorkBeeModelGet, nil, &state)
	if state.Model != "" {
		t.Fatalf("workbee.model.get after delete = %+v, want no selection", state)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsDelete, map[string]string{"id": "plan-a"}); rpcCode(err) != codeNotFound {
		t.Fatalf("subscriptions.delete of a missing plan error = %v, want not found", err)
	}
}

// TestSubscriptionDiscoverFallsBackToV1Models pins subscriptions.discover: a
// provider that answers 404 on /models is asked on /v1/models, and the bearer
// credential is sent.
func TestSubscriptionDiscoverFallsBackToV1Models(t *testing.T) {
	started := startTestDaemon(t, nil)
	fake, server := newSubscriptionServer(t, http.StatusOK, `{"data":[{"id":"gpt-4o"},{"id":"gpt-4.1","context_length":128000}]}`)
	started.daemon.httpClient = server.Client()
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "gateway", Kind: client.SubscriptionKindCustom, BaseURL: server.URL,
		APIKey: testAPIKey, Models: []client.ModelInfo{{ID: "declared-model"}},
	}, nil)

	// /models is refused with a 404, which is what a gateway without it does.
	fake.refuse("/models", http.StatusNotFound)

	var models []client.ModelInfo
	call(t, started, client.MethodSubscriptionsDiscover, map[string]string{"planId": "gateway"}, &models)
	paths := fake.requestPaths()
	if len(paths) != 2 || paths[0] != "/models" || paths[1] != "/v1/models" {
		t.Fatalf("discovery paths = %v, want /models then /v1/models", paths)
	}
	if got := fake.header("Authorization"); got != "Bearer "+testAPIKey {
		t.Fatalf("discovery Authorization = %q, want the bearer credential", got)
	}
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	if strings.Join(ids, ",") != "declared-model,gpt-4o,gpt-4.1" {
		t.Fatalf("subscriptions.discover = %v, want the declared model kept and the discovered ones added", ids)
	}
	discovered, _ := subscriptionModelByID(models, "gpt-4.1")
	if discovered.ContextWindow != 128000 || discovered.PlanID != "gateway" {
		t.Fatalf("discovered model = %+v, want its advertised context window", discovered)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsDiscover, map[string]string{"planId": "ghost"}); rpcCode(err) != codeNotFound {
		t.Fatalf("subscriptions.discover of a missing plan error = %v, want not found", err)
	}
}

// TestSubscriptionDiscoverSpeaksEveryWireProtocol pins the authentication header
// of each protocol and the Gemini model name normalization.
func TestSubscriptionDiscoverSpeaksEveryWireProtocol(t *testing.T) {
	started := startTestDaemon(t, nil)

	anthropic, anthropicServer := newSubscriptionServer(t, http.StatusOK, `{"data":[{"id":"claude-sonnet-4","display_name":"Claude Sonnet 4"}]}`)
	started.daemon.httpClient = anthropicServer.Client()
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "anthropic-main", Kind: client.SubscriptionKindAnthropic, APIKey: testAPIKey,
		BaseURL: anthropicServer.URL + "/v1",
	}, nil)
	var models []client.ModelInfo
	call(t, started, client.MethodSubscriptionsDiscover, map[string]string{"planId": "anthropic-main"}, &models)
	if got := anthropic.header("x-api-key"); got != testAPIKey {
		t.Fatalf("anthropic discovery x-api-key = %q, want the credential", got)
	}
	if got := anthropic.header("anthropic-version"); got != anthropicVersion {
		t.Fatalf("anthropic discovery anthropic-version = %q, want %q", got, anthropicVersion)
	}
	if paths := anthropic.requestPaths(); len(paths) != 1 || paths[0] != "/v1/models" {
		t.Fatalf("anthropic discovery paths = %v, want a single /v1/models request", paths)
	}

	gemini, geminiServer := newSubscriptionServer(t, http.StatusOK, `{"models":[{"name":"models/gemini-2.5-pro","displayName":"Gemini 2.5 Pro","inputTokenLimit":1048576}]}`)
	started.daemon.httpClient = geminiServer.Client()
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "gemini-main", Kind: client.SubscriptionKindGemini, APIKey: testAPIKey,
		BaseURL: geminiServer.URL + "/v1beta",
	}, nil)
	models = nil
	call(t, started, client.MethodSubscriptionsDiscover, map[string]string{"planId": "gemini-main"}, &models)
	if got := gemini.header("x-goog-api-key"); got != testAPIKey {
		t.Fatalf("gemini discovery x-goog-api-key = %q, want the credential", got)
	}
	if len(models) != 1 {
		t.Fatalf("gemini discovery = %+v, want one model", models)
	}
	if models[0].ID != "gemini-2.5-pro" || models[0].DisplayName != "Gemini 2.5 Pro" || models[0].ContextWindow != 1048576 {
		t.Fatalf("gemini discovery model = %+v, want the models/ prefix stripped and its token limit read", models[0])
	}
}

// TestSubscriptionSettingsSurviveARestart pins the persistence of the plans and
// of the WorkBee selection, and proves the stored credential is still masked on
// the next start.
func TestSubscriptionSettingsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	socketDir := shortSocketDir(t)
	start := func() *testDaemon {
		return startTestDaemon(t, func(cfg *Config) {
			cfg.DataDir = dir
			cfg.SocketPath = filepath.Join(socketDir, testSocketName)
		})
	}

	first := start()
	call(t, first, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai-main", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, nil)
	call(t, first, client.MethodWorkBeeModelSet, map[string]string{"model": "gpt-4o"}, nil)
	if err := first.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	second := start()
	var plans []client.SubscriptionPlanInfo
	call(t, second, client.MethodSubscriptionsList, nil, &plans)
	if len(plans) != 1 || !plans[0].HasCredential || plans[0].CredentialPreview != "sk-...mnop" {
		t.Fatalf("subscriptions.list after restart = %+v, want the stored plan with a masked credential", plans)
	}
	var state client.WorkBeeModelState
	call(t, second, client.MethodWorkBeeModelGet, nil, &state)
	if state.Model != "gpt-4o" || state.PlanID != "openai-main" {
		t.Fatalf("workbee.model.get after restart = %+v, want the stored selection", state)
	}
	raw, err := json.Marshal(second.daemon.settings.Subscriptions())
	if err != nil {
		t.Fatalf("encode the stored plans: %v", err)
	}
	if !strings.Contains(string(raw), testAPIKey) {
		t.Fatal("the stored plan lost its credential, so the daemon could not call the provider")
	}
}

// TestSubscriptionMethodsStayOffTheAuthenticatedListener proves a paired device
// may read the plans but may never write one.
func TestSubscriptionMethodsStayOffTheAuthenticatedListener(t *testing.T) {
	started := startTestDaemon(t, nil)
	handler := started.daemon.RemoteHandler()
	for _, method := range []string{
		client.MethodSubscriptionsUpsert, client.MethodSubscriptionsImport,
		client.MethodSubscriptionsDelete, client.MethodSubscriptionsDiscover,
		client.MethodWorkBeeModelSet,
	} {
		if !remoteMethodMissing(t, handler, started, method) {
			t.Errorf("%s is served on the authenticated listener", method)
		}
	}
	for _, method := range []string{
		client.MethodSubscriptionsList, client.MethodSubscriptionsModels, client.MethodWorkBeeModelGet,
	} {
		if remoteMethodMissing(t, handler, started, method) {
			t.Errorf("%s is missing on the authenticated listener", method)
		}
	}
}

func TestConcurrentSubscriptionUpsertHasNoLostUpdates(t *testing.T) {
	started := startTestDaemon(t, nil)
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("plan-%02d", idx)
			_, err := started.client.UpsertSubscription(testContext(t), client.SubscriptionUpsertParams{
				ID:     id,
				Name:   "Plan " + id,
				Kind:   "openai",
				APIKey: fmt.Sprintf("sk-test-concurrent-key-%02d", idx),
				Models: []client.ModelInfo{{ID: "gpt-4o"}},
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent UpsertSubscription error: %v", err)
	}
	raw, err := started.client.Call(testContext(t), client.MethodSubscriptionsList, nil)
	if err != nil {
		t.Fatalf("subscriptions.list error: %v", err)
	}
	var plans []client.SubscriptionPlanInfo
	if err := json.Unmarshal(raw, &plans); err != nil {
		t.Fatalf("decode subscriptions.list: %v", err)
	}
	if len(plans) != workers {
		t.Fatalf("stored %d plans after %d concurrent upserts, want %d (lost update detected)", len(plans), workers, workers)
	}
}

// TestSubscriptionAuthTypeClassification pins the subscription-or-API-key
// classification of subscriptions.upsert: inference for plans that name no
// auth type, explicit values, coexistence of same-kind plans under different
// ids, preservation on an update that names none, and refusal of an unknown
// value.
func TestSubscriptionAuthTypeClassification(t *testing.T) {
	started := startTestDaemon(t, nil)

	var openai client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, &openai)
	if openai.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("openai upsert AuthType = %q, want api_key inferred from kind", openai.AuthType)
	}
	if len(openai.Models) != 1 || openai.Models[0].AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("openai models = %+v, want the model classified api_key", openai.Models)
	}

	var openaiKey client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai-api-key", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		AuthType: client.SubscriptionAuthTypeAPIKey, Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, &openaiKey)
	if openaiKey.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("openai-api-key upsert AuthType = %q, want api_key", openaiKey.AuthType)
	}

	var openaiSub client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai-subscription", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey,
		AuthType: client.SubscriptionAuthTypeSubscription, Models: []client.ModelInfo{{ID: "gpt-4o"}},
	}, &openaiSub)
	if openaiSub.AuthType != client.SubscriptionAuthTypeSubscription {
		t.Fatalf("openai-subscription upsert AuthType = %q, want subscription", openaiSub.AuthType)
	}

	var magpie client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "magpie-main", Kind: client.SubscriptionKindMagpie, BaseURL: "https://magpie.example/v1", APIKey: testAPIKey,
	}, &magpie)
	if magpie.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("magpie upsert AuthType = %q, want api_key inferred from the gateway kind", magpie.AuthType)
	}

	var copilot client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "copilot-main", Kind: client.SubscriptionKindCopilot, AccessToken: testAPIKey,
	}, &copilot)
	if copilot.AuthType != client.SubscriptionAuthTypeSubscription {
		t.Fatalf("copilot upsert AuthType = %q, want subscription inferred from kind", copilot.AuthType)
	}

	var plans []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsList, nil, &plans)
	if len(plans) != 5 {
		t.Fatalf("subscriptions.list = %+v, want the five plans stored side by side", plans)
	}
	for id, want := range map[string]string{
		"openai":              client.SubscriptionAuthTypeAPIKey,
		"openai-api-key":      client.SubscriptionAuthTypeAPIKey,
		"openai-subscription": client.SubscriptionAuthTypeSubscription,
	} {
		plan, ok := subscriptionByID(plans, id)
		if !ok || plan.AuthType != want {
			t.Errorf("stored plan %q = %+v, want AuthType %q", id, plan, want)
		}
	}

	var renamed client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "openai-subscription", Kind: client.SubscriptionKindOpenAI, Name: "OpenAI Subscription Renamed",
	}, &renamed)
	if renamed.AuthType != client.SubscriptionAuthTypeSubscription {
		t.Fatalf("renamed upsert AuthType = %q, want the stored subscription kept", renamed.AuthType)
	}

	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "bad-auth", Kind: client.SubscriptionKindOpenAI, APIKey: testAPIKey, AuthType: "oauth",
	}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("upsert with authType oauth error = %v, want invalid params", err)
	}
}

// TestSubscriptionImportAuthTypeDocuments pins the auth type spellings an
// imported document may carry and the Magpie gateway default, which is an API
// key, plus the scheme subscription kinds.
func TestSubscriptionImportAuthTypeDocuments(t *testing.T) {
	started := startTestDaemon(t, nil)

	var sub []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"id":"imported-sub","kind":"openai","apiKey":"` + testAPIKey + `","authType":"subscription","models":["gpt-4o"]}`,
	}, &sub)
	plan, ok := subscriptionByID(sub, "imported-sub")
	if !ok || plan.AuthType != client.SubscriptionAuthTypeSubscription {
		t.Fatalf("imported subscription = %+v, want AuthType subscription", plan)
	}

	var cat []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"id":"imported-key","kind":"openai","apiKey":"` + testAPIKey + `","category":"api_key","models":["gpt-4o"]}`,
	}, &cat)
	plan, ok = subscriptionByID(cat, "imported-key")
	if !ok || plan.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("imported category plan = %+v, want AuthType api_key", plan)
	}

	var gateway []client.SubscriptionPlanInfo
	call(t, started, client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"baseUrl":"https://magpie.example/base","apiKey":"` + testAPIKey + `","models":["group/workbee"]}`,
	}, &gateway)
	plan, ok = subscriptionByID(gateway, "magpie-magpie.example")
	if !ok || plan.AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("imported magpie configuration = %+v, want AuthType api_key", plan)
	}
	if len(plan.Models) != 1 || plan.Models[0].AuthType != client.SubscriptionAuthTypeAPIKey {
		t.Fatalf("magpie models = %+v, want the model classified api_key", plan.Models)
	}

	if _, err := started.client.Call(testContext(t), client.MethodSubscriptionsImport, map[string]string{
		"rawJson": `{"id":"bad-auth","kind":"openai","apiKey":"` + testAPIKey + `","authType":"oauth","models":["gpt-4o"]}`,
	}); err == nil {
		t.Fatal("import with authType oauth succeeded, want refusal")
	}
}

// TestSubscriptionPlanInfoDerivesAuthTypeForLegacyPlans pins that a plan
// persisted before the authType field existed (no normalization on load)
// still reports its inferred classification on every read model.
func TestSubscriptionPlanInfoDerivesAuthTypeForLegacyPlans(t *testing.T) {
	legacyKey := storedSubscriptionPlan{
		ID: "legacy-key", Kind: subscriptionKindOpenAI, BaseURL: "https://api.openai.com/v1",
		APIKey: testAPIKey, Enabled: true,
	}
	if got := subscriptionPlanInfo(legacyKey).AuthType; got != subscriptionAuthTypeAPIKey {
		t.Errorf("legacy api key plan AuthType = %q, want api_key", got)
	}
	legacyGateway := storedSubscriptionPlan{
		ID: "legacy-gateway", Kind: subscriptionKindMagpie, BaseURL: "https://magpie.example/v1",
		APIKey: testAPIKey, Enabled: true,
	}
	if got := subscriptionPlanInfo(legacyGateway).AuthType; got != subscriptionAuthTypeAPIKey {
		t.Errorf("legacy magpie plan AuthType = %q, want api_key", got)
	}
	model := subscriptionModelInfo(legacyGateway, storedModelDescriptor{ID: "group/workbee"})
	if model.AuthType != subscriptionAuthTypeAPIKey {
		t.Errorf("legacy magpie model AuthType = %q, want api_key", model.AuthType)
	}

	normalized, err := normalizeSubscriptionPlan(storedSubscriptionPlan{
		ID: "explicit", Kind: subscriptionKindOpenAI, APIKey: testAPIKey, AuthType: " Subscription ", Enabled: true,
	})
	if err != nil {
		t.Fatalf("normalize explicit authType: %v", err)
	}
	if normalized.AuthType != subscriptionAuthTypeSubscription {
		t.Errorf("normalized AuthType = %q, want subscription", normalized.AuthType)
	}
	if _, err := normalizeSubscriptionPlan(storedSubscriptionPlan{
		ID: "bad", Kind: subscriptionKindOpenAI, APIKey: testAPIKey, AuthType: "oauth", Enabled: true,
	}); err == nil {
		t.Error("normalize with authType oauth succeeded, want refusal")
	}
}

// TestSubscriptionSchemeKinds pins the three coding scheme kinds the daemon
// stores: each speaks the OpenAI wire protocol at its own default endpoint,
// classifies as a subscription, and answers to the spellings people write.
func TestSubscriptionSchemeKinds(t *testing.T) {
	started := startTestDaemon(t, nil)

	cases := []struct {
		planID  string
		kind    string
		baseURL string
		alias   string
	}{
		{"opencode-go", subscriptionKindOpenCodeGo, subscriptionOpenCodeGoBaseURL, "opencode-go"},
		{"command-code", subscriptionKindCommandCode, subscriptionCommandCodeBaseURL, "commandcode-plan"},
		{"openkodo", subscriptionKindOpenKodo, subscriptionOpenKodoBaseURL, "open-kodo"},
	}
	for _, testCase := range cases {
		t.Run(testCase.kind, func(t *testing.T) {
			if !validSubscriptionKind(testCase.kind) {
				t.Fatalf("kind %q is not a valid subscription kind", testCase.kind)
			}
			if got := subscriptionDefaultWireProtocol(testCase.kind); got != wireProtocolOpenAI {
				t.Errorf("default wire protocol = %q, want %q", got, wireProtocolOpenAI)
			}
			if got := subscriptionDefaultBaseURL(testCase.kind); got != testCase.baseURL {
				t.Errorf("default base url = %q, want %q", got, testCase.baseURL)
			}
			if got := inferSubscriptionAuthType(testCase.kind, testAPIKey, ""); got != subscriptionAuthTypeSubscription {
				t.Errorf("inferSubscriptionAuthType(%q) = %q, want subscription", testCase.kind, got)
			}
			if got := parseSubscriptionKind(testCase.alias); got != testCase.kind {
				t.Errorf("parseSubscriptionKind(%q) = %q, want %q", testCase.alias, got, testCase.kind)
			}

			var imported []client.SubscriptionPlanInfo
			call(t, started, client.MethodSubscriptionsImport, map[string]string{
				"rawJson": `{"id":"` + testCase.planID + `","kind":"` + testCase.alias + `","apiKey":"` + testAPIKey + `","models":["plan-model"]}`,
			}, &imported)
			plan, ok := subscriptionByID(imported, testCase.planID)
			if !ok {
				t.Fatalf("imported plan %q not found in %+v", testCase.planID, imported)
			}
			if plan.Kind != testCase.kind || plan.WireProtocol != wireProtocolOpenAI {
				t.Errorf("imported plan = %q/%q, want the scheme kind on the openai protocol", plan.Kind, plan.WireProtocol)
			}
			if plan.BaseURL != testCase.baseURL {
				t.Errorf("imported BaseURL = %q, want %q", plan.BaseURL, testCase.baseURL)
			}
			if plan.AuthType != client.SubscriptionAuthTypeSubscription {
				t.Errorf("imported AuthType = %q, want subscription", plan.AuthType)
			}
		})
	}
}
