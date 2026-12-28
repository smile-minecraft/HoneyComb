package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestRefreshLoadsTheActiveHexMapOnConnect proves that a phone starting a live
// session reads the active hex map before any update event arrives, including
// the leading and worker bees the Hive tab renders.
func TestRefreshLoadsTheActiveHexMapOnConnect(t *testing.T) {
	gw := newGateway(t)
	want := testPlanSnapshot("project-core", "Companion rollout")
	gw.setHexMap("project-core", want)

	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the initial hex map", func() bool {
		return controller.Hive().Snapshot().PlanID == want.PlanID
	})

	got := controller.Hive().Snapshot()
	if got.ProjectID != want.ProjectID || got.PlanTitle != want.PlanTitle {
		t.Fatalf("Hive().Snapshot() = %+v, want %s of %q", got, want.PlanID, want.PlanTitle)
	}
	if len(got.Tiles) != 2 || len(got.ActiveBees) != 2 {
		t.Fatalf("Hive().Snapshot() tiles = %d, bees = %d, want the lead and worker of the plan", len(got.Tiles), len(got.ActiveBees))
	}
	params := gw.recordedHexMapParams()
	if len(params) == 0 || params[0] != "" {
		t.Fatalf("first activePlanHexMap projectId = %v, want \"\" for the most active project", params)
	}
}

// TestRefreshReadsTheHexMapOfTheSelectedSessionProject proves that once an
// operator opened a conversation, subsequent refetches ask for that project's
// map rather than the project that happens to have changed last.
func TestRefreshReadsTheHexMapOfTheSelectedSessionProject(t *testing.T) {
	gw := newGateway(t)
	core := testPlanSnapshot("project-core", "Core rollout")
	gw.setHexMap("project-core", core)
	gw.setSessions(testSessionIn("project-core", "session-a", "Roses"))
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	runSession(t, sess)
	waitFor(t, "the connection", func() bool { return recorder.connectedCount() == 1 })

	ctx := context.Background()
	if err := sess.Select(ctx, "session-a"); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	other := testPlanSnapshot("project-other", "Other rollout")
	gw.setHexMap("project-other", other)
	if err := sess.Refresh(ctx); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	waitFor(t, "the hex map of the selected project", func() bool {
		return controller.Hive().Snapshot().PlanID == core.PlanID
	})
	params := gw.recordedHexMapParams()
	if last := params[len(params)-1]; last != "project-core" {
		t.Fatalf("last activePlanHexMap projectId = %q, want %q", last, "project-core")
	}
}

// TestRefreshSurvivesMissingOrUnsupportedHexMap proves that a daemon with no
// map yet, or an older daemon without the method, leaves the Hive tab empty
// without breaking the connection, while a refused credential still surfaces.
func TestRefreshSurvivesMissingOrUnsupportedHexMap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*gateway)
	}{
		{name: "no map yet", setup: func(*gateway) {}},
		{name: "older daemon", setup: func(gw *gateway) {
			gw.failRPC(client.MethodActivePlanHexMap, client.CodeMethodNotFound)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw := newGateway(t)
			tc.setup(gw)
			recorder := newRecorder()
			sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
			runSession(t, sess)
			waitFor(t, "the first full refresh", func() bool { return recorder.connectedCount() == 1 })

			if got := controller.Hive().Snapshot().ProjectID; got != "" {
				t.Fatalf("Hive().Snapshot().ProjectID = %q, want no map", got)
			}
			if got := recorder.applyErrorCount(); got != 0 {
				t.Fatalf("apply errors = %d, want none for an empty or unsupported map", got)
			}
		})
	}

	t.Run("refused credential", func(t *testing.T) {
		gw := newGateway(t)
		gw.failRPC(client.MethodActivePlanHexMap, client.CodeUnauthorized)
		sess, _ := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
		if err := sess.Refresh(context.Background()); !errors.Is(err, ErrNeedsPairing) {
			t.Fatalf("Refresh() error = %v, want %v", err, ErrNeedsPairing)
		}
	})
}

// TestHexMapFollowsPlanHexMapUpdatedAndWorkChanged proves the phone applies a
// pushed snapshot right away and pulls one quiet refresh when work.changed
// arrives without a snapshot of its own.
func TestHexMapFollowsPlanHexMapUpdatedAndWorkChanged(t *testing.T) {
	gw := newGateway(t)
	first := testPlanSnapshot("project-core", "Companion rollout")
	gw.setHexMap("project-core", first)
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the initial hex map", func() bool {
		return controller.Hive().Snapshot().PlanID == first.PlanID
	})

	updated := testPlanSnapshot("project-core", "Companion rollout updated")
	updated.UpdatedAt = testTime.Add(time.Minute)
	gw.publish(app.KindPlanHexMapUpdated, updated)
	waitFor(t, "the pushed hex map", func() bool {
		return controller.Hive().Snapshot().PlanTitle == updated.PlanTitle
	})

	rebuilt := testPlanSnapshot("project-core", "Companion rollout rebuilt")
	rebuilt.UpdatedAt = testTime.Add(2 * time.Minute)
	gw.setHexMap("project-core", rebuilt)
	before := gw.countCalls(client.MethodActivePlanHexMap)
	gw.publish(eventWorkChanged, map[string]string{
		"workId": "task-api", "projectId": "project-core", "status": "in_progress",
	})
	waitFor(t, "the hex map re-pulled on work.changed", func() bool {
		return controller.Hive().Snapshot().PlanTitle == rebuilt.PlanTitle
	})
	if got := gw.countCalls(client.MethodActivePlanHexMap); got != before+1 {
		t.Fatalf("activePlanHexMap calls on work.changed = %d, want one more than %d", got, before)
	}

	// A work.changed event that already carries a valid snapshot is applied
	// without another read of the broker.
	carried := testPlanSnapshot("project-core", "Companion rollout carried")
	carried.UpdatedAt = testTime.Add(3 * time.Minute)
	before = gw.countCalls(client.MethodActivePlanHexMap)
	gw.publish(eventWorkChanged, carried)
	waitFor(t, "the snapshot carried on work.changed", func() bool {
		return controller.Hive().Snapshot().PlanTitle == carried.PlanTitle
	})
	if got := gw.countCalls(client.MethodActivePlanHexMap); got != before {
		t.Fatalf("activePlanHexMap calls after a carried snapshot = %d, want %d", got, before)
	}
}

// TestSessionEventsKeepTheHexMapCurrentAcrossProjects proves that selecting a
// conversation of another project, or a session event that moves the selection
// to another project, refreshes the map without waiting for a reconnect.
func TestSessionEventsKeepTheHexMapCurrentAcrossProjects(t *testing.T) {
	gw := newGateway(t)
	core := testPlanSnapshot("project-core", "Core rollout")
	other := testPlanSnapshot("project-other", "Other rollout")
	gw.setHexMap("project-core", core)
	gw.setHexMap("project-other", other)
	gw.setSessions(
		testSessionIn("project-core", "session-a", "Roses"),
		testSessionIn("project-other", "session-b", "Tulips"),
	)
	recorder := newRecorder()
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), recorder.hooks())
	runSession(t, sess)
	waitFor(t, "the connection", func() bool { return recorder.connectedCount() == 1 })

	ctx := context.Background()
	if err := sess.Select(ctx, "session-a"); err != nil {
		t.Fatalf("Select(session-a) error = %v", err)
	}
	waitFor(t, "the hex map of the core project", func() bool {
		return controller.Hive().Snapshot().ProjectID == "project-core"
	})
	if err := sess.Select(ctx, "session-b"); err != nil {
		t.Fatalf("Select(session-b) error = %v", err)
	}
	waitFor(t, "the hex map of the other project", func() bool {
		return controller.Hive().Snapshot().ProjectID == "project-other"
	})

	gw.setSessions(
		testSessionIn("project-core", "session-a", "Roses"),
		testSessionIn("project-core", "session-b", "Tulips"),
	)
	gw.publish(app.KindSessionUpdated, map[string]string{"sessionId": "session-b"})
	waitFor(t, "the core map after session.updated", func() bool {
		return controller.Hive().Snapshot().ProjectID == "project-core"
	})

	gw.setSessions(
		testSessionIn("project-core", "session-a", "Roses"),
		testSessionIn("project-other", "session-b", "Tulips"),
	)
	gw.setState(testState("session-b", client.SessionStatusRunning))
	gw.publish(app.KindSessionState, map[string]string{"sessionId": "session-b"})
	waitFor(t, "the other map after session.state", func() bool {
		return controller.Hive().Snapshot().ProjectID == "project-other"
	})

	if got := controller.Hive().Snapshot().PlanTitle; got != other.PlanTitle {
		t.Fatalf("Hive().Snapshot().PlanTitle = %q, want %q", got, other.PlanTitle)
	}
}
