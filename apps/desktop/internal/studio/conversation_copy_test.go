package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// conversationCopyWindow opens the window on the transcript, with the clipboard
// the window hands the model, so a test reads what the Copy action of a message
// puts there.
func conversationCopyWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation) = %v", err)
	}
	tt.Frame()
	tt.SetClipboard("")
	t.Cleanup(func() { conversationCopiedMessage.Set("") })
	return model, tt
}

// appendCopyableMessage writes one message into the open transcript and lays it
// out, so a test presses the actions of one real turn.
func appendCopyableMessage(t *testing.T, model *Model, tt *ui.Tester, message stage.BotMessage) {
	t.Helper()
	message.SessionID = demoGenUIConversationSession
	if message.Timestamp.IsZero() {
		message.Timestamp = fixedNow()
	}
	model.Shell().Stage().Conversation().AppendMessage(message)
	model.refresh()
	// One frame lays the message out, the next one paints it where the sticky
	// scroll put it.
	tt.Frame()
	tt.Frame()
}

// TestConversationAgentMessageCopyPutsTheAnswerOnTheClipboard proves an agent's
// answer offers a Copy action that puts the whole Markdown of the answer on the
// clipboard and says on itself that it copied.
func TestConversationAgentMessageCopyPutsTheAnswerOnTheClipboard(t *testing.T) {
	model, tt := conversationCopyWindow(t)
	const answer = "## Release notes\n\n- Shorter intro\n- One screenshot\n\nRun scripts/verify.sh before the tag."
	appendCopyableMessage(t, model, tt, stage.BotMessage{
		ID: "answer-copy", Author: "HoneyComb", Badge: stage.BadgeApp, Text: answer,
	})

	name := "Copy message answer-copy"
	if _, found := tt.Find(name); !found {
		t.Fatalf("an agent answer offers no Copy action: %q", tt.Texts())
	}
	checkControls(t, tt, "agent message actions")
	press(t, tt, name)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.Clipboard() == answer },
		"the whole answer on the clipboard")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Copied") },
		"the Copy action to say that it copied")
}

// TestConversationUserMessageCopyPutsTheWordsOnTheClipboard proves a message
// the reader sent offers the same Copy action beside Edit and Retry, and that
// one press puts its words on the clipboard.
func TestConversationUserMessageCopyPutsTheWordsOnTheClipboard(t *testing.T) {
	model, tt := conversationCopyWindow(t)
	const said = "Make the release notes shorter."
	appendCopyableMessage(t, model, tt, stage.BotMessage{
		ID: "prompt-copy", Author: "You", FromUser: true, Text: said,
	})

	name := "Copy message prompt-copy"
	if _, found := tt.Find(name); !found {
		t.Fatalf("a user message offers no Copy action: %q", tt.Texts())
	}
	if _, found := tt.Find("Edit message"); !found {
		t.Fatalf("the Copy action pushed Edit off the message: %q", tt.Texts())
	}
	if _, found := tt.Find("Retry message"); !found {
		t.Fatalf("the Copy action pushed Retry off the message: %q", tt.Texts())
	}
	press(t, tt, name)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.Clipboard() == said },
		"the words of the message on the clipboard")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Copied") },
		"the Copy action to say that it copied")
}

// TestConversationMessageCopyWithoutAWindowSaysWhy proves a Copy action whose
// window has no clipboard says so in the status line instead of failing
// quietly.
func TestConversationMessageCopyWithoutAWindowSaysWhy(t *testing.T) {
	// A model that was never mounted has no window context, so no clipboard.
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	t.Cleanup(func() { conversationCopiedMessage.Set("") })
	model.status.Set("")

	model.copyConversationMessage("agent:msg-1", "the answer")

	got := model.status.Peek()
	if !strings.Contains(got, "Could not copy the message") || !strings.Contains(got, "clipboard") {
		t.Fatalf("status after a copy with no clipboard = %q, want it to say why", got)
	}
	if conversationCopiedMessage.Peek() != "" {
		t.Errorf("the Copy action says it copied though nothing was copied: %q", conversationCopiedMessage.Peek())
	}
}
