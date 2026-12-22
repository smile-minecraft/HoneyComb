package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
)

// stubMethods registers echo handlers for the ACP and subscription methods and
// records every parameter payload the client sends.
func stubMethods(t *testing.T, results map[string]string) (*gateway.Server, map[string]json.RawMessage) {
	t.Helper()
	seen := map[string]json.RawMessage{}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	for method, result := range results {
		method := method
		payload := result
		handler := func(_ context.Context, params json.RawMessage) (any, error) {
			seen[method] = append(json.RawMessage(nil), params...)
			return json.RawMessage(payload), nil
		}
		if err := server.RegisterMethod(method, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", method, err)
		}
	}
	return server, seen
}

// TestStudioClientACPAndSubscriptionCalls pins the method names and payloads the
// client sends for the ACP and subscription methods, and the results it decodes.
func TestStudioClientACPAndSubscriptionCalls(t *testing.T) {
	server, seen := stubMethods(t, map[string]string{
		MethodSessionRename:         `{"id":"session-1","projectId":"proj-a","title":"Renamed","tier":"standard","running":false,"messageCount":2,"createdAt":"2025-03-04T09:30:00Z","updatedAt":"2025-03-04T09:31:00Z"}`,
		MethodSessionDelete:         `{"ok":true,"id":"session-1"}`,
		MethodACPList:               `[{"id":"claude","displayName":"Claude Code","command":"claude-code-acp","installed":true,"source":"builtin","custom":false,"standard":true}]`,
		MethodACPRegistrySearch:     `[{"id":"my-agent","displayName":"My Agent","command":"my-agent","installed":false,"source":"custom","custom":true,"standard":false}]`,
		MethodACPRegister:           `{"id":"my-agent","displayName":"My Agent","command":"my-agent","installed":true,"source":"custom","custom":true,"standard":false}`,
		MethodACPRemove:             `{"ok":true,"id":"my-agent"}`,
		MethodSubscriptionsList:     `[{"id":"openai-main","name":"OpenAI Main","kind":"openai","wireProtocol":"openai","baseUrl":"https://api.openai.com/v1","models":[{"id":"gpt-4o","displayName":"gpt-4o","planId":"openai-main","isGroup":false}],"enabled":true,"hasCredential":true,"credentialPreview":"sk-...abcd"}]`,
		MethodSubscriptionsUpsert:   `{"id":"openai-main","name":"OpenAI Main","kind":"openai","wireProtocol":"openai","baseUrl":"https://api.openai.com/v1","models":[],"enabled":true,"hasCredential":true,"credentialPreview":"sk-...abcd"}`,
		MethodSubscriptionsImport:   `[{"id":"magpie-host","name":"magpie-host","kind":"magpie","wireProtocol":"openai","baseUrl":"https://magpie.example","models":[],"enabled":true,"hasCredential":true,"credentialPreview":"configured"}]`,
		MethodSubscriptionsDelete:   `{"ok":true,"id":"openai-main","workbeeModel":""}`,
		MethodSubscriptionsDiscover: `[{"id":"gpt-4o","displayName":"gpt-4o","planId":"openai-main","contextWindow":128000,"isGroup":false}]`,
		MethodSubscriptionsModels:   `[{"id":"gpt-4o","displayName":"gpt-4o","planId":"openai-main","isGroup":false}]`,
		MethodWorkBeeModelGet:       `{"model":"gpt-4o","planId":"openai-main"}`,
		MethodWorkBeeModelSet:       `{"model":"gpt-4o","planId":"openai-main"}`,
	})
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	ctx := context.Background()

	renamed, err := api.RenameSession(ctx, SessionRename{SessionID: "session-1", Title: " Renamed "})
	if err != nil {
		t.Fatalf("RenameSession() error = %v", err)
	}
	if renamed.ID != "session-1" || renamed.Title != "Renamed" || renamed.MessageCount != 2 {
		t.Fatalf("RenameSession() = %+v, want the renamed session", renamed)
	}
	if got := string(seen[MethodSessionRename]); !strings.Contains(got, `"sessionId":"session-1"`) || !strings.Contains(got, `"title":" Renamed "`) {
		t.Fatalf("session.rename params = %s, want the session id and title", got)
	}
	deletedSession, err := api.DeleteSession(ctx, "session-1")
	if err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	if !deletedSession.OK || deletedSession.ID != "session-1" {
		t.Fatalf("DeleteSession() = %+v, want an acknowledgement", deletedSession)
	}
	if got := string(seen[MethodSessionDelete]); !strings.Contains(got, `"sessionId":"session-1"`) {
		t.Fatalf("session.delete params = %s, want the session id", got)
	}

	agents, err := api.ACPAgents(ctx)
	if err != nil {
		t.Fatalf("ACPAgents() error = %v", err)
	}
	if len(agents) != 1 || agents[0].ID != "claude" || !agents[0].Installed || !agents[0].Standard {
		t.Fatalf("ACPAgents() = %+v, want the claude entry", agents)
	}

	hits, err := api.ACPRegistrySearch(ctx, ACPRegistrySearchParams{
		Query: "my", Tags: []string{"custom"}, Category: "custom", InstalledOnly: true, Limit: 5,
	})
	if err != nil {
		t.Fatalf("ACPRegistrySearch() error = %v", err)
	}
	if len(hits) != 1 || !hits[0].Custom {
		t.Fatalf("ACPRegistrySearch() = %+v, want the custom agent", hits)
	}
	if got := string(seen[MethodACPRegistrySearch]); !strings.Contains(got, `"installedOnly":true`) || !strings.Contains(got, `"limit":5`) {
		t.Fatalf("acp.registry.search params = %s, want the search filters", got)
	}

	registered, err := api.ACPRegister(ctx, ACPCustomAgent{
		ID: "my-agent", DisplayName: "My Agent", Command: "my-agent", Args: []string{"--acp"},
		Env: map[string]string{"MY_AGENT_TOKEN": "secret"}, SupportsModelSelection: true,
	})
	if err != nil {
		t.Fatalf("ACPRegister() error = %v", err)
	}
	if registered.ID != "my-agent" || !registered.Custom {
		t.Fatalf("ACPRegister() = %+v, want the registered agent", registered)
	}
	if got := string(seen[MethodACPRegister]); !strings.Contains(got, `"supportsModelSelection":true`) || !strings.Contains(got, `"--acp"`) {
		t.Fatalf("acp.register params = %s, want the whole spec", got)
	}

	removed, err := api.ACPRemove(ctx, "my-agent")
	if err != nil {
		t.Fatalf("ACPRemove() error = %v", err)
	}
	if !removed.OK || removed.ID != "my-agent" {
		t.Fatalf("ACPRemove() = %+v, want an acknowledgement", removed)
	}
	if got := string(seen[MethodACPRemove]); !strings.Contains(got, `"id":"my-agent"`) {
		t.Fatalf("acp.remove params = %s, want the id", got)
	}

	plans, err := api.Subscriptions(ctx)
	if err != nil {
		t.Fatalf("Subscriptions() error = %v", err)
	}
	if len(plans) != 1 || !plans[0].HasCredential || plans[0].CredentialPreview != "sk-...abcd" {
		t.Fatalf("Subscriptions() = %+v, want the masked plan", plans)
	}

	stored, err := api.UpsertSubscription(ctx, SubscriptionUpsertParams{
		ID: "openai-main", Kind: SubscriptionKindOpenAI, APIKey: "sk-test-abcdefghijklmnop",
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	if stored.ID != "openai-main" || !stored.HasCredential {
		t.Fatalf("UpsertSubscription() = %+v, want the stored plan", stored)
	}
	if got := string(seen[MethodSubscriptionsUpsert]); !strings.Contains(got, `"apiKey":"sk-test-abcdefghijklmnop"`) {
		t.Fatalf("subscriptions.upsert params = %s, want the credential to reach the daemon", got)
	}

	imported, err := api.ImportSubscriptions(ctx, `{"baseUrl":"https://magpie.example","apiKey":"k"}`)
	if err != nil {
		t.Fatalf("ImportSubscriptions() error = %v", err)
	}
	if len(imported) != 1 || imported[0].Kind != SubscriptionKindMagpie {
		t.Fatalf("ImportSubscriptions() = %+v, want the imported plan", imported)
	}
	if got := string(seen[MethodSubscriptionsImport]); !strings.Contains(got, `"rawJson"`) {
		t.Fatalf("subscriptions.import params = %s, want the raw document", got)
	}

	discovered, err := api.DiscoverSubscriptionModels(ctx, "openai-main")
	if err != nil {
		t.Fatalf("DiscoverSubscriptionModels() error = %v", err)
	}
	if len(discovered) != 1 || discovered[0].ContextWindow != 128000 {
		t.Fatalf("DiscoverSubscriptionModels() = %+v, want the discovered model", discovered)
	}
	if got := string(seen[MethodSubscriptionsDiscover]); !strings.Contains(got, `"planId":"openai-main"`) {
		t.Fatalf("subscriptions.discover params = %s, want the plan id", got)
	}

	models, err := api.SubscriptionModels(ctx)
	if err != nil {
		t.Fatalf("SubscriptionModels() error = %v", err)
	}
	if len(models) != 1 || models[0].PlanID != "openai-main" {
		t.Fatalf("SubscriptionModels() = %+v, want the enabled models", models)
	}

	state, err := api.WorkBeeModel(ctx)
	if err != nil {
		t.Fatalf("WorkBeeModel() error = %v", err)
	}
	if state.Model != "gpt-4o" || state.PlanID != "openai-main" {
		t.Fatalf("WorkBeeModel() = %+v, want the selection", state)
	}
	selected, err := api.SetWorkBeeModel(ctx, "gpt-4o")
	if err != nil {
		t.Fatalf("SetWorkBeeModel() error = %v", err)
	}
	if selected.Model != "gpt-4o" {
		t.Fatalf("SetWorkBeeModel() = %+v, want the selection", selected)
	}
	if got := string(seen[MethodWorkBeeModelSet]); !strings.Contains(got, `"model":"gpt-4o"`) {
		t.Fatalf("workbee.model.set params = %s, want the model", got)
	}

	deleted, err := api.DeleteSubscription(ctx, "openai-main")
	if err != nil {
		t.Fatalf("DeleteSubscription() error = %v", err)
	}
	if !deleted.OK || deleted.ID != "openai-main" || deleted.WorkBeeModel != "" {
		t.Fatalf("DeleteSubscription() = %+v, want an acknowledgement", deleted)
	}
}

// TestStudioClientRejectsAnEmptyIDBeforeCalling proves the client refuses a call
// that names no agent or plan instead of sending an empty identifier.
func TestStudioClientRejectsAnEmptyIDBeforeCalling(t *testing.T) {
	server, seen := stubMethods(t, map[string]string{
		MethodACPList:               `[]`,
		MethodSessionRename:         `{}`,
		MethodSessionDelete:         `{"ok":true,"id":""}`,
		MethodACPRemove:             `{"ok":true,"id":""}`,
		MethodSubscriptionsDelete:   `{"ok":true,"id":"","workbeeModel":""}`,
		MethodSubscriptionsDiscover: `[]`,
	})
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	ctx := context.Background()

	if _, err := api.ACPRemove(ctx, "  "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ACPRemove() without an id = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.DeleteSubscription(ctx, ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("DeleteSubscription() without an id = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.DiscoverSubscriptionModels(ctx, ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("DiscoverSubscriptionModels() without a plan = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.RenameSession(ctx, SessionRename{SessionID: "  ", Title: "x"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("RenameSession() without an id = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.RenameSession(ctx, SessionRename{SessionID: "s1", Title: "  "}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("RenameSession() without a title = %v, want ErrInvalidConfig", err)
	}
	if _, err := api.DeleteSession(ctx, " "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("DeleteSession() without an id = %v, want ErrInvalidConfig", err)
	}
	if len(seen) != 0 {
		t.Fatalf("the daemon received %d calls, want none", len(seen))
	}
}

// TestModelInfoAcceptsPlainIDs proves a hand written plan document may list its
// models as plain ids.
func TestModelInfoAcceptsPlainIDs(t *testing.T) {
	var params struct {
		Models []ModelInfo `json:"models"`
	}
	raw := `{"models":["gpt-4o",{"id":"gpt-4.1","displayName":"GPT-4.1","contextWindow":128000,"isGroup":false}]}`
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if len(params.Models) != 2 {
		t.Fatalf("models = %+v, want two", params.Models)
	}
	if params.Models[0].ID != "gpt-4o" || params.Models[1].ContextWindow != 128000 {
		t.Fatalf("models = %+v, want the plain id and the object decoded", params.Models)
	}
	if err := json.Unmarshal([]byte(`{"models":[{"id":"x"}]}`), &params); err != nil {
		t.Fatalf("json.Unmarshal() of an object list error = %v", err)
	}
}
