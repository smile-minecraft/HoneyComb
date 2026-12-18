package engine

import (
	"context"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// nextEvent reads one event, failing the test when none arrives in time.
func nextEvent(t *testing.T, events <-chan protocol.Event) protocol.Event {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("event stream closed unexpectedly")
		}
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return protocol.Event{}
}

// waitForWorkEvent reads events until one for workID arrives.
func waitForWorkEvent(t *testing.T, events <-chan protocol.Event, workID string) protocol.Event {
	t.Helper()
	for {
		event := nextEvent(t, events)
		if event.WorkID == workID {
			return event
		}
	}
}

func TestSubscribeReplaysHistoryThenStreams(t *testing.T) {
	h := newHarness(t)
	first := h.createWork(t, "History replay")

	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	events, err := h.engine.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() = %v", err)
	}

	replayed := waitForWorkEvent(t, events, first.WorkID)
	if replayed.Seq <= 0 {
		t.Fatalf("replayed event seq = %d, want a positive sequence", replayed.Seq)
	}
	if replayed.Kind == "" {
		t.Fatal("replayed event carries no kind")
	}

	second := h.createWork(t, "Streamed event")
	streamed := waitForWorkEvent(t, events, second.WorkID)
	if streamed.Seq <= replayed.Seq {
		t.Fatalf("streamed event seq = %d, want greater than %d", streamed.Seq, replayed.Seq)
	}
}

func TestSubscribeAfterSeqSkipsCommittedEvents(t *testing.T) {
	h := newHarness(t)
	first := h.createWork(t, "First work")
	second := h.createWork(t, "Second work")

	ctx, cancel := context.WithCancel(h.ctx)
	events, err := h.engine.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe(0) = %v", err)
	}
	firstEvent := waitForWorkEvent(t, events, first.WorkID)
	secondEvent := waitForWorkEvent(t, events, second.WorkID)
	last := secondEvent.Seq
	if last <= firstEvent.Seq {
		t.Fatalf("sequence did not advance: %d then %d", firstEvent.Seq, last)
	}
	cancel()

	later, cancelLater := context.WithCancel(h.ctx)
	defer cancelLater()
	resumed, err := h.engine.Subscribe(later, last)
	if err != nil {
		t.Fatalf("Subscribe(%d) = %v", last, err)
	}

	third := h.createWork(t, "Third work")
	streamed := waitForWorkEvent(t, resumed, third.WorkID)
	if streamed.Seq <= last {
		t.Fatalf("resumed event seq = %d, want greater than %d", streamed.Seq, last)
	}
}
