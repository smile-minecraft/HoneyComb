package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// sidebarInset is the left edge every line of the sidebar shares (8px row margin + 10px row padding).
const sidebarInset = 18

// sidebarView draws the channel column from sidebar.Controller: the search
// entrance, then the project overview channels, the plugin channels and the
// agent sessions in project mode, or the bot list in bot mode.
func (m *Model) sidebarView() {
	ui.Column().Label("Sidebar").Hidden(func() bool { return !m.read().SidebarVisible() }).Style(
		s.Width(func() s.Length { return s.Px(float32(m.read().Layout().SidebarWidth)) }),
		s.Height(s.Fill), s.NoShrink(true), s.Background(m.tok("bgSidebar")), s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		botMode := func() bool { return m.read().Rail().Mode() == rail.ModeBotDM }
		tb := ui.Current().TitleBar()
		ui.Row().DragWindow().Style(
			s.Height(stage.HeaderHeight), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if inset := tb.Get(); inset.Left > app.RailWidth {
					return s.Padding(0, 0, 0, inset.Left-app.RailWidth)
				}
				return s.Of()
			}),
		).Children(func() {
			ui.Show(func() bool { return !botMode() }, m.searchButton)
			ui.Box().Hidden(func() bool { return !botMode() }).Style(s.Width(s.Fill), s.Padding(0, 8)).Children(func() {
				ui.SearchField(m.botQuery).Placeholder(sidebar.SearchPlaceholder).Label("Search bots").Style(s.Width(s.Fill), s.Radius(cornerPill))
			})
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
			ui.Column().Role(ui.RoleNavigation).Label("Channels and sessions").FocusGroup(ui.Vertical).OnKey(m.sidebarKey).Children(func() {
				ui.Dynamic(func() {
					m.sidebarStops = nil
					sections := m.read().Sidebar().Sections()
					if botMode() {
						// Bot mode lists the bots the person created and
						// nothing else: no built-in bot, no domain group.
						m.botSidebarList(sections)
						return
					}
					for i, section := range sections {
						nextIsPlugin := i+1 < len(sections) && len(sections[i+1].Rows) > 0 && sections[i+1].Rows[0].Kind == sidebar.RowKindPlugin
						m.sidebarSection(section, i == 0, nextIsPlugin)
					}
				})
			})
		})
		// The status card lies over the end of the column. The list makes room
		// for all of it, open or closed.
		ui.Box().Style(s.NoShrink(true), s.Height(func() s.Length { return s.Px(float32(m.read().Layout().UsageHeight)) }))
		m.botEditorDialogs()
	})
}

// sidebarTitle names the column: the active project, or the bot inbox.
func (m *Model) sidebarTitle() string {
	shell := m.read()
	if shell.Rail().Mode() == rail.ModeBotDM {
		return m.t("Direct Messages")
	}
	active := shell.Rail().ActiveProjectID()
	for _, project := range shell.Rail().Projects() {
		if project.ID == active {
			return project.Name
		}
	}
	return "HoneyComb"
}

// sidebarSection draws one section header and its rows. The first section of a
// project is the overview, which needs no header to be understood. When plugin
// channels sit directly beneath Overview, the trailing gap is omitted so Usage
// flows straight into them without a dead break.
func (m *Model) sidebarSection(section sidebar.SectionView, first, nextIsPlugin bool) {
	padBottom := float32(10)
	if section.Section == sidebar.SectionOverview && nextIsPlugin {
		padBottom = 0
	}
	ui.Column().Style(s.Padding(0, 0, padBottom, 0)).Children(func() {
		if (!first || section.Section != sidebar.SectionOverview) && (len(section.Rows) == 0 || section.Rows[0].Kind != sidebar.RowKindPlugin) {
			ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Align(s.Center), s.Padding(0, 8, 0, sidebarInset)).Children(func() {
				ui.Text(m.t(section.Title)).Style(m.sectionLabel(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
				if section.Section == sidebar.SectionSessions && m.mode == ModeLive {
					m.newSessionButton()
				}
			})
		}
		for _, row := range section.Rows {
			m.sidebarRow(row)
		}
		if section.Section == sidebar.SectionOverview {
			m.sidebarUsageRow()
		}
	})
}

// sidebarUsageRow draws the Usage overview channel right below Task Board.
func (m *Model) sidebarUsageRow() {
	selected := func() bool { return m.usagePageOpen.Get() }
	el := asButton(ui.Row()).Current(current(selected())).Label("Usage").Style(
		s.Height(sidebar.RowHeight), s.Margin(1, 8), s.Padding(0, 10), s.Gap(9), s.Radius(cornerControl), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if selected() {
				pal := m.pal.Get()
				return pal.Honey.Alpha(0.11).Over(pal.Active)
			}
			return s.Transparent
		}),
		jellyRowMotion(),
	).OnClick(func() {
		m.openUsagePage()
	})
	m.hoverFill(el, cornerControl)
	el.Children(func() {
		accent := "textSecondary"
		if selected() {
			accent = "accentHoney"
		}
		m.iconView("usage", 18, accent)
		ui.Text(m.tDyn("Usage")).Label("Title of Usage").Style(
			m.bodyText(), s.FontWeight(func() s.Weight {
				if selected() {
					return s.Semibold
				}
				return s.Medium
			}), s.Grow(1), s.MinWidth(0),
			s.TextColor(func() s.Color {
				if selected() {
					return m.pal.Get().Text
				}
				return m.pal.Get().TextSecondary
			}),
		)
	})
	m.sidebarStops = append(m.sidebarStops, sidebarStop{el: el})
}

// newSessionButton opens an empty conversation in the active project.
func (m *Model) newSessionButton() {
	button := asButton(ui.Row()).Label("New session").Tooltip(m.tDyn("New session")).Style(
		s.Width(26), s.Height(26), s.Radius(13), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.06) }),
		jellyDiscMotion(),
	).OnClick(func() { m.act(m.startNewSession) })
	m.hoverFill(button, 13)
	m.sidebarStops = append(m.sidebarStops, sidebarStop{el: button})
	button.Children(func() { m.iconView("plus", 14, "textSecondary") })
}

// sidebarRow draws one channel, session, plugin or bot row and wires its
// click to app.Shell.SelectChannel.
func (m *Model) sidebarRow(row sidebar.Row) {
	if row.Dispatched.Count > 0 {
		m.dispatcherRow(row)
		return
	}
	if row.Kind == sidebar.RowKindBot && m.botMode() {
		// A bot of the list carries the press that edits it.
		m.botSidebarRow(row)
		return
	}
	el := m.sidebarRowButton(row)
	el.Style(s.Margin(1, 8), s.Radius(cornerControl), s.Background(m.rowFill(row)), jellyRowMotion())
	m.hoverFill(el, cornerControl)
	m.sessionRowMenu(el, row)
	m.sidebarStops = append(m.sidebarStops, sidebarStop{row: row, el: el})
}

// rowFill is the ground of a row, filled while it is the selected one.
func (m *Model) rowFill(row sidebar.Row) func() s.Color {
	return func() s.Color {
		if row.Selected && !m.usagePageOpen.Get() {
			pal := m.pal.Get()
			return pal.Honey.Alpha(0.11).Over(pal.Token(row.Background))
		}
		return s.Transparent
	}
}

// sessionRowMenu gives the row of a session its context menu.
func (m *Model) sessionRowMenu(el ui.Element, row sidebar.Row) {
	if row.Kind == sidebar.RowKindSession && m.mode == ModeLive {
		el.ContextMenu(m.sessionMenu(row.ID))
	}
}

// sidebarRowButton draws what a row shows and opens. Its ground is left to the
// caller, because a row that folds others is wider than its button.
func (m *Model) sidebarRowButton(row sidebar.Row) ui.Element {
	id := row.ID
	height := float32(sidebar.RowHeight)
	if row.Detail != "" && row.Kind == sidebar.RowKindBot {
		// A bot has a second line that says what it does.
		height = 46
	}
	el := asButton(ui.Row()).Current(current(row.Selected && !m.usagePageOpen.Get())).Label(row.Title).Style(
		s.Height(height), s.Padding(0, 10), s.Gap(9), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.closeUsagePage()
		m.act(func() error {
			_, err := m.shell.SelectChannel(id)
			if err == nil && row.Kind == sidebar.RowKindPlugin {
				m.openPluginChannelSurface(id)
			}
			if row.Kind == sidebar.RowKindSession || row.Kind == sidebar.RowKindBot {
				// Whoever opens a conversation is about to write in it.
				m.composerFocus.Set(true)
			}
			return err
		})
	})
	if row.Nested {
		el.Style(s.Padding(0, 10, 0, 0))
	}
	el.Children(func() {
		if row.Nested {
			m.threadLine(row)
		}
		icon := row.Icon
		if icon == "" {
			icon = row.Marker
		}
		if strings.Contains(strings.ToLower(row.ID+" "+row.Title), "scorecard") {
			icon = "scorecard"
			el.Tooltip(m.t("Scorecard") + " · " + m.t("Review notes"))
		}
		accent := row.Foreground
		if row.Accent != "" && row.Selected {
			accent = row.Accent
		}
		if row.Kind == sidebar.RowKindSession {
			ui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true)).Children(func() {
				if strings.TrimSpace(row.Agent) != "" {
					m.agentLogoView(row.Agent, 18, protocol.ProviderColorToken(row.Agent))
				} else {
					m.iconView(icon, 18, accent)
				}
				if row.Running || row.Online {
					m.statusDot(firstToken(row.DotToken, "statusSuccess")).Label(sessionStateLabel(row)).Style(s.Position(s.Absolute), s.Right(-2), s.Bottom(-1))
				}
			})
		} else {
			m.iconView(icon, 18, accent)
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ink := row.Foreground
			weight := s.Medium
			if row.Selected && !m.usagePageOpen.Get() {
				weight = s.Semibold
				ink = "textPrimary"
			}
			ui.Text(m.tDyn(row.Title)).Label("Title of "+row.Title).Style(m.uiText(14, s.SingleLine(true)), s.FontWeight(weight), s.TextColor(m.tok(ink))).TooltipTruncated()
			if row.Detail != "" && row.Kind == sidebar.RowKindBot {
				ui.Text(row.Detail).Style(m.metaText(), s.TextColor(m.tok(firstToken(row.DetailToken, "textMuted"))))
			}
		})
		// A folded row speaks for the rows it hides, and leaves out the mark that
		// tells the least, so its title keeps some room.
		if row.Kind == sidebar.RowKindSession && row.Worktree && !row.Dispatched.Folded {
			label := "Working copy"
			if row.WorktreeShared {
				label = "Shared working copy"
			}
			ui.Row().Label(label).Tooltip(m.tDyn(label)).Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
				m.iconView("branch", 13, "textMuted")
			})
		}
		if row.Kind != sidebar.RowKindSession && (row.Running || row.Online) {
			m.statusDot(firstToken(row.DotToken, "statusSuccess"))
		}
		if row.Badge.Visible {
			m.badgeView(row.Badge.Label, false, firstToken(row.Badge.Background, "signalRed"), firstToken(row.Badge.Foreground, "textPrimary"))
		}
	})
	return el
}

// usageSection draws one drawer section.
func (m *Model) usageSection(section usage.SectionView) {
	ui.Column().Style(s.Padding(2, 0, 8, 0)).Children(func() {
		ui.Text(m.tDyn(section.Title)).Style(m.sectionLabel(), s.Padding(4, sidebarInset), s.TextColor(m.tok("textMuted")))
		for _, row := range section.Rows {
			m.usageRow(row)
		}
	})
}

// usageRow draws one drawer row: an action, or a meter with its markers.
func (m *Model) usageRow(row usage.Row) {
	id := row.ID
	el := asButton(ui.Column()).Disabled(row.Disabled).DimDisabled(false).Label(row.Title).Style(
		s.Padding(8, sidebarInset), s.Gap(4), s.Cursor(s.CursorPointer),
		s.Opacity(func() float32 {
			if row.Disabled {
				return 0.5
			}
			return 1
		}()),
		s.Background(func() s.Color {
			if row.Active {
				pal := m.pal.Get()
				return pal.Honey.Alpha(0.06).Over(pal.Active)
			}
			return s.Transparent
		}),
	).OnClick(func() {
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
	m.hoverFill(el, 0)
	el.Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			m.iconView(row.Icon, 14, firstToken(row.Foreground, "textSecondary"))
			ui.Text(m.tDyn(row.Title)).Label("Title of "+row.Title).Style(
				m.uiText(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(m.tok(firstToken(row.Foreground, "textPrimary"))),
			).TooltipTruncated()
			if row.Detail != "" {
				ui.Text(m.tDyn(row.Detail)).Style(
					m.metaText(), s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(45)), s.SingleLine(true),
					s.TextColor(m.tok(firstToken(row.DetailToken, "textMuted"))),
				).TooltipTruncated()
			}
		})
		if row.Meter != nil {
			meter := *row.Meter
			m.meterTrack(func() usage.Meter { return meter }, 0)
		}
	})
}

// meterMetrics returns a usage meter's track height and corner radius: the
// sidebar handle carries a compact 10px bar and the usage drawer a full-width
// 14px one, both thick enough to read as one family with the Usage page bars.
func meterMetrics(width float32) (height, radius float32) {
	if width > 0 {
		return 10, 5
	}
	return 14, 6
}

// meterTrack paints a usage meter: the track, the fill and its markers. Both
// sizes carry the Usage page's diagonal hatching and a 1px hairline frame, so
// every meter in the window reads as one instrument.
func (m *Model) meterTrack(read func() usage.Meter, width float32) {
	height, radius := meterMetrics(width)
	var track ui.Element
	el := ui.Box().Ref(&track).Style(s.Height(height), s.NoShrink(true), s.Radius(radius))
	if width > 0 {
		el.Style(s.Width(width))
	} else {
		el.Style(s.Width(s.Fill))
	}
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		meter := read()
		pal := m.pal.Peek()
		p.Fill(r, pal.Token(firstToken(meter.TrackToken, "trackBg")), radius)
		hatchCol := pal.Hairline.Alpha(0.5)
		if !pal.Dark {
			hatchCol = pal.Border.Alpha(0.3)
		}
		pct := float32(meter.Percent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		p.Clip(r, radius, func() {
			const step = float32(7)
			for x := r.X - r.H; x < r.X+r.W+r.H; x += step {
				p.Line(x, r.Y+r.H, x+r.H, r.Y, 0.9, hatchCol)
			}
			if pct > 0 {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * pct / 100, H: r.H}, pal.Token(firstToken(meter.FillToken, "accentHoney")), radius)
			}
		})
		p.Border(r, pal.Hairline, 1, radius)
		guard := pal.Canvas.Alpha(0.58)
		if !pal.Dark {
			guard = pal.Canvas.Alpha(0.72)
		}
		for _, marker := range meter.Markers {
			x := r.X + r.W*float32(marker.Percent)/100
			p.Fill(ui.Rect{X: x - 2, Y: r.Y + 1, W: 4, H: r.H - 2}, guard, 2)
			p.Fill(ui.Rect{X: x - 1, Y: r.Y + 1.5, W: 2, H: r.H - 3}, pal.Token(firstToken(marker.Token, "textMuted")), 1)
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
