package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestASharedCopyIsNamedAndNeverOwned follows a session that works in the copy
// of its parent: it says so, deleting it leaves the copy, and it still names the
// folder once the copy went with its owner.
func TestASharedCopyIsNamedAndNeverOwned(t *testing.T) {
	d := startGardenDaemon(t, nil)
	owner := createCopy(t, d, "Roses", map[string]any{"agent": "tester"})
	parent := d.callerOf(owner)
	first := parent.start("say one").TaskID
	second := parent.start("say two").TaskID
	own := parent.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: "say three", OwnCopy: true}).TaskID
	for _, id := range []string{first, second, own} {
		parent.get(id, 20)
	}

	shares := func(id string) {
		t.Helper()
		got, ok := d.listed(id)
		if !ok || got.Worktree != nil || got.SharedWorktree == nil ||
			got.SharedWorktree.Path != owner.Worktree.Path || got.SharedWorktree.Branch != owner.Worktree.Branch {
			t.Fatalf("session = %+v, want it to share the copy at %q", got, owner.Worktree.Path)
		}
	}
	shares(first)
	if got, _ := d.listed(own); got.SharedWorktree != nil || got.Worktree == nil {
		t.Errorf("a session with a copy of its own = %+v", got)
	}
	if got, _ := d.listed(owner.ID); got.SharedWorktree != nil {
		t.Errorf("the owner of the copy = %+v", got)
	}
	var renamed client.Session
	d.call(client.MethodSessionRename, map[string]string{"sessionId": first, "title": "One"}, &renamed)
	if renamed.SharedWorktree == nil || renamed.SharedWorktree.Path != owner.Worktree.Path {
		t.Errorf("session.rename = %+v, want the shared copy in it", renamed)
	}

	// Deleting a borrower asks nothing, even with work in the copy, and an
	// answer that would discard a copy discards none.
	unsaved := filepath.Join(owner.Worktree.Path, "unsaved.txt")
	if err := os.WriteFile(unsaved, []byte("wet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var result client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: first, Worktree: client.SessionWorktreeDiscard}, &result)
	if !result.OK || result.Worktree != nil || result.Confirmation != "" {
		t.Errorf("deleting a borrower = %+v, want no word about a copy", result)
	}
	if _, err := os.Stat(unsaved); err != nil {
		t.Fatalf("the copy went with a session that only borrowed it: %v", err)
	}

	d = reopen(t, d)
	shares(second)
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: owner.ID, Worktree: client.SessionWorktreeDiscard}, &result)
	if !result.OK {
		t.Fatalf("deleting the owner = %+v", result)
	}
	if _, err := os.Stat(owner.Worktree.Path); err == nil {
		t.Fatal("the copy is still there")
	}
	shares(second)
}

// openShellIn starts a shell of a session that stays in its folder until it is
// closed, and waits until it stands there.
func openShellIn(t *testing.T, d *agentDaemon, id, folder string) {
	t.Helper()
	started := filepath.Join(folder, "shell-"+id+".txt")
	command, args := "/bin/sh", []string{"-c", "echo here > '" + started + "'; read line"}
	if goruntime.GOOS == "windows" {
		command, args = "cmd.exe", []string{"/k", "echo here > shell-" + id + ".txt"}
	}
	d.call(client.MethodPTYStart, client.PTYStart{SessionID: id, Command: command, Args: args, Cols: 80, Rows: 24}, nil)
	waitForFile(t, started)
}

// TestDeletingACopyWithAShellOfABorrowerInIt deletes the owner while both
// sessions have a shell open in the copy. Windows would keep a folder a shell
// stands in, so both are ended first.
func TestDeletingACopyWithAShellOfABorrowerInIt(t *testing.T) {
	d := startGardenDaemon(t, nil)
	owner := createCopy(t, d, "Roses", map[string]any{"agent": "tester"})
	parent := d.callerOf(owner)
	borrower := parent.start("say one").TaskID
	parent.get(borrower, 20)
	openShellIn(t, d, owner.ID, owner.Worktree.Path)
	openShellIn(t, d, borrower, owner.Worktree.Path)

	var result client.SessionDeleteResult
	d.call(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: owner.ID, Worktree: client.SessionWorktreeDiscard}, &result)
	if !result.OK || result.Worktree == nil || result.Worktree.Action != client.SessionWorktreeRemoved || result.Worktree.Notice != "" {
		t.Errorf("session.delete = %+v, %+v", result, result.Worktree)
	}
	if _, err := os.Lstat(owner.Worktree.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if _, ok := d.listed(borrower); !ok {
		t.Error("the borrower went with the copy")
	}
}

// TestACopyInUseStaysWithItsSessions has a program HoneyComb knows nothing of
// keep the copy: the user is told, and both sessions and every file stay.
func TestACopyInUseStaysWithItsSessions(t *testing.T) {
	if os.Geteuid() == 0 {
		return // Nothing keeps root from moving a folder.
	}
	d := startGardenDaemon(t, nil)
	owner := createCopy(t, d, "Roses", map[string]any{"agent": "tester"})
	parent := d.callerOf(owner)
	borrower := parent.start("write tulips.txt yellow").TaskID
	parent.get(borrower, 20)
	if goruntime.GOOS == "windows" {
		held := exec.Command("ping", "-n", "60", "127.0.0.1")
		held.Dir = owner.Worktree.Path
		if err := held.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = held.Process.Kill()
			_ = held.Wait()
		}()
	} else {
		if err := os.Chmod(owner.Worktree.Root, 0o500); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(owner.Worktree.Root, 0o700) }()
	}

	err := d.try(client.MethodSessionDelete, client.SessionDeleteRequest{SessionID: owner.ID, Worktree: client.SessionWorktreeDiscard}, nil)
	if err == nil || !strings.Contains(err.Error(), "still in use, so nothing was deleted; close the programs that use it and try again") {
		t.Errorf("session.delete = %v, want it to say what to do", err)
	}
	for _, name := range []string{"roses.txt", "tulips.txt"} {
		if _, err := os.Stat(filepath.Join(owner.Worktree.Path, name)); err != nil {
			t.Errorf("the copy lost %s: %v", name, err)
		}
	}
	for _, id := range []string{owner.ID, borrower} {
		if _, ok := d.listed(id); !ok {
			t.Errorf("session %s is gone", id)
		}
	}
	d.send(borrower, "say still here")
	d.rest(borrower)
	if got := d.daemon.lastReply(borrower); got != "still here" {
		t.Errorf("the borrower answers %q after the failed deletion", got)
	}
}

// TestAPairedDeviceNeverSeesTheFoldersOfASharedCopy is the same promise as for
// a copy a session owns, for the session that borrows it.
func TestAPairedDeviceNeverSeesTheFoldersOfASharedCopy(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := remoteContext(t)
	call := func(method string, params, out any) {
		t.Helper()
		raw, err := h.local.Call(ctx, method, params)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if err := callUnmarshal(raw, out); err != nil {
			t.Fatal(err)
		}
	}
	var project struct {
		ID string `json:"id"`
	}
	call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": gardenRepo(t, nil)}, &project)
	var owner client.Session
	call(client.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "Roses", "agent": "tester", "worktree": true}, &owner)
	opening, err := h.daemon.prepareSession(ctx, client.SessionCreate{ProjectID: project.ID, Title: "Tulips", Agent: "tester", ParentID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	borrower, _, err := h.daemon.addSession(ctx, opening, nil)
	if err != nil {
		t.Fatal(err)
	}
	if borrower.SharedWorktree == nil || borrower.SharedWorktree.Path != owner.Worktree.Path {
		t.Fatalf("borrower = %+v, want the copy of its parent", borrower)
	}
	call(client.MethodSessionRename, map[string]string{"sessionId": borrower.ID, "title": "Water the tulips"}, &borrower)

	pathless := func(what string, payload []byte) {
		t.Helper()
		// JSON escapes the separators of Windows, so the folder is looked for
		// the way it is written there.
		folder, err := json.Marshal(filepath.Base(owner.Worktree.Path) + string(filepath.Separator))
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{`"path"`, `"root"`, strings.Trim(string(folder), `"`), sessionsWorktreeDirName + string(filepath.Separator)} {
			if strings.Contains(string(payload), leak) {
				t.Errorf("%s names a folder of this computer: %s", what, payload)
			}
		}
	}
	_, remote := h.pair("phone")
	sessions, err := remote.Sessions(ctx, "")
	if err != nil || len(sessions) != 2 {
		t.Fatalf("remote session.list = %+v, %v", sessions, err)
	}
	for _, session := range sessions {
		encoded, err := json.Marshal(session)
		if err != nil {
			t.Fatal(err)
		}
		pathless("session.list", encoded)
		if session.ID == borrower.ID && (session.SharedWorktree == nil || session.SharedWorktree.Branch != owner.Worktree.Branch) {
			t.Errorf("a paired device was not told of the shared copy: %+v", session)
		}
	}

	events, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for about := 0; about < 2; {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("the event stream ended before the events of the session arrived")
			}
			pathless("the event "+event.Type, event.Payload)
			if event.Type != eventSessionCreated && event.Type != eventSessionRenamed {
				continue
			}
			var session client.Session
			if err := json.Unmarshal(event.Payload, &session); err != nil {
				t.Fatal(err)
			}
			if session.ID != borrower.ID {
				continue
			}
			about++
			if session.SharedWorktree == nil || session.SharedWorktree.Branch != owner.Worktree.Branch {
				t.Errorf("%s = %s, want the shared copy on %q in it", event.Type, event.Payload, owner.Worktree.Branch)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for the events of the session: %v", ctx.Err())
		}
	}
}
