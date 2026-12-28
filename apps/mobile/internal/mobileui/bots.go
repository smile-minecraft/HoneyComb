package mobileui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
)

// Copy of the empty bot list. A broker that is not connected cannot report any
// bot, which the operator fixes differently from a connected broker that runs
// no adapter, so the two states never share one line.
const (
	botsEmptyTitle         = "No bots yet"
	botsEmptyStageTitle    = "No bots to inspect"
	botsEmptyOffline       = "Offline: connect to the computer running honeycombd to see the bots it serves."
	botsEmptyNoAdapter     = "Add a bot adapter on the computer running honeycombd, such as the Discord adapter, and the bots it serves will appear here."
	botsEmptySidebar       = "Add a bot adapter on the computer running honeycombd."
	botsEmptySidebarOff    = "Offline: not connected to honeycombd."
	botsSelectTitle        = "Select a bot"
	botsSelectHint         = "Choose a bot from the sidebar to inspect its status or handle pending decisions."
	botsSelectedHeading    = "Selected bot"
	botsHeaderLabel        = "Bots header"
	botsSelectedDetailName = "Selected bot detail"
)

// botsView lists the domain and custom bots with their unread counters in a
// de-containerized edge-to-edge phone layout. The global decision cards keep
// their own section above the list, the list header carries the total unread
// counter in the same row as its title, and the selected bot shows its details
// under the list, as the tablet stage does.
func (m *Model) botsView() {
	ui.Dynamic(func() {
		m.rev.Get()
		bots := m.ctl.Bots()
		rows := bots.Rows()
		m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
		if len(rows) == 0 {
			m.emptyState(botsEmptyTitle, m.botsEmptyDetail())
			return
		}
		m.botsHeader(bots.BadgeLabel())
		m.hairline()
		for _, row := range rows {
			m.botRow(row)
		}
		if selected, ok := bots.Selected(); ok {
			m.selectedBot(selected)
		}
	})
}

// botsTabletView mirrors the desktop studio split: a BgSidebar bot list on the
// left and pending decisions + selected bot summary on the BgCanvas stage,
// under the same stage header every tablet workspace wears.
func (m *Model) botsTabletView() {
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		m.tabletSidebar(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				bots := m.ctl.Bots()
				rows := bots.Rows()
				m.botsHeader(bots.BadgeLabel())
				m.hairline()
				if len(rows) == 0 {
					m.emptyState(botsEmptyTitle, m.botsEmptySidebarDetail())
					return
				}
				for _, row := range rows {
					m.botRow(row)
				}
			})
		})
		ui.Column().Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(m.tok(app.TokenBgCanvas)),
		).Children(func() {
			ui.Dynamic(func() {
				m.rev.Get()
				rows := m.ctl.Bots().Rows()
				m.stageHeader(app.TabBots, "Bots", func() {
					ui.Text(countLabel(len(rows), "bot", "bots")).Style(
						s.FontSize(12), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
						s.TextColor(m.tok(app.TokenTextMuted)),
					)
				}, nil)
			})
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16, 24, 16)).Children(func() {
					ui.Dynamic(func() {
						m.rev.Get()
						bots := m.ctl.Bots()
						rows := bots.Rows()
						decisions := m.ctl.DecisionCards(genui.MaxDecisionCards)
						m.decisionCards(decisions)
						// The global decision cards and the selection area below
						// them are separate sections, never one continuous list.
						m.stageGap(len(decisions) > 0)
						if len(rows) == 0 {
							// An empty list has nothing to select, so the stage
							// explains the empty list instead of asking for a
							// selection that cannot be made.
							m.emptyState(botsEmptyStageTitle, m.botsEmptyDetail())
							return
						}
						selected, ok := bots.Selected()
						if !ok {
							m.emptyState(botsSelectTitle, botsSelectHint)
							return
						}
						m.selectedBot(selected)
					})
				})
			})
		})
	})
}

// botsHeader draws the single header row of a bot list: the section title on
// the left and the total unread counter on the right. Phone and tablet share
// it, so the title and the counter never take two separate rows.
func (m *Model) botsHeader(label string) {
	ui.Row().Label(botsHeaderLabel).Style(
		s.Width(s.Fill), s.Padding(12, 16, 4, 16), s.Gap(8), s.Align(s.Center),
	).Children(func() {
		ui.Text("Directory").Style(
			s.FontSize(12), s.FontWeight(s.Semibold), s.LetterSpacing(0.4),
			s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)),
		)
		if label != "" {
			ui.Text("Unread "+label).Style(
				s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(m.tok(app.TokenTextMuted)),
			)
		}
	})
}

// botsEmptyDetail explains an empty bot list, telling a broker that is not
// connected apart from one that serves no bot.
func (m *Model) botsEmptyDetail() string {
	if !m.link.Get().Online {
		return botsEmptyOffline
	}
	return botsEmptyNoAdapter
}

// botsEmptySidebarDetail is the sidebar sized form of botsEmptyDetail.
func (m *Model) botsEmptySidebarDetail() string {
	if !m.link.Get().Online {
		return botsEmptySidebarOff
	}
	return botsEmptySidebar
}

// stageGap keeps the global decision cards apart from the selection area under
// them with one 8 DIP band, so a tap target of a decision is never adjacent to
// the selection section.
func (m *Model) stageGap(decisions bool) {
	if !decisions {
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(8))
}

// selectedBot shows the facts the broker reported about the selected bot: its
// name, role and availability. The phone list and the tablet stage render the
// same section and neither invents a source the broker did not send.
func (m *Model) selectedBot(bot app.BotSummary) {
	m.sectionLabel(botsSelectedHeading)
	m.hairline()
	ui.Column().Label(botsSelectedDetailName).Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(6)).Children(func() {
		ui.Text(bot.Name).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.MaxLines(2))
		ui.Text(botDetail(bot)).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
	})
	m.hairline()
}

// botDetail is the quiet second line of a bot: its role and availability, as
// the broker reported them.
func botDetail(bot app.BotSummary) string {
	detail := string(bot.Status)
	if bot.Role != "" {
		detail = bot.Role + " / " + detail
	}
	return detail
}

// botRow draws one edge-to-edge bot row separated by a 1px hairline, aligned
// with the desktop sidebar styling and cooled unread badges. The name column
// takes the space that is left, so a long name never overlaps the selected
// state or the unread badge.
func (m *Model) botRow(row app.BotRow) {
	id := row.Bot.ID
	el := ui.Row().Role(ui.RoleButton).Label("Bot "+row.Bot.Name).Style(
		s.Width(s.Fill), s.MinHeight(56), s.Padding(10, 16), s.Gap(12), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Background(func() s.Color {
			if row.Selected {
				return m.selectionFill()
			}
			return s.Transparent
		}),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		if err := m.ctl.Bots().Select(id); err == nil {
			m.bump()
		}
	})
	el.Checked(row.Selected)
	el.Children(func() {
		m.genuiGlyph(20, row.Accent, botIcon)
		ui.Column().Label("Bot detail "+row.Bot.Name).Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(3)).Children(func() {
			ui.Text(row.Bot.Name).Style(s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true))
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(m.tok(row.StatusToken)))
				ui.Text(botDetail(row.Bot)).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
		})
		if row.Selected {
			m.toneChip("Selected", app.TokenAccentHoney)
		}
		if label := badgeLabel(row.Unread); label != "" {
			m.cooledBadge(label, app.TokenBgCanvas)
		}
	})
}
