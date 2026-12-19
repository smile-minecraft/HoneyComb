package studio

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// openPalette opens the command palette through the shell's Cmd+K binding.
func (m *Model) openPalette() {
	m.handleKey(app.KeyEvent{Key: "k", Modifiers: app.ModCmd})
}

// syncPaletteOpen mirrors the shell palette's open state into the overlay.
func (m *Model) syncPaletteOpen() {
	open := m.shell.Palette().IsOpen()
	if m.paletteOpen.Peek() != open {
		m.paletteOpen.Set(open)
	}
	if !open && m.paletteQuery.Peek() != "" {
		m.paletteQuery.Set("")
	}
}

// acceptPalette runs the highlighted palette command.
func (m *Model) acceptPalette() {
	m.act(func() error {
		_, err := m.shell.Palette().Accept()
		return err
	})
	m.syncPaletteOpen()
}

// acceptPaletteAt highlights row index and runs it, as a click on the row.
func (m *Model) acceptPaletteAt(index int) {
	controller := m.shell.Palette()
	controller.Move(index - controller.Cursor())
	m.acceptPalette()
}

// paletteView draws the Cmd+K command palette over the window. Its query,
// matches, highlighted row and accept all run in app.PaletteController.
func (m *Model) paletteView() {
	ui.Watch(m.paletteOpen.Get, func(open, _ bool) {
		if !open && m.shell.Palette().IsOpen() {
			m.shell.Palette().Close()
			m.paletteQuery.Set("")
			m.refresh()
		}
	})
	ui.Dialog(m.paletteOpen, func(panel ui.Element) {
		panel.Label("Command palette").Style(
			s.Width(600), s.MaxWidth(s.Percent(92)), s.Padding(8), s.Gap(6), s.Radius(14),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		)
		ui.Watch(m.paletteQuery.Get, func(query, _ string) {
			if m.shell.Palette().Query() == query {
				return
			}
			m.shell.Palette().SetQuery(query)
			m.refresh()
		})
		field := ui.Box().Style(s.Width(s.Fill))
		field.Children(func() {
			in := ui.TextInput(m.paletteQuery).Placeholder("Type a command, a session or a theme").OnSubmit(m.acceptPalette)
			in.Label("Command query").Style(s.Width(s.Fill), s.FontSize(14))
			in.Focus()
		})
		field.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				m.act(func() error {
					m.shell.Palette().Move(1)
					return nil
				})
			case ui.KeyUp:
				m.act(func() error {
					m.shell.Palette().Move(-1)
					return nil
				})
			default:
				return false
			}
			return true
		})
		ui.ScrollView().Label("Command results").Style(s.Width(s.Fill), s.MaxHeight(380)).Children(func() {
			ui.Dynamic(func() {
				shell := m.read()
				matches := shell.Palette().Matches()
				cursor := shell.Palette().Cursor()
				if len(matches) == 0 {
					ui.Text("No matching commands").Style(metaText, s.Padding(12), s.TextColor(m.tok("textMuted")))
					return
				}
				for i, match := range matches {
					m.paletteRow(i, match.Command, i == cursor)
				}
			})
		})
		ui.Row().Style(s.Padding(4, 8), s.Gap(14)).Children(func() {
			for _, hint := range []string{"Up/Down to move", "Enter to run", "Esc to close"} {
				ui.Text(hint).Style(metaText, s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

// paletteRow draws one command row.
func (m *Model) paletteRow(index int, command app.Command, active bool) {
	row := ui.Row().Label(command.Title).Style(
		s.Height(34), s.Padding(0, 10), s.Gap(10), s.Radius(8), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() { m.acceptPaletteAt(index) })
	m.hoverFill(row, 8)
	row.Children(func() {
		color := "textSecondary"
		if active {
			color = "textPrimary"
		}
		ui.Text(command.Title).Style(bodyText, s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(color)))
		if command.Category != "" {
			ui.Text(command.Category).Style(metaText, s.TextColor(m.tok("textMuted")))
		}
		if command.Keybinding != "" {
			ui.Text(command.Keybinding).Style(
				s.Font("monospace"), s.FontSize(11), s.Padding(1, 6), s.Radius(4),
				s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), s.TextColor(m.tok("textMuted")),
			)
		}
	})
}

// notificationsView draws the notification drawer the rail bell opens.
func (m *Model) notificationsView() {
	ui.Show(func() bool { return m.read().Notifications().IsOpen() }, func() {
		ui.Column().Label("Notification center").Style(
			s.Position(s.Absolute), s.Left(app.RailWidth+10), s.Bottom(14), s.Width(360), s.MaxHeight(460),
			s.Padding(10), s.Gap(4), s.Radius(12),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.35)}),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.Padding(2, 4, 6, 4)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("Notifications  %d unread", m.read().Notifications().Unread())
				}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				m.pill("Mark all read", func() bool { return false }, func() {
					m.act(func() error {
						_, err := m.shell.AcknowledgeAll()
						return err
					})
				})
				m.pill("Close", func() bool { return false }, func() {
					m.act(func() error {
						m.shell.CloseNotifications()
						return nil
					})
				}).Label("Close notifications")
			})
			ui.ScrollView().Style(s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					items := m.read().Notifications().Items()
					if len(items) == 0 {
						ui.Text("Nothing new.").Style(metaText, s.Padding(10), s.TextColor(m.tok("textMuted")))
					}
					for _, item := range items {
						m.notificationRow(item)
					}
				})
			})
		})
	})
}

// notificationRow draws one notification; a click acknowledges it.
func (m *Model) notificationRow(item app.Notification) {
	id := item.ID
	severity := "statusReview"
	switch item.Severity {
	case app.SeverityAlert:
		severity = "signalRed"
	case app.SeverityWarning:
		severity = "accentHoney"
	}
	row := ui.Row().Label(item.Title).Style(s.Padding(8), s.Gap(10), s.Radius(8), s.Align(s.Start), s.Cursor(s.CursorPointer), s.Opacity(func() float32 {
		if item.Read {
			return 0.55
		}
		return 1
	}())).OnClick(func() {
		if item.Read {
			return
		}
		m.act(func() error {
			_, err := m.shell.AcknowledgeNotification(id)
			return err
		})
	})
	m.hoverFill(row, 8)
	row.Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Margin(5, 0, 0, 0), s.NoShrink(true), s.Background(m.tok(severity)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(item.Title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(m.tok("textPrimary")))
			if item.Body != "" {
				ui.Text(item.Body).Style(metaText, s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			}
			ui.Text(item.CreatedAt.Format("15:04")).Style(metaText, s.TextColor(m.tok("textMuted")))
		})
	})
}

// settingsView draws the settings panel the rail gear opens: the theme list
// that hot switches the palette, the amber accent lock, and the plugins.
func (m *Model) settingsView() {
	ui.Show(func() bool { return m.read().SettingsOpen() }, func() {
		ui.Column().Label("Settings").Style(
			s.Position(s.Absolute), s.Left(app.RailWidth+10), s.Bottom(64), s.Width(380), s.MaxHeight(520),
			s.Padding(14), s.Gap(10), s.Radius(12),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.35)}),
		).Children(func() {
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Text("Settings").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				m.pill("Close", func() bool { return false }, func() {
					m.act(func() error {
						m.shell.CloseSettings()
						return nil
					})
				}).Label("Close settings")
			})
			ui.Text("COLOR THEME").Style(sectionLabel, s.TextColor(m.tok("textMuted")))
			ui.Dynamic(func() {
				for _, option := range m.read().Settings().Themes() {
					m.themeRow(option)
				}
			})
			ui.Row().Style(s.Gap(10), s.Padding(4, 0)).Children(func() {
				ui.Text("Keep the amber accent on every theme").Style(s.FontSize(12), s.Grow(1), s.TextColor(m.tok("textSecondary")))
				m.pill(func() string {
					return "Toggle accent lock"
				}(), func() bool { return m.read().Settings().PreserveHoneyAccent() }, func() {
					m.act(func() error {
						_, err := m.shell.SetPreserveHoneyAccent(!m.shell.Settings().PreserveHoneyAccent())
						return err
					})
				})
			})
			ui.Text("PLUGINS").Style(sectionLabel, s.TextColor(m.tok("textMuted")))
			ui.Dynamic(func() {
				for _, plugin := range m.read().Settings().Plugins() {
					ui.Column().Style(s.Padding(8), s.Gap(2), s.Radius(8), s.Background(m.tok("bgSurface"))).Children(func() {
						ui.Text(plugin.Name+"  "+plugin.Version).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(m.tok("textPrimary")))
						ui.Text(plugin.Description).Style(metaText, s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					})
				}
			})
		})
	})
}

// themeRow draws one theme option; a click hot switches the palette through
// app.Shell.SelectTheme.
func (m *Model) themeRow(option app.ThemeOption) {
	id := option.ID
	row := ui.Row().Label("Theme "+option.Name).Style(
		s.Height(34), s.Padding(0, 10), s.Gap(10), s.Radius(8), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if option.Active {
				return m.pal.Get().Honey
			}
			return m.pal.Get().Hairline
		}),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.SelectTheme(id)
			return err
		})
	})
	m.hoverFill(row, 8)
	row.Children(func() {
		ui.Text(option.Name).Style(bodyText, s.Grow(1), s.TextColor(m.tok("textPrimary")))
		ui.Text(strings.ToUpper(string(option.Kind))).Style(metaText, s.TextColor(m.tok("textMuted")))
		if option.Active {
			ui.Text("Active").Style(metaText, s.FontWeight(s.Semibold), s.TextColor(m.tok("accentHoney")))
		}
	})
}
