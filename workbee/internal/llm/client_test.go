package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNewClient(t *testing.T) {
	t.Parallel()

	t.Run("unsupported provider", func(t *testing.T) {
		t.Parallel()

		if _, err := NewClient(Options{Provider: "bedrock"}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("NewClient error = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("empty provider", func(t *testing.T) {
		t.Parallel()

		if _, err := NewClient(Options{}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("NewClient error = %v, want ErrInvalidRequest", err)
		}
	})

	cases := []struct {
		name         string
		provider     Provider
		wantBaseURL  string
		wantProvider Provider
	}{
		{
			name:         "openai defaults",
			provider:     ProviderOpenAI,
			wantBaseURL:  defaultOpenAIBaseURL,
			wantProvider: ProviderOpenAI,
		},
		{
			name:         "anthropic defaults",
			provider:     ProviderAnthropic,
			wantBaseURL:  defaultAnthropicBaseURL,
			wantProvider: ProviderAnthropic,
		},
		{
			name:         "gemini defaults",
			provider:     ProviderGemini,
			wantBaseURL:  defaultGeminiBaseURL,
			wantProvider: ProviderGemini,
		},
		{
			name:         "openai responses defaults",
			provider:     ProviderOpenAIResponses,
			wantBaseURL:  defaultOpenAIBaseURL,
			wantProvider: ProviderOpenAIResponses,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			client, err := NewClient(Options{Provider: tc.provider, BaseURL: "https://gateway.example/v1/"})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			if client.Provider() != tc.wantProvider {
				t.Errorf("Provider() = %q, want %q", client.Provider(), tc.wantProvider)
			}

			shared := transportOf(t, client)
			if shared.baseURL != "https://gateway.example/v1" {
				t.Errorf("baseURL = %q, want the override without a trailing slash", shared.baseURL)
			}
			if shared.client == nil {
				t.Error("default HTTP client was not set")
			}
			if shared.retry.MaxAttempts != DefaultRetryPolicy().MaxAttempts {
				t.Errorf("retry.MaxAttempts = %d, want the default policy", shared.retry.MaxAttempts)
			}

			defaults, err := NewClient(Options{Provider: tc.provider})
			if err != nil {
				t.Fatalf("NewClient with defaults: %v", err)
			}
			if got := transportOf(t, defaults).baseURL; got != tc.wantBaseURL {
				t.Errorf("default baseURL = %q, want %q", got, tc.wantBaseURL)
			}
		})
	}
}

func TestNewClientExtraHeaders(t *testing.T) {
	t.Parallel()

	headers := http.Header{}
	headers.Set("X-Tenant", "honeycomb")
	client, err := NewClient(Options{
		Provider: ProviderOpenAI,
		BaseURL:  "https://gateway.example/v1",
		APIKey:   "test-key",
		Headers:  headers,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	shared := transportOf(t, client)
	if got := shared.headers.Get("X-Tenant"); got != "honeycomb" {
		t.Errorf("X-Tenant = %q, want honeycomb", got)
	}
	if got := shared.headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", got)
	}
	if got := headers.Get("Authorization"); got != "" {
		t.Errorf("caller supplied headers were mutated: Authorization = %q", got)
	}
}

func TestNewClientResponsesAPIKey(t *testing.T) {
	t.Parallel()

	client, err := NewClient(Options{
		Provider: ProviderOpenAIResponses,
		BaseURL:  "https://gateway.example/v1/",
		APIKey:   "test-key",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, ok := client.(*responsesClient); !ok {
		t.Fatalf("client type = %T, want *responsesClient", client)
	}

	shared := transportOf(t, client)
	if shared.baseURL != "https://gateway.example/v1" {
		t.Errorf("baseURL = %q, want the override without a trailing slash", shared.baseURL)
	}
	if got := shared.headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", got)
	}
}

func TestNewClientReasoningFieldOption(t *testing.T) {
	t.Parallel()

	client, err := NewClient(Options{
		Provider:       ProviderOpenAI,
		BaseURL:        "https://gateway.example/v1",
		ReasoningField: "reasoning_text",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	typed, ok := client.(*openAIClient)
	if !ok {
		t.Fatalf("client type = %T, want *openAIClient", client)
	}
	if typed.reasoningField != "reasoning_text" {
		t.Errorf("reasoningField = %q, want reasoning_text", typed.reasoningField)
	}
}

// transportOf exposes the shared transport of a concrete client.
func transportOf(t *testing.T, client Client) *transport {
	t.Helper()
	switch typed := client.(type) {
	case *openAIClient:
		return typed.transport
	case *responsesClient:
		return typed.transport
	case *anthropicClient:
		return typed.transport
	case *geminiClient:
		return typed.transport
	default:
		t.Fatalf("unexpected client type %T", client)
		return nil
	}
}

func TestStreamCancellationAcrossProviders(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		provider   Provider
		model      string
		firstFrame string
	}{
		{
			name:       "anthropic",
			provider:   ProviderAnthropic,
			model:      "claude-sonnet-4-5",
			firstFrame: eventFrame("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`),
		},
		{
			name:       "gemini",
			provider:   ProviderGemini,
			model:      "gemini-2.5-flash",
			firstFrame: dataFrame(`{"candidates":[{"content":{"parts":[{"text":"partial"}],"role":"model"},"index":0}]}`),
		},
		{
			name:       "openai responses",
			provider:   ProviderOpenAIResponses,
			model:      "gpt-5",
			firstFrame: eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial"}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.firstFrame)
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(server.Close)
			t.Cleanup(func() { close(release) })

			client := newTestClient(t, Options{Provider: tc.provider, BaseURL: server.URL})
			ctx, cancel := context.WithCancel(context.Background())
			stream, err := client.Stream(ctx, StreamRequest{
				Model:    tc.model,
				Messages: []Message{TextMessage(RoleUser, "hi")},
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}

			select {
			case ev := <-stream:
				if ev.Kind != EventTextDelta || ev.Text != "partial" {
					t.Fatalf("first event = %+v, want a text delta", ev)
				}
			case <-time.After(streamTimeout):
				t.Fatal("first event did not arrive")
			}

			cancel()

			deadline := time.After(streamTimeout)
			for {
				select {
				case _, ok := <-stream:
					if !ok {
						if ctx.Err() == nil {
							t.Fatal("channel closed without a cancellation")
						}
						return
					}
				case <-deadline:
					t.Fatal("stream did not close after cancellation")
				}
			}
		})
	}
}

func TestAPIErrorFormatting(t *testing.T) {
	t.Parallel()

	err := &APIError{
		Provider:   ProviderAnthropic,
		StatusCode: http.StatusTooManyRequests,
		Type:       "rate_limit_error",
		Message:    "slow down",
	}
	want := "llm: anthropic: status 429: rate_limit_error: slow down"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !err.Retryable() {
		t.Error("Retryable() = false, want true for 429")
	}

	stream := &APIError{Provider: ProviderGemini, Message: "overloaded"}
	if got := stream.Error(); got != "llm: gemini: overloaded" {
		t.Errorf("Error() = %q, want %q", got, "llm: gemini: overloaded")
	}
	if stream.Retryable() {
		t.Error("Retryable() = true, want false without a status code")
	}
}

func TestTruncateString(t *testing.T) {
	t.Parallel()

	if got := truncateString("short", 32); got != "short" {
		t.Errorf("truncateString = %q, want the original string", got)
	}
	if got := truncateString("0123456789", 4); got != "0123..." {
		t.Errorf("truncateString = %q, want 0123...", got)
	}
	// The escaped runes keep this source ASCII while exercising multi byte
	// rune boundaries.
	if got := truncateString("h\u00e9llo w\u00f6rld", 2); got != "h..." {
		t.Errorf("truncateString = %q, want the rune safe prefix h...", got)
	}
}
