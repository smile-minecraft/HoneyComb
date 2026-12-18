package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// testModel is the model identifier used by the tests.
const testModel = "claude-sonnet-4-5"

// stubClient is an llm.Client that replays one plain answer per request. A gate
// channel holds every stream open until the test releases it.
type stubClient struct {
	answer string
	usage  llm.Usage
	gate   <-chan struct{}

	mu       sync.Mutex
	requests []llm.StreamRequest

	inFlight atomic.Int64
}

// Provider implements llm.Client.
func (c *stubClient) Provider() llm.Provider { return llm.ProviderAnthropic }

// Stream implements llm.Client.
func (c *stubClient) Stream(ctx context.Context, req llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, req)
	c.mu.Unlock()
	c.inFlight.Add(1)

	events := make(chan llm.StreamEvent)
	go func() {
		defer close(events)
		defer c.inFlight.Add(-1)
		if c.gate != nil {
			select {
			case <-c.gate:
			case <-ctx.Done():
				return
			}
		}
		send := func(event llm.StreamEvent) bool {
			select {
			case events <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		usage := c.usage
		if c.answer != "" && !send(llm.StreamEvent{Kind: llm.EventTextDelta, Text: c.answer}) {
			return
		}
		if !send(llm.StreamEvent{Kind: llm.EventUsage, Usage: &usage}) {
			return
		}
		send(llm.StreamEvent{Kind: llm.EventDone, Usage: &usage, StopReason: llm.StopEndTurn})
	}()
	return events, nil
}

// promptOf reports the instructions of the first model request.
func (c *stubClient) promptOf() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		return ""
	}
	for _, message := range c.requests[0].Messages {
		if text := message.Text(); text != "" {
			return text
		}
	}
	return ""
}

// telemetryRecorder captures every recorded run record.
type telemetryRecorder struct {
	mu      sync.Mutex
	records []protocol.RunTelemetry
}

// RecordTelemetry implements protocol.TelemetrySink.
func (r *telemetryRecorder) RecordTelemetry(ctx context.Context, rec protocol.RunTelemetry) error {
	r.mu.Lock()
	r.records = append(r.records, rec)
	r.mu.Unlock()
	return nil
}

// recordsCopy reports the captured records.
func (r *telemetryRecorder) recordsCopy() []protocol.RunTelemetry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]protocol.RunTelemetry(nil), r.records...)
}

// newTestBroker builds a broker whose bees answer with the injected client.
func newTestBroker(t *testing.T, client llm.Client, mutate func(*swarm.Config)) *swarm.LocalBroker {
	t.Helper()
	spillDir := t.TempDir()
	cfg := swarm.Config{
		LLMFactory: func(ctx context.Context, spec swarm.RunSpec) (llm.Client, error) {
			return client, nil
		},
		RunnerFactory: func(ctx context.Context, spec swarm.RunSpec) (*sandbox.Runner, error) {
			role := sandbox.RoleWorker
			if spec.Role == protocol.RoleReviewer {
				role = sandbox.RoleReviewer
			}
			return sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
				Role:           role,
				WorktreeRoot:   spec.WorktreePath,
				ScopePaths:     append([]string(nil), spec.ScopePaths...),
				AllowedPresets: append([]string(nil), spec.AllowedPresets...),
				SpillDir:       filepath.Join(spillDir, "spill"),
			}})
		},
		MemoryProbe: func() (uint64, error) { return 1 << 40, nil },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	broker, err := swarm.NewBroker(cfg)
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })
	return broker
}

// testClient drives an in-process server over pipes.
type testClient struct {
	t        *testing.T
	in       *io.PipeWriter
	mu       sync.Mutex
	messages []map[string]any
	wake     chan struct{}
	nextID   int
	readErr  error
}

// startServer wires one server and one client over in-memory pipes.
func startServer(t *testing.T, broker swarm.Broker, mutate func(*Config)) (*Server, *testClient) {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()

	cfg := Config{
		Broker: broker,
		In:     inReader,
		Out:    outWriter,
	}
	cfg.Defaults.Model = testModel
	if mutate != nil {
		mutate(&cfg)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatalf("mcpserver.New: %v", err)
	}

	harness := &testClient{t: t, in: inWriter, wake: make(chan struct{})}
	scanner := bufio.NewScanner(outReader)
	scanner.Buffer(make([]byte, 0, 64*1024), DefaultMaxMessageBytes)
	go func() {
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(line), &decoded); err != nil {
				harness.mu.Lock()
				harness.readErr = err
				harness.wake = make(chan struct{})
				harness.mu.Unlock()
				return
			}
			harness.mu.Lock()
			harness.messages = append(harness.messages, decoded)
			harness.mu.Unlock()
			harness.broadcast()
		}
	}()

	go func() { _ = server.Serve(context.Background()) }()

	t.Cleanup(func() {
		_ = inWriter.Close()
		_ = outWriter.Close()
		_ = server.Close()
	})
	return server, harness
}

// broadcast wakes every waiter.
func (c *testClient) broadcast() {
	c.mu.Lock()
	close(c.wake)
	c.wake = make(chan struct{})
	c.mu.Unlock()
}

// writeLine writes one raw JSON-RPC message.
func (c *testClient) writeLine(payload string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, payload+"\n"); err != nil {
		c.t.Fatalf("write message: %v", err)
	}
}

// sendRequest sends one request and reports its id.
func (c *testClient) sendRequest(method string, params any) float64 {
	c.t.Helper()
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	message := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		c.t.Fatalf("encode request: %v", err)
	}
	c.writeLine(string(encoded))
	return float64(id)
}

// sendNotification sends one notification without an id.
func (c *testClient) sendNotification(method string, params any) {
	c.t.Helper()
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		c.t.Fatalf("encode notification: %v", err)
	}
	c.writeLine(string(encoded))
}

// waitFor polls the received messages until match reports a value.
func (c *testClient) waitFor(timeout time.Duration, match func([]map[string]any) (map[string]any, bool)) map[string]any {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		c.mu.Lock()
		found, ok := match(c.messages)
		wake := c.wake
		readErr := c.readErr
		c.mu.Unlock()
		if ok {
			return found
		}
		if readErr != nil {
			c.t.Fatalf("read server output: %v", readErr)
		}
		select {
		case <-wake:
		case <-deadline:
			c.t.Fatal("timed out waiting for a server message")
			return nil
		}
	}
}

// response waits for the response of one request.
func (c *testClient) response(id float64) map[string]any {
	c.t.Helper()
	return c.waitFor(15*time.Second, func(messages []map[string]any) (map[string]any, bool) {
		for _, message := range messages {
			if value, ok := message["id"].(float64); ok && value == id {
				return message, true
			}
		}
		return nil, false
	})
}

// call sends one request and returns its response.
func (c *testClient) call(method string, params any) map[string]any {
	c.t.Helper()
	return c.response(c.sendRequest(method, params))
}

// callTool invokes one tool and returns its result object.
func (c *testClient) callTool(name string, arguments any) map[string]any {
	c.t.Helper()
	params := map[string]any{"name": name}
	if arguments != nil {
		params["arguments"] = arguments
	}
	return resultOf(c.t, c.call(MethodToolsCall, params))
}

// resultOf extracts the result object of one response.
func resultOf(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("response = %v, want a result object", response)
	}
	return result
}

// errorOf extracts the error object of one response.
func errorOf(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	rpcErr, ok := response["error"].(map[string]any)
	if !ok {
		t.Fatalf("response = %v, want an error object", response)
	}
	return rpcErr
}

// errorCode reports the numeric code of an error object.
func errorCode(t *testing.T, rpcErr map[string]any) int {
	t.Helper()
	code, ok := rpcErr["code"].(float64)
	if !ok {
		t.Fatalf("error = %v, want a numeric code", rpcErr)
	}
	return int(code)
}

// textOf reports the first text content block of a tool result.
func textOf(t *testing.T, result map[string]any) string {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("tool result = %v, want content blocks", result)
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("tool content = %v, want an object", content[0])
	}
	if block["type"] != "text" {
		t.Fatalf("tool content type = %v, want text", block["type"])
	}
	text, _ := block["text"].(string)
	return text
}

// structuredOf reports the structured content of a tool result.
func structuredOf(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("tool result = %v, want structured content", result)
	}
	return structured
}

// waitForActiveRun waits until the broker reports one active run.
func waitForActiveRun(t *testing.T, broker swarm.Broker) swarm.RunStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		active, err := broker.ListActive(context.Background())
		if err == nil && len(active) > 0 {
			return active[0]
		}
		if time.Now().After(deadline) {
			t.Fatal("the broker reported no active run")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
