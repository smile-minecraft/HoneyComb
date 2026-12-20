package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiPullAnswer is one answer the fake host gives to a snapshot pull.
type genuiPullAnswer struct {
	snapshot protocol.GenUISnapshot
	err      error
}

// genuiSyncModel is a window with no view mounted, so the sync goroutine runs
// its posted work inline and a test drives the whole pull and replay path
// without a daemon and without a UI.
func genuiSyncModel(t *testing.T) *Model {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	return model
}

// startGenUISync runs one sync against a fake host: started reports every pull
// the sync begins, and answers is where the test replies to it.
func startGenUISync(t *testing.T, model *Model) (*genuiSync, chan daemonlink.Event, chan struct{}, chan struct{}, chan genuiPullAnswer) {
	t.Helper()
	started := make(chan struct{}, 8)
	answers := make(chan genuiPullAnswer, 8)
	sync := newGenUISync(model, func(ctx context.Context) (protocol.GenUISnapshot, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case answer := <-answers:
			return answer.snapshot, answer.err
		case <-ctx.Done():
			return protocol.GenUISnapshot{}, ctx.Err()
		}
	})
	// The retry policy is the one under test, so the waits are shortened to
	// something a test can watch.
	sync.retryBase = time.Millisecond
	sync.retryCap = 4 * time.Millisecond
	events := make(chan daemonlink.Event, 8)
	resync := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sync.run(ctx, events, resync)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return sync, events, resync, started, answers
}

// awaitGenUI fails the test when wait keeps reporting false past the deadline.
func awaitGenUI(t *testing.T, wait func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if wait() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// awaitGenUISignal fails the test when nothing arrives on ch in time.
func awaitGenUISignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func genuiEventPayload(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal event payload: %v", err)
	}
	return raw
}

// TestGenUISyncKeepsACardTheStreamDeliveredWhileASnapshotWasInFlight proves the
// snapshot and the stream can never land backwards.
//
// A snapshot is the whole set of artifacts the host serves, but the stream
// keeps delivering while the pull is in flight, and the snapshot the host took
// before it emitted an event does not list that event's card. Applying the
// snapshot blindly would drop it, so the events that arrive during a pull are
// buffered and replayed on top of the snapshot the moment it lands.
func TestGenUISyncKeepsACardTheStreamDeliveredWhileASnapshotWasInFlight(t *testing.T) {
	model := genuiSyncModel(t)
	_, events, _, started, answers := startGenUISync(t, model)

	awaitGenUISignal(t, started, "the first snapshot pull")
	// The stream delivers a card while the window is still waiting for the
	// snapshot that was taken before that card existed.
	streamed := feedArtifact(t, "art-streamed", protocol.UISurfaceInline, "studio-lead", 1)
	events <- daemonlink.Event{
		Type:    string(protocol.GenUIEventArtifactUpserted),
		BootID:  "boot-1",
		Seq:     2,
		Payload: genuiEventPayload(t, streamed),
	}
	answers <- genuiPullAnswer{snapshot: protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{feedArtifact(t, "art-snapshot", protocol.UISurfaceInline, "studio-lead", 1)},
	}}

	awaitGenUI(t, func() bool {
		_, held := model.genui.Artifact("art-streamed")
		return held
	}, "the streamed card to be replayed on top of the snapshot")
	if _, held := model.genui.Artifact("art-snapshot"); !held {
		t.Error("the card the snapshot listed is missing")
	}
	// The cursor reports the newest event the window applied, which is the one
	// the stream delivered, not the one the snapshot was taken at.
	if boot, seq := model.genui.Cursor(); boot != "boot-1" || seq != 2 {
		t.Errorf("cursor = %q/%d, want boot-1/2", boot, seq)
	}
}

// TestGenUISyncDropsTheAnswerOfAnOvertakenPull proves only the newest snapshot
// a window asked for is the one it applies.
func TestGenUISyncDropsTheAnswerOfAnOvertakenPull(t *testing.T) {
	model := genuiSyncModel(t)
	_, _, resync, started, answers := startGenUISync(t, model)

	awaitGenUISignal(t, started, "the first snapshot pull")
	// A second resync arrives while the first pull is still in flight, so the
	// window now wants a fresher snapshot than the answer it is waiting for.
	resync <- struct{}{}

	// The answer to the overtaken pull is dropped instead of touching the feed.
	answers <- genuiPullAnswer{snapshot: protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{feedArtifact(t, "art-overtaken", protocol.UISurfaceInline, "studio-lead", 1)},
	}}
	awaitGenUISignal(t, started, "the pull the second resync asked for")
	if _, held := model.genui.Artifact("art-overtaken"); held {
		t.Error("the answer of an overtaken pull was applied")
	}

	// The newest answer is the one that lands.
	answers <- genuiPullAnswer{snapshot: protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   5,
		Artifacts: []protocol.UIArtifact{feedArtifact(t, "art-newest", protocol.UISurfaceInline, "studio-lead", 1)},
	}}
	awaitGenUI(t, func() bool {
		_, held := model.genui.Artifact("art-newest")
		return held
	}, "the newest snapshot to be applied")
	if boot, seq := model.genui.Cursor(); boot != "boot-1" || seq != 5 {
		t.Errorf("cursor = %q/%d, want boot-1/5", boot, seq)
	}
}

// TestGenUISyncRetriesAFailedSnapshotWithABackoffAndStops proves a window whose
// host went away asks again with a growing wait, and that it stops asking once
// the budget is spent instead of polling forever.
func TestGenUISyncRetriesAFailedSnapshotWithABackoffAndStops(t *testing.T) {
	model := genuiSyncModel(t)
	sync, _, resync, started, answers := startGenUISync(t, model)

	for attempt := 1; attempt <= sync.retryLimit+1; attempt++ {
		awaitGenUISignal(t, started, fmt.Sprintf("snapshot pull %d", attempt))
		answers <- genuiPullAnswer{err: fmt.Errorf("host is down")}
	}
	select {
	case <-started:
		t.Fatal("the window kept pulling a snapshot past the retry limit")
	case <-time.After(50 * time.Millisecond):
	}
	if got := model.status.Peek(); !strings.Contains(got, "host is down") {
		t.Errorf("status = %q, want the failed pull reported to the user", got)
	}

	// The host talking again is what a cursor reset means, and it starts a
	// fresh budget rather than leaving the window blind.
	resync <- struct{}{}
	awaitGenUISignal(t, started, "a snapshot pull after the cursor reset")
	answers <- genuiPullAnswer{snapshot: protocol.GenUISnapshot{
		BootID:    "boot-2",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{feedArtifact(t, "art-recovered", protocol.UISurfaceInline, "studio-lead", 1)},
	}}
	awaitGenUI(t, func() bool {
		_, held := model.genui.Artifact("art-recovered")
		return held
	}, "the snapshot that recovered the window")
}

// TestGenUISyncRefusesASnapshotThatLostItsRevision proves a patch the window
// cannot line up with the held revision sends it back for a snapshot instead of
// guessing at the card.
func TestGenUISyncRefusesASnapshotThatLostItsRevision(t *testing.T) {
	model := genuiSyncModel(t)
	_, events, _, started, answers := startGenUISync(t, model)

	awaitGenUISignal(t, started, "the first snapshot pull")
	card := feedArtifact(t, "art-plan", protocol.UISurfaceInline, "studio-lead", 3)
	answers <- genuiPullAnswer{snapshot: protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{card},
	}}
	awaitGenUI(t, func() bool {
		_, held := model.genui.Artifact("art-plan")
		return held
	}, "the first snapshot to be applied")

	// A patch built against a revision the window never held: the stream lost
	// events, so the answer is a fresh snapshot, not a speculative merge.
	moved := "Moved"
	events <- daemonlink.Event{
		Type:   string(protocol.GenUIEventArtifactPatched),
		BootID: "boot-1",
		Seq:    2,
		Payload: genuiEventPayload(t, protocol.UIArtifactPatched{
			ArtifactID:   "art-plan",
			SessionID:    card.SessionID,
			BaseRevision: 1,
			Revision:     4,
			Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
				Op:     protocol.UIPatchOpSetText,
				NodeID: "art-plan-badge",
				Text:   &moved,
			}}},
		}),
	}
	awaitGenUISignal(t, started, "the resync the lost revision asked for")
	if _, resyncs := model.genui.Stats(); resyncs != 1 {
		t.Errorf("resyncs = %d, want 1", resyncs)
	}
}
