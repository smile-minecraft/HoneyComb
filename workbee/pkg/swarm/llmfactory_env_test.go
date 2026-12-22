package swarm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// providerEnvVars lists every environment variable read by provider resolution.
var providerEnvVars = []string{
	WorkBeeModelEnv,
	WorkBeeProviderEnv,
	WorkBeeBaseURLEnv,
	WorkBeeAPIKeyEnv,
	WorkBeeExtraHeadersEnv,
	openAIAPIKeyEnv,
	openAIBaseURLEnv,
	anthropicAPIKeyEnv,
	anthropicBaseURLEnv,
	geminiAPIKeyEnv,
	geminiBaseURLEnv,
}

// clearProviderEnv removes every provider environment variable for the test and
// restores the previous values when it finishes.
func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, name := range providerEnvVars {
		name := name
		if value, ok := os.LookupEnv(name); ok {
			t.Cleanup(func() { _ = os.Setenv(name, value) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(name) })
		}
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
	}
}

// envCapturedRequest records what a fake provider received.
type envCapturedRequest struct {
	Path    string
	Headers http.Header
	Body    []byte
}

// startFakeProvider starts a fake provider that records one request and
// replies with the supplied SSE frames.
func startFakeProvider(t *testing.T, frames ...string) (*httptest.Server, <-chan envCapturedRequest) {
	t.Helper()
	captured := make(chan envCapturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		captured <- envCapturedRequest{Path: r.URL.Path, Headers: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, frame := range frames {
			_, _ = io.WriteString(w, frame)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	t.Cleanup(server.Close)
	return server, captured
}

// streamText sends one user turn through client and collects the answer text.
func streamText(t *testing.T, client llm.Client, model string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := client.Stream(ctx, llm.StreamRequest{
		Model:    model,
		Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hello")},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var text strings.Builder
	for event := range events {
		switch event.Kind {
		case llm.EventTextDelta:
			text.WriteString(event.Text)
		case llm.EventError:
			t.Fatalf("stream error: %v", event.Err)
		}
	}
	return text.String()
}

func TestWorkBeeEnvOpenAIOverridesClaudeModel(t *testing.T) {
	clearProviderEnv(t)

	const (
		workBeeKey = "workbee-test-secret-key"
		legacyKey  = "legacy-provider-key"
		model      = "claude-sonnet-4-5"
	)
	server, captured := startFakeProvider(t,
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n",
		"data: [DONE]\n\n",
	)

	t.Setenv(WorkBeeProviderEnv, "openai")
	t.Setenv(WorkBeeBaseURLEnv, server.URL)
	t.Setenv(WorkBeeAPIKeyEnv, workBeeKey)
	t.Setenv(WorkBeeExtraHeadersEnv, `{"X-WorkBee-Tenant":"tenant-1","X-WorkBee-Run":"run-7"}`)
	t.Setenv(openAIAPIKeyEnv, legacyKey)
	t.Setenv(openAIBaseURLEnv, "http://127.0.0.1:1/unused")
	t.Setenv(anthropicAPIKeyEnv, legacyKey)
	t.Setenv(anthropicBaseURLEnv, "http://127.0.0.1:1/unused")

	settings, err := ResolveProviderSettings(model)
	if err != nil {
		t.Fatalf("ResolveProviderSettings: %v", err)
	}
	if settings.Provider != llm.ProviderOpenAI {
		t.Errorf("Provider = %q, want %q even though the model name contains claude", settings.Provider, llm.ProviderOpenAI)
	}
	if settings.APIKey != workBeeKey {
		t.Errorf("APIKey = %q, want the WORKBEE_API_KEY value", settings.APIKey)
	}
	if settings.BaseURL != server.URL {
		t.Errorf("BaseURL = %q, want %q", settings.BaseURL, server.URL)
	}
	if !settings.FromEnv {
		t.Error("FromEnv = false, want true")
	}
	if got := settings.Headers.Get("X-WorkBee-Tenant"); got != "tenant-1" {
		t.Errorf("X-WorkBee-Tenant = %q, want tenant-1", got)
	}

	client, err := NewLLMClient(model)
	if err != nil {
		t.Fatalf("NewLLMClient: %v", err)
	}
	if got := streamText(t, client, model); got != "ok" {
		t.Errorf("streamed text = %q, want ok", got)
	}

	request := <-captured
	if request.Path != "/chat/completions" {
		t.Errorf("path = %q, want /chat/completions for an openai provider override", request.Path)
	}
	if got := request.Headers.Get("Authorization"); got != "Bearer "+workBeeKey {
		t.Errorf("Authorization = %q, want Bearer with the WORKBEE_API_KEY value", got)
	}
	if got := request.Headers.Get("x-api-key"); got != "" {
		t.Errorf("x-api-key = %q, want empty because the provider is openai", got)
	}
	if got := request.Headers.Get("X-WorkBee-Tenant"); got != "tenant-1" {
		t.Errorf("X-WorkBee-Tenant = %q, want tenant-1", got)
	}
	if got := request.Headers.Get("X-WorkBee-Run"); got != "run-7" {
		t.Errorf("X-WorkBee-Run = %q, want run-7", got)
	}

	var body struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body.Model != model {
		t.Errorf("body model = %q, want %q", body.Model, model)
	}
}

func TestWorkBeeEnvInvalidProviderErrorHidesKey(t *testing.T) {
	clearProviderEnv(t)

	const secretKey = "workbee-super-secret-key"
	t.Setenv(WorkBeeProviderEnv, "carrier-pigeon")
	t.Setenv(WorkBeeAPIKeyEnv, secretKey)
	t.Setenv(WorkBeeExtraHeadersEnv, `{"X-WorkBee-Tenant":"tenant-1"}`)

	if _, err := ResolveProviderSettings("claude-sonnet-4-5"); err == nil {
		t.Fatal("ResolveProviderSettings succeeded, want an unsupported provider error")
	} else if strings.Contains(err.Error(), secretKey) {
		t.Errorf("ResolveProviderSettings error %q leaks the API key", err)
	} else if !strings.Contains(err.Error(), "carrier-pigeon") {
		t.Errorf("ResolveProviderSettings error %q does not name the invalid provider", err)
	}

	if _, err := NewLLMClient("claude-sonnet-4-5"); err == nil {
		t.Fatal("NewLLMClient succeeded, want an unsupported provider error")
	} else if strings.Contains(err.Error(), secretKey) {
		t.Errorf("NewLLMClient error %q leaks the API key", err)
	}
}

func TestWorkBeeEnvInvalidHeadersErrorHidesKey(t *testing.T) {
	clearProviderEnv(t)

	const secretKey = "workbee-super-secret-key"
	cases := []struct {
		name string
		raw  string
	}{
		{name: "malformed json", raw: `{"X-WorkBee-Tenant":"` + secretKey},
		{name: "non object json", raw: `["` + secretKey + `"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearProviderEnv(t)
			t.Setenv(WorkBeeProviderEnv, "openai")
			t.Setenv(WorkBeeAPIKeyEnv, secretKey)
			t.Setenv(WorkBeeExtraHeadersEnv, tc.raw)

			if _, err := ResolveProviderSettings("claude-sonnet-4-5"); err == nil {
				t.Fatal("ResolveProviderSettings succeeded, want a header parse error")
			} else if strings.Contains(err.Error(), secretKey) {
				t.Errorf("ResolveProviderSettings error %q leaks the API key", err)
			} else if !strings.Contains(err.Error(), WorkBeeExtraHeadersEnv) {
				t.Errorf("ResolveProviderSettings error %q does not name %s", err, WorkBeeExtraHeadersEnv)
			}

			if _, err := NewLLMClient("claude-sonnet-4-5"); err == nil {
				t.Fatal("NewLLMClient succeeded, want a header parse error")
			} else if strings.Contains(err.Error(), secretKey) {
				t.Errorf("NewLLMClient error %q leaks the API key", err)
			}
		})
	}
}

func TestProviderEnvWithoutWorkBeeVarsKeepsLegacyBehavior(t *testing.T) {
	t.Run("claude model uses anthropic env", func(t *testing.T) {
		clearProviderEnv(t)
		const legacyKey = "legacy-anthropic-key"
		server, captured := startFakeProvider(t,
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		)
		t.Setenv(anthropicAPIKeyEnv, legacyKey)
		t.Setenv(anthropicBaseURLEnv, server.URL)

		settings, err := ResolveProviderSettings("claude-sonnet-4-5")
		if err != nil {
			t.Fatalf("ResolveProviderSettings: %v", err)
		}
		if settings.Provider != llm.ProviderAnthropic {
			t.Errorf("Provider = %q, want %q", settings.Provider, llm.ProviderAnthropic)
		}
		if settings.APIKey != legacyKey {
			t.Errorf("APIKey = %q, want the ANTHROPIC_API_KEY value", settings.APIKey)
		}
		if settings.BaseURL != server.URL {
			t.Errorf("BaseURL = %q, want %q", settings.BaseURL, server.URL)
		}
		if settings.FromEnv {
			t.Error("FromEnv = true, want false when no WORKBEE_* variable is set")
		}

		client, err := NewLLMClient("claude-sonnet-4-5")
		if err != nil {
			t.Fatalf("NewLLMClient: %v", err)
		}
		if got := streamText(t, client, "claude-sonnet-4-5"); got != "hi" {
			t.Errorf("streamed text = %q, want hi", got)
		}
		request := <-captured
		if request.Path != "/messages" {
			t.Errorf("path = %q, want /messages", request.Path)
		}
		if got := request.Headers.Get("x-api-key"); got != legacyKey {
			t.Errorf("x-api-key = %q, want the ANTHROPIC_API_KEY value", got)
		}
		if got := request.Headers.Get("Authorization"); got != "" {
			t.Errorf("Authorization = %q, want empty for anthropic", got)
		}
	})

	t.Run("openai model uses openai env", func(t *testing.T) {
		clearProviderEnv(t)
		const legacyKey = "legacy-openai-key"
		server, captured := startFakeProvider(t,
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"yo\"}}]}\n\n",
			"data: [DONE]\n\n",
		)
		t.Setenv(openAIAPIKeyEnv, legacyKey)
		t.Setenv(openAIBaseURLEnv, server.URL)

		settings, err := ResolveProviderSettings("gpt-4.1")
		if err != nil {
			t.Fatalf("ResolveProviderSettings: %v", err)
		}
		if settings.Provider != llm.ProviderOpenAI {
			t.Errorf("Provider = %q, want %q", settings.Provider, llm.ProviderOpenAI)
		}
		if settings.APIKey != legacyKey {
			t.Errorf("APIKey = %q, want the OPENAI_API_KEY value", settings.APIKey)
		}
		if settings.FromEnv {
			t.Error("FromEnv = true, want false when no WORKBEE_* variable is set")
		}

		client, err := NewLLMClient("gpt-4.1")
		if err != nil {
			t.Fatalf("NewLLMClient: %v", err)
		}
		if got := streamText(t, client, "gpt-4.1"); got != "yo" {
			t.Errorf("streamed text = %q, want yo", got)
		}
		request := <-captured
		if request.Path != "/chat/completions" {
			t.Errorf("path = %q, want /chat/completions", request.Path)
		}
		if got := request.Headers.Get("Authorization"); got != "Bearer "+legacyKey {
			t.Errorf("Authorization = %q, want Bearer with the OPENAI_API_KEY value", got)
		}
	})
}
