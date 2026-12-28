package daemonlink

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hexMapSessionFixture is one project with a running main session, a worker and
// a reviewer its agent dispatched, an idle session of its own and a session of
// another project that the map must not show.
func hexMapSessionFixture(now time.Time) []Session {
	return []Session{
		{ID: "lead", ProjectID: "proj", Title: "Lead session", Agent: "gemini", Running: true,
			Options:   map[string]string{"model": "gemini-4-hydrogen"},
			CreatedAt: now.Add(-8 * time.Minute), UpdatedAt: now.Add(-time.Minute)},
		{ID: "worker", ProjectID: "proj", Title: "Subagent work", Agent: "codex", ParentID: "lead", Running: true,
			Options:   map[string]string{"model": "gpt-5.3-codex"},
			Worktree:  &SessionWorktree{Path: "/tmp/worker", Branch: "feat/worker"},
			CreatedAt: now.Add(-7 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)},
		{ID: "reviewer", ProjectID: "proj", Title: "Review the diff", Agent: "claude", ParentID: "lead", Running: true,
			CreatedAt: now.Add(-6 * time.Minute), UpdatedAt: now.Add(-3 * time.Minute)},
		{ID: "idle", ProjectID: "proj", Title: "Idle session", Agent: "claude",
			CreatedAt: now.Add(-5 * time.Minute), UpdatedAt: now.Add(-4 * time.Minute)},
		{ID: "elsewhere", ProjectID: "other", Title: "Another project", Agent: "claude", Running: true,
			CreatedAt: now.Add(-4 * time.Minute), UpdatedAt: now.Add(-time.Minute)},
	}
}

// hexMapTiles indexes the tiles of one snapshot by work id.
func hexMapTiles(t *testing.T, snap protocol.PlanHexMapSnapshot) map[string]protocol.HexTile {
	t.Helper()
	tiles := make(map[string]protocol.HexTile, len(snap.Tiles))
	for _, tile := range snap.Tiles {
		if _, seen := tiles[tile.WorkID]; seen {
			t.Fatalf("the map carries the tile %q twice", tile.WorkID)
		}
		tiles[tile.WorkID] = tile
	}
	return tiles
}

// TestHexMapWithSessionsCentersTheMainSessionAndRingsItsWorkers proves the live
// sessions of one project reach the map: the main session leads from the middle
// with the model it runs, the sessions its agent dispatched ring it as workers
// and reviewers with their own model and branch, and a session of another
// project stays off the map.
func TestHexMapWithSessionsCentersTheMainSessionAndRingsItsWorkers(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	snap, ok := HexMapWithSessions(nil, hexMapSessionFixture(now), "proj", now)
	if !ok {
		t.Fatal("a project of live sessions maps to nothing")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(snap.Tiles) != 4 {
		t.Fatalf("tiles = %d, want the four sessions of the project", len(snap.Tiles))
	}
	tiles := hexMapTiles(t, snap)
	lead, ok := tiles[sessionWorkPrefix+"lead"]
	if !ok {
		t.Fatalf("the main session has no tile: %+v", snap.Tiles)
	}
	if lead.Coord != (protocol.AxialCoord{}) {
		t.Errorf("main session coord = %+v, want the middle of the map", lead.Coord)
	}
	if lead.State != protocol.HexTileInProgress {
		t.Errorf("main session state = %q, want in progress", lead.State)
	}
	if lead.Bee == nil {
		t.Fatal("the main session carries no bee")
	}
	if lead.Bee.Role != protocol.RunRoleLead || !lead.Bee.IsLead {
		t.Errorf("main session bee = %+v, want the lead", *lead.Bee)
	}
	if lead.Bee.Model != "gemini-4-hydrogen" {
		t.Errorf("main session model = %q, want the model the session runs", lead.Bee.Model)
	}
	if lead.Bee.Status != protocol.WorkBeeStatusRunning {
		t.Errorf("main session status = %q, want running", lead.Bee.Status)
	}

	worker := tiles[sessionWorkPrefix+"worker"]
	if worker.Coord == (protocol.AxialCoord{}) {
		t.Error("the dispatched session sits in the middle of the map")
	}
	if worker.Bee == nil {
		t.Fatal("the dispatched session carries no bee")
	}
	if worker.Bee.Role != protocol.RunRoleWorker {
		t.Errorf("dispatched session role = %q, want worker", worker.Bee.Role)
	}
	if worker.Bee.Model != "gpt-5.3-codex" {
		t.Errorf("dispatched session model = %q, want the model of its options", worker.Bee.Model)
	}
	if worker.Bee.BranchName != "feat/worker" {
		t.Errorf("dispatched session branch = %q, want the branch of its working copy", worker.Bee.BranchName)
	}
	if worker.Bee.Status != protocol.WorkBeeStatusRunning {
		t.Errorf("dispatched session status = %q, want running", worker.Bee.Status)
	}

	reviewer := tiles[sessionWorkPrefix+"reviewer"]
	if reviewer.Bee == nil || reviewer.Bee.Role != protocol.RunRoleReviewer {
		t.Fatalf("the review session = %+v, want a reviewer bee", reviewer.Bee)
	}
	if reviewer.Bee.Variant != protocol.BeeVisualReviewerBlue || reviewer.Bee.Status != protocol.WorkBeeStatusReviewing {
		t.Errorf("review session bee = %+v, want a reviewing reviewer", *reviewer.Bee)
	}
	if reviewer.Bee.Model != "claude" {
		t.Errorf("review session model = %q, want the agent of the session when no model was picked", reviewer.Bee.Model)
	}

	idle := tiles[sessionWorkPrefix+"idle"]
	if idle.State != protocol.HexTileOpen || idle.Bee == nil || idle.Bee.Status != protocol.WorkBeeStatusIdle {
		t.Errorf("idle session tile = %+v, want an idle bee on an open tile", idle)
	}
	if _, leaked := tiles[sessionWorkPrefix+"elsewhere"]; leaked {
		t.Error("a session of another project reached the map")
	}
}

// TestHexMapWithSessionsPrefersTheRunningTopLevelSessionAsLead proves the
// middle of the map is the session the person is talking to: a running main
// session leads over a newer idle one, and a dispatched session never leads
// while the project has a main session.
func TestHexMapWithSessionsPrefersTheRunningTopLevelSessionAsLead(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	sessions := []Session{
		{ID: "idle-main", ProjectID: "proj", Title: "Idle main", UpdatedAt: now.Add(-time.Minute)},
		{ID: "busy-main", ProjectID: "proj", Title: "Busy main", Running: true, UpdatedAt: now.Add(-30 * time.Minute)},
		{ID: "busy-child", ProjectID: "proj", Title: "Busy child", ParentID: "busy-main", Running: true, UpdatedAt: now},
	}
	snap, ok := HexMapWithSessions(nil, sessions, "proj", now)
	if !ok {
		t.Fatal("the sessions map to nothing")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.Tiles[0].WorkID != sessionWorkPrefix+"busy-main" {
		t.Fatalf("the map leads with %q, want the running main session", snap.Tiles[0].WorkID)
	}
	if snap.Tiles[0].Coord != (protocol.AxialCoord{}) {
		t.Errorf("the lead coord = %+v, want the middle of the map", snap.Tiles[0].Coord)
	}
	tiles := hexMapTiles(t, snap)
	if tiles[sessionWorkPrefix+"busy-child"].Bee.Role != protocol.RunRoleWorker {
		t.Error("a dispatched session leads the map over the main session")
	}
}

// TestHexMapWithSessionsCarriesThePlanTasksBesideTheSessions proves the map
// shows the conversation and the plan at once: the sessions take the middle and
// the first ring, the tasks of the active plan fill the tiles around them, and
// no two tiles share a coordinate or a work id.
func TestHexMapWithSessionsCarriesThePlanTasksBesideTheSessions(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	works := []Work{
		{WorkID: "plan-1", ProjectID: "proj", Kind: string(protocol.WorkKindPlan), Title: "Studio map",
			Status: string(protocol.WorkStatusInProgress), CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
		{WorkID: "task-1", ProjectID: "proj", Kind: string(protocol.WorkKindTask), Title: "Wire the board",
			Status: string(protocol.WorkStatusInProgress), Owner: "workbee", ParentID: "plan-1",
			BranchName: "feat/board", CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)},
		{WorkID: "task-2", ProjectID: "proj", Kind: string(protocol.WorkKindTask), Title: "Cover the map",
			Status: string(protocol.WorkStatusOpen), ParentID: "plan-1",
			CreatedAt: now.Add(-20 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)},
	}
	sessions := []Session{
		{ID: "lead", ProjectID: "proj", Title: "Lead session", Running: true, UpdatedAt: now.Add(-time.Minute)},
		{ID: "worker", ProjectID: "proj", Title: "Subagent work", ParentID: "lead", Running: true, UpdatedAt: now.Add(-2 * time.Minute)},
	}
	snap, ok := HexMapWithSessions(works, sessions, "proj", now)
	if !ok {
		t.Fatal("the project maps to nothing")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.PlanID != "plan-1" || snap.PlanTitle != "Studio map" {
		t.Errorf("plan = %q %q, want the active plan of the project", snap.PlanID, snap.PlanTitle)
	}
	if len(snap.Tiles) != 4 {
		t.Fatalf("tiles = %d, want the two sessions and the two tasks of the plan", len(snap.Tiles))
	}
	tiles := hexMapTiles(t, snap)
	if tiles[sessionWorkPrefix+"lead"].Coord != (protocol.AxialCoord{}) {
		t.Error("the tasks pushed the main session off the middle of the map")
	}
	task := tiles["task-1"]
	if task.Coord == (protocol.AxialCoord{}) {
		t.Error("the task took the middle the main session leads from")
	}
	if task.ShortTitle != "Wire the board" || task.State != protocol.HexTileInProgress {
		t.Errorf("task tile = %+v, want the task in progress", task)
	}
	if task.Bee == nil || task.Bee.Name != "workbee" || task.Bee.BranchName != "feat/board" {
		t.Errorf("task bee = %+v, want the owner of the task", task.Bee)
	}
	if _, ok := tiles["task-2"]; !ok {
		t.Error("the open task of the plan has no tile")
	}
}

// TestHexMapKeepsThePlanMapOfTheTasksAlone proves the map of the tasks keeps
// its own reading: without sessions HexMap maps the plan exactly as
// HexMapWithSessions does with none.
func TestHexMapKeepsThePlanMapOfTheTasksAlone(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	works := []Work{
		{WorkID: "task-1", ProjectID: "proj", Kind: string(protocol.WorkKindTask), Title: "Wire the board",
			Status: string(protocol.WorkStatusOpen), CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
	}
	alone, ok := HexMap(works, "proj", now)
	if !ok {
		t.Fatal("the backlog maps to nothing")
	}
	withNone, ok := HexMapWithSessions(works, nil, "proj", now)
	if !ok {
		t.Fatal("the backlog maps to nothing beside no sessions")
	}
	if len(alone.Tiles) != len(withNone.Tiles) {
		t.Fatalf("tiles = %d, want %d", len(alone.Tiles), len(withNone.Tiles))
	}
	for i := range alone.Tiles {
		if alone.Tiles[i].Coord != withNone.Tiles[i].Coord || alone.Tiles[i].WorkID != withNone.Tiles[i].WorkID {
			t.Errorf("tile %d = %+v, want %+v", i, withNone.Tiles[i], alone.Tiles[i])
		}
	}
	if alone.PlanID != withNone.PlanID || alone.PlanTitle != withNone.PlanTitle {
		t.Errorf("plan = %q %q, want %q %q", withNone.PlanID, withNone.PlanTitle, alone.PlanID, alone.PlanTitle)
	}
}
