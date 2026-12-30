package mobileui

import (
	"context"
	"embed"
	"strconv"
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
			dot := max(float32(8), min(float32(12), size*0.3))
			ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Right(0), s.Width(dot), s.Height(dot), s.Radius(dot/2), s.Background(m.tok(status)), s.BorderWidth(2), s.BorderColor(m.tok(app.TokenBgCanvas)))
		}
	})
}

// A directory bot and a conversation have separate identities. Open only
// sessions returned by the broker, never infer a recipient from a bot name.
func (m *Model) phoneInbox() {
	ui.DynamicOn(func() string {
		m.rev.Get()
		id := m.inboxSession.Get()
		// A bot the person created on this computer runs a session of its own,
		// which the Agent tab never lists, so the Bots tab keeps it.
		if id == "" || (id != m.ctl.Agent().SelectedSessionID() && !m.botConversation(id)) {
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
			// The conversation of a bot is the same on both form factors: the
			// phone opens the stage the tablet shows, with its own transcript,
			// questions, stop control and input line, instead of the project
			// chat the Agent tab holds.
			if m.botConversation(id) {
				ui.Dynamic(func() {
					m.rev.Get()
					for _, row := range m.ctl.Bots().Rows() {
						if sessionID, ok := m.botSession(row.Bot); ok && sessionID == id {
							m.botChatStage(row.Bot, row)
							return
						}
					}
				})
				return
			}
			ui.ScrollView().FollowEnd().Label("Chat transcript").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					m.rev.Get()
					agent := m.ctl.Agent()
					if session, ok := agent.SelectedSession(); ok && session.ID == id {
						m.sessionDetail(session, agent)
					}
				})
			})
			m.permissionDock(false)
			if m.opts.SendMessage != nil {
				m.composerBar()
			}
			return
		}
		ui.ScrollView().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() { m.rev.Get(); m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards)) })
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16, 4, 16)).Children(func() {
				ui.Row().Style(
					s.Grow(1), s.MinWidth(0), s.Height(44), s.Padding(0, 12), s.Gap(8),
					s.Radius(mobileCornerCard), s.Align(s.Center),
					s.Background(m.tok(app.TokenBgSurface)), s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
				).Children(func() {
					m.jellyIconView("search", 16)
					ui.TextInput(m.inboxQuery).Capitalize(ui.CapitalizeNone).Autocorrect(false).Label("Search chats").Placeholder("Search bots and chats").Style(
						s.Grow(1), s.MinWidth(0), s.Height(40), s.FontSize(14),
						s.BorderWidth(0), s.Background(s.Transparent),
					)
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0)).Children(func() {
				ui.Dynamic(m.inboxRows)
			})
		})
	})
}

func (m *Model) inboxRows() {
	m.rev.Get()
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
	if total > 0 {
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
			ui.Row().Role(ui.RoleButton).Label("Toggle "+title).Expanded(!closed).Style(s.Width(s.Fill), s.Height(44), s.Padding(0, 16), s.Gap(7), s.Align(s.Center)).OnClick(func() { m.inboxClosed[i] = !m.inboxClosed[i]; m.bump() }).Children(func() {
				ui.Text(title).Style(s.FontWeight(s.Semibold), s.FontSize(14))
				ui.Text("· "+strconv.Itoa(count)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				ui.Box().Style(s.Grow(1))
				icon := "chevron-down"
				if closed {
					icon = "chevron-right"
				}
				ui.Box().Label("Section chevron").Style(
					s.Width(28), s.Height(28), s.Radius(14), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(m.tok(app.TokenBgSurface)),
					s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
				).Children(func() {
					m.jellyIconView(icon, 14)
				})
			})
			if closed {
				continue
			}
			if i == 0 {
				for _, row := range directory {
					m.botRow(row)
				}
			}
			for _, e := range group {
				m.inboxChat(e.session, e.state, e.known)
			}
		}
		return
	}
	if query == "" {
		label := ""
		var action func()
		if !m.link.Get().Online && m.opts.Connect != nil {
			label, action = "Pair", m.OpenPairing
		}
		m.emptyJellyState("bot", botsEmptyTitle, m.botsEmptyDetail(), label, action)
	} else {
		m.sectionLabel("No matching chats")
	}
}

func (m *Model) inboxChat(session client.Session, state client.SessionState, known bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, known)
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 6, 16)).Children(func() {
		ui.Row().Role(ui.RoleButton).Label("Open chat "+title).Disabled(m.opts.SelectSession == nil).Style(
			s.Width(s.Fill), s.MinHeight(64), s.Padding(10, 12), s.Gap(10), s.Align(s.Center),
			s.Radius(mobileCornerCard),
			s.Background(m.tok(app.TokenBgSurface)),
			s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
			mobileJellyRowMotion(),
		).OnClick(func() {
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
			} else if tabAt(m.tab.Peek()) == app.TabBots && (m.ctl.Agent().SelectedSessionID() == id || m.botConversation(id)) {
				m.inboxSession.Set(id)
			}
			m.bump()
		})
	})
}
