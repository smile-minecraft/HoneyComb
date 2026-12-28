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
	AgentEmptyDetail = "Sessions started on the broker appear here."
	// AgentNoSelectionHint is shown while the list has no selected session.
	AgentNoSelectionHint = "Choose a session to read its transcript."
	// AgentNoMessages is the placeholder of an empty transcript.
	AgentNoMessages = "No messages yet."
	// AgentStopLabel is the text of the stop button.
	AgentStopLabel = "Stop agent"
	// AgentStopActionLabel is the accessible label of the stop button.
	AgentStopActionLabel = "Stop the agent"
	// AgentQuestionsHeading titles the questions the agent waits on.
	AgentQuestionsHeading = "Waiting for your answer"
	// AgentTranscriptHeading titles the message transcript.
	AgentTranscriptHeading = "Transcript"
	// AgentDraftLabel marks the reply the agent is still writing.
	AgentDraftLabel = "Draft"
	// AgentOfflineLabel marks a view whose broker link is down, so a resting
	// agent and an unreachable broker never read the same.
	AgentOfflineLabel = "Offline"
	// AgentOfflineDetail explains an empty list while the broker is unreachable.
	AgentOfflineDetail = "The broker is unreachable, so the list may be out of date."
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
)

// agentView lists the agent sessions edge-to-edge on phones and renders the
// selected session transcript without nested rounded boxes.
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
		m.sectionLabel("Sessions")
		m.hairline()
		selectedID := agent.SelectedSessionID()
		for _, session := range sessions {
			state, hasState := agent.StateOf(session.ID)
			m.sessionRow(session, state, hasState, session.ID == selectedID)
		}
		session, ok := agent.SelectedSession()
		if !ok {
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
				ui.Text(AgentNoSelectionHint).Style(
					s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)),
				)
			})
			return
		}
		m.sessionDetail(session, agent)
	})
}

// agentTabletStage is the desktop Studio agent stage: the 48 DIP stage header
// with the session tally and the compact stop control, then the live state,
// the questions and the transcript of the open session in a centred measure.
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
				ui.Text(countLabel(len(sessions), "session", "sessions")).Style(
					s.FontSize(12), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
					s.TextColor(m.tok(app.TokenTextMuted)),
				)
				if hasSession {
					ui.Text(session.Title).Style(
						s.FontSize(13), s.SingleLine(true), s.MinWidth(0),
						s.TextColor(m.tok(app.TokenTextSecondary)),
					)
				}
			}, func() {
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
	})
}

// agentEmptyState draws the placeholder of the Agent tab. While the broker link
// is down it says so: an unreachable broker and an empty list are different
// things and the operator should not read one as the other.
func (m *Model) agentEmptyState() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(40, 24), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(AgentEmptyTitle).Style(s.FontSize(14), s.FontWeight(s.Semibold))
		ui.Text(AgentEmptyDetail).Style(s.FontSize(13), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextSecondary)))
		if !m.link.Get().Online {
			ui.Text(AgentOfflineDetail).Style(s.FontSize(12), s.LineHeight(1.4), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
		}
	})
}

// sessionRow draws one edge-to-edge session row aligned with the desktop
// sidebar.
func (m *Model) sessionRow(session client.Session, state client.SessionState, hasState bool, selected bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, hasState)
	row := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
		s.Width(s.Fill), s.MinHeight(48), s.Padding(10, 16), s.Gap(10), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Background(func() s.Color {
			if selected {
				return m.selectionFill()
			}
			return s.Transparent
		}),
		s.Cursor(s.CursorPointer),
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
			m.toneChip("Selected", app.TokenAccentHoney)
		}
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

// sessionDetail draws the selected session: its live state, the questions of
// its agent and its transcript.
func (m *Model) sessionDetail(session client.Session, agent *app.AgentState) {
	state, hasState := agent.State()
	if hasState && state.SessionID != session.ID {
		hasState = false
	}
	m.stateCard(session, state, hasState)
	if hasState && len(state.Permissions) > 0 {
		m.sectionLabel(AgentQuestionsHeading)
		for _, question := range state.Permissions {
			m.questionCard(session.ID, question)
		}
	}
	m.sectionLabel(AgentTranscriptHeading)
	m.hairline()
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

// stateCard shows what the agent of the selected session is doing as a clean
// edge-to-edge status strip instead of a thick rounded box.
func (m *Model) stateCard(session client.Session, state client.SessionState, hasState bool) {
	title := sessionTitle(session)
	ui.Column().Label("Agent state "+title).Style(
		s.Width(s.Fill), s.Padding(10, 16), s.Gap(6),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		status := sessionStatus(session, state, hasState)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MinWidth(0), s.Basis(0), s.Grow(1), s.MaxLines(1))
			if !m.link.Get().Online {
				m.toneChip(AgentOfflineLabel, app.TokenTextMuted)
			}
			m.toneChip(sessionStatusLabel(status), sessionStatusToken(status))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if name := sessionAgentLabel(session, state, hasState); name != "" {
				ui.Text(name).Style(
					s.Grow(1), s.MinWidth(0), s.Basis(0), s.SingleLine(true),
					s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)),
				)
			} else {
				ui.Box().Style(s.Grow(1))
			}
			// The tablet stage keeps the stop control in its 48 DIP header,
			// so the body never draws a second one.
			if isTabletWidth() {
				return
			}
			busy := session.Running
			if hasState {
				busy = state.Busy()
			}
			m.stopButton(session.ID, busy)
		})
		if hasState && state.Error != "" {
			ui.Text(state.Error).Style(s.FontSize(13), s.TextColor(m.dangerInk))
		}
		if hasState && state.Turn != nil {
			if turn := strings.TrimSpace(state.Turn.Title); turn != "" {
				ui.Text(turn).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
			}
		}
		if hasState && strings.TrimSpace(state.Draft) != "" {
			ui.Text(AgentDraftLabel).Style(
				s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextMuted)),
			)
			ui.Text(state.Draft).Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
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
	btn := ui.Button(AgentStopLabel).Label(AgentStopActionLabel).Disabled(!busy).Style(touchTarget())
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
		s.MinHeight(28), s.Padding(4, 10), s.Radius(6), s.NoShrink(true), s.FontSize(12),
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

// questionCard draws one question the agent waits on with a semantic left
// accent bar instead of a nested rounded box.
func (m *Model) questionCard(sessionID string, question client.SessionPermission) {
	title := strings.TrimSpace(question.Title)
	if title == "" {
		title = question.ID
	}
	ui.Column().Label("Agent question "+title).Style(
		s.Width(s.Fill), s.Padding(12, 16, 12, 19), s.Gap(10),
		s.Background(m.tint(app.TokenStatusReview, .06)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(3), s.Background(m.tok(app.TokenStatusReview)))
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(3))
		if detail := strings.TrimSpace(question.Detail); detail != "" {
			ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		// The tablet stage lays the choices out as one compact wrapped row of
		// natural width buttons, as the desktop Studio does, instead of three
		// full width blocks stacked on top of each other.
		compact := isTabletWidth()
		choiceButton := func(choice client.SessionPermissionChoice) {
			name := strings.TrimSpace(choice.Name)
			if name == "" {
				name = choice.ID
			}
			choiceID := choice.ID
			border := app.TokenBorderDefault
			switch choice.Kind {
			case "allow_once":
				border = app.TokenStatusReview
			case "allow_session", "allow_always":
				border = app.TokenAccentHoney
			case "deny", "deny_once", "deny_always", "reject", "reject_once", "reject_always":
				border = app.TokenSignalRed
			}
			style := []s.Attr{
				s.Background(m.tok(app.TokenBgElevated)),
				s.BorderWidth(1), s.BorderColor(m.tok(border)),
				s.TextColor(m.tok(app.TokenTextPrimary)),
			}
			if compact {
				style = append(style, s.MinHeight(32), s.Padding(0, 12), s.Radius(6), s.NoShrink(true))
			} else {
				style = append(style, s.Width(s.Fill), touchTarget(), s.Padding(8, 12))
			}
			ui.Button("").
				Label("Answer " + title + " with " + name).
				Style(style...).
				OnClick(func() {
					m.answerQuestion(sessionID, question.ID, choiceID)
				}).Children(func() { ui.Text(name).Style(s.FontSize(13), s.LineHeight(1.35), s.TextAlign(s.Center)) })
		}
		if compact {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for _, choice := range question.Choices {
					choiceButton(choice)
				}
			})
			return
		}
		for _, choice := range question.Choices {
			choiceButton(choice)
		}
	})
}

// messageRow draws one edge-to-edge transcript message aligned with the desktop
// conversation stream.
func (m *Model) messageRow(message client.SessionMessage) {
	author := strings.TrimSpace(message.Author)
	if author == "" {
		author = roleLabel(message.Role)
	}
	background := app.TokenBgCanvas
	authorColor := app.TokenAccentHoney
	switch message.Role {
	case client.SessionRoleUser:
		background = app.TokenBgSurface
		authorColor = app.TokenTextPrimary
	case client.SessionRoleSystem:
		authorColor = app.TokenTextMuted
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(6),
		s.Background(m.tok(background)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Text(author).Style(
			s.SingleLine(true), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(authorColor)),
		)
		if text := strings.TrimSpace(message.Text); text != "" {
			for _, segment := range protocol.SplitMarkdownFences(text) {
				if segment.Literal {
					ui.Text(segment.Text).Style(
						s.Width(s.Fill), s.Font("monospace"), s.FontSize(12), s.LineHeight(1.45),
						s.Padding(10), s.Radius(6), s.Background(m.tok(app.TokenBgRail)),
						s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
					)
				} else if segment.Text != "" {
					ui.Text(segment.Text).Style(s.Width(s.Fill), s.FontSize(14), s.LineHeight(1.5), s.TextColor(m.tok(app.TokenTextPrimary)))
				}
			}
		}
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

// selectSession asks the host to open one session in the controller.
func (m *Model) selectSession(sessionID string) {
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
	default:
		return fallback
	}
}
