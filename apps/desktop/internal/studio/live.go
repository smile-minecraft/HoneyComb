package studio

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DataMode says where the window's data comes from.
type DataMode string

const (
	// ModeLive is a window driven by a connected honeycombd.
	ModeLive DataMode = "live"
	// ModeDemo is the built-in sample workspace the -demo flag asks for.
	ModeDemo DataMode = "demo"
	// ModeStandalone is a clean workspace with no daemon behind it: no bots, no
	// projects and no sample data, so a first run starts empty and offers to
	// start honeycombd instead of inventing content.
	ModeStandalone DataMode = "standalone"
)

// Options open a Studio window over a daemon or over the demo workspace.
type Options struct {
	// Now is the clock; nil selects time.Now.
	Now func() time.Time
	// Platform selects the menu flavour.
	Platform app.Platform
	// Link is the connected daemon; nil opens the demo workspace.
	Link *daemonlink.Link
	// Snapshot is a snapshot already read over Link; nil reads one.
	Snapshot *daemonlink.Snapshot
	// DemoReason tells the demo banner why no daemon is connected.
	DemoReason string
	// Root is the project root the deck shows in demo mode; empty keeps the
	// demo files. In live mode the active project's root wins.
	Root string
	// ConfigPath persists the layout and settings; empty keeps them in memory.
	ConfigPath string
	// PRRunner runs gh for the pull request panel; nil runs the local gh.
	PRRunner workspace.Runner
	// PRInputRunner runs the commands of the pull request flows with text on
	// their standard input; nil derives it from PRRunner.
	PRInputRunner workspace.InputRunner
	// Standalone opens a clean empty workspace instead of the demo workspace
	// while Link is nil. It is how a first run looks before honeycombd starts.
	Standalone bool
	// DataDir is the honeycombd data directory the Services page reports.
	DataDir string
	// DaemonBinary is the honeycombd executable found on this machine, empty
	// when none was found.
	DaemonBinary string
	// PickFolder opens the native folder dialog in the given display language
	// and returns the chosen folder, or an empty path when the user cancels.
	// Nil disables adding projects.
	PickFolder func(locale i18n.Locale) (string, error)
	// PickImages opens the native file dialog for images and returns the
	// chosen paths, or none when the user cancels. A window that is not given
	// one opens the dialog of the system it is drawn in, and a headless render,
	// which has no such dialog, says so in the composer instead of taking the
	// process down. Dropping and pasting images work either way.
	PickImages func() ([]string, error)
	// PickAttachments opens the native file dialog for the files a message
	// carries and returns the chosen paths, or none when the user cancels. Nil
	// uses the dialog of the system the window is drawn in.
	PickAttachments func() ([]string, error)
	// StartDaemon starts honeycombd and returns a link to it; nil hides the
	// retry button of the Services page.
	StartDaemon func(ctx context.Context) (*daemonlink.Link, error)
	// KeepStarting makes a window that opened without a daemon go on starting
	// one by itself.
	KeepStarting bool
}

// liveState is what a window keeps about its daemon.
type liveState struct {
	mu       sync.Mutex
	link     *daemonlink.Link
	snapshot daemonlink.Snapshot
	lastSeq  int64
	// ctx ends when the window stops following the daemon.
	ctx     context.Context
	cancel  context.CancelFunc
	started bool
	// genuiStarted guards the GenUI stream, and genuiCancel stops it when the
	// window closes.
	genuiStarted bool
	genuiCancel  context.CancelFunc
	// genuiStatus is the last status line of the GenUI feed.
	genuiStatus string
	reason      string
	project     string
	session     string
	// transcript is the session whose messages the window holds. It differs
	// from session while the messages of that one are on their way.
	transcript string
	// usageAsked numbers the usage requests; only the answer to the last one
	// is shown, because an older one says less or is about another session.
	usageAsked int
	reloads    int
	// botCreate opens the form that creates a bot. A host that has the form
	// hands it in through SetBotCreate; nil leaves the press to say where the
	// action lands.
	botCreate func()
}

// themeAliases maps the daemon's theme catalog onto Studio themes.
var themeAliases = map[string]string{
	"honeycomb-dark":     theme.PresetMidnightPlumDarkID,
	"honeycomb-light":    theme.PresetDaylightHoneycombID,
	"honeycomb-contrast": theme.PresetHoneycombContrastID,
}

// daemonThemeFor maps a Studio theme back to the daemon catalog.
func daemonThemeFor(studioID string) (string, bool) {
	for daemonID, id := range themeAliases {
		if id == studioID {
			return daemonID, true
		}
	}
	return "", false
}

// Open builds a window model. With a link it loads the daemon's read models
// and becomes a live window; without one it opens the demo workspace and says
// so on screen.
func Open(ctx context.Context, opts Options) (*Model, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Link == nil {
		var model *Model
		if opts.Standalone {
			clean, err := newStandaloneModel(opts)
			if err != nil {
				return nil, err
			}
			model = clean
		} else {
			demo, err := NewDemoModel(opts.Now, opts.Platform)
			if err != nil {
				return nil, err
			}
			model = demo
		}
		model.live.reason = opts.DemoReason
		if model.live.reason == "" {
			model.live.reason = model.t("Background service is not connected")
		}
		// The demo workspace explains one Intellect finding of its own, so a
		// window standing in for an unreachable daemon still shows the
		// suggestion strip the daemon would have driven.
		model.loadIntellectDemo()
		model.prRunner = opts.PRRunner
		model.prInputRunner = opts.PRInputRunner
		model.pickFolder = opts.PickFolder
		model.pickImages = opts.PickImages
		model.pickAttachmentFiles = opts.PickAttachments
		model.daemon.DataDir = opts.DataDir
		model.daemon.Binary = opts.DaemonBinary
		model.daemon.Start = opts.StartDaemon
		model.daemon.keepStarting = opts.KeepStarting && opts.StartDaemon != nil
		model.daemon.busy.Set(model.daemon.keepStarting)
		if opts.Root != "" {
			model.setRoot(opts.Root)
		}
		return model, nil
	}
	snap := daemonlink.Snapshot{}
	if opts.Snapshot != nil {
		snap = *opts.Snapshot
	} else {
		loaded, err := opts.Link.LoadFull(ctx)
		if err != nil {
			return nil, err
		}
		snap = loaded
	}
	last, err := opts.Link.LastSeq(ctx)
	if err != nil && !daemonlink.IsMethodNotFound(err) {
		return nil, err
	}
	cfg := app.DefaultConfig()
	cfg.Layout.WindowWidth = DefaultWindowWidth
	cfg.Layout.WindowHeight = DefaultWindowHeight
	if id, ok := themeAliases[snap.Theme.ID]; ok {
		cfg.Settings.ThemeID = id
	}
	ws := snapshotWorkspace(snap)
	shell, err := app.NewShell(app.Options{
		Config: cfg, ConfigPath: opts.ConfigPath, Projects: ws.Projects, Sessions: ws.Sessions, Bots: ws.Bots,
		Platform: opts.Platform, Now: opts.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("studio: assemble live shell: %w", err)
	}
	model, err := NewModel(shell, Demo{}, opts.Now)
	if err != nil {
		return nil, err
	}
	model.mode = ModeLive
	model.prRunner = opts.PRRunner
	model.prInputRunner = opts.PRInputRunner
	model.pickFolder = opts.PickFolder
	model.pickImages = opts.PickImages
	model.pickAttachmentFiles = opts.PickAttachments
	model.daemon.DataDir = opts.DataDir
	model.daemon.Binary = opts.DaemonBinary
	model.daemon.Start = opts.StartDaemon
	model.live.link = opts.Link
	model.live.lastSeq = last
	if err := model.applySnapshot(snap); err != nil {
		return nil, err
	}
	if model.shell.Sidebar().SelectedID() == "" && len(snap.Projects) > 0 {
		_, _ = model.shell.SelectChannel(sidebar.ChannelHexMapID)
	}
	model.loadActiveSession()
	model.syncSessionWorkspace()
	if _, ok := model.selectedSession(); !ok && len(snap.Sessions) > 0 {
		model.loadUsage(snap.Sessions[0].ID)
	}
	return model, nil
}

// Notify shows a line of text to the user, for example why something of the
// window does not work.
func (m *Model) Notify(text string) { m.status.Set(text) }

// Mode reports where the window's data comes from.
func (m *Model) Mode() DataMode { return m.mode }

// ModeDetail describes the data source: the daemon endpoint, or why the
// window runs on the demo workspace.
func (m *Model) ModeDetail() string {
	if m.mode == ModeLive && m.live.link != nil {
		return "Background service " + m.live.snapshot.Health.Version + " at " + m.live.link.Endpoint()
	}
	return m.live.reason
}

// Snapshot reports the last daemon snapshot the window applied.
func (m *Model) Snapshot() daemonlink.Snapshot {
	m.live.mu.Lock()
	defer m.live.mu.Unlock()
	return m.live.snapshot
}

// LiveReloads reports how many event-driven reloads the window applied.
func (m *Model) LiveReloads() int {
	m.live.mu.Lock()
	defer m.live.mu.Unlock()
	return m.live.reloads
}

// applySnapshot feeds one daemon snapshot into the shell. It keeps every
// selection, so an update arriving while the user works changes only data. The
// snapshot's account list counts as the read it is, taken when this call is
// made.
func (m *Model) applySnapshot(snap daemonlink.Snapshot) error {
	return m.applySnapshotAt(snap, m.beginAccountsRead())
}

// applySnapshotAt feeds one daemon snapshot whose account list was read under
// gen, so an answer that lands after a newer list read does not replace it.
func (m *Model) applySnapshotAt(snap daemonlink.Snapshot, gen uint64) error {
	m.live.mu.Lock()
	m.live.snapshot = snap
	m.live.mu.Unlock()
	if err := m.replaceWorkspace(snap); err != nil {
		return err
	}
	if m.shell.Rail().ActiveProjectID() == "" && len(snap.Projects) > 0 {
		if _, err := m.shell.SelectProject(snap.Projects[0].ID); err != nil {
			return err
		}
		if err := m.replaceWorkspace(snap); err != nil {
			return err
		}
	}
	m.applyProjectData()
	m.applyAgents(snap)
	m.applyAccounts(snap, gen)
	if err := m.shell.SyncNotifications(daemonlink.Notifications(snap.Notifications), validBadge(snap.Badge, m.now())); err != nil {
		return err
	}
	m.registerStudioCommands()
	m.attend()
	m.syncSessionWorkspace()
	m.attendWorktreeDelete()
	return nil
}

// supportedRailAccents lists the project rail accent tokens accepted by the
// rail controller. Cycling strictly through these keeps 3+ project workspaces
// valid when assembling or replacing the shell.
var supportedRailAccents = []string{rail.TokenAccentHoney, rail.TokenAccentBot}

// snapshotWorkspace converts a daemon snapshot into a shell workspace while
// keeping every project slot on a rail-supported accent token.
func snapshotWorkspace(snap daemonlink.Snapshot) app.Workspace {
	ws := snap.Workspace()
	if len(ws.Projects) == 0 {
		return ws
	}
	projects := make([]rail.ProjectSlot, len(ws.Projects))
	copy(projects, ws.Projects)
	for i := range projects {
		projects[i].Accent = supportedRailAccents[i%len(supportedRailAccents)]
	}
	ws.Projects = projects
	return ws
}

// replaceWorkspace puts a snapshot into the shell with the sessions of the
// active project only: a session is always about one project.
func (m *Model) replaceWorkspace(snap daemonlink.Snapshot) error {
	if active := m.shell.Rail().ActiveProjectID(); active != "" {
		snap.Sessions = projectSessions(snap.Sessions, active)
	}
	return m.shell.ReplaceWorkspace(snapshotWorkspace(snap))
}

// validBadge stamps a zero badge so it validates.
func validBadge(state protocol.NotificationBadgeState, now time.Time) protocol.NotificationBadgeState {
	if state.UpdatedAt.IsZero() {
		state.UpdatedAt = now.UTC()
	}
	return state
}

// applyProjectData shows the active project's work items, hex map and file
// tree.
func (m *Model) applyProjectData() {
	if m.mode != ModeLive {
		return
	}
	snap := m.Snapshot()
	project := m.shell.Rail().ActiveProjectID()
	m.shell.ApplyWorkItems(daemonlink.WorkItems(snap.Work, project))
	if hex, ok := daemonlink.HexMapWithSessions(snap.Work, snap.Sessions, project, m.now()); ok {
		m.shell.ApplyHexMapSnapshot(hex)
	} else {
		m.shell.ApplyHexMapSnapshot(protocol.PlanHexMapSnapshot{ProjectID: project})
	}
	if project != m.live.project {
		m.live.project = project
		// The own copy switch belongs to the project it was turned on in.
		m.worktree.own = false
		if err := m.replaceWorkspace(snap); err != nil {
			m.status.Set(err.Error())
		}
		m.syncSessionCommands()
		if root := snap.ProjectRoot(project); root != "" {
			m.setRoot(root)
		}
	}
}

// syncSelection follows a project or session the user picked: a new project
// shows its work and files, a new session loads its own transcript.
func (m *Model) syncSelection() {
	if m.mode == ModeLive && m.shell.Rail().ActiveProjectID() != m.live.project {
		m.applyProjectData()
	}
	// A bot direct message reads the session the bot runs, so the bot row the
	// sidebar selected is not itself the conversation key.
	if selected := m.conversationID(); selected != m.live.session {
		m.loadActiveSession()
	}
	m.syncSessionWorkspace()
}

// selectedSession reports the selected sidebar session, if one is.
func (m *Model) selectedSession() (sidebar.Session, bool) {
	id := m.shell.Sidebar().SelectedID()
	for _, session := range m.shell.Sessions() {
		if session.ID == id {
			return session, true
		}
	}
	return sidebar.Session{}, false
}

// loadActiveSession shows the transcript of the selected session: the
// daemon's messages in live mode, the demo messages of that session in demo
// mode. Another session's messages never leak into it.
func (m *Model) loadActiveSession() {
	// A bot direct message reads the session the bot runs: the bot row names
	// the bot itself, not the session the daemon stores its conversation in.
	id := m.conversationID()
	m.live.session = id
	// The conversation that comes on screen gets back the text that was left
	// unsent in it, and keeps the text of the one that leaves.
	m.syncDraft()
	m.resetSessionRun(id)
	// A session made from a new conversation takes the Auto-approve switch that
	// conversation was given; one the daemon already had keeps its own.
	m.inheritAutoApprove(id)
	// The picture that was open belongs to the transcript that leaves, and the
	// images of the composer belong to the conversation they were chosen in:
	// the row that shows them is built again for the one that is now on screen.
	m.openedImage.Set("")
	m.bumpComposerImages()
	conversation := m.shell.Stage().Conversation()
	if m.mode != ModeLive {
		if len(m.demo.Sessions) == 0 {
			return
		}
		if m.shell.Rail().Mode() == rail.ModeBotDM {
			// A bot direct message has its own conversation, and a demo window
			// has no history for it: the stream stays empty instead of showing
			// a project session's transcript under a bot's name.
			conversation.Clear()
			m.syncConversationArtifacts()
			return
		}
		show := id
		if !m.isSession(show) {
			show = m.demo.Sessions[0].ID
		}
		conversation.Clear()
		for _, message := range m.demo.Messages {
			if message.SessionID == show {
				conversation.AppendMessage(message)
			}
		}
		for _, group := range m.demo.WorkGroups {
			if group.SessionID == show {
				m.shell.Stage().UpsertWorkGroup(group)
			}
		}
		// The transcript was just replaced, so the inline GenUI cards of the
		// session are installed again below the turn that produced them.
		m.syncConversationArtifacts()
		return
	}
	conversation.Clear()
	m.loadTranscript()
}

// transcriptLoading reports whether the messages of the open session are still
// on their way, so that a session with messages never looks empty first.
func (m *Model) transcriptLoading() bool {
	if m.mode != ModeLive {
		return false
	}
	id := m.conversationID()
	return id != "" && m.isSession(id) && m.live.transcript != id
}

// loadTranscript reads the messages, the persisted work groups, the run and
// the usage of the open session and puts them in place of what is on screen.
func (m *Model) loadTranscript() {
	id := m.live.session
	if id == "" || !m.isSession(id) {
		return
	}
	link := m.live.link
	m.loadUsage(id)
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		messages, err := link.Messages(ctx, id)
		var groups []protocol.TurnWorkGroup
		if err == nil {
			const (
				liveWorkGroupsLimit         = 50
				liveWorkGroupsFallbackLimit = 10
			)
			loadedGroups, wgErr := link.SessionWorkGroups(ctx, id, liveWorkGroupsLimit)
			if wgErr != nil && !daemonlink.IsMethodNotFound(wgErr) {
				loadedGroups, wgErr = link.SessionWorkGroups(ctx, id, liveWorkGroupsFallbackLimit)
			}
			if wgErr == nil {
				groups = loadedGroups
			}
		}
		return func() {
			if m.live.session != id {
				return
			}
			m.live.transcript = id
			if err != nil {
				m.status.Set(m.tf("Could not load the session: %s", reason(err)))
				m.refresh()
				return
			}
			conversation := m.shell.Stage().Conversation()
			conversation.Clear()
			// The images of the transcript that left the window go with it: the
			// ones this transcript carries are read again as they show.
			m.images.forget()
			restoreTranscriptEntries(conversation, daemonlink.Messages(messages), groups)
			m.syncConversationArtifacts()
			m.loadSessionRun()
			m.refresh()
		}
	})
}

// isSession reports whether id names a sidebar session, or the session the bot
// the window shows runs. A bot session stays out of the sidebar session list,
// while the run and the transcript of that session are read all the same.
func (m *Model) isSession(id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	for _, session := range m.shell.Sessions() {
		if session.ID == id {
			return true
		}
	}
	return m.botSessionID() == id
}

// sendMessage delivers what the composer sent. A live window posts it to the
// selected session on the daemon, which stores and broadcasts it; the demo
// window shows it locally.
func (m *Model) sendMessage(text string) {
	m.sendMessageAttachments(text, nil)
}

// sendMessageImages delivers what the composer sent together with the images
// it held. A message may be images alone. It is the entry point for callers
// that only hold image bytes; the composer sends named attachments through
// sendMessageAttachments.
func (m *Model) sendMessageImages(text string, images [][]byte) {
	attachments := make([]attachmentPayload, 0, len(images))
	for _, data := range images {
		attachments = append(attachments, attachmentPayload{Data: data})
	}
	m.sendMessageAttachments(text, attachments)
}

// sendMessageAttachments delivers what the composer sent together with the
// images and files it held. A message may be attachments alone: its session is
// then named after the first file, or "Images" when it carries pictures only.
func (m *Model) sendMessageAttachments(text string, attachments []attachmentPayload) {
	text = strings.TrimSpace(text)
	if text == "" && len(attachments) == 0 {
		return
	}
	if m.mode == ModeStandalone {
		m.restoreDraft(text)
		m.restoreAttachments(attachments)
		m.status.Set(errNoDaemon.Error())
		return
	}
	if m.mode != ModeLive {
		m.echoLocalMessageAttachments(text, attachments)
		return
	}
	// A bot direct message writes into the session the bot runs; the project
	// pipeline below would open a session of the project instead.
	if m.sendBotMessageAttachments(text, attachments) {
		return
	}
	session, ok := m.selectedSession()
	if !ok {
		next := m.nextAgent()
		if next.ID == "" {
			m.restoreDraft(text)
			m.restoreAttachments(attachments)
			m.status.Set(m.t("No coding agent is ready yet. Set one up, then send the message again."))
			m.openAgentSetup()
			return
		}
		if m.chosenAccountRemoved(next.ID) {
			// The picked account is gone: the message waits for another pick
			// instead of going out in the default account.
			m.restoreDraft(text)
			m.restoreAttachments(attachments)
			m.status.Set(m.t("Account removed. Pick another account."))
			m.refresh()
			return
		}
		if m.worktree.creating[m.newConversationHere()] {
			// The conversation the person is writing in is on its way: a second
			// message would open another one with a copy of its own.
			m.restoreDraft(text)
			m.restoreAttachments(attachments)
			m.status.Set(m.t("The working copy is still being made. Send this once the conversation opens."))
			m.refresh()
			return
		}
		m.createSessionWithAttachments(text, attachments)
		return
	}
	m.postAttachments(session.ID, text, attachments)
}

// sendBotMessageAttachments delivers what the composer sent to the session the
// selected bot runs, with the files it carries. It reports whether the message
// belonged to a bot conversation.
func (m *Model) sendBotMessageAttachments(text string, attachments []attachmentPayload) bool {
	if !m.botMode() {
		return false
	}
	bot, ok := m.selectedBot()
	if !ok {
		m.restoreDraft(text)
		m.restoreAttachments(attachments)
		m.reportBotSend(m.t("Pick a bot on the left to write to it."))
		return true
	}
	session := strings.TrimSpace(bot.SessionID)
	if session == "" {
		m.restoreDraft(text)
		m.restoreAttachments(attachments)
		m.reportBotSend(m.tf("The bot \"%s\" holds no conversation session yet. The background service opens one when the bot first answers.", botName(bot)))
		return true
	}
	m.postAttachments(session, text, attachments)
	return true
}

// echoLocalMessage shows a message the demo workspace sent, images and files
// and all.
func (m *Model) echoLocalMessage(text string, images [][]byte) {
	attachments := make([]attachmentPayload, 0, len(images))
	for _, data := range images {
		attachments = append(attachments, attachmentPayload{Data: data})
	}
	m.echoLocalMessageAttachments(text, attachments)
}

// echoLocalMessageAttachments shows a message the demo workspace sent: a
// picture keeps its bytes for the thumbnail and the lightbox, a file keeps its
// name, type and size for its card.
func (m *Model) echoLocalMessageAttachments(text string, attachments []attachmentPayload) {
	conversation := m.shell.Stage().Conversation()
	id := fmt.Sprintf("local-%d", len(conversation.Entries())+1)
	messages := make([]stage.MessageImage, 0, len(attachments))
	for index, attachment := range attachments {
		ref := fmt.Sprintf("%s-attachment-%d", id, index+1)
		if payloadIsImage(attachment) {
			image := m.keepLocalImage(ref, attachment.Data)
			image.Name = attachment.Name
			messages = append(messages, image)
			continue
		}
		messages = append(messages, stage.MessageImage{
			ID: ref, Name: attachment.Name, MIMEType: attachment.MIMEType, Bytes: len(attachment.Data),
		})
	}
	message := stage.BotMessage{
		ID:          id,
		SessionID:   m.shell.Sidebar().SelectedID(),
		Author:      "You",
		FromUser:    true,
		Timestamp:   m.now(),
		Text:        text,
		Attachments: messages,
	}
	conversation.AppendMessage(message)
	if m.mode != ModeDemo {
		return
	}
	// The demo workspace keeps its own transcript: the message, and the answer
	// the window gives it, are recorded there, so a session the window shows
	// again still holds what was sent in it.
	answer := m.demoReply(message)
	m.demo.Messages = append(m.demo.Messages, message, answer)
	conversation.AppendMessage(answer)
}

// demoReplyText is what a demo window answers a message with. A window that
// runs without honeycombd has no agent to hand the words to, and a send that
// answered nothing at all, with no reply, no error and no loading, read as a
// control that did nothing.
const demoReplyText = "The demo workspace answers locally. This window runs without the background service, so no agent received your message."

// demoReply builds the answer of the demo workspace to one message.
func (m *Model) demoReply(sent stage.BotMessage) stage.BotMessage {
	return stage.BotMessage{
		ID:        sent.ID + "-reply",
		SessionID: sent.SessionID,
		Author:    "HoneyComb",
		Badge:     stage.BadgeApp,
		Timestamp: m.now().Add(time.Second),
		Text:      demoReplyText,
	}
}

// postMessage sends one message of images to a session on the daemon. It is
// the entry point for callers that only hold image bytes; the composer sends
// named attachments through postAttachments.
func (m *Model) postMessage(sessionID, text string, images [][]byte) {
	attachments := make([]attachmentPayload, 0, len(images))
	for _, data := range images {
		attachments = append(attachments, attachmentPayload{Data: data})
	}
	m.postAttachments(sessionID, text, attachments)
}

// postAttachments sends one message to a session on the daemon, with the
// files it carries. A refusal hands the words and every attachment back to the
// conversation the message was written for, names and all.
func (m *Model) postAttachments(sessionID, text string, attachments []attachmentPayload) {
	// The picks of the menus are in the session now: the line that said they
	// would show in the next message has nothing left to say.
	m.clearOptionNote(sessionID)
	link := m.live.link
	key := sessionID
	if m.botMode() && m.botSessionID() == sessionID {
		key = m.draftKey()
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		drafts := make([]daemonlink.SessionAttachmentDraft, 0, len(attachments))
		for _, attachment := range attachments {
			drafts = append(drafts, daemonlink.SessionAttachmentDraft{
				Data:     base64.StdEncoding.EncodeToString(attachment.Data),
				Name:     attachment.Name,
				MIMEType: attachment.MIMEType,
			})
		}
		message, err := link.SendWithAttachments(ctx, sessionID, text, drafts)
		return func() {
			if err != nil {
				if key == m.draftKey() {
					m.restoreFirstDraft(text)
				} else if text != "" {
					if draft := m.sessionDrafts[key]; draft != "" {
						text += "\n\n" + draft
					}
					m.keepDraft(key, text)
				}
				// The attachments go back to the conversation the message was
				// written for, even when another one is on screen by now.
				m.restoreAttachmentsTo(key, attachments)
				m.status.Set(m.tf("Message not sent: %s", reason(err)))
				m.refresh()
				return
			}
			conversation := m.shell.Stage().Conversation()
			if m.live.session == sessionID && !conversation.HasMessage(message.ID) {
				conversation.AppendMessage(daemonlink.Message(message))
			}
			m.refresh()
		}
	})
}

// createSessionWithAttachments creates a session for the first message of a new
// conversation, with the images and files it carries, selects it and sends the
// message. A message that carries files alone still starts a session, named
// after its first file.
func (m *Model) createSessionWithAttachments(text string, attachments []attachmentPayload) {
	project := m.shell.Rail().ActiveProjectID()
	if project == "" {
		m.restoreDraft(text)
		m.restoreAttachments(attachments)
		m.status.Set(m.t("Add a project first, then start a session in it."))
		return
	}
	link, agent := m.live.link, m.nextAgent().ID
	// The account and the picks of the menus go with the session: they are
	// what its agent runs with from the first message on, and the account is
	// fixed once the session exists.
	account := m.newAccount()
	options := m.optionPicks(agent, account, "")
	worktree := m.worktreeOwnForCreate()
	// The attachments go back to where the message was written, whatever is on
	// screen by then.
	here := m.newConversationHere()
	from := here.composer()
	if worktree {
		if m.worktree.creating == nil {
			m.worktree.creating = map[newConversation]bool{}
		}
		m.worktree.creating[here] = true
		m.status.Set(m.t("Making the working copy of this conversation. A large project takes a while."))
		m.refresh()
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionAskBudget(worktree))
		defer cancel()
		session, err := m.createSessionRequest(ctx, link, project, sessionTitleOfAttachments(text, attachments), agent, account, options, worktree)
		var snap daemonlink.Snapshot
		var gen uint64
		if err == nil {
			gen = m.beginAccountsRead()
			// The budget above is for the copy: the link bounds each read.
			snap, err = link.Load(context.Background())
		}
		return func() {
			delete(m.worktree.creating, here)
			// A copy can take minutes. A person who went on to something else
			// meanwhile stays there, and is told what became of it.
			waiting := m.composerSession() == from
			if err != nil {
				why := m.tf("Could not start the session: %s", reason(err))
				if waiting {
					m.restoreFirstDraft(text)
					m.restoreAttachmentsTo(from, attachments)
				} else {
					m.parkAttachments(here, text, attachments)
					why += " Its message waits under New session."
				}
				m.status.Set(why)
				m.refresh()
				return
			}
			if waiting {
				m.worktree.own = false
			}
			// What waits in the composer of this conversation belongs to it.
			m.moveComposerImages(from, session.ID)
			m.act(func() error {
				if err := m.applySnapshotAt(snap, gen); err != nil {
					return err
				}
				if !waiting {
					return nil
				}
				_, err := m.shell.SelectChannel(session.ID)
				return err
			})
			if !waiting {
				m.status.Set(m.tf("The conversation \"%s\" is ready and got your message.", session.Title))
			}
			m.postAttachments(session.ID, text, attachments)
		}
	})
}

// parkAttachments keeps the message of a conversation that could not start,
// files and all, under New session, so the person finds it where the message
// was written and never in another conversation's composer.
func (m *Model) parkAttachments(from newConversation, text string, attachments []attachmentPayload) {
	parked := parkedMessage{conversation: m.numberNewConversation(from.project), text: text}
	m.moveComposerImages(from.composer(), parked.conversation.composer())
	m.restoreAttachmentsTo(parked.conversation.composer(), attachments)
	m.worktree.parked = append(m.worktree.parked, parked)
}

// async runs work off the main thread and applies the function it returns on
// the main thread. Without a mounted window, as in a headless render, it runs
// inline.
func (m *Model) async(work func() func()) {
	post := m.post
	if post == nil {
		if apply := work(); apply != nil {
			apply()
		}
		return
	}
	go func() {
		apply := work()
		if apply != nil {
			post(apply)
		}
	}()
}

// startLive follows the daemon event stream once the window is mounted.
// Events are coalesced: a burst of them reloads the read models once.
func (m *Model) startLive(c *ui.Context) {
	if m.mode != ModeLive || m.live.started || m.live.link == nil {
		return
	}
	m.live.started = true
	ctx, cancel := context.WithCancel(context.Background())
	m.live.ctx, m.live.cancel = ctx, cancel
	link := m.live.link
	// The GenUI feed follows its own stream on the same link: artifacts,
	// patches, closes and resolved actions reach the transcript from there.
	m.startGenUIFeed(ctx, link)
	// A daemon that started again tells its events from the beginning, but not
	// what changed on its way down, so the window reads everything again.
	restarted := make(chan struct{}, 1)
	readAgain := func() {
		select {
		case restarted <- struct{}{}:
		default:
		}
	}
	wasDown := false
	events := link.SubscribeStream(ctx, daemonlink.StreamOptions{
		AfterSeq:      m.live.lastSeq,
		OnCursorReset: func(daemonlink.EventCursorReset) { readAgain() },
		OnConnected: func(up bool) {
			if up && wasDown {
				readAgain()
			}
			wasDown = !up
			c.Post(func() { m.noteConnection(ctx, up) })
		},
	})
	go func() {
		for {
			var batch []daemonlink.Event
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				batch = append(batch, ev)
			case <-restarted:
				batch = append(batch, daemonlink.Event{Type: protocol.EventLogTruncatedType})
			}
			timer := time.NewTimer(40 * time.Millisecond)
		collect:
			for {
				select {
				case ev, ok := <-events:
					if !ok {
						break collect
					}
					batch = append(batch, ev)
				case <-timer.C:
					break collect
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			timer.Stop()
			if !needsSnapshot(batch) {
				c.Post(func() {
					m.noteSeq(batch)
					m.noteRunEvents(batch)
				})
				continue
			}
			snap, mask, gen, ok := m.refreshSnapshotForEvents(ctx, link, batch, func(err error) {
				c.Post(func() { m.status.Set(m.tf("Could not refresh the window: %s", reason(err))) })
			})
			if !ok {
				return
			}
			c.Post(func() { m.applyRefreshedEventsAt(batch, snap, mask, gen) })
		}
	}()
}

// refreshSnapshotForEvents reloads only the snapshot sections invalidated by
// batch. Structural resets (log truncation, reconnect, cursor reset) and
// unknown event types fall back to LoadFull; batches that invalidate no
// snapshot sections perform zero RPCs.
func (m *Model) refreshSnapshotForEvents(
	ctx context.Context,
	link *daemonlink.Link,
	batch []daemonlink.Event,
	failed func(error),
) (daemonlink.Snapshot, daemonlink.SnapshotSection, uint64, bool) {
	mask := daemonlink.RefreshMaskForEvents(batch)
	var gen uint64
	if mask&daemonlink.SectionAccounts != 0 {
		gen = m.beginAccountsRead()
	}
	if mask == 0 {
		return m.Snapshot(), 0, 0, true
	}
	load := func(loadCtx context.Context) (daemonlink.Snapshot, error) {
		if mask == daemonlink.SectionAll {
			return link.LoadFull(loadCtx)
		}
		return link.RefreshForEvents(loadCtx, m.Snapshot(), batch)
	}
	snap, ok := loadAgain(ctx, load, failed)
	return snap, mask, gen, ok
}

// applyRefreshedEventsAt merges incrementally refreshed snapshot sections onto
// the latest local snapshot before applying batch on the main thread, so
// concurrent local writes to untouched sections are never clobbered.
func (m *Model) applyRefreshedEventsAt(batch []daemonlink.Event, snap daemonlink.Snapshot, mask daemonlink.SnapshotSection, gen uint64) {
	merged := snap
	if mask != daemonlink.SectionAll {
		merged = mergeSnapshotSections(m.Snapshot(), snap, mask)
	}
	m.applyEventsAt(batch, merged, gen)
}

// mergeSnapshotSections copies only the sections in mask (and their Missing
// entries) from refreshed onto a copy of current.
func mergeSnapshotSections(current, refreshed daemonlink.Snapshot, mask daemonlink.SnapshotSection) daemonlink.Snapshot {
	mask &= daemonlink.SectionAll
	if mask == 0 {
		return current
	}
	if mask == daemonlink.SectionAll {
		return refreshed
	}
	merged := current
	missing := make(map[string]bool, len(current.Missing))
	for _, name := range current.Missing {
		missing[name] = true
	}
	refreshedMissing := make(map[string]bool, len(refreshed.Missing))
	for _, name := range refreshed.Missing {
		refreshedMissing[name] = true
	}
	syncMissing := func(names ...string) {
		for _, name := range names {
			if refreshedMissing[name] {
				missing[name] = true
			} else {
				delete(missing, name)
			}
		}
	}
	if mask&daemonlink.SectionHealth != 0 {
		merged.Health = refreshed.Health
	}
	if mask&daemonlink.SectionProjects != 0 {
		merged.Projects = slices.Clone(refreshed.Projects)
		syncMissing("projects")
	}
	if mask&daemonlink.SectionWork != 0 {
		merged.Work = slices.Clone(refreshed.Work)
	}
	if mask&daemonlink.SectionSessions != 0 {
		merged.Sessions = slices.Clone(refreshed.Sessions)
		syncMissing("sessions")
	}
	if mask&daemonlink.SectionBots != 0 {
		merged.Bots = slices.Clone(refreshed.Bots)
		syncMissing("bots")
	}
	if mask&daemonlink.SectionNotifications != 0 {
		merged.Notifications = slices.Clone(refreshed.Notifications)
		merged.Badge = refreshed.Badge
		merged.Badge.ByDomain = maps.Clone(refreshed.Badge.ByDomain)
		merged.Badge.ByProject = maps.Clone(refreshed.Badge.ByProject)
		merged.Badge.ByChannel = maps.Clone(refreshed.Badge.ByChannel)
		syncMissing("notifications", "badge")
	}
	if mask&daemonlink.SectionPlugins != 0 {
		merged.Plugins = slices.Clone(refreshed.Plugins)
		syncMissing("plugins")
	}
	if mask&daemonlink.SectionTheme != 0 {
		merged.Theme = refreshed.Theme
		merged.Theme.Available = slices.Clone(refreshed.Theme.Available)
		syncMissing("theme")
	}
	if mask&daemonlink.SectionAgents != 0 {
		merged.Agents = slices.Clone(refreshed.Agents)
		syncMissing("agents")
	}
	if mask&daemonlink.SectionAccounts != 0 {
		merged.Accounts = refreshed.Accounts
		if len(refreshed.Accounts.Agents) > 0 {
			merged.Accounts.Agents = slices.Clone(refreshed.Accounts.Agents)
			for i := range merged.Accounts.Agents {
				merged.Accounts.Agents[i].Accounts = slices.Clone(merged.Accounts.Agents[i].Accounts)
			}
		}
		syncMissing("accounts")
	}
	if mask&daemonlink.SectionWorkBeeModel != 0 {
		merged.WorkBeeModel = refreshed.WorkBeeModel
	}
	if len(missing) == 0 {
		merged.Missing = nil
	} else {
		out := make([]string, 0, len(missing))
		for name := range missing {
			out = append(out, name)
		}
		slices.Sort(out)
		merged.Missing = out
	}
	return merged
}

// refreshFailed starts the line that says the window shows old data.
const refreshFailed = "Could not refresh the window: "

// Pauses between two attempts to read a snapshot.
const (
	loadRetryBase = 250 * time.Millisecond
	loadRetryCap  = 5 * time.Second
)

// loadAgain reads a snapshot until it gets one: the events that asked for it do
// not come again. The first failure is reported. It gives up with ctx only.
func loadAgain(ctx context.Context, load func(context.Context) (daemonlink.Snapshot, error), failed func(error)) (daemonlink.Snapshot, bool) {
	for pause := loadRetryBase; ; pause = min(pause*2, loadRetryCap) {
		loadCtx, cancel := context.WithTimeout(ctx, daemonlink.DefaultTimeout)
		snap, err := load(loadCtx)
		cancel()
		if ctx.Err() != nil {
			return daemonlink.Snapshot{}, false
		}
		if err == nil {
			return snap, true
		}
		if pause == loadRetryBase {
			failed(err)
		}
		select {
		case <-ctx.Done():
			return daemonlink.Snapshot{}, false
		case <-time.After(pause):
		}
	}
}

// applyEvents applies one coalesced batch of daemon events on the main thread.
// The snapshot's account list counts as the read it is, taken when this call
// is made.
func (m *Model) applyEvents(batch []daemonlink.Event, snap daemonlink.Snapshot) {
	m.applyEventsAt(batch, snap, m.beginAccountsRead())
}

// applyEventsAt applies one coalesced batch of daemon events whose snapshot's
// account list was read under gen.
func (m *Model) applyEventsAt(batch []daemonlink.Event, snap daemonlink.Snapshot, gen uint64) {
	if strings.HasPrefix(m.status.Peek(), m.t(refreshFailed)) {
		m.status.Set("")
	}
	m.live.mu.Lock()
	m.live.reloads++
	m.live.mu.Unlock()
	m.noteSeq(batch)
	if err := m.applySnapshotAt(snap, gen); err != nil {
		m.status.Set(err.Error())
	}
	for _, ev := range batch {
		switch ev.Type {
		case "session.message":
			m.appendLiveMessage(ev)
		case "usage.reported":
			if m.live.session != "" {
				m.loadUsage(m.live.session)
			}
		case "theme.changed":
			m.followTheme(snap)
		case protocol.EventLogTruncatedType:
			// Events are missing and any of them may have been about what is
			// on screen.
			m.followTheme(snap)
			m.loadTranscript()
			m.invalidatePluginSurfaces()
			m.invalidateWorkspace()
			m.followDispatchSwitch()
		case daemonlink.EventAgentDispatchChanged:
			m.followDispatchSwitch()
		case "work.changed":
			m.invalidateWorkspace()
		case daemonlink.EventPlanHexMapUpdated:
			// The plan map moved, so the tiles the window lays out are built
			// again from the snapshot this batch just applied.
			m.applyProjectData()
		case "plugin.changed":
			m.invalidatePluginSurfaces()
			m.invalidateWorkspace()
		case daemonlink.EventMCPChanged, daemonlink.EventSkillChanged, daemonlink.EventCapabilitySyncUpdated:
			// The MCP servers, the skill catalog or the projection of the
			// skills onto an account changed, so the capability picture the
			// Capabilities page shows is read again.
			m.reloadCapabilities()
		}
	}
	m.noteRunEvents(batch)
	m.refresh()
}

// followTheme shows the theme the daemon has.
func (m *Model) followTheme(snap daemonlink.Snapshot) {
	if id, ok := themeAliases[snap.Theme.ID]; ok && id != m.shell.Themes().Active().ID {
		_, _ = m.shell.SelectTheme(id)
	}
}

// noteSeq remembers the newest event the window has seen.
func (m *Model) noteSeq(batch []daemonlink.Event) {
	m.live.mu.Lock()
	defer m.live.mu.Unlock()
	for _, ev := range batch {
		if ev.Seq > m.live.lastSeq {
			m.live.lastSeq = ev.Seq
		}
	}
}

// appendLiveMessage appends a broadcast message to the open transcript.
func (m *Model) appendLiveMessage(ev daemonlink.Event) {
	var message daemonlink.SessionMessage
	if err := decodeJSON(ev.Payload, &message); err != nil {
		return
	}
	conversation := m.shell.Stage().Conversation()
	if message.SessionID == m.live.session && !conversation.HasMessage(message.ID) {
		if message.Role == "agent" {
			// The stored reply takes the place of the text that streamed in.
			conversation.RemoveMessage(draftMessageID(message.SessionID))
		}
		conversation.AppendMessage(daemonlink.Message(message))
	}
}

// loadUsage reads the usage snapshot of a session.
func (m *Model) loadUsage(sessionID string) {
	link := m.live.link
	m.live.usageAsked++
	asked := m.live.usageAsked
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		usage, ok, err := link.Usage(ctx, sessionID)
		return func() {
			if err == nil && ok && m.live.usageAsked == asked {
				_ = m.shell.ApplyUsageSnapshot(usage)
				m.refresh()
			}
		}
	})
}

// syncThemeToDaemon records a theme the user picked on the daemon, when the
// daemon's catalog knows it.
func (m *Model) syncThemeToDaemon() {
	if m.mode != ModeLive || m.live.link == nil {
		return
	}
	id, ok := daemonThemeFor(m.shell.Themes().Active().ID)
	if !ok || id == m.Snapshot().Theme.ID {
		return
	}
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		_ = link.SetTheme(ctx, id)
		return nil
	})
}

// Close stops following the daemon, closes every terminal and closes the browser
// panel's web view. It waits a bounded while for the daemon to be told the
// terminals it opened are closed, so their processes are ended before the
// window leaves, but a daemon that does not answer cannot hold it.
func (m *Model) Close() {
	m.StopFollowing()
	m.stopWorkspaces()
	m.closeTerminal()
	m.closeBrowserView()
	if m.live.link != nil {
		waitCtx, cancel := context.WithTimeout(context.Background(), terminalCloseWait)
		_ = m.live.link.WaitPTYCloses(waitCtx)
		cancel()
		_ = m.live.link.Close()
	}
}

// terminalCloseWait bounds how long closing the window waits for the daemon
// to be told the terminals it opened are closed.
const terminalCloseWait = 2 * time.Second

// ShowView opens a stage view and selects the sidebar row that stands for
// it, so a view picked on the command line and the sidebar agree.
func (m *Model) ShowView(view stage.View) error {
	switch view {
	case stage.ViewHexMap:
		if _, err := m.shell.SelectChannel(sidebar.ChannelHexMapID); err != nil {
			return err
		}
	case stage.ViewKanban:
		if _, err := m.shell.SelectChannel(sidebar.ChannelTaskBoardID); err != nil {
			return err
		}
	case stage.ViewConversation:
		if m.shell.Rail().Mode() != rail.ModeProject {
			break
		}
		if sessions := m.shell.Sessions(); len(sessions) > 0 {
			if _, err := m.shell.SelectChannel(sessions[0].ID); err != nil {
				return err
			}
		}
	}
	if err := m.shell.SetStageView(view); err != nil {
		return err
	}
	m.syncSelection()
	m.refresh()
	return nil
}
