package gateway

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func testBadge() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 2,
		ByDomain:    map[string]int64{"dom_work": 5},
		ByProject:   map[string]int64{"prj_honeycomb": 4},
		ByChannel:   map[string]int64{"ch_reviews": 3},
		HasAlert:    true,
		UpdatedAt:   time.Now().UTC(),
	}
}

func testUsage() protocol.UsageAndContextSnapshot {
	return protocol.UsageAndContextSnapshot{
		SessionID: "session-1",
		ProjectID: "prj_honeycomb",
		Context: protocol.ContextThreshold{
			UsedTokens: 42000,
			MaxTokens:  200000,
			Percent:    21,
		},
		UpdatedAt: time.Now().UTC(),
	}
}

func testPlan() protocol.PlanHexMapSnapshot {
	bee := protocol.WorkBeeInstance{
		RunID:   "run_1",
		Name:    "bee-1",
		Role:    protocol.RunRoleWorker,
		Variant: protocol.BeeVisualWorkerAmber,
		Status:  protocol.WorkBeeStatusRunning,
	}
	tile := protocol.HexTile{
		Coord:      protocol.AxialCoord{Q: 1, R: -1},
		WorkID:     "wrk_item",
		ShortTitle: "Gateway",
		State:      protocol.HexTileInProgress,
		Bee:        &bee,
	}
	return protocol.PlanHexMapSnapshot{
		ProjectID:  "prj_honeycomb",
		PlanID:     "wrk_plan",
		PlanTitle:  "gateway",
		Tiles:      []protocol.HexTile{tile},
		ActiveBees: []protocol.WorkBeeInstance{bee},
		UpdatedAt:  time.Now().UTC(),
	}
}

func TestReadModelsUpdateAndValidate(t *testing.T) {
	store := NewReadModelStore()
	if _, ok := store.NotificationBadge(); ok {
		t.Fatalf("empty store returned a badge")
	}

	if err := store.SetNotificationBadge(testBadge()); err != nil {
		t.Fatalf("set badge: %v", err)
	}
	badge, ok := store.NotificationBadge()
	if !ok {
		t.Fatalf("badge missing after set")
	}
	if err := badge.Validate(); err != nil {
		t.Fatalf("stored badge invalid: %v", err)
	}
	if badge.TotalUnread != 7 || badge.ByProject["prj_honeycomb"] != 4 {
		t.Fatalf("badge = %+v", badge)
	}
	// Mutating the returned copy must not corrupt stored state.
	badge.ByProject["prj_honeycomb"] = 999
	again, _ := store.NotificationBadge()
	if again.ByProject["prj_honeycomb"] != 4 {
		t.Fatalf("stored badge mutated through returned copy: %+v", again)
	}

	if err := store.SetUsageSnapshot(testUsage()); err != nil {
		t.Fatalf("set usage: %v", err)
	}
	usage, ok := store.UsageSnapshot("session-1")
	if !ok || usage.Validate() != nil {
		t.Fatalf("usage = %+v ok=%v err=%v", usage, ok, usage.Validate())
	}

	if err := store.SetPlanHexMap(testPlan()); err != nil {
		t.Fatalf("set plan: %v", err)
	}
	plan, ok := store.PlanHexMap("wrk_plan")
	if !ok || plan.Validate() != nil {
		t.Fatalf("plan = %+v ok=%v err=%v", plan, ok, plan.Validate())
	}
	if len(plan.Tiles) != 1 || plan.Tiles[0].Bee == nil || plan.Tiles[0].Bee.Name != "bee-1" {
		t.Fatalf("plan tiles = %+v", plan.Tiles)
	}
}

func TestReadModelsRejectInvalidAndApplyEvents(t *testing.T) {
	store := NewReadModelStore()

	bad := testBadge()
	bad.TotalUnread = -1
	if err := store.SetNotificationBadge(bad); err == nil {
		t.Fatalf("negative unread accepted")
	}
	if _, ok := store.NotificationBadge(); ok {
		t.Fatalf("invalid badge was stored")
	}

	badge := testBadge()
	if err := store.Apply(ReadModelEvent{Kind: EventKindNotificationBadge, Badge: &badge}); err != nil {
		t.Fatalf("apply badge: %v", err)
	}
	usage := testUsage()
	if err := store.Apply(ReadModelEvent{Kind: EventKindUsageSnapshot, Usage: &usage}); err != nil {
		t.Fatalf("apply usage: %v", err)
	}
	plan := testPlan()
	if err := store.Apply(ReadModelEvent{Kind: EventKindPlanHexMap, Plan: &plan}); err != nil {
		t.Fatalf("apply plan: %v", err)
	}
	if err := store.Apply(ReadModelEvent{Kind: "bogus"}); err == nil {
		t.Fatalf("unknown event kind accepted")
	}
	if err := store.Apply(ReadModelEvent{Kind: EventKindNotificationBadge}); err == nil {
		t.Fatalf("badge event without payload accepted")
	}
}

// planForProject builds the map of one project out of the shared fixture.
func planForProject(projectID, planID string) protocol.PlanHexMapSnapshot {
	snap := testPlan()
	snap.ProjectID = projectID
	snap.PlanID = planID
	return snap
}

// TestActivePlanHexMapReadsOneProjectAndTheOneThatChangedLast pins the two
// reads a shell makes when it connects: the map of one project, and the map of
// whichever project was stored last when it names none. The read by plan id
// keeps answering for every plan it was ever given.
func TestActivePlanHexMapReadsOneProjectAndTheOneThatChangedLast(t *testing.T) {
	store := NewReadModelStore()
	if _, ok := store.ActivePlanHexMap(""); ok {
		t.Fatal("ActivePlanHexMap() on an empty store = true, want no map")
	}
	if _, ok := store.ActivePlanHexMap("prj_a"); ok {
		t.Fatal("ActivePlanHexMap(prj_a) on an empty store = true, want no map")
	}
	first := planForProject("prj_a", "wrk_plan_a")
	second := planForProject("prj_b", "wrk_plan_b")
	if err := store.SetPlanHexMap(first); err != nil {
		t.Fatalf("SetPlanHexMap(prj_a) error = %v", err)
	}
	if err := store.SetPlanHexMap(second); err != nil {
		t.Fatalf("SetPlanHexMap(prj_b) error = %v", err)
	}

	byProject, ok := store.ActivePlanHexMap("prj_a")
	if !ok || byProject.PlanID != "wrk_plan_a" || byProject.ProjectID != "prj_a" {
		t.Fatalf("ActivePlanHexMap(prj_a) = %+v, want the map of that project", byProject)
	}
	latest, ok := store.ActivePlanHexMap("")
	if !ok || latest.PlanID != "wrk_plan_b" {
		t.Fatalf("ActivePlanHexMap() = %+v, want the map that changed last", latest)
	}

	// A newer map of the first project takes over both answers.
	newer := planForProject("prj_a", "wrk_plan_a2")
	if err := store.SetPlanHexMap(newer); err != nil {
		t.Fatalf("SetPlanHexMap(prj_a again) error = %v", err)
	}
	if latest, ok = store.ActivePlanHexMap(""); !ok || latest.PlanID != "wrk_plan_a2" {
		t.Fatalf("ActivePlanHexMap() = %+v, want the newest map of any project", latest)
	}
	if byProject, ok = store.ActivePlanHexMap("prj_a"); !ok || byProject.PlanID != "wrk_plan_a2" {
		t.Fatalf("ActivePlanHexMap(prj_a) = %+v, want the newest map of that project", byProject)
	}
	if byPlan, ok := store.PlanHexMap("wrk_plan_a"); !ok || byPlan.PlanID != "wrk_plan_a" {
		t.Fatalf("PlanHexMap(wrk_plan_a) = %+v, want the map of that plan", byPlan)
	}

	// What a reader gets is its own copy.
	byProject.PlanTitle = "changed"
	if again, _ := store.ActivePlanHexMap("prj_a"); again.PlanTitle != "gateway" {
		t.Fatalf("the store followed the map a reader changed: %+v", again)
	}
}

func TestReadModelsConcurrentAccess(t *testing.T) {
	store := NewReadModelStore()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = store.SetNotificationBadge(testBadge())
				_, _ = store.NotificationBadge()
				_ = store.SetUsageSnapshot(testUsage())
				_, _ = store.UsageSnapshot("session-1")
				_ = store.SetPlanHexMap(testPlan())
				_, _ = store.PlanHexMap("wrk_plan")
			}
		}(i)
	}
	wg.Wait()
	if err := func() error {
		b, _ := store.NotificationBadge()
		return b.Validate()
	}(); err != nil {
		t.Fatalf("final badge invalid: %v", errors.Join(err))
	}
}
