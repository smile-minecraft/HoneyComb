package studio

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// openSharedCopyWindow opens a window whose "Plan the garden" has a working copy
// that "Plant roses" works in too, while "Plant tulips" has one of its own.
func openSharedCopyWindow(t *testing.T) (w *dispatchWindow, shared string) {
	t.Helper()
	shared = worktreeDir(t, "plan-copy", "shared.txt")
	own := worktreeDir(t, "tulips-copy", "own.txt")
	w = openDispatchWindow(t, func(f *wtFake) {
		f.sessions[0].Worktree = &daemonlink.SessionWorktree{Path: shared, Branch: "honeycomb/plan"}
		f.sessions[2].SharedWorktree = &daemonlink.SessionWorktree{Path: shared, Branch: "honeycomb/plan"}
		f.sessions[3].Worktree = &daemonlink.SessionWorktree{Path: own, Branch: "honeycomb/tulips"}
	})
	return w, shared
}

func (w *dispatchWindow) open(title string) {
	w.t.Helper()
	info, ok := w.row(title)
	if !ok {
		w.t.Fatalf("no row %q", title)
	}
	w.tt.ClickAt(ui.Point{X: w.titleBox(title).X + 4, Y: info.Bounds.Y + info.Bounds.H/2})
	w.tt.Frame()
}

// delete removes a session through its menu.
func (w *dispatchWindow) delete(title string) {
	w.t.Helper()
	if err := w.tt.RightClick(title); err != nil {
		w.t.Fatal(err)
	}
	if err := w.tt.ChooseMenuItem("Delete..."); err != nil {
		w.t.Fatal(err)
	}
	w.tt.Frame()
	press(w.t, w.tt, "Delete")
}

// marks lists the working copy marks of the sidebar from top to bottom.
func (w *dispatchWindow) marks() []string {
	w.tt.Frame()
	var out []string
	title := ""
	for _, text := range w.tt.Texts() {
		if of, ok := strings.CutPrefix(text, "Title of "); ok {
			title = of
		} else if strings.HasSuffix(strings.ToLower(text), "working copy") {
			out = append(out, title+": "+text)
		}
	}
	return out
}

// TestASharedCopyShowsWhereItsSessionWorks opens the session that borrows the
// copy: the files, the branch, the shell and the pull request commands are those
// of the copy, and the sidebar tells it from a copy of its own.
func TestASharedCopyShowsWhereItsSessionWorks(t *testing.T) {
	w, shared := openSharedCopyWindow(t)
	want := []string{"Plan the garden: Working copy", "Plant roses: Shared working copy", "Plant tulips: Working copy"}
	if got := w.marks(); !slices.Equal(got, want) {
		t.Errorf("marks = %q, want %q", got, want)
	}
	env := newPRPanelEnv()
	env.install(w.Model)
	run := w.prRunner
	var mu sync.Mutex
	var dirs []string
	w.prRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		mu.Lock()
		dirs = append(dirs, dir)
		mu.Unlock()
		return run(ctx, dir, name, args...)
	}

	w.open("Plant roses")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.Root() == shared && w.tt.HasText("shared.txt") && w.tt.HasText("honeycomb/plan")
	}, "the files and the branch of the shared copy")
	if w.tt.HasText("README.md") {
		t.Error("the files of the project folder show")
	}
	click(t, w.tt, "Open a surface")
	click(t, w.tt, "Terminal")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return strings.HasSuffix(w.terminalDetail(), " in "+shared)
	}, "a shell in the shared copy")
	if got := w.fake.recorded("pty.start")[0].params["sessionId"]; got != "roses" {
		t.Errorf("the shell belongs to %v, want roses", got)
	}
	click(t, w.tt, "Open a surface")
	click(t, w.tt, "Pull request")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(dirs) > 0
	}, "the pull requests to be read")
	mu.Lock()
	defer mu.Unlock()
	for _, dir := range dirs {
		if dir != shared {
			t.Errorf("a pull request command ran in %q, want %q", dir, shared)
		}
	}
}

func (w *dispatchWindow) terminalDetail() string {
	_, detail := w.Terminal().Status()
	return detail
}

// TestDeletingABorrowerLeavesTheCopyInUse deletes the session that borrows the
// copy after it was the last to show it: nothing asks about the copy, and its
// owner goes on with the file and the shell it had open there.
func TestDeletingABorrowerLeavesTheCopyInUse(t *testing.T) {
	w, shared := openSharedCopyWindow(t)
	w.open("Plan the garden")
	waitUntil(t, w.tt, 5*time.Second, func() bool { return w.tt.HasText("shared.txt") }, "the files of the copy")
	w.openFileInEditor("shared.txt")
	term := w.Terminal()
	term.start()
	waitUntil(t, w.tt, 5*time.Second, func() bool { return strings.HasSuffix(w.terminalDetail(), " in "+shared) }, "the shell of the owner")
	state := w.prState()
	w.open("Plant roses")
	w.delete("Plant roses")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.list() == "Plan the garden, - Plant tulips, Fix the fence"
	}, "the borrower to go")
	calls := w.fake.recorded("session.delete")
	if len(calls) != 1 || calls[0].params["worktree"] != nil && calls[0].params["worktree"] != "" {
		t.Errorf("session.delete = %+v, want one without a word about the copy", calls)
	}
	if w.worktreeDelete.open.Peek() || w.tt.HasText("working copy were deleted") {
		t.Errorf("deleting a borrower spoke of the copy: %q", w.tt.Texts())
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatal(err)
	}
	w.open("Plan the garden")
	if w.Root() != shared || w.shell.Deck().Editor().Path() != "shared.txt" || w.prState() != state {
		t.Errorf("the owner lost what it had open: root %q, file %q", w.Root(), w.shell.Deck().Editor().Path())
	}
	if status, _ := term.Status(); w.Terminal() != term || status != termRunning {
		t.Errorf("the shell of the owner is %s", status)
	}
}

// removeHeldFolder deletes a folder the window may be reading. Windows keeps a
// folder while a program stands in it, as the git of a scan does, so it is tried
// again for a moment like honeycombd does.
func removeHeldFolder(folder string) error {
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err := os.RemoveAll(folder); err == nil || time.Now().After(deadline) {
			return err
		}
	}
}

// TestAFailedDeletionKeepsItsReasonOnScreen has the daemon refuse to delete a
// copy that is in use while the window goes on failing at something else in the
// background: the user reads why the deletion failed, and nothing is lost.
func TestAFailedDeletionKeepsItsReasonOnScreen(t *testing.T) {
	const why = "the working copy is still in use, so nothing was deleted"
	w, shared := openSharedCopyWindow(t)
	w.fake.deleteHook = func(string, string) (daemonlink.SessionDeleteResult, error) {
		return daemonlink.SessionDeleteResult{}, &daemonlink.RPCError{Code: -32009, Message: why}
	}
	w.open("Plant roses")
	w.open("Plan the garden")
	w.delete("Plan the garden")
	waitUntil(t, w.tt, 5*time.Second, func() bool { return w.says(why) }, "the reason")
	for range 2 {
		w.statusOnUI("GenUI snapshot failed: method not found")
		w.tt.Frame()
		time.Sleep(20 * time.Millisecond)
	}
	w.tt.Frame()
	if !w.says("Could not delete the session: ") || !w.says(why) {
		t.Errorf("the reason went away: %q", w.tt.Texts())
	}
	if _, ok := w.row("Plan the garden"); !ok || w.Root() != shared {
		t.Errorf("a deletion that failed changed the window: root %q", w.Root())
	}
	if _, err := os.Stat(filepath.Join(shared, "shared.txt")); err != nil {
		t.Error(err)
	}
}

// TestABorrowerSaysItsCopyWentWithTheOwner deletes the owner together with the
// copy: the session that borrowed it says the folder is gone, and never shows
// the project folder instead.
func TestABorrowerSaysItsCopyWentWithTheOwner(t *testing.T) {
	w, shared := openSharedCopyWindow(t)
	w.fake.deleteHook = func(id, _ string) (daemonlink.SessionDeleteResult, error) {
		if err := removeHeldFolder(shared); err != nil {
			return daemonlink.SessionDeleteResult{}, err
		}
		w.fake.removeSessionLocked(id)
		return daemonlink.SessionDeleteResult{ID: id, Worktree: &daemonlink.SessionWorktreeOutcome{
			Action: daemonlink.SessionWorktreeRemoved, Path: shared, Branch: "honeycomb/plan",
		}}, nil
	}
	w.open("Plant roses")
	click(t, w.tt, "Open a surface")
	click(t, w.tt, "Terminal")
	waitUntil(t, w.tt, 5*time.Second, func() bool { return strings.HasSuffix(w.terminalDetail(), " in "+shared) }, "the shell of the borrower")
	click(t, w.tt, "Editor")
	w.open("Plan the garden")
	w.delete("Plan the garden")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		_, ok := w.row("Plan the garden")
		return !ok && len(w.fake.closedPTYs()) == 1
	}, "the owner to go and the shell in its copy to end")
	w.open("Plant roses")
	click(t, w.tt, "Files")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.says("no longer exists: " + shared + ". Nothing is shown from the project folder in its place.")
	}, "the files to say the copy is gone, in two sentences")
	click(t, w.tt, "Open a surface")
	click(t, w.tt, "Terminal")
	if w.Root() != shared {
		t.Fatalf("Root() = %q, want the folder that is gone, not another one", w.Root())
	}
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return strings.Contains(w.terminalDetail(), "no longer exists")
	}, "the terminal to say the copy is gone")
	if got := len(w.fake.recorded("pty.start")); got != 1 {
		t.Errorf("%d shells were started, want the one before the copy went", got)
	}
	click(t, w.tt, "Open a surface")
	click(t, w.tt, "Pull request")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.tt.HasText("Nothing is read from the project folder in its place.")
	}, "the pull requests to say the copy is gone")
}
