package studio

import (
	"os"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// syncSessionWorkspace points the deck at the folder of the open session: its
// working copy when it has one, the project folder otherwise. States of folders
// the window leaves stay alive, so coming back keeps open files, diffs and
// running pull request flows.
func (m *Model) syncSessionWorkspace() {
	if m.mode != ModeLive {
		return
	}
	projectRoot := m.Snapshot().ProjectRoot(m.shell.Rail().ActiveProjectID())
	if projectRoot == "" {
		projectRoot = m.projectRoot
	}
	if projectRoot == "" {
		return
	}
	if m.projectRoot != projectRoot {
		m.setRoot(projectRoot)
	}
	m.pruneWorktreeStates()
	targetRoot, sessionID := projectRoot, ""
	if session, ok := m.selectedSession(); ok && session.WorktreePath != "" {
		targetRoot, sessionID = session.WorktreePath, session.ID
	}
	ws := m.workspaces[targetRoot]
	created := false
	if ws == nil || ws.removed {
		ws = m.newWorkspaceState(targetRoot, sessionID)
		m.workspaces[targetRoot] = ws
		created = true
		if !ws.gone {
			tree, err := scanRoot(targetRoot)
			m.showTreeFor(ws, tree, true, err)
		}
	} else {
		if sessionID != "" {
			ws.sessionID = sessionID
		}
		m.refreshWorkspacePresence(ws)
	}
	if ws != m.ws {
		m.activateWorkspace(ws)
		if !created && ws.treeLoaded && !ws.gone {
			m.invalidateWorkspaceFor(ws)
		}
	}
	m.syncTerminal()
	m.ensureWorktreeCheck()
}

// refreshWorkspacePresence notices when the working copy folder of a session
// was deleted outside Studio, and when it came back.
func (m *Model) refreshWorkspacePresence(ws *workspaceState) {
	if ws == nil || ws.sessionID == "" || ws.root == "" || ws.removed {
		return
	}
	info, err := os.Stat(ws.root)
	exists := err == nil && info.IsDir()
	if !exists {
		if !ws.gone {
			ws.gone = true
			ws.goneReason = "The working copy folder of this session no longer exists: " + ws.root
			if ws.pr != nil {
				ws.pr.stop()
			}
			m.closeTerminalForSession(ws.sessionID)
			if ws.preview.Source != "" || ws.loading {
				ws.loading = false
				ws.prevErr = ws.goneReason
			}
			if ws == m.ws {
				defer m.refresh()
			}
		}
		ws.treeErr = ws.goneReason
		ws.tree = workspace.Tree{}
		ws.treeLoaded = false
		ws.changed = nil
		if ws.files != nil {
			ws.files.diffPath, ws.files.diffOld, ws.files.diffNew = "", "", ""
		}
		ws.diffErr = ws.goneReason
		return
	}
	if ws.gone {
		if ws.prevErr == ws.goneReason {
			ws.prevErr = ""
		}
		ws.gone, ws.goneReason = false, ""
		m.showTreeFor(ws, ws.tree, false, nil)
		if tree, err := scanRoot(ws.root); err == nil {
			m.showTreeFor(ws, tree, true, nil)
		}
	}
}

// pruneWorktreeStates stops the state and terminal of every working copy whose
// session no longer exists or points at another folder.
func (m *Model) pruneWorktreeStates() {
	alive := map[string]string{}
	for _, session := range m.Snapshot().Sessions {
		alive[session.ID] = ""
		if session.Worktree != nil {
			alive[session.ID] = session.Worktree.Path
		}
	}
	for key, ws := range m.workspaces {
		if ws == nil || ws.sessionID == "" {
			continue
		}
		if path, ok := alive[ws.sessionID]; ok && path == ws.root {
			continue
		}
		ws.removed = true
		if ws.pr != nil {
			ws.pr.stop()
		}
		delete(m.workspaces, key)
		m.closeTerminalForSession(ws.sessionID)
	}
	for _, t := range m.terms {
		if t.sessionID == "" {
			continue
		}
		if _, ok := alive[t.sessionID]; ok {
			continue
		}
		m.closeTerminalForSession(t.sessionID)
	}
}

// dropSessionWorkspace stops the workspace state and terminal of a session
// whose copy is gone with the session.
func (m *Model) dropSessionWorkspace(sessionID string) {
	if sessionID == "" {
		return
	}
	for key, ws := range m.workspaces {
		if ws == nil || ws.sessionID != sessionID {
			continue
		}
		ws.removed = true
		if ws.pr != nil {
			ws.pr.stop()
		}
		delete(m.workspaces, key)
	}
	m.closeTerminalForSession(sessionID)
}

// selectedWorktree reports the working copy of the open session, when it has
// one.
func (m *Model) selectedWorktree() (path, branch string, ok bool) {
	session, found := m.selectedSession()
	if !found || session.WorktreePath == "" {
		return "", "", false
	}
	return session.WorktreePath, session.WorktreeBranch, true
}

// worktreeMissingReason reports why the shown folder cannot be used, when its
// working copy folder is gone. Panels show it instead of using the project.
func (m *Model) worktreeMissingReason() string {
	if m.ws == nil || !m.ws.gone {
		return ""
	}
	return m.ws.goneReason
}
