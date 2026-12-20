package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiApprovalArtifact builds a valid inline artifact whose tree is one pending
// approval card, so a decision recorded in the shared store has something to
// repaint.
func genuiApprovalArtifact(t *testing.T, id string) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Shared decision",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    id + "-root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
			Children: []protocol.DeclarativeUINode{{
				ID:    id + "-approval",
				Type:  protocol.UINodeApproval,
				Props: json.RawMessage(`{"approvalId":"approval-shared","title":"Ship the overlays","risk":"low","status":"pending","summary":"The deck and the transcript read one store.","approveActionId":"shared-approve","rejectActionId":"shared-reject"}`),
			}},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "shared-approve", Target: protocol.UIActionTargetAgentReply},
			{ActionID: "shared-reject", Target: protocol.UIActionTargetAgentReply},
		},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("approval artifact is not valid: %v", err)
	}
	return artifact
}

// TestSideChatCardAndTranscriptShareOneGenuiStore proves the Side Chat card and
// the main transcript read the window's one GenUIStateStore rather than a store
// each: a decision recorded in the store is the decision both hosts paint, and
// it stays painted by the deck after the transcript is gone.
func TestSideChatCardAndTranscriptShareOneGenuiStore(t *testing.T) {
	model, tt := conversationWindow(t)
	artifact := genuiApprovalArtifact(t, "genui-shared-decision")
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the feed refused the approval artifact")
	}
	if err := model.ShareSideChatCard(artifact); err != nil {
		t.Fatalf("ShareSideChatCard: %v", err)
	}
	// The deck paints its Side Chat cards on the Side Chat surface.
	if err := model.deckAct(func() error {
		_, err := model.Shell().Deck().OpenSurface(deck.SurfaceIDSideChat)
		return err
	}); err != nil {
		t.Fatalf("open the Side Chat surface: %v", err)
	}
	model.syncConversationArtifacts()
	model.refresh()
	tt.Frame()

	if !tt.HasText("Ship the overlays") || !tt.HasText("PENDING") {
		t.Fatalf("the approval card is not painted pending: %q", tt.Texts())
	}

	// The decision is recorded in the window's component state store, the one
	// the transcript and the deck both read, and the window bumps the decision
	// generation the way a click on the card's own Approve button does, so both
	// hosts rebuild.
	model.genuiState.Artifact(artifact.ID).MarkDecided("approval-shared", protocol.ApprovalStatusApproved)
	model.stream.bumpDecisions()
	model.refresh()
	tt.Frame()
	if !tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("the recorded decision is not painted: %q", tt.Texts())
	}

	// Leaving the conversation takes the transcript away. The deck's compact
	// card is the only host of the artifact left, and it paints the same
	// decision because it reads the same store.
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatalf("ShowView(hex map): %v", err)
	}
	tt.Frame()
	if tt.HasText("Conversation stream") {
		t.Fatal("the transcript is still painted outside the conversation view")
	}
	if !tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("the deck's Side Chat card does not read the shared GenUI state: %q", tt.Texts())
	}
	// The store still hands out the decision the transcript recorded, so the
	// deck painted the recorded one and not a second decision of its own.
	if status, ok := model.genuiState.Artifact(artifact.ID).Decision("approval-shared"); !ok || status != protocol.ApprovalStatusApproved {
		t.Errorf("decision in the shared store = %q (ok %v), want APPROVED", status, ok)
	}
}
