package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	bee "github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// heldSpawnBroker keeps the first spawn in flight until the test releases it, so
// a test can watch a launcher that still has a run starting.
type heldSpawnBroker struct {
	entered chan struct{}
	release chan struct{}
}

func (b *heldSpawnBroker) Spawn(ctx context.Context, spec bee.RunSpec) (bee.RunHandle, error) {
	close(b.entered)
	<-b.release
	return bee.RunHandle{RunID: spec.RunID, State: bee.StateCompleted}, nil
}

func (b *heldSpawnBroker) Status(context.Context, string) (bee.RunStatus, error) {
	return bee.RunStatus{}, bee.ErrRunNotFound
}

func (b *heldSpawnBroker) Cancel(context.Context, string) error { return nil }

func (b *heldSpawnBroker) ListActive(context.Context) ([]bee.RunStatus, error) { return nil, nil }

func (b *heldSpawnBroker) Metrics() bee.BrokerMetrics { return bee.BrokerMetrics{} }

func (b *heldSpawnBroker) Steer(context.Context, string, string) error { return nil }
func (b *heldSpawnBroker) Close(context.Context) error                 { return nil }

// TestSwarmLauncherWaitJoinsASpawnInFlight pins the contract a closing host
// relies on: while a run of the launcher is still starting, Wait does not report
// the launcher idle, and once the spawn returned it reports nil, so the store is
// never closed under a goroutine of the launcher.
func TestSwarmLauncherWaitJoinsASpawnInFlight(t *testing.T) {
	broker := &heldSpawnBroker{entered: make(chan struct{}), release: make(chan struct{})}
	launcher := NewSwarmLauncher(broker)

	launched := make(chan error, 1)
	go func() {
		_, err := launcher.Launch(context.Background(), SubagentSpec{RunID: "run-1"})
		launched <- err
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the launcher never handed the run to the broker")
	}

	waitCtx, cancelWait := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancelWait()
	if err := launcher.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait() while a run is still starting = %v, want %v", err, context.DeadlineExceeded)
	}

	close(broker.release)
	if err := <-launched; err != nil {
		t.Fatalf("Launch() = %v", err)
	}
	if err := launcher.Wait(context.Background()); err != nil {
		t.Fatalf("Wait() after the run = %v", err)
	}
}
