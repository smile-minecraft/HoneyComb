package mobileui

import (
	"context"
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Texts of the Agent tab.
const (
	// AgentEmptyTitle is the placeholder when the broker lists no sessions.
	AgentEmptyTitle = "No agent sessions yet"
	// AgentEmptyDetail explains where sessions come from.
	AgentEmptyDetail = "Start a session here or on the broker, and its conversation appears here."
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
	// AgentNewSessionLabel is the text of the button that opens the new session
	// sheet.
	AgentNewSessionLabel = "New session"
	// AgentNewSessionActionLabel is the accessible label of that button.
	AgentNewSessionActionLabel = "Start a new session"
	// AgentNewSessionTitle titles the new session sheet.
	AgentNewSessionTitle = "New agent session"
	// AgentNewSessionHelp explains the three fields of the sheet.
	AgentNewSessionHelp = "Pick a registered project, the coding agent and a title. The conversation works in the folder of that project on your computer."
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
	// AgentDefaultAgentLabel names the choice that takes the default agent of
	// the broker.
	AgentDefaultAgentLabel = "Default agent"
	// AgentNoProjectsHint explains a broker that registered no project yet.
	AgentNoProjectsHint = "This broker lists no projects yet. Register one on your computer first."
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
	// AgentSendActionLabel is the accessible label of the send button.
	AgentSendActionLabel = "Send the message"
	// AgentSendingLabel is the text of the send button while the broker takes
	// the message.
	AgentSendingLabel = "Sending..."
	// AgentOfflineHint explains a composer that can not send while the phone is
	// away from the broker.
	AgentOfflineHint = "Reconnect to the broker to write to the agent."
	// AgentNoSessionHint explains a composer with no conversation open.
	AgentNoSessionHint = "Choose a session to write to the agent."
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

// newSessionForm holds the fields of the new session sheet.
type newSessionForm struct {
	open    *ui.Signal[bool]
	project *ui.Signal[string]
	agent   *ui.Signal[string]
	title   *ui.Signal[string]
	err     *ui.Signal[string]
	busy    *ui.Signal[bool]
}

// newSessionFormState returns a closed new session sheet with nothing picked.
func newSessionFormState() *newSessionForm {
	return &newSessionForm{
		open:    ui.NewSignal(false),
		project: ui.NewSignal(""),
		agent:   ui.NewSignal(""),
		title:   ui.NewSignal(""),
		err:     ui.NewSignal(""),
		busy:    ui.NewSignal(false),
	}
}

// composer holds the message the operator is writing.
type composer struct {
	text *ui.Signal[string]
}

// newComposerState returns an empty composer.
func newComposerState() *composer {
	return &composer{text: ui.NewSignal("")}
}

// agentView lists the agent sessions of the broker and shows the transcript
// and live state of the selected one. The questions an agent waits on are
// rendered as the answer buttons the agent itself offered, and a stop button
// reaches the daemon only while the agent is inside a turn.
func (m *Model) agentView() {
	ui.Dynamic(func() {
		m.rev.Get()
		agent := m.ctl.Agent()
		m.decisionCards(m.ctl.DecisionCards(genui.MaxDecisionCards))
		m.newSessionButton()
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

// newSessionButton draws the button that opens the new session sheet.
func (m *Model) newSessionButton() {
	if m.opts.CreateSession == nil {
		return
	}
	ui.Button(AgentNewSessionLabel).
		Label(AgentNewSessionActionLabel).
		Style(
			s.Width(s.Fill), s.MinHeight(44), s.FontWeight(s.Semibold),
			s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail)),
		).
		OnClick(m.openNewSession)
}

// openNewSession presents the new session sheet with the pickers as the broker
// last described them: a project that is still registered and an agent the
// computer still has, so the sheet opens ready to take a title.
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
	m.newSession.open.Set(true)
}

// newSessionSheet is the bottom sheet that opens a new agent session: the
// project, the agent and the title, and nothing the operator could not pick
// from what the broker listed.
func (m *Model) newSessionSheet() {
	if m.opts.CreateSession == nil {
		return
	}
	size := ui.Current().Size()
	mobile.Sheet(m.newSession.open, mobile.SheetOptions{
		DetentsFunc: func() []float32 {
			if size.Get().Width >= tabletMinWidth {
				return []float32{0.6}
			}
			return []float32{0.85}
		},
		Label: AgentNewSessionSheetLabel,
	}, func() {
		// The fields scroll and the buttons do not: the keyboard takes about
		// half of the sheet, and Start has to stay in reach.
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(m.newSessionFields)
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 16, 16, 16), s.Gap(8)).
				KeepFocus().Children(m.newSessionActions)
		})
	})
}

// newSessionFields are the texts, the pickers and the title of the sheet.
func (m *Model) newSessionFields() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(4, 16, 8, 16), s.Gap(10)).Children(func() {
		ui.Text(AgentNewSessionTitle).Style(s.FontSize(17), s.FontWeight(s.Semibold))
		ui.Text(AgentNewSessionHelp).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		m.sectionLabel(AgentProjectLabel)
		ui.Dynamic(func() {
			m.rev.Get()
			m.projectChoices()
		})
		m.sectionLabel(AgentAgentLabel)
		ui.Dynamic(func() {
			m.rev.Get()
			m.agentChoices()
		})
		m.sectionLabel(AgentTitleLabel)
		ui.TextInput(m.newSession.title).
			Placeholder(AgentTitlePlaceholder).
			Style(s.Width(s.Fill), s.MinHeight(44)).
			Label(AgentTitleFieldLabel)
	})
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
		m.newSessionChoice("New session project "+project.Name, project.Name, project.ID, m.newSession.project)
	}
}

// agentChoices are the coding agents the computer has installed, with the
// default agent of the broker first. A phone can not install one, so an agent
// the computer does not have is not offered.
func (m *Model) agentChoices() {
	m.newSessionChoice("New session agent "+AgentDefaultAgentLabel, AgentDefaultAgentLabel, "", m.newSession.agent)
	for _, agent := range m.ctl.Agent().InstalledAgents() {
		m.newSessionChoice("New session agent "+agent.Name, agent.Name, agent.ID, m.newSession.agent)
	}
}

// newSessionChoice draws one option of a picker in the new session sheet. The
// chosen one carries a filled ring, so the operator reads the pick without a
// system control.
func (m *Model) newSessionChoice(label, text, value string, target *ui.Signal[string]) {
	selected := target.Peek() == value
	row := ui.Row().Style(
		s.Width(s.Fill), s.MinHeight(44), s.Padding(8, 10), s.Gap(10), s.Align(s.Center), s.Radius(10),
		s.Background(m.tok(app.TokenBgElevated)), s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			if selected {
				return s.Of(s.BorderColor(m.tok(app.TokenAccentHoney)))
			}
			return s.Of(s.BorderColor(m.tok(app.TokenBorderHairline)))
		}),
		s.Cursor(s.CursorPointer),
	).Label(label)
	row.Checked(selected)
	row.Children(func() {
		m.genuiGlyph(16, app.TokenTextSecondary, func(p *ui.Painter, r ui.Rect, color s.Color) {
			radioGlyph(p, r, color, selected)
		})
		ui.Text(text).Style(s.FontSize(14), s.TextColor(m.tok(app.TokenTextPrimary)), s.MaxLines(2), s.Grow(1))
	})
	row.OnClick(func() {
		target.Set(value)
		m.bump()
	})
}

// newSessionActions are the last error and the buttons of the sheet.
func (m *Model) newSessionActions() {
	ui.Show(func() bool { return m.newSession.err.Get() != "" }, func() {
		ui.Text(m.newSession.err).Style(
			s.FontSize(13), s.MaxLines(3), s.TextColor(m.tok(app.TokenSignalRed)),
		)
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Button("Cancel").
			Label("Cancel new session").
			Style(s.MinHeight(44)).
			OnClick(func() { m.newSession.open.Set(false) })
		ui.Box().Style(s.Grow(1))
		ui.Button(func() string {
			if m.newSession.busy.Get() {
				return AgentCreatingLabel
			}
			return AgentCreateLabel
		}).
			Label(func() string {
				if m.newSession.busy.Get() {
					return AgentCreatingLabel
				}
				return AgentCreateActionLabel
			}).
			Disabled(func() bool { return m.newSession.busy.Get() }).
			Style(s.MinHeight(44), s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail))).
			OnClick(m.createSession)
	})
}

// createSession asks the host to open the session the sheet describes. The
// sheet keeps the operator's title and says why when the broker refuses, and
// the conversation that was opened is shown once it stands.
func (m *Model) createSession() {
	run := m.opts.CreateSession
	if run == nil || m.newSession.busy.Peek() {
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
// can not send when it can not.
func (m *Model) composerBar() {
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
			s.Width(s.Fill), s.Gap(8), s.Align(s.Center),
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
				Style(s.Grow(1), s.MinHeight(44)).
				Label(AgentComposerLabel)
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
	ui.Button(func() string {
		m.rev.Get()
		if m.ctl.Agent().Sending(m.ctl.Agent().SelectedSessionID()) {
			return AgentSendingLabel
		}
		return AgentSendLabel
	}).
		Label(label).
		Disabled(func() bool {
			m.rev.Get()
			m.link.Get()
			return !m.composerReady()
		}).
		Style(s.MinHeight(44), s.Dynamic(func() s.Attr {
			m.rev.Get()
			m.link.Get()
			if !m.composerReady() {
				return s.Of(s.Background(m.tok(app.TokenBgElevated)), s.TextColor(m.tok(app.TokenTextMuted)))
			}
			return s.Of(
				s.Background(m.tok(app.TokenAccentHoney)),
				s.TextColor(m.tok(app.TokenBgRail)),
				s.FontWeight(s.Semibold),
			)
		})).
		OnClick(m.sendMessage)
}

// composerHint explains a composer that can not send right now, empty while it
// can.
func (m *Model) composerHint() string {
	if m.ctl.Agent().SelectedSessionID() == "" {
		return AgentNoSessionHint
	}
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
				if strings.TrimSpace(m.composer.text.Peek()) == "" {
					m.composer.text.Set(req.Text)
				}
			}
			m.bump()
		})
	})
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
