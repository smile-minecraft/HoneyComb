package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAnthropicClientMessageStream(t *testing.T) {
	t.Parallel()

	server, captured := captureServer(t, []string{
		eventFrame("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":30,"output_tokens":1,"cache_creation_input_tokens":100,"cache_read_input_tokens":200}}}`),
		eventFrame("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
		eventFrame("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"pondering"}}`),
		eventFrame("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
		eventFrame("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hi there"}}`),
		eventFrame("content_block_stop", `{"type":"content_block_stop","index":1}`),
		eventFrame("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"exec","input":{}}}`),
		eventFrame("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":"}}`),
		eventFrame("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"ls\"}"}}`),
		eventFrame("content_block_stop", `{"type":"content_block_stop","index":2}`),
		eventFrame("ping", `{"type":"ping"}`),
		eventFrame("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}`),
		eventFrame("message_stop", `{"type":"message_stop"}`),
	})

	client := newTestClient(t, Options{Provider: ProviderAnthropic, BaseURL: server.URL, APIKey: "test-key"})
	events := streamEvents(t, client, StreamRequest{
		Model:  "claude-sonnet-4-5",
		System: "be terse",
		Messages: []Message{
			TextMessage(RoleUser, "list files"),
			{Role: RoleAssistant, Blocks: []ContentBlock{
				TextBlock("running it"),
				ToolCallBlock(ToolCall{ID: "toolu_0", Name: "exec", Arguments: json.RawMessage(`{"cmd":"pwd"}`)}),
			}},
			ToolResultMessage(ToolResult{CallID: "toolu_0", Content: "/tmp", IsError: true}),
		},
		Tools: []ToolDef{{Name: "exec", Description: "run a command", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})

	request := <-captured
	if request.Path != "/messages" {
		t.Errorf("path = %q, want /messages", request.Path)
	}
	if got := request.Headers.Get("x-api-key"); got != "test-key" {
		t.Errorf("x-api-key = %q, want test-key", got)
	}
	if got := request.Headers.Get("anthropic-version"); got != anthropicVersion {
		t.Errorf("anthropic-version = %q, want %q", got, anthropicVersion)
	}
	if got := request.Headers.Get("Accept"); got != "text/event-stream" {
		t.Errorf("Accept = %q, want text/event-stream", got)
	}

	body := map[string]any{}
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body["model"] != "claude-sonnet-4-5" {
		t.Errorf("model = %v, want claude-sonnet-4-5", body["model"])
	}
	if got := body["max_tokens"]; got != float64(defaultAnthropicMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", got, defaultAnthropicMaxTokens)
	}
	if body["stream"] != true {
		t.Errorf("stream = %v, want true", body["stream"])
	}
	if body["system"] != "be terse" {
		t.Errorf("system = %v, want the system prompt", body["system"])
	}
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) != 3 {
		t.Fatalf("messages = %v, want three turns", body["messages"])
	}
	assistant, ok := messages[1].(map[string]any)
	if !ok || assistant["role"] != "assistant" {
		t.Fatalf("message 1 = %v, want an assistant turn", messages[1])
	}
	assistantBlocks, ok := assistant["content"].([]any)
	if !ok || len(assistantBlocks) != 2 {
		t.Fatalf("assistant content = %v, want a text block and a tool_use block", assistant["content"])
	}
	toolUse, ok := assistantBlocks[1].(map[string]any)
	if !ok || toolUse["type"] != "tool_use" || toolUse["id"] != "toolu_0" || toolUse["name"] != "exec" {
		t.Errorf("tool_use block = %v, want toolu_0/exec", assistantBlocks[1])
	}
	toolTurn, ok := messages[2].(map[string]any)
	if !ok || toolTurn["role"] != "user" {
		t.Fatalf("message 2 = %v, want tool results carried by a user turn", messages[2])
	}
	toolBlocks, ok := toolTurn["content"].([]any)
	if !ok || len(toolBlocks) != 1 {
		t.Fatalf("tool turn content = %v, want one tool_result block", toolTurn["content"])
	}
	toolResult, ok := toolBlocks[0].(map[string]any)
	if !ok || toolResult["type"] != "tool_result" || toolResult["tool_use_id"] != "toolu_0" || toolResult["content"] != "/tmp" || toolResult["is_error"] != true {
		t.Errorf("tool_result block = %v, want toolu_0 with the /tmp output", toolBlocks[0])
	}
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %v, want one declaration", body["tools"])
	}
	declared, ok := tools[0].(map[string]any)
	if !ok || declared["name"] != "exec" || declared["input_schema"] == nil {
		t.Errorf("tool declaration = %v, want exec with an input schema", tools[0])
	}

	if got := thinkingOf(events); got != "pondering" {
		t.Errorf("thinking = %q, want pondering", got)
	}
	if got := textOf(events); got != "Hi there" {
		t.Errorf("text = %q, want %q", got, "Hi there")
	}
	calls := assembleToolCalls(events)
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d, want 1: %+v", len(calls), calls)
	}
	if calls[0].Index != 2 || calls[0].ID != "toolu_1" || calls[0].Name != "exec" || calls[0].Args != `{"cmd":"ls"}` {
		t.Errorf("tool call = %+v, want toolu_1/exec with the streamed arguments", calls[0])
	}

	usage := usageOf(t, events)
	if usage.InputTokens != 330 || usage.CacheReadTokens != 200 || usage.CacheWriteTokens != 100 || usage.OutputTokens != 42 {
		t.Errorf("usage = %+v, want 330 input (30 uncached + 200 read + 100 written), 42 output", usage)
	}
	if got := doneOf(t, events); got != StopToolUse {
		t.Errorf("stop reason = %q, want %q", got, StopToolUse)
	}
	if events[len(events)-1].Kind != EventDone {
		t.Errorf("last event = %q, want done", events[len(events)-1].Kind)
	}
}

func TestAnthropicClientStreamWithoutStopEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":7,"output_tokens":1}}}`),
		eventFrame("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"cut"}}`),
		eventFrame("message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":9}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderAnthropic, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "cut" {
		t.Errorf("text = %q, want cut", got)
	}
	usage := usageOf(t, events)
	if usage.InputTokens != 7 || usage.OutputTokens != 9 {
		t.Errorf("usage = %+v, want 7 input and 9 output", usage)
	}
	if got := doneOf(t, events); got != StopMaxTokens {
		t.Errorf("stop reason = %q, want %q", got, StopMaxTokens)
	}
}

func TestAnthropicClientStreamErrorEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderAnthropic, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	var apiErr *APIError
	if err := errorOf(t, events); !errors.As(err, &apiErr) {
		t.Fatalf("stream error = %v, want *APIError", err)
	}
	if apiErr.Provider != ProviderAnthropic || apiErr.Type != "overloaded_error" || apiErr.Message != "Overloaded" {
		t.Errorf("APIError = %+v, want anthropic overloaded_error", apiErr)
	}
}

func TestAnthropicClientHTTPError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: must be positive"}}`))
	}))
	t.Cleanup(server.Close)

	client := newTestClient(t, Options{
		Provider: ProviderAnthropic,
		BaseURL:  server.URL,
		Retry:    RetryPolicy{BaseDelay: time.Millisecond, Clock: newFakeClock()},
	})
	_, err := client.Stream(context.Background(), StreamRequest{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Stream error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("StatusCode = %d, want 400", apiErr.StatusCode)
	}
	if apiErr.Type != "invalid_request_error" {
		t.Errorf("Type = %q, want invalid_request_error", apiErr.Type)
	}
	if apiErr.Message != "max_tokens: must be positive" {
		t.Errorf("Message = %q, want the provider message", apiErr.Message)
	}
}
