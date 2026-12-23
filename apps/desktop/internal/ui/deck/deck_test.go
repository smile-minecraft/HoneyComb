package deck

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestNewDeckDefaults(t *testing.T) {
	if MinWidth != 320 || DefaultWidth != 420 || MaxWidth != 720 {
		t.Fatalf("deck bounds = (%d, %d, %d), want (320, 420, 720)", MinWidth, DefaultWidth, MaxWidth)
	}
	deck := NewDeck()
	if got := deck.Width(); got != DefaultWidth {
		t.Fatalf("width = %d, want %d", got, DefaultWidth)
	}
	if got := deck.Width(); got < MinWidth || got > MaxWidth {
		t.Fatalf("default width %d is outside the %d..%d range", got, MinWidth, MaxWidth)
	}
	if deck.Collapsed() {
		t.Fatal("new deck is collapsed")
	}
	want := []TabID{TabFiles, TabEditor, TabBrowser}
	tabs := deck.Tabs()
	if len(tabs) != len(want) {
		t.Fatalf("core tabs = %d, want %d", len(tabs), len(want))
	}
	for i, tab := range tabs {
		if tab.ID != want[i] {
			t.Errorf("core tab[%d] = %q, want %q", i, tab.ID, want[i])
		}
		if tab.Title == "" || tab.Icon == "" || tab.SurfaceID == "" {
			t.Errorf("core tab %q is incomplete: %+v", tab.ID, tab)
		}
		if tab.Plugin {
			t.Errorf("core tab %q is marked as a plugin tab", tab.ID)
		}
	}
	if deck.Active() != TabFiles {
		t.Fatalf("active tab = %q, want %q", deck.Active(), TabFiles)
	}
	if got := deck.Surfaces().Len(); got != 8 {
		t.Fatalf("surface menu entries = %d, want 8", got)
	}
	if deck.Editor().Mode() != EditorModeCode {
		t.Fatalf("editor mode = %q, want %q", deck.Editor().Mode(), EditorModeCode)
	}
	if deck.Device().Phase() != DevicePhaseOffline {
		t.Fatalf("device phase = %q, want %q", deck.Device().Phase(), DevicePhaseOffline)
	}
	if deck.PullRequests().Status() != PullRequestNone {
		t.Fatalf("pull request status = %q, want %q", deck.PullRequests().Status(), PullRequestNone)
	}
}

func TestDeckWidthClamp(t *testing.T) {
	deck := NewDeck()
	for _, tc := range []struct {
		name  string
		input int
		want  int
	}{
		{name: "negative clamps to minimum", input: -100, want: MinWidth},
		{name: "zero clamps to minimum", input: 0, want: MinWidth},
		{name: "below minimum", input: MinWidth - 1, want: MinWidth},
		{name: "minimum", input: MinWidth, want: MinWidth},
		{name: "middle", input: 500, want: 500},
		{name: "maximum", input: MaxWidth, want: MaxWidth},
		{name: "above maximum", input: MaxWidth + 1, want: MaxWidth},
		{name: "oversized", input: 4000, want: MaxWidth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := deck.SetWidth(tc.input); got != tc.want {
				t.Fatalf("SetWidth(%d) = %d, want %d", tc.input, got, tc.want)
			}
			if got := deck.Width(); got != tc.want {
				t.Fatalf("Width() = %d, want %d", got, tc.want)
			}
		})
	}
	if got := ClampWidth(MinWidth - 1); got != MinWidth {
		t.Fatalf("ClampWidth below minimum = %d, want %d", got, MinWidth)
	}
	if got := ClampWidth(MaxWidth + 1); got != MaxWidth {
		t.Fatalf("ClampWidth above maximum = %d, want %d", got, MaxWidth)
	}
}

func TestDeckCollapse(t *testing.T) {
	deck := NewDeck()
	deck.SetWidth(500)

	deck.SetCollapsed(true)
	if !deck.Collapsed() {
		t.Fatal("deck did not collapse")
	}
	if got := deck.Width(); got != 500 {
		t.Fatalf("width after collapsing = %d, want 500", got)
	}
	if got := deck.Active(); got != TabFiles {
		t.Fatalf("active tab after collapsing = %q, want %q", got, TabFiles)
	}

	if got := deck.ToggleCollapsed(); got {
		t.Fatal("ToggleCollapsed did not expand the deck")
	}
	if deck.Collapsed() {
		t.Fatal("deck is still collapsed")
	}
	if got := deck.ToggleCollapsed(); !got {
		t.Fatal("ToggleCollapsed did not collapse the deck")
	}

	deck.SetCollapsed(false)
	if deck.Collapsed() {
		t.Fatal("SetCollapsed(false) left the deck collapsed")
	}
}

func TestDeckTabLifecycle(t *testing.T) {
	t.Run("open tab activates it", func(t *testing.T) {
		deck := NewDeck()
		err := deck.OpenTab(Tab{ID: TabDevice, Title: "Device", Icon: IconDevice, SurfaceID: SurfaceIDDevice})
		if err != nil {
			t.Fatalf("OpenTab error = %v", err)
		}
		if got := len(deck.Tabs()); got != 4 {
			t.Fatalf("tab count = %d, want 4", got)
		}
		if deck.Active() != TabDevice {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabDevice)
		}
	})

	t.Run("duplicate tab is rejected", func(t *testing.T) {
		deck := NewDeck()
		err := deck.OpenTab(Tab{ID: TabBrowser, Title: "Browser"})
		if !errors.Is(err, ErrDuplicateTab) {
			t.Fatalf("OpenTab error = %v, want %v", err, ErrDuplicateTab)
		}
		if got := len(deck.Tabs()); got != 3 {
			t.Fatalf("tab count = %d, want 3", got)
		}
		if deck.Active() != TabFiles {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabFiles)
		}
	})

	t.Run("invalid tab is rejected", func(t *testing.T) {
		for _, tab := range []Tab{
			{ID: "", Title: "No id"},
			{ID: "custom", Title: "   "},
		} {
			deck := NewDeck()
			if err := deck.OpenTab(tab); !errors.Is(err, ErrInvalidTab) {
				t.Fatalf("OpenTab(%+v) error = %v, want %v", tab, err, ErrInvalidTab)
			}
			if got := len(deck.Tabs()); got != 3 {
				t.Fatalf("tab count = %d, want 3", got)
			}
		}
	})

	t.Run("activate switches tabs", func(t *testing.T) {
		deck := NewDeck()
		if err := deck.Activate(TabBrowser); err != nil {
			t.Fatalf("Activate error = %v", err)
		}
		if deck.Active() != TabBrowser {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabBrowser)
		}
		if err := deck.Activate("missing"); !errors.Is(err, ErrUnknownTab) {
			t.Fatalf("Activate(unknown) error = %v, want %v", err, ErrUnknownTab)
		}
		if deck.Active() != TabBrowser {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabBrowser)
		}
	})

	t.Run("closing the active tab activates the neighbour", func(t *testing.T) {
		deck := NewDeck()
		if err := deck.Activate(TabEditor); err != nil {
			t.Fatalf("Activate error = %v", err)
		}
		if err := deck.CloseTab(TabEditor); err != nil {
			t.Fatalf("CloseTab error = %v", err)
		}
		if got := len(deck.Tabs()); got != 2 {
			t.Fatalf("tab count = %d, want 2", got)
		}
		if deck.Active() != TabBrowser {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabBrowser)
		}
		if _, ok := deck.Tab(TabEditor); ok {
			t.Fatal("closed tab is still open")
		}
	})

	t.Run("closing an inactive tab keeps the active tab", func(t *testing.T) {
		deck := NewDeck()
		if err := deck.CloseTab(TabBrowser); err != nil {
			t.Fatalf("CloseTab error = %v", err)
		}
		if deck.Active() != TabFiles {
			t.Fatalf("active tab = %q, want %q", deck.Active(), TabFiles)
		}
	})

	t.Run("closing an unknown tab fails", func(t *testing.T) {
		deck := NewDeck()
		if err := deck.CloseTab("missing"); !errors.Is(err, ErrUnknownTab) {
			t.Fatalf("CloseTab error = %v, want %v", err, ErrUnknownTab)
		}
	})

	t.Run("closing every tab clears the active tab", func(t *testing.T) {
		deck := NewDeck()
		for _, tab := range deck.Tabs() {
			if err := deck.CloseTab(tab.ID); err != nil {
				t.Fatalf("CloseTab(%s) error = %v", tab.ID, err)
			}
		}
		if got := len(deck.Tabs()); got != 0 {
			t.Fatalf("tab count = %d, want 0", got)
		}
		if got := deck.Active(); got != "" {
			t.Fatalf("active tab = %q, want empty", got)
		}
	})

	t.Run("returned tab slice is a copy", func(t *testing.T) {
		deck := NewDeck()
		tabs := deck.Tabs()
		tabs[0].Title = "mutated"
		first, ok := deck.Tab(TabFiles)
		if !ok {
			t.Fatal("core files tab missing")
		}
		if first.Title != "Files" {
			t.Fatalf("files tab title = %q, want Files", first.Title)
		}
	})
}

func TestDeckOpenSurface(t *testing.T) {
	deck := NewDeck()

	tab, err := deck.OpenSurface(SurfaceIDTerminal)
	if err != nil {
		t.Fatalf("OpenSurface(terminal) error = %v", err)
	}
	if tab.ID != TabTerminal || tab.SurfaceID != SurfaceIDTerminal || tab.Icon != IconTerminal {
		t.Fatalf("terminal tab = %+v", tab)
	}
	if deck.Active() != TabTerminal {
		t.Fatalf("active tab = %q, want %q", deck.Active(), TabTerminal)
	}

	again, err := deck.OpenSurface(SurfaceIDTerminal)
	if err != nil {
		t.Fatalf("second OpenSurface(terminal) error = %v", err)
	}
	if again.ID != TabTerminal {
		t.Fatalf("second open returned tab %q, want %q", again.ID, TabTerminal)
	}
	if got := len(deck.Tabs()); got != 4 {
		t.Fatalf("tab count after re-opening = %d, want 4", got)
	}

	diffTab, err := deck.OpenSurface(SurfaceIDDiff)
	if err != nil {
		t.Fatalf("OpenSurface(diff) error = %v", err)
	}
	if diffTab.ID != TabEditor {
		t.Fatalf("diff surface tab = %q, want %q", diffTab.ID, TabEditor)
	}
	if deck.Editor().Mode() != EditorModeDiff {
		t.Fatalf("editor mode = %q, want %q", deck.Editor().Mode(), EditorModeDiff)
	}
	if deck.Active() != TabEditor {
		t.Fatalf("active tab = %q, want %q", deck.Active(), TabEditor)
	}
	if got := len(deck.Tabs()); got != 4 {
		t.Fatalf("tab count after opening diff = %d, want 4", got)
	}

	if err := deck.CloseTab(TabFiles); err != nil {
		t.Fatalf("CloseTab(files) error = %v", err)
	}
	filesTab, err := deck.OpenSurface(SurfaceIDFiles)
	if err != nil {
		t.Fatalf("OpenSurface(files) error = %v", err)
	}
	if filesTab.ID != TabFiles {
		t.Fatalf("files surface tab = %q, want %q", filesTab.ID, TabFiles)
	}
	if deck.Active() != TabFiles {
		t.Fatalf("active tab = %q, want %q", deck.Active(), TabFiles)
	}

	if _, err := deck.OpenSurface("missing"); !errors.Is(err, ErrUnknownSurface) {
		t.Fatalf("OpenSurface(unknown) error = %v, want %v", err, ErrUnknownSurface)
	}
}

func TestDeckTriggerSurfaceKeycaps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keycap   string
		wantTab  TabID
		wantDiff bool
	}{
		{name: "browser", keycap: "B", wantTab: TabBrowser},
		{name: "browser lower case", keycap: "b", wantTab: TabBrowser},
		{name: "terminal", keycap: "T", wantTab: TabTerminal},
		{name: "files", keycap: "F", wantTab: TabFiles},
		{name: "diff", keycap: "D", wantTab: TabEditor, wantDiff: true},
		{name: "pull request", keycap: "P", wantTab: TabPullRequest},
		{name: "linked items", keycap: "L", wantTab: TabLinkedItems},
		{name: "device", keycap: "M", wantTab: TabDevice},
		{name: "side chat", keycap: "S", wantTab: TabSideChat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deck := NewDeck()
			tab, err := deck.TriggerSurface(tc.keycap)
			if err != nil {
				t.Fatalf("TriggerSurface(%q) error = %v", tc.keycap, err)
			}
			if tab.ID != tc.wantTab {
				t.Fatalf("TriggerSurface(%q) opened tab %q, want %q", tc.keycap, tab.ID, tc.wantTab)
			}
			if deck.Active() != tc.wantTab {
				t.Fatalf("active tab = %q, want %q", deck.Active(), tc.wantTab)
			}
			wantMode := EditorModeCode
			if tc.wantDiff {
				wantMode = EditorModeDiff
			}
			if got := deck.Editor().Mode(); got != wantMode {
				t.Fatalf("editor mode = %q, want %q", got, wantMode)
			}
		})
	}

	for _, keycap := range []string{"Z", "ab", "", "   ", "1"} {
		t.Run("unknown keycap "+keycap, func(t *testing.T) {
			deck := NewDeck()
			if _, err := deck.TriggerSurface(keycap); !errors.Is(err, ErrUnknownShortcut) {
				t.Fatalf("TriggerSurface(%q) error = %v, want %v", keycap, err, ErrUnknownShortcut)
			}
			if deck.Active() != TabFiles {
				t.Fatalf("active tab = %q, want %q", deck.Active(), TabFiles)
			}
		})
	}
}

func TestDeckMountPluginSurface(t *testing.T) {
	contribution := protocol.PluginSurfaceContribution{
		ID:             "notes",
		Title:          "Notes",
		Shortcut:       "N",
		Icon:           "icon.surface.notes",
		WebviewPreview: "preview/index.html",
	}

	t.Run("mount and open", func(t *testing.T) {
		deck := NewDeck()
		if err := deck.MountPluginSurface(contribution); err != nil {
			t.Fatalf("MountPluginSurface error = %v", err)
		}
		if got := deck.Surfaces().Len(); got != 9 {
			t.Fatalf("surface menu entries = %d, want 9", got)
		}
		tab, err := deck.OpenSurface("notes")
		if err != nil {
			t.Fatalf("OpenSurface(notes) error = %v", err)
		}
		if tab.ID != TabID("plugin:notes") {
			t.Fatalf("plugin tab id = %q, want plugin:notes", tab.ID)
		}
		if !tab.Plugin || tab.SurfaceID != "notes" || tab.Title != "Notes" {
			t.Fatalf("plugin tab = %+v", tab)
		}
		if tab.Icon != IconKey("icon.surface.notes") {
			t.Fatalf("plugin tab icon = %q, want icon.surface.notes", tab.Icon)
		}
		triggered, err := deck.TriggerSurface("n")
		if err != nil {
			t.Fatalf("TriggerSurface(n) error = %v", err)
		}
		if triggered.ID != TabID("plugin:notes") {
			t.Fatalf("TriggerSurface(n) = %q, want plugin:notes", triggered.ID)
		}
	})

	t.Run("rejected contributions leave the deck unchanged", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			contribution protocol.PluginSurfaceContribution
			want         error
		}{
			{
				name:         "duplicate built-in id",
				contribution: protocol.PluginSurfaceContribution{ID: SurfaceIDBrowser, Title: "Shadow browser"},
				want:         ErrDuplicateSurfaceID,
			},
			{
				name:         "shortcut collision",
				contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "b"},
				want:         ErrShortcutConflict,
			},
			{
				name:         "unsafe preview path",
				contribution: protocol.PluginSurfaceContribution{ID: "escape", Title: "Escape", WebviewPreview: "../escape.html"},
				want:         ErrUnsafePreviewPath,
			},
			{
				name:         "invalid contribution",
				contribution: protocol.PluginSurfaceContribution{ID: "", Title: "Nameless"},
				want:         ErrInvalidSurfaceContribution,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				deck := NewDeck()
				err := deck.MountPluginSurface(tc.contribution)
				if !errors.Is(err, tc.want) {
					t.Fatalf("MountPluginSurface error = %v, want %v", err, tc.want)
				}
				if got := deck.Surfaces().Len(); got != 8 {
					t.Fatalf("surface menu entries = %d, want 8", got)
				}
				if got := len(deck.Tabs()); got != 3 {
					t.Fatalf("tab count = %d, want 3", got)
				}
				if tc.contribution.ID != "" {
					if entry, ok := deck.Surfaces().Entry(tc.contribution.ID); ok && entry.Plugin {
						t.Fatalf("rejected plugin surface %q was registered", tc.contribution.ID)
					}
				}
			})
		}
	})
}

func TestDeckFileClickInlinePreviewAndEditor(t *testing.T) {
	deck := NewDeck()
	if err := deck.Files().Load([]FileEntry{
		{Path: "src/main.go", Status: FileStatusModified},
		{Path: "README.md", Status: FileStatusUntracked},
	}); err != nil {
		t.Fatalf("Load error = %v", err)
	}
	deck.SetFileContent("src/main.go", "package main\n\nfunc main() {}\n")
	deck.SetFileContent("README.md", "# HoneyComb\n")

	action, err := deck.FileClick("src")
	if err != nil {
		t.Fatalf("FileClick(src) error = %v", err)
	}
	if action.Kind != FileActionToggleDir || !action.Expanded {
		t.Fatalf("directory click action = %+v, want an expanded toggle", action)
	}
	if _, ok := deck.InlinePreview(); ok {
		t.Fatal("directory click produced an inline preview")
	}

	action, err = deck.FileClick("src/main.go")
	if err != nil {
		t.Fatalf("FileClick(src/main.go) error = %v", err)
	}
	if action.Kind != FileActionInlinePreview {
		t.Fatalf("file click action = %+v, want an inline preview", action)
	}
	preview, ok := deck.InlinePreview()
	if !ok {
		t.Fatal("inline preview missing after a single click")
	}
	if preview.Path != "src/main.go" {
		t.Fatalf("inline preview path = %q, want src/main.go", preview.Path)
	}
	if got := len(preview.Lines); got != 3 {
		t.Fatalf("inline preview lines = %d, want 3", got)
	}
	if got := deck.Active(); got != TabFiles {
		t.Fatalf("active tab = %q, want %q after a single click", got, TabFiles)
	}
	if got := deck.Editor().Path(); got != "src/main.go" {
		t.Fatalf("editor path = %q, want src/main.go", got)
	}

	preview.Lines[0] = "mutated"
	again, ok := deck.InlinePreview()
	if !ok || again.Lines[0] != "package main" {
		t.Fatalf("inline preview lines are not copied: %q", again.Lines[0])
	}

	action, err = deck.FileActivate("src/main.go")
	if err != nil {
		t.Fatalf("FileActivate(src/main.go) error = %v", err)
	}
	if action.Kind != FileActionOpenEditor {
		t.Fatalf("file activate action = %+v, want an editor open", action)
	}
	if _, ok := deck.InlinePreview(); ok {
		t.Fatal("inline preview survived the full editor open")
	}
	if got := deck.Active(); got != TabEditor {
		t.Fatalf("active tab = %q, want %q after a double click", got, TabEditor)
	}
	if got := deck.Editor().Mode(); got != EditorModeCode {
		t.Fatalf("editor mode = %q, want %q", got, EditorModeCode)
	}
	if got := deck.Editor().LineCount(); got != 3 {
		t.Fatalf("editor line count = %d, want 3", got)
	}

	action, err = deck.FileExpand("README.md")
	if err != nil {
		t.Fatalf("FileExpand(README.md) error = %v", err)
	}
	if action.Kind != FileActionOpenEditor || action.Path != "README.md" {
		t.Fatalf("expand action on a file = %+v, want an editor open", action)
	}
	if got := deck.Editor().Path(); got != "README.md" {
		t.Fatalf("editor path = %q, want README.md", got)
	}
	if got := deck.Editor().LineCount(); got != 1 {
		t.Fatalf("editor line count = %d, want 1", got)
	}

	if _, err := deck.FileClick("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("FileClick(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
	if _, err := deck.FileActivate("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("FileActivate(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
	if _, err := deck.FileExpand("src/missing.go"); !errors.Is(err, ErrUnknownFile) {
		t.Fatalf("FileExpand(unknown) error = %v, want %v", err, ErrUnknownFile)
	}
}

func TestDeckReopensEditorTabOnActivate(t *testing.T) {
	deck := NewDeck()
	if err := deck.Files().Load([]FileEntry{{Path: "src/main.go", Status: FileStatusModified}}); err != nil {
		t.Fatalf("Load error = %v", err)
	}
	deck.SetFileContent("src/main.go", "package main\n")
	if err := deck.CloseTab(TabEditor); err != nil {
		t.Fatalf("CloseTab(editor) error = %v", err)
	}
	if _, open := deck.Tab(TabEditor); open {
		t.Fatal("editor tab is still open")
	}
	if _, err := deck.FileActivate("src/main.go"); err != nil {
		t.Fatalf("FileActivate error = %v", err)
	}
	tab, ok := deck.Tab(TabEditor)
	if !ok {
		t.Fatal("editor tab was not reopened")
	}
	if tab.ID != TabEditor || tab.SurfaceID != SurfaceIDDiff {
		t.Fatalf("reopened editor tab = %+v", tab)
	}
	if deck.Active() != TabEditor {
		t.Fatalf("active tab = %q, want %q", deck.Active(), TabEditor)
	}
}

func TestDeckSurfacesStayAvailable(t *testing.T) {
	deck := NewDeck()
	deck.SetWidth(520)
	deck.SetCollapsed(true)
	tab, err := deck.TriggerSurface("M")
	if err != nil {
		t.Fatalf("TriggerSurface(M) error = %v", err)
	}
	if tab.ID != TabDevice {
		t.Fatalf("device tab = %q, want %q", tab.ID, TabDevice)
	}
	if !deck.Collapsed() {
		t.Fatal("opening a surface expanded the deck")
	}
	if got := deck.Device().Platform(); got != DevicePlatformIOS {
		t.Fatalf("device platform = %q, want %q", got, DevicePlatformIOS)
	}
}
