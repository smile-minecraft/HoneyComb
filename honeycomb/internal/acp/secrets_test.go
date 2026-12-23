package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const testSecret = "4f0c9e7ab2d85163e8a1f7c03b9d6e25c7108fa4d3b62e9510fbca7834de961a"

// written feeds the session updates of a turn to a client that knows testSecret and returns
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
			"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s", "turnId": "turn", "update": update},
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

// streamed gives a client the same events one after the other, as many cases as a
// test has, each of them a session of its own.
type streamed struct {
	t         *testing.T
	client    *Client
	collector *eventCollector
	cases     int
}

func newStreamed(t *testing.T) *streamed {
	t.Helper()
	fromAgent, agent := io.Pipe()
	collector := newEventCollector()
	client, err := NewClient(quietStream{fromAgent}, mockCapabilities("probe", true, false),
		AgentProfile{ProviderID: "probe", WorkingDir: t.TempDir()}, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle), WithSecrets(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = agent.Close()
		_ = client.Close()
	})
	return &streamed{t: t, client: client, collector: collector}
}

// run feeds raw events and returns what came of them, up to a tool call that ends
// every case.
func (s *streamed) run(events ...RawEvent) []protocol.AgentStreamEvent {
	s.t.Helper()
	s.cases++
	session := fmt.Sprintf("s%d", s.cases)
	s.collector.mu.Lock()
	s.collector.events = nil
	s.collector.mu.Unlock()
	for _, event := range append(events, RawEvent{Type: "tool_call", ToolCallID: "last", Title: "last"}) {
		event.SessionID, event.TurnID = session, "turn"
		s.client.ingest(event)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Microsecond) {
		got := s.collector.snapshot()
		if len(got) > 0 && got[len(got)-1].ToolCallID == "last" {
			return got[:len(got)-1]
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("only %d events arrived", len(got))
		}
	}
}

func words(texts ...string) (events []RawEvent) {
	for _, text := range texts {
		events = append(events, RawEvent{Type: "agent_message_chunk", Text: text})
	}
	return events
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

// told checks what is left of a text with the secret in the middle: all of the
// text, no more of the secret than its first few letters, and one mark for it.
func told(got, before, after string) bool {
	rest, ok := strings.CutPrefix(got, before)
	if !ok {
		return false
	}
	letters, end, ok := strings.Cut(rest, removedSecret)
	return ok && end == after && len(letters) < 4 && strings.HasPrefix(testSecret, letters)
}

// TestASecretCutAnywhereIsTakenOut cuts a text with the secret in it at every two
// places, as words and as thoughts, and in chunks of every size.
func TestASecretCutAnywhereIsTakenOut(t *testing.T) {
	const before, after = "It is 4f0c or ", ", all of it"
	text := before + testSecret + after
	s := newStreamed(t)
	for i := 0; i < len(text); i++ {
		for j := i; j <= len(text); j++ {
			if got := said(s.run(words(text[:i], text[i:j], text[j:])...), protocol.StreamEventText); !told(got, before, after) {
				t.Fatalf("cut at %d and %d = %q", i, j, got)
			}
		}
	}
	for kind, as := range map[string]protocol.AgentStreamEventKind{
		"agent_message_chunk": protocol.StreamEventText, "agent_thought_chunk": protocol.StreamEventThinking,
	} {
		for size := 1; size <= len(testSecret)+3; size++ {
			if got := said(written(t, pieces(kind, text, size)), as); !told(got, before, after) {
				t.Errorf("%s in chunks of %d = %q", kind, size, got)
			}
		}
	}
}

// TestASecretWithEventsInBetweenIsTakenOut puts other events into the secret, at
// every one and every two places and after every few letters. Read without them,
// the words still hold no piece of it.
func TestASecretWithEventsInBetweenIsTakenOut(t *testing.T) {
	s := newStreamed(t)
	for name, between := range map[string]RawEvent{
		"unheard update": {Type: "nobody_knows_this"},
		"thought":        {Type: "agent_thought_chunk", Text: "hm"},
		"tool call":      {Type: "tool_call", ToolCallID: "c", Title: "Look"},
		"question":       {Type: "permission_request", Title: "May I"},
	} {
		check := func(where string, parts ...string) {
			t.Helper()
			var events []RawEvent
			for _, part := range parts {
				events = append(append(events, words(part)...), between)
			}
			got := said(s.run(events...), protocol.StreamEventText)
			if !strings.HasPrefix(got, "It is ") || !strings.HasSuffix(got, ".") || leaks(got) {
				t.Fatalf("%s %s = %q", name, where, got)
			}
		}
		for i := 0; i <= len(testSecret); i++ {
			for j := i; j <= len(testSecret); j++ {
				check(fmt.Sprintf("at %d and %d", i, j), "It is "+testSecret[:i], testSecret[i:j], testSecret[j:]+".")
			}
		}
		for size := 1; size < 20; size++ {
			parts := []string{"It is "}
			for rest := testSecret; rest != ""; rest = rest[min(size, len(rest)):] {
				parts = append(parts, rest[:min(size, len(rest))])
			}
			check(fmt.Sprintf("every %d", size), append(parts, ".")...)
		}
	}
}

// TestWordsThatEndLikeASecretAreNotHeldUp covers ordinary words. Nearly every
// other text ends with a letter or two that the secret holds as well, and has to
// go on whole and at once.
func TestWordsThatEndLikeASecretAreNotHeldUp(t *testing.T) {
	s := newStreamed(t)
	texts := []string{"Version 1.11.0", " is a", "4f0", " and", " 7ab"}
	got := s.run(words(texts...)...)
	if len(got) != len(texts) {
		t.Fatalf("%d events, want the %d that came in: %+v", len(got), len(texts), got)
	}
	for i, event := range got {
		if event.Text != texts[i] {
			t.Errorf("event %d = %q, want %q", i, event.Text, texts[i])
		}
	}
}

// TestAStreamKeepsItsOrder checks that a held end of a text comes once, and before
// what follows it.
func TestAStreamKeepsItsOrder(t *testing.T) {
	s := newStreamed(t)
	for _, between := range []RawEvent{
		{Type: "agent_thought_chunk", Text: "hm"},
		{Type: "tool_call", ToolCallID: "c", Title: "Look"},
		{Type: "tool_call_update", ToolCallID: "c", Status: "completed"},
		{Type: "permission_request", Title: "May I"},
	} {
		events := append(words("Done 4f0c9e7"), between)
		events = append(events, words("Read "+testSecret[:11])...)
		var order []string
		for _, event := range s.run(events...) {
			if event.Kind == protocol.StreamEventText {
				if last := len(order) - 1; last >= 0 && strings.HasPrefix(order[last], "text ") {
					order[last] += event.Text
					continue
				}
				order = append(order, "text "+event.Text)
				continue
			}
			order = append(order, "other")
		}
		if got, want := strings.Join(order, "|"), "text Done 4f0c9e7|other|text Read "+testSecret[:11]; got != want {
			t.Errorf("%s: events = %q, want %q", between.Type, got, want)
		}
	}
}

// TestNothingWaitsOutsideATurn covers words that come when no turn runs. Nothing
// says when those are over, so they go on at once, and still hold no piece.
func TestNothingWaitsOutsideATurn(t *testing.T) {
	s := newStreamed(t)
	want := ""
	for _, step := range []struct{ text, told string }{
		{"Done 4f0c9e7", "Done 4f0c9e7"},
		{testSecret[7:11], testSecret[7:11]},
		{testSecret[11:30], removedSecret},
		{testSecret[30:] + ".", "."},
	} {
		s.client.ingest(RawEvent{Type: "agent_message_chunk", SessionID: "alone", Text: step.text})
		waitForEvent(t, s.collector.ch, func(event protocol.AgentStreamEvent) bool { return event.Text == step.told })
		want += step.told
	}
	if got := said(s.collector.snapshot(), protocol.StreamEventText); got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

// TestATurnEndsWithItsLastWords covers a reply that is nothing but an end that is
// held back. The words belong to the turn, so they are in it when it closes.
func TestATurnEndsWithItsLastWords(t *testing.T) {
	client, collector, ctx, sessionID := startPreludeClient(t, mockConfig{Answer: "4f0c9e7"}, WithSecrets(testSecret))
	result, err := client.Prompt(ctx, sessionID, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if got := waitForTurnText(t, collector, result.TurnID); got != "4f0c9e7" {
		t.Errorf("turn text = %q, want the held words", got)
	}
	if group, ok := client.Aggregator().Snapshot(sessionID, result.TurnID); !ok || group.Status != protocol.TurnStatusCompleted {
		t.Errorf("group = %+v, %v, want one that is over", group, ok)
	}
}

// TestASecretToldOverSeveralTurnsIsTakenOut cuts the secret where a turn ends. The
// next letters come with the next turn, or late and in no turn at all because the
// host gave the turn up. Read one after the other the words hold no piece of it.
func TestASecretToldOverSeveralTurnsIsTakenOut(t *testing.T) {
	inPieces := func(size int) (parts []string) {
		rest := testSecret
		for ; len(rest) > size; rest = rest[size:] {
			parts = append(parts, rest[:size])
		}
		return append(parts, rest)
	}
	for name, parts := range map[string][]string{
		"a few letters more": {testSecret[:11], testSecret[11:14]},
		"one letter more":    {testSecret[:11], testSecret[11:12], testSecret[12:]},
		"ones":               inPieces(1),
		"twos":               inPieces(2),
		"threes":             inPieces(3),
		"elevens":            inPieces(11),
	} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, late %v", name, late), func(t *testing.T) {
				client, collector, ctx, sessionID := startPreludeClient(t, mockConfig{BlockPrompt: true}, WithSecrets(testSecret))
				tell := func(text string) {
					client.ingest(RawEvent{Type: "agent_message_chunk", SessionID: sessionID, Text: text})
				}
				turn := func(text string) {
					ctx, giveUp := context.WithCancel(ctx)
					defer giveUp()
					over := make(chan struct{})
					go func() {
						defer close(over)
						_, _ = client.Prompt(ctx, sessionID, "hello")
					}()
					// The agent thinks aloud once and then waits.
					waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool { return event.Kind == protocol.StreamEventThinking })
					tell(text)
					giveUp()
					<-over
				}
				turn("It is " + parts[0])
				for _, part := range parts[1:] {
					if late {
						tell(part)
					} else {
						turn(part)
					}
				}
				turn(".")
				waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool { return strings.HasSuffix(event.Text, ".") })
				got := said(collector.snapshot(), protocol.StreamEventText)
				if !strings.HasPrefix(got, "It is ") || !strings.HasSuffix(got, ".") || leaks(got) {
					t.Errorf("text = %q", got)
				}
			})
		}
	}
}

// TestNothingIsKeptOfAnAgentThatIsGone covers a client that serves several
// sessions. The end of a stream stays from one turn to the next, because the next
// words may go on with the same secret, and goes with the agent.
func TestNothingIsKeptOfAnAgentThatIsGone(t *testing.T) {
	client, collector, ctx, sessionID := startPreludeClient(t, mockConfig{Prelude: "pi v1.11.0", Answer: "Done 4f0c9e7"}, WithSecrets(testSecret))
	kept := func() (streams, preludes int) {
		client.streamMu.Lock()
		defer client.streamMu.Unlock()
		client.preludeMu.Lock()
		defer client.preludeMu.Unlock()
		for from, words := range client.spoken {
			if len(words.tail) >= secretPieceBytes {
				t.Errorf("%d letters of %+v are kept", len(words.tail), from)
			}
		}
		return len(client.spoken), len(client.preludes)
	}
	// One session never says a word.
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		result, err := client.Prompt(ctx, sessionID, "hello")
		if err != nil {
			t.Fatal(err)
		}
		waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool { return event.Text == "4f0c9e7" })
		if got := turnText(collector, result.TurnID); got != "Done 4f0c9e7" {
			t.Errorf("turn text = %q, want all of it", got)
		}
	}
	if streams, preludes := kept(); streams != 1 || preludes != 1 {
		t.Errorf("after the turns %d streams and %d announcements are kept, want one of each", streams, preludes)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if streams, preludes := kept(); streams != 0 || preludes != 0 {
		t.Errorf("after the end %d streams and %d announcements are kept", streams, preludes)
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
		testSecret + testSecret:          removedSecret,
		"4f0c9e7ab2d is too short":       "4f0c9e7ab2d is too short",
	} {
		if got := client.withoutSecrets(text); got != want {
			t.Errorf("withoutSecrets(%q) = %q, want %q", text, got, want)
		}
	}
}
