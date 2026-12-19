package agent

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
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// capturedModelRequest records one request a fake provider answered.
type capturedModelRequest struct {
	Path          string
	Model         string
	Authorization string
}

// fakeModelServer answers OpenAI-compatible streams with one text reply and
// records every request it receives.
type fakeModelServer struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []capturedModelRequest
}

// newFakeModelServer starts a fake provider that replies with text.
func newFakeModelServer(t *testing.T, text string) *fakeModelServer {
	t.Helper()
	fake := &fakeModelServer{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		fake.mu.Lock()
		fake.requests = append(fake.requests, capturedModelRequest{
			Path:          r.URL.Path,
			Model:         body.Model,
			Authorization: r.Header.Get("Authorization"),
		})
		fake.mu.Unlock()

		payload, err := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]string{"content": text},
				"finish_reason": "stop",
			}},
		})
		if err != nil {
			t.Errorf("encode reply: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+string(payload)+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// Requests returns the requests the server answered.
func (f *fakeModelServer) Requests() []capturedModelRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]capturedModelRequest(nil), f.requests...)
}

// streamText runs one request against client and returns the concatenated text.
func streamText(t *testing.T, client llm.Client, model string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	events, err := client.Stream(ctx, llm.StreamRequest{
		Model:    model,
		Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "say hello")},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var text strings.Builder
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return text.String()
			}
			switch event.Kind {
			case llm.EventTextDelta:
				text.WriteString(event.Text)
			case llm.EventError:
				t.Fatalf("stream error: %v", event.Err)
			}
		case <-ctx.Done():
			t.Fatal("stream did not close before the deadline")
			return text.String()
		}
	}
}

// selectorCatalog builds a catalog with an OpenAI plan, a Magpie plan and one
// disabled plan.
func selectorCatalog(t *testing.T, openaiURL, magpieURL string) *llm.SubscriptionCatalog {
	t.Helper()
	catalog := llm.NewSubscriptionCatalog()
	plans := []llm.SubscriptionPlan{
		{
			ID:      "openai-main",
			Name:    "OpenAI Token Plan",
			Kind:    llm.SubscriptionOpenAI,
			BaseURL: openaiURL + "/v1",
			APIKey:  "sk-openai",
			Enabled: true,
			Models:  []llm.ModelDescriptor{{ID: "gpt-4o"}},
		},
		{
			ID:      "magpie-main",
			Name:    "Magpie",
			Kind:    llm.SubscriptionMagpie,
			BaseURL: magpieURL + "/v1",
			APIKey:  "magpie-key",
			Enabled: true,
			Models:  []llm.ModelDescriptor{{ID: "group/workbee"}, {ID: "gpt-4o-mini"}},
		},
		{
			ID:      "retired-plan",
			Kind:    llm.SubscriptionOpenAI,
			APIKey:  "sk-retired",
			Enabled: false,
			Models:  []llm.ModelDescriptor{{ID: "retired-model"}},
		},
	}
	for _, plan := range plans {
		if err := catalog.Upsert(plan); err != nil {
			t.Fatalf("Upsert(%s): %v", plan.ID, err)
		}
	}
	return catalog
}

func TestNewModelSelectorRequiresCatalog(t *testing.T) {
	t.Parallel()

	if _, err := NewModelSelector(nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewModelSelector(nil) error = %v, want ErrInvalidConfig", err)
	}

	var selector *ModelSelector
	if _, _, err := selector.Select("gpt-4o"); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("nil selector Select error = %v, want ErrInvalidConfig", err)
	}
	if _, _, ok := selector.Current(); ok {
		t.Error("nil selector Current reported a selection")
	}
	if models := selector.Models(); len(models) != 0 {
		t.Errorf("nil selector Models = %d, want none", len(models))
	}
	if plans := selector.Plans(); len(plans) != 0 {
		t.Errorf("nil selector Plans = %d, want none", len(plans))
	}
	if _, err := selector.Apply(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("nil selector Apply error = %v, want ErrInvalidConfig", err)
	}
}

func TestModelSelectorSelectsImportedModels(t *testing.T) {
	t.Parallel()

	openaiServer := newFakeModelServer(t, "hello from OpenAI")
	magpieServer := newFakeModelServer(t, "hello from Magpie")
	catalog := selectorCatalog(t, openaiServer.server.URL, magpieServer.server.URL)

	selector, err := NewModelSelector(catalog)
	if err != nil {
		t.Fatalf("NewModelSelector: %v", err)
	}

	if len(selector.Plans()) != 3 {
		t.Errorf("Plans() = %d, want the 3 imported plans", len(selector.Plans()))
	}
	models := selector.Models()
	// Plans are ordered by ID, so the magpie-main models come first.
	wantModels := []string{"group/workbee", "gpt-4o-mini", "gpt-4o"}
	if len(models) != len(wantModels) {
		t.Fatalf("Models() = %d, want %d enabled models", len(models), len(wantModels))
	}
	for index, want := range wantModels {
		if models[index].ID != want {
			t.Errorf("Models()[%d] = %q, want %q", index, models[index].ID, want)
		}
	}
	if _, _, ok := selector.Current(); ok {
		t.Error("Current() reported a selection before Select")
	}

	model, client, err := selector.Select("gpt-4o")
	if err != nil {
		t.Fatalf("Select(gpt-4o): %v", err)
	}
	if model.ID != "gpt-4o" || model.PlanID != "openai-main" || model.PlanName != "OpenAI Token Plan" {
		t.Errorf("selected model = %+v, want gpt-4o of the OpenAI plan", model)
	}
	if client.Provider() != llm.ProviderOpenAI {
		t.Errorf("client provider = %q, want %q", client.Provider(), llm.ProviderOpenAI)
	}
	if got := streamText(t, client, model.ID); got != "hello from OpenAI" {
		t.Errorf("streamed text = %q, want %q", got, "hello from OpenAI")
	}
	requests := openaiServer.Requests()
	if len(requests) != 1 {
		t.Fatalf("OpenAI server requests = %d, want 1", len(requests))
	}
	if requests[0].Path != "/v1/chat/completions" || requests[0].Model != "gpt-4o" {
		t.Errorf("OpenAI request = %+v, want /v1/chat/completions for gpt-4o", requests[0])
	}
	if requests[0].Authorization != "Bearer sk-openai" {
		t.Errorf("OpenAI Authorization = %q, want the plan key", requests[0].Authorization)
	}
	if len(magpieServer.Requests()) != 0 {
		t.Errorf("Magpie server requests = %d, want none before a Magpie model is selected", len(magpieServer.Requests()))
	}

	groupModel, groupClient, err := selector.Select("group/workbee")
	if err != nil {
		t.Fatalf("Select(group/workbee): %v", err)
	}
	if !groupModel.IsGroup || groupModel.Kind != llm.SubscriptionMagpie || groupModel.PlanID != "magpie-main" {
		t.Errorf("selected group model = %+v, want a Magpie group descriptor", groupModel)
	}
	if got := streamText(t, groupClient, groupModel.ID); got != "hello from Magpie" {
		t.Errorf("streamed text = %q, want %q", got, "hello from Magpie")
	}
	magpieRequests := magpieServer.Requests()
	if len(magpieRequests) != 1 {
		t.Fatalf("Magpie server requests = %d, want 1", len(magpieRequests))
	}
	if magpieRequests[0].Authorization != "Bearer magpie-key" || magpieRequests[0].Model != "group/workbee" {
		t.Errorf("Magpie request = %+v, want the plan key and the group model", magpieRequests[0])
	}

	currentModel, currentClient, ok := selector.Current()
	if !ok {
		t.Fatal("Current() reported no selection after Select")
	}
	if currentModel.ID != "group/workbee" || currentClient.Provider() != llm.ProviderOpenAI {
		t.Errorf("Current() = %+v/%q, want the last selection", currentModel, currentClient.Provider())
	}

	for _, modelID := range []string{"missing-model", "retired-model", " "} {
		if _, _, err := selector.Select(modelID); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Select(%q) error = %v, want ErrInvalidConfig", modelID, err)
		}
	}
	kept, _, ok := selector.Current()
	if !ok || kept.ID != "group/workbee" {
		t.Errorf("Current() after a failed Select = %+v, want the previous selection kept", kept)
	}
}

func TestModelSelectorApply(t *testing.T) {
	t.Parallel()

	openaiServer := newFakeModelServer(t, "unused")
	magpieServer := newFakeModelServer(t, "unused")
	catalog := selectorCatalog(t, openaiServer.server.URL, magpieServer.server.URL)
	selector, err := NewModelSelector(catalog)
	if err != nil {
		t.Fatalf("NewModelSelector: %v", err)
	}

	env := newTestEnv(t)
	base := env.config(t, protocol.RoleWorker, newScriptedClient())
	base.LLM = nil
	base.Catalog = nil
	base.Model = ""

	if _, err := selector.Apply(base); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Apply without a selection error = %v, want ErrInvalidConfig", err)
	}

	selected, _, err := selector.Select("gpt-4o")
	if err != nil {
		t.Fatalf("Select(gpt-4o): %v", err)
	}
	applied, err := selector.Apply(base)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if applied.Model != selected.ID {
		t.Errorf("applied Model = %q, want %q", applied.Model, selected.ID)
	}
	if applied.LLM == nil || applied.LLM.Provider() != llm.ProviderOpenAI {
		t.Errorf("applied LLM = %v, want an OpenAI protocol client for the selected model", applied.LLM)
	}
	if applied.Catalog != catalog {
		t.Error("applied Catalog = nil, want the selector catalog")
	}
	if _, err := applied.normalized(); err != nil {
		t.Errorf("normalized() of the applied config error = %v, want the selection to be usable", err)
	}
}

func TestConfigResolvesModelFromCatalog(t *testing.T) {
	t.Parallel()

	openaiServer := newFakeModelServer(t, "unused")
	magpieServer := newFakeModelServer(t, "unused")
	catalog := selectorCatalog(t, openaiServer.server.URL, magpieServer.server.URL)

	t.Run("catalog builds the client", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
		cfg.LLM = nil
		cfg.Catalog = catalog
		cfg.Model = "group/workbee"

		normalized, err := cfg.normalized()
		if err != nil {
			t.Fatalf("normalized: %v", err)
		}
		if normalized.LLM == nil {
			t.Fatal("normalized LLM = nil, want a client resolved from the catalog")
		}
		if normalized.LLM.Provider() != llm.ProviderOpenAI {
			t.Errorf("normalized LLM provider = %q, want %q", normalized.LLM.Provider(), llm.ProviderOpenAI)
		}
		if normalized.Model != "group/workbee" {
			t.Errorf("normalized Model = %q, want the requested model", normalized.Model)
		}
	})

	t.Run("unknown model is rejected", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
		cfg.LLM = nil
		cfg.Catalog = catalog
		cfg.Model = "missing-model"

		if _, err := cfg.normalized(); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("normalized error = %v, want ErrInvalidConfig", err)
		} else if !strings.Contains(err.Error(), "resolve model") {
			t.Errorf("normalized error = %q, want it to mention the failed resolution", err)
		}
	})

	t.Run("explicit client wins over the catalog", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		client := newScriptedClient()
		cfg := env.config(t, protocol.RoleWorker, client)
		cfg.Catalog = catalog
		cfg.Model = "gpt-4o"

		normalized, err := cfg.normalized()
		if err != nil {
			t.Fatalf("normalized: %v", err)
		}
		if normalized.LLM != client {
			t.Errorf("normalized LLM = %v, want the caller supplied client kept", normalized.LLM)
		}
	})

	t.Run("no client and no catalog still fails", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
		cfg.LLM = nil

		if _, err := cfg.normalized(); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("normalized error = %v, want ErrInvalidConfig", err)
		} else if !strings.Contains(err.Error(), "llm client is required") {
			t.Errorf("normalized error = %q, want the existing required client message", err)
		}
	})
}

func TestModelSelectorConcurrentSelect(t *testing.T) {
	t.Parallel()

	openaiServer := newFakeModelServer(t, "unused")
	magpieServer := newFakeModelServer(t, "unused")
	catalog := selectorCatalog(t, openaiServer.server.URL, magpieServer.server.URL)
	selector, err := NewModelSelector(catalog)
	if err != nil {
		t.Fatalf("NewModelSelector: %v", err)
	}

	modelIDs := []string{"gpt-4o", "group/workbee", "gpt-4o-mini"}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < 20; round++ {
				modelID := modelIDs[(worker+round)%len(modelIDs)]
				model, client, err := selector.Select(modelID)
				if err != nil {
					t.Errorf("Select(%q): %v", modelID, err)
					return
				}
				if model.ID != modelID || client == nil {
					t.Errorf("Select(%q) = %+v, want the requested model and a client", modelID, model)
					return
				}
				if _, _, ok := selector.Current(); !ok {
					t.Error("Current() reported no selection after Select")
					return
				}
				_ = selector.Models()
				_ = selector.Plans()
			}
		}(worker)
	}
	wg.Wait()
}

func TestConfigNormalizedStripsPlanPrefixFromModelID(t *testing.T) {
	t.Parallel()

	srv := newFakeModelServer(t, "ok")
	catalog := llm.NewSubscriptionCatalog()
	if err := catalog.Upsert(llm.SubscriptionPlan{
		ID:      "aaa-first",
		Kind:    llm.SubscriptionOpenAI,
		BaseURL: srv.server.URL + "/v1",
		APIKey:  "sk-1",
		Enabled: true,
		Models:  []llm.ModelDescriptor{{ID: "shared-model"}},
	}); err != nil {
		t.Fatalf("Upsert first: %v", err)
	}
	if err := catalog.Upsert(llm.SubscriptionPlan{
		ID:      "zzz-second",
		Kind:    llm.SubscriptionOpenAI,
		BaseURL: srv.server.URL + "/v1",
		APIKey:  "sk-2",
		Enabled: true,
		Models:  []llm.ModelDescriptor{{ID: "shared-model"}},
	}); err != nil {
		t.Fatalf("Upsert second: %v", err)
	}

	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.LLM = nil
	cfg.Catalog = catalog
	cfg.Model = "zzz-second/shared-model"

	norm, err := cfg.normalized()
	if err != nil {
		t.Fatalf("normalized() error: %v", err)
	}
	if norm.Model != "shared-model" {
		t.Fatalf("normalized Model = %q, want stripped %q", norm.Model, "shared-model")
	}
}
