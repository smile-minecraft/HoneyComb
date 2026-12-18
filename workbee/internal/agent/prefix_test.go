package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

func TestPrefixHashChangesWithEveryPrefixPart(t *testing.T) {
	t.Parallel()
	tools := []llm.ToolDef{
		{Name: "read", Description: "read a file", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	base := PrefixHash(testModel, "system", tools)
	if len(base) != 64 {
		t.Fatalf("PrefixHash length = %d, want a SHA-256 hex digest", len(base))
	}
	if base != PrefixHash(testModel, "system", tools) {
		t.Fatal("PrefixHash is not deterministic")
	}
	if base == PrefixHash("another-model", "system", tools) {
		t.Fatal("PrefixHash ignores the model")
	}
	if base == PrefixHash(testModel, "other system", tools) {
		t.Fatal("PrefixHash ignores the system prompt")
	}
	reordered := []llm.ToolDef{
		{Name: "write", Description: "write a file", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "read", Description: "read a file", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	if base == PrefixHash(testModel, "system", reordered) {
		t.Fatal("PrefixHash ignores the tool list")
	}
	reorderedAgain := []llm.ToolDef{reordered[1], reordered[0]}
	if PrefixHash(testModel, "system", reordered) != PrefixHash(testModel, "system", reorderedAgain) {
		t.Fatal("PrefixHash depends on member order instead of content")
	}
}

func TestPrefixHashIgnoresSchemaFormatting(t *testing.T) {
	t.Parallel()
	compact := []llm.ToolDef{{Name: "read", Parameters: json.RawMessage(`{"type":"object","required":["path"]}`)}}
	spacious := []llm.ToolDef{{Name: "read", Parameters: json.RawMessage(`{"required" : [ "path" ] ,
  "type" : "object"}`)}}
	if PrefixHash(testModel, "system", compact) != PrefixHash(testModel, "system", spacious) {
		t.Fatal("PrefixHash is sensitive to JSON formatting of the tool schema")
	}
}

func TestSessionLocksPrefixHashForTheWholeRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{{ID: "c1", Name: ToolGlob, Arguments: json.RawMessage(`{"pattern":"*.md"}`)}}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	session := newSession(t, cfg)

	locked := session.LockedPrefixHash()
	// An empty SystemPrompt falls back to the role default inside NewSession.
	want := PrefixHash(cfg.Model, session.SystemPrompt(), session.Registry().Defs())
	if locked != want {
		t.Fatalf("locked prefix hash = %q, want %q", locked, want)
	}

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
	if outcome.Telemetry.PromptPrefixHash != locked {
		t.Fatalf("telemetry prefix hash = %q, want the locked %q", outcome.Telemetry.PromptPrefixHash, locked)
	}
	if outcome.Telemetry.PrefixDriftCount != 0 {
		t.Fatalf("PrefixDriftCount = %d, want 0 for an untouched prefix", outcome.Telemetry.PrefixDriftCount)
	}

	requests := client.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	for i, request := range requests {
		if request.System != session.SystemPrompt() {
			t.Fatalf("request %d system prompt differs from the locked prompt", i)
		}
		if got := PrefixHash(request.Model, request.System, request.Tools); got != locked {
			t.Fatalf("request %d prefix hash = %q, want the locked %q", i, got, locked)
		}
	}
}

func TestPrefixDriftIsCountedPerRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{{ID: "c1", Name: ToolGlob, Arguments: json.RawMessage(`{"pattern":"*.md"}`)}}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{{ID: "c2", Name: ToolGlob, Arguments: json.RawMessage(`{"pattern":"*.go"}`)}}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	var session *Session
	// A host swap of the system prompt breaks the provider prompt cache, which
	// is exactly what the drift guard has to notice.
	cfg.OnStep = func(_ context.Context, step int64) error {
		if step == 2 {
			session.SetSystemPrompt(session.SystemPrompt() + "\nSkill switched: database-migrations.")
		}
		return nil
	}
	session = newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
	// Steps 2 and 3 send the changed prompt, so both trip the drift guard.
	if outcome.Telemetry.PrefixDriftCount != 2 {
		t.Fatalf("PrefixDriftCount = %d, want 2", outcome.Telemetry.PrefixDriftCount)
	}
	if outcome.Telemetry.PromptPrefixHash != session.LockedPrefixHash() {
		t.Fatal("the telemetry prefix hash must stay the locked hash")
	}
	if got := events.Count(EventRunPrefixDrift); got != 2 {
		t.Fatalf("prefix drift events = %d, want 2", got)
	}
	if got := session.ContextThreshold().PrefixDriftCount; got != 2 {
		t.Fatalf("ContextThreshold().PrefixDriftCount = %d, want 2", got)
	}
	requests := client.Requests()
	if requests[0].System == requests[1].System {
		t.Fatal("the system prompt change of step 2 never reached the provider")
	}
}
