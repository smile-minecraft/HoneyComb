package studio

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// workspaceState is the real project data behind the deck: the scanned file
// tree, the changed files and their diffs, the preview document and the pull
// requests. A window without a root keeps the demo files instead.
type workspaceState struct {
	root    string
	tree    workspace.Tree
	treeErr string
	// treeLoaded reports whether the tree holds a scan of the root.
	treeLoaded bool
	changed    []deck.FileEntry
	diffErr    string
	preview    workspace.Preview
	// prevImages are the pictures of the preview document that are files of the
	// project, by the address the document gives them.
	prevImages map[string]*ui.Bitmap
	prevErr    string
	prevGen    uint64
	loading    bool
	// files is the deck cache of this folder: the open file and the texts and
	// diffs read from it. It stays with the folder when the window leaves.
	files *deckBuffers
	// open is the file the editor shows of this folder.
	open string
	// expanded files the file tree had open when the window left the folder.
	expanded []string
	// sessionID is a session that works in this working copy, or "" for the
	// project folder. Sessions that share a copy share its state.
	sessionID string
	// gone tells that the working copy folder no longer exists on disk.
	gone       bool
	goneReason string
	// removed marks a state that was stopped and must not receive answers.
	removed bool
	// scanning and stale coalesce rescans: a change reported while one runs
	// asks for exactly one more after it.
	scanning bool
	stale    bool
	prs      []workspace.PullRequest
	prErr    error
	prLoaded bool
	prBusy   bool
	// prQuiet is set while the list is read behind the one on the screen, and
	// prAt is when it was last asked for.
	prQuiet bool
	prAt    time.Time
	prAgain bool
	// pr is the pull request panel of this project: the page it shows, the
	// form that opens a pull request and the pull request it reads. It sits
	// with the root so a window that switches project starts again.
	pr *prFlowState
}

// decodeJSON decodes an event payload.
func decodeJSON(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return errors.New("studio: empty payload")
	}
	return json.Unmarshal(raw, out)
}

// Root reports the folder the deck shows: the working copy of the open
// session, or the project root when it has none. It is "" for demo files.
func (m *Model) Root() string { return m.ws.root }

// workspaceAlive reports whether a workspace state is still kept. Answers that
// arrive for a removed state are dropped; answers for a state that merely is
// not shown land in that state.
func (m *Model) workspaceAlive(ws *workspaceState) bool {
	return ws != nil && !ws.removed
}

// newWorkspaceState makes the state of one folder. A working copy whose folder
// is gone is kept as a missing state: its panels say so instead of quietly
// using the project folder.
func (m *Model) newWorkspaceState(root, sessionID string) *workspaceState {
	files := newDeckBuffers(Demo{})
	files.root = root
	ws := &workspaceState{root: root, sessionID: sessionID, files: files}
	if sessionID != "" && root != "" {
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			ws.gone = true
			ws.goneReason = "The working copy folder of this session no longer exists: " + root
			ws.treeErr = ws.goneReason
		}
	}
	return ws
}

// stopWorkspaces stops every state kept for the open project. It runs when the
// window switches project or closes; switching sessions never stops a state.
func (m *Model) stopWorkspaces() {
	for key, ws := range m.workspaces {
		if ws == nil {
			continue
		}
		ws.removed = true
		if ws.pr != nil {
			ws.pr.stop()
		}
		delete(m.workspaces, key)
	}
	if m.ws != nil {
		m.ws.removed = true
		if m.ws.pr != nil {
			m.ws.pr.stop()
		}
	}
	m.workspaces = map[string]*workspaceState{}
}

// setRoot points the deck at a project root and scans it. It is the project
// switch: every workspace state of the project the window leaves is stopped.
func (m *Model) setRoot(root string) {
	if root == m.projectRoot && root != "" {
		return
	}
	m.stopWorkspaces()
	m.projectRoot = root
	m.resetBrowserDocument()
	ws := m.newWorkspaceState(root, "")
	if root == "" {
		// A window without a root keeps the demo files it was built with.
		ws.files = m.files
		ws.files.root = ""
	}
	m.workspaces[root] = ws
	m.activateWorkspace(ws)
	if root != "" {
		tree, err := scanRoot(root)
		m.showTreeFor(ws, tree, true, err)
	}
}

// activateWorkspace makes ws the folder the deck shows. It does not stop the
// state the window leaves: that state waits for the window to come back.
func (m *Model) activateWorkspace(ws *workspaceState) {
	if ws == nil {
		return
	}
	if m.ws != nil && m.ws != ws && m.workspaceAlive(m.ws) {
		m.ws.open = m.shell.Deck().Editor().Path()
		m.ws.expanded = m.expandedFiles()
	}
	m.ws = ws
	if ws.files == nil {
		ws.files = newDeckBuffers(Demo{})
		ws.files.root = ws.root
	}
	m.files = ws.files
	m.applyWorkspaceToDeck(ws)
	m.syncTerminal()
}

// expandedFiles lists the directories open in the file tree.
func (m *Model) expandedFiles() []string {
	var dirs []string
	for _, row := range m.shell.Deck().Files().Rows() {
		if row.IsDir && row.Expanded {
			dirs = append(dirs, row.Path)
		}
	}
	return dirs
}

// applyWorkspaceToDeck shows the tree and file of ws in the deck's files tab
// and editor. It only touches the shared deck pieces when ws is the shown one.
func (m *Model) applyWorkspaceToDeck(ws *workspaceState) {
	if ws != m.ws {
		return
	}
	files := m.shell.Deck().Files()
	if ws.treeLoaded {
		if err := files.Load(ws.tree.Entries); err == nil {
			expanded := ws.expanded
			if len(expanded) == 0 {
				for _, row := range files.Rows() {
					if row.IsDir && row.Depth == 0 && len(files.Rows()) < 60 {
						expanded = append(expanded, row.Path)
					}
				}
			}
			for _, dir := range expanded {
				_, _ = files.Expand(dir)
			}
		}
	} else {
		_ = files.Load(nil)
	}
	if ws.open != "" {
		text := ws.files.text(ws.open)
		m.shell.Deck().SetFileContent(ws.open, text)
		m.shell.Deck().Editor().SetContent(ws.open, text)
	} else if ws.treeLoaded || ws.gone {
		m.shell.Deck().SetFileContent("", "")
		m.shell.Deck().Editor().SetContent("", "")
	}
}

// scanRoot reads a project root.
func scanRoot(root string) (workspace.Tree, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return workspace.Scan(ctx, root, workspace.ScanOptions{})
}

// showTreeFor puts a scanned folder into its workspace state and, when that
// folder is the one the deck shows, into the files tab. The first scan opens
// the top-level directories and picks the first changed file for the diff
// viewer. A scan that belongs to a folder the window left only updates that
// folder's state.
func (m *Model) showTreeFor(ws *workspaceState, tree workspace.Tree, first bool, err error) {
	if !m.workspaceAlive(ws) {
		return
	}
	if ws.files == nil {
		ws.files = newDeckBuffers(Demo{})
		ws.files.root = ws.root
	}
	files := ws.files
	if err != nil {
		if ws.sessionID != "" {
			if info, statErr := os.Stat(ws.root); statErr != nil || !info.IsDir() {
				m.markWorkspaceGone(ws)
				return
			}
		}
		ws.treeErr = err.Error()
		return
	}
	if ws.gone {
		m.markWorkspaceReturned(ws)
	}
	ws.tree, ws.treeErr = tree, ""
	ws.treeLoaded = true
	ws.changed = nil
	for _, entry := range tree.Entries {
		if entry.Status != deck.FileStatusUnchanged {
			ws.changed = append(ws.changed, entry)
		}
	}
	sort.SliceStable(ws.changed, func(i, j int) bool { return ws.changed[i].Path < ws.changed[j].Path })
	current := ws == m.ws
	filesState := m.shell.Deck().Files()
	if first {
		open := ws.open
		if open == "" && current {
			open = m.shell.Deck().Editor().Path()
		}
		if !slices.ContainsFunc(tree.Entries, func(entry deck.FileEntry) bool { return entry.Path == open }) {
			initial := ""
			if len(ws.changed) > 0 {
				initial = ws.changed[0].Path
			} else {
				for _, entry := range tree.Entries {
					if strings.EqualFold(entry.Path, "README.md") {
						initial = entry.Path
						break
					}
				}
				if initial == "" && len(tree.Entries) > 0 {
					initial = tree.Entries[0].Path
				}
			}
			ws.open = initial
			open = initial
			if current && initial != "" {
				text := files.text(initial)
				m.shell.Deck().SetFileContent(initial, text)
				m.shell.Deck().Editor().SetContent(initial, text)
			}
		} else {
			ws.open = open
		}
		if current {
			if err := filesState.Load(tree.Entries); err != nil {
				ws.treeErr = err.Error()
				return
			}
			for _, row := range filesState.Rows() {
				if row.IsDir && row.Depth == 0 && len(filesState.Rows()) < 60 {
					_, _ = filesState.Expand(row.Path)
				}
			}
		}
		if len(ws.changed) > 0 {
			m.selectDiffFor(ws, ws.changed[0].Path)
		}
		return
	}
	if current {
		if err := filesState.Reload(tree.Entries); err != nil {
			ws.treeErr = err.Error()
			return
		}
	}
	open := ws.open
	if current {
		open = m.shell.Deck().Editor().Path()
		ws.open = open
	}
	shown, wasRead := files.contents[open]
	clear(files.contents)
	if wasRead && files.text(open) != shown {
		files.gen++
	}
	if len(ws.changed) > 0 {
		path := files.diffPath
		if path == "" {
			path = ws.changed[0].Path
		}
		m.selectDiffFor(ws, path)
	}
	if current {
		m.refresh()
	}
}

// reloadChangedFilesFor reads the changed files of one folder now. The create
// form calls it when it comes back into view: a commit that landed, or a push
// that failed after it, changes which files still have something to send.
func (m *Model) reloadChangedFilesFor(ws *workspaceState) {
	if !m.workspaceAlive(ws) || ws.root == "" || ws.gone {
		return
	}
	tree, err := scanRoot(ws.root)
	m.showTreeFor(ws, tree, false, err)
}

// invalidateWorkspace rescans the folder the deck shows after an agent or the
// daemon changed something. A large project takes a while to read, so the
// window goes on meanwhile.
func (m *Model) invalidateWorkspace() {
	m.invalidateWorkspaceFor(m.ws)
}

// invalidateWorkspaceFor rescans one folder. Its answer lands in that folder's
// state even when the window shows another one; only a removed state drops it.
func (m *Model) invalidateWorkspaceFor(ws *workspaceState) {
	if !m.workspaceAlive(ws) || ws.root == "" {
		return
	}
	if ws.scanning {
		ws.stale = true
		return
	}
	ws.scanning = true
	m.async(func() func() {
		tree, err := scanRoot(ws.root)
		return func() {
			ws.scanning = false
			if !m.workspaceAlive(ws) {
				return
			}
			m.showTreeFor(ws, tree, false, err)
			if ws == m.ws {
				m.refresh()
			}
			if ws.stale {
				ws.stale = false
				m.invalidateWorkspaceFor(ws)
			}
		}
	})
}

// selectDiff loads the HEAD and working text of one file of the shown folder
// into the diff viewer.
func (m *Model) selectDiff(path string) {
	m.selectDiffFor(m.ws, path)
}

// selectDemoDiff points the diff viewer at one file of the demo workspace. The
// demo holds one change, so a file outside it has none, and the viewer says so
// instead of showing the change of a file the person is not looking at.
func (m *Model) selectDemoDiff(path string) {
	if path == m.demo.DiffPath {
		m.files.diffPath, m.files.diffOld, m.files.diffNew = path, m.demo.DiffOld, m.demo.DiffNew
		return
	}
	m.files.diffPath, m.files.diffOld, m.files.diffNew = path, "", ""
}

// selectDiffFor loads the diff of one file of a folder into that folder's
// state.
func (m *Model) selectDiffFor(ws *workspaceState, path string) {
	if !m.workspaceAlive(ws) || ws.root == "" {
		return
	}
	if ws.files == nil {
		ws.files = newDeckBuffers(Demo{})
		ws.files.root = ws.root
	}
	files := ws.files
	if ws.gone {
		ws.diffErr = ws.goneReason
		files.diffPath, files.diffOld, files.diffNew = path, "", ""
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	diff, err := workspace.Diff(ctx, ws.root, path)
	if err != nil {
		ws.diffErr = err.Error()
		files.diffPath, files.diffOld, files.diffNew = path, "", ""
		return
	}
	ws.diffErr = ""
	if files.diffPath == path && files.diffOld == diff.Old && files.diffNew == diff.New {
		// Remaking the viewer would lose the place the user reads at.
		return
	}
	files.diffPath, files.diffOld, files.diffNew = path, diff.Old, diff.New
	files.gen++
}

// ChangedFiles reports the changed files of the project root.
func (m *Model) ChangedFiles() []deck.FileEntry {
	return append([]deck.FileEntry(nil), m.ws.changed...)
}

// openFileInEditor loads a project file into the deck cache and editor, and
// selects its diff when the file has uncommitted changes. The folder is fixed
// at the start, so the read lands in the folder of the file picked.
func (m *Model) openFileInEditor(path string) {
	if path == "" || m.ws.gone {
		return
	}
	ws := m.ws
	if ws.root == "" {
		// A demo workspace has no git to ask: it holds the one change it shows,
		// and a file outside that change has none of its own.
		m.selectDemoDiff(path)
	}
	if ws.root != "" {
		text := ws.files.text(path)
		m.shell.Deck().SetFileContent(path, text)
	}
	for _, entry := range ws.changed {
		if entry.Path == path {
			m.selectDiffFor(ws, path)
			break
		}
	}
}

// openProjectFileInDeck opens one file of the project in the deck editor: a
// collapsed deck unfolds, the editor tab comes forward in the code view, and the
// file is read into it. It is what a click on a file a document mentions does.
func (m *Model) openProjectFileInDeck(relPath string) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" || m.ws == nil || m.ws.gone {
		return
	}
	m.act(func() error {
		d := m.shell.Deck()
		if d.Collapsed() {
			d.SetCollapsed(false)
		}
		if _, open := d.Tab(deck.TabEditor); open {
			if err := d.Activate(deck.TabEditor); err != nil {
				return err
			}
		} else if _, err := d.OpenSurface(deck.SurfaceIDDiff); err != nil {
			return err
		}
		m.openFileInEditor(relPath)
		d.Editor().SetContent(relPath, m.ws.files.text(relPath))
		return d.Editor().SetMode(deck.EditorModeCode)
	})
}

// previewDocFiles lists up to six Markdown or HTML files in the active project
// (or demo files) for one-click document preview in the Browser surface.
func (m *Model) previewDocFiles() []string {
	entries := m.ws.tree.Entries
	if len(entries) == 0 && m.ws.root == "" {
		entries = m.demo.Files
	}
	var docs []string
	for _, entry := range entries {
		if workspace.PreviewKindFor(entry.Path, "") != workspace.PreviewText {
			docs = append(docs, entry.Path)
			if len(docs) >= 6 {
				break
			}
		}
	}
	return docs
}

// navigatePreview loads the preview address: a web page in the panel's system
// web view, or a project file path the panel previews as Markdown or HTML.
func (m *Model) navigatePreview(address string) {
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	if m.web.host != nil && m.browserIsAddress(address) && m.browserOpen(address) {
		return
	}
	ws := m.ws
	if ws.gone {
		m.web.document = true
		m.browserShowAddress(address)
		m.applyPreviewFor(ws, workspace.Preview{}, errors.New(ws.goneReason))
		return
	}
	m.web.document = true
	m.browserShowAddress(address)
	root := ws.root
	if !strings.Contains(address, "://") {
		path := strings.TrimPrefix(address, "/")
		if root == "" {
			if text, ok := m.demo.Contents[path]; ok {
				preview := workspace.RenderPreview(text, path, workspace.PreviewKindFor(path, ""))
				preview.Fetched = m.now()
				m.applyPreviewFor(ws, preview, nil)
				return
			}
			m.applyPreviewFor(ws, workspace.Preview{}, errors.New("open a project root or pick a demo file such as README.md"))
			return
		}
		ws.loading = true
		ws.prevGen++
		m.refresh()
		m.async(func() func() {
			preview, err := workspace.PreviewFile(root, path)
			return func() { m.applyPreviewFor(ws, preview, err) }
		})
		return
	}
	if err := m.shell.Deck().Browser().Navigate(address); err != nil {
		ws.prevErr = err.Error()
		ws.prevGen++
		m.refresh()
		return
	}
	ws.loading = true
	ws.prevGen++
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		preview, err := workspace.Fetch(ctx, nil, root, address)
		return func() { m.applyPreviewFor(ws, preview, err) }
	})
}

// applyPreview shows a loaded preview of the shown folder, or why it could not
// load.
func (m *Model) applyPreview(preview workspace.Preview, err error) {
	m.applyPreviewFor(m.ws, preview, err)
}

// applyPreviewFor lands the preview in the folder that asked for it. A folder
// the window left still gets its preview; a removed folder drops it.
func (m *Model) applyPreviewFor(ws *workspaceState, preview workspace.Preview, err error) {
	if !m.workspaceAlive(ws) {
		return
	}
	ws.loading = false
	ws.prevGen++
	if ws.gone {
		// The folder went away while the document was being read.
		err = errors.New(ws.goneReason)
	}
	if err != nil {
		ws.prevErr = err.Error()
	} else {
		ws.preview, ws.prevErr, ws.prevImages = preview, "", nil
		m.loadPreviewImages(ws)
	}
	if ws == m.ws {
		m.refresh()
	}
}

// The limits of the pictures of one preview document. Each file also keeps the
// limits an attached picture has.
const (
	maxPreviewImages = 24
	// previewImageSide is the longest side a picture is kept at: the panel is
	// never wider than half of it.
	previewImageSide = 1200
)

// loadPreviewImages reads the pictures of the preview document that are files
// of the project, off the window's thread. The document shows meanwhile with
// their names in their places. Nothing is asked of the network.
func (m *Model) loadPreviewImages(ws *workspaceState) {
	preview, root, gen := ws.preview, ws.root, ws.prevGen
	if root == "" || preview.Path == "" || preview.Kind != workspace.PreviewMarkdown {
		return
	}
	paths := map[string]string{}
	for _, address := range markdownImages(preview.Markdown) {
		if path, ok := workspace.ImagePath(preview.Path, address); ok && len(paths) < maxPreviewImages {
			paths[address] = path
		}
	}
	if len(paths) == 0 {
		return
	}
	m.async(func() func() {
		images := map[string]*ui.Bitmap{}
		for address, path := range paths {
			if bitmap := previewImage(root, path); bitmap != nil {
				images[address] = bitmap
			}
		}
		return func() {
			if len(images) == 0 || ws.prevGen != gen || !m.workspaceAlive(ws) {
				return
			}
			ws.prevImages = images
			if ws == m.ws {
				m.refresh()
			}
		}
	})
}

// previewImage reads one picture of the project for the preview, or answers nil
// for a file that is no picture it can show.
func previewImage(root, path string) *ui.Bitmap {
	data, err := workspace.ReadImage(root, path, maxComposerSourceBytes)
	if err != nil || imageMIME(data) == "" {
		return nil
	}
	width, height, ok := imageSize(data)
	if !ok || width > maxComposerPixels/height {
		return nil
	}
	if jpegOrientation(data) <= 1 {
		return decodeImage(data, previewImageSide)
	}
	picture, err := decodeOriented(data)
	if err != nil {
		return nil
	}
	return ui.NewBitmap(resizeTo(picture, previewImageSide/float64(longestSide(picture.Bounds()))))
}

// Preview reports the loaded preview and its error.
func (m *Model) Preview() (workspace.Preview, string) { return m.ws.preview, m.ws.prevErr }

// loadPullRequests lists the pull requests of the shown folder through gh.
func (m *Model) loadPullRequests() {
	m.loadPullRequestsFor(m.ws)
}

// loadPullRequestsFor lists the pull requests of one folder. Its answer lands
// in that folder's state even when the window shows another one; only a removed
// state drops it.
func (m *Model) loadPullRequestsFor(ws *workspaceState) { m.readPullRequestsFor(ws, false) }

// readPullRequestsFor lists the pull requests of one folder. A quiet read
// leaves the list on the screen as it is until the answer lands, and keeps it
// when there is none.
func (m *Model) readPullRequestsFor(ws *workspaceState, quiet bool) {
	if !m.workspaceAlive(ws) {
		return
	}
	if ws.prBusy {
		// The read on its way may be older than what this one is asked for, for
		// example a merge that just landed, so another one follows it.
		ws.prAgain = true
		ws.prQuiet = ws.prQuiet && quiet
		return
	}
	root := ws.root
	if root == "" {
		ws.prLoaded, ws.prErr = true, errors.New("open a project with a root to list its pull requests")
		return
	}
	if ws.gone {
		ws.prLoaded, ws.prErr = true, errors.New(ws.goneReason)
		return
	}
	ws.prBusy, ws.prQuiet, ws.prAt = true, quiet, m.now()
	runner := m.prRunner
	m.async(func() func() {
		prs, err := workspace.PullRequests(context.Background(), runner, root, 30)
		return func() {
			// A folder the window left still gets its list: it belongs to the
			// folder that asked, not to the one the window shows now.
			if !m.workspaceAlive(ws) {
				return
			}
			ws.prBusy = false
			ws.prLoaded = true
			if err == nil || !ws.prQuiet {
				ws.prs, ws.prErr = prs, workspace.ClassifyPRError(err)
			}
			if ws.prAgain {
				ws.prAgain = false
				m.loadPullRequestsFor(ws)
			}
			if ws == m.ws {
				m.refresh()
			}
		}
	})
}

// PullRequests reports the listed pull requests and the listing error.
func (m *Model) PullRequests() ([]workspace.PullRequest, error) { return m.ws.prs, m.ws.prErr }
