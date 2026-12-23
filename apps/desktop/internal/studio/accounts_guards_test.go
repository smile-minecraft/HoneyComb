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
