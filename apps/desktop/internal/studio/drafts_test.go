package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// draftConversations returns two demo sessions the window can move between.
func draftConversations(t *testing.T, model *Model) (first, second string) {
	t.Helper()
	return sessionNamed(t, model, "studio-native-app"), sessionNamed(t, model, "workbee-release")
}

// openDraftConversation shows one conversation, as picking it in the sidebar
// does.
func openDraftConversation(t *testing.T, model *Model, tt *ui.Tester, id string) {
	t.Helper()
	model.act(func() error {
		_, err := model.shell.SelectChannel(id)
		return err
	})
	tt.Frame()
}

// typeDraft writes text into the composer of the conversation on screen and
// lets the window catch up on it, as typing does.
func typeDraft(t *testing.T, model *Model, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Type(text)
	tt.Frame()
	if got := model.composerDraft.Peek(); got != text {
		t.Fatalf("typed draft = %q, want %q", got, text)
	}
}

// TestDraftPersistenceAcrossConversations proves every conversation keeps the
// text that was written in it and not sent: writing in one conversation, moving
// to another, writing there and coming back finds each draft where it was left,
// and neither conversation ever shows the words of the other.
func TestDraftPersistenceAcrossConversations(t *testing.T) {
	model, tt := newTestWindow(t)
	first, second := draftConversations(t, model)
	openDraftConversation(t, model, tt, first)
	typeDraft(t, model, tt, "half written in the first")
	openDraftConversation(t, model, tt, second)
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft of the second conversation = %q, want it empty", got)
	}
	typeDraft(t, model, tt, "half written in the second")
	openDraftConversation(t, model, tt, first)
	if got, want := model.composerDraft.Peek(), "half written in the first"; got != want {
		t.Fatalf("draft of the first conversation = %q, want %q", got, want)
	}
	if got, want := model.shell.Stage().Conversation().Composer().Draft, "half written in the first"; got != want {
		t.Fatalf("composer field = %q, want %q", got, want)
	}
	openDraftConversation(t, model, tt, second)
	if got, want := model.composerDraft.Peek(), "half written in the second"; got != want {
		t.Fatalf("draft of the second conversation = %q, want %q", got, want)
	}
	openDraftConversation(t, model, tt, first)
	if got, want := model.composerDraft.Peek(), "half written in the first"; got != want {
		t.Fatalf("draft of the first conversation = %q, want %q", got, want)
	}
}

// TestDraftTravelsOnlyFromANewConversationIntoItsSession covers the rule that
// keeps half written words with the conversation they were written in: the
// words of a new conversation follow the session that conversation turns into,
// and no session that was already there ever takes the words of another
// conversation.
func TestDraftTravelsOnlyFromANewConversationIntoItsSession(t *testing.T) {
	model, _ := newTestWindow(t)
	first, second := draftConversations(t, model)
	model.rememberDraftSessions()
	if model.draftTravels("", first) {
		t.Error("a draft with no conversation key travelled into a session")
	}
	if model.draftTravels(first, second) {
		t.Error("the words of one session travelled into another")
	}
	if model.draftTravels("new-conversation", first) {
		t.Error("the words of a new conversation travelled into a session that was already there")
	}
	model.draftKnownSessions = map[string]bool{}
	if !model.draftTravels("new-conversation", first) {
		t.Error("the words of a new conversation did not follow the session it made")
	}

	model.keepDraft("", "kept nowhere")
	if _, ok := model.sessionDrafts[""]; ok {
		t.Error("a draft with no conversation key was kept")
	}
	model.keepDraft(first, "half written")
	if got := model.sessionDrafts[first]; got != "half written" {
		t.Errorf("draft = %q, want half written", got)
	}
	model.keepDraft(first, "")
	if _, ok := model.sessionDrafts[first]; ok {
		t.Error("a conversation with nothing written in it kept its entry")
	}
}

// TestDraftPersistenceDropsASentConversation proves a message that went out
// takes its own draft with it while the other conversations keep theirs.
func TestDraftPersistenceDropsASentConversation(t *testing.T) {
	model, tt := newTestWindow(t)
	first, second := draftConversations(t, model)
	openDraftConversation(t, model, tt, first)
	typeDraft(t, model, tt, "sent from the first")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft after sending = %q, want it empty", got)
	}
	openDraftConversation(t, model, tt, second)
	typeDraft(t, model, tt, "still waiting in the second")
	openDraftConversation(t, model, tt, first)
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft of the conversation that sent = %q, want it empty", got)
	}
	openDraftConversation(t, model, tt, second)
	if got, want := model.composerDraft.Peek(), "still waiting in the second"; got != want {
		t.Fatalf("draft of the second conversation = %q, want %q", got, want)
	}
}

// TestFailedSendRestoresTextToOriginalSession proves a send failure returns the
// unsent message to the conversation it belonged to without overwriting the
// active conversation's draft.
func TestFailedSendRestoresTextToOriginalSession(t *testing.T) {
	for _, other := range []string{"", "next draft"} {
		host := newPlanCardFakeHost(t)
		host.failSend("offline")
		m := planCardLiveModel(t, host)
		t.Cleanup(m.Close)
		list := m.Shell().Sessions()
		choose := func(i int) {
			if _, err := m.Shell().SelectChannel(list[i].ID); err != nil {
				t.Fatal(err)
			}
			m.refresh()
		}
		choose(0)
		pending := make(chan func(), 2)
		m.post = func(f func()) { pending <- f }
		m.sendMessageAttachments("message for A", nil)
		apply := <-pending
		m.post = nil
		choose(1)
		m.setComposerDraft(other)
		m.refresh()
		apply()
		if got := m.composerDraft.Peek(); got != other {
			t.Fatalf("session B draft = %q, want %q (message for A leaked into B)", got, other)
		}
		choose(0)
		if got := m.composerDraft.Peek(); got != "message for A" {
			t.Fatalf("session A draft = %q, want %q", got, "message for A")
		}
	}
}
