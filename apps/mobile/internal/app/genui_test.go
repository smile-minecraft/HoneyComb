package app

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiTestTime is the fixed clock of the controller GenUI tests.
var genuiTestTime = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// genuiDecisionArtifact builds a valid artifact that waits for a human
// decision on one approval.
func genuiDecisionArtifact(t *testing.T, id, title string, surface protocol.UISurfaceKind, risk protocol.ApprovalRisk) protocol.UIArtifact {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      "appr_" + id,
		Title:           title,
		Summary:         "The lead wants to start the rollout.",
		Risk:            risk,
		Status:          protocol.ApprovalStatusPending,
		ApproveActionID: "act_" + id + "_approve",
		RejectActionID:  "act_" + id + "_reject",
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: surface,
		ProjectID:   "prj_mobile",
		SessionID:   "sess_mobile",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:   id + "_root",
			Type: protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{
				{ID: id + "_approval", Type: protocol.UINodeApproval, Props: props},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "act_" + id + "_approve", Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "act_" + id + "_reject", Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
		},
		CreatedAt: genuiTestTime,
		UpdatedAt: genuiTestTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// genuiStreamEvent wraps a payload into one GenUI stream event.
func genuiStreamEvent(t *testing.T, eventType string, payload any) client.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s payload: %v", eventType, err)
	}
	return client.Event{Seq: 1, Type: eventType, Payload: raw, Timestamp: genuiTestTime}
}

// TestControllerAppliesGenUISnapshotAndEvents checks that the controller routes
// the GenUI surface events of the stream into the store, and that the snapshot
// names the boot the cards belong to.
func TestControllerAppliesGenUISnapshotAndEvents(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	artifact := genuiDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	snapshot := protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 4, Artifacts: []protocol.UIArtifact{artifact}}
	if err := controller.ApplyGenUISnapshot(snapshot); err != nil {
		t.Fatalf("ApplyGenUISnapshot() error = %v", err)
	}
	if controller.GenUI().BootID() != "boot-a" || controller.GenUI().Len() != 1 {
		t.Fatalf("store = boot %q with %d artifacts", controller.GenUI().BootID(), controller.GenUI().Len())
	}
	cards := controller.DecisionCards(genui.MaxDecisionCards)
	if len(cards) != 1 || cards[0].ArtifactID != artifact.ID {
		t.Fatalf("DecisionCards() = %+v, want the approval card", cards)
	}

	closed := protocol.UIArtifactClosed{ArtifactID: artifact.ID, SessionID: "sess_mobile"}
	if err := controller.ApplyEvent(genuiStreamEvent(t, string(protocol.GenUIEventArtifactClosed), closed)); err != nil {
		t.Fatalf("ApplyEvent(closed) error = %v", err)
	}
	if controller.GenUI().Len() != 0 {
		t.Fatalf("store holds %d artifacts after the close event", controller.GenUI().Len())
	}
	if cards := controller.DecisionCards(genui.MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() = %+v after the close event", cards)
	}
}

// TestControllerRejectsInvalidGenUIArtifact checks that an artifact the
// protocol refuses never reaches the views.
func TestControllerRejectsInvalidGenUIArtifact(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	broken := genuiDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskLow)
	broken.Title = ""
	err := controller.ApplyEvent(genuiStreamEvent(t, string(protocol.GenUIEventArtifactUpserted), broken))
	if err == nil {
		t.Fatal("ApplyEvent() accepted an artifact the protocol refuses")
	}
	if controller.GenUI().Len() != 0 {
		t.Fatalf("store holds %d artifacts after a rejected upsert", controller.GenUI().Len())
	}
}

// TestControllerReportsAnUnreadableGenUIPayload checks that a malformed payload
// is reported to the caller instead of panicking the stream.
func TestControllerReportsAnUnreadableGenUIPayload(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	event := client.Event{Seq: 1, Type: string(protocol.GenUIEventArtifactPatched), Payload: []byte(`{"artifactId":"art_one"}`), Timestamp: genuiTestTime}
	if err := controller.ApplyEvent(event); err == nil {
		t.Fatal("ApplyEvent() accepted a patch without a patch body")
	}
}

// TestAgentBadgeCountsTheGenUIDecisionCards checks that a card which waits for
// a human reaches the Agent badge next to the questions the agents asked, so the
// operator sees it from any tab.
func TestAgentBadgeCountsTheGenUIDecisionCards(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	controller.Agent().SetSessions([]client.Session{testSession("session-core", "Roses")})
	if err := controller.Agent().SelectSession("session-core"); err != nil {
		t.Fatalf("SelectSession() error = %v", err)
	}
	if err := controller.Agent().SetState(testState("session-core", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState() error = %v", err)
	}
	badge := func() int64 {
		for _, item := range controller.TabItems() {
			if item.Tab == TabAgent {
				return item.Badge
			}
		}
		t.Fatal("TabAgent is missing from the tab items")
		return 0
	}
	if got := badge(); got != 1 {
		t.Fatalf("Agent badge = %d, want 1", got)
	}
	snapshot := protocol.GenUISnapshot{
		BootID: "boot-a", LastSeq: 1,
		Artifacts: []protocol.UIArtifact{
			genuiDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh),
			genuiDecisionArtifact(t, "art_two", "Second approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskMedium),
		},
	}
	if err := controller.ApplyGenUISnapshot(snapshot); err != nil {
		t.Fatalf("ApplyGenUISnapshot() error = %v", err)
	}
	if got := badge(); got != 3 {
		t.Fatalf("Agent badge = %d, want 3 (one question and two decisions)", got)
	}
	if err := controller.ApplyGenUISnapshot(protocol.GenUISnapshot{BootID: "boot-b", LastSeq: 1}); err != nil {
		t.Fatalf("ApplyGenUISnapshot(empty) error = %v", err)
	}
	if got := badge(); got != 1 {
		t.Fatalf("Agent badge = %d after an empty snapshot, want 1", got)
	}
}

// TestGenUIStoreRefusesActionsWithoutAResolvedApproval checks that the
// controller's store reports a missing action the same way the store does, so a
// card the broker never completed can not be answered.
func TestGenUIStoreRefusesActionsWithoutAResolvedApproval(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	artifact := genuiDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	artifact.ResolvedActions = nil
	invalid := artifact
	if err := controller.ApplyGenUISnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{invalid}}); err != nil {
		t.Fatalf("ApplyGenUISnapshot() error = %v", err)
	}
	_, err := controller.GenUI().Prepare(genui.ActionRequest{
		Kind:       genui.ActionDecide,
		ArtifactID: artifact.ID,
		NodeID:     artifact.ID + "_approval",
		ApprovalID: "appr_" + artifact.ID,
		Status:     protocol.ApprovalStatusApproved,
	}, genuiTestTime)
	if !errors.Is(err, genui.ErrUnknownAction) {
		t.Fatalf("Prepare() error = %v, want ErrUnknownAction", err)
	}
}
