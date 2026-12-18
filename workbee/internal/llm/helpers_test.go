package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// streamTimeout bounds how long a test waits for a stream to close.
const streamTimeout = 5 * time.Second

// dataFrame builds a single SSE frame carrying payload.
func dataFrame(payload string) string {
	return "data: " + payload + "\n\n"
}

// eventFrame builds a named SSE frame carrying payload.
func eventFrame(name, payload string) string {
	return "event: " + name + "\ndata: " + payload + "\n\n"
}

// writeFrames writes frames as a text/event-stream response, flushing each
// frame so the client observes them incrementally.
func writeFrames(w http.ResponseWriter, frames ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, frame := range frames {
		_, _ = io.WriteString(w, frame)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// capturedRequest records what a fake provider received.
type capturedRequest struct {
	Path    string
	Query   string
	Headers http.Header
	Body    []byte
}

// captureServer starts a fake provider that records one request and replies
// with the supplied frames.
func captureServer(t *testing.T, frames []string) (*httptest.Server, <-chan capturedRequest) {
	t.Helper()
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		captured <- capturedRequest{
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
			Body:    raw,
		}
		writeFrames(w, frames...)
	}))
	t.Cleanup(server.Close)
	return server, captured
}

// newTestClient builds a client or fails the test.
func newTestClient(t *testing.T, opts Options) Client {
	t.Helper()
	client, err := NewClient(opts)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

// collect drains ch until it closes.
func collect(t *testing.T, ch <-chan StreamEvent) []StreamEvent {
	t.Helper()
	deadline := time.After(streamTimeout)
	var events []StreamEvent
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-deadline:
			t.Fatal("stream did not close before the test deadline")
			return events
		}
	}
}

// streamEvents runs req against client and drains the stream.
func streamEvents(t *testing.T, client Client, req StreamRequest) []StreamEvent {
	t.Helper()
	ch, err := client.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	return collect(t, ch)
}

// textOf concatenates every text delta of the stream.
func textOf(events []StreamEvent) string {
	var b []byte
	for _, ev := range events {
		if ev.Kind == EventTextDelta {
			b = append(b, ev.Text...)
		}
	}
	return string(b)
}

// thinkingOf concatenates every thinking delta of the stream.
func thinkingOf(events []StreamEvent) string {
	var b []byte
	for _, ev := range events {
		if ev.Kind == EventThinkingDelta {
			b = append(b, ev.Text...)
		}
	}
	return string(b)
}

// assembledCall is a tool call rebuilt from streamed fragments.
type assembledCall struct {
	Index int
	ID    string
	Name  string
	Args  string
}

// assembleToolCalls rebuilds tool calls from event fragments in index order.
func assembleToolCalls(events []StreamEvent) []assembledCall {
	var order []int
	byIndex := make(map[int]*assembledCall)
	for _, ev := range events {
		if ev.Kind != EventToolCallDelta || ev.ToolCall == nil {
			continue
		}
		delta := ev.ToolCall
		call, ok := byIndex[delta.Index]
		if !ok {
			call = &assembledCall{Index: delta.Index}
			byIndex[delta.Index] = call
			order = append(order, delta.Index)
		}
		if delta.ID != "" {
			call.ID = delta.ID
		}
		if delta.Name != "" {
			call.Name = delta.Name
		}
		call.Args += delta.ArgumentsDelta
	}
	calls := make([]assembledCall, 0, len(order))
	for _, index := range order {
		calls = append(calls, *byIndex[index])
	}
	return calls
}

// usageOf returns the usage reported by the stream.
func usageOf(t *testing.T, events []StreamEvent) Usage {
	t.Helper()
	for _, ev := range events {
		if ev.Kind == EventUsage && ev.Usage != nil {
			return *ev.Usage
		}
	}
	t.Fatal("stream did not emit a usage event")
	return Usage{}
}

// doneOf returns the stop reason of the done event.
func doneOf(t *testing.T, events []StreamEvent) string {
	t.Helper()
	for _, ev := range events {
		if ev.Kind == EventDone {
			return ev.StopReason
		}
	}
	t.Fatal("stream did not emit a done event")
	return ""
}

// errorOf returns the error carried by the error event.
func errorOf(t *testing.T, events []StreamEvent) error {
	t.Helper()
	for _, ev := range events {
		if ev.Kind == EventError {
			if ev.Err == nil {
				t.Fatal("error event carried no error")
			}
			return ev.Err
		}
	}
	t.Fatal("stream did not emit an error event")
	return nil
}
