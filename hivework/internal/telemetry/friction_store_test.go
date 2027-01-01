package telemetry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// frictionClock is a clock a test moves by hand, so the retention rule is
// exercised without waiting seven days.
type frictionClock struct {
	at time.Time
}

func (c *frictionClock) now() time.Time { return c.at }

func (c *frictionClock) advance(by time.Duration) { c.at = c.at.Add(by) }

// newFrictionStore opens a friction store in a temporary directory on a clock
// the test controls.
func newFrictionStore(t *testing.T, clock *frictionClock, opts FrictionStoreOptions) *FrictionStore {
	t.Helper()
	opts.Now = clock.now
	store, err := OpenFrictionStore(filepath.Join(t.TempDir(), FrictionFileName), opts)
	if err != nil {
		t.Fatalf("OpenFrictionStore() error = %v", err)
	}
	return store
}

// TestFrictionStoreKeepsAnObservationForExactlySevenDays pins the retention
// boundary: an observation that is exactly FrictionRetention old is still kept
// and one that is a second older is evicted.
func TestFrictionStoreKeepsAnObservationForExactlySevenDays(t *testing.T) {
	clock := &frictionClock{at: frictionBase}
	store := newFrictionStore(t, clock, FrictionStoreOptions{})
	if err := store.Record(FrictionEvent{Kind: FrictionInterrupt, At: frictionBase}); err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	if FrictionRetention != 7*24*time.Hour {
		t.Fatalf("FrictionRetention = %s, want seven days", FrictionRetention)
	}

	clock.at = frictionBase.Add(FrictionRetentionExact)
	evicted, err := store.Prune()
	if err != nil {
		t.Fatalf("Prune() error = %v", err)
	}
	if evicted != 0 || store.Len() != 1 {
		t.Fatalf("at exactly seven days Prune() evicted %d and kept %d, want 0 and 1", evicted, store.Len())
	}

	clock.at = frictionBase.Add(FrictionRetentionExpired)
	evicted, err = store.Prune()
	if err != nil {
		t.Fatalf("Prune() error = %v", err)
	}
	if evicted != 1 || store.Len() != 0 {
		t.Fatalf("at seven days and a second Prune() evicted %d and kept %d, want 1 and 0", evicted, store.Len())
	}
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("read the friction file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "" {
		t.Errorf("the friction file still holds %q, want it empty", raw)
	}
}

// TestFrictionStoreRefusesAnObservationPastRetention pins that a late arrival
// is refused instead of stored: the retention rule already dropped it.
func TestFrictionStoreRefusesAnObservationPastRetention(t *testing.T) {
	clock := &frictionClock{at: frictionBase.Add(FrictionRetentionExpired)}
	store := newFrictionStore(t, clock, FrictionStoreOptions{})
	err := store.Record(FrictionEvent{Kind: FrictionInterrupt, At: frictionBase})
	if err == nil {
		t.Fatal("Record() error = nil, want a refusal for an observation past its retention")
	}
	if !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("Record() error = %v, want ErrInvalidArgument", err)
	}
	if store.Len() != 0 {
		t.Errorf("the store holds %d observations, want none", store.Len())
	}
	// An observation made at the boundary instant is still accepted.
	if err := store.Record(FrictionEvent{Kind: FrictionInterrupt, At: clock.at.Add(-FrictionRetention)}); err != nil {
		t.Errorf("Record() at the boundary error = %v, want it accepted", err)
	}
}

// TestFrictionStoreEvictsTheOldestPastCapacity pins the capacity rule: a store
// keeps the newest observations and drops the oldest ones first.
func TestFrictionStoreEvictsTheOldestPastCapacity(t *testing.T) {
	clock := &frictionClock{at: frictionBase}
	store := newFrictionStore(t, clock, FrictionStoreOptions{Capacity: 3})
	for i := 0; i < 7; i++ {
		event := FrictionEvent{
			Kind:       FrictionACPLatency,
			At:         frictionBase.Add(time.Duration(i) * time.Second),
			DurationMs: int64(100 + i),
		}
		if err := store.Record(event); err != nil {
			t.Fatalf("Record(%d) error = %v", i, err)
		}
	}
	if store.Len() != 3 {
		t.Fatalf("the store holds %d observations, want the capacity of 3", store.Len())
	}
	events := store.Events()
	for i, event := range events {
		want := int64(104 + i)
		if event.DurationMs != want {
			t.Errorf("observation %d has duration %d, want %d: the oldest were not the ones evicted", i, event.DurationMs, want)
		}
	}
	if FrictionCapacity != 4096 {
		t.Errorf("FrictionCapacity = %d, want the documented 4096", FrictionCapacity)
	}
}

// TestFrictionStorePersistsAndReloads pins the persistence: the observations of
// one store are the observations a second store on the same file reads back.
func TestFrictionStorePersistsAndReloads(t *testing.T) {
	dir := t.TempDir()
	clock := &frictionClock{at: frictionBase}
	path := filepath.Join(dir, FrictionFileName)
	first, err := OpenFrictionStore(path, FrictionStoreOptions{Now: clock.now})
	if err != nil {
		t.Fatalf("OpenFrictionStore() error = %v", err)
	}
	for _, event := range validFrictionEvents() {
		if err := first.Record(event); err != nil {
			t.Fatalf("Record(%+v) error = %v", event, err)
		}
	}
	reopened, err := OpenFrictionStore(path, FrictionStoreOptions{Now: clock.now})
	if err != nil {
		t.Fatalf("OpenFrictionStore() error = %v", err)
	}
	if got, want := reopened.Events(), first.Events(); !reflect.DeepEqual(got, want) {
		t.Errorf("the reopened store holds %+v, want %+v", got, want)
	}
	if reopened.Len() != len(validFrictionEvents()) {
		t.Errorf("the reopened store holds %d observations, want %d", reopened.Len(), len(validFrictionEvents()))
	}
	// A reopened store keeps writing where the first one stopped.
	if err := reopened.Record(FrictionEvent{Kind: FrictionInterrupt, At: frictionBase.Add(8 * time.Second)}); err != nil {
		t.Fatalf("Record() on the reopened store error = %v", err)
	}
	third, err := OpenFrictionStore(path, FrictionStoreOptions{Now: clock.now})
	if err != nil {
		t.Fatalf("OpenFrictionStore() error = %v", err)
	}
	if third.Len() != len(validFrictionEvents())+1 {
		t.Errorf("the store holds %d observations, want %d", third.Len(), len(validFrictionEvents())+1)
	}
}

// TestFrictionStoreRefusesFreeTextOnDisk pins that a file someone edited by
// hand to add a reason or a message is refused instead of loaded: the schema
// is the same on the way out and on the way back in.
func TestFrictionStoreRefusesFreeTextOnDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FrictionFileName)
	line := `{"kind":"tool_error","at":"` + frictionBase.Format(time.RFC3339) + `","tool":"edit","reason":"the model refused the edit"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("write the friction file: %v", err)
	}
	if _, err := OpenFrictionStore(path, FrictionStoreOptions{}); err == nil {
		t.Fatal("OpenFrictionStore() error = nil, want a refusal for the free text field")
	} else if !errors.Is(err, errFrictionFile) {
		t.Errorf("OpenFrictionStore() error = %v, want errFrictionFile", err)
	}
	// A line that is not a record at all is refused the same way.
	if err := os.WriteFile(path, []byte("the agent seemed frustrated\n"), 0o600); err != nil {
		t.Fatalf("write the friction file: %v", err)
	}
	if _, err := OpenFrictionStore(path, FrictionStoreOptions{}); err == nil {
		t.Fatal("OpenFrictionStore() error = nil, want a refusal for a free text line")
	}
}

// TestFrictionStoreEventsAreASortedCopy pins that reading the store never
// depends on the order the observations were written in and never hands out
// the slice the store keeps.
func TestFrictionStoreEventsAreASortedCopy(t *testing.T) {
	clock := &frictionClock{at: frictionBase.Add(time.Hour)}
	store := newFrictionStore(t, clock, FrictionStoreOptions{})
	events := validFrictionEvents()
	for i := len(events) - 1; i >= 0; i-- {
		if err := store.Record(events[i]); err != nil {
			t.Fatalf("Record(%+v) error = %v", events[i], err)
		}
	}
	got := store.Events()
	if len(got) != len(events) {
		t.Fatalf("Events() returned %d observations, want %d", len(got), len(events))
	}
	for i := 1; i < len(got); i++ {
		if got[i].At.Before(got[i-1].At) {
			t.Fatalf("Events() is not ordered by time: %s came after %s", got[i].At, got[i-1].At)
		}
	}
	got[0].Kind = "frustration"
	if store.Events()[0].Kind == "frustration" {
		t.Error("Events() handed out the slice the store keeps")
	}
}

// TestFrictionStoreReportUsesTheRetainedWindow pins that the report of a store
// is the report of what the store still keeps, so an evicted observation can
// not come back through a summary.
func TestFrictionStoreReportUsesTheRetainedWindow(t *testing.T) {
	clock := &frictionClock{at: frictionBase}
	store := newFrictionStore(t, clock, FrictionStoreOptions{})
	if err := store.Record(FrictionEvent{Kind: FrictionRefusal, At: frictionBase, Code: RefusalOutOfScopePath, Count: 2}); err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	report := store.Report(nil)
	if report.Refusals != 2 {
		t.Fatalf("Refusals = %d, want 2", report.Refusals)
	}
	clock.advance(FrictionRetentionExpired)
	if _, err := store.Prune(); err != nil {
		t.Fatalf("Prune() error = %v", err)
	}
	after := store.Report(nil)
	if after.Refusals != 0 || after.Observations != 0 {
		t.Errorf("the report after the retention window is %+v, want it empty", after)
	}
	raw, err := json.Marshal(after)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "out_of_scope_path") {
		t.Errorf("the evicted refusal came back in the report: %s", raw)
	}
}

// TestOpenFrictionStoreRefusesAnEmptyPath pins the argument check.
func TestOpenFrictionStoreRefusesAnEmptyPath(t *testing.T) {
	if _, err := OpenFrictionStore("  ", FrictionStoreOptions{}); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("OpenFrictionStore(empty) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := OpenFrictionDir("", FrictionStoreOptions{}); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("OpenFrictionDir(empty) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := OpenFrictionStore(filepath.Join(t.TempDir(), FrictionFileName), FrictionStoreOptions{Capacity: -1}); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("OpenFrictionStore(negative capacity) error = %v, want ErrInvalidArgument", err)
	}
}

// TestOpenFrictionDirUsesTheDocumentedFileName pins the file a data directory
// holds.
func TestOpenFrictionDirUsesTheDocumentedFileName(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenFrictionDir(dir, FrictionStoreOptions{Now: func() time.Time { return frictionBase }})
	if err != nil {
		t.Fatalf("OpenFrictionDir() error = %v", err)
	}
	if got, want := store.Path(), filepath.Join(dir, FrictionFileName); got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
	if FrictionFileName != "friction.jsonl" {
		t.Errorf("FrictionFileName = %q, want friction.jsonl", FrictionFileName)
	}
}
