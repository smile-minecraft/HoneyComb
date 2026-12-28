package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// fileLinkProject is a project whose files a document may name, in a folder
// outside every scanned test fixture.
func fileLinkProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"README.md":     "# Project\n\nRead [the guide](docs/guide.md).\n",
		"docs/guide.md": "# Guide\n\nSteps.\n",
		"apps/desktop/internal/studio/worktree_flow.go": "package studio\n",
		"apps/desktop/internal/studio/markdown.go":      "package studio\n",
	}
	for rel, text := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// markdownTester mounts the window over one Markdown document, the way a
// conversation draws the words of a message.
func markdownTester(t *testing.T, model *Model, source string) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() { model.markdownColumn(source, 8) }, 560, 300)
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

// clickText clicks the middle of the element a text names, whether or not that
// element takes a click at all.
func clickText(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	box, ok := tt.Find(name)
	if !ok || box.W == 0 || box.H == 0 {
		t.Fatalf("nothing on the screen is named %q (texts %q)", name, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
}

// fileURL is the file address of one project file, with the line it may point
// at.
func fileURL(root, rel, lines string) string {
	full := filepath.ToSlash(filepath.Join(root, filepath.FromSlash(rel)))
	if !strings.HasPrefix(full, "/") {
		full = "/" + full
	}
	return "file://" + full + lines
}

// TestFileLinkOpensProjectFileInDeck covers the Markdown links that name a file
// of the project: a relative path, a file address with a line, and the deck
// that unfolds to show the file even when it was collapsed.
func TestFileLinkOpensProjectFileInDeck(t *testing.T) {
	model, _ := newTestWindow(t)
	root := fileLinkProject(t)
	model.setRoot(root)
	model.act(func() error { model.shell.Deck().SetCollapsed(true); return nil })

	source := strings.Join([]string{
		"Open [the guide](docs/guide.md) or [the flow](" + fileURL(root, "apps/desktop/internal/studio/worktree_flow.go", "#L12-L20") + ").",
		"Open [the site](https://example.com/docs) in a browser.",
		"Open [the missing file](docs/missing.md) or [the outside file](../outside.md).",
	}, "\n\n")
	tt := markdownTester(t, model, source)

	click(t, tt, "the guide")
	if got := model.shell.Deck().Active(); got != deck.TabEditor {
		t.Fatalf("active deck tab after clicking a project link = %q, want the editor", got)
	}
	if got := model.shell.Deck().Editor().Path(); got != "docs/guide.md" {
		t.Errorf("editor path after clicking a project link = %q, want docs/guide.md", got)
	}
	if model.shell.Deck().Collapsed() {
		t.Error("the deck stayed collapsed after clicking a project link")
	}
	if got := model.shell.Deck().Editor().Mode(); got != deck.EditorModeCode {
		t.Errorf("editor mode = %q, want the code view", got)
	}

	click(t, tt, "the flow")
	if got := model.shell.Deck().Editor().Path(); got != "apps/desktop/internal/studio/worktree_flow.go" {
		t.Errorf("editor path after clicking a file address = %q, want the flow file", got)
	}
	if got := model.ws.files.text("apps/desktop/internal/studio/worktree_flow.go"); !strings.Contains(got, "package studio") {
		t.Errorf("the editor holds %q, want the text of the file", got)
	}

	// A file that is not there and a path that leaves the project open nothing,
	// and the web link of the document keeps standing as a link.
	for _, name := range []string{"the missing file", "the outside file", "the site"} {
		if !tt.HasText(name) {
			t.Errorf("the document lost %q (texts %q)", name, tt.Texts())
		}
	}
	if err := tt.Click("the missing file"); err != nil {
		t.Fatalf("Click(the missing file): %v", err)
	}
	if got := model.shell.Deck().Editor().Path(); got != "apps/desktop/internal/studio/worktree_flow.go" {
		t.Errorf("a link to a file the project does not hold opened %q", got)
	}
}

// TestMarkdownInlineCodeOpensProjectFileInDeck covers the inline code of a document that names
// a file of the project: the whole path, a path with a line, the only file of
// the project that goes by a name, and code that names no file at all.
func TestMarkdownInlineCodeOpensProjectFileInDeck(t *testing.T) {
	model, _ := newTestWindow(t)
	root := fileLinkProject(t)
	model.setRoot(root)

	source := "Read `apps/desktop/internal/studio/markdown.go:50`, `docs/guide.md`, `worktree_flow.go` and `fmt.Println`."
	tt := markdownTester(t, model, source)

	click(t, tt, "apps/desktop/internal/studio/markdown.go:50")
	if got := model.shell.Deck().Editor().Path(); got != "apps/desktop/internal/studio/markdown.go" {
		t.Errorf("editor path after clicking a code path with a line = %q, want markdown.go", got)
	}
	click(t, tt, "docs/guide.md")
	if got := model.shell.Deck().Editor().Path(); got != "docs/guide.md" {
		t.Errorf("editor path after clicking a code path = %q, want docs/guide.md", got)
	}
	click(t, tt, "worktree_flow.go")
	if got := model.shell.Deck().Editor().Path(); got != "apps/desktop/internal/studio/worktree_flow.go" {
		t.Errorf("editor path after clicking the only file of that name = %q, want the flow file", got)
	}

	// Code that names no file of the project stays text: clicking it opens
	// nothing.
	before := model.shell.Deck().Editor().Path()
	clickText(t, tt, "fmt.Println")
	if got := model.shell.Deck().Editor().Path(); got != before {
		t.Errorf("clicking code that names no file opened %q, want %q", got, before)
	}
	if got := model.shell.Deck().Active(); got != deck.TabEditor {
		t.Errorf("clicking code that names no file moved the deck to %q", got)
	}
}

// TestMarkdownInlineCodeNameOfTwoFilesOpensNothing covers the name two files of
// the project go by: no one file is meant, so the code stays text.
func TestMarkdownInlineCodeNameOfTwoFilesOpensNothing(t *testing.T) {
	model, _ := newTestWindow(t)
	root := fileLinkProject(t)
	twin := filepath.Join(root, "apps", "desktop", "internal", "app", "markdown.go")
	if err := os.MkdirAll(filepath.Dir(twin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(twin, []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model.setRoot(root)

	tt := markdownTester(t, model, "Compare `markdown.go` with the guide.")
	before := model.shell.Deck().Editor().Path()
	clickText(t, tt, "markdown.go")
	if got := model.shell.Deck().Editor().Path(); got != before {
		t.Errorf("clicking a name two files go by opened %q, want %q", got, before)
	}
}

// TestMarkdownPreviewOpensProjectFileInDeck covers the same links inside the
// preview document of the Browser surface, the column that is selectable text.
func TestMarkdownPreviewOpensProjectFileInDeck(t *testing.T) {
	model, tt, _ := openBrowserPanel(t)
	root := fileLinkProject(t)
	model.setRoot(root)
	model.browserSubmit("README.md")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.ws.preview.Markdown != "" }, "the preview document to load")
	tt.Frame()
	if !tt.HasText("the guide") {
		t.Fatalf("the preview does not show the link of the document (texts %q)", tt.Texts())
	}
	click(t, tt, "the guide")
	if got := model.shell.Deck().Editor().Path(); got != "docs/guide.md" {
		t.Errorf("editor path after clicking a preview link = %q, want docs/guide.md", got)
	}
	if got := model.shell.Deck().Active(); got != deck.TabEditor {
		t.Errorf("active deck tab = %q, want the editor", got)
	}
}
