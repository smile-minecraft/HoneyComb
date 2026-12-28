package studio

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// deckMenuProject is a folder of files the Files tree of a test window shows.
func deckMenuProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		"guide.md":       "# Guide\n",
		"notes/today.md": "today\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// deckMenuWindow opens a test window whose Files tree shows root, when root is
// a folder: without one the window keeps the file tree it was built with.
func deckMenuWindow(t *testing.T, root string) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := newTestWindow(t)
	if root == "" {
		return model, tt
	}
	model.setRoot(root)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Deck().Files().Rows()) > 0
	}, "the workspace file tree to load")
	model.act(func() error { return model.Shell().Deck().Activate(deck.TabFiles) })
	tt.Frame()
	return model, tt
}

// openRowMenu right-clicks the tree row showing name and returns the labels of
// the menu it opened.
func openRowMenu(t *testing.T, tt *ui.Tester, name string) []string {
	t.Helper()
	if err := tt.RightClick(name); err != nil {
		t.Fatalf("RightClick(%q): %v (texts %q)", name, err, tt.Texts())
	}
	labels := tt.Menu()
	if len(labels) == 0 {
		t.Fatalf("right-clicking %q opened no menu (texts %q)", name, tt.Texts())
	}
	return labels
}

// TestDeckContextMenuCopiesThePath proves the context menu of a file row puts
// the project-relative path on the clipboard and says it did.
func TestDeckContextMenuCopiesThePath(t *testing.T) {
	model, tt := deckMenuWindow(t, deckMenuProject(t))
	tt.SetClipboard("")
	labels := openRowMenu(t, tt, "today.md")
	for _, want := range []string{"Copy path", "Copy full path", revealFileName(runtime.GOOS)} {
		if !hasLabel(labels, want) {
			t.Errorf("the row menu is %q, want %q among it", labels, want)
		}
	}
	if err := tt.ChooseMenuItem("Copy path"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.Clipboard() == "notes/today.md"
	}, "the relative path on the clipboard")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "notes/today.md")
	}, "the status line to say what was copied")
}

// TestDeckContextMenuCopiesTheFullPath proves the context menu of a file row
// puts the path of the file on disk on the clipboard.
func TestDeckContextMenuCopiesTheFullPath(t *testing.T) {
	root := deckMenuProject(t)
	_, tt := deckMenuWindow(t, root)
	tt.SetClipboard("")
	openRowMenu(t, tt, "today.md")
	if err := tt.ChooseMenuItem("Copy full path"); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "notes", "today.md")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.Clipboard() == want
	}, "the full path on the clipboard")
}

// TestDeckContextMenuRevealsInTheFileManager proves the context menu of a file row asks
// the file manager of the system to show the file, through the hook a test can
// see instead of a window on the desk.
func TestDeckContextMenuRevealsInTheFileManager(t *testing.T) {
	root := deckMenuProject(t)
	_, tt := deckMenuWindow(t, root)
	revealed := make(chan string, 4)
	restore := deckRevealPath
	t.Cleanup(func() { deckRevealPath = restore })
	deckRevealPath = func(absPath string) error {
		revealed <- absPath
		return nil
	}

	openRowMenu(t, tt, "today.md")
	if err := tt.ChooseMenuItem(revealFileName(runtime.GOOS)); err != nil {
		t.Fatal(err)
	}
	var got string
	waitUntil(t, tt, 5*time.Second, func() bool {
		select {
		case got = <-revealed:
			return true
		default:
			return false
		}
	}, "the reveal hook to be called")
	if want := filepath.Join(root, "notes", "today.md"); got != want {
		t.Errorf("revealed %q, want %q", got, want)
	}
}

// TestDeckContextMenuSaysWhenRevealFails proves a file manager that refuses
// the path says so in the status line instead of failing quietly.
func TestDeckContextMenuSaysWhenRevealFails(t *testing.T) {
	model, tt := deckMenuWindow(t, deckMenuProject(t))
	restore := deckRevealPath
	t.Cleanup(func() { deckRevealPath = restore })
	deckRevealPath = func(string) error { return errors.New("no file manager here") }

	openRowMenu(t, tt, "today.md")
	if err := tt.ChooseMenuItem(revealFileName(runtime.GOOS)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "no file manager here")
	}, "the status line to say the file manager refused")
}

// TestDeckContextMenuWithoutAProjectFolder proves a row of the demo file tree
// offers the path it shows, and offers nothing that needs a folder on disk.
func TestDeckContextMenuWithoutAProjectFolder(t *testing.T) {
	model, tt := deckMenuWindow(t, "")
	restore := deckRevealPath
	t.Cleanup(func() { deckRevealPath = restore })
	deckRevealPath = func(absPath string) error {
		t.Errorf("revealed %q while the window has no project folder", absPath)
		return nil
	}
	if got := model.deckAbsPath("apps/desktop/internal/studio/view.go"); got != "" {
		t.Errorf("deckAbsPath = %q, want none without a project folder", got)
	}
	openRowMenu(t, tt, "view.go")
	if err := tt.ChooseMenuItem("Copy full path"); err == nil {
		t.Error("a row of the demo tree offers a full path to copy")
	}
	if err := tt.ChooseMenuItem(revealFileName(runtime.GOOS)); err == nil {
		t.Error("a row of the demo tree offers to open the file manager")
	}
}

// TestDeckContextMenuRevealCommandNamesTheFileManager proves the command the reveal
// action asks of each system, and the item that names it.
func TestDeckContextMenuRevealCommandNamesTheFileManager(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "today.md")
	if err := os.WriteFile(file, []byte("today\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		goos    string
		path    string
		program string
		args    []string
		label   string
	}{
		{"darwin", "/Users/ada/notes/today.md", "open", []string{"-R", "/Users/ada/notes/today.md"}, "Reveal in Finder"},
		{"windows", `C:\work\notes\today.md`, "explorer", []string{`/select,C:\work\notes\today.md`}, "Show in Explorer"},
		{"linux", file, "xdg-open", []string{dir}, "Show in Folder"},
		{"linux", dir, "xdg-open", []string{dir}, "Show in Folder"},
	}
	for _, c := range cases {
		program, args, err := revealCommand(c.goos, c.path)
		if err != nil {
			t.Fatalf("revealCommand(%q, %q): %v", c.goos, c.path, err)
		}
		if program != c.program || strings.Join(args, " ") != strings.Join(c.args, " ") {
			t.Errorf("revealCommand(%q, %q) = %q %q, want %q %q", c.goos, c.path, program, args, c.program, c.args)
		}
		if got := revealFileName(c.goos); got != c.label {
			t.Errorf("revealFileName(%q) = %q, want %q", c.goos, got, c.label)
		}
	}
	if _, _, err := revealCommand("darwin", "   "); err == nil {
		t.Error("revealCommand accepts an empty path")
	}
}

// hasLabel reports whether labels holds want.
func hasLabel(labels []string, want string) bool {
	for _, label := range labels {
		if label == want {
			return true
		}
	}
	return false
}
