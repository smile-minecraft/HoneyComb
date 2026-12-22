package studio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// maxSessionTitleRunes bounds a session title derived from a first message.
const maxSessionTitleRunes = 48

// errNoDaemon explains why an action that writes to honeycombd is refused.
var errNoDaemon = errors.New("honeycombd is not connected. Open Settings, then Services, to start it.")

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
		m.status.Set(errNoDaemon.Error())
		return
	}
	pick := m.pickFolder
	if pick == nil {
		m.status.Set("This window cannot open a folder dialog.")
		return
	}
	if m.pickingFolder {
		return
	}
	m.pickingFolder = true
	link := m.live.link
	m.async(func() func() {
		root, err := pick()
		if err != nil || strings.TrimSpace(root) == "" {
			return func() {
				m.pickingFolder = false
				if err != nil {
					m.status.Set("Could not open the folder dialog: " + err.Error())
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		project, err := link.RegisterProject(ctx, filepath.Base(root), root)
		var snap daemonlink.Snapshot
		if err == nil {
			snap, err = link.Load(ctx)
		}
		return func() {
			m.pickingFolder = false
			if err != nil {
				m.status.Set("Could not add the project: " + err.Error())
				m.refresh()
				return
			}
			m.act(func() error {
				if err := m.applySnapshot(snap); err != nil {
					return err
				}
				if _, err := m.shell.SelectProject(project.ID); err != nil {
					return err
				}
				m.applyProjectData()
				return m.startNewSession()
			})
			if !insideGitRepository(root) {
				m.status.Set(filepath.Base(root) + " is not a Git repository. Run git init and commit once, so HoneyComb can keep agent changes separate until you approve them.")
			}
		}
	})
}

// insideGitRepository reports whether dir or one of its parents holds a .git
// entry.
func insideGitRepository(dir string) bool {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// startNewSession opens an empty conversation. The session itself is created
// by its first message, which also names it, so a conversation nobody wrote in
// never leaves a row behind.
func (m *Model) startNewSession() error {
	if m.shell.Rail().Mode() != rail.ModeProject {
		if _, err := m.shell.ToggleBotDM(); err != nil {
			return err
		}
	}
	if m.shell.Rail().ActiveProjectID() == "" {
		return errors.New("Add a project first, then start a session in it.")
	}
	if _, err := m.shell.SelectChannel(sidebar.ChannelHexMapID); err != nil {
		return err
	}
	return m.shell.SetStageView(stage.ViewConversation)
}

// createSessionWith creates a session for the first message of a new
// conversation, selects it and sends the message.
func (m *Model) createSessionWith(text string) {
	project := m.shell.Rail().ActiveProjectID()
	if project == "" {
		m.restoreDraft(text)
		m.status.Set("Add a project first, then start a session in it.")
		return
	}
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		session, err := link.CreateSession(ctx, project, sessionTitle(text))
		var snap daemonlink.Snapshot
		if err == nil {
			snap, err = link.Load(ctx)
		}
		return func() {
			if err != nil {
				m.restoreDraft(text)
				m.status.Set("Could not start the session: " + err.Error())
				m.refresh()
				return
			}
			m.act(func() error {
				if err := m.applySnapshot(snap); err != nil {
					return err
				}
				_, err := m.shell.SelectChannel(session.ID)
				return err
			})
			m.postMessage(session.ID, text)
		}
	})
}

// restoreDraft puts a message that was not sent back into the composer, unless
// the user already typed something else.
func (m *Model) restoreDraft(text string) {
	if strings.TrimSpace(m.composerDraft.Peek()) == "" {
		m.composerDraft.Set(text)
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

// emptyConversationText tells an empty conversation what to do next.
func (m *Model) emptyConversationText() string {
	switch {
	case m.mode != ModeLive || m.shell.Rail().Mode() != rail.ModeProject:
		return "No messages in this session"
	case m.shell.Rail().ActiveProjectID() == "":
		return "Add a project with the plus button on the left to start."
	default:
		return "Describe what you want changed. The agent works in a separate copy, and you review its changes before they reach your project."
	}
}
