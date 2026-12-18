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

func TestGeminiClientContentStream(t *testing.T) {
	t.Parallel()

	server, captured := captureServer(t, []string{
		dataFrame(`{"candidates":[{"content":{"parts":[{"text":"pondering","thought":true},{"text":"Hello"}],"role":"model"},"index":0}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":2,"cachedContentTokenCount":4}}`),
		dataFrame(`{"candidates":[{"content":{"parts":[{"text":" world"}],"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":5,"cachedContentTokenCount":4}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderGemini, BaseURL: server.URL, APIKey: "test-key"})
	events := streamEvents(t, client, StreamRequest{
		Model:  "gemini-2.5-flash",
		System: "be terse",
		Messages: []Message{
			TextMessage(RoleUser, "list files"),
			{Role: RoleAssistant, Blocks: []ContentBlock{
				ToolCallBlock(ToolCall{ID: "call_0", Name: "exec", Arguments: json.RawMessage(`{"cmd":"pwd"}`)}),
			}},
			ToolResultMessage(ToolResult{CallID: "call_0", Content: "/tmp"}),
		},
		Tools:     []ToolDef{{Name: "exec", Description: "run a command", Parameters: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 128,
	})

	request := <-captured
	if request.Path != "/models/gemini-2.5-flash:streamGenerateContent" {
		t.Errorf("path = %q, want the streamGenerateContent endpoint", request.Path)
	}
	if request.Query != "alt=sse" {
		t.Errorf("query = %q, want alt=sse", request.Query)
	}
	if got := request.Headers.Get("x-goog-api-key"); got != "test-key" {
		t.Errorf("x-goog-api-key = %q, want test-key", got)
	}

	body := map[string]any{}
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	system, ok := body["systemInstruction"].(map[string]any)
	if !ok {
		t.Fatalf("systemInstruction = %v, want an instruction object", body["systemInstruction"])
	}
	systemParts, ok := system["parts"].([]any)
	if !ok || len(systemParts) != 1 {
		t.Fatalf("systemInstruction.parts = %v, want one part", system["parts"])
	}
	if part, ok := systemParts[0].(map[string]any); !ok || part["text"] != "be terse" {
		t.Errorf("systemInstruction part = %v, want the system prompt", systemParts[0])
	}
	contents, ok := body["contents"].([]any)
	if !ok || len(contents) != 3 {
		t.Fatalf("contents = %v, want three turns", body["contents"])
	}
	modelTurn, ok := contents[1].(map[string]any)
	if !ok || modelTurn["role"] != "model" {
		t.Fatalf("contents[1] = %v, want the model turn", contents[1])
	}
	modelParts, ok := modelTurn["parts"].([]any)
	if !ok || len(modelParts) != 1 {
		t.Fatalf("model turn parts = %v, want one functionCall part", modelTurn["parts"])
	}
	functionCall, ok := modelParts[0].(map[string]any)
	if !ok {
		t.Fatalf("model part = %v, want a functionCall part", modelParts[0])
	}
	call, ok := functionCall["functionCall"].(map[string]any)
	if !ok || call["name"] != "exec" {
		t.Errorf("functionCall = %v, want exec", functionCall["functionCall"])
	}
	resultTurn, ok := contents[2].(map[string]any)
	if !ok || resultTurn["role"] != "user" {
		t.Fatalf("contents[2] = %v, want the tool results in a user turn", contents[2])
	}
	resultParts, ok := resultTurn["parts"].([]any)
	if !ok || len(resultParts) != 1 {
		t.Fatalf("result turn parts = %v, want one functionResponse part", resultTurn["parts"])
	}
	resultPart, ok := resultParts[0].(map[string]any)
	if !ok {
		t.Fatalf("result part = %v, want a functionResponse part", resultParts[0])
	}
	response, ok := resultPart["functionResponse"].(map[string]any)
	if !ok {
		t.Fatalf("functionResponse = %v, want a response object", resultPart["functionResponse"])
	}
	if response["name"] != "exec" {
		t.Errorf("functionResponse.name = %v, want the tool name resolved from the call ID", response["name"])
	}
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %v, want one tool group", body["tools"])
	}
	generationConfig, ok := body["generationConfig"].(map[string]any)
	if !ok || generationConfig["maxOutputTokens"] != float64(128) {
		t.Errorf("generationConfig = %v, want maxOutputTokens 128", body["generationConfig"])
	}

	if got := thinkingOf(events); got != "pondering" {
		t.Errorf("thinking = %q, want pondering", got)
	}
	if got := textOf(events); got != "Hello world" {
		t.Errorf("text = %q, want %q", got, "Hello world")
	}
	usage := usageOf(t, events)
	if usage.InputTokens != 12 || usage.CacheReadTokens != 4 || usage.OutputTokens != 5 {
		t.Errorf("usage = %+v, want 12 input, 4 cache read, 5 output", usage)
	}
	if got := doneOf(t, events); got != StopEndTurn {
		t.Errorf("stop reason = %q, want %q", got, StopEndTurn)
	}
}

func TestGeminiClientFunctionCallStream(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"exec","args":{"cmd":"ls"}}},{"functionCall":{"name":"search","args":{"q":"honey"}}}],"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":9}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderGemini, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{TextMessage(RoleUser, "run the tools")},
	})

	calls := assembleToolCalls(events)
	if len(calls) != 2 {
		t.Fatalf("tool calls = %d, want 2: %+v", len(calls), calls)
	}
	if calls[0].ID != "call_0" || calls[0].Name != "exec" || calls[0].Args != `{"cmd":"ls"}` {
		t.Errorf("tool call 0 = %+v, want call_0/exec with its arguments", calls[0])
	}
	if calls[1].ID != "call_1" || calls[1].Name != "search" || calls[1].Args != `{"q":"honey"}` {
		t.Errorf("tool call 1 = %+v, want call_1/search with its arguments", calls[1])
	}
	if got := doneOf(t, events); got != StopToolUse {
		t.Errorf("stop reason = %q, want %q", got, StopToolUse)
	}
}

func TestGeminiClientEmptyFunctionArgs(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"ping"}}],"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderGemini, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{TextMessage(RoleUser, "ping the tool")},
	})

	calls := assembleToolCalls(events)
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d, want 1: %+v", len(calls), calls)
	}
	if calls[0].Args != "{}" {
		t.Errorf("tool call arguments = %q, want an empty object", calls[0].Args)
	}
}

func TestGeminiClientStreamErrorEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		dataFrame(`{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT"}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderGemini, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	var apiErr *APIError
	if err := errorOf(t, events); !errors.As(err, &apiErr) {
		t.Fatalf("stream error = %v, want *APIError", err)
	}
	if apiErr.Provider != ProviderGemini || apiErr.Type != "INVALID_ARGUMENT" || apiErr.Message != "API key not valid" {
		t.Errorf("APIError = %+v, want gemini INVALID_ARGUMENT", apiErr)
	}
}

func TestGeminiClientHTTPError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"bad model","status":"INVALID_ARGUMENT"}}`))
	}))
	t.Cleanup(server.Close)

	client := newTestClient(t, Options{
		Provider: ProviderGemini,
		BaseURL:  server.URL,
		Retry:    RetryPolicy{BaseDelay: time.Millisecond, Clock: newFakeClock()},
	})
	_, err := client.Stream(context.Background(), StreamRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Stream error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("StatusCode = %d, want 400", apiErr.StatusCode)
	}
	if apiErr.Type != "INVALID_ARGUMENT" || apiErr.Message != "bad model" {
		t.Errorf("APIError = %+v, want the gemini error envelope", apiErr)
	}
}
