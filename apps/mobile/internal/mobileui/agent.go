package mobileui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Texts of the Agent tab.
const (
	// AgentEmptyTitle is the placeholder when the broker lists no sessions.
	AgentEmptyTitle = "No agent sessions yet"
	// AgentEmptyDetail explains where sessions come from.
	AgentEmptyDetail = "Start a session here or on your computer."
	// AgentNoSelectionHint is shown while the list has no selected session.
	AgentNoSelectionHint = "Choose a session to read its transcript."
	// AgentNoMessages is the placeholder of an empty transcript.
	AgentNoMessages = "No messages yet."
	// AgentStopLabel is the text of the stop button.
	AgentStopLabel = "Stop agent"
	// AgentStopActionLabel is the accessible label of the stop button.
	AgentStopActionLabel = "Stop the agent"
	// AgentQuestionsHeading titles the questions the agent waits on.
	AgentQuestionsHeading = "Permission request"
	// AgentTranscriptHeading titles the message transcript.
	AgentTranscriptHeading = "Transcript"
	// AgentDraftLabel marks the reply the agent is still writing.
	AgentDraftLabel = "Draft"
	// AgentNewSessionLabel is the text of the button that opens the new session
	// sheet.
	AgentNewSessionLabel = "New session"
	// AgentNewSessionActionLabel is the accessible label of that button.
	AgentNewSessionActionLabel = "Start a new session"
	// AgentNewSessionTitle titles the new session sheet.
	AgentNewSessionTitle = "New agent session"
	// AgentNewSessionHelp explains the three fields of the sheet.
	AgentNewSessionHelp = "The agent works in the selected project on your computer."
	// AgentNewSessionSheetLabel names the new session sheet for assistive
	// technology.
	AgentNewSessionSheetLabel = "New session"
	// AgentProjectLabel labels the project picker.
	AgentProjectLabel = "Project"
	// AgentAgentLabel labels the agent picker.
	AgentAgentLabel = "Agent"
	// AgentTitleLabel labels the title field.
	AgentTitleLabel = "Title"
	// AgentTitleFieldLabel is the accessible label of the title field.
	AgentTitleFieldLabel = "Title field"
	// AgentTitlePlaceholder is the placeholder of the title field.
	AgentTitlePlaceholder = "What should the agent do?"
	// AgentModelLabel labels the model picker of the new session page.
	AgentModelLabel = "Model"
	// AgentEffortLabel labels the reasoning effort picker of that page.
	AgentEffortLabel = "Reasoning effort"
	// AgentOptionsLoadingNotice is shown while the broker is asked which models
	// and which effort the agent offers.
	AgentOptionsLoadingNotice = "Reading the models of this agent..."
	// AgentOptionsUnsupportedNotice explains a broker that offers no model and
	// no effort to pick.
	AgentOptionsUnsupportedNotice = "Live options are unavailable. Leave blank to use agent defaults."
	// AgentModelAbsentNotice explains an agent that offers no model to pick.
	AgentModelAbsentNotice = "This agent offers no model to pick."
	// AgentEffortAbsentNotice explains an agent that offers no reasoning effort.
	AgentEffortAbsentNotice = "This agent offers no reasoning effort to pick."
	// AgentDefaultAgentLabel names the choice that takes the default agent of
	// the broker.
	AgentDefaultAgentLabel = "Default agent"
	// AgentNoProjectsHint explains a broker that registered no project yet.
	AgentNoProjectsHint = "No projects yet. Register one on your computer first."
	// AgentCreateLabel is the text of the button that opens the session.
	AgentCreateLabel = "Start session"
	// AgentCreateActionLabel is the accessible label of that button.
	AgentCreateActionLabel = "Start the session"
	// AgentCreatingLabel is the text of that button while the broker opens the
	// session.
	AgentCreatingLabel = "Starting..."
	// AgentComposerPlaceholder is the placeholder of the message input.
	AgentComposerPlaceholder = "Write to the agent"
	// AgentComposerLabel is the accessible label of the message input.
	AgentComposerLabel = "Message to the agent"
	// AgentSendLabel is the text of the send button.
	AgentSendLabel = "Send"
	// AgentSteerLabel is the text of the steer button while the agent works.
	AgentSteerLabel = "Steer"
	// AgentSteerActionLabel is the accessible label of the steer button.
	AgentSteerActionLabel = "Steer the running turn"
	// AgentSteerSentNotice confirms a steering message the running turn took.
	AgentSteerSentNotice = "The running turn took the steer message."
	// AgentSteerFallbackNotice explains a broker that steered as a normal message.
	AgentSteerFallbackNotice = "Steering is not available on this broker. The message was sent normally."
	// AgentSteerFailedNotice is shown when a steering message could not be sent.
	AgentSteerFailedNotice = "Could not steer the running turn."
	// AgentSendActionLabel is the accessible label of the send button.
	AgentSendActionLabel = "Send the message"
	// AgentSendingLabel is the text of the send button while the broker takes
	// the message.
	AgentSendingLabel = "Sending..."
	// AgentOfflineHint explains a composer that can not send while the phone is
	// away from the broker.
	AgentOfflineHint = "Reconnect to write to the agent."
	// AgentNoSessionHint explains a composer with no conversation open.
	AgentNoSessionHint = "Choose a session to write to the agent."
	// AgentOfflineLabel names a down broker link. The header of the window
	// already carries it, so a session never draws a second chip for it.
	AgentOfflineLabel = "Offline"
	// AgentOfflineDetail explains an empty list while the broker is unreachable.
	AgentOfflineDetail = "Reconnect to refresh the list."
)

// Notices of the Agent tab. Internal error text never reaches the operator.
const (
	// AgentSelectFailedNotice is shown when a session could not be opened.
	AgentSelectFailedNotice = "Could not open that session."
	// AgentAnswerFailedNotice is shown when an answer could not be sent.
	AgentAnswerFailedNotice = "Could not send that answer to the agent."
	// AgentStopFailedNotice is shown when a running turn could not be stopped.
	AgentStopFailedNotice = "Could not stop the agent."
	// AgentUnknownSessionNotice explains a session that is gone.
	AgentUnknownSessionNotice = "That session is no longer available."
	// AgentNoQuestionNotice explains an answer the agent is no longer waiting on.
	AgentNoQuestionNotice = "The agent is no longer waiting on that question."
	// AgentUnknownChoiceNotice explains an answer the agent never offered.
	AgentUnknownChoiceNotice = "The agent does not offer that answer."
	// AgentNotRunningNotice explains a stop for an agent that is resting.
	AgentNotRunningNotice = "The agent is not working on a turn."
	// AgentMissingProjectNotice asks for the project of a new session.
	AgentMissingProjectNotice = "Choose the project to open the session in."
	// AgentUnknownProjectNotice explains a project that is gone.
	AgentUnknownProjectNotice = "That project is no longer available."
	// AgentUnknownAgentNotice explains an agent that is gone.
	AgentUnknownAgentNotice = "That agent is no longer available."
	// AgentMissingTitleNotice asks for the title of a new session.
	AgentMissingTitleNotice = "Enter a title for the new session."
	// AgentCreateFailedNotice is shown when a new session could not be opened.
	AgentCreateFailedNotice = "Could not open the new session."
	// AgentOptionsFailedNotice is shown when the broker could not say which
	// models and which effort an agent offers.
	AgentOptionsFailedNotice = "Could not read the choices of this agent."
	// AgentEmptyMessageNotice asks for the words to send.
	AgentEmptyMessageNotice = "Write a message first."
	// AgentSendFailedNotice is shown when a message could not be sent.
	AgentSendFailedNotice = "Could not send that message."
)

// Widths of the tablet layout, in DIPs. A sheet that takes 85 percent of a
// tablet's height covers the conversations behind it for no reason, and a
// composer that spans a tablet's whole width is a line nobody can read.
const (
	// tabletMinWidth is the window width from which the companion lays the new
	// session sheet and the composer out for a tablet.
	tabletMinWidth = 700
	// tabletComposerWidth is the widest the composer grows on a tablet.
	tabletComposerWidth = 720
)

// newSessionForm holds the fields of the new session page and the options the
// broker listed for the agent and the project the page names.
type newSessionForm struct {
	open    *ui.Signal[bool]
	project *ui.Signal[string]
	agent   *ui.Signal[string]
	model   *ui.Signal[string]
	effort  *ui.Signal[string]
	title   *ui.Signal[string]
	err     *ui.Signal[string]
	busy    *ui.Signal[bool]

	// offered are the options the broker listed for the project and the agent
	// the page names: the models the agent runs with, the effort it thinks at.
	offered []app.SessionOption
	// asked numbers the questions put about those options, so an answer about a
	// project, an agent or a pick that changed while it was out is dropped.
	asked int
	// loading says a question is still out, and unsupported says the broker has
	// no options to offer at all.
	loading     bool
	unsupported bool
	history     bool
	// openMenu holds which compact picker menu is expanded ("", "project", "agent", "model", "effort").
	openMenu *ui.Signal[string]
	// before is what the page showed when it opened, which Cancel puts back.
	before newSessionPicks
}

// newSessionPicks is what the operator picked on the new session page.
type newSessionPicks struct {
	project, agent, model, effort, title string
}

// newSessionFormState returns a closed new session page with nothing picked.
func newSessionFormState() *newSessionForm {
	return &newSessionForm{
		open:     ui.NewSignal(false),
		project:  ui.NewSignal(""),
		agent:    ui.NewSignal(""),
		model:    ui.NewSignal(""),
		effort:   ui.NewSignal(""),
		title:    ui.NewSignal(""),
		err:      ui.NewSignal(""),
		busy:     ui.NewSignal(false),
		openMenu: ui.NewSignal(""),
	}
}

// composer holds the message the operator is writing.
type composer struct {
	text   *ui.Signal[string]
	drafts map[string]string
}

// newComposerState returns an empty composer.
func newComposerState() *composer {
	return &composer{text: ui.NewSignal(""), drafts: map[string]string{}}
}

// agentView renders the phone Agent conversation cleanly without the heavy
// session switcher bar or status banner: the sidebar drawer switches sessions
// and starts new ones, pending permission prompts dock directly above the
// composer, and the scrolling body stays dedicated to the conversation.
func (m *Model) agentView() {
	ui.Dynamic(func() {
		m.rev.Get()
		agent := m.ctl.Agent()
		m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
		sessions := agent.Sessions()
		if len(sessions) == 0 {
			m.agentEmptyState()
			return
		}
		session, ok := agent.SelectedSession()
		if !ok {
			m.emptyJellyState("session", "No session selected", AgentNoSelectionHint, "Open sidebar", m.OpenDrawer)
			return
		}
		m.phoneSessionTranscript(session, agent)
	})
}

// phoneSessionTranscript draws the clean phone chat body: only the messages,
// any live streaming draft bubble and any session error, leaving permissions
// docked directly above the composer.
func (m *Model) phoneSessionTranscript(session client.Session, agent *app.AgentState) {
	state, hasState := agent.State()
	if hasState && state.SessionID != session.ID {
		hasState = false
	}
	if hasState && strings.TrimSpace(state.Error) != "" {
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 16)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(mobileCornerCard),
				s.Background(m.tint(app.TokenSignalRed, 0.10)),
				s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, 0.28)),
			).Children(func() {
				ui.Text(state.Error).Style(s.FontSize(13), s.TextColor(m.dangerInk), s.Grow(1), s.MinWidth(0))
			})
		})
	}
	messages := agent.Messages()
	if len(messages) == 0 && (!hasState || strings.TrimSpace(state.Draft) == "") {
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
			ui.Text(AgentNoMessages).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		})
		return
	}
	for _, message := range messages {
		m.messageRow(message)
	}
	if hasState && strings.TrimSpace(state.Draft) != "" {
		m.messageRow(client.SessionMessage{
			ID:        "draft",
			SessionID: session.ID,
			Role:      client.SessionRoleAgent,
			Author:    sessionAgentLabel(session, state, hasState),
			Text:      state.Draft,
		})
	}
}

// permissionDock keeps requests beside the composer of the active
// conversation while its transcript scrolls independently.
func (m *Model) permissionDock(tablet bool) {
	ui.Dynamic(func() {
		m.rev.Get()
		agent := m.ctl.Agent()
		session, ok := agent.SelectedSession()
		if !ok {
			return
		}
		state, hasState := agent.State()
		if !hasState || state.SessionID != session.ID || len(state.Permissions) == 0 {
			return
		}
		if !tablet {
			ui.Column().Label("Agent permission dock").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 12, 6, 12), s.Gap(8)).Children(func() {
				for _, question := range state.Permissions {
					m.compactPermissionCard(session.ID, question)
				}
			})
			return
		}
		ui.ScrollView().Label("Agent permission dock").Style(
			s.Width(s.Fill), s.MaxHeight(s.Percent(34)), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure), s.Padding(4, 16, 10, 16), s.Gap(6)).Children(func() {
					ui.Text(AgentQuestionsHeading).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextMuted)))
					for _, question := range state.Permissions {
						m.questionCard(session.ID, question, true)
					}
				})
			})
		})
	})
}

// compactPermissionCard renders one compact permission card directly above the
// phone composer: title on top, recessed detail preview box in the middle, and
// a split action bar with deny (×) on the left and always / once on the right.
func (m *Model) compactPermissionCard(sessionID string, question client.SessionPermission) {
	title := strings.TrimSpace(question.Title)
	if title == "" {
		title = question.ID
	}
	ui.Column().Label("Agent question "+title).Style(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(10),
		s.Radius(mobileCornerPanel),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		m.mobileCardShadow(),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(2))
		if detail := strings.TrimSpace(question.Detail); detail != "" {
			ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.42), s.MaxLines(3), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		var denies, allows, others []client.SessionPermissionChoice
		var allowAlways, allowOnce []client.SessionPermissionChoice
		for _, choice := range question.Choices {
			switch choice.Kind {
			case "deny", "deny_once", "deny_always", "reject", "reject_once", "reject_always":
				denies = append(denies, choice)
			case "allow_session", "allow_always":
				allowAlways = append(allowAlways, choice)
			case "allow_once":
				allowOnce = append(allowOnce, choice)
			default:
				others = append(others, choice)
			}
		}
		allows = append(allows, allowAlways...)
		allows = append(allows, allowOnce...)
		allows = append(allows, others...)

		renderChoice := func(choice client.SessionPermissionChoice, isDeny bool) {
			name := strings.TrimSpace(choice.Name)
			if name == "" {
				name = choice.ID
			}
			choiceID := choice.ID
			if isDeny {
				ui.Button("").Label("Answer "+title+" with "+name).Style(
					s.MinWidth(45), s.MinHeight(45), s.Padding(0, 12), s.Radius(mobileCornerControl), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyTap(),
					s.Background(m.tint(app.TokenSignalRed, 0.08)),
					s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, 0.24)),
				).OnClick(func() {
					m.answerQuestion(sessionID, question.ID, choiceID)
				}).Children(func() {
					denyCaption := "Deny"
					if len(denies) > 1 || choice.Kind == "deny_always" || choice.Kind == "reject_always" {
						denyCaption = name
					}
					ui.Text(denyCaption).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.dangerInk))
				})
				return
			}
			caption := name
			border := app.TokenBorderDefault
			bg := m.tok(app.TokenBgElevated)
			ink := m.tok(app.TokenTextPrimary)
			switch choice.Kind {
			case "allow_session", "allow_always":
				if choice.Kind == "allow_session" && name == "Allow for this session" {
					caption = "This session"
				}
			case "allow_once":
				if name == "Allow this time" {
					caption = "Once"
				}
				border = app.TokenAccentHoney
				bg = m.tint(app.TokenAccentHoney, 0.16)
			}
			ui.Button("").Label("Answer "+title+" with "+name).Style(
				s.MinWidth(45), s.MinHeight(45), s.Padding(0, 12), s.Radius(mobileCornerControl), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyTap(),
				s.Background(bg),
				s.BorderWidth(1), s.BorderColor(m.tok(border)),
				s.TextColor(ink),
			).OnClick(func() {
				m.answerQuestion(sessionID, question.ID, choiceID)
			}).Children(func() {
				ui.Text(caption).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true))
			})
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			for _, c := range denies {
				renderChoice(c, true)
			}
			if len(denies) > 0 && len(allows) > 0 {
				ui.Spacer()
			}
			for _, c := range allows {
				renderChoice(c, false)
			}
		})
	})
}

// agentTabletStage is the desktop Studio agent stage: the 48 DIP stage header
// with the session tally and the compact stop control, then the live state,
// transcript of the open session and its permission dock in a centred measure.
func (m *Model) agentTabletStage() {
	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(m.tok(app.TokenBgCanvas)),
	).Children(func() {
		ui.Dynamic(func() {
			m.rev.Get()
			agent := m.ctl.Agent()
			sessions := agent.Sessions()
			session, hasSession := agent.SelectedSession()
			m.stageHeader(app.TabAgent, "Agent", func() {
				summary := countLabel(len(sessions), "session", "sessions")
				if hasSession {
					summary = sessionTitle(session)
				}
				ui.Text(summary).Style(s.FontSize(13), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok(app.TokenTextSecondary)))
			}, func() {
				m.newSessionAction()
				if !hasSession {
					return
				}
				state, hasState := agent.StateOf(session.ID)
				busy := session.Running
				if hasState {
					busy = state.Busy()
				}
				m.stopCompactButton(session.ID, busy)
			})
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 24, 0), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure)).Children(func() {
					ui.Dynamic(func() {
						m.rev.Get()
						agent := m.ctl.Agent()
						m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
						if len(agent.Sessions()) == 0 {
							// An empty list is not a missing selection: nothing
							// waits to be opened, so the stage does not ask for
							// one.
							m.agentEmptyState()
							return
						}
						session, ok := agent.SelectedSession()
						if !ok {
							m.emptyState("No session selected", AgentNoSelectionHint)
							return
						}
						m.sessionDetail(session, agent)
					})
				})
			})
		})
		m.permissionDock(true)
		m.agentComposer()
	})
}

// agentEmptyState draws the illustrated placeholder of the Agent tab. While
// the broker link is down it says so: an unreachable broker and an empty list
// are different things and the operator should not read one as the other.
func (m *Model) agentEmptyState() {
	extra := ""
	if !m.link.Get().Online {
		extra = AgentOfflineDetail
	}
	label, action := "", func() {}
	if m.opts.CreateSession != nil && m.link.Get().Online {
		label, action = AgentNewSessionLabel, m.openNewSession
	}
	m.emptyJellyStateWithDetail("session", AgentEmptyTitle, AgentEmptyDetail, extra, label, action)
}

// sessionRow draws one session as a soft jelly card with space between rows,
// aligned with the bot cards of the Bots tab.
func (m *Model) sessionRow(session client.Session, state client.SessionState, hasState bool, selected bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, hasState)
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 6, 16)).Children(func() {
		row := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
			s.Width(s.Fill), s.MinHeight(56), s.Padding(10, 12), s.Gap(10), s.Align(s.Center),
			s.Radius(mobileCornerCard),
			s.Background(func() s.Color {
				if selected {
					return m.selectionFill()
				}
				return m.pal.Get().Color(app.TokenBgSurface)
			}),
			s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
			s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		).OnClick(func() {
			m.selectSession(session.ID)
		})
		row.Checked(selected)
		row.Children(func() {
			ui.Box().Style(
				s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true),
				s.Background(m.tok(sessionStatusToken(status))),
			)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium), s.MaxLines(1))
				ui.Text(sessionRowDetail(session, state, hasState)).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				if meta := m.sessionRowMeta(session); meta != "" {
					ui.Text(meta).Style(s.SingleLine(true), s.FontSize(11), s.TextColor(m.tok(app.TokenTextMuted)))
				}
			})
			if selected {
				ui.Box().Label("Selected").Style(
					s.Width(24), s.Height(24), s.Radius(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Background(m.tint(app.TokenAccentHoney, 0.18)),
				).Children(func() {
					m.jellyIconView("check", 12)
				})
			}
		})
	})
}

// sessionTitle names a session, falling back to its id when the broker gave
// no title.
func sessionTitle(session client.Session) string {
	if title := strings.TrimSpace(session.Title); title != "" {
		return title
	}
	return session.ID
}

// sessionRowDetail is the quiet second line of a session row: the agent and the
// status the row shares with the detail of the same session.
func sessionRowDetail(session client.Session, state client.SessionState, hasState bool) string {
	label := sessionStatusLabel(sessionStatus(session, state, hasState))
	if agent := strings.TrimSpace(sessionAgentLabel(session, state, hasState)); agent != "" {
		return agent + " / " + label
	}
	return label
}

// sessionRowMeta is the quiet third line of a session row: how much the session
// holds and when it last moved, so two sessions of one agent stay apart.
func (m *Model) sessionRowMeta(session client.Session) string {
	parts := make([]string, 0, 2)
	if session.MessageCount == 1 {
		parts = append(parts, "1 message")
	} else if session.MessageCount > 0 {
		parts = append(parts, fmt.Sprintf("%d messages", session.MessageCount))
	}
	if when := sessionUpdatedAt(session); !when.IsZero() {
		parts = append(parts, agentAgo(m.nowTime().Sub(when)))
	}
	return strings.Join(parts, " · ")
}

// sessionUpdatedAt is when a session last moved, falling back to its creation.
func sessionUpdatedAt(session client.Session) time.Time {
	if !session.UpdatedAt.IsZero() {
		return session.UpdatedAt
	}
	return session.CreatedAt
}

// agentAgo renders how long ago something happened in a short readable form.
func agentAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
}

// sessionDetail draws the live state and transcript of the selected
// session. Permission requests are anchored by the conversation's composer.
func (m *Model) sessionDetail(session client.Session, agent *app.AgentState) {
	state, hasState := agent.State()
	if hasState && state.SessionID != session.ID {
		hasState = false
	}
	m.stateCard(session, state, hasState)

	messages := agent.Messages()
	if len(messages) == 0 {
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
			ui.Text(AgentNoMessages).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		})
		return
	}
	for _, message := range messages {
		m.messageRow(message)
	}
}

// Keep the current turn and its controls together above the conversation.
func (m *Model) stateCard(session client.Session, state client.SessionState, hasState bool) {
	title := sessionTitle(session)
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16, 6, 16)).Children(func() {
		ui.Column().Label("Agent state "+title).Style(
			s.Width(s.Fill), s.Padding(10, 14), s.Gap(6),
			s.Radius(mobileCornerCard),
			s.Background(m.tok(app.TokenBgSurface)),
			s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			status := sessionStatus(session, state, hasState)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					if m.inboxSession.Get() == session.ID && !isTabletWidth() {
						ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true))
					}
					ui.Text(sessionAgentLabel(session, state, hasState)).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true))
					m.toneChip(sessionStatusLabel(status), sessionStatusToken(status))
				})
				if !isTabletWidth() {
					busy := session.Running
					if hasState {
						busy = state.Busy()
					}
					if busy {
						m.stopButton(session.ID, busy)
					}
				}
			})
			if hasState && state.Error != "" {
				ui.Text(state.Error).Style(s.FontSize(13), s.TextColor(m.dangerInk))
			}
			if hasState && state.Turn != nil {
				if turn := strings.TrimSpace(state.Turn.Title); turn != "" {
					ui.Text(turn).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(m.tok(app.TokenTextPrimary)))
				}
			}
			if hasState && strings.TrimSpace(state.Draft) != "" {
				ui.Text(state.Draft).Style(s.FontSize(13), s.LineHeight(1.42), s.TextColor(m.tok(app.TokenTextSecondary)))
			}
		})
	})
}

// sessionAgentLabel names the coding agent of a session.

func sessionAgentLabel(session client.Session, state client.SessionState, hasState bool) string {
	if hasState {
		if name := strings.TrimSpace(state.AgentName); name != "" {
			return name
		}
		if name := strings.TrimSpace(state.Agent); name != "" {
			return name
		}
	}
	return strings.TrimSpace(session.Agent)
}

// sessionStatusLabel names one status of the agent.
func sessionStatusLabel(status string) string {
	switch status {
	case client.SessionStatusStarting:
		return "Starting"
	case client.SessionStatusRunning:
		return "Running"
	case client.SessionStatusAwaitingPermission:
		return "Waiting for you"
	case client.SessionStatusFailed:
		return "Failed"
	case client.SessionStatusIdle:
		return "Idle"
	default:
		if status == "" {
			return "Idle"
		}
		return status
	}
}

// sessionStatus resolves what one session shows. The live state of its agent
// and the questions it waits on win over the flag of the session list, so the
// row and the detail of one session never disagree, and a session whose agent
// waits for an answer never reads as running.
func sessionStatus(session client.Session, state client.SessionState, hasState bool) string {
	if hasState {
		if len(state.Permissions) > 0 {
			return client.SessionStatusAwaitingPermission
		}
		if state.Status != "" {
			return state.Status
		}
	}
	if session.Running {
		return client.SessionStatusRunning
	}
	return client.SessionStatusIdle
}

// sessionStatusToken colours a status chip and the dot of a session row.
func sessionStatusToken(status string) app.Token {
	switch status {
	case client.SessionStatusStarting, client.SessionStatusRunning:
		return app.TokenStatusSuccess
	case client.SessionStatusAwaitingPermission:
		return app.TokenStatusReview
	case client.SessionStatusFailed:
		return app.TokenSignalRed
	default:
		return app.TokenTextMuted
	}
}

// stopButton draws the button that stops the running turn of a session. It sits
// beside the agent of the header instead of taking a row of its own, and keeps
// the touch target of a thumb. While the agent is resting the button is
// disabled: the phone does not offer a stop for a turn the daemon is not
// running.
func (m *Model) stopButton(sessionID string, busy bool) {
	btn := ui.Button(AgentStopLabel).Label(AgentStopActionLabel).Disabled(!busy).Style(touchTarget(), s.Radius(mobileCornerPill))
	if !busy {
		btn.Style(
			s.Background(m.tok(app.TokenBgElevated)),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
		return
	}
	btn.Style(
		s.Background(m.tint(app.TokenSignalRed, .09)), s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .5)),
		s.TextColor(m.dangerInk),
		s.FontWeight(s.Semibold),
	).OnClick(func() {
		m.stopSession(sessionID)
	})
}

// stopCompactButton is the 28 DIP stop control of the tablet stage header: the
// desktop Studio keeps it beside the title instead of in the body.
func (m *Model) stopCompactButton(sessionID string, busy bool) {
	btn := ui.Button(AgentStopLabel).Label(AgentStopActionLabel).Disabled(!busy).Style(
		s.MinHeight(28), s.Padding(4, 12), s.Radius(mobileCornerPill), s.NoShrink(true), s.FontSize(12), mobileJellyTap(),
	)
	if !busy {
		btn.Style(
			s.Background(m.tok(app.TokenBgElevated)),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
		return
	}
	btn.Style(
		s.Background(m.tint(app.TokenSignalRed, .09)), s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .5)),
		s.TextColor(m.dangerInk),
		s.FontWeight(s.Semibold),
	).OnClick(func() {
		m.stopSession(sessionID)
	})
}

// questionCard keeps permission choices aligned with the phone transcript.
func (m *Model) questionCard(sessionID string, question client.SessionPermission, docked bool) {
	title := strings.TrimSpace(question.Title)
	if title == "" {
		title = question.ID
	}
	compact := isTabletWidth()
	attrs := s.Of(
		s.Padding(10, 16), s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	)
	if docked {
		attrs = s.Of(s.Padding(10, 12), s.Radius(mobileCornerControl),
			s.Background(m.tok(app.TokenBgSurface)), s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()))
	} else if compact {
		attrs = s.Of(attrs, s.Padding(10, 16, 10, 19))
	}
	ui.Column().Label("Agent question "+title).Style(s.Width(s.Fill), s.Gap(6), attrs).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(3))
		if detail := strings.TrimSpace(question.Detail); detail != "" {
			ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.42), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		choiceButton := func(choice client.SessionPermissionChoice) {
			name := strings.TrimSpace(choice.Name)
			if name == "" {
				name = choice.ID
			}
			choiceID := choice.ID
			bg := m.tok(app.TokenBgElevated)
			border := m.tok(app.TokenBorderDefault)
			ink := m.tok(app.TokenTextPrimary)
			switch choice.Kind {
			case "allow_once":
				bg = m.tint(app.TokenAccentHoney, 0.16)
				border = m.tok(app.TokenAccentHoney)
			case "deny", "deny_once", "deny_always", "reject", "reject_once", "reject_always":
				bg = m.tint(app.TokenSignalRed, 0.08)
				border = m.tint(app.TokenSignalRed, 0.25)
				ink = m.dangerInk
			}
			style := []s.Attr{
				s.Background(bg),
				s.BorderWidth(1), s.BorderColor(border),
				s.TextColor(ink),
			}
			if compact {
				style = append(style, s.MinHeight(32), s.Padding(0, 10), s.Radius(mobileCornerPill), s.NoShrink(true), mobileJellyTap())
			} else {
				style = append(style, touchTarget(), s.Padding(4, 6), s.Radius(9), s.MinWidth(0), s.Basis(0), s.Grow(1))
			}
			caption := name
			if !compact || docked {
				switch {
				case choice.Kind == "allow_once" && name == "Allow this time":
					caption = "Allow once"
				case choice.Kind == "allow_session" && name == "Allow for this session":
					caption = "Allow session"
				case choice.Kind == "deny" && name == "No thanks":
					caption = "Deny"
				}
			}
			ui.Button("").
				Label("Answer " + title + " with " + name).
				Style(style...).
				OnClick(func() {
					m.answerQuestion(sessionID, question.ID, choiceID)
				}).Children(func() {
				ui.Text(caption).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.LineHeight(1.25), s.SingleLine(compact), s.TextAlign(s.Center))
			})
		}
		if compact || len(question.Choices) <= 3 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for _, choice := range question.Choices {
					choiceButton(choice)
				}
			})
			return
		}
		for _, choice := range question.Choices {
			ui.Row().Style(s.Width(s.Fill)).Children(func() { choiceButton(choice) })
		}
	})
}

// messageRow draws one edge-to-edge transcript message aligned with the desktop
// conversation stream.
func (m *Model) messageRow(message client.SessionMessage) {
	m.messageRowWith(message, func(author string) string {
		session, _ := m.ctl.Agent().SelectedSession()
		return sessionPortrait(session, author)
	})
}

// messageRowWith draws one message of a conversation, taking the portrait of
// an agent or bot author from the caller so the Agent tab and the bot chat
// stage share the same bubbles.
func (m *Model) messageRowWith(message client.SessionMessage, portraitKind func(author string) string) {
	author := strings.TrimSpace(message.Author)
	if author == "" {
		author = roleLabel(message.Role)
	}
	outgoing := message.Role == client.SessionRoleUser
	align := s.Start
	if outgoing {
		align = s.End
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Justify(align), s.Padding(8, 16), s.Gap(10)).Children(func() {
		if message.Role == client.SessionRoleAgent || message.Role == client.SessionRoleBot {
			m.portrait(34, "", portraitKind(author))
		}
		col := ui.Column().Style(s.MinWidth(0), s.Gap(4), s.Align(align))
		if outgoing {
			col.Style(s.MaxWidth(s.Percent(86)))
		} else {
			col.Style(s.Grow(1), s.Basis(0))
		}
		col.Children(func() {
			meta := func() {
				ui.Row().Style(s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Gap(6)).Children(func() {
					if !outgoing {
						ui.Text(author).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextSecondary)))
					}
					if !message.CreatedAt.IsZero() {
						ui.Text(message.CreatedAt.Local().Format("15:04")).Style(s.FontSize(11), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
					}
				})
			}
			if !outgoing {
				meta()
			}
			if text := strings.TrimSpace(message.Text); text != "" {
				bubble := ui.Column().Style(s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Gap(4))
				if outgoing {
					bubble.Label("Sent message "+message.ID).Style(
						s.Padding(10, 14), s.Radius(12, 12, 4, 12), s.Background(m.tok(app.TokenBgElevated)),
						s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
						m.mobileCardShadow(),
					)
				}
				bubble.Children(func() {
					for _, segment := range protocol.SplitMarkdownFences(text) {
						if segment.Literal {
							ui.Text(segment.Text).Style(s.Font("monospace"), s.FontSize(12), s.LineHeight(1.45), s.Padding(12), s.Radius(mobileCornerControl), s.Background(m.tok(app.TokenBgRail)), s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)))
						} else if segment.Text != "" {
							ui.Text(segment.Text).Style(s.FontSize(16), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextPrimary)))
						}
					}
				})
			}
			if outgoing {
				meta()
			}
		})
	})
}

// roleLabel names a message role the broker uses when the message carries no
// author.
func roleLabel(role string) string {
	switch role {
	case client.SessionRoleUser:
		return "You"
	case client.SessionRoleAgent:
		return "Agent"
	case client.SessionRoleBot:
		return "Bot"
	case client.SessionRoleSystem:
		return "System"
	default:
		if role == "" {
			return "Message"
		}
		return role
	}
}

// newSessionAction shares the list heading or tablet toolbar with its context.
func (m *Model) newSessionAction() {
	if m.opts.CreateSession == nil {
		return
	}
	ui.Button(AgentNewSessionLabel).Label(AgentNewSessionActionLabel).
		Style(touchTarget(), s.FontSize(13), s.FontWeight(s.Semibold),
			s.Background(s.Transparent), s.TextColor(m.tok(app.TokenAccentHoney))).
		OnClick(m.openNewSession)
}

// newSessionButton draws the button that opens the new session sheet as a
// compact jelly action with a full-colour plus glyph, never a full-width
// amber bar.
func (m *Model) newSessionButton() {
	if m.opts.CreateSession == nil {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16)).Children(func() {
		ui.Button(AgentNewSessionLabel).
			Label(AgentNewSessionActionLabel).
			Style(
				s.MinHeight(44), s.Padding(0, 18), s.Gap(8), s.Radius(mobileCornerControl),
				s.FontWeight(s.Semibold), mobileJellyTap(),
				s.Background(func() s.Color {
					return m.pal.Get().Color(app.TokenAccentHoney).Alpha(0.18)
				}),
				s.TextColor(m.tok(app.TokenTextPrimary)),
				s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()), m.mobileCardShadow(),
			).
			OnClick(m.openNewSession)
	})
}

// openNewSession opens the new session page with the pickers as the broker last
// described them: a project that is still registered and an agent the computer
// still has, so the page opens ready to take a title. What the page showed
// before it opened is kept, so Cancel puts it back.
func (m *Model) openNewSession() {
	if m.opts.CreateSession == nil {
		return
	}
	m.newSession.err.Set("")
	projects := m.ctl.Agent().Projects()
	if !projectListed(projects, m.newSession.project.Peek()) {
		first := ""
		if len(projects) > 0 {
			first = projects[0].ID
		}
		m.newSession.project.Set(first)
	}
	if picked := m.newSession.agent.Peek(); picked != "" && !agentInstalled(m.ctl.Agent().InstalledAgents(), picked) {
		m.newSession.agent.Set("")
	}
	// What the page shows as it opens is what Cancel puts back: the operator
	// who opened it by mistake finds the picks they had before.
	m.newSession.before = newSessionPicks{
		project: m.newSession.project.Peek(),
		agent:   m.newSession.agent.Peek(),
		model:   m.newSession.model.Peek(),
		effort:  m.newSession.effort.Peek(),
		title:   m.newSession.title.Peek(),
	}
	// The page stands in place of the conversation, so the drawer that opened
	// it steps aside.
	m.drawerOpen.Set(false)
	m.newSession.openMenu.Set("")
	m.newSession.open.Set(true)
	m.loadSessionOptions()
	m.bump()
}

// newSessionPage renders a calm, centered draft canvas matching modern coding
// workspaces: a single heading, quiet inline project and agent pills hugging
// the top edge of one rounded prompt card, model/effort pills and Start inside
// the bottom bar of that card, and at most one expanded picker menu at a time.
func (m *Model) newSessionPage() {
	tablet := isTabletWidth()
	ui.Column().Label(AgentNewSessionSheetLabel).Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(m.tok(app.TokenBgCanvas)),
		s.Position(s.Relative),
	).Children(func() {
		// Top-right monochrome close button pinned outside the scroll container.
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 14, 0, 14), s.Justify(s.End)).Children(func() {
			closeBtn := ui.Button("").Label("Cancel new session").Style(
				s.Width(38), s.Height(38), s.Padding(0), s.Radius(19),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(m.tok(app.TokenBgSurface)),
				s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
				s.Cursor(s.CursorPointer),
			).Disabled(m.newSession.busy.Get).OnClick(m.cancelNewSession)
			closeBtn.Children(func() {
				m.minimalCloseGlyph(14, app.TokenTextSecondary)
			})
		})

		if tablet {
			ui.ScrollView().Label("New session page").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill), s.Grow(1), s.MinHeight(s.Fill),
					s.Align(s.Center), s.Justify(s.Center), s.Padding(8, 20, 24, 20),
				).Children(func() {
					ui.Column().Style(
						s.Width(s.Fill), s.MaxWidth(640), s.Gap(12), s.Align(s.Center),
					).Children(func() {
						m.newSessionHeading()
						ui.Box().Style(s.Height(6))
						m.newSessionStatusArea()
						m.newSessionContextPills()
						m.newSessionComposerCard()
					})
				})
			})
			m.newSessionBottomSheet()
			return
		}

		// Phone layout: greeting floats in open center while pills and composer
		// dock right at the bottom thumb zone.
		ui.Column().Label("New session page").Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Align(s.Center), s.Justify(s.Center), s.Padding(8, 24, 8, 24),
			).Children(func() {
				m.newSessionHeading()
			})
			ui.Column().Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(0, 14, 16, 14), s.Gap(10),
			).Children(func() {
				m.newSessionStatusArea()
				m.newSessionContextPills()
				m.newSessionComposerCard()
			})
		})
		m.newSessionBottomSheet()
	})
}

func (m *Model) minimalCloseGlyph(size float32, token app.Token) {
	m.genuiGlyph(size, token, func(p *ui.Painter, r ui.Rect, color s.Color) {
		pad := float32(2)
		var path ui.Path
		path.MoveTo(r.X+pad, r.Y+pad)
		path.LineTo(r.X+r.W-pad, r.Y+r.H-pad)
		path.MoveTo(r.X+r.W-pad, r.Y+pad)
		path.LineTo(r.X+pad, r.Y+r.H-pad)
		p.StrokePath(&path, 1.75, color)
	})
}

func (m *Model) minimalChevronDownGlyph(size float32, token app.Token) {
	m.genuiGlyph(size, token, func(p *ui.Painter, r ui.Rect, color s.Color) {
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		hw := r.W * 0.30
		hh := r.H * 0.16
		var path ui.Path
		path.MoveTo(cx-hw, cy-hh)
		path.LineTo(cx, cy+hh)
		path.LineTo(cx+hw, cy-hh)
		p.StrokePath(&path, 1.6, color)
	})
}

func (m *Model) minimalUpArrowGlyph(size float32, token app.Token) {
	m.genuiGlyph(size, token, func(p *ui.Painter, r ui.Rect, color s.Color) {
		cx := r.X + r.W/2
		top := r.Y + r.H*0.20
		bot := r.Y + r.H*0.80
		hw := r.W * 0.28
		var path ui.Path
		path.MoveTo(cx, bot)
		path.LineTo(cx, top)
		path.MoveTo(cx-hw, top+r.H*0.26)
		path.LineTo(cx, top)
		path.LineTo(cx+hw, top+r.H*0.26)
		p.StrokePath(&path, 2.0, color)
	})
}

func (m *Model) newSessionHeading() {
	headingSize := float32(26)
	if isTabletWidth() {
		headingSize = 28
	}
	ui.Column().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(AgentNewSessionTitle).Style(
			s.FontSize(headingSize), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextPrimary)),
		)
		ui.Text(AgentNewSessionHelp).Style(
			s.FontSize(13), s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

func (m *Model) newSessionContextPills() {
	tablet := isTabletWidth()
	ui.Row().Style(s.Width(s.Fill), s.Padding(0), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Dynamic(func() {
			m.rev.Get()
			if tablet {
				m.newSessionInlineTrigger("project", "folder", m.activeProjectName(), "Choose project")
				return
			}
			m.newSessionChip("project", "folder", m.activeProjectName(), "Choose project")
			m.newSessionChip("agent", "bot", m.activeAgentName(), "Choose agent")
		})
	})
}

func (m *Model) newSessionInlineTrigger(menu, icon, text, label string) {
	chip := ui.Row().Role(ui.RoleButton).Label(label).Style(
		s.MinHeight(28), s.Padding(0, 6, 0, 0), s.Gap(6), s.Radius(mobileCornerControl),
		s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		if m.newSession.busy.Peek() {
			return
		}
		if m.newSession.openMenu.Peek() == menu {
			m.newSession.openMenu.Set("")
		} else {
			m.newSession.openMenu.Set(menu)
		}
		m.bump()
	})
	chip.Children(func() {
		if menu == "agent" {
			m.agentLogoView(m.newSession.agent.Peek(), 14, app.TokenTextSecondary)
		} else if icon != "" {
			m.jellyIconView(icon, 14)
		}
		ui.Text(text).Style(s.FontSize(12), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextSecondary)))
		m.minimalChevronDownGlyph(11, app.TokenTextMuted)
	})
}

func (m *Model) newSessionComposerCard() {
	tablet := isTabletWidth()
	minFieldH := float32(44)
	if tablet {
		minFieldH = 56
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(12, 16, 10, 16), s.Gap(8),
		s.Radius(20),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.TextInput(m.newSession.title).
			Placeholder(AgentTitlePlaceholder).
			Style(
				s.Width(s.Fill), s.MinHeight(minFieldH),
				s.Background(s.Transparent), s.BorderWidth(0),
				s.FontSize(15), s.TextColor(m.tok(app.TokenTextPrimary)),
			).
			Label(AgentTitleFieldLabel)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Dynamic(func() {
					m.rev.Get()
					if tablet {
						m.newSessionInlineTrigger("agent", "bot", m.activeAgentName(), "Choose agent")
						m.newSessionTabletOptionTriggers()
						return
					}
					m.newSessionOptionChips()
				})
			})
			disabled := func() bool {
				m.rev.Get()
				return m.newSession.loading || m.newSession.busy.Get() || !projectListed(m.ctl.Agent().Projects(), m.newSession.project.Get())
			}
			labelFn := func() string {
				if m.newSession.busy.Get() {
					return AgentCreatingLabel
				}
				return AgentCreateActionLabel
			}
			btn := ui.Button("").
				Label(labelFn).
				Disabled(disabled).
				Style(
					s.Width(32), s.Height(32), s.Padding(0), s.Radius(16), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(m.tok(app.TokenAccentHoney)),
					s.BorderWidth(0), s.Cursor(s.CursorPointer),
				).
				OnClick(m.createSession)
			btn.Children(func() {
				m.minimalUpArrowGlyph(15, app.TokenBgRail)
			})
		})
	})
}

func (m *Model) newSessionTabletOptionTriggers() {
	if m.newSession.loading || m.newSession.unsupported {
		return
	}
	if model, ok := m.sessionOption(app.SessionOptionModel); ok {
		m.newSessionInlineTrigger("model", "", choiceDisplayName(model, m.newSession.model.Peek(), AgentModelLabel), "Choose model")
	}
	if effort, ok := m.sessionOption(app.SessionOptionThoughtLevel); ok {
		m.newSessionInlineTrigger("effort", "", choiceDisplayName(effort, m.newSession.effort.Peek(), AgentEffortLabel), "Choose reasoning effort")
	}
}

func (m *Model) newSessionChip(menu, icon, text, label string) {
	open := m.newSession.openMenu.Get() == menu
	chip := ui.Row().Role(ui.RoleButton).Label(label).Style(
		s.MinHeight(32), s.Padding(0, 9), s.Gap(5), s.Radius(mobileCornerPill),
		s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if open {
				return m.selectionFill()
			}
			return m.tok(app.TokenBgSurface)()
		}),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).OnClick(func() {
		if m.newSession.busy.Peek() {
			return
		}
		if m.newSession.openMenu.Peek() == menu {
			m.newSession.openMenu.Set("")
		} else {
			m.newSession.openMenu.Set(menu)
		}
		m.bump()
	})
	chip.Children(func() {
		if menu == "agent" {
			m.agentLogoView(m.newSession.agent.Peek(), 13, app.TokenTextSecondary)
		} else if icon != "" {
			m.jellyIconView(icon, 13)
		}
		ui.Text(text).Style(s.FontSize(12), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextSecondary)))
		m.minimalChevronDownGlyph(11, app.TokenTextMuted)
	})
}

func (m *Model) newSessionOptionChips() {
	if m.newSession.loading || m.newSession.unsupported {
		return
	}
	model, hasModel := m.sessionOption(app.SessionOptionModel)
	effort, hasEffort := m.sessionOption(app.SessionOptionThoughtLevel)
	if !hasModel && !hasEffort {
		return
	}
	if hasModel {
		text := choiceDisplayName(model, m.newSession.model.Peek(), AgentModelLabel)
		if hasEffort {
			text += " · " + choiceDisplayName(effort, m.newSession.effort.Peek(), AgentEffortLabel)
		}
		m.newSessionChip("model", "sparkles", text, "Choose model")
		return
	}
	m.newSessionChip("effort", "", choiceDisplayName(effort, m.newSession.effort.Peek(), AgentEffortLabel), "Choose reasoning effort")
}

func choiceDisplayName(option app.SessionOption, value, fallback string) string {
	if choice, ok := option.Choice(value); ok {
		return choice.Name
	}
	if choice, ok := option.Choice(option.Current); ok {
		return choice.Name
	}
	return fallback
}

func (m *Model) activeProjectName() string {
	picked := m.newSession.project.Peek()
	for _, project := range m.ctl.Agent().Projects() {
		if project.ID == picked {
			return project.Name
		}
	}
	return AgentProjectLabel
}

func (m *Model) activeAgentName() string {
	picked := m.newSession.agent.Peek()
	if picked == "" {
		return AgentDefaultAgentLabel
	}
	for _, agent := range m.ctl.Agent().InstalledAgents() {
		if agent.ID == picked {
			return agent.Name
		}
	}
	return picked
}

func (m *Model) newSessionBottomSheet() {
	ui.Dynamic(func() {
		m.rev.Get()
		menu := m.newSession.openMenu.Get()
		if menu == "" {
			return
		}
		title := "Select model"
		switch menu {
		case "project":
			title = AgentProjectLabel
		case "agent":
			title = AgentAgentLabel
		case "effort":
			title = AgentEffortLabel
		}
		tablet := isTabletWidth()
		// Full-screen dimmed backdrop so the sheet floats cleanly over the
		// draft page without shifting the heading or composer behind it.
		ui.Column().Label("Session option menu").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Background(s.Hex("#08060D").Alpha(0.58)),
			s.Justify(s.End), s.Align(s.Center),
		).Children(func() {
			// Tapping the scrim dismisses the sheet.
			ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(40)).OnClick(func() {
				m.newSession.openMenu.Set("")
				m.bump()
			})
			maxW := s.Length(s.Fill)
			radius := float32(26)
			if tablet {
				maxW = 460
			}
			ui.Column().Style(
				s.Width(s.Fill), s.MaxWidth(maxW), s.NoShrink(true),
				s.Padding(10, 16, 20, 16), s.Gap(14),
				s.Radius(radius, radius, 0, 0),
				s.Background(m.tok(app.TokenBgElevated)),
				s.BorderWidth(1, 1, 0, 1), s.BorderColor(m.tok(app.TokenBorderDefault)),
				m.mobileCardShadow(),
			).Children(func() {
				// Grabber pill.
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
					ui.Box().Style(s.Width(38), s.Height(4), s.Radius(2), s.Background(m.tok(app.TokenBorderDefault)))
				})
				// Header row: round monochrome close button + centered title.
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					closeSheet := ui.Button("").Label("Close option menu").Style(
						s.Width(34), s.Height(34), s.Padding(0), s.Radius(17),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(m.tok(app.TokenBgSurface)),
						s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
						s.Cursor(s.CursorPointer),
					).OnClick(func() {
						m.newSession.openMenu.Set("")
						m.bump()
					})
					closeSheet.Children(func() {
						m.minimalCloseGlyph(13, app.TokenTextPrimary)
					})
					ui.Text(title).Style(
						s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextPrimary)),
					)
					ui.Box().Style(s.Width(34), s.Height(34))
				})
				// Scrollable grouped list card.
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill), s.Radius(16), s.Overflow(s.Clip),
							s.Background(m.tok(app.TokenBgSurface)),
							s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
						).Children(func() {
							switch menu {
							case "project":
								m.projectChoices()
							case "agent":
								m.agentChoices()
							case "model":
								if model, ok := m.sessionOption(app.SessionOptionModel); ok {
									m.newSessionOptionChoices(model, "New session model ", m.newSession.model)
								}
							case "effort":
								if effort, ok := m.sessionOption(app.SessionOptionThoughtLevel); ok {
									m.newSessionOptionChoices(effort, "New session effort ", m.newSession.effort)
								}
							}
						})
						if menu == "model" {
							if effort, ok := m.sessionOption(app.SessionOptionThoughtLevel); ok {
								m.newSessionEffortRow(effort)
							}
						}
					})
				})
			})
		})
	})
}

func (m *Model) newSessionEffortRow(effort app.SessionOption) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Radius(16),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text(AgentEffortLabel).Style(
				s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextPrimary)),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				for _, choice := range effort.Choices {
					value := choice.Value
					name := choice.Name
					selected := m.newSession.effort.Peek() == value
					pill := ui.Row().Role(ui.RoleButton).Label("New session effort "+name).Style(
						s.MinHeight(30), s.Padding(0, 12), s.Radius(mobileCornerPill),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							if selected {
								return m.selectionFill()
							}
							return m.tok(app.TokenBgElevated)()
						}),
						s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
					).OnClick(func() {
						if m.newSession.busy.Peek() {
							return
						}
						m.newSession.effort.Set(value)
						m.bump()
					})
					pill.Checked(selected)
					pill.Children(func() {
						ink := app.TokenTextSecondary
						if selected {
							ink = app.TokenTextPrimary
						}
						ui.Text(name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(ink)))
					})
				}
			})
		})
	})
}

func (m *Model) newSessionStatusArea() {
	ui.Dynamic(func() {
		m.rev.Get()
		if len(m.ctl.Agent().Projects()) == 0 {
			ui.Text(AgentNoProjectsHint).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		if errText := m.newSession.err.Get(); errText != "" {
			ui.Text(errText).Style(s.FontSize(13), s.MaxLines(3), s.TextColor(m.dangerInk))
		}
		if m.newSession.loading {
			ui.Text(AgentOptionsLoadingNotice).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		if m.newSession.history {
			ui.Text("Previously used in this project").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		if m.newSession.unsupported {
			ui.Text(AgentOptionsUnsupportedNotice).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			if m.newSession.agent.Get() != "" {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
					m.manualSessionOption("Model ID", m.newSession.model)
					m.manualSessionOption("Reasoning effort ID", m.newSession.effort)
				})
			}
			return
		}
		_, hasModel := m.sessionOption(app.SessionOptionModel)
		_, hasEffort := m.sessionOption(app.SessionOptionThoughtLevel)
		if !hasModel && !hasEffort {
			ui.Text(AgentOptionsUnsupportedNotice).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		if !hasModel {
			ui.Text(AgentModelAbsentNotice).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		if !hasEffort {
			ui.Text(AgentEffortAbsentNotice).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
	})
}

// Manual values are opt-in and only for brokers without an option catalog.
func (m *Model) manualSessionOption(label string, field *ui.Signal[string]) {
	ui.TextInput(field).Placeholder(label).Label(label+" field").Style(
		s.Grow(1), s.MinWidth(140), s.MinHeight(40), s.Radius(mobileCornerPill),
	)
}

// newSessionOptionChoices draws every value one option takes, as the broker
// listed them.
func (m *Model) newSessionOptionChoices(option app.SessionOption, prefix string, target *ui.Signal[string]) {
	for _, choice := range option.Choices {
		var after func()
		if option.Category == app.SessionOptionModel && !m.newSession.history {
			after = func() { m.newSession.effort.Set(""); m.loadSessionOptions() }
		}
		m.newSessionChoiceWith(prefix+choice.Name, choice.Name, choice.Value, target, after)
	}
}

// sessionOption finds one option the broker listed for the page.
func (m *Model) sessionOption(category string) (app.SessionOption, bool) {
	for _, option := range m.newSession.offered {
		if option.Category == category && len(option.Choices) > 0 {
			return option, true
		}
	}
	return app.SessionOption{}, false
}

// sessionOptionPicks are the values the page picked for the options of a
// session, by option id.
func (m *Model) sessionOptionPicks() map[string]string {
	picks := map[string]string{}
	if model := strings.TrimSpace(m.newSession.model.Peek()); model != "" {
		if opt, ok := m.sessionOption(app.SessionOptionModel); ok {
			picks[opt.ID] = model
		}
	}
	if effort := strings.TrimSpace(m.newSession.effort.Peek()); effort != "" {
		if opt, ok := m.sessionOption(app.SessionOptionThoughtLevel); ok {
			picks[opt.ID] = effort
		}
	}
	return picks
}

// loadSessionOptions asks the broker what the agent offers in the project the
// page names. Only the answer to the last question shows: a slow answer about a
// project or an agent that was picked before is dropped with the number it was
// asked with.
func (m *Model) loadSessionOptions() {
	asked := m.newSession.asked + 1
	m.newSession.asked = asked
	m.newSession.history = false
	m.newSession.err.Set("")
	run := m.opts.AgentOptions
	project := strings.TrimSpace(m.newSession.project.Peek())
	if run == nil || project == "" {
		m.newSession.loading = false
		m.newSession.unsupported = true
		m.newSession.offered = nil
		return
	}
	m.newSession.unsupported = false
	m.newSession.loading = true
	req := app.SessionOptionsRequest{
		Agent:     strings.TrimSpace(m.newSession.agent.Peek()),
		ProjectID: project,
		Options:   m.sessionOptionPicks(),
	}
	m.opts.Async(func() {
		offered, err := run(context.Background(), req)
		m.onUI(func() {
			if m.newSession.asked != asked {
				// A newer question is out, or the page was closed and opened
				// again: this answer belongs to a page nobody is looking at.
				return
			}
			m.newSession.loading = false
			switch {
			case err == nil:
				m.newSession.unsupported = false
				m.takeSessionOptions(offered)
			case errors.Is(err, app.ErrAgentOptionsUnsupported) || isMethodNotFound(err):
				prior := previousSessionOptions(m.ctl.Agent().Sessions(), req)
				m.newSession.history = len(prior) > 0
				m.newSession.unsupported = len(prior) == 0
				m.takeSessionOptions(prior)
			default:
				m.newSession.offered = nil
				m.newSession.err.Set(AgentOptionsFailedNotice)
			}
			m.bump()
		})
	})
}

// takeSessionOptions shows what the broker listed, keeps a pick the agent still
// offers and drops one it no longer does, so a model this project does not have
// never reaches session.create.
func (m *Model) takeSessionOptions(offered []app.SessionOption) {
	m.newSession.offered = offered
	for _, pick := range []struct {
		category string
		target   *ui.Signal[string]
	}{
		{app.SessionOptionModel, m.newSession.model},
		{app.SessionOptionThoughtLevel, m.newSession.effort},
	} {
		option, ok := m.sessionOption(pick.category)
		if !ok {
			pick.target.Set("")
			continue
		}
		if picked := pick.target.Peek(); picked != "" {
			if _, has := option.Choice(picked); !has {
				pick.target.Set("")
			}
			continue
		}
		// The agent says which value it uses now: the page shows that one
		// picked, so what the operator confirms is what the broker listed.
		if current, has := option.Choice(option.Current); has {
			pick.target.Set(current.Value)
		}
	}
}

// refreshSessionOptions drops the picks that belong to the project or the agent
// that was picked before, and asks about the one picked now.
func (m *Model) refreshSessionOptions() {
	m.newSession.model.Set("")
	m.newSession.effort.Set("")
	m.newSession.offered = nil
	m.loadSessionOptions()
}

// projectChoices are the projects registered on the computer the broker runs
// on. A phone opens a session in one of them and in nothing else.
func (m *Model) projectChoices() {
	projects := m.ctl.Agent().Projects()
	if len(projects) == 0 {
		ui.Text(AgentNoProjectsHint).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		return
	}
	for _, project := range projects {
		m.newSessionChoiceWith("New session project "+project.Name, project.Name, project.ID, m.newSession.project, m.refreshSessionOptions)
	}
}

// agentChoices are the coding agents the computer has installed, with the
// default agent of the broker first. A phone can not install one, so an agent
// the computer does not have is not offered.
func (m *Model) agentChoices() {
	m.newSessionChoiceWithIcon("New session agent "+AgentDefaultAgentLabel, AgentDefaultAgentLabel, "", "", m.newSession.agent, m.refreshSessionOptions)
	for _, agent := range m.ctl.Agent().InstalledAgents() {
		logoID := inferMobileAgentLogoID(agent.ID, agent.Name)
		m.newSessionChoiceWithIcon("New session agent "+agent.Name, agent.Name, logoID, agent.ID, m.newSession.agent, m.refreshSessionOptions)
	}
}

// newSessionChoiceWith draws one option inside the active dropdown panel,
// collapses the menu once picked, and runs after when a pick updates dependent options.
func (m *Model) newSessionChoiceWith(label, text, value string, target *ui.Signal[string], after func()) {
	m.newSessionChoiceWithIcon(label, text, "", value, target, after)
}

func (m *Model) newSessionChoiceWithIcon(label, text, logoID, value string, target *ui.Signal[string], after func()) {
	selected := target.Peek() == value
	row := ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(46), s.Padding(10, 14), s.Gap(10), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Background(func() s.Color {
			if selected {
				return m.selectionFill()
			}
			return s.Transparent
		}),
		s.Cursor(s.CursorPointer),
	).Label(label)
	row.Checked(selected)
	row.Children(func() {
		if target == m.newSession.agent {
			m.agentLogoView(logoID, 18, app.TokenTextPrimary)
		}
		ui.Text(text).Style(s.FontSize(14), s.TextColor(m.tok(app.TokenTextPrimary)), s.MaxLines(2), s.Grow(1))
		if selected {
			m.jellyIconView("check", 14)
		}
	})
	row.OnClick(func() {
		if m.newSession.busy.Peek() {
			return
		}
		target.Set(value)
		m.newSession.openMenu.Set("")
		if after != nil {
			after()
		}
		m.bump()
	})
}

// cancelNewSession leaves the page without opening anything: what was picked
// before it opened comes back, and a question that is still out is dropped.
func (m *Model) cancelNewSession() {
	if m.newSession.busy.Peek() {
		return
	}
	m.newSession.asked++
	before := m.newSession.before
	m.newSession.openMenu.Set("")
	m.newSession.open.Set(false)
	m.newSession.loading = false
	m.newSession.unsupported = false
	m.newSession.offered = nil
	m.newSession.err.Set("")
	m.newSession.busy.Set(false)
	m.newSession.project.Set(before.project)
	m.newSession.agent.Set(before.agent)
	m.newSession.model.Set(before.model)
	m.newSession.effort.Set(before.effort)
	m.newSession.title.Set(before.title)
	m.bump()
}

// createSession asks the host to open the session the page describes. The page
// keeps the operator's title and says why when the broker refuses, and the
// conversation that was opened is shown once it stands.
func (m *Model) createSession() {
	run := m.opts.CreateSession
	if run == nil || m.newSession.loading || m.newSession.busy.Peek() {
		return
	}
	req := app.CreateRequest{
		ProjectID: strings.TrimSpace(m.newSession.project.Peek()),
		Title:     strings.TrimSpace(m.newSession.title.Peek()),
		Agent:     strings.TrimSpace(m.newSession.agent.Peek()),
	}
	if req.ProjectID == "" {
		m.newSession.err.Set(AgentMissingProjectNotice)
		return
	}
	if _, err := m.ctl.Agent().CreateSession(req.ProjectID, req.Title, req.Agent); err != nil {
		m.newSession.err.Set(agentErrorNotice(err, AgentCreateFailedNotice))
		return
	}
	// Only the values the agent offered go with the session: a pick it does
	// not list any more never reaches the broker.
	req.Options = app.PickedOptions(m.newSession.offered, m.sessionOptionPicks())
	if m.newSession.unsupported && req.Agent != "" {
		for key, value := range map[string]string{app.SessionOptionModel: m.newSession.model.Peek(), app.SessionOptionThoughtLevel: m.newSession.effort.Peek()} {
			if value = strings.TrimSpace(value); value != "" {
				if req.Options == nil {
					req.Options = map[string]string{}
				}
				req.Options[key] = value
			}
		}
	}
	m.newSession.err.Set("")
	m.newSession.busy.Set(true)
	m.opts.Async(func() {
		created, err := run(context.Background(), req)
		m.onUI(func() {
			m.newSession.busy.Set(false)
			if err != nil {
				m.newSession.err.Set(agentErrorNotice(err, AgentCreateFailedNotice))
				return
			}
			m.newSession.err.Set("")
			m.newSession.title.Set("")
			m.newSession.model.Set("")
			m.newSession.effort.Set("")
			m.newSession.asked++
			m.newSession.offered = nil
			m.newSession.open.Set(false)
			if created.ID != "" {
				m.selectSession(created.ID)
			}
			m.bump()
		})
	})
}

// agentComposer is the message input of the Agent tab. It sits above the tab
// bar and outside the transcript, so the keyboard never covers the line the
// operator is writing.
func (m *Model) agentComposer() {
	if m.opts.SendMessage == nil {
		return
	}
	ui.DynamicOn(m.tab.Get, func(i int) {
		if tabAt(i) != app.TabAgent {
			return
		}
		m.composerBar()
	})
}

// composerBar draws the input and the send button, and says why the composer
// can not send when it can not. With no conversation open there is nothing to
// write to and the stage already asks for a session, so the bar stays away
// instead of drawing a dead input and a second hint. The draft lives in the
// composer, so it comes back with the session.
func (m *Model) composerBar() {
	ui.Show(func() bool {
		m.rev.Get()
		return m.ctl.Agent().SelectedSessionID() != ""
	}, func() {
		m.composerField()
	})
}

// composerField is the line the operator writes in, with the reason it can not
// send above it.
func (m *Model) composerField() {
	size := ui.Current().Size()
	ui.Column().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(6),
		s.Background(m.tok(app.TokenBgRail)),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Show(func() bool {
			m.rev.Get()
			m.link.Get()
			return m.composerHint() != ""
		}, func() {
			ui.Text(func() string {
				m.rev.Get()
				m.link.Get()
				return m.composerHint()
			}).Style(s.FontSize(11), s.MaxLines(2), s.TextColor(m.tok(app.TokenTextMuted)))
		})
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(3, 4, 3, 8), s.Radius(24), s.Background(m.tok(app.TokenBgSurface)), s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if size.Get().Width >= tabletMinWidth {
					return s.Of(s.MaxWidth(tabletComposerWidth), s.AlignSelf(s.Center))
				}
				return s.Of()
			}),
		).Children(func() {
			ui.TextInput(m.composer.text).
				Placeholder(AgentComposerPlaceholder).
				ReadOnly(func() bool {
					m.rev.Get()
					m.link.Get()
					return !m.composerReady()
				}).
				OnSubmit(m.sendMessage).
				Style(s.Grow(1), s.MinWidth(0), s.MinHeight(44), s.BorderWidth(0), s.Padding(0, 8), s.Background(s.Transparent)).
				Label(AgentComposerLabel)
			ui.Show(func() bool {
				m.rev.Get()
				m.link.Get()
				return m.steerAvailable()
			}, func() {
				ui.Button(AgentSteerLabel).Label(AgentSteerActionLabel).Style(
					s.Height(36), s.Padding(0, 10), s.Radius(18), s.NoShrink(true), s.FontSize(12), s.FontWeight(s.Semibold),
					s.Background(m.tint(app.TokenAccentHoney, 0.16)), s.TextColor(m.tok(app.TokenTextPrimary)),
					s.BorderWidth(0), mobileJellyTap(),
				).OnClick(m.steerMessage)
			})
			ui.Dynamic(func() {
				m.rev.Get()
				if isTabletWidth() || m.opts.Stop == nil {
					return
				}
				session, ok := m.ctl.Agent().SelectedSession()
				if !ok {
					return
				}
				state, hasState := m.ctl.Agent().State()
				busy := session.Running
				if hasState && state.SessionID == session.ID {
					busy = state.Busy()
				}
				if !busy {
					return
				}
				ui.Button("").Label(AgentStopActionLabel).Style(
					s.Width(44), s.Height(44), s.Radius(22), s.Padding(0), s.BorderWidth(0),
					s.Background(s.Transparent), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					mobileJellyPress(),
				).OnClick(func() {
					m.stopSession(session.ID)
				}).Children(func() {
					m.jellyIconView("stop", 26)
				})
			})
			m.sendButton()
		})
	})
}

// sendButton draws the button that sends the message the operator wrote. While
// the broker is taking the last one it says so and takes no second tap.
func (m *Model) sendButton() {
	label := func() string {
		m.rev.Get()
		if m.ctl.Agent().Sending(m.ctl.Agent().SelectedSessionID()) {
			return AgentSendingLabel
		}
		return AgentSendActionLabel
	}
	ui.Button("").Label(label).
		Disabled(func() bool {
			m.rev.Get()
			m.link.Get()
			return !m.composerReady()
		}).
		Style(s.Width(44), s.Height(44), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.Align(s.Center), s.Justify(s.Center)).
		OnClick(m.sendMessage).Children(func() {
		ui.Dynamic(func() {
			if label() == AgentSendingLabel {
				m.jellyIconView("reload", 24)
			} else {
				m.jellyIconView("send", 32)
			}
		})
	})
}

// composerHint explains a composer that can not send right now, empty while it
// can. A composer with no conversation open is not drawn at all, so only the
// down link has a reason to name here.
func (m *Model) composerHint() string {
	if !m.link.Peek().Online {
		return AgentOfflineHint
	}
	return ""
}

// composerReady reports whether the composer can send right now: a conversation
// is open, the broker is connected and the last message has left the phone.
func (m *Model) composerReady() bool {
	sessionID := m.ctl.Agent().SelectedSessionID()
	if sessionID == "" || !m.link.Peek().Online {
		return false
	}
	return !m.ctl.Agent().Sending(sessionID)
}

// sendMessage hands the message the operator wrote to the host and clears the
// input. A message the host could not send comes back into the field, so it
// never has to be typed again, and the notice bar says what happened.
func (m *Model) sendMessage() {
	run := m.opts.SendMessage
	if run == nil || !m.composerReady() {
		return
	}
	req := app.SendRequest{
		SessionID: m.ctl.Agent().SelectedSessionID(),
		Text:      strings.TrimSpace(m.composer.text.Peek()),
	}
	if _, err := m.ctl.Agent().Send(req.SessionID, req.Text); err != nil {
		m.notice.Set(agentErrorNotice(err, AgentSendFailedNotice))
		return
	}
	m.composer.text.Set("")
	m.opts.Async(func() {
		err := run(context.Background(), req)
		m.onUI(func() {
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentSendFailedNotice))
				if m.ctl.Agent().SelectedSessionID() != req.SessionID {
					if m.composer.drafts[req.SessionID] == "" {
						m.composer.drafts[req.SessionID] = req.Text
					}
				} else if strings.TrimSpace(m.composer.text.Peek()) == "" {
					m.composer.text.Set(req.Text)
				}
			}
			m.bump()
		})
	})
}

// steerAvailable reports whether the composer offers the steer action right
// now: the agent is working and the draft carries words it can take.
func (m *Model) steerAvailable() bool {
	if m.opts.Steer == nil || !m.composerReady() {
		return false
	}
	_, err := m.ctl.Agent().Steer(m.ctl.Agent().SelectedSessionID(), m.composer.text.Peek())
	return err == nil
}

// steerMessage hands the draft to the running turn without stopping it. A
// broker that predates session.steer answers method-not-found, which degrades
// to sending the text as a normal message so nothing typed is lost.
func (m *Model) steerMessage() {
	run := m.opts.Steer
	if run == nil || !m.composerReady() {
		return
	}
	sessionID := m.ctl.Agent().SelectedSessionID()
	text := strings.TrimSpace(m.composer.text.Peek())
	req, err := m.ctl.Agent().Steer(sessionID, text)
	if err != nil {
		m.notice.Set(agentErrorNotice(err, AgentSteerFailedNotice))
		return
	}
	m.composer.text.Set("")
	pendingID := m.ctl.Agent().BeginSend(app.SendRequest{SessionID: req.SessionID, Text: req.Text})
	m.bump()
	m.opts.Async(func() {
		err := run(context.Background(), req)
		m.onUI(func() {
			switch {
			case err == nil:
				m.ctl.Agent().AbortSend(req.SessionID, pendingID)
				m.notice.Set(AgentSteerSentNotice)
			case isMethodNotFound(err):
				m.ctl.Agent().AbortSend(req.SessionID, pendingID)
				m.notice.Set(AgentSteerFallbackNotice)
				m.fallbackSendMessage(req)
			default:
				m.ctl.Agent().AbortSend(req.SessionID, pendingID)
				m.notice.Set(agentErrorNotice(err, AgentSteerFailedNotice))
				m.restoreComposerText(req.SessionID, req.Text)
			}
			m.bump()
		})
	})
}

// fallbackSendMessage sends the steer text as a normal message when the broker
// does not know session.steer yet.
func (m *Model) fallbackSendMessage(req app.SteerRequest) {
	run := m.opts.SendMessage
	if run == nil {
		m.restoreComposerText(req.SessionID, req.Text)
		return
	}
	pendingID := m.ctl.Agent().BeginSend(app.SendRequest{SessionID: req.SessionID, Text: req.Text})
	m.bump()
	m.opts.Async(func() {
		err := run(context.Background(), app.SendRequest{SessionID: req.SessionID, Text: req.Text})
		m.onUI(func() {
			if err != nil {
				m.ctl.Agent().AbortSend(req.SessionID, pendingID)
				m.notice.Set(agentErrorNotice(err, AgentSendFailedNotice))
				m.restoreComposerText(req.SessionID, req.Text)
			}
			m.bump()
		})
	})
}

// restoreComposerText puts the text of a steer message that failed back into
// the field, so it never has to be typed again.
func (m *Model) restoreComposerText(sessionID, text string) {
	if m.ctl.Agent().SelectedSessionID() != sessionID {
		if m.composer.drafts[sessionID] == "" {
			m.composer.drafts[sessionID] = text
		}
		return
	}
	if strings.TrimSpace(m.composer.text.Peek()) == "" {
		m.composer.text.Set(text)
	}
}

// isMethodNotFound reports whether the broker answered method-not-found, the
// way a daemon that predates a method does.
func isMethodNotFound(err error) bool {
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == client.CodeMethodNotFound
}

// projectListed reports whether id names one of projects.
func projectListed(projects []app.ProjectOption, id string) bool {
	if id == "" {
		return false
	}
	for _, project := range projects {
		if project.ID == id {
			return true
		}
	}
	return false
}

// agentInstalled reports whether id names one of the installed agents.
func agentInstalled(agents []app.AgentOption, id string) bool {
	for _, agent := range agents {
		if agent.ID == id {
			return true
		}
	}
	return false
}

// selectSession asks the host to open one session in the controller.
func (m *Model) selectSession(sessionID string) {
	m.sessionsExpanded = false
	run := m.opts.SelectSession
	if run == nil {
		return
	}
	m.opts.Async(func() {
		err := run(context.Background(), sessionID)
		m.onUI(func() {
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentSelectFailedNotice))
			}
			m.bump()
		})
	})
}

// answerQuestion sends the operator's answer to the agent through the host.
func (m *Model) answerQuestion(sessionID, permissionID, choiceID string) {
	run := m.opts.Answer
	if run == nil {
		return
	}
	req := app.AnswerRequest{SessionID: sessionID, PermissionID: permissionID, ChoiceID: choiceID}
	m.opts.Async(func() {
		err := run(context.Background(), req)
		m.onUI(func() {
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentAnswerFailedNotice))
			}
			m.bump()
		})
	})
}

// stopSession asks the host to stop the running turn of a session.
func (m *Model) stopSession(sessionID string) {
	run := m.opts.Stop
	if run == nil {
		return
	}
	req := app.StopRequest{SessionID: sessionID}
	m.opts.Async(func() {
		err := run(context.Background(), req)
		m.onUI(func() {
			if err != nil {
				m.notice.Set(agentErrorNotice(err, AgentStopFailedNotice))
			}
			m.bump()
		})
	})
}

// agentErrorNotice turns an Agent tab error into the line the notice bar
// shows. The errors of internal/app name what the operator can do; anything
// else falls back to the fixed line of the action.
func agentErrorNotice(err error, fallback string) string {
	switch {
	case errors.Is(err, app.ErrUnknownSession):
		return AgentUnknownSessionNotice
	case errors.Is(err, app.ErrNoQuestion):
		return AgentNoQuestionNotice
	case errors.Is(err, app.ErrUnknownChoice):
		return AgentUnknownChoiceNotice
	case errors.Is(err, app.ErrAgentNotRunning):
		return AgentNotRunningNotice
	case errors.Is(err, app.ErrUnknownProject):
		return AgentUnknownProjectNotice
	case errors.Is(err, app.ErrUnknownAgent):
		return AgentUnknownAgentNotice
	case errors.Is(err, app.ErrMissingTitle):
		return AgentMissingTitleNotice
	case errors.Is(err, app.ErrEmptyMessage):
		return AgentEmptyMessageNotice
	default:
		return fallback
	}
}

// A paired gateway may restrict live probes to the desktop. Offer only values
// already visible in this project's default-account conversations, never infer
// the identity of an unspecified agent or auto-select a historical value.
func previousSessionOptions(sessions []client.Session, req app.SessionOptionsRequest) []app.SessionOption {
	if req.Agent == "" || req.ProjectID == "" {
		return nil
	}
	var options []app.SessionOption
	for _, id := range []string{app.SessionOptionModel, app.SessionOptionThoughtLevel} {
		option := app.SessionOption{ID: id, Category: id}
		for _, session := range sessions {
			if session.ProjectID != req.ProjectID || session.Agent != req.Agent || session.Account != "" || session.BotID != "" {
				continue
			}
			v := strings.TrimSpace(session.Options[id])
			if _, ok := option.Choice(v); v != "" && !ok {
				option.Choices = append(option.Choices, app.SessionOptionChoice{Value: v, Name: v})
			}
		}
		if len(option.Choices) > 0 {
			options = append(options, option)
		}
	}
	return options
}
