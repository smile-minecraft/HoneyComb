package daemonlink

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// beeTestPlan is the open plan the bee tests lay their tasks under.
func beeTestPlan(now time.Time) Work {
	return Work{WorkID: "plan-1", ProjectID: "proj", Kind: string(protocol.WorkKindPlan), Title: "Studio map",
		Status: string(protocol.WorkStatusInProgress), CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)}
}

// beeTestTask is one task of that plan that still says in progress, worked by
// the session it names, or by no session at all.
func beeTestTask(now time.Time, id, session string) Work {
	return Work{WorkID: id, ProjectID: "proj", Kind: string(protocol.WorkKindTask), Title: "Task " + id,
		Status: string(protocol.WorkStatusInProgress), Owner: "workbee", WorkerSessionID: session,
		ParentID: "plan-1", CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-time.Minute)}
}

// TestBeeForOnlyDrawsARunningBeeForATaskItsSessionIsStillWorking proves the map
// tells a task somebody is working on from a row a closed session left behind:
// the bee of a task whose session runs is at work, and a task whose session is
// gone, idle or never named is a bee waiting to be picked up again instead of a
// ghost that keeps coding with nobody behind it.
func TestBeeForOnlyDrawsARunningBeeForATaskItsSessionIsStillWorking(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	sessions := []Session{
		{ID: "sess-live", ProjectID: "proj", Title: "Live worker", Running: true, UpdatedAt: now.Add(-time.Minute)},
		{ID: "sess-idle", ProjectID: "proj", Title: "Idle worker", UpdatedAt: now.Add(-time.Minute)},
	}
	works := []Work{
		beeTestPlan(now),
		beeTestTask(now, "task-live", "sess-live"),
		beeTestTask(now, "task-idle", "sess-idle"),
		beeTestTask(now, "task-ghost", "sess-gone"),
		beeTestTask(now, "task-nameless", ""),
	}
	snap, ok := HexMapWithSessions(works, sessions, "proj", now)
	if !ok {
		t.Fatal("the project maps to nothing")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	tiles := hexMapTiles(t, snap)
	for _, tc := range []struct {
		id   string
		want protocol.WorkBeeStatus
	}{
		{id: "task-live", want: protocol.WorkBeeStatusRunning},
		{id: "task-idle", want: protocol.WorkBeeStatusPaused},
		{id: "task-ghost", want: protocol.WorkBeeStatusPaused},
		{id: "task-nameless", want: protocol.WorkBeeStatusPaused},
	} {
		tile, found := tiles[tc.id]
		if !found {
			t.Fatalf("the task %q has no tile: %+v", tc.id, snap.Tiles)
		}
		if tile.Bee == nil {
			t.Fatalf("the task %q carries no bee", tc.id)
		}
		if tile.Bee.Status != tc.want {
			t.Errorf("task %q bee status = %q, want %q", tc.id, tile.Bee.Status, tc.want)
		}
		if tile.Bee.Name != "workbee" {
			t.Errorf("task %q bee name = %q, want the owner of the task", tc.id, tile.Bee.Name)
		}
	}
	ghost := tiles["task-ghost"]
	if ghost.Bee.Variant != protocol.BeeVisualHaltedGray {
		t.Errorf("a task whose session is gone carries the %q variant, want the halted one", ghost.Bee.Variant)
	}
}

// TestHexMapOfTheTasksAloneDrawsNoRunningBee proves a map built without the
// live sessions of the project never shows a task at work: with no session to
// check, every task that says in progress is one waiting for a session.
func TestHexMapOfTheTasksAloneDrawsNoRunningBee(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	works := []Work{beeTestPlan(now), beeTestTask(now, "task-alone", "sess-live")}
	snap, ok := HexMap(works, "proj", now)
	if !ok {
		t.Fatal("the project maps to nothing")
	}
	tiles := hexMapTiles(t, snap)
	tile, found := tiles["task-alone"]
	if !found || tile.Bee == nil {
		t.Fatalf("the task has no bee: %+v", snap.Tiles)
	}
	if tile.Bee.Status == protocol.WorkBeeStatusRunning {
		t.Fatalf("a task mapped with no live sessions shows a running bee: %+v", *tile.Bee)
	}
	if tile.Bee.Status != protocol.WorkBeeStatusPaused {
		t.Errorf("bee status = %q, want the bee waiting for a session", tile.Bee.Status)
	}
}
