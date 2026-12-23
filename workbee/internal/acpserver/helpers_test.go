package acpserver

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

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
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
	// streamErr makes every request fail, which is how a test makes a run fail
	// the way a refused key does.
	streamErr error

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
	if c.streamErr != nil {
		return nil, c.streamErr
	}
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

// requestCount reports how many model requests were sent.
func (c *stubClient) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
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
func newTestBroker(t *testing.T, client llm.Client) *swarm.LocalBroker {
	t.Helper()
	spillDir := t.TempDir()
	broker, err := swarm.NewBroker(swarm.Config{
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
	})
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })
	return broker
}

// spawnBarrierBroker wraps a broker and holds one Spawn call in the window
// between the accepted run and the handle that reaches the server: the inner
// Spawn already registered the run, while the caller still has no handle.
type spawnBarrierBroker struct {
	swarm.Broker
	registered  chan struct{}
	release     chan struct{}
	registerOne sync.Once
	releaseOnce sync.Once
}

// newSpawnBarrierBroker wraps broker and pauses its first Spawn call.
func newSpawnBarrierBroker(broker swarm.Broker) *spawnBarrierBroker {
	return &spawnBarrierBroker{
		Broker:     broker,
		registered: make(chan struct{}),
		release:    make(chan struct{}),
	}
}

// Spawn starts the run through the inner broker and, for the first call, waits
// until the test released the barrier.
func (b *spawnBarrierBroker) Spawn(ctx context.Context, spec swarm.RunSpec) (swarm.RunHandle, error) {
	handle, err := b.Broker.Spawn(ctx, spec)
	if err != nil {
		return handle, err
	}
	b.registerOne.Do(func() {
		close(b.registered)
		<-b.release
	})
	return handle, nil
}

// releaseSpawn lets the paused Spawn call return. Repeated calls are safe.
func (b *spawnBarrierBroker) releaseSpawn() {
	b.releaseOnce.Do(func() { close(b.release) })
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
		t.Fatalf("acpserver.New: %v", err)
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
				harness.mu.Unlock()
				harness.broadcast()
				return
			}
			harness.mu.Lock()
			harness.messages = append(harness.messages, decoded)
			harness.mu.Unlock()
			harness.broadcast()
		}
	}()

	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(context.Background()) }()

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
	found, ok := c.waitForWithin(timeout, match)
	if !ok {
		c.t.Fatal("timed out waiting for a server message")
	}
	return found
}

// waitForWithin polls the received messages until match reports a value or the
// timeout elapses, and reports whether a match was found.
func (c *testClient) waitForWithin(timeout time.Duration, match func([]map[string]any) (map[string]any, bool)) (map[string]any, bool) {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		c.mu.Lock()
		found, ok := match(c.messages)
		wake := c.wake
		readErr := c.readErr
		c.mu.Unlock()
		if ok {
			return found, true
		}
		if readErr != nil {
			c.t.Fatalf("read server output: %v", readErr)
		}
		select {
		case <-wake:
		case <-deadline:
			return nil, false
		}
	}
}

// responseMessage finds the response of one request inside a message list.
func responseMessage(messages []map[string]any, id float64) (map[string]any, bool) {
	for _, message := range messages {
		if value, ok := message["id"].(float64); ok && value == id {
			return message, true
		}
	}
	return nil, false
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

// updates reports every received session/update notification.
func (c *testClient) updates() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	updates := make([]map[string]any, 0, len(c.messages))
	for _, message := range c.messages {
		if method, _ := message["method"].(string); method == MethodSessionUpdate {
			updates = append(updates, message)
		}
	}
	return updates
}

// updateKinds reports the sessionUpdate kinds received in order.
func (c *testClient) updateKinds() []string {
	kinds := make([]string, 0, 8)
	for _, message := range c.updates() {
		params, _ := message["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		if kind, ok := update["sessionUpdate"].(string); ok {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// mustStartSession creates one session and reports its id.
func (c *testClient) mustStartSession(params map[string]any) string {
	c.t.Helper()
	result, ok := c.call(MethodSessionNew, params)["result"].(map[string]any)
	if !ok {
		c.t.Fatal("session/new did not return a result")
	}
	sessionID, _ := result["sessionId"].(string)
	if sessionID == "" {
		c.t.Fatalf("session/new result = %v, want a session id", result)
	}
	return sessionID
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

// promptCall sends one session/prompt request and reports its id.
func (c *testClient) promptCall(sessionID string, text string) float64 {
	c.t.Helper()
	return c.sendRequest(MethodSessionPrompt, map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
}

// waitForRun waits until the broker reports one active run.
func waitForRun(t *testing.T, broker swarm.Broker) swarm.RunStatus {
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

// waitForIdle waits until the broker reports no active run.
func waitForIdle(t *testing.T, broker swarm.Broker) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		active, err := broker.ListActive(context.Background())
		if err == nil && len(active) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the broker still reports an active run")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// trackingComment builds the tracking comment of a dispatched prompt.
func trackingComment(t *testing.T, workID string, projectID string, branchName string, scopePaths []string) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"workId":     workID,
		"projectId":  projectID,
		"branchName": branchName,
		"scopePaths": scopePaths,
	})
	if err != nil {
		t.Fatalf("encode tracking comment: %v", err)
	}
	return swarm.TrackingPrefix + " " + string(encoded) + " " + swarm.TrackingSuffix
}

// llmUsage builds a token usage record for the stub client.
func llmUsage(input int, output int) llm.Usage {
	return llm.Usage{InputTokens: input, OutputTokens: output}
}

// jsonUnmarshal decodes one persisted JSON document.
func jsonUnmarshal(raw []byte, target any) error {
	return json.Unmarshal(raw, target)
}

// runEventKinds reports the run boundary events the tests expect to observe.
func runEventKinds() []string {
	return []string{agent.EventRunStarted, agent.EventRunFinished}
}
