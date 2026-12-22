package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// realTurnUpdates is the session/update sequence captured from OpenCode 2.6.6
// for one edit tool call, in arrival order. The commentary updates OpenCode
// sends at the start and end of a turn must be ignored without failing the
// stream.
var realTurnUpdates = []string{
	`{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"init","description":"Create AGENTS.md"}]}`,
	`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","name":"Model","currentValue":"gpt"}]}`,
	`{"sessionUpdate":"session_info_update","title":"Fix the failing test"}`,
	`{"sessionUpdate":"agent_thought_chunk","messageId":"m1","content":{"type":"text","text":"The"}}`,
	`{"sessionUpdate":"tool_call","toolCallId":"call_A","name":"edit","title":"edit","kind":"edit","status":"pending","locations":[],"rawInput":{}}`,
	`{"sessionUpdate":"tool_call_update","toolCallId":"call_A","status":"in_progress","kind":"edit","title":"edit","locations":[{"path":"/p/a.txt"}],"rawInput":{"newString":"hello\nworld","oldString":"hello","path":"/p/a.txt"}}`,
	`{"sessionUpdate":"tool_call_update","toolCallId":"call_A","status":"completed","locations":[{"path":"/p/a.txt"}],"content":[{"type":"content","content":{"type":"text","text":"Edited a.txt (1 replacement)"}},{"type":"diff","path":"/p/a.txt","oldText":"hello\n","newText":"hello\nworld\n"}],"rawOutput":{"metadata":{"files":[]}}}`,
	`{"sessionUpdate":"agent_message_chunk","messageId":"m2","content":{"type":"text","text":"done"}}`,
	`{"sessionUpdate":"usage_update","used":16927,"size":200000}`,
}

// realTurnIgnored lists the indexes of realTurnUpdates that must not produce a
// stream event.
var realTurnIgnored = map[int]bool{0: true, 1: true, 2: true, 8: true}

// sessionUpdateParams wraps one raw update in the canonical session/update
// params payload.
func sessionUpdateParams(t *testing.T, sessionID, update string) json.RawMessage {
	t.Helper()
	params, err := json.Marshal(map[string]any{"sessionId": sessionID, "update": json.RawMessage(update)})
	if err != nil {
		t.Fatalf("encoding session/update params: %v", err)
	}
	return params
}

func TestNormalizerRealOpencodeToolSequence(t *testing.T) {
	clock := newTestClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	caps := mockCapabilities("opencode", true, false)
	normalizer := NewNormalizer(caps, clock.Now)
	aggregator := NewTurnAggregator(clock.Now)

	var events []protocol.AgentStreamEvent
	var afterInProgress, afterCompleted protocol.TurnWorkGroup
	for index, update := range realTurnUpdates {
		raw, _, err := decodeRawEvent(sessionUpdateParams(t, "ses_1", update))
		if err != nil {
			t.Fatalf("update %d: decodeRawEvent() error: %v", index, err)
		}
		event, ok, err := normalizer.Normalize(raw)
		if err != nil {
			t.Fatalf("update %d: Normalize() error: %v", index, err)
		}
		if realTurnIgnored[index] {
			if ok {
				t.Fatalf("update %d produced %+v, want it ignored", index, event)
			}
			continue
		}
		if !ok {
			t.Fatalf("update %d produced no stream event", index)
		}
		events = append(events, event)
		if _, err := aggregator.Apply(event); err != nil {
			t.Fatalf("update %d: Apply() error: %v", index, err)
		}
		switch raw.Status {
		case "in_progress":
			afterInProgress, _ = aggregator.Snapshot("ses_1", "")
		case "completed":
			afterCompleted, _ = aggregator.Snapshot("ses_1", "")
		}
	}

	wantKinds := []protocol.AgentStreamEventKind{
		protocol.StreamEventThinking,
		protocol.StreamEventToolCall,
		protocol.StreamEventToolCall,
		protocol.StreamEventToolResult,
		protocol.StreamEventText,
	}
	if len(events) != len(wantKinds) {
		t.Fatalf("events = %d, want %d: %+v", len(events), len(wantKinds), events)
	}
	for i, want := range wantKinds {
		if events[i].Kind != want {
			t.Fatalf("event %d kind = %q, want %q", i, events[i].Kind, want)
		}
	}
	if events[0].Text != "The" || events[4].Text != "done" {
		t.Fatalf("text events = (%q, %q), want (The, done)", events[0].Text, events[4].Text)
	}
	for i, event := range events[1:4] {
		if event.ToolCallID != "call_A" {
			t.Fatalf("tool event %d ToolCallID = %q, want call_A", i+1, event.ToolCallID)
		}
		if event.ToolName != "edit" {
			t.Fatalf("tool event %d ToolName = %q, want the remembered edit name", i+1, event.ToolName)
		}
	}
	completedEvent := events[3]
	if completedEvent.ToolOutput != "Edited a.txt (1 replacement)" {
		t.Fatalf("ToolOutput = %q, want the readable content text", completedEvent.ToolOutput)
	}
	if completedEvent.FilePath != "/p/a.txt" {
		t.Fatalf("FilePath = %q, want /p/a.txt", completedEvent.FilePath)
	}
	if completedEvent.DiffSummary != "+1 -0" {
		t.Fatalf("DiffSummary = %q, want +1 -0", completedEvent.DiffSummary)
	}

	if len(afterInProgress.Steps) != 2 {
		t.Fatalf("steps after in_progress = %d, want 2 (thinking and tool): %+v", len(afterInProgress.Steps), afterInProgress.Steps)
	}
	running := afterInProgress.Steps[1]
	if running.Status != protocol.TurnStatusRunning {
		t.Fatalf("tool step status after in_progress = %q, want running", running.Status)
	}
	if running.FilePath != "/p/a.txt" {
		t.Fatalf("tool step FilePath after in_progress = %q, want /p/a.txt", running.FilePath)
	}

	if len(afterCompleted.Steps) != 2 {
		t.Fatalf("steps after completed = %d, want 2: %+v", len(afterCompleted.Steps), afterCompleted.Steps)
	}
	finished := afterCompleted.Steps[1]
	if finished.Status != protocol.TurnStatusCompleted {
		t.Fatalf("tool step status after completed = %q, want completed", finished.Status)
	}
	if finished.Detail != "Edited a.txt (1 replacement)" {
		t.Fatalf("tool step detail = %q, want the readable tool text", finished.Detail)
	}
	if finished.ID != running.ID {
		t.Fatalf("step id changed between in_progress and completed: %q then %q", running.ID, finished.ID)
	}
}

func TestClientRealOpencodeTurn(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		for _, update := range realTurnUpdates {
			if err := a.notifyRaw(sessionID, json.RawMessage(update)); err != nil {
				return promptOutcome{}, err
			}
		}
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("opencode-real", true, false), agent.serve, WithEventHandler(collector.handle))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	result, err := client.Prompt(ctx, sessionID, "fix the failing test")
	if err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if result.StopReason != "end_turn" {
		t.Fatalf("StopReason = %q, want end_turn", result.StopReason)
	}
	if result.TurnID == "" {
		t.Fatal("TurnID is empty, want the turn the prompt opened")
	}

	// The answer to the prompt can overtake the last update.
	events := collector.snapshot()
	for len(events) < 5 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
		events = collector.snapshot()
	}
	if len(events) != 5 {
		t.Fatalf("events = %d, want only the 5 mapped updates: %+v", len(events), events)
	}
	for _, event := range events {
		if event.TurnID != result.TurnID {
			t.Fatalf("event %s TurnID = %q, want %q", event.ID, event.TurnID, result.TurnID)
		}
	}

	group, ok := client.Aggregator().Snapshot(sessionID, result.TurnID)
	if !ok {
		t.Fatalf("Aggregator() has no group for turn %q", result.TurnID)
	}
	if group.Status != protocol.TurnStatusCompleted {
		t.Fatalf("group status = %q, want completed", group.Status)
	}
	toolSteps := 0
	var toolStep protocol.TurnWorkStep
	for _, step := range group.Steps {
		if step.Kind == stepKindToolCall {
			toolSteps++
			toolStep = step
		}
	}
	if toolSteps != 1 {
		t.Fatalf("tool steps = %d, want 1: %+v", toolSteps, group.Steps)
	}
	if toolStep.Status != protocol.TurnStatusCompleted {
		t.Fatalf("tool step status = %q, want completed", toolStep.Status)
	}
	if toolStep.FilePath != "/p/a.txt" {
		t.Fatalf("tool step FilePath = %q, want /p/a.txt", toolStep.FilePath)
	}
}

func TestNormalizerParallelSameNameTools(t *testing.T) {
	updates := []string{
		`{"sessionUpdate":"tool_call","toolCallId":"call_A","name":"edit","title":"edit A","kind":"edit","status":"pending","rawInput":{"path":"/p/a.txt"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"call_B","name":"edit","title":"edit B","kind":"edit","status":"pending","rawInput":{"path":"/p/b.txt"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call_B","status":"completed","locations":[{"path":"/p/b.txt"}],"content":[{"type":"text","text":"Edited b.txt"}]}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call_A","status":"completed","locations":[{"path":"/p/a.txt"}],"content":[{"type":"text","text":"Edited a.txt"}]}`,
	}
	clock := newTestClock(time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC))
	normalizer := NewNormalizer(mockCapabilities("opencode", true, false), clock.Now)
	aggregator := NewTurnAggregator(clock.Now)

	apply := func(update string) protocol.TurnWorkGroup {
		t.Helper()
		raw, _, err := decodeRawEvent(sessionUpdateParams(t, "ses_1", update))
		if err != nil {
			t.Fatalf("decodeRawEvent() error: %v", err)
		}
		event, ok, err := normalizer.Normalize(raw)
		if err != nil || !ok {
			t.Fatalf("Normalize() = (%+v, %v, %v), want a stream event", event, ok, err)
		}
		group, err := aggregator.Apply(event)
		if err != nil {
			t.Fatalf("Apply() error: %v", err)
		}
		return group
	}

	apply(updates[0])
	apply(updates[1])
	afterB := apply(updates[2])
	if len(afterB.Steps) != 2 {
		t.Fatalf("steps = %d, want the two parallel tool calls to stay separate: %+v", len(afterB.Steps), afterB.Steps)
	}
	if afterB.Steps[0].Status != protocol.TurnStatusRunning {
		t.Fatalf("call_A status = %q, want running while call_B finished", afterB.Steps[0].Status)
	}
	if afterB.Steps[1].Status != protocol.TurnStatusCompleted {
		t.Fatalf("call_B status = %q, want completed", afterB.Steps[1].Status)
	}
	if afterB.Steps[1].FilePath != "/p/b.txt" {
		t.Fatalf("call_B FilePath = %q, want /p/b.txt", afterB.Steps[1].FilePath)
	}

	afterA := apply(updates[3])
	if len(afterA.Steps) != 2 {
		t.Fatalf("steps = %d, want 2: %+v", len(afterA.Steps), afterA.Steps)
	}
	if afterA.Steps[0].Status != protocol.TurnStatusCompleted || afterA.Steps[0].FilePath != "/p/a.txt" {
		t.Fatalf("call_A step = %+v, want completed at /p/a.txt", afterA.Steps[0])
	}
	if afterA.Steps[1].Status != protocol.TurnStatusCompleted || afterA.Steps[1].FilePath != "/p/b.txt" {
		t.Fatalf("call_B step = %+v, want completed at /p/b.txt", afterA.Steps[1])
	}
}

func TestNormalizerReleasesFinishedToolCalls(t *testing.T) {
	normalizer := NewNormalizer(mockCapabilities("opencode", true, false), time.Now)
	updates := []string{
		`{"sessionUpdate":"tool_call","toolCallId":"call_A","name":"edit","title":"edit","status":"pending","rawInput":{}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call_A","status":"completed","content":[{"type":"text","text":"done"}]}`,
	}
	for _, update := range updates {
		raw, _, err := decodeRawEvent(sessionUpdateParams(t, "ses_1", update))
		if err != nil {
			t.Fatalf("decodeRawEvent() error: %v", err)
		}
		if _, _, err := normalizer.Normalize(raw); err != nil {
			t.Fatalf("Normalize() error: %v", err)
		}
	}
	if info, ok := normalizer.recallToolCall("ses_1", "call_A"); ok {
		t.Fatalf("tool call memory survived the result: %+v", info)
	}

	for i := 0; i < maxTrackedToolCalls+10; i++ {
		normalizer.rememberToolCall("ses_2", fmt.Sprintf("call-%d", i), toolCallInfo{name: "edit"})
	}
	normalizer.mu.Lock()
	tracked := 0
	if state, ok := normalizer.tools["ses_2"]; ok {
		tracked = len(state.entries)
	}
	normalizer.mu.Unlock()
	if tracked > maxTrackedToolCalls {
		t.Fatalf("tracked tool calls = %d, want at most %d", tracked, maxTrackedToolCalls)
	}

	normalizer.ReleaseSession("ses_2")
	normalizer.mu.Lock()
	_, stillTracked := normalizer.tools["ses_2"]
	normalizer.mu.Unlock()
	if stillTracked {
		t.Fatal("ReleaseSession() kept the session tool memory")
	}
}
