package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
)

// sidebarView draws the 248 DIP channel column from sidebar.Controller: the
// project overview channels, the agent sessions and plugin channels in
// project mode, the bot search and bot list in bot mode, and the usage
// drawer pinned to the bottom.
func (m *Model) sidebarView() {
	ui.Column().Label("Sidebar").Hidden(func() bool { return m.read().Sidebar().Collapsed() }).Style(
		s.Width(func() s.Length { return s.Px(float32(m.read().Sidebar().Width())) }),
		s.Height(s.Fill), s.NoShrink(true),
		s.Background(m.tok("bgSidebar")), s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(
			s.Height(52), s.NoShrink(true), s.Padding(0, 16), s.Gap(8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text(func() string { return m.sidebarTitle() }).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			ui.Text(func() string {
				if m.mode == ModeLive {
					return "LIVE"
				}
				return "DEMO"
			}).Style(
				m.metaText(), s.FontWeight(s.Semibold), s.Padding(2, 6), s.Radius(4),
				s.Background(m.tok("bgElevated")),
				s.TextColor(func() s.Color {
					if m.mode == ModeLive {
						return m.pal.Get().Success
					}
					return m.pal.Get().Honey
				}),
			)
			ui.Text(func() string {
				if m.read().Rail().Mode() == rail.ModeBotDM {
					return "BOT"
				}
				return "PROJECT"
			}).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("textMuted")))
		})
		if m.mode == ModeDemo {
			ui.Row().Label("Demo mode banner").Style(
				s.NoShrink(true), s.Padding(6, 14), s.Gap(6),
				s.Background(m.tok("bgElevated")), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
			).Children(func() {
				ui.Text("Demo mode: "+m.ModeDetail()).Style(m.metaText(), s.SingleLine(false), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
			})
		}
		ui.Box().Hidden(func() bool { return m.read().Rail().Mode() != rail.ModeBotDM }).Style(s.Padding(10, 10, 4, 10)).Children(func() {
			ui.SearchField(m.botQuery).Placeholder(sidebar.SearchPlaceholder).Label("Search bots").Style(s.Width(s.Fill))
		})
		ui.Watch(m.botQuery.Get, func(query, _ string) {
			if m.shell.Sidebar().Query() == strings.TrimSpace(query) {
				return
			}
			// A search field is a text input: typing in it cools the Intellect
			// down like every other input of the window. An emptied field is
			// the window restoring the list, not the user typing.
			if strings.TrimSpace(query) != "" {
				m.noteIntellectInput(intellect.FocusTextInput)
			}
			m.shell.Sidebar().SetSearch(query)
			m.refresh()
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(8, 0)).Children(func() {
			ui.Dynamic(func() {
				for _, section := range m.read().Sidebar().Sections() {
					m.sidebarSection(section)
				}
			})
		})
		m.usageView()
	})
}

// sidebarTitle names the column: the active project, or the bot inbox.
func (m *Model) sidebarTitle() string {
	shell := m.read()
	if shell.Rail().Mode() == rail.ModeBotDM {
		return "Direct Messages"
	}
	active := shell.Rail().ActiveProjectID()
	for _, project := range shell.Rail().Projects() {
		if project.ID == active {
			return project.Name
		}
	}
	return "HoneyComb"
}

// sidebarSection draws one section header and its rows.
func (m *Model) sidebarSection(section sidebar.SectionView) {
	ui.Column().Style(s.Gap(2), s.Padding(4, 8, 10, 8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(strings.ToUpper(section.Title)).Style(m.sectionLabel(), s.Padding(6, 8), s.Grow(1), s.TextColor(m.tok("textMuted")))
			if section.Section == sidebar.SectionSessions && m.mode == ModeLive {
				m.newSessionButton()
			}
		})
		for _, row := range section.Rows {
			m.sidebarRow(row)
		}
	})
}

// newSessionButton opens an empty conversation in the active project.
func (m *Model) newSessionButton() {
	button := ui.Row().Label("New session").Style(
		s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() { m.act(m.startNewSession) })
	m.hoverFill(button, 6)
	button.Children(func() { m.iconView("plus", 14, "textSecondary") })
}

// sidebarRow draws one channel, session, plugin or bot row and wires its
// click to app.Shell.SelectChannel.
func (m *Model) sidebarRow(row sidebar.Row) {
	id := row.ID
	el := ui.Row().Label(row.Title).Style(
		s.Height(sidebar.RowHeight), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if row.Selected {
				return m.pal.Get().Token(row.Background)
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.SelectChannel(id)
			if err == nil && row.Kind == sidebar.RowKindPlugin {
				m.openPluginChannelSurface(id)
			}
			return err
		})
	})
	m.hoverFill(el, 6)
	el.Children(func() {
		icon := row.Icon
		if icon == "" {
			icon = row.Marker
		}
		accent := row.Foreground
		if row.Accent != "" && row.Selected {
			accent = row.Accent
		}
		m.iconView(icon, 16, accent)
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(row.Title).Style(m.bodyText(), s.TextColor(m.tok(row.Foreground)), s.FontWeight(func() s.Weight {
				if row.Selected || row.Unread > 0 {
					return s.Semibold
				}
				return s.Regular
			}()))
			if row.Detail != "" && row.Kind == sidebar.RowKindBot {
				ui.Text(row.Detail).Style(m.metaText(), s.TextColor(m.tok(firstToken(row.DetailToken, "textMuted"))))
			}
		})
		if row.Running || row.Online {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(m.tok(firstToken(row.DotToken, "statusSuccess"))))
		}
		if row.Badge.Visible {
			m.badgeView(row.Badge.Label, false, firstToken(row.Badge.Background, "signalRed"), firstToken(row.Badge.Foreground, "textPrimary")).
				Style(s.BorderWidth(0))
		}
	})
}

// usageView draws the usage drawer from usage.Controller: the always-visible
// context bar, and above it, while expanded, the tools, git and meters
// sections whose rows run app.Shell.ActivateUsageRow.
func (m *Model) usageView() {
	ui.Column().Label("Usage drawer").Style(
		s.Height(func() s.Length {
			if m.read().Usage().Expanded() {
				return s.Px(app.UsageDrawerHeight)
			}
			return s.Px(app.UsageHandleHeight)
		}),
		s.NoShrink(true), s.Position(s.Relative), s.Background(m.tok("bgDeck")),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.ScrollView().Hidden(func() bool { return !m.read().Usage().Expanded() }).Style(s.Grow(1), s.MinHeight(0), s.Padding(6, 0)).Children(func() {
			ui.Dynamic(func() {
				shell := m.read()
				if !shell.Usage().Expanded() {
					return
				}
				for _, section := range shell.Usage().Sections() {
					m.usageSection(section)
				}
			})
		})
		m.usageBar()
		// The usage hint is an ambient tier 0 marker anchored to the top of the
		// handle, so the drawer keeps its height while a finding is visible.
		m.intellectUsageHintView()
	})
}

// usageBar draws the collapsed context strip that toggles the drawer.
func (m *Model) usageBar() {
	bar := ui.Row().Label("Toggle usage drawer").Style(
		s.Height(app.UsageHandleHeight), s.NoShrink(true), s.Padding(0, 14), s.Gap(10), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.ToggleUsage()
			return err
		})
	})
	m.hoverFill(bar, 0)
	bar.Children(func() {
		m.meterTrack(func() usage.Meter {
			b := m.read().Usage().Bar()
			return usage.Meter{Percent: b.Percent, TrackToken: b.TrackToken, FillToken: b.FillToken}
		}, 56)
		ui.Text(func() string { return m.read().Usage().Bar().PercentLabel }).Style(s.FontSize(11), s.NoWrap(true), s.NoShrink(true), s.TextColor(m.tok("textPrimary")))
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Justify(s.End)).Children(func() {
			m.iconView("git-branch", 13, "textMuted")
			ui.Text(func() string { return m.read().Usage().Bar().Branch }).Style(m.metaText(), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
		})
		ui.Dynamic(func() {
			icon := "chevron-down"
			if !m.read().Usage().Expanded() {
				icon = "chevron-right"
			}
			m.iconView(icon, 12, "textSecondary")
		})
	})
}

// usageSection draws one drawer section.
func (m *Model) usageSection(section usage.SectionView) {
	ui.Column().Style(s.Gap(2), s.Padding(2, 8, 8, 8)).Children(func() {
		ui.Text(strings.ToUpper(section.Title)).Style(m.sectionLabel(), s.Padding(4, 6), s.TextColor(m.tok("textMuted")))
		for _, row := range section.Rows {
			m.usageRow(row)
		}
	})
}

// usageRow draws one drawer row: an action, or a meter with its markers.
func (m *Model) usageRow(row usage.Row) {
	id := row.ID
	el := ui.Column().Label(row.Title).Style(
		s.Padding(5, 8), s.Gap(4), s.Radius(6), s.Cursor(s.CursorPointer),
		s.Opacity(func() float32 {
			if row.Disabled {
				return 0.5
			}
			return 1
		}()),
		s.Background(func() s.Color {
			if row.Active {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		if row.Disabled {
			return
		}
		m.act(func() error {
			actions, err := m.shell.ActivateUsageRow(id)
			if err != nil {
				return err
			}
			for _, action := range actions {
				if action.Kind == usage.ActionPluginCommand && action.Command != "" {
					if cmdErr := m.runPluginCommand(action.Command); cmdErr != nil {
						return cmdErr
					}
				}
			}
			return nil
		})
	})
	m.hoverFill(el, 6)
	el.Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.iconView(row.Icon, 14, firstToken(row.Foreground, "textSecondary"))
			ui.Text(row.Title).Style(m.bodyText(), s.FontSize(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(firstToken(row.Foreground, "textPrimary"))))
			if row.Detail != "" {
				ui.Text(row.Detail).Style(m.metaText(), s.TextColor(m.tok(firstToken(row.DetailToken, "textMuted"))))
			}
		})
		if row.Meter != nil {
			meter := *row.Meter
			m.meterTrack(func() usage.Meter { return meter }, 0)
		}
	})
}

// meterTrack paints a usage meter: the track, the fill and its markers.
func (m *Model) meterTrack(read func() usage.Meter, width float32) {
	var track ui.Element
	el := ui.Box().Ref(&track).Style(s.Height(6), s.NoShrink(true), s.Radius(3))
	if width > 0 {
		el.Style(s.Width(width))
	} else {
		el.Style(s.Width(s.Fill))
	}
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		meter := read()
		pal := m.pal.Peek()
		p.Fill(r, pal.Token(firstToken(meter.TrackToken, "trackBg")), 3)
		pct := float32(meter.Percent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if pct > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * pct / 100, H: r.H}, pal.Token(firstToken(meter.FillToken, "accentHoney")), 3)
		}
		for _, marker := range meter.Markers {
			x := r.X + r.W*float32(marker.Percent)/100
			p.Fill(ui.Rect{X: x - 0.75, Y: r.Y - 2, W: 1.5, H: r.H + 4}, pal.Token(firstToken(marker.Token, "textMuted")), 0)
		}
	})
	ui.Effect(func() {
		m.rev.Get()
		m.pal.Get()
		track.Repaint()
	})
}

// firstToken returns the first non-empty token name.
func firstToken(tokens ...string) string {
	for _, token := range tokens {
		if token != "" {
			return token
		}
	}
	return ""
}
