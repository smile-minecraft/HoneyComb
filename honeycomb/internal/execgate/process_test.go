package execgate

import (
	"context"
	"testing"
	"time"
)

// keepProcessGate puts the process wide gate of the test binary back at the end
// of a test, so a gate built here never leaks into the next one. It is called
// before the gate is built, because every constructor publishes one.
func keepProcessGate(t *testing.T) {
	t.Helper()
	previous := Process()
	t.Cleanup(func() { PublishProcess(previous) })
}

func TestNewPublishesTheProcessGate(t *testing.T) {
	keepProcessGate(t)
	gate := New(3)

	if Process() != gate {
		t.Fatalf("Process() = %p, want the gate New built %p", Process(), gate)
	}
}

func TestPublishProcessReportsTheGateItReplaced(t *testing.T) {
	keepProcessGate(t)
	first := New(2)

	second := &Gate{}
	if replaced := PublishProcess(second); replaced != first {
		t.Fatalf("PublishProcess() replaced %p, want %p", replaced, first)
	}
	if Process() != second {
		t.Fatalf("Process() = %p, want %p", Process(), second)
	}
	if cleared := PublishProcess(nil); cleared != second {
		t.Fatalf("PublishProcess(nil) replaced %p, want %p", cleared, second)
	}
	if Process() != nil {
		t.Fatalf("Process() = %p after a clear, want nil", Process())
	}
}

// TestProcessGateKeepsTheBaselineSlotWhileMemoryIsLow walks what a host short of
// memory does: a preset build of WorkBee takes the baseline slot through the
// process wide gate, and a hivework_verify_run of the same daemon has to queue
// behind it instead of starting a second compile next to it.
func TestProcessGateKeepsTheBaselineSlotWhileMemoryIsLow(t *testing.T) {
	keepProcessGate(t)
	gate := New(4)
	gate.SetMemoryCheck(func() bool { return true })

	releaseBuild, err := Process().Acquire(context.Background(), "preset go test ./...")
	if err != nil {
		t.Fatalf("the baseline slot of a preset build: %v", err)
	}

	verifyDone := make(chan error, 1)
	go func() {
		release, acquireErr := Process().Acquire(context.Background(), "hivework_verify_run work-1")
		if acquireErr != nil {
			verifyDone <- acquireErr
			return
		}
		release()
		verifyDone <- nil
	}()

	waitFor(t, gate, "the verification to queue behind the baseline slot", func(s Snapshot) bool {
		return s.Queued == 1
	})
	select {
	case err := <-verifyDone:
		t.Fatalf("the verification acquired a slot while memory is low and the baseline slot is held: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	releaseBuild()
	select {
	case err := <-verifyDone:
		if err != nil {
			t.Fatalf("the verification after the baseline slot was freed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the verification never acquired the baseline slot once it was free")
	}

	snapshot := gate.Snapshot()
	if snapshot.Peak > baselineSlots {
		t.Fatalf("peak concurrency = %d while memory is low, want at most the %d baseline slot", snapshot.Peak, baselineSlots)
	}
	if snapshot.MemoryThrottled == 0 {
		t.Fatalf("snapshot reports no throttled acquisition while the baseline slot was held: %+v", snapshot)
	}
	if snapshot.InUse != 0 || snapshot.Queued != 0 {
		t.Fatalf("after both jobs finished inUse = %d and queued = %d, want 0 and 0", snapshot.InUse, snapshot.Queued)
	}
}
