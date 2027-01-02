package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// startMergeDaemon starts a daemon over a project whose git can make a merge
// commit.
func startMergeDaemon(t *testing.T) *agentDaemon {
	t.Helper()
	d := startGardenDaemon(t, nil)
	gitIn(t, d.root, "config", "user.name", "HoneyComb")
	gitIn(t, d.root, "config", "user.email", "honeycomb@example.com")
	gitIn(t, d.root, "config", "commit.gpgsign", "false")
	return d
}

func listCopies(t *testing.T, d *agentDaemon) client.SessionWorktreeList {
	t.Helper()
	list, err := d.client.SessionWorktrees(testContext(t), d.project.ID)
	if err != nil {
		t.Fatalf("SessionWorktrees() error = %v", err)
	}
	return list
}

func TestACopyIsListedMergedAndDiscarded(t *testing.T) {
	d := startMergeDaemon(t)
	session := createCopy(t, d, "Roses", nil)
	path := filepath.Join(session.Worktree.Path, "roses.txt")
	if err := os.WriteFile(path, []byte("white\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := listCopies(t, d)
	if list.Target != "main" || len(list.Worktrees) != 1 {
		t.Fatalf("list = %+v", list)
	}
	if got := list.Worktrees[0]; got.SessionID != session.ID || got.SessionTitle != "Roses" || !got.Dirty || got.Ahead != 0 || got.Branch != session.Worktree.Branch {
		t.Errorf("entry = %+v", got)
	}
	request := client.SessionWorktreeMergeRequest{ProjectID: d.project.ID, SessionID: session.ID, Target: "main"}
	if _, err := d.client.MergeSessionWorktree(testContext(t), request); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("merge of a changed copy error = %v", err)
	}
	commitIn(t, session.Worktree.Path, "white")
	if got := listCopies(t, d).Worktrees[0]; got.Dirty || got.Ahead != 1 {
		t.Errorf("entry after the commit = %+v", got)
	}
	merged, err := d.client.MergeSessionWorktree(testContext(t), request)
	if err != nil || merged.Commits != 1 || merged.Target != "main" {
		t.Fatalf("merge = %+v, %v", merged, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(d.root, "roses.txt")); string(raw) != "white\n" {
		t.Errorf("roses.txt of the project = %q", raw)
	}

	discard := client.SessionWorktreeDiscardRequest{ProjectID: d.project.ID, SessionID: session.ID}
	asked, err := d.client.DiscardSessionWorktree(testContext(t), discard)
	if err != nil || asked.Confirmation != client.SessionWorktreeConfirmNeeded {
		t.Fatalf("discard without a confirmation = %+v, %v", asked, err)
	}
	if _, err := os.Stat(session.Worktree.Root); err != nil {
		t.Fatalf("asking deleted the copy: %v", err)
	}
	discard.Confirm = true
	gone, err := d.client.DiscardSessionWorktree(testContext(t), discard)
	if err != nil || gone.Worktree == nil || gone.Worktree.Action != client.SessionWorktreeRemoved {
		t.Fatalf("discard = %+v, %v", gone, err)
	}
	if _, err := os.Stat(session.Worktree.Root); !os.IsNotExist(err) {
		t.Errorf("the copy is still there: %v", err)
	}
	if got := gitIn(t, d.root, "branch", "--list"); got != "* main" {
		t.Errorf("branches = %q", got)
	}
	if got := listCopies(t, d); len(got.Worktrees) != 0 {
		t.Errorf("list after the discard = %+v", got)
	}
	// The conversation stays, and never falls back to the project folder.
	if err := d.try(client.MethodPTYStart, map[string]any{"sessionId": session.ID}, nil); err == nil {
		t.Error("a terminal of the session opened without its copy")
	}
}

func TestACopyADeletedSessionLeftIsListedAndDiscarded(t *testing.T) {
	d := startMergeDaemon(t)
	session := createCopy(t, d, "Roses", nil)
	d.call(client.MethodSessionDelete, map[string]string{"sessionId": session.ID, "worktree": client.SessionWorktreeKeep}, nil)
	list := listCopies(t, d)
	if len(list.Worktrees) != 1 || !list.Worktrees[0].Orphaned || list.Worktrees[0].Branch != session.Worktree.Branch {
		t.Fatalf("list = %+v", list)
	}
	if _, err := d.client.DiscardSessionWorktree(testContext(t), client.SessionWorktreeDiscardRequest{ProjectID: d.project.ID, SessionID: session.ID, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, d.root, "branch", "--list"); got != "* main" {
		t.Errorf("branches = %q", got)
	}
}

func TestADiscardNeverTouchesTheProjectFolder(t *testing.T) {
	d := startMergeDaemon(t)
	var plain client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Plain"}, &plain)
	for _, id := range []string{plain.ID, "ghost", "..", "../../garden", d.root} {
		request := client.SessionWorktreeDiscardRequest{ProjectID: d.project.ID, SessionID: id, Confirm: true}
		if got, err := d.client.DiscardSessionWorktree(testContext(t), request); err == nil {
			t.Errorf("discard of %q = %+v, want it refused", id, got)
		}
	}
	if _, err := os.Stat(filepath.Join(d.root, "roses.txt")); err != nil {
		t.Errorf("the project folder was touched: %v", err)
	}
}

func TestTheWorktreeMethodsStayOnTheLocalSocket(t *testing.T) {
	d := startMergeDaemon(t)
	for _, method := range []string{client.MethodSessionWorktreeList, client.MethodSessionWorktreeMerge, client.MethodSessionWorktreeDiscard} {
		if err := d.daemon.remote.RegisterMethod(method, d.daemon.handleSessionWorktreeList); err != nil {
			t.Errorf("%s is served to paired devices: %v", method, err)
		}
		if err := d.daemon.local.RegisterMethod(method, d.daemon.handleSessionWorktreeList); err == nil {
			t.Errorf("%s is not served on the local socket", method)
		}
	}
}
