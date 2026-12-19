package mobileui

import (
	"embed"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// beeAssets holds the WorkBee character SVGs. The three variants share the
// original WorkBee geometry and differ only in body colour.
//
//go:embed assets/workbee-worker.svg assets/workbee-reviewer.svg assets/workbee-halted.svg
var beeAssets embed.FS

var (
	beeGlyphOnce sync.Once
	beeGlyphs    map[protocol.BeeVisualVariant]*ui.SVG
)

// beeGlyph returns the WorkBee SVG of a bee visual variant, or nil when the
// variant has no asset.
func beeGlyph(variant protocol.BeeVisualVariant) *ui.SVG {
	beeGlyphOnce.Do(func() {
		beeGlyphs = map[protocol.BeeVisualVariant]*ui.SVG{}
		files := map[protocol.BeeVisualVariant]string{
			protocol.BeeVisualWorkerAmber:  "assets/workbee-worker.svg",
			protocol.BeeVisualReviewerBlue: "assets/workbee-reviewer.svg",
			protocol.BeeVisualHaltedGray:   "assets/workbee-halted.svg",
		}
		for variant, name := range files {
			data, err := beeAssets.ReadFile(name)
			if err != nil {
				continue
			}
			if svg, err := ui.ParseSVG(data); err == nil {
				beeGlyphs[variant] = svg
			}
		}
	})
	return beeGlyphs[variant]
}

// hiveView shows the plan as a tightly packed mini hex map. A tap on a tile
// with a bee selects it through HiveState.Tap; the selected bee's info card
// shows under the map. The task list under the card selects by work id.
func (m *Model) hiveView() {
	ui.Dynamic(func() {
		m.rev.Get()
		hive := m.ctl.Hive()
		layout := hive.Layout()
		if len(layout.Tiles) == 0 {
			m.emptyState("No plan on the map", "The hive fills in when the broker streams a plan hex map.")
			return
		}
		ui.Text(hive.PlanTitle()).Style(s.FontSize(17), s.FontWeight(s.Semibold))
		m.hexMap(layout)
		if bee, ok := hive.Selected(); ok {
			m.beeCard(bee)
		} else {
			ui.Text("Tap a bee to see what it is working on.").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		m.sectionLabel("Tasks")
		for _, tile := range layout.Tiles {
			m.tileRow(tile)
		}
	})
}

// hexMap paints the projected tiles and routes taps to HiveState.Tap.
func (m *Model) hexMap(layout app.HiveLayout) {
	width, height := float32(layout.Width), float32(layout.Height)
	ui.ScrollView().ScrollbarAxes(true, false).Style(s.Width(s.Fill)).Children(func() {
		canvas := ui.Box().Label("Hive map").Style(s.Width(width), s.Height(height), s.NoShrink(true))
		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			pal := m.pal.Peek()
			for _, tile := range layout.Tiles {
				var path ui.Path
				for i, corner := range tile.Corners {
					x, y := r.X+float32(corner.X), r.Y+float32(corner.Y)
					if i == 0 {
						path.MoveTo(x, y)
					} else {
						path.LineTo(x, y)
					}
				}
				path.Close()
				p.FillPath(&path, tileFill(pal, tile))
				p.StrokePath(&path, 1.5, pal.Color(tile.Border))
				cx, cy := r.X+float32(tile.Center.X), r.Y+float32(tile.Center.Y)
				labelY := cy - 8
				if tile.Bee != nil {
					if glyph := beeGlyph(tile.Bee.Variant); glyph != nil {
						size := float32(app.HexSize) * 0.9
						p.Image(glyph, ui.Rect{X: cx - size/2, Y: cy - size*0.72, W: size, H: size}, ui.Contain)
					}
					labelY = cy + float32(app.HexSize)*0.22
				}
				text := p.ShapeText(tile.ShortTitle, s.Of(s.FontSize(10), s.SingleLine(true)), float32(app.HexSize)*1.6)
				p.Text(text, cx-text.Width/2, labelY, pal.Color(tile.Label))
			}
		})
		canvas.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind != ui.PointerRelease {
				return
			}
			m.ctl.Hive().Tap(app.Point{X: float64(ev.X), Y: float64(ev.Y)})
			m.bump()
		})
		ui.Effect(func() {
			m.pal.Get()
			canvas.Repaint()
		})
	})
}

// tileFill tints the tile base with its state colour, quietly, as the design
// system's sealed honey, review and blocked cells.
func tileFill(pal *Palette, tile app.HexTileView) s.Color {
	base := pal.Color(tile.Fill)
	switch tile.State {
	case protocol.HexTileOpen:
		return pal.Color(app.TokenBgSurface)
	default:
		return pal.Color(tile.Border).Alpha(0.16).Over(base)
	}
}

// beeCard shows the info card of the selected bee.
func (m *Model) beeCard(bee app.BeeCard) {
	m.card().Label("Bee card").Style(s.Background(m.tok(app.TokenBgElevated))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			if glyph := beeGlyph(bee.Variant); glyph != nil {
				ui.Image(glyph).Style(s.Width(36), s.Height(36), s.NoShrink(true))
			}
			ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text(bee.Name).Style(s.FontSize(15), s.FontWeight(s.Semibold))
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(m.tok(bee.StatusToken)))
					ui.Text(bee.Role+" / "+string(bee.Status)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
				})
			})
			ui.Button("Close").Label("Close bee card").OnClick(func() {
				m.ctl.Hive().ClearSelection()
				m.bump()
			})
		})
		m.field("Step", bee.CurrentStep)
		m.field("Model", bee.Model)
		m.field("Elapsed", bee.ElapsedText)
		m.field("Branch", bee.BranchName)
		m.field("Pull request", bee.PRURL)
	})
}

// field shows one label and value pair, when the value is known.
func (m *Model) field(label, value string) {
	if value == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.Width(92), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Text(value).Style(s.FontSize(13), s.Grow(1))
	})
}

// tileRow lists one task of the plan; a tap selects its bee.
func (m *Model) tileRow(tile app.HexTileView) {
	workID := tile.WorkID
	el := ui.Row().Label("Task "+tile.ShortTitle).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Align(s.Center), s.Radius(10),
		s.Background(m.tok(app.TokenBgSurface)), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.ctl.Hive().SelectWork(workID)
		m.bump()
	})
	el.Children(func() {
		ui.Box().Style(s.Width(10), s.Height(10), s.Radius(3), s.NoShrink(true), s.Background(m.tok(tile.Border)))
		ui.Text(tile.ShortTitle).Style(s.FontSize(14), s.Grow(1), s.MaxLines(1))
		state := string(tile.State)
		if tile.Bee != nil {
			state += " / " + tile.Bee.Name
		}
		ui.Text(state).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)), s.NoWrap(true))
	})
}
