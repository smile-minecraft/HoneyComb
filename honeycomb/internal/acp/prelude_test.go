package acp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// piStartupInfo is the kind of startup chatter pi-acp announces in its
// session/new result and then sends as its first agent_message_chunk.
const piStartupInfo = "pi v1.11.0\n\n## Skills\n- review\n\nMCP servers need attention"

// startPreludeClient starts a client whose agent announces cfg.Prelude as its
// startup chatter.
func startPreludeClient(t *testing.T, cfg mockConfig) (*Client, *eventCollector, context.Context, string) {
	t.Helper()
	caps := mockCapabilities("mock", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, cfg), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	return client, collector, ctx, sessionID
}

// waitForTurnText waits for the text an agent wrote in one turn and joins it.
func waitForTurnText(t *testing.T, collector *eventCollector, turnID string) string {
	t.Helper()
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventText && event.TurnID == turnID
	})
	return turnText(collector, turnID)
}

// turnText joins the text an agent wrote in one turn.
func turnText(collector *eventCollector, turnID string) string {
	var text strings.Builder
	for _, event := range collector.snapshot() {
		if event.Kind == protocol.StreamEventText && event.TurnID == turnID {
			text.WriteString(event.Text)
		}
	}
	return text.String()
}

func TestTheStartupChatterOfAnAgentNeverBecomesTheAnswer(t *testing.T) {
	client, collector, ctx, sessionID := startPreludeClient(t, mockConfig{Prelude: piStartupInfo})

	result, err := client.Prompt(ctx, sessionID, "hello")
	if err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if got := waitForTurnText(t, collector, result.TurnID); got != "done: hello" {
		t.Fatalf("turn text = %q, want the answer alone %q", got, "done: hello")
	}
	for _, event := range collector.snapshot() {
		if strings.Contains(event.Text, "pi v1.11.0") {
			t.Fatalf("event %+v repeats the startup chatter the agent announced", event)
		}
	}
}

func TestChatterAndAnswerInOneChunkLeaveTheAnswer(t *testing.T) {
	client, collector, _, sessionID := startPreludeClient(t, mockConfig{Prelude: piStartupInfo})

	client.ingest(RawEvent{
		Type:      "agent_message_chunk",
		SessionID: sessionID,
		TurnID:    "turn-glued",
		Text:      piStartupInfo + "a real answer",
	})
	if got := waitForTurnText(t, collector, "turn-glued"); got != "a real answer" {
		t.Fatalf("turn text = %q, want the answer behind the announced chatter", got)
	}
}

func TestAnAgentThatTalksAboutSomethingElseKeepsItsWords(t *testing.T) {
	client, collector, _, sessionID := startPreludeClient(t, mockConfig{Prelude: piStartupInfo})

	// The first word spells the start of the chatter, and is an answer.
	for _, text := range []string{"pi", " is a real answer"} {
		client.ingest(RawEvent{Type: "agent_message_chunk", SessionID: sessionID, TurnID: "turn-other", Text: text})
	}
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool { return event.Text == " is a real answer" })
	if got := turnText(collector, "turn-other"); got != "pi is a real answer" {
		t.Fatalf("turn text = %q, want the words of the agent untouched", got)
	}
}
