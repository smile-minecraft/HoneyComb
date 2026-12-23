package studio

import (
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
