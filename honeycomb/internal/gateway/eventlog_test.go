package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func fill(source *MemoryEventSource, events int) {
	for i := 0; i < events; i++ {
		source.Append(GatewayEvent{Type: "tick", Payload: json.RawMessage(`{"a":1}`)})
	}
}

func list(t *testing.T, source *MemoryEventSource, after int64) []GatewayEvent {
	t.Helper()
	events, err := source.ListAfter(context.Background(), after)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// requireGap checks that events starts with a notice about this gap and goes on
// without a hole up to last.
func requireGap(t *testing.T, events []GatewayEvent, after, first, last int64) {
	t.Helper()
	if len(events) == 0 || events[0].Type != protocol.EventLogTruncatedType {
		t.Fatalf("no notice in front of %d events", len(events))
	}
	var gap protocol.EventLogTruncated
	if err := json.Unmarshal(events[0].Payload, &gap); err != nil {
		t.Fatal(err)
	}
	if gap.AfterSeq != after || gap.FirstSeq != first || events[0].Seq != after || gap.Validate() != nil {
		t.Fatalf("notice = %+v with seq %d, want after %d first %d", gap, events[0].Seq, after, first)
	}
	requireRun(t, events[1:], first, last)
}

func requireRun(t *testing.T, events []GatewayEvent, first, last int64) {
	t.Helper()
	if int64(len(events)) != last-first+1 {
		t.Fatalf("%d events, want %d to %d", len(events), first, last)
	}
	for i, event := range events {
		if event.Seq != first+int64(i) || event.Type != "tick" {
			t.Fatalf("event %d = %s %d", i, event.Type, event.Seq)
		}
	}
}

func TestTheEventLogKeepsTheNewestEvents(t *testing.T) {
	source := NewBoundedEventSource(EventLogLimits{MaxEvents: 10})
	fill(source, 25)
	if source.LastSeq() != 25 {
		t.Errorf("last seq = %d", source.LastSeq())
	}
	requireGap(t, list(t, source, 3), 3, 16, 25)
	requireGap(t, list(t, source, 14), 14, 16, 25)
	// These cursors miss nothing that was not asked for.
	requireRun(t, list(t, source, 15), 16, 25)
	requireRun(t, list(t, source, 24), 25, 25)
	requireRun(t, list(t, source, 0), 16, 25)
	if events := list(t, source, 25); len(events) != 0 {
		t.Errorf("events after the last one = %+v", events)
	}
}

func TestTheEventLogBoundsItsPayloads(t *testing.T) {
	source := NewBoundedEventSource(EventLogLimits{MaxBytes: 100})
	big := json.RawMessage(`"` + strings.Repeat("x", 38) + `"`)
	for i := 0; i < 5; i++ {
		source.Append(GatewayEvent{Type: "tick", Payload: big})
	}
	requireRun(t, list(t, source, 0), 4, 5)
	source.Append(GatewayEvent{Type: "tick", Payload: json.RawMessage(`"` + strings.Repeat("x", 500) + `"`)})
	requireRun(t, list(t, source, 0), 6, 6)
	fill(source, 3)
	requireRun(t, list(t, source, 0), 7, 9)
}

func TestAStreamStartsWithTheGap(t *testing.T) {
	source := NewBoundedEventSource(EventLogLimits{MaxEvents: 5})
	fill(source, 20)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := source.Subscribe(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	fill(source, 1)
	var events []GatewayEvent
	for len(events) < 7 {
		events = append(events, <-stream)
	}
	requireGap(t, events, 2, 16, 21)
}

// TestASlowSubscriberIsCutOff lets a subscriber fall behind: its stream ends
// after an unbroken run, and coming back with the cursor closes the gap.
func TestASlowSubscriberIsCutOff(t *testing.T) {
	source := NewMemoryEventSource()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := source.Subscribe(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	const total = subscriberBuffer * 2
	fill(source, total)
	var seen []GatewayEvent
	for event := range stream {
		seen = append(seen, event)
	}
	if ctx.Err() != nil {
		t.Fatal("the stream did not end")
	}
	last := int64(len(seen))
	if last == 0 || last >= total {
		t.Fatalf("the slow subscriber saw %d of %d events", last, total)
	}
	requireRun(t, seen, 1, last)
	requireRun(t, list(t, source, last), last+1, total)
}
