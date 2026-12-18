package acpserver

import (
	"encoding/json"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
)

func TestNormalizeEventMapsToolCalls(t *testing.T) {
	ev := protocol.Event{
		Kind:    agent.EventRunTool,
		Payload: json.RawMessage(`{"tool":"runPreset","callId":"call-1","preset":"go test","isError":false,"denied":false}`),
	}
	update := normalizeEvent("run-1", ev)
	if update.SessionUpdate != UpdateToolCall {
		t.Fatalf("sessionUpdate = %q, want %q", update.SessionUpdate, UpdateToolCall)
	}
	if update.RunID != "run-1" {
		t.Fatalf("runId = %q, want run-1", update.RunID)
	}
	if update.ToolName != "runPreset" || update.ToolCallID != "call-1" {
		t.Fatalf("tool = %q/%q, want runPreset/call-1", update.ToolName, update.ToolCallID)
	}
	if update.Status != ToolStatusCompleted {
		t.Fatalf("status = %q, want %q", update.Status, ToolStatusCompleted)
	}
	if string(update.Detail) != string(ev.Payload) {
		t.Fatalf("detail = %s, want the original payload", update.Detail)
	}
}

func TestNormalizeEventMapsFailedToolCalls(t *testing.T) {
	cases := map[string]string{
		"error":  `{"tool":"runPreset","callId":"call-2","isError":true}`,
		"denied": `{"tool":"runPreset","callId":"call-3","denied":true}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			update := normalizeEvent("run-2", protocol.Event{Kind: agent.EventRunTool, Payload: json.RawMessage(payload)})
			if update.Status != ToolStatusFailed {
				t.Fatalf("status = %q, want %q", update.Status, ToolStatusFailed)
			}
		})
	}
}

func TestNormalizeEventMapsRunLifecycleToProgress(t *testing.T) {
	started := normalizeEvent("run-3", protocol.Event{Kind: agent.EventRunStarted, Payload: json.RawMessage(`{"role":"worker"}`)})
	if started.SessionUpdate != UpdateProgress {
		t.Fatalf("sessionUpdate = %q, want %q", started.SessionUpdate, UpdateProgress)
	}
	if started.Kind != agent.EventRunStarted {
		t.Fatalf("kind = %q, want %q", started.Kind, agent.EventRunStarted)
	}
	if started.Status != "started" {
		t.Fatalf("status = %q, want started", started.Status)
	}

	finished := normalizeEvent("run-3", protocol.Event{Kind: agent.EventRunFinished})
	if finished.Status != "finished" {
		t.Fatalf("status = %q, want finished", finished.Status)
	}

	step := normalizeEvent("run-3", protocol.Event{Kind: agent.EventRunStep})
	if step.Status != "running" {
		t.Fatalf("status = %q, want running", step.Status)
	}
}

func TestScopePathsOrDefaultCopiesOrFallsBack(t *testing.T) {
	if got := scopePathsOrDefault(nil); len(got) != 1 || got[0] != "**" {
		t.Fatalf("scopePathsOrDefault(nil) = %v, want the default scope", got)
	}
	provided := []string{"workbee/**"}
	got := scopePathsOrDefault(provided)
	if len(got) != 1 || got[0] != "workbee/**" {
		t.Fatalf("scopePathsOrDefault = %v, want the provided scope", got)
	}
	provided[0] = "mutated"
	if got[0] != "workbee/**" {
		t.Fatal("scopePathsOrDefault aliased the caller slice")
	}
}
