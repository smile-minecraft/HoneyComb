package mobileui

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiSourceLine is the source line of the decision fixtures, read from the
// artifact they carry.
const genuiSourceLine = "From honeycombd · lead · prj_mobile · sess_mobile"

// genuiControlArtifact returns a valid decision artifact that carries the three
// controls the card has to keep apart: an ordinary navigation button, a form
// and the approval that decides the card.
func genuiControlArtifact(t *testing.T, id, title, heading string) protocol.UIArtifact {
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
					ID:       id + "_open",
					Type:     protocol.UINodeButton,
					Text:     "Open plan",
					ActionID: "act_" + id + "_open",
					Props:    genuiProps(t, genui.ButtonProps{Variant: genui.ButtonPrimary, Enabled: true}),
				},
				{
					ID:       id + "_form",
					Type:     protocol.UINodeForm,
					Text:     heading,
					ActionID: "act_" + id + "_submit",
					Props: genuiProps(t, genui.FormProps{
						SubmitLabel: "Send",
						Fields: []genui.Field{
							{Name: "note", Label: "Note", Kind: genui.FieldText, Placeholder: "Why"},
						},
					}),
				},
				genuiApprovalNode(t, id+"_approval", approvalID, title, protocol.ApprovalRiskHigh),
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

// buttonBounds returns the bounds of one accessible control.
func buttonBounds(t *testing.T, v *genuiView, label string) ui.Rect {
	t.Helper()
	node, ok := v.tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("no control %q; texts %q", label, v.tt.Texts())
	}
	return node.Bounds
}

// topStripCarries reports whether the padding strip along the top edge of one
// control carries a colour. That strip is where a fill shows and where the ink
// of a label never reaches.
func topStripCarries(t *testing.T, v *genuiView, r ui.Rect, want s.Color) bool {
	t.Helper()
	img := v.tt.Image()
	if img == nil {
		t.Fatal("tester rendered no image")
	}
	scale := float64(img.Bounds().Dx()) / phoneWidth
	bounds := img.Bounds()
	near := func(a, b uint8) bool { return math.Abs(float64(a)-float64(b)) <= 3 }
	for y := r.Y + 2; y < r.Y+6; y += 2 {
		for x := r.X + 4; x < r.X+r.W-4; x += 2 {
			px := int(math.Round(float64(x) * scale))
			py := int(math.Round(float64(y) * scale))
			if px < bounds.Min.X || px >= bounds.Max.X || py < bounds.Min.Y || py >= bounds.Max.Y {
				t.Fatalf("control %v falls outside the rendered frame %v", r, bounds)
			}
			got := img.RGBAAt(px, py)
			if near(got.R, want.R) && near(got.G, want.G) && near(got.B, want.B) {
				return true
			}
		}
	}
	return false
}

// TestDecisionCardSourceReadsBeforeTheDecision checks that a decision card names
// where it came from, from the artifact the broker sent, and that the source and
// the risk both stand above the control that decides the card.
func TestDecisionCardSourceReadsBeforeTheDecision(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}})

	v.wantText(genuiSourceLine)
	approve := buttonBounds(t, v, "GenUI approve appr_art_one art_one")
	source, ok := v.tt.Find(genuiSourceLine)
	if !ok {
		t.Fatalf("source line %q has no bounds; texts %q", genuiSourceLine, v.tt.Texts())
	}
	if source.Y+source.H > approve.Y {
		t.Fatalf("source %v sits below the approve control %v", source, approve)
	}
	risk, ok := v.tt.Find("High risk")
	if !ok {
		t.Fatalf("risk chip has no bounds; texts %q", v.tt.Texts())
	}
	if risk.Y+risk.H > approve.Y {
		t.Fatalf("risk %v sits below the approve control %v", risk, approve)
	}
}

// TestDecisionSourceLabelOmitsWhatTheBrokerLeftOut checks that the source line
// is read from the artifact alone: a part the broker left out is dropped
// instead of guessed.
func TestDecisionSourceLabelOmitsWhatTheBrokerLeftOut(t *testing.T) {
	cases := []struct {
		name     string
		artifact protocol.UIArtifact
		want     string
	}{
		{
			name: "every part",
			artifact: protocol.UIArtifact{
				OwnerActor: "honeycombd",
				OwnerTier:  protocol.TierLead,
				ProjectID:  "prj_mobile",
				SessionID:  "sess_mobile",
			},
			want: "From honeycombd · lead · prj_mobile · sess_mobile",
		},
		{
			name:     "no owner",
			artifact: protocol.UIArtifact{ProjectID: "prj_mobile", SessionID: "sess_mobile"},
			want:     "prj_mobile · sess_mobile",
		},
		{
			name:     "owner only",
			artifact: protocol.UIArtifact{OwnerActor: "honeycombd"},
			want:     "From honeycombd",
		},
		{
			name: "blank parts are not a source",
			artifact: protocol.UIArtifact{
				OwnerActor: "   ",
				OwnerTier:  protocol.TierLead,
				ProjectID:  "prj_mobile",
			},
			want: "lead · prj_mobile",
		},
		{name: "nothing known", artifact: protocol.UIArtifact{}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decisionSourceLabel(tc.artifact); got != tc.want {
				t.Fatalf("decisionSourceLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestGenUIFormIsItsOwnPartition checks that the form of a card is drawn as a
// partition of its own, headed by the title the broker sent, and that a form
// whose broker sent no title invents none.
func TestGenUIFormIsItsOwnPartition(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_pair", "Release approval", "Rollout note")},
	})
	v.wantText(genuiSourceLine)
	v.wantText("Rollout note")

	submit := buttonBounds(t, v, "GenUI submit art_pair_form art_pair")
	heading, ok := v.tt.Find("Rollout note")
	if !ok {
		t.Fatalf("form heading has no bounds; texts %q", v.tt.Texts())
	}
	if heading.Y+heading.H > submit.Y {
		t.Fatalf("form heading %v sits below the submit control %v", heading, submit)
	}

	// A form the broker sent without a title shows no invented one.
	bare := newGenUIView(t, &fakeGenUISender{})
	bare.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_bare", "Release approval", "")},
	})
	bare.wantText("Send")
	if _, ok := bare.tt.Find("Rollout note"); ok {
		t.Fatal("a form the broker sent without a title shows an invented heading")
	}
}

// TestGenUIFormsAndNavigationStayOffTheApprovalFill checks the weight of the
// accent: the solid honey fill belongs to the decision of the card, while the
// navigation button wears it as edge and ink and the form submit stays quiet.
func TestGenUIFormsAndNavigationStayOffTheApprovalFill(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_pair", "Release approval", "Rollout note")},
	})
	honey := v.model.Palette().Color(app.TokenAccentHoney)

	approve := buttonBounds(t, v, "GenUI approve appr_art_pair art_pair")
	if !topStripCarries(t, v, approve, honey) {
		t.Fatalf("approval approve %v lost its honey fill", approve)
	}
	submit := buttonBounds(t, v, "GenUI submit art_pair_form art_pair")
	if topStripCarries(t, v, submit, honey) {
		t.Fatalf("form submit %v wears the honey fill of the approval", submit)
	}
	open := buttonBounds(t, v, "GenUI button art_pair_open art_pair")
	if topStripCarries(t, v, open, honey) {
		t.Fatalf("navigation button %v wears the honey fill of the decision", open)
	}
}

// TestGenUIPendingHintStaysWithItsControl checks that a tap in flight is named
// next to the control that took it, without waiting for the notice banner, and
// that the hint leaves once the broker answered.
func TestGenUIPendingHintStaysWithItsControl(t *testing.T) {
	sender := &fakeGenUISender{}
	v := newGenUIView(t, sender)
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_pair", "Release approval", "Rollout note")},
	})

	v.click("GenUI submit art_pair_form art_pair")
	if got := v.model.notice.Peek(); got != "" {
		t.Fatalf("notice = %q, want the hint beside the control", got)
	}
	v.wantText(GenUIFormSendingNotice)
	submit := buttonBounds(t, v, "GenUI submit art_pair_form art_pair")
	hint, ok := v.tt.Find(GenUIFormSendingNotice)
	if !ok {
		t.Fatalf("form hint has no bounds; texts %q", v.tt.Texts())
	}
	if hint.Y < submit.Y+submit.H-.5 {
		t.Fatalf("form hint %v is not beneath the locked control %v", hint, submit)
	}

	v.flush()
	v.wantNoText(GenUIFormSendingNotice)
	if got := len(sender.sent()); got != 1 {
		t.Fatalf("dispatched %d actions, want the single submit", got)
	}
}

// TestGenUIATapInFlightIsNotSentTwice checks that a second tap on the form
// submit, or on a navigation button, while the first action is still in flight
// raises no second request.
func TestGenUIATapInFlightIsNotSentTwice(t *testing.T) {
	cases := []struct {
		name  string
		label string
	}{
		{name: "form submit", label: "GenUI submit art_pair_form art_pair"},
		{name: "navigation button", label: "GenUI button art_pair_open art_pair"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeGenUISender{}
			v := newGenUIView(t, sender)
			v.snapshot(protocol.GenUISnapshot{
				BootID:    "boot-a",
				LastSeq:   1,
				Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_pair", "Release approval", "Rollout note")},
			})
			control := buttonBounds(t, v, tc.label)
			point := ui.Point{X: control.X + control.W/2, Y: control.Y + control.H/2}
			v.tt.ClickAt(point)
			v.tt.ClickAt(point)
			v.flush()
			if got := len(sender.sent()); got != 1 {
				t.Fatalf("dispatched %d actions, want the single tap", got)
			}
			v.wantNoText(GenUIActionSendingNotice)
			v.wantNoText(GenUIFormSendingNotice)
		})
	}
}

// TestGenUIReadsOnANarrowPhone checks that the source line and the controls of a
// decision card stay inside the card and readable on a narrow phone: every
// control keeps the 44 unit touch target and the two decision controls stay
// side by side.
func TestGenUIReadsOnANarrowPhone(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	v.tt.Resize(320, 640)
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiControlArtifact(t, "art_pair", "Release approval", "Rollout note")},
	})
	card, ok := v.tt.Find("Decision card Release approval")
	if !ok {
		t.Fatalf("decision card has no bounds; texts %q", v.tt.Texts())
	}
	source, ok := v.tt.Find(genuiSourceLine)
	if !ok {
		t.Fatalf("source line has no bounds; texts %q", v.tt.Texts())
	}
	if source.X < card.X-.5 || source.X+source.W > card.X+card.W+.5 {
		t.Fatalf("source line %v spills out of the card %v", source, card)
	}
	for _, label := range []string{
		"GenUI button art_pair_open art_pair",
		"GenUI submit art_pair_form art_pair",
		"GenUI reject appr_art_pair art_pair",
		"GenUI approve appr_art_pair art_pair",
	} {
		r := buttonBounds(t, v, label)
		if r.W < 44 || r.H < 44 {
			t.Fatalf("control %q is %v, under the 44 unit touch target", label, r)
		}
		if r.X < card.X-.5 || r.X+r.W > card.X+card.W+.5 {
			t.Fatalf("control %q %v spills out of the card %v", label, r, card)
		}
	}
	reject := buttonBounds(t, v, "GenUI reject appr_art_pair art_pair")
	approve := buttonBounds(t, v, "GenUI approve appr_art_pair art_pair")
	if reject.Y != approve.Y {
		t.Fatalf("decision controls are no longer side by side: %v %v", reject, approve)
	}
}

// TestGenUIFormFieldNameReadsAsWords checks that a form field the broker sent
// without a label is named by the words of its identifier, so the operator
// never reads the identifier itself, while the control keeps the accessible
// label that identifies it.
func TestGenUIFormFieldNameReadsAsWords(t *testing.T) {
	artifact := genuiControlArtifact(t, "art_names", "Release approval", "Rollout note")
	artifact.Tree.Children[1].Props = genuiProps(t, genui.FormProps{
		SubmitLabel: "Send",
		Fields: []genui.Field{
			{Name: "deploy_target", Kind: genui.FieldText, Placeholder: "Where"},
		},
	})
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact art_names is not valid: %v", err)
	}
	v := newGenUIView(t, &fakeGenUISender{})
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{artifact},
	})

	v.wantText("Deploy target")
	if v.tt.HasExactText("deploy_target") {
		t.Fatalf("the field identifier is shown as its own label; texts %q", v.tt.Texts())
	}
	v.wantText("GenUI input deploy_target art_names_form art_names")
}

// TestUnknownApprovalStatusReadsAsWords checks that a status this build does not
// know reads as words instead of the token the broker sent, and that an absent
// status invents no chip.
func TestUnknownApprovalStatusReadsAsWords(t *testing.T) {
	if got := approvalStatusLabel(protocol.ApprovalStatus("escalated"), "", false); got != "Status unknown" {
		t.Fatalf("approvalStatusLabel(escalated) = %q, want a wording the operator reads", got)
	}
	if got := approvalStatusLabel("", "", false); got != "" {
		t.Fatalf("approvalStatusLabel(absent) = %q, want no label", got)
	}
	if got := approvalStatusLabel(protocol.ApprovalStatusPending, "", false); got != "Waiting for you" {
		t.Fatalf("approvalStatusLabel(pending) = %q, want the pending wording", got)
	}
}

// TestDecisionCardShowsNoRevisionCounter checks that the card keeps the line
// that says where it came from and drops the revision counter of the protocol,
// which restarts with the broker and reads as nothing the operator can act on.
func TestDecisionCardShowsNoRevisionCounter(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	artifact := genuiDecisionCardArtifact(t, "art_one", "Release approval", protocol.ApprovalRiskHigh)
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-a",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{artifact},
	})

	v.wantText(genuiSourceLine)
	v.wantNoText("revision")
}

func TestUnknownRiskStaysNeutral(t *testing.T) {
	var m Model
	for _, risk := range []protocol.ApprovalRisk{"", "unrated"} {
		if m.riskToken(risk) != app.TokenTextMuted || approvalRiskLabel(risk) != "Risk unknown" {
			t.Fatalf("unknown risk %q was given a rating", risk)
		}
	}
	if m.riskToken(protocol.ApprovalRiskLow) != app.TokenStatusSuccess {
		t.Fatal("low risk lost its signal")
	}
}
