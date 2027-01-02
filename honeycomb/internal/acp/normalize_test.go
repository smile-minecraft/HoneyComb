package acp

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testClock is a deterministic clock for normalizer and aggregator tests.
type testClock struct {
	mu      sync.Mutex
	current time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{current: start}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = c.current.Add(d)
}

// waitForEvent reads events until pred matches or the two second deadline
// expires.
func waitForEvent(t *testing.T, events <-chan protocol.AgentStreamEvent, pred func(protocol.AgentStreamEvent) bool) protocol.AgentStreamEvent {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("event channel closed before a matching event arrived")
			}
			if pred(event) {
				return event
			}
		case <-deadline:
			t.Fatal("timed out waiting for a matching event")
			return protocol.AgentStreamEvent{}
		}
	}
}

func TestNormalizerTranslatesEveryKind(t *testing.T) {
	caps := ProviderCapabilities{
		ID:      "provider",
		Command: "provider",
		StreamingEventMap: map[string]protocol.AgentStreamEventKind{
			"custom.text":       protocol.StreamEventText,
			"custom.thinking":   protocol.StreamEventThinking,
			"custom.tool":       protocol.StreamEventToolCall,
			"custom.result":     protocol.StreamEventToolResult,
			"custom.file":       protocol.StreamEventFileChange,
			"custom.permission": protocol.StreamEventPermissionRequest,
			"custom.subagent":   protocol.StreamEventSubagentReport,
			"custom.status":     protocol.StreamEventStatus,
			"custom.error":      protocol.StreamEventError,
		},
	}
	cases := []struct {
		name    string
		rawType string
		want    protocol.AgentStreamEventKind
	}{
		{"provider text", "custom.text", protocol.StreamEventText},
		{"provider thinking", "custom.thinking", protocol.StreamEventThinking},
		{"provider tool call", "custom.tool", protocol.StreamEventToolCall},
		{"provider tool result", "custom.result", protocol.StreamEventToolResult},
		{"provider file change", "custom.file", protocol.StreamEventFileChange},
		{"provider permission request", "custom.permission", protocol.StreamEventPermissionRequest},
		{"provider subagent report", "custom.subagent", protocol.StreamEventSubagentReport},
		{"provider status", "custom.status", protocol.StreamEventStatus},
		{"provider error", "custom.error", protocol.StreamEventError},
		{"generic text chunk", "agent_message_chunk", protocol.StreamEventText},
		{"generic thinking chunk", "agent_thought_chunk", protocol.StreamEventThinking},
		{"generic tool call", "tool_call", protocol.StreamEventToolCall},
		{"generic tool result", "tool_result", protocol.StreamEventToolResult},
		{"generic file change", "file_change", protocol.StreamEventFileChange},
		{"generic permission request", "permission_request", protocol.StreamEventPermissionRequest},
		{"generic subagent report", "subagent_report", protocol.StreamEventSubagentReport},
		{"generic status", "status", protocol.StreamEventStatus},
		{"generic error", "error", protocol.StreamEventError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			normalizer := NewNormalizer(caps, newTestClock(stamp).Now)
			event, ok, err := normalizer.Normalize(RawEvent{
				Type:      tc.rawType,
				SessionID: "session-1",
				TurnID:    "turn-1",
				Text:      "payload",
			})
			if err != nil {
				t.Fatalf("Normalize() error: %v", err)
			}
			if !ok {
				t.Fatal("Normalize() ignored a mapped event")
			}
			if event.Kind != tc.want {
				t.Fatalf("Kind = %q, want %q", event.Kind, tc.want)
			}
			if event.Seq != 1 || event.ID != "session-1-1" {
				t.Fatalf("Seq/ID = (%d, %q), want (1, session-1-1)", event.Seq, event.ID)
			}
			if !event.Timestamp.Equal(stamp) {
				t.Fatalf("Timestamp = %s, want %s", event.Timestamp, stamp)
			}
			if err := event.Validate(); err != nil {
				t.Fatalf("normalized event failed validation: %v", err)
			}
		})
	}
}

func TestNormalizerIgnoresUnknownType(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)
	event, ok, err := normalizer.Normalize(RawEvent{Type: "mystery", SessionID: "session-1"})
	if err != nil {
		t.Fatalf("Normalize() error: %v", err)
	}
	if ok {
		t.Fatalf("Normalize() accepted an unknown type: %+v", event)
	}
	if normalizer.Seq("session-1") != 0 {
		t.Fatal("ignored event consumed a sequence number")
	}
}

func TestNormalizerRequiresSessionID(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)
	_, ok, err := normalizer.Normalize(RawEvent{Type: "text", Text: "hello"})
	if ok {
		t.Fatal("Normalize() accepted an event without a session id")
	}
	if !errors.Is(err, ErrNormalize) {
		t.Fatalf("Normalize() error = %v, want ErrNormalize", err)
	}
}

func TestNormalizerSequencesPerSession(t *testing.T) {
	clock := newTestClock(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, clock.Now)

	order := []struct {
		sessionID string
		wantSeq   int64
	}{
		{"session-a", 1},
		{"session-b", 1},
		{"session-a", 2},
		{"session-a", 3},
		{"session-b", 2},
	}
	for _, step := range order {
		event, ok, err := normalizer.Normalize(RawEvent{Type: "text", SessionID: step.sessionID, Text: "chunk"})
		if err != nil || !ok {
			t.Fatalf("Normalize() = (ok=%v, err=%v), want success", ok, err)
		}
		if event.Seq != step.wantSeq {
			t.Fatalf("Seq for %s = %d, want %d", step.sessionID, event.Seq, step.wantSeq)
		}
	}
	if normalizer.Seq("session-a") != 3 || normalizer.Seq("session-b") != 2 {
		t.Fatalf("Seq() = (%d, %d), want (3, 2)", normalizer.Seq("session-a"), normalizer.Seq("session-b"))
	}
}

func TestNormalizerDerivesDefaultTitles(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)
	cases := []struct {
		name string
		raw  RawEvent
		want string
	}{
		{"tool call", RawEvent{Type: "tool_call", SessionID: "s", ToolName: "bash"}, "Tool call: bash"},
		{"tool call without name", RawEvent{Type: "tool_call", SessionID: "s"}, "Tool call"},
		{"tool result", RawEvent{Type: "tool_result", SessionID: "s", ToolName: "bash"}, "Tool result: bash"},
		{"file change", RawEvent{Type: "file_change", SessionID: "s", FilePath: "a.go"}, "File change: a.go"},
		{"permission", RawEvent{Type: "permission_request", SessionID: "s"}, "Permission request"},
		{"status", RawEvent{Type: "status", SessionID: "s"}, "Status update"},
		{"error", RawEvent{Type: "error", SessionID: "s"}, "Error"},
		{"explicit title", RawEvent{Type: "tool_call", SessionID: "s", ToolName: "bash", Title: "Run tests"}, "Run tests"},
		{"text has no title", RawEvent{Type: "text", SessionID: "s", Text: "hi"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event, ok, err := normalizer.Normalize(tc.raw)
			if err != nil || !ok {
				t.Fatalf("Normalize() = (ok=%v, err=%v), want success", ok, err)
			}
			if event.Title != tc.want {
				t.Fatalf("Title = %q, want %q", event.Title, tc.want)
			}
		})
	}
}

func TestNormalizerSubagentEnvelope(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)
	event, ok, err := normalizer.Normalize(RawEvent{
		Type:      "subagent_report",
		SessionID: "session-1",
		Subagent: &SubagentReport{
			RunID:      "run-7",
			WorkID:     "work-item",
			Role:       protocol.RunRoleReviewer,
			Model:      "model-x",
			Title:      "Review the diff",
			Verdict:    protocol.VerdictApprove,
			Summary:    "no concerns",
			BranchName: "feat/acp",
			PRURL:      "https://example.test/pr/1",
			DurationMs: 1234,
		},
	})
	if err != nil || !ok {
		t.Fatalf("Normalize() = (ok=%v, err=%v), want success", ok, err)
	}
	if event.Kind != protocol.StreamEventSubagentReport {
		t.Fatalf("Kind = %q, want subagent_report", event.Kind)
	}
	if event.Title != "Review the diff" || event.Text != "no concerns" || event.Model != "model-x" {
		t.Fatalf("derived fields = (%q, %q, %q)", event.Title, event.Text, event.Model)
	}
	if event.DurationMs != 1234 {
		t.Fatalf("DurationMs = %d, want 1234", event.DurationMs)
	}
	var decoded SubagentReport
	if err := json.Unmarshal(event.ToolInput, &decoded); err != nil {
		t.Fatalf("ToolInput is not a subagent envelope: %v", err)
	}
	if decoded.RunID != "run-7" || decoded.Verdict != protocol.VerdictApprove || decoded.PRURL != "https://example.test/pr/1" {
		t.Fatalf("decoded envelope = %+v", decoded)
	}
}

func TestNormalizerRejectsNegativeDuration(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)
	_, ok, err := normalizer.Normalize(RawEvent{Type: "tool_result", SessionID: "s", DurationMs: -1})
	if ok {
		t.Fatal("Normalize() accepted a negative duration")
	}
	if !errors.Is(err, ErrNormalize) {
		t.Fatalf("Normalize() error = %v, want ErrNormalize", err)
	}
}

func TestNormalizerConcurrent(t *testing.T) {
	normalizer := NewNormalizer(ProviderCapabilities{ID: "provider", Command: "provider"}, nil)

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]map[int64]bool{"session-a": {}, "session-b": {}}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			sessionID := "session-a"
			if worker%2 == 1 {
				sessionID = "session-b"
			}
			for i := 0; i < perWorker; i++ {
				event, ok, err := normalizer.Normalize(RawEvent{Type: "text", SessionID: sessionID, Text: "chunk"})
				if err != nil || !ok {
					t.Errorf("Normalize() = (ok=%v, err=%v), want success", ok, err)
					return
				}
				mu.Lock()
				if seen[sessionID][event.Seq] {
					t.Errorf("duplicate seq %d for %s", event.Seq, sessionID)
				}
				seen[sessionID][event.Seq] = true
				mu.Unlock()
			}
		}(worker)
	}
	wg.Wait()

	want := int64(workers / 2 * perWorker)
	for sessionID, seqs := range seen {
		if int64(len(seqs)) != want {
			t.Errorf("%s got %d unique seqs, want %d", sessionID, len(seqs), want)
		}
	}
}

func TestDecodeRawEvent(t *testing.T) {
	cases := []struct {
		name    string
		params  string
		wantOK  bool
		wantErr bool
		check   func(t *testing.T, raw RawEvent)
	}{
		{
			name:   "canonical tool call update",
			params: `{"sessionId":"s1","update":{"sessionUpdate":"tool_call","toolCallId":"c1","toolName":"read_file","title":"Read README","rawInput":{"path":"README.md"}}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Type != "tool_call" || raw.SessionID != "s1" {
					t.Fatalf("type/session = (%q, %q)", raw.Type, raw.SessionID)
				}
				if raw.ToolName != "read_file" || raw.Title != "Read README" {
					t.Fatalf("tool/title = (%q, %q)", raw.ToolName, raw.Title)
				}
				if summarizeToolInput(raw.ToolInput) != `{"path":"README.md"}` {
					t.Fatalf("tool input = %s", raw.ToolInput)
				}
			},
		},
		{
			name:   "tool call with kind and locations",
			params: `{"sessionId":"s1","update":{"sessionUpdate":"tool_call","kind":"edit","locations":[{"path":"internal/acp/client.go"}]}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.ToolName != "edit" {
					t.Fatalf("ToolName = %q, want edit", raw.ToolName)
				}
				if raw.FilePath != "internal/acp/client.go" {
					t.Fatalf("FilePath = %q, want internal/acp/client.go", raw.FilePath)
				}
			},
		},
		{
			name:   "content block array text",
			params: `{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":[{"type":"text","text":"hello"}]}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Text != "hello" {
					t.Fatalf("Text = %q, want hello", raw.Text)
				}
			},
		},
		{
			name:   "thinking delta object",
			params: `{"sessionId":"s1","update":{"sessionUpdate":"agent_thought_chunk","delta":{"text":"pondering"}}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Text != "pondering" {
					t.Fatalf("Text = %q, want pondering", raw.Text)
				}
			},
		},
		{
			name:   "tool result with object output and failed status",
			params: `{"sessionId":"s1","update":{"sessionUpdate":"tool_call_update","rawOutput":{"ok":false},"status":"failed","durationMs":42}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.ToolOutput != `{"ok":false}` {
					t.Fatalf("ToolOutput = %q", raw.ToolOutput)
				}
				if !raw.IsError {
					t.Fatal("IsError = false, want true for a failed tool update")
				}
				if raw.DurationMs != 42 {
					t.Fatalf("DurationMs = %d, want 42", raw.DurationMs)
				}
			},
		},
		{
			name:   "flat provider shape",
			params: `{"sessionId":"s2","type":"tool.call","toolName":"bash","input":{"cmd":"ls"},"durationMs":7}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Type != "tool.call" || raw.ToolName != "bash" || raw.DurationMs != 7 {
					t.Fatalf("raw = %+v", raw)
				}
				if summarizeToolInput(raw.ToolInput) != `{"cmd":"ls"}` {
					t.Fatalf("tool input = %s", raw.ToolInput)
				}
			},
		},
		{
			name:   "event object shape",
			params: `{"sessionId":"s3","event":{"type":"status","text":"completed"}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Type != "status" || raw.Text != "completed" {
					t.Fatalf("type/text = (%q, %q)", raw.Type, raw.Text)
				}
			},
		},
		{
			name:   "subagent report nested in update",
			params: `{"sessionId":"s4","update":{"sessionUpdate":"subagent_report","subagent":{"runId":"r1","role":"reviewer","verdict":"approve","summary":"ok","durationMs":9}}}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				if raw.Subagent == nil {
					t.Fatal("Subagent = nil, want decoded report")
				}
				if raw.Subagent.RunID != "r1" || raw.Subagent.Role != protocol.RunRoleReviewer {
					t.Fatalf("subagent = %+v", raw.Subagent)
				}
				if raw.Text != "ok" || raw.DurationMs != 9 {
					t.Fatalf("derived text/duration = (%q, %d)", raw.Text, raw.DurationMs)
				}
			},
		},
		{
			name:   "timestamp is parsed",
			params: `{"sessionId":"s5","type":"status","text":"x","timestamp":"2026-01-02T03:04:05Z"}`,
			wantOK: true,
			check: func(t *testing.T, raw RawEvent) {
				want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
				if !raw.Timestamp.Equal(want) {
					t.Fatalf("Timestamp = %s, want %s", raw.Timestamp, want)
				}
			},
		},
		{
			name:   "payload without type is ignored",
			params: `{"sessionId":"s6","update":{"text":"hello"}}`,
			wantOK: false,
		},
		{
			name:   "empty params are ignored",
			params: "",
			wantOK: false,
		},
		{
			name:    "invalid json fails",
			params:  "{not json",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, ok, err := decodeRawEvent(json.RawMessage(tc.params))
			if tc.wantErr {
				if !errors.Is(err, ErrNormalize) {
					t.Fatalf("decodeRawEvent() error = %v, want ErrNormalize", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeRawEvent() error: %v", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("decodeRawEvent() ok = %v, want %v", ok, tc.wantOK)
			}
			if tc.check != nil {
				tc.check(t, raw)
			}
		})
	}
}

// streamEvent builds a valid stream event for aggregator tests.
func streamEvent(id string, seq int64, kind protocol.AgentStreamEventKind, stamp time.Time) protocol.AgentStreamEvent {
	return protocol.AgentStreamEvent{
		ID:        id,
		SessionID: "sess-1",
		TurnID:    "turn-1",
		Seq:       seq,
		Kind:      kind,
		Timestamp: stamp,
	}
}

func TestTurnAggregatorFoldsFullTurn(t *testing.T) {
	base := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	clock := newTestClock(base)
	aggregator := NewTurnAggregator(clock.Now)

	thinking1 := streamEvent("e1", 1, protocol.StreamEventThinking, clock.Now())
	thinking1.Text = "let me think"
	if _, err := aggregator.Apply(thinking1); err != nil {
		t.Fatalf("Apply(thinking1) error: %v", err)
	}

	clock.Advance(time.Second)
	thinking2 := streamEvent("e2", 2, protocol.StreamEventThinking, clock.Now())
	thinking2.Text = " more"
	if _, err := aggregator.Apply(thinking2); err != nil {
		t.Fatalf("Apply(thinking2) error: %v", err)
	}

	toolCall := streamEvent("e3", 3, protocol.StreamEventToolCall, clock.Now())
	toolCall.ToolName = "read_file"
	toolCall.ToolInput = json.RawMessage(`{"path":"a.go"}`)
	if _, err := aggregator.Apply(toolCall); err != nil {
		t.Fatalf("Apply(toolCall) error: %v", err)
	}

	clock.Advance(500 * time.Millisecond)
	toolResult := streamEvent("e4", 4, protocol.StreamEventToolResult, clock.Now())
	toolResult.ToolName = "read_file"
	toolResult.ToolOutput = "file content"
	if _, err := aggregator.Apply(toolResult); err != nil {
		t.Fatalf("Apply(toolResult) error: %v", err)
	}

	text := streamEvent("e5", 5, protocol.StreamEventText, clock.Now())
	text.Text = "hello"
	if _, err := aggregator.Apply(text); err != nil {
		t.Fatalf("Apply(text) error: %v", err)
	}

	fileChange := streamEvent("e6", 6, protocol.StreamEventFileChange, clock.Now())
	fileChange.FilePath = "a.go"
	fileChange.DiffSummary = "+1 -1"
	if _, err := aggregator.Apply(fileChange); err != nil {
		t.Fatalf("Apply(fileChange) error: %v", err)
	}

	subagent := streamEvent("e7", 7, protocol.StreamEventSubagentReport, clock.Now())
	envelope, err := json.Marshal(SubagentReport{
		RunID:      "run-1",
		Role:       protocol.RunRoleReviewer,
		Title:      "Review diff",
		Verdict:    protocol.VerdictApprove,
		Summary:    "looks good",
		BranchName: "feat/acp",
		PRURL:      "https://example.test/pr/2",
		DurationMs: 30,
	})
	if err != nil {
		t.Fatalf("marshalling subagent envelope: %v", err)
	}
	subagent.ToolInput = envelope
	subagent.Title = "Review diff"
	subagent.Text = "looks good"
	if _, err := aggregator.Apply(subagent); err != nil {
		t.Fatalf("Apply(subagent) error: %v", err)
	}

	status := streamEvent("e8", 8, protocol.StreamEventStatus, clock.Now())
	status.Text = "completed"
	group, err := aggregator.Apply(status)
	if err != nil {
		t.Fatalf("Apply(status) error: %v", err)
	}

	if err := group.Validate(); err != nil {
		t.Fatalf("aggregated group failed validation: %v", err)
	}
	if group.ID != "sess-1:turn-1" || group.SessionID != "sess-1" || group.TurnID != "turn-1" {
		t.Fatalf("group identifiers = (%q, %q, %q)", group.ID, group.SessionID, group.TurnID)
	}
	if group.Status != protocol.TurnStatusCompleted {
		t.Fatalf("Status = %q, want completed", group.Status)
	}
	if !group.Collapsed {
		t.Fatal("Completed = false, want a collapsed group after completion")
	}
	if !group.StartedAt.Equal(base) {
		t.Fatalf("StartedAt = %s, want %s", group.StartedAt, base)
	}
	if group.EndedAt == nil {
		t.Fatal("EndedAt = nil, want the completion time")
	}
	if group.DurationMs != 1500 {
		t.Fatalf("DurationMs = %d, want 1500", group.DurationMs)
	}
	if len(group.Steps) != 6 {
		t.Fatalf("steps = %d, want 6: %+v", len(group.Steps), group.Steps)
	}

	steps := group.Steps
	if steps[0].Kind != stepKindThinking || steps[0].Detail != "let me think more" || steps[0].Label != "Thinking" {
		t.Fatalf("thinking step = %+v", steps[0])
	}
	if steps[1].Kind != stepKindToolCall || steps[1].Label != "Call read_file" {
		t.Fatalf("tool call step = %+v", steps[1])
	}
	if steps[1].Status != protocol.TurnStatusCompleted || steps[1].DurationMs != 500 {
		t.Fatalf("tool call step status/duration = (%q, %d), want (completed, 500)", steps[1].Status, steps[1].DurationMs)
	}
	if steps[1].Detail != "file content" {
		t.Fatalf("tool call step detail = %q, want the tool output", steps[1].Detail)
	}
	if steps[2].Kind != stepKindText || steps[2].Detail != "hello" || steps[2].Label != "Message" {
		t.Fatalf("text step = %+v", steps[2])
	}
	if steps[3].Kind != stepKindFileChange || steps[3].FilePath != "a.go" || steps[3].Detail != "+1 -1" {
		t.Fatalf("file change step = %+v", steps[3])
	}
	if steps[3].Label != "Edit a.go" {
		t.Fatalf("file change label = %q, want Edit a.go", steps[3].Label)
	}
	if steps[4].Kind != stepKindSubagent || steps[4].Label != "Subagent: Review diff" {
		t.Fatalf("subagent step = %+v", steps[4])
	}
	if steps[5].Kind != stepKindStatus || steps[5].Label != "Status: completed" {
		t.Fatalf("status step = %+v", steps[5])
	}

	if len(group.SubagentResults) != 1 {
		t.Fatalf("subagent results = %d, want 1", len(group.SubagentResults))
	}
	card := group.SubagentResults[0]
	if card.RunID != "run-1" || card.Role != protocol.RunRoleReviewer || card.Verdict != protocol.VerdictApprove {
		t.Fatalf("card = %+v", card)
	}
	if card.Title != "Review diff" || card.Summary != "looks good" || card.DurationMs != 30 {
		t.Fatalf("card content = %+v", card)
	}
	if card.BranchName != "feat/acp" || card.PRURL != "https://example.test/pr/2" {
		t.Fatalf("card delivery fields = %+v", card)
	}
}

func TestTurnAggregatorErrorKeepsGroupExpanded(t *testing.T) {
	base := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	clock := newTestClock(base)
	aggregator := NewTurnAggregator(clock.Now)

	thinking := streamEvent("e1", 1, protocol.StreamEventThinking, clock.Now())
	thinking.Text = "starting"
	if _, err := aggregator.Apply(thinking); err != nil {
		t.Fatalf("Apply(thinking) error: %v", err)
	}
	clock.Advance(2 * time.Second)

	failure := streamEvent("e2", 2, protocol.StreamEventError, clock.Now())
	failure.Text = "tool crashed"
	group, err := aggregator.Apply(failure)
	if err != nil {
		t.Fatalf("Apply(error) error: %v", err)
	}
	if group.Status != protocol.TurnStatusFailed {
		t.Fatalf("Status = %q, want failed", group.Status)
	}
	if group.Collapsed {
		t.Fatal("Collapsed = true, want failed groups to stay expanded")
	}
	if group.EndedAt == nil || group.DurationMs != 2000 {
		t.Fatalf("EndedAt/DurationMs = (%v, %d), want set and 2000", group.EndedAt, group.DurationMs)
	}
	if len(group.Steps) != 2 || group.Steps[1].Kind != stepKindError || group.Steps[1].Status != protocol.TurnStatusFailed {
		t.Fatalf("steps = %+v", group.Steps)
	}
	if group.Steps[1].Detail != "tool crashed" || group.Steps[1].Label != "Error" {
		t.Fatalf("error step = %+v", group.Steps[1])
	}
}

func TestTurnAggregatorToolResultWithoutCall(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)
	result := streamEvent("e1", 1, protocol.StreamEventToolResult, clock.Now())
	result.ToolName = "bash"
	result.ToolOutput = "output"
	group, err := aggregator.Apply(result)
	if err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	if len(group.Steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(group.Steps))
	}
	step := group.Steps[0]
	if step.Kind != stepKindToolResult || step.Label != "Result bash" || step.Detail != "output" {
		t.Fatalf("step = %+v", step)
	}
	if step.Status != protocol.TurnStatusCompleted {
		t.Fatalf("Status = %q, want completed", step.Status)
	}
	if group.Status != protocol.TurnStatusRunning {
		t.Fatalf("group Status = %q, want running", group.Status)
	}
}

func TestTurnAggregatorDoesNotMergeAcrossSteps(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)
	first := streamEvent("e1", 1, protocol.StreamEventThinking, clock.Now())
	first.Text = "first"
	toolCall := streamEvent("e2", 2, protocol.StreamEventToolCall, clock.Now())
	toolCall.ToolName = "bash"
	second := streamEvent("e3", 3, protocol.StreamEventThinking, clock.Now())
	second.Text = "second"
	for _, event := range []protocol.AgentStreamEvent{first, toolCall, second} {
		if _, err := aggregator.Apply(event); err != nil {
			t.Fatalf("Apply(%s) error: %v", event.ID, err)
		}
	}
	group, ok := aggregator.Snapshot("sess-1", "turn-1")
	if !ok {
		t.Fatal("Snapshot() did not find the group")
	}
	if len(group.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(group.Steps))
	}
	if group.Steps[0].Detail != "first" || group.Steps[2].Detail != "second" {
		t.Fatalf("thinking steps = %+v", group.Steps)
	}
}

func TestTurnAggregatorIsolatesSessionsAndTurns(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)

	events := []protocol.AgentStreamEvent{
		{ID: "a1", SessionID: "s1", TurnID: "t1", Seq: 1, Kind: protocol.StreamEventText, Text: "one", Timestamp: clock.Now()},
		{ID: "b1", SessionID: "s2", TurnID: "t1", Seq: 1, Kind: protocol.StreamEventText, Text: "two", Timestamp: clock.Now()},
		{ID: "c1", SessionID: "s1", TurnID: "t2", Seq: 2, Kind: protocol.StreamEventText, Text: "three", Timestamp: clock.Now()},
		{ID: "d1", SessionID: "s1", TurnID: "", Seq: 3, Kind: protocol.StreamEventText, Text: "four", Timestamp: clock.Now()},
	}
	for _, event := range events {
		if _, err := aggregator.Apply(event); err != nil {
			t.Fatalf("Apply(%s) error: %v", event.ID, err)
		}
	}
	if aggregator.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", aggregator.Len())
	}
	if got := len(aggregator.Groups("s1")); got != 3 {
		t.Fatalf("Groups(s1) = %d, want 3", got)
	}
	if got := len(aggregator.Groups("s2")); got != 1 {
		t.Fatalf("Groups(s2) = %d, want 1", got)
	}
	if got := len(aggregator.Groups("")); got != 4 {
		t.Fatalf("Groups(\"\") = %d, want 4", got)
	}
	group, ok := aggregator.Snapshot("s1", "")
	if !ok {
		t.Fatal("Snapshot() did not find the turn-less group")
	}
	if group.ID != "s1" || group.Title != "Agent turn" {
		t.Fatalf("turn-less group = (%q, %q)", group.ID, group.Title)
	}
	if _, ok := aggregator.Snapshot("missing", "turn"); ok {
		t.Fatal("Snapshot() found a group that does not exist")
	}
}

func TestTurnAggregatorFinish(t *testing.T) {
	base := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	clock := newTestClock(base)
	aggregator := NewTurnAggregator(clock.Now)

	toolCall := streamEvent("e1", 1, protocol.StreamEventToolCall, clock.Now())
	toolCall.ToolName = "bash"
	if _, err := aggregator.Apply(toolCall); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	clock.Advance(2 * time.Second)

	if _, _, err := aggregator.Finish("sess-1", "turn-1", protocol.TurnStatusRunning); !errors.Is(err, ErrAggregate) {
		t.Fatalf("Finish(running) error = %v, want ErrAggregate", err)
	}
	if _, _, err := aggregator.Finish("sess-1", "turn-1", protocol.TurnWorkGroupStatus("bogus")); !errors.Is(err, ErrAggregate) {
		t.Fatalf("Finish(bogus) error = %v, want ErrAggregate", err)
	}
	if _, ok, err := aggregator.Finish("missing", "turn-1", protocol.TurnStatusCancelled); err != nil || ok {
		t.Fatalf("Finish(missing) = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	group, ok, err := aggregator.Finish("sess-1", "turn-1", protocol.TurnStatusCancelled)
	if err != nil {
		t.Fatalf("Finish(cancelled) error: %v", err)
	}
	if !ok {
		t.Fatal("Finish(cancelled) did not find the group")
	}
	if group.Status != protocol.TurnStatusCancelled {
		t.Fatalf("Status = %q, want cancelled", group.Status)
	}
	if !group.Collapsed {
		t.Fatal("Collapsed = false, want cancelled groups collapsed")
	}
	if group.DurationMs != 2000 {
		t.Fatalf("DurationMs = %d, want 2000", group.DurationMs)
	}
	if len(group.Steps) != 1 || group.Steps[0].Status != protocol.TurnStatusCancelled || group.Steps[0].DurationMs != 2000 {
		t.Fatalf("open step was not closed with the turn status: %+v", group.Steps)
	}
}

func TestTurnAggregatorSetCollapsed(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)
	status := streamEvent("e1", 1, protocol.StreamEventStatus, clock.Now())
	status.Text = "completed"
	if _, err := aggregator.Apply(status); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	group, ok := aggregator.SetCollapsed("sess-1", "turn-1", false)
	if !ok {
		t.Fatal("SetCollapsed() did not find the group")
	}
	if group.Collapsed {
		t.Fatal("Collapsed = true after SetCollapsed(false)")
	}
	if _, ok := aggregator.SetCollapsed("missing", "turn", false); ok {
		t.Fatal("SetCollapsed() found a group that does not exist")
	}
}

func TestTurnAggregatorRejectsInvalidEvent(t *testing.T) {
	aggregator := NewTurnAggregator(nil)
	if _, err := aggregator.Apply(protocol.AgentStreamEvent{}); !errors.Is(err, ErrAggregate) {
		t.Fatalf("Apply(invalid) error = %v, want ErrAggregate", err)
	}
	if aggregator.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 after a rejected event", aggregator.Len())
	}
}

func TestTurnAggregatorSnapshotsAreIsolated(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)
	text := streamEvent("e1", 1, protocol.StreamEventText, clock.Now())
	text.Text = "hello"
	group, err := aggregator.Apply(text)
	if err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	group.Steps[0].Label = "mutated"
	group.Steps = append(group.Steps, protocol.TurnWorkStep{ID: "injected", Label: "injected", Status: protocol.TurnStatusCompleted})

	fresh, ok := aggregator.Snapshot("sess-1", "turn-1")
	if !ok {
		t.Fatal("Snapshot() did not find the group")
	}
	if len(fresh.Steps) != 1 {
		t.Fatalf("steps = %d, want 1 after mutating an earlier snapshot", len(fresh.Steps))
	}
	if fresh.Steps[0].Label != "Message" {
		t.Fatalf("label = %q, want Message", fresh.Steps[0].Label)
	}
}

func TestTurnAggregatorBoundsStepDetail(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)
	long := strings.Repeat("x", maxStepDetailRunes*2)
	text := streamEvent("e1", 1, protocol.StreamEventText, clock.Now())
	text.Text = long
	group, err := aggregator.Apply(text)
	if err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	detail := group.Steps[0].Detail
	if len(detail) > maxStepDetailRunes {
		t.Fatalf("detail length = %d, want <= %d", len(detail), maxStepDetailRunes)
	}
	if !strings.HasSuffix(detail, "...") {
		t.Fatalf("truncated detail %q is missing the ellipsis suffix", detail)
	}
}

func TestTurnAggregatorConcurrentApplyAndSnapshot(t *testing.T) {
	clock := newTestClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)

	const workers = 10
	const perWorker = 20
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				event := streamEvent(
					"e-"+string(rune('a'+worker))+"-"+string(rune('0'+i%10)),
					int64(worker*perWorker+i+1),
					protocol.StreamEventToolResult,
					clock.Now(),
				)
				event.ToolName = "bash"
				event.ToolOutput = "out"
				if _, err := aggregator.Apply(event); err != nil {
					t.Errorf("Apply() error: %v", err)
					return
				}
			}
		}(worker)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if group, ok := aggregator.Snapshot("sess-1", "turn-1"); ok {
				_ = group.Validate()
			}
			_ = aggregator.Groups("sess-1")
			_, _, _ = aggregator.Finish("sess-1", "turn-1", protocol.TurnStatusCompleted)
		}
	}()
	wg.Wait()

	group, ok := aggregator.Snapshot("sess-1", "turn-1")
	if !ok {
		t.Fatal("Snapshot() did not find the group")
	}
	if len(group.Steps) != workers*perWorker {
		t.Fatalf("steps = %d, want %d", len(group.Steps), workers*perWorker)
	}
	if err := group.Validate(); err != nil {
		t.Fatalf("group failed validation: %v", err)
	}
}

func TestTurnAggregatorPreservesStructuredToolInputAndOutput(t *testing.T) {
	clock := newTestClock(time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)

	call := streamEvent("e1", 1, protocol.StreamEventToolCall, clock.Now())
	call.ToolName = "bash"
	call.ToolCallID = "call-1"
	call.ToolInput = json.RawMessage(`{"command":"go test ./...","timeout":30}`)
	if _, err := aggregator.Apply(call); err != nil {
		t.Fatalf("Apply(call) error: %v", err)
	}

	clock.Advance(250 * time.Millisecond)
	longOutput := strings.Repeat("line output 1234567890\n", 120) // > 2KB, > maxStepDetailRunes
	result := streamEvent("e2", 2, protocol.StreamEventToolResult, clock.Now())
	result.ToolName = "bash"
	result.ToolCallID = "call-1"
	result.ToolOutput = longOutput
	result.IsError = true
	group, err := aggregator.Apply(result)
	if err != nil {
		t.Fatalf("Apply(result) error: %v", err)
	}
	if len(group.Steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(group.Steps))
	}
	step := group.Steps[0]
	if step.ToolName != "bash" {
		t.Fatalf("ToolName = %q, want bash", step.ToolName)
	}
	wantInput := "{\n  \"command\": \"go test ./...\",\n  \"timeout\": 30\n}"
	if step.Input != wantInput {
		t.Fatalf("Input was lost or overwritten: got %q, want %q", step.Input, wantInput)
	}
	if step.Output != longOutput {
		t.Fatalf("Output len = %d, want full %d bytes", len(step.Output), len(longOutput))
	}
	if !step.IsError || step.Status != protocol.TurnStatusFailed {
		t.Fatalf("IsError/Status = (%v, %q), want (true, failed)", step.IsError, step.Status)
	}
	if len(step.Detail) > maxStepDetailRunes {
		t.Fatalf("Detail len = %d, want <= %d", len(step.Detail), maxStepDetailRunes)
	}
}

func TestTurnAggregatorPreservesFileDiffAndThinkingOutput(t *testing.T) {
	clock := newTestClock(time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)

	part1 := strings.Repeat("reasoning part one ", 80)
	part2 := strings.Repeat("reasoning part two ", 80)
	t1 := streamEvent("e1", 1, protocol.StreamEventThinking, clock.Now())
	t1.Text = part1
	t2 := streamEvent("e2", 2, protocol.StreamEventThinking, clock.Now())
	t2.Text = part2
	if _, err := aggregator.Apply(t1); err != nil {
		t.Fatalf("Apply(t1) error: %v", err)
	}
	if _, err := aggregator.Apply(t2); err != nil {
		t.Fatalf("Apply(t2) error: %v", err)
	}

	fullDiff := "--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,4 @@\n" + strings.Repeat("+added line\n", 150)
	fc := streamEvent("e3", 3, protocol.StreamEventFileChange, clock.Now())
	fc.FilePath = "foo.go"
	fc.DiffSummary = fullDiff
	group, err := aggregator.Apply(fc)
	if err != nil {
		t.Fatalf("Apply(fc) error: %v", err)
	}
	if len(group.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(group.Steps))
	}
	thinking := group.Steps[0]
	if thinking.Output != part1+part2 {
		t.Fatalf("thinking Output len = %d, want %d", len(thinking.Output), len(part1+part2))
	}
	if len(thinking.Detail) > maxStepDetailRunes {
		t.Fatalf("thinking Detail len = %d, want <= %d", len(thinking.Detail), maxStepDetailRunes)
	}
	fileStep := group.Steps[1]
	if fileStep.Diff != fullDiff {
		t.Fatalf("fileStep Diff len = %d, want %d", len(fileStep.Diff), len(fullDiff))
	}
	if len(fileStep.Detail) > maxStepDetailRunes {
		t.Fatalf("fileStep Detail len = %d, want <= %d", len(fileStep.Detail), maxStepDetailRunes)
	}
}

func TestTurnAggregatorTruncatesOversizedStructuredPayloads(t *testing.T) {
	clock := newTestClock(time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC))
	aggregator := NewTurnAggregator(clock.Now)

	hugeInputVal := strings.Repeat("你", maxStepInputBytes) // multibyte UTF-8 exceeding 32KB
	rawInput, err := json.Marshal(map[string]string{"payload": hugeInputVal})
	if err != nil {
		t.Fatalf("marshal huge input: %v", err)
	}
	call := streamEvent("e1", 1, protocol.StreamEventToolCall, clock.Now())
	call.ToolName = "write"
	call.ToolCallID = "call-big"
	call.ToolInput = rawInput
	if _, err := aggregator.Apply(call); err != nil {
		t.Fatalf("Apply(call) error: %v", err)
	}

	result := streamEvent("e2", 2, protocol.StreamEventToolResult, clock.Now())
	result.ToolName = "write"
	result.ToolCallID = "call-big"
	result.ToolOutput = strings.Repeat("out", maxStepOutputBytes)
	if _, err := aggregator.Apply(result); err != nil {
		t.Fatalf("Apply(result) error: %v", err)
	}

	fc := streamEvent("e3", 3, protocol.StreamEventFileChange, clock.Now())
	fc.FilePath = "big.go"
	fc.Text = strings.Repeat("+diff\n", maxStepDiffBytes)
	if _, err := aggregator.Apply(fc); err != nil {
		t.Fatalf("Apply(fc) error: %v", err)
	}

	th := streamEvent("e4", 4, protocol.StreamEventThinking, clock.Now())
	th.Text = strings.Repeat("思", maxStepThinkingBytes)
	group, err := aggregator.Apply(th)
	if err != nil {
		t.Fatalf("Apply(th) error: %v", err)
	}

	toolStep := group.Steps[0]
	if len(toolStep.Input) > maxStepInputBytes || !strings.HasSuffix(toolStep.Input, stepTruncatedMarker) {
		t.Fatalf("tool Input not safely truncated: len=%d suffix=%v", len(toolStep.Input), strings.HasSuffix(toolStep.Input, stepTruncatedMarker))
	}
	if len(toolStep.Output) > maxStepOutputBytes || !strings.HasSuffix(toolStep.Output, stepTruncatedMarker) {
		t.Fatalf("tool Output not safely truncated: len=%d suffix=%v", len(toolStep.Output), strings.HasSuffix(toolStep.Output, stepTruncatedMarker))
	}
	diffStep := group.Steps[1]
	if len(diffStep.Diff) > maxStepDiffBytes || !strings.HasSuffix(diffStep.Diff, stepTruncatedMarker) {
		t.Fatalf("file Diff not safely truncated: len=%d suffix=%v", len(diffStep.Diff), strings.HasSuffix(diffStep.Diff, stepTruncatedMarker))
	}
	thinkStep := group.Steps[2]
	if len(thinkStep.Output) > maxStepThinkingBytes || !strings.HasSuffix(thinkStep.Output, stepTruncatedMarker) {
		t.Fatalf("thinking Output not safely truncated: len=%d suffix=%v", len(thinkStep.Output), strings.HasSuffix(thinkStep.Output, stepTruncatedMarker))
	}
	if err := group.Validate(); err != nil {
		t.Fatalf("group failed validation: %v", err)
	}
}
