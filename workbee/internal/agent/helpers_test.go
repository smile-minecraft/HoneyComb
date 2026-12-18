package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// testModel is the model identifier used by the tests. It has a known price so
// the cost budget breaker can be exercised.
const testModel = "claude-sonnet-4-5"

// scriptedTurn is one scripted model response.
type scriptedTurn struct {
	text       string
	calls      []llm.ToolCall
	usage      llm.Usage
	stopReason string
	streamErr  error
	startErr   error
}

// scriptedClient is an llm.Client that replays scripted turns. It records every
// request so a test can assert on the transcript and the locked prefix.
type scriptedClient struct {
	mu       sync.Mutex
	turns    []scriptedTurn
	index    int
	requests []llm.StreamRequest
}

// newScriptedClient builds a client that replays turns in order.
func newScriptedClient(turns ...scriptedTurn) *scriptedClient {
	return &scriptedClient{turns: turns}
}

// Provider implements llm.Client.
func (c *scriptedClient) Provider() llm.Provider { return llm.ProviderAnthropic }

// Stream implements llm.Client.
func (c *scriptedClient) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, request)
	if c.index >= len(c.turns) {
		c.mu.Unlock()
		return nil, errors.New("scripted client: no scripted turn is left")
	}
	turn := c.turns[c.index]
	c.index++
	c.mu.Unlock()

	if turn.startErr != nil {
		return nil, turn.startErr
	}

	events := make(chan llm.StreamEvent)
	go func() {
		defer close(events)
		send := func(event llm.StreamEvent) bool {
			select {
			case events <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if turn.text != "" {
			// Split the text in two deltas so assembly is exercised.
			half := len(turn.text) / 2
			if !send(llm.StreamEvent{Kind: llm.EventTextDelta, Text: turn.text[:half]}) {
				return
			}
			if !send(llm.StreamEvent{Kind: llm.EventTextDelta, Text: turn.text[half:]}) {
				return
			}
		}
		for index, call := range turn.calls {
			if !send(llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{
				Index: index, ID: call.ID, Name: call.Name,
			}}) {
				return
			}
			arguments := string(call.Arguments)
			if len(arguments) > 0 {
				middle := len(arguments) / 2
				if !send(llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{
					Index: index, ArgumentsDelta: arguments[:middle],
				}}) {
					return
				}
				if !send(llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{
					Index: index, ArgumentsDelta: arguments[middle:],
				}}) {
					return
				}
			}
		}
		if turn.streamErr != nil {
			send(llm.StreamEvent{Kind: llm.EventError, Err: turn.streamErr})
			return
		}
		usage := turn.usage
		if !send(llm.StreamEvent{Kind: llm.EventUsage, Usage: &usage}) {
			return
		}
		send(llm.StreamEvent{Kind: llm.EventDone, Usage: &usage, StopReason: turn.stopReason})
	}()
	return events, nil
}

// Requests returns a copy of the requests the client received.
func (c *scriptedClient) Requests() []llm.StreamRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.StreamRequest(nil), c.requests...)
}

// toolCallJSON renders tool arguments from a Go value.
func toolCallJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode tool arguments: %v", err)
	}
	return encoded
}

// recordingTelemetrySink captures the run telemetry records.
type recordingTelemetrySink struct {
	mu      sync.Mutex
	records []protocol.RunTelemetry
	err     error
}

// RecordTelemetry implements protocol.TelemetrySink.
func (s *recordingTelemetrySink) RecordTelemetry(_ context.Context, record protocol.RunTelemetry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, record)
	return s.err
}

// Records returns a copy of the captured records.
func (s *recordingTelemetrySink) Records() []protocol.RunTelemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.RunTelemetry(nil), s.records...)
}

// recordingEventSink captures the run events.
type recordingEventSink struct {
	mu     sync.Mutex
	events []protocol.Event
	err    error
}

// EmitEvent implements protocol.EventSink.
func (s *recordingEventSink) EmitEvent(_ context.Context, event protocol.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	return s.err
}

// Events returns a copy of the captured events.
func (s *recordingEventSink) Events() []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.Event(nil), s.events...)
}

// Kinds returns the captured event kinds in order.
func (s *recordingEventSink) Kinds() []string {
	kinds := make([]string, 0, len(s.Events()))
	for _, event := range s.Events() {
		kinds = append(kinds, event.Kind)
	}
	return kinds
}

// Count returns how many events of kind were captured.
func (s *recordingEventSink) Count(kind string) int {
	total := 0
	for _, event := range s.Events() {
		if event.Kind == kind {
			total++
		}
	}
	return total
}

// testClock is a controllable clock for the time limit tests.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

// newTestClock returns a clock frozen at a fixed instant.
func newTestClock() *testClock {
	return &testClock{now: time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)}
}

// Now implements the Config.Now clock.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *testClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

// testEnv is the filesystem environment of one test: an empty worktree, a spill
// directory outside it and the sandbox policies built on top of them.
type testEnv struct {
	base  string
	root  string
	spill string
}

// newTestEnv creates the worktree and the spill directory of one test.
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	base := t.TempDir()
	env := &testEnv{
		base:  base,
		root:  filepath.Join(base, "worktree"),
		spill: filepath.Join(base, "spill"),
	}
	for _, dir := range []string{env.root, env.spill} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	return env
}

// writeFile writes a file inside the worktree.
func (e *testEnv) writeFile(t *testing.T, rel, content string) string {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create directory of %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	return path
}

// readFile reads a file inside the worktree.
func (e *testEnv) readFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

// exists reports whether a worktree path exists.
func (e *testEnv) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(rel)))
	return err == nil
}

// writeOutside writes a file outside the worktree root and returns its path.
func (e *testEnv) writeOutside(t *testing.T, rel, content string) string {
	t.Helper()
	path := filepath.Join(e.base, "outside", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create directory of %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	return path
}

// runner builds a sandbox runner for role with presets and scopes.
//
// Isolation is explicitly disabled: these tests assert on policy enforcement
// and only run echo, ls and cat, so the OS sandbox would add nothing but
// platform specific flakiness.
func (e *testEnv) runner(t *testing.T, role protocol.SubagentRole, presets, scopes []string) *sandbox.Runner {
	t.Helper()
	policy := sandbox.Policy{
		Role:            sandbox.Role(role),
		WorktreeRoot:    e.root,
		ScopePaths:      scopes,
		AllowedPresets:  presets,
		MaxOutputBytes:  1 << 20,
		SpillDir:        e.spill,
		DefaultTimeout:  20 * time.Second,
		MaxMemoryBytes:  1 << 30,
		AllowUnisolated: true,
	}
	runner, err := sandbox.NewRunner(sandbox.Config{Policy: policy})
	if err != nil {
		t.Fatalf("sandbox.NewRunner: %v", err)
	}
	return runner
}

// config builds a worker session config wired to the test environment.
func (e *testEnv) config(t *testing.T, role protocol.SubagentRole, client llm.Client) Config {
	t.Helper()
	return Config{
		Role:         role,
		Model:        testModel,
		LLM:          client,
		Sandbox:      e.runner(t, role, []string{"echo *", "ls *", "cat *", "false", "git status"}, []string{"**"}),
		WorktreePath: e.root,
		RepoRoot:     e.root,
		Remote:       "origin",
		BaseBranch:   "main",
		HeadBranch:   "feat/agent-loop",
		ScopePaths:   []string{"**"},
		RunID:        "run-test",
		SessionID:    "session-test",
		ProjectID:    "project-test",
		WorkID:       "work-test",
		Goal:         "add the feature",
		Instructions: "implement the feature",
		Now:          newTestClock().Now,
	}
}

// newSession builds a session and fails the test when it cannot start.
func newSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	session, err := NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	return session
}

// callResultText extracts the tool result text of the newest tool message.
func callResultText(t *testing.T, messages []llm.Message) []llm.ToolResult {
	t.Helper()
	var results []llm.ToolResult
	for _, message := range messages {
		if message.Role != llm.RoleTool {
			continue
		}
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && block.ToolResult != nil {
				results = append(results, *block.ToolResult)
			}
		}
	}
	return results
}

// containsFragment reports whether any string contains want.
func containsFragment(values []string, want string) bool {
	for _, value := range values {
		if strings.Contains(value, want) {
			return true
		}
	}
	return false
}
