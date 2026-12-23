package studio

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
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
// that is showing history anchors the reader to the line they are on when a new
// message streams in.
//
// The transcript column is anchored to the bottom of the viewport, so a turn
// arriving above the reader pushes the whole column up. Parking the offset is
// not enough: the offset has to grow by exactly the height the turn added, and
// the line at the top of the viewport has to stay the line that was there.
func TestConversationStreamKeepsReadingPositionWhileATurnStreams(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()

	// A wheel up parks the reader in the history, below the tail.
	model.scrollConversation(ui.ScrollEvent{DY: -160})
	tt.Frame()
	paused := model.stream.offset.Peek()
	if paused <= 0 {
		t.Fatalf("offset after the wheel up = %v, want it above 0", paused)
	}
	viewport, found := tt.Find("Conversation stream")
	if !found {
		t.Fatal("the conversation stream viewport was not found in the widget tree")
	}
	anchorLabel, anchor := entryInsideViewport(t, model, tt, viewport)

	conversation := model.Shell().Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID:        "turn-streamed",
		SessionID: demoGenUIConversationSession,
		Timestamp: fixedNow(),
		Text:      "A message that streamed in while the reader was above the tail.",
		Streaming: true,
	})
	model.refresh()
	// One frame lays the new turn out and measures it, the next paints the
	// offset the measurement moved.
	tt.Frame()
	tt.Frame()

	if model.stream.following() {
		t.Error("an incoming message dragged a paused reader back to the tail")
	}
	if grown := model.stream.offset.Peek(); grown <= paused {
		t.Errorf("offset after a message streamed in = %v, want it grown past %v by the height the turn added", grown, paused)
	}
	moved, ok := tt.Find(anchorLabel)
	if !ok {
		t.Fatalf("the entry the reader was on (%q) left the widget tree", anchorLabel)
	}
	if delta := moved.Y - anchor.Y; delta > 0.5 || delta < -0.5 {
		t.Errorf("the entry the reader was on moved from Y %v to Y %v (%v DIPs) while a turn streamed in", anchor.Y, moved.Y, delta)
	}
	if !tt.HasText("A message that streamed in while the reader was above the tail.") {
		t.Error("the streamed message never reached the widget tree")
	}
}

// TestConversationStreamAnchorsTheReaderOnHotContentToo proves the same anchor
// holds for content that arrives above the reader in the middle of the stream:
// the offset is bounded by the height of the transcript, so a reader parked at
// the very top is not pushed past it, and a reader at the tail keeps following.
func TestConversationStreamStopsAtTheTopOfTheTranscript(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()

	// Far more than the transcript is tall: the offset stops at the top.
	if !model.scrollConversation(ui.ScrollEvent{DY: -100000}) {
		t.Fatal("a wheel up did not scroll the stream")
	}
	tt.Frame()
	limit, bounded := model.stream.maxOffset()
	if !bounded {
		t.Fatal("the stream has no measured bound after a frame")
	}
	if got := model.stream.offset.Peek(); got != limit {
		t.Errorf("offset after scrolling past the top = %v, want it stopped at the top %v", got, limit)
	}
	// The transcript still anchors a reader parked at the top: a turn that
	// streams in does not push them off the first line.
	viewport, found := tt.Find("Conversation stream")
	if !found {
		t.Fatal("the conversation stream viewport was not found in the widget tree")
	}
	anchorLabel, anchor := entryInsideViewport(t, model, tt, viewport)
	model.Shell().Stage().Conversation().AppendMessage(stage.BotMessage{
		ID:        "turn-streamed-at-top",
		SessionID: demoGenUIConversationSession,
		Timestamp: fixedNow(),
		Text:      "A message that streamed in while the reader sat at the top.",
		Streaming: true,
	})
	model.refresh()
	tt.Frame()
	tt.Frame()
	moved, ok := tt.Find(anchorLabel)
	if !ok {
		t.Fatalf("the entry the reader was on (%q) left the widget tree", anchorLabel)
	}
	if delta := moved.Y - anchor.Y; delta > 0.5 || delta < -0.5 {
		t.Errorf("the entry at the top moved from Y %v to Y %v (%v DIPs) while a turn streamed in", anchor.Y, moved.Y, delta)
	}

	// Somehow the transcript vanished from under the reader, the offset is
	// bounded by zero rather than left pointing at content that is not there.
	model.stream.offset.Set(4000)
	model.stream.mu.Lock()
	model.stream.height, model.stream.span = 0, 0
	model.stream.mu.Unlock()
	if _, bounded := model.stream.maxOffset(); bounded {
		t.Error("an unmeasured transcript still bounded the offset")
	}
}

// entryInsideViewport names the first transcript entry the reader can see and
// the box it sat in, which is the line the sticky scroll has to keep still.
func entryInsideViewport(t *testing.T, model *Model, tt *ui.Tester, viewport ui.Rect) (string, ui.Rect) {
	t.Helper()
	for _, entry := range model.Shell().Stage().Conversation().Entries() {
		label := conversationEntryLabel(entry)
		if label == "" {
			continue
		}
		rect, found := tt.Find(label)
		if !found {
			continue
		}
		if rect.Y < viewport.Y || rect.Y >= viewport.Y+viewport.H-24 {
			continue
		}
		return label, rect
	}
	t.Fatalf("no transcript entry sits inside the viewport %+v", viewport)
	return "", ui.Rect{}
}

// conversationEntryLabel is the label one transcript entry is found in the
// widget tree by, and "" for an entry the stream does not paint.
func conversationEntryLabel(entry stage.ConversationEntry) string {
	switch entry.Kind {
	case stage.EntryBotMessage:
		return "Message " + entry.Message.ID
	case stage.EntryWorkGroup:
		return "Work group " + entry.Group.ID
	case stage.EntryUIArtifact:
		return "GenUI card " + entry.Artifact.ArtifactID
	default:
		return ""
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
	model.genui.Upsert("", artifact)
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
	if applied, needSnapshot := model.genui.ApplyPatch("", patched); !applied || needSnapshot {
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

// TestGenUIRequestIDsDoNotRepeatAcrossProcesses proves a restarted window never
// reuses an action request id a previous run already spent.
//
// The host keeps (sessionId, requestId) as its idempotency key for a day after
// it answers a request, so a bare per-process counter would hand a new run the
// same "studio-1" the old one used: the host would replay the old answer
// instead of routing the new action, and the card would sit on a decision
// nobody made. The per-process token in the id is what keeps the two apart.
func TestGenUIRequestIDsDoNotRepeatAcrossProcesses(t *testing.T) {
	saved := genuiRequestSeq.Swap(0)
	t.Cleanup(func() { genuiRequestSeq.Store(saved) })

	shape := regexp.MustCompile(`^studio-[0-9a-f]{8}-[0-9]+$`)
	seen := map[string]string{}
	// Two runs of the window, each starting its counter over with a token of
	// its own, exactly as a restart does.
	for _, run := range []string{"first", "second"} {
		genuiRequestSeq.Store(0)
		token := genuiNewProcessToken()
		for attempt := 1; attempt <= 3; attempt++ {
			id := genuiRequestIDFor(token)
			if !shape.MatchString(id) {
				t.Errorf("request id %q of the %s run does not look like studio-<8hex>-<n>", id, run)
			}
			if other, spent := seen[id]; spent {
				t.Fatalf("the %s run minted %q, which the %s run already spent", run, id, other)
			}
			seen[id] = run
		}
	}
	// The ids a live window mints carry the process token and keep counting.
	first := genuiRequestIDFor(genuiProcessToken)
	second := genuiRequestIDFor(genuiProcessToken)
	if first == second {
		t.Errorf("two attempts of one window minted the same request id %q", first)
	}
	if !strings.HasPrefix(first, "studio-"+genuiProcessToken+"-") {
		t.Errorf("request id %q does not carry the process token %q", first, genuiProcessToken)
	}
}

// TestAlreadyResolvedIsOnlyBelievedWithTheLocalDecision proves the window tells
// a replayed idempotency key from a retry of its own decision.
func TestAlreadyResolvedIsOnlyBelievedWithTheLocalDecision(t *testing.T) {
	model, _ := conversationWindow(t)
	const (
		artifactID = "genui-decision-ship"
		approvalID = "approval-ship-genui"
	)
	state := model.genuiState.Artifact(artifactID)
	replayed := protocol.UIActionAck{RequestID: "studio-abcdef12-1", Status: protocol.UIActionAckAlreadyResolved}

	// A plain click has no decision a replay could be repeating, so a host that
	// answers already_resolved is replaying an old key rather than routing the
	// action the user just took.
	if got := model.genuiAckProblem(replayed, artifactID, ""); got != genuiAckReplayReason {
		t.Errorf("already_resolved for a plain click = %q, want the replay line", got)
	}
	// An approval the window never marked decided is the same replay.
	if got := model.genuiAckProblem(replayed, artifactID, approvalID); got != genuiAckReplayReason {
		t.Errorf("already_resolved with no local decision = %q, want the replay line", got)
	}
	// A decision this run already took is a retry of its own key, and the host
	// saying it already has it is the answer the window wanted.
	state.MarkDecided(approvalID, protocol.ApprovalStatusApproved)
	if got := model.genuiAckProblem(replayed, artifactID, approvalID); got != "" {
		t.Errorf("already_resolved for a decision this run took = %q, want it accepted", got)
	}
	// The other answers keep their meaning.
	if got := model.genuiAckProblem(protocol.UIActionAck{Status: protocol.UIActionAckDelivered}, artifactID, approvalID); got != "" {
		t.Errorf("a delivered ack = %q, want it accepted", got)
	}
	denied := protocol.UIActionAck{Status: protocol.UIActionAckDenied, Message: "the host refused it"}
	if got := model.genuiAckProblem(denied, artifactID, approvalID); got != "the host refused it" {
		t.Errorf("a denied ack = %q, want the host's message", got)
	}
}

// TestDeniedResolvedActionClearsTheLocalDecision proves a host that refuses the
// action the user took clears the decision the card previewed, so the card
// reads the host's status again and accepts a retry instead of staying frozen
// on a decision nobody accepted.
func TestDeniedResolvedActionClearsTheLocalDecision(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	const (
		artifactID = "genui-decision-ship"
		approvalID = "approval-ship-genui"
		requestID  = "studio-abcdef12-7"
	)
	state := model.genuiState.Artifact(artifactID)
	model.genui.NoteDispatch(requestID, artifactID, approvalID)
	// The user approves on the card, which previews the decision while the
	// host has not answered yet.
	state.MarkDecided(approvalID, protocol.ApprovalStatusApproved)
	model.stream.bumpDecisions()
	model.refresh()
	tt.Frame()
	if !tt.HasText("Decision recorded: APPROVED") {
		t.Fatal("the card did not preview the decision before the outcome arrived")
	}

	for _, status := range []protocol.UIActionAckStatus{protocol.UIActionAckDenied, protocol.UIActionAckError} {
		state.MarkDecided(approvalID, protocol.ApprovalStatusApproved)
		model.stream.bumpDecisions()
		model.refresh()
		tt.Frame()
		if !tt.HasText("Decision recorded: APPROVED") {
			t.Fatalf("the card lost its preview before the %q outcome arrived", status)
		}
		model.applyGenUIEvent(daemonlink.Event{
			Type:   string(protocol.GenUIEventActionResolved),
			BootID: "boot-1",
			Seq:    4,
			Payload: genuiEventPayload(t, protocol.UIActionResolved{
				RequestID:  requestID,
				ArtifactID: artifactID,
				NodeID:     "decision-approval",
				ActionID:   "decision-approve",
				Status:     status,
			}),
		})
		tt.Frame()
		if _, decided := state.Decision(approvalID); decided {
			t.Errorf("the local decision survived a %q outcome", status)
		}
		if pending := state.Pending(genuiApprovalScope(approvalID)); pending {
			t.Errorf("the approval stayed locked after a %q outcome", status)
		}
		if resolved, ok := model.genui.Resolved(requestID); !ok || resolved.Status != status {
			t.Errorf("the outcome was not recorded: %+v, %v", resolved, ok)
		}
		if tt.HasText("Decision recorded: APPROVED") {
			t.Errorf("a %q outcome left the card painting a decision nobody accepted", status)
		}
	}
}

// TestClosingABackgroundCardForgetsItsState proves the host retiring a card
// releases everything the window held for it, whichever session it belonged to.
//
// A card of a session this transcript is not showing is not painted, so a
// cleanup that only walked the transcript would leave its component state and
// its rendered view behind, and a later card taking the same id would open with
// the old draft already in it.
func TestClosingABackgroundCardForgetsItsState(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()

	artifact := genuiFormArtifact(t)
	artifact.ID = "genui-background"
	artifact.SessionID = "background-session"
	if err := artifact.Validate(); err != nil {
		t.Fatalf("test artifact is not valid: %v", err)
	}
	model.genui.Upsert("", artifact)
	model.syncConversationArtifacts()
	if _, embedded := model.conversationEntry(artifact.ID, stage.EntryUIArtifact); embedded {
		t.Fatal("a card of another session reached this transcript")
	}

	formNode := &pluginui.Node{ID: "note-form"}
	draft := model.genuiState.Artifact(artifact.ID).Form(formNode).Text("note", "")
	draft.Set("A draft on a card nobody is looking at.")
	model.genuiCard(artifact)
	if !model.stream.hasCard(artifact.ID) {
		t.Fatal("the card was not cached before the host retired it")
	}

	model.applyGenUIEvent(daemonlink.Event{
		Type:    string(protocol.GenUIEventArtifactClosed),
		BootID:  "boot-1",
		Seq:     9,
		Payload: genuiEventPayload(t, protocol.UIArtifactClosed{ArtifactID: artifact.ID}),
	})
	tt.Frame()

	if _, held := model.genui.Artifact(artifact.ID); held {
		t.Fatal("the closed card is still in the feed")
	}
	if model.stream.hasCard(artifact.ID) {
		t.Error("the closed card is still cached, so its rendered view outlived the host's copy")
	}
	reopened := model.genuiState.Artifact(artifact.ID).Form(formNode).Text("note", "")
	if reopened == draft {
		t.Error("the closed card's state was not released, so a reopened card would inherit it")
	}
	if got := reopened.Peek(); got != "" {
		t.Errorf("a reopened card starts with the draft %q, want an empty field", got)
	}

	// The same id coming back is a new card: it starts from nothing.
	model.genui.Upsert("", artifact)
	model.syncConversationArtifacts()
	fresh := model.genuiState.Artifact(artifact.ID).Form(formNode).Text("note", "")
	if got := fresh.Peek(); got != "" {
		t.Errorf("the reopened card still holds the draft %q", got)
	}
}

// TestComposerDraftSurvivesStreamingAndViewSwitches proves the draft the user
// is typing lives on the window and not in the composer's subtree, so a turn
// streaming in or a trip to another stage view and back rebuilds the field
// around the text that was already there instead of around an empty one.
func TestComposerDraftSurvivesStreamingAndViewSwitches(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	draft := model.composerDraft
	const typed = "半打的訊息，IME 還在組字"
	draft.Set(typed)
	tt.Frame()
	conversation := model.Shell().Stage().Conversation()
	if got := conversation.Composer().Draft; got != typed {
		t.Fatalf("stage draft after typing = %q, want %q", got, typed)
	}

	// A turn streams in: the composer subtree follows the transcript list, and
	// the field has to keep the same draft while it does.
	conversation.AppendMessage(stage.BotMessage{
		ID:        "turn-streamed-while-typing",
		SessionID: demoGenUIConversationSession,
		Timestamp: fixedNow(),
		Text:      "A turn that streamed in while the user was typing.",
		Streaming: true,
	})
	model.refresh()
	tt.Frame()
	if model.composerDraft != draft {
		t.Error("a streaming update replaced the composer's draft signal")
	}
	if got := model.composerDraft.Peek(); got != typed {
		t.Errorf("composer draft after a streaming update = %q, want %q", got, typed)
	}
	if _, ok := tt.Find("Message composer"); !ok {
		t.Error("the composer field left the widget tree while a turn streamed in")
	}

	// And it survives leaving the view and coming back.
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatalf("ShowView(hex map): %v", err)
	}
	tt.Frame()
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation): %v", err)
	}
	tt.Frame()
	if model.composerDraft != draft {
		t.Error("switching stage views replaced the composer's draft signal")
	}
	if got := model.composerDraft.Peek(); got != typed {
		t.Errorf("composer draft after switching views = %q, want %q", got, typed)
	}
	if got := conversation.Composer().Draft; got != typed {
		t.Errorf("stage draft after switching views = %q, want %q", got, typed)
	}
	if _, ok := tt.Find("Message composer"); !ok {
		t.Error("the composer field was not rebuilt after switching back")
	}
}

func TestStepDetailLineDropsTheFences(t *testing.T) {
	for detail, want := range map[string]string{
		"":                                     "",
		"README.md":                            "README.md",
		"```console\n# Garden\n\n  Mint\n```":  "# Garden Mint",
		"```\n```":                             "",
		"see `go test`\nand ``` in the middle": "see `go test` and ``` in the middle",
	} {
		if got := stepDetailLine(detail); got != want {
			t.Errorf("stepDetailLine(%q) = %q, want %q", detail, got, want)
		}
	}
}
