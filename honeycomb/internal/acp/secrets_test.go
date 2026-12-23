package acp

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const testSecret = "4f0c9e7ab2d85163e8a1f7c03b9d6e25c7108fa4d3b62e9510fbca7834de961a"

// written feeds session updates to a client that knows testSecret and returns
// the events that came out.
func written(t *testing.T, updates []map[string]any) []protocol.AgentStreamEvent {
	t.Helper()
	fromAgent, agent := io.Pipe()
	collector := newEventCollector()
	client, err := NewClient(quietStream{fromAgent}, mockCapabilities("probe", true, false),
		AgentProfile{ProviderID: "probe", WorkingDir: t.TempDir()}, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle), WithSecrets(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	encoder := json.NewEncoder(agent)
	for _, update := range updates {
		if err := encoder.Encode(map[string]any{
			"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s", "update": update},
		}); err != nil {
			t.Fatal(err)
		}
	}
	_ = agent.Close()
	select {
	case <-client.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the client never saw the end")
	}
	// The handler runs behind the reading.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		events := collector.snapshot()
		if len(events) > 0 && events[len(events)-1].Seq == client.Normalizer().Seq("s") {
			return events
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d events arrived", len(events))
		}
	}
}

// quietStream is an agent that is only listened to.
type quietStream struct{ *io.PipeReader }

func (quietStream) Write(p []byte) (int, error) { return len(p), nil }

func chunk(kind, text string) map[string]any {
	return map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}}
}

func pieces(kind, text string, size int) (out []map[string]any) {
	for ; len(text) > size; text = text[size:] {
		out = append(out, chunk(kind, text[:size]))
	}
	return append(out, chunk(kind, text))
}

func said(events []protocol.AgentStreamEvent, kind protocol.AgentStreamEventKind) string {
	var text strings.Builder
	for _, event := range events {
		if event.Kind == kind {
			text.WriteString(event.Text)
		}
	}
	return text.String()
}

// TestASecretInPiecesIsTakenOut streams a secret in chunks of every size, as
// words and as thoughts. The words around it, some of which begin like it, all
// arrive.
func TestASecretInPiecesIsTakenOut(t *testing.T) {
	const before, after = "The token 4f0c is ", "4f, and 4f0c9e7ab is a part."
	for kind, as := range map[string]protocol.AgentStreamEventKind{
		"agent_message_chunk": protocol.StreamEventText, "agent_thought_chunk": protocol.StreamEventThinking,
	} {
		for size := 1; size <= len(testSecret)+3; size++ {
			got := said(written(t, pieces(kind, before+testSecret+after, size)), as)
			if !strings.HasPrefix(got, before) || !strings.HasSuffix(got, ", and 4f0c9e7ab is a part.") || !strings.Contains(got, removedSecret) || leaks(got) {
				t.Errorf("%s in chunks of %d = %q", kind, size, got)
			}
		}
	}
}

// leaks reports a piece of the secret that is long enough to be one.
func leaks(text string) bool {
	for i := 0; i+secretPieceBytes <= len(testSecret); i++ {
		if strings.Contains(text, testSecret[i:i+secretPieceBytes]) {
			return true
		}
	}
	return false
}

// TestASecretWithSomethingInBetweenIsTakenOut interrupts the stream: by an update
// nobody hears of, by a thought and by a tool call.
func TestASecretWithSomethingInBetweenIsTakenOut(t *testing.T) {
	for name, between := range map[string]map[string]any{
		"unheard update": {"sessionUpdate": "nobody_knows_this"},
		"thought":        chunk("agent_thought_chunk", "hm"),
		"tool call":      {"sessionUpdate": "tool_call", "toolCallId": "c", "title": "Look", "kind": "read"},
	} {
		for at := 1; at < len(testSecret); at++ {
			updates := pieces("agent_message_chunk", "It is "+testSecret[:at], 5)
			updates = append(append(updates, between), pieces("agent_message_chunk", testSecret[at:]+".", 5)...)
			got := said(written(t, updates), protocol.StreamEventText)
			if !strings.HasPrefix(got, "It is ") || !strings.HasSuffix(got, ".") || leaks(got) {
				t.Errorf("%s after %d letters = %q", name, at, got)
			}
		}
	}
}

// TestAStreamKeepsItsOrder checks that the held end of a text comes before what
// follows it.
func TestAStreamKeepsItsOrder(t *testing.T) {
	events := written(t, []map[string]any{
		chunk("agent_message_chunk", "Done 4f"),
		{"sessionUpdate": "tool_call", "toolCallId": "c", "title": "Look", "kind": "read"},
		chunk("agent_message_chunk", "Read 4f0"),
	})
	var order []string
	for _, event := range events {
		order = append(order, fmt.Sprintf("%s %s", event.Kind, event.Text))
	}
	if got, want := strings.Join(order, "|"), "text Done |text 4f|tool_call |text Read |text 4f0"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestAPieceOfASecretCountsAsOne covers a text that was cut in the middle of it.
func TestAPieceOfASecretCountsAsOne(t *testing.T) {
	client := &Client{}
	WithSecrets(testSecret, "pin")(&client.cfg)
	for text, want := range map[string]string{
		"":                               "",
		"nothing here":                   "nothing here",
		testSecret[40:] + " and the pin": removedSecret + " and the " + removedSecret,
		"ends with " + testSecret[:20]:   "ends with " + removedSecret,
		testSecret + testSecret:          removedSecret + removedSecret,
		"4f0c9e7ab2d is too short":       "4f0c9e7ab2d is too short",
	} {
		if got := client.withoutSecrets(text); got != want {
			t.Errorf("withoutSecrets(%q) = %q, want %q", text, got, want)
		}
	}
}
