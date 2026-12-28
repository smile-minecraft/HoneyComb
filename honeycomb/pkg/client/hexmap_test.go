package client

import (
	"context"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hexTestPlan builds the smallest map of one project.
func hexTestPlan(projectID, planID, title string) protocol.PlanHexMapSnapshot {
	return protocol.PlanHexMapSnapshot{
		ProjectID: projectID,
		PlanID:    planID,
		PlanTitle: title,
		Tiles: []protocol.HexTile{{
			Coord:      protocol.AxialCoord{Q: 0, R: 0},
			WorkID:     planID + "-task",
			ShortTitle: "Ship the gateway",
			State:      protocol.HexTileInProgress,
		}},
		UpdatedAt: testTime,
	}
}

// TestActivePlanHexMapReadsTheMapOfOneProjectAndOfTheOneThatChangedLast covers
// the read a shell makes before it follows the event stream: the map of one
// project, the map that changed last when it names none, and a not found answer
// for a project that has no map yet.
func TestActivePlanHexMapReadsTheMapOfOneProjectAndOfTheOneThatChangedLast(t *testing.T) {
	ts := newTestServer(t)
	api := newLoopbackClient(t, ts.server.Handler())
	ctx := context.Background()

	if _, err := api.ActivePlanHexMap(ctx, "proj-a"); err == nil {
		t.Fatal("ActivePlanHexMap() on an empty store = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
	for _, snap := range []protocol.PlanHexMapSnapshot{
		hexTestPlan("proj-a", "plan-a", "Autumn work"),
		hexTestPlan("proj-b", "plan-b", "Spring work"),
	} {
		if err := ts.readModels.SetPlanHexMap(snap); err != nil {
			t.Fatalf("SetPlanHexMap(%s) error = %v", snap.PlanID, err)
		}
	}

	byProject, err := api.ActivePlanHexMap(ctx, "proj-a")
	if err != nil {
		t.Fatalf("ActivePlanHexMap(proj-a) error = %v", err)
	}
	if byProject.PlanID != "plan-a" || byProject.ProjectID != "proj-a" || byProject.PlanTitle != "Autumn work" {
		t.Fatalf("ActivePlanHexMap(proj-a) = %+v, want the map of that project", byProject)
	}
	if len(byProject.Tiles) != 1 || byProject.Tiles[0].WorkID != "plan-a-task" {
		t.Fatalf("ActivePlanHexMap(proj-a) tiles = %+v, want the task of the plan", byProject.Tiles)
	}
	latest, err := api.ActivePlanHexMap(ctx, "")
	if err != nil {
		t.Fatalf("ActivePlanHexMap() error = %v", err)
	}
	if latest.PlanID != "plan-b" || latest.ProjectID != "proj-b" {
		t.Fatalf("ActivePlanHexMap() = %+v, want the map that changed last", latest)
	}
	if _, err := api.ActivePlanHexMap(ctx, "proj-gone"); err == nil {
		t.Fatal("ActivePlanHexMap(proj-gone) = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
}

// TestAPairedDeviceMayReadTheHexMapOfAProject pins that following the map of a
// project is part of what a paired device may do.
func TestAPairedDeviceMayReadTheHexMapOfAProject(t *testing.T) {
	for _, method := range PairedDeviceMethods() {
		if method == MethodActivePlanHexMap {
			return
		}
	}
	t.Fatalf("PairedDeviceMethods() = %v, want %q among them", PairedDeviceMethods(), MethodActivePlanHexMap)
}
