package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Bot escalation confirm cards and the manual "Escalate to project plan" form.
//
// A bot that finds work worth a project of its own does not start it: it raises
// an escalation that asks a person to approve the plan, and this file is where
// that person reads the plan and answers it inside the bot conversation. The
// approval wakes the L2 lead conversation of the target project, and the card
// then links to it; the manual form raises the same request from the other
// side, for a plan a person writes instead of a bot.
//
// The bot contract of this computer carries no field of its own for a plan, so
// a plan escalation keeps the project it would work in and the acceptance a
// person signs off in the Context of the request, behind botEscalationPlanMarker,
// as JSON. The title and the goal stay in Title and Question, so a screen that
// knows nothing of plans still reads a request it can show.

// botEscalationPlanMarker is the first line of the Context of an escalation that
// asks a person to approve a project plan.
const botEscalationPlanMarker = "honeycomb.project-plan.v1"

// botEscalationFormWidth is the width of the manual escalate dialog.
const botEscalationFormWidth = 460

// botEscalationPlan is the project plan an escalation asks a person to approve:
// the project the plan would work in and the acceptance it is done by. The plan
// title and the goal travel as the Title and the Question of the escalation, so
// this holds only what the request has no field of its own for.
type botEscalationPlan struct {
	// ProjectID names the project the plan would work in.
	ProjectID string `json:"projectId,omitempty"`
	// ProjectName is the name the project had when the plan was written, kept
	// for a window that does not know the project any more.
	ProjectName string `json:"projectName,omitempty"`
	// Acceptance are the conditions the plan is done by, one per line.
	Acceptance []string `json:"acceptance,omitempty"`
}

// botEscalationPlanOf reads the plan of one escalation from the context of its
// request. An escalation that carries no plan answers the zero plan, which the
// card still shows as a plain request.
func botEscalationPlanOf(context string) botEscalationPlan {
	body, ok := strings.CutPrefix(context, botEscalationPlanMarker+"\n")
	if !ok {
		return botEscalationPlan{}
	}
	var plan botEscalationPlan
	if err := json.Unmarshal([]byte(body), &plan); err != nil {
		return botEscalationPlan{}
	}
	plan.ProjectID = strings.TrimSpace(plan.ProjectID)
	plan.ProjectName = strings.TrimSpace(plan.ProjectName)
	acceptance := make([]string, 0, len(plan.Acceptance))
	for _, item := range plan.Acceptance {
		if item = strings.TrimSpace(item); item != "" {
			acceptance = append(acceptance, item)
		}
	}
	plan.Acceptance = acceptance
	return plan
}

// botEscalationContext writes the plan into the Context of bot.escalate: the
// marker line names the shape of what follows and the JSON behind it carries
// the plan.
func botEscalationContext(plan botEscalationPlan) string {
	body, err := json.Marshal(plan)
	if err != nil {
		return ""
	}
	return botEscalationPlanMarker + "\n" + string(body)
}

// botEscalationLines reads a multi-line field as the lines a person wrote: each
// line is trimmed and the empty ones are dropped.
func botEscalationLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// botEscalationRegistry keeps the confirm card state of every window outside
// the Model, the way the deck keeps the render state of its artifacts: the
// Model type is shared with the other view layers and carries no escalation
// state of its own.
var botEscalationRegistry sync.Map // map[*Model]*botEscalationState

// botEscalationState is what one window keeps about the escalations it shows:
// the answers still on their way, the last failure of each escalation and the
// manual escalate dialog while it is open.
type botEscalationState struct {
	mu sync.Mutex
	// deciding holds the escalations a person answered and the daemon has not
	// answered for yet.
	deciding map[string]bool
	// notices hold the last failure of one escalation, by escalation id.
	notices map[string]string
	// form is the manual escalate dialog while it is open, nil while it is not.
	form *botEscalateForm
}

// botEscalationState returns the escalation state of this window, creating it
// on first use.
func (m *Model) botEscalationState() *botEscalationState {
	if existing, ok := botEscalationRegistry.Load(m); ok {
		return existing.(*botEscalationState)
	}
	state := &botEscalationState{deciding: map[string]bool{}, notices: map[string]string{}}
	actual, _ := botEscalationRegistry.LoadOrStore(m, state)
	return actual.(*botEscalationState)
}

// busy reports whether an answer for one escalation is on its way.
func (s *botEscalationState) busy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deciding[id]
}

// begin marks one escalation as answered and waiting for the daemon.
func (s *botEscalationState) begin(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deciding[id] = true
}

// end forgets the answer on its way once the daemon answered or failed.
func (s *botEscalationState) end(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.deciding, id)
}

// notice returns the last failure of one escalation, empty when it has none.
func (s *botEscalationState) notice(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notices[id]
}

// setNotice records the last failure of one escalation.
func (s *botEscalationState) setNotice(id, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if text == "" {
		delete(s.notices, id)
		return
	}
	s.notices[id] = text
}

// openForm returns the manual escalate dialog while it is open, nil while not.
func (s *botEscalationState) openForm() *botEscalateForm {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.form
}

// setForm opens or closes the manual escalate dialog.
func (s *botEscalationState) setForm(form *botEscalateForm) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.form = form
}

// botEscalateForm is the open manual "Escalate to project plan" dialog: the bot
// conversation the request is raised for and the fields a person edits before
// the daemon records the escalation.
type botEscalateForm struct {
	botID     string
	sessionID string
	// project is the id of the project the plan would work in.
	project *ui.Signal[string]
	// title is the one line the plan is called by.
	title *ui.Signal[string]
	// goal is what the plan has to reach, in the words of the person.
	goal *ui.Signal[string]
	// acceptance holds the acceptance items, one per line.
	acceptance *ui.Signal[string]
	// notice names what kept the form from sending, empty while nothing did.
	notice *ui.Signal[string]
	// sending reports whether a bot.escalate call is on its way.
	sending *ui.Signal[bool]
}

// botEscalationKey is what remakes the confirm cards: everything they show and
// the theme generation they are painted in.
type botEscalationKey struct {
	digest string
	theme  uint64
}

// botEscalationCardsView draws the escalation confirm cards of the window: the
// requests the daemon reported, in the order the shell caches them. Each card
// shows the plan the request carries and the answer a person gives it, and the
// cards are made anew when the shell reports another status or the theme
// switches.
func (m *Model) botEscalationCardsView() {
	ui.DynamicOn(func() botEscalationKey {
		m.read()
		return botEscalationKey{digest: m.botEscalationDigest(m.shell.BotEscalations()), theme: m.themeGeneration()}
	}, func(key botEscalationKey) {
		if key.digest == "" {
			return
		}
		escalations := m.shell.BotEscalations()
		ui.Column().Label("Bot escalations").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			for _, escalation := range escalations {
				m.botEscalationCard(escalation)
			}
		})
	})
}

// botEscalationDigest names everything the confirm cards show, and is empty
// while there is nothing to show.
func (m *Model) botEscalationDigest(escalations []app.BotEscalation) string {
	if len(escalations) == 0 {
		return ""
	}
	state := m.botEscalationState()
	var b strings.Builder
	for _, escalation := range escalations {
		plan := botEscalationPlanOf(escalation.Context)
		lead := ""
		if escalation.Status == app.BotEscalationApproved {
			lead = m.botEscalationLeadSession(escalation, plan)
		}
		fmt.Fprintf(&b, "%s|%s|%s|%s|%s|%s|%s|%s|%s|%t|%s\n",
			escalation.ID, escalation.Status, escalation.Decision, escalation.Note,
			escalation.Title, escalation.Question, escalation.Context,
			m.botEscalationProjectName(plan), lead,
			state.busy(escalation.ID), state.notice(escalation.ID))
	}
	return b.String()
}

// botEscalationCard draws one escalation as a confirm card: the project it
// would work in, the plan the bot proposes, the acceptance a person signs off,
// the status it is in, and the answer a person gives or, once approved, the link
// to the project conversation the approval woke.
func (m *Model) botEscalationCard(escalation app.BotEscalation) {
	state := m.botEscalationState()
	plan := botEscalationPlanOf(escalation.Context)
	project := m.botEscalationProjectName(plan)
	if project == "" {
		project = "No project"
	}
	id := escalation.ID
	pending := escalation.Pending()
	approved := escalation.Status == app.BotEscalationApproved
	busy := state.busy(id)
	notice := state.notice(id)
	lead := ""
	if approved {
		lead = m.botEscalationLeadSession(escalation, plan)
	}
	title := strings.TrimSpace(escalation.Title)
	if title == "" {
		title = "Project plan"
	}
	goal := strings.TrimSpace(escalation.Question)
	note := strings.TrimSpace(escalation.Note)

	ui.Column().Label("Bot escalation "+id).Style(
		s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Radius(cornerCard),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
		m.jellyCardShadow(), jellyPanelEnter(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			m.iconView("hex-map", 16, "accentBot")
			ui.Text(m.tDyn(title)).Style(
				m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(false), s.Grow(1), s.MinWidth(0)),
				s.TextColor(m.tok("textPrimary")),
			)
			m.botEscalationStatusChip(escalation)
		})
		ui.Row().Label("Target project of the plan").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			m.iconView("folder", 14, "textSecondary")
			ui.Text(m.tDyn("Target project")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			ui.Text(m.tDyn(project)).Style(
				m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(false), s.Grow(1), s.MinWidth(0)),
				s.TextColor(m.tok("textPrimary")),
			)
		})
		if goal != "" {
			ui.Text(goal).Style(
				m.uiText(12, s.SingleLine(false), s.Width(s.Fill)),
				s.TextColor(m.tok("textSecondary")),
			)
		}
		if len(plan.Acceptance) > 0 {
			ui.Column().Label("Acceptance of the plan").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(m.tDyn("Acceptance")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				for _, item := range plan.Acceptance {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
						m.botEscalationBullet()
						ui.Text(item).Style(
							m.uiText(12, s.SingleLine(false), s.Grow(1), s.MinWidth(0)),
							s.TextColor(m.tok("textSecondary")),
						)
					})
				}
			})
		}
		if note != "" {
			ui.Text(note).Style(m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("textMuted")))
		}
		if notice != "" {
			ui.Text(m.tDyn(notice)).Style(m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("signalRed")))
		}
		switch {
		case pending:
			ui.Row().Label("Answer to the plan").Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
				m.botEscalationButton("Approve", "statusSuccess", !busy, func() {
					m.decideBotEscalation(id, daemonlink.BotEscalationApprove)
				})
				m.botEscalationButton("Reject", "signalRed", !busy, func() {
					m.decideBotEscalation(id, daemonlink.BotEscalationReject)
				})
			})
		case approved && lead != "":
			ui.Row().Label("Project conversation of the plan").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				m.botEscalationSessionLink("Open project session", lead)
			})
		case approved:
			ui.Text(m.tDyn("The project conversation opens once the daemon wakes it.")).Style(
				m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("textMuted")),
			)
		}
	})
}

// botEscalationStatusChip shows the status one escalation is in.
func (m *Model) botEscalationStatusChip(escalation app.BotEscalation) {
	token, label := botEscalationStatusLook(escalation)
	ui.Row().Label("Escalation status").Style(
		s.Padding(2, 8), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color { return m.tok(token)().Alpha(0.14) }),
	).Children(func() {
		ui.Text(m.tDyn(label)).Style(
			m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(token))),
		)
	})
}

// botEscalationStatusLook names the colour token and the words of the status
// one escalation is in.
func botEscalationStatusLook(escalation app.BotEscalation) (token, label string) {
	switch escalation.Status {
	case app.BotEscalationApproved:
		return "statusSuccess", "Approved"
	case app.BotEscalationRejected:
		return "signalRed", "Rejected"
	default:
		return "accentBot", "Awaiting approval"
	}
}

// botEscalationBullet draws the dot that marks one acceptance item, so the list
// needs no glyph of its own.
func (m *Model) botEscalationBullet() {
	ui.Box().Style(s.Width(10), s.Height(18), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X + 1, Y: r.Y + r.H/2 - 3, W: 6, H: 6}, m.pal.Peek().Bot, 3)
	})
}

// botEscalationSessionLink draws the way into the project conversation an
// approval woke, one click away from the card that carried the plan.
func (m *Model) botEscalationSessionLink(label, sessionID string) {
	link := asButton(ui.Row()).Label(label).Style(
		s.Height(runPanelButton), s.Padding(0, 14), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Gap(6),
		s.Cursor(s.CursorPointer), jellyButtonMotion(),
		s.Background(func() s.Color { return m.tok("accentBot")().Alpha(0.14) }),
	).OnClick(func() {
		m.act(func() error { return m.showSession(sessionID) })
	})
	m.hoverFill(link, cornerPill)
	link.Children(func() {
		m.iconView("arrow-right", 14, "accentBot")
		ui.Text(m.tDyn(label)).Style(
			m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("accentBot"))),
		)
	})
}

// botEscalationButton is an outlined pill button whose words follow the active
// language: the accessible name is the English phrase the button answers to,
// and what it shows is that phrase in the language of the window.
func (m *Model) botEscalationButton(label, token string, enabled bool, onClick func()) {
	opacity := float32(1)
	if !enabled {
		opacity = 0.45
	}
	button := asButton(ui.Row()).Disabled(!enabled).DimDisabled(false).Label(label).Style(
		s.Height(runPanelButton), s.Padding(0, 14), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color { return m.tok(token)().Alpha(0.14) }),
		s.Opacity(opacity),
	)
	if enabled {
		button.Style(s.Cursor(s.CursorPointer), jellyButtonMotion()).OnClick(onClick)
		m.hoverFill(button, cornerPill)
	}
	button.Children(func() {
		ui.Text(m.tDyn(label)).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(token))))
	})
}

// botEscalationProjectName names the project a plan would work in: the name the
// window knows for the project, else the name the plan was written with, else
// nothing.
func (m *Model) botEscalationProjectName(plan botEscalationPlan) string {
	if plan.ProjectID != "" {
		for _, project := range m.Snapshot().Projects {
			if project.ID != plan.ProjectID {
				continue
			}
			if name := strings.TrimSpace(project.Name); name != "" {
				return name
			}
			return project.ID
		}
	}
	return plan.ProjectName
}

// botEscalationLeadSession names the L2 lead conversation an approved escalation
// woke: the lead session of the target project the bot conversation dispatched,
// else the lead conversation the project already had. An empty answer means the
// window does not know that conversation yet.
func (m *Model) botEscalationLeadSession(escalation app.BotEscalation, plan botEscalationPlan) string {
	if plan.ProjectID == "" {
		return ""
	}
	lead := ""
	for _, session := range m.Snapshot().Sessions {
		if session.ProjectID != plan.ProjectID || session.Kind == daemonlink.SessionKindBot {
			continue
		}
		if session.Tier != string(protocol.TierLead) {
			continue
		}
		if escalation.SessionID != "" && session.ParentID == escalation.SessionID {
			return session.ID
		}
		if lead == "" {
			lead = session.ID
		}
	}
	return lead
}

// decideBotEscalation answers one escalation on the daemon. The escalation the
// daemon stored is put into the shell cache the window reads, so the card
// repaints with the status of the answer and, once approved, with the way into
// the project conversation the approval woke.
func (m *Model) decideBotEscalation(escalationID, decision string) {
	state := m.botEscalationState()
	if escalationID == "" || decision == "" || state.busy(escalationID) {
		return
	}
	link := m.live.link
	if link == nil {
		state.setNotice(escalationID, "The answer needs the background service.")
		m.refresh()
		return
	}
	state.setNotice(escalationID, "")
	state.begin(escalationID)
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		answered, err := link.DecideBotEscalation(ctx, daemonlink.BotEscalationDecision{EscalationID: escalationID, Decision: decision})
		return func() {
			state.end(escalationID)
			if err != nil {
				state.setNotice(escalationID, sentence(err))
				m.refresh()
				return
			}
			m.act(func() error {
				return m.shell.ApplyBotEvent(app.BotEvent{
					Kind: app.BotEventEscalationDecided, BotID: answered.BotID, Escalation: botEscalationValue(answered),
				})
			})
		}
	})
}

// botEscalationValue is one escalation as the daemon reported it, in the shape
// the shell caches.
func botEscalationValue(escalation daemonlink.BotEscalation) app.BotEscalation {
	return app.BotEscalation{
		ID: escalation.ID, BotID: escalation.BotID, SessionID: escalation.SessionID,
		Title: escalation.Title, Question: escalation.Question, Context: escalation.Context,
		Options: escalation.Options, Status: escalation.Status, Decision: escalation.Decision,
		Note: escalation.Note,
	}
}

// openBotEscalationForm opens the manual "Escalate to project plan" dialog for
// one bot conversation. The dialog opens on the project of that conversation
// when the window knows it, else on the first project of this computer.
func (m *Model) openBotEscalationForm(botID, sessionID string) {
	form := &botEscalateForm{
		botID: botID, sessionID: sessionID,
		project:    ui.NewSignal(""),
		title:      ui.NewSignal(""),
		goal:       ui.NewSignal(""),
		acceptance: ui.NewSignal(""),
		notice:     ui.NewSignal(""),
		sending:    ui.NewSignal(false),
	}
	if project := m.botSessionProject(sessionID); project != "" {
		form.project.Set(project)
	} else if projects := m.Snapshot().Projects; len(projects) > 0 {
		form.project.Set(projects[0].ID)
	}
	m.botEscalationState().setForm(form)
	m.refresh()
}

// closeBotEscalationForm closes the manual escalate dialog and forgets what a
// person typed into it.
func (m *Model) closeBotEscalationForm() {
	m.botEscalationState().setForm(nil)
	m.refresh()
}

// botSessionProject names the project one session of this window belongs to,
// empty when the window does not know the session.
func (m *Model) botSessionProject(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	for _, session := range m.Snapshot().Sessions {
		if session.ID == sessionID {
			return session.ProjectID
		}
	}
	return ""
}

// submitBotEscalationForm raises the plan a person wrote as one escalation of
// the bot control plane. A form that names no project, no title, no goal or no
// acceptance item says what is missing and sends nothing; the escalation the
// daemon stored closes the dialog and shows up as a confirm card.
func (m *Model) submitBotEscalationForm() {
	form := m.botEscalationState().openForm()
	if form == nil || form.sending.Peek() {
		return
	}
	projectID := strings.TrimSpace(form.project.Peek())
	title := strings.TrimSpace(form.title.Peek())
	goal := strings.TrimSpace(form.goal.Peek())
	acceptance := botEscalationLines(form.acceptance.Peek())
	switch {
	case projectID == "":
		form.notice.Set(m.t("Choose the project the plan would work in."))
		return
	case title == "":
		form.notice.Set(m.t("Write the title of the plan."))
		return
	case goal == "":
		form.notice.Set(m.t("Write the goal of the plan."))
		return
	case len(acceptance) == 0:
		form.notice.Set(m.t("Write at least one acceptance item."))
		return
	}
	link := m.live.link
	if link == nil {
		form.notice.Set(m.t("The plan needs the background service."))
		return
	}
	plan := botEscalationPlan{
		ProjectID:   projectID,
		ProjectName: m.botEscalationProjectName(botEscalationPlan{ProjectID: projectID}),
		Acceptance:  acceptance,
	}
	escalate := daemonlink.BotEscalate{
		BotID: form.botID, SessionID: form.sessionID,
		Title: title, Question: goal, Context: botEscalationContext(plan),
	}
	form.notice.Set("")
	form.sending.Set(true)
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		created, err := link.EscalateBot(ctx, escalate)
		return func() {
			if open := m.botEscalationState().openForm(); open != nil {
				open.sending.Set(false)
			}
			if err != nil {
				if open := m.botEscalationState().openForm(); open != nil {
					open.notice.Set(sentence(err))
				}
				m.refresh()
				return
			}
			m.closeBotEscalationForm()
			m.act(func() error {
				return m.shell.ApplyBotEvent(app.BotEvent{
					Kind: app.BotEventEscalationCreated, BotID: created.BotID, Escalation: botEscalationValue(created),
				})
			})
		}
	})
}

// botEscalationFormView draws the manual "Escalate to project plan" dialog
// while it is open: the target project, the plan title, the goal and the
// acceptance items a person writes before the daemon records the request.
func (m *Model) botEscalationFormView() {
	state := m.botEscalationState()
	ui.Show(func() bool {
		m.read()
		return state.openForm() != nil
	}, func() {
		form := state.openForm()
		if form == nil {
			return
		}
		ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			asButton(ui.Box()).TabStop(false).FocusRing(false).Label("Close the escalate form backdrop").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Rail.Alpha(0.64)
					}
					return pal.Text.Alpha(0.22)
				}),
			).OnClick(m.closeBotEscalationForm)
			m.floatingPanel(m.closeBotEscalationForm).Label("Escalate to project plan").Style(
				s.Width(botEscalationFormWidth), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(88)),
				s.Padding(16), s.Gap(12), s.Radius(cornerPanel), s.Overflow(s.Clip),
				s.Background(m.tok("bgElevated")), m.panelShadow(), jellyPanelEnter(),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					m.iconView("hex-map", 18, "accentBot")
					ui.Text(m.tDyn("Escalate to project plan")).Style(
						m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false), s.Grow(1), s.MinWidth(0)),
						s.TextColor(m.tok("textPrimary")),
					)
				})
				ui.Text(m.tDyn("Write the plan the project conversation starts from.")).Style(
					m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("textSecondary")),
				)
				ui.ScrollView().Label("Escalate to project plan fields").Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					m.botEscalationPlanFields(form)
				})
				ui.Dynamic(func() {
					if notice := form.notice.Get(); notice != "" {
						ui.Text(m.tDyn(notice)).Style(
							m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("signalRed")),
						)
					}
				})
				ui.Row().Label("Escalate to project plan actions").Style(
					s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End),
				).Children(func() {
					m.botEscalationButton("Cancel", "textSecondary", true, m.closeBotEscalationForm)
					ui.Dynamic(func() {
						m.botEscalationButton("Send to the project", "accentBot", !form.sending.Get(), m.submitBotEscalationForm)
					})
				})
			})
		})
	})
}

// botEscalationPlanFields draws the fields of the manual escalate dialog: the
// target project, the plan title, the goal and the acceptance items.
func (m *Model) botEscalationPlanFields(form *botEscalateForm) {
	ui.Column().Label("Plan fields").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Column().Label("Target project field").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Text(m.tDyn("Target project")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
			projects := m.Snapshot().Projects
			if len(projects) == 0 {
				ui.Text(m.tDyn("This computer has no project a plan could work in.")).Style(
					m.uiText(12, s.SingleLine(false), s.Width(s.Fill)), s.TextColor(m.tok("textMuted")),
				)
				return
			}
			ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Target project").Style(
				s.Width(s.Fill), s.Gap(6), s.Wrap(true),
			).Children(func() {
				for _, project := range projects {
					id, name := project.ID, strings.TrimSpace(project.Name)
					if name == "" {
						name = id
					}
					m.textButtonDyn(func() string { return name }, func() bool {
						return form.project.Get() == id
					}, func() {
						form.project.Set(id)
					}).Label("Work the plan in " + name)
				}
			})
		})
		m.botEscalationField(form.title, "Plan title", "What the plan is called", false)
		m.botEscalationField(form.goal, "Goal", "What the project conversation has to reach", false)
		m.botEscalationField(form.acceptance, "Acceptance items", "One acceptance item per line", true)
	})
}

// botEscalationField draws one labelled field of the escalate dialog. The
// caption names the field to a person, and the field answers to that name and
// the word input, so a caption and the field it captions are two things to
// reach for and the field is the one that takes what is typed. A multiline
// field carries the acceptance items, one per line.
func (m *Model) botEscalationField(field *ui.Signal[string], label, placeholder string, multiline bool) {
	ui.Column().Label(label+" field").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Text(m.tDyn(label)).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
		if multiline {
			ui.TextArea(field).Lines(3, 6).Label(label+" input").Placeholder(m.tDyn(placeholder)).Style(
				m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.Radius(6),
			)
			return
		}
		ui.TextInput(field).Label(label+" input").Placeholder(m.tDyn(placeholder)).Style(
			m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.Radius(6),
		)
	})
}
