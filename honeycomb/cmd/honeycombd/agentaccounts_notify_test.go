package main

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestRemovingAnAccountNotifiesAndKeepsTheTranscript pins what happens to a
// conversation that runs in an account being removed: the run stops, the
// transcript stays with a last line saying why, and the notification center
// keeps one entry about it.
func TestRemovingAnAccountNotifiesAndKeepsTheTranscript(t *testing.T) {
	d := startAgentDaemon(t)
	useTestAgentAccounts(t, d.daemon)
	account := d.addAccount("tester", "Work")
	session := d.accountSession("Roses", "", account.ID)
	d.reply(session.ID, "env "+testAccountConfigEnv)

	var removed client.AccountRemoveResult
	d.call(client.MethodAccountRemove, map[string]any{"id": account.ID, "confirm": true}, &removed)
	if !removed.Removed || len(removed.Sessions) != 1 || removed.Sessions[0].ID != session.ID {
		t.Fatalf("account.remove = %+v, want the account gone with its conversation reported", removed)
	}

	var noted bool
	for _, item := range d.notifications() {
		if item.Level == client.NotificationWarning && strings.Contains(item.Title, account.Name) {
			noted = true
			if !strings.Contains(item.Body, "1 conversation") {
				t.Errorf("notification body = %q, want the count of stopped conversations", item.Body)
			}
		}
	}
	if !noted {
		t.Fatalf("notifications = %+v, want one entry about the removed account", d.notifications())
	}

	var kept bool
	for _, message := range d.transcript(session.ID) {
		if strings.Contains(message.Text, "was removed") {
			kept = true
		}
	}
	if !kept {
		t.Error("the transcript no longer says why the conversation stopped")
	}
}
