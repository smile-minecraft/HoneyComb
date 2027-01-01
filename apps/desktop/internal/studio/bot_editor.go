package studio

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
)

// The words of the bot editor dialog. The sentences the four language packs
// already carry are read through their translation keys; the ones the packs do
// not carry yet fall back to the text written here.
const (
	botEditorNoBotsNote         = "No bots yet"
	botEditorNoBotsHint         = "A bot is one you design, and this computer starts with none: create the first one to give an agent a place of its own."
	botEditorNoMatchingBotsNote = "No matching bots"
	botEditorAddText            = "New bot"
	botEditorAddLabel           = "Create a bot"
	botEditorDialogLabel        = "Bot editor"
	botEditorFieldsLabel        = "Bot editor fields"
	botEditorCreateTitle        = "New bot"
	botEditorEditTitle          = "Edit the bot"
	botEditorRebuildNote        = "Saving a change to the system prompt, the agent or the model rebuilds the bot conversation session, so the change takes effect at once."
	botEditorRebuildNow         = "Saving rebuilds this bot conversation session, so the change takes effect at once."
	botEditorDeleteWarning      = "Deleting the bot is permanent: the bot is gone, its conversation session stops and every file inside its isolated workspace directory is cleared. This cannot be undone."
	botEditorConfirmDialogName  = "Delete bot confirmation"
	botEditorDeleteTrigger      = "Delete this bot"
	botEditorKeepLabel          = "Keep the bot"
	botEditorConfirmDelete      = "Delete the bot permanently"
	botEditorSaveLabel          = "Save the bot"
	botEditorCancelLabel        = "Cancel editing the bot"
	botEditorAgentChoicesNote   = "ACP agent choices"
	botEditorAccountChoicesNote = "Account choices"
	botEditorModelChoicesNote   = "Model choices"
	botEditorDefaultChoice      = "Default"
)

// botEditorBound are the values the daemon holds for the bot being edited:
// changes to prompt, agent, account or model rebuild the conversation session,
// name is shown in the delete confirmation and options preserves non-model keys.
type botEditorBound struct {
	name    string
	prompt  string
	agent   string
	account string
	model   string
	options map[string]string
}

// botEditorForm is the create and edit dialog of one window: the values typed
// into it, the bot they belong to and the deletion that waits for its second,
// explicit answer.
type botEditorForm struct {
	// open is the dialog on screen.
	open *ui.Signal[bool]
	// confirm is the second answer a deletion waits for.
	confirm *ui.Signal[bool]
	// rev asks every binding of the dialog to read again.
	rev *ui.Signal[uint64]
	// editing is the bot the dialog changes, empty for a bot that does not
	// exist yet.
	editing     string
	name        *ui.Signal[string]
	description *ui.Signal[string]
	prompt      *ui.Signal[string]
	domain      *ui.Signal[string]
	agent       *ui.Signal[string]
	account     *ui.Signal[string]
	model       *ui.Signal[string]
	enabled     *ui.Signal[bool]
	// stored are the values the daemon holds now.
	stored botEditorBound
	// problem is what stopped the last save, and stays empty when nothing did.
	problem string
	// busy marks a call on its way, so a second press changes nothing.
	busy bool
}

// newBotEditorForm seeds the closed dialog of one window.
func newBotEditorForm() *botEditorForm {
	return &botEditorForm{
		open:        ui.NewSignal(false),
		confirm:     ui.NewSignal(false),
		rev:         ui.NewSignal(uint64(0)),
		name:        ui.NewSignal(""),
		description: ui.NewSignal(""),
		prompt:      ui.NewSignal(""),
		domain:      ui.NewSignal(""),
		agent:       ui.NewSignal(""),
		account:     ui.NewSignal(""),
		model:       ui.NewSignal(""),
		enabled:     ui.NewSignal(true),
	}
}

// botEditorForms keeps the dialog of each window, as the settings panels of
// each window are kept: a window that is gone takes its dialog with it.
var botEditorForms sync.Map

// botEditorState is the dialog of this window, seeded on the first ask.
func (m *Model) botEditorState() *botEditorForm {
	if existing, ok := botEditorForms.Load(m); ok {
		if form, ok := existing.(*botEditorForm); ok {
			return form
		}
	}
	seeded, _ := botEditorForms.LoadOrStore(m, newBotEditorForm())
	return seeded.(*botEditorForm)
}

// bumpBotEditor asks every binding of the dialog to read again.
func (m *Model) bumpBotEditor() {
	form := m.botEditorState()
	form.rev.Set(form.rev.Peek() + 1)
}

// botEditorRebuilds reports whether the value on screen changes what the
// daemon rebuilds when the bot is saved. It reads the field signals, so it
// belongs in a binding, never in the body of the dialog.
func (form *botEditorForm) botEditorRebuilds() bool {
	if form.editing == "" {
		return false
	}
	return strings.TrimSpace(form.prompt.Get()) != form.stored.prompt ||
		strings.TrimSpace(form.agent.Get()) != form.stored.agent ||
		strings.TrimSpace(form.account.Get()) != form.stored.account ||
		strings.TrimSpace(form.model.Get()) != form.stored.model
}

// startBotCreateForm opens the editor for a bot that does not exist yet. A host
// that wired the create hook through SetBotCreate keeps deciding what happens.
func (m *Model) startBotCreateForm() {
	if open := m.live.botCreate; open != nil {
		open()
		return
	}
	m.openBotEditorDialog(nil)
}

// editBotDialog opens the editor of one bot the list of the sidebar shows.
func (m *Model) editBotDialog(id string) {
	bot, ok := m.nativeBotByID(id)
	if !ok {
		return
	}
	m.openBotEditorDialog(&bot)
}

// nativeBotByID reads the bot one list row stands for: the bot the shell holds,
// else the one the bot control plane last answered with.
func (m *Model) nativeBotByID(id string) (daemonlink.NativeBot, bool) {
	if strings.TrimSpace(id) == "" {
		return daemonlink.NativeBot{}, false
	}
	for _, bot := range m.read().LocalBots() {
		if bot.ID == id {
			return nativeBotFromLocal(bot), true
		}
	}
	if state := m.botsPanel(); state != nil {
		for _, bot := range state.bots.Peek() {
			if bot.ID == id {
				return bot, true
			}
		}
	}
	return daemonlink.NativeBot{}, false
}

// nativeBotFromLocal reads a bot the shell cached as the bot the bot control
// plane speaks, so the editor fills the form from what the daemon reported.
func nativeBotFromLocal(bot app.LocalBot) daemonlink.NativeBot {
	return daemonlink.NativeBot{
		ID:           bot.ID,
		Kind:         bot.Kind,
		Name:         bot.Name,
		Description:  bot.Description,
		Avatar:       bot.Avatar,
		Domain:       bot.Domain,
		SystemPrompt: bot.SystemPrompt,
		Agent:        bot.Agent,
		Account:      bot.Account,
		Options:      bot.Options,
		SessionID:    bot.SessionID,
		Enabled:      bot.Enabled,
		Status:       bot.Status,
		Online:       bot.Online,
		Adapters:     bot.Adapters,
	}
}

// localBotFromNative reads a bot the daemon answered with as the bot the shell
// keeps, so one save reaches the sidebar without another look at the daemon.
func localBotFromNative(bot daemonlink.NativeBot) app.LocalBot {
	return app.LocalBot{
		ID:           bot.ID,
		Kind:         bot.Kind,
		Name:         bot.DisplayName(),
		Description:  bot.Description,
		Avatar:       bot.Avatar,
		Domain:       bot.Domain,
		SystemPrompt: bot.SystemPrompt,
		Agent:        bot.Agent,
		Account:      bot.Account,
		Options:      bot.Options,
		SessionID:    bot.SessionID,
		Enabled:      bot.Enabled,
		Status:       bot.Status,
		Online:       bot.Online,
		Adapters:     bot.Adapters,
	}
}

// openBotEditorDialog fills the dialog from one bot and opens it. A nil bot
// asks for a bot that does not exist yet.
func (m *Model) openBotEditorDialog(bot *daemonlink.NativeBot) {
	form := m.botEditorState()
	form.editing = ""
	form.problem = ""
	form.confirm.Set(false)
	form.name.Set("")
	form.description.Set("")
	form.prompt.Set("")
	form.domain.Set("")
	form.agent.Set("")
	form.account.Set("")
	form.model.Set("")
	form.enabled.Set(true)
	form.stored = botEditorBound{}
	if bot != nil {
		form.editing = bot.ID
		form.name.Set(bot.DisplayName())
		form.description.Set(bot.Description)
		form.prompt.Set(bot.SystemPrompt)
		form.domain.Set(bot.Domain)
		form.agent.Set(bot.Agent)
		form.account.Set(bot.Account)
		form.model.Set(bot.Options["model"])
		form.enabled.Set(bot.Enabled)
		var copiedOpts map[string]string
		if len(bot.Options) > 0 {
			copiedOpts = make(map[string]string, len(bot.Options))
			for k, v := range bot.Options {
				copiedOpts[k] = v
			}
		}
		form.stored = botEditorBound{
			name:    bot.DisplayName(),
			prompt:  strings.TrimSpace(bot.SystemPrompt),
			agent:   strings.TrimSpace(bot.Agent),
			account: strings.TrimSpace(bot.Account),
			model:   strings.TrimSpace(bot.Options["model"]),
			options: copiedOpts,
		}
	}
	form.open.Set(true)
	m.bumpBotEditor()
	m.loadBotEditorModels()
}

// loadBotEditorModels makes saved model choices available before Settings has
// loaded the registry. A newer registry result takes precedence.
func (m *Model) loadBotEditorModels() {
	link := m.registryLink()
	if link == nil || len(m.registry.models.Peek()) != 0 {
		return
	}
	m.async(func() func() {
		ctx, cancel := linkContext()
		defer cancel()
		models, err := link.SubscriptionsModels(ctx)
		if err != nil || len(models) == 0 {
			return nil
		}
		return func() {
			if len(m.registry.models.Peek()) == 0 {
				m.registry.models.Set(models)
			}
		}
	})
}

// closeBotEditorDialog takes the dialog and any answer it was waiting for off
// the screen, and changes nothing else.
func (m *Model) closeBotEditorDialog() {
	form := m.botEditorState()
	form.confirm.Set(false)
	form.open.Set(false)
	form.editing = ""
	form.problem = ""
	m.bumpBotEditor()
}

// saveBotEditorDialog stores the bot the dialog describes: a new bot through
// bot.create, a stored one through bot.update. A bot without a name never
// reaches the daemon and the dialog stays open saying so.
func (m *Model) saveBotEditorDialog() {
	form := m.botEditorState()
	if form.busy || !form.open.Peek() {
		return
	}
	name := strings.TrimSpace(form.name.Peek())
	if name == "" {
		form.problem = m.t("A bot needs a name.")
		m.bumpBotEditor()
		return
	}
	link := m.botsAvailable()
	if link == nil {
		m.bumpBotEditor()
		return
	}
	description := strings.TrimSpace(form.description.Peek())
	prompt := strings.TrimSpace(form.prompt.Peek())
	domain := strings.TrimSpace(form.domain.Peek())
	agent := strings.TrimSpace(form.agent.Peek())
	account := strings.TrimSpace(form.account.Peek())
	model := strings.TrimSpace(form.model.Peek())
	ctx, cancel := linkContext()
	defer cancel()
	form.busy = true
	defer func() { form.busy = false }()
	enabled := form.enabled.Peek()
	var stored daemonlink.NativeBot
	var err error
	if form.editing == "" {
		var picked map[string]string
		if model != "" {
			picked = map[string]string{"model": model}
		}
		stored, err = link.CreateBot(ctx, daemonlink.BotCreate{
			Name:         name,
			Description:  description,
			SystemPrompt: prompt,
			Domain:       domain,
			Agent:        agent,
			Account:      account,
			Options:      picked,
			Enabled:      &enabled,
		})
	} else {
		var updatedOpts map[string]string
		if model != form.stored.model {
			updatedOpts = make(map[string]string, len(form.stored.options)+1)
			for k, v := range form.stored.options {
				updatedOpts[k] = v
			}
			if model != "" {
				updatedOpts["model"] = model
			} else {
				delete(updatedOpts, "model")
			}
		}
		stored, err = link.UpdateBot(ctx, daemonlink.BotUpdate{
			ID:           form.editing,
			Name:         &name,
			Description:  &description,
			SystemPrompt: &prompt,
			Domain:       &domain,
			Agent:        &agent,
			Account:      &account,
			Options:      updatedOpts,
			Enabled:      &enabled,
		})
	}
	if err != nil {
		form.problem = err.Error()
		m.botFailure(err)
		m.bumpBotEditor()
		return
	}
	form.confirm.Set(false)
	form.open.Set(false)
	form.editing = ""
	form.problem = ""
	m.applyStoredBot(stored, form)
	m.botNotice(m.tf("%s is saved.", name))
}

// applyStoredBot hands the bot the daemon answered with to the sidebar, so the
// list shows the bot as it was stored without another look at the daemon.
func (m *Model) applyStoredBot(stored daemonlink.NativeBot, form *botEditorForm) {
	m.refreshBots()
	if err := m.shell.ApplyBotEvent(app.BotEvent{
		Kind: app.BotEventUpdated,
		Bot:  localBotFromNative(stored),
	}); err != nil {
		m.botFailure(err)
	}
	m.bumpBotEditor()
	m.refresh()
}

// askBotEditorDelete starts the second answer a deletion waits for: the bot is
// still there until the person confirms it in the dialog that opens.
func (m *Model) askBotEditorDelete() {
	form := m.botEditorState()
	if form.editing == "" || form.busy {
		return
	}
	form.confirm.Set(true)
	m.bumpBotEditor()
}

// keepBotEditor closes the confirmation and leaves the bot, and the editor of
// the bot, where they were.
func (m *Model) keepBotEditor() {
	form := m.botEditorState()
	form.confirm.Set(false)
	m.bumpBotEditor()
}

// confirmBotEditorDelete is the only place the dialog calls bot.delete, and it
// runs only once the person answered the confirmation.
func (m *Model) confirmBotEditorDelete() {
	form := m.botEditorState()
	id := form.editing
	if id == "" || form.busy {
		return
	}
	link := m.botsAvailable()
	if link == nil {
		form.confirm.Set(false)
		m.bumpBotEditor()
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	form.busy = true
	defer func() { form.busy = false }()
	if err := link.DeleteBot(ctx, id); err != nil {
		form.confirm.Set(false)
		form.problem = err.Error()
		m.botFailure(err)
		m.bumpBotEditor()
		return
	}
	form.confirm.Set(false)
	form.open.Set(false)
	form.editing = ""
	form.problem = ""
	m.refreshBots()
	if err := m.shell.ApplyBotEvent(app.BotEvent{Kind: app.BotEventDeleted, BotID: id}); err != nil {
		form.problem = err.Error()
	}
	m.botNotice(m.t("The bot is deleted."))
	m.bumpBotEditor()
	m.refresh()
}

// botSidebarAddButton is the press that opens the editor of a new bot: the way
// into the bot list of the sidebar, always there while the list is empty.
func (m *Model) botSidebarAddButton() {
	press := asButton(ui.Row()).Label(botEditorAddLabel).Style(
		s.Width(s.Fill), s.MinHeight(34), s.Margin(2, 8), s.Padding(0, 12), s.Gap(8),
		s.Radius(cornerPill), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color { return m.pal.Get().Honey.Alpha(0.16) }),
		m.jellyCardShadow(), jellyButtonMotion(),
	).OnClick(m.startBotCreateForm)
	m.hoverFill(press, cornerPill)
	press.Children(func() {
		m.iconView("plus", 14, "accentBot")
		ui.Text(m.tDyn(botEditorAddText)).Style(
			m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)),
			s.TextColor(m.tok("textPrimary")),
		)
	})
}

// botSidebarList draws the bots the person created on this computer: the press
// that creates another, then one row per bot the daemon reported. Nothing is
// built in and nothing is grouped by domain, so an empty list says so and
// offers the press that creates the first bot.
func (m *Model) botSidebarList(sections []sidebar.SectionView) {
	rows := m.botSidebarRows(sections)
	ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 6, 0)).Children(func() {
		m.botSidebarAddButton()
		if len(rows) == 0 {
			m.botSidebarEmptyState()
			return
		}
		ui.Column().Label("Bots").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			for _, row := range rows {
				m.botSidebarRow(row)
			}
		})
	})
}

// botSidebarRows picks the rows the bot list of the sidebar draws. A live
// window lists only the bots the shell cached, which is what the daemon
// reported, so a bot the person deleted leaves the list at once and no row
// outlives it. A window without a daemon keeps the bots its workspace seeded.
func (m *Model) botSidebarRows(sections []sidebar.SectionView) []sidebar.Row {
	known := map[string]struct{}{}
	live := m.mode == ModeLive
	if live {
		for _, bot := range m.read().LocalBots() {
			known[bot.ID] = struct{}{}
		}
	}
	rows := make([]sidebar.Row, 0, len(known))
	for _, section := range sections {
		for _, row := range section.Rows {
			if row.Kind != sidebar.RowKindBot {
				continue
			}
			if live {
				if _, ok := known[row.ID]; !ok {
					continue
				}
			}
			rows = append(rows, row)
		}
	}
	return rows
}

// botSidebarEmptyState says the list holds no bot yet, so the empty list reads
// as a beginning and not as a mistake.
func (m *Model) botSidebarEmptyState() {
	if strings.TrimSpace(m.shell.Sidebar().Query()) != "" {
		ui.Column().Label("No matching bots").Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 10)).Children(func() {
			ui.Text(m.tDyn(botEditorNoMatchingBotsNote)).Style(
				m.metaText(), s.SingleLine(false),
				s.TextColor(m.tok("textSecondary")),
			)
		})
		return
	}
	ui.Column().Label("No bot yet").Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 10)).Children(func() {
		ui.Text(m.tDyn(botEditorNoBotsNote)).Style(
			m.metaText(), s.SingleLine(false),
			s.TextColor(m.tok("textSecondary")),
		)
		ui.Text(m.tDyn(botEditorNoBotsHint)).Style(
			m.metaText(), s.SingleLine(false),
			s.TextColor(m.tok("textMuted")),
		)
	})
}

// botSidebarRow draws one bot of the list: the row that opens its conversation
// and, beside it, the press that opens the editor of the bot.
func (m *Model) botSidebarRow(row sidebar.Row) {
	line := ui.Row().Style(
		s.Margin(1, 8), s.Align(s.Center), s.Padding(0, 4, 0, 0), s.Radius(cornerControl),
		s.Background(m.rowFill(row)), jellyRowMotion(),
	)
	m.hoverFill(line, cornerControl)
	line.Children(func() {
		el := m.sidebarRowButton(row).Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 4, 0, 8))
		m.sidebarStops = append(m.sidebarStops, sidebarStop{row: row, el: el})
		id := row.ID
		name := strings.TrimSpace(row.Title)
		if name == "" {
			name = id
		}
		m.iconButton("sliders", "Edit the "+name+" bot", never, func() { m.editBotDialog(id) })
	})
}

// botEditorDialogs draws the editor of a bot and the second answer a deletion
// waits for. Both are dialogs of the window, so they lie over every column.
func (m *Model) botEditorDialogs() {
	form := m.botEditorState()
	ui.Dialog(form.open, func(panel ui.Element) {
		panel.Label(botEditorDialogLabel).Style(
			s.Width(520), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(88)),
			s.Padding(18), s.Gap(12), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
			m.jellyCardShadow(), jellyPanelEnter(),
		)
		ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				form.rev.Get()
				m.botEditorDialogBody()
			})
		})
	})
	ui.Dialog(form.confirm, func(panel ui.Element) {
		panel.Label(botEditorConfirmDialogName).Style(
			s.Width(460), s.MaxWidth(s.Percent(88)), s.Padding(18), s.Gap(10), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
			m.jellyCardShadow(), jellyPanelEnter(),
		)
		ui.Dynamic(func() {
			form.rev.Get()
			m.botEditorConfirmBody()
		})
	})
}

// botEditorDialogBody draws the fields of the bot the dialog creates or edits,
// the note about the session a save rebuilds and the presses that save, cancel
// or delete.
func (m *Model) botEditorDialogBody() {
	form := m.botEditorState()
	title := botEditorCreateTitle
	if form.editing != "" {
		title = botEditorEditTitle
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		m.iconView("hex-map", 16, "accentBot")
		ui.Text(m.tDyn(title)).Style(
			m.titleText(), s.Grow(1), s.MinWidth(0),
			s.TextColor(m.tok("textPrimary")),
		)
	})
	ui.ScrollView().Label(botEditorFieldsLabel).Style(s.Grow(1), s.MinHeight(0), s.MaxHeight(520)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			m.botEditorField("Name", "Bot name", "Name", form.name)
			m.botEditorField("Description", "Bot description", "One sentence about what the bot is for", form.description)
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(m.tDyn("System prompt")).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
				ui.TextArea(form.prompt).Lines(3, 6).Placeholder(m.tDyn("System prompt")).
					Label("Bot system prompt").Style(s.Width(s.Fill), s.MinWidth(0))
			})
			m.botEditorField("Domain", "Bot domain", "Optional domain label", form.domain)
			ui.Dynamic(func() { m.botEditorAgentChoices(form) })
			ui.Dynamic(func() { m.botEditorAccountChoices(form) })
			ui.Dynamic(func() { m.botEditorModelChoices(form) })
			ui.Checkbox(form.enabled, m.t("Enabled")).Label("Bot enabled")
			if form.editing != "" {
				ui.Text(func() string {
					if form.botEditorRebuilds() {
						return m.t(botEditorRebuildNow)
					}
					return m.t(botEditorRebuildNote)
				}).Style(
					m.metaText(), s.SingleLine(false), s.Width(s.Fill),
					s.TextColor(func() s.Color {
						if form.botEditorRebuilds() {
							return m.pal.Get().Honey
						}
						return m.tok("textMuted")()
					}),
				)
			}
			if form.problem != "" {
				ui.Text(form.problem).Style(
					m.metaText(), s.SingleLine(false), s.Width(s.Fill),
					s.TextColor(m.tok("signalRed")),
				)
			}
		})
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		if form.editing != "" {
			m.botEditorButton(botEditorDeleteTrigger, botEditorDeleteTrigger, "signalRed", m.askBotEditorDelete)
		}
		ui.Box().Style(s.Grow(1))
		m.botEditorButton(botEditorCancelLabel, "Cancel", "textSecondary", m.closeBotEditorDialog)
		m.botEditorButton(botEditorSaveLabel, "Save", "accentBot", m.saveBotEditorDialog)
	})
}

// botEditorConfirmBody draws the second answer a deletion waits for: what a
// deletion takes with it and the two answers it accepts.
func (m *Model) botEditorConfirmBody() {
	form := m.botEditorState()
	name := strings.TrimSpace(form.stored.name)
	if name == "" {
		name = strings.TrimSpace(form.name.Peek())
	}
	ui.Text(m.tf("Delete %s?", name)).Style(
		m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false), s.Width(s.Fill)),
		s.TextColor(m.tok("textPrimary")),
	)
	ui.Text(m.tDyn(botEditorDeleteWarning)).Style(
		m.metaText(), s.SingleLine(false), s.Width(s.Fill),
		s.TextColor(m.tok("textSecondary")),
	)
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(6, 0, 0, 0)).Children(func() {
		ui.Box().Style(s.Grow(1))
		m.botEditorButton(botEditorKeepLabel, botEditorKeepLabel, "textSecondary", m.keepBotEditor)
		m.botEditorButton(botEditorConfirmDelete, botEditorConfirmDelete, "signalRed", m.confirmBotEditorDelete)
	})
}

// botEditorField draws one labelled text field of the dialog, so what the field
// holds and what it is for are both on screen.
func (m *Model) botEditorField(label, name, placeholder string, value *ui.Signal[string]) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(m.tDyn(label)).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
		ui.TextInput(value).Placeholder(m.tDyn(placeholder)).Label(name).Style(s.MinWidth(0))
	})
}

// botEditorChoice is one option a field of the dialog can be bound to.
type botEditorChoice struct {
	Label    string
	Value    string
	Disabled bool
}

// botEditorChoices draws the options one field of the dialog offers, so the
// value is picked from what the daemon reported instead of typed from memory.
func (m *Model) botEditorChoices(note string, value *ui.Signal[string], choices []botEditorChoice) {
	if len(choices) == 0 {
		return
	}
	ui.Row().Label(note).Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		for _, choice := range choices {
			picked := choice.Value
			el := asButton(ui.Row()).Label(choice.Label).Disabled(choice.Disabled).Style(
				s.Padding(3, 10), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if value.Get() == picked {
						return m.pal.Get().Honey.Alpha(0.22)
					}
					return m.tok("bgSurface")()
				}),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color {
					if value.Get() == picked {
						return m.pal.Get().Honey
					}
					return m.jellySoftBorder()()
				}),
			).OnClick(func() {
				if value == m.botEditorState().agent && picked != value.Peek() {
					m.botEditorState().account.Set("")
					m.botEditorState().model.Set("")
				}
				value.Set(picked)
			})
			m.hoverFill(el, cornerPill)
			el.Children(func() {
				ui.Text(m.tDyn(choice.Label)).Style(
					m.uiText(12, s.SingleLine(true)),
					s.TextColor(m.tok("textPrimary")),
				)
			})
		}
	})
}

// botEditorAgentChoices offers the ACP agents of this computer, the installed
// ones first, as the agent a bot can run with.
func (m *Model) botEditorAgentChoices(form *botEditorForm) {
	agents := m.registry.agents.Get()
	choices := []botEditorChoice{{Label: botEditorDefaultChoice}}
	for _, installed := range []bool{true, false} {
		for _, agent := range agents {
			if agent.Installed != installed {
				continue
			}
			choices = append(choices, botEditorChoice{Label: agent.Title(), Value: agent.ID, Disabled: !agent.Installed})
		}
	}
	if len(choices) < 2 {
		m.botEditorField("Agent", "Bot agent", "Agent id, for example opencode", form.agent)
		return
	}
	ui.Text(m.tDyn("Agent")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
	m.botEditorChoices(botEditorAgentChoicesNote, form.agent, choices)
}

// botEditorAccountChoices offers the accounts added for the agent the dialog is
// bound to, so a bot runs under the sign-in the person meant.
func (m *Model) botEditorAccountChoices(form *botEditorForm) {
	m.rev.Get() // Account snapshots update with the shell revision.
	agent := strings.TrimSpace(form.agent.Get())
	choices := []botEditorChoice{{Label: botEditorDefaultChoice, Value: ""}}
	for _, entry := range m.accounts.list.Agents {
		if agent != "" && entry.ID != agent {
			continue
		}
		for _, account := range entry.Accounts {
			name := strings.TrimSpace(account.Name)
			if name == "" {
				name = account.ID
			}
			if agent == "" && entry.DisplayName != "" {
				name = entry.DisplayName + ": " + name
			}
			choices = append(choices, botEditorChoice{Label: name, Value: account.ID})
		}
	}
	if len(choices) < 2 {
		m.botEditorField("Account", "Agent account", "Default account", form.account)
		return
	}
	ui.Text(m.tDyn("Account")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
	m.botEditorChoices(botEditorAccountChoicesNote, form.account, choices)
}

// botEditorModelChoices offers the models the registry reported, so one of them
// is bound to the bot without typing its id.
func (m *Model) botEditorModelChoices(form *botEditorForm) {
	models := m.registry.models.Get()
	choices := make([]botEditorChoice, 0, len(models)+1)
	choices = append(choices, botEditorChoice{Label: botEditorDefaultChoice, Value: ""})
	for _, model := range models {
		choices = append(choices, botEditorChoice{Label: model.Title(), Value: model.ID})
	}
	if len(choices) < 2 {
		m.botEditorField("Model", "Bot model", "Model", form.model)
		return
	}
	ui.Text(m.tDyn("Model")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
	m.botEditorChoices(botEditorModelChoicesNote, form.model, choices)
}

// botEditorButton is one jelly press of the dialog: the shape of the bot
// answers, so the dialog and the conversation of a bot speak alike.
func (m *Model) botEditorButton(label, text, token string, onClick func()) {
	press := asButton(ui.Row()).Label(label).Style(
		s.Height(runPanelButton), s.Padding(0, 14), s.Radius(cornerPill), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color { return m.tok(token)().Alpha(0.14) }),
		jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(press, cornerPill)
	press.Children(func() {
		ui.Text(m.tDyn(text)).Style(
			m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)),
			s.TextColor(m.tok(token)),
		)
	})
}
