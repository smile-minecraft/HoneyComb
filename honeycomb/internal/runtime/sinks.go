package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors the runtime reports.
var (
	// ErrClosed reports a call on a runtime that was closed, or on a sink that
	// was closed with it.
	ErrClosed = errors.New("runtime: runtime is closed")
	// ErrInvalidConfig reports a configuration that cannot assemble a runtime.
	ErrInvalidConfig = errors.New("runtime: invalid config")
)

// Transcript columns the event sink fills when a swarm event leaves them empty.
// The transcript store requires all of them, and a bee event may well not know
// which session or project an in-process host runs under.
const (
	defaultTranscriptSession = "honeycomb-runtime"
	defaultTranscriptProject = "honeycomb"
	defaultTranscriptRole    = "system"
	// defaultEventBuffer is how many events one subscriber buffers before the sink
	// starts counting drops.
	defaultEventBuffer = 64
)

// detachedContext keeps the values of ctx but drops its cancellation and
// deadline, so a record is stored even when the run that produced it is being
// canceled. A nil context selects the background context.
func detachedContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

// SinkStats is the observability snapshot of the two direct-write sinks.
type SinkStats struct {
	// TelemetryWrites and TelemetryFailures count the run records handed to
	// HiveWork.
	TelemetryWrites   int64 `json:"telemetryWrites"`
	TelemetryFailures int64 `json:"telemetryFailures"`
	// TelemetryMaxWriteMicros is the slowest telemetry write the sink served.
	TelemetryMaxWriteMicros int64 `json:"telemetryMaxWriteMicros"`
	// EventWrites and EventFailures count the events mirrored into HiveWork.
	EventWrites   int64 `json:"eventWrites"`
	EventFailures int64 `json:"eventFailures"`
	// EventMaxWriteMicros is the slowest event mirror the sink served.
	EventMaxWriteMicros int64 `json:"eventMaxWriteMicros"`
	// Subscribers is the number of live event subscribers.
	Subscribers int `json:"subscribers"`
	// Dropped counts the events a subscriber was too slow to receive.
	Dropped int64 `json:"dropped"`
	// LastError is the failure of the last write, empty after a success.
	LastError string `json:"lastError,omitempty"`
}

// engineTelemetrySink writes finished run telemetry straight into HiveWork.
//
// There is no relay file and no poll loop between the bee and the store: the
// record is handed to Engine.IngestTelemetry in the caller goroutine, so a
// finished bee is visible to HiveWork queries and to event subscribers by the
// time RecordTelemetry returns. The write ignores the cancellation of the caller,
// because a run that is being canceled still reports its final record, and the
// sink fails with ErrClosed instead of writing into a closed engine.
type engineTelemetrySink struct {
	engine hive.Engine
	now    func() time.Time

	mu        sync.Mutex
	closed    bool
	writes    int64
	failures  int64
	maxMicros int64
	lastError string
}

// newEngineTelemetrySink builds the telemetry sink of one engine.
func newEngineTelemetrySink(engine hive.Engine, now func() time.Time) *engineTelemetrySink {
	if now == nil {
		now = time.Now
	}
	return &engineTelemetrySink{engine: engine, now: now}
}

// RecordTelemetry stores one completed run record in HiveWork.
func (s *engineTelemetrySink) RecordTelemetry(ctx context.Context, record protocol.RunTelemetry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	started := time.Now()
	if _, err := s.engine.IngestTelemetry(detachedContext(ctx), record); err != nil {
		s.failures++
		s.lastError = err.Error()
		return err
	}
	s.writes++
	s.lastError = ""
	if micros := time.Since(started).Microseconds(); micros > s.maxMicros {
		s.maxMicros = micros
	}
	return nil
}

// close stops the sink. A record that arrives afterwards is refused instead of
// being written into a closed engine.
func (s *engineTelemetrySink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

// stats reports the counters of the sink.
func (s *engineTelemetrySink) stats() SinkStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SinkStats{
		TelemetryWrites:         s.writes,
		TelemetryFailures:       s.failures,
		TelemetryMaxWriteMicros: s.maxMicros,
		LastError:               s.lastError,
	}
}

// engineEventSink mirrors every swarm event into the HiveWork transcript store
// and fans it out to the in-process subscribers of the runtime.
//
// A subscriber receives the event in the goroutine that emitted it, before
// EmitEvent returns, so there is no JSONL file and no poll loop between the bee
// and its observer. The fan-out never blocks the emitter: a subscriber that does
// not keep up loses events, and the loss is counted instead of stalling a bee.
// The mirror writes the event body as a transcript chunk, so HiveWork stores the
// same payload the live subscribers saw.
type engineEventSink struct {
	engine hive.Engine
	now    func() time.Time

	mu      sync.Mutex
	closed  bool
	subs    map[int]chan protocol.Event
	nextSub int

	writes    int64
	failures  int64
	maxMicros int64
	lastError string

	seq     atomic.Int64
	dropped atomic.Int64
}

// newEngineEventSink builds the event sink of one engine.
func newEngineEventSink(engine hive.Engine, now func() time.Time) *engineEventSink {
	if now == nil {
		now = time.Now
	}
	return &engineEventSink{engine: engine, now: now, subs: make(map[int]chan protocol.Event)}
}

// EmitEvent fans one event out to the live subscribers and mirrors it into the
// HiveWork transcript store. The returned error is the failure of the mirror; the
// fan-out already happened, so a live observer never loses an event because the
// store refused the row.
func (s *engineEventSink) EmitEvent(ctx context.Context, event protocol.Event) error {
	if event.CreatedAt.IsZero() {
		event.CreatedAt = s.now()
	}
	if event.Seq == 0 {
		event.Seq = s.seq.Add(1)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	dropped := s.publishLocked(event)
	started := time.Now()
	err := s.engine.AppendTranscript(detachedContext(ctx), transcriptChunkOf(event, s.now()))
	micros := time.Since(started).Microseconds()
	if err != nil {
		s.failures++
		s.lastError = err.Error()
	} else {
		s.writes++
		s.lastError = ""
		if micros > s.maxMicros {
			s.maxMicros = micros
		}
	}
	s.mu.Unlock()

	if dropped > 0 {
		s.dropped.Add(dropped)
	}
	return err
}

// publishLocked hands the event to every live subscriber without blocking. It
// must be called with the sink lock held and reports how many deliveries were
// dropped.
func (s *engineEventSink) publishLocked(event protocol.Event) int64 {
	var dropped int64
	for _, ch := range s.subs {
		select {
		case ch <- event:
		default:
			dropped++
		}
	}
	return dropped
}

// transcriptChunkOf projects one swarm event onto the transcript row HiveWork
// stores. The payload of the event becomes the chunk content, so a reader sees the
// same body the event carried.
func transcriptChunkOf(event protocol.Event, at time.Time) protocol.TranscriptChunk {
	content := strings.TrimSpace(string(event.Payload))
	if content == "" {
		content = event.Kind
	}
	created := event.CreatedAt
	if created.IsZero() {
		created = at
	}
	return protocol.TranscriptChunk{
		TranscriptID: firstNonEmpty(event.EventID, fmt.Sprintf("%s@%d", event.Kind, event.Seq)),
		SessionID:    firstNonEmpty(event.SessionID, defaultTranscriptSession),
		ProjectID:    firstNonEmpty(event.ProjectID, defaultTranscriptProject),
		WorkID:       event.WorkID,
		Source:       firstNonEmpty(event.Kind, "event"),
		Role:         firstNonEmpty(event.Actor, defaultTranscriptRole),
		Content:      content,
		CreatedAt:    created,
	}
}

// subscribe registers one live subscriber. The returned cancel function is
// idempotent and safe to call after the sink was closed.
func (s *engineEventSink) subscribe(buffer int) (<-chan protocol.Event, func(), error) {
	if buffer <= 0 {
		buffer = defaultEventBuffer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, ErrClosed
	}
	id := s.nextSub
	s.nextSub++
	ch := make(chan protocol.Event, buffer)
	s.subs[id] = ch
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			existing, ok := s.subs[id]
			if !ok {
				return
			}
			delete(s.subs, id)
			close(existing)
		})
	}
	return ch, cancel, nil
}

// close stops the sink and closes every live subscriber channel, which is how a
// subscriber learns that no further event will arrive. It is idempotent.
func (s *engineEventSink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for id, ch := range s.subs {
		delete(s.subs, id)
		close(ch)
	}
}

// stats reports the counters and the live subscriber count of the sink.
func (s *engineEventSink) stats() SinkStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SinkStats{
		EventWrites:         s.writes,
		EventFailures:       s.failures,
		EventMaxWriteMicros: s.maxMicros,
		Subscribers:         len(s.subs),
		Dropped:             s.dropped.Load(),
		LastError:           s.lastError,
	}
}

// firstNonEmpty returns the first trimmed non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
