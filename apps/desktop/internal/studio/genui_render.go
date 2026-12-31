package studio

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiDensity is the layout density a GenUI surface renders at. The same
// declarative node tree paints inside an inline chat reply, a compact sidebar
// card or a full deck surface, and only the spacing and type scale change.
type genuiDensity int

const (
	// genuiDensityInline is the tightest density: an artifact embedded in a
	// reply row.
	genuiDensityInline genuiDensity = iota
	// genuiDensityCompact is the density of a sidebar or transcript card.
	genuiDensityCompact
	// genuiDensitySurface is the density of a full deck surface.
	genuiDensitySurface
)

// genuiMetrics is the resolved spacing and type scale of one density. Every
// value is a plain number: the renderer never bakes a colour, so one frame can
// swap the palette without rebuilding the tree.
type genuiMetrics struct {
	gap          float32
	blockGap     float32
	padding      float32
	radius       float32
	titleSize    float32
	bodySize     float32
	metaSize     float32
	buttonHeight float32
	diffMin      float32
	diffMax      float32
	codeMin      float32
	codeMax      float32
}

func genuiMetricsFor(density genuiDensity) genuiMetrics {
	switch density {
	case genuiDensityInline:
		return genuiMetrics{
			gap: 8, blockGap: 8, padding: 8, radius: cornerControl,
			titleSize: 14, bodySize: 13, metaSize: 11, buttonHeight: 32,
			diffMin: 96, diffMax: 224, codeMin: 48, codeMax: 160,
		}
	case genuiDensityCompact:
		return genuiMetrics{
			gap: 12, blockGap: 8, padding: 12, radius: cornerControl,
			titleSize: 14, bodySize: 13, metaSize: 11, buttonHeight: 32,
			diffMin: 96, diffMax: 240, codeMin: 60, codeMax: 200,
		}
	default:
		return genuiMetrics{
			gap: 16, blockGap: 12, padding: 16, radius: cornerControl,
			titleSize: 15, bodySize: 13, metaSize: 11, buttonHeight: 32,
			diffMin: 120, diffMax: 320, codeMin: 60, codeMax: 240,
		}
	}
}

// genuiActionKind names the interaction a rendered node raised.
type genuiActionKind string

const (
	// genuiActionClick is a button click, including an approval decision.
	genuiActionClick genuiActionKind = "click"
	// genuiActionSubmit is a form submission carrying the field values read
	// from the artifact's component state.
	genuiActionSubmit genuiActionKind = "submit"
)

// genuiAction is one interaction the shared renderer hands to its host. The
// renderer itself never talks to the daemon: the surface that owns the artifact
// decides how the action is dispatched.
type genuiAction struct {
	Kind     genuiActionKind
	NodeID   string
	ActionID string
	Values   map[string]string
	// ApprovalID is the approval the action decides, read from the approval
	// node's props by the renderer. It is the only thing that names an
	// approval lock scope or a decision to roll back: Values carries what the
	// user typed into a form, so a field the user named approvalId must never
	// be mistaken for an approval.
	ApprovalID string
}

// genuiRender paints one artifact's declarative tree with native MyGo elements.
// It is the shared component layer: the plugin surface renders through it today
// and the transcript and deck surfaces render through it next.
type genuiRender struct {
	m          *Model
	artifactID string
	density    genuiDensity
	metrics    genuiMetrics
	state      *genuiArtifactState
	dispatch   func(genuiAction)
}

// newGenUIRender builds the renderer of one artifact at one density. store is
// the component-state container that keeps form drafts, tab selection and
// approval decisions alive across re-renders; dispatch receives every action a
// node raised.
func (m *Model) newGenUIRender(artifactID string, density genuiDensity, store *genuiArtifactState, dispatch func(genuiAction)) *genuiRender {
	if store == nil {
		store = newGenUIArtifactState()
	}
	return &genuiRender{
		m:          m,
		artifactID: artifactID,
		density:    density,
		metrics:    genuiMetricsFor(density),
		state:      store,
		dispatch:   dispatch,
	}
}

// node renders one node, degrading only that node when its own props are broken
// so the rest of the artifact keeps rendering.
func (g *genuiRender) node(node *pluginui.Node) {
	if node == nil {
		return
	}
	if problem := genuiNodeProblem(node); problem != nil {
		g.degradedNode(node, problem)
		return
	}
	switch node.Type {
	case protocol.UINodeStack:
		g.stackNode(node)
	case protocol.UINodeSplit:
		g.splitNode(node)
	case protocol.UINodeList:
		g.listNode(node)
	case protocol.UINodeTable:
		g.tableNode(node)
	case protocol.UINodeCodeView:
		g.codeViewNode(node)
	case protocol.UINodeBadge:
		g.badgeElement(node.Text, node.Token)
	case protocol.UINodeButton:
		g.buttonNode(node)
	case protocol.UINodeForm:
		g.formNode(node)
	case protocol.UINodeHexCanvas:
		g.hexCanvasNode(node)
	case protocol.UINodeMarkdown:
		g.markdownNode(node)
	case protocol.UINodeCallout:
		g.calloutNode(node)
	case protocol.UINodeMetric:
		g.metricNode(node)
	case protocol.UINodeProgress:
		g.progressNode(node)
	case protocol.UINodeDiffView:
		g.diffViewNode(node)
	case protocol.UINodeApproval:
		g.approvalNode(node)
	case protocol.UINodeTabs:
		g.tabsNode(node)
	default:
		g.degradedNode(node, genuiProblem(genuiProblemUnsupported, "node type %q has no renderer", node.Type))
	}
}

// block renders one node on a line of its own. A badge or a button there is as
// wide as its word, however wide the card is.
func (g *genuiRender) block(node *pluginui.Node) {
	if node != nil && (node.Type == protocol.UINodeBadge || node.Type == protocol.UINodeButton) {
		ui.Row().Children(func() { g.node(node) })
		return
	}
	g.node(node)
}

// degradedNode paints the fail-closed replacement of one broken node: a single
// bordered row naming the node and the category of its problem, with no emoji
// and no colour literal outside the palette.
//
// It deliberately shows neither the offending prop value nor the detailed
// message: a message can quote a path or a tone the host sent, and a degraded
// summary must never paint host-controlled text the rest of the tree filtered
// out.
func (g *genuiRender) degradedNode(node *pluginui.Node, problem error) {
	m := g.m
	ui.Column().Label("GenUI node unavailable").Style(
		s.Width(s.Fill), s.Padding(g.metrics.padding), s.Gap(4), s.Radius(g.metrics.radius),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
	).Children(func() {
		ui.Text(m.tf("%s is unavailable", genuiNodeLabel(node))).Style(
			m.uiText(g.metrics.metaSize, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("signalRed"))),
		)
		ui.Text(string(genuiProblemKindOf(problem))).Style(
			m.uiText(g.metrics.metaSize, s.SingleLine(false), s.TextColor(m.tok("textSecondary"))),
		)
	})
}

// genuiProblemKind classifies a per-node render problem. The kind is the only
// part of a problem the window shows, so it is a fixed, safe label.
type genuiProblemKind string

const (
	// genuiProblemInvalidProps is a node whose own props are incomplete or
	// outside their declared range.
	genuiProblemInvalidProps genuiProblemKind = "invalid props"
	// genuiProblemUnsupported is a node asking for something this renderer
	// version does not implement.
	genuiProblemUnsupported genuiProblemKind = "unsupported"
)

// genuiNodeProblemError is one per-node render problem: kind is the safe label
// the degraded summary shows, message is the detailed reason that stays
// internal.
type genuiNodeProblemError struct {
	kind    genuiProblemKind
	message string
}

// Error implements error.
func (e *genuiNodeProblemError) Error() string { return e.message }

// genuiProblem builds a per-node render problem of one kind.
func genuiProblem(kind genuiProblemKind, format string, args ...any) error {
	return &genuiNodeProblemError{kind: kind, message: fmt.Sprintf(format, args...)}
}

// genuiProblemKindOf reduces a render problem to the category label the degraded
// summary shows. An untagged problem is treated as invalid props, the
// fail-closed reading of "this node cannot be rendered as asked".
func genuiProblemKindOf(err error) genuiProblemKind {
	var tagged *genuiNodeProblemError
	if errors.As(err, &tagged) {
		return tagged.kind
	}
	return genuiProblemInvalidProps
}

// genuiNodeLabel names a node in a degraded summary without inventing content.
func genuiNodeLabel(node *pluginui.Node) string {
	if node == nil {
		return "Node"
	}
	id := strings.TrimSpace(node.ID)
	if id == "" {
		return fmt.Sprintf("Node (%s)", node.Type)
	}
	return fmt.Sprintf("Node %s (%s)", id, node.Type)
}

func (g *genuiRender) stackNode(node *pluginui.Node) {
	m := g.m
	gap := g.gapFor(node.Props.Gap, g.metrics.gap)
	align := pluginAlign(node.Props.Align)
	var container ui.Element
	if node.Props.Direction == "horizontal" {
		container = ui.Row().Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
	} else {
		container = ui.Column().Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
	}
	container.Children(func() {
		if node.Text != "" {
			ui.Text(node.Text).Style(
				m.uiText(g.metrics.titleSize, s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary"))),
			)
		}
		for i := range node.Children {
			if node.Props.Direction == "horizontal" {
				g.node(&node.Children[i])
			} else {
				g.block(&node.Children[i])
			}
		}
	})
}

func (g *genuiRender) splitNode(node *pluginui.Node) {
	gap := g.gapFor(node.Props.Gap, g.metrics.gap)
	var container ui.Element
	if node.Props.Orientation == "vertical" {
		container = ui.Column().Style(s.Width(s.Fill), s.Gap(gap))
	} else {
		container = ui.Row().Style(s.Width(s.Fill), s.Gap(gap))
	}
	ratio := node.Props.Ratio
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	container.Children(func() {
		for i := range node.Children {
			child := &node.Children[i]
			weight := float32(1)
			if len(node.Children) == 2 {
				if i == 0 {
					weight = float32(ratio * 100)
				} else {
					weight = float32((1 - ratio) * 100)
				}
			}
			ui.Box().Style(s.Grow(weight), s.Basis(0), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				g.block(child)
			})
		}
	})
}

func (g *genuiRender) listNode(node *pluginui.Node) {
	m := g.m
	gap := g.gapFor(node.Props.Gap, g.metrics.gap*0.75)
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		if node.Text != "" {
			ui.Text(node.Text).Style(m.sectionLabel(), s.TextColor(m.tok("textMuted")))
		}
		for i := range node.Children {
			g.block(&node.Children[i])
		}
	})
}

func (g *genuiRender) tableNode(node *pluginui.Node) {
	m := g.m
	rowPad := g.metrics.padding * 0.6
	ui.Column().Style(
		s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(rowPad, 0), s.Gap(8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			for _, col := range node.Props.Columns {
				ui.Text(col.Title).Style(
					m.metaText(), s.FontWeight(s.Semibold), s.Grow(1), s.Basis(0), s.MinWidth(0),
					s.TextAlign(pluginTextAlign(col.Align)), s.TextColor(m.tok("textPrimary")),
				)
			}
		})
		for _, row := range node.Props.Rows {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(rowPad, 0), s.Gap(8),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
			).Children(func() {
				for _, col := range node.Props.Columns {
					ui.Text(row.Cells[col.Key]).Style(
						m.uiText(g.metrics.bodySize, s.SingleLine(false), s.Grow(1), s.Basis(0), s.MinWidth(0),
							s.TextAlign(pluginTextAlign(col.Align)), s.TextColor(m.tok("textSecondary"))),
					)
				}
			})
		}
	})
}

func (g *genuiRender) codeViewNode(node *pluginui.Node) {
	m := g.m
	buf := codeBuffer(strings.Join(node.Props.Lines, "\n"), node.Props.Language)
	pal := m.pal.Peek()
	theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
	theme.Background = pal.Canvas
	h := float32(len(node.Props.Lines)*18 + 16)
	if h < g.metrics.codeMin {
		h = g.metrics.codeMin
	}
	if h > g.metrics.codeMax {
		h = g.metrics.codeMax
	}
	ui.Box().Style(
		s.Width(s.Fill), s.Height(h), s.Radius(g.metrics.radius), s.Overflow(s.Clip),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		editor.View(&editor.State{Buffer: buf, ReadOnly: true, SoftWrap: true, Theme: theme, Label: node.ID, Font: m.editorFont()}).Style(s.Width(s.Fill), s.Height(s.Fill))
	})
}

// badgeElement paints one toned badge. token is a palette token name; an empty
// token falls back to secondary text so a badge never invents a colour.
func (g *genuiRender) badgeElement(label string, token string) {
	if token == "" {
		token = pluginui.TokenTextMuted
	}
	ui.Row().Style(
		s.MaxWidth(s.Percent(100)), s.Padding(3, 10), s.Radius(cornerPill),
		s.Background(g.m.chipFill(token)),
	).Children(func() {
		ui.Text(label).Style(g.m.metaText(), s.FontWeight(s.Semibold), s.TextColor(g.m.tok("textPrimary")))
	})
}

func (g *genuiRender) buttonNode(node *pluginui.Node) {
	m := g.m
	nodeID := node.ID
	// A button whose click is still in flight stays disabled until the host
	// answers, so the same action cannot be dispatched twice.
	enabled := node.Props.Enabled && !g.pending(genuiClickScope(node.ID))
	fg := "textPrimary"
	bg := "bgElevated"
	border := "borderDefault"
	switch node.Props.Variant {
	case "primary":
		bg = "accentHoney"
		border = "accentHoney"
	case "danger":
		fg = "signalRed"
		border = "signalRed"
	case "ghost":
		bg = "bgSurface"
		border = "borderHairline"
	}
	btn := asButton(ui.Row()).Disabled(!enabled).DimDisabled(false).Label(node.Text).Style(
		s.MinHeight(g.metrics.buttonHeight), s.MaxWidth(s.Percent(100)), s.Padding(4, 12), s.Radius(g.metrics.radius), s.Align(s.Center), s.Justify(s.Center),
		s.Background(m.tok(bg)), s.BorderWidth(1), s.BorderColor(m.tok(border)),
		s.Cursor(s.CursorPointer),
		s.Opacity(func() float32 {
			if enabled {
				return 1
			}
			return 0.5
		}()),
	).OnClick(func() {
		g.dispatchAction(genuiAction{Kind: genuiActionClick, NodeID: nodeID, ActionID: node.ActionID})
	})
	if enabled {
		m.hoverFill(btn, g.metrics.radius)
	}
	btn.Children(func() {
		ui.Text(node.Text).Style(m.uiText(g.metrics.bodySize, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.buttonInk(bg, fg))))
	})
}

func (g *genuiRender) formNode(node *pluginui.Node) {
	m := g.m
	form := g.state.Form(node)
	scope := genuiFormScope(node.ID)
	locked := g.pending(scope)
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(g.metrics.gap),
	).Children(func() {
		if node.Text != "" {
			ui.Text(node.Text).Style(
				m.uiText(g.metrics.titleSize, s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary"))),
			)
		}
		for _, field := range node.Props.Fields {
			f := field
			label := f.Label
			if label == "" {
				label = f.Name
			}
			if f.Required {
				label += " *"
			}
			switch f.Kind {
			case pluginui.FieldCheckbox:
				ui.Checkbox(form.Check(f.Name, f.Value == "true"), label)
			case pluginui.FieldSelect:
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					opts := make([]string, len(f.Options))
					for i, opt := range f.Options {
						opts[i] = opt.Value
					}
					ui.Select(form.Text(f.Name, formFieldDefault(f)), opts).Label("Field " + f.Name).Style(s.Width(s.Fill))
				})
			default:
				field := form.Text(f.Name, formFieldDefault(f))
				// A form field is a text input of the conversation: typing in
				// it cools the Intellect down as a form, so no automatic
				// follow takes the card, and the answer being written, away.
				m.watchIntellectFieldInput(field, intellect.FocusForm)
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					ui.TextInput(field).Placeholder(f.Placeholder).Label("Field " + f.Name).Style(s.Width(s.Fill))
				})
			}
		}
		submitLabel := node.Props.SubmitLabel
		if submitLabel == "" {
			submitLabel = "Submit"
		}
		submitNode := node
		pill := m.textButton(submitLabel, func() bool { return !locked }, func() {
			if locked {
				return
			}
			g.dispatchAction(genuiAction{
				Kind:   genuiActionSubmit,
				NodeID: submitNode.ID,
				Values: form.Values(submitNode),
			})
		}).Label(submitLabel)
		pill.Style(s.Opacity(func() float32 {
			if g.pending(scope) {
				return 0.5
			}
			return 1
		}()))
	})
}

func (g *genuiRender) hexCanvasNode(node *pluginui.Node) {
	m := g.m
	tiles := node.Props.Tiles
	height := float32(200)
	if g.density == genuiDensityInline {
		height = 140
	}
	if g.density == genuiDensityCompact {
		height = 170
	}
	ui.Box().Label(node.ID).Style(
		s.Width(s.Fill), s.Height(height), s.Radius(g.metrics.radius),
		s.Background(m.tok("bgCanvas")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		const hexR = float32(28)
		sqrt3 := float32(math.Sqrt(3))
		for _, tile := range tiles {
			px := cx + hexR*sqrt3*(float32(tile.Q)+float32(tile.R)/2)
			py := cy + hexR*1.5*float32(tile.R)
			var path ui.Path
			for k := 0; k < 6; k++ {
				angle := float64(60*k-30) * math.Pi / 180
				vx := px + hexR*0.92*float32(math.Cos(angle))
				vy := py + hexR*0.92*float32(math.Sin(angle))
				if k == 0 {
					path.MoveTo(vx, vy)
				} else {
					path.LineTo(vx, vy)
				}
			}
			path.Close()
			fill := pal.Token(tile.Token)
			p.FillPath(&path, fill.Alpha(0.28))
			stroke := pal.Border
			if tile.WorkID != "" && tile.WorkID == node.Props.SelectedWorkID {
				stroke = pal.Honey
			}
			p.StrokePath(&path, 1.5, stroke)
			if tile.Label != "" {
				layout := p.ShapeText(tile.Label, m.uiConstText(11, s.SingleLine(true)), hexR*1.6)
				p.Text(layout, px-layout.Width/2, py-layout.Height/2, pal.Text)
			}
		}
	})
}

// markdownNode reuses the studio Markdown renderer, so a GenUI markdown block
// is drawn by exactly the code the browser preview draws.
func (g *genuiRender) markdownNode(node *pluginui.Node) {
	g.m.markdownColumn(node.Props.Content, g.metrics.blockGap)
}

func (g *genuiRender) calloutNode(node *pluginui.Node) {
	m := g.m
	token := genuiToneToken(node.Props.Tone, pluginui.TokenStatusReview)
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(g.metrics.gap*0.6),
	).Children(func() {
		if node.Props.Title != "" {
			ui.Text(node.Props.Title).Style(
				m.uiText(g.metrics.titleSize, s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok(token))),
			)
		}
		for i := range node.Children {
			g.block(&node.Children[i])
		}
	})
}

func (g *genuiRender) metricNode(node *pluginui.Node) {
	m := g.m
	props := node.Props
	valueToken := pluginui.TokenTextPrimary
	if props.Tone != "" {
		valueToken = genuiToneToken(props.Tone, valueToken)
	}
	deltaToken := pluginui.TokenTextMuted
	switch props.Trend {
	case protocol.UIMetricTrendUp:
		deltaToken = pluginui.TokenStatusOK
	case protocol.UIMetricTrendDown:
		deltaToken = pluginui.TokenSignalRed
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Text(props.Label).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
			ui.Text(props.Value).Style(
				m.uiText(g.metrics.titleSize*1.6, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(valueToken))),
			)
			if props.Unit != "" {
				ui.Text(props.Unit).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
			}
			if added, removed, ok := strings.Cut(props.Delta, "/-"); ok && strings.HasPrefix(added, "+") && removed != "" {
				ui.Spacer()
				ui.Text(added).Style(m.bodyText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("statusSuccess")))
				ui.Text("-"+removed).Style(m.bodyText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
			} else if props.Delta != "" {
				ui.Text(props.Delta).Style(
					m.uiText(g.metrics.metaSize, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(deltaToken))),
				)
			}
		})
	})
}

func (g *genuiRender) progressNode(node *pluginui.Node) {
	m := g.m
	props := node.Props
	percent := props.Percent
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	fillToken := pluginui.TokenTrackFill
	if props.Tone != "" {
		fillToken = genuiToneToken(props.Tone, fillToken)
	}
	ui.Column().Label(node.ID+" progress").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if props.Label != "" {
				ui.Text(props.Label).Style(
					m.uiText(g.metrics.bodySize, s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary"))),
				)
			}
			ui.Text(strconv.FormatFloat(percent, 'f', -1, 64) + "%").Style(
				m.uiText(g.metrics.metaSize, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(fillToken))),
			)
		})
		markers := append([]float64(nil), props.Markers...)
		ui.Box().Label(node.ID+" track").Style(s.Width(s.Fill), s.Height(8), s.Radius(4)).Draw(func(p *ui.Painter, r ui.Rect) {
			pal := m.pal.Peek()
			p.Fill(r, pal.Token(pluginui.TokenTrackBg), 4)
			if percent > 0 {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * float32(percent/100), H: r.H}, pal.Token(fillToken), 4)
			}
			for _, marker := range markers {
				if marker <= 0 || marker >= 100 {
					continue
				}
				x := r.X + r.W*float32(marker/100) - 0.75
				p.Fill(ui.Rect{X: x, Y: r.Y, W: 1.5, H: r.H}, pal.Border, 0)
			}
		})
	})
}

// diffViewNode reuses the MyGo diff viewer, the same widget the deck shows a
// change with.
func (g *genuiRender) diffViewNode(node *pluginui.Node) {
	m := g.m
	props := node.Props
	language := languageForPath(props.Path)
	if props.Language != "" {
		if named := languageNamed(props.Language); named != nil {
			language = named
		}
	}
	before, after := editor.NewBuffer(props.OldText), editor.NewBuffer(props.NewText)
	before.SetLanguage(language)
	after.SetLanguage(language)
	pal := m.pal.Peek()
	theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
	theme.Background = pal.Canvas
	font := m.editorFont()
	state := &editor.DiffState{
		Old: before, New: after, Theme: theme,
		Font: font, Wrap: true,
	}
	if props.Layout != protocol.UIDiffLayoutSplit {
		state.Layout = editor.DiffUnified
	} else {
		state.Layout = editor.DiffSplit
	}
	lineHeight := float32(18)
	if font.Size > 0 {
		lineHeight = font.Size * 1.45
	}
	lines := strings.Count(props.OldText, "\n") + strings.Count(props.NewText, "\n") + 2
	height := float32(lines)*lineHeight + 24
	if height < g.metrics.diffMin {
		height = g.metrics.diffMin
	}
	if height > g.metrics.diffMax {
		height = g.metrics.diffMax
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(props.Path).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary"))).TooltipTruncated()
			if props.Layout == protocol.UIDiffLayoutSplit {
				ui.Text("SPLIT").Style(m.sectionLabel(), s.Padding(2, 8), s.Radius(cornerPill), s.Background(m.tok("bgActive")), s.TextColor(m.tok("textMuted")))
			} else {
				ui.Text("UNIFIED").Style(m.sectionLabel(), s.Padding(2, 8), s.Radius(cornerPill), s.Background(m.tok("bgActive")), s.TextColor(m.tok("textMuted")))
			}
		})
		ui.Box().Style(
			s.Width(s.Fill), s.Height(height), s.Padding(4, 8, 4, 0), s.Background(m.tok("bgCanvas")), s.Radius(g.metrics.radius), s.Overflow(s.Clip),
		).Children(func() {
			editor.DiffView(state).Label(node.ID+" diff").Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

// approvalNode paints an approval card. While the approval is pending it
// offers the approve and reject actions; once it is decided, whatever decided
// it (the host patch or the user's own click), it shows the result and the
// buttons stay disabled.
func (g *genuiRender) approvalNode(node *pluginui.Node) {
	m := g.m
	props := node.Props
	status := props.Status
	switch {
	case props.Status == protocol.ApprovalStatusPending:
		// A local decision only previews the outcome while the host still
		// reports the approval pending.
		if decided, ok := g.decision(props.ApprovalID); ok {
			status = decided
		}
	case g.state != nil:
		// The host decided: its status (approved, rejected, expired or
		// cancelled) is the authority, so the local decision is dropped and the
		// card reads from the host again.
		g.state.ClearDecision(props.ApprovalID)
	}
	riskToken, riskLabel := genuiApprovalRisk(props.Risk)
	statusToken, statusLabel := genuiApprovalStatusToken(status)
	scope := genuiApprovalScope(props.ApprovalID)
	decided := status != protocol.ApprovalStatusPending
	locked := g.pending(scope)
	ui.Column().Label("Approval "+props.ApprovalID).Style(
		s.Width(s.Fill), s.Gap(g.metrics.gap),
	).Children(func() {
		ui.Text(props.Title).Style(m.uiText(g.metrics.titleSize, s.FontWeight(s.Semibold), s.LineHeight(1.35), s.SingleLine(false)), s.Width(s.Fill), s.TextColor(m.tok("textPrimary")))
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			g.badgeElement(riskLabel, riskToken)
			g.badgeElement(statusLabel, statusToken)
		})
		if props.Summary != "" {
			ui.Text(props.Summary).Style(
				m.uiText(g.metrics.bodySize, s.LineHeight(1.45), s.SingleLine(false), s.TextColor(m.tok("textSecondary"))),
			)
		}
		approvalNode := node
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			g.decisionButton("Approve", "accentHoney", decideEnabled(decided, locked), func() {
				g.decide(approvalNode, protocol.ApprovalStatusApproved, props.ApproveActionID, scope)
			})
			g.decisionButton("Reject", "signalRed", decideEnabled(decided, locked), func() {
				g.decide(approvalNode, protocol.ApprovalStatusRejected, props.RejectActionID, scope)
			})
		})
		if decided {
			ui.Text(m.tf("Decision recorded: %s", statusLabel)).Style(
				m.uiText(g.metrics.metaSize, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(statusToken))),
			)
		}
	})
}

// decideEnabled reports whether a decision button accepts a click: never once
// the approval is decided, and never while a decision is already in flight.
func decideEnabled(decided, locked bool) bool {
	return !decided && !locked
}

// decide records one approval decision in the component state and dispatches
// the matching action. The optimistic lock drops a second click from the same
// render pass.
func (g *genuiRender) decide(node *pluginui.Node, status protocol.ApprovalStatus, actionID string, scope string) {
	props := node.Props
	if props.Status != protocol.ApprovalStatusPending {
		return
	}
	// A renderer built without a dispatcher has nowhere to send the decision,
	// so it never records one: recording it would paint the card as decided
	// with no host round trip to answer or clear it, leaving the approval
	// frozen on a decision nobody received. The card stays decidable instead.
	if g.state == nil || g.dispatch == nil {
		return
	}
	if _, taken := g.state.Decision(props.ApprovalID); taken {
		return
	}
	if !g.state.Begin(scope) {
		return
	}
	g.state.MarkDecided(props.ApprovalID, status)
	g.dispatchAction(genuiAction{
		Kind:       genuiActionClick,
		NodeID:     node.ID,
		ActionID:   actionID,
		ApprovalID: props.ApprovalID,
		Values: map[string]string{
			"approvalId": props.ApprovalID,
			"decision":   string(status),
		},
	})
}

// decisionButton paints one approval action button and binds onClick only when
// the button is enabled, so a decided card shows a dead control.
func (g *genuiRender) decisionButton(label string, token string, enabled bool, onClick func()) {
	m := g.m
	bg := "bgSurface"
	if token == "accentHoney" {
		bg = token
	}
	btn := asButton(ui.Row()).Disabled(!enabled).DimDisabled(false).Label(label).Style(
		s.MinHeight(g.metrics.buttonHeight), s.MaxWidth(s.Percent(100)), s.Padding(4, 12), s.Radius(g.metrics.radius), s.Align(s.Center), s.Justify(s.Center),
		s.Background(m.tok(bg)), s.BorderWidth(1), s.BorderColor(m.tok(token)),
		s.Cursor(s.CursorPointer),
		s.Opacity(func() float32 {
			if enabled {
				return 1
			}
			return 0.45
		}()),
	)
	if enabled {
		btn.OnClick(onClick)
		m.hoverFill(btn, g.metrics.radius)
	}
	btn.Children(func() {
		ui.Text(label).Style(m.uiText(g.metrics.bodySize, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.buttonInk(bg, token))))
	})
}

// tabsNode paints the tab strip and the active child. The selection lives in
// one ui.Signal[int] owned by the artifact's component state, so a patch that
// re-creates the tabs node keeps the tab the user picked.
func (g *genuiRender) tabsNode(node *pluginui.Node) {
	m := g.m
	signal := g.state.Tabs(node.ID, node.Props.ActiveIndex)
	active := signal.Peek()
	if active < 0 || active >= len(node.Props.Labels) {
		active = node.Props.ActiveIndex
		if active < 0 || active >= len(node.Props.Labels) {
			active = 0
		}
		if signal.Peek() != active {
			signal.Set(active)
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(g.metrics.gap*0.75)).Children(func() {
		tabRow().Style(
			s.Width(s.Fill), s.Gap(16), s.Wrap(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			for i, label := range node.Props.Labels {
				index := i
				m.tab(label, func() bool { return signal.Peek() == index }, func() { signal.Set(index) }).Label(label)
			}
		})
		if active >= 0 && active < len(node.Children) {
			g.block(&node.Children[active])
		}
	})
}

// dispatchAction hands one action to the host, tolerating a renderer built
// without a dispatcher (a test or a read-only preview). A caller that records
// state before dispatching must check g.dispatch itself, as decide does, so a
// renderer without one never records a decision nothing can carry.
func (g *genuiRender) dispatchAction(action genuiAction) {
	if g.dispatch == nil {
		return
	}
	g.dispatch(action)
}

// pending reports whether one optimistic lock scope is in flight. A renderer
// built without component state, as a read-only preview is, is never locked.
func (g *genuiRender) pending(scope string) bool {
	return g.state != nil && g.state.Pending(scope)
}

// decision returns the local decision of one approval, when the user already
// took one.
func (g *genuiRender) decision(approvalID string) (protocol.ApprovalStatus, bool) {
	if g.state == nil {
		return "", false
	}
	return g.state.Decision(approvalID)
}

// gapFor resolves the gap a container asks for, scaled by density and falling
// back to the density default when the node does not set one.
func (g *genuiRender) gapFor(requested int, fallback float32) float32 {
	if requested <= 0 {
		return fallback
	}
	scale := float32(1)
	switch g.density {
	case genuiDensityInline:
		scale = 0.75
	case genuiDensityCompact:
		scale = 0.9
	}
	gap := float32(requested) * scale
	if gap < 2 {
		gap = 2
	}
	return gap
}

// genuiToneToken maps a semantic tone onto a palette token.
func genuiToneToken(tone string, fallback string) string {
	switch protocol.UITone(tone) {
	case protocol.UIToneInfo:
		return pluginui.TokenStatusReview
	case protocol.UIToneAccent, protocol.UIToneWarning:
		return pluginui.TokenAccentHoney
	case protocol.UIToneSuccess:
		return pluginui.TokenStatusOK
	case protocol.UIToneDanger:
		return pluginui.TokenSignalRed
	case protocol.UIToneNeutral:
		return pluginui.TokenTextMuted
	default:
		return fallback
	}
}

// genuiApprovalRisk maps an approval risk onto its token and label.
func genuiApprovalRisk(risk protocol.ApprovalRisk) (string, string) {
	switch risk {
	case protocol.ApprovalRiskHigh:
		return pluginui.TokenSignalRed, "HIGH RISK"
	case protocol.ApprovalRiskMedium:
		return pluginui.TokenAccentHoney, "MEDIUM RISK"
	default:
		return pluginui.TokenStatusOK, "LOW RISK"
	}
}

// genuiApprovalStatusToken maps an approval status onto its token and label.
// A cancelled approval is a first class outcome: it shows its own label and an
// amber edge instead of reading as a rejection.
func genuiApprovalStatusToken(status protocol.ApprovalStatus) (string, string) {
	switch status {
	case protocol.ApprovalStatusApproved:
		return pluginui.TokenStatusOK, "APPROVED"
	case protocol.ApprovalStatusRejected:
		return pluginui.TokenSignalRed, "REJECTED"
	case protocol.ApprovalStatusCancelled:
		return pluginui.TokenAccentHoney, "CANCELLED"
	case protocol.ApprovalStatusExpired:
		return pluginui.TokenTextMuted, "EXPIRED"
	default:
		return pluginui.TokenStatusReview, "PENDING"
	}
}

// genuiNodeProblem reports what stops one node from rendering faithfully. A
// problem degrades that node alone: the rest of the artifact keeps rendering.
func genuiNodeProblem(node *pluginui.Node) error {
	props := node.Props
	switch node.Type {
	case protocol.UINodeStack:
		switch node.Props.Direction {
		case "", "vertical", "horizontal":
			return nil
		default:
			return genuiProblem(genuiProblemUnsupported, "stack direction %q is not supported", node.Props.Direction)
		}
	case protocol.UINodeSplit:
		switch node.Props.Orientation {
		case "", "horizontal", "vertical":
			return nil
		default:
			return genuiProblem(genuiProblemUnsupported, "split orientation %q is not supported", node.Props.Orientation)
		}
	case protocol.UINodeList:
		return nil
	case protocol.UINodeTable:
		if len(props.Columns) == 0 {
			return genuiProblem(genuiProblemInvalidProps, "a table needs at least one column")
		}
		return nil
	case protocol.UINodeCodeView:
		if len(props.Lines) == 0 {
			return genuiProblem(genuiProblemInvalidProps, "a codeView needs at least one line")
		}
		return nil
	case protocol.UINodeBadge:
		if strings.TrimSpace(node.Text) == "" {
			return genuiProblem(genuiProblemInvalidProps, "a badge needs text")
		}
		return nil
	case protocol.UINodeButton:
		if strings.TrimSpace(node.Text) == "" {
			return genuiProblem(genuiProblemInvalidProps, "a button needs a label")
		}
		if strings.TrimSpace(node.ActionID) == "" {
			return genuiProblem(genuiProblemInvalidProps, "a button needs an action id")
		}
		return nil
	case protocol.UINodeForm:
		if len(props.Fields) == 0 {
			return genuiProblem(genuiProblemInvalidProps, "a form needs at least one field")
		}
		return nil
	case protocol.UINodeHexCanvas:
		return nil
	case protocol.UINodeMarkdown:
		if strings.TrimSpace(props.Content) == "" {
			return genuiProblem(genuiProblemInvalidProps, "markdown content is empty")
		}
		return nil
	case protocol.UINodeCallout:
		if _, known := genuiKnownTone(props.Tone); !known {
			return genuiProblem(genuiProblemUnsupported, "callout tone %q is not a semantic tone", props.Tone)
		}
		return nil
	case protocol.UINodeMetric:
		if strings.TrimSpace(props.Label) == "" || strings.TrimSpace(props.Value) == "" {
			return genuiProblem(genuiProblemInvalidProps, "a metric needs a label and a value")
		}
		if props.Tone != "" {
			if _, known := genuiKnownTone(props.Tone); !known {
				return genuiProblem(genuiProblemUnsupported, "metric tone %q is not a semantic tone", props.Tone)
			}
		}
		switch props.Trend {
		case "", protocol.UIMetricTrendUp, protocol.UIMetricTrendDown, protocol.UIMetricTrendNeutral:
			return nil
		default:
			return genuiProblem(genuiProblemUnsupported, "metric trend %q is not supported", props.Trend)
		}
	case protocol.UINodeProgress:
		if props.Percent < 0 || props.Percent > 100 {
			return genuiProblem(genuiProblemInvalidProps, "progress percent %v is outside 0..100", props.Percent)
		}
		for _, marker := range props.Markers {
			if marker < 0 || marker > 100 {
				return genuiProblem(genuiProblemInvalidProps, "progress marker %v is outside 0..100", marker)
			}
		}
		if props.Tone != "" {
			if _, known := genuiKnownTone(props.Tone); !known {
				return genuiProblem(genuiProblemUnsupported, "progress tone %q is not a semantic tone", props.Tone)
			}
		}
		return nil
	case protocol.UINodeDiffView:
		if err := pluginui.ValidateAssetPath("props.path", props.Path); err != nil {
			return genuiProblem(genuiProblemInvalidProps, "diffView path %q is not a safe relative path", props.Path)
		}
		switch props.Layout {
		case "", protocol.UIDiffLayoutUnified, protocol.UIDiffLayoutSplit:
			return nil
		default:
			return genuiProblem(genuiProblemUnsupported, "diffView layout %q is not supported", props.Layout)
		}
	case protocol.UINodeApproval:
		if strings.TrimSpace(props.ApprovalID) == "" {
			return genuiProblem(genuiProblemInvalidProps, "an approval needs an approval id")
		}
		if strings.TrimSpace(props.Title) == "" {
			return genuiProblem(genuiProblemInvalidProps, "an approval needs a title")
		}
		switch props.Risk {
		case protocol.ApprovalRiskLow, protocol.ApprovalRiskMedium, protocol.ApprovalRiskHigh:
		default:
			return genuiProblem(genuiProblemUnsupported, "approval risk %q is not supported", props.Risk)
		}
		switch props.Status {
		case protocol.ApprovalStatusPending, protocol.ApprovalStatusApproved, protocol.ApprovalStatusRejected,
			protocol.ApprovalStatusCancelled, protocol.ApprovalStatusExpired:
			return nil
		default:
			return genuiProblem(genuiProblemUnsupported, "approval status %q is not supported", props.Status)
		}
	case protocol.UINodeTabs:
		if len(props.Labels) == 0 {
			return genuiProblem(genuiProblemInvalidProps, "tabs need at least one label")
		}
		if len(props.Labels) != len(node.Children) {
			return genuiProblem(genuiProblemInvalidProps, "tabs declare %d labels for %d children", len(props.Labels), len(node.Children))
		}
		return nil
	default:
		return genuiProblem(genuiProblemUnsupported, "node type %q has no renderer", node.Type)
	}
}

// genuiKnownTone reports whether a tone names one of the palette semantics.
func genuiKnownTone(tone string) (protocol.UITone, bool) {
	switch protocol.UITone(tone) {
	case protocol.UIToneInfo, protocol.UIToneAccent, protocol.UIToneSuccess,
		protocol.UIToneWarning, protocol.UIToneDanger, protocol.UIToneNeutral:
		return protocol.UITone(tone), true
	default:
		return "", false
	}
}

func pluginAlign(align string) s.Alignment {
	switch align {
	case "start":
		return s.Start
	case "center":
		return s.Center
	case "end":
		return s.End
	default:
		return s.Stretch
	}
}

func pluginTextAlign(align string) s.Alignment {
	switch align {
	case "center":
		return s.Center
	case "end":
		return s.End
	default:
		return s.Start
	}
}
