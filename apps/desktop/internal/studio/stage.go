package studio

import (
	"fmt"
	"math"
	"sort"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// stageFrameRate is the paint rate of the hex map while WorkBees float.
const stageFrameRate = 30

// stageView draws the central stage. The three views (hex map, board and
// transcript) come from stage.Controller.Render as declarative draw commands
// painted on one canvas; pointer presses go back through app.Shell.ClickStage,
// so selection, the info card, board filters and work group toggles all run
// in the existing controllers.
func (m *Model) stageView() {
	var canvas ui.Element
	ui.Box().Ref(&canvas).Label("Stage").Focusable().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(m.tok("bgCanvas")),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		m.paintStage(p, r)
	}).OnPointer(func(e ui.PointerEvent) {
		if e.Kind != ui.PointerPress || e.Button != 0 {
			return
		}
		canvas.Focus()
		m.clickStage(e.X, e.Y)
	}).OnKey(func(k ui.KeyEvent) bool {
		return m.stageKey(k)
	}).Children(func() {
		ui.Row().Style(s.Position(s.Absolute), s.Top(8), s.Right(12), s.Gap(8)).Children(func() {
			m.pill("Command palette  Cmd K", func() bool { return false }, m.openPalette)
			m.pill("Deck", func() bool { return !m.read().Deck().Collapsed() }, func() {
				m.act(func() error {
					_, err := m.shell.ToggleDeck()
					return err
				})
			})
		})
		m.composerView()
		ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
			s.Position(s.Absolute), s.Left(16), s.Bottom(12), s.Padding(6, 10), s.Radius(6),
			metaText, s.Background(m.tok("bgElevated")), s.TextColor(m.tok("signalRed")),
		)
	})
	ui.Effect(func() {
		m.rev.Get()
		m.pal.Get()
		canvas.Repaint()
	})
}

// clickStage forwards a press at x, y of the canvas box to the shell.
func (m *Model) clickStage(x, y float32) {
	bounds := m.shell.Stage().Bounds()
	point := stage.Point{X: bounds.X + float64(x), Y: bounds.Y + float64(y)}
	m.act(func() error {
		outcome, err := m.shell.ClickStage(point)
		m.echoSent(outcome)
		return err
	})
}

// composerView lays a native text field over the transcript composer, which
// the canvas only paints: typing updates the conversation draft and Enter
// sends it through the stage like the canvas Send button.
func (m *Model) composerView() {
	draft := ui.NewSignal("")
	ui.Watch(draft.Get, func(text, _ string) {
		conversation := m.shell.Stage().Conversation()
		if conversation.Composer().Draft == text {
			return
		}
		conversation.SetDraft(text)
		m.refresh()
	})
	ui.Show(func() bool { return m.read().Stage().View() == stage.ViewConversation }, func() {
		ui.TextInput(draft).Placeholder("Message").OnSubmit(func() {
			m.act(func() error {
				outcome, err := m.shell.KeyStage(stage.KeyEnter)
				m.echoSent(outcome)
				return err
			})
			draft.Set("")
		}).Label("Message composer").Style(
			s.Position(s.Absolute), s.Left(composerInset), s.Right(composerInset+composerSendWidth+composerGap),
			s.Bottom(composerInset), s.Height(composerFieldHeight),
		)
	})
}

// Composer geometry of stage.ConversationView, which the native field covers.
const (
	composerInset       = 12
	composerSendWidth   = 76
	composerGap         = 10
	composerFieldHeight = 36
)

// echoSent appends a message the composer sent to the transcript. Until the
// daemon link lands there is no agent to answer, so the window shows the
// user's own message the way the transcript will.
func (m *Model) echoSent(outcome stage.Outcome) {
	if outcome.Action != stage.ActionSendMessage || outcome.Text == "" {
		return
	}
	conversation := m.shell.Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID:        fmt.Sprintf("local-%d", len(conversation.Entries())+1),
		SessionID: m.shell.Sidebar().SelectedID(),
		Author:    "You",
		Badge:     stage.BadgeApp,
		Timestamp: m.now(),
		Text:      outcome.Text,
	})
}

// stageKey routes the keys the focused stage owns through the shell's
// keyboard matrix (the 1, 2, 3 view keys and escape) and the stage itself.
func (m *Model) stageKey(k ui.KeyEvent) bool {
	if k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.Key1:
		m.handleKey(app.KeyEvent{Key: "1"})
	case ui.Key2:
		m.handleKey(app.KeyEvent{Key: "2"})
	case ui.Key3:
		m.handleKey(app.KeyEvent{Key: "3"})
	case ui.KeyEscape:
		m.handleKey(app.KeyEvent{Key: "escape"})
	case ui.KeyTab:
		m.act(func() error {
			_, err := m.shell.KeyStage(stage.KeyTab)
			return err
		})
	default:
		return false
	}
	return true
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
	timeMs := p.Now().UnixMilli()
	animate := controller.View() == stage.ViewHexMap && hasFloatingBees(controller) && !p.ReduceMotion()
	if !animate {
		timeMs = 0
	}
	commands := controller.Render(timeMs)
	sort.SliceStable(commands, func(i, j int) bool { return commands[i].Layer < commands[j].Layer })
	pal := m.pal.Peek()
	var bees []stage.DrawCommand
	for _, cmd := range commands {
		if cmd.Tag == "bee.body" && beeGlyph(cmd.Fill) != nil {
			bees = append(bees, cmd)
		}
	}
	p.Clip(r, 0, func() {
		for _, cmd := range commands {
			if cmd.Tag == "hex.title" {
				cmd.Rect = clearOfBees(cmd.Rect, bees)
			}
			paintCommand(p, pal, cmd, dx, dy)
		}
	})
	if animate {
		p.AnimationFrameRate(stageFrameRate)
	}
}

// clearOfBees moves a hex tile title below the WorkBee glyph sharing its
// tile, so the bee and the task name never overlap.
func clearOfBees(title stage.Rect, bees []stage.DrawCommand) stage.Rect {
	center := title.Center()
	for _, bee := range bees {
		if math.Abs(center.X-bee.Center.X) < 1 && math.Abs(center.Y-bee.Center.Y) < bee.Radius*2 {
			title.Y += bee.Radius * 1.05
			return title
		}
	}
	return title
}

// hasFloatingBees reports whether the hex map shows a WorkBee to animate.
func hasFloatingBees(controller *stage.Controller) bool {
	for _, tile := range controller.HexMap().Snapshot().Tiles {
		if tile.Bee != nil {
			return true
		}
	}
	return false
}

// paintCommand paints one declarative stage command offset by dx, dy.
func paintCommand(p *ui.Painter, pal *Palette, cmd stage.DrawCommand, dx, dy float32) {
	fill := tokenColor(pal, cmd.Fill, cmd.FillOpacity)
	stroke := tokenColor(pal, cmd.Stroke, 1)
	switch cmd.Kind {
	case stage.DrawRoundRect:
		rect := offsetRect(cmd.Rect, dx, dy)
		radius := float32(cmd.CornerRadius)
		if fill.IsSet() {
			p.Fill(rect, fill, radius)
		}
		if stroke.IsSet() && cmd.StrokeWidth > 0 {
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
		layout := p.ShapeText(cmd.Text, s.Of(s.FontSize(size), s.SingleLine(true)), width)
		x := rect.X
		switch cmd.Align {
		case stage.AlignCenter:
			x = rect.X + (rect.W-layout.Width)/2
		case stage.AlignRight:
			x = rect.X + rect.W - layout.Width
		}
		y := rect.Y + (rect.H-layout.Height)/2
		p.Text(layout, x, y, color)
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
