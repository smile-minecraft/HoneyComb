package studio

import (
	"math"
	"sort"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// stageFrameRate is the paint rate of the hex map for staggered 300 ms poses.
const stageFrameRate = 8

// stageView draws the central stage. The hex map and the work board come from
// stage.Controller.Render as declarative draw commands painted on one canvas;
// pointer presses go back through app.Shell.ClickStage, so selection, the info
// card, board filters and board scrolling all run in the existing controllers.
//
// The conversation view is the exception: its stream is a native MyGo widget
// tree laid over the same canvas rectangle, so the canvas keeps painting the
// background and nothing else.
func (m *Model) stageView() {
	// The composer is the text input of the stage: every keystroke cools the
	// Intellect down, so no suggestion and no automatic follow interrupts a
	// message being written.
	ui.Watch(m.composerDraft.Get, func(text, previous string) {
		// The window clearing the composer is the prompt being sent, not the
		// user typing, so an empty draft leaves the guards alone.
		if text == previous || text == "" {
			return
		}
		m.noteIntellectInput(intellect.FocusTextInput)
	})
	var canvas ui.Element
	roomTitle := ui.NewSignal("")
	ui.Box().Ref(&canvas).Label("Stage").Tooltip(func() string {
		if m.read().Stage().View() != stage.ViewHexMap || m.usagePageOpen.Get() {
			return ""
		}
		return roomTitle.Get()
	}).Focusable().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(m.tok("bgCanvas")),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		m.paintStage(p, r)
	}).OnPointer(func(e ui.PointerEvent) {
		m.noteStagePointer(e)
		if e.Kind == ui.PointerMove {
			roomTitle.Set(m.hoveredRoomTitle(e.X, e.Y))
		} else if e.Kind == ui.PointerPress {
			roomTitle.Set("")
		}
		if e.Kind != ui.PointerPress || e.Button != 0 {
			return
		}
		canvas.Focus()
		m.clickStage(e.X, e.Y)
	}).OnScroll(func(e ui.ScrollEvent) bool {
		return m.stageScroll(e)
	}).OnKey(func(k ui.KeyEvent) bool {
		if !canvas.Focused() {
			// Escape still closes a native stage overlay when focus sits inside
			// a child element of the stage, while all other keys belong to the
			// focused child (such as the conversation composer).
			if k.Mods == 0 && k.Key == ui.KeyEscape && m.closeStageOverlay() {
				return true
			}
			return false
		}
		return m.stageKey(k)
	}).Children(func() {
		m.stageHeaderView()
		m.hexLensControlView()
		ui.Show(func() bool { return !m.usagePageOpen.Get() && m.read().Stage().View() == stage.ViewConversation }, func() {
			m.conversationStreamView()
		})
		m.usagePageView()
		m.intellectSuggestionStripView()
		m.stageOverlaysView()
		ui.Show(m.workspaceEmpty, m.emptyWorkspaceView)
		m.lostDaemonView()
		// The conversation view shows the line in its own column, above the
		// composer: over the canvas it would cover the run panel.
		ui.Text(m.status).Hidden(func() bool {
			return m.status.Get() == "" || m.read().Stage().View() == stage.ViewConversation
		}).Style(
			s.Position(s.Absolute), s.Left(16), s.Bottom(12), s.MaxWidth(420), s.Padding(6, 10), s.Radius(cornerControl),
			m.metaText(), s.SingleLine(false), s.Background(m.tok("bgElevated")), s.TextColor(m.tok("signalRed")),
		)
	})
	insetRing(canvas)
	ui.Effect(func() {
		m.rev.Get()
		m.pal.Get()
		// The canvas is the focusable element of the stage: the overlay code
		// hands the focus back to it after a panel that owned the keyboard
		// closed, so Escape reaches the stage key handler that closes them.
		m.stageCanvasFocus = func() { canvas.Focus() }
		canvas.Repaint()
	})
}

// hexLensControlView draws the four-lens switch of the work map under the
// stage header. Status is the default map, where a room wears the colour of
// its task state; the three analytic lenses recolour every room by one measure
// of the plan.
func (m *Model) hexLensControlView() {
	ui.Show(func() bool {
		return !m.usagePageOpen.Get() && m.read().Stage().View() == stage.ViewHexMap
	}, func() {
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Hex map lens").Style(
			s.Position(s.Absolute), s.Left(16), s.Top(stage.HeaderHeight+8), s.Height(32), s.Padding(2), s.Gap(2),
			s.Align(s.Center), s.Radius(cornerPill), s.NoShrink(true),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			for _, lens := range stage.LensValues() {
				m.hexLensButton(lens)
			}
		})
	})
}

// hexLensButton draws one lens choice. The active lens reads as taken, so
// assistive technology says which lens the map shows.
func (m *Model) hexLensButton(lens stage.Lens) {
	label := lens.Label()
	// The window revision is read with the lens, so the button redraws when
	// another lens is picked.
	active := func() bool {
		m.read()
		return m.shell.Stage().HexMap().Lens() == lens
	}
	button := m.textButton(label, active, func() {
		m.showLens(lens)
	})
	// The switch reads as a group of choices, so assistive technology says
	// which of the four lenses the map shows.
	button.Focusable().Role(ui.RoleRadio).Checked(active).Label("Show the " + label + " lens")
}

// showLens switches the work map to another lens and repaints it.
func (m *Model) showLens(lens stage.Lens) {
	m.act(func() error {
		m.shell.Stage().HexMap().SetLens(lens)
		return nil
	})
}

// syncLensData hands the lenses the one measure only the work list knows: the
// risk level each task carries. The map keeps its own copy, so the data is
// pushed only when the work list changed.
func (m *Model) syncLensData() {
	items := m.shell.Stage().Kanban().Items()
	data := stage.LensData{Risk: make(map[string]protocol.RiskLevel, len(items))}
	for _, item := range items {
		if item.Risk == "" {
			continue
		}
		data.Risk[item.ID] = item.Risk
	}
	hexMap := m.shell.Stage().HexMap()
	if sameLensData(hexMap.LensData(), data) {
		return
	}
	hexMap.SetLensData(data)
}

// sameLensData reports whether two sets of lens data carry the same risks.
func sameLensData(a, b stage.LensData) bool {
	if len(a.Risk) != len(b.Risk) {
		return false
	}
	for workID, risk := range a.Risk {
		if b.Risk[workID] != risk {
			return false
		}
	}
	return true
}

// hoveredRoomTitle identifies a task even when several rooms use the same model.
func (m *Model) hoveredRoomTitle(x, y float32) string {
	c := m.shell.Stage()
	if c.View() != stage.ViewHexMap || m.usagePageOpen.Peek() {
		return ""
	}
	if rect, open := m.hexPopoverRect(); open && overlayHolds(rect, x, y) {
		return ""
	}
	b := c.Bounds()
	return c.HexMap().TaskTitleAt(stage.Point{X: b.X + float64(x), Y: b.Y + float64(y)})
}

// clickStage forwards a press at x, y of the canvas box to the shell. While
// the conversation view is native, the canvas owns nothing, so a press there
// never reaches the transcript the widget tree already handled.
func (m *Model) clickStage(x, y float32) {
	// A native overlay owns the presses over it: a press inside its panel is
	// swallowed, and a press on the blank stage closes it instead of reaching
	// the controller under it.
	if m.stageOverlayPress(x, y) {
		return
	}
	bounds := m.shell.Stage().Bounds()
	point := stage.Point{X: bounds.X + float64(x), Y: bounds.Y + float64(y)}
	if m.shell.Stage().View() == stage.ViewConversation {
		return
	}
	if m.shell.Stage().View() == stage.ViewKanban {
		if item, ok := m.shell.Stage().Kanban().OwnerAt(point); ok {
			if session, found := m.sessionByID(firstToken(item.WorkerSessionID, item.Owner)); found {
				m.act(func() error {
					if !m.shell.SidebarVisible() {
						if _, err := m.shell.ToggleSidebar(); err != nil {
							return err
						}
					}
					if session.ParentID != "" {
						m.shell.Sidebar().SetFolded(session.ParentID, false)
					}
					_, err := m.shell.SelectChannel(session.ID)
					return err
				})
			} else {
				m.openInspector(item.ID)
			}
			return
		}
	}
	m.act(func() error {
		outcome, err := m.shell.ClickStage(point)
		m.echoSent(outcome)
		return err
	})
}

// echoSent delivers a message the composer sent: to the selected session on
// the daemon in a live window, or into the local transcript in the demo.
func (m *Model) echoSent(outcome stage.Outcome) {
	if outcome.Action != stage.ActionSendMessage || outcome.Text == "" {
		return
	}
	m.sendMessage(outcome.Text)
}

// stageKey routes the keys the focused stage owns through the shell's
// keyboard matrix (the 1, 2, 3 view keys and escape) and the stage itself.
func (m *Model) stageKey(k ui.KeyEvent) bool {
	if k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.Key1:
		if m.composerFocus != nil && m.composerFocus.Peek() {
			return false
		}
		m.handleKey(app.KeyEvent{Key: "1"})
	case ui.Key2:
		if m.composerFocus != nil && m.composerFocus.Peek() {
			return false
		}
		m.handleKey(app.KeyEvent{Key: "2"})
	case ui.Key3:
		if m.composerFocus != nil && m.composerFocus.Peek() {
			return false
		}
		m.handleKey(app.KeyEvent{Key: "3"})
	case ui.KeyEscape:
		// A native overlay closes before the shell sees the key, so Escape
		// never clears a hex selection and closes the popover it anchors in
		// the same press.
		if m.closeStageOverlay() {
			return true
		}
		m.handleKey(app.KeyEvent{Key: "escape"})
	case ui.KeyLeft:
		if m.stageHexKeyMode() {
			return m.stageHexKey(stage.HexKeyLeft)
		}
		m.stageKeyScroll("left")
	case ui.KeyRight:
		if m.stageHexKeyMode() {
			return m.stageHexKey(stage.HexKeyRight)
		}
		m.stageKeyScroll("right")
	case ui.KeyUp:
		if m.stageHexKeyMode() {
			return m.stageHexKey(stage.HexKeyUp)
		}
		if !m.stageColumnScroll(-stageScrollStep) {
			return false
		}
	case ui.KeyDown:
		if m.stageHexKeyMode() {
			return m.stageHexKey(stage.HexKeyDown)
		}
		if !m.stageColumnScroll(stageScrollStep) {
			return false
		}
	case ui.KeyEnter:
		// Enter opens the info card of the room the arrow keys focused. On
		// every other view the key belongs to whatever holds the focus.
		if !m.stageHexKeyMode() {
			return false
		}
		return m.stageHexKey(stage.KeyEnter)
	default:
		return false
	}
	return true
}

// stageHexKeyMode reports whether the focused stage shows the work map, where
// the arrow keys and Enter walk the plan instead of scrolling the board.
func (m *Model) stageHexKeyMode() bool {
	return m.read().Stage().View() == stage.ViewHexMap
}

// stageHexKey forwards one key to the work map and reports whether the map
// took it, so a key it does not own stays with the rest of the window.
func (m *Model) stageHexKey(key string) bool {
	handled := false
	m.act(func() error {
		outcome, err := m.shell.KeyStage(key)
		m.echoSent(outcome)
		handled = outcome.Handled
		return err
	})
	return handled
}

// stageScrollStep is how far one arrow key scrolls a board column.
const stageScrollStep = 56

// noteStagePointer remembers where the pointer last was inside the stage, so a
// wheel scroll or an arrow key knows which board column it means.
func (m *Model) noteStagePointer(e ui.PointerEvent) {
	m.stagePointer = ui.Point{X: e.X, Y: e.Y}
	m.stagePointerSet = true
}

// stageScroll scrolls the active stage view. On the work board a vertical
// wheel scrolls the column under the pointer, a horizontal wheel or a wheel
// with Shift held scrolls the board sideways, and a view without a column under
// the pointer falls back to the board.
func (m *Model) stageScroll(e ui.ScrollEvent) bool {
	if m.read().Stage().View() != stage.ViewKanban {
		return false
	}
	// A wheel comes with its own pointer position, so the column under it is
	// known even when an overlay swallowed the move that led there.
	m.noteStagePointer(ui.PointerEvent{X: e.X, Y: e.Y})
	if e.Mods&ui.Shift != 0 {
		delta := e.DY
		if delta == 0 {
			delta = e.DX
		}
		return m.scrollBoard(delta)
	}
	if e.DX != 0 && e.DY == 0 {
		return m.scrollBoard(e.DX)
	}
	if e.DY == 0 {
		return false
	}
	status, ok := m.stageColumn()
	if !ok {
		return m.scrollBoard(e.DY)
	}
	if !m.shell.Stage().Kanban().ScrollColumn(status, float64(e.DY)) {
		return false
	}
	m.refresh()
	return true
}

// scrollBoard scrolls the work board sideways by delta DIPs.
func (m *Model) scrollBoard(delta float32) bool {
	if delta == 0 || m.shell.Stage().View() != stage.ViewKanban {
		return false
	}
	if !m.shell.Stage().Kanban().ScrollHorizontal(float64(delta)) {
		return false
	}
	m.refresh()
	return true
}

// stageColumnScroll scrolls the column the arrow keys mean by delta DIPs,
// falling back to the first column while the pointer has not been over one.
func (m *Model) stageColumnScroll(delta float64) bool {
	if m.read().Stage().View() != stage.ViewKanban {
		return false
	}
	kanban := m.shell.Stage().Kanban()
	status, ok := m.stageColumn()
	if !ok {
		columns := kanban.Columns()
		if len(columns) == 0 {
			return false
		}
		// Without a column under the pointer, a key scrolls the first column
		// that holds a card, so it never spends itself on an empty column.
		status = columns[0].Status
		for _, column := range columns {
			if column.Count > 0 {
				status = column.Status
				break
			}
		}
	}
	if !kanban.ScrollColumn(status, delta) {
		return false
	}
	m.refresh()
	return true
}

// stageKeyScroll forwards a board scroll key through the shell's stage key
// matrix, so the board handles it exactly as it does a click-driven key.
func (m *Model) stageKeyScroll(key string) {
	m.act(func() error {
		_, err := m.shell.KeyStage(key)
		return err
	})
}

// stageColumn reports the board column under the remembered pointer.
func (m *Model) stageColumn() (protocol.WorkStatus, bool) {
	if !m.stagePointerSet {
		return "", false
	}
	bounds := m.shell.Stage().Bounds()
	point := stage.Point{X: bounds.X + float64(m.stagePointer.X), Y: bounds.Y + float64(m.stagePointer.Y)}
	for _, column := range m.shell.Stage().Kanban().Columns() {
		if column.Rect.Contains(point) {
			return column.Status, true
		}
	}
	return "", false
}

// paintStage paints the stage draw commands into the canvas box r.
func (m *Model) paintStage(p *ui.Painter, r ui.Rect) {
	controller := m.shell.Stage()
	bounds := controller.Bounds()
	if math.Abs(bounds.Width-float64(r.W)) > 0.5 || math.Abs(bounds.Height-float64(r.H)) > 0.5 {
		controller.SetBounds(stage.Rect{X: bounds.X, Y: bounds.Y, Width: float64(r.W), Height: float64(r.H)})
		bounds = controller.Bounds()
	}
	dx := r.X - float32(bounds.X)
	dy := r.Y - float32(bounds.Y)
	// The native overlays anchor to the rectangles the controllers resolve, and
	// they lay out in canvas coordinates, so the translation this paint applies
	// is the one they add.
	//
	// Paint is the earliest pass that knows the canvas origin, so this is where
	// it is recorded. The frame pipeline builds the widget tree before it lays
	// it out, so the build pass of a frame can only read the rectangle the
	// previous frame measured: the stage canvas is a Grow box whose rectangle
	// follows the window, and no build-time call returns it. The transcript
	// anchors its sticky scroll the same way - it measures after the frame and
	// paints the next one from the measurement (conversationStreamState.observe).
	// The consequence here is bounded: the overlays are placed from the canvas
	// of the frame before on the single frame the window resizes, and the
	// resize repaints the tree, so the frame after that is exact. Nothing else
	// moves the canvas, so every other frame is exact too.
	m.stageOffset = ui.Point{X: dx, Y: dy}
	m.syncLensData()
	pal := m.pal.Peek()
	timeMs := p.Now().UnixMilli()
	rate := float32(stageFrameRate)
	animate := controller.View() == stage.ViewHexMap && !m.usagePageOpen.Peek() && !p.ReduceMotion() && (hasFloatingBees(controller) || m.hasUrgentRooms(pal, controller))
	if !animate {
		timeMs = 0
	}
	// The conversation stream and usage page are native widget trees, so their
	// canvas only carries the background.
	commands := controller.Render(timeMs)
	if m.usagePageOpen.Peek() || controller.View() == stage.ViewConversation {
		commands = controller.RenderCanvas()
	}
	sort.SliceStable(commands, func(i, j int) bool { return commands[i].Layer < commands[j].Layer })
	p.Clip(r, 0, func() {
		hexMapActive := controller.View() == stage.ViewHexMap
		mascotDrawn := false
		for _, cmd := range commands {
			// The hex info card is a native floating popover. HexMapView.Render
			// still resolves the card and still produces its card.* commands,
			// so the map's own hit testing keeps working; the canvas skips them
			// and the popover slot of stageOverlaysView paints the card instead.
			if isHexCardCommand(cmd.Tag) {
				continue
			}
			// The 3D room paints over the flat tile polygon.
			room := hexMapActive && strings.HasPrefix(cmd.Tag, "hex.tile.")
			if room || (hexMapActive && strings.HasPrefix(cmd.Tag, "bee.")) {
				if !mascotDrawn {
					if m.paintHexMascotOverlay(p, pal, controller, dx, dy, timeMs, p.ReduceMotion()) {
						rate = 30
					}
					mascotDrawn = true
				}
				continue
			}
			m.paintCommand(p, pal, cmd, dx, dy)
		}
	})
	if animate {
		p.AnimationFrameRate(rate)
	}
}

// isHexCardCommand reports whether one stage draw command belongs to the hex
// map's compact info card. The map keeps producing the commands; the canvas
// leaves them to the native popover.
func isHexCardCommand(tag string) bool {
	return strings.HasPrefix(tag, "hex.card")
}

// hasFloatingBees reports whether the hex map shows a WorkBee to animate.
func hasFloatingBees(controller *stage.Controller) bool {
	for _, tile := range controller.HexMap().Rooms {
		bee := tile.Bee
		if bee == nil {
			continue
		}
		if bee.Status != protocol.WorkBeeStatusBlocked && bee.Status != protocol.WorkBeeStatusPaused && bee.Status != protocol.WorkBeeStatusIdle {
			return true
		}
	}
	return false
}

// hasUrgentRooms reports whether any room carries a breathing alert halo, so
// the frame rate keeps the pulse smooth.
func (m *Model) hasUrgentRooms(pal *Palette, controller *stage.Controller) bool {
	for _, tile := range controller.HexMap().Rooms {
		if roomDecorFor(pal, tile).urgent {
			return true
		}
	}
	return false
}

// paintCommand paints one declarative stage command offset by dx, dy.
func (m *Model) paintCommand(p *ui.Painter, pal *Palette, cmd stage.DrawCommand, dx, dy float32) {
	switch cmd.Tag {
	case "kanban.card.avatar":
		return
	case "kanban.card.avatar.label", "kanban.card.owner":
		if card, ok := m.shell.Stage().Kanban().Card(cmd.WorkID); ok {
			name, kind := m.taskAgent(cmd.WorkID, card.Item.Owner, card.Item.WorkerSessionID)
			if cmd.Tag == "kanban.card.avatar.label" {
				if logo := chatPortraits()[kind]; logo.valid() {
					p.Image(logo.svg, offsetRect(cmd.Rect, dx, dy), ui.Contain)
					return
				}
			} else {
				cmd.Text = name
			}
		}
	case "kanban.card.progress.icon":
		paintAcceptanceCheckIcon(p, pal, offsetRect(cmd.Rect, dx, dy), cmd.Stroke)
		return
	case "kanban.card.type.label":
		cmd.Text = "#" + cmd.Text
	}
	fill := tokenColor(pal, cmd.Fill, cmd.FillOpacity)
	stroke := tokenColor(pal, cmd.Stroke, 1)
	if cmd.Tag == "hex.ambient" {
		stroke = stroke.Alpha(float32(cmd.FillOpacity * 3))
	}
	if strings.HasPrefix(cmd.Tag, "hex.tile.") && cmd.Fill == stage.TokenSurface && (cmd.Stroke == stage.TokenReview || cmd.Stroke == stage.TokenDanger) {
		fill = stroke.Alpha(0.14).Over(fill)
	}
	switch cmd.Kind {
	case stage.DrawRoundRect:
		rect := offsetRect(cmd.Rect, dx, dy)
		radius := float32(cmd.CornerRadius)
		if fill.IsSet() {
			p.Fill(rect, fill, radius)
		}
		if stroke.IsSet() && cmd.StrokeWidth > 0 {
			// Soften Kanban column and card hairlines into whisper-quiet depth edges
			// so nested rectangles blend through tonal layering rather than hard lines.
			if strings.HasPrefix(cmd.Tag, "kanban.column") || strings.HasPrefix(cmd.Tag, "kanban.card") {
				if cmd.Stroke == stage.TokenBorder || cmd.Stroke == stage.TokenHairline {
					alpha := float32(0.045)
					if pal.Dark {
						alpha = 0.065
					}
					stroke = pal.Text.Alpha(alpha)
				}
			}
			p.Border(rect, stroke, float32(cmd.StrokeWidth), radius)
		}
	case stage.DrawPolygon:
		if len(cmd.Points) < 3 {
			return
		}
		var path ui.Path
		for i, pt := range cmd.Points {
			x, y := float32(pt.X)+dx, float32(pt.Y)+dy
			if i == 0 {
				path.MoveTo(x, y)
			} else {
				path.LineTo(x, y)
			}
		}
		path.Close()
		if fill.IsSet() {
			p.FillPath(&path, fill)
		}
		if stroke.IsSet() && cmd.StrokeWidth > 0 {
			p.StrokePath(&path, float32(cmd.StrokeWidth), stroke)
		}
	case stage.DrawCircle:
		cx, cy, radius := float32(cmd.Center.X)+dx, float32(cmd.Center.Y)+dy, float32(cmd.Radius)
		if cmd.Tag == "bee.wing" || cmd.Tag == "bee.pause" {
			if beeGlyph(cmd.Fill) != nil {
				return
			}
		}
		if cmd.Tag == "bee.body" {
			if glyph := beeGlyph(cmd.Fill); glyph != nil {
				size := radius * 2.3
				cy -= radius * 0.45
				p.Image(glyph, ui.Rect{X: cx - size/2, Y: cy - size/2, W: size, H: size}, ui.Contain)
				return
			}
		}
		var path ui.Path
		path.Circle(cx, cy, radius)
		if fill.IsSet() {
			p.FillPath(&path, fill)
		}
		if stroke.IsSet() && cmd.StrokeWidth > 0 {
			p.StrokePath(&path, float32(cmd.StrokeWidth), stroke)
		}
	case stage.DrawText:
		if cmd.Text == "" {
			return
		}
		rect := offsetRect(cmd.Rect, dx, dy)
		size := float32(cmd.FontSize)
		if size <= 0 {
			size = stage.FontSizeBody
		}
		color := tokenColor(pal, cmd.TextToken, 1)
		if !color.IsSet() {
			color = pal.Text
		}
		width := rect.W
		if width <= 0 {
			width = 0
		}
		weight := s.Regular
		switch cmd.Tag {
		case "kanban.card.title", "kanban.column.title", "hex.title":
			weight = s.Semibold
		case "kanban.card.progress", "kanban.column.count":
			weight = s.Medium
		}
		layout := p.ShapeText(cmd.Text, m.uiConstText(size, s.FontWeight(weight), s.SingleLine(true)), width)
		x := rect.X
		switch cmd.Align {
		case stage.AlignCenter:
			x = rect.X + (rect.W-layout.Width)/2
		case stage.AlignRight:
			x = rect.X + rect.W - layout.Width
		}
		y := rect.Y + (rect.H-layout.Height)/2
		if layout.Height > rect.H || layout.Width > rect.W {
			p.Clip(rect, 0, func() { p.Text(layout, x, y, color) })
		} else {
			p.Text(layout, x, y, color)
		}
	}
}

// tokenColor resolves a stage token with its opacity; TokenNone paints nothing.
func tokenColor(pal *Palette, token stage.Token, opacity float64) s.Color {
	if token == stage.TokenNone {
		return s.Color{}
	}
	color := pal.Token(string(token))
	if opacity > 0 && opacity < 1 {
		color = color.Alpha(float32(opacity))
	}
	return color
}

// offsetRect converts a stage rectangle into a painter rectangle.
func offsetRect(r stage.Rect, dx, dy float32) ui.Rect {
	return ui.Rect{X: float32(r.X) + dx, Y: float32(r.Y) + dy, W: float32(r.Width), H: float32(r.Height)}
}

var (
	beeGlyphOnce sync.Once
	beeGlyphs    map[stage.Token]*ui.SVG
)

// beeGlyph returns the WorkBee SVG of the variant a bee body token stands for.
func beeGlyph(body stage.Token) *ui.SVG {
	beeGlyphOnce.Do(func() {
		beeGlyphs = map[stage.Token]*ui.SVG{}
		variants := map[stage.Token]assets.WorkBeeVariant{
			stage.TokenHoney:       assets.WorkBeeWorker,
			stage.TokenReview:      assets.WorkBeeReviewer,
			stage.TokenTextMuted:   assets.WorkBeeHalted,
			stage.TokenBadgePaused: assets.WorkBeeHalted,
		}
		for token, variant := range variants {
			data, err := assets.WorkBeeSVG(variant)
			if err != nil {
				continue
			}
			if svg, err := ui.ParseSVG(data); err == nil {
				beeGlyphs[token] = svg
			}
		}
	})
	return beeGlyphs[body]
}

func (m *Model) taskAgent(id, owner, sessionID string) (string, assets.MascotKind) {
	if session, ok := m.sessionByID(firstToken(sessionID, owner)); ok && session.Agent != "" {
		name := session.Agent
		switch strings.ToLower(name) {
		case "codex":
			name = "Codex"
		case "claude", "claudeagent":
			name = "Claude"
		case "opencode":
			name = "OpenCode"
		case "workbee":
			name = "WorkBee"
		}
		return name, assets.DetectMascot(session.Agent)
	}
	for _, tile := range m.shell.Stage().HexMap().Snapshot().Tiles {
		if tile.WorkID == id && tile.Bee != nil {
			kind := assets.DetectMascot(tile.Bee.Model, tile.Bee.Name)
			if kind != assets.MascotDefault {
				return assets.MascotDisplayName(kind), kind
			}
		}
	}
	return owner, assets.DetectMascot(owner)
}

// paintAcceptanceCheckIcon paints a crisp mini rounded checklist badge beside
// the Kanban acceptance progress bar so counters like 0/2 immediately read as
// acceptance checks completed.
func paintAcceptanceCheckIcon(p *ui.Painter, pal *Palette, r ui.Rect, token stage.Token) {
	col := tokenColor(pal, token, 1)
	if !col.IsSet() {
		col = pal.Token("textMuted")
	}
	p.Fill(r, col.Alpha(0.14), 3.5)
	p.Border(r, col.Alpha(0.75), 1.1, 3.5)
	var tick ui.Path
	tick.MoveTo(r.X+r.W*0.26, r.Y+r.H*0.54)
	tick.LineTo(r.X+r.W*0.44, r.Y+r.H*0.72)
	tick.LineTo(r.X+r.W*0.76, r.Y+r.H*0.32)
	p.StrokePath(&tick, 1.5, col)
}
