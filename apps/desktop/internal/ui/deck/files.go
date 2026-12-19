package deck

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// File tree errors.
var (
	ErrInvalidFilePath = errors.New("deck: invalid file path")
	ErrDuplicateFile   = errors.New("deck: duplicate file path")
	ErrUnknownFile     = errors.New("deck: unknown file path")
	ErrNotDirectory    = errors.New("deck: path is not a directory")
)

// FileStatus is the git status badge rendered on a file tree row.
type FileStatus string

const (
	// FileStatusUnchanged marks a tracked file with no working tree change.
	FileStatusUnchanged FileStatus = ""
	// FileStatusModified marks a modified file ("M").
	FileStatusModified FileStatus = "M"
	// FileStatusAdded marks a staged new file ("A").
	FileStatusAdded FileStatus = "A"
	// FileStatusDeleted marks a deleted file ("D").
	FileStatusDeleted FileStatus = "D"
	// FileStatusUntracked marks an untracked file ("U").
	FileStatusUntracked FileStatus = "U"
)

// FileStatusValues returns every defined file status.
func FileStatusValues() []FileStatus {
	return []FileStatus{
		FileStatusModified,
		FileStatusAdded,
		FileStatusDeleted,
		FileStatusUntracked,
	}
}

// IsValid reports whether status is a defined file status.
func (s FileStatus) IsValid() bool {
	switch s {
	case FileStatusUnchanged, FileStatusModified, FileStatusAdded, FileStatusDeleted, FileStatusUntracked:
		return true
	default:
		return false
	}
}

// Badge returns the single-letter badge rendered on the row.
func (s FileStatus) Badge() string { return string(s) }

// Token returns the semantic theme token key for the badge colour.
func (s FileStatus) Token() TokenKey {
	switch s {
	case FileStatusModified:
		return TokenFileStatusModified
	case FileStatusAdded:
		return TokenFileStatusAdded
	case FileStatusDeleted:
		return TokenFileStatusDeleted
	case FileStatusUntracked:
		return TokenFileStatusUntracked
	default:
		return TokenFileTreeForeground
	}
}

// FileEntry is one workspace file shown in the files tab.
type FileEntry struct {
	Path   string
	Status FileStatus
}

// FileNode is a node of the workspace file tree.
type FileNode struct {
	Path     string
	Name     string
	IsDir    bool
	Status   FileStatus
	Depth    int
	Children []*FileNode
}

// FileRow is one rendered row of the files tab: a directory or a file at its
// tree depth.
type FileRow struct {
	Path     string
	Name     string
	Depth    int
	IsDir    bool
	Expanded bool
	Status   FileStatus
	Badge    string
	Token    TokenKey
}

// PreviewMode tracks which view a selected file is shown in.
type PreviewMode string

const (
	// PreviewModeNone means no file has been selected yet.
	PreviewModeNone PreviewMode = "none"
	// PreviewModeInline is the lower-half code preview inside the files tab.
	PreviewModeInline PreviewMode = "inline"
	// PreviewModeFull is the full-height editor tab.
	PreviewModeFull PreviewMode = "full"
)

// FileActionKind classifies the effect of a files tab interaction.
type FileActionKind string

const (
	// FileActionToggleDir expands or collapses a directory row.
	FileActionToggleDir FileActionKind = "toggleDir"
	// FileActionInlinePreview refreshes the lower-half preview of a file.
	FileActionInlinePreview FileActionKind = "inlinePreview"
	// FileActionOpenEditor opens a file in the full-height editor tab.
	FileActionOpenEditor FileActionKind = "openEditor"
)

// FileAction is the outcome of a files tab interaction.
type FileAction struct {
	Kind     FileActionKind
	Path     string
	Expanded bool
}

// BuildFileTree validates workspace-relative file entries and arranges them into
// a sorted tree: directories first, then files, each alphabetical. Entry paths
// must be relative, slash separated, and free of traversal segments.
func BuildFileTree(entries []FileEntry) (*FileNode, error) {
	root := &FileNode{IsDir: true}
	for _, entry := range entries {
		segments, err := splitFilePath(entry.Path)
		if err != nil {
			return nil, err
		}
		if !entry.Status.IsValid() {
			return nil, fmt.Errorf("%w: unknown status %q for %s", ErrInvalidFilePath, entry.Status, entry.Path)
		}
		if err := insertFile(root, entry, segments); err != nil {
			return nil, err
		}
	}
	sortFileTree(root)
	return root, nil
}

// insertFile adds one entry to the tree, creating intermediate directories.
func insertFile(root *FileNode, entry FileEntry, segments []string) error {
	node := root
	for depth, segment := range segments {
		last := depth == len(segments)-1
		child := findChild(node, segment)
		if last {
			if child != nil {
				if child.IsDir {
					return fmt.Errorf("%w: %s is both a file and a directory", ErrDuplicateFile, entry.Path)
				}
				return fmt.Errorf("%w: %s", ErrDuplicateFile, entry.Path)
			}
			node.Children = append(node.Children, &FileNode{
				Path:   entry.Path,
				Name:   segment,
				Status: entry.Status,
				Depth:  depth,
			})
			return nil
		}
		if child == nil {
			child = &FileNode{
				Path:  strings.Join(segments[:depth+1], "/"),
				Name:  segment,
				IsDir: true,
				Depth: depth,
			}
			node.Children = append(node.Children, child)
		} else if !child.IsDir {
			return fmt.Errorf("%w: %s is both a file and a directory", ErrDuplicateFile, entry.Path)
		}
		node = child
	}
	return nil
}

func findChild(node *FileNode, name string) *FileNode {
	for _, child := range node.Children {
		if child.Name == name {
			return child
		}
	}
	return nil
}

func sortFileTree(node *FileNode) {
	sort.SliceStable(node.Children, func(i, j int) bool {
		left, right := node.Children[i], node.Children[j]
		if left.IsDir != right.IsDir {
			return left.IsDir
		}
		return left.Name < right.Name
	})
	for _, child := range node.Children {
		sortFileTree(child)
	}
}

// splitFilePath validates a workspace-relative path and splits it into segments.
// Paths must use forward slashes, must not be absolute, and must not contain
// parent-directory, current-directory, or empty segments.
func splitFilePath(path string) ([]string, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: empty path", ErrInvalidFilePath)
	}
	if strings.ContainsRune(path, '\\') {
		return nil, fmt.Errorf("%w: %s must use forward slashes", ErrInvalidFilePath, path)
	}
	if strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("%w: %s must be relative", ErrInvalidFilePath, path)
	}
	if strings.ContainsRune(path, ':') {
		return nil, fmt.Errorf("%w: %s must not carry a drive or scheme prefix", ErrInvalidFilePath, path)
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: %s contains a control character", ErrInvalidFilePath, path)
		}
	}
	segments := strings.Split(path, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return nil, fmt.Errorf("%w: %s contains an unsafe segment", ErrInvalidFilePath, path)
		}
	}
	return segments, nil
}

// FilesState is the state model of the files tab.
type FilesState struct {
	root     *FileNode
	index    map[string]*FileNode
	expanded map[string]bool
	selected string
	preview  PreviewMode
}

// NewFilesState builds an empty files tab.
func NewFilesState() *FilesState {
	return &FilesState{
		root:     &FileNode{IsDir: true},
		index:    make(map[string]*FileNode),
		expanded: make(map[string]bool),
		preview:  PreviewModeNone,
	}
}

// Load replaces the file tree and clears expansion, selection, and preview
// state.
func (f *FilesState) Load(entries []FileEntry) error {
	root, err := BuildFileTree(entries)
	if err != nil {
		return err
	}
	index := make(map[string]*FileNode, len(entries))
	var walk func(node *FileNode)
	walk = func(node *FileNode) {
		if node.Path != "" {
			index[node.Path] = node
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)
	f.root = root
	f.index = index
	f.expanded = make(map[string]bool)
	f.selected = ""
	f.preview = PreviewModeNone
	return nil
}

// Rows returns the flattened visible rows in tree order. Children of a collapsed
// directory are omitted.
func (f *FilesState) Rows() []FileRow {
	if f.root == nil {
		return nil
	}
	rows := make([]FileRow, 0, len(f.index))
	var walk func(node *FileNode)
	walk = func(node *FileNode) {
		for _, child := range node.Children {
			expanded := child.IsDir && f.expanded[child.Path]
			rows = append(rows, FileRow{
				Path:     child.Path,
				Name:     child.Name,
				Depth:    child.Depth,
				IsDir:    child.IsDir,
				Expanded: expanded,
				Status:   child.Status,
				Badge:    child.Status.Badge(),
				Token:    child.Status.Token(),
			})
			if expanded {
				walk(child)
			}
		}
	}
	walk(f.root)
	return rows
}

// Click handles a single click: directories toggle their expansion, files
// refresh the inline preview in the lower half of the files tab.
func (f *FilesState) Click(path string) (FileAction, error) {
	node, ok := f.index[path]
	if !ok {
		return FileAction{}, fmt.Errorf("%w: %s", ErrUnknownFile, path)
	}
	if node.IsDir {
		return f.toggleDir(node), nil
	}
	f.selected = node.Path
	f.preview = PreviewModeInline
	return FileAction{Kind: FileActionInlinePreview, Path: node.Path}, nil
}

// DoubleClick handles a double click: directories toggle their expansion, files
// open in the full-height editor tab.
func (f *FilesState) DoubleClick(path string) (FileAction, error) {
	node, ok := f.index[path]
	if !ok {
		return FileAction{}, fmt.Errorf("%w: %s", ErrUnknownFile, path)
	}
	if node.IsDir {
		return f.toggleDir(node), nil
	}
	f.selected = node.Path
	f.preview = PreviewModeFull
	return FileAction{Kind: FileActionOpenEditor, Path: node.Path}, nil
}

// Expand opens a directory or, for a file row, opens the full-height editor
// tab. It is the explicit expand action of the files tab.
func (f *FilesState) Expand(path string) (FileAction, error) {
	node, ok := f.index[path]
	if !ok {
		return FileAction{}, fmt.Errorf("%w: %s", ErrUnknownFile, path)
	}
	if !node.IsDir {
		f.selected = node.Path
		f.preview = PreviewModeFull
		return FileAction{Kind: FileActionOpenEditor, Path: node.Path}, nil
	}
	if f.expanded == nil {
		f.expanded = make(map[string]bool)
	}
	f.expanded[node.Path] = true
	return FileAction{Kind: FileActionToggleDir, Path: node.Path, Expanded: true}, nil
}

// Collapse closes a directory row.
func (f *FilesState) Collapse(path string) error {
	node, ok := f.index[path]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownFile, path)
	}
	if !node.IsDir {
		return fmt.Errorf("%w: %s", ErrNotDirectory, path)
	}
	delete(f.expanded, node.Path)
	return nil
}

// IsExpanded reports whether a directory row is expanded.
func (f *FilesState) IsExpanded(path string) bool { return f.expanded[path] }

// Selected returns the path selected by the last file interaction.
func (f *FilesState) Selected() string { return f.selected }

// PreviewMode reports where the selected file is shown.
func (f *FilesState) PreviewMode() PreviewMode { return f.preview }

// InlinePreviewPath returns the path shown in the lower-half preview, or the
// empty string when no inline preview is active.
func (f *FilesState) InlinePreviewPath() string {
	if f.preview != PreviewModeInline {
		return ""
	}
	return f.selected
}

// Node looks up a tree node by path.
func (f *FilesState) Node(path string) (FileNode, bool) {
	node, ok := f.index[path]
	if !ok {
		return FileNode{}, false
	}
	return *node, true
}

func (f *FilesState) toggleDir(node *FileNode) FileAction {
	if f.expanded == nil {
		f.expanded = make(map[string]bool)
	}
	if f.expanded[node.Path] {
		delete(f.expanded, node.Path)
		return FileAction{Kind: FileActionToggleDir, Path: node.Path, Expanded: false}
	}
	f.expanded[node.Path] = true
	return FileAction{Kind: FileActionToggleDir, Path: node.Path, Expanded: true}
}

// Reload replaces the file tree like Load, but keeps every expanded directory
// and the selection that still exist, so a refresh after the files changed on
// disk does not collapse what the user opened.
func (f *FilesState) Reload(entries []FileEntry) error {
	expanded, selected, preview := f.expanded, f.selected, f.preview
	if err := f.Load(entries); err != nil {
		return err
	}
	for path, open := range expanded {
		if node, ok := f.index[path]; ok && open && node.IsDir {
			f.expanded[path] = true
		}
	}
	if _, ok := f.index[selected]; ok {
		f.selected = selected
		f.preview = preview
	}
	return nil
}
