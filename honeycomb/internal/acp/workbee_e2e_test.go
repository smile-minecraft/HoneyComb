package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// buildWorkbeeBinary compiles the real workbee CLI from the checked-out module
// so the ACP client talks to an actual provider process, not an in-test fake.
func buildWorkbeeBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "workbee")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/workbee")
	cmd.Dir = filepath.Join(root, "workbee")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build workbee CLI: %v\n%s", err, out)
	}
	return bin
}

// fakeOpenAISSE is a minimal OpenAI-compatible streaming endpoint. The first
// request asks the agent to call the write tool; the second returns a final
// message after the tool result arrives.
func fakeOpenAISSE(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Stream   bool             `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if !request.Stream {
			http.Error(w, "expected a streaming request", http.StatusBadRequest)
			return
		}
		call := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeEvent := func(event string) {
			fmt.Fprintf(w, "data: %s\n\n", event)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if call == 1 {
			writeEvent(`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_write_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"note.txt\",\"content\":\"hello from workbee\"}"}}]},"finish_reason":null}]}`)
			writeEvent(`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":8}}`)
		} else {
			writeEvent(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"All done: "},"finish_reason":null}]}`)
			writeEvent(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"note written."},"finish_reason":null}]}`)
			writeEvent(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":24,"completion_tokens":4}}`)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func TestClientRealWorkbeeACPProcessLifecycle(t *testing.T) {
	bin := buildWorkbeeBinary(t)
	llmServer, _ := fakeOpenAISSE(t)

	worktree := t.TempDir()
	dataDir := t.TempDir()
	matrix := DefaultMatrix()
	caps, err := matrix.Lookup("workbee")
	if err != nil {
		t.Fatalf("default matrix is missing the workbee provider: %v", err)
	}
	caps.Command = bin
	caps.Args = []string{"acp", "--data-dir", dataDir, "--model", "local-test-model", "--worktree", worktree, "--scope", "**"}

	profile := AgentProfile{
		ProviderID: caps.ID,
		Model:      "local-test-model",
		WorkingDir: worktree,
		Env: map[string]string{
			"OPENAI_BASE_URL": llmServer.URL,
			"OPENAI_API_KEY":  "test-key",
		},
	}
	collector := newEventCollector()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := Start(ctx, caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("Start(real workbee acp) = %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = client.Close()
		}
	}()

	handshake, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize() = %v (stderr: %s)", err, client.Stderr())
	}
	if handshake.AgentInfo.Name != "workbee" {
		t.Fatalf("AgentInfo.Name = %q, want workbee", handshake.AgentInfo.Name)
	}
	if strings.TrimSpace(handshake.AgentInfo.Version) == "" {
		t.Fatal("AgentInfo.Version is empty")
	}
	if !handshake.AgentCapabilities.LoadSession {
		t.Fatal("workbee handshake did not advertise session/load")
	}

	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() = %v (stderr: %s)", err, client.Stderr())
	}
	if strings.TrimSpace(sessionID) == "" {
		t.Fatal("NewSession() returned an empty session id")
	}

	// Careful mode has to come through as a list to pick from, off at first.
	careful := func(options []ConfigOption) string {
		t.Helper()
		if len(options) != 1 || options[0].ID != "careful_mode" || !options[0].Offers("on") || !options[0].Offers("off") {
			t.Fatalf("workbee options = %+v, want careful mode", options)
		}
		return options[0].Current
	}
	if got := careful(client.ConfigOptions(sessionID)); got != "off" {
		t.Fatalf("careful mode starts %q, want off", got)
	}
	for _, value := range []string{"on", "off"} {
		options, err := client.SetConfigOption(ctx, sessionID, "careful_mode", value)
		if err != nil {
			t.Fatalf("SetConfigOption(%s) = %v", value, err)
		}
		if got := careful(options); got != value {
			t.Fatalf("careful mode = %q after picking %q", got, value)
		}
	}

	result, err := client.Prompt(ctx, sessionID, "Write note.txt with a short greeting.")
	if err != nil {
		t.Fatalf("Prompt() = %v (stderr: %s)", err, client.Stderr())
	}
	if result.StopReason != "end_turn" {
		t.Fatalf("Prompt().StopReason = %q, want end_turn", result.StopReason)
	}

	content, err := os.ReadFile(filepath.Join(worktree, "note.txt"))
	if err != nil {
		t.Fatalf("workbee did not write note.txt: %v (stderr: %s)", err, client.Stderr())
	}
	if string(content) != "hello from workbee" {
		t.Fatalf("note.txt = %q, want %q", content, "hello from workbee")
	}

	// WithEventHandler delivers normalized events from a dedicated goroutine,
	// so Prompt returning does not mean the handler already saw every event of
	// this turn. Wait for the write tool call and the final assistant text to
	// arrive before inspecting the collected events.
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventToolCall && event.ToolName == "write"
	})
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventText && strings.Contains(event.Text, "note written")
	})

	events := collector.snapshot()
	var sawText, sawToolCall bool
	for _, event := range events {
		if event.SessionID != sessionID {
			t.Errorf("event session id = %q, want %q", event.SessionID, sessionID)
		}
		switch event.Kind {
		case protocol.StreamEventToolCall:
			if event.ToolName == "write" {
				sawToolCall = true
			}
		case protocol.StreamEventText:
			if strings.Contains(event.Text, "note written") {
				sawText = true
			}
		}
	}
	if !sawToolCall {
		t.Fatalf("stream events never reported the write tool call: %+v", collector.kinds())
	}
	if !sawText {
		t.Fatalf("stream events never delivered the final assistant text: %+v", collector.kinds())
	}

	// The real process persists its session snapshot under the data directory.
	sessionsDir := filepath.Join(dataDir, "sessions")
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		t.Fatalf("read workbee sessions dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("real workbee process did not persist a session snapshot")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	closed = true
	select {
	case <-client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("client done channel did not close after Close()")
	}
	if events := collector.snapshot(); len(events) == 0 {
		t.Fatal("expected normalized stream events from the real process")
	}
}
