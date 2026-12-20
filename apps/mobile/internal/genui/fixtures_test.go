package genui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Identifiers and clock of the GenUI fixtures of the mobile tests.
const (
	testProjectID  = "prj_mobile"
	testSessionID  = "sess_mobile"
	testApprovalID = "appr_mobile"
	testApproveAct = "act_mobile_approve"
	testRejectAct  = "act_mobile_reject"
	testFormID     = "form_mobile"
	testFormAct    = "act_mobile_submit"
	testButtonID   = "btn_mobile"
	testButtonAct  = "act_mobile_open"
)

// testTime is the fixed clock of the mobile GenUI tests.
var testTime = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// testArtifact builds a valid artifact whose root stack carries the given
// children and resolved actions.
func testArtifact(t *testing.T, id, title string, surface protocol.UISurfaceKind, children []protocol.DeclarativeUINode, actions []protocol.UIResolvedAction) protocol.UIArtifact {
	t.Helper()
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: surface,
		ProjectID:   testProjectID,
		SessionID:   testSessionID,
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:       id + "_root",
			Type:     protocol.UINodeStack,
			Props:    json.RawMessage(`{"gap":8}`),
			Children: children,
		},
		ResolvedActions: actions,
		CreatedAt:       testTime,
		UpdatedAt:       testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// testApprovalNode builds an approval node of the given risk and status.
func testApprovalNode(t *testing.T, nodeID string, risk protocol.ApprovalRisk, status protocol.ApprovalStatus) protocol.DeclarativeUINode {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      testApprovalID,
		Title:           "Release the rollout",
		Summary:         "The lead wants to start the rollout.",
		Risk:            risk,
		Status:          status,
		ApproveActionID: testApproveAct,
		RejectActionID:  testRejectAct,
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	return protocol.DeclarativeUINode{ID: nodeID, Type: protocol.UINodeApproval, Props: props}
}

// testApprovalActions are the resolved actions an approval node exposes.
func testApprovalActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{
		{ActionID: testApproveAct, Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
		{ActionID: testRejectAct, Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
	}
}

// testDecisionArtifact is an approval card that waits for a human.
func testDecisionArtifact(t *testing.T, id, title string, surface protocol.UISurfaceKind, risk protocol.ApprovalRisk) protocol.UIArtifact {
	t.Helper()
	return testArtifact(t, id, title, surface,
		[]protocol.DeclarativeUINode{testApprovalNode(t, id+"_approval", risk, protocol.ApprovalStatusPending)},
		testApprovalActions(),
	)
}

// testTwoApprovalArtifact is one artifact that carries two approvals which
// wait for a human at the same time.
func testTwoApprovalArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	approvalNode := func(nodeID, approvalID, prefix string) protocol.DeclarativeUINode {
		props, err := json.Marshal(protocol.ApprovalProps{
			ApprovalID:      approvalID,
			Title:           "Approval " + approvalID,
			Summary:         "Another decision waits for a human.",
			Risk:            protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: "act_" + prefix + "_approve",
			RejectActionID:  "act_" + prefix + "_reject",
		})
		if err != nil {
			t.Fatalf("marshal approval props: %v", err)
		}
		return protocol.DeclarativeUINode{ID: nodeID, Type: protocol.UINodeApproval, Props: props}
	}
	id := "art_two"
	return testArtifact(t, id, "Two approvals", protocol.UISurfaceInline,
		[]protocol.DeclarativeUINode{
			approvalNode(id+"_approval_one", "appr_one", "one"),
			approvalNode(id+"_approval_two", "appr_two", "two"),
		},
		[]protocol.UIResolvedAction{
			{ActionID: "act_one_approve", Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "act_one_reject", Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "act_two_approve", Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "act_two_reject", Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
		},
	)
}

// testFormArtifact carries a form node with one required text field, one
// number field and one checkbox.
func testFormArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	props, err := json.Marshal(FormProps{
		SubmitLabel: "Send the plan",
		Fields: []Field{
			{Name: "note", Label: "Note", Kind: FieldText, Required: true},
			{Name: "retries", Label: "Retries", Kind: FieldNumber},
			{Name: "scope", Label: "Scope", Kind: FieldSelect, Options: []FieldOption{{Value: "plan", Label: "Plan only"}, {Value: "repo", Label: "Whole repository"}}},
			{Name: "confirm", Label: "I checked the plan", Kind: FieldCheckbox},
		},
	})
	if err != nil {
		t.Fatalf("marshal form props: %v", err)
	}
	return testArtifact(t, "art_form", "Plan form", protocol.UISurfaceInline,
		[]protocol.DeclarativeUINode{
			{ID: testFormID, Type: protocol.UINodeForm, ActionID: testFormAct, Props: props},
		},
		[]protocol.UIResolvedAction{
			{ActionID: testFormAct, Label: "Send the plan", Target: protocol.UIActionTargetAgentReply},
		},
	)
}

// testButtonArtifact carries one enabled and one disabled button.
func testButtonArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	return testArtifact(t, "art_button", "Open the plan", protocol.UISurfaceInline,
		[]protocol.DeclarativeUINode{
			{ID: testButtonID, Type: protocol.UINodeButton, Text: "Open the plan", ActionID: testButtonAct, Props: json.RawMessage(`{"variant":"primary","enabled":true}`)},
			{ID: testButtonID + "_off", Type: protocol.UINodeButton, Text: "Not yet", ActionID: testButtonAct, Props: json.RawMessage(`{"enabled":false}`)},
		},
		[]protocol.UIResolvedAction{
			{ActionID: testButtonAct, Label: "Open the plan", Target: protocol.UIActionTargetUINavigate},
		},
	)
}

// testEvent wraps a payload into one stream event of the given kind.
func testEvent(t *testing.T, kind string, payload any) protocol.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s payload: %v", kind, err)
	}
	return protocol.Event{Seq: 1, EventID: "ev_" + kind, Kind: kind, Payload: raw, CreatedAt: testTime}
}
