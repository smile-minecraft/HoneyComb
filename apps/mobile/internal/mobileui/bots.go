package mobileui

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Copy of the empty bot list. A broker that is not connected cannot report any
// bot, which the operator fixes differently from a connected broker that runs
// no bot, so the two states never share one line. Both lines name the next
// step in words the operator can act on, never the daemon or the adapter that
// sits behind it.
const (
	botsEmptyTitle      = "No bots yet"
	botsEmptyStageTitle = "No bots to inspect"
	botsEmptyOffline    = "Reconnect to your computer to see your bots."
	botsEmptyNoAdapter  = "Create a bot in HoneyComb Studio on your computer to chat with it here."
	botsEmptySidebar    = "Create a bot in HoneyComb Studio."
	botsEmptySidebarOff = "Reconnect to your computer."
	botsSelectTitle     = "Select a bot"
	botsSelectHint      = "Choose a bot from the sidebar to open its conversation."
	botsHeaderLabel     = "Bots header"
	// botsHeaderPadTop keeps the unread counter clear of the decision cards
	// above it, and botsHeaderPadBottom is the sliver between the counter and
	// the hairline that opens the list.
	botsHeaderPadTop    = 10
	botsHeaderPadBottom = 2
	// botsStopLabel is the text of the control that interrupts the turn a bot
	// is inside, and botsStopAction the label a screen reader reads.
	botsStopLabel  = "Stop"
	botsStopAction = "Stop the reply of"
	// botsApproveLabel and botsRejectLabel are the two decisions a paired
	// device may take on an escalation a bot raised.
	botsApproveLabel = "Approve"
	botsRejectLabel  = "Reject"
	// botsEscalationTitle names an escalation a bot raised without a title of
	// its own.
	botsEscalationTitle = "Approval request"
)

// botsTabletStage is the desktop Studio bots stage: the 48 DIP stage header
// with the bot tally, then the conversation of the selected bot with its
// composer. Bots are persistent agents, so the stage reads as a chat: the bot
// header, the transcript and the input line. The bot list itself lives in the
// resident Studio sidebar, shared with every other destination.
func (m *Model) botsTabletStage() {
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
		ui.Dynamic(func() {
			m.rev.Get()
			bots := m.ctl.Bots()
			rows := bots.Rows()
			if len(rows) == 0 {
				// An empty list has nothing to select, so the stage explains
				// the empty list instead of asking for a selection that cannot
				// be made, while keeping global decision cards reachable.
				m.botTabletEmptyWrap(botsEmptyStageTitle, m.botsEmptyDetail())
				return
			}
			selected, ok := bots.Selected()
			if !ok {
				m.botTabletEmptyWrap(botsSelectTitle, botsSelectHint)
				return
			}
			row := app.BotRow{Bot: selected}
			for _, candidate := range rows {
				if candidate.Bot.ID == selected.ID {
					row = candidate
					break
				}
			}
			m.botChatStage(selected, row)
		})
	})
}

// botTabletEmptyWrap renders global decision cards (if any) above an empty
// stage placeholder so pending approvals stay reachable even when no bot is
// listed or selected.
func (m *Model) botTabletEmptyWrap(title, detail string) {
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 24, 0), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure), s.Padding(0, 16)).Children(func() {
				decisions := m.ctl.DecisionCards(genui.MaxDecisionCards)
				m.decisionCards(decisions)
				m.stageGap(len(decisions) > 0)
				if title == botsEmptyStageTitle && m.opts.Connect != nil && !m.link.Get().Online {
					ui.Button("Pair computer").Style(s.MinHeight(48), s.FontSize(17)).OnClick(m.OpenPairing)
				} else {
					m.emptyState(title, detail)
				}
			})
		})
	})
}

// botChatStage is the conversation of one bot: its portrait, name and
// availability over the transcript, then the input line at the bottom. A bot
// the person created on this computer runs a session of its own, which the
// Bots tab holds: the replies stream into this stage, the questions its agent
// waits on are answered here, and the turn it is inside is stopped here. A bot
// without a session shows a quiet empty state instead of a fake thread.
func (m *Model) botChatStage(bot app.BotSummary, row app.BotRow) {
	ui.Column().Label("Bot chat "+bot.Name).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 16), s.Gap(10), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			m.portrait(36, row.StatusToken, mascotKind(app.BeeCard{Name: bot.Name, Role: bot.Role}))
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(bot.Name).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true))
				ui.Text(botDetail(bot)).Style(s.FontSize(12), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			ui.Dynamic(func() {
				m.rev.Get()
				sessionID, ok := m.botSession(bot)
				if !ok {
					return
				}
				m.botStopButton(bot, sessionID)
			})
			if label := badgeLabel(row.Unread); label != "" {
				m.cooledBadge(label, app.TokenBgCanvas)
			}
		})
		ui.ScrollView().FollowEnd().Label("Bot transcript").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 16, 0), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure)).Children(func() {
					ui.Dynamic(func() {
						m.rev.Get()
						decisions := m.ctl.DecisionCards(genui.MaxDecisionCards)
						m.decisionCards(decisions)
						m.stageGap(len(decisions) > 0)
						m.botEscalationCards(bot)
						sessionID, hasSession := m.botSession(bot)
						if !hasSession {
							m.botChatEmpty(bot, false)
							return
						}
						for _, question := range m.botQuestions(sessionID) {
							m.questionCard(sessionID, question, false)
						}
						messages := m.botMessages(sessionID)
						if len(messages) == 0 {
							m.botChatEmpty(bot, true)
							return
						}
						for _, message := range messages {
							m.botMessageRow(bot, message)
						}
					})
				})
			})
		})
		m.botComposer(bot)
	})
}

// botSession returns the session a bot conversation runs. A bot the person
// created on this computer runs a session of its own; a bot of an earlier
// release is listed under the session that carries its own id, when the
// computer reports one. A bot that runs no session has no conversation the
// phone can read or write, and the stage never invents one from the bot name.
func (m *Model) botSession(bot app.BotSummary) (string, bool) {
	if bot.HasSession() {
		return strings.TrimSpace(bot.SessionID), true
	}
	for _, session := range m.ctl.Agent().Sessions() {
		if session.ID == bot.ID {
			return session.ID, true
		}
	}
	return "", false
}

// botConversation reports whether the Bots tab holds the conversation of a
// session. A bot the person created on this computer runs a session of its own,
// which no project lists, so the Bots tab keeps its transcript, its questions
// and the turn it is inside; a session of a project belongs to the Agent tab.
func (m *Model) botConversation(sessionID string) bool {
	return m.ctl.Bots().OwnsSession(sessionID)
}

// botMessages returns the transcript of a bot conversation, the lines the phone
// is still sending last.
func (m *Model) botMessages(sessionID string) []client.SessionMessage {
	if m.botConversation(sessionID) {
		return m.ctl.Bots().Messages(sessionID)
	}
	return m.ctl.Agent().MessagesOf(sessionID)
}

// botQuestions returns the questions the agent of a bot waits on right now.
func (m *Model) botQuestions(sessionID string) []client.SessionPermission {
	if m.botConversation(sessionID) {
		return m.ctl.Bots().Questions(sessionID)
	}
	state, ok := m.ctl.Agent().StateOf(sessionID)
	if !ok {
		return nil
	}
	return state.Permissions
}

// botSending reports whether the phone is still sending a message to the bot,
// which is what keeps the composer from sending a second one.
func (m *Model) botSending(sessionID string) bool {
	if m.botConversation(sessionID) {
		return m.ctl.Bots().Sending(sessionID)
	}
	return m.ctl.Agent().Sending(sessionID)
}

// botBusy reports whether the bot is inside a turn right now, which is what the
// stop control offers to interrupt.
func (m *Model) botBusy(sessionID string) bool {
	if m.botConversation(sessionID) {
		state, ok := m.ctl.Bots().StateOf(sessionID)
		return ok && state.Busy()
	}
	state, ok := m.ctl.Agent().StateOf(sessionID)
	return ok && state.Busy()
}

// botStopButton interrupts the turn the bot is inside right now. A bot that
// rests, or one that waits for a person to answer a question, has nothing to
// stop, so no control is drawn for it.
func (m *Model) botStopButton(bot app.BotSummary, sessionID string) {
	if !m.botBusy(sessionID) {
		return
	}
	ui.Button(botsStopLabel).Label(botsStopAction+" "+bot.Name).Style(
		s.MinHeight(28), s.Padding(4, 12), s.Radius(mobileCornerPill), s.NoShrink(true), s.FontSize(12),
		s.Background(m.tint(app.TokenSignalRed, .09)), s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .5)),
		s.TextColor(m.dangerInk), s.FontWeight(s.Semibold), mobileJellyTap(),
	).OnClick(func() {
		m.stopSession(sessionID)
	})
}

// botEscalationCards draws the requests a bot raised for a person to answer. A
// card names what the bot asks and offers the two decisions a paired device may
// take, so a bot that waits for a person is unblocked from the phone.
func (m *Model) botEscalationCards(bot app.BotSummary) {
	for _, escalation := range m.ctl.Bots().PendingEscalations() {
		if escalation.BotID != "" && escalation.BotID != bot.ID {
			continue
		}
		m.botEscalationCard(bot, escalation)
	}
}

// botEscalationCard is one request a bot raised: what it asks in its own words
// and the decision the operator takes. The escalation id is echoed from the
// card, so the phone never invents an escalation or a decision.
func (m *Model) botEscalationCard(bot app.BotSummary, escalation client.BotEscalation) {
	title := strings.TrimSpace(escalation.Title)
	if title == "" {
		title = strings.TrimSpace(escalation.Question)
	}
	if title == "" {
		title = botsEscalationTitle
	}
	ui.Column().Label("Bot approval "+title).Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(8), s.Radius(mobileCornerCard),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.tint(app.TokenStatusReview, .5)),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(3))
		if question := strings.TrimSpace(escalation.Question); question != "" && question != title {
			ui.Text(question).Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		if detail := strings.TrimSpace(escalation.Context); detail != "" {
			ui.Text(detail).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			m.botDecisionButton(bot, escalation, app.BotDecisionReject, botsRejectLabel, app.TokenSignalRed)
			m.botDecisionButton(bot, escalation, app.BotDecisionApprove, botsApproveLabel, app.TokenStatusSuccess)
		})
	})
}

// botDecisionButton answers one escalation with the decision the operator
// tapped. The escalation id and the decision are the ids the host sends, so the
// phone never decides an escalation the computer did not raise.
func (m *Model) botDecisionButton(bot app.BotSummary, escalation client.BotEscalation, decision, caption string, border app.Token) {
	ui.Button(caption).Label(caption+" "+escalation.ID).Style(
		s.Grow(1), s.Basis(0), s.MinHeight(36), s.Radius(mobileCornerPill), s.Padding(0, 12),
		s.Background(m.tok(app.TokenBgElevated)), s.BorderWidth(1), s.BorderColor(m.tok(border)),
		s.TextColor(m.tok(app.TokenTextPrimary)), mobileJellyTap(),
	).OnClick(func() {
		m.answerQuestion(bot.ID, escalation.ID, decision)
	})
}

// botChatEmpty is the quiet conversation placeholder of a bot with no
// messages yet.
func (m *Model) botChatEmpty(bot app.BotSummary, hasSession bool) {
	detail := "Messages with " + bot.Name + " appear here."
	if !hasSession {
		detail = "No conversation is open for " + bot.Name + " yet."
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(24, 16), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text("No messages yet").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextSecondary)))
		ui.Text(detail).Style(s.FontSize(12), s.LineHeight(1.4), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}

// botMessageRow draws one message of a bot conversation with the bot portrait.
func (m *Model) botMessageRow(bot app.BotSummary, message client.SessionMessage) {
	m.messageRowWith(message, func(string) string {
		return mascotKind(app.BeeCard{Name: bot.Name, Role: bot.Role})
	})
}

// botComposer is the input line of the bot chat stage. It sends through the
// same host path as the Agent tab while the bot runs a session the computer
// opened and answers at all; a bot without a session, or one the computer
// reports disabled, keeps the line read-only so the phone never sends a
// message nobody answers.
func (m *Model) botComposer(bot app.BotSummary) {
	ui.Dynamic(func() {
		m.rev.Get()
		online := m.link.Get().Online
		sessionID, hasSession := m.botSession(bot)
		ready := hasSession && online && bot.Answers() && m.opts.SendMessage != nil && !m.botSending(sessionID)
		ui.Column().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(6),
			s.Background(m.tok(app.TokenBgRail)),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(3, 4, 3, 8), s.Radius(24), s.Background(m.tok(app.TokenBgSurface)),
				s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()), s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					if isTabletWidth() {
						return s.Of(s.MaxWidth(tabletComposerWidth), s.AlignSelf(s.Center))
					}
					return s.Of()
				}),
			).Children(func() {
				ui.TextInput(m.botDraft).
					Placeholder("Message "+bot.Name).
					ReadOnly(func() bool { return !ready }).
					OnSubmit(func() { m.sendBotMessage(bot) }).
					Style(s.Grow(1), s.MinWidth(0), s.MinHeight(44), s.BorderWidth(0), s.Padding(0, 8), s.Background(s.Transparent)).
					Label("Message " + bot.Name)
				ui.Button("").Label("Send message").
					Disabled(func() bool { return !ready }).
					Style(s.Width(44), s.Height(44), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.Align(s.Center), s.Justify(s.Center)).
					OnClick(func() { m.sendBotMessage(bot) }).Children(func() {
					m.jellyIconView("send", 32)
				})
			})
		})
	})
}

// sendBotMessage hands the message the operator wrote to the bot session
// through the host, showing the line at once and putting it back in the field
// when the host could not send it.
func (m *Model) sendBotMessage(bot app.BotSummary) {
	run := m.opts.SendMessage
	if run == nil {
		return
	}
	sessionID, ok := m.botSession(bot)
	if !ok || !m.link.Peek().Online || m.botSending(sessionID) {
		return
	}
	text := strings.TrimSpace(m.botDraft.Peek())
	if text == "" {
		return
	}
	req, err := m.botSendRequest(sessionID, text)
	if err != nil {
		m.notice.Set(agentErrorNotice(err, AgentSendFailedNotice))
		return
	}
	m.botDraft.Set("")
	_ = m.ctl.Bots().SetDraft(bot.ID, "")
	m.bump()
	m.opts.Async(func() {
		err := run(context.Background(), req)
		m.onUI(func() {
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentSendFailedNotice))
				current, ok := m.ctl.Bots().Selected()
				active := ok && current.ID == bot.ID
				draft := m.ctl.Bots().Draft(bot.ID)
				if active {
					draft = m.botDraft.Peek()
				}
				restored := req.Text
				if draft != "" {
					restored += "\n\n" + draft
				}
				_ = m.ctl.Bots().SetDraft(bot.ID, restored)
				if active {
					m.botDraft.Set(restored)
				}
			}
			m.bump()
		})
	})
}

// botSendRequest checks the line the operator wrote against the conversation
// it belongs to and returns the request to send. A bot the person created on
// this computer is checked by the Bots tab, which holds the conversation of the
// session it runs; a bot of an earlier release is checked by the Agent tab.
func (m *Model) botSendRequest(sessionID, text string) (app.SendRequest, error) {
	if m.botConversation(sessionID) {
		return m.ctl.Bots().Send(sessionID, text)
	}
	return m.ctl.Agent().Send(sessionID, text)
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
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 6, 16)).Children(func() {
		el := ui.Row().Role(ui.RoleButton).Label("Bot "+row.Bot.Name).Style(
			s.Width(s.Fill), s.MinHeight(64), s.Radius(mobileCornerCard), s.Padding(10, 12), s.Gap(10), s.Align(s.Center),
			s.Background(func() s.Color {
				if row.Selected {
					return m.selectionFill()
				}
				return s.Transparent
			}),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.mobileSoftBorder()),
			s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		).OnClick(func() {
			if err := m.ctl.Bots().Select(id); err == nil {
				if sessionID, hasSession := m.botSession(row.Bot); hasSession {
					m.openInboxSession(sessionID)
				}
				m.bump()
			}
		})
		el.Checked(row.Selected)
		el.Children(func() {
			m.portrait(38, row.StatusToken, mascotKind(app.BeeCard{Name: row.Bot.Name, Role: row.Bot.Role}))
			ui.Column().Label("Bot detail "+row.Bot.Name).Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(3)).Children(func() {
				ui.Text(row.Bot.Name).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true))
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(botDetail(row.Bot)).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				})
			})
			if row.Selected {
				ui.Box().Label("Selected").Style(
					s.Width(24), s.Height(24), s.Radius(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Background(m.tint(app.TokenAccentHoney, 0.18)),
				).Children(func() {
					m.jellyIconView("check", 12)
				})
			}
			if label := badgeLabel(row.Unread); label != "" {
				m.cooledBadge(label, app.TokenBgCanvas)
			}
		})
	})
}
