package execgate

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitFor polls the gate snapshot until the predicate holds or the deadline
// expires. It keeps the concurrency tests from depending on a fixed sleep.
func waitFor(t *testing.T, gate *Gate, what string, predicate func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		snapshot := gate.Snapshot()
		if predicate(snapshot) {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %s: snapshot %+v never reached it", what, snapshot)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGateBoundsConcurrencyAtCapacity(t *testing.T) {
	const (
		capacity = 2
		callers  = 8
		holdFor  = 15 * time.Millisecond
	)
	gate := New(capacity)
	ctx := context.Background()

	var inFlight atomic.Int64
	var observedPeak atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, callers)

	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			release, err := gate.Acquire(ctx, fmt.Sprintf("job-%d", index))
			if err != nil {
				errs <- err
				return
			}
			current := inFlight.Add(1)
			for {
				peak := observedPeak.Load()
				if current <= peak || observedPeak.CompareAndSwap(peak, current) {
					break
				}
			}
			time.Sleep(holdFor)
			inFlight.Add(-1)
			release()
		}(i)
	}
	close(start)

	// At least one caller has to wait behind the two slots while the batch runs.
	waitFor(t, gate, "a queued caller", func(s Snapshot) bool { return s.Queued > 0 })
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Acquire() = %v", err)
	}

	if peak := observedPeak.Load(); peak > capacity {
		t.Fatalf("observed concurrency %d exceeds capacity %d", peak, capacity)
	}
	snapshot := gate.Snapshot()
	if snapshot.Peak > capacity {
		t.Fatalf("snapshot peak %d exceeds capacity %d", snapshot.Peak, capacity)
	}
	if snapshot.Acquires != callers {
		t.Fatalf("snapshot acquires = %d, want %d", snapshot.Acquires, callers)
	}
	if snapshot.Capacity != capacity {
		t.Fatalf("snapshot capacity = %d, want %d", snapshot.Capacity, capacity)
	}
	if snapshot.InUse != 0 {
		t.Fatalf("snapshot inUse = %d after every release, want 0", snapshot.InUse)
	}
	if snapshot.Queued != 0 {
		t.Fatalf("snapshot queued = %d after every release, want 0", snapshot.Queued)
	}
}

func TestGateSetLimitRaisesAdmission(t *testing.T) {
	gate := New(1)
	ctx := context.Background()

	held, err := gate.Acquire(ctx, "first")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}

	secondDone := make(chan func(), 1)
	go func() {
		release, acquireErr := gate.Acquire(ctx, "second")
		if acquireErr != nil {
			return
		}
		secondDone <- release
	}()

	waitFor(t, gate, "the second caller to queue", func(s Snapshot) bool { return s.Queued == 1 })
	if snapshot := gate.Snapshot(); snapshot.InUse != 1 {
		t.Fatalf("snapshot inUse = %d while the only slot is held, want 1", snapshot.InUse)
	}

	gate.SetLimit(2)
	if limit := gate.Limit(); limit != 2 {
		t.Fatalf("Limit() = %d after SetLimit(2), want 2", limit)
	}
	select {
	case release := <-secondDone:
		release()
	case <-time.After(3 * time.Second):
		t.Fatal("SetLimit(2) did not admit the queued caller")
	}
	held()

	snapshot := gate.Snapshot()
	if snapshot.Peak != 2 {
		t.Fatalf("snapshot peak = %d after the limit was raised, want 2", snapshot.Peak)
	}
	if snapshot.Acquires != 2 {
		t.Fatalf("snapshot acquires = %d, want 2", snapshot.Acquires)
	}
}

func TestGateSetLimitLowersAdmission(t *testing.T) {
	gate := New(4)
	ctx := context.Background()

	gate.SetLimit(1)
	if limit := gate.Limit(); limit != 1 {
		t.Fatalf("Limit() = %d after SetLimit(1), want 1", limit)
	}
	held, err := gate.Acquire(ctx, "first")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}
	admitted := make(chan struct{})
	go func() {
		release, acquireErr := gate.Acquire(ctx, "second")
		if acquireErr != nil {
			return
		}
		close(admitted)
		release()
	}()

	waitFor(t, gate, "the second caller to queue", func(s Snapshot) bool { return s.Queued == 1 })
	select {
	case <-admitted:
		t.Fatal("a lowered limit admitted a second caller while the only slot was held")
	case <-time.After(30 * time.Millisecond):
	}
	held()
	select {
	case <-admitted:
	case <-time.After(3 * time.Second):
		t.Fatal("the queued caller was never admitted after the slot was released")
	}
}

func TestGateAcquireHonorsContext(t *testing.T) {
	gate := New(1)
	ctx := context.Background()

	held, err := gate.Acquire(ctx, "first")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	release, err := gate.Acquire(waitCtx, "second")
	if release != nil {
		release()
		t.Fatal("a canceled Acquire handed out a slot")
	}
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("Acquire() error = %v, want ErrCanceled", err)
	}
	if snapshot := gate.Snapshot(); snapshot.Queued != 0 {
		t.Fatalf("snapshot queued = %d after a canceled Acquire, want 0", snapshot.Queued)
	}
	if snapshot := gate.Snapshot(); snapshot.InUse != 1 {
		t.Fatalf("snapshot inUse = %d after a canceled Acquire, want 1", snapshot.InUse)
	}

	held()
	next, err := gate.Acquire(ctx, "third")
	if err != nil {
		t.Fatalf("Acquire() after the cancellation = %v", err)
	}
	next()
	if snapshot := gate.Snapshot(); snapshot.Acquires != 2 || snapshot.InUse != 0 {
		t.Fatalf("snapshot %+v after two admissions, want 2 acquires and 0 in use", snapshot)
	}
}

func TestGateAcquireRejectsDoneContext(t *testing.T) {
	gate := New(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	release, err := gate.Acquire(ctx, "canceled")
	if release != nil {
		release()
		t.Fatal("a done context handed out a slot")
	}
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("Acquire() error = %v, want ErrCanceled", err)
	}
	if snapshot := gate.Snapshot(); snapshot.Acquires != 0 {
		t.Fatalf("snapshot acquires = %d, want 0", snapshot.Acquires)
	}
}

func TestGateReleaseIsIdempotent(t *testing.T) {
	gate := New(1)
	release, err := gate.Acquire(context.Background(), "job")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}
	release()
	release()
	release()

	snapshot := gate.Snapshot()
	if snapshot.InUse != 0 {
		t.Fatalf("snapshot inUse = %d after a triple release, want 0", snapshot.InUse)
	}
	if snapshot.Acquires != 1 {
		t.Fatalf("snapshot acquires = %d after a triple release, want 1", snapshot.Acquires)
	}
	next, err := gate.Acquire(context.Background(), "next")
	if err != nil {
		t.Fatalf("Acquire() after a triple release = %v", err)
	}
	next()
}

func TestGateAdmitsInArrivalOrder(t *testing.T) {
	gate := New(1)
	ctx := context.Background()
	order := make(chan string, 2)

	held, err := gate.Acquire(ctx, "main")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}

	var wg sync.WaitGroup
	enqueue := func(label string, queued int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, acquireErr := gate.Acquire(ctx, label)
			if acquireErr != nil {
				return
			}
			order <- label
			release()
		}()
		waitFor(t, gate, fmt.Sprintf("%d queued callers", queued), func(s Snapshot) bool {
			return s.Queued == queued
		})
	}

	enqueue("first-waiter", 1)
	enqueue("second-waiter", 2)
	held()
	wg.Wait()
	close(order)

	got := make([]string, 0, 2)
	for label := range order {
		got = append(got, label)
	}
	if len(got) != 2 || got[0] != "first-waiter" || got[1] != "second-waiter" {
		t.Fatalf("admission order = %v, want [first-waiter second-waiter]", got)
	}
}

func TestGateMemoryGuardKeepsBaselineSlot(t *testing.T) {
	const callers = 6
	gate := New(4)
	gate.SetMemoryCheck(func() bool { return true })
	ctx := context.Background()

	var inFlight atomic.Int64
	var observedPeak atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			release, err := gate.Acquire(ctx, fmt.Sprintf("heavy-%d", index))
			if err != nil {
				return
			}
			current := inFlight.Add(1)
			for {
				peak := observedPeak.Load()
				if current <= peak || observedPeak.CompareAndSwap(peak, current) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			inFlight.Add(-1)
			release()
		}(i)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the memory guard deadlocked: the baseline slot was never handed out")
	}

	if peak := observedPeak.Load(); peak != baselineSlots {
		t.Fatalf("observed concurrency under memory pressure = %d, want %d", peak, baselineSlots)
	}
	snapshot := gate.Snapshot()
	if snapshot.Peak != baselineSlots {
		t.Fatalf("snapshot peak = %d, want %d", snapshot.Peak, baselineSlots)
	}
	if snapshot.Acquires != callers {
		t.Fatalf("snapshot acquires = %d, want %d", snapshot.Acquires, callers)
	}
	if !snapshot.MemoryLow {
		t.Fatal("snapshot reports no memory pressure while the probe reads low")
	}
	if snapshot.MemoryThrottled == 0 {
		t.Fatal("snapshot reports no throttled acquisition while the probe reads low")
	}
}

func TestGateMemoryGuardReleasesWhenPressureClears(t *testing.T) {
	gate := New(4)
	low := atomic.Bool{}
	low.Store(true)
	gate.SetMemoryCheck(func() bool { return low.Load() })
	ctx := context.Background()

	var inFlight atomic.Int64
	var observedPeak atomic.Int64
	releaseAll := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := gate.Acquire(ctx, "heavy")
			if err != nil {
				return
			}
			current := inFlight.Add(1)
			for {
				peak := observedPeak.Load()
				if current <= peak || observedPeak.CompareAndSwap(peak, current) {
					break
				}
			}
			<-releaseAll
			inFlight.Add(-1)
			release()
		}()
	}

	waitFor(t, gate, "the baseline slot to be taken", func(s Snapshot) bool { return s.InUse == baselineSlots })
	low.Store(false)
	gate.SetMemoryCheck(func() bool { return low.Load() })

	waitFor(t, gate, "every caller to be admitted", func(s Snapshot) bool { return s.InUse == 4 })
	close(releaseAll)
	wg.Wait()

	if peak := observedPeak.Load(); peak != 4 {
		t.Fatalf("observed concurrency after the pressure cleared = %d, want 4", peak)
	}
	if snapshot := gate.Snapshot(); snapshot.InUse != 0 {
		t.Fatalf("snapshot inUse = %d after every release, want 0", snapshot.InUse)
	}
}

func TestGateMemoryGuardStillAdmitsBaselineWhenCapacityIsOne(t *testing.T) {
	gate := New(1)
	gate.SetMemoryCheck(func() bool { return true })

	release, err := gate.Acquire(context.Background(), "baseline")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}
	snapshot := gate.Snapshot()
	if snapshot.InUse != baselineSlots {
		t.Fatalf("snapshot inUse = %d, want %d", snapshot.InUse, baselineSlots)
	}
	if snapshot.MemoryThrottled != 0 {
		t.Fatalf("snapshot memoryThrottled = %d before a second caller waited, want 0", snapshot.MemoryThrottled)
	}
	release()
}

func TestNewNormalizesLimit(t *testing.T) {
	if limit := New(0).Limit(); limit != DefaultLimit {
		t.Fatalf("New(0).Limit() = %d, want %d", limit, DefaultLimit)
	}
	if limit := New(-3).Limit(); limit != DefaultLimit {
		t.Fatalf("New(-3).Limit() = %d, want %d", limit, DefaultLimit)
	}
	if limit := New(5).Limit(); limit != 5 {
		t.Fatalf("New(5).Limit() = %d, want 5", limit)
	}
	gate := New(4)
	gate.SetLimit(0)
	if limit := gate.Limit(); limit != DefaultLimit {
		t.Fatalf("SetLimit(0) left Limit() = %d, want %d", limit, DefaultLimit)
	}
}

func TestZeroValueGateIsUsable(t *testing.T) {
	var gate Gate
	release, err := gate.Acquire(context.Background(), "zero")
	if err != nil {
		t.Fatalf("Acquire() = %v", err)
	}
	if snapshot := gate.Snapshot(); snapshot.Capacity != DefaultLimit || snapshot.InUse != 1 {
		t.Fatalf("zero value snapshot %+v, want capacity %d and 1 in use", snapshot, DefaultLimit)
	}
	release()
	if snapshot := gate.Snapshot(); snapshot.InUse != 0 {
		t.Fatalf("zero value snapshot inUse = %d after release, want 0", snapshot.InUse)
	}
}

func TestNilGateAdmitsImmediately(t *testing.T) {
	var gate *Gate
	release, err := gate.Acquire(context.Background(), "nil")
	if err != nil {
		t.Fatalf("nil gate Acquire() = %v", err)
	}
	if release == nil {
		t.Fatal("nil gate returned a nil release")
	}
	release()
	if snapshot := gate.Snapshot(); snapshot != (Snapshot{}) {
		t.Fatalf("nil gate snapshot = %+v, want the zero snapshot", snapshot)
	}
	if limit := gate.Limit(); limit != 0 {
		t.Fatalf("nil gate Limit() = %d, want 0", limit)
	}
	gate.SetLimit(3)
	gate.SetMemoryCheck(func() bool { return true })
}
