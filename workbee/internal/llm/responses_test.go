package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponsesClientTextStream(t *testing.T) {
	t.Parallel()

	server, captured := captureServer(t, []string{
		eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Hello"}`),
		eventFrame("response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"delta":"thinking"}`),
		eventFrame("response.reasoning_text.delta", `{"type":"response.reasoning_text.delta","output_index":0,"delta":" hard"}`),
		eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":", world"}`),
		eventFrame("response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message"}],"usage":{"input_tokens":120,"input_tokens_details":{"cached_tokens":40},"output_tokens":8}}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL, APIKey: "test-key"})
	temperature := 0.3
	events := streamEvents(t, client, StreamRequest{
		Model:  "gpt-5",
		System: "be terse",
		Messages: []Message{
			TextMessage(RoleSystem, "extra rules"),
			TextMessage(RoleUser, "say hi"),
			{Role: RoleAssistant, Blocks: []ContentBlock{
				TextBlock("calling"),
				ToolCallBlock(ToolCall{ID: "call_1", Name: "search", Arguments: json.RawMessage(`{"q":"x"}`)}),
			}},
			ToolResultMessage(ToolResult{CallID: "call_1", Content: "found"}),
		},
		Tools:       []ToolDef{{Name: "search", Description: "look up a document", Parameters: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens:   256,
		Temperature: &temperature,
	})

	request := <-captured
	if request.Path != "/responses" {
		t.Errorf("path = %q, want /responses", request.Path)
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

	var body responsesRequest
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body.Model != "gpt-5" || !body.Stream || body.MaxOutputTokens != 256 {
		t.Errorf("request = %+v, want model gpt-5 with stream and 256 max output tokens", body)
	}
	if body.Temperature == nil || *body.Temperature != temperature {
		t.Errorf("temperature = %v, want %v", body.Temperature, temperature)
	}
	if want := "be terse\n\nextra rules"; body.Instructions != want {
		t.Errorf("instructions = %q, want %q", body.Instructions, want)
	}
	if len(body.Input) != 4 {
		t.Fatalf("input = %d items, want 4: %+v", len(body.Input), body.Input)
	}
	if item := body.Input[0]; item.Role != "user" || len(item.Content) != 1 || item.Content[0].Type != "input_text" || item.Content[0].Text != "say hi" {
		t.Errorf("input 0 = %+v, want the user turn", item)
	}
	if item := body.Input[1]; item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || item.Content[0].Text != "calling" {
		t.Errorf("input 1 = %+v, want the assistant text", item)
	}
	if item := body.Input[2]; item.Type != "function_call" || item.CallID != "call_1" || item.Name != "search" || item.Arguments != `{"q":"x"}` {
		t.Errorf("input 2 = %+v, want the function_call item", item)
	}
	if item := body.Input[3]; item.Type != "function_call_output" || item.CallID != "call_1" || item.Output != "found" {
		t.Errorf("input 3 = %+v, want the function_call_output item", item)
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Name != "search" || body.Tools[0].Description != "look up a document" {
		t.Errorf("tools = %+v, want one flattened function tool named search", body.Tools)
	}

	var raw struct {
		Input []map[string]json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(request.Body, &raw); err != nil {
		t.Fatalf("decode raw request body: %v", err)
	}
	if _, ok := raw.Input[0]["type"]; ok {
		t.Error("message input item carried a type key, want a plain role message")
	}

	if got := textOf(events); got != "Hello, world" {
		t.Errorf("text = %q, want %q", got, "Hello, world")
	}
	if got := thinkingOf(events); got != "thinking hard" {
		t.Errorf("thinking = %q, want %q", got, "thinking hard")
	}
	usage := usageOf(t, events)
	if usage.InputTokens != 120 || usage.CacheReadTokens != 40 || usage.OutputTokens != 8 {
		t.Errorf("usage = %+v, want 120 input, 40 cache read, 8 output", usage)
	}
	if got := doneOf(t, events); got != StopEndTurn {
		t.Errorf("stop reason = %q, want %q", got, StopEndTurn)
	}
	if last := events[len(events)-1]; last.Kind != EventDone {
		t.Errorf("last event = %q, want done", last.Kind)
	}
	if prev := events[len(events)-2]; prev.Kind != EventUsage {
		t.Errorf("event before done = %q, want usage", prev.Kind)
	}
}

func TestResponsesClientToolCallDeltas(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_1","type":"function_call","call_id":"call_a","name":"search","arguments":""}}`),
		eventFrame("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"q\":"}`),
		eventFrame("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"\"honey\"}"}`),
		eventFrame("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":{"id":"fc_2","type":"function_call","call_id":"call_b","name":"exec"}}`),
		dataFrame(`{"type":"response.function_call_arguments.delta","item_id":"fc_2","output_index":1,"delta":"{\"cmd\":\"ls\"}"}`),
		eventFrame("response.completed", `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call"},{"type":"function_call"}],"usage":{"input_tokens":50,"output_tokens":12}}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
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

func TestResponsesClientIncomplete(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":"cut off"}`),
		eventFrame("response.incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":30,"output_tokens":64}}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "cut off" {
		t.Errorf("text = %q, want %q", got, "cut off")
	}
	usage := usageOf(t, events)
	if usage.InputTokens != 30 || usage.OutputTokens != 64 {
		t.Errorf("usage = %+v, want 30 input and 64 output", usage)
	}
	if got := doneOf(t, events); got != StopMaxTokens {
		t.Errorf("stop reason = %q, want %q", got, StopMaxTokens)
	}
	if got := countKind(events, EventDone); got != 1 {
		t.Errorf("done events = %d, want 1", got)
	}
}

func TestResponsesClientEOFEmitsOneTerminal(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial"}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "partial" {
		t.Errorf("text = %q, want %q", got, "partial")
	}
	if got := doneOf(t, events); got != StopOther {
		t.Errorf("stop reason = %q, want %q without a response terminator", got, StopOther)
	}
	if got := countKind(events, EventDone); got != 1 {
		t.Errorf("done events = %d, want 1", got)
	}
}

func TestResponsesClientFailedEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("response.failed", `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"model overloaded"}}}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	err := errorOf(t, events)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("stream error = %v, want *APIError", err)
	}
	if apiErr.Provider != ProviderOpenAIResponses || apiErr.Type != "server_error" || apiErr.Message != "model overloaded" {
		t.Errorf("APIError = %+v, want openai-responses server_error from the failed response", apiErr)
	}
	if last := events[len(events)-1]; last.Kind != EventError {
		t.Errorf("last event = %q, want error", last.Kind)
	}
	if got := countKind(events, EventDone); got != 0 {
		t.Errorf("done events = %d, want 0 after a failure", got)
	}
}

func TestResponsesClientErrorEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{
		eventFrame("error", `{"type":"error","code":"invalid_request_error","message":"bad input"}`),
	})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	err := errorOf(t, events)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("stream error = %v, want *APIError", err)
	}
	if apiErr.Provider != ProviderOpenAIResponses || apiErr.Type != "invalid_request_error" || apiErr.Message != "bad input" {
		t.Errorf("APIError = %+v, want openai-responses invalid_request_error from the error event", apiErr)
	}
}

func TestResponsesClientMalformedEvent(t *testing.T) {
	t.Parallel()

	server, _ := captureServer(t, []string{dataFrame("not json")})

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if err := errorOf(t, events); err == nil {
		t.Fatal("malformed event produced no error event")
	}
}

// responsesStatusSequence replies with each status in turn and streams a text
// delta with a completed response once the sequence is exhausted.
func responsesStatusSequence(t *testing.T, statuses []int) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(attempts.Add(1)) - 1
		if index < len(statuses) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statuses[index])
			_, _ = io.WriteString(w, `{"error":{"message":"upstream busy","type":"server_error"}}`)
			return
		}
		writeFrames(w,
			eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":"ok"}`),
			eventFrame("response.completed", `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":5,"output_tokens":1}}}`),
		)
	}))
	t.Cleanup(server.Close)
	return server, &attempts
}

func TestResponsesClientRetriesTransientStatus(t *testing.T) {
	t.Parallel()

	server, attempts := responsesStatusSequence(t, []int{http.StatusTooManyRequests, http.StatusInternalServerError})
	clock := newFakeClock()
	client := newTestClient(t, Options{
		Provider: ProviderOpenAIResponses,
		BaseURL:  server.URL,
		APIKey:   "test-key",
		Retry:    testRetryPolicy(clock),
	})

	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-5",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "ok" {
		t.Errorf("text = %q, want %q", got, "ok")
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	if got := clock.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("retry delays = %v, want %v", got, want)
	}
}

func TestResponsesClientCancellation(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, eventFrame("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial"}`))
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

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: server.URL})
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Stream(ctx, StreamRequest{
		Model:    "gpt-5",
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

func TestResponsesClientInvalidRequest(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, Options{Provider: ProviderOpenAIResponses, BaseURL: "http://127.0.0.1:1"})
	if _, err := client.Stream(context.Background(), StreamRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("Stream without a model = %v, want ErrInvalidRequest", err)
	}
	if _, err := client.Stream(context.Background(), StreamRequest{Model: "gpt-5"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("Stream without messages = %v, want ErrInvalidRequest", err)
	}
}

// countKind counts the events of kind in a stream.
func countKind(events []StreamEvent, kind EventKind) int {
	count := 0
	for _, ev := range events {
		if ev.Kind == kind {
			count++
		}
	}
	return count
}
