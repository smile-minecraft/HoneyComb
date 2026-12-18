package deck

import (
	"errors"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSurfaceMenuBuiltins(t *testing.T) {
	menu := NewSurfaceMenu()
	want := []struct {
		id       string
		kind     SurfaceKind
		title    string
		icon     IconKey
		shortcut string
	}{
		{id: SurfaceIDBrowser, kind: SurfaceBrowser, title: "Browser", icon: IconBrowser, shortcut: "B"},
		{id: SurfaceIDTerminal, kind: SurfaceTerminal, title: "Terminal", icon: IconTerminal, shortcut: "T"},
		{id: SurfaceIDFiles, kind: SurfaceFiles, title: "Files", icon: IconFiles, shortcut: "F"},
		{id: SurfaceIDDiff, kind: SurfaceDiff, title: "Diff", icon: IconDiff, shortcut: "D"},
		{id: SurfaceIDPullRequest, kind: SurfacePullRequest, title: "Pull request", icon: IconPullRequest, shortcut: "P"},
		{id: SurfaceIDLinkedItems, kind: SurfaceLinkedItems, title: "Linked items", icon: IconLinkedItems, shortcut: "L"},
		{id: SurfaceIDDevice, kind: SurfaceDevice, title: "Device", icon: IconDevice, shortcut: "M"},
		{id: SurfaceIDSideChat, kind: SurfaceSideChat, title: "Side chat", icon: IconSideChat, shortcut: "S"},
	}
	entries := menu.Entries()
	if len(entries) != len(want) {
		t.Fatalf("built-in surface count = %d, want %d", len(entries), len(want))
	}
	seenIcons := make(map[IconKey]string)
	seenShortcuts := make(map[string]string)
	for i, entry := range entries {
		if entry.ID != want[i].id || entry.Kind != want[i].kind || entry.Title != want[i].title {
			t.Errorf("entry %d = %+v, want %+v", i, entry, want[i])
		}
		if entry.Icon != want[i].icon {
			t.Errorf("entry %s icon = %q, want %q", entry.ID, entry.Icon, want[i].icon)
		}
		if entry.Shortcut != want[i].shortcut {
			t.Errorf("entry %s keycap = %q, want %q", entry.ID, entry.Shortcut, want[i].shortcut)
		}
		if entry.IconToken != TokenSurfaceIconStroke {
			t.Errorf("entry %s icon token = %q, want %q", entry.ID, entry.IconToken, TokenSurfaceIconStroke)
		}
		if entry.KeycapToken != TokenSurfaceKeycap {
			t.Errorf("entry %s keycap token = %q, want %q", entry.ID, entry.KeycapToken, TokenSurfaceKeycap)
		}
		if entry.Plugin {
			t.Errorf("built-in entry %s is marked as a plugin surface", entry.ID)
		}
		if entry.WebviewPreview != "" {
			t.Errorf("built-in entry %s carries a webview preview %q", entry.ID, entry.WebviewPreview)
		}
		if owner, dup := seenIcons[entry.Icon]; dup {
			t.Errorf("icon %q reused by %s and %s", entry.Icon, owner, entry.ID)
		}
		seenIcons[entry.Icon] = entry.ID
		if owner, dup := seenShortcuts[entry.Shortcut]; dup {
			t.Errorf("keycap %q reused by %s and %s", entry.Shortcut, owner, entry.ID)
		}
		seenShortcuts[entry.Shortcut] = entry.ID
		if got, ok := menu.Entry(entry.ID); !ok || got != entry {
			t.Errorf("Entry(%q) = %+v, %v", entry.ID, got, ok)
		}
	}
	if got := menu.Len(); got != len(want) {
		t.Fatalf("Len() = %d, want %d", got, len(want))
	}
	if _, ok := menu.Entry("missing"); ok {
		t.Fatal("Entry(missing) reported a surface")
	}
}

func TestSurfaceMenuTriggerKeycaps(t *testing.T) {
	menu := NewSurfaceMenu()
	for _, tc := range []struct {
		name   string
		keycap string
		wantID string
	}{
		{name: "B", keycap: "B", wantID: SurfaceIDBrowser},
		{name: "b", keycap: "b", wantID: SurfaceIDBrowser},
		{name: "padded", keycap: " t ", wantID: SurfaceIDTerminal},
		{name: "T", keycap: "T", wantID: SurfaceIDTerminal},
		{name: "F", keycap: "F", wantID: SurfaceIDFiles},
		{name: "D", keycap: "D", wantID: SurfaceIDDiff},
		{name: "P", keycap: "P", wantID: SurfaceIDPullRequest},
		{name: "L", keycap: "L", wantID: SurfaceIDLinkedItems},
		{name: "M", keycap: "M", wantID: SurfaceIDDevice},
		{name: "S", keycap: "S", wantID: SurfaceIDSideChat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry, err := menu.Trigger(tc.keycap)
			if err != nil {
				t.Fatalf("Trigger(%q) error = %v", tc.keycap, err)
			}
			if entry.ID != tc.wantID {
				t.Fatalf("Trigger(%q) = %q, want %q", tc.keycap, entry.ID, tc.wantID)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		keycap string
	}{
		{name: "unbound letter", keycap: "Z"},
		{name: "two characters", keycap: "AB"},
		{name: "empty", keycap: ""},
		{name: "whitespace", keycap: "   "},
		{name: "digit", keycap: "7"},
		{name: "symbol", keycap: "%"},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			if _, err := menu.Trigger(tc.keycap); !errors.Is(err, ErrUnknownShortcut) {
				t.Fatalf("Trigger(%q) error = %v, want %v", tc.keycap, err, ErrUnknownShortcut)
			}
		})
	}
}

func TestSurfaceMenuMountPlugin(t *testing.T) {
	menu := NewSurfaceMenu()
	err := menu.MountPlugin(protocol.PluginSurfaceContribution{
		ID:             "notes",
		Title:          "Notes",
		Shortcut:       "n",
		Icon:           "icon.surface.notes",
		WebviewPreview: "preview/index.html",
	})
	if err != nil {
		t.Fatalf("MountPlugin error = %v", err)
	}
	if got := menu.Len(); got != 9 {
		t.Fatalf("surface count = %d, want 9", got)
	}
	entry, ok := menu.Entry("notes")
	if !ok {
		t.Fatal("mounted surface missing from the menu")
	}
	if entry.Kind != SurfacePlugin || !entry.Plugin {
		t.Fatalf("mounted entry = %+v, want a plugin surface", entry)
	}
	if entry.Title != "Notes" || entry.Shortcut != "n" {
		t.Fatalf("mounted entry = %+v, want title Notes and the normalised keycap n", entry)
	}
	if entry.Icon != IconKey("icon.surface.notes") {
		t.Fatalf("mounted icon = %q, want icon.surface.notes", entry.Icon)
	}
	if entry.WebviewPreview != "preview/index.html" {
		t.Fatalf("mounted preview = %q, want preview/index.html", entry.WebviewPreview)
	}
	if entry.IconToken != TokenSurfaceIconStroke || entry.KeycapToken != TokenSurfaceKeycap {
		t.Fatalf("mounted entry tokens = %+v", entry)
	}
	triggered, err := menu.Trigger("n")
	if err != nil {
		t.Fatalf("Trigger(n) error = %v", err)
	}
	if triggered.ID != "notes" {
		t.Fatalf("Trigger(n) = %q, want notes", triggered.ID)
	}
	entries := menu.Entries()
	if entries[len(entries)-1].ID != "notes" {
		t.Fatalf("plugin surface is not appended last: %+v", entries[len(entries)-1])
	}
	if builtin, err := menu.Trigger("B"); err != nil || builtin.ID != SurfaceIDBrowser {
		t.Fatalf("built-in keycap after mounting = %+v, %v", builtin, err)
	}

	plain := NewSurfaceMenu()
	if err := plain.MountPlugin(protocol.PluginSurfaceContribution{ID: "graph", Title: "Graph"}); err != nil {
		t.Fatalf("MountPlugin without keycap error = %v", err)
	}
	graph, ok := plain.Entry("graph")
	if !ok {
		t.Fatal("mounted surface without keycap missing")
	}
	if graph.Shortcut != "" {
		t.Fatalf("mounted shortcut = %q, want empty", graph.Shortcut)
	}
	if graph.Icon != IconPlugin {
		t.Fatalf("mounted icon = %q, want the default %q", graph.Icon, IconPlugin)
	}
	if graph.WebviewPreview != "" {
		t.Fatalf("mounted preview = %q, want empty", graph.WebviewPreview)
	}
	if err := plain.MountPlugin(protocol.PluginSurfaceContribution{ID: "second", Title: "Second"}); err != nil {
		t.Fatalf("second keyless MountPlugin error = %v", err)
	}
	if got := plain.Len(); got != 10 {
		t.Fatalf("surface count after two plugin mounts = %d, want 10", got)
	}

	chord := NewSurfaceMenu()
	if err := chord.MountPlugin(protocol.PluginSurfaceContribution{
		ID:       "hexmap",
		Title:    "Plan Hex Map",
		Shortcut: "Cmd+Shift+H",
	}); err != nil {
		t.Fatalf("chord MountPlugin error = %v", err)
	}
	chordEntry, ok := chord.Entry("hexmap")
	if !ok || chordEntry.Shortcut != "cmd+shift+h" {
		t.Fatalf("chord entry = %+v, %v, want the normalised binding cmd+shift+h", chordEntry, ok)
	}
	triggeredChord, err := chord.Trigger("CMD+SHIFT+H")
	if err != nil || triggeredChord.ID != "hexmap" {
		t.Fatalf("Trigger(chord) = %+v, %v, want hexmap", triggeredChord, err)
	}
	if err := chord.MountPlugin(protocol.PluginSurfaceContribution{
		ID:       "hexmap2",
		Title:    "Second",
		Shortcut: "cmd+shift+h",
	}); !errors.Is(err, ErrShortcutConflict) {
		t.Fatalf("chord conflict error = %v, want %v", err, ErrShortcutConflict)
	}
}

func TestSurfaceMenuRejectsBadContributions(t *testing.T) {
	for _, tc := range []struct {
		name         string
		contribution protocol.PluginSurfaceContribution
		want         error
	}{
		{
			name:         "missing id",
			contribution: protocol.PluginSurfaceContribution{Title: "Nameless"},
			want:         ErrInvalidSurfaceContribution,
		},
		{
			name:         "missing title",
			contribution: protocol.PluginSurfaceContribution{ID: "titled"},
			want:         ErrInvalidSurfaceContribution,
		},
		{
			name:         "duplicate built-in id",
			contribution: protocol.PluginSurfaceContribution{ID: SurfaceIDTerminal, Title: "Shadow terminal"},
			want:         ErrDuplicateSurfaceID,
		},
		{
			name:         "shortcut collides with a built-in",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "B"},
			want:         ErrShortcutConflict,
		},
		{
			name:         "shortcut collision is case insensitive",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "p"},
			want:         ErrShortcutConflict,
		},
		{
			name:         "trailing chord separator",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "cmd+"},
			want:         ErrInvalidShortcut,
		},
		{
			name:         "empty chord segment",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "shift++a"},
			want:         ErrInvalidShortcut,
		},
		{
			name:         "non printable shortcut",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", Shortcut: "cmd+\x01"},
			want:         ErrInvalidShortcut,
		},
		{
			name:         "parent traversal preview",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", WebviewPreview: "../escape.html"},
			want:         ErrUnsafePreviewPath,
		},
		{
			name:         "absolute preview",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", WebviewPreview: "/etc/index.html"},
			want:         ErrUnsafePreviewPath,
		},
		{
			name:         "windows separator preview",
			contribution: protocol.PluginSurfaceContribution{ID: "shadow", Title: "Shadow", WebviewPreview: "preview\\..\\escape.html"},
			want:         ErrUnsafePreviewPath,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			menu := NewSurfaceMenu()
			err := menu.MountPlugin(tc.contribution)
			if !errors.Is(err, tc.want) {
				t.Fatalf("MountPlugin error = %v, want %v", err, tc.want)
			}
			if got := menu.Len(); got != 8 {
				t.Fatalf("surface count = %d, want 8 after a rejected mount", got)
			}
			if tc.contribution.ID != "" && tc.contribution.ID != SurfaceIDTerminal {
				if _, ok := menu.Entry(tc.contribution.ID); ok {
					t.Fatalf("rejected surface %q was registered", tc.contribution.ID)
				}
			}
		})
	}
}

func TestSurfaceMenuPluginIDAndShortcutGuards(t *testing.T) {
	menu := NewSurfaceMenu()
	first := protocol.PluginSurfaceContribution{ID: "notes", Title: "Notes", Shortcut: "N"}
	if err := menu.MountPlugin(first); err != nil {
		t.Fatalf("first MountPlugin error = %v", err)
	}
	if err := menu.MountPlugin(protocol.PluginSurfaceContribution{ID: "notes", Title: "Notes again"}); !errors.Is(err, ErrDuplicateSurfaceID) {
		t.Fatalf("duplicate plugin id error = %v, want %v", err, ErrDuplicateSurfaceID)
	}
	if err := menu.MountPlugin(protocol.PluginSurfaceContribution{ID: "labels", Title: "Labels", Shortcut: "n"}); !errors.Is(err, ErrShortcutConflict) {
		t.Fatalf("plugin shortcut conflict error = %v, want %v", err, ErrShortcutConflict)
	}
	if got := menu.Len(); got != 9 {
		t.Fatalf("surface count = %d, want 9", got)
	}
	if _, ok := menu.Entry("labels"); ok {
		t.Fatal("conflicting plugin surface was registered")
	}
}

func TestSafePreviewPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty", input: "", want: ""},
		{name: "blank", input: "   ", want: ""},
		{name: "simple asset", input: "index.html", want: "index.html"},
		{name: "nested asset", input: "preview/index.html", want: "preview/index.html"},
		{name: "leading dot segment", input: "./preview/index.html", want: "preview/index.html"},
		{name: "duplicate separator", input: "preview//index.html", want: "preview/index.html"},
		{name: "windows separator normalised", input: "preview\\index.html", want: "preview/index.html"},
		{name: "parent traversal", input: "../escape.html", wantErr: true},
		{name: "nested traversal", input: "preview/../../escape.html", wantErr: true},
		{name: "trailing traversal", input: "preview/..", wantErr: true},
		{name: "windows traversal", input: "preview\\..\\escape.html", wantErr: true},
		{name: "absolute path", input: "/etc/index.html", wantErr: true},
		{name: "drive prefix", input: "C:/temp/index.html", wantErr: true},
		{name: "scheme prefix", input: "javascript:alert(1)", wantErr: true},
		{name: "control character", input: "preview/index\x00.html", wantErr: true},
		{name: "only dot segments", input: "./", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SafePreviewPath(tc.input)
			if tc.wantErr {
				if !errors.Is(err, ErrUnsafePreviewPath) {
					t.Fatalf("SafePreviewPath(%q) error = %v, want %v", tc.input, err, ErrUnsafePreviewPath)
				}
				return
			}
			if err != nil {
				t.Fatalf("SafePreviewPath(%q) error = %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("SafePreviewPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestBrowserState(t *testing.T) {
	state := NewBrowserState()
	if got := state.URL(); got != defaultBrowserURL {
		t.Fatalf("initial url = %q, want %q", got, defaultBrowserURL)
	}
	if got := state.Viewport(); got != BrowserViewportDesktop {
		t.Fatalf("initial viewport = %q, want %q", got, BrowserViewportDesktop)
	}
	if got := state.Reloads(); got != 0 {
		t.Fatalf("initial reloads = %d, want 0", got)
	}

	for _, tc := range []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "https", input: "https://example.com/app", want: "https://example.com/app"},
		{name: "http localhost", input: "http://127.0.0.1:5173/preview", want: "http://127.0.0.1:5173/preview"},
		{name: "about blank", input: "about:blank", want: defaultBrowserURL},
		{name: "padded", input: "  https://example.com/docs  ", want: "https://example.com/docs"},
		{name: "empty", input: "", wantErr: true},
		{name: "blank", input: "   ", wantErr: true},
		{name: "javascript url", input: "javascript:alert(1)", wantErr: true},
		{name: "data url", input: "data:text/html,<b>x</b>", wantErr: true},
		{name: "file url", input: "file:///etc/passwd", wantErr: true},
		{name: "ftp url", input: "ftp://example.com", wantErr: true},
		{name: "missing host", input: "https://", wantErr: true},
		{name: "missing scheme", input: "example.com", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := state.URL()
			err := state.Navigate(tc.input)
			if tc.wantErr {
				if !errors.Is(err, ErrUnsafeBrowserURL) {
					t.Fatalf("Navigate(%q) error = %v, want %v", tc.input, err, ErrUnsafeBrowserURL)
				}
				if state.URL() != before {
					t.Fatalf("url changed to %q after a rejected navigation", state.URL())
				}
				return
			}
			if err != nil {
				t.Fatalf("Navigate(%q) error = %v", tc.input, err)
			}
			if state.URL() != tc.want {
				t.Fatalf("url = %q, want %q", state.URL(), tc.want)
			}
		})
	}

	if got := state.Reload(); got != 1 {
		t.Fatalf("first Reload() = %d, want 1", got)
	}
	if got := state.Reload(); got != 2 {
		t.Fatalf("second Reload() = %d, want 2", got)
	}
	if got := state.Reloads(); got != 2 {
		t.Fatalf("Reloads() = %d, want 2", got)
	}

	for _, viewport := range BrowserViewportValues() {
		if err := state.SetViewport(viewport); err != nil {
			t.Fatalf("SetViewport(%q) error = %v", viewport, err)
		}
		if state.Viewport() != viewport {
			t.Fatalf("Viewport() = %q, want %q", state.Viewport(), viewport)
		}
	}
	if err := state.SetViewport(BrowserViewport("television")); !errors.Is(err, ErrUnknownBrowserViewport) {
		t.Fatalf("SetViewport(unknown) error = %v, want %v", err, ErrUnknownBrowserViewport)
	}
	if got := state.Viewport(); got != BrowserViewportMobile {
		t.Fatalf("viewport = %q after a rejected switch, want %q", got, BrowserViewportMobile)
	}
}

func TestTerminalState(t *testing.T) {
	t.Run("default geometry", func(t *testing.T) {
		state := NewTerminalState(0, 0)
		if got := state.Cols(); got != DefaultTerminalColumns {
			t.Fatalf("cols = %d, want %d", got, DefaultTerminalColumns)
		}
		if got := state.Rows(); got != DefaultTerminalRows {
			t.Fatalf("rows = %d, want %d", got, DefaultTerminalRows)
		}
		if state.Status() != TerminalStatusRunning {
			t.Fatalf("status = %q, want %q", state.Status(), TerminalStatusRunning)
		}
	})

	t.Run("resize", func(t *testing.T) {
		state := NewTerminalState(80, 24)
		if err := state.Resize(120, 40); err != nil {
			t.Fatalf("Resize error = %v", err)
		}
		if state.Cols() != 120 || state.Rows() != 40 {
			t.Fatalf("geometry = %dx%d, want 120x40", state.Cols(), state.Rows())
		}
		for _, tc := range []struct{ cols, rows int }{{0, 40}, {120, 0}, {-1, -1}} {
			if err := state.Resize(tc.cols, tc.rows); !errors.Is(err, ErrInvalidTerminalSize) {
				t.Fatalf("Resize(%d, %d) error = %v, want %v", tc.cols, tc.rows, err, ErrInvalidTerminalSize)
			}
		}
		if state.Cols() != 120 || state.Rows() != 40 {
			t.Fatalf("geometry = %dx%d after rejected resizes, want 120x40", state.Cols(), state.Rows())
		}
	})

	t.Run("ring buffer drops the oldest bytes", func(t *testing.T) {
		state := NewTerminalState(80, 24)
		if err := state.SetScrollback(8); err != nil {
			t.Fatalf("SetScrollback error = %v", err)
		}
		if n, err := state.Write([]byte("hello")); err != nil || n != 5 {
			t.Fatalf("Write = %d, %v, want 5, nil", n, err)
		}
		if got := string(state.Output()); got != "hello" {
			t.Fatalf("output = %q, want hello", got)
		}
		if n, err := state.Write([]byte("0123456789")); err != nil || n != 10 {
			t.Fatalf("Write = %d, %v, want 10, nil", n, err)
		}
		if got := string(state.Output()); got != "23456789" {
			t.Fatalf("output = %q, want the last 8 bytes", got)
		}
		if got := state.TotalWritten(); got != 15 {
			t.Fatalf("total written = %d, want 15", got)
		}
		output := state.Output()
		output[0] = 'x'
		if got := string(state.Output()); got != "23456789" {
			t.Fatalf("Output returned aliased bytes: %q", got)
		}
		if err := state.SetScrollback(0); !errors.Is(err, ErrInvalidTerminalBuffer) {
			t.Fatalf("SetScrollback(0) error = %v, want %v", err, ErrInvalidTerminalBuffer)
		}
	})

	t.Run("shrink scrollback trims live output", func(t *testing.T) {
		state := NewTerminalState(80, 24)
		if _, err := state.Write([]byte("abcdefghij")); err != nil {
			t.Fatalf("Write error = %v", err)
		}
		if err := state.SetScrollback(4); err != nil {
			t.Fatalf("SetScrollback error = %v", err)
		}
		if got := string(state.Output()); got != "ghij" {
			t.Fatalf("output = %q, want ghij", got)
		}
	})

	t.Run("exit status", func(t *testing.T) {
		state := NewTerminalState(80, 24)
		state.Exit(3)
		if !state.Exited() {
			t.Fatal("Exited() = false after Exit")
		}
		if code, ok := state.ExitCode(); !ok || code != 3 {
			t.Fatalf("ExitCode() = %d, %v, want 3, true", code, ok)
		}
		if got := state.Status(); got != TerminalStatusExited {
			t.Fatalf("status = %q, want %q", got, TerminalStatusExited)
		}
		if _, err := state.Write([]byte("late")); !errors.Is(err, ErrTerminalExited) {
			t.Fatalf("Write after exit error = %v, want %v", err, ErrTerminalExited)
		}
		if err := state.Resize(100, 30); !errors.Is(err, ErrTerminalExited) {
			t.Fatalf("Resize after exit error = %v, want %v", err, ErrTerminalExited)
		}
		state.Exit(9)
		if code, _ := state.ExitCode(); code != 3 {
			t.Fatalf("exit code = %d after a second Exit, want 3", code)
		}
	})

	t.Run("concurrent writers and readers", func(t *testing.T) {
		state := NewTerminalState(80, 24)
		if err := state.SetScrollback(512); err != nil {
			t.Fatalf("SetScrollback error = %v", err)
		}
		const (
			writers = 8
			chunks  = 32
			size    = 64
		)
		var waitGroup sync.WaitGroup
		for i := 0; i < writers; i++ {
			waitGroup.Add(1)
			go func() {
				defer waitGroup.Done()
				payload := make([]byte, size)
				for j := 0; j < chunks; j++ {
					if _, err := state.Write(payload); err != nil {
						t.Errorf("Write error = %v", err)
						return
					}
				}
			}()
		}
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for i := 0; i < chunks; i++ {
				state.Output()
				state.TotalWritten()
				state.Status()
			}
		}()
		waitGroup.Wait()

		if got := state.TotalWritten(); got != writers*chunks*size {
			t.Fatalf("total written = %d, want %d", got, writers*chunks*size)
		}
		if got := len(state.Output()); got > 512 {
			t.Fatalf("buffered bytes = %d, want at most 512", got)
		}
	})
}

func TestPullRequestState(t *testing.T) {
	t.Run("zero value needs a pull request", func(t *testing.T) {
		state := &PullRequestState{}
		if got := state.Status(); got != PullRequestNone {
			t.Fatalf("status = %q, want %q", got, PullRequestNone)
		}
		for name, call := range map[string]func() error{
			"approve":        state.Approve,
			"requestChanges": state.RequestChanges,
			"merge":          state.Merge,
			"close":          state.Close,
		} {
			if err := call(); !errors.Is(err, ErrPullRequestUnavailable) {
				t.Fatalf("%s error = %v, want %v", name, err, ErrPullRequestUnavailable)
			}
		}
	})

	t.Run("load validation", func(t *testing.T) {
		state := &PullRequestState{}
		for _, tc := range []struct {
			name   string
			number int
			title  string
		}{
			{name: "zero number", number: 0, title: "Add deck"},
			{name: "negative number", number: -3, title: "Add deck"},
			{name: "empty title", number: 12, title: ""},
			{name: "blank title", number: 12, title: "   "},
		} {
			if err := state.Load(tc.number, tc.title); !errors.Is(err, ErrInvalidPullRequest) {
				t.Fatalf("%s: Load error = %v, want %v", tc.name, err, ErrInvalidPullRequest)
			}
		}
		if _, err := NewPullRequestState(0, ""); !errors.Is(err, ErrInvalidPullRequest) {
			t.Fatalf("NewPullRequestState error = %v, want %v", err, ErrInvalidPullRequest)
		}
	})

	t.Run("approval, change request, merge", func(t *testing.T) {
		state, err := NewPullRequestState(42, "  Add workspace deck  ")
		if err != nil {
			t.Fatalf("NewPullRequestState error = %v", err)
		}
		if state.Number() != 42 || state.Title() != "Add workspace deck" {
			t.Fatalf("state = (#%d, %q)", state.Number(), state.Title())
		}
		if state.Status() != PullRequestOpen || state.Approvals() != 0 || state.ChangesRequested() {
			t.Fatalf("fresh state = (%q, %d, %v)", state.Status(), state.Approvals(), state.ChangesRequested())
		}

		if err := state.Merge(); !errors.Is(err, ErrPullRequestNotApproved) {
			t.Fatalf("Merge before approval error = %v, want %v", err, ErrPullRequestNotApproved)
		}
		if got := len(state.Actions()); got != 0 {
			t.Fatalf("emitted actions = %d, want 0", got)
		}

		if err := state.Approve(); err != nil {
			t.Fatalf("Approve error = %v", err)
		}
		if state.Status() != PullRequestApproved || state.Approvals() != 1 {
			t.Fatalf("state after approve = (%q, %d)", state.Status(), state.Approvals())
		}

		if err := state.RequestChanges(); err != nil {
			t.Fatalf("RequestChanges error = %v", err)
		}
		if state.Status() != PullRequestOpen || !state.ChangesRequested() {
			t.Fatalf("state after request changes = (%q, %v)", state.Status(), state.ChangesRequested())
		}
		if err := state.Merge(); !errors.Is(err, ErrPullRequestNotApproved) {
			t.Fatalf("Merge with pending changes error = %v, want %v", err, ErrPullRequestNotApproved)
		}

		if err := state.Approve(); err != nil {
			t.Fatalf("second Approve error = %v", err)
		}
		if state.Approvals() != 2 || state.ChangesRequested() {
			t.Fatalf("state after second approve = (%d, %v)", state.Approvals(), state.ChangesRequested())
		}
		if err := state.Merge(); err != nil {
			t.Fatalf("Merge error = %v", err)
		}
		if state.Status() != PullRequestMerged {
			t.Fatalf("status = %q, want %q", state.Status(), PullRequestMerged)
		}

		wantActions := []PullRequestAction{
			{Kind: PullRequestActionApprove, Number: 42, Title: "Add workspace deck"},
			{Kind: PullRequestActionRequestChanges, Number: 42, Title: "Add workspace deck"},
			{Kind: PullRequestActionApprove, Number: 42, Title: "Add workspace deck"},
			{Kind: PullRequestActionMerge, Number: 42, Title: "Add workspace deck"},
		}
		actions := state.Actions()
		if len(actions) != len(wantActions) {
			t.Fatalf("emitted actions = %+v, want %+v", actions, wantActions)
		}
		for i, action := range actions {
			if action != wantActions[i] {
				t.Errorf("action %d = %+v, want %+v", i, action, wantActions[i])
			}
		}
		actions[0].Kind = PullRequestActionClose
		if got := state.Actions()[0].Kind; got != PullRequestActionApprove {
			t.Fatalf("Actions returned aliased storage: %q", got)
		}

		for name, call := range map[string]func() error{
			"approve after merge":        state.Approve,
			"requestChanges after merge": state.RequestChanges,
			"merge after merge":          state.Merge,
			"close after merge":          state.Close,
		} {
			if err := call(); !errors.Is(err, ErrPullRequestClosed) {
				t.Fatalf("%s error = %v, want %v", name, err, ErrPullRequestClosed)
			}
		}
	})

	t.Run("close without merge", func(t *testing.T) {
		state, err := NewPullRequestState(7, "Retire preview")
		if err != nil {
			t.Fatalf("NewPullRequestState error = %v", err)
		}
		if err := state.Close(); err != nil {
			t.Fatalf("Close error = %v", err)
		}
		if state.Status() != PullRequestClosed {
			t.Fatalf("status = %q, want %q", state.Status(), PullRequestClosed)
		}
		if err := state.Approve(); !errors.Is(err, ErrPullRequestClosed) {
			t.Fatalf("Approve after close error = %v, want %v", err, ErrPullRequestClosed)
		}
		actions := state.Actions()
		if len(actions) != 1 || actions[0].Kind != PullRequestActionClose || actions[0].Number != 7 {
			t.Fatalf("emitted actions = %+v, want a single close action", actions)
		}
	})

	t.Run("load resets review state", func(t *testing.T) {
		state, err := NewPullRequestState(1, "First")
		if err != nil {
			t.Fatalf("NewPullRequestState error = %v", err)
		}
		if err := state.Approve(); err != nil {
			t.Fatalf("Approve error = %v", err)
		}
		if err := state.Merge(); err != nil {
			t.Fatalf("Merge error = %v", err)
		}
		if err := state.Load(9, "Second"); err != nil {
			t.Fatalf("Load error = %v", err)
		}
		if state.Status() != PullRequestOpen || state.Approvals() != 0 || state.ChangesRequested() {
			t.Fatalf("state after Load = (%q, %d, %v)", state.Status(), state.Approvals(), state.ChangesRequested())
		}
		if got := len(state.Actions()); got != 0 {
			t.Fatalf("emitted actions after Load = %d, want 0", got)
		}
		if state.Number() != 9 || state.Title() != "Second" {
			t.Fatalf("state after Load = (#%d, %q)", state.Number(), state.Title())
		}
	})
}

func TestDeviceState(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		state := NewDeviceState("", "")
		if state.Platform() != DefaultDevicePlatform {
			t.Fatalf("platform = %q, want %q", state.Platform(), DefaultDevicePlatform)
		}
		if state.Name() != DefaultDeviceName {
			t.Fatalf("name = %q, want %q", state.Name(), DefaultDeviceName)
		}
		if state.Phase() != DevicePhaseOffline {
			t.Fatalf("phase = %q, want %q", state.Phase(), DevicePhaseOffline)
		}
		if state.AppID() != "" {
			t.Fatalf("app id = %q, want empty", state.AppID())
		}
		if got := len(DevicePlatformValues()); got != 2 {
			t.Fatalf("device platforms = %d, want 2", got)
		}
		if !DevicePlatformAndroid.IsValid() || DevicePlatform("web").IsValid() {
			t.Fatal("device platform validation is wrong")
		}
	})

	t.Run("lifecycle", func(t *testing.T) {
		state := NewDeviceState(DevicePlatformAndroid, "Pixel 9")
		if err := state.Launch("com.example.app"); !errors.Is(err, ErrDeviceNotBooted) {
			t.Fatalf("Launch before boot error = %v, want %v", err, ErrDeviceNotBooted)
		}
		if state.Phase() != DevicePhaseOffline {
			t.Fatalf("phase = %q, want %q", state.Phase(), DevicePhaseOffline)
		}

		state.Boot()
		if state.Phase() != DevicePhaseBooted {
			t.Fatalf("phase after Boot = %q, want %q", state.Phase(), DevicePhaseBooted)
		}
		state.Boot()
		if state.Phase() != DevicePhaseBooted {
			t.Fatalf("phase after a second Boot = %q, want %q", state.Phase(), DevicePhaseBooted)
		}

		if err := state.Launch("   "); !errors.Is(err, ErrInvalidDeviceApp) {
			t.Fatalf("Launch with blank app error = %v, want %v", err, ErrInvalidDeviceApp)
		}
		if state.Phase() != DevicePhaseBooted || state.AppID() != "" {
			t.Fatalf("state after rejected launch = (%q, %q)", state.Phase(), state.AppID())
		}

		if err := state.Launch("com.example.app"); err != nil {
			t.Fatalf("Launch error = %v", err)
		}
		if state.Phase() != DevicePhaseRunning || state.AppID() != "com.example.app" {
			t.Fatalf("state after launch = (%q, %q)", state.Phase(), state.AppID())
		}

		state.Shutdown()
		if state.Phase() != DevicePhaseOffline || state.AppID() != "" {
			t.Fatalf("state after shutdown = (%q, %q)", state.Phase(), state.AppID())
		}
		if err := state.Launch("com.example.app"); !errors.Is(err, ErrDeviceNotBooted) {
			t.Fatalf("Launch after shutdown error = %v, want %v", err, ErrDeviceNotBooted)
		}
	})
}
