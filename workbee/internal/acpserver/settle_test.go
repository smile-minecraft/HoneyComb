package acpserver

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// cancelIgnoringBroker wraps a broker whose runs ignore the cancel request, so a
// bee that was asked to stop keeps running past the shutdown budget. It
// reproduces the run that does not settle in time.
type cancelIgnoringBroker struct {
	swarm.Broker
}

// Cancel ignores the request: the wrapped run keeps running until the test
// releases it.
func (b cancelIgnoringBroker) Cancel(ctx context.Context, runID string) error { return nil }

// activeRunOf reports the run a session currently reserves.
func activeRunOf(t *testing.T, server *Server, sessionID string) string {
	t.Helper()
	session, ok := server.store.lookup(sessionID)
	if !ok {
		t.Fatalf("the server lost the session %q", sessionID)
	}
	return session.ActiveRun()
}

// TestAnUnsettledRunIsNotAFinishedTurn pins the two failures of a bee that
// outlives the shutdown budget: the prompt must report a cancelled turn instead
// of the zero value of the run status, which reads as end_turn, and the session
// must stay reserved until the bee really ended, because releasing the
// reservation would let a second prompt start a second run next to the first.
func TestAnUnsettledRunIsNotAFinishedTurn(t *testing.T) {
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()

	inner := newTestBroker(t, &stubClient{answer: "late answer", gate: gate})
	server, client := startServer(t, cancelIgnoringBroker{inner}, func(cfg *Config) {
		cfg.ShutdownTimeout = 100 * time.Millisecond
	})
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	promptID := client.promptCall(sessionID, "do the work")
	run := waitForRun(t, inner)

	closeDone := make(chan struct{})
	go func() {
		_ = server.Close()
		close(closeDone)
	}()

	result := resultOf(t, client.response(promptID))
	if result["stopReason"] != StopCancelled {
		t.Fatalf("stopReason = %v, want %q for a run that never settled", result["stopReason"], StopCancelled)
	}
	if result["state"] != string(swarm.StateCanceled) {
		t.Fatalf("state = %v, want %q for a run that never settled", result["state"], swarm.StateCanceled)
	}
	if result["runId"] != run.RunID {
		t.Fatalf("runId = %v, want %q", result["runId"], run.RunID)
	}
	<-closeDone

	if got := activeRunOf(t, server, sessionID); got != run.RunID {
		t.Fatalf("active run after the shutdown budget = %q, want %q kept reserved", got, run.RunID)
	}
	if active, err := inner.ListActive(context.Background()); err != nil {
		t.Fatalf("ListActive: %v", err)
	} else if len(active) != 1 {
		t.Fatalf("active runs = %d, want the single run that is still alive", len(active))
	}

	// The bee ended, so the reservation is dropped and the session is usable
	// again.
	release()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if activeRunOf(t, server, sessionID) == "" {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("active run after the bee ended = %q, want the reservation released", activeRunOf(t, server, sessionID))
}
