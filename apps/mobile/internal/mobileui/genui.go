package mobileui

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// GenUISender carries one prepared GenUI action to the broker. The companion
// session serves it over the validated gateway route of the paired endpoint.
type GenUISender interface {
	DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error)
}

// Texts and bounds of the GenUI views.
const (
	// GenUIActionTimeout bounds one action round trip.
	GenUIActionTimeout = 15 * time.Second
	// GenUINotPairedNotice is shown when no broker transport is paired.
	GenUINotPairedNotice = "This phone is not paired with a broker yet."
	// GenUINotAuthorisedNotice explains a broker that refuses device actions.
	GenUINotAuthorisedNotice = "This device is not authorised to decide approvals yet."
	// GenUIDegradedNotice marks a component the phone does not render.
	GenUIDegradedNotice = "This card uses a component the phone does not render."
	// GenUIActionRejectedNotice explains a broker that refused the action
	// itself, for example as invalid input. Sending it again can not work.
	GenUIActionRejectedNotice = "The broker refused the action."
	// GenUIActionFailedNotice is the fallback line of an action that failed for
	// a reason the screen can not name. Internal error text never reaches the
	// operator.
	GenUIActionFailedNotice = "The action could not be completed."
	// GenUIActionQueuedNotice reports an action the broker accepted and will
	// deliver to the agent later.
	GenUIActionQueuedNotice = "Sent. The broker will deliver the action shortly."
	// GenUIActionAlreadyResolvedNotice reports a card another participant already
	// decided, so the tap changed nothing.
	GenUIActionAlreadyResolvedNotice = "This card was already resolved."
	// GenUIDecisionsHeading titles the aggregated decision cards.
	GenUIDecisionsHeading = "Decisions waiting for you"
)

// decisionCards renders the agent generated cards that wait for a human
// decision. The controller aggregates the most urgent one to three of them, so
// the Approvals and Bots screens open on what needs a person.
func (m *Model) decisionCards(cards []genui.DecisionCard) {
	if len(cards) == 0 {
		return
	}
	m.sectionLabel(GenUIDecisionsHeading)
	for _, card := range cards {
		m.decisionCard(card)
	}
}

// decisionCard renders one GenUI artifact that waits for a human decision. The
// card is drawn from the artifact the controller holds and not from the summary
// of the decision, so what the operator taps is exactly what honeycombd
// published, at the revision it was published at.
func (m *Model) decisionCard(card genui.DecisionCard) {
	artifact, ok := m.ctl.GenUI().Artifact(card.ArtifactID)
	if !ok {
		return
	}
	m.card().Label("Decision card " + card.Title).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			m.genuiGlyph(20, m.riskToken(card.Risk), decisionGlyph)
			ui.Column().Style(s.Grow(1), s.Gap(3)).Children(func() {
				ui.Text(card.Title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(2))
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					m.toneChip(approvalRiskLabel(card.Risk), m.riskToken(card.Risk))
					ui.Text("revision "+strconv.Itoa(artifact.Revision)).Style(
						s.FontSize(11), s.TextColor(m.tok(app.TokenTextMuted)),
					)
				})
			})
		})
		m.genuiNode(artifact.ID, artifact.Tree)
	})
}

// genuiNode renders one node of the mobile subset: stack, list, table, badge,
// button, form, callout, metric, progress and approval. Every other type
// degrades to a placeholder, because the phone has no WebView to fall back on.
func (m *Model) genuiNode(artifactID string, node protocol.DeclarativeUINode) {
	switch node.Type {
	case protocol.UINodeStack:
		props, err := genui.DecodeStack(node)
		if err != nil {
			m.genuiDegraded(node)
			return
		}
		children := func() {
			for _, child := range node.Children {
				m.genuiNode(artifactID, child)
			}
		}
		if props.Direction == genui.StackRow {
			ui.Row().Style(s.Width(s.Fill), s.Gap(props.Gap), s.Align(s.Center)).Children(children)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(props.Gap)).Children(children)
	case protocol.UINodeList:
		props, err := genui.DecodeList(node)
		if err != nil {
			m.genuiDegraded(node)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(props.Gap)).Children(func() {
			for _, child := range node.Children {
				m.genuiNode(artifactID, child)
			}
		})
	case protocol.UINodeTable:
		m.genuiTable(node)
	case protocol.UINodeBadge:
		m.genuiBadge(node)
	case protocol.UINodeButton:
		m.genuiButton(artifactID, node)
	case protocol.UINodeForm:
		m.genuiFormNode(artifactID, node)
	case protocol.UINodeCallout:
		m.genuiCallout(node)
	case protocol.UINodeMetric:
		m.genuiMetric(node)
	case protocol.UINodeProgress:
		m.genuiProgress(node)
	case protocol.UINodeApproval:
		m.genuiApproval(artifactID, node)
	default:
		m.genuiDegraded(node)
	}
}

// genuiTable renders the columns and rows of a table node. The cells share the
// row width evenly, so a table never scrolls sideways on the phone.
func (m *Model) genuiTable(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeTable(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		if len(props.Columns) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				for _, column := range props.Columns {
					m.genuiCell(column.Title, true)
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(m.tok(app.TokenBorderHairline)))
		}
		for _, row := range props.Rows {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				for _, column := range props.Columns {
					m.genuiCell(row.Cells[column.Key], false)
				}
			})
		}
	})
}

// genuiCell renders one table cell.
func (m *Model) genuiCell(text string, header bool) {
	if header {
		ui.Text(text).Style(
			s.Grow(1), s.FontSize(11), s.FontWeight(s.Semibold), s.MaxLines(2),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
		return
	}
	ui.Text(text).Style(
		s.Grow(1), s.FontSize(12), s.MaxLines(3),
		s.TextColor(m.tok(app.TokenTextPrimary)),
	)
}

// genuiBadge renders a badge node as a tone chip.
func (m *Model) genuiBadge(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeBadge(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	ui.Row().Style(s.Align(s.Center)).Children(func() {
		m.toneChip(node.Text, m.toneToken(props.Tone))
	})
}

// genuiButton renders a button node. A disabled button, or one whose tap is
// already in flight, carries no gesture: the optimistic lock is taken before
// the tap leaves the phone.
func (m *Model) genuiButton(artifactID string, node protocol.DeclarativeUINode) {
	props, err := genui.DecodeButton(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	text := strings.TrimSpace(node.Text)
	if text == "" {
		text = "Action"
	}
	button := ui.Button(text).Label("GenUI button " + node.ID + " " + artifactID)
	if !props.Enabled || m.ctl.GenUI().PendingButton(artifactID, node.ID) {
		button.Style(s.TextColor(m.tok(app.TokenTextMuted)))
		return
	}
	if props.Variant == genui.ButtonPrimary {
		button.Style(s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail)))
	}
	id := node.ID
	button.OnClick(func() { m.clickGenUI(artifactID, id) })
}

// genuiFormNode renders a form node: its fields, kept in signals of their own,
// and its submit button.
func (m *Model) genuiFormNode(artifactID string, node protocol.DeclarativeUINode) {
	props, err := genui.DecodeForm(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	form := m.genuiForm(artifactID, node.ID)
	pending := m.ctl.GenUI().PendingForm(artifactID, node.ID)
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		for _, field := range props.Fields {
			m.genuiField(form, artifactID, node.ID, field, pending)
		}
		label := strings.TrimSpace(props.SubmitLabel)
		if label == "" {
			label = genui.DefaultSubmitLabel
		}
		submit := ui.Button(label).Label("GenUI submit " + node.ID + " " + artifactID)
		if pending {
			submit.Style(s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		submit.Style(s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail)))
		id := node.ID
		submit.OnClick(func() { m.submitGenUI(artifactID, id) })
	})
}

// genuiField renders one form field of the subset: a text or number input, a
// set of select options, or a checkbox.
func (m *Model) genuiField(form *genuiForm, artifactID, nodeID string, field genui.Field, disabled bool) {
	signal := form.signal(field)
	switch field.Kind {
	case genui.FieldCheckbox:
		checked := signal.Peek() == "true"
		row := ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(4, 0)).
			Label("GenUI checkbox " + field.Name + " " + nodeID + " " + artifactID)
		row.Children(func() {
			m.genuiGlyph(16, app.TokenTextSecondary, func(p *ui.Painter, r ui.Rect, color s.Color) {
				checkboxGlyph(p, r, color, checked)
			})
			ui.Text(fieldTitle(field)).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextPrimary)))
		})
		if !disabled {
			row.OnClick(func() {
				if signal.Peek() == "true" {
					signal.Set("false")
				} else {
					signal.Set("true")
				}
				m.bump()
			})
		}
	case genui.FieldSelect:
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Text(fieldTitle(field)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			for _, option := range field.Options {
				selected := signal.Peek() == option.Value
				row := ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(4, 0)).
					Label("GenUI option " + field.Name + " " + option.Value + " " + nodeID + " " + artifactID)
				row.Children(func() {
					m.genuiGlyph(16, app.TokenTextSecondary, func(p *ui.Painter, r ui.Rect, color s.Color) {
						radioGlyph(p, r, color, selected)
					})
					ui.Text(optionTitle(option)).Style(
						s.FontSize(13), s.TextColor(m.tok(app.TokenTextPrimary)), s.MaxLines(2),
					)
				})
				if !disabled {
					value := option.Value
					row.OnClick(func() {
						signal.Set(value)
						m.bump()
					})
				}
			}
		})
	default:
		input := ui.TextInput(signal).
			Label("GenUI input " + field.Name + " " + nodeID + " " + artifactID).
			Placeholder(field.Placeholder)
		if field.Kind == genui.FieldNumber {
			input.Label("GenUI input " + field.Name + " number " + nodeID + " " + artifactID)
		}
	}
}

// genuiCallout renders a callout node.
func (m *Model) genuiCallout(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeCallout(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(4), s.Padding(10), s.Radius(10),
		s.Background(m.tok(app.TokenBgElevated)),
	).Children(func() {
		if title := strings.TrimSpace(props.Title); title != "" {
			ui.Text(title).Style(
				s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(m.toneToken(props.Tone))),
			)
		}
		if text := strings.TrimSpace(node.Text); text != "" {
			ui.Text(text).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
	})
}

// genuiMetric renders a metric node. Value, unit and delta are preformatted
// text of the broker and are rendered verbatim.
func (m *Model) genuiMetric(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeMetric(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Text(props.Label).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(props.Value).Style(
				s.FontSize(20), s.FontWeight(s.Semibold), s.TextColor(m.tok(m.toneToken(props.Tone))),
			)
			if props.Unit != "" {
				ui.Text(props.Unit).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			}
		})
		ui.Text(metricTrendLabel(props.Trend, props.Delta)).Style(
			s.FontSize(12), s.TextColor(m.tok(m.trendToken(props.Trend, props.Tone))),
		)
	})
}

// genuiProgress renders a progress node with the shared meter of the companion.
func (m *Model) genuiProgress(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeProgress(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(props.Label).Style(s.FontSize(12), s.Grow(1), s.TextColor(m.tok(app.TokenTextMuted)))
			ui.Text(percentLabel(props.Percent)).Style(
				s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(m.toneToken(props.Tone))),
			)
		})
		m.track(props.Percent, app.TokenTrackFill, app.TokenTrackBg, props.Markers...)
	})
}

// genuiApproval renders an approval node: its risk, its status and, while it
// waits, the two decisions a person can make.
func (m *Model) genuiApproval(artifactID string, node protocol.DeclarativeUINode) {
	props, err := genui.DecodeApproval(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	pending := m.ctl.GenUI().PendingApproval(artifactID, props.ApprovalID)
	previewed, hasPreview := m.ctl.GenUI().Decision(artifactID, props.ApprovalID)
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(6), s.Padding(10), s.Radius(10),
		s.Background(m.tok(app.TokenBgElevated)),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			m.toneChip(approvalRiskLabel(props.Risk), m.riskToken(props.Risk))
			m.toneChip(approvalStatusLabel(props.Status, previewed, hasPreview), m.statusToken(props.Status, previewed, hasPreview))
		})
		if summary := strings.TrimSpace(props.Summary); summary != "" {
			ui.Text(summary).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		if props.Status != protocol.ApprovalStatusPending {
			return
		}
		if pending {
			ui.Text("Sending your decision...").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		nodeID, approvalID := node.ID, props.ApprovalID
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Box().Style(s.Grow(1))
			reject := ui.Button("Reject").Label("GenUI reject " + approvalID + " " + artifactID).
				Style(s.TextColor(m.tok(app.TokenSignalRed)))
			reject.OnClick(func() {
				m.decideGenUI(artifactID, nodeID, approvalID, protocol.ApprovalStatusRejected)
			})
			approve := ui.Button("Approve").Label("GenUI approve "+approvalID+" "+artifactID).
				Style(s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail)))
			approve.OnClick(func() {
				m.decideGenUI(artifactID, nodeID, approvalID, protocol.ApprovalStatusApproved)
			})
		})
	})
}

// genuiDegraded renders a placeholder for a node of the mobile subset that
// carries props the phone can not read, or for a node type the phone does not
// render at all.
func (m *Model) genuiDegraded(node protocol.DeclarativeUINode) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		m.genuiGlyph(16, app.TokenTextMuted, degradedGlyph)
		ui.Text(GenUIDegradedNotice+" ("+string(node.Type)+")").Style(
			s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

// genuiGlyph draws a monochrome wireframe glyph on the 24 unit icon grid. The
// companion carries no emoji, so every mark is a vector line in a semantic
// colour, and it repaints with the active theme.
func (m *Model) genuiGlyph(size float32, token app.Token, draw func(p *ui.Painter, r ui.Rect, color s.Color)) {
	box := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	box.Draw(func(p *ui.Painter, r ui.Rect) { draw(p, r, m.pal.Peek().Color(token)) })
	ui.Effect(func() {
		m.pal.Get()
		box.Repaint()
	})
}

// toneChip renders a short label chip in a semantic colour, the shape the
// approval cards use for their kind chip.
func (m *Model) toneChip(label string, token app.Token) {
	if strings.TrimSpace(label) == "" {
		return
	}
	ui.Text(label).Style(
		s.FontSize(11), s.FontWeight(s.Semibold), s.Padding(2, 8), s.Radius(6),
		s.Background(m.tok(app.TokenBgActive)), s.TextColor(m.tok(token)),
	)
}

// genuiForm returns the input signals of one form node, creating them on first
// render. The signals live on the model, so a revision that repaints the card
// never wipes a half filled form.
func (m *Model) genuiForm(artifactID, nodeID string) *genuiForm {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	if m.genuiForms == nil {
		m.genuiForms = map[string]*genuiForm{}
	}
	key := artifactID + "/" + nodeID
	form, ok := m.genuiForms[key]
	if !ok {
		form = &genuiForm{fields: map[string]*ui.Signal[string]{}}
		m.genuiForms[key] = form
	}
	return form
}

// genuiForm holds the input signals of one rendered form.
type genuiForm struct {
	fields map[string]*ui.Signal[string]
}

// signal returns the signal of one field, seeded with the value the broker
// published as the default.
func (f *genuiForm) signal(field genui.Field) *ui.Signal[string] {
	if signal, ok := f.fields[field.Name]; ok {
		return signal
	}
	signal := ui.NewSignal(field.Value)
	f.fields[field.Name] = signal
	return signal
}

// genuiValues reads the values of a form, so they can be submitted.
func (f *genuiForm) values(props genui.FormProps) map[string]string {
	values := make(map[string]string, len(props.Fields))
	for _, field := range props.Fields {
		signal, ok := f.fields[field.Name]
		if !ok {
			continue
		}
		value := strings.TrimSpace(signal.Peek())
		if value == "" && field.Kind != genui.FieldCheckbox {
			continue
		}
		values[field.Name] = value
	}
	return values
}

// clickGenUI raises the tap of one button node.
func (m *Model) clickGenUI(artifactID, nodeID string) {
	m.raiseGenUI(genui.ActionRequest{Kind: genui.ActionClick, ArtifactID: artifactID, NodeID: nodeID})
}

// decideGenUI raises one approval decision. The optimistic lock of the approval
// is taken before the request leaves the phone, so a second tap can not send a
// second decision under a second request id.
func (m *Model) decideGenUI(artifactID, nodeID, approvalID string, status protocol.ApprovalStatus) {
	m.raiseGenUI(genui.ActionRequest{
		Kind:       genui.ActionDecide,
		ArtifactID: artifactID,
		NodeID:     nodeID,
		ApprovalID: approvalID,
		Status:     status,
	})
}

// submitGenUI raises the submit of one form node with the values the operator
// typed in.
func (m *Model) submitGenUI(artifactID, nodeID string) {
	artifact, ok := m.ctl.GenUI().Artifact(artifactID)
	if !ok {
		m.notice.Set(GenUINotPairedNotice)
		return
	}
	node, ok := protocol.FindUINode(&artifact.Tree, nodeID)
	if !ok {
		return
	}
	props, err := genui.DecodeForm(*node)
	if err != nil {
		m.notice.Set(GenUIDegradedNotice)
		return
	}
	m.raiseGenUI(genui.ActionRequest{
		Kind:       genui.ActionSubmit,
		ArtifactID: artifactID,
		NodeID:     nodeID,
		Values:     m.genuiForm(artifactID, nodeID).values(props),
	})
}

// raiseGenUI prepares one gesture and sends it to the broker. The controller
// mints the request id, which is the idempotency key of the action: a resend
// after a dropped connection reuses it and honeycombd applies the action at
// most once.
func (m *Model) raiseGenUI(req genui.ActionRequest) {
	store := m.ctl.GenUI()
	event, err := store.Prepare(req, m.nowTime())
	if err != nil {
		m.notice.Set(actionErrorNotice(err))
		return
	}
	m.bump()
	sender := m.opts.GenUI
	if sender == nil {
		// Nothing can carry the action: release the lock at once so the card
		// stays usable, and say why nothing happened.
		_ = store.Fail(event.RequestID, nil)
		m.notice.Set(GenUINotPairedNotice)
		m.bump()
		return
	}
	m.opts.Async(func() {
		ctx, cancel := context.WithTimeout(context.Background(), GenUIActionTimeout)
		defer cancel()
		ack, err := sender.DispatchGenUIAction(ctx, event)
		m.onUI(func() { m.settleGenUI(event, ack, err) })
	})
}

// settleGenUI records the answer of the broker. A refusal or a failure rolls
// the optimistic lock and the previewed decision back, so the card is decidable
// again, and the notice says what happened.
func (m *Model) settleGenUI(event protocol.UIActionEvent, ack protocol.UIActionAck, err error) {
	store := m.ctl.GenUI()
	if err != nil {
		// A store that no longer holds the request is not news for the operator:
		// the notice names what the screen can offer, never the error text of the
		// store or of the broker.
		if failErr := store.Fail(event.RequestID, err); failErr != nil && !errors.Is(failErr, genui.ErrUnknownRequest) {
			m.notice.Set(GenUIActionFailedNotice)
			m.bump()
			return
		}
		m.notice.Set(actionErrorNotice(err))
		m.bump()
		return
	}
	if ackErr := store.Complete(ack); ackErr != nil {
		m.notice.Set(actionErrorNotice(ackErr))
		m.bump()
		return
	}
	m.notice.Set(ackNotice(ack.Status))
	m.bump()
}

// actionErrorNotice turns a refused or failed action into a line the operator
// can act on.
func actionErrorNotice(err error) string {
	switch {
	case errors.Is(err, genui.ErrNotAuthorised):
		return GenUINotAuthorisedNotice
	case errors.Is(err, genui.ErrActionDenied):
		return "The host refused the action: " + strings.TrimPrefix(err.Error(), genui.ErrActionDenied.Error()+": ")
	case errors.Is(err, genui.ErrActionRejected):
		return GenUIActionRejectedNotice
	case errors.Is(err, genui.ErrRetryable):
		return "The action did not reach the broker. Tap again to resend it."
	default:
		// The sentinels of the store are internal: the operator gets a line
		// that says what happened, not the error text of the package.
		return GenUIActionFailedNotice
	}
}

// ackNotice maps the status of an acknowledgement to the line the operator
// reads. A delivered action needs none: the card itself shows the outcome, and
// the broker decides the rest.
func ackNotice(status protocol.UIActionAckStatus) string {
	switch status {
	case protocol.UIActionAckQueued:
		return GenUIActionQueuedNotice
	case protocol.UIActionAckAlreadyResolved:
		return GenUIActionAlreadyResolvedNotice
	default:
		return ""
	}
}

// nowTime returns the clock the model stamps actions with: the injected clock
// of a test, or the wall clock.
func (m *Model) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// riskToken maps an approval risk to a semantic colour.
func (m *Model) riskToken(risk protocol.ApprovalRisk) app.Token {
	switch risk {
	case protocol.ApprovalRiskHigh:
		return app.TokenSignalRed
	case protocol.ApprovalRiskMedium:
		return app.TokenStatusReview
	default:
		return app.TokenStatusSuccess
	}
}

// toneToken maps a declared tone to a semantic colour.
func (m *Model) toneToken(tone protocol.UITone) app.Token {
	switch tone {
	case protocol.UIToneDanger:
		return app.TokenSignalRed
	case protocol.UIToneWarning:
		return app.TokenStatusReview
	case protocol.UIToneSuccess:
		return app.TokenStatusSuccess
	case protocol.UIToneAccent:
		return app.TokenAccentHoney
	default:
		return app.TokenTextSecondary
	}
}

// trendToken colours a metric delta: a rise is neutral unless the broker graded
// the metric itself.
func (m *Model) trendToken(trend protocol.UIMetricTrend, tone protocol.UITone) app.Token {
	if tone != "" {
		return m.toneToken(tone)
	}
	switch trend {
	case protocol.UIMetricTrendUp:
		return app.TokenStatusSuccess
	case protocol.UIMetricTrendDown:
		return app.TokenSignalRed
	default:
		return app.TokenTextMuted
	}
}

// statusToken colours the status chip of an approval.
func (m *Model) statusToken(status, previewed protocol.ApprovalStatus, hasPreview bool) app.Token {
	if hasPreview {
		return app.TokenStatusReview
	}
	switch status {
	case protocol.ApprovalStatusApproved:
		return app.TokenStatusSuccess
	case protocol.ApprovalStatusRejected:
		return app.TokenSignalRed
	case protocol.ApprovalStatusPending:
		return app.TokenAccentHoney
	default:
		return app.TokenTextMuted
	}
}

// approvalRiskLabel names an approval risk.
func approvalRiskLabel(risk protocol.ApprovalRisk) string {
	switch risk {
	case protocol.ApprovalRiskHigh:
		return "High risk"
	case protocol.ApprovalRiskMedium:
		return "Medium risk"
	case protocol.ApprovalRiskLow:
		return "Low risk"
	}
	return string(risk)
}

// approvalStatusLabel names the status of an approval, including the decision
// the phone previewed while its action is in flight.
func approvalStatusLabel(status, previewed protocol.ApprovalStatus, hasPreview bool) string {
	if hasPreview {
		return "Sending " + string(previewed)
	}
	switch status {
	case protocol.ApprovalStatusPending:
		return "Waiting for you"
	case protocol.ApprovalStatusApproved:
		return "Approved"
	case protocol.ApprovalStatusRejected:
		return "Rejected"
	case protocol.ApprovalStatusExpired:
		return "Expired"
	case protocol.ApprovalStatusCancelled:
		return "Cancelled"
	}
	return string(status)
}

// metricTrendLabel renders the delta of a metric with the direction of its
// trend.
func metricTrendLabel(trend protocol.UIMetricTrend, delta string) string {
	delta = strings.TrimSpace(delta)
	switch trend {
	case protocol.UIMetricTrendUp:
		return "Rising " + delta
	case protocol.UIMetricTrendDown:
		return "Falling " + delta
	default:
		if delta == "" {
			return "Steady"
		}
		return "Steady " + delta
	}
}

// fieldTitle labels a form field.
func fieldTitle(field genui.Field) string {
	if title := strings.TrimSpace(field.Label); title != "" {
		return title
	}
	return field.Name
}

// optionTitle labels one select option.
func optionTitle(option genui.FieldOption) string {
	if title := strings.TrimSpace(option.Label); title != "" {
		return title
	}
	return option.Value
}

// decisionGlyph is a diamond with a tick: a decision a person has to make.
func decisionGlyph(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, true, [2]float32{12, 3}, [2]float32{21, 12}, [2]float32{12, 21}, [2]float32{3, 12})
	polyline(p, r, color, false, [2]float32{8.5, 12}, [2]float32{11, 14.5}, [2]float32{15.5, 9.5})
}

// degradedGlyph is a wireframe frame with a crossing line: a component the
// phone does not render.
func degradedGlyph(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, true, [2]float32{4, 5}, [2]float32{20, 5}, [2]float32{20, 19}, [2]float32{4, 19})
	polyline(p, r, color, false, [2]float32{7, 9}, [2]float32{17, 15})
}

// checkboxGlyph is a wireframe box, ticked when the field is checked.
func checkboxGlyph(p *ui.Painter, r ui.Rect, color s.Color, checked bool) {
	polyline(p, r, color, true, [2]float32{4, 4}, [2]float32{20, 4}, [2]float32{20, 20}, [2]float32{4, 20})
	if checked {
		polyline(p, r, color, false, [2]float32{8, 12.5}, [2]float32{11, 15.5}, [2]float32{16.5, 9})
	}
}

// radioGlyph is a wireframe ring with a filled core when the option is chosen.
// The ring is a twelve sided polygon: the companion draws every mark as vector
// lines, and a twelve sided ring is indistinguishable from a circle at 16 px.
func radioGlyph(p *ui.Painter, r ui.Rect, color s.Color, selected bool) {
	const sides = 12
	points := make([][2]float32, sides)
	for i := range points {
		angle := (-90 + float64(360*i/sides)) * math.Pi / 180
		points[i] = [2]float32{
			12 + 7.5*float32(math.Cos(angle)),
			12 + 7.5*float32(math.Sin(angle)),
		}
	}
	polyline(p, r, color, true, points...)
	if selected {
		cx, cy := grid(r, 12, 12)
		radius := r.W * 7.5 / 24 / 2
		p.Fill(ui.Rect{X: cx - radius, Y: cy - radius, W: radius * 2, H: radius * 2}, color, radius)
	}
}
