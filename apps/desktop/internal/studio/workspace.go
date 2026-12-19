package studio

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// workspaceState is the real project data behind the deck: the scanned file
// tree, the changed files and their diffs, the preview document and the pull
// requests. A window without a root keeps the demo files instead.
type workspaceState struct {
	root     string
	tree     workspace.Tree
	treeErr  string
	changed  []deck.FileEntry
	diffErr  string
	preview  workspace.Preview
	prevErr  string
	prevGen  uint64
	loading  bool
	prs      []workspace.PullRequest
	prErr    error
	prLoaded bool
	prBusy   bool
}

// decodeJSON decodes an event payload.
func decodeJSON(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return errors.New("studio: empty payload")
	}
	return json.Unmarshal(raw, out)
}

// Root reports the project root the deck shows, or "" for the demo files.
func (m *Model) Root() string { return m.ws.root }

// setRoot points the deck at a project root and scans it.
func (m *Model) setRoot(root string) {
	if root == m.ws.root && m.ws.root != "" {
		return
	}
	m.ws = &workspaceState{root: root}
	m.files.root = root
	m.files.contents = map[string]string{}
	m.files.diffPath, m.files.diffOld, m.files.diffNew = "", "", ""
	m.scanTree(true)
}

// scanTree reads the root into the files tab and refreshes the changed files.
// The first scan opens the top-level directories and picks the first changed
// file for the diff viewer.
func (m *Model) scanTree(first bool) {
	if m.ws.root == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tree, err := workspace.Scan(ctx, m.ws.root, workspace.ScanOptions{})
	if err != nil {
		m.ws.treeErr = err.Error()
		return
	}
	m.ws.tree, m.ws.treeErr = tree, ""
	files := m.shell.Deck().Files()
	if first {
		if err := files.Load(tree.Entries); err != nil {
			m.ws.treeErr = err.Error()
			return
		}
	} else if err := files.Reload(tree.Entries); err != nil {
		m.ws.treeErr = err.Error()
		return
	}
	m.ws.changed = nil
	for _, entry := range tree.Entries {
		if entry.Status != deck.FileStatusUnchanged {
			m.ws.changed = append(m.ws.changed, entry)
		}
	}
	sort.SliceStable(m.ws.changed, func(i, j int) bool { return m.ws.changed[i].Path < m.ws.changed[j].Path })
	for path := range m.files.contents {
		delete(m.files.contents, path)
	}
	if first {
		for _, row := range files.Rows() {
			if row.IsDir && row.Depth == 0 && len(files.Rows()) < 60 {
				_, _ = files.Expand(row.Path)
			}
		}
		if len(m.ws.changed) > 0 {
			m.selectDiff(m.ws.changed[0].Path)
		}
		if m.shell.Deck().Editor().Path() == "" {
			initial := ""
			if len(m.ws.changed) > 0 {
				initial = m.ws.changed[0].Path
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
			if initial != "" {
				text := m.files.text(initial)
				m.shell.Deck().SetFileContent(initial, text)
				m.shell.Deck().Editor().SetContent(initial, text)
			}
		}
	} else if m.files.diffPath != "" {
		m.selectDiff(m.files.diffPath)
	}
}

// invalidateWorkspace rescans the tree after the daemon reported a change.
func (m *Model) invalidateWorkspace() {
	m.scanTree(false)
}

// selectDiff loads the HEAD and working text of one file into the diff
// viewer.
func (m *Model) selectDiff(path string) {
	if m.ws.root == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	diff, err := workspace.Diff(ctx, m.ws.root, path)
	if err != nil {
		m.ws.diffErr = err.Error()
		m.files.diffPath, m.files.diffOld, m.files.diffNew = path, "", ""
		return
	}
	m.ws.diffErr = ""
	m.files.diffPath, m.files.diffOld, m.files.diffNew = path, diff.Old, diff.New
	m.files.diffGen++
}

// ChangedFiles reports the changed files of the project root.
func (m *Model) ChangedFiles() []deck.FileEntry {
	return append([]deck.FileEntry(nil), m.ws.changed...)
}

// openFileInEditor loads a project file into the deck cache and editor, and
// selects its diff when the file has uncommitted changes.
func (m *Model) openFileInEditor(path string) {
	if path == "" {
		return
	}
	if m.ws.root != "" {
		text := m.files.text(path)
		m.shell.Deck().SetFileContent(path, text)
	}
	for _, entry := range m.ws.changed {
		if entry.Path == path {
			m.selectDiff(path)
			break
		}
	}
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

// navigatePreview loads the preview address: a loopback page, a project file
// path or a file:// address inside the root.
func (m *Model) navigatePreview(address string) {
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	root := m.ws.root
	if !strings.Contains(address, "://") {
		path := strings.TrimPrefix(address, "/")
		if root == "" {
			if text, ok := m.demo.Contents[path]; ok {
				preview := workspace.RenderPreview(text, path, workspace.PreviewKindFor(path, ""))
				preview.Fetched = m.now()
				m.applyPreview(preview, nil)
				return
			}
			m.applyPreview(workspace.Preview{}, errors.New("open a project root or pick a demo file such as README.md"))
			return
		}
		m.ws.loading = true
		m.ws.prevGen++
		m.refresh()
		m.async(func() func() {
			preview, err := workspace.PreviewFile(root, path)
			return func() { m.applyPreview(preview, err) }
		})
		return
	}
	if err := m.shell.Deck().Browser().Navigate(address); err != nil {
		m.ws.prevErr = err.Error()
		m.ws.prevGen++
		m.refresh()
		return
	}
	m.ws.loading = true
	m.ws.prevGen++
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		preview, err := workspace.Fetch(ctx, nil, root, address)
		return func() { m.applyPreview(preview, err) }
	})
}

// applyPreview shows a loaded preview, or why it could not load.
func (m *Model) applyPreview(preview workspace.Preview, err error) {
	m.ws.loading = false
	m.ws.prevGen++
	if err != nil {
		m.ws.prevErr = err.Error()
	} else {
		m.ws.preview, m.ws.prevErr = preview, ""
	}
	m.refresh()
}

// Preview reports the loaded preview and its error.
func (m *Model) Preview() (workspace.Preview, string) { return m.ws.preview, m.ws.prevErr }

// loadPullRequests lists the pull requests of the project root through gh.
func (m *Model) loadPullRequests() {
	if m.ws.prBusy {
		return
	}
	root := m.ws.root
	if root == "" {
		m.ws.prLoaded, m.ws.prErr = true, errors.New("open a project with a root to list its pull requests")
		return
	}
	m.ws.prBusy = true
	runner := m.prRunner
	m.async(func() func() {
		prs, err := workspace.PullRequests(context.Background(), runner, root, 30)
		return func() {
			m.ws.prBusy = false
			m.ws.prLoaded = true
			m.ws.prs, m.ws.prErr = prs, err
			m.refresh()
		}
	})
}

// PullRequests reports the listed pull requests and the listing error.
func (m *Model) PullRequests() ([]workspace.PullRequest, error) { return m.ws.prs, m.ws.prErr }
