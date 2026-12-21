package studio

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// demoEphemeralApprovalID is the approval the demo ephemeral surface opens
// with: the one the release waits on.
const demoEphemeralApprovalID = "ap_demo_release_gates"

// TestDemoEphemeralSurfaceKeepsTheDecidedApprovalWhenItIsOpenedAgain proves the
// demo workspace opens the ephemeral surface the window already holds: opening
// it again from the menu does not render the card a second time with a fresh
// pending approval, so the decision the operator already made on it stands.
func TestDemoEphemeralSurfaceKeepsTheDecidedApprovalWhenItIsOpenedAgain(t *testing.T) {
	model, tt, clock := newDemoAcceptanceWindow(t)
	click(t, tt, "Open a surface")
	click(t, tt, "Open release gates surface")
	tt.Frame()
	opened, held := model.genui.Artifact(demoEphemeralArtifactID)
	if !held {
		t.Fatal("the demo menu opened no ephemeral surface")
	}
	if _, props, ok := genuiApprovalNode(opened.Tree, demoEphemeralApprovalID); !ok || props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("opened approval = %+v, %t, want the pending approval the release waits on", props, ok)
	}

	// The operator approves the release in the surface the deck holds.
	click(t, tt, "Approve")
	tt.Frame()
	if !hasTextWith(tt, "Decision recorded: APPROVED") {
		t.Fatalf("the decided surface paints no recorded approval (texts %q)", tt.Texts())
	}
	if decision, ok := model.genuiState.Artifact(demoEphemeralArtifactID).Decision(demoEphemeralApprovalID); !ok || decision != protocol.ApprovalStatusApproved {
		t.Fatalf("decision after the click = %q, %t, want the approved preview", decision, ok)
	}

	// Opening the same surface again from the menu keeps the card the window
	// already holds, rendered when it was first opened and still decided.
	clock.advance(time.Minute)
	click(t, tt, "Open a surface")
	click(t, tt, "Open release gates surface")
	tt.Frame()
	again, held := model.genui.Artifact(demoEphemeralArtifactID)
	if !held {
		t.Fatal("the surface is gone after it was opened again")
	}
	if again.Revision != opened.Revision || !again.CreatedAt.Equal(opened.CreatedAt) || !again.UpdatedAt.Equal(opened.UpdatedAt) {
		t.Fatalf("reopened surface = revision %d rendered %s/%s, want the held card, revision %d rendered %s/%s",
			again.Revision, again.CreatedAt, again.UpdatedAt, opened.Revision, opened.CreatedAt, opened.UpdatedAt)
	}
	hosted, ok := model.Shell().Deck().Artifact(demoEphemeralArtifactID)
	if !ok || hosted.Revision != opened.Revision || !hosted.UpdatedAt.Equal(opened.UpdatedAt) {
		t.Fatalf("deck surface after reopening = %+v, %t, want the held card", hosted, ok)
	}
	if !hasTextWith(tt, "Decision recorded: APPROVED") {
		t.Fatalf("the reopened surface lost the decided approval (texts %q)", tt.Texts())
	}
	if decision, ok := model.genuiState.Artifact(demoEphemeralArtifactID).Decision(demoEphemeralApprovalID); !ok || decision != protocol.ApprovalStatusApproved {
		t.Fatalf("decision after reopening = %q, %t, want the approved preview", decision, ok)
	}
}
