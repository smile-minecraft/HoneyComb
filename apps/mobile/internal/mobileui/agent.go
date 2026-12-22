package mobileui

import (
	"context"
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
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

// agentView lists the agent sessions of the broker and shows the transcript
// and live state of the selected one. The questions an agent waits on are
// rendered as the answer buttons the agent itself offered, and a stop button
// reaches the daemon only while the agent is inside a turn.
func (m *Model) agentView() {
	ui.Dynamic(func() {
		m.rev.Get()
		agent := m.ctl.Agent()
		m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
		sessions := agent.Sessions()
		if len(sessions) == 0 {
			m.emptyState(AgentEmptyTitle, AgentEmptyDetail)
			return
		}
		m.sectionLabel("Sessions")
		selectedID := agent.SelectedSessionID()
		for _, session := range sessions {
			m.sessionRow(session, session.ID == selectedID)
		}
		session, ok := agent.SelectedSession()
		if !ok {
			ui.Text(AgentNoSelectionHint).Style(
				s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)),
			)
			return
		}
		m.sessionDetail(session, agent)
	})
}

// sessionRow draws one session of the list. A tap asks the host to open it.
func (m *Model) sessionRow(session client.Session, selected bool) {
	title := sessionTitle(session)
	row := ui.Row().Label("Session "+title).Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(12), s.Gap(10), s.Align(s.Center), s.Radius(10),
		s.Background(func() s.Color {
			if selected {
				return m.pal.Get().Color(app.TokenBgActive)
			}
			return m.pal.Get().Color(app.TokenBgSurface)
		}),
		s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.selectSession(session.ID)
	})
	row.Checked(selected)
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(1))
			ui.Text(sessionRowDetail(session)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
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

// sessionRowDetail is the quiet second line of a session row: the agent and
// whether the broker reports the session as running.
func sessionRowDetail(session client.Session) string {
	state := "Idle"
	if session.Running {
		state = "Running"
	}
	if agent := strings.TrimSpace(session.Agent); agent != "" {
		return agent + " / " + state
	}
	return state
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
	messages := agent.Messages()
	if len(messages) == 0 {
		ui.Text(AgentNoMessages).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		return
	}
	for _, message := range messages {
		m.messageRow(message)
	}
}

// stateCard shows what the agent of the selected session is doing, and the
// stop button that is enabled only while the agent is inside a turn.
func (m *Model) stateCard(session client.Session, state client.SessionState, hasState bool) {
	title := sessionTitle(session)
	m.card().Label("Agent state " + title).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.Grow(1), s.MaxLines(2))
			status := client.SessionStatusIdle
			if session.Running {
				status = client.SessionStatusRunning
			}
			if hasState && state.Status != "" {
				status = state.Status
			}
			m.toneChip(sessionStatusLabel(status), sessionStatusToken(status, hasState))
		})
		if name := sessionAgentLabel(session, state, hasState); name != "" {
			ui.Text(name).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		if hasState && state.Error != "" {
			ui.Text(state.Error).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenSignalRed)))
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
			ui.Text(state.Draft).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		m.stopButton(session.ID, hasState && state.Busy())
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

// sessionStatusToken colours a status chip.
func sessionStatusToken(status string, hasState bool) app.Token {
	if !hasState {
		return app.TokenTextMuted
	}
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

// stopButton draws the button that stops the running turn of a session. While
// the agent is resting the button is disabled: the phone does not offer a stop
// for a turn the daemon is not running.
func (m *Model) stopButton(sessionID string, busy bool) {
	btn := ui.Button(AgentStopLabel).Label(AgentStopActionLabel).Disabled(!busy).Style(s.MinHeight(44))
	if !busy {
		btn.Style(
			s.Background(m.tok(app.TokenBgElevated)),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
		return
	}
	btn.Style(
		s.Background(m.tok(app.TokenSignalRed)),
		s.TextColor(m.tok(app.TokenBgRail)),
		s.FontWeight(s.Semibold),
	).OnClick(func() {
		m.stopSession(sessionID)
	})
}

// questionCard draws one question the agent waits on. Every answer button is
// one of the choices the agent offered, shown with the name it gave: the
// phone never invents an approve or reject of its own.
func (m *Model) questionCard(sessionID string, question client.SessionPermission) {
	title := strings.TrimSpace(question.Title)
	if title == "" {
		title = question.ID
	}
	m.card().Label("Agent question " + title).Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(3))
		if detail := strings.TrimSpace(question.Detail); detail != "" {
			ui.Text(detail).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		for _, choice := range question.Choices {
			name := strings.TrimSpace(choice.Name)
			if name == "" {
				name = choice.ID
			}
			choiceID := choice.ID
			ui.Button(name).
				Label("Answer "+title+" with "+name).
				Style(
					s.Width(s.Fill), s.MinHeight(44),
					s.Background(m.tok(app.TokenBgElevated)),
					s.TextColor(m.tok(app.TokenTextPrimary)),
				).
				OnClick(func() {
					m.answerQuestion(sessionID, question.ID, choiceID)
				})
		}
	})
}

// messageRow draws one message of the transcript.
func (m *Model) messageRow(message client.SessionMessage) {
	author := strings.TrimSpace(message.Author)
	if author == "" {
		author = roleLabel(message.Role)
	}
	background := app.TokenBgSurface
	switch message.Role {
	case client.SessionRoleUser:
		background = app.TokenBgElevated
	case client.SessionRoleSystem:
		background = app.TokenBgCanvas
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(12), s.Gap(4), s.Radius(10),
		s.Background(m.tok(background)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Text(author).Style(
			s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenAccentHoney)),
		)
		if text := strings.TrimSpace(message.Text); text != "" {
			ui.Text(text).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextPrimary)))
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
