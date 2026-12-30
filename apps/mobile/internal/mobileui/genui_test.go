package mobileui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeGenUISender answers the actions the view raises, from memory.
type fakeGenUISender struct {
	mu     sync.Mutex
	events []protocol.UIActionEvent
	ack    protocol.UIActionAck
	err    error
}

// DispatchGenUIAction records one action and answers with the canned result.
func (f *fakeGenUISender) DispatchGenUIAction(_ context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	if f.err != nil {
		return protocol.UIActionAck{}, f.err
	}
	ack := f.ack
	if ack.RequestID == "" {
		ack.RequestID = event.RequestID
	}
	if ack.Status == "" {
		ack.Status = protocol.UIActionAckDelivered
	}
	return ack, nil
}

// sent returns the actions the view handed over.
func (f *fakeGenUISender) sent() []protocol.UIActionEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.UIActionEvent(nil), f.events...)
}

// fail makes every following dispatch fail with err.
func (f *fakeGenUISender) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// genuiView is one companion view whose async work runs when the test flushes
// it, so an action can be observed while it is still in flight.
type genuiView struct {
	*harness
	sender GenUISender
	queue  []func()
}

// newGenUIView builds a view on the default theme with the given GenUI sender.
func newGenUIView(t *testing.T, sender GenUISender) *genuiView {
	t.Helper()
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatalf("DefaultTheme: %v", err)
	}
	v := &genuiView{sender: sender}
	h := &harness{t: t, clock: newTestClock()}
	h.ctl = app.NewController(theme, h.clock.Now)
	h.model, err = NewModel(h.ctl, Options{
		Async: func(fn func()) { v.queue = append(v.queue, fn) },
		Now:   h.clock.Now,
		GenUI: sender,
		Hooks: Hooks{OnHalt: func() {}, OnResume: func() {}},
	})
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	h.model.SetLink(LinkState{Online: true, Label: "Connected"})
	h.tt = ui.NewTester(h.model.View, phoneWidth, phoneHeight)
	t.Cleanup(h.tt.Close)
	v.harness = h
	return v
}

// flush runs the async work the view queued, as the worker pool would, and
// repaints.
func (v *genuiView) flush() {
	v.t.Helper()
	for len(v.queue) > 0 {
		fn := v.queue[0]
		v.queue = v.queue[1:]
		fn()
	}
	v.tt.Frame()
}

// snapshot applies one genui.snapshot answer to the controller and repaints.
func (v *genuiView) snapshot(snapshot protocol.GenUISnapshot) {
	v.t.Helper()
	if err := v.ctl.ApplyGenUISnapshot(snapshot); err != nil {
		v.t.Fatalf("ApplyGenUISnapshot: %v", err)
	}
	v.model.Changed()
	v.tt.Frame()
}

// genuiProps marshals node props of one primitive of the mobile subset.
func genuiProps(t *testing.T, props any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(props)
	if err != nil {
		t.Fatalf("marshal node props: %v", err)
	}
	return raw
}

// genuiApprovalNode returns a pending approval node of the subset.
func genuiApprovalNode(t *testing.T, nodeID, approvalID, title string, risk protocol.ApprovalRisk) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:   nodeID,
		Type: protocol.UINodeApproval,
		Props: genuiProps(t, protocol.ApprovalProps{
			ApprovalID:      approvalID,
			Title:           title,
			Summary:         "The lead wants to start the rollout.",
			Risk:            risk,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: "act_" + approvalID + "_approve",
			RejectActionID:  "act_" + approvalID + "_reject",
		}),
	}
}

// genuiApprovalActions returns the two resolved actions of an approval node.
func genuiApprovalActions(approvalID string) []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{
		{ActionID: "act_" + approvalID + "_approve", Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
		{ActionID: "act_" + approvalID + "_reject", Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
	}
}

// genuiDecisionCardArtifact returns a valid artifact that waits for one human
// decision.
func genuiDecisionCardArtifact(t *testing.T, id, title string, risk protocol.ApprovalRisk) protocol.UIArtifact {
	t.Helper()
	approvalID := "appr_" + id
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   "prj_mobile",
		SessionID:   "sess_mobile",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:   id + "_root",
			Type: protocol.UINodeStack,
			Props: genuiProps(t, genui.StackProps{
				Direction: genui.StackColumn,
				Gap:       8,
			}),
			Children: []protocol.DeclarativeUINode{
				genuiApprovalNode(t, id+"_approval", approvalID, title, risk),
			},
		},
		ResolvedActions: genuiApprovalActions(approvalID),
		CreatedAt:       testTime,
		UpdatedAt:       testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// genuiSubsetArtifact returns a valid artifact that uses every primitive of the
// mobile subset: stack, list, table, badge, button, form, callout, metric,
// progress, approval and codeView.
func genuiSubsetArtifact(t *testing.T, id, title string) protocol.UIArtifact {
	t.Helper()
	approvalID := "appr_" + id
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   "prj_mobile",
		SessionID:   "sess_mobile",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:   id + "_root",
			Type: protocol.UINodeStack,
			Props: genuiProps(t, genui.StackProps{
				Direction: genui.StackColumn,
				Gap:       8,
			}),
			Children: []protocol.DeclarativeUINode{
				{
					ID:   id + "_list",
					Type: protocol.UINodeList,
					Props: genuiProps(t, genui.ListProps{
						Gap: 4,
					}),
					Children: []protocol.DeclarativeUINode{
						{
							ID:    id + "_badge",
							Type:  protocol.UINodeBadge,
							Text:  "3 running",
							Props: genuiProps(t, genui.BadgeProps{Tone: protocol.UIToneInfo}),
						},
						{
							ID:       id + "_open",
							Type:     protocol.UINodeButton,
							Text:     "Open plan",
							ActionID: "act_" + id + "_open",
							Props:    genuiProps(t, genui.ButtonProps{Variant: genui.ButtonPrimary, Enabled: true}),
						},
					},
				},
				{
					ID:   id + "_table",
					Type: protocol.UINodeTable,
					Props: genuiProps(t, genui.TableProps{
						Columns: []genui.TableColumn{
							{Key: "work", Title: "Work"},
							{Key: "state", Title: "State"},
						},
						Rows: []genui.TableRow{
							{Cells: map[string]string{"work": "Companion API", "state": "review"}},
						},
					}),
				},
				{
					ID:   id + "_callout",
					Type: protocol.UINodeCallout,
					Text: "Rollout waits for review.",
					Props: genuiProps(t, protocol.CalloutProps{
						Tone:  protocol.UIToneWarning,
						Title: "Heads up",
					}),
				},
				{
					ID:   id + "_metric",
					Type: protocol.UINodeMetric,
					Props: genuiProps(t, protocol.MetricProps{
						Label: "Open works",
						Value: "4",
						Unit:  "works",
						Delta: "+2",
						Trend: protocol.UIMetricTrendUp,
						Tone:  protocol.UIToneInfo,
					}),
				},
				{
					ID:   id + "_progress",
					Type: protocol.UINodeProgress,
					Props: genuiProps(t, protocol.ProgressProps{
						Label:   "Rollout",
						Percent: 60,
						Tone:    protocol.UIToneAccent,
					}),
				},
				{
					ID:       id + "_form",
					Type:     protocol.UINodeForm,
					ActionID: "act_" + id + "_submit",
					Props: genuiProps(t, genui.FormProps{
						SubmitLabel: "Send",
						Fields: []genui.Field{
							{Name: "note", Label: "Note", Kind: genui.FieldText, Placeholder: "Why"},
							{Name: "confirm", Label: "Confirm", Kind: genui.FieldCheckbox},
							{
								Name: "strategy", Label: "Strategy", Kind: genui.FieldSelect,
								Options: []genui.FieldOption{
									{Value: "fast", Label: "Fast"},
									{Value: "safe", Label: "Safe"},
								},
							},
						},
					}),
				},
				genuiApprovalNode(t, id+"_approval", approvalID, title, protocol.ApprovalRiskHigh),
				{
					ID:   id + "_code",
					Type: protocol.UINodeCodeView,
					Text: "func main() {}",
				},
			},
		},
		ResolvedActions: append([]protocol.UIResolvedAction{
			{ActionID: "act_" + id + "_open", Label: "Open plan", Target: protocol.UIActionTargetUINavigate},
			{ActionID: "act_" + id + "_submit", Label: "Send", Target: protocol.UIActionTargetAgentReply},
		}, genuiApprovalActions(approvalID)...),
		CreatedAt: testTime,
		UpdatedAt: testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// TestDecisionCardsAggregateOnBotsAndAgent checks that both screens open on
// the one to three agent generated cards that need a person, the most urgent
// first, and never more than three of them.
func TestDecisionCardsAggregateOnBotsAndAgent(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	high := genuiDecisionCardArtifact(t, "art_high", "High risk rollout", protocol.ApprovalRiskHigh)
	medium := genuiDecisionCardArtifact(t, "art_medium", "Medium risk cleanup", protocol.ApprovalRiskMedium)
	low := genuiDecisionCardArtifact(t, "art_low", "Low risk tidy", protocol.ApprovalRiskLow)
	dropped := genuiDecisionCardArtifact(t, "art_drop", "Low risk drop", protocol.ApprovalRiskLow)
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   3,
		Artifacts: []protocol.UIArtifact{high, medium, low, dropped},
	})

	// The companion opens on the Bots tab, which aggregates the same cards.
	v.wantText(GenUIDecisionsHeading)
	v.wantText("High risk rollout")
	v.wantText("Medium risk cleanup")
	v.wantText("Low risk tidy")
	v.wantNoText("Low risk drop")

	v.selectTab(app.TabAgent)
	v.wantText(GenUIDecisionsHeading)
	v.wantText("High risk rollout")
	v.wantText("High risk")
	v.wantText("Waiting for you")
	v.wantText(AgentEmptyTitle)
	v.wantNoText("Low risk drop")
}

// TestGenUIRendersTheMobilePrimitiveSubset checks that the phone renders every
// primitive of the subset the protocol validates, the code view included, and
// that nothing of the subset degrades to the placeholder of a node the phone
// does not render.
func TestGenUIRendersTheMobilePrimitiveSubset(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	artifact := genuiSubsetArtifact(t, "art_all", "Rollout approval")
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{artifact},
	})

	// stack and list lay their children out; the leaves carry the texts.
	v.wantText("3 running")
	v.wantText("Open plan")
	// table
	v.wantText("Work")
	v.wantText("State")
	v.wantText("Companion API")
	v.wantText("review")
	// callout
	v.wantText("Heads up")
	v.wantText("Rollout waits for review.")
	// metric
	v.wantText("Open works")
	v.wantText("4")
	v.wantText("works")
	v.wantText("Rising +2")
	// progress
	v.wantText("Rollout")
	v.wantText("60%")
	// form: a text field carries its placeholder, a checkbox and the select
	// options carry their labels
	v.wantText("GenUI input note art_all_form art_all")
	v.wantText("Confirm")
	v.wantText("Strategy")
	v.wantText("Fast")
	v.wantText("Safe")
	v.wantText("Send")
	// approval
	v.wantText("High risk")
	v.wantText("Waiting for you")
	v.wantText("The lead wants to start the rollout.")
	// codeView draws the snippet the node carries in the monospace face
	v.wantText("func main() {}")
	// nothing of the subset degrades to a placeholder
	genuiWantNoDegradedNotice(t, v)
}

// TestGenUIApprovalHoldsTheOptimisticLock checks that a tap takes the lock
// before the request leaves the phone: the card says it is sending, and the
// action is dispatched exactly once.
func TestGenUIApprovalHoldsTheOptimisticLock(t *testing.T) {
	sender := &fakeGenUISender{}
	v := newGenUIView(t, sender)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.wantText("Sending your decision...")
	v.wantText("Sending approved")
	if sent := sender.sent(); len(sent) != 0 {
		t.Fatalf("dispatched %d actions before the async work ran", len(sent))
	}

	v.flush()
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("dispatched %d actions, want exactly 1", len(sent))
	}
	got := sent[0]
	if got.Target != protocol.UIActionTargetApprovalDecision || got.ActionID != "act_appr_art_one_approve" {
		t.Fatalf("action = %+v, want the approve action of the card", got)
	}
	if got.Values["approvalId"] != "appr_art_one" || got.Values["decision"] != "approved" {
		t.Fatalf("action values = %+v, want the approved decision", got.Values)
	}
	if got.ArtifactVersion != artifact.Revision {
		t.Fatalf("action artifact version = %d, want %d", got.ArtifactVersion, artifact.Revision)
	}
	// The lock is released once the broker acknowledged the action, so the card
	// is decidable again while the artifact revision catches up.
	v.wantNoText("Sending your decision...")
	v.wantText("GenUI approve appr_art_one art_one")
}

// TestGenUIApprovalRefusalRollsBackTheLock checks the path the broker takes
// today: the remote endpoint refuses genui.dispatchAction, so the card rolls
// its optimistic lock back and says the device is not authorised.
func TestGenUIApprovalRefusalRollsBackTheLock(t *testing.T) {
	sender := &fakeGenUISender{}
	sender.fail(fmt.Errorf("%w: the broker refused the method", genui.ErrNotAuthorised))
	v := newGenUIView(t, sender)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	v.wantText(GenUINotAuthorisedNotice)
	v.wantNoText("Sending your decision...")

	// The lock was rolled back, so the operator can try again.
	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	sent := sender.sent()
	if len(sent) != 2 {
		t.Fatalf("dispatched %d actions, want a retry after the refusal", len(sent))
	}
	if sent[0].RequestID == sent[1].RequestID {
		t.Fatalf("retry reused request id %q after a refusal", sent[0].RequestID)
	}
}

// TestGenUIResendsTheSameRequestAfterARetryableFailure checks the idempotency
// key of the action: a dispatch that never reached the broker is resent under
// the request id it was prepared with, so honeycombd applies it at most once.
func TestGenUIResendsTheSameRequestAfterARetryableFailure(t *testing.T) {
	sender := &fakeGenUISender{}
	sender.fail(fmt.Errorf("%w: connection reset by peer", genui.ErrRetryable))
	v := newGenUIView(t, sender)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	v.wantText("Could not send the action. Tap again to retry.")

	sender.fail(nil)
	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	sent := sender.sent()
	if len(sent) != 2 {
		t.Fatalf("dispatched %d actions, want the resend", len(sent))
	}
	if sent[0].RequestID != sent[1].RequestID {
		t.Fatalf("resend used request id %q, want the prepared %q", sent[1].RequestID, sent[0].RequestID)
	}
	v.wantNoText("Could not send the action. Tap again to retry.")
}

// TestGenUIFormSubmitSendsTheTypedValues checks that a form of the subset keeps
// the operator input in signals and submits it with the action.
func TestGenUIFormSubmitSendsTheTypedValues(t *testing.T) {
	sender := &fakeGenUISender{}
	v := newGenUIView(t, sender)
	artifact := genuiSubsetArtifact(t, "art_all", "Rollout approval")
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI option strategy safe art_all_form art_all")
	v.click("GenUI checkbox confirm art_all_form art_all")
	v.click("GenUI submit art_all_form art_all")
	v.flush()

	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("dispatched %d actions, want the form submit", len(sent))
	}
	got := sent[0]
	if got.ActionID != "act_art_all_submit" || got.NodeID != "art_all_form" {
		t.Fatalf("action = %+v, want the submit action of the form", got)
	}
	if got.Values["strategy"] != "safe" || got.Values["confirm"] != "true" {
		t.Fatalf("action values = %+v, want the typed values", got.Values)
	}
	if _, typed := got.Values["note"]; typed {
		t.Fatalf("action values = %+v, want the untouched field left out", got.Values)
	}
}

// TestGenUIButtonClickCarriesTheResolvedTarget checks that a button of the
// subset dispatches the action id the host resolved for it.
func TestGenUIButtonClickCarriesTheResolvedTarget(t *testing.T) {
	sender := &fakeGenUISender{}
	v := newGenUIView(t, sender)
	artifact := genuiSubsetArtifact(t, "art_all", "Rollout approval")
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI button art_all_open art_all")
	v.flush()
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("dispatched %d actions, want the button click", len(sent))
	}
	if sent[0].ActionID != "act_art_all_open" || sent[0].Target != protocol.UIActionTargetUINavigate {
		t.Fatalf("action = %+v, want the resolved navigate action", sent[0])
	}
}

// TestGenUIWithoutASenderReleasesTheLock checks that a phone without a paired
// transport says so instead of holding a lock nothing can release.
func TestGenUIWithoutASenderReleasesTheLock(t *testing.T) {
	v := newGenUIView(t, nil)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	v.wantText(GenUINotPairedNotice)
	v.wantNoText("Sending your decision...")
	v.wantText("GenUI approve appr_art_one art_one")
}

// TestDecisionCardsFollowASnapshotOfANewBoot checks that a resync after a broker
// boot change replaces the cards: the artifacts of the old boot are gone and
// the new ones are rendered.
func TestDecisionCardsFollowASnapshotOfANewBoot(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	old := genuiDecisionCardArtifact(t, "art_old", "Old boot approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 5, Artifacts: []protocol.UIArtifact{old}})
	v.wantText("Old boot approval")

	fresh := genuiDecisionCardArtifact(t, "art_new", "New boot approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-b", LastSeq: 1, Artifacts: []protocol.UIArtifact{fresh}})
	v.wantText("New boot approval")
	v.wantNoText("Old boot approval")
}

// TestGenUIActionFailureShowsAFixedNotice checks that an unclassified dispatch
// failure says what happened in a line meant for the operator: the sentinels
// and error text of the packages stay out of the screen.
func TestGenUIActionFailureShowsAFixedNotice(t *testing.T) {
	sender := &fakeGenUISender{}
	sender.fail(errors.New("genui: unknown action request: mob_art_one"))
	v := newGenUIView(t, sender)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	v.wantText(GenUIActionFailedNotice)
	v.wantNoText("unknown action request")
	v.wantNoText("genui:")
	v.wantNoText("Sending your decision...")
}

// TestGenUIBrokerRefusalDoesNotAskForAnotherTap checks that a broker that
// refused the action itself says so and offers no resend: the same request id
// could only be refused again.
func TestGenUIBrokerRefusalDoesNotAskForAnotherTap(t *testing.T) {
	sender := &fakeGenUISender{}
	sender.fail(fmt.Errorf("%w: invalid params: approvalId is unknown", genui.ErrActionRejected))
	v := newGenUIView(t, sender)
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	v.wantText(GenUIActionRejectedNotice)
	v.wantNoText("Tap again to resend it.")

	// The operator may still raise a fresh action, but the refused request id
	// is not resent under the same key.
	v.click("GenUI approve appr_art_one art_one")
	v.flush()
	sent := sender.sent()
	if len(sent) != 2 {
		t.Fatalf("dispatched %d actions, want the fresh action of the second tap", len(sent))
	}
	if sent[0].RequestID == sent[1].RequestID {
		t.Fatalf("a refused request was resent under request id %q", sent[0].RequestID)
	}
}

// TestGenUIActionNoticesFollowTheAckStatus checks that every answer of the GenUI
// runtime reaches the operator as a line the screen can act on: a delivered
// action needs no line, a queued one says the broker will deliver it, a card
// another participant resolved says so, and a refusal names the reason of the
// host.
func TestGenUIActionNoticesFollowTheAckStatus(t *testing.T) {
	cases := []struct {
		name    string
		status  protocol.UIActionAckStatus
		message string
		want    string
	}{
		{name: "delivered", status: protocol.UIActionAckDelivered, want: ""},
		{name: "queued", status: protocol.UIActionAckQueued, want: GenUIActionQueuedNotice},
		{name: "already resolved", status: protocol.UIActionAckAlreadyResolved, want: GenUIActionAlreadyResolvedNotice},
		{
			name:    "denied",
			status:  protocol.UIActionAckDenied,
			message: "approval appr_art_one is no longer pending",
			want:    "The host refused the action: approval appr_art_one is no longer pending",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeGenUISender{ack: protocol.UIActionAck{Status: tc.status, Message: tc.message}}
			v := newGenUIView(t, sender)
			artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
			v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

			v.click("GenUI approve appr_art_one art_one")
			v.flush()

			if got := v.model.notice.Peek(); got != tc.want {
				t.Fatalf("notice after the %s ack = %q, want %q", tc.name, got, tc.want)
			}
			if tc.want != "" {
				v.wantText(tc.want)
			}
			// The acknowledgement settled the action, so the card is unlocked.
			v.wantNoText("Sending your decision...")
		})
	}
}

// genuiWantNoDegradedNotice fails when any line of the screen carries the
// placeholder of a node the phone does not render.
func genuiWantNoDegradedNotice(t *testing.T, v *genuiView) {
	t.Helper()
	for _, text := range v.tt.Texts() {
		if strings.Contains(text, GenUIDegradedNotice) {
			t.Fatalf("the screen carries the placeholder of a node it does not render: %q", text)
		}
	}
}

// genuiCoverageBadge returns a badge node, the cheapest leaf that carries a line
// of text the screen has to show.
func genuiCoverageBadge(t *testing.T, id, text string) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:    id,
		Type:  protocol.UINodeBadge,
		Text:  text,
		Props: genuiProps(t, genui.BadgeProps{Tone: protocol.UIToneInfo}),
	}
}

// genuiCoverageArtifact returns a valid artifact whose root stack carries the
// node under test beside the pending approval that puts the artifact on the
// screen as a decision card.
func genuiCoverageArtifact(t *testing.T, id, title string, node protocol.DeclarativeUINode) protocol.UIArtifact {
	t.Helper()
	approvalID := "appr_" + id
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   "prj_mobile",
		SessionID:   "sess_mobile",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:   id + "_root",
			Type: protocol.UINodeStack,
			Props: genuiProps(t, genui.StackProps{
				Direction: genui.StackColumn,
				Gap:       8,
			}),
			Children: []protocol.DeclarativeUINode{
				node,
				genuiApprovalNode(t, id+"_approval", approvalID, title, protocol.ApprovalRiskHigh),
			},
		},
		ResolvedActions: genuiApprovalActions(approvalID),
		CreatedAt:       testTime,
		UpdatedAt:       testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// genuiSplitNode returns a horizontal split whose two panes carry a name each,
// so the layout of the pair can be read off the screen.
func genuiSplitNode(t *testing.T, id string) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:    id,
		Type:  protocol.UINodeSplit,
		Props: genuiProps(t, splitProps{Orientation: "horizontal", Ratio: 0.5, Gap: 8}),
		Children: []protocol.DeclarativeUINode{
			genuiCoverageBadge(t, id+"_left", "Left pane"),
			genuiCoverageBadge(t, id+"_right", "Right pane"),
		},
	}
}

// genuiTabsNode returns a two tab node whose panels carry a distinct line each,
// so the panel the phone shows can be read off the screen.
func genuiTabsNode(t *testing.T, id string) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:   id,
		Type: protocol.UINodeTabs,
		Props: genuiProps(t, protocol.TabsProps{
			ActiveIndex: 0,
			Labels:      []string{"Summary", "Diff"},
		}),
		Children: []protocol.DeclarativeUINode{
			genuiCoverageBadge(t, id+"_summary", "3 running"),
			genuiCoverageBadge(t, id+"_diff", "Two changes"),
		},
	}
}

// genuiDiffRevisions returns the two revisions of a twelve line file whose
// first line changed, so the diff is longer than the slice the phone draws
// while it is folded.
func genuiDiffRevisions() (oldText, newText string) {
	old := make([]string, 0, 12)
	updated := make([]string, 0, 12)
	for i := 1; i <= 12; i++ {
		line := fmt.Sprintf("line %02d", i)
		old = append(old, line)
		if i == 1 {
			line += " changed"
		}
		updated = append(updated, line)
	}
	return strings.Join(old, "\n"), strings.Join(updated, "\n")
}

// genuiDiffNode returns a diffView node of the twelve line file.
func genuiDiffNode(t *testing.T, id, path string) protocol.DeclarativeUINode {
	t.Helper()
	oldText, newText := genuiDiffRevisions()
	return protocol.DeclarativeUINode{
		ID:   id,
		Type: protocol.UINodeDiffView,
		Props: genuiProps(t, protocol.DiffViewProps{
			Path:    path,
			OldText: oldText,
			NewText: newText,
		}),
	}
}

// genuiCoverageNode returns one valid node of the given type together with the
// text the phone has to draw for it. Every type the protocol defines has an
// entry, so a node type the phone stops rendering fails the coverage test
// instead of quietly turning into a placeholder.
func genuiCoverageNode(t *testing.T, nodeType protocol.UINodeType, id string) (protocol.DeclarativeUINode, string) {
	t.Helper()
	switch nodeType {
	case protocol.UINodeStack:
		return protocol.DeclarativeUINode{
			ID:   id,
			Type: protocol.UINodeStack,
			Props: genuiProps(t, genui.StackProps{
				Direction: genui.StackColumn,
				Gap:       4,
			}),
			Children: []protocol.DeclarativeUINode{genuiCoverageBadge(t, id+"_badge", "3 running")},
		}, "3 running"
	case protocol.UINodeSplit:
		return genuiSplitNode(t, id), "Left pane"
	case protocol.UINodeList:
		return protocol.DeclarativeUINode{
			ID:       id,
			Type:     protocol.UINodeList,
			Props:    genuiProps(t, genui.ListProps{Gap: 4}),
			Children: []protocol.DeclarativeUINode{genuiCoverageBadge(t, id+"_badge", "3 running")},
		}, "3 running"
	case protocol.UINodeTable:
		return protocol.DeclarativeUINode{
			ID:   id,
			Type: protocol.UINodeTable,
			Props: genuiProps(t, genui.TableProps{
				Columns: []genui.TableColumn{
					{Key: "work", Title: "Work"},
					{Key: "state", Title: "State"},
				},
				Rows: []genui.TableRow{
					{Cells: map[string]string{"work": "Companion API", "state": "review"}},
				},
			}),
		}, "Companion API"
	case protocol.UINodeCodeView:
		return protocol.DeclarativeUINode{
			ID:    id,
			Type:  protocol.UINodeCodeView,
			Props: genuiProps(t, codeViewProps{Language: "go", Lines: []string{"func main() {}"}}),
		}, "func main() {}"
	case protocol.UINodeBadge:
		return genuiCoverageBadge(t, id, "3 running"), "3 running"
	case protocol.UINodeButton:
		return protocol.DeclarativeUINode{
			ID:       id,
			Type:     protocol.UINodeButton,
			Text:     "Open plan",
			ActionID: "act_" + id + "_open",
			Props:    genuiProps(t, genui.ButtonProps{Variant: genui.ButtonPrimary, Enabled: true}),
		}, "Open plan"
	case protocol.UINodeForm:
		return protocol.DeclarativeUINode{
			ID:       id,
			Type:     protocol.UINodeForm,
			Text:     "Rollout note",
			ActionID: "act_" + id + "_submit",
			Props: genuiProps(t, genui.FormProps{
				SubmitLabel: "Send",
				Fields: []genui.Field{
					{Name: "note", Label: "Note", Kind: genui.FieldText, Placeholder: "Why"},
				},
			}),
		}, "Rollout note"
	case protocol.UINodeHexCanvas:
		return protocol.DeclarativeUINode{
			ID:    id,
			Type:  protocol.UINodeHexCanvas,
			Props: genuiProps(t, map[string]int{"rows": 3}),
		}, ""
	case protocol.UINodeMarkdown:
		return protocol.DeclarativeUINode{
			ID:    id,
			Type:  protocol.UINodeMarkdown,
			Props: genuiProps(t, protocol.MarkdownProps{Content: "Rollout waits for review."}),
		}, "Rollout waits for review."
	case protocol.UINodeCallout:
		return protocol.DeclarativeUINode{
			ID:   id,
			Type: protocol.UINodeCallout,
			Text: "Rollout waits for review.",
			Props: genuiProps(t, protocol.CalloutProps{
				Tone:  protocol.UIToneWarning,
				Title: "Heads up",
			}),
		}, "Heads up"
	case protocol.UINodeMetric:
		return protocol.DeclarativeUINode{
			ID:   id,
			Type: protocol.UINodeMetric,
			Props: genuiProps(t, protocol.MetricProps{
				Label: "Open works",
				Value: "4",
				Unit:  "works",
				Delta: "+2",
				Trend: protocol.UIMetricTrendUp,
				Tone:  protocol.UIToneSuccess,
			}),
		}, "Open works"
	case protocol.UINodeProgress:
		return protocol.DeclarativeUINode{
			ID:   id,
			Type: protocol.UINodeProgress,
			Props: genuiProps(t, protocol.ProgressProps{
				Label:   "Rollout",
				Percent: 60,
			}),
		}, "Rollout"
	case protocol.UINodeDiffView:
		return genuiDiffNode(t, id, "apps/mobile/main.go"), "apps/mobile/main.go"
	case protocol.UINodeApproval:
		return genuiApprovalNode(t, id, "appr_"+id, "Release approval", protocol.ApprovalRiskHigh), "Waiting for you"
	case protocol.UINodeTabs:
		return genuiTabsNode(t, id), "Summary"
	}
	t.Fatalf("no fixture for node type %q", nodeType)
	return protocol.DeclarativeUINode{}, ""
}

// TestGenUICoversEveryNodeType walks every node type the protocol defines and
// checks that the phone draws it instead of the placeholder of a node it does
// not render. The plan hex map is the one degradation the phone registers on
// purpose: the map needs a WebView the phone does not carry.
func TestGenUICoversEveryNodeType(t *testing.T) {
	degraded := map[protocol.UINodeType]bool{protocol.UINodeHexCanvas: true}
	for nodeType := range degraded {
		if !nodeType.IsValid() {
			t.Fatalf("registered degradation %q is not a node type of the protocol", nodeType)
		}
	}
	types := protocol.UINodeTypeValues()
	if len(types) == 0 {
		t.Fatal("the protocol defines no node type")
	}
	for _, nodeType := range types {
		t.Run(string(nodeType), func(t *testing.T) {
			v := newGenUIView(t, &fakeGenUISender{})
			node, want := genuiCoverageNode(t, nodeType, "n_"+string(nodeType))
			artifact := genuiCoverageArtifact(t, "art_"+string(nodeType), "Rollout approval", node)
			v.snapshot(protocol.GenUISnapshot{
				BootID:    "boot-a",
				LastSeq:   1,
				Artifacts: []protocol.UIArtifact{artifact},
			})

			if degraded[nodeType] {
				v.wantText(GenUIDegradedNotice + " (" + string(nodeType) + ")")
				return
			}
			genuiWantNoDegradedNotice(t, v)
			v.wantText(want)
		})
	}
}

// TestGenUIDiffViewFoldsAndUnfolds checks that a change longer than the folded
// slice reads its path and its counts before the lines, that the phone draws
// only the head of the change until the operator asks for the rest, and that
// one tap opens and folds it again.
func TestGenUIDiffViewFoldsAndUnfolds(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	artifact := genuiCoverageArtifact(t, "art_diff", "Rollout approval", genuiDiffNode(t, "n_diff", "apps/mobile/main.go"))
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	// What changed and by how much reads before the change itself.
	v.wantText("apps/mobile/main.go")
	v.wantText("+1")
	v.wantText("-1")
	// The folded diff keeps the head of the file in reach of the decision.
	v.wantText("-line 01")
	v.wantText("+line 01 changed")
	v.wantText("line 09")
	v.wantNoText("line 10")
	v.wantText(GenUIDiffUnfoldLabel)
	v.wantNoText(GenUIDiffFoldLabel)

	// One tap opens the whole diff.
	v.click("GenUI diff toggle n_diff art_diff")
	v.wantText("line 12")
	v.wantText(GenUIDiffFoldLabel)
	v.wantNoText(GenUIDiffUnfoldLabel)

	// A second tap folds it again.
	v.click("GenUI diff toggle n_diff art_diff")
	v.wantNoText("line 10")
	v.wantText(GenUIDiffUnfoldLabel)
}

// TestGenUICodeViewDrawsLiteralLinesAndCapsTheRest checks that a code view keeps
// its lines literal under the language it is written in, and that a snippet
// past the cap names the lines it left out instead of pushing the decision
// controls off the screen.
func TestGenUICodeViewDrawsLiteralLinesAndCapsTheRest(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	snippet := []string{"func main() {", "  return nil", "}"}
	node := protocol.DeclarativeUINode{
		ID:    "n_code",
		Type:  protocol.UINodeCodeView,
		Props: genuiProps(t, codeViewProps{Language: "go", Lines: snippet}),
	}
	artifact := genuiCoverageArtifact(t, "art_code", "Rollout approval", node)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})
	v.wantText("go")
	v.wantText(strings.Join(snippet, "\n"))
	genuiWantNoDegradedNotice(t, v)

	// A snippet past the cap keeps the head of the file and names the rest.
	long := newGenUIView(t, &fakeGenUISender{})
	lines := make([]string, 0, GenUICodeViewMaxLines+6)
	for i := 1; i <= GenUICodeViewMaxLines+6; i++ {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	longNode := protocol.DeclarativeUINode{
		ID:    "n_long",
		Type:  protocol.UINodeCodeView,
		Props: genuiProps(t, codeViewProps{Language: "go", Lines: lines}),
	}
	longArtifact := genuiCoverageArtifact(t, "art_long", "Rollout approval", longNode)
	long.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{longArtifact}})
	long.wantText(strings.Join(lines[:GenUICodeViewMaxLines], "\n"))
	long.wantNoText(strings.Join(lines, "\n"))
	long.wantText(genuiMoreLinesNotice(6))
}

// TestGenUIMarkdownDrawsParagraphsAndFencedCode checks that a markdown document
// keeps the air between its paragraphs, draws every fenced block in the
// monospace face under its language, and leaves inline markup literal because
// the phone has no WebView to lay it out.
func TestGenUIMarkdownDrawsParagraphsAndFencedCode(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	content := strings.Join([]string{
		"Rollout waits for review.",
		"",
		"The lead signed off **twice**.",
		"",
		"```go",
		"func main() {}",
		"```",
	}, "\n")
	node := protocol.DeclarativeUINode{
		ID:    "n_md",
		Type:  protocol.UINodeMarkdown,
		Props: genuiProps(t, protocol.MarkdownProps{Content: content}),
	}
	artifact := genuiCoverageArtifact(t, "art_md", "Rollout approval", node)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	// The paragraphs of the prose are separate lines, not one block.
	v.wantText("Rollout waits for review.")
	v.wantText("The lead signed off **twice**.")
	// The fenced block keeps its language and its literal body.
	v.wantText("go")
	v.wantText("func main() {}")
	genuiWantNoDegradedNotice(t, v)
}

// TestGenUITabsSwitchPanelsOnTap checks that the index the broker published
// seeds the tab the phone shows, that a tap on another label switches the panel
// on the phone, and that a tab tap decides nothing and dispatches no action.
func TestGenUITabsSwitchPanelsOnTap(t *testing.T) {
	sender := &fakeGenUISender{}
	v := newGenUIView(t, sender)
	artifact := genuiCoverageArtifact(t, "art_tabs", "Rollout approval", genuiTabsNode(t, "n_tabs"))
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	// Every label is on screen, and only the panel of the published index is.
	v.wantText("Summary")
	v.wantText("Diff")
	v.wantText("3 running")
	v.wantNoText("Two changes")

	// A tap on another label switches the panel on the phone.
	v.click("GenUI tab n_tabs Diff")
	v.wantText("Two changes")
	v.wantNoText("3 running")
	if sent := sender.sent(); len(sent) != 0 {
		t.Fatalf("a tab tap dispatched %d actions, want none", len(sent))
	}
}

// TestGenUISplitStacksOnPhoneAndKeepsItsRowOnTablet checks that a horizontal
// split stacks its panes on a phone, which is narrower than the pair, and keeps
// the row on a tablet stage, where the two panes stand side by side.
func TestGenUISplitStacksOnPhoneAndKeepsItsRowOnTablet(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	artifact := genuiCoverageArtifact(t, "art_split", "Rollout approval", genuiSplitNode(t, "n_split"))
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	find := func(name string) ui.Rect {
		t.Helper()
		rect, ok := v.tt.Find(name)
		if !ok {
			t.Fatalf("%q is missing; texts %q", name, v.tt.Texts())
		}
		return rect
	}
	left, right := find("Left pane"), find("Right pane")
	if right.Y < left.Y+left.H {
		t.Fatalf("phone split panes %v and %v are not stacked", left, right)
	}

	v.tt.Resize(1024, 768)
	v.tt.Frame()
	left, right = find("Left pane"), find("Right pane")
	if right.X < left.X+left.W {
		t.Fatalf("tablet split panes %v and %v are not side by side", left, right)
	}
	if diff := right.Y - left.Y; diff > 1 || diff < -1 {
		t.Fatalf("tablet split panes %v and %v do not share a row", left, right)
	}
}
