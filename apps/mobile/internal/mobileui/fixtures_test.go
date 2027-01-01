package mobileui

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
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

// harness is one companion view under test.
type harness struct {
	t       *testing.T
	clock   *testClock
	ctl     *app.Controller
	model   *Model
	tt      *ui.Tester
	halts   int
	resumes int

	selected []string
	answered []app.AnswerRequest
	stopped  []app.StopRequest
	created  []app.CreateRequest
	sent     []app.SendRequest

	selectErr error
	answerErr error
	stopErr   error
	createErr error
	sendErr   error

	afterSelect func(sessionID string)
	afterAnswer func(app.AnswerRequest)
	afterStop   func(app.StopRequest)
	afterCreate func(app.CreateRequest)
	afterSend   func(app.SendRequest)

	// optionRequests are the agent.options questions the page put, in the
	// order asked, and offerOption answers one: nil says the broker offers no
	// options at all.
	optionRequests []app.SessionOptionsRequest
	offerOption    func(app.SessionOptionsRequest) ([]app.SessionOption, error)
	optionErr      error
}

// newHarness builds a controller on the default theme, a model whose async
// work runs in place, and a phone sized tester. The host callbacks record the
// requests the view raises; a test can point at the controller or fail them.
func newHarness(t *testing.T) *harness {
	t.Helper()
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatalf("DefaultTheme: %v", err)
	}
	h := &harness{t: t, clock: newTestClock()}
	h.ctl = app.NewController(theme, h.clock.Now)
	h.model, err = NewModel(h.ctl, h.options())
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	h.tt = ui.NewTester(h.model.View, phoneWidth, phoneHeight)
	t.Cleanup(h.tt.Close)
	return h
}

// options builds the model options wired to this harness.
func (h *harness) options() Options {
	return Options{
		Async: func(fn func()) { fn() },
		Now:   h.clock.Now,
		Hooks: Hooks{
			OnHalt:   func() { h.halts++ },
			OnResume: func() { h.resumes++ },
		},
		SelectSession: func(_ context.Context, sessionID string) error {
			h.selected = append(h.selected, sessionID)
			if h.selectErr != nil {
				return h.selectErr
			}
			if h.afterSelect != nil {
				h.afterSelect(sessionID)
			}
			return nil
		},
		Answer: func(_ context.Context, req app.AnswerRequest) error {
			h.answered = append(h.answered, req)
			if h.answerErr != nil {
				return h.answerErr
			}
			if h.afterAnswer != nil {
				h.afterAnswer(req)
			}
			return nil
		},
		Stop: func(_ context.Context, req app.StopRequest) error {
			h.stopped = append(h.stopped, req)
			if h.stopErr != nil {
				return h.stopErr
			}
			if h.afterStop != nil {
				h.afterStop(req)
			}
			return nil
		},
		AgentOptions: func(_ context.Context, req app.SessionOptionsRequest) ([]app.SessionOption, error) {
			h.optionRequests = append(h.optionRequests, req)
			if h.optionErr != nil {
				return nil, h.optionErr
			}
			if h.offerOption == nil {
				return nil, app.ErrAgentOptionsUnsupported
			}
			return h.offerOption(req)
		},
		CreateSession: func(_ context.Context, req app.CreateRequest) (client.Session, error) {
			h.created = append(h.created, req)
			if h.createErr != nil {
				return client.Session{}, h.createErr
			}
			created := client.Session{
				ID:        "session-new",
				ProjectID: req.ProjectID,
				Title:     req.Title,
				Agent:     req.Agent,
				CreatedAt: testTime,
				UpdatedAt: testTime,
			}
			// The host puts the session the broker answered into the list, so
			// the conversation stands before the next event arrives.
			h.ctl.Agent().UpsertSession(created)
			if h.afterCreate != nil {
				h.afterCreate(req)
			}
			return created, nil
		},
		SendMessage: func(_ context.Context, req app.SendRequest) error {
			h.sent = append(h.sent, req)
			if h.sendErr != nil {
				return h.sendErr
			}
			// The host shows the line while the broker takes the message and
			// replaces it with the message the broker stored.
			pending := h.ctl.Agent().BeginSend(req)
			h.ctl.Agent().ConfirmSend(req.SessionID, pending, client.SessionMessage{
				ID:        "message-sent",
				SessionID: req.SessionID,
				Role:      client.SessionRoleUser,
				Author:    "Operator",
				Text:      req.Text,
				CreatedAt: testTime,
			})
			h.model.Changed()
			if h.afterSend != nil {
				h.afterSend(req)
			}
			return nil
		},
	}
}

// apply sends one broker event through the controller and refreshes the view,
// as the event stream handler does.
func (h *harness) apply(kind string, payload any) {
	h.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		h.t.Fatalf("marshal %s: %v", kind, err)
	}
	event := client.Event{Seq: 1, Type: kind, Payload: raw, Timestamp: testTime}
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

// openDrawer opens the phone slide-out sidebar drawer via the header
// button and waits for the drawer animation to settle.
func (h *harness) openDrawer() {
	h.t.Helper()
	h.click("Open sidebar")
	if _, ok := h.tt.Find("Sidebar drawer"); !ok {
		h.t.Fatalf("sidebar drawer did not open; texts %q", h.tt.Texts())
	}
}

// openSettings opens the Settings sheet via the phone sidebar drawer.
func (h *harness) openSettings() {
	h.t.Helper()
	h.openDrawer()
	h.click("Settings")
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

// testSessions returns two agent sessions, one running and one resting.
func testSessions() []client.Session {
	return []client.Session{
		{
			ID: "session-core", ProjectID: "project-core", Title: "Core refactor", Tier: "standard",
			Running: true, Agent: "opencode", MessageCount: 2, CreatedAt: testTime, UpdatedAt: testTime,
		},
		{
			ID: "session-docs", ProjectID: "project-core", Title: "Docs pass", Tier: "deep",
			Agent: "agy-1", CreatedAt: testTime, UpdatedAt: testTime,
		},
	}
}

// testSessionMessages returns the transcript of one session.
func testSessionMessages(sessionID string) []client.SessionMessage {
	return []client.SessionMessage{
		{
			ID: "msg-user", SessionID: sessionID, Role: client.SessionRoleUser, Author: "Operator",
			Text: "Run the mobile tests please.", CreatedAt: testTime,
		},
		{
			ID: "msg-agent", SessionID: sessionID, Role: client.SessionRoleAgent, Author: "opencode",
			Text: "The mobile suite is green.", CreatedAt: testTime.Add(time.Minute),
		},
	}
}

// testPermission returns one question with the choices an agent offered.
func testPermission() client.SessionPermission {
	return client.SessionPermission{
		ID:     "perm-run-tests",
		Title:  "Run the test suite?",
		Detail: "The agent wants to run go test in the workspace.",
		Choices: []client.SessionPermissionChoice{
			{ID: "choice-allow-once", Name: "Allow this time", Kind: "allow_once"},
			{ID: "choice-allow-session", Name: "Allow for this session", Kind: "allow_session"},
			{ID: "choice-block", Name: "No thanks", Kind: "deny"},
		},
	}
}

// testSessionState returns a running state whose agent waits on one question.
func testSessionState(sessionID string) client.SessionState {
	return client.SessionState{
		SessionID:   sessionID,
		Agent:       "opencode",
		AgentName:   "OpenCode",
		Status:      client.SessionStatusAwaitingPermission,
		Turn:        &protocol.TurnWorkGroup{ID: "turn-1", SessionID: sessionID, Title: "Update the mobile UI", Status: protocol.TurnStatusRunning},
		Draft:       "I will start with the tab bar.",
		Permissions: []client.SessionPermission{testPermission()},
	}
}

// applyAgent installs sessions into the controller, as session.list does.
func (h *harness) applyAgent(sessions ...client.Session) {
	h.t.Helper()
	h.ctl.Agent().SetSessions(sessions)
	h.model.Changed()
	h.tt.Frame()
}

// selectAgent opens one session in the controller, as the host does when a
// session is selected: the session row, its transcript and its live state.
func (h *harness) selectAgent(sessionID string, state client.SessionState) {
	h.t.Helper()
	if err := h.ctl.Agent().SelectSession(sessionID); err != nil {
		h.t.Fatalf("SelectSession %s: %v", sessionID, err)
	}
	h.ctl.Agent().SetMessages(sessionID, testSessionMessages(sessionID))
	if err := h.ctl.Agent().SetState(state); err != nil {
		h.t.Fatalf("SetState %s: %v", sessionID, err)
	}
	h.model.Changed()
	h.tt.Frame()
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
	apiBee.Model = "claude-opus-4-6"
	apiBee.ContextPercent = 62
	apiBee.Steps = 18
	apiBee.MaxSteps = 30
	apiBee.Action = "coding"
	uiBee := testBee("run-ui", "task-ui", protocol.BeeVisualReviewerBlue, protocol.WorkBeeStatusReviewing)
	uiBee.Model = "gemini-4-hydrogen"
	uiBee.ContextPercent = 44
	uiBee.Steps = 12
	uiBee.MaxSteps = 40
	uiBee.Action = "inspecting"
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
