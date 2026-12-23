package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// TestAPairedDeviceNeverSeesTheFoldersOfASharedCopy is the same promise as for
// a copy a session owns, for the session that borrows it.
func TestAPairedDeviceNeverSeesTheFoldersOfASharedCopy(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)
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
	borrower, err := h.daemon.openSession(ctx, client.SessionCreate{ProjectID: project.ID, Title: "Tulips", Agent: "tester", ParentID: owner.ID})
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
			if (event.Type == eventSessionCreated || event.Type == eventSessionRenamed) && strings.Contains(string(event.Payload), `"sharedWorktree"`) {
				about++
			}
		case <-ctx.Done():
			t.Fatalf("waiting for the events of the session: %v", ctx.Err())
		}
	}
}
