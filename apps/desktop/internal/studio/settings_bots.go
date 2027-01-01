package studio

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// The Bots page of the settings panel: every bot the person created on this
// computer, with the controls that turn one on or off, open it in the editor,
// create another and delete one behind a second, explicit answer.
//
// The daemon ships no bot of its own. A computer that holds no bot shows the
// empty state of this page and never a built-in default, so the list is the
// list of what the person made.

// botsNoDaemonNotice is what the Bots page says while the window has no
// background service to ask.
const botsNoDaemonNotice = "Background service is not connected yet. Check Settings > General, then reload."

// botsUnsupportedNotice is what the page says when an older background service
// does not serve the bot control plane.
const botsUnsupportedNotice = "This background service version does not manage bots yet. Update the background service to use this page."

// botsEmptyNotice is what the page says while the person has created no bot.
const botsEmptyNotice = "No bot yet. A bot is one you design: it runs a conversation with an agent of this computer, and this computer starts with none."

// botsDeleteWarning is what the confirmation of a deletion says: the second,
// explicit answer the page asks for before the daemon removes the bot.
const botsDeleteWarning = "Deleting the bot is permanent. Its conversation is removed, and every file it wrote inside its isolated workspace is deleted with it. This cannot be undone."

// botEditor is the minimal inline form of the Bots page: the name, the
// description, the agent and whether the bot answers. A window that plugs a
// full bot editor in never draws it.
type botEditor struct {
	// open marks that the form shows.
	open bool
	// editing is the bot the form changes, or empty for a bot that does not
	// exist yet.
	editing     string
	name        *ui.Signal[string]
	description *ui.Signal[string]
	agent       *ui.Signal[string]
	enabled     *ui.Signal[bool]
	// problem is what stopped the last save.
	problem string
}

// newBotEditor seeds an empty bot form.
func newBotEditor() botEditor {
	return botEditor{
		name:        ui.NewSignal(""),
		description: ui.NewSignal(""),
		agent:       ui.NewSignal(""),
		enabled:     ui.NewSignal(true),
	}
}

// reset clears the form for a bot that does not exist yet.
func (f *botEditor) reset() {
	f.open = false
	f.editing = ""
	f.problem = ""
	f.name.Set("")
	f.description.Set("")
	f.agent.Set("")
	f.enabled.Set(true)
}

// settingsBotsState is what the Bots page holds while the person manages the
// bots they created: the list the daemon answered with, the deletion that
// waits for its second answer and the editor that is open.
type settingsBotsState struct {
	// rev asks every binding of the page to read again.
	rev *ui.Signal[uint64]
	// notice is the answer of the last action, or why the page cannot reach
	// the daemon.
	notice *ui.Signal[string]
	// bots is the list the daemon reported. The list uses NewSignalFunc
	// because == does not compare slices.
	bots *ui.Signal[[]daemonlink.NativeBot]
	// loaded marks that the daemon answered at least once.
	loaded bool
	// unsupported marks a daemon that predates the bot control plane.
	unsupported bool
	// confirmID is the bot whose deletion waits for the second, explicit answer.
	confirmID string
	// editor is the inline form the page draws.
	editor botEditor
	// openEditor lets a full bot editor replace the inline form: the window
	// hands it the bot to edit, or nil for a bot that does not exist yet.
	openEditor func(m *Model, bot *daemonlink.NativeBot)
}

// newSettingsBotsState seeds an empty Bots page: no bot, no pending deletion
// and a closed editor.
func newSettingsBotsState() *settingsBotsState {
	return &settingsBotsState{
		rev:    ui.NewSignal(uint64(0)),
		notice: ui.NewSignal(""),
		bots:   ui.NewSignalFunc[[]daemonlink.NativeBot](nil, nil),
		editor: newBotEditor(),
	}
}

// settingsBotsPanels keeps the Bots page state of each window, keyed by the
// window so two windows of one process never share a form draft or a pending
// deletion. It is the single seam the page reads its state through, so moving
// that state onto the window itself touches nothing else in this file.
var settingsBotsPanels sync.Map

// botsPanel is the Bots page state of this window.
func (m *Model) botsPanel() *settingsBotsState {
	if state, ok := settingsBotsPanels.Load(m); ok {
		return state.(*settingsBotsState)
	}
	state, _ := settingsBotsPanels.LoadOrStore(m, newSettingsBotsState())
	return state.(*settingsBotsState)
}

// bumpBots asks every binding of the Bots page to read again.
func (m *Model) bumpBots() {
	state := m.botsPanel()
	state.rev.Set(state.rev.Peek() + 1)
}

// ---------------------------------------------------------------------------
// Reading and writing the bots of this computer
// ---------------------------------------------------------------------------

// botsAvailable reports the daemon link, recording why the page cannot reach
// the daemon when there is none.
func (m *Model) botsAvailable() *daemonlink.Link {
	link := m.registryLink()
	if link == nil {
		m.botsPanel().notice.Set(m.t(botsNoDaemonNotice))
		m.bumpBots()
	}
	return link
}

// refreshBots reads the bots of this computer. A daemon that predates the bot
// control plane leaves the page saying so instead of failing the window, and a
// daemon that answers with no bot leaves the page on its empty state.
func (m *Model) refreshBots() {
	state := m.botsPanel()
	link := m.registryLink()
	if link == nil {
		state.notice.Set(m.t(botsNoDaemonNotice))
		m.bumpBots()
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	bots, err := link.Bots(ctx, daemonlink.BotListFilter{})
	if err != nil {
		if daemonlink.IsMethodNotFound(err) {
			state.unsupported = true
			state.loaded = true
			state.bots.Set(nil)
			m.bumpBots()
			return
		}
		state.notice.Set(err.Error())
		m.bumpBots()
		return
	}
	state.unsupported = false
	state.loaded = true
	state.bots.Set(bots)
	m.bumpBots()
}

// botFailure records the outcome of one bot action that failed. A daemon that
// predates the control plane is reported as an unsupported page instead of a
// failure.
func (m *Model) botFailure(err error) {
	if err == nil {
		return
	}
	state := m.botsPanel()
	if daemonlink.IsMethodNotFound(err) {
		state.unsupported = true
		state.notice.Set(m.t(botsUnsupportedNotice))
		m.bumpBots()
		return
	}
	state.notice.Set(err.Error())
	m.bumpBots()
}

// botNotice records the outcome of one bot action that worked.
func (m *Model) botNotice(text string) {
	m.botsPanel().notice.Set(text)
	m.bumpBots()
}

// setBotEnabled turns one bot on or off. A bot that is turned off keeps its
// settings and runs nothing.
func (m *Model) setBotEnabled(bot daemonlink.NativeBot, enabled bool) {
	link := m.botsAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.UpdateBot(ctx, daemonlink.BotUpdate{ID: bot.ID, Enabled: &enabled}); err != nil {
		m.botFailure(err)
		return
	}
	m.botNotice(m.tf("%s is now %s.", settingsBotDisplayName(bot), m.t(botEnabledWord(enabled))))
	m.refreshBots()
}

// startBotEditor opens the editor for a bot that does not exist yet.
func (m *Model) startBotEditor() {
	m.openBotEditor(nil)
}

// editBot opens the editor on one stored bot.
func (m *Model) editBot(bot daemonlink.NativeBot) {
	m.openBotEditor(&bot)
}

// openBotEditor hands a bot to the editor of this window: the full bot editor
// when the window plugged one in, and the minimal inline form of this page
// otherwise. A nil bot asks for a bot that does not exist yet.
func (m *Model) openBotEditor(bot *daemonlink.NativeBot) {
	state := m.botsPanel()
	if hook := state.openEditor; hook != nil {
		hook(m, bot)
		return
	}
	state.editor.reset()
	if bot != nil {
		state.editor.editing = bot.ID
		state.editor.name.Set(bot.DisplayName())
		state.editor.description.Set(bot.Description)
		state.editor.agent.Set(bot.Agent)
		state.editor.enabled.Set(bot.Enabled)
	}
	state.editor.open = true
	m.bumpBots()
}

// closeBotEditor drops the form and the values typed into it.
func (m *Model) closeBotEditor() {
	m.botsPanel().editor.reset()
	m.bumpBots()
}

// saveBotEditor stores the bot the form describes: a new bot through bot.create
// and a stored one through bot.update.
func (m *Model) saveBotEditor() {
	form := &m.botsPanel().editor
	if !form.open {
		return
	}
	name := strings.TrimSpace(form.name.Peek())
	if name == "" {
		form.problem = m.t("A bot needs a name.")
		m.bumpBots()
		return
	}
	link := m.botsAvailable()
	if link == nil {
		return
	}
	description := strings.TrimSpace(form.description.Peek())
	agent := strings.TrimSpace(form.agent.Peek())
	enabled := form.enabled.Peek()
	ctx, cancel := linkContext()
	defer cancel()
	var err error
	if form.editing == "" {
		_, err = link.CreateBot(ctx, daemonlink.BotCreate{
			Name: name, Description: description, Agent: agent, Enabled: &enabled,
		})
	} else {
		_, err = link.UpdateBot(ctx, daemonlink.BotUpdate{
			ID: form.editing, Name: &name, Description: &description, Agent: &agent, Enabled: &enabled,
		})
	}
	if err != nil {
		m.botFailure(err)
		return
	}
	form.reset()
	m.botNotice(m.tf("%s is saved.", name))
	m.refreshBots()
}

// askDeleteBot starts the deletion of one bot. The daemon removes nothing
// until the person answers the confirmation this opens.
func (m *Model) askDeleteBot(bot daemonlink.NativeBot) {
	state := m.botsPanel()
	state.confirmID = bot.ID
	m.bumpBots()
}

// cancelBotDelete drops the pending deletion and leaves the bot as it is.
func (m *Model) cancelBotDelete() {
	state := m.botsPanel()
	if state.confirmID == "" {
		return
	}
	state.confirmID = ""
	m.bumpBots()
}

// confirmDeleteBot removes the bot the confirmation names, once the person
// answered that question, and only then calls bot.delete.
func (m *Model) confirmDeleteBot() {
	state := m.botsPanel()
	id := state.confirmID
	if id == "" {
		return
	}
	link := m.botsAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	if err := link.DeleteBot(ctx, id); err != nil {
		m.botFailure(err)
		return
	}
	state.confirmID = ""
	m.botNotice(m.t("The bot is deleted."))
	m.refreshBots()
}

// botByID finds one bot in the list the page holds.
func (m *Model) botByID(id string) (daemonlink.NativeBot, bool) {
	for _, bot := range m.botsPanel().bots.Peek() {
		if bot.ID == id {
			return bot, true
		}
	}
	return daemonlink.NativeBot{}, false
}

// ---------------------------------------------------------------------------
// The page
// ---------------------------------------------------------------------------

// settingsBotsPage is the Bots page of the settings panel: the notice of the
// last action, the heading that creates a bot and the list of the bots this
// computer holds.
func (m *Model) settingsBotsPage() {
	ui.Dynamic(func() {
		state := m.botsPanel()
		state.rev.Get()
		if state.unsupported {
			m.settingsHint(botsUnsupportedNotice)
		}
	})
	ui.Text(m.botsPanel().notice).Hidden(func() bool {
		return m.botsPanel().notice.Get() == ""
	}).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	m.catalogHeading("Bots", catalogHeadingAction{
		icon: "plus", text: m.tDyn("New bot"), label: "Create a bot", onClick: m.startBotEditor,
	})
	m.settingsCard("Bots", func() {
		ui.Dynamic(func() { m.botsSection() })
	})
}

// botsSection lists the bots of this computer. A computer that holds none says
// so and offers the button that creates the first one.
func (m *Model) botsSection() {
	state := m.botsPanel()
	state.rev.Get()
	if state.unsupported {
		return
	}
	if !state.loaded {
		m.settingsHint("The bots show here once the background service runs.")
		return
	}
	bots := state.bots.Get()
	if len(bots) == 0 {
		m.botsEmptyState()
		return
	}
	ui.Column().Label("Bots list").Style(
		s.Width(s.Fill), s.Radius(cornerCard), s.Overflow(s.Clip),
		s.Background(m.tok("bgSurface")), m.jellyCardShadow(),
	).Children(func() {
		for _, bot := range bots {
			m.botRow(bot)
		}
	})
}

// botsEmptyState is what a computer without a bot shows: the words that say
// the list is empty because nothing was created, and the button that creates
// the first bot.
func (m *Model) botsEmptyState() {
	ui.Column().Label("No bot yet").Style(
		s.Width(s.Fill), s.Gap(10), s.Padding(16), s.Radius(cornerCard),
		s.Background(m.tok("bgSurface")), m.jellyCardShadow(),
	).Children(func() {
		ui.Text(m.tDyn(botsEmptyNotice)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("Create your first bot"), never, m.startBotEditor).Label("Create your first bot")
		})
	})
}

// botRow draws one bot: its name and state, the agent and model it runs, and
// the controls that turn it on or off, edit it and delete it.
func (m *Model) botRow(bot daemonlink.NativeBot) {
	name := settingsBotDisplayName(bot)
	m.catalogRow("Bot "+name, func() {
		m.catalogIcon("bot")
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
				ui.Text(name).Style(
					m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textPrimary")),
				).TooltipTruncated()
				token := botStatusToken(bot)
				statusLabel := botStatusLabel(bot)
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(m.tok(token)))
				ui.Text(m.tDyn(statusLabel)).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok(token)))
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				agentName := strings.TrimSpace(bot.Agent)
				modelName := strings.TrimSpace(bot.Options["model"])
				m.botMetaDyn(func() string {
					if agentName == "" {
						return m.tf("Agent %s", m.t("default agent"))
					}
					return m.tf("Agent %s", agentName)
				})
				m.botMetaDyn(func() string {
					if modelName == "" {
						return m.tf("Model %s", m.t("default model"))
					}
					return m.tf("Model %s", modelName)
				})
				if account := strings.TrimSpace(bot.Account); account != "" {
					m.botMetaDyn(func() string { return m.tf("Account %s", account) })
				}
				if domain := strings.TrimSpace(bot.Domain); domain != "" {
					m.catalogMeta(domain)
				}
				if bot.IsAdapter() {
					m.botMetaDyn(m.tDyn("Adapter"))
				}
			})
			if description := strings.TrimSpace(bot.Description); description != "" {
				ui.Text(description).Style(
					m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
				).TooltipTruncated()
			}
		})
		m.catalogSwitch("Turn the "+name+" bot on or off", bot.Enabled, func() {
			m.setBotEnabled(bot, !bot.Enabled)
		})
		if bot.IsNative() {
			m.catalogAction("sliders", "Edit the "+name+" bot", "Edit this bot", func() { m.editBot(bot) })
		}
		m.catalogAction("trash", "Delete the "+name+" bot", "Delete this bot", func() { m.askDeleteBot(bot) })
	})
}

// botsEditorView draws the minimal form of the bot being created or edited
// inside the right-hand drawer of the settings window, so the bot list stays on
// screen behind it. A window that plugged a full bot editor in never draws it.
func (m *Model) botsEditorView() {
	form := &m.botsPanel().editor
	if !form.open {
		return
	}
	ui.Column().Label("Bot form").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text(func() string {
			if form.editing != "" {
				return m.t("Edit the bot")
			}
			return m.t("New bot")
		}).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.TextInput(form.name).Placeholder(m.tDyn("Name")).Label("Bot name").Style(s.MinWidth(0))
		ui.TextInput(form.description).Placeholder(m.tDyn("One sentence about what the bot is for")).
			Label("Bot description").Style(s.MinWidth(0))
		m.botAgentPicker(form)
		ui.Dynamic(func() {
			ui.Checkbox(form.enabled, m.t("Enabled"))
		})
		ui.Text(form.problem).Hidden(func() bool { return form.problem == "" }).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("Save"), never, m.saveBotEditor).Label("Save the bot")
			m.textButtonDyn(m.tDyn("Cancel"), never, m.closeBotEditor).Label("Cancel editing the bot")
		})
	})
}

// botAgentPicker draws the agent a bot runs with: a searchable menu of the
// agents this computer reported, the installed ones first. The field is the id
// itself, so an agent the daemon never listed can still be typed in.
func (m *Model) botAgentPicker(form *botEditor) {
	if len(m.botAgentOptions("")) == 0 {
		ui.TextInput(form.agent).Label("Bot agent").Placeholder(m.tDyn("Agent id, for example opencode")).Style(s.MinWidth(0))
		return
	}
	m.settingsPicker(settingsPicker{
		label:       "Bot agent",
		placeholder: m.tDyn("Search the agent registry"),
		empty:       "No matches",
		options:     m.botAgentOptions,
		current:     func() string { return strings.TrimSpace(form.agent.Get()) },
		apply:       func(id string) { form.agent.Set(id) },
	})
}

// botAgentOptions are the agents a bot can run with, the installed ones first,
// matching a search on the id or on the title of the agent.
func (m *Model) botAgentOptions(search string) []string {
	needle := strings.ToLower(strings.TrimSpace(search))
	agents := m.registry.agents.Get()
	seen := make(map[string]bool, len(agents))
	options := make([]string, 0, len(agents))
	for _, installed := range []bool{true, false} {
		for _, agent := range agents {
			id := strings.TrimSpace(agent.ID)
			if agent.Installed != installed || id == "" || seen[id] {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(id+" "+agent.Title()), needle) {
				continue
			}
			seen[id] = true
			options = append(options, id)
		}
	}
	return options
}

// botsDeleteConfirmView draws the second answer a deletion waits for: a dialog
// over the settings panel that names the bot, says what deleting it takes with
// it and only then lets the daemon remove it.
func (m *Model) botsDeleteConfirmView() {
	ui.Show(func() bool {
		state := m.botsPanel()
		state.rev.Get()
		return state.confirmID != ""
	}, func() {
		state := m.botsPanel()
		name := state.confirmID
		if bot, ok := m.botByID(state.confirmID); ok {
			name = settingsBotDisplayName(bot)
		}
		ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			asButton(ui.Box()).TabStop(false).FocusRing(false).Label("Keep the bot and close the confirmation").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Rail.Alpha(0.64)
					}
					return pal.Text.Alpha(0.22)
				}),
			).OnClick(m.cancelBotDelete)
			m.floatingPanel(m.cancelBotDelete).Label("Delete bot confirmation").Style(
				s.Width(460), s.MaxWidth(s.Percent(88)), s.Padding(18), s.Gap(10), s.Radius(cornerPanel),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				m.panelShadow(),
			).Children(func() {
				ui.Text(func() string { return m.tf("Delete %s?", name) }).Style(
					m.uiText(14, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")),
				)
				ui.Text(m.tDyn(botsDeleteWarning)).Style(
					m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
				)
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
					m.textButtonDyn(m.tDyn("Keep the bot"), never, m.cancelBotDelete).Label("Keep the bot")
					m.textButtonDyn(m.tDyn("Delete permanently"), never, m.confirmDeleteBot).
						Label("Delete the bot permanently")
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Words of the page
// ---------------------------------------------------------------------------

// botMetaDyn draws a reactive translated metadata token inside a bot row
// without subscribing the enclosing botsSection to m.rev.
func (m *Model) botMetaDyn(text func() string) {
	ui.Text(text).Style(m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
}

// settingsBotDisplayName is the name of a bot on screen, falling back to the id the
// daemon gave it when it stored no name.
func settingsBotDisplayName(bot daemonlink.NativeBot) string {
	if name := bot.DisplayName(); name != "" {
		return name
	}
	return bot.ID
}

// botEnabledWord names one side of the on and off switch.
func botEnabledWord(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// botStatusToken is the palette token of the state a bot is in.
func botStatusToken(bot daemonlink.NativeBot) string {
	if !bot.Enabled {
		return "textMuted"
	}
	switch bot.Status {
	case daemonlink.BotStatusRunning:
		return "accentHoney"
	case daemonlink.BotStatusAwaitingDecision:
		return "statusReview"
	case daemonlink.BotStatusFailed:
		return "signalRed"
	default:
		return "statusSuccess"
	}
}

// botStatusLabel names the state a bot is in, in plain words.
func botStatusLabel(bot daemonlink.NativeBot) string {
	if !bot.Enabled {
		return "Disabled"
	}
	switch bot.Status {
	case daemonlink.BotStatusRunning:
		return "Running"
	case daemonlink.BotStatusAwaitingDecision:
		return "Awaiting your decision"
	case daemonlink.BotStatusFailed:
		return "Failed"
	default:
		return "Idle"
	}
}
