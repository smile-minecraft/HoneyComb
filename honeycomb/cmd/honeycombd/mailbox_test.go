package main

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// TestDaemonMountsTheSessionMailboxRegistry pins the production wiring of the
// ACP session mailbox: the daemon mounts the mailbox registry of its
// supervision tree on the session action router, and a message for a session no
// ACP session holds is refused as session_inactive instead of being stored as if
// an agent had taken it.
func TestDaemonMountsTheSessionMailboxRegistry(t *testing.T) {
	env := startTestDaemon(t, nil)
	router := env.daemon.GenUIRouter()
	if router == nil {
		t.Fatal("GenUIRouter() = nil, want the router the daemon serves")
	}
	if router.Mailbox() == nil {
		t.Fatal("the daemon mounted no ACP session mailbox on the session action router")
	}

	delivery, err := router.DeliverAgentMessage(testContext(t), orchestrator.SessionMessage{
		SessionID: "session-without-an-acp-session",
		Text:      "hello",
		Actor:     orchestrator.DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != orchestrator.DeliverySessionInactive {
		t.Fatalf("delivery = %+v, want session_inactive", delivery)
	}
}
