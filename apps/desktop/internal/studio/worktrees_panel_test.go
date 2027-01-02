package studio

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func runWorktreeGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func worktreePanelWindow(t *testing.T, change func(*daemonlink.SessionWorktreeEntry)) (*wtFake, *Model, *ui.Tester) {
	t.Helper()
	root := worktreeDir(t, "project", "root.txt")
	runWorktreeGit(t, root, "init", "-q", "-b", "main")
	runWorktreeGit(t, root, "add", ".")
	runWorktreeGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "first")
	copyPath := filepath.Join(t.TempDir(), "copy")
	runWorktreeGit(t, root, "worktree", "add", "-q", "-b", "workbee/copy", copyPath)
	if err := os.WriteFile(filepath.Join(copyPath, "made.txt"), []byte("made\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWorktreeGit(t, copyPath, "add", ".")
	runWorktreeGit(t, copyPath, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "second")

	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "workbee/copy"},
	})
	entry := daemonlink.SessionWorktreeEntry{SessionID: "sess-a", SessionTitle: "Copy session", Path: copyPath, Branch: "workbee/copy", Ahead: 1}
	if change != nil {
		change(&entry)
	}
	fake.copies = daemonlink.SessionWorktreeList{Target: "main", Worktrees: []daemonlink.SessionWorktreeEntry{entry}}
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.openWorktreePanel()
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("1 commits to merge") }, "the worktree listed")
	return fake, model, tt
}

func TestWorktreePanelShowsChangesAndMergesAfterAYes(t *testing.T) {
	fake, _, tt := worktreePanelWindow(t, nil)
	click(t, tt, "View changes of Copy session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("made.txt") }, "the committed file listed")
	click(t, tt, "Merge Copy session")
	tt.Frame()
	if len(fake.recorded(daemonlink.MethodSessionWorktreeMerge)) != 0 {
		t.Fatal("the merge ran before the question was answered")
	}
	click(t, tt, "Merge worktree")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Merged 1 commits from workbee/copy into main.") }, "the result told")
	call := fake.recorded(daemonlink.MethodSessionWorktreeMerge)[0]
	if call.params["sessionId"] != "sess-a" || call.params["target"] != "main" {
		t.Fatalf("the merge asked for %v", call.params)
	}
}

func TestWorktreePanelTellsWhyAMergeDidNotHappen(t *testing.T) {
	fake, _, tt := worktreePanelWindow(t, nil)
	fake.mu.Lock()
	fake.mergeErr = "the branches conflict in root.txt"
	fake.mu.Unlock()
	click(t, tt, "Merge Copy session")
	tt.Frame()
	click(t, tt, "Merge worktree")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("the branches conflict in root.txt") }, "the conflict told")
}

func TestWorktreePanelDoesNotMergeUncommittedWork(t *testing.T) {
	fake, _, tt := worktreePanelWindow(t, func(entry *daemonlink.SessionWorktreeEntry) { entry.Dirty = true })
	if !tt.HasText("Commit the changes in this worktree before merging it.") {
		t.Fatalf("the reason is not shown: %q", tt.Texts())
	}
	_ = tt.Click("Merge Copy session")
	tt.Frame()
	if _, asked := tt.Find("Merge worktree"); asked || len(fake.recorded(daemonlink.MethodSessionWorktreeMerge)) != 0 {
		t.Fatal("a worktree with uncommitted changes could be merged")
	}
}

func TestWorktreePanelCleansUpOnlyAfterAYes(t *testing.T) {
	fake, _, tt := worktreePanelWindow(t, func(entry *daemonlink.SessionWorktreeEntry) { entry.Untracked = true })
	click(t, tt, "Clean up Copy session")
	tt.Frame()
	for _, want := range []string{"are deleted for good", "Untracked files", "Commits that are not merged yet"} {
		if !tt.HasText(want) {
			t.Errorf("the question does not say %q: %q", want, tt.Texts())
		}
	}
	click(t, tt, "Cancel")
	tt.Frame()
	if len(fake.recorded(daemonlink.MethodSessionWorktreeDiscard)) != 0 {
		t.Fatal("cancelling removed the worktree")
	}
	click(t, tt, "Clean up Copy session")
	tt.Frame()
	click(t, tt, "Remove worktree")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Removed the worktree at") }, "the result told")
	if call := fake.recorded(daemonlink.MethodSessionWorktreeDiscard)[0]; call.params["confirm"] != true {
		t.Fatalf("the cleanup was sent without the yes: %v", call.params)
	}
}
