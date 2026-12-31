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
	optionRowHeight float32 = 32
)

// optionCategories are the options the composer has a menu of their own for, in
// the order they show.
var optionCategories = []string{daemonlink.AgentOptionModel, daemonlink.AgentOptionThoughtLevel, daemonlink.AgentOptionCarefulMode}

// optionCategoryTitles name a category for the user, before the agent has said
// what it calls it, and in the loading placeholder.
var optionCategoryTitles = map[string]string{
	daemonlink.AgentOptionModel:        "Model",
	daemonlink.AgentOptionThoughtLevel: "Thought level",
	daemonlink.AgentOptionCarefulMode:  "Careful mode",
}

// optionTarget names the conversation the menus are about: the agent that
// answers it, the project it runs in, and its session, empty while the
// conversation is new.
type optionTarget struct {
	Agent     string
	Account   string
	ProjectID string
	Session   string
}

// optionMenu is what the menus below the composer show: the answer of the agent
// of the conversation to the question the composer puts.
type optionMenu struct {
	// Loading is whether a question is out whose answer has not come yet.
	Loading bool
	// Err is why the last question was refused, empty when it was not.
	Err string
	// Notice is the line under the menus that says the agent refused a pick and
	// another one is to be made, empty when there is nothing to say.
	Notice string
	// For is the conversation the options answer. The options of another one
	// never show here, and nothing is picked from them.
	For optionTarget
	// Options are the options the agent offers, in the categories with a menu.
	Options []daemonlink.AgentOption
	// Values are the values the menus show as picked, by option id.
	Values map[string]string
}

// sameOptionMenu reports whether two menus look the same, so that an answer
// that changes nothing does not rebuild the menus, and an open menu keeps what
// was typed into it.
func sameOptionMenu(a, b optionMenu) bool {
	if a.Loading != b.Loading || a.Err != b.Err || a.Notice != b.Notice || a.For != b.For {
		return false
	}
	if len(a.Options) != len(b.Options) {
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
	Agent string
	// Account is the added account of the agent the question is asked
	// through: empty is the default account. Two accounts of one agent may
	// offer different options, so the account is part of the question.
	Account   string
	ProjectID string
	Options   map[string]string
}

// optionAsk is one question put to an agent, and the conversation it is about:
// what the menus show while it is out and what its answer is checked against.
type optionAsk struct {
	// Target is the conversation the question is asked for.
	Target optionTarget
	// Question is what the daemon is asked: the agent, the project and the
	// values picked.
	Question optionQuestion
	// Picks are the values the question comes from, as the menus show them: the
	// answer takes away the ones the agent no longer offers.
	Picks map[string]string
	// Notice is the line the menus show under them when the answer lands.
	Notice string
}

// key is the question as one string: the same key is the same question.
func (q optionQuestion) key() string {
	var b strings.Builder
	b.WriteString(q.Agent)
	b.WriteString("\x00")
	b.WriteString(q.Account)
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
// when it gives one, else the name of its category. The name the menu shows is
// the one the language in use uses, so a menu is never named in English in a
// window set to another language.
func (m *Model) optionTitle(option daemonlink.AgentOption) string {
	if name := strings.TrimSpace(option.Name); name != "" {
		return m.t(name)
	}
	if title, ok := optionCategoryTitles[option.Category]; ok {
		return m.t(title)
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
	// message, with the conversation it was said about: switching to another
	// conversation takes it away.
	note *ui.Signal[optionNote]
	// picked remembers, by agent, what the user chose for it, which its next
	// conversation starts with.
	picked map[string]map[string]string
	// sessionPicks holds what the user chose for one conversation, until the
	// daemon reports the same in its own copy of the session.
	sessionPicks map[string]map[string]string
	// asked numbers the questions put to the daemon, so that a slow answer to
	// an older one is dropped, and loading says whether an answer is still out.
	asked   int
	loading bool
	// known holds the keys of the questions the menus answer now: the one put
	// last, and the ones it led to. The same question is not put twice in a row,
	// whether its answer landed or not, and an answer that takes a pick away does
	// not turn into another question. A question from before the last one is
	// asked again, because the menus show another answer since.
	known map[string]bool
	// configuring numbers, for each option of each conversation, the picks it is
	// being told: an answer to an older pick never lands over a newer one, and
	// a pick of one option says nothing about another.
	configuring map[configuredOption]int
	// unsupported says the daemon does not serve agent.options at all, so no
	// menu ever shows.
	unsupported bool
}

// configuredOption names one option of one conversation.
type configuredOption struct {
	Session string
	Option  string
}

// optionNote is the line under the menus that says a pick shows in the next
// message. It belongs to one conversation, so a note about another is no note.
type optionNote struct {
	Session string
	Text    string
}

// newOptionPicker is the state of the option menus of a window.
func newOptionPicker() optionPicker {
	open := make(map[string]*ui.Signal[bool], len(optionCategories))
	for _, category := range optionCategories {
		open[category] = ui.NewSignal(false)
	}
	return optionPicker{
		menu:         ui.NewSignalFunc(optionMenu{}, sameOptionMenu),
		open:         open,
		query:        ui.NewSignal(""),
		cursor:       ui.NewSignal(""),
		note:         ui.NewSignalFunc(optionNote{}, func(a, b optionNote) bool { return a == b }),
		picked:       map[string]map[string]string{},
		sessionPicks: map[string]map[string]string{},
		known:        map[string]bool{},
		configuring:  map[configuredOption]int{},
	}
}

// showOptions is what the menus show from now on.
func (m *Model) showOptions(menu optionMenu) {
	m.options.menu.Set(menu)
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
	agent, account, project, session, ok := m.optionTarget()
	if !ok {
		m.showOptions(optionMenu{})
		return
	}
	picks := m.optionPicks(agent, account, session)
	question := optionQuestion{Agent: agent, Account: account, ProjectID: project, Options: picks}
	target := optionTarget{Agent: agent, Account: account, ProjectID: project, Session: session}
	// A question already put is not put again, and the answer that shows has to
	// be the one of this conversation: the answer a conversation asked for
	// before it had a session is nothing to pick from once it has one.
	if m.options.known[question.key()] && m.options.menu.Peek().For == target {
		return
	}
	clear(m.options.known)
	m.askOptions(optionAsk{Target: target, Question: question, Picks: picks}, false)
}

// askOptions puts one question to the agent of a conversation. Only the answer
// to the last question shows: a slow answer about older picks arrives after the
// newer one, and is dropped with the number it was asked with.
func (m *Model) askOptions(ask optionAsk, fresh bool) {
	link := m.live.link
	if link == nil {
		return
	}
	m.options.asked++
	asked := m.options.asked
	m.options.known[ask.Question.key()] = true
	m.options.loading = true
	// The menus keep what they showed while the answer is out, so that nothing
	// jumps: the options of the conversation that asked for them alone, never
	// those of the agent or the conversation this question left.
	shown := m.options.menu.Peek()
	var carried []daemonlink.AgentOption
	if shown.For == ask.Target {
		carried = slices.Clone(shown.Options)
	}
	m.showOptions(optionMenu{Loading: true, For: ask.Target, Options: carried, Values: maps.Clone(ask.Picks)})
	params := daemonlink.AgentOptionsParams{
		Agent: ask.Question.Agent, Account: ask.Question.Account, ProjectID: ask.Question.ProjectID,
		Options: maps.Clone(ask.Question.Options), Fresh: fresh,
	}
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
				m.takeOptions(ask, options)
			case daemonlink.IsMethodNotFound(err):
				// An older daemon has no options to offer: no menu shows.
				m.options.unsupported = true
				m.showOptions(optionMenu{})
			case len(ask.Question.Options) > 0:
				// The daemon refuses a question that names a value its agent no
				// longer offers, so the pick is what it refused: ask once more
				// without it, for the menus to show what the agent has and for
				// the user to pick again.
				notice := ""
				if ask.Target.Session != "" {
					// A new conversation starts from the defaults of the agent
					// without a word; a running one still holds the value that
					// was refused, and the user has to pick another.
					notice = reason(err)
				}
				m.askOptions(optionAsk{
					Target:   ask.Target,
					Question: optionQuestion{Agent: ask.Question.Agent, Account: ask.Question.Account, ProjectID: ask.Question.ProjectID},
					Picks:    ask.Picks,
					Notice:   notice,
				}, fresh)
				return
			default:
				m.showOptions(optionMenu{For: ask.Target, Err: reason(err)})
			}
			m.refresh()
		}
	})
}

// takeOptions shows the answer of an agent, and forgets the values it does not
// offer any more, so that the menus and the next conversation start from the
// defaults of the agent rather than from a model that has gone.
func (m *Model) takeOptions(ask optionAsk, options []daemonlink.AgentOption) {
	picks := ask.Picks
	for _, option := range options {
		if value := picks[option.ID]; value != "" && !optionHas(option, value) {
			delete(picks, option.ID)
			m.forgetPick(ask.Target.Agent, ask.Target.Account, ask.Target.Session, option.ID)
		}
	}
	// The agent has just said what it offers, so the values that are left are
	// answered too: the menus keep to this answer instead of putting the
	// question again for the values that were taken away.
	kept := optionQuestion{Agent: ask.Target.Agent, Account: ask.Target.Account, ProjectID: ask.Target.ProjectID, Options: maps.Clone(picks)}
	m.options.known[kept.key()] = true
	shown := make([]daemonlink.AgentOption, 0, len(optionCategories))
	for _, category := range optionCategories {
		for _, option := range options {
			if option.Category == category && len(option.Choices) > 0 {
				shown = append(shown, option)
				break
			}
		}
	}
	m.showOptions(optionMenu{For: ask.Target, Notice: ask.Notice, Options: shown, Values: maps.Clone(picks)})
}

// optionTarget is the conversation the composer writes into: the agent that
// answers it, the project it runs in, and its session once it has one.
func (m *Model) optionTarget() (agent, account, project, session string, ok bool) {
	if m.mode != ModeLive || m.shell.Rail().Mode() != rail.ModeProject {
		return "", "", "", "", false
	}
	project = m.shell.Rail().ActiveProjectID()
	if project == "" {
		return "", "", "", "", false
	}
	if record, found := m.sessionRecord(); found {
		if record.Agent == "" {
			// A session made before its agent was written down: there is no agent
			// to ask about.
			return "", "", "", "", false
		}
		if record.ProjectID != "" {
			project = record.ProjectID
		}
		return record.Agent, record.Account, project, record.ID, true
	}
	next := m.nextAgent()
	if next.ID == "" {
		return "", "", "", "", false
	}
	return next.ID, m.newAccount(), project, "", true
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
func (m *Model) optionPicks(agent, account, session string) map[string]string {
	picks := map[string]string{}
	if session == "" {
		maps.Copy(picks, m.agentPicks(agent, account))
		return picks
	}
	m.settleSessionPicks(session)
	maps.Copy(picks, m.sessionOptions(session))
	maps.Copy(picks, m.options.sessionPicks[session])
	return picks
}

// settleSessionPicks drops what this window holds for a conversation once the
// daemon reports the same value: from then on the menus follow the daemon's own
// copy, so a value changed in another window shows here as well instead of
// being covered by one this window made once.
func (m *Model) settleSessionPicks(session string) {
	held := m.options.sessionPicks[session]
	if len(held) == 0 {
		return
	}
	reported := m.sessionOptions(session)
	for id, value := range held {
		if reported[id] == value {
			delete(held, id)
		}
	}
	if len(held) == 0 {
		delete(m.options.sessionPicks, session)
	}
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
func (m *Model) agentPicks(agent, account string) map[string]string {
	key := accountPicksKey(agent, account)
	if picks, ok := m.options.picked[key]; ok {
		return picks
	}
	picks := map[string]string{}
	if last, ok := m.lastSessionOf(agent, account); ok {
		maps.Copy(picks, last.Options)
	}
	m.options.picked[key] = picks
	return picks
}

// accountPicksKey keeps the picks of the two accounts of an agent apart: the
// models one account offers say nothing about the other.
func accountPicksKey(agent, account string) string {
	return agent + "\x00" + account
}

// lastSessionOf is the conversation the user worked in last with an agent in
// one account of it.
func (m *Model) lastSessionOf(agent, account string) (daemonlink.Session, bool) {
	var last daemonlink.Session
	for _, record := range m.Snapshot().Sessions {
		if record.Agent != agent || record.Account != account || len(record.Options) == 0 {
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
func (m *Model) forgetPick(agent, account, session, id string) {
	delete(m.agentPicks(agent, account), id)
	if session != "" {
		delete(m.options.sessionPicks[session], id)
	}
}

// pickOption takes the value the user chose for one option: a new conversation
// carries the pick with its session.create, a running one tells its session that
// the next message runs with it.
func (m *Model) pickOption(option daemonlink.AgentOption, value string) {
	agent, account, project, session, ok := m.optionTarget()
	if !ok || option.ID == "" || value == "" {
		return
	}
	// A choice is only worth anything from the menus of this conversation: a row
	// the agent answered for another one is nothing to pick, and neither is a
	// value it does not offer.
	menu := m.options.menu.Peek()
	if menu.For != (optionTarget{Agent: agent, Account: account, ProjectID: project, Session: session}) || !menuOffers(menu, option.ID, value) {
		return
	}
	m.options.note.Set(optionNote{})
	// The menu took the keyboard: the message it was picked for is next.
	m.composerFocus.Set(true)
	if session == "" {
		// A new conversation: the pick goes with session.create, and the menus
		// ask again because what the agent offers can follow it, as the thought
		// levels follow the model.
		m.agentPicks(agent, account)[option.ID] = value
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		return
	}
	// A running conversation shows the pick at once, but what this window
	// remembers for the next one waits until the daemon has taken it.
	previous, held := m.options.sessionPicks[session][option.ID]
	if m.options.sessionPicks[session] == nil {
		m.options.sessionPicks[session] = map[string]string{}
	}
	m.options.sessionPicks[session][option.ID] = value
	m.refresh()
	turn := configuredOption{Session: session, Option: option.ID}
	m.options.configuring[turn]++
	configured := m.options.configuring[turn]
	asked := map[string]string{option.ID: value}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.ConfigureSession(ctx, session, asked)
		return func() {
			if m.options.configuring[turn] != configured {
				// A newer pick is out: its answer is the one that counts, and a
				// slow one of an older pick lands on nothing.
				return
			}
			if err != nil {
				// The conversation runs with what it was told before: the pick
				// that failed is taken back and the one it had is what is left.
				if held {
					if m.options.sessionPicks[session] == nil {
						m.options.sessionPicks[session] = map[string]string{}
					}
					m.options.sessionPicks[session][option.ID] = previous
				} else {
					delete(m.options.sessionPicks[session], option.ID)
				}
				m.status.Set(m.tf("Could not change the %s: %s", strings.ToLower(m.optionTitle(option)), reason(err)))
				// The menus show what the conversation holds, not what the pick
				// that failed would have made of it.
				m.askCurrentOptions(false)
				return
			}
			m.agentPicks(agent, account)[option.ID] = value
			m.options.note.Set(optionNote{Session: session, Text: "The next message runs with it."})
			m.refresh()
		}
	})
}

// askCurrentOptions asks the agent about the picks the conversation has now,
// whatever it answered before: the menus show what the conversation holds, not
// what a pick that did not go through would have made of it.
func (m *Model) askCurrentOptions(fresh bool) {
	agent, account, project, session, ok := m.optionTarget()
	if !ok || m.live.link == nil {
		return
	}
	picks := m.optionPicks(agent, account, session)
	clear(m.options.known)
	m.askOptions(optionAsk{
		Target:   optionTarget{Agent: agent, Account: account, ProjectID: project, Session: session},
		Question: optionQuestion{Agent: agent, Account: account, ProjectID: project, Options: picks},
		Picks:    picks,
	}, fresh)
}

// menuOffers reports whether the menus that show offer a value of an option.
func menuOffers(menu optionMenu, id, value string) bool {
	for _, option := range menu.Options {
		if option.ID == id {
			return optionHas(option, value)
		}
	}
	return false
}

// retryOptions asks the agent again, fresh: what it answered before is the
// reason it is asked, so the daemon forgets what it remembered of it. It goes
// the same way round as the first ask, a value the daemon refuses being asked
// about without it, once, before the menus give up.
func (m *Model) retryOptions() {
	m.askCurrentOptions(true)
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
		m.optionNotice(menu.Notice)
		m.optionNote()
	case menu.Loading:
		ui.Text(m.tDyn("Loading the options...")).Label(m.tDyn("Loading the options...")).Style(
			m.uiText(12, s.SingleLine(true)), s.Padding(4, 0), s.MinHeight(24), s.Margin(0, 0, 0, 6), s.TextColor(m.tok("textMuted")),
		)
	}
	// The switch is the last thing of the row and shows whether or not the
	// agent offers options: answering its questions is no option of its own.
	m.optionAutoApprove()
}

// optionAutoApprove draws the Auto-approve switch of the conversation, its
// state in the switch itself and in its colour, and why it answered nothing
// when it could not: a switch that never moved, or a request it could not
// answer, says so here instead of leaving the turn stuck.
func (m *Model) optionAutoApprove() {
	session, ok := m.autoApproveConversation()
	if !ok {
		return
	}
	on := m.autoApproveOn(session)
	title, tooltip := m.t("Auto-approve"), m.t("Auto-approve permissions")
	// The switch takes the room the menus leave and never more: with the row
	// full, its name is cut with an ellipsis and the tooltip says the rest,
	// rather than pushing a menu to a line of its own.
	ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Align(s.Center)).Children(func() {
		row := asSwitch(asButton(ui.Row()), func() bool { return on }).Label(title).Tooltip(tooltip).Style(
			s.MinHeight(28), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Padding(0, 8),
			s.Radius(cornerPill), s.Cursor(s.CursorPointer), jellyButtonMotion(),
			s.Background(func() s.Color {
				if on {
					return m.pal.Get().Honey.Alpha(0.14)
				}
				return s.Transparent
			}),
		).OnClick(m.toggleAutoApprove)
		row.Children(func() {
			m.iconView("shield-check", 14, "accentHoney")
			justify := s.Start
			if on {
				justify = s.End
			}
			ui.Row().Style(
				s.Width(28), s.Height(16), s.Padding(2), s.NoShrink(true), s.Radius(cornerPill),
				s.Justify(justify), s.Align(s.Center),
				s.Background(func() s.Color {
					if on {
						return m.pal.Get().Honey
					}
					return m.tok("borderDefault")()
				}),
			).Children(func() {
				ui.Box().Style(s.Width(12), s.Height(12), s.Radius(cornerPill), s.Background(m.tok("bgSurface")))
			})
			color := "textSecondary"
			if on {
				color = "textPrimary"
			}
			ui.Text(title).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0)), s.TextColor(m.tok(color)))
		})
		m.hoverFill(row, cornerPill)
	})
	if notice := m.autoApproveNotice(session); notice != "" {
		ui.Text(notice).Style(m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 0, 0, 6), s.TextColor(m.tok("signalRed")))
	}
}

// optionFailure says why the menus have nothing to show, and how to ask again.
// A failure is a line of its own: it never holds a message back.
func (m *Model) optionFailure(reason string) {
	ui.Text(func() string { return m.tf("Could not read the options: %s", reason) }).Style(
		m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 0, 0, 6), s.TextColor(m.tok("textMuted")),
	)
	m.textButtonDyn(m.tDyn("Retry"), func() bool { return false }, m.retryOptions).Label("Ask the agent for its options again")
}

// optionNotice says why the agent refused a pick of this conversation and what
// to do about it: the model it no longer offers, and that another one is to be
// picked. It is a line of the menus, so it goes when the pick is made.
func (m *Model) optionNotice(notice string) {
	if notice == "" {
		return
	}
	ui.Text(notice).Style(m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 4, 0, 6), s.TextColor(m.tok("textMuted")))
}

// optionNote says the pick the user just made shows in the next message, for
// the conversation it was made in: another one has nothing to do with it.
func (m *Model) optionNote() {
	note := m.options.note.Get()
	_, _, _, session, ok := m.optionTarget()
	if !ok || session == "" || note.Text == "" || note.Session != session {
		return
	}
	ui.Text(note.Text).Style(m.uiText(12, s.SingleLine(true)), s.MinWidth(0), s.Margin(0, 0, 0, 8), s.TextColor(m.tok("textMuted")))
}

// clearOptionNote takes away the line that said a pick shows in the next
// message, once the message that carries it is on its way.
func (m *Model) clearOptionNote(session string) {
	if m.options.note.Peek().Session == session {
		m.options.note.Set(optionNote{})
	}
}

// optionMenuButton is the button of one menu: the value in use, and the choices
// the agent offers.
func (m *Model) optionMenuButton(option daemonlink.AgentOption, picked string) {
	open, ok := m.options.open[option.Category]
	if !ok {
		return
	}
	value := optionValue(option, picked)
	title, name := m.optionTitle(option), optionValueName(option, value)
	label := title
	if value != "" {
		label = title + ": " + name
	}
	button := asButton(ui.Row()).Label(label).Style(
		s.MinHeight(28), s.MaxWidth(optionButtonWidth), s.Padding(0, 7), s.Margin(0, 0, 0, 2), s.Gap(4),
		s.Radius(cornerPill), s.Align(s.Center), s.Cursor(s.CursorPointer), jellyButtonMotion(),
	).OnClick(func() {
		m.openOptionMenu(option)
	})
	button.Children(func() {
		// The name of the menu says what the value belongs to, so it keeps its
		// width; a long value is what gives way with an ellipsis.
		ui.Text(title).Style(m.uiText(11, s.SingleLine(true), s.NoShrink(true)), s.TextColor(m.tok("textMuted")))
		if value != "" {
			ui.Text(name).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		}
		m.iconView("chevron-down", 12, "textMuted")
	})
	m.hoverFill(button, cornerPill)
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
	title := m.optionTitle(option)
	panel.Label(title).Style(
		s.Width(optionMenuWidth), s.Padding(10), s.Gap(4), m.panelShadow(), jellyPanelEnter(), s.Radius(cornerPanel), s.Background(m.tok("bgElevated")),
		s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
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
				in := ui.TextInput(m.options.query).Placeholder(func() string { return m.tf("Search %s", strings.ToLower(title)) }).OnSubmit(func() {
					m.pickOptionCursor(option)
				}).OnChange(func() {
					// The search leaves other choices: the highlighted one stays in it,
					// so Enter picks what the menu shows.
					m.settleOptionCursor(option)
				})
				in.Label("Search the " + strings.ToLower(title))
				in.Style(m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.MinHeight(32), s.Padding(0, 8), s.Radius(cornerControl))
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
			ui.Text(m.tDyn("Up/Down to move")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		}
		ui.Text(m.tDyn("Enter to pick")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		if _, _, _, session, ok := m.optionTarget(); ok && session != "" {
			// A running conversation takes the pick with its next message; a new one
			// carries it from its first.
			ui.Text(m.tDyn("Takes effect with the next message.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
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
