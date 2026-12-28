package session

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is the fixed clock of the session tests.
var testTime = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

// testTimeout bounds one wait of the session tests.
const testTimeout = 10 * time.Second

// testSession returns one stored coding session.
func testSession(id, title string) client.Session {
	return testSessionIn("project-core", id, title)
}

// testSessionIn returns one stored coding session of a given project.
func testSessionIn(projectID, id, title string) client.Session {
	return client.Session{
		ID:        id,
		ProjectID: projectID,
		Title:     title,
		Tier:      "standard",
		Agent:     "opencode",
		CreatedAt: testTime,
		UpdatedAt: testTime,
	}
}

// testMessage returns one transcript entry.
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
// offers for it.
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

// testState returns the live state of one session.
func testState(sessionID, status string, permissions ...client.SessionPermission) client.SessionState {
	return client.SessionState{
		SessionID:   sessionID,
		Agent:       "opencode",
		AgentName:   "OpenCode",
		Status:      status,
		Permissions: permissions,
	}
}

// testBadge returns a badge with unread notifications.
func testBadge(unread int64) protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: unread,
		UpdatedAt:   testTime,
	}
}

// testPlanSnapshot returns one valid hex map with a leading bee and a worker
// bee, which is what the Hive tab needs to show cooperation and its paper plane.
func testPlanSnapshot(projectID, title string) protocol.PlanHexMapSnapshot {
	lead := protocol.WorkBeeInstance{
		RunID:     "run-lead",
		Name:      "Lead bee",
		Role:      protocol.RunRoleLead,
		Variant:   protocol.BeeVisualWorkerAmber,
		Status:    protocol.WorkBeeStatusRunning,
		ElapsedMs: 12000,
		IsLead:    true,
	}
	worker := protocol.WorkBeeInstance{
		RunID:     "run-worker",
		Name:      "Worker bee",
		Role:      protocol.RunRoleWorker,
		Variant:   protocol.BeeVisualWorkerAmber,
		Status:    protocol.WorkBeeStatusRunning,
		ElapsedMs: 5000,
		TaskID:    "task-api",
	}
	snap := protocol.PlanHexMapSnapshot{
		ProjectID: projectID,
		PlanID:    projectID + "-plan",
		PlanTitle: title,
		Tiles: []protocol.HexTile{
			{Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-lead", ShortTitle: "Lead", State: protocol.HexTileInProgress, Bee: &lead},
			{Coord: protocol.AxialCoord{Q: 1, R: 0}, WorkID: "task-api", ShortTitle: "Companion API", State: protocol.HexTileInProgress, Bee: &worker},
		},
		ActiveBees: []protocol.WorkBeeInstance{lead, worker},
		UpdatedAt:  testTime,
	}
	if err := snap.Validate(); err != nil {
		panic("invalid hex map fixture: " + err.Error())
	}
	return snap
}

// testArtifact returns a valid GenUI artifact the phone can hold.
func testArtifact(t *testing.T, id, title string) protocol.UIArtifact {
	t.Helper()
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   "project-core",
		SessionID:   "session-a",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:    id + "_root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
		},
		CreatedAt: testTime,
		UpdatedAt: testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// recorder collects every effect a session reports through its hooks.
type recorder struct {
	mu             sync.Mutex
	applied        int
	applyErrors    []error
	snapshotErrors []error
	snapshots      []protocol.GenUISnapshot
	unauthorized   []error
	connected      int
	reconnecting   int
	reconnected    int
	disconnected   []error
}

// hooks returns the session hooks that feed this recorder.
func (r *recorder) hooks() Hooks {
	return Hooks{
		OnApplied: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.applied++
		},
		OnApplyError: func(_ client.Event, err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.applyErrors = append(r.applyErrors, err)
		},
		OnSnapshot: func(snapshot protocol.GenUISnapshot) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.snapshots = append(r.snapshots, snapshot)
		},
		OnSnapshotError: func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.snapshotErrors = append(r.snapshotErrors, err)
		},
		OnUnauthorized: func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.unauthorized = append(r.unauthorized, err)
		},
		OnConnected: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.connected++
		},
		OnReconnecting: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.reconnecting++
		},
		OnReconnected: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.reconnected++
		},
		OnDisconnected: func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.disconnected = append(r.disconnected, err)
		},
	}
}

// appliedCount reports how often the session asked for a repaint.
func (r *recorder) appliedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applied
}

// connectedCount reports how often the session reported a live read model.
func (r *recorder) connectedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected
}

// reconnectingCount reports how often a dropped stream was reported as retried.
func (r *recorder) reconnectingCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reconnecting
}

// reconnectedCount reports how often a stream coming back was reported.
func (r *recorder) reconnectedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reconnected
}

// disconnectedCount reports how often a connected Run ended.
func (r *recorder) disconnectedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.disconnected)
}

// applyErrorCount reports how many events could not be applied.
func (r *recorder) applyErrorCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.applyErrors)
}

// unauthorizedCount reports how often a refused credential was reported.
func (r *recorder) unauthorizedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.unauthorized)
}

// openSession builds a session over gw with one controller and the recorder's
// hooks, and fails the test when the configuration is refused.
func openSession(t *testing.T, gw *gateway, cfg Config, hooks Hooks) (*Session, *app.Controller) {
	t.Helper()
	controller := app.NewController(testTheme(t), nil)
	sess, err := New(controller, cfg, hooks)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return sess, controller
}

// runSession runs sess until the returned stop function is called, and fails
// the test when Run reports an error.
func runSession(t *testing.T, sess *Session) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run() error = %v", err)
				}
			case <-time.After(testTimeout):
				t.Error("Run() did not return after the context was cancelled")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// waitFor waits until cond holds and fails the test when it never does.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// testTheme returns a theme a controller accepts, so the session tests can
// observe the read models the session fills.
func testTheme(t *testing.T) app.Theme {
	t.Helper()
	theme, err := app.NewTheme(protocol.ThemePalette{
		ID:             "honeycomb-session-test",
		Name:           "HoneyComb Session Test",
		Kind:           protocol.ThemeKindDark,
		Source:         "session test fixture",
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
	})
	if err != nil {
		t.Fatalf("app.NewTheme() error = %v", err)
	}
	return theme
}

// memoryTokens returns an in-memory credential store.
func memoryTokens() remote.TokenStorage { return remote.NewMemoryTokenStorage() }

// newRecorder returns an empty recorder of the session effects.
func newRecorder() *recorder { return &recorder{} }

// selectSession reads the read models and opens sessionID, which is what the app
// does when the operator opens a conversation.
func selectSession(t *testing.T, sess *Session, sessionID string) {
	t.Helper()
	if err := sess.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() before Select error = %v", err)
	}
	if err := sess.Select(context.Background(), sessionID); err != nil {
		t.Fatalf("Select(%q) error = %v", sessionID, err)
	}
}
