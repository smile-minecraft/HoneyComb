package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOpenAIClientTextStream(t *testing.T) {
	t.Parallel()

	server, captured := captureServer(t, []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"reasoning_content":"thinking"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"content":", world"}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
		dataFrame(`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":8,"prompt_tokens_details":{"cached_tokens":40}}}`),
		dataFrame("[DONE]"),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL, APIKey: "test-key"})
	events := streamEvents(t, client, StreamRequest{
		Model:  "gpt-4.1",
		System: "be terse",
		Messages: []Message{
			TextMessage(RoleUser, "say hi"),
			{Role: RoleAssistant, Blocks: []ContentBlock{
				ToolCallBlock(ToolCall{ID: "call_1", Name: "search", Arguments: json.RawMessage(`{"q":"x"}`)}),
			}},
			ToolResultMessage(ToolResult{CallID: "call_1", Content: "found"}),
		},
		Tools:     []ToolDef{{Name: "search", Description: "look up a document", Parameters: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 256,
	})

	request := <-captured
	if request.Path != "/chat/completions" {
		t.Errorf("path = %q, want /chat/completions", request.Path)
	}
	if got := request.Headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", got)
	}
	if got := request.Headers.Get("Accept"); got != "text/event-stream" {
		t.Errorf("Accept = %q, want text/event-stream", got)
	}
	if got := request.Headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	var body openAIRequest
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body.Model != "gpt-4.1" || !body.Stream || body.MaxTokens != 256 {
		t.Errorf("request = %+v, want model gpt-4.1 with stream and 256 max tokens", body)
	}
	if body.StreamOptions == nil || !body.StreamOptions.IncludeUsage {
		t.Error("stream_options.include_usage = false, want true")
	}
	if len(body.Messages) != 4 {
		t.Fatalf("messages = %d, want 4 (system, user, assistant, tool)", len(body.Messages))
	}
	if body.Messages[0].Role != "system" || body.Messages[0].Content != "be terse" {
		t.Errorf("message 0 = %+v, want the system prompt", body.Messages[0])
	}
	if body.Messages[1].Role != "user" || body.Messages[1].Content != "say hi" {
		t.Errorf("message 1 = %+v, want the user turn", body.Messages[1])
	}
	if body.Messages[2].Role != "assistant" || len(body.Messages[2].ToolCalls) != 1 {
		t.Fatalf("message 2 = %+v, want an assistant message with one tool call", body.Messages[2])
	}
	if call := body.Messages[2].ToolCalls[0]; call.ID != "call_1" || call.Function.Name != "search" || call.Function.Arguments != `{"q":"x"}` {
		t.Errorf("tool call = %+v, want call_1/search with its arguments", call)
	}
	if body.Messages[3].Role != "tool" || body.Messages[3].ToolCallID != "call_1" || body.Messages[3].Content != "found" {
		t.Errorf("message 3 = %+v, want the tool result", body.Messages[3])
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Function.Name != "search" {
		t.Errorf("tools = %+v, want one function tool named search", body.Tools)
	}

	if got := textOf(events); got != "Hello, world" {
		t.Errorf("text = %q, want %q", got, "Hello, world")
	}
	if got := thinkingOf(events); got != "thinking" {
		t.Errorf("thinking = %q, want %q", got, "thinking")
	}
	usage := usageOf(t, events)
	if usage.InputTokens != 120 || usage.CacheReadTokens != 40 || usage.OutputTokens != 8 {
		t.Errorf("usage = %+v, want 120 input, 40 cache read, 8 output", usage)
	}
	if got := doneOf(t, events); got != StopEndTurn {
		t.Errorf("stop reason = %q, want %q", got, StopEndTurn)
	}

	last := events[len(events)-1]
	if last.Kind != EventDone {
		t.Errorf("last event = %q, want done", last.Kind)
	}
	if prev := events[len(events)-2]; prev.Kind != EventUsage {
		t.Errorf("event before done = %q, want usage", prev.Kind)
	}
}

func TestOpenAIClientCachedTokensField(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"content":"x"}}]}`),
		dataFrame(`{"choices":[],"usage":{"prompt_tokens":200,"completion_tokens":5,"prompt_cache_hit_tokens":50}}`),
		dataFrame("[DONE]"),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	usage := usageOf(t, events)
	if usage.InputTokens != 200 || usage.CacheReadTokens != 50 || usage.OutputTokens != 5 {
		t.Errorf("usage = %+v, want 200 input, 50 cache read, 5 output", usage)
	}
}

func TestOpenAIClientToolCallFragments(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"search","arguments":"{\"q\":"}}]}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"honey\"}"}},{"index":1,"id":"call_b","type":"function","function":{"name":"exec","arguments":"{\"cmd\":"}}]}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"ls\"}"}}]}}]}`),
		dataFrame(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`),
		dataFrame("[DONE]"),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "use both tools")},
	})

	calls := assembleToolCalls(events)
	if len(calls) != 2 {
		t.Fatalf("tool calls = %d, want 2: %+v", len(calls), calls)
	}
	if calls[0].ID != "call_a" || calls[0].Name != "search" || calls[0].Args != `{"q":"honey"}` {
		t.Errorf("tool call 0 = %+v, want call_a/search with the honey query", calls[0])
	}
	if calls[1].ID != "call_b" || calls[1].Name != "exec" || calls[1].Args != `{"cmd":"ls"}` {
		t.Errorf("tool call 1 = %+v, want call_b/exec with the ls command", calls[1])
	}
	if got := doneOf(t, events); got != StopToolUse {
		t.Errorf("stop reason = %q, want %q", got, StopToolUse)
	}
}

func TestOpenAIClientStreamErrorEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"error":{"message":"model overloaded","type":"server_error"}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	err := errorOf(t, events)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("stream error = %v, want *APIError", err)
	}
	if apiErr.Provider != ProviderOpenAI || apiErr.Type != "server_error" || apiErr.Message != "model overloaded" {
		t.Errorf("APIError = %+v, want openai server_error from the stream", apiErr)
	}
	if events[len(events)-1].Kind != EventError {
		t.Errorf("last event = %q, want error", events[len(events)-1].Kind)
	}
}

func TestOpenAIClientMalformedChunk(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{dataFrame("not json")})

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	err := errorOf(t, events)
	if err == nil {
		t.Fatal("malformed chunk produced no error event")
	}
}

func TestOpenAIClientCancellation(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, dataFrame(`{"choices":[{"index":0,"delta":{"content":"partial"}}]}`))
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

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: server.URL})
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Stream(ctx, StreamRequest{
		Model:    "gpt-4.1",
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
}

func TestOpenAIClientInvalidRequest(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, Options{Provider: ProviderOpenAI, BaseURL: "http://127.0.0.1:1"})
	if _, err := client.Stream(context.Background(), StreamRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("Stream without a model = %v, want ErrInvalidRequest", err)
	}
	if _, err := client.Stream(context.Background(), StreamRequest{Model: "gpt-4.1"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("Stream without messages = %v, want ErrInvalidRequest", err)
	}
}

func TestOpenAIClientPlainTextErrorBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "bad gateway")
	}))
	t.Cleanup(server.Close)

	client := newTestClient(t, Options{
		Provider: ProviderOpenAI,
		BaseURL:  server.URL,
		Retry:    RetryPolicy{BaseDelay: time.Millisecond, Clock: newFakeClock()},
	})
	_, err := client.Stream(context.Background(), StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Stream error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Errorf("StatusCode = %d, want 502", apiErr.StatusCode)
	}
	if apiErr.Message != "bad gateway" {
		t.Errorf("Message = %q, want the raw response body", apiErr.Message)
	}
	if !apiErr.Retryable() {
		t.Error("Retryable() = false, want true for 502")
	}
}

func TestOpenAIClientReasoningFieldHint(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		field    string
		delta    string
		wantText string
	}{
		{
			name:     "default reasoning_content",
			delta:    `{"reasoning_content":"from content"}`,
			wantText: "from content",
		},
		{
			name:     "default reasoning fallback",
			delta:    `{"reasoning":"from reasoning"}`,
			wantText: "from reasoning",
		},
		{
			name:     "reasoning_content wins over reasoning",
			delta:    `{"reasoning_content":"primary","reasoning":"secondary"}`,
			wantText: "primary",
		},
		{
			name:     "hint selects a custom field",
			field:    "reasoning_text",
			delta:    `{"reasoning_text":"from hint","reasoning_content":"ignored"}`,
			wantText: "from hint",
		},
		{
			name:     "hint falls back when the field is absent",
			field:    "reasoning_text",
			delta:    `{"reasoning_content":"from content"}`,
			wantText: "from content",
		},
		{
			name:     "hint falls back when the field is empty",
			field:    "reasoning_text",
			delta:    `{"reasoning_text":"","reasoning":"from reasoning"}`,
			wantText: "from reasoning",
		},
		{
			name:     "hint ignores a non string field",
			field:    "reasoning_summary",
			delta:    `{"reasoning_summary":{"text":"nested"},"reasoning_content":"from content"}`,
			wantText: "from content",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server, _ := captureServer(t, []string{
				dataFrame(`{"choices":[{"index":0,"delta":` + tc.delta + `}]}`),
				dataFrame("[DONE]"),
			})

			client := newTestClient(t, Options{
				Provider:       ProviderOpenAI,
				BaseURL:        server.URL,
				ReasoningField: tc.field,
			})
			events := streamEvents(t, client, StreamRequest{
				Model:    "gpt-4.1",
				Messages: []Message{TextMessage(RoleUser, "think")},
			})

			if got := thinkingOf(events); got != tc.wantText {
				t.Errorf("thinking = %q, want %q", got, tc.wantText)
			}
		})
	}
}
