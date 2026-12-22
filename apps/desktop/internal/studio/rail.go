package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// railView draws the 64 DIP server rail from rail.Controller.Slots: the bot
// mode toggle, the project squircles with their unread badges, the add
// project slot, and the bell and settings cluster at the bottom.
func (m *Model) railView() {
	ui.Column().Label("Project rail").Style(
		s.Width(app.RailWidth), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center),
		s.Padding(rail.TopInset, 0), s.Gap(rail.ButtonGap),
		s.Background(m.tok("bgRail")), s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Dynamic(func() {
			for _, slot := range m.read().Rail().Slots(0) {
				if slot.Kind == rail.KindNotificationBell || slot.Kind == rail.KindSettings {
					continue
				}
				m.railSlot(slot)
			}
		})
		ui.Spacer()
		ui.Dynamic(func() {
			for _, slot := range m.read().Rail().Slots(0) {
				if slot.Kind == rail.KindNotificationBell || slot.Kind == rail.KindSettings {
					m.railSlot(slot)
				}
			}
		})
	})
}

// railSlot draws one rail slot and wires its click to app.Shell.ClickRail.
func (m *Model) railSlot(slot rail.Slot) {
	if slot.Kind == rail.KindDivider {
		ui.Box().Style(s.Width(rail.DividerWidth), s.Height(rail.DividerHeight), s.NoShrink(true), s.Background(m.tok(slot.Background)))
		return
	}
	kind, id := slot.Kind, slot.ID
	button := ui.Box().Label(slot.Label).Style(
		s.Width(rail.ButtonSize), s.Height(rail.ButtonSize), s.NoShrink(true),
		s.Radius(rail.ButtonRadius), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(m.tok(slot.Background)), s.BorderWidth(1), s.BorderColor(m.tok(slot.Border)),
	).OnClick(func() {
		m.act(func() error {
			actions, err := m.shell.ClickRail(kind, id)
			if err != nil {
				return err
			}
			m.runRailActions(actions)
			return nil
		})
	})
	m.hoverFill(button, rail.ButtonRadius)
	button.Children(func() {
		if slot.Kind == rail.KindProject {
			accent := slot.Accent
			if accent == "" {
				accent = slot.Foreground
			}
			fg := slot.Foreground
			if slot.Active {
				fg = accent
			}
			ui.Text(initials(slot.Label)).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(m.tok(fg)), s.NoWrap(true))
		} else {
			m.iconView(slot.Icon, 20, slot.Foreground)
		}
		if slot.Active && slot.Kind == rail.KindProject {
			ui.Box().Style(
				s.Position(s.Absolute), s.Left(-rail.Padding), s.Top(11), s.Width(4), s.Height(20),
				s.Radius(0, 2, 2, 0), s.Background(m.tok("textPrimary")),
			)
		}
		if slot.Badge.Visible {
			m.badgeView(slot.Badge.Label, slot.Badge.IsDot(), slot.Badge.Background, slot.Badge.Foreground).
				Style(s.Position(s.Absolute), s.Right(-6), s.Bottom(-6))
		}
		// The bell is the entrance to the notification drawer, so a tier 0
		// Intellect hint for the notifications area marks it here, without a
		// badge of its own and without opening anything.
		if kind == rail.KindNotificationBell && m.notificationsHintDot() {
			m.hintDot("Notifications hint").Style(s.Position(s.Absolute), s.Left(5), s.Top(5))
		}
	})
}
