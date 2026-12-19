package mobileui

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Phone sized tester window, in DIPs.
const (
	phoneWidth  = 390
	phoneHeight = 844
)

// testTime is the fixed timestamp of the fixtures.
var testTime = time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)

// testClock is a movable clock for the kill switch window.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock { return &testClock{now: testTime} }

// Now returns the current test time.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeDiffs is a DiffSource that answers from memory.
type fakeDiffs struct {
	mu    sync.Mutex
	text  string
	err   error
	asked []string
}

// FetchDiff returns the canned diff text or error.
func (f *fakeDiffs) FetchDiff(_ context.Context, rawURL string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, rawURL)
	return f.text, f.err
}

// harness is one companion view under test.
type harness struct {
	t         *testing.T
	clock     *testClock
	ctl       *app.Controller
	model     *Model
	tt        *ui.Tester
	diffs     *fakeDiffs
	decisions []app.ApprovalDecision
	halts     int
	resumes   int
}

// newHarness builds a controller on the default theme, a model whose async
// work runs in place, and a phone sized tester.
func newHarness(t *testing.T) *harness {
	t.Helper()
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatalf("DefaultTheme: %v", err)
	}
	h := &harness{t: t, clock: newTestClock(), diffs: &fakeDiffs{}}
	h.ctl = app.NewController(theme, h.clock.Now)
	h.model, err = NewModel(h.ctl, Options{
		Diffs: h.diffs,
		Async: func(fn func()) { fn() },
		Now:   h.clock.Now,
		Hooks: Hooks{
			OnDecision: func(d app.ApprovalDecision) { h.decisions = append(h.decisions, d) },
			OnHalt:     func() { h.halts++ },
			OnResume:   func() { h.resumes++ },
		},
	})
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	h.tt = ui.NewTester(h.model.View, phoneWidth, phoneHeight)
	t.Cleanup(h.tt.Close)
	return h
}

// apply sends one broker event through the controller and refreshes the view,
// as the event stream handler does.
func (h *harness) apply(kind string, payload any) {
	h.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		h.t.Fatalf("marshal %s: %v", kind, err)
	}
	event := protocol.Event{Seq: 1, EventID: "event-" + kind, Kind: kind, Payload: raw, CreatedAt: testTime}
	if err := h.ctl.ApplyEvent(event); err != nil {
		h.t.Fatalf("ApplyEvent %s: %v", kind, err)
	}
	h.model.Changed()
	h.tt.Frame()
}

// click taps one element by its label or text and settles the motion.
func (h *harness) click(label string) {
	h.t.Helper()
	if err := h.tt.Click(label); err != nil {
		h.t.Fatalf("click %q: %v (texts %q)", label, err, h.tt.Texts())
	}
	h.tt.Advance(time.Second)
}

// selectTab taps one bottom tab.
func (h *harness) selectTab(tab app.Tab) {
	h.t.Helper()
	h.click(tab.Title())
	if got := h.ctl.ActiveTab(); got != tab {
		h.t.Fatalf("active tab after tapping %s = %s", tab.Title(), got)
	}
}

// wantText fails unless the view shows text.
func (h *harness) wantText(text string) {
	h.t.Helper()
	if !h.tt.HasText(text) {
		h.t.Fatalf("view does not show %q; texts %q", text, h.tt.Texts())
	}
}

// wantNoText fails when the view shows text.
func (h *harness) wantNoText(text string) {
	h.t.Helper()
	if h.tt.HasText(text) {
		h.t.Fatalf("view still shows %q; texts %q", text, h.tt.Texts())
	}
}

// errDiffUnavailable is the canned diff download failure.
var errDiffUnavailable = errors.New("broker answered 503")

// testBadge returns a badge snapshot with seven unread.
func testBadge() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 2,
		ByDomain:    map[string]int64{"domain-core": 5},
		ByProject:   map[string]int64{"project-core": 5},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
}

// testBots returns one domain bot and one custom bot.
func testBots() []app.BotSummary {
	return []app.BotSummary{
		{ID: "bot-domain-core", Kind: app.BotKindDomain, Name: "Core Lead", DomainID: "domain-core", Role: "lead", Status: app.BotStatusOnline},
		{ID: "bot-custom-review", Kind: app.BotKindCustom, Name: "Review Buddy", Role: "reviewer", Status: app.BotStatusBusy},
	}
}

// testBee returns one WorkBee instance.
func testBee(runID, workID string, variant protocol.BeeVisualVariant, status protocol.WorkBeeStatus) *protocol.WorkBeeInstance {
	return &protocol.WorkBeeInstance{
		RunID:       runID,
		Name:        "Bee " + runID,
		Role:        "worker",
		Variant:     variant,
		Model:       "composer",
		TaskID:      workID,
		CurrentStep: "running the test suite",
		Status:      status,
		ElapsedMs:   187000,
		BranchName:  "feat/" + workID,
		PRURL:       "https://github.com/example/repo/pull/7",
	}
}

// testPlanSnapshot returns a five tile plan with two bees.
func testPlanSnapshot() protocol.PlanHexMapSnapshot {
	apiBee := testBee("run-api", "task-api", protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusRunning)
	uiBee := testBee("run-ui", "task-ui", protocol.BeeVisualReviewerBlue, protocol.WorkBeeStatusReviewing)
	return protocol.PlanHexMapSnapshot{
		ProjectID: "project-core",
		PlanID:    "plan-companion",
		PlanTitle: "Companion rollout",
		Tiles: []protocol.HexTile{
			{Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-root", ShortTitle: "Plan root", State: protocol.HexTileOpen},
			{Coord: protocol.AxialCoord{Q: 1, R: 0}, WorkID: "task-api", ShortTitle: "Companion API", State: protocol.HexTileInProgress, Bee: apiBee},
			{Coord: protocol.AxialCoord{Q: 0, R: 1}, WorkID: "task-ui", ShortTitle: "Tab shell", State: protocol.HexTileReview, Bee: uiBee},
			{Coord: protocol.AxialCoord{Q: -1, R: 1}, WorkID: "task-docs", ShortTitle: "Operator docs", State: protocol.HexTileBlocked},
			{Coord: protocol.AxialCoord{Q: 2, R: 1}, WorkID: "task-release", ShortTitle: "Release config", State: protocol.HexTileDone},
		},
		ActiveBees: []protocol.WorkBeeInstance{*apiBee, *uiBee},
		UpdatedAt:  testTime,
	}
}

// testApprovalCard returns a pending merge card.
func testApprovalCard(id, title, diffURL string) protocol.ApprovalCard {
	return protocol.ApprovalCard{
		ID:        id,
		Kind:      protocol.ApprovalPRMerge,
		Status:    protocol.ApprovalStatusPending,
		ProjectID: "project-core",
		WorkID:    "task-api",
		Title:     title,
		Summary:   "Companion change ready for review",
		DiffURL:   diffURL,
		CreatedBy: "bee-api",
		CreatedAt: testTime,
	}
}

// testUsageSnapshot returns a usage snapshot with two quotas.
func testUsageSnapshot() protocol.UsageAndContextSnapshot {
	resetAt := testTime.Add(3 * time.Hour)
	return protocol.UsageAndContextSnapshot{
		SessionID: "session-core",
		ProjectID: "project-core",
		Context: protocol.ContextThreshold{
			UsedTokens:              120000,
			MaxTokens:               200000,
			Percent:                 60,
			PruneThresholdPercent:   65,
			CompactThresholdPercent: 80,
		},
		Quotas: []protocol.QuotaBucket{
			{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour, Used: 42, Limit: 100, Percent: 42, PaceMarkerPercent: 50, ResetAt: &resetAt},
			{Provider: "openai", Label: "Codex Pro", Window: protocol.QuotaWindowDaily, Used: 88, Limit: 100, Percent: 88, PaceMarkerPercent: 60},
		},
		UpdatedAt: testTime,
	}
}

// testPatch is a two file unified diff.
const testPatch = `diff --git a/apps/mobile/main.go b/apps/mobile/main.go
--- a/apps/mobile/main.go
+++ b/apps/mobile/main.go
@@ -1,3 +1,4 @@
 package main
-import "fmt"
+import "os"
+import "fmt"
 func main() {}
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -1,2 +1,2 @@
-Old title
+New title
 Body
`
