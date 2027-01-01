// Package studio is the native HoneyComb Studio window: it draws the headless
// app.Shell with the MyGo native UI toolkit.
//
// The shell stays the single source of truth. Every interaction calls an
// existing shell or controller action, and the view re-reads the shell after
// the action through one revision signal. Colours come from the shell's
// active theme palette, rebuilt on every hot switch, so no view carries a
// colour literal.
package studio

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// Default window geometry of the Studio window in DIPs.
const (
	DefaultWindowWidth  = 1512
	DefaultWindowHeight = 982
	MinWindowWidth      = app.LayoutMinWidth
	MinWindowHeight     = app.LayoutMinHeight
)

// Model binds one app.Shell to the reactive graph of a Studio window.
type Model struct {
	accentDraft *accentInput
	shell       *app.Shell
	demo        Demo
	now         func() time.Time
	// dormant is whether the window is in the background. A dormant window
	// animates nothing and paints what changes alone (SetDormant).
	dormant bool

	// rev counts shell mutations; every binding that reads shell state reads
	// it first, so a bump re-reads exactly the bindings that show the shell.
	rev *ui.Signal[uint64]
	// pal is the resolved palette of the active theme.
	pal *ui.Signal[*Palette]
	// status is the last action error, shown in the stage footer.
	status *ui.Signal[string]
	// paletteOpen mirrors the shell palette's open state for the overlay.
	paletteOpen *ui.Signal[bool]
	// paletteQuery mirrors the command palette query field.
	paletteQuery *ui.Signal[string]
	// surfaceMenuOpen tracks whether the "+ Open a surface" menu is open.
	surfaceMenuOpen *ui.Signal[bool]
	// sidebarStops are the rows of the sidebar the arrow keys go through, in the
	// order they show.
	sidebarStops []sidebarStop
	// sessions has the dialogs that rename and delete a session.
	sessions sessionDialogs
	// agentPickerOpen tracks whether the agents of a new conversation show.
	agentPickerOpen *ui.Signal[bool]
	// projectPickerOpen tracks whether the project selector of a new session shows.
	projectPickerOpen *ui.Signal[bool]
	// botQuery mirrors the bot search field of the sidebar.
	botQuery *ui.Signal[string]
	// files caches the editor and diff buffers of the deck.
	files *deckBuffers
	// onAppearance tells the host window whether the active theme is dark.
	onAppearance func(dark bool)

	// mode says whether a daemon drives the window or the demo workspace.
	mode DataMode
	// intellectDemoKey is the dedupe key of the finding the demo workspace
	// offered the Intellect controller, kept so a window that turns live
	// withdraws the very finding it put in the slot.
	intellectDemoKey string
	// live is the daemon link and the last snapshot it delivered.
	live *liveState
	// post runs a function on the main thread; it is set once the view mounts.
	post func(func())
	// run is the live agent of the open session and the changes it left.
	run sessionRunState
	// autoApprove is the Auto-approve switch of the conversations the window
	// shows, and the permission requests it answered for them.
	autoApprove autoApproveState
	// attention is what the window told the user outside of itself.
	attention attentionState
	updates   *UpdateHost
	// pickFolder opens the native folder dialog; nil in a headless window.
	pickFolder func(locale i18n.Locale) (string, error)
	// pickImages opens the native file dialog for the avatar picture. A window
	// that was not given one uses the dialog of the system it is drawn in,
	// which a headless render has none of: that render says so instead of
	// opening nothing.
	pickImages func() ([]string, error)
	// pickAttachmentFiles opens the native file dialog for the files a message
	// carries, and answers none when the user cancels. A window that was not
	// given one uses the dialog of the system it is drawn in.
	pickAttachmentFiles func() ([]string, error)
	// pickingFolder reports whether that dialog is open.
	pickingFolder bool
	// avatar is the round picture of the person using the window: the stored
	// avatar decoded once per avatar revision, so the transcript paints it
	// without reading the file again.
	avatar userAvatarCache
	// avatarNotice is what the settings panel says about the last avatar the
	// window could not keep.
	avatarNotice *ui.Signal[string]
	// prRunner runs gh for the pull request panel.
	prRunner workspaceRunner
	// prInputRunner runs the same gh and git commands as prRunner with text on
	// their standard input, which is how the pull request flows send a commit
	// message, a description, a comment or a review body.
	prInputRunner workspace.InputRunner
	// ws is the workspace the deck shows now: the working copy of the open
	// session, or the project folder when it has none.
	ws *workspaceState
	// workspaces keeps one workspace state per folder while a project stays
	// open, so switching sessions keeps open files, diffs and pull request
	// flows of every folder.
	workspaces map[string]*workspaceState
	// projectRoot is the folder of the open project, which is where sessions
	// without a working copy work.
	projectRoot string
	// term is the deck's native terminal, made when its tab first opens.
	term *terminalSession
	// terms keeps one terminal per session, so switching sessions never
	// closes the shell of another conversation.
	terms map[string]*terminalSession
	// worktree is the Own working copy switch and the check behind it.
	worktree      worktreeUI
	sessionReturn struct {
		project, row string
		bot          bool
	}
	// worktreeDelete is the question about the copy of a session being deleted.
	worktreeDelete worktreeDeleteUI
	// accounts is every agent account the daemon reported, what the settings
	// panel holds while the person edits them, and the account picked for the
	// next conversation.
	accounts accountsState
	// capabilities is the MCP and skill picture the daemon governs, what the
	// Capabilities page holds while the person edits it and the per-account
	// overrides of the isolated accounts.
	capabilities capabilitiesState
	// dispatch is whether agents may hand work to other agents.
	dispatch dispatchSwitch
	// prompt is the agent instructions, the response language and the live
	// preview of the prompt a session would receive.
	prompt promptSettingsState
	// swarm is the two-pool swarm concurrency quota of dispatched tasks.
	swarm swarmQuotaState
	// signIn is the sign-in terminal of one added account while the deck's
	// terminal panel shows it. The terminal the person uses stays as it is.
	signIn *signInSession
	// web is the deck's Browser surface: the system web view and the state
	// of the page it shows.
	web *browserPanel
	// pluginSurfaces holds the rendered plugin surfaces of the deck.
	pluginSurfaces map[string]*pluginSurface
	// themeImport mirrors the theme import path field of the settings panel.
	themeImport *ui.Signal[string]
	// localeNotice is the short confirmation after language packs reload.
	localeNotice *ui.Signal[string]
	// genui is the window's GenUI artifact feed: the inline cards the
	// conversation stream embeds, and the deck surfaces it keeps for later.
	genui *genuiFeed
	// genuiState is the component state of every GenUI artifact the window
	// renders: form signals, tab selections, submit locks and approval
	// decisions. It lives here, not in the element tree, so a streaming update
	// never clears a form draft or an IME composition.
	genuiState *GenUIStateStore
	// stream is the conversation stream's sticky-bottom scroll position and the
	// rendered view of each inline GenUI card.
	stream *conversationStreamState
	// composerDraft is the text the conversation composer holds. It lives on
	// the window and not in the composer's subtree, so a turn streaming in or a
	// switch to another stage view and back never rebuilds the field empty.
	composerDraft *ui.Signal[string]
	// sessionDrafts holds the unsent text of the conversations the window
	// left, by the conversation it was written in, and activeDraftKey names
	// the conversation the text in composerDraft belongs to with activeDraftText
	// being that text as the window last saw it. A draft therefore follows its
	// own conversation, and never shows up in another one. draftKnownSessions
	// is the set of sessions that were there while the new conversation with
	// the composer opened, so the session that conversation becomes is told
	// apart from the ones a person may pick instead.
	sessionDrafts      map[string]string
	activeDraftKey     string
	activeDraftText    string
	draftKnownSessions map[string]bool
	// composerFocus is whether the composer has the keyboard focus, or gets it
	// as soon as it shows.
	composerFocus *ui.Signal[bool]
	// composerImages are the attachments the composer holds until the message
	// they belong to goes out, by the conversation they belong to. A file
	// chosen in one conversation is never shown, nor sent, in another one, and
	// the text draft stays what it always was: the window's. composerImagesRev
	// changes whenever a list does, so the rows showing them build again while
	// the field keeps its text and its input method.
	composerImages map[string][]composerImage
	// composerNextImageID names the entry the next attachment takes in the
	// composer, so the answer of the work preparing it finds its own entry.
	composerNextImageID int
	composerImagesRev   *ui.Signal[uint64]
	// composerNotice says why a file was not attached, and stays until the
	// composer closes or takes another attachment.
	composerNotice *ui.Signal[string]
	// composerDrop marks files dragged over the composer, so it can show where
	// they will land.
	composerDrop *ui.Signal[bool]
	// images keeps the images of the transcript the window read, by id.
	images transcriptImages
	// openedImage names the image the window shows at full size, or the empty
	// string while it shows none.
	openedImage *ui.Signal[string]
	// stagePointer is the last pointer position inside the stage canvas, in
	// canvas coordinates, so a wheel scroll or an arrow key knows which board
	// column it means.
	stagePointer ui.Point
	// stagePointerSet reports whether stagePointer holds a position.
	stagePointerSet bool
	// stageOffset is the canvas origin minus the stage bounds origin: the
	// translation paintStage applies to every draw command. A native overlay
	// anchored to a stage rectangle adds it to reach canvas coordinates, so a
	// popover lands on the card the canvas leaves to it.
	stageOffset ui.Point
	// inspectorWorkID names the work item the board's native Inspector overlay
	// inspects, or the empty string while the Inspector is closed.
	inspectorWorkID *ui.Signal[string]
	// taskComposerOpen mirrors the open state of the board's New task form and
	// taskDraft the title typed into it.
	taskComposerOpen *ui.Signal[bool]
	taskDraft        *ui.Signal[string]
	// taskSaving guards the board writes that are on their way to the daemon, so
	// one press does not write the same task or the same status twice.
	taskSaving bool
	// spotWidgetID names the spot widget artifact the command palette opened,
	// or the empty string while no spot widget is up.
	spotWidgetID *ui.Signal[string]
	// stageCanvasFocus gives the keyboard focus to the focusable canvas of the
	// stage. The overlay code hands it back after a panel that took the
	// keyboard away (the command palette) closed, so Escape reaches the stage
	// key handler that closes the overlay again.
	stageCanvasFocus func()
	// stageCanvasEl is the focusable canvas of the stage. An overlay reads it
	// to convert its own box, which the layout reports in window coordinates,
	// into the canvas coordinates a press carries.
	stageCanvasEl ui.Element
	// hexPopoverEl is the native popover of the hex info card. The press hit
	// test measures the panel that was painted instead of the room the layout
	// reserved for it: the reserve holds the tallest content a card may grow
	// to, and a press on a tile the taller measure would cover belongs to the
	// map.
	hexPopoverEl ui.Element
	// hexPopoverSet is true while hexPopoverEl names the popover the last frame
	// painted, so the hit test never reads a widget that left the tree with
	// the card it belonged to.
	hexPopoverSet bool
	// settingsTab names the open page of the settings panel.
	settingsTab *ui.Signal[string]
	settingsNav settingsNavigation
	// themesExpanded, modelsExpanded and notificationsExpanded control whether
	// long lists show every item or only the initial summary.
	themesExpanded        *ui.Signal[bool]
	modelsExpanded        *ui.Signal[bool]
	notificationsExpanded *ui.Signal[bool]
	// registry holds the editing state of the subscription, model and agent
	// panels the settings window and the setup wizard both draw.
	registry registryState
	// companion holds the Mobile Companion section of the Integrations page:
	// the remote listener, the pairing code and the paired devices.
	companion companionState
	// logoClient fetches the provider logos the official ACP Registry publishes
	// for agents the window has not embedded. A test injects its own client; a
	// demo window leaves it nil, so it never reaches the network.
	logoClient *http.Client
	// options holds the model and thought level menus below the composer: the
	// answer of the agent in use, and the values the user picked for it.
	options optionPicker
	// fonts holds the family fields of the three text roles.
	fonts typographyState
	// numbers holds the text of the numeric fields of the settings panel: the
	// three font sizes and the interface zoom.
	numbers settingsNumbers
	// daemon records the local honeycombd the Services page reports.
	daemon daemonState
	// wizardOpen mirrors the onboarding controller, so the setup wizard can be
	// a modal dialog.
	wizardOpen *ui.Signal[bool]
	// ctx is the window context, kept so a wake-up can be scheduled on its
	// loop.
	ctx *ui.Context
	// intellectWakeAt is the instant the armed Intellect wake-up fires, and
	// intellectCancel cancels the wake-up waiting for it. The Intellect guard
	// rails are measured in time nothing else repaints the window for (a cool
	// down, an expiry, a follow interval), so the window arms a wake-up for the
	// deadline the controller names instead of polling every frame.
	intellectWakeAt time.Time
	intellectCancel func()
	// planDispatch holds the interactive state of inline plan cards in the
	// conversation stream.
	planDispatch planDispatchState
	// usagePageOpen tracks whether the dedicated T3 Code-style Usage page is
	// shown in the main stage.
	usagePageOpen *ui.Signal[bool]
}

// NewModel wraps a shell and the demo workspace it was loaded with.
func NewModel(shell *app.Shell, demo Demo, now func() time.Time) (*Model, error) {
	if shell == nil {
		return nil, fmt.Errorf("studio: nil shell")
	}
	if now == nil {
		now = time.Now
	}
	m := &Model{
		shell:             shell,
		demo:              demo,
		now:               now,
		rev:               ui.NewSignal(uint64(0)),
		status:            ui.NewSignal(""),
		paletteOpen:       ui.NewSignal(false),
		paletteQuery:      ui.NewSignal(""),
		surfaceMenuOpen:   ui.NewSignal(false),
		agentPickerOpen:   ui.NewSignal(false),
		projectPickerOpen: ui.NewSignal(false),
		sessions:          newSessionDialogs(),
		botQuery:          ui.NewSignal(""),
		mode:              ModeDemo,
		live:              &liveState{},
		ws:                &workspaceState{},
		web:               newBrowserPanel(),
		genui:             newGenUIFeed(),
		genuiState:        NewGenUIStateStore(),
		stream:            newConversationStreamState(),
		composerDraft:     ui.NewSignal(""),
		sessionDrafts:     map[string]string{},
		composerFocus:     ui.NewSignal(false),

		composerImagesRev:     ui.NewSignal(uint64(0)),
		composerNotice:        ui.NewSignal(""),
		avatarNotice:          ui.NewSignal(""),
		composerDrop:          ui.NewSignal(false),
		openedImage:           ui.NewSignal(""),
		themeImport:           ui.NewSignal(""),
		localeNotice:          ui.NewSignal(""),
		settingsTab:           ui.NewSignal(settingsTabGeneral),
		settingsNav:           newSettingsNavigation(),
		themesExpanded:        ui.NewSignal(false),
		modelsExpanded:        ui.NewSignal(false),
		notificationsExpanded: ui.NewSignal(false),
		registry:              newRegistryState(),
		companion:             newCompanionState(),
		options:               newOptionPicker(),
		accounts:              newAccountsState(),
		capabilities:          newCapabilitiesState(),
		fonts:                 newTypographyState(),
		numbers:               newSettingsNumbers(),
		daemon:                newDaemonState(),
		wizardOpen:            ui.NewSignal(false),
		inspectorWorkID:       ui.NewSignal(""),
		taskComposerOpen:      ui.NewSignal(false),
		taskDraft:             ui.NewSignal(""),
		spotWidgetID:          ui.NewSignal(""),

		pluginSurfaces: map[string]*pluginSurface{},
		planDispatch:   newPlanDispatchState(),
		usagePageOpen:  ui.NewSignal(false),
		prompt:         newPromptSettingsState(),
		swarm:          newSwarmQuotaState(),
	}
	pal, err := m.resolvePalette()
	if err != nil {
		return nil, err
	}
	m.pal = ui.NewSignal(pal)
	m.accentDraft = newAccentInput(pal.Honey)
	m.files = newDeckBuffers(demo)
	m.workspaces = map[string]*workspaceState{"": m.ws}
	m.ws.files = m.files
	m.terms = map[string]*terminalSession{}
	m.registerStudioCommands()
	// The press that asks for the first bot opens the bot editor dialog of this
	// window, so a window whose host wired no form of its own still lands on the
	// form instead of a notice.
	m.SetBotCreate(func() { m.openBotEditorDialog(nil) })
	// The demo workspace carries its own inline GenUI cards, so a window with
	// no daemon still shows every kind of card the stream can hold.
	m.loadGenUIDemo()
	// app.NewShell opens the setup wizard on a clean install so a plain shell
	// never starts without offering it. A window model starts with the wizard
	// closed instead: the entry point opens it once the window is on screen,
	// so a headless model keeps the whole window usable and the wizard never
	// covers the work a caller drove before the window appeared.
	if shell.Onboarding().IsOpen() {
		shell.Onboarding().Close()
	}
	return m, nil
}

// NewDemoModel builds a model over a fresh demo shell.
func NewDemoModel(now func() time.Time, platform app.Platform) (*Model, error) {
	shell, demo, err := NewDemoShell(now, platform)
	if err != nil {
		return nil, err
	}
	return NewModel(shell, demo, now)
}

// OnAppearance registers the host callback that follows the active theme's
// light or dark kind, such as the native title bar appearance. It runs once
// when the view mounts and after every theme switch.
func (m *Model) OnAppearance(fn func(dark bool)) { m.onAppearance = fn }

// Shell returns the wrapped shell.
func (m *Model) Shell() *app.Shell { return m.shell }

// Palette returns the palette currently shown, without tracking it.
func (m *Model) Palette() *Palette { return m.pal.Peek() }

// ZoomIn raises the interface zoom one step.
func (m *Model) ZoomIn() {
	m.act(func() error {
		_, err := m.shell.ZoomIn()
		return err
	})
}

// ZoomOut lowers the interface zoom one step.
func (m *Model) ZoomOut() {
	m.act(func() error {
		_, err := m.shell.ZoomOut()
		return err
	})
}

// ZoomReset restores the interface zoom to 100 percent.
func (m *Model) ZoomReset() {
	m.act(func() error {
		_, err := m.shell.ZoomReset()
		return err
	})
}

// resolvePalette resolves the shell's active palette.
func (m *Model) resolvePalette() (*Palette, error) {
	return newPalette(m.shell.ActivePalette(), m.shell.Themes().Active(), m.shell.ThemeGeneration())
}

// act runs one shell action, records its error and refreshes every binding
// that reads the shell. It is the only way views change shell state.
func (m *Model) act(action func() error) {
	if m.surfaceMenuOpen != nil && m.surfaceMenuOpen.Peek() {
		m.surfaceMenuOpen.Set(false)
	}
	theme := m.shell.Themes().Active().ID
	err := action()
	if err != nil {
		m.status.Set(err.Error())
	} else {
		m.status.Set("")
	}
	m.syncSelection()
	if m.shell.Themes().Active().ID != theme {
		m.syncThemeToDaemon()
	}
	m.attend()
	m.refresh()
}

// refresh re-resolves the palette after a theme switch and bumps the shell
// revision.
func (m *Model) refresh() {
	// The conversation on screen may have changed since the last update, and
	// each conversation keeps the text that was left unsent in it.
	m.syncDraft()
	if open := m.shell.Onboarding().IsOpen(); m.wizardOpen.Peek() != open {
		m.wizardOpen.Set(open)
	}
	if current := m.pal.Peek(); current == nil || current.Generation != m.shell.ThemeGeneration() || current.ThemeID != m.shell.Themes().Active().ID {
		if pal, err := m.resolvePalette(); err == nil {
			m.pal.Set(pal)
		} else {
			m.status.Set(err.Error())
		}
	}
	m.syncOptions()
	// Keep the stage's empty-state guidance in the active display language.
	m.shell.Stage().SetLocale(m.locale())
	// Approving happens as the window updates, so a request that lands while
	// the switch is on, and a request that already waits when it is turned on,
	// are answered without waiting for another reason to update.
	m.syncAutoApprove()
	m.followPromptEvents()
	m.rev.Set(m.rev.Peek() + 1)
}

// followPromptEvents reads the prompt settings and the swarm concurrency quota
// again after daemon events landed, while the settings window shows the Agents
// page. honeycombd publishes a change to either, and a window that missed it
// would show the policy it read first; a page that is away reads when it comes
// back.
func (m *Model) followPromptEvents() {
	if !m.shell.SettingsOpen() || m.settingsTab.Peek() != settingsTabAgents {
		return
	}
	switch m.settingsNav.section.Peek() {
	case "Agent instructions":
		m.showPromptSettings()
	case "Swarm concurrency":
		m.showSwarmQuota()
	}
}

// read tracks the shell revision and returns the shell, for bindings.
func (m *Model) read() *app.Shell {
	m.rev.Get()
	return m.shell
}

// registerStudioCommands adds the commands only the window can run to the
// shell's palette index: picking a session or a bot, and switching projects.
func (m *Model) registerStudioCommands() {
	index := m.shell.Index()
	for _, command := range []app.Command{
		{ID: "studio.session.new", Title: "New Session", Category: "Sessions", Run: m.startNewSession},
		{ID: "studio.project.add", Title: "Add Project", Category: "Projects", Run: func() error {
			m.addProject()
			return nil
		}},
		{ID: "studio.intellect.follow", Title: "Toggle Intellect Auto-follow", Category: "Intellect", Run: func() error {
			m.toggleIntellectAutoFollow()
			return nil
		}},
		{ID: "studio.intellect.mute", Title: "Toggle Intellect Mute", Category: "Intellect", Run: func() error {
			m.toggleIntellectMute()
			return nil
		}},
	} {
		_ = index.Register(command)
	}
	m.syncSessionCommands()
	botIDs := map[string]bool{}
	for _, bot := range m.shell.Bots() {
		botIDs[bot.ID] = true
		_ = index.Register(botMessageCommand(m, bot.ID, bot.Title))
	}
	// The bots this computer holds answer the same shortcut, so a bot the
	// person created is reachable from the palette the sidebar shows it in.
	for _, bot := range m.shell.LocalBots() {
		if botIDs[bot.ID] {
			continue
		}
		botIDs[bot.ID] = true
		_ = index.Register(botMessageCommand(m, bot.ID, botName(bot)))
	}
	_ = index.Register(app.Command{
		ID: "studio.bot.new", Title: "Create a bot", Category: "Bots",
		Run: func() error {
			m.startBotCreateForm()
			return nil
		},
	})
	_ = index.Register(app.Command{
		ID: "studio.bot.settings", Title: "Open Bots Settings", Category: "Bots",
		Run: func() error {
			m.openSettingsPage(settingsTabBots)
			return nil
		},
	})
	for _, project := range m.shell.Rail().Projects() {
		id := project.ID
		_ = index.Register(app.Command{
			ID: "studio.project." + id, Title: "Switch Project: " + project.Name, Category: "Projects",
			Run: func() error {
				_, err := m.shell.SelectProject(id)
				return err
			},
		})
	}
	_ = index.Register(app.Command{
		ID: "studio.usage.open", Title: "Open Usage", Category: "View", Keybinding: "Cmd+4",
		Run: func() error {
			m.openUsagePage()
			return nil
		},
	})
	_ = index.Register(app.Command{
		ID: "studio.theme.import", Title: "Import VS Code Theme (JSON/JSONC)", Category: "Appearance",
		Run: func() error {
			m.shell.OpenSettings()
			return nil
		},
	})
	for _, opt := range i18n.Supported() {
		code := opt.Code
		_ = index.Register(app.Command{
			ID:       "studio.locale." + string(code),
			Title:    "Language: " + opt.NativeLabel,
			Category: "Language",
			Run: func() error {
				_, err := m.shell.SetLocale(string(code))
				return err
			},
		})
	}
	for _, manifest := range m.shell.LivePlugins() {
		category := manifest.Name
		for _, contributed := range manifest.Contributes.Commands {
			cmdID := contributed.ID
			cat := strings.TrimSpace(contributed.Category)
			if cat == "" {
				cat = category
			}
			_ = index.Register(app.Command{
				ID:         "plugin:" + manifest.ID + ":" + cmdID,
				Title:      contributed.Title,
				Category:   cat,
				Keybinding: contributed.Keybinding,
				PluginID:   manifest.ID,
				Run: func() error {
					return m.runPluginCommand(cmdID)
				},
			})
		}
	}
}

// botMessageCommand is the palette command that opens the conversation of one
// bot: it turns the window to bot mode when another mode is on screen and then
// selects the row of the bot, which is the row the sidebar shows.
func botMessageCommand(m *Model, id, title string) app.Command {
	return app.Command{
		ID: "studio.bot." + id, Title: "Message Bot: " + title, Category: "Bots",
		Run: func() error {
			if m.shell.Rail().Mode() != rail.ModeBotDM {
				if _, err := m.shell.ToggleBotDM(); err != nil {
					return err
				}
			}
			_, err := m.shell.SelectChannel(id)
			return err
		},
	}
}

// sessionCommandPrefix starts the id of the commands that open a session.
const sessionCommandPrefix = "studio.session.open."

// syncSessionCommands brings the sessions the command palette finds in step
// with the sidebar: a new title is found, and a deleted session is not.
func (m *Model) syncSessionCommands() {
	var commands []app.Command
	for _, session := range m.shell.Sessions() {
		id := session.ID
		commands = append(commands, app.Command{
			ID: sessionCommandPrefix + id, Title: "Open Session: " + session.Title, Category: "Sessions",
			Run: func() error {
				_, err := m.shell.SelectChannel(id)
				return err
			},
		})
	}
	if err := m.shell.Index().Sync(sessionCommandPrefix, commands); err != nil {
		m.status.Set(err.Error())
	}
}

// initials returns up to two letters naming a project slot.
func initials(name string) string {
	fields := strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '-' || r == '_' })
	var out []rune
	for _, field := range fields {
		runes := []rune(field)
		if len(runes) == 0 {
			continue
		}
		out = append(out, runes[0])
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 1 {
		runes := []rune(name)
		for _, r := range runes[1:] {
			if r >= 'A' && r <= 'Z' {
				out = append(out, r)
				break
			}
		}
	}
	return strings.ToUpper(string(out))
}

// workspaceRunner runs one command for the deck's pull request panel.
type workspaceRunner = workspace.Runner
