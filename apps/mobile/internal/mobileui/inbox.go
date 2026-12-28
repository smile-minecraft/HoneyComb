package mobileui

import (
	"context"
	"embed"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

//go:embed assets/portraits/*.svg
var companionArt embed.FS

var companionPortraits = sync.OnceValue(func() map[string]*ui.SVG {
	out := make(map[string]*ui.SVG)
	files, _ := companionArt.ReadDir("assets/portraits")
	for _, file := range files {
		data, err := companionArt.ReadFile("assets/portraits/" + file.Name())
		if err == nil {
			out[strings.TrimSuffix(file.Name(), ".svg")], _ = ui.ParseSVG(data)
		}
	}
	return out
})

func sessionPortrait(session client.Session, author string) string {
	return mascotKind(app.BeeCard{Model: session.Options["model"], Name: author, Role: session.Agent})
}

func (m *Model) portrait(size float32, status app.Token, kind string) {
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		if svg := companionPortraits()[kind]; svg != nil {
			ui.Image(svg).Style(s.Width(size), s.Height(size))
		} else {
			m.genuiGlyph(size, app.TokenTextSecondary, botIcon)
		}
		if status != "" {
			ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Right(0), s.Width(12), s.Height(12), s.Radius(6), s.Background(m.tok(status)), s.BorderWidth(2), s.BorderColor(m.tok(app.TokenBgCanvas)))
		}
	})
}

// A directory bot and a conversation have separate identities. Open only
// sessions returned by the broker, never infer a recipient from a bot name.
func (m *Model) phoneInbox() {
	ui.DynamicOn(func() string {
		m.rev.Get()
		id := m.inboxSession.Get()
		if id != m.ctl.Agent().SelectedSessionID() {
			return ""
		}
		return id
	}, func(id string) {
		if id != "" {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 12)).Children(func() {
				ui.Row().Role(ui.RoleButton).Label("Back to inbox").Style(touchTarget(), s.Padding(0, 12), s.Radius(mobileCornerPill), s.Align(s.Center), s.Gap(6)).OnClick(func() { m.inboxSession.Set("") }).Children(func() {
					m.jellyIconView("arrow-left", 18)
					ui.Text("Messages").Style(s.FontSize(14), s.FontWeight(s.Medium))
				})
			})
			ui.ScrollView().FollowEnd().Label("Chat transcript").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					m.rev.Get()
					agent := m.ctl.Agent()
					if session, ok := agent.SelectedSession(); ok && session.ID == id {
						m.sessionDetail(session, agent)
					}
				})
			})
			if m.opts.SendMessage != nil {
				m.composerBar()
			}
			return
		}
		ui.ScrollView().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() { m.rev.Get(); m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards)) })
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(10, 16, 2, 16), s.Gap(8)).Children(func() {
				m.jellyIconView("search", 18)
				ui.TextInput(m.inboxQuery).Capitalize(ui.CapitalizeNone).Autocorrect(false).Label("Search chats").Placeholder("Search bots and chats").Style(
					s.Grow(1), s.MinWidth(0), s.Height(44), s.FontSize(14), s.Radius(mobileCornerControl), s.Padding(0, 12),
				)
			})
			ui.Dynamic(func() {
				m.rev.Get()
				bots := m.ctl.Bots()
				if label := bots.BadgeLabel(); label != "" && len(bots.Bots()) > 0 {
					m.botsHeader(label)
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Padding(8, 0, 20, 0)).Children(func() {
				m.inboxRail()
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(0, 8)).Children(func() {
					ui.Dynamic(m.inboxRows)
				})
			})
		})
	})
}

func (m *Model) inboxRail() {
	ui.Column().Label("Conversation filters").Style(s.Width(60), s.NoShrink(true), s.Align(s.Center), s.Gap(8), s.Padding(4, 0), s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline))).Children(func() {
		for _, item := range []struct {
			label string
			icon  func(*ui.Painter, ui.Rect, s.Color)
		}{{"All", agentIcon}, {"Bots", botIcon}, {"Live", usageIcon}} {
			selected := func() bool { return m.inboxFilter.Get() == item.label }
			ui.Column().Role(ui.RoleButton).Checked(selected).Label("Show "+item.label).Style(s.Width(48), s.Height(54), s.Gap(3), s.Radius(mobileCornerCard), s.Align(s.Center), s.Justify(s.Center), mobileJellyDiscMotion(), s.Background(func() s.Color {
				if selected() {
					return m.selectionFill()
				}
				return s.Transparent
			})).OnClick(func() { m.inboxFilter.Set(item.label) }).Children(func() {
				m.iconInk(item.icon, 21, func() s.Color {
					if selected() {
						return m.pal.Get().Color(app.TokenAccentHoney)
					}
					return m.pal.Get().Color(app.TokenTextSecondary)
				})
				ui.Text(item.label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(m.tok(app.TokenTextPrimary)))
			})
		}
	})
}

func (m *Model) inboxRows() {
	m.rev.Get()
	query := strings.ToLower(strings.TrimSpace(m.inboxQuery.Get()))
	filter := m.inboxFilter.Get()
	matches := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	agent := m.ctl.Agent()
	sessions := agent.Sessions()
	rows := m.ctl.Bots().Rows()
	shown := false
	if filter != "Live" {
		for _, row := range rows {
			if !matches(row.Bot.Name + " " + row.Bot.Role) {
				continue
			}
			m.botRow(row)
			shown = true
		}
	}
	// Keep direct conversations together, then sessions that require a reply
	// or are still running. Retain broker order within each group.
	type entry struct {
		session client.Session
		state   client.SessionState
		known   bool
	}
	var groups [3][]entry
	for _, session := range sessions {
		state, known := agent.StateOf(session.ID)
		status := sessionStatus(session, state, known)
		if !matches(sessionTitle(session) + " " + sessionAgentLabel(session, state, known)) {
			continue
		}
		live := status == client.SessionStatusRunning || status == client.SessionStatusAwaitingPermission || status == client.SessionStatusStarting
		bot := session.Tier == string(protocol.TierBot)
		if filter == "Bots" && !bot || filter == "Live" && !live {
			continue
		}
		group := 2
		if bot {
			group = 0
		} else if live {
			group = 1
		}
		groups[group] = append(groups[group], entry{session, state, known})
	}
	for i, group := range groups {
		if len(group) == 0 {
			continue
		}
		m.sidebarSection([]string{"Bot chats", "Live sessions", "Recent chats"}[i])
		for _, e := range group {
			m.inboxChat(e.session, e.state, e.known)
		}
		shown = true
	}
	if !shown {
		if query == "" && filter != "Live" && len(rows) == 0 {
			m.emptyState(botsEmptyTitle, m.botsEmptyDetail())
		} else {
			m.sectionLabel("No matching chats")
		}
	}
}

func (m *Model) inboxChat(session client.Session, state client.SessionState, known bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, known)
	ui.Row().Role(ui.RoleButton).Label("Open chat "+title).Disabled(m.opts.SelectSession == nil).Style(s.Width(s.Fill), s.MinHeight(64), s.Padding(8, 10), s.Gap(10), s.Align(s.Center), s.Radius(mobileCornerCard), mobileJellyRowMotion()).OnClick(func() {
		m.openInboxSession(session.ID)
	}).Children(func() {
		m.portrait(38, sessionStatusToken(status), sessionPortrait(session, ""))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				if when := sessionUpdatedAt(session); !when.IsZero() {
					ui.Text(agentAgo(m.nowTime().Sub(when))).Style(s.FontSize(11), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
				}
			})
			summary := sessionRowDetail(session, state, known)
			if len(state.Permissions) > 0 {
				summary += " · " + state.Permissions[0].Title
			} else if state.Turn != nil && state.Turn.Title != "" {
				summary += " · " + state.Turn.Title
			}
			ui.Text(summary).Style(s.Width(s.Fill), s.FontSize(13), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextSecondary)))
		})
	})
}

func (m *Model) openInboxSession(id string) {
	if m.opts.SelectSession == nil || m.openingChat {
		return
	}
	m.openingChat = true
	m.opts.Async(func() {
		err := m.opts.SelectSession(context.Background(), id)
		m.onUI(func() {
			m.openingChat = false
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentSelectFailedNotice))
			} else if m.ctl.Agent().SelectedSessionID() == id && tabAt(m.tab.Peek()) == app.TabBots {
				m.inboxSession.Set(id)
			}
			m.bump()
		})
	})
}
