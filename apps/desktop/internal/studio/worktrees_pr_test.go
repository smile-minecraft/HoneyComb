package studio

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestPullRequestFlowKeepsRunningForItsFolderWhileAnotherSessionShows starts
// a pull request in session A, switches to session B while git push is still
// running, and checks the push ran in A copy, finished, and wrote its answer
// into A state only.
func TestPullRequestFlowKeepsRunningForItsFolderWhileAnotherSessionShows(t *testing.T) {
	projectRoot := worktreeDir(t, "project", "root.txt")
	copyPath := prTestRoot(t)
	fake := newWTFake(t, projectRoot)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Root session"})
	model, tt := fake.openWindow(t)
	env := newPRPanelEnv()
	env.install(model)
	origRun, origInput := model.prRunner, model.prInputRunner
	var mu sync.Mutex
	var dirs []string
	reached := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	model.prRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		mu.Lock()
		dirs = append(dirs, dir)
		mu.Unlock()
		if name == "git" && len(args) > 0 && args[0] == "push" {
			once.Do(func() { close(reached) })
			<-gate
		}
		return origRun(ctx, dir, name, args...)
	}
	model.prInputRunner = func(ctx context.Context, dir, name, input string, args ...string) ([]byte, error) {
		mu.Lock()
		dirs = append(dirs, dir)
		mu.Unlock()
		return origInput(ctx, dir, name, input, args...)
	}
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.ChangedFiles()) > 0
	}, "the copy changed files")
	stateA := model.prState()
	stateA.view = prViewCreate
	stateA.title.Set("Add copy change")
	stateA.message.Set("Update copy")
	stateA.branch.Set("feat/copy-change")
	stateA.base.Set("main")
	stateA.body.Set("Body")
	model.createPullRequest(stateA)
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("git push never started")
	}
	selectWorktreeSession(t, model, "sess-b")
	if got := model.Root(); got != projectRoot {
		t.Fatalf("Root() while A pushes = %q, want B folder %q", got, projectRoot)
	}
	close(gate)
	ownerA := stateA.owner
	if ownerA == nil {
		t.Fatal("A pull request state has no folder")
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(ownerA.prs) == 1 && !stateA.busy
	}, "the pull request answer to land in A")
	stateB := model.prState()
	if stateB.owner == nil || len(stateB.owner.prs) != 0 {
		t.Fatalf("B state got pull requests, want 0: %+v", stateB.owner)
	}
	mu.Lock()
	seen := append([]string(nil), dirs...)
	mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("the pull request flow ran no commands")
	}
	for _, dir := range seen {
		if dir != copyPath {
			t.Fatalf("a pull request command ran in %q, want A copy %q", dir, copyPath)
		}
	}
	if got := len(ownerA.prs); got != 1 || ownerA.prs[0].Number != 7 {
		t.Fatalf("A pull requests = %+v, want #7", ownerA.prs)
	}
	selectWorktreeSession(t, model, "sess-a")
	if again := model.prState(); again != stateA {
		t.Fatal("coming back to A did not keep its pull request state")
	}
	if got := ownerA.prs[0].Title; !strings.Contains(got, "Add the panel") {
		t.Fatalf("A pull request title = %q, want the answer that arrived while away", got)
	}
}
