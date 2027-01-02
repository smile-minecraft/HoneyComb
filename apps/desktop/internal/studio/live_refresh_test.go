package studio

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type fakeLiveStreamDaemon struct {
	mu            sync.Mutex
	calls         map[string]int
	projects      []daemonlink.Project
	work          []daemonlink.Work
	sessions      []daemonlink.Session
	notifications []daemonlink.Notification
	badge         protocol.NotificationBadgeState
	theme         daemonlink.ThemeState
	agents        []daemonlink.ACPAgent
	subs          map[chan daemonlink.Event]struct{}
	wsConnected   chan struct{}
}

func newFakeLiveStreamDaemon(t *testing.T, now time.Time) (*fakeLiveStreamDaemon, *daemonlink.Link) {
	t.Helper()
	d := &fakeLiveStreamDaemon{
		calls: map[string]int{},
		projects: []daemonlink.Project{
			{ID: "proj-1", Name: "HoneyComb", RootPath: t.TempDir(), CreatedAt: now.Add(-time.Hour)},
		},
		work: []daemonlink.Work{
			{
				WorkID: "work-1", ProjectID: "proj-1", Kind: string(protocol.WorkKindTask),
				Title: "Initial card", Status: string(protocol.WorkStatusOpen),
				Priority: string(protocol.PriorityNormal), Version: 1,
				CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-time.Minute),
			},
		},
		sessions: []daemonlink.Session{
			{
				ID: "sess-1", ProjectID: "proj-1", Title: "Main session",
				Agent: "claude", Running: false,
				CreatedAt: now.Add(-20 * time.Minute), UpdatedAt: now.Add(-time.Minute),
			},
		},
		notifications: []daemonlink.Notification{
			{ID: "notif-1", Title: "Initial alert", ProjectID: "proj-1", Level: "info", CreatedAt: now.Add(-5 * time.Minute)},
		},
		badge: protocol.NotificationBadgeState{
			TotalUnread: 1,
			ByProject:   map[string]int64{"proj-1": 1},
			UpdatedAt:   now,
		},
		theme: daemonlink.ThemeState{
			ID:        "honeycomb-dark",
			Available: []string{"honeycomb-dark", "honeycomb-light"},
		},
		subs:        map[chan daemonlink.Event]struct{}{},
		wsConnected: make(chan struct{}, 8),
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			ch := make(chan daemonlink.Event, 32)
			d.mu.Lock()
			d.subs[ch] = struct{}{}
			d.mu.Unlock()
			defer func() {
				d.mu.Lock()
				delete(d.subs, ch)
				d.mu.Unlock()
			}()
			select {
			case d.wsConnected <- struct{}{}:
			default:
			}
			ctx := r.Context()
			for {
				select {
				case <-ctx.Done():
					return
				case ev := <-ch:
					data, err := json.Marshal(ev)
					if err != nil {
						return
					}
					if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
						return
					}
				}
			}
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		result, rpcErr := d.answer(req.Method)
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			reply["error"] = rpcErr
		} else {
			reply["result"] = result
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return d, link
}

func (d *fakeLiveStreamDaemon) answer(method string) (any, map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls[method]++
	switch method {
	case daemonlink.MethodHealth:
		return daemonlink.Health{OK: true, Status: "ok", Version: "test", ProtocolVersion: "1"}, nil
	case daemonlink.MethodProjectList:
		return append([]daemonlink.Project(nil), d.projects...), nil
	case daemonlink.MethodWorkList:
		return append([]daemonlink.Work(nil), d.work...), nil
	case daemonlink.MethodSessionList:
		return append([]daemonlink.Session(nil), d.sessions...), nil
	case daemonlink.MethodNotificationsList:
		return append([]daemonlink.Notification(nil), d.notifications...), nil
	case daemonlink.MethodBadgeState:
		return d.badge, nil
	case daemonlink.MethodThemeGet:
		return d.theme, nil
	case daemonlink.MethodACPList:
		if d.agents != nil {
			return append([]daemonlink.ACPAgent(nil), d.agents...), nil
		}
		return nil, map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
	case daemonlink.MethodListEvents:
		return []daemonlink.Event{}, nil
	default:
		return nil, map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
	}
}

func (d *fakeLiveStreamDaemon) broadcast(ev daemonlink.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for ch := range d.subs {
		ch <- ev
	}
}

func (d *fakeLiveStreamDaemon) callCount(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[method]
}

func TestLiveIncrementalRefreshSkipsWorkListOnNonWorkEvents(t *testing.T) {
	now := fixedNow()
	d, link := newFakeLiveStreamDaemon(t, now)

	model, err := Open(context.Background(), Options{
		Link:     link,
		Platform: app.PlatformLinux,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(model.Close)

	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 1 {
		t.Fatalf("initial work.list calls = %d, want 1", got)
	}

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: now})
	t.Cleanup(tt.Close)

	// Wait for both startLive and genui feed streams to connect.
	for i := 0; i < 2; i++ {
		select {
		case <-d.wsConnected:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for live event stream connection")
		}
	}

	// 1. notification.created must refresh notifications without calling work.list.
	d.mu.Lock()
	d.notifications = append(d.notifications, daemonlink.Notification{
		ID: "notif-2", Title: "Build finished", ProjectID: "proj-1", Level: "info", CreatedAt: now,
	})
	d.badge.TotalUnread = 2
	d.mu.Unlock()

	reloads := model.LiveReloads()
	d.broadcast(daemonlink.Event{Seq: 1, Type: "notification.created"})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.LiveReloads() > reloads && len(model.Snapshot().Notifications) == 2
	}, "notification.created refreshes notifications")
	if got := d.callCount(daemonlink.MethodWorkList); got != 1 {
		t.Fatalf("work.list calls after notification.created = %d, want 1", got)
	}

	// 2. session.message must refresh sessions without calling work.list.
	reloads = model.LiveReloads()
	msgPayload, _ := json.Marshal(daemonlink.SessionMessage{
		ID: "msg-1", SessionID: "sess-1", Role: "agent", Text: "Incremental hello", CreatedAt: now,
	})
	d.broadcast(daemonlink.Event{Seq: 2, Type: "session.message", Payload: msgPayload})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.LiveReloads() > reloads
	}, "session.message processed")
	if got := d.callCount(daemonlink.MethodWorkList); got != 1 {
		t.Fatalf("work.list calls after session.message = %d, want 1", got)
	}

	// 3. theme.changed must update theme without calling work.list.
	d.mu.Lock()
	d.theme.ID = "honeycomb-light"
	d.mu.Unlock()

	reloads = model.LiveReloads()
	d.broadcast(daemonlink.Event{Seq: 3, Type: "theme.changed"})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.LiveReloads() > reloads && model.Shell().Themes().Active().ID == theme.PresetDaylightHoneycombID
	}, "theme.changed updates active theme")
	if got := d.callCount(daemonlink.MethodWorkList); got != 1 {
		t.Fatalf("work.list calls after theme.changed = %d, want 1", got)
	}

	// 4. usage.reported invalidates no snapshot section and must not call work.list.
	reloads = model.LiveReloads()
	d.broadcast(daemonlink.Event{Seq: 4, Type: "usage.reported"})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.LiveReloads() > reloads
	}, "usage.reported processed")
	if got := d.callCount(daemonlink.MethodWorkList); got != 1 {
		t.Fatalf("work.list calls after usage.reported = %d, want 1", got)
	}

	// 5. work.changed must reload work.list and update the Kanban board.
	d.mu.Lock()
	d.work = append(d.work, daemonlink.Work{
		WorkID: "work-2", ProjectID: "proj-1", Kind: string(protocol.WorkKindTask),
		Title: "Added via work.changed", Status: string(protocol.WorkStatusOpen),
		Priority: string(protocol.PriorityNormal), Version: 1,
		CreatedAt: now, UpdatedAt: now,
	})
	d.mu.Unlock()

	reloads = model.LiveReloads()
	healthBefore := d.callCount(daemonlink.MethodHealth)
	d.broadcast(daemonlink.Event{Seq: 5, Type: "work.changed"})
	waitUntil(t, tt, 5*time.Second, func() bool {
		if model.LiveReloads() <= reloads {
			return false
		}
		_, ok := model.Shell().Stage().Kanban().Card("work-2")
		return ok
	}, "work.changed updates kanban board")
	if got := d.callCount(daemonlink.MethodWorkList); got != 2 {
		t.Fatalf("work.list calls after work.changed = %d, want 2", got)
	}
	if got := d.callCount(daemonlink.MethodHealth); got != healthBefore {
		t.Fatalf("health calls after work.changed = %d, want %d (incremental)", got, healthBefore)
	}

	// 6. EventLogTruncatedType must trigger LoadFull and update the Kanban board.
	d.mu.Lock()
	d.work = append(d.work, daemonlink.Work{
		WorkID: "work-3", ProjectID: "proj-1", Kind: string(protocol.WorkKindTask),
		Title: "Recovered after truncation", Status: string(protocol.WorkStatusInProgress),
		Priority: string(protocol.PriorityHigh), Version: 1,
		CreatedAt: now, UpdatedAt: now,
	})
	d.mu.Unlock()

	reloads = model.LiveReloads()
	healthBefore = d.callCount(daemonlink.MethodHealth)
	d.broadcast(daemonlink.Event{Seq: 6, Type: protocol.EventLogTruncatedType})
	waitUntil(t, tt, 5*time.Second, func() bool {
		if model.LiveReloads() <= reloads {
			return false
		}
		card, ok := model.Shell().Stage().Kanban().Card("work-3")
		return ok && card.Item.Status == protocol.WorkStatusInProgress
	}, "log truncation triggers full load and updates kanban board")
	if got := d.callCount(daemonlink.MethodWorkList); got != 3 {
		t.Fatalf("work.list calls after truncation = %d, want 3", got)
	}
	if got := d.callCount(daemonlink.MethodHealth); got <= healthBefore {
		t.Fatalf("health calls after truncation = %d, want > %d (full load)", got, healthBefore)
	}
}

func TestMergeSnapshotSectionsPreservesConcurrentWorkUpdates(t *testing.T) {
	current := daemonlink.Snapshot{
		Work: []daemonlink.Work{
			{WorkID: "w-1", Title: "Existing"},
			{WorkID: "w-local", Title: "Created locally while notifications refreshed"},
		},
		Notifications: []daemonlink.Notification{{ID: "n-1", Title: "Old"}},
	}
	refreshed := daemonlink.Snapshot{
		Work:          []daemonlink.Work{{WorkID: "w-1", Title: "Existing"}},
		Notifications: []daemonlink.Notification{{ID: "n-1", Title: "Old"}, {ID: "n-2", Title: "New"}},
		Badge:         protocol.NotificationBadgeState{TotalUnread: 2},
	}

	merged := mergeSnapshotSections(current, refreshed, daemonlink.SectionNotifications)
	if len(merged.Work) != 2 || merged.Work[1].WorkID != "w-local" {
		t.Fatalf("merged.Work = %+v, want concurrent local work item preserved", merged.Work)
	}
	if len(merged.Notifications) != 2 || merged.Badge.TotalUnread != 2 {
		t.Fatalf("merged notifications = %+v, badge = %+v, want refreshed notifications", merged.Notifications, merged.Badge)
	}
}

func TestRefreshAgentsSurvivesNotificationIncrementalRefresh(t *testing.T) {
	now := time.Date(2026, 4, 21, 10, 0, 0, 0, time.UTC)
	daemon, link := newFakeLiveStreamDaemon(t, now)
	daemon.mu.Lock()
	daemon.agents = []daemonlink.ACPAgent{
		{ID: "claude", DisplayName: "Claude Code", Installed: true},
	}
	daemon.mu.Unlock()

	model, tt := openLiveWindow(t, Options{Link: link, Now: func() time.Time { return now }})
	select {
	case <-daemon.wsConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for live websocket subscription")
	}

	// Simulate installing a new coding agent and returning to Studio.
	daemon.mu.Lock()
	daemon.agents = append(daemon.agents, daemonlink.ACPAgent{
		ID: "codex", DisplayName: "Codex", Installed: true,
	})
	daemon.mu.Unlock()
	model.refreshAgents()

	waitUntil(t, tt, 5*time.Second, func() bool {
		for _, a := range model.registry.agents.Peek() {
			if a.ID == "codex" {
				return true
			}
		}
		return false
	}, "refreshAgents adds newly installed codex agent")

	// Deliver an unrelated notification event that triggers a non-agent
	// incremental refresh; the newly installed agent must remain visible.
	daemon.mu.Lock()
	daemon.notifications = append(daemon.notifications, daemonlink.Notification{
		ID: "notif-after-install", Title: "After install", ProjectID: "proj-1", Level: "info", CreatedAt: now.Add(time.Minute),
	})
	daemon.badge = protocol.NotificationBadgeState{
		TotalUnread: 2,
		ByProject:   map[string]int64{"proj-1": 2},
		UpdatedAt:   now.Add(time.Minute),
	}
	daemon.mu.Unlock()
	daemon.broadcast(daemonlink.Event{Seq: 1, Type: "notification.created", Timestamp: now.Add(time.Minute)})

	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Snapshot().Notifications) == 2
	}, "notification incremental refresh applies")

	found := false
	for _, a := range model.registry.agents.Peek() {
		if a.ID == "codex" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("codex agent disappeared after notification incremental refresh: %+v", model.registry.agents.Peek())
	}
}
