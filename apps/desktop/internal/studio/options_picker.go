package studio

// The menus below the composer where a conversation picks the model its agent
// runs and how hard it thinks. What an agent offers can follow the project it
// runs in and the values picked before, so the window asks the daemon instead
// of keeping a list of its own, and asks for the agent in use alone.

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

const (
	// agentOptionsTimeout bounds one question to an agent: the first one starts
	// it, which takes a few seconds, and the daemon remembers the answer after.
	agentOptionsTimeout = 30 * time.Second
	// optionSearchFrom is the number of choices from which a menu is given a
	// search field: a list of 480 models is not one to scroll.
	optionSearchFrom = 8
	// optionMenuWidth and optionMenuHeight bound a menu: wide enough for a model
	// name and the group it sits in, short enough to leave the composer in view.
	optionMenuWidth  float32 = 300
	optionMenuHeight float32 = 280
	// optionButtonWidth is how wide the value of a menu grows before its name is
	// cut with an ellipsis: a long model name must not push the send button out
	// of a narrow window.
	optionButtonWidth float32 = 180
	// optionRowHeight is the height of one row of a menu, a choice or a group.
	optionRowHeight float32 = 30
)

// optionCategories are the options the composer has a menu of their own for, in
// the order they show.
var optionCategories = []string{daemonlink.AgentOptionModel, daemonlink.AgentOptionThoughtLevel}

// optionCategoryTitles name a category for the user, before the agent has said
// what it calls it, and in the loading placeholder.
var optionCategoryTitles = map[string]string{
	daemonlink.AgentOptionModel:        "Model",
	daemonlink.AgentOptionThoughtLevel: "Thought level",
}

// optionMenu is what the menus below the composer show: the answer of the agent
// of the conversation to the question the composer puts.
type optionMenu struct {
	// Loading is whether a question is out whose answer has not come yet.
	Loading bool
	// Err is why the last question was refused, empty when it was not.
	Err string
	// Options are the options the agent offers, in the categories with a menu.
	Options []daemonlink.AgentOption
	// Values are the values the menus show as picked, by option id.
	Values map[string]string
}

// sameOptionMenu reports whether two menus look the same, so that an answer
// that changes nothing does not rebuild the menus, and an open menu keeps what
// was typed into it.
func sameOptionMenu(a, b optionMenu) bool {
	if a.Loading != b.Loading || a.Err != b.Err || len(a.Options) != len(b.Options) {
		return false
	}
	if !maps.Equal(a.Values, b.Values) {
		return false
	}
	for i, option := range a.Options {
		other := b.Options[i]
		if option.ID != other.ID || option.Name != other.Name || option.Category != other.Category || option.Current != other.Current {
			return false
		}
		if !slices.Equal(option.Choices, other.Choices) {
			return false
		}
	}
	return true
}

// optionQuestion names one question put to an agent: which agent, in which
// project, with which values picked. The answer changes with any of them, so
// the key of the last question says whether to ask again.
type optionQuestion struct {
	Agent     string
	ProjectID string
	Options   map[string]string
}

// key is the question as one string: the same key is the same question.
func (q optionQuestion) key() string {
	var b strings.Builder
	b.WriteString(q.Agent)
	b.WriteString("\x00")
	b.WriteString(q.ProjectID)
	for _, id := range slices.Sorted(maps.Keys(q.Options)) {
		b.WriteString("\x00")
		b.WriteString(id)
		b.WriteString("=")
		b.WriteString(q.Options[id])
	}
	return b.String()
}

// optionRow is one line of an option menu: the heading of a group of choices,
// or one choice. A heading has no value.
type optionRow struct {
	Key   string
	Value string
	Label string
}

// optionRows are the lines of a menu: the choices the query leaves, each group
// of them under its heading.
func optionRows(option daemonlink.AgentOption, query string) []optionRow {
	needle := strings.ToLower(strings.TrimSpace(query))
	rows := make([]optionRow, 0, len(option.Choices)+4)
	group := ""
	for _, choice := range option.Choices {
		if !optionChoiceMatches(choice, needle) {
			continue
		}
		if choice.Group != group {
			group = choice.Group
			if group != "" {
				rows = append(rows, optionRow{Key: "group:" + group, Label: group})
			}
		}
		rows = append(rows, optionRow{Key: "value:" + choice.Value, Value: choice.Value, Label: optionValueName(option, choice.Value)})
	}
	return rows
}

// optionChoiceMatches reports whether a choice answers a search: by its name,
// its value or the group it is in, in any case.
func optionChoiceMatches(choice daemonlink.AgentOptionChoice, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(choice.Name), needle) ||
		strings.Contains(strings.ToLower(choice.Value), needle) ||
		strings.Contains(strings.ToLower(choice.Group), needle)
}

// optionStep is the index of the choice the keys move to from at, in the
// direction of delta, over the headings and stopping at either end.
func optionStep(rows []optionRow, at, delta int) int {
	if at < 0 {
		if delta < 0 {
			for i := len(rows) - 1; i >= 0; i-- {
				if rows[i].Value != "" {
					return i
				}
			}
			return -1
		}
		for i, row := range rows {
			if row.Value != "" {
				return i
			}
		}
		return -1
	}
	for i := at + delta; i >= 0 && i < len(rows); i += delta {
		if rows[i].Value != "" {
			return i
		}
	}
	return -1
}

// optionTitle is what a menu is called: the word the agent has for the option
// when it gives one, else the name of its category.
func optionTitle(option daemonlink.AgentOption) string {
	if name := strings.TrimSpace(option.Name); name != "" {
		return name
	}
	if title, ok := optionCategoryTitles[option.Category]; ok {
		return title
	}
	return option.Category
}

// optionChoice is the choice of an option with one value.
func optionChoice(option daemonlink.AgentOption, value string) (daemonlink.AgentOptionChoice, bool) {
	for _, choice := range option.Choices {
		if choice.Value == value {
			return choice, true
		}
	}
	return daemonlink.AgentOptionChoice{}, false
}

// optionHas reports whether an option still offers a value.
func optionHas(option daemonlink.AgentOption, value string) bool {
	_, ok := optionChoice(option, value)
	return ok
}

// optionValue is the value a menu shows as picked: the one the user asked for
// while the agent still offers it, else the one the agent runs with.
func optionValue(option daemonlink.AgentOption, picked string) string {
	if picked != "" && optionHas(option, picked) {
		return picked
	}
	if option.Current != "" && optionHas(option, option.Current) {
		return option.Current
	}
	return ""
}

// optionValueName is the name of a value, as its choice gives it.
func optionValueName(option daemonlink.AgentOption, value string) string {
	if choice, ok := optionChoice(option, value); ok {
		if name := strings.TrimSpace(choice.Name); name != "" {
			return name
		}
	}
	return value
}

// optionPicker is the state of the menus below the composer: what the agent
// offers, what the user picked, and the one menu that may be open.
type optionPicker struct {
	// menu is what the menus show. It is a signal so that a window refresh does
	// not rebuild an open menu and lose what the user typed into it.
	menu *ui.Signal[optionMenu]
	// open says, for each category, whether its menu is open.
	open map[string]*ui.Signal[bool]
	// query is what the user typed into the search field of the open menu.
	query *ui.Signal[string]
	// cursor is the value the open menu has highlighted, which the keys move.
	cursor *ui.Signal[string]
	// list is the list of the open menu, to bring the row the keys moved to
	// into view.
	list *ui.ListElement[optionRow, string]
	// note is the line under the menus that says a pick shows in the next
	// message, empty when there is nothing to say.
	note *ui.Signal[string]
	// picked remembers, by agent, what the user chose for it, which its next
	// conversation starts with.
	picked map[string]map[string]string
	// sessionPicks holds what the user chose for one conversation, until the
	// daemon reports the same in its own copy of the session.
	sessionPicks map[string]map[string]string
	// asked numbers the questions put to the daemon, askedFor is the key of the
	// last one, so that the same question is not put twice, and loading says
	// whether its answer is still out.
	asked    int
	askedFor string
	loading  bool
	// unsupported says the daemon does not serve agent.options at all, so no
	// menu ever shows.
	unsupported bool
}

// newOptionPicker is the state of the option menus of a window.
func newOptionPicker() optionPicker {
	return optionPicker{
		menu:         ui.NewSignalFunc(optionMenu{}, sameOptionMenu),
		open:         map[string]*ui.Signal[bool]{daemonlink.AgentOptionModel: ui.NewSignal(false), daemonlink.AgentOptionThoughtLevel: ui.NewSignal(false)},
		query:        ui.NewSignal(""),
		cursor:       ui.NewSignal(""),
		note:         ui.NewSignal(""),
		picked:       map[string]map[string]string{},
		sessionPicks: map[string]map[string]string{},
	}
}

// showOptions is what the menus show from now on.
func (m *Model) showOptions(menu optionMenu) {
	m.options.menu.Set(menu)
}

// shownOptions are the options of the answer that shows now.
func (m *Model) shownOptions() []daemonlink.AgentOption {
	return m.options.menu.Peek().Options
}

// shownOption is the option of one category the menus show, when they show it.
func (m *Model) shownOption(category string) (daemonlink.AgentOption, bool) {
	for _, option := range m.shownOptions() {
		if option.Category == category {
			return option, true
		}
	}
	return daemonlink.AgentOption{}, false
}

// syncOptions puts the question the composer implies to the agent, when it is
// not the one asked last. The menus need an answer before they can show, so the
// window asks as the composer shows them, and only for the agent in use: the
// options of the others are never asked for at startup.
func (m *Model) syncOptions() {
	if m.mode != ModeLive || m.options.unsupported || m.live.link == nil {
		return
	}
	if m.shell.Stage().View() != stage.ViewConversation {
		// No composer shows the menus: the agent is asked when one does.
		return
	}
	agent, project, session, ok := m.optionTarget()
	if !ok {
		m.showOptions(optionMenu{})
		return
	}
	picks := m.optionPicks(agent, session)
	question := optionQuestion{Agent: agent, ProjectID: project, Options: picks}
	if question.key() == m.options.askedFor {
		return
	}
	m.askOptions(question, session, picks, false)
}

// askOptions puts one question to the agent of a conversation. Only the answer
// to the last question shows: a slow answer about older picks arrives after the
// newer one, and is dropped with the number it was asked with.
func (m *Model) askOptions(question optionQuestion, session string, picks map[string]string, fresh bool) {
	link := m.live.link
	if link == nil {
		return
	}
	m.options.asked++
	asked := m.options.asked
	m.options.askedFor = question.key()
	m.options.loading = true
	m.showOptions(optionMenu{Loading: true, Options: slices.Clone(m.shownOptions()), Values: maps.Clone(picks)})
	params := daemonlink.AgentOptionsParams{Agent: question.Agent, ProjectID: question.ProjectID, Options: maps.Clone(question.Options), Fresh: fresh}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentOptionsTimeout)
		defer cancel()
		options, err := link.AgentOptions(ctx, params)
		return func() {
			if m.options.asked != asked {
				// A newer question is out: its answer is the one that shows.
				return
			}
			m.options.loading = false
			switch {
			case err == nil:
				m.takeOptions(question, session, picks, options)
			case daemonlink.IsMethodNotFound(err):
				// An older daemon has no options to offer: no menu shows.
				m.options.unsupported = true
				m.showOptions(optionMenu{})
			default:
				m.showOptions(optionMenu{Err: reason(err)})
			}
			m.refresh()
		}
	})
}

// takeOptions shows the answer of an agent, and forgets the values it does not
// offer any more, so that the menus and the next conversation start from the
// defaults of the agent rather than from a model that has gone.
func (m *Model) takeOptions(question optionQuestion, session string, picks map[string]string, options []daemonlink.AgentOption) {
	for _, option := range options {
		if value := picks[option.ID]; value != "" && !optionHas(option, value) {
			delete(picks, option.ID)
			m.forgetPick(question.Agent, session, option.ID)
		}
	}
	kept := optionQuestion{Agent: question.Agent, ProjectID: question.ProjectID, Options: picks}
	if kept.key() != question.key() {
		// The same question is not asked again with the values that are left: the
		// agent has just said what it offers.
		m.options.askedFor = kept.key()
	}
	shown := make([]daemonlink.AgentOption, 0, len(optionCategories))
	for _, category := range optionCategories {
		for _, option := range options {
			if option.Category == category && len(option.Choices) > 0 {
				shown = append(shown, option)
				break
			}
		}
	}
	m.showOptions(optionMenu{Options: shown, Values: maps.Clone(picks)})
}

// optionTarget is the conversation the composer writes into: the agent that
// answers it, the project it runs in, and its session once it has one.
func (m *Model) optionTarget() (agent, project, session string, ok bool) {
	if m.mode != ModeLive || m.shell.Rail().Mode() != rail.ModeProject {
		return "", "", "", false
	}
	project = m.shell.Rail().ActiveProjectID()
	if project == "" {
		return "", "", "", false
	}
	if record, found := m.sessionRecord(); found {
		if record.Agent == "" {
			// A session made before its agent was written down: there is no agent
			// to ask about.
			return "", "", "", false
		}
		if record.ProjectID != "" {
			project = record.ProjectID
		}
		return record.Agent, project, record.ID, true
	}
	next := m.nextAgent()
	if next.ID == "" {
		return "", "", "", false
	}
	return next.ID, project, "", true
}

// sessionRecord is the daemon's own record of the conversation the composer
// writes into.
func (m *Model) sessionRecord() (daemonlink.Session, bool) {
	session, found := m.selectedSession()
	if !found {
		return daemonlink.Session{}, false
	}
	for _, record := range m.Snapshot().Sessions {
		if record.ID == session.ID {
			return record, true
		}
	}
	return daemonlink.Session{}, false
}

// optionPicks are the values the menus send as picked: for a new conversation
// the ones the user chose for that agent before, for a running one what its
// session has with the choices made here on top, until the daemon reports the
// same in its copy of the session.
func (m *Model) optionPicks(agent, session string) map[string]string {
	picks := map[string]string{}
	if session == "" {
		maps.Copy(picks, m.agentPicks(agent))
		return picks
	}
	maps.Copy(picks, m.sessionOptions(session))
	maps.Copy(picks, m.options.sessionPicks[session])
	return picks
}

// sessionOptions are the values the daemon reports for a conversation.
func (m *Model) sessionOptions(session string) map[string]string {
	for _, record := range m.Snapshot().Sessions {
		if record.ID == session {
			return record.Options
		}
	}
	return nil
}

// agentPicks are the values a new conversation of an agent starts with: the ones
// the user chose for it in this window, else the ones the conversation they
// worked in last with it was set to. Studio keeps such preferences in the window
// it already has, as it keeps the agent picked last.
func (m *Model) agentPicks(agent string) map[string]string {
	if picks, ok := m.options.picked[agent]; ok {
		return picks
	}
	picks := map[string]string{}
	if last, ok := m.lastSessionOf(agent); ok {
		maps.Copy(picks, last.Options)
	}
	m.options.picked[agent] = picks
	return picks
}

// lastSessionOf is the conversation the user worked in last with an agent.
func (m *Model) lastSessionOf(agent string) (daemonlink.Session, bool) {
	var last daemonlink.Session
	for _, record := range m.Snapshot().Sessions {
		if record.Agent != agent || len(record.Options) == 0 {
			continue
		}
		if last.ID == "" || record.UpdatedAt.After(last.UpdatedAt) {
			last = record
		}
	}
	return last, last.ID != ""
}

// forgetPick drops a value the agent does not offer any more, from what the next
// conversation starts with and from what the session is being told.
func (m *Model) forgetPick(agent, session, id string) {
	delete(m.agentPicks(agent), id)
	if session != "" {
		delete(m.options.sessionPicks[session], id)
	}
}

// pickOption takes the value the user chose for one option: a new conversation
// carries the pick with its session.create, a running one tells its session that
// the next message runs with it.
func (m *Model) pickOption(option daemonlink.AgentOption, value string) {
	agent, _, session, ok := m.optionTarget()
	if !ok || option.ID == "" || value == "" {
		return
	}
	m.agentPicks(agent)[option.ID] = value
	m.options.note.Set("")
	// The menu took the keyboard: the message it was picked for is next.
	m.composerFocus.Set(true)
	if session == "" {
		// A new conversation: the pick goes with session.create, and the menus
		// ask again because what the agent offers can follow it, as the thought
		// levels follow the model.
		m.refresh()
		return
	}
	if m.options.sessionPicks[session] == nil {
		m.options.sessionPicks[session] = map[string]string{}
	}
	m.options.sessionPicks[session][option.ID] = value
	link := m.live.link
	if link == nil {
		return
	}
	configured := map[string]string{option.ID: value}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.ConfigureSession(ctx, session, configured)
		return func() {
			if err != nil {
				delete(m.options.sessionPicks[session], option.ID)
				m.status.Set("Could not change the " + strings.ToLower(optionTitle(option)) + ": " + reason(err))
				m.refresh()
				return
			}
			m.options.note.Set("The next message runs with it.")
			m.refresh()
		}
	})
}

// retryOptions asks the agent again, fresh: what it answered before is the
// reason it is asked, so the daemon forgets what it remembered of it.
func (m *Model) retryOptions() {
	agent, project, session, ok := m.optionTarget()
	if !ok {
		return
	}
	picks := m.optionPicks(agent, session)
	m.askOptions(optionQuestion{Agent: agent, ProjectID: project, Options: picks}, session, picks, true)
}

// optionPickers draws the menus of the conversation below the composer. They
// sit still while an answer is out: the same place, the same height, so that
// nothing jumps when it lands.
func (m *Model) optionPickers() {
	// The menus are drawn here, so this is where the agent is asked: a window
	// that never shows a composer never starts an agent for its options.
	m.syncOptions()
	menu := m.options.menu.Get()
	switch {
	case menu.Err != "":
		m.optionFailure(menu.Err)
	case len(menu.Options) > 0:
		for _, option := range menu.Options {
			m.optionMenuButton(option, menu.Values[option.ID])
		}
		m.optionNote()
	case menu.Loading:
		ui.Text("Loading the options...").Label("Loading the options of the agent...").Style(
			m.uiText(12, s.SingleLine(true)), s.Height(24), s.Margin(0, 0, 0, 6), s.TextColor(m.tok("textMuted")),
		)
	}
}

// optionFailure says why the menus have nothing to show, and how to ask again.
// A failure is a line of its own: it never holds a message back.
func (m *Model) optionFailure(reason string) {
	ui.Text("Could not read the options: "+reason).Style(
		m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 0, 0, 6), s.TextColor(m.tok("textMuted")),
	)
	m.textButton("Retry", func() bool { return false }, m.retryOptions).Label("Ask the agent for its options again")
}

// optionNote says the pick the user just made shows in the next message.
func (m *Model) optionNote() {
	note := m.options.note.Get()
	if note == "" {
		return
	}
	ui.Text(note).Style(m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 0, 0, 8), s.TextColor(m.tok("textMuted")))
}

// optionMenuButton is the button of one menu: the value in use, and the choices
// the agent offers.
func (m *Model) optionMenuButton(option daemonlink.AgentOption, picked string) {
	open, ok := m.options.open[option.Category]
	if !ok {
		return
	}
	value := optionValue(option, picked)
	title, name := optionTitle(option), optionValueName(option, value)
	label := title
	if value != "" {
		label = title + ": " + name
	}
	button := asButton(ui.Row()).Label(label).Style(
		s.Height(24), s.MaxWidth(optionButtonWidth), s.Padding(0, 6), s.Margin(0, 0, 0, 6), s.Gap(4),
		s.Radius(cornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.openOptionMenu(option)
	})
	button.Children(func() {
		ui.Text(title).Style(m.uiText(11, s.NoWrap(true)), s.TextColor(m.tok("textMuted")))
		if value != "" {
			ui.Text(name).Style(m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		}
		m.iconView("chevron-down", 12, "textMuted")
	})
	m.hoverFill(button, cornerControl)
	ui.Popover(button, open, func(panel ui.Element) {
		m.optionMenuPanel(panel, option)
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}

// openOptionMenu shows one menu, with its list at the top and the cursor on the
// value in use.
func (m *Model) openOptionMenu(option daemonlink.AgentOption) {
	for category, open := range m.options.open {
		open.Set(category == option.Category)
	}
	m.options.query.Set("")
	m.options.cursor.Set(optionValue(option, m.options.menu.Peek().Values[option.ID]))
}

// closeOptionMenu closes the menus.
func (m *Model) closeOptionMenu() {
	for _, open := range m.options.open {
		open.Set(false)
	}
}

// optionMenuPanel draws one menu: a search field when the agent offers many
// choices, the choices in their groups, and what the keys and a press do.
func (m *Model) optionMenuPanel(panel ui.Element, option daemonlink.AgentOption) {
	title := optionTitle(option)
	panel.Label(title).Style(
		s.Width(optionMenuWidth), s.Padding(6), s.Gap(4), s.Radius(cornerControl), s.Background(m.tok("bgElevated")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
	).Focusable().TabStop(false).FocusRing(false)
	panel.OnKey(func(event ui.KeyEvent) bool {
		if event.Mods != 0 {
			return false
		}
		switch event.Key {
		case ui.KeyDown:
			m.stepOptionCursor(option, 1)
			return true
		case ui.KeyUp:
			m.stepOptionCursor(option, -1)
			return true
		case ui.KeyEnter:
			m.pickOptionCursor(option)
			return true
		}
		return false
	})
	searching := len(option.Choices) > optionSearchFrom
	panel.Children(func() {
		if searching {
			field := ui.Box().Style(s.Width(s.Fill))
			field.Children(func() {
				in := ui.TextInput(m.options.query).Placeholder("Search " + strings.ToLower(title)).OnSubmit(func() {
					m.pickOptionCursor(option)
				}).OnChange(func() {
					// The search leaves other choices: the highlighted one stays in it,
					// so Enter picks what the menu shows.
					m.settleOptionCursor(option)
				})
				in.Label("Search the " + strings.ToLower(title))
				in.Style(m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.Height(26), s.Padding(0, 6), s.Radius(cornerControl))
				in.Focus()
			})
			field.OnKey(func(event ui.KeyEvent) bool {
				if event.Mods != 0 {
					return false
				}
				switch event.Key {
				case ui.KeyDown:
					m.stepOptionCursor(option, 1)
					return true
				case ui.KeyUp:
					m.stepOptionCursor(option, -1)
					return true
				}
				return false
			})
		}
		list := ui.List(func() []optionRow {
			return optionRows(option, m.options.query.Get())
		}, func(row optionRow) string {
			return row.Key
		}, func(row optionRow, _ ui.ListRow) {
			m.optionRowView(option, row)
		})
		list.RowHeight(optionRowHeight).RowLabel(func(row optionRow) string {
			return row.Label
		}).Header(func(row optionRow) bool {
			return row.Value == ""
		}).Select(m.options.cursor).OnActivate(func(row optionRow) {
			if row.Value != "" {
				m.closeOptionMenu()
				m.pickOption(option, row.Value)
			}
		})
		list.Style(s.Width(s.Fill), s.MaxHeight(optionMenuHeight), s.MinWidth(0))
		m.options.list = list
		if !searching {
			// Nothing to type into: the panel holds the keys, and the list shows
			// what they moved to.
			panel.Focus()
		}
		m.optionPanelFooter(option, searching)
	})
}

// optionPanelFooter says what the keys do, and when a pick shows.
func (m *Model) optionPanelFooter(option daemonlink.AgentOption, searching bool) {
	ui.Row().Style(s.Gap(12), s.Padding(4, 6)).Children(func() {
		if searching {
			ui.Text("Up/Down to move").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
		ui.Text("Enter to pick").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		if _, _, session, ok := m.optionTarget(); ok && session != "" {
			// A running conversation takes the pick with its next message; a new one
			// carries it from its first.
			ui.Text("Takes effect with the next message.").Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
	})
}

// optionRowView draws one row of a menu: a group heading, or a choice with the
// mark of the value in use.
func (m *Model) optionRowView(option daemonlink.AgentOption, row optionRow) {
	if row.Value == "" {
		ui.Text(row.Label).Label(row.Label).Style(
			m.uiText(11, s.SingleLine(true)), s.Width(s.Fill), s.Height(optionRowHeight), s.Padding(0, 8),
			s.Align(s.Center), s.Background(m.tok("bgElevated")), s.TextColor(m.tok("textMuted")),
		)
		return
	}
	current := row.Value == optionValue(option, m.options.menu.Peek().Values[option.ID])
	label := row.Label
	if current {
		// The check mark says which choice is in use; the label says it to
		// assistive technology too.
		label += ", in use"
	}
	choice := asChoice(ui.Row(), current).Label(label).TabStop(false).Style(
		s.Width(s.Fill), s.Height(optionRowHeight), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
	).OnClick(func() {
		m.closeOptionMenu()
		m.pickOption(option, row.Value)
	})
	choice.Children(func() {
		ui.Text(row.Label).Style(m.uiText(13, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		if current {
			m.iconView("check", 14, "textSecondary")
		}
	})
}

// stepOptionCursor moves the cursor of an open menu by delta choices, over the
// headings, and brings the row it lands on into view.
func (m *Model) stepOptionCursor(option daemonlink.AgentOption, delta int) {
	rows := optionRows(option, m.options.query.Peek())
	at := -1
	cursor := m.options.cursor.Peek()
	for i, row := range rows {
		if row.Value != "" && row.Value == cursor {
			at = i
			break
		}
	}
	next := optionStep(rows, at, delta)
	if next < 0 {
		return
	}
	m.options.cursor.Set(rows[next].Value)
	if m.options.list != nil && m.options.list.Valid() {
		m.options.list.ScrollTo(next, 0)
	}
}

// settleOptionCursor moves the highlight to the first choice a search leaves
// when the search drops the one highlighted before.
func (m *Model) settleOptionCursor(option daemonlink.AgentOption) {
	rows := optionRows(option, m.options.query.Peek())
	highlighted := m.options.cursor.Peek()
	for _, row := range rows {
		if row.Value != "" && row.Value == highlighted {
			return
		}
	}
	for _, row := range rows {
		if row.Value != "" {
			m.options.cursor.Set(row.Value)
			return
		}
	}
	m.options.cursor.Set("")
}

// pickOptionCursor picks the choice the keys have highlighted.
func (m *Model) pickOptionCursor(option daemonlink.AgentOption) {
	value := m.options.cursor.Peek()
	if value == "" {
		return
	}
	m.closeOptionMenu()
	m.pickOption(option, value)
}
