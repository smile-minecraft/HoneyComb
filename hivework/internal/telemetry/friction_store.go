package telemetry

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// FrictionFileName is the file a friction store keeps inside the directory it
// is given.
const FrictionFileName = "friction.jsonl"

// FrictionStore keeps the friction observations of this computer in one JSONL
// file and evicts them on their own age and on the capacity of the file.
//
// The store is deliberately not a table of the HiveWork database: a friction
// observation is a short lived counter, it holds no identifier that joins it to
// a run, and keeping it in a file of its own means the retention rule of seven
// days cannot leave a row behind in the database every other query reads. The
// file holds at most FrictionCapacity lines of numbers and enum members, and it
// is rewritten whole on every write, so it can never grow past that bound.
type FrictionStore struct {
	path      string
	now       func() time.Time
	retention time.Duration
	capacity  int

	mu     sync.Mutex
	events []FrictionEvent
	loaded bool
}

// FrictionStoreOptions configures one friction store. Every zero value selects
// the documented default of the package.
type FrictionStoreOptions struct {
	// Now is the clock of the store. Nil selects time.Now, and a test injects a
	// clock of its own instead of waiting seven days.
	Now func() time.Time
	// Retention is how long an observation is kept. Zero selects
	// FrictionRetention.
	Retention time.Duration
	// Capacity is how many observations the store keeps at most. Zero selects
	// FrictionCapacity.
	Capacity int
}

// normalized fills the defaults of opts and refuses a negative value.
func (o FrictionStoreOptions) normalized() (FrictionStoreOptions, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Retention == 0 {
		o.Retention = FrictionRetention
	}
	if o.Capacity == 0 {
		o.Capacity = FrictionCapacity
	}
	if o.Retention < 0 {
		return FrictionStoreOptions{}, fmt.Errorf("%w: retention %s must not be negative", ErrInvalidArgument, o.Retention)
	}
	if o.Capacity < 0 {
		return FrictionStoreOptions{}, fmt.Errorf("%w: capacity %d must not be negative", ErrInvalidArgument, o.Capacity)
	}
	return o, nil
}

// OpenFrictionStore opens the friction file at path, reading the observations
// it holds and evicting the ones that are past their retention. A file that
// does not exist yet is created by the first write. The now function is the
// clock of the store: nil selects time.Now, and a test injects a clock of its
// own instead of waiting seven days.
func OpenFrictionStore(path string, opts FrictionStoreOptions) (*FrictionStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: friction store path is required", ErrInvalidArgument)
	}
	normalized, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	store := &FrictionStore{
		path:      path,
		now:       normalized.Now,
		retention: normalized.Retention,
		capacity:  normalized.Capacity,
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	return store, nil
}

// OpenFrictionDir opens the friction store of a data directory.
func OpenFrictionDir(dir string, opts FrictionStoreOptions) (*FrictionStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: friction directory is required", ErrInvalidArgument)
	}
	return OpenFrictionStore(filepath.Join(dir, FrictionFileName), opts)
}

// Path reports the file the store keeps its observations in.
func (s *FrictionStore) Path() string { return s.path }

// Now reports the time the store's clock reads.
func (s *FrictionStore) Now() time.Time { return s.now().UTC() }

// Record validates ev, folds it into the store, evicts what the retention and
// the capacity rule no longer keep and writes the file back.
//
// An observation older than FrictionRetention is refused instead of stored,
// because the retention rule already says it is gone; a store that accepted it
// would hand back a window that disagrees with its own file.
func (s *FrictionStore) Record(ev FrictionEvent) error {
	event := ev.normalized()
	if err := event.Validate(); err != nil {
		return err
	}
	now := s.Now()
	if !s.retained(event.At, now) {
		return fmt.Errorf("%w: friction event at %s is older than the %s retention",
			ErrInvalidArgument, event.At.Format(time.RFC3339), s.retention)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	s.evict(now)
	return s.flush()
}

// Prune evicts the observations that are past their retention and the ones the
// capacity rule drops, and rewrites the file when anything was evicted. It is
// what a caller runs on a timer so that a store nobody writes to still forgets
// the observations of last week.
func (s *FrictionStore) Prune() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := len(s.events)
	s.evict(s.Now())
	if len(s.events) == before {
		return 0, nil
	}
	if err := s.flush(); err != nil {
		return before - len(s.events), err
	}
	return before - len(s.events), nil
}

// Events returns the observations the store keeps, ordered by their own
// content. The result is a copy, so a caller can not change what is stored.
func (s *FrictionStore) Events() []FrictionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]FrictionEvent(nil), s.events...)
	sort.SliceStable(out, func(i, j int) bool { return lessFrictionEvent(out[i], out[j]) })
	return out
}

// Len reports how many observations the store keeps.
func (s *FrictionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

// Report summarises the retained observations together with the run telemetry
// of the same window.
func (s *FrictionStore) Report(runs []protocol.RunTelemetry) FrictionMetrics {
	return FrictionReport(s.Events(), runs)
}

// evict drops the observations that are past their retention and then the
// oldest ones that do not fit the capacity, so the store never keeps more than
// FrictionCapacity records. Both rules keep the newest observations: retention
// drops by age, capacity drops by age again, oldest first.
func (s *FrictionStore) evict(now time.Time) {
	kept := make([]FrictionEvent, 0, len(s.events))
	for _, ev := range s.events {
		if s.retained(ev.At, now) {
			kept = append(kept, ev)
		}
	}
	if len(kept) > s.capacity {
		// The oldest observations go first; the sort is stable, so two records
		// made at the same instant keep the order they were written in.
		sort.SliceStable(kept, func(i, j int) bool { return kept[i].At.Before(kept[j].At) })
		kept = kept[len(kept)-s.capacity:]
	}
	s.events = kept
}

// retained reports whether an observation made at at is still kept at now. An
// observation is retained while its age is at most the retention of the store:
// one that is exactly the retention old is still kept, and one that is a second
// older is evicted.
func (s *FrictionStore) retained(at, now time.Time) bool {
	return now.Sub(at) <= s.retention
}

// load reads the file the store keeps its observations in, refusing a line that
// is not a friction record, and evicts what is past its retention.
func (s *FrictionStore) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return nil
	}
	file, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.loaded = true
			return nil
		}
		return fmt.Errorf("telemetry: open the friction file %s: %w", s.path, err)
	}
	defer func() { _ = file.Close() }()

	reader := bufio.NewReaderSize(file, 64*1024)
	events := make([]FrictionEvent, 0, 64)
	line := 0
	for {
		text, readErr := reader.ReadString('\n')
		if trimmed := bytes.TrimSpace([]byte(text)); len(trimmed) > 0 {
			line++
			event, err := decodeFrictionEvent(trimmed)
			if err != nil {
				return fmt.Errorf("%w: %s line %d: %v", errFrictionFile, s.path, line, err)
			}
			events = append(events, event)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return fmt.Errorf("telemetry: read the friction file %s: %w", s.path, readErr)
		}
	}
	s.events = events
	s.loaded = true
	s.evict(s.Now())
	return nil
}

// decodeFrictionEvent decodes one line of the friction file. Unknown fields are
// refused, so a line that carries a reason, a message or any other free text
// is rejected instead of quietly stored.
func decodeFrictionEvent(data []byte) (FrictionEvent, error) {
	var event FrictionEvent
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err != nil {
		return FrictionEvent{}, err
	}
	if decoder.More() {
		return FrictionEvent{}, errors.New("one line must hold one friction event")
	}
	if err := event.Validate(); err != nil {
		return FrictionEvent{}, err
	}
	return event.normalized(), nil
}

// flush writes the retained observations back to the file. The file is written
// whole through a temporary file beside it and renamed into place, so a reader
// never sees half a line and a crash never leaves a truncated store.
func (s *FrictionStore) flush() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("telemetry: create the friction directory %s: %w", dir, err)
	}
	var buffer bytes.Buffer
	for _, ev := range s.events {
		raw, err := json.Marshal(ev)
		if err != nil {
			return fmt.Errorf("telemetry: encode a friction event: %w", err)
		}
		buffer.Write(raw)
		buffer.WriteByte('\n')
	}
	temp, err := os.CreateTemp(dir, FrictionFileName+".*")
	if err != nil {
		return fmt.Errorf("telemetry: create a friction temporary file: %w", err)
	}
	name := temp.Name()
	if _, err := temp.Write(buffer.Bytes()); err != nil {
		_ = temp.Close()
		_ = os.Remove(name)
		return fmt.Errorf("telemetry: write the friction file: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("telemetry: close the friction file: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("telemetry: replace the friction file %s: %w", s.path, err)
	}
	return nil
}
