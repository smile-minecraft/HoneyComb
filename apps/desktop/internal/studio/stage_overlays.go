package studio

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// overlayMargin is the gap a native stage overlay keeps from the canvas edges.
// A popover anchored to a card that sits near an edge is clamped inside the
// canvas with this much room to spare, so every control in it stays inside the
// rectangle the pointer can reach on any font metric.
const overlayMargin = 12

// hexPopoverGenuiHeight is the scroll budget reserved for the WorkBee's compact
// GenUI block below the popover header and metadata rows.
const hexPopoverGenuiHeight = 220

// hexPopoverChrome accounts for the native popover title bar, padding, spacing
// and optional Agent row beyond the raw canvas card height.
const hexPopoverChrome = 72

// stageCanvasBounds returns the stage rectangle in canvas coordinates: the
// origin paintStage offsets every draw command by, and the size the controller
// lays the map and the board out in. The origin is the one the last painted
// frame measured - paintStage records why it can only come from there.
func (m *Model) stageCanvasBounds() stage.Rect {
	bounds := m.shell.Stage().Bounds()
	return stage.Rect{
		X:      float64(m.stageOffset.X),
		Y:      float64(m.stageOffset.Y),
		Width:  bounds.Width,
		Height: bounds.Height,
	}
}

// offsetStageRect moves a stage rectangle into canvas coordinates.
func offsetStageRect(rect stage.Rect, offset ui.Point) stage.Rect {
	rect.X += float64(offset.X)
	rect.Y += float64(offset.Y)
	return rect
}

// placeStageOverlay fits a native overlay onto the stage canvas. carry is the
// rectangle the overlay is anchored to - the card of the hex map, or the drawer
// slot of the board - and maxHeight the tallest its content may grow. The
// overlay keeps overlayMargin from every edge, so a popover anchored near one
// edge of the canvas still lands where the pointer can click it.
func placeStageOverlay(canvas, carry stage.Rect, maxHeight float64) stage.Rect {
	width := math.Min(carry.Width, math.Max(0, canvas.Width-2*overlayMargin))
	height := math.Min(maxHeight, math.Max(0, canvas.Height-2*overlayMargin))
	if width <= 0 || height <= 0 {
		return stage.Rect{X: canvas.X, Y: canvas.Y}
	}
	return stage.Rect{
		X:      clampOverlayCoord(carry.X, canvas.X+overlayMargin, canvas.X+canvas.Width-overlayMargin-width),
		Y:      clampOverlayCoord(carry.Y, canvas.Y+overlayMargin, canvas.Y+canvas.Height-overlayMargin-height),
		Width:  width,
		Height: height,
	}
}

// clampOverlayCoord keeps one overlay coordinate inside the span it may use. A
// span with no room left collapses to its low end instead of turning negative.
func clampOverlayCoord(value, low, high float64) float64 {
	if high < low {
		high = low
	}
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// overlayHolds reports whether a canvas point falls inside an overlay rectangle.
func overlayHolds(rect stage.Rect, x, y float32) bool {
	if rect.Width <= 0 || rect.Height <= 0 {
		return false
	}
	px, py := float64(x), float64(y)
	return px >= rect.X && px <= rect.X+rect.Width && py >= rect.Y && py <= rect.Y+rect.Height
}

// stageOverlaysView draws the native overlays that float above the stage
// canvas. The canvas keeps painting the map, the board and the chrome; every
// overlay here is a MyGo widget over the same rectangle, so it inherits the
// theme hot swap, uses the semantic theme tokens and needs no second canvas
// layer.
//
// There is at most one overlay of each kind: one floating popover for the hex
// info card, one Inspector for the board and one spot widget for the command
// palette. A press on the blank stage or Escape closes them through the same
// controllers that opened them.
func (m *Model) stageOverlaysView() {
	ui.Dynamic(func() {
		shell := m.read()
		m.pal.Get()
		controller := shell.Stage()
		switch controller.View() {
		case stage.ViewHexMap:
			m.stageCardPopover(controller)
		case stage.ViewKanban:
			m.stageInspectorView(controller)
			m.taskComposerView()
		}
		m.stageSpotWidgetView()
	})
}

// stageOverlayPress reports whether a canvas press belongs to a native overlay:
// a press inside a panel is swallowed, and a press on the blank canvas closes
// the top most overlay instead of reaching the controller under it.
func (m *Model) stageOverlayPress(x, y float32) bool {
	if rect, open := m.taskComposerRect(); open {
		if !overlayHolds(rect, x, y) {
			m.closeTaskComposer()
		}
		return true
	}
	if rect, open := m.spotWidgetRect(); open {
		if !overlayHolds(rect, x, y) {
			m.spotWidgetID.Set("")
			m.refresh()
		}
		return true
	}
	// The details card floats over the board as a popup: a press on the card
	// belongs to it, and a press anywhere else on the board closes it without
	// reaching the column under the press.
	if rect, open := m.inspectorRect(); open {
		if !overlayHolds(rect, x, y) {
			m.clearInspector()
		}
		return true
	}
	// The hex popover sits on top of the card the map controller resolved. A
	// press inside the panel it painted must not reach the map, which would
	// read it as a press outside the card and clear the selection the popover
	// shows.
	if m.hexPopoverHolds(x, y) {
		return true
	}
	return false
}

// hexPopoverHolds reports whether a canvas press lands on the hex popover the
// last frame painted. It measures the panel itself rather than the rectangle
// the layout reserves for the tallest card: that reserve is empty space over
// the tiles of the map, and a press on a tile below it belongs to the tile.
// Until a frame has measured the panel the reserved rectangle answers, so a
// press on the frame the popover opened never leaks into the map.
func (m *Model) hexPopoverHolds(x, y float32) bool {
	if rect, measured := m.hexPopoverPaintedRect(); measured {
		return overlayHolds(rect, x, y)
	}
	rect, open := m.hexPopoverRect()
	return open && overlayHolds(rect, x, y)
}

// hexPopoverPaintedRect is the box the popover took in canvas coordinates, and
// whether a frame has laid it out. The layout reports the box of a widget in
// window coordinates, so the canvas origin the press is measured from is taken
// off it.
func (m *Model) hexPopoverPaintedRect() (stage.Rect, bool) {
	if _, open := m.hexPopoverRect(); !open || !m.hexPopoverSet {
		return stage.Rect{}, false
	}
	box := m.hexPopoverEl.Bounds()
	if box.W <= 0 || box.H <= 0 {
		return stage.Rect{}, false
	}
	canvas := m.stageCanvasEl.Bounds()
	return stage.Rect{
		X:      float64(box.X - canvas.X),
		Y:      float64(box.Y - canvas.Y),
		Width:  float64(box.W),
		Height: float64(box.H),
	}, true
}

// focusStageCanvas hands the keyboard focus back to the stage canvas. An
// overlay that the command palette opened replaces a panel that held the
// focus, so the canvas takes it back and Escape reaches the stage key handler
// that closes the overlay again.
func (m *Model) focusStageCanvas() {
	if m.stageCanvasFocus != nil {
		m.stageCanvasFocus()
	}
}

// closeStageOverlay closes the top most native stage overlay and reports
// whether one was open.
func (m *Model) closeStageOverlay() bool {
	// The New task form belongs to the board, so an Escape on another view is
	// not spent on a form that is not on screen.
	if m.taskComposerOpen.Peek() && m.shell.Stage().View() == stage.ViewKanban {
		m.closeTaskComposer()
		return true
	}
	if m.spotWidgetID.Peek() != "" {
		m.spotWidgetID.Set("")
		m.refresh()
		return true
	}
	// The Inspector counts as open only while the board is the view that shows
	// it, so the first Escape after a view switch reaches the view the user
	// switched to instead of a drawer that is not on screen.
	if m.inspectorOpenWorkID() != "" {
		m.clearInspector()
		return true
	}
	if m.shell.Stage().View() == stage.ViewHexMap {
		if _, ok := m.shell.Stage().HexMap().Card(); ok {
			m.closeHexDetails()
			return true
		}
	}
	return false
}

func (m *Model) closeHexDetails() {
	m.shell.Stage().HexMap().ClearSelection()
	m.focusStageCanvas()
	m.refresh()
}

// hexPopoverRect returns the placement of the hex card popover in canvas
// coordinates, and whether the map has a card to float it for.
func (m *Model) hexPopoverRect() (stage.Rect, bool) {
	if m.shell.Stage().View() != stage.ViewHexMap {
		return stage.Rect{}, false
	}
	card, ok := m.shell.Stage().HexMap().Card()
	if !ok {
		return stage.Rect{}, false
	}
	canvas := m.stageCanvasBounds()
	canvas.Y += float64(stage.HeaderHeight)
	canvas.Height -= float64(stage.HeaderHeight)
	carry := offsetStageRect(card.Rect, m.stageOffset)
	rect := placeStageOverlay(canvas, carry, card.Rect.Height+hexPopoverChrome+hexPopoverGenuiHeight)
	layout := m.shell.Stage().HexMap().Layout()
	center := layout.Center(card.Selection.Coord)
	x := center.X + float64(m.stageOffset.X)
	y := center.Y + float64(m.stageOffset.Y)
	gap := layout.Radius + overlayMargin
	if math.Abs(x-(rect.X+rect.Width/2)) < rect.Width/2+gap && math.Abs(y-(rect.Y+rect.Height/2)) < rect.Height/2+gap {
		switch {
		case x+gap+rect.Width <= canvas.X+canvas.Width-overlayMargin:
			rect.X = x + gap
		case x-gap-rect.Width >= canvas.X+overlayMargin:
			rect.X = x - gap - rect.Width
		case y-gap-rect.Height >= canvas.Y+overlayMargin:
			rect.Y = y - gap - rect.Height
		case y+gap+rect.Height <= canvas.Y+canvas.Height-overlayMargin:
			rect.Y = y + gap
		default:
			if x > canvas.X+canvas.Width/2 {
				rect.X = canvas.X + overlayMargin
			} else {
				rect.X = canvas.X + canvas.Width - rect.Width - overlayMargin
			}
		}
	}
	return rect, rect.Width > 0 && rect.Height > 0
}

// stageCardPopover renders the single floating popover of the hex map: the info
// card the map controller resolved, its Diff and Terminal actions and the
// WorkBee's compact GenUI diagnostics, as native widgets anchored to the card
// rectangle. The map keeps painting the tiles and the WorkBees at full rate;
// the popover is a handful of widgets, so it costs the frame nothing while the
// map animates at its own rate.
func (m *Model) stageCardPopover(controller *stage.Controller) {
	card, ok := controller.HexMap().Card()
	if !ok {
		m.hexPopoverSet = false
		return
	}
	rect, placed := m.hexPopoverRect()
	if !placed {
		m.hexPopoverSet = false
		return
	}
	var panel ui.Element
	ui.Column().Ref(&panel).Label(m.t("Hex card popover")).Style(
		s.Position(s.Absolute), s.Left(float32(rect.X)), s.Top(float32(rect.Y)),
		s.Width(float32(rect.Width)), s.MaxHeight(float32(rect.Height)),
		s.Padding(16), s.Gap(8), s.Radius(cornerPanel), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
		m.panelShadow(), jellyPanelEnter(),
	).Children(func() {
		title := card.Title
		for _, row := range card.Rows {
			if row.Label == "Task" && row.Value != "" {
				title = row.Value
				break
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(title).Tooltip(title).Style(m.uiText(14, s.FontWeight(s.Semibold)), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			m.iconButton("close", "Close task details", never, m.closeHexDetails)
		})
		ui.ScrollView().Label("Hex card GenUI").Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				if title != card.Title {
					m.popoverRow("Agent", card.Title)
				}
				for _, row := range card.Rows {
					if row.Label != "Task" {
						m.popoverRow(row.Label, row.Value)
					}
				}
				if len(card.Actions) > 0 {
					ui.Row().Style(s.Gap(6)).Children(func() {
						for _, action := range card.Actions {
							m.popoverAction(action)
						}
					})
				}
				m.workBeeGenuiBlock(card.Selection.WorkID, protocol.UISurfaceHexPopover, "")
			})
		})
	})
	m.hexPopoverEl = panel
	m.hexPopoverSet = true
}

// popoverRow draws one label and value line of the hex popover.
func (m *Model) popoverRow(label, value string) {
	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Text(m.t(label)).Style(m.metaText(), s.Width(64), s.NoShrink(true), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
		ui.Text(value).Tooltip(value).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
	})
}

// popoverAction draws one action of the hex info card as a native pill. The
// action opens the same deck surface the canvas card opened through the stage
// outcome, so both routes land in one place.
func (m *Model) popoverAction(action stage.Button) {
	panel := action.Panel
	m.textButton(m.t(action.Label), func() bool { return false }, func() {
		m.openStageCardPanel(panel)
	}).Label("Open " + action.Label)
}

// openStageCardPanel opens the deck surface the hex card action names.
func (m *Model) openStageCardPanel(panel stage.DeckPanel) {
	surfaceID := ""
	switch panel {
	case stage.DeckPanelDiff:
		surfaceID = deck.SurfaceIDDiff
	case stage.DeckPanelTerminal:
		surfaceID = deck.SurfaceIDTerminal
	default:
		return
	}
	m.act(func() error {
		_, err := m.shell.Deck().OpenSurface(surfaceID)
		return err
	})
}

// workBeeGenuiBlock draws the GenUI artifacts one work item owns for one
// surface kind: the WorkBee's diagnostic and unblock micro-actions of the hex
// popover, the inspection block of the board's Inspector and the micro-actions
// of a high priority alert. Each artifact renders through the shared renderer
// and dispatches through the transcript pipeline, so the state it holds is the
// state the same card shows wherever else it appears.
func (m *Model) workBeeGenuiBlock(workID string, kind protocol.UISurfaceKind, empty string) {
	m.seedDemoSurface(workID, kind)
	artifacts := m.genui.SurfaceOfKind(kind, workID)
	if len(artifacts) == 0 {
		if empty != "" {
			ui.Text(empty).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
		return
	}
	for _, artifact := range artifacts {
		m.genuiSurfaceCard(artifact, genuiDensityCompact)
	}
}

// seedDemoSurface gives a demo window the surface an overlay offers the first
// time the user opens it: the diagnostic card of the blocked hex or the
// inspection block of the review item. A live window shows the surfaces its
// daemon streamed and no others, so only the demo workspace seeds.
func (m *Model) seedDemoSurface(workID string, kind protocol.UISurfaceKind) {
	if m.mode != ModeDemo || len(m.genui.SurfaceOfKind(kind, workID)) > 0 {
		return
	}
	artifact, ok := demoSurfaceFor(workID, kind, m.now())
	if !ok {
		return
	}
	m.genui.Upsert("", artifact)
}

// genuiSurfaceCard draws one non-inline GenUI artifact where an overlay put it:
// the artifact title, the marker of its density and the artifact tree through
// the shared renderer. It paints the artifact the feed holds, so a patch that
// lands repaints the block on the frame that follows.
func (m *Model) genuiSurfaceCard(artifact protocol.UIArtifact, density genuiDensity) {
	ui.Column().Label(artifact.Title+" GenUI").Style(
		s.Padding(8, 0, 0, 0), s.Gap(6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Text(artifact.Title).Style(m.metaText(), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))
		})
		view, problem := m.genuiCard(artifact)
		if problem != "" {
			ui.Text(problem).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			return
		}
		if view == nil {
			return
		}
		render := m.newGenUIRender(artifact.ID, density, m.genuiState.Artifact(artifact.ID), m.genuiCardDispatch(artifact.ID))
		render.node(view.Root())
		if line := m.genui.LastActionLine(artifact.ID); line != "" {
			ui.Text(m.tf("Last event: %s", line)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
	})
}
