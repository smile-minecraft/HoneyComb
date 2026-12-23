package studio

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestRenamingAnAccountToTheDefaultNameIsRefused checks a rename can not give
// an added account the name of the agent's default sign-in, in any case, just
// as naming a new account that way is refused.
func TestRenamingAnAccountToTheDefaultNameIsRefused(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Rename Work")
	model.renameDraft("acc-1").name.Set("default sign-in")
	tt.Frame()
	pressAccount(t, tt, "Save the name of Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText(`The default account of this agent is called "Default sign-in". Pick another name.`)
	}, "the rename to the default name is refused")
	if got := stub.calls().renames; len(got) != 0 {
		t.Fatalf("rename calls = %+v, want none for the default name", got)
	}
	tt.Frame()
	if got := model.accountNameByID("acc-1"); got != "Work" {
		t.Errorf("the account is named %q, want Work unchanged", got)
	}
}

// TestCancellingARenameAlreadySentKeepsTheEdit checks the Cancel button is
// disabled while a rename waits for the daemon, and that cancelling then
// leaves the answer to land instead of dropping the edit.
func TestCancellingARenameAlreadySentKeepsTheEdit(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub.holdRename = func(daemonlink.AccountRename) (<-chan struct{}, bool) {
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Rename Work")
	typeAccount(t, tt, "New name for Work", " Mine")
	pressAccount(t, tt, "Save the name of Work")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the rename never reached the daemon")
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		info, ok := tt.AccessNamed("Cancel renaming Work")
		return ok && info.Disabled
	}, "the cancel button is disabled while the rename waits")
	if !tt.HasText("Renaming the account...") {
		t.Errorf("the row does not say the rename is on its way: %q", tt.Texts())
	}
	click(t, tt, "Cancel renaming Work")
	model.cancelRename("acc-1")
	tt.Frame()
	if draft := model.accounts.rename["acc-1"]; draft == nil || !draft.busy {
		t.Fatalf("the rename in flight was dropped while it waits for the daemon")
	}
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText(`Renamed the account to "Work Mine".`)
	}, "the answer of the rename shows")
	if got := model.accountNameByID("acc-1"); got != "Work Mine" {
		t.Errorf("the account is named %q, want Work Mine", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		tt.Frame()
		return !tt.HasText("Renaming the account...")
	}, "the progress line goes once the rename is answered")
}

// TestKeepingARemovalAlreadyConfirmedSeesItThrough checks the Keep button is
// disabled while a confirmed removal waits for the daemon, and that keeping
// then leaves the removal and its result alone.
func TestKeepingARemovalAlreadyConfirmedSeesItThrough(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub.holdRemove = func(remove daemonlink.AccountRemove) (<-chan struct{}, bool) {
		if !remove.Confirm {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Remove Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		draft := model.accounts.remove["acc-1"]
		return draft != nil && draft.checked
	}, "the conversations of the account show")
	pressAccount(t, tt, "Confirm removing Work")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the removal never reached the daemon")
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		info, ok := tt.AccessNamed("Keep Work")
		return ok && info.Disabled
	}, "the keep button is disabled while the removal waits")
	if !tt.HasText("Removing the account...") {
		t.Errorf("the removal does not say it is on its way: %q", tt.Texts())
	}
	click(t, tt, "Keep Work")
	model.cancelRemoveAccount("acc-1")
	tt.Frame()
	if draft := model.accounts.remove["acc-1"]; draft == nil || !draft.busy {
		t.Fatalf("the removal in flight was dropped while it waits for the daemon")
	}
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText(`Removed the account "Work". Its settings folder stays at /accounts/acc-1.`)
	}, "the result of the removal shows")
	if got := model.accountNameByID("acc-1"); got != "" {
		t.Errorf("the removed account still shows in the list: %q", got)
	}
}

// TestALateSignInAnswerDoesNotReplaceTheAccountChosenLater checks that when
// two sign-ins are asked for and the later one opens first, the earlier
// answer settles its own account without taking the panel over.
func TestALateSignInAnswerDoesNotReplaceTheAccountChosenLater(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	)}
	stub.holdLogin = func(id string) (<-chan struct{}, bool) {
		if id != "acc-1" {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Sign in to Work")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in of Work never reached the daemon")
	}
	pressAccount(t, tt, "Sign in to Home")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.signIn != nil && model.signIn.account == "acc-2"
	}, "the sign-in of Home opens")

	close(release)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if model.signIn == nil || model.signIn.account != "acc-2" {
			t.Fatalf("the late answer of Work replaced the sign-in of Home")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if draft := model.accounts.signIn["acc-1"]; draft == nil || draft.busy {
		t.Fatalf("the late answer of Work did not settle its own draft: %+v", draft)
	}
}

// TestAClosedSignInDoesNotReopenFromALateAnswer checks closing the sign-in
// panel stops a sign-in still on its way from opening it again.
func TestAClosedSignInDoesNotReopenFromALateAnswer(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	)}
	stub.holdLogin = func(id string) (<-chan struct{}, bool) {
		if id != "acc-2" {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Sign in to Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.signIn != nil && model.signIn.account == "acc-1"
	}, "the sign-in of Work opens")
	openAccountsSettings(t, tt)
	pressAccount(t, tt, "Sign in to Home")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in of Home never reached the daemon")
	}
	press(t, tt, "Close settings")
	click(t, tt, "Close the sign-in terminal")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.signIn == nil
	}, "the sign-in of Work closes")

	close(release)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if model.signIn != nil {
			t.Fatalf("a late answer of Home reopened a closed sign-in")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if draft := model.accounts.signIn["acc-2"]; draft == nil || draft.busy {
		t.Fatalf("the late answer of Home did not settle its own draft: %+v", draft)
	}
}

// TestAClosedTerminalDoesNotReopenASignInFromALateAnswer checks closing the
// window's terminal panel stops a sign-in still on its way from reopening.
func TestAClosedTerminalDoesNotReopenASignInFromALateAnswer(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		daemonlink.Account{ID: "acc-2", Agent: "claude", Name: "Home", CreatedAt: fixedNow()},
	)}
	stub.holdLogin = func(id string) (<-chan struct{}, bool) {
		if id != "acc-2" {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Sign in to Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.signIn != nil && model.signIn.account == "acc-1"
	}, "the sign-in of Work opens")
	openAccountsSettings(t, tt)
	pressAccount(t, tt, "Sign in to Home")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in of Home never reached the daemon")
	}
	model.closeTerminal()
	tt.Frame()
	if model.signIn != nil {
		t.Fatal("closing the terminal left the sign-in open")
	}

	close(release)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if model.signIn != nil {
			t.Fatalf("a late answer of Home reopened a closed terminal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if draft := model.accounts.signIn["acc-2"]; draft == nil || draft.busy {
		t.Fatalf("the late answer of Home did not settle its own draft: %+v", draft)
	}
}

// TestClosingTheWindowEndsTheSignIn closes the window while a sign-in runs:
// the daemon must be told, or the sign-in would go on with nobody watching it.
func TestClosingTheWindowEndsTheSignIn(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	model, tt := fake.openWindow(t)
	model.openSignIn(daemonlink.AccountLogin{AccountID: "acc-1", Agent: "claude", AccountName: "Work"})
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := model.signIn.term.Status()
		return status == termRunning
	}, "the sign-in of Work runs")
	model.Close()
	if model.signIn != nil {
		t.Fatal("closing the window left the sign-in open")
	}
	if got := fake.closedPTYs(); len(got) != 1 {
		t.Fatalf("the daemon was asked to close %v, want the sign-in", got)
	}
}

// TestARemovedChosenAccountNeverFallsBackToTheDefault checks a new
// conversation keeps the account that was picked when the account list stops
// holding it: the pick stays and says it was removed, sending is held back
// with what was written kept, and only picking another account sends it.
func TestARemovedChosenAccountNeverFallsBackToTheDefault(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, link, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Default sign-in") }, "the account picker offers the default account")
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Work") }, "the picked account shows")

	stub.dropAccountFromList("acc-1")
	snap, err := link.Load(context.Background())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventAccountChanged}}, snap)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Work (removed)") }, "the pick says the account was removed")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account removed. Pick another account.") }, "the composer says to pick another account")
	if got := model.newAccount(); got != "acc-1" {
		t.Fatalf("newAccount = %q, want the removed pick acc-1 kept, not the default", got)
	}

	click(t, tt, "Account: Work (removed)")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Default sign-in") }, "the picker still offers another account")
	click(t, tt, "Account: Work (removed)")

	sendMessage(t, tt, "Hello")
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if got := len(stub.createdSessions()); got != 0 {
			t.Fatalf("created %d sessions while the picked account is removed, want none", got)
		}
		if got := model.composerDraft.Peek(); got != "Hello" {
			t.Fatalf("composer draft = %q, want the message kept", got)
		}
		time.Sleep(10 * time.Millisecond)
	}

	pickNewAccount(t, tt, "Account: Work (removed)", "Default sign-in")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.newAccount() == "" }, "the default account is picked")
	waitUntil(t, tt, 5*time.Second, func() bool { return !tt.HasText("Account: Work (removed)") }, "the removed pick is gone")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	if got := stub.createdSessions()[0]; got.Account != "" {
		t.Errorf("created = %+v, want the default account after picking it", got)
	}
}

// TestARemovingTheChosenAccountLeavesThePickMarkedRemoved checks removing the
// account the new conversation is set to run in, from the settings panel,
// leaves the pick on it and marks it removed instead of switching the
// conversation to the default account.
func TestARemovingTheChosenAccountLeavesThePickMarkedRemoved(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Default sign-in") }, "the account picker offers the default account")
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.newAccount() == "acc-1" }, "the picked account is set")

	openAccountsSettings(t, tt)
	pressAccount(t, tt, "Remove Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		draft := model.accounts.remove["acc-1"]
		return draft != nil && draft.checked
	}, "the conversations of the account show")
	pressAccount(t, tt, "Confirm removing Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-1") == "" }, "the account is gone from the list")
	press(t, tt, "Close settings")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Work (removed)") }, "the pick says the account was removed")
	if got := model.newAccount(); got != "acc-1" {
		t.Errorf("newAccount = %q, want the removed pick acc-1 kept", got)
	}
}

// TestAChosenAccountIsStillSentWhenTheListCannotTellItIsGone checks a daemon
// that does not serve the account list does not turn the picked account into
// a removed one: the pick is sent as it was, and only a loaded, supported
// list that lacks the account reports it gone.
func TestAChosenAccountIsStillSentWhenTheListCannotTellItIsGone(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(
		daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
	)}
	model, tt, link, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Default sign-in") }, "the account picker offers the default account")
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.newAccount() == "acc-1" }, "the picked account is set")

	snap, err := link.Load(context.Background())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	snap.Missing = append(snap.Missing, "accounts")
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventAccountChanged}}, snap)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accounts.unsupported }, "the window knows the list is not served")
	if got := model.newAccount(); got != "acc-1" {
		t.Fatalf("newAccount = %q, want acc-1 kept", got)
	}
	if tt.HasText("Account: Work (removed)") {
		t.Error("the pick is marked removed although the list cannot say it is gone")
	}
	sendMessage(t, tt, "Hello")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	if got := stub.createdSessions()[0]; got.Account != "acc-1" {
		t.Errorf("created = %+v, want account acc-1", got)
	}

	model.accounts.list.Agents[0].Accounts = nil
	model.accounts.loaded = false
	if model.chosenAccountRemoved("claude") {
		t.Error("an unloaded account list reported the picked account removed")
	}
}

// TestAnOldAccountListDoesNotUndoANewerRead checks that an account list read
// that started earlier and answers later does not put back the older list:
// the accounts of the newer read and the pick made from them stay.
func TestAnOldAccountListDoesNotUndoANewerRead(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(), noEvents: true}
	model, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "New session")

	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	var held atomic.Bool
	stub.mu.Lock()
	stub.holdList = func(int) (<-chan struct{}, bool) {
		if !held.CompareAndSwap(false, true) {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	stub.mu.Unlock()

	sendMessage(t, tt, "Hello")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the account list read of the new session never reached the daemon")
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	createdID := stub.createdSessions()[0].ID

	stub.addAccountToList("claude", "Work")
	model.reloadAccounts()
	waitUntil(t, tt, 5*time.Second, func() bool { return model.accountNameByID("acc-1") == "Work" }, "the account added while the older read waits shows")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Account: Default sign-in") }, "the picker offers the added account")
	pickNewAccount(t, tt, "Account: Default sign-in", "Work")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.newAccount() == "acc-1" }, "the added account is picked")

	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		session, ok := model.selectedSession()
		return ok && session.ID == createdID
	}, "the session of the sent message opens once the older snapshot lands")
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if got := model.accountNameByID("acc-1"); got != "Work" {
			t.Fatalf("the older account list replaced the newer one: acc-1 name = %q", got)
		}
		if tt.HasText("Account: Work (removed)") || tt.HasText("Account removed. Pick another account.") {
			t.Fatal("the older account list marked the picked account removed")
		}
		if got := model.newAccount(); got != "acc-1" {
			t.Fatalf("newAccount = %q, want acc-1 kept after the older list arrived", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestAConfirmedRemovalIsNotCutShortByTheLinkTimeout checks a removal the
// person confirmed is given the time its own context allows even when the
// link's dial timeout is much shorter: it finishes on the daemon's answer
// instead of failing because the link stopped waiting.
func TestAConfirmedRemovalIsNotCutShortByTheLinkTimeout(t *testing.T) {
	stub := &accountStub{
		agents: accountStubAgents(
			daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()},
		),
		dialTimeout: 300 * time.Millisecond,
	}
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub.holdRemove = func(remove daemonlink.AccountRemove) (<-chan struct{}, bool) {
		if !remove.Confirm {
			return nil, false
		}
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	openAccountsSettings(t, tt)

	pressAccount(t, tt, "Remove Work")
	waitUntil(t, tt, 5*time.Second, func() bool {
		draft := model.accounts.remove["acc-1"]
		return draft != nil && draft.checked
	}, "the conversations of the account show")
	pressAccount(t, tt, "Confirm removing Work")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the removal never reached the daemon")
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		close(release)
	}()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText(`Removed the account "Work". Its settings folder stays at /accounts/acc-1.`)
	}, "the confirmed removal finishes although it outlasts the link timeout")
}

// TestClosingATerminalDoesNotWaitForTheDaemonToAnswer checks closing a
// terminal or leaving the window does not wait for a slow answer to
// pty.close, while closing the window still waits a bounded while for the
// daemon to be told, so the process is ended before the window leaves.
func TestClosingATerminalDoesNotWaitForTheDaemonToAnswer(t *testing.T) {
	stub := &accountStub{agents: accountStubAgents(), allowPTY: true, noEvents: true}
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	stub.holdPTYClose = func(id string) (<-chan struct{}, bool) {
		arrived <- struct{}{}
		return release, true
	}
	model, tt, _, _ := openAccountWindow(t, stub)
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := model.Terminal().Status()
		return status == termRunning
	}, "the terminal runs")

	start := time.Now()
	model.Terminal().close()
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("closing the terminal took %v, want it to return without waiting for the daemon", elapsed)
	}
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon was never told to close the terminal")
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		close(release)
	}()
	closeStart := time.Now()
	model.Close()
	if elapsed := time.Since(closeStart); elapsed < 100*time.Millisecond {
		t.Errorf("Model.Close returned after %v, want it to wait for the answer of pty.close before leaving", elapsed)
	}
	if calls, answered := stub.ptyCloseCounts(); calls != 1 || answered != 1 {
		t.Errorf("pty.close calls = %d answered = %d, want 1 and 1", calls, answered)
	}
}
