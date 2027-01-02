package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// railView draws the rail: the bot inbox, the projects with their unread
// badges, the add project slot, and settings anchored at the bottom. The bell
// sits directly above settings.
func (m *Model) railView() {
	tb := ui.Current().TitleBar()
	ui.Column().Label("Project rail").Style(
		s.Width(app.RailWidth), s.Height(s.Fill), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			top := float32((stage.HeaderHeight - rail.ButtonSize) / 2)
			if inset := tb.Get(); inset.Left > 0 && inset.Bottom+8 > top {
				top = inset.Bottom + 8
			}
			return s.Padding(top, 0, 8, 0)
		}),
	).Children(func() {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				ui.Column().FocusGroup(ui.Vertical).Style(s.Width(s.Fill), s.Gap(rail.ButtonGap), s.Align(s.Center), s.Padding(0, 0, 8, 0)).Children(func() {
					for _, slot := range m.read().Rail().Slots(0) {
						if slot.Kind == rail.KindNotificationBell || slot.Kind == rail.KindSettings {
							continue
						}
						m.railSlot(slot)
					}
				})
			})
		})
		ui.Dynamic(func() {
			shell := m.read()
			for _, slot := range shell.Rail().Slots(0) {
				if slot.Kind != rail.KindSettings {
					continue
				}
				slot.Active = shell.SettingsOpen()
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(rail.ButtonGap), s.Padding(8, 0, 0, 0)).Children(func() {
					ui.Box().Style(s.Width(rail.DividerWidth), s.Height(rail.DividerHeight), s.NoShrink(true), s.Background(m.tok("borderDefault")))
					m.bellButton()
					m.railSlot(slot)
				})
				return
			}
		})
		m.projectRemoveDialogView()
	})
}

// Heights of the mark at the window edge beside a rail slot.
const (
	railMarkActive  = 28
	railMarkHover   = 16
	railMarkUnread  = 8
	railJellyRadius = 9
)

// railSlotLabel names one rail slot for assistive technology and for the
// tooltip beside it, in the language the window runs in. A project keeps the
// name the person gave it.
func (m *Model) railSlotLabel(kind rail.Kind, label string) func() string {
	if kind == rail.KindProject {
		return func() string { return label }
	}
	return m.tDyn(label)
}

// railSlot draws one rail slot as a plump Jelly squircle tile with springy
// hover and press motion.
func (m *Model) railSlot(slot rail.Slot) {
	if slot.Kind == rail.KindDivider {
		ui.Box().Style(s.Width(rail.DividerWidth), s.Height(2), s.Radius(1), s.NoShrink(true), s.Background(m.tok("borderHairline")))
		return
	}
	kind, id := slot.Kind, slot.ID
	active, unread := slot.Active && kind != rail.KindAddProject, slot.Badge.Visible
	ui.Row().Style(s.Width(s.Fill), s.Height(rail.ButtonSize), s.NoShrink(true), s.Justify(s.Center)).Draw(func(p *ui.Painter, r ui.Rect) {
		height := float32(0)
		switch hovered := p.Hovered(); {
		case active:
			height = railMarkActive
		case hovered:
			height = railMarkHover
		case unread:
			height = railMarkUnread
		}
		if height > 0 {
			col := m.pal.Peek().Text
			if active {
				col = m.pal.Peek().Honey
			}
			// Half of the mark is outside the window, which rounds one side.
			p.Fill(ui.Rect{X: r.X - 4, Y: r.Y + (r.H-height)/2, W: 8, H: height}, col, 4)
		}
	}).Children(func() {
		name := m.railSlotLabel(kind, slot.Label)
		button := asButton(ui.Box()).Current(current(active)).Label(name).Tooltip(name).TooltipPlacement(ui.Placement{Side: ui.SideRight, Offset: 10}).Style(
			s.Width(rail.ButtonSize), s.Height(rail.ButtonSize), s.NoShrink(true),
			s.Radius(railJellyRadius), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				pal := m.pal.Get()
				if active {
					return pal.Honey.Alpha(0.22).Over(pal.Elevated)
				}
				if kind == rail.KindSettings || kind == rail.KindAddProject {
					return pal.Text.Alpha(0.05)
				}
				return pal.Surface
			}),
			jellyDiscMotion(),
		).OnClick(func() { m.clickRail(kind, id) })
		if kind == rail.KindProject {
			button.ContextMenu(m.projectMenu(id, slot.Label))
		}
		m.hoverFill(button, railJellyRadius)
		button.Children(func() {
			fg := slot.Foreground
			if active {
				fg = firstToken(slot.Accent, slot.Foreground)
			}
			if kind == rail.KindProject {
				ui.Text(initials(slot.Label)).Style(m.uiText(15, s.SingleLine(true), s.MaxWidth(rail.ButtonSize-4)), s.FontWeight(s.Bold), s.TextColor(m.tok(fg)), s.NoWrap(true))
			} else {
				m.iconView(slot.Icon, 22, fg)
			}
			if slot.Badge.Visible {
				m.railBadgeView(slot.Badge.Label, slot.Badge.IsDot(), slot.Badge.Background, slot.Badge.Foreground).
					Style(s.Position(s.Absolute), s.Right(-5), s.Bottom(-3))
			}
		})
	})
}
