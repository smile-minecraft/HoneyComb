package studio

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// maxSessionTitleRunes bounds a session title derived from a first message.
const maxSessionTitleRunes = 48

// errNoDaemon explains why an action that writes to honeycombd is refused.
var errNoDaemon = errors.New("The background service is not running. Open Settings, then Background & Plugins, to start it.")

// runRailActions carries out the rail actions that reach beyond the shell.
func (m *Model) runRailActions(actions []rail.Action) {
	for _, action := range actions {
		if action.Kind == rail.ActionAddProject {
			m.addProject()
		}
	}
}

// addProject asks for a folder and registers it as a project. The native
// dialog blocks until it is dismissed, so it runs off the main thread.
func (m *Model) addProject() {
	if m.mode != ModeLive || m.live.link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		return
	}
	pick := m.pickFolder
	if pick == nil {
		m.status.Set(m.t("This window cannot open a folder dialog."))
		return
	}
	if m.pickingFolder {
		return
	}
	m.pickingFolder = true
	link := m.live.link
	locale := m.locale()
	m.async(func() func() {
		root, err := pick(locale)
		if err != nil || strings.TrimSpace(root) == "" {
			return func() {
				m.pickingFolder = false
				if err != nil {
					m.status.Set(m.tf("Could not open the folder dialog: %s", err.Error()))
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		project, err := link.RegisterProject(ctx, filepath.Base(root), root)
		var snap daemonlink.Snapshot
		var gen uint64
		if err == nil {
			gen = m.beginAccountsRead()
			snap, err = link.Load(ctx)
		}
		return func() {
			m.pickingFolder = false
			if err != nil {
				m.status.Set(m.tf("Could not add the project: %s", reason(err)))
				m.refresh()
				return
			}
			m.act(func() error {
				if err := m.applySnapshotAt(snap, gen); err != nil {
					return err
				}
				if _, err := m.shell.SelectProject(project.ID); err != nil {
					return err
				}
				m.applyProjectData()
				if m.shell.Onboarding().IsOpen() {
					if err := m.shell.CompleteOnboarding(); err != nil {
						return err
					}
				}
				return m.startNewSession()
			})
		}
	})
}

// projectRemoveState holds the confirmation dialog state for unregistering one
// project from the left rail without modifying struct Model.
type projectRemoveState struct {
	asking    *ui.Signal[bool]
	projectID *ui.Signal[string]
	name      *ui.Signal[string]
	busy      bool
}

var (
	projectRemoveMu    sync.Mutex
	projectRemoveStore = map[*Model]*projectRemoveState{}
)

func (m *Model) projectRemoveDialog() *projectRemoveState {
	projectRemoveMu.Lock()
	defer projectRemoveMu.Unlock()
	st, ok := projectRemoveStore[m]
	if !ok {
		st = &projectRemoveState{
			asking:    ui.NewSignal(false),
			projectID: ui.NewSignal(""),
			name:      ui.NewSignal(""),
		}
		projectRemoveStore[m] = st
	}
	return st
}

// projectMenu fills the context menu of a project slot in the rail.
func (m *Model) projectMenu(projectID, label string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		menu.Item(m.t("Remove project...")).Danger().OnClick(func() {
			m.askRemoveProject(projectID, label)
		})
	}
}

// askRemoveProject opens the confirmation dialog for unregistering a project.
func (m *Model) askRemoveProject(projectID, label string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	st := m.projectRemoveDialog()
	st.projectID.Set(projectID)
	name := strings.TrimSpace(label)
	if name == "" {
		name = projectID
	}
	st.name.Set(name)
	st.asking.Set(true)
}

// projectRemoveDialogView mounts the two-step confirmation dialog for
// unregistering a project. It explicitly states that local files are untouched.
func (m *Model) projectRemoveDialogView() {
	st := m.projectRemoveDialog()
	ui.AlertDialog(st.asking, func() string {
		return m.tf("Remove \"%s\"?", st.name.Get())
	}, func() string {
		return m.t("This only unregisters the project from HoneyComb. No local folders or source files on disk will be deleted.")
	},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Remove", Destructive: true, OnClick: func() {
			m.removeProject(st.projectID.Peek())
		}})
}

// removeProject unregisters projectID through project.remove and switches
// safely to another registered project or to the empty state.
func (m *Model) removeProject(projectID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	if m.mode != ModeLive || m.live.link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		return
	}
	st := m.projectRemoveDialog()
	if st.busy {
		return
	}
	st.busy = true
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		_, err := link.RemoveProject(ctx, projectID)
		var snap daemonlink.Snapshot
		var gen uint64
		if err == nil {
			gen = m.beginAccountsRead()
			snap, err = link.Load(ctx)
		}
		return func() {
			st.busy = false
			if err != nil {
				m.status.Set(m.tf("Could not remove the project: %s", reason(err)))
				m.refresh()
				return
			}
			m.act(func() error {
				if err := m.applySnapshotAt(snap, gen); err != nil {
					return err
				}
				if len(snap.Projects) == 0 {
					m.projectRoot = ""
					m.clearInspector()
					m.closeTaskComposer()
					_ = m.shell.StartConversation()
				}
				return nil
			})
			m.status.Set(m.t("Project removed from HoneyComb. Local files were not modified."))
			m.refresh()
		}
	})
}

// startNewSession opens an empty conversation. The session itself is created
// by its first message, which also names it, so a conversation nobody wrote in
// never leaves a row behind.
func (m *Model) startNewSession() error {
	if !m.newConversationOpen() {
		m.sessionReturn.project = m.shell.Rail().ActiveProjectID()
		m.sessionReturn.row = m.shell.Sidebar().SelectedID()
		m.sessionReturn.bot = m.shell.Rail().Mode() == rail.ModeBotDM
	}
	m.closeUsagePage()
	return m.enterSessionDraft()
}

func (m *Model) enterSessionDraft() error {
	if m.shell.Rail().Mode() != rail.ModeProject {
		if _, err := m.shell.ToggleBotDM(); err != nil {
			return err
		}
	}
	if m.shell.Rail().ActiveProjectID() == "" {
		return errors.New(m.t("Add a project first, then start a session in it."))
	}
	onNew := m.shell.Sidebar().SelectedID() == ""
	if err := m.shell.StartConversation(); err != nil {
		return err
	}
	m.turnToNewConversation(onNew)
	// A new conversation starts without a working copy of its own, and asks
	// the daemon whether this project can give it one.
	m.worktree.own = false
	m.requestWorktreeCheck()
	// There is one thing to do in an empty conversation.
	m.composerFocus.Set(true)
	return nil
}

// createSessionWith creates a session for the first message of a new
// conversation, with the images it carries, selects it and sends the message.
func (m *Model) createSessionWith(text string, images [][]byte) {
	project := m.shell.Rail().ActiveProjectID()
	if project == "" {
		m.restoreDraft(text)
		m.restoreImages(images)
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
	// The images go back to where the message was written, whatever is on screen
	// by then.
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
		session, err := m.createSessionRequest(ctx, link, project, sessionTitleOf(text, images), agent, account, options, worktree)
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
					m.restoreImagesTo(from, images)
				} else {
					m.parkMessage(here, text, images)
					why += " " + m.t("Its message waits under New session.")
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
			m.postMessage(session.ID, text, images)
		}
	})
}

// restoreFirstDraft puts the message a conversation was to begin with back into
// its composer, ahead of what was written there while it was being made.
func (m *Model) restoreFirstDraft(text string) {
	if written := m.composerDraft.Peek(); strings.TrimSpace(written) != "" && strings.TrimSpace(text) != "" {
		m.setComposerDraft(text + "\n\n" + written)
		return
	}
	m.restoreDraft(text)
}

// restoreDraft puts a message that was not sent back into the composer, unless
// the user already typed something else.
func (m *Model) restoreDraft(text string) {
	if strings.TrimSpace(m.composerDraft.Peek()) != "" {
		return
	}
	m.setComposerDraft(text)
}

// setComposerDraft puts text into the composer.
func (m *Model) setComposerDraft(text string) {
	m.composerDraft.Set(text)
	// The conversation on screen keeps its own copy of the draft for the keys
	// it handles: hand the text back to it too, so sending again sends it
	// instead of the empty draft the failed send left there.
	if conversation := m.shell.Stage().Conversation(); conversation != nil {
		if current := m.composerDraft.Peek(); conversation.Composer().Draft != current {
			conversation.SetDraft(current)
		}
	}
}

// sessionTitle names a session after the first line of its first message.
func sessionTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) <= maxSessionTitleRunes {
		return line
	}
	runes := []rune(line)
	return strings.TrimRight(string(runes[:maxSessionTitleRunes-3]), " ") + "..."
}

// projectSessions keeps the sessions of one project.
func projectSessions(sessions []daemonlink.Session, projectID string) []daemonlink.Session {
	out := make([]daemonlink.Session, 0, len(sessions))
	for _, session := range sessions {
		if session.ProjectID == projectID {
			out = append(out, session)
		}
	}
	return out
}

// noBotOpen reports whether the window shows the bots with none of them open,
// so there is nobody to write to.
func (m *Model) noBotOpen() bool {
	shell := m.read()
	return shell.Rail().Mode() == rail.ModeBotDM && shell.Sidebar().SelectedID() == ""
}

// emptyConversationText tells an empty conversation what to do next.
func (m *Model) emptyConversationText() string {
	switch {
	case m.noBotOpen() && m.noBots():
		return m.t("Create your first bot to start a conversation with it. The bot runs on this computer, keeps a workspace and a conversation session of its own, and answers here.")
	case m.noBotOpen():
		return m.t("Messages of the Discord and Telegram bots you connect to the background service show up here. Pick a bot on the left to read them.")
	case m.botMode():
		return m.t("Write to this bot below. Reset restarts its conversation session and keeps the files in the bot workspace.")
	case m.mode != ModeLive || m.shell.Rail().Mode() != rail.ModeProject:
		return m.t("No messages in this session")
	case m.shell.Rail().ActiveProjectID() == "":
		return m.t("Add a project with the plus button on the left to start.")
	default:
		return m.t("Describe what you want changed. The agent works in this project, and asks you first when its own settings say so.")
	}
}
