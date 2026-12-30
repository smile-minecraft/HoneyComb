package mobileui

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	GenUINotPairedNotice = "Pair this device with your computer first."
	// GenUINotAuthorisedNotice explains a broker that refuses device actions.
	GenUINotAuthorisedNotice = "This device is not authorised to decide approvals yet."
	// GenUIDegradedNotice marks a component the phone does not render.
	GenUIDegradedNotice = "This card uses a component the phone does not render."
	// GenUIActionRejectedNotice explains a broker that refused the action
	// itself, for example as invalid input. Sending it again can not work.
	GenUIActionRejectedNotice = "The action was declined."
	// GenUIActionFailedNotice is the fallback line of an action that failed for
	// a reason the screen can not name. Internal error text never reaches the
	// operator.
	GenUIActionFailedNotice = "The action could not be completed."
	// GenUIActionQueuedNotice reports an action the broker accepted and will
	// deliver to the agent later.
	GenUIActionQueuedNotice = "Queued for delivery."
	// GenUIActionAlreadyResolvedNotice reports a card another participant already
	// decided, so the tap changed nothing.
	GenUIActionAlreadyResolvedNotice = "This card was already resolved."
	// GenUIDecisionsHeading titles the aggregated decision cards.
	GenUIDecisionsHeading = "Decisions waiting for you"
	// GenUIActionSendingNotice sits right beside a control whose action the
	// phone already holds, so the hint never drifts away from the tap.
	GenUIActionSendingNotice = "Sending..."
	// GenUIFormSendingNotice is the same hint for a form that is being sent.
	GenUIFormSendingNotice = "Sending your response..."
	// GenUIDiffFoldLines is the number of lines a folded diffView draws. The
	// phone caps a change at a readable slice of the screen, so an approval
	// that rewrites a whole file still keeps its decision controls in reach,
	// and the operator opens the rest with one tap.
	GenUIDiffFoldLines = 10
	// GenUIDiffUnfoldLabel labels the control that opens the whole diff.
	GenUIDiffUnfoldLabel = "Show full diff"
	// GenUIDiffFoldLabel labels the control that folds an open diff again.
	GenUIDiffFoldLabel = "Fold diff"
	// GenUIDiffEmptyNotice stands in for a diff whose two revisions are equal.
	GenUIDiffEmptyNotice = "No changes"
	// GenUICodeViewMaxLines caps the lines one codeView draws, so a long
	// snippet never pushes the decision controls of the card off the screen.
	GenUICodeViewMaxLines = 24
)

// decisionCards renders the agent generated cards that wait for a human
// decision as clean full-bleed hairline sections with a semantic left edge.
func (m *Model) decisionCards(cards []genui.DecisionCard) {
	if len(cards) == 0 {
		return
	}
	m.sectionLabel(GenUIDecisionsHeading)
	m.hairline()
	for _, card := range cards {
		m.decisionCard(card)
	}
}

// decisionCard renders one GenUI artifact that waits for a human decision. It
// flattens inner containers so approval actions sit directly inside the section
// instead of a box-within-a-box.
func (m *Model) decisionCard(card genui.DecisionCard) {
	artifact, ok := m.ctl.GenUI().Artifact(card.ArtifactID)
	if !ok {
		return
	}
	riskTok := m.riskToken(artifactHighestPendingRisk(artifact.Tree, card.Risk))
	left := float32(16)
	if isTabletWidth() {
		left += 3
	}
	ui.Column().Label("Decision card "+card.Title).Style(
		s.Width(s.Fill), s.Padding(14, 16, 14, left), s.Gap(10),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		if isTabletWidth() {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(3), s.Background(m.tok(riskTok)))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			m.genuiGlyph(18, riskTok, decisionGlyph)
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(card.Title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(2))
				// Where the card came from reads before anything the operator
				// can tap, so no decision is taken on an unknown source.
				if source := decisionSourceLabel(artifact); source != "" {
					ui.Text(source).Style(
						s.FontSize(14), s.MaxLines(4), s.TextColor(m.tok(app.TokenTextSecondary)),
					)
				}
			})
		})
		m.genuiNode(artifact.ID, card.Title, artifact.Tree)
	})
}

// genuiNode renders one node of the mobile subset: stack, split, list, table,
// codeView, badge, button, form, markdown, callout, metric, progress, diffView,
// approval and tabs. The one remaining type of the protocol, the plan hex map,
// degrades to a placeholder, because the phone has no WebView to fall back on.
func (m *Model) genuiNode(artifactID, cardTitle string, node protocol.DeclarativeUINode) {
	switch node.Type {
	case protocol.UINodeStack:
		props, err := genui.DecodeStack(node)
		if err != nil {
			m.genuiDegraded(node)
			return
		}
		children := func() {
			for _, child := range node.Children {
				m.genuiNode(artifactID, cardTitle, child)
			}
		}
		if props.Direction == genui.StackRow {
			ui.Row().Style(s.Width(s.Fill), s.Gap(props.Gap), s.Wrap(true), s.Align(s.Center)).Children(children)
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
				m.genuiNode(artifactID, cardTitle, child)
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
		m.genuiApproval(artifactID, cardTitle, node)
	case protocol.UINodeSplit:
		m.genuiSplit(artifactID, cardTitle, node)
	case protocol.UINodeCodeView:
		m.genuiCodeView(node)
	case protocol.UINodeMarkdown:
		m.genuiMarkdown(node)
	case protocol.UINodeDiffView:
		m.genuiDiffView(artifactID, node)
	case protocol.UINodeTabs:
		m.genuiTabs(artifactID, cardTitle, node)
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
			s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(11), s.FontWeight(s.Semibold), s.MaxLines(2),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
		return
	}
	ui.Text(text).Style(
		s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(12), s.MaxLines(3),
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
// the tap leaves the phone. The hint of a pending tap sits beside the locked
// control, and an ordinary navigation button wears the accent as edge and ink
// instead of a solid fill, so solid honey stays reserved for the decision.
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
	pending := m.ctl.GenUI().PendingButton(artifactID, node.ID)
	button := ui.Button(text).Style(touchTarget()).Label("GenUI button " + node.ID + " " + artifactID)
	if !props.Enabled || pending {
		button.Disabled(true).Style(s.TextColor(m.tok(app.TokenTextMuted)))
		if pending {
			m.genuiActionHint(GenUIActionSendingNotice)
		}
		return
	}
	if props.Variant == genui.ButtonPrimary {
		button.Style(
			s.BorderWidth(1), s.BorderColor(m.tint(app.TokenAccentHoney, .38)),
			s.Background(m.tint(app.TokenAccentHoney, .08)),
			s.TextColor(m.tok(app.TokenTextPrimary)),
		)
	}
	id := node.ID
	button.OnClick(func() { m.clickGenUI(artifactID, id) })
}

// genuiFormNode renders a form node: its fields, kept in signals of their own,
// and its submit control. The form is a partition of the card in its own
// right, set off by the shared hairline and headed by the title the broker
// sent, so a response never reads as the approval of the card.
func (m *Model) genuiFormNode(artifactID string, node protocol.DeclarativeUINode) {
	props, err := genui.DecodeForm(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	form := m.genuiForm(artifactID, node.ID)
	pending := m.ctl.GenUI().PendingForm(artifactID, node.ID)
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(8, 0, 0, 0)).Children(func() {
		m.hairline()
		if heading := strings.TrimSpace(node.Text); heading != "" {
			ui.Text(heading).Style(
				s.FontSize(12), s.FontWeight(s.Semibold), s.MaxLines(2),
				s.TextColor(m.tok(app.TokenTextSecondary)),
			)
		}
		for _, field := range props.Fields {
			m.genuiField(form, artifactID, node.ID, field, pending)
		}
		label := strings.TrimSpace(props.SubmitLabel)
		if label == "" {
			label = genui.DefaultSubmitLabel
		}
		submitStyle := []s.Attr{touchTarget(), s.Width(s.Fill)}
		if isTabletWidth() {
			// The tablet stage keeps the submit at its natural width, as the
			// desktop Studio does, instead of stretching it across the card.
			submitStyle = []s.Attr{s.MinHeight(32), s.Padding(0, 16), s.Radius(mobileCornerPill), s.NoShrink(true), mobileJellyTap()}
		}
		submit := ui.Button(label).Style(submitStyle...).Label("GenUI submit " + node.ID + " " + artifactID)
		if pending {
			submit.Disabled(true).Style(s.TextColor(m.tok(app.TokenTextMuted)))
			m.genuiActionHint(GenUIFormSendingNotice)
			return
		}
		// Sending a response is not the decision of the card: the submit stays
		// a quiet control, and the solid honey fill belongs to Approve alone.
		submit.Style(
			s.FontWeight(s.Semibold),
			s.Background(m.tok(app.TokenBgElevated)), s.TextColor(m.tok(app.TokenTextPrimary)),
			s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderDefault)),
		)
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
		row := ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(4, 0), s.MinHeight(44)).
			Role(ui.RoleCheckBox).Checked(checked).Disabled(disabled).Label("GenUI checkbox " + field.Name + " " + nodeID + " " + artifactID)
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
				row := ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(4, 0), s.MinHeight(44)).
					Role(ui.RoleRadio).Checked(selected).Disabled(disabled).Label("GenUI option " + field.Name + " " + option.Value + " " + nodeID + " " + artifactID)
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
		if title := fieldTitle(field); title != "" {
			ui.Text(title).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		input := ui.TextInput(signal).
			Label("GenUI input "+field.Name+" "+nodeID+" "+artifactID).
			Placeholder(field.Placeholder).Disabled(disabled).Style(s.Width(s.Fill), touchTarget())
		if field.Kind == genui.FieldNumber {
			input.Label("GenUI input " + field.Name + " number " + nodeID + " " + artifactID)
		}
	}
}

// genuiCallout uses the tone of the heading and fill on phones.
func (m *Model) genuiCallout(node protocol.DeclarativeUINode) {
	props, err := genui.DecodeCallout(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	toneTok := m.toneToken(props.Tone)
	edge := float32(0)
	if isTabletWidth() {
		edge = 2
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(4), s.Padding(10, 14), s.Radius(mobileCornerControl),
		s.Background(m.tint(toneTok, 0.08)),
		s.BorderWidth(0, 0, 0, edge), s.BorderColor(m.tok(toneTok)),
	).Children(func() {
		if title := strings.TrimSpace(props.Title); title != "" {
			ui.Text(title).Style(
				s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(toneTok)),
			)
		}
		if text := strings.TrimSpace(node.Text); text != "" {
			ui.Text(text).Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextSecondary)))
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

// splitProps is the props contract of a split node: the axis its panes divide,
// the share of the first pane and the air between them.
type splitProps struct {
	Orientation string  `json:"orientation,omitempty"`
	Ratio       float64 `json:"ratio,omitempty"`
	Gap         int     `json:"gap,omitempty"`
}

// genuiSplit renders a split node. A phone is narrower than the pane pair a
// desktop window draws, so a horizontal split stacks its panes instead of
// squeezing two columns of diff text side by side, while a tablet stage keeps
// the row. A stacked split gives every pane the full width, because the ratio
// only sizes a row.
func (m *Model) genuiSplit(artifactID, cardTitle string, node protocol.DeclarativeUINode) {
	var props splitProps
	if err := decodeGenUIProps(node, &props); err != nil {
		m.genuiDegraded(node)
		return
	}
	gap := props.Gap
	if gap <= 0 {
		gap = 8
	}
	children := func() {
		for _, child := range node.Children {
			m.genuiNode(artifactID, cardTitle, child)
		}
	}
	if props.Orientation == "vertical" || !isTabletWidth() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(children)
		return
	}
	ratio := props.Ratio
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		for i, child := range node.Children {
			weight := float32(1)
			if len(node.Children) == 2 {
				weight = float32(1 - ratio)
				if i == 0 {
					weight = float32(ratio)
				}
			}
			ui.Box().Style(s.Grow(weight), s.Basis(0), s.MinWidth(0)).Children(func() {
				m.genuiNode(artifactID, cardTitle, child)
			})
		}
	})
}

// codeViewProps is the props contract of a codeView node: the literal lines of
// one snippet and the language they are written in.
type codeViewProps struct {
	Language string   `json:"language,omitempty"`
	Lines    []string `json:"lines"`
}

// genuiCodeView renders a codeView node as a read only monospace block. The
// lines stay literal, because the protocol screens the language and never the
// body of the snippet, and a snippet past GenUICodeViewMaxLines is capped so a
// long file never pushes the decision controls of the card off the screen.
func (m *Model) genuiCodeView(node protocol.DeclarativeUINode) {
	var props codeViewProps
	if err := decodeGenUIProps(node, &props); err != nil {
		m.genuiDegraded(node)
		return
	}
	lines := props.Lines
	if len(lines) == 0 && strings.TrimSpace(node.Text) != "" {
		// A node that carries its snippet in the node text instead of the
		// props still reads as the code it names.
		lines = revisionLines(node.Text)
	}
	if len(lines) == 0 {
		m.genuiDegraded(node)
		return
	}
	hidden := 0
	if len(lines) > GenUICodeViewMaxLines {
		hidden = len(lines) - GenUICodeViewMaxLines
		lines = lines[:GenUICodeViewMaxLines]
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		m.genuiCodeBlock(props.Language, strings.Join(lines, "\n"))
		if hidden > 0 {
			ui.Text(genuiMoreLinesNotice(hidden)).Style(
				s.FontSize(11), s.TextColor(m.tok(app.TokenTextMuted)),
			)
		}
	})
}

// genuiMarkdown renders a markdown node: every paragraph of prose in the body
// face and every fenced block in the monospace face. The split is the fence
// rule the protocol validator screens with, so the phone draws exactly the
// blocks the broker screened. Inline markup stays literal, as the phone has no
// WebView to lay it out.
func (m *Model) genuiMarkdown(node protocol.DeclarativeUINode) {
	var props protocol.MarkdownProps
	if err := decodeGenUIProps(node, &props); err != nil {
		m.genuiDegraded(node)
		return
	}
	segments := protocol.SplitMarkdownFences(props.Content)
	if len(segments) == 0 {
		m.genuiDegraded(node)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		for _, segment := range segments {
			m.genuiMarkdownSegment(segment)
		}
	})
}

// genuiMarkdownSegment renders one block of a markdown document: a fenced code
// block, or the paragraphs of the prose around the fences.
func (m *Model) genuiMarkdownSegment(segment protocol.MarkdownSegment) {
	if segment.Literal {
		m.genuiCodeBlock(segment.Info, segment.Text)
		return
	}
	for _, paragraph := range markdownParagraphs(segment.Text) {
		ui.Text(paragraph).Style(
			s.FontSize(14), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextPrimary)),
		)
	}
}

// markdownParagraphs splits one prose segment on its blank lines, so a document
// of several paragraphs keeps the air between them on the phone.
func markdownParagraphs(text string) []string {
	paragraphs := make([]string, 0, 4)
	current := make([]string, 0, 4)
	flush := func() {
		if len(current) == 0 {
			return
		}
		paragraphs = append(paragraphs, strings.Join(current, "\n"))
		current = current[:0]
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		current = append(current, line)
	}
	flush()
	return paragraphs
}

// genuiCodeBlock renders one literal block: the optional language label in the
// muted ink and the body in the monospace face, both on the rail surface the
// companion uses for code.
func (m *Model) genuiCodeBlock(language, body string) {
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(4), s.Padding(10, 12), s.Radius(mobileCornerControl),
		s.Background(m.tok(app.TokenBgRail)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		if label := strings.TrimSpace(language); label != "" {
			ui.Text(label).Style(
				s.Font(workspaceMonoFont), s.FontSize(11), s.SingleLine(true),
				s.TextColor(m.tok(app.TokenTextMuted)),
			)
		}
		if body == "" {
			return
		}
		ui.Text(body).Style(
			s.Font(workspaceMonoFont), s.FontSize(12), s.LineHeight(1.45),
			s.TextColor(m.tok(app.TokenTextPrimary)),
		)
	})
}

// diffLineKind names how one line of a diffView changed.
type diffLineKind int

const (
	// diffLineContext is a line both revisions share.
	diffLineContext diffLineKind = iota
	// diffLineRemoved is a line only the old revision carries.
	diffLineRemoved
	// diffLineAdded is a line only the new revision carries.
	diffLineAdded
)

// diffLine is one rendered line of a diffView.
type diffLine struct {
	Kind diffLineKind
	Text string
}

// diffLineTableBudget bounds the line comparison table of one diffView, so a
// large revision pair never spends more than a few hundred kilobytes on a
// phone. A pair past the budget lists the whole old revision as removed and
// the whole new revision as added, which is still a literal diff.
const diffLineTableBudget = 1 << 16

// diffLines compares the two literal revisions of a diffView line by line. The
// longest common subsequence keeps the output stable for a revision pair, so
// the same change always reads the same on every repaint, and each changed
// block lists its removed lines before the lines that replace them.
func diffLines(oldText, newText string) []diffLine {
	oldLines := revisionLines(oldText)
	newLines := revisionLines(newText)
	if len(oldLines)*len(newLines) > diffLineTableBudget {
		return wholeRevisionDiff(oldLines, newLines)
	}
	width := len(newLines) + 1
	// lcs[i*width+j] is the length of the longest common subsequence of
	// oldLines[i:] and newLines[j:].
	lcs := make([]int, (len(oldLines)+1)*width)
	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				lcs[i*width+j] = lcs[(i+1)*width+j+1] + 1
				continue
			}
			lcs[i*width+j] = max(lcs[(i+1)*width+j], lcs[i*width+j+1])
		}
	}
	lines := make([]diffLine, 0, len(oldLines)+len(newLines))
	added := make([]diffLine, 0, len(newLines))
	flushAdded := func() {
		lines = append(lines, added...)
		added = added[:0]
	}
	i, j := 0, 0
	for i < len(oldLines) || j < len(newLines) {
		switch {
		case i < len(oldLines) && j < len(newLines) && oldLines[i] == newLines[j]:
			flushAdded()
			lines = append(lines, diffLine{Kind: diffLineContext, Text: oldLines[i]})
			i++
			j++
		case i < len(oldLines) && (j == len(newLines) || lcs[(i+1)*width+j] >= lcs[i*width+j+1]):
			flushAdded()
			lines = append(lines, diffLine{Kind: diffLineRemoved, Text: oldLines[i]})
			i++
		default:
			added = append(added, diffLine{Kind: diffLineAdded, Text: newLines[j]})
			j++
		}
	}
	flushAdded()
	return lines
}

// wholeRevisionDiff lists every line of the old revision as removed and every
// line of the new revision as added.
func wholeRevisionDiff(oldLines, newLines []string) []diffLine {
	lines := make([]diffLine, 0, len(oldLines)+len(newLines))
	for _, line := range oldLines {
		lines = append(lines, diffLine{Kind: diffLineRemoved, Text: line})
	}
	for _, line := range newLines {
		lines = append(lines, diffLine{Kind: diffLineAdded, Text: line})
	}
	return lines
}

// revisionLines splits one literal revision into the lines the diff compares. A
// trailing newline does not add an empty last line, so a file that ends with a
// newline never reads as a change of its last line.
func revisionLines(text string) []string {
	if text == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return strings.Split(trimmed, "\n")
}

// diffLineCounts counts the added and removed lines of one diff.
func diffLineCounts(lines []diffLine) (added, removed int) {
	for _, line := range lines {
		switch line.Kind {
		case diffLineAdded:
			added++
		case diffLineRemoved:
			removed++
		}
	}
	return added, removed
}

// diffLineLabel prints one diff line with the marker the diff format uses, so
// a change stays readable to an operator who reads the ink and not only the
// colour.
func diffLineLabel(line diffLine) string {
	switch line.Kind {
	case diffLineAdded:
		return "+" + line.Text
	case diffLineRemoved:
		return "-" + line.Text
	default:
		return line.Text
	}
}

// genuiDiffView renders one literal diff between two revisions of a file. The
// phone has no editor to scroll, so the change is drawn as read only monospace
// lines, the added lines in the success ink and the removed lines in the
// signal red, folded at GenUIDiffFoldLines until the operator opens the rest.
// The path and the counts stay above the lines, so what changed and by how much
// reads before the change itself.
func (m *Model) genuiDiffView(artifactID string, node protocol.DeclarativeUINode) {
	var props protocol.DiffViewProps
	if err := decodeGenUIProps(node, &props); err != nil {
		m.genuiDegraded(node)
		return
	}
	lines := diffLines(props.OldText, props.NewText)
	added, removed := diffLineCounts(lines)
	truncated := len(lines) > GenUIDiffFoldLines
	open := m.genuiNodeOpen(artifactID, node.ID)
	visible := lines
	if truncated && !open {
		visible = lines[:GenUIDiffFoldLines]
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(props.Path).Style(
				s.Font(workspaceMonoFont), s.FontSize(11), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(m.tok(app.TokenTextSecondary)),
			)
			if added > 0 {
				m.toneChip("+"+strconv.Itoa(added), app.TokenStatusSuccess)
			}
			if removed > 0 {
				m.toneChip("-"+strconv.Itoa(removed), app.TokenSignalRed)
			}
		})
		if len(lines) == 0 {
			ui.Text(GenUIDiffEmptyNotice).Style(
				s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)),
			)
			return
		}
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Radius(mobileCornerControl),
			s.Background(m.tok(app.TokenBgRail)),
			s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			for _, line := range visible {
				m.genuiDiffLine(line)
			}
		})
		if !truncated {
			return
		}
		label := GenUIDiffUnfoldLabel
		if open {
			label = GenUIDiffFoldLabel
		}
		toggle := ui.Button(label).Style(touchTarget(), s.Width(s.Fill)).
			Label("GenUI diff toggle " + node.ID + " " + artifactID)
		toggle.OnClick(func() {
			m.toggleGenuiNodeOpen(artifactID, node.ID)
			m.bump()
		})
	})
}

// genuiDiffLine renders one line of a diffView in the monospace face, tinted by
// the way it changed.
func (m *Model) genuiDiffLine(line diffLine) {
	token := app.TokenTextSecondary
	switch line.Kind {
	case diffLineAdded:
		token = app.TokenStatusSuccess
	case diffLineRemoved:
		token = app.TokenSignalRed
	}
	ui.Text(diffLineLabel(line)).Style(
		s.Font(workspaceMonoFont), s.FontSize(11), s.LineHeight(1.45),
		s.TextColor(m.tok(token)),
	)
}

// genuiTabs renders a tabs node: one control per label and the panel of the tab
// the operator is on. The index the broker published seeds the screen, and a
// tap on another label switches the panel on the phone, because a tab is a
// reading choice and never a decision.
func (m *Model) genuiTabs(artifactID, cardTitle string, node protocol.DeclarativeUINode) {
	var props protocol.TabsProps
	if err := decodeGenUIProps(node, &props); err != nil {
		m.genuiDegraded(node)
		return
	}
	if len(props.Labels) == 0 || len(props.Labels) != len(node.Children) {
		m.genuiDegraded(node)
		return
	}
	active := m.genuiNodeTab(artifactID, node.ID, props.ActiveIndex, len(props.Labels))
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			for i, label := range props.Labels {
				index := i
				tab := ui.Button(label).Style(touchTarget()).Label("GenUI tab " + node.ID + " " + label)
				if index == active {
					// The open tab wears the accent as tint and edge, so solid
					// honey stays reserved for the decision of the card.
					tab.Style(
						s.Background(m.tint(app.TokenAccentHoney, .10)),
						s.BorderWidth(1), s.BorderColor(m.tint(app.TokenAccentHoney, .38)),
						s.TextColor(m.tok(app.TokenTextPrimary)),
					)
				} else {
					tab.Style(s.TextColor(m.tok(app.TokenTextSecondary)))
				}
				tab.OnClick(func() {
					if m.genuiNodeTab(artifactID, node.ID, props.ActiveIndex, len(props.Labels)) == index {
						return
					}
					m.selectGenuiNodeTab(artifactID, node.ID, index)
					m.bump()
				})
			}
		})
		m.hairline()
		m.genuiNode(artifactID, cardTitle, node.Children[active])
	})
}

// decodeGenUIProps reads one props object into dst. A node whose props are
// absent keeps the zero value of dst, and malformed props report an error, so
// the renderer degrades instead of drawing a guess.
func decodeGenUIProps(node protocol.DeclarativeUINode, dst any) error {
	raw := strings.TrimSpace(string(node.Props))
	if raw == "" || raw == "null" {
		return nil
	}
	return json.Unmarshal([]byte(raw), dst)
}

// genuiMoreLinesNotice names how many lines a capped block left out.
func genuiMoreLinesNotice(count int) string {
	return "and " + strconv.Itoa(count) + " more lines"
}

// genuiApproval renders an approval node directly inside its parent decision
// section (no nested rounded box): its risk, status, summary and actions.
func (m *Model) genuiApproval(artifactID, cardTitle string, node protocol.DeclarativeUINode) {
	props, err := genui.DecodeApproval(node)
	if err != nil {
		m.genuiDegraded(node)
		return
	}
	pending := m.ctl.GenUI().PendingApproval(artifactID, props.ApprovalID)
	previewed, hasPreview := m.ctl.GenUI().Decision(artifactID, props.ApprovalID)
	ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(2, 0, 0, 0)).Children(func() {
		if title := strings.TrimSpace(props.Title); title != "" && title != cardTitle {
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.LineHeight(1.35))
		}
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			m.toneChip(approvalRiskLabel(props.Risk), m.riskToken(props.Risk))
			m.toneChip(approvalStatusLabel(props.Status, previewed, hasPreview), m.statusToken(props.Status, previewed, hasPreview))
		})
		if summary := strings.TrimSpace(props.Summary); summary != "" {
			ui.Text(summary).Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		if props.Status != protocol.ApprovalStatusPending {
			return
		}
		if pending {
			// The line takes the place the two controls held, so the state of
			// the decision never moves away from where the tap happened, and
			// it grows past the touch target instead of clipping its text.
			ui.Box().Style(s.Width(s.Fill), s.MinHeight(44), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Sending your decision...").Style(
					s.FontSize(13), s.MaxLines(2), s.TextColor(m.tok(app.TokenTextSecondary)),
				)
			})
			return
		}
		ui.Show(func() bool { return !m.link.Get().Online }, func() {
			ui.Text("Reconnect and review this request before deciding.").Style(s.FontSize(15), s.TextColor(m.dangerInk))
		})
		nodeID, approvalID := node.ID, props.ApprovalID
		// The tablet stage pairs the two decisions as compact natural width
		// buttons at the right of the card, as the desktop Studio does, so a
		// decision never stretches into a full width block.
		compact := isTabletWidth()
		rowStyle := []s.Attr{s.Width(s.Fill), s.Gap(10)}
		rejectStyle := []s.Attr{s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .38)), s.Background(m.tint(app.TokenSignalRed, .08)), s.TextColor(m.dangerInk)}
		approveStyle := []s.Attr{s.FontWeight(s.Semibold), s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.onFill(app.TokenAccentHoney))}
		if compact {
			rowStyle = append(rowStyle, s.Align(s.Center), s.Justify(s.End))
			rejectStyle = append(rejectStyle, s.MinHeight(32), s.Padding(0, 16), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap())
			approveStyle = append(approveStyle, s.MinHeight(32), s.Padding(0, 16), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap())
		} else {
			rejectStyle = append(rejectStyle, touchTarget(), s.Grow(1), s.Basis(0))
			approveStyle = append(approveStyle, touchTarget(), s.Grow(1), s.Basis(0))
		}
		ui.Row().Style(rowStyle...).Children(func() {
			reject := ui.Button("Reject").Label("GenUI reject " + approvalID + " " + artifactID).Style(rejectStyle...)
			reject.Disabled(func() bool { return !m.link.Get().Online }).OnClick(func() {
				m.decideGenUI(artifactID, nodeID, approvalID, protocol.ApprovalStatusRejected)
			})
			approve := ui.PrimaryButton("Approve").Label("GenUI approve " + approvalID + " " + artifactID).Style(approveStyle...)
			approve.Disabled(func() bool { return !m.link.Get().Online }).OnClick(func() {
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

// toneChip renders a lightweight semantic label chip without heavy borders.
func (m *Model) toneChip(label string, token app.Token) {
	if strings.TrimSpace(label) == "" {
		return
	}
	ui.Text(label).Style(
		s.FontSize(11), s.FontWeight(s.Medium), s.Padding(3, 9), s.Radius(mobileCornerPill), s.SingleLine(true),
		s.Background(m.tint(token, .14)), s.TextColor(m.tok(app.TokenTextPrimary)),
	)
}

// genuiActionHint prints what a locked control is doing, directly beside it.
// The notice banner of the screen sits above the card, so a pending action is
// never announced there alone.
func (m *Model) genuiActionHint(text string) {
	ui.Text(text).Style(
		s.FontSize(12), s.LineHeight(1.35), s.MaxLines(2), s.Grow(1), s.MinWidth(0),
		s.TextColor(m.tok(app.TokenTextSecondary)),
	)
}

// genuiForm returns the input signals of one form node, creating them on first
// render. The signals live on the model, so a revision that repaints the card
// never wipes a half filled form.
func (m *Model) genuiForm(artifactID, nodeID string) *genuiForm {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	return m.genuiNodeState(artifactID, nodeID)
}

// genuiForm holds the screen local state of one rendered node: the input
// signals of a form, the fold of a diff view and the tab a tab node shows. The
// state lives on the model, so a revision that repaints the card never wipes a
// half filled form, closes a diff the operator opened or moves a tab back.
type genuiForm struct {
	fields map[string]*ui.Signal[string]
	// expanded reports whether the operator opened a folded node.
	expanded bool
	// activeTab is the tab a tabs node shows, and tabPicked reports whether
	// the operator chose it, so the index the broker published seeds the
	// screen exactly once.
	activeTab int
	tabPicked bool
}

// genuiNodeState returns the state of one node, creating it on first render.
// The caller holds genuiMu.
func (m *Model) genuiNodeState(artifactID, nodeID string) *genuiForm {
	if m.genuiForms == nil {
		m.genuiForms = map[string]*genuiForm{}
	}
	key := artifactID + "/" + nodeID
	state, ok := m.genuiForms[key]
	if !ok {
		state = &genuiForm{fields: map[string]*ui.Signal[string]{}}
		m.genuiForms[key] = state
	}
	return state
}

// genuiNodeOpen reports whether the operator unfolded the body of one node.
func (m *Model) genuiNodeOpen(artifactID, nodeID string) bool {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	state, ok := m.genuiForms[artifactID+"/"+nodeID]
	return ok && state.expanded
}

// toggleGenuiNodeOpen folds or unfolds the body of one node.
func (m *Model) toggleGenuiNodeOpen(artifactID, nodeID string) {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	state := m.genuiNodeState(artifactID, nodeID)
	state.expanded = !state.expanded
}

// genuiNodeTab returns the tab one tabs node shows, seeded with the index the
// broker published until the operator picks one.
func (m *Model) genuiNodeTab(artifactID, nodeID string, published, count int) int {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	if count <= 0 {
		return 0
	}
	state := m.genuiNodeState(artifactID, nodeID)
	if !state.tabPicked {
		active := published
		if active < 0 || active >= count {
			active = 0
		}
		state.activeTab = active
	}
	if state.activeTab < 0 || state.activeTab >= count {
		state.activeTab = 0
	}
	return state.activeTab
}

// selectGenuiNodeTab remembers the tab the operator tapped.
func (m *Model) selectGenuiNodeTab(artifactID, nodeID string, index int) {
	m.genuiMu.Lock()
	defer m.genuiMu.Unlock()
	state := m.genuiNodeState(artifactID, nodeID)
	state.activeTab = index
	state.tabPicked = true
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
	if !m.link.Peek().Online {
		return
	}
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
		return "Could not send the action. Tap again to retry."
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
		return app.TokenAccentHoney
	case protocol.ApprovalRiskLow:
		return app.TokenStatusSuccess
	default:
		return app.TokenTextMuted
	}
}

// artifactHighestPendingRisk returns the highest risk among pending approvals
// in a decision card tree so the card accent bar never contradicts a higher-risk
// approval chip rendered inside the same card.
func artifactHighestPendingRisk(node protocol.DeclarativeUINode, fallback protocol.ApprovalRisk) protocol.ApprovalRisk {
	best := fallback
	var walk func(n protocol.DeclarativeUINode)
	walk = func(n protocol.DeclarativeUINode) {
		if n.Type == protocol.UINodeApproval {
			if props, err := genui.DecodeApproval(n); err == nil {
				if props.Status == "" || props.Status == protocol.ApprovalStatusPending {
					if approvalRiskRank(props.Risk) > approvalRiskRank(best) {
						best = props.Risk
					}
				}
			}
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(node)
	return best
}

func approvalRiskRank(risk protocol.ApprovalRisk) int {
	switch risk {
	case protocol.ApprovalRiskHigh:
		return 3
	case protocol.ApprovalRiskMedium:
		return 2
	case protocol.ApprovalRiskLow:
		return 1
	default:
		return 0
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
		return app.TokenStatusReview
	default:
		return app.TokenTextMuted
	}
}

// decisionSourceLabel names where a decision card came from: the actor that
// published it, the tier it speaks for, and the project and session it guards.
// Every part is read from the artifact itself, and a part the broker left empty
// is dropped rather than guessed.
func decisionSourceLabel(artifact protocol.UIArtifact) string {
	parts := make([]string, 0, 4)
	if owner := strings.TrimSpace(artifact.OwnerActor); owner != "" {
		parts = append(parts, "From "+owner)
	}
	if tier := strings.TrimSpace(string(artifact.OwnerTier)); tier != "" {
		parts = append(parts, tier)
	}
	if project := strings.TrimSpace(artifact.ProjectID); project != "" {
		parts = append(parts, project)
	}
	if session := strings.TrimSpace(artifact.SessionID); session != "" {
		parts = append(parts, session)
	}
	return strings.Join(parts, " · ")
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
	return "Risk unknown"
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
	if strings.TrimSpace(string(status)) == "" {
		return ""
	}
	// A status this build does not know still reads as words: the token the
	// broker sent never reaches the operator.
	return "Status unknown"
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

// fieldTitle labels a form field. A field the broker sent without a label is
// named by the readable words of its identifier instead of the identifier
// itself, so the operator never reads "deploy_target" on a control.
func fieldTitle(field genui.Field) string {
	if title := strings.TrimSpace(field.Label); title != "" {
		return title
	}
	return readableLabel(field.Name)
}

// readableLabel turns an identifier the broker sent, such as "deploy_target",
// into the words the operator reads, "Deploy target". An identifier that
// carries no word at all stays empty, so no label is invented.
func readableLabel(name string) string {
	words := strings.FieldsFunc(strings.TrimSpace(name), func(r rune) bool {
		switch r {
		case '_', '-', '.', '/', ' ', '\t':
			return true
		}
		return false
	})
	if len(words) > 0 {
		runes := []rune(words[0])
		runes[0] = unicode.ToUpper(runes[0])
		words[0] = string(runes)
	}
	return strings.Join(words, " ")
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
