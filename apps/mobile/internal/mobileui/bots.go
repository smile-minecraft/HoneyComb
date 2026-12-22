package mobileui

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
)

// botsView lists the domain and custom bots with their unread counters. A tap
// opens the conversation through BotsState.Select. The agent generated decision
// cards that wait for a human are aggregated above the list, so a bot that asks
// for a decision reaches the operator from the bot screen too.
func (m *Model) botsView() {
	ui.Dynamic(func() {
		m.rev.Get()
		bots := m.ctl.Bots()
		rows := bots.Rows()
		decisions := m.ctl.DecisionCards(genui.MaxDecisionCards)
		if label := bots.BadgeLabel(); label != "" {
			ui.Text("Unread "+label).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		m.decisionCards(decisions)
		if len(rows) == 0 && len(decisions) == 0 {
			m.emptyState("No bots yet", "Add a bot adapter on the computer running honeycombd, such as the Discord adapter, and the bots it serves will appear here.")
			return
		}
		for _, row := range rows {
			m.botRow(row)
		}
	})
}

// botRow draws one bot conversation target.
func (m *Model) botRow(row app.BotRow) {
	id := row.Bot.ID
	el := ui.Row().Label("Bot "+row.Bot.Name).Style(
		s.Width(s.Fill), s.Padding(12), s.Gap(12), s.Align(s.Center), s.Radius(10),
		s.Background(func() s.Color {
			if row.Selected {
				return m.pal.Get().Color(app.TokenBgActive)
			}
			return m.pal.Get().Color(app.TokenBgSurface)
		}),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		if err := m.ctl.Bots().Select(id); err == nil {
			m.bump()
		}
	})
	el.Checked(row.Selected)
	el.Children(func() {
		ui.Box().Style(s.Width(36), s.Height(36), s.Radius(10), s.NoShrink(true), s.Background(m.tok(row.Accent)))
		ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
			ui.Text(row.Bot.Name).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1))
			detail := string(row.Bot.Status)
			if row.Bot.Role != "" {
				detail = row.Bot.Role + " / " + detail
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(m.tok(row.StatusToken)))
				ui.Text(detail).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
		})
		if row.Unread > 0 {
			label := strconv.FormatInt(row.Unread, 10)
			if row.Unread > app.BadgeLabelCap {
				label = "99+"
			}
			ui.Text(label).Style(
				s.FontSize(11), s.FontWeight(s.Bold), s.Padding(1, 7), s.Radius(9),
				s.Background(m.tok(row.UnreadToken)), s.TextColor(m.tok(app.TokenTextPrimary)),
			)
		}
	})
}
