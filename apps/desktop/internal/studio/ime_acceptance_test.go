package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
)

// The text the input methods of the acceptance test compose: the bopomofo
// preedit of the reading and the character it commits for it.
const (
	imePreedit     = "ㄋㄧˇ"
	imeCommit      = "你"
	imeFormPreedit = "ㄓㄨˋ"
	imeFormCommit  = "註記"
	imeTermPreedit = "ㄏㄠˇ"
	imeTermCommit  = "好"
)

// TestComposerIMECompositionHoldsTheSendAndCommitsTheText proves what an input
// method does to the composer: the preedit never reaches the draft, so it sends
// nothing and opens no cool down, and the committed character lands in the
// draft and leaves with the next send.
func TestComposerIMECompositionHoldsTheSendAndCommitsTheText(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	click(t, tt, "studio-native-app")
	conversation := model.Shell().Stage().Conversation()
	before := len(conversation.Entries())
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}

	// The input method is composing: the preedit stays out of the draft, the
	// transcript is unchanged and the Intellect sees no editing.
	tt.Compose(imePreedit, 3)
	tt.Frame()
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft during the composition = %q, want the preedit kept out of the draft", got)
	}
	if got := len(conversation.Entries()); got != before {
		t.Fatalf("entries during the composition = %d, want %d", got, before)
	}
	if model.Shell().Intellect().Cooling() {
		t.Fatalf("the preedit opened a cool down of %q", model.Shell().Intellect().CoolingKind())
	}

	// Enter while the input method is composing does not send a message.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := len(conversation.Entries()); got != before {
		t.Fatalf("Enter during the composition sent a message: entries = %d, want %d", got, before)
	}
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft after Enter during the composition = %q, want it empty", got)
	}

	// The commit lands in the draft and counts as typing for the Intellect.
	tt.Type(imeCommit)
	tt.Frame()
	if got := model.composerDraft.Peek(); got != imeCommit {
		t.Fatalf("draft after the commit = %q, want %q", got, imeCommit)
	}
	if !model.Shell().Intellect().Cooling() || model.Shell().Intellect().CoolingKind() != intellect.FocusTextInput {
		t.Fatalf("the commit left the Intellect cool down %t of kind %q", model.Shell().Intellect().Cooling(), model.Shell().Intellect().CoolingKind())
	}

	// The send carries the committed text exactly once and clears the draft.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	entries := model.Shell().Stage().Conversation().Entries()
	// The demo workspace answers the message it was given, so one send adds the
	// prompt and the answer to it.
	if len(entries) != before+2 {
		t.Fatalf("entries after the send = %d, want %d", len(entries), before+2)
	}
	if got := entries[before].Message.Text; got != imeCommit {
		t.Fatalf("sent message = %q, want %q", got, imeCommit)
	}
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("draft after the send = %q, want it cleared", got)
	}
}

// TestGenUISurfaceFormFieldIMECompositionHoldsTheSubmit proves the same for a
// text field of a GenUI surface form: the preedit sends no action, the commit
// cools the Intellect as a form, and the submit carries the committed text.
func TestGenUISurfaceFormFieldIMECompositionHoldsTheSubmit(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	click(t, tt, "Open a surface")
	click(t, tt, "Review notes")
	if !tt.HasText("Record Review Note") {
		t.Fatalf("the demo form surface did not open: %q", tt.Texts())
	}
	if err := tt.Focus("Field item"); err != nil {
		t.Fatalf("Focus(Field item): %v", err)
	}

	// The input method composes in the field: nothing is submitted and the
	// Intellect stays uncooled.
	tt.Compose(imeFormPreedit, 3)
	tt.Frame()
	if tt.HasText(imeFormPreedit) {
		t.Fatalf("the preedit reached the surface: %q", tt.Texts())
	}
	if model.Shell().Intellect().Cooling() {
		t.Fatalf("the preedit opened a cool down of %q", model.Shell().Intellect().CoolingKind())
	}

	// Enter while composing neither submits the form nor drops the field.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tt.HasText(imeFormPreedit) {
		t.Fatalf("Enter during the composition submitted the preedit: %q", tt.Texts())
	}
	if _, kept := tt.Find("Record Review Note"); !kept {
		t.Fatalf("the form left the window during the composition: %q", tt.Texts())
	}

	// The commit fills the field and cools the Intellect as a form.
	tt.Type(imeFormCommit)
	tt.Frame()
	if !model.Shell().Intellect().Cooling() || model.Shell().Intellect().CoolingKind() != intellect.FocusForm {
		t.Fatalf("the commit left the Intellect cool down %t of kind %q", model.Shell().Intellect().Cooling(), model.Shell().Intellect().CoolingKind())
	}

	// The submit now carries the committed text to the surface.
	click(t, tt, "Add note")
	tt.Frame()
	if !tt.HasText(imeFormCommit) {
		t.Fatalf("the submitted note %q is missing from the surface: %q", imeFormCommit, tt.Texts())
	}
}

// TestTerminalIMECompositionHoldsKeysAndCommitsTheCoolDown proves the terminal
// half: the terminal owns the keyboard, so a composing input method holds every
// key back from the shell, and the committed text renews the Intellect cool
// down the way typing does.
func TestTerminalIMECompositionHoldsKeysAndCommitsTheCoolDown(t *testing.T) {
	model, _, clock := newIntellectTestWindow(t)
	model.Terminal().Compose(imeTermPreedit, 3, false, 0, 0)
	if got := model.Terminal().Composing(); got != imeTermPreedit {
		t.Fatalf("composing = %q, want %q", got, imeTermPreedit)
	}
	if model.Terminal().key(ui.KeyEvent{Key: ui.KeyEnter}) {
		t.Fatal("Enter reached the shell while the input method was composing")
	}
	if model.Shell().Intellect().Cooling() {
		t.Fatalf("the preedit opened a cool down of %q", model.Shell().Intellect().CoolingKind())
	}

	// The committed text reaches the shell and renews the cool down.
	clock.advance(4 * intellect.Debounce)
	model.Terminal().InsertText(imeTermCommit, false, 0, 0)
	if got := model.Terminal().Composing(); got != "" {
		t.Fatalf("composing after the commit = %q, want it cleared", got)
	}
	if !model.Shell().Intellect().Cooling() || model.Shell().Intellect().CoolingKind() != intellect.FocusTerminal {
		t.Fatalf("the terminal commit left the Intellect cool down %t of kind %q", model.Shell().Intellect().Cooling(), model.Shell().Intellect().CoolingKind())
	}
	if got, want := model.Shell().Intellect().CoolingUntil(), clock.Now().Add(intellect.FocusCooldown); !got.Equal(want) {
		t.Fatalf("cool down ends at %v, want the commit to renew it to %v", got, want)
	}

	// A key reaches the shell again once the composition ended.
	model.Terminal().Compose(imeTermPreedit, 3, false, 0, 0)
	model.Terminal().EndComposition()
	if !model.Terminal().key(ui.KeyEvent{Key: ui.KeyEnter}) {
		t.Fatal("Enter stayed blocked after the composition ended")
	}
}
