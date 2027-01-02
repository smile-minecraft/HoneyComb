package studio

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func editorWindow(t *testing.T) (*Model, *ui.Tester, string) {
	t.Helper()
	root := deckMenuProject(t)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "first"}} {
		runWorktreeGit(t, root, args...)
	}
	model, tt := deckMenuWindow(t, root)
	model.openProjectFileInDeck("guide.md")
	tt.Frame()
	tt.Frame()
	if model.files.edit("guide.md") == nil {
		t.Fatalf("the file did not open for editing: %q", tt.Texts())
	}
	return model, tt, root
}

func typeInEditor(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Focus("Code editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type(text)
	tt.Frame()
}

func readGuide(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheEditorSavesWithTheKeyAndReadsGitAgain(t *testing.T) {
	model, tt, root := editorWindow(t)
	typeInEditor(t, tt, "New ")
	if !tt.HasText("Unsaved changes") || !model.files.unsaved("guide.md") {
		t.Fatalf("typing shows no unsaved state: %q", tt.Texts())
	}
	if got := readGuide(t, root); got != "# Guide\n" {
		t.Fatalf("typing wrote to disk: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	if got := readGuide(t, root); got != "New # Guide\n" {
		t.Fatalf("the file holds %q after the save", got)
	}
	if !tt.HasText("All changes saved") {
		t.Errorf("the editor still shows unsaved changes: %q", tt.Texts())
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		for _, entry := range model.ws.changed {
			if entry.Path == "guide.md" {
				return true
			}
		}
		return false
	}, "the saved file among the changed files")
	// The save leaves the person where they were typing.
	tt.Type("er")
	tt.Frame()
	if got := model.files.edit("guide.md").state.Buffer.String(); got != "New er# Guide\n" {
		t.Errorf("typing after the save gave %q", got)
	}
}

func TestUnsavedTextOutlivesAnotherFile(t *testing.T) {
	model, tt, root := editorWindow(t)
	typeInEditor(t, tt, "Kept ")
	model.openProjectFileInDeck("notes/today.md")
	tt.Frame()
	model.openProjectFileInDeck("guide.md")
	tt.Frame()
	if !model.files.unsaved("guide.md") {
		t.Fatal("the unsaved text was lost by opening another file")
	}
	click(t, tt, "Save file")
	if got := readGuide(t, root); got != "Kept # Guide\n" {
		t.Fatalf("the file holds %q after the save", got)
	}
}

func TestASaveDoesNotOverwriteAChangeOnDisk(t *testing.T) {
	model, tt, root := editorWindow(t)
	typeInEditor(t, tt, "Mine ")
	if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "Save file")
	tt.Frame()
	if got := readGuide(t, root); got != "theirs\n" {
		t.Fatalf("the save wrote over a change on disk: %q", got)
	}
	if !tt.HasText("changed on disk") || !model.files.unsaved("guide.md") {
		t.Fatalf("the conflict is not told: %q", tt.Texts())
	}
	click(t, tt, "Overwrite the file on disk")
	if got := readGuide(t, root); got != "Mine # Guide\n" {
		t.Fatalf("overwriting left %q", got)
	}

	typeInEditor(t, tt, "x")
	if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte("again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "Save file")
	tt.Frame()
	click(t, tt, "Reload from disk")
	tt.Frame()
	if got := model.files.edit("guide.md").state.Buffer.String(); got != "again\n" || model.files.unsaved("guide.md") {
		t.Fatalf("reloading shows %q", got)
	}
}

func TestTheDemoEditorStaysReadOnly(t *testing.T) {
	newTestWindow(t)
	files := &deckBuffers{contents: map[string]string{"a.go": "package a\n"}}
	if files.editable("a.go") {
		t.Fatal("a file without a folder on disk can be edited")
	}
	if state := files.editState("a.go", nil); !state.ReadOnly {
		t.Fatal("the demo editor takes typing")
	}
}

func TestOpenExternallyHandsTheFileOver(t *testing.T) {
	model, tt, root := editorWindow(t)
	old := deckOpenExternally
	t.Cleanup(func() { deckOpenExternally = old })
	opened := make(chan string, 1)
	deckOpenExternally = func(gotRoot, path string) error {
		if gotRoot != root {
			return errors.New("wrong root " + gotRoot)
		}
		opened <- path
		return errors.New("no program for it")
	}
	click(t, tt, "Open externally")
	waitUntil(t, tt, 5*time.Second, func() bool { return strings.Contains(model.status.Peek(), "no program for it") }, "the failure told")
	if got := <-opened; got != "guide.md" {
		t.Fatalf("opened %q", got)
	}
}
