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
func startPreludeClient(t *testing.T, cfg mockConfig, options ...Option) (*Client, *eventCollector, context.Context, string) {
	t.Helper()
	caps := mockCapabilities("mock", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, cfg), caps, profile,
		append([]Option{WithTempRoot(t.TempDir()), WithEventHandler(collector.handle)}, options...)...)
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

// TestChatterThatEndsLikeASecretIsStillDropped covers an agent that was given a
// secret. The end of its chatter could be the beginning of that secret, and the
// chatter can even hold the secret; neither makes it an answer.
func TestChatterThatEndsLikeASecretIsStillDropped(t *testing.T) {
	for name, tc := range map[string]struct {
		prelude string
		chunks  []string
		want    string
	}{
		"one letter":        {"pi v1.11.0", []string{"pi v1.11.0", "Hello"}, "Hello"},
		"many letters":      {"pi build 4f0c9e7a", []string{"pi build 4f0c9e7a", "Hello"}, "Hello"},
		"glued":             {"pi v1.11.0", []string{"pi v1.11.0Hello"}, "Hello"},
		"answer goes on it": {"pi v1.11.4", []string{"pi v1.11.4", testSecret, " end"}, removedSecret + " end"},
		"holds the secret":  {"pi with " + testSecret, []string{"pi with " + testSecret, "Hello"}, "Hello"},
		"in pieces":         {"pi v1.11.0", []string{"pi ", "v1.11.0", "Hello"}, "pi v1.11.0Hello"},
	} {
		t.Run(name, func(t *testing.T) {
			client, collector, _, sessionID := startPreludeClient(t, mockConfig{Prelude: tc.prelude}, WithSecrets(testSecret))
			for _, text := range tc.chunks {
				client.ingest(RawEvent{Type: "agent_message_chunk", SessionID: sessionID, TurnID: "turn", Text: text})
			}
			client.ingest(RawEvent{Type: "tool_call", SessionID: sessionID, TurnID: "turn", ToolCallID: "c", Title: "Look"})
			waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool { return event.Kind == protocol.StreamEventToolCall })
			if got := turnText(collector, "turn"); !strings.HasSuffix(got, tc.want) || len(got) > len(tc.want)+3 || tc.want == "Hello" && got != "Hello" {
				t.Errorf("turn text = %q, want %q", got, tc.want)
			}
		})
	}
}
