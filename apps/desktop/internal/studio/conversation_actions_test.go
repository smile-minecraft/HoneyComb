package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// appendUserMessage writes a message the reader sent into the open transcript
// and lays it out, so a test presses the actions of one real user turn.
func appendUserMessage(t *testing.T, model *Model, tt *ui.Tester, id, text string) {
	t.Helper()
	model.Shell().Stage().Conversation().AppendMessage(stage.BotMessage{
		ID:        id,
		SessionID: demoGenUIConversationSession,
		Author:    "You",
		FromUser:  true,
		Timestamp: fixedNow(),
		Text:      text,
	})
	model.refresh()
	// One frame lays the message out, the next one paints it where the sticky
	// scroll put it.
	tt.Frame()
	tt.Frame()
}

// TestConversationJumpToBottomReturnsToTheNewestTurn proves the stream offers a
// way back once the reader sits in the history, and that one press takes it:
// the offset drops to zero, the stream follows the tail again and the button
// goes away with the reason it was there.
func TestConversationJumpToBottomReturnsToTheNewestTurn(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	if _, found := tt.Find("Jump to bottom"); found {
		t.Fatal("the jump button shows while the stream already follows its tail")
	}

	// A nudge of the wheel is not a departure: the button stays quiet.
	model.scrollConversation(ui.ScrollEvent{DY: -conversationJumpThreshold / 2})
	tt.Frame()
	tt.Frame()
	if got := model.stream.offset.Peek(); got <= 0 || got > conversationJumpThreshold {
		t.Fatalf("offset after a nudge of the wheel = %v, want it inside (0, %v]", got, conversationJumpThreshold)
	}
	if _, found := tt.Find("Jump to bottom"); found {
		t.Errorf("the jump button shows %v DIPs above the tail, want it silent up to %v", model.stream.offset.Peek(), conversationJumpThreshold)
	}

	// Reading the history is: the button offers the way back to the newest turn.
	model.scrollConversation(ui.ScrollEvent{DY: -120})
	tt.Frame()
	tt.Frame()
	if got := model.stream.offset.Peek(); got <= conversationJumpThreshold {
		t.Fatalf("offset after reading the history = %v, want it above %v", got, conversationJumpThreshold)
	}
	if _, found := tt.Find("Jump to bottom"); !found {
		t.Fatalf("the jump button is not in the widget tree while the reader is in the history: %q", tt.Texts())
	}

	press(t, tt, "Jump to bottom")
	if got := model.stream.offset.Peek(); got != 0 {
		t.Errorf("pressing the jump button left the stream %v DIPs above the tail, want it back at 0", got)
	}
	if !model.stream.following() {
		t.Error("pressing the jump button did not resume following the tail")
	}
	tt.Frame()
	tt.Frame()
	if _, found := tt.Find("Jump to bottom"); found {
		t.Error("the jump button still shows after the stream came back to its tail")
	}
}

// TestConversationMessageEditLoadsTheWordsBackIntoTheComposer proves the Edit
// action of a user message hands its words back to the composer and puts the
// keyboard there, so the message is changed and sent again from where it was
// written.
func TestConversationMessageEditLoadsTheWordsBackIntoTheComposer(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	const said = "Make the release notes shorter."
	appendUserMessage(t, model, tt, "turn-editable", said)
	// The actions are new controls on a line the window already draws: they
	// read as buttons and the keyboard reaches them.
	checkControls(t, tt, "user message actions")
	model.composerDraft.Set("")
	model.composerFocus.Set(false)
	tt.Frame()

	if _, found := tt.Find("Edit message"); !found {
		t.Fatalf("a user message offers no Edit action: %q", tt.Texts())
	}
	press(t, tt, "Edit message")
	if got := model.composerDraft.Peek(); got != said {
		t.Errorf("pressing Edit left %q in the composer, want the words of the message %q", got, said)
	}
	if !model.composerFocus.Peek() {
		t.Error("pressing Edit did not give the composer the keyboard")
	}
}

// TestConversationMessageRetrySendsTheSamePromptAgain proves the Retry action
// of a user message sends that prompt again in the same conversation.
func TestConversationMessageRetrySendsTheSamePromptAgain(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	const said = "Make the release notes shorter."
	appendUserMessage(t, model, tt, "turn-retried", said)
	before := len(model.Shell().Stage().Conversation().Entries())

	if _, found := tt.Find("Retry message"); !found {
		t.Fatalf("a user message offers no Retry action: %q", tt.Texts())
	}
	press(t, tt, "Retry message")
	tt.Frame()

	entries := model.Shell().Stage().Conversation().Entries()
	// The demo workspace answers the prompt it was sent, so the send adds the
	// prompt and the answer that follows it.
	if len(entries) != before+2 {
		t.Fatalf("pressing Retry left %d entries, want the %d of the transcript plus the prompt it sent again and its answer", len(entries), before)
	}
	last := entries[len(entries)-2]
	if last.Kind != stage.EntryBotMessage || !last.Message.FromUser {
		t.Fatalf("the entry Retry added is %v, want the prompt the reader sent", last.Kind)
	}
	if got := strings.TrimSpace(last.Message.Text); got != said {
		t.Errorf("Retry sent %q, want the prompt of the message %q", got, said)
	}
}
