package swarm

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestExecGateBoundsConcurrencyAtCapacity(t *testing.T) {
	const (
		capacity = MaxHeavyExec
		workers  = 40
	)
	gate := NewExecGate(capacity)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		inFlight int
		peak     int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			permit, _, err := gate.Acquire(context.Background())
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			mu.Lock()
			inFlight++
			if inFlight > peak {
				peak = inFlight
			}
			mu.Unlock()

			time.Sleep(5 * time.Millisecond)

			mu.Lock()
			inFlight--
			mu.Unlock()
			permit.Release()
		}()
	}
	wg.Wait()

	mu.Lock()
	observedPeak := peak
	mu.Unlock()
	if observedPeak > capacity {
		t.Fatalf("peak concurrent permits = %d, want at most %d", observedPeak, capacity)
	}
	if observedPeak != capacity {
		t.Fatalf("peak concurrent permits = %d, want exactly %d", observedPeak, capacity)
	}

	snapshot := gate.Snapshot()
	if snapshot.InUse != 0 {
		t.Fatalf("permits in use after the run = %d, want 0", snapshot.InUse)
	}
	if snapshot.Queued != 0 {
		t.Fatalf("queued permits after the run = %d, want 0", snapshot.Queued)
	}
	if snapshot.Acquires != workers {
		t.Fatalf("acquires = %d, want %d", snapshot.Acquires, workers)
	}
	if snapshot.Peak != capacity {
		t.Fatalf("snapshot peak = %d, want %d", snapshot.Peak, capacity)
	}
	if snapshot.QueueWaitMs <= 0 {
		t.Fatalf("queue wait = %dms, want a positive wait for %d workers on %d permits", snapshot.QueueWaitMs, workers, capacity)
	}
	if snapshot.MaxQueueWaitMs <= 0 {
		t.Fatalf("max queue wait = %dms, want a positive wait", snapshot.MaxQueueWaitMs)
	}
	if snapshot.Utilization != 0 {
		t.Fatalf("idle utilization = %v, want 0", snapshot.Utilization)
	}
}

func TestExecGateAcquireHonorsContext(t *testing.T) {
	gate := NewExecGate(1)
	held, _, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if utilization := gate.Snapshot().Utilization; utilization != 1 {
		t.Fatalf("utilization = %v, want 1", utilization)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	permit, waited, err := gate.Acquire(ctx)
	if permit != nil {
		t.Fatal("Acquire returned a permit for a canceled context")
	}
	if !errors.Is(err, ErrExecQueue) {
		t.Fatalf("Acquire error = %v, want ErrExecQueue", err)
	}
	if waited < 20*time.Millisecond {
		t.Fatalf("waited = %s, want the blocked duration", waited)
	}
	held.Release()

	snapshot := gate.Snapshot()
	if snapshot.InUse != 0 || snapshot.Queued != 0 {
		t.Fatalf("snapshot = %+v, want no held or queued permit", snapshot)
	}

	permit, _, err = gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	permit.Release()
}

func TestExecGateReleaseIsIdempotent(t *testing.T) {
	gate := NewExecGate(2)
	permit, _, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	permit.Release()
	permit.Release()

	if snapshot := gate.Snapshot(); snapshot.InUse != 0 {
		t.Fatalf("in use = %d, want 0 after a double release", snapshot.InUse)
	}
	other, _, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire after a double release: %v", err)
	}
	other.Release()
}

func TestNewExecGateDefaultsCapacity(t *testing.T) {
	if capacity := NewExecGate(0).Capacity(); capacity != MaxHeavyExec {
		t.Fatalf("capacity = %d, want %d", capacity, MaxHeavyExec)
	}
	if capacity := NewExecGate(-3).Capacity(); capacity != MaxHeavyExec {
		t.Fatalf("capacity = %d, want %d", capacity, MaxHeavyExec)
	}
}
