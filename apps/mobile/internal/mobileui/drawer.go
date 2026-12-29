package mobileui

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	phoneDrawerWidth     = 312
	phoneSwipeMinDX      = 44
	phoneHiveEdgeSwipeX  = 36
	phoneDrawerBotRowH   = 52
	phoneDrawerSettleRow = 42
)

// OpenDrawer opens the phone slide-out sidebar drawer.
func (m *Model) OpenDrawer() {
	m.drawerOpen.Set(true)
}

// CloseDrawer closes the phone slide-out sidebar drawer.
func (m *Model) CloseDrawer() {
	m.drawerOpen.Set(false)
}

// handlePhoneSwipe opens the slide-out sidebar drawer when the operator swipes
// right on a phone screen. On the 3D Hive canvas only a left-edge swipe opens
// the drawer so tapping or dragging rooms is never interrupted.
func (m *Model) handlePhoneSwipe(ev ui.PointerEvent) {
	if isTabletWidth() || m.drawerOpen.Peek() || m.settingsOpen.Peek() || m.pair.open.Peek() || m.newSession.open.Peek() {
		m.swipeActive = false
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			m.swipeActive = false
			return
		}
		if tabAt(m.tab.Peek()) == app.TabHive && ev.Window.X > phoneHiveEdgeSwipeX {
			m.swipeActive = false
			return
		}
		m.swipeStart = ev.Window
		m.swipeActive = true
	case ui.PointerMove, ui.PointerRelease:
		if !m.swipeActive {
			return
		}
		dx := ev.Window.X - m.swipeStart.X
		dy := float32(math.Abs(float64(ev.Window.Y - m.swipeStart.Y)))
		if dx >= phoneSwipeMinDX && dx > dy*1.5 {
			m.swipeActive = false
			m.drawerOpen.Set(true)
			return
		}
		if ev.Kind == ui.PointerRelease {
			m.swipeActive = false
		}
	case ui.PointerCancel:
		m.swipeActive = false
	}
}

// phoneSidebarDrawer renders the phone slide-out navigation drawer triggered
// by swiping right or tapping the Sidebar button at the left of the tab bar:
// search at top, collapsible Inbox (bots with portraits), Working (active with
// portraits), Settled (compact session list), and a floating footer holding
// the yellow New pill on the left and a Search/Settings capsule on the right.
func (m *Model) phoneSidebarDrawer() {
	safe := ui.Current().SafeArea()
	ui.Show(m.drawerOpen, func() {
		ui.Overlay(func() {
			scrim := ui.Box().Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Color(app.TokenBgRail).Alpha(0.56)
					}
					return pal.Color(app.TokenTextPrimary).Alpha(0.32)
				}),
			).Modal().OverlayShortcut(0, ui.KeyEscape, func() { m.drawerOpen.Set(false) }).OnClick(func() { m.drawerOpen.Set(false) })
			scrim.Children(func() {
				var searchInput ui.Element
				var dragStart ui.Point
				var dragging bool
				ui.Column().Role(ui.RoleDialog).Label("Sidebar drawer").Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0),
					s.Width(phoneDrawerWidth), s.Overflow(s.Clip),
					s.Radius(0, mobileCornerPanel, mobileCornerPanel, 0),
					s.Background(m.tok(app.TokenBgSidebar)),
					s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.mobileSoftBorder()),
					m.panelShadow(),
					s.Dynamic(func() s.Attr {
						area := safe.Get()
						return s.Of(s.Padding(area.Top, 0, area.Bottom, 0))
					}),
				).OnClick(func() {}).OnPointer(func(ev ui.PointerEvent) {
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button == 0 {
							dragStart = ev.Window
							dragging = true
						}
					case ui.PointerMove, ui.PointerRelease:
						if !dragging {
							return
						}
						dx := ev.Window.X - dragStart.X
						dy := float32(math.Abs(float64(ev.Window.Y - dragStart.Y)))
						if dx <= -phoneSwipeMinDX && -dx > dy*1.5 {
							dragging = false
							m.drawerOpen.Set(false)
							return
						}
						if ev.Kind == ui.PointerRelease {
							dragging = false
						}
					case ui.PointerCancel:
						dragging = false
					}
				}).Children(func() {
					// Top search bar inside drawer.
					ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(12, 14, 6, 14)).Children(func() {
						ui.Row().Style(
							s.Grow(1), s.MinWidth(0), s.Height(42), s.Padding(0, 12), s.Gap(8),
							s.Radius(mobileCornerCard), s.Align(s.Center),
							s.Background(m.tok(app.TokenBgSurface)),
							s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
						).Children(func() {
							m.jellyIconView("search", 16)
							ui.TextInput(m.inboxQuery).
								Capitalize(ui.CapitalizeNone).Autocorrect(false).
								Label("Search chats").Placeholder("Search bots and chats").
								Style(s.Grow(1), s.MinWidth(0), s.Height(38), s.FontSize(14), s.BorderWidth(0), s.Background(s.Transparent)).
								Ref(&searchInput)
						})
					})

					m.drawerWorkspace()

					// Scrollable Inbox / Working / Settled groups.
					ui.ScrollView().Label("Drawer list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 16, 0)).Children(func() {
							ui.Dynamic(func() {
								m.rev.Get()
								m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
								m.drawerRows()
							})
						})
					})

					// Floating bottom bar: yellow New pill on left, [Search | Settings] capsule on right.
					ui.Row().Label("Drawer footer").Style(
						s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 14, 14, 14), s.Gap(10), s.Align(s.Center),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
						s.Background(m.tok(app.TokenBgSidebar)),
					).Children(func() {
						if m.opts.CreateSession != nil {
							ui.Row().Role(ui.RoleButton).Label(AgentNewSessionActionLabel).Style(
								s.MinHeight(44), s.Padding(0, 18), s.Gap(8), s.Radius(mobileCornerPill), s.NoShrink(true),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyTap(),
								s.Background(m.tok(app.TokenAccentHoney)),
								m.mobileCardShadow(),
							).OnClick(func() {
								m.drawerOpen.Set(false)
								m.openNewSession()
							}).Children(func() {
								m.inkIcon(16, m.onFill(app.TokenAccentHoney), composeGlyph)
								ui.Text(AgentNewSessionLabel).Style(
									s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true),
									s.TextColor(m.onFill(app.TokenAccentHoney)),
								)
							})
						}
						ui.Spacer()
						ui.Row().Style(
							s.Height(44), s.Padding(0, 6), s.Gap(2), s.Radius(mobileCornerPill), s.NoShrink(true),
							s.Align(s.Center), s.Background(m.tok(app.TokenBgSurface)),
							s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
							m.mobileCardShadow(),
						).Children(func() {
							ui.Row().Role(ui.RoleButton).Label("Focus sidebar search").Style(
								s.Width(38), s.Height(38), s.Radius(19), s.NoShrink(true),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyPress(),
							).OnClick(func() {
								searchInput.Focus()
							}).Children(func() {
								m.jellyIconView("search", 18)
							})
							ui.Row().Role(ui.RoleButton).Label("Settings").Style(
								s.Width(38), s.Height(38), s.Radius(19), s.NoShrink(true),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyPress(),
							).OnClick(func() {
								m.drawerOpen.Set(false)
								m.OpenSettings()
							}).Children(func() {
								m.jellyIconView("settings", 18)
							})
						})
					})
				})
			})
		})
	})
}

// drawerRows builds the collapsible Inbox (bots), Working (active) and Settled
// (compact sessions) groups inside the phone slide-out sidebar drawer.
func (m *Model) drawerRows() {
	query := strings.ToLower(strings.TrimSpace(m.inboxQuery.Get()))
	matches := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	agent := m.ctl.Agent()
	sessions := agent.Sessions()
	rows := m.ctl.Bots().Rows()
	var directory []app.BotRow
	botIDs := make(map[string]bool, len(rows))
	for _, row := range rows {
		botIDs[row.Bot.ID] = true
		if matches(row.Bot.Name + " " + row.Bot.Role) {
			directory = append(directory, row)
		}
	}
	type entry struct {
		session client.Session
		state   client.SessionState
		known   bool
	}
	var groups [3][]entry
	for _, session := range sessions {
		if botIDs[session.ID] {
			continue
		}
		state, known := agent.StateOf(session.ID)
		status := sessionStatus(session, state, known)
		if !matches(sessionTitle(session) + " " + sessionAgentLabel(session, state, known)) {
			continue
		}
		group := 2
		switch status {
		case client.SessionStatusAwaitingPermission:
			group = 0
		case client.SessionStatusRunning, client.SessionStatusStarting:
			group = 1
		default:
			if session.Tier == string(protocol.TierBot) {
				group = 0
			}
		}
		groups[group] = append(groups[group], entry{session, state, known})
	}
	total := len(directory)
	for _, g := range groups {
		total += len(g)
	}
	if total == 0 {
		if query == "" {
			label := ""
			var action func()
			if !m.link.Get().Online && m.opts.Connect != nil {
				label, action = "Pair", func() {
					m.drawerOpen.Set(false)
					m.OpenPairing()
				}
			}
			m.emptyJellyState("bot", botsEmptyTitle, m.botsEmptyDetail(), label, action)
		} else {
			m.sectionLabel("No matching chats")
		}
		return
	}
	for i, group := range groups {
		count := len(group)
		if i == 0 {
			count += len(directory)
		}
		if query != "" && count == 0 {
			continue
		}
		title := []string{"Inbox", "Working", "Settled"}[i]
		closed := m.inboxClosed[i]
		idx := i
		ui.Row().Role(ui.RoleButton).Label("Toggle "+title).Expanded(!closed).Style(
			s.Width(s.Fill), s.Height(40), s.Padding(0, 14), s.Gap(6), s.Align(s.Center), s.Cursor(s.CursorPointer),
		).OnClick(func() { m.inboxClosed[idx] = !m.inboxClosed[idx]; m.bump() }).Children(func() {
			ui.Text(title).Style(s.FontWeight(s.Semibold), s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
			ui.Text("· "+strconv.Itoa(count)).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(m.tok(app.TokenTextMuted)))
			ui.Box().Style(s.Grow(1))
			icon := "chevron-down"
			if closed {
				icon = "chevron-right"
			}
			ui.Box().Label("Section chevron").Style(
				s.Width(26), s.Height(26), s.Radius(13), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(m.tok(app.TokenBgSurface)),
				s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
			).Children(func() {
				m.jellyIconView(icon, 13)
			})
		})
		if closed {
			continue
		}
		if i == 0 {
			for _, row := range directory {
				m.drawerBotRow(row)
			}
		}
		for _, e := range group {
			if i == 2 {
				m.drawerSettledSessionRow(e.session)
			} else {
				m.drawerActiveSessionRow(e.session, e.state, e.known)
			}
		}
	}
}

// drawerBotRow draws one prominent bot row with circular portrait inside the
// phone slide-out drawer. Tapping opens that bot's conversation and closes the
// drawer.
func (m *Model) drawerBotRow(row app.BotRow) {
	id := row.Bot.ID
	selected := row.Selected && tabAt(m.tab.Get()) == app.TabBots
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() {
		el := ui.Row().Role(ui.RoleButton).Label("Bot "+row.Bot.Name).Style(
			s.Width(s.Fill), s.MinHeight(phoneDrawerBotRowH), s.Padding(7, 10), s.Gap(10),
			s.Radius(mobileCornerCard), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
			s.Background(func() s.Color {
				if selected {
					return m.selectionFill()
				}
				return s.Transparent
			}),
		).OnClick(func() {
			if err := m.ctl.Bots().Select(id); err == nil {
				m.selectDestination(tabIndex(app.TabBots))
				m.drawerOpen.Set(false)
				if _, hasSession := m.botSession(row.Bot); hasSession {
					m.openInboxSession(id)
				}
				m.bump()
			}
		})
		el.Checked(selected)
		el.Children(func() {
			m.portrait(36, row.StatusToken, mascotKind(app.BeeCard{Name: row.Bot.Name, Role: row.Bot.Role}))
			ui.Column().Label("Bot detail "+row.Bot.Name).Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text(row.Bot.Name).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true))
				ui.Text(botDetail(row.Bot)).Style(s.FontSize(11), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			if label := badgeLabel(row.Unread); label != "" {
				m.cooledBadge(label, app.TokenBgSidebar)
			}
		})
	})
}

// drawerActiveSessionRow draws an inbox/working session with its circular
// portrait inside the phone slide-out drawer.
func (m *Model) drawerActiveSessionRow(session client.Session, state client.SessionState, known bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, known)
	selected := session.ID == m.ctl.Agent().SelectedSessionID() && tabAt(m.tab.Get()) == app.TabAgent
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 10)).Children(func() {
		el := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
			s.Width(s.Fill), s.MinHeight(phoneDrawerBotRowH), s.Padding(7, 10), s.Gap(10),
			s.Radius(mobileCornerCard), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
			s.Background(func() s.Color {
				if selected {
					return m.selectionFill()
				}
				return s.Transparent
			}),
		).OnClick(func() {
			m.selectDestination(tabIndex(app.TabAgent))
			m.drawerOpen.Set(false)
			m.selectSession(session.ID)
		})
		el.Checked(selected)
		el.Children(func() {
			m.portrait(36, sessionStatusToken(status), sessionPortrait(session, ""))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true))
				ui.Text(sessionRowDetail(session, state, known)).Style(s.FontSize(11), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			if known && len(state.Permissions) > 0 {
				if label := badgeLabel(int64(len(state.Permissions))); label != "" {
					m.cooledBadge(label, app.TokenBgSidebar)
				}
			}
		})
	})
}

// drawerSettledSessionRow draws a settled session as a clean compact text item
// in the phone slide-out drawer, keeping past threads scannable.
func (m *Model) drawerSettledSessionRow(session client.Session) {
	title := sessionTitle(session)
	selected := session.ID == m.ctl.Agent().SelectedSessionID() && tabAt(m.tab.Get()) == app.TabAgent
	ui.Row().Style(s.Width(s.Fill), s.Padding(1, 10)).Children(func() {
		el := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
			s.Width(s.Fill), s.MinHeight(phoneDrawerSettleRow), s.Padding(8, 12), s.Gap(8),
			s.Radius(mobileCornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
			s.Background(func() s.Color {
				if selected {
					return m.selectionFill()
				}
				return s.Transparent
			}),
		).OnClick(func() {
			m.selectDestination(tabIndex(app.TabAgent))
			m.drawerOpen.Set(false)
			m.selectSession(session.ID)
		})
		el.Checked(selected)
		el.Children(func() {
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			if when := sessionUpdatedAt(session); !when.IsZero() {
				ui.Text(agentAgo(m.nowTime().Sub(when))).Style(s.FontSize(11), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
			}
		})
	})
}
