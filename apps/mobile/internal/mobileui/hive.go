package mobileui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func (m *Model) emptyHive() {
	if !m.link.Get().Online {
		m.emptyState("Hive offline", "Reconnect to the broker to load your plan.")
		return
	}
	m.emptyState("No plan on the map", "Start a plan in Studio to see tasks here.")
}

// hiveView shows the plan hex map and edge-to-edge task list on phones without
// repetitive rounded card wrappers.
func (m *Model) hiveView() {
	ui.Dynamic(func() {
		m.rev.Get()
		hive := m.ctl.Hive()
		layout := hive.Layout()
		if len(layout.Tiles) == 0 {
			m.emptyHive()
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16, 8, 16), s.Align(s.Center)).Children(func() {
			ui.Text(hive.PlanTitle()).Style(s.MaxLines(2), s.FontSize(15), s.FontWeight(s.Semibold))
		})
		m.hexMap(layout)
		if bee, ok := hive.Selected(); ok {
			m.beeCard(bee, layout)
		} else {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 16, 4, 16)).Children(func() {
				ui.Text("Tap a bee to see what it is working on.").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
		}
		m.sectionLabel("Tasks")
		m.hairline()
		for i, tile := range layout.Tiles {
			m.tileRow(tile, i+1)
		}
	})
}

// hiveTabletView mirrors desktop Studio: task list in a BgSidebar column on the
// left, and the hex map stage + selected bee inspector on the right.
func (m *Model) hiveTabletView() {
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.ScrollView().Style(
			s.Width(288), s.NoShrink(true), s.Height(s.Fill),
			s.Background(m.tok(app.TokenBgSidebar)),
			s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				hive := m.ctl.Hive()
				layout := hive.Layout()
				if len(layout.Tiles) == 0 {
					m.sectionLabel("Tasks")
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16, 8, 16), s.Gap(2)).Children(func() {
					ui.Text(hive.PlanTitle()).Style(s.MaxLines(2), s.FontSize(14), s.FontWeight(s.Semibold))
					ui.Text("Tasks").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.LetterSpacing(0.4), s.TextColor(m.tok(app.TokenTextMuted)))
				})
				m.hairline()
				for i, tile := range layout.Tiles {
					m.tileRow(tile, i+1)
				}
			})
		})
		ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(m.tok(app.TokenBgCanvas))).Children(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				hive := m.ctl.Hive()
				layout := hive.Layout()
				if len(layout.Tiles) == 0 {
					m.emptyHive()
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 0, 24, 0), s.Gap(12)).Children(func() {
					m.hexMap(layout)
					if bee, ok := hive.Selected(); ok {
						m.beeCard(bee, layout)
					} else {
						ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20)).Children(func() {
							ui.Text("Tap a bee to see what it is working on.").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
						})
					}
				})
			})
		})
	})
}

// hexMap paints the projected tiles and routes taps to HiveState.Tap.
func (m *Model) hexMap(layout app.HiveLayout) {
	available := ui.Current().Size().Get().Width - 24
	if available+24 >= tabletBreakpoint {
		available -= railWidth + 288
	}
	scale := min(float32(2.2), max(float32(1), available/float32(layout.Width)))
	width, height := float32(layout.Width)*scale, float32(layout.Height)*scale
	selected, hasSelection := m.ctl.Hive().Selected()
	ui.ScrollView().ScrollbarAxes(true, false).Style(s.Width(s.Fill), s.Padding(4, 12)).Children(func() {
		canvas := ui.Box().Label("Hive map").Style(s.Width(width), s.Height(height), s.Margin(0, max(0, (available-width)/2)), s.NoShrink(true))
		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			pal := m.pal.Peek()
			const pulse = float32(0.65)
			radius := float32(layout.Size)*scale - 2
			for i, tile := range layout.Tiles {
				cx, cy := r.X+float32(tile.Center.X)*scale, r.Y+float32(tile.Center.Y)*scale
				isSelected := hasSelection && tile.Bee != nil && tile.Bee.RunID == selected.RunID
				if tile.Bee != nil {
					paintBeeRoom(p, pal, *tile.Bee, tile, cx, cy, radius, isSelected, i+1, pulse)
				} else {
					paintStandbyRoom(p, pal, tile, cx, cy, radius, isSelected, i+1)
				}
			}
		})
		canvas.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind != ui.PointerRelease {
				return
			}
			m.ctl.Hive().Tap(app.Point{X: float64(ev.X / scale), Y: float64(ev.Y / scale)})
			m.bump()
		})
		ui.Effect(func() {
			m.pal.Get()
			canvas.Repaint()
		})
	})
}

// beeCard shows the inspector panel of the selected bee as a flat hairline
// section rather than a nested rounded card.
func (m *Model) beeCard(bee app.BeeCard, layout app.HiveLayout) {
	title := bee.Name
	for i, tile := range layout.Tiles {
		if tile.Bee != nil && tile.Bee.RunID == bee.RunID {
			title = fmt.Sprintf("%02d   %s", i+1, tile.ShortTitle)
			break
		}
	}
	ui.Column().Label("Bee card").Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(10),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			if glyph := roomGlyph(bee); glyph != nil {
				ui.Image(glyph).Style(s.Width(30), s.Height(30), s.NoShrink(true))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.MaxLines(2), s.FontSize(14), s.FontWeight(s.Semibold))
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(m.tok(bee.StatusToken)))
					ui.Text(bee.Role+" / "+string(bee.Status)).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
				})
			})
			ui.Button("Close").Label("Close bee card").Style(touchTarget(), s.FontSize(12)).OnClick(func() {
				m.ctl.Hive().ClearSelection()
				m.bump()
			})
		})
		m.field("Agent", bee.Name)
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
		ui.Text(label).Style(s.FontSize(12), s.Width(84), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Text(value).Style(s.FontSize(12), s.LineHeight(1.4), s.MinWidth(0), s.Basis(0), s.MaxLines(2), s.Grow(1))
	})
}

// tileRow lists one task edge-to-edge with a 1px hairline separator; a tap
// selects its bee.
func (m *Model) tileRow(tile app.HexTileView, number int) {
	workID := tile.WorkID
	el := ui.Row().Role(ui.RoleButton).Label("Task "+tile.ShortTitle).Style(
		s.Width(s.Fill), s.MinHeight(48), s.Padding(10, 16), s.Gap(10), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.ctl.Hive().SelectWork(workID)
		m.bump()
	})
	if bee, ok := m.ctl.Hive().Selected(); ok && tile.Bee != nil && tile.Bee.RunID == bee.RunID {
		el.Style(s.Background(m.selectionFill))
	}
	el.Children(func() {
		ui.Text(fmt.Sprintf("%02d", number)).Style(s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(m.tok(app.TokenTextSecondary)), s.NoShrink(true))
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(m.tok(tile.Border)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
			ui.Text(tile.ShortTitle).Style(s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true))
			if tile.Bee != nil {
				ui.Text(tile.Bee.Name).Style(s.FontSize(12), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)))
			}
		})
		state := string(tile.State)
		if tile.State == protocol.HexTileInProgress {
			state = "in progress"
		}
		m.toneChip(state, tile.Border)
	})
}
