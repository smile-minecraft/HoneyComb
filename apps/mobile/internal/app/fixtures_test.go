package app

import (
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is the fixed timestamp used by the app fixtures.
var testTime = time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)

// testPalette returns a valid palette whose values are opaque theme handles.
// The companion client resolves semantic tokens and never holds colour
// literals, so the fixtures mirror that contract.
func testPalette() protocol.ThemePalette {
	return protocol.ThemePalette{
		ID:             "honeycomb-test",
		Name:           "HoneyComb Test",
		Kind:           protocol.ThemeKindDark,
		Source:         "companion test fixture",
		BgRail:         "handle-bg-rail",
		BgSidebar:      "handle-bg-sidebar",
		BgCanvas:       "handle-bg-canvas",
		BgDeck:         "handle-bg-deck",
		BgSurface:      "handle-bg-surface",
		BgElevated:     "handle-bg-elevated",
		BgHover:        "handle-bg-hover",
		BgActive:       "handle-bg-active",
		BorderHairline: "handle-border-hairline",
		BorderDefault:  "handle-border-default",
		TextPrimary:    "handle-text-primary",
		TextSecondary:  "handle-text-secondary",
		TextMuted:      "handle-text-muted",
		AccentHoney:    "handle-accent-honey",
		AccentBot:      "handle-accent-bot",
		SignalRed:      "handle-signal-red",
		StatusSuccess:  "handle-status-success",
		StatusReview:   "handle-status-review",
		TrackBg:        "handle-track-bg",
		TrackFill:      "handle-track-fill",
		ANSI: protocol.ANSIPalette{
			Black:         "handle-ansi-black",
			Red:           "handle-ansi-red",
			Green:         "handle-ansi-green",
			Yellow:        "handle-ansi-yellow",
			Blue:          "handle-ansi-blue",
			Magenta:       "handle-ansi-magenta",
			Cyan:          "handle-ansi-cyan",
			White:         "handle-ansi-white",
			BrightBlack:   "handle-ansi-bright-black",
			BrightRed:     "handle-ansi-bright-red",
			BrightGreen:   "handle-ansi-bright-green",
			BrightYellow:  "handle-ansi-bright-yellow",
			BrightBlue:    "handle-ansi-bright-blue",
			BrightMagenta: "handle-ansi-bright-magenta",
			BrightCyan:    "handle-ansi-bright-cyan",
			BrightWhite:   "handle-ansi-bright-white",
		},
	}
}

// testTheme returns the theme bound to the fixture palette.
func testTheme(t *testing.T) Theme {
	t.Helper()
	theme, err := NewTheme(testPalette())
	if err != nil {
		t.Fatalf("NewTheme: %v", err)
	}
	return theme
}

// testClock is a movable clock for the kill switch window.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the current test time.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the test clock forward.
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newTestClock returns a clock parked at testTime.
func newTestClock() *testClock {
	return &testClock{now: testTime}
}

// testBadge returns a badge snapshot with seven unread and an active alert.
func testBadge() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 2,
		ByDomain:    map[string]int64{"domain-core": 5},
		ByProject:   map[string]int64{"project-core": 5},
		ByChannel:   map[string]int64{"approvals": 1},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
}

// testBots returns one domain bot and one custom bot.
func testBots() []BotSummary {
	return []BotSummary{
		{
			ID:       "bot-domain-core",
			Kind:     BotKindDomain,
			Name:     "Core Lead",
			DomainID: "domain-core",
			Role:     "lead",
			Status:   BotStatusOnline,
		},
		{
			ID:     "bot-custom-review",
			Kind:   BotKindCustom,
			Name:   "Review Buddy",
			Role:   "reviewer",
			Status: BotStatusBusy,
		},
	}
}

// testBee returns one WorkBee instance for the hex map fixtures.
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

// testPlanSnapshot returns a five tile plan: two tiles carry bees and two sit
// on the negative side of the axial grid so the projection has to normalize.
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

// testSession returns one stored coding session.
func testSession(id, title string) client.Session {
	return client.Session{
		ID:           id,
		ProjectID:    "project-core",
		Title:        title,
		Tier:         "standard",
		Agent:        "opencode",
		MessageCount: 2,
		CreatedAt:    testTime,
		UpdatedAt:    testTime,
	}
}

// testMessage returns one transcript entry of a session.
func testMessage(id, sessionID, text string) client.SessionMessage {
	return client.SessionMessage{
		ID:        id,
		SessionID: sessionID,
		Role:      "assistant",
		Author:    "opencode",
		Text:      text,
		CreatedAt: testTime,
	}
}

// testQuestion returns one permission question with the two answers an agent
// offers for it: allow once and never allow.
func testQuestion(id string) client.SessionPermission {
	return client.SessionPermission{
		ID:     id,
		Title:  "Run the test suite",
		Detail: "opencode wants to run go test ./...",
		Choices: []client.SessionPermissionChoice{
			{ID: "once", Name: "Allow once", Kind: "allow"},
			{ID: "never", Name: "Never allow", Kind: "deny"},
		},
	}
}

// testState returns the live state of one session carrying permissions.
func testState(sessionID, status string, permissions ...client.SessionPermission) client.SessionState {
	return client.SessionState{
		SessionID:   sessionID,
		Agent:       "opencode",
		AgentName:   "OpenCode",
		Status:      status,
		Draft:       "run the suite",
		Permissions: permissions,
	}
}

// testUsageSnapshot returns one usage snapshot with a five hour and a daily
// quota plus a context window in the middle of its prune range.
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
			{
				Provider:          "anthropic",
				Label:             "Claude Max",
				Window:            protocol.QuotaWindowFiveHour,
				Used:              42,
				Limit:             100,
				Percent:           42,
				PaceMarkerPercent: 50,
				ResetAt:           &resetAt,
			},
			{
				Provider:          "anthropic",
				Label:             "Claude Max",
				Window:            protocol.QuotaWindowDaily,
				Used:              88,
				Limit:             100,
				Percent:           88,
				PaceMarkerPercent: 60,
			},
		},
		UpdatedAt: testTime,
	}
}
