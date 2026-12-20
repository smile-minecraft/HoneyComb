package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// conversationWindow opens the demo workspace on the native conversation view,
// with a headless tester attached so the tests read the widget tree the window
// actually paints. The demo workspace is its own GenUI host, which is what
// makes the whole card round trip testable without a daemon.
func conversationWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation): %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// TestConversationStreamIsStickyBottom proves the wheel leaves the tail, never
// runs past it, and resumes following when the wheel comes back.
func TestConversationStreamIsStickyBottom(t *testing.T) {
	model, _ := conversationWindow(t)
	if !model.stream.following() {
		t.Fatal("a fresh stream must follow its tail")
	}
	if model.scrollConversation(ui.ScrollEvent{DY: 120}) {
		t.Error("the stream moved while it already sat at its tail")
	}

	// A wheel up pauses following: the reader is now looking at history.
	if !model.scrollConversation(ui.ScrollEvent{DY: -120}) {
		t.Fatal("a wheel up did not scroll the stream")
	}
	if model.stream.following() {
		t.Error("the stream still follows the tail after a wheel up")
	}
	if got := model.stream.offset.Peek(); got != 120 {
		t.Errorf("offset after the wheel up = %v, want 120", got)
	}
	model.scrollConversation(ui.ScrollEvent{DY: -80})
	if got := model.stream.offset.Peek(); got != 200 {
		t.Errorf("offset after reading further up = %v, want 200", got)
	}

	// A wheel past the tail stops at the tail, which is what resumes following.
	if !model.scrollConversation(ui.ScrollEvent{DY: 900}) {
		t.Fatal("a wheel back to the tail did not move the stream")
	}
	if got := model.stream.offset.Peek(); got != 0 {
		t.Errorf("offset after scrolling back = %v, want 0", got)
	}
	if !model.stream.following() {
		t.Error("the stream did not resume following at the tail")
	}
}

// TestConversationStreamKeepsReadingPositionWhileATurnStreams proves a stream
// that is showing history stays where the reader left it when a new message
// streams in, and that a stream at the tail keeps following.
func TestConversationStreamKeepsReadingPositionWhileATurnStreams(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	model.scrollConversation(ui.ScrollEvent{DY: -160})
	paused := model.stream.offset.Peek()
	if paused <= 0 {
		t.Fatalf("offset after the wheel up = %v, want it above 0", paused)
	}
	conversation := model.Shell().Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID:        "turn-streamed",
		SessionID: demoGenUIConversationSession,
		Timestamp: fixedNow(),
		Text:      "A message that streamed in while the reader was above the tail.",
		Streaming: true,
	})
	model.refresh()
	tt.Frame()
	if got := model.stream.offset.Peek(); got != paused {
		t.Errorf("offset after a message streamed in = %v, want it parked at %v", got, paused)
	}
	if model.stream.following() {
		t.Error("an incoming message dragged a paused reader back to the tail")
	}
	if !tt.HasText("A message that streamed in while the reader was above the tail.") {
		t.Error("the streamed message never reached the widget tree")
	}
}

// TestConversationViewRendersDemoGenUICardsWithoutDaemon proves a window with
// no daemon shows the three inline card shapes in the stream, above a native
// composer field, and embeds them in the one transcript.
func TestConversationViewRendersDemoGenUICardsWithoutDaemon(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()

	artifacts := model.Shell().Stage().Conversation().Artifacts()
	if len(artifacts) != 3 {
		t.Fatalf("the demo transcript holds %d inline cards, want 3: %+v", len(artifacts), artifacts)
	}
	if model.genui.Len() != 3 {
		t.Errorf("the demo feed holds %d artifacts, want 3", model.genui.Len())
	}
	for _, want := range []string{
		"Plan comparison",
		"Decision card",
		"Inline diff summary",
		"Keep the canvas transcript",
		"Approve",
		"Ready for review",
		"Message composer",
	} {
		if !tt.HasText(want) {
			t.Errorf("the conversation view is missing %q", want)
		}
	}
	// The composer is a real text field in normal flow, not a canvas string.
	if _, ok := tt.Find("Conversation composer"); !ok {
		t.Error("the composer bar was not found")
	}
}

// genuiFormArtifact builds an inline artifact with one form, one badge and the
// resolved actions the card answers, all on the demo conversation's session.
func genuiFormArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          "genui-note-form",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Review note",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    "note-card",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{ID: "note-status", Type: protocol.UINodeBadge, Text: "Draft"},
				{
					ID:       "note-form",
					Type:     protocol.UINodeForm,
					ActionID: "note-save",
					Props:    json.RawMessage(`{"submitLabel":"Save note","fields":[{"name":"note","label":"Note","required":true}]}`),
				},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "note-save", Target: protocol.UIActionTargetAgentReply},
		},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("test artifact is not valid: %v", err)
	}
	return artifact
}

// TestInlineCardPatchKeepsTheFormDraft proves a streamed patch moves the card to
// its new revision without clearing what the user typed into a form, and that
// the card re-renders the patched content.
func TestInlineCardPatchKeepsTheFormDraft(t *testing.T) {
	model, tt := conversationWindow(t)
	artifact := genuiFormArtifact(t)
	model.genui.Upsert(artifact)
	model.syncConversationArtifacts()
	model.refresh()
	tt.Frame()

	formNode := &pluginui.Node{ID: "note-form"}
	draft := model.genuiState.Artifact(artifact.ID).Form(formNode).Text("note", "")
	draft.Set("This half-typed note must survive a patch.")
	tt.Frame()

	// The host streams the next revision of the same card: the badge moves on
	// and the form node is untouched, as a live patch would leave it.
	text := "Ready"
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    artifact.SessionID,
		BaseRevision: artifact.Revision,
		Revision:     artifact.Revision + 1,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: "note-status",
			Text:   &text,
		}}},
	}
	if applied, needSnapshot := model.genui.ApplyPatch(patched); !applied || needSnapshot {
		t.Fatalf("ApplyPatch = applied %v, needSnapshot %v", applied, needSnapshot)
	}
	model.syncConversationArtifacts()
	model.refresh()
	tt.Frame()

	again := model.genuiState.Artifact(artifact.ID).Form(formNode).Text("note", "")
	if again != draft {
		t.Error("the patch replaced the form's text signal, so the draft was lost")
	}
	if got := again.Peek(); got != "This half-typed note must survive a patch." {
		t.Errorf("form draft after the patch = %q", got)
	}
	if !tt.HasText("Ready") {
		t.Error("the patched badge never reached the widget tree")
	}
	if !tt.HasText("Rev 2") {
		t.Error("the card did not show its new revision")
	}
	if tt.HasText("Draft") {
		t.Error("the pre-patch badge content is still painted")
	}
	// The form field keeps the draft the user typed, so a patch streaming in
	// never clears what a Traditional Chinese IME is still composing into.
	if !tt.HasText("Save note") || !tt.HasText("Field note") {
		t.Error("the form was dropped from the widget tree by the patch")
	}
}

// TestInlineCardActionAnswersLocallyInTheDemo proves a click on an inline card
// reaches the demo host, that the host's answer patches the card to its decided
// state, and that a card already holding the lock drops a second click.
func TestInlineCardActionAnswersLocallyInTheDemo(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	const (
		artifactID = "genui-decision-ship"
		approvalID = "approval-ship-genui"
	)
	if !tt.HasText("Ship the GenUI stream in the desktop conversation") {
		t.Fatal("the demo decision card is not in the transcript")
	}
	dispatch := model.genuiCardDispatch(artifactID)
	decision := genuiAction{
		Kind:       genuiActionClick,
		NodeID:     "decision-approval",
		ActionID:   "decision-approve",
		ApprovalID: approvalID,
		Values: map[string]string{
			"approvalId": approvalID,
			"decision":   string(protocol.ApprovalStatusApproved),
		},
	}

	// A scope that is already locked drops the click before it is raised.
	state := model.genuiState.Artifact(artifactID)
	if !state.Begin(genuiApprovalScope(approvalID)) {
		t.Fatal("the approval scope was locked before the click")
	}
	dispatch(decision)
	if got, _ := model.genui.Artifact(artifactID); got.Revision != 1 {
		t.Fatalf("a click while the scope was locked moved the card to revision %d", got.Revision)
	}
	state.End(genuiApprovalScope(approvalID))

	// Now the click goes through: the demo host answers and patches the card.
	dispatch(decision)
	decided, held := model.genui.Artifact(artifactID)
	if !held {
		t.Fatal("the decision card left the feed")
	}
	if decided.Revision != 2 {
		t.Fatalf("revision after the decision = %d, want 2", decided.Revision)
	}
	_, props, found := genuiApprovalNode(decided.Tree, approvalID)
	if !found {
		t.Fatal("the approval node vanished from the patched card")
	}
	if props.Status != protocol.ApprovalStatusApproved {
		t.Errorf("approval status after the click = %q, want approved", props.Status)
	}
	if _, locked := model.genuiState.Artifact(artifactID).Decision(approvalID); locked {
		if pending := model.genuiState.Artifact(artifactID).Pending(genuiApprovalScope(approvalID)); pending {
			t.Error("the approval stayed locked after the decision was answered")
		}
	}
	// The transcript follows the feed: the embedded card is at revision 2.
	entry, ok := model.conversationEntry(artifactID, stage.EntryUIArtifact)
	if !ok || entry.Artifact.Revision != 2 {
		t.Errorf("embedded card entry = %+v, %v, want revision 2", entry.Artifact, ok)
	}
	model.refresh()
	tt.Frame()
	if !tt.HasText("Decision recorded: APPROVED") {
		t.Error("the decided card never painted its recorded decision")
	}
}
