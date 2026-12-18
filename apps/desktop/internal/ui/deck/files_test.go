package deck

import (
	"errors"
	"testing"
)

func TestFilesStatusBadges(t *testing.T) {
	state := NewFilesState()
	err := state.Load([]FileEntry{
		{Path: "src/main.go", Status: FileStatusModified},
		{Path: "src/util.go", Status: FileStatusAdded},
		{Path: "legacy.go", Status: FileStatusDeleted},
		{Path: "scratch.txt", Status: FileStatusUntracked},
		{Path: "README.md"},
	})
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}
	if _, err := state.Expand("src"); err != nil {
		t.Fatalf("Expand(src) error = %v", err)
	}

	byPath := make(map[string]FileRow)
	for _, row := range state.Rows() {
		byPath[row.Path] = row
	}
	for _, tc := range []struct {
		name      string
		path      string
		wantBadge string
		wantToken TokenKey
	}{
		{name: "modified", path: "src/main.go", wantBadge: "M", wantToken: TokenFileStatusModified},
		{name: "added", path: "src/util.go", wantBadge: "A", wantToken: TokenFileStatusAdded},
		{name: "deleted", path: "legacy.go", wantBadge: "D", wantToken: TokenFileStatusDeleted},
		{name: "untracked", path: "scratch.txt", wantBadge: "U", wantToken: TokenFileStatusUntracked},
		{name: "unchanged", path: "README.md", wantBadge: "", wantToken: TokenFileTreeForeground},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, ok := byPath[tc.path]
			if !ok {
				t.Fatalf("row %s missing from the tree", tc.path)
			}
			if row.Badge != tc.wantBadge {
				t.Errorf("badge = %q, want %q", row.Badge, tc.wantBadge)
			}
			if row.Token != tc.wantToken {
				t.Errorf("badge token = %q, want %q", row.Token, tc.wantToken)
			}
			if row.IsDir {
				t.Errorf("row %s reported as a directory", tc.path)
			}
		})
	}

	dirRow, ok := byPath["src"]
	if !ok {
		t.Fatal("directory row src missing from the tree")
	}
	if !dirRow.IsDir || !dirRow.Expanded || dirRow.Badge != "" {
		t.Errorf("directory row = %+v, want an expanded directory without a badge", dirRow)
	}
	if dirRow.Depth != 0 || byPath["src/main.go"].Depth != 1 {
		t.Errorf("depths = %d and %d, want 0 and 1", dirRow.Depth, byPath["src/main.go"].Depth)
	}
}

func TestBuildFileTreeOrdering(t *testing.T) {
	root, err := BuildFileTree([]FileEntry{
		{Path: "zeta.go", Status: FileStatusModified},
		{Path: "src/b.go", Status: FileStatusAdded},
		{Path: "alpha.go", Status: FileStatusUntracked},
		{Path: "src/a.go", Status: FileStatusModified},
		{Path: "src/nested/c.go", Status: FileStatusModified},
	})
	if err != nil {
		t.Fatalf("BuildFileTree error = %v", err)
	}
	var top []string
	for _, child := range root.Children {
		top = append(top, child.Name)
	}
	wantTop := []string{"src", "alpha.go", "zeta.go"}
	if len(top) != len(wantTop) {
		t.Fatalf("top level = %v, want %v", top, wantTop)
	}
	for i, name := range top {
		if name != wantTop[i] {
			t.Errorf("top level[%d] = %q, want %q", i, name, wantTop[i])
		}
	}
	src := root.Children[0]
	if len(src.Children) != 3 {
		t.Fatalf("src children = %d, want 3", len(src.Children))
	}
	if src.Children[0].Name != "nested" || !src.Children[0].IsDir || src.Children[0].Path != "src/nested" {
		t.Errorf("first src child = %+v, want directory src/nested", src.Children[0])
	}
	if src.Children[1].Name != "a.go" || src.Children[2].Name != "b.go" {
		t.Errorf("src files = %q and %q, want a.go then b.go", src.Children[1].Name, src.Children[2].Name)
	}
}

func TestBuildFileTreeRejectsUnsafePaths(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry FileEntry
	}{
		{name: "empty path", entry: FileEntry{Path: "", Status: FileStatusModified}},
		{name: "parent traversal", entry: FileEntry{Path: "../secret.go", Status: FileStatusModified}},
		{name: "nested traversal", entry: FileEntry{Path: "src/../../secret.go", Status: FileStatusModified}},
		{name: "absolute path", entry: FileEntry{Path: "/etc/passwd", Status: FileStatusModified}},
		{name: "backslash separator", entry: FileEntry{Path: "src\\main.go", Status: FileStatusModified}},
		{name: "current directory segment", entry: FileEntry{Path: "src/./main.go", Status: FileStatusModified}},
		{name: "empty segment", entry: FileEntry{Path: "src//main.go", Status: FileStatusModified}},
		{name: "trailing slash", entry: FileEntry{Path: "src/", Status: FileStatusModified}},
		{name: "drive prefix", entry: FileEntry{Path: "C:/temp/main.go", Status: FileStatusModified}},
		{name: "control character", entry: FileEntry{Path: "src/ma\x00in.go", Status: FileStatusModified}},
		{name: "unknown status", entry: FileEntry{Path: "src/main.go", Status: FileStatus("X")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := BuildFileTree([]FileEntry{tc.entry})
			if !errors.Is(err, ErrInvalidFilePath) {
				t.Fatalf("BuildFileTree(%q) error = %v, want %v", tc.entry.Path, err, ErrInvalidFilePath)
			}
			if root != nil {
				t.Fatalf("BuildFileTree returned a tree alongside error %v", err)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		entries []FileEntry
	}{
		{
			name: "duplicate file",
			entries: []FileEntry{
				{Path: "src/main.go", Status: FileStatusModified},
				{Path: "src/main.go", Status: FileStatusAdded},
			},
		},
		{
			name: "file then directory with the same name",
			entries: []FileEntry{
				{Path: "src", Status: FileStatusModified},
				{Path: "src/main.go", Status: FileStatusModified},
			},
		},
		{
			name: "directory then file with the same name",
			entries: []FileEntry{
				{Path: "src/main.go", Status: FileStatusModified},
				{Path: "src", Status: FileStatusModified},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildFileTree(tc.entries); !errors.Is(err, ErrDuplicateFile) {
				t.Fatalf("BuildFileTree error = %v, want %v", err, ErrDuplicateFile)
			}
		})
	}
}

func TestFilesExpandCollapse(t *testing.T) {
	state := NewFilesState()
	if err := state.Load([]FileEntry{
		{Path: "src/ui/deck.go", Status: FileStatusModified},
		{Path: "src/main.go", Status: FileStatusModified},
		{Path: "README.md", Status: FileStatusUntracked},
	}); err != nil {
		t.Fatalf("Load error = %v", err)
	}

	for _, tc := range []struct {
		name      string
		action    func() (FileAction, error)
		wantRows  int
		wantKind  FileActionKind
		wantOpen  bool
		checkPath string
	}{
		{
			name:      "collapsed by default",
			wantRows:  2,
			wantKind:  FileActionToggleDir,
			checkPath: "src",
		},
		{
			name:      "click expands",
			action:    func() (FileAction, error) { return state.Click("src") },
			wantRows:  4,
			wantKind:  FileActionToggleDir,
			wantOpen:  true,
			checkPath: "src",
		},
		{
			name:      "expand action on a directory",
			action:    func() (FileAction, error) { return state.Expand("src/ui") },
			wantRows:  5,
			wantKind:  FileActionToggleDir,
			wantOpen:  true,
			checkPath: "src/ui",
		},
		{
			name:      "click collapses",
			action:    func() (FileAction, error) { return state.Click("src") },
			wantRows:  2,
			wantKind:  FileActionToggleDir,
			checkPath: "src",
		},
		{
			name:      "expand action is idempotent",
			action:    func() (FileAction, error) { return state.Expand("src") },
			wantRows:  5,
			wantKind:  FileActionToggleDir,
			wantOpen:  true,
			checkPath: "src",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var action FileAction
			if tc.action != nil {
				var err error
				action, err = tc.action()
				if err != nil {
					t.Fatalf("action error = %v", err)
				}
				if action.Kind != tc.wantKind {
					t.Errorf("action kind = %q, want %q", action.Kind, tc.wantKind)
				}
				if action.Path != tc.checkPath {
					t.Errorf("action path = %q, want %q", action.Path, tc.checkPath)
				}
			}
			if got := len(state.Rows()); got != tc.wantRows {
				t.Fatalf("row count = %d, want %d", got, tc.wantRows)
			}
			if got := state.IsExpanded(tc.checkPath); got != tc.wantOpen {
				t.Fatalf("IsExpanded(%s) = %v, want %v", tc.checkPath, got, tc.wantOpen)
			}
		})
	}

	if err := state.Collapse("README.md"); !errors.Is(err, ErrNotDirectory) {
		t.Fatalf("Collapse(file) error = %v, want %v", err, ErrNotDirectory)
	}
	if err := state.Collapse("missing"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("Collapse(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
	if _, err := state.Click("README.md"); err != nil {
		t.Fatalf("Click(README.md) error = %v", err)
	}
	if err := state.Collapse("src"); err != nil {
		t.Fatalf("Collapse(src) error = %v", err)
	}
	if got := len(state.Rows()); got != 2 {
		t.Fatalf("row count after collapse = %d, want 2", got)
	}
}

func TestFilesClickVersusDoubleClick(t *testing.T) {
	state := NewFilesState()
	if err := state.Load([]FileEntry{
		{Path: "src/main.go", Status: FileStatusModified},
		{Path: "src/lib.go", Status: FileStatusAdded},
	}); err != nil {
		t.Fatalf("Load error = %v", err)
	}
	if _, err := state.Expand("src"); err != nil {
		t.Fatalf("Expand(src) error = %v", err)
	}

	action, err := state.Click("src/main.go")
	if err != nil {
		t.Fatalf("Click error = %v", err)
	}
	if action.Kind != FileActionInlinePreview || action.Path != "src/main.go" {
		t.Fatalf("single click action = %+v, want an inline preview of src/main.go", action)
	}
	if state.PreviewMode() != PreviewModeInline {
		t.Fatalf("preview mode = %q, want %q", state.PreviewMode(), PreviewModeInline)
	}
	if state.InlinePreviewPath() != "src/main.go" {
		t.Fatalf("inline preview path = %q, want src/main.go", state.InlinePreviewPath())
	}
	if state.Selected() != "src/main.go" {
		t.Fatalf("selected = %q, want src/main.go", state.Selected())
	}

	action, err = state.DoubleClick("src/main.go")
	if err != nil {
		t.Fatalf("DoubleClick error = %v", err)
	}
	if action.Kind != FileActionOpenEditor || action.Path != "src/main.go" {
		t.Fatalf("double click action = %+v, want a full-height editor open", action)
	}
	if state.PreviewMode() != PreviewModeFull {
		t.Fatalf("preview mode = %q, want %q", state.PreviewMode(), PreviewModeFull)
	}
	if state.InlinePreviewPath() != "" {
		t.Fatalf("inline preview path = %q, want empty in full editor mode", state.InlinePreviewPath())
	}

	action, err = state.Expand("src/lib.go")
	if err != nil {
		t.Fatalf("Expand(file) error = %v", err)
	}
	if action.Kind != FileActionOpenEditor || action.Path != "src/lib.go" {
		t.Fatalf("expand action on a file = %+v, want a full-height editor open", action)
	}
	if state.Selected() != "src/lib.go" || state.PreviewMode() != PreviewModeFull {
		t.Fatalf("state after expand = (%q, %q), want (src/lib.go, %q)",
			state.Selected(), state.PreviewMode(), PreviewModeFull)
	}

	if _, err := state.Click("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("Click(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
	if _, err := state.DoubleClick("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("DoubleClick(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
	if _, err := state.Expand("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("Expand(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
}

func TestFilesLoadResetsState(t *testing.T) {
	state := NewFilesState()
	if err := state.Load([]FileEntry{{Path: "src/main.go", Status: FileStatusModified}}); err != nil {
		t.Fatalf("Load error = %v", err)
	}
	if _, err := state.Expand("src"); err != nil {
		t.Fatalf("Expand error = %v", err)
	}
	if _, err := state.Click("src/main.go"); err != nil {
		t.Fatalf("Click error = %v", err)
	}
	if err := state.Load([]FileEntry{{Path: "docs/guide.md", Status: FileStatusAdded}}); err != nil {
		t.Fatalf("second Load error = %v", err)
	}
	if state.Selected() != "" || state.PreviewMode() != PreviewModeNone || state.IsExpanded("src") {
		t.Fatalf("state after Load = (%q, %q, %v), want a clean tree",
			state.Selected(), state.PreviewMode(), state.IsExpanded("src"))
	}
	if _, ok := state.Node("src/main.go"); ok {
		t.Fatal("stale node src/main.go survived a reload")
	}
	if err := state.Load([]FileEntry{{Path: "../escape.go", Status: FileStatusModified}}); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("unsafe reload error = %v, want %v", err, ErrInvalidFilePath)
	}
	if _, ok := state.Node("docs/guide.md"); !ok {
		t.Fatal("rejected reload discarded the previous tree")
	}
}

func TestFileStatusValues(t *testing.T) {
	want := []string{"M", "A", "D", "U"}
	got := FileStatusValues()
	if len(got) != len(want) {
		t.Fatalf("status values = %d, want %d", len(got), len(want))
	}
	for i, status := range got {
		if !status.IsValid() {
			t.Errorf("status %q reported invalid", status)
		}
		if string(status) != want[i] {
			t.Errorf("status[%d] = %q, want %q", i, status, want[i])
		}
		if status.Badge() != want[i] {
			t.Errorf("badge[%d] = %q, want %q", i, status.Badge(), want[i])
		}
	}
	if FileStatus("X").IsValid() {
		t.Error("unknown status reported valid")
	}
	if !FileStatusUnchanged.IsValid() {
		t.Error("unchanged status reported invalid")
	}
}
