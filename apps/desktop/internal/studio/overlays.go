package studio

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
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
	// A spot widget is the palette's second result family: when the shell
	// command index has nothing to run for the query, Enter opens the first
	// spot widget the query matched.
	if m.acceptSpotWidgetFirst() {
		return
	}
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
			s.Width(600), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(88)), m.panelShadow(), s.Padding(14, 0), s.Gap(8), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), jellyPanelEnter(),
		)
		ui.Watch(m.paletteQuery.Get, func(query, _ string) {
			if m.shell.Palette().Query() == query {
				return
			}
			m.shell.Palette().SetQuery(query)
			m.refresh()
		})
		field := ui.Box().Style(s.Width(s.Fill), s.Padding(0, 12), s.NoShrink(true))
		field.Children(func() {
			in := ui.TextInput(m.paletteQuery).Placeholder(m.tDyn("Type a command, a session or a theme")).OnSubmit(m.acceptPalette)
			in.Label("Command query").Style(s.MinHeight(36), s.Width(s.Fill), m.uiText(14))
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
		// Unrelated shell refreshes must not undo a manual scroll.
		var shownCommand, shownQuery string
		shownCursor := -1
		ui.ScrollView().Label("Command results").KeepScrollbars(true).
			Style(s.Width(s.Fill), s.MinHeight(0), s.MaxHeight(380)).Children(func() {
			ui.Dynamic(func() {
				palette := m.read().Palette()
				matches := palette.Matches()
				cursor, query := palette.Cursor(), palette.Query()
				spots := m.spotWidgetMatches(m.paletteQuery.Peek())
				selected := ""
				if cursor < len(matches) {
					selected = matches[cursor].Command.ID
				}
				reveal := selected != shownCommand || cursor != shownCursor || query != shownQuery
				shownCommand, shownCursor, shownQuery = selected, cursor, query
				if len(matches) == 0 && len(spots) == 0 {
					ui.Text(m.t("No matching commands")).Style(m.metaText(), s.Padding(12, 16), s.TextColor(m.tok("textMuted")))
					return
				}
				for i, match := range matches {
					row := m.paletteRow(i, match.Command, i == cursor)
					if i == cursor && reveal {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
					}
				}
				// The spot widgets the host serves are the palette's light
				// parameter cards: a row opens the card over the stage.
				for _, spot := range spots {
					m.spotWidgetRow(spot, false)
				}
			})
		})
		ui.Row().Style(s.Padding(4, 16), s.Wrap(true), s.Gap(12), s.NoShrink(true)).Children(func() {
			for _, hint := range []string{"Up/Down to move", "Enter to run", "Esc to close"} {
				ui.Text(m.tDyn(hint)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

// paletteRow draws one command row as a rounded Jelly pill row.
func (m *Model) paletteRow(index int, command app.Command, active bool) ui.Element {
	row := asButton(ui.Row()).TabStop(false).KeepFocus().Label(m.paletteCommandTitle(command.Title)).Style(
		s.MinHeight(38), s.Align(s.Center), s.Margin(1, 10), s.Padding(4, 12), s.Gap(8), s.Radius(cornerControl), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if active {
				pal := m.pal.Get()
				return pal.Honey.Alpha(0.16).Over(pal.Active)
			}
			return s.Transparent
		}),
		jellyRowMotion(),
	).OnClick(func() { m.acceptPaletteAt(index) })
	m.hoverFill(row, cornerControl)
	row.Children(func() {
		color := "textSecondary"
		if active {
			color = "textPrimary"
		}
		ui.Text(m.paletteCommandTitle(command.Title)).Style(m.bodyText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(color))).TooltipTruncated()
		if command.Category != "" {
			ui.Text(m.tDyn(command.Category)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
		if command.Keybinding != "" {
			ui.Text(command.Keybinding).Style(
				m.codeText(11, s.SingleLine(true)), s.Padding(2, 8), s.Radius(cornerPill),
				s.Background(m.tok("bgActive")), s.TextColor(m.tok("textMuted")),
			)
		}
	})
	return row
}

// paletteTitlePrefixes are the English prefixes the command index puts in
// front of a name it does not own, such as a theme or a session.
var paletteTitlePrefixes = []string{"Theme: ", "Language: ", "Message Bot: ", "Open Session: ", "Switch Project: "}

// paletteCommandTitle translates one palette title as its row draws it. The
// command index keeps the English title it was registered with, so switching
// language after start still changes what Cmd+K shows. A prefixed title is
// translated on its prefix alone and keeps the name it was built with.
func (m *Model) paletteCommandTitle(title string) func() string {
	for _, prefix := range paletteTitlePrefixes {
		if name, ok := strings.CutPrefix(title, prefix); ok {
			translated := m.tDyn(prefix)
			return func() string { return translated() + name }
		}
	}
	return m.tDyn(title)
}

// floatingPanel is a panel that lies over the window without stopping the rest
// of it. It takes the keyboard when it opens, so that Tab goes on inside of it
// and Escape closes it.
func (m *Model) floatingPanel(closePanel func()) ui.Element {
	return ui.Column().Role(ui.RoleDialog).Focusable().TabStop(false).FocusRing(false).AutoFocus().OnKey(func(k ui.KeyEvent) bool {
		if k.Key != ui.KeyEscape || k.Mods != 0 {
			return false
		}
		m.act(func() error {
			closePanel()
			return nil
		})
		m.focusStageCanvas()
		return true
	})
}

// notificationsView draws the notification drawer the bell opens.
func (m *Model) notificationsView() {
	ui.Show(func() bool { return m.read().Notifications().IsOpen() }, func() {
		m.floatingPanel(m.shell.CloseNotifications).Label("Notification center").Style(
			s.Position(s.Absolute), s.Left(68), s.Bottom(14), s.Width(360), s.MaxHeight(460),
			s.Padding(10, 0, 6, 0), s.Gap(4), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			m.panelShadow(),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.Padding(0, 10, 6, 14), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					return m.tf("Notifications  %d unread", m.read().Notifications().Unread())
				}).Style(m.uiText(13), s.FontWeight(s.Semibold), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				m.textButtonDyn(m.tDyn("Mark all read"), func() bool { return false }, func() {
					m.act(func() error {
						ack, err := m.shell.AcknowledgeAll()
						if err == nil {
							m.markReadOnDaemon(ack)
						}
						return err
					})
				}).Label("Mark all read")
				m.textButtonDyn(m.tDyn("Close"), func() bool { return false }, func() {
					m.act(func() error {
						m.shell.CloseNotifications()
						return nil
					})
				}).Label("Close notifications")
			})
			ui.ScrollView().Label("Notifications list").Style(s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					items := m.read().Notifications().Items()
					if len(items) == 0 {
						ui.Text(m.t("Nothing new.")).Style(m.metaText(), s.Padding(10, 14), s.TextColor(m.tok("textMuted")))
						return
					}
					expanded := m.notificationsExpanded.Get()
					shown := 0
					for _, item := range slices.Backward(items) {
						if !expanded && shown >= listPreviewLimit {
							break
						}
						m.notificationRow(item)
						shown++
					}
					if len(items) > listPreviewLimit {
						label := m.tf("Show more (%d)", len(items)-shown)
						if expanded {
							label = m.t("Show less")
						}
						ui.Row().Style(s.Padding(6, 14, 8, 14)).Children(func() {
							m.textButton(label, never, func() {
								m.notificationsExpanded.Set(!expanded)
							}).Label(showMoreButtonLabel("notifications", expanded))
						})
					}
				})
			})
		})
	})
}

// notificationRow draws one notification; a click reads it and opens the
// conversation it is about.
func (m *Model) notificationRow(item app.Notification) {
	id := item.ID
	severity := "statusReview"
	switch item.Severity {
	case app.SeverityAlert:
		severity = "signalRed"
	case app.SeverityWarning:
		severity = "accentHoney"
	}
	row := asButton(ui.Row()).Label(item.Title).Style(s.Padding(8, 14), s.Gap(10), s.Align(s.Start), s.Cursor(s.CursorPointer), s.Opacity(func() float32 {
		if item.Read {
			return 0.55
		}
		return 1
	}())).OnClick(func() {
		m.OpenNotification(id)
	})
	m.hoverFill(row, 0)
	row.Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Margin(5, 0, 0, 0), s.NoShrink(true), s.Background(m.tok(severity)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(item.Title).Style(m.uiText(12), s.FontWeight(s.Medium), s.TextColor(m.tok("textPrimary")))
			if item.Body != "" {
				ui.Text(item.Body).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			}
			ui.Text(sinceWhen(item.CreatedAt, time.Now())).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			// A high priority alert carries the micro actions the host bound to
			// it, so it is answered from the drawer without leaving the alert.
			m.notificationGenuiBlock(item)
		})
	})
}

// sinceWhen says when something happened on the clock of the user, with the day
// when it was not today.
func sinceWhen(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return at.Format("15:04")
	}
	return at.Format("Jan 2, 15:04")
}

func (m *Model) livePluginRow(plugin daemonlink.Plugin) {
	ui.Column().Style(s.Padding(8, 0), s.Gap(4), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(plugin.Name+"  "+plugin.Version).Style(m.uiText(12), s.FontWeight(s.Medium), s.Grow(1), s.TextColor(m.tok("textPrimary")))
			stateColor := "textMuted"
			if plugin.Enabled() {
				stateColor = "statusSuccess"
			}
			ui.Text(m.tDyn(pluginStateLabel(plugin.State))).Style(m.metaText(), s.TextColor(m.tok(stateColor)))
		})
		ui.Row().Style(s.Gap(12), s.Wrap(true)).Children(func() {
			ui.Text(func() string { return m.tf("%s runtime", plugin.Runtime) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d channels", len(plugin.Contributes.Channels)) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d surfaces", len(plugin.Contributes.Surfaces)) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d commands", len(plugin.Contributes.Commands)) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		})
		if plugin.Reason != "" {
			ui.Text(plugin.Reason).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
		if plugin.Enabled() && len(plugin.Contributes.Surfaces) > 0 {
			ui.Row().Style(s.Gap(6), s.Padding(2, 0, 0, 0)).Children(func() {
				for _, sf := range plugin.Contributes.Surfaces {
					surfaceID := sf.ID
					m.textButtonDyn(func() string { return m.tf("Open %s", sf.Title) }, never, func() {
						m.act(func() error {
							if _, err := m.shell.Deck().OpenSurface(surfaceID); err != nil {
								return err
							}
							m.shell.CloseSettings()
							return nil
						})
					})
				}
			})
		}
	})
}

func (m *Model) localPluginRow(plugin app.PluginView) {
	id := plugin.ID
	ui.Column().Style(s.Padding(8, 0), s.Gap(4), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(plugin.Name+"  "+plugin.Version).Style(m.uiText(12), s.FontWeight(s.Medium), s.Grow(1), s.TextColor(m.tok("textPrimary")))
			state := "Disabled"
			color := "textMuted"
			if plugin.Enabled {
				state = "Enabled"
				color = "statusSuccess"
			}
			ui.Text(state).Style(m.metaText(), s.TextColor(m.tok(color))).TooltipTruncated()
		})
		if plugin.Description != "" {
			ui.Text(plugin.Description).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
		ui.Row().Style(s.Gap(12), s.Wrap(true)).Children(func() {
			ui.Text(plugin.Runtime).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d channels", plugin.Channels) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d surfaces", plugin.Surfaces) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			ui.Text(func() string { return m.tf("%d commands", plugin.Commands) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		})
		ui.Row().Style(s.Gap(6), s.Padding(2, 0, 0, 0)).Children(func() {
			label := "Enable"
			if plugin.Enabled {
				label = "Disable"
			}
			m.textButton(label, func() bool { return plugin.Enabled }, func() {
				m.act(func() error {
					return m.shell.Settings().SetPluginEnabled(id, !plugin.Enabled)
				})
			})
			if plugin.Permissions.RequiresTrust && !plugin.Trusted {
				m.textButtonDyn(m.tDyn("Trust"), never, func() {
					m.act(func() error {
						return m.shell.Settings().TrustPlugin(id)
					})
				})
			}
		})
	})
}

// pluginStateLabel formats a daemon plugin state in normal sentence case.
func pluginStateLabel(state string) string {
	s := strings.TrimSpace(strings.ToLower(state))
	if s == "" {
		return "Unknown"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// themeKindLabel says what kind of theme an option is.
func themeKindLabel(kind theme.Kind) string {
	switch kind {
	case theme.KindDark:
		return "Dark"
	case theme.KindHCDark:
		return "High contrast dark"
	case theme.KindHCLight:
		return "High contrast light"
	default:
		return "Light"
	}
}

// themeRow draws one theme option; a click hot switches the palette through
// app.Shell.SelectTheme.
func (m *Model) themeRow(option app.ThemeOption) {
	id := option.ID
	row := asChoice(ui.Row(), option.Active).Label("Theme "+option.Name).Style(
		s.Height(32), s.Padding(0, settingsInset), s.Gap(10), s.Cursor(s.CursorPointer), s.Margin(0, -settingsInset),
		s.Background(func() s.Color {
			if option.Active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.SelectTheme(id)
			return err
		})
	})
	m.hoverFill(row, 0)
	row.Children(func() {
		ui.Text(option.Name).Style(m.bodyText(), s.Grow(1), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.tDyn(themeKindLabel(option.Kind))).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		if option.Active {
			ui.Text(m.tDyn("Active")).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("accentHoney")))
		}
	})
}
