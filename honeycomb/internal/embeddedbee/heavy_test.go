package embeddedbee

import (
	"context"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/execgate"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// TestBridgeInstallsTheDaemonHeavyExecGate covers what the daemon expects from
// the bridge it opens at boot: the heavy presets of an embedded WorkBee
// conversation queue behind the one gate the daemon built, which is the gate a
// hivework_verify_run of that same daemon already holds a slot of.
func TestBridgeInstallsTheDaemonHeavyExecGate(t *testing.T) {
	previousGate := execgate.Process()
	t.Cleanup(func() { execgate.PublishProcess(previousGate) })
	before := swarm.ProcessHeavyExecGuard()

	// What the daemon does at boot: build the gate of the machine, with one
	// slot so the queue of this test is observable at once.
	gate := execgate.New(1)
	if execgate.Process() != gate {
		t.Fatalf("execgate.Process() = %p, want the gate the daemon built %p", execgate.Process(), gate)
	}

	dataDir := t.TempDir()
	broker, err := swarm.NewBroker(swarm.Config{
		DataDir:     dataDir,
		MemoryProbe: func() (uint64, error) { return 1 << 40, nil },
	})
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	// What the daemon does next: open the bridge without naming a gate, so the
	// bridge picks up the gate of the process.
	bridge, err := New(Config{Broker: broker, DataDir: dataDir})
	if err != nil {
		t.Fatalf("embeddedbee.New: %v", err)
	}

	installed := swarm.ProcessHeavyExecGuard()
	if installed == nil {
		t.Fatal("the bridge installed no heavy execution guard for the presets of its conversations")
	}

	// The slot a preset takes is the slot a verification of the daemon waits
	// for, because both ask the same gate for it.
	release, err := installed.Acquire(context.Background(), "preset go test ./...")
	if err != nil {
		t.Fatalf("a preset acquiring the installed guard: %v", err)
	}
	verified := make(chan error, 1)
	go func() {
		releaseVerify, acquireErr := gate.Acquire(context.Background(), "hivework_verify_run")
		if acquireErr != nil {
			verified <- acquireErr
			return
		}
		releaseVerify()
		verified <- nil
	}()

	deadline := time.Now().Add(3 * time.Second)
	for gate.Snapshot().Queued == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the verification never queued behind the preset slot: the bridge and hivework_verify_run are not sharing one gate")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-verified:
		t.Fatalf("the verification acquired a slot while the preset held the only one: %v", err)
	default:
	}

	release()
	select {
	case err := <-verified:
		if err != nil {
			t.Fatalf("the verification after the preset released its slot: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the verification never ran after the preset released its slot")
	}

	if snapshot := gate.Snapshot(); snapshot.InUse != 0 || snapshot.Queued != 0 {
		t.Fatalf("after both jobs finished inUse = %d and queued = %d, want 0 and 0", snapshot.InUse, snapshot.Queued)
	}

	// Closing the bridge gives the process its previous guard back, so a host
	// that reopens a bridge never queues behind a closed one.
	if err := bridge.Close(context.Background()); err != nil {
		t.Fatalf("bridge.Close() = %v", err)
	}
	if restored := swarm.ProcessHeavyExecGuard(); restored != before {
		t.Fatalf("the guard after Close() = %v, want the one the process had before %v", restored, before)
	}
}

// TestBridgeWithoutADaemonGateThrottlesNothing keeps the standalone case honest:
// a host that never built a gate of its own leaves every preset of the bridge
// unthrottled instead of inventing a limit.
func TestBridgeWithoutADaemonGateThrottlesNothing(t *testing.T) {
	previousGate := execgate.Process()
	t.Cleanup(func() { execgate.PublishProcess(previousGate) })
	execgate.PublishProcess(nil)
	before := swarm.ProcessHeavyExecGuard()

	dataDir := t.TempDir()
	broker, err := swarm.NewBroker(swarm.Config{
		DataDir:     dataDir,
		MemoryProbe: func() (uint64, error) { return 1 << 40, nil },
	})
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	bridge, err := New(Config{Broker: broker, DataDir: dataDir})
	if err != nil {
		t.Fatalf("embeddedbee.New: %v", err)
	}
	t.Cleanup(func() { _ = bridge.Close(context.Background()) })

	if installed := swarm.ProcessHeavyExecGuard(); installed != before {
		t.Fatalf("a bridge without a daemon gate installed %v, want the guard left as it was %v", installed, before)
	}
}
