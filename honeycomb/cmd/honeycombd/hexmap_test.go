package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hexTestTime is the clock of the projection tests.
var hexTestTime = time.Date(2025, time.March, 4, 9, 30, 0, 0, time.UTC)

// hexTestLive answers what the live lookup of the projection reports for the
// sessions it knows.
func hexTestLive(states map[string]agentsession.State) func(string) (agentsession.State, bool) {
	return func(sessionID string) (agentsession.State, bool) {
		state, live := states[sessionID]
		return state, live
	}
}

// hexTileOf finds one tile of a snapshot.
func hexTileOf(t *testing.T, snap protocol.PlanHexMapSnapshot, workID string) protocol.HexTile {
	t.Helper()
	for _, tile := range snap.Tiles {
		if tile.WorkID == workID {
			return tile
		}
	}
	t.Fatalf("the map holds no tile %q, only %+v", workID, snap.Tiles)
	return protocol.HexTile{}
}

// TestProjectHexMapCentresTheLeadConversationAndRingsItsTasksAroundIt is the
// map of a project whose lead handed one task to another agent: the lead sits
// at the centre with what it works with, the task it handed out sits around it
// with its own model and branch, and the task of the plan comes after both.
func TestProjectHexMapCentresTheLeadConversationAndRingsItsTasksAroundIt(t *testing.T) {
	sessions := []client.Session{
		{ID: "sess-lead", ProjectID: "proj-1", Title: "Plan the garden", Agent: "opencode",
			Options: map[string]string{"model": "big-model"}, UpdatedAt: hexTestTime},
		{ID: "sess-water", ProjectID: "proj-1", ParentID: "sess-lead", Title: "Water the roses", Agent: "claude",
			Options:   map[string]string{"model": "small-model"},
			Worktree:  &client.SessionWorktree{Branch: "honeycomb/water-the-roses", Path: "/tmp/never-on-the-map"},
			UpdatedAt: hexTestTime.Add(time.Minute)},
		{ID: "sess-elsewhere", ProjectID: "proj-2", Title: "Another garden"},
	}
	live := hexTestLive(map[string]agentsession.State{
		"sess-lead":  {SessionID: "sess-lead", Status: agentsession.StatusRunning},
		"sess-water": {SessionID: "sess-water", Status: agentsession.StatusRunning},
	})
	works := []engine.Work{
		{WorkID: "plan-1", ProjectID: "proj-1", Kind: string(protocol.WorkKindPlan), Title: "Autumn work", Status: string(protocol.WorkStatusInProgress)},
		{WorkID: "task-1", ProjectID: "proj-1", ParentID: "plan-1", Title: "Rake the leaves", Status: string(protocol.WorkStatusInProgress), Owner: "codex", BranchName: "honeycomb/rake"},
		{WorkID: "task-2", ProjectID: "proj-1", ParentID: "plan-1", Title: "Burn the pile", Status: string(protocol.WorkStatusCancelled)},
		{WorkID: "plan-2", ProjectID: "proj-1", Kind: string(protocol.WorkKindPlan), Title: "Spring work", Status: string(protocol.WorkStatusDone)},
	}

	snap, ok := projectHexMapSnapshot("proj-1", works, sessions, live, hexTestTime)
	if !ok {
		t.Fatal("projectHexMapSnapshot() found no map, want the map of the project")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() error = %v (%+v)", err, snap)
	}
	if snap.ProjectID != "proj-1" || snap.PlanID != "plan-1" || snap.PlanTitle != "Autumn work" {
		t.Fatalf("map = %s of %q, want the plan that is not done", snap.PlanID, snap.PlanTitle)
	}
	if !snap.UpdatedAt.Equal(hexTestTime) {
		t.Errorf("updatedAt = %v, want %v", snap.UpdatedAt, hexTestTime)
	}
	if len(snap.Tiles) != 3 {
		t.Fatalf("the map holds %d tiles, want the two conversations and the one open task", len(snap.Tiles))
	}

	lead := hexTileOf(t, snap, hexSessionTilePrefix+"sess-lead")
	if lead.Coord != (protocol.AxialCoord{}) {
		t.Errorf("the lead sits at %+v, want the centre", lead.Coord)
	}
	if lead.State != protocol.HexTileInProgress || lead.Bee == nil {
		t.Fatalf("the lead tile = %+v, want a working marker", lead)
	}
	if lead.Bee.Role != protocol.RunRoleLead || !lead.Bee.IsLead || lead.Bee.Status != protocol.WorkBeeStatusRunning {
		t.Errorf("the lead marker = %+v, want a running lead", lead.Bee)
	}
	if lead.Bee.Model != "big-model" || lead.Bee.Name != "Plan the garden" {
		t.Errorf("the lead marker = %q on %q, want the model the conversation picked", lead.Bee.Model, lead.Bee.Name)
	}

	task := hexTileOf(t, snap, hexSessionTilePrefix+"sess-water")
	if task.Coord == (protocol.AxialCoord{}) {
		t.Errorf("the task sits at the centre, want it around the lead")
	}
	if task.Bee == nil || task.Bee.Role != protocol.RunRoleWorker || task.Bee.IsLead {
		t.Fatalf("the task marker = %+v, want a worker that is not the lead", task.Bee)
	}
	if task.Bee.Model != "small-model" || task.Bee.BranchName != "honeycomb/water-the-roses" {
		t.Errorf("the task marker = %+v, want its own model and branch", task.Bee)
	}
	if task.Bee.CurrentStep != "Working" || task.Bee.Action != "coding" {
		t.Errorf("the task marker = %q/%q, want a working step", task.Bee.CurrentStep, task.Bee.Action)
	}
	if strings.Contains(task.Bee.BranchName, "/tmp/") {
		t.Errorf("the task marker names a folder: %+v", task.Bee)
	}

	open := hexTileOf(t, snap, "task-1")
	if open.State != protocol.HexTileInProgress || open.Bee == nil || open.Bee.Name != "codex" {
		t.Fatalf("the task tile = %+v, want the one who works it", open)
	}
	if open.Bee.TaskID != "task-1" || open.Bee.Status != protocol.WorkBeeStatusRunning || open.Bee.Role != protocol.RunRoleWorker {
		t.Errorf("the task marker = %+v, want a running worker of this task", open.Bee)
	}
	for _, tile := range snap.Tiles {
		if tile.WorkID == "task-2" {
			t.Error("a cancelled task is on the map, want it left out")
		}
	}
	if len(snap.ActiveBees) != 3 {
		t.Fatalf("the map holds %d active bees, want the three that work", len(snap.ActiveBees))
	}
	payload, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "/tmp/") || strings.Contains(string(payload), `"path"`) {
		t.Errorf("the map names a folder of this computer: %s", payload)
	}
}

// TestProjectHexMapHasNoMapWithoutATaskOrAConversation pins what a project with
// nothing to show answers, so no empty map is stored or published for it.
func TestProjectHexMapHasNoMapWithoutATaskOrAConversation(t *testing.T) {
	sessions := []client.Session{{ID: "sess-elsewhere", ProjectID: "proj-2", Title: "Another garden"}}
	works := []engine.Work{{WorkID: "task-elsewhere", ProjectID: "proj-2", Title: "Water the roses"}}
	if snap, ok := projectHexMapSnapshot("proj-1", works, sessions, nil, hexTestTime); ok {
		t.Fatalf("projectHexMapSnapshot() = %+v, want no map for a project with nothing in it", snap)
	}
	cancelled := []engine.Work{{WorkID: "task-1", ProjectID: "proj-1", Title: "Burn the pile", Status: string(protocol.WorkStatusCancelled), Owner: "codex"}}
	if snap, ok := projectHexMapSnapshot("proj-1", cancelled, nil, nil, hexTestTime); ok {
		t.Fatalf("projectHexMapSnapshot() = %+v, want no map when every task is cancelled", snap)
	}
}

// TestProjectHexMapFallsBackToTheBacklogOfAProjectWithoutAPlan covers the map a
// project shows before it has a plan, and the marker of a task that waits for
// review or is blocked.
func TestProjectHexMapFallsBackToTheBacklogOfAProjectWithoutAPlan(t *testing.T) {
	works := []engine.Work{
		{WorkID: "task-review", ProjectID: "proj-1", Title: "Rake the leaves", Status: string(protocol.WorkStatusReview), Owner: "codex", UpdatedAt: hexTestTime.Add(-time.Minute)},
		{WorkID: "task-blocked", ProjectID: "proj-1", Title: "Burn the pile", Status: string(protocol.WorkStatusBlocked), Owner: "claude"},
		{WorkID: "task-nobody", ProjectID: "proj-1", Title: "Water the roses", Status: string(protocol.WorkStatusOpen)},
	}
	snap, ok := projectHexMapSnapshot("proj-1", works, nil, nil, hexTestTime)
	if !ok {
		t.Fatal("projectHexMapSnapshot() found no map for a project with tasks")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if snap.PlanID != "proj-1-backlog" || snap.PlanTitle != "Project backlog" {
		t.Fatalf("map = %s of %q, want the backlog of the project", snap.PlanID, snap.PlanTitle)
	}
	review := hexTileOf(t, snap, "task-review")
	if review.State != protocol.HexTileReview || review.Bee == nil {
		t.Fatalf("the reviewed tile = %+v, want a reviewer on it", review)
	}
	if review.Bee.Role != protocol.RunRoleReviewer || review.Bee.Variant != protocol.BeeVisualReviewerBlue || review.Bee.Status != protocol.WorkBeeStatusReviewing {
		t.Errorf("the reviewer marker = %+v, want a reviewing reviewer", review.Bee)
	}
	blocked := hexTileOf(t, snap, "task-blocked")
	if blocked.State != protocol.HexTileBlocked || blocked.Bee == nil || blocked.Bee.Variant != protocol.BeeVisualHaltedGray {
		t.Fatalf("the blocked tile = %+v, want a halted marker", blocked)
	}
	bare := hexTileOf(t, snap, "task-nobody")
	if bare.State != protocol.HexTileOpen || bare.Bee != nil {
		t.Errorf("the unowned tile = %+v, want no marker at all", bare)
	}
	if len(snap.ActiveBees) != 2 {
		t.Errorf("the map holds %d active bees, want the two that are not idle", len(snap.ActiveBees))
	}
}

// TestProjectHexMapShowsAConversationThatWaitsForTheUser covers the state of a
// conversation that asked a question, and of one whose agent is gone.
func TestProjectHexMapShowsAConversationThatWaitsForTheUser(t *testing.T) {
	sessions := []client.Session{{ID: "sess-lead", ProjectID: "proj-1", Title: "Plan the garden", Agent: "opencode"}}
	live := hexTestLive(map[string]agentsession.State{
		"sess-lead": {SessionID: "sess-lead", Status: agentsession.StatusAwaitingPermission},
	})
	snap, ok := projectHexMapSnapshot("proj-1", nil, sessions, live, hexTestTime)
	if !ok {
		t.Fatal("projectHexMapSnapshot() found no map for a project with a conversation")
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	lead := hexTileOf(t, snap, hexSessionTilePrefix+"sess-lead")
	if lead.State != protocol.HexTileBlocked || lead.Bee == nil {
		t.Fatalf("the waiting tile = %+v, want it blocked", lead)
	}
	if lead.Bee.Status != protocol.WorkBeeStatusPaused || lead.Bee.Variant != protocol.BeeVisualHaltedGray {
		t.Errorf("the waiting marker = %+v, want a paused bee that needs attention", lead.Bee)
	}
	if lead.Bee.Model != "opencode" {
		t.Errorf("the marker model = %q, want the agent while the conversation picked none", lead.Bee.Model)
	}

	// Without a live agent the record of the conversation decides, so a session
	// that is running still shows as working.
	running := []client.Session{{ID: "sess-lead", ProjectID: "proj-1", Title: "Plan the garden", Agent: "opencode", Running: true}}
	snap, ok = projectHexMapSnapshot("proj-1", nil, running, nil, hexTestTime)
	if !ok {
		t.Fatal("projectHexMapSnapshot() found no map of a running conversation")
	}
	if tile := hexTileOf(t, snap, hexSessionTilePrefix+"sess-lead"); tile.State != protocol.HexTileInProgress || tile.Bee == nil || tile.Bee.Status != protocol.WorkBeeStatusRunning {
		t.Errorf("the running tile = %+v, want a working marker", tile)
	}
}

// hexMapCall reads the map of one project off the local socket, the way a
// shell reads it: by project, or the map that changed last when it names none.
func hexMapCall(t *testing.T, started *testDaemon, projectID string) (protocol.PlanHexMapSnapshot, error) {
	t.Helper()
	params := map[string]string{}
	if projectID != "" {
		params["projectId"] = projectID
	}
	raw, err := started.client.Call(testContext(t), client.MethodActivePlanHexMap, params)
	if err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	var snap protocol.PlanHexMapSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	return snap, nil
}

// waitForHexMap waits for the map of one project to reach the read models the
// way a shell reads it, and reports the map it found.
func waitForHexMap(t *testing.T, started *testDaemon, projectID string, want func(protocol.PlanHexMapSnapshot) bool) protocol.PlanHexMapSnapshot {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		last, lastErr := hexMapCall(t, started, projectID)
		if lastErr == nil && want(last) {
			return last
		}
		if time.Now().After(deadline) {
			last, lastErr := hexMapCall(t, started, projectID)
			t.Fatalf("the hex map of %s never arrived: %v (%+v)", projectID, lastErr, last)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWorkWritesMoveTheHexMapOfTheirProject follows one task from the moment it
// is created to the moment it is reviewed: every write stores the map of the
// project in the read models and publishes it on the event stream.
func TestWorkWritesMoveTheHexMapOfTheirProject(t *testing.T) {
	started := startTestDaemon(t, nil)
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Studio", "rootPath": t.TempDir()}, &project)

	var work engine.Work
	call(t, started, client.MethodWorkCreate, map[string]string{"projectId": project.ID, "title": "Ship the gateway"}, &work)
	snap := waitForHexMap(t, started, project.ID, func(snap protocol.PlanHexMapSnapshot) bool {
		return len(snap.Tiles) == 1 && snap.Tiles[0].WorkID == work.WorkID && snap.Tiles[0].State == protocol.HexTileOpen
	})
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() error = %v (%+v)", err, snap)
	}
	if snap.PlanID != project.ID+hexBacklogSuffix || snap.PlanTitle != hexBacklogTitle {
		t.Fatalf("map = %s of %q, want the backlog of the project", snap.PlanID, snap.PlanTitle)
	}

	call(t, started, client.MethodWorkUpdate, map[string]any{
		"workId": work.WorkID, "expectedVersion": work.Version,
		"status": string(protocol.WorkStatusInProgress), "owner": "codex",
	}, &work)
	working := waitForHexMap(t, started, project.ID, func(snap protocol.PlanHexMapSnapshot) bool {
		return len(snap.Tiles) == 1 && snap.Tiles[0].State == protocol.HexTileInProgress && snap.Tiles[0].Bee != nil
	})
	if bee := working.Tiles[0].Bee; bee.Name != "codex" || bee.Role != protocol.RunRoleWorker || bee.Status != protocol.WorkBeeStatusRunning {
		t.Fatalf("the marker = %+v, want the worker of the task", bee)
	}

	call(t, started, client.MethodWorkUpdate, map[string]any{
		"workId": work.WorkID, "expectedVersion": work.Version,
		"status": string(protocol.WorkStatusBlocked),
	}, &work)
	moved := waitForHexMap(t, started, project.ID, func(snap protocol.PlanHexMapSnapshot) bool {
		return len(snap.Tiles) == 1 && snap.Tiles[0].State == protocol.HexTileBlocked && snap.Tiles[0].Bee != nil
	})
	if bee := moved.Tiles[0].Bee; bee.Name != "codex" || bee.Variant != protocol.BeeVisualHaltedGray || bee.Status != protocol.WorkBeeStatusBlocked {
		t.Fatalf("the marker = %+v, want the halted marker of the task that is blocked", bee)
	}
	if len(moved.ActiveBees) != 1 || moved.ActiveBees[0].TaskID != work.WorkID {
		t.Fatalf("the active bees = %+v, want the one that is halted", moved.ActiveBees)
	}

	types := eventTypes(t, started, 0)
	if !containsType(types, eventPlanHexMapUpdated) {
		t.Fatalf("events = %v, want %s among them", types, eventPlanHexMapUpdated)
	}

	// A shell that names no project reads the map that changed last.
	var latest protocol.PlanHexMapSnapshot
	call(t, started, client.MethodActivePlanHexMap, map[string]string{}, &latest)
	if latest.ProjectID != project.ID || latest.PlanID != moved.PlanID {
		t.Fatalf("the latest map = %+v, want the one of %s", latest, project.ID)
	}
	if _, err := hexMapCall(t, started, "proj-gone"); rpcCode(err) != codeNotFound {
		t.Fatalf("the map of an unknown project = %v, want not found", err)
	}
}

// TestAPairedDeviceReadsTheHexMapOfTheActiveProject covers the read a phone
// makes when it connects: the map of one project, the map that changed last,
// and no folder of this computer in either.
func TestAPairedDeviceReadsTheHexMapOfTheActiveProject(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	root := projectFolder(t, "garden")
	var project engine.Project
	raw, err := h.local.Call(testContext(t), client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	var work engine.Work
	raw, err = h.local.Call(testContext(t), client.MethodWorkCreate, map[string]string{"projectId": project.ID, "title": "Rake the leaves"})
	if err != nil {
		t.Fatalf("work.create error = %v", err)
	}
	if err := json.Unmarshal(raw, &work); err != nil {
		t.Fatal(err)
	}
	_, remote := h.pair("phone")

	deadline := time.Now().Add(testTimeout)
	var snap protocol.PlanHexMapSnapshot
	for {
		snap, err = remote.ActivePlanHexMap(testContext(t), project.ID)
		if err == nil && len(snap.Tiles) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the phone never read the map of the project: %v (%+v)", err, snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap.Tiles[0].WorkID != work.WorkID || snap.ProjectID != project.ID {
		t.Fatalf("the map = %+v, want the task of the garden", snap)
	}
	latest, err := remote.ActivePlanHexMap(testContext(t), "")
	if err != nil {
		t.Fatalf("ActivePlanHexMap() error = %v", err)
	}
	if latest.ProjectID != project.ID {
		t.Fatalf("the latest map = %+v, want the one of %s", latest, project.ID)
	}
	payload, err := json.Marshal(latest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), root) || strings.Contains(string(payload), `"path"`) {
		t.Errorf("the map names the folder of the project: %s", payload)
	}
}

// TestDispatchMarksTheHandedOutTaskOnTheHexMapOfItsProject follows work an agent
// handed to another agent: the lead stays at the centre of the map, the task it
// gave out rings around it with its own model, and both move when the task is
// stopped.
func TestDispatchMarksTheHandedOutTaskOnTheHexMapOfItsProject(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	started := parent.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: "still", Model: "big"})
	child, ok := d.listed(started.TaskID)
	if !ok {
		t.Fatalf("the task %s is no conversation of the project", started.TaskID)
	}
	snap := waitForHexMap(t, d.testDaemon, d.project.ID, func(snap protocol.PlanHexMapSnapshot) bool {
		for _, tile := range snap.Tiles {
			if tile.WorkID == hexSessionTilePrefix+child.ID {
				return true
			}
		}
		return false
	})
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() error = %v (%+v)", err, snap)
	}
	if len(snap.Tiles) != 2 {
		t.Fatalf("the map holds %d tiles, want the lead and the task it handed out", len(snap.Tiles))
	}
	lead := hexTileOf(t, snap, hexSessionTilePrefix+parent.session.ID)
	if lead.Coord != (protocol.AxialCoord{}) || lead.Bee == nil || lead.Bee.Role != protocol.RunRoleLead {
		t.Fatalf("the lead tile = %+v, want the lead at the centre", lead)
	}
	task := hexTileOf(t, snap, hexSessionTilePrefix+child.ID)
	if task.Coord == (protocol.AxialCoord{}) {
		t.Error("the task sits at the centre, want it around the lead")
	}
	if task.Bee == nil || task.Bee.Role != protocol.RunRoleWorker || task.Bee.Model != "big" || task.Bee.IsLead {
		t.Fatalf("the task marker = %+v, want a worker with the model it was given", task.Bee)
	}

	parent.task(methodDispatchStop, dispatchParams{TaskID: child.ID})
	resting := waitForHexMap(t, d.testDaemon, d.project.ID, func(snap protocol.PlanHexMapSnapshot) bool {
		for _, tile := range snap.Tiles {
			if tile.WorkID == hexSessionTilePrefix+child.ID {
				return tile.State != protocol.HexTileInProgress
			}
		}
		return false
	})
	if rested := hexTileOf(t, resting, hexSessionTilePrefix+child.ID); rested.Bee != nil && rested.Bee.Status == protocol.WorkBeeStatusRunning {
		t.Errorf("the stopped task = %+v, want it resting", rested.Bee)
	}
	for _, bee := range resting.ActiveBees {
		if bee.TaskID == hexSessionTilePrefix+child.ID {
			t.Errorf("the stopped task is still an active bee: %+v", bee)
		}
	}
}
