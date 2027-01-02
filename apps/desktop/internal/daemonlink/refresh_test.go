package daemonlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type fakeRefreshDaemon struct {
	mu            sync.Mutex
	calls         map[string]int
	work          []daemonlink.Work
	sessions      []daemonlink.Session
	notifications []daemonlink.Notification
	badge         protocol.NotificationBadgeState
	plugins       []daemonlink.Plugin
	theme         daemonlink.ThemeState
	missing       map[string]bool
	bootID        string
	lastSeq       int64
	eventCh       chan daemonlink.Event
	server        *httptest.Server
	link          *daemonlink.Link
}

func newFakeRefreshDaemon(t *testing.T, workCount int) *fakeRefreshDaemon {
	t.Helper()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	work := make([]daemonlink.Work, workCount)
	for i := range workCount {
		work[i] = daemonlink.Work{
			WorkID:    fmt.Sprintf("work-%04d", i+1),
			ProjectID: "proj-1",
			Kind:      "task",
			Title:     fmt.Sprintf("Task %d", i+1),
			Status:    "open",
			Version:   1,
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	d := &fakeRefreshDaemon{
		calls:   map[string]int{},
		work:    work,
		bootID:  "boot-1",
		eventCh: make(chan daemonlink.Event, 64),
		missing: map[string]bool{},
		sessions: []daemonlink.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Initial", MessageCount: 1, CreatedAt: now, UpdatedAt: now},
		},
		notifications: []daemonlink.Notification{
			{ID: "notif-1", Title: "Welcome", Level: "info", CreatedAt: now},
		},
		badge: protocol.NotificationBadgeState{
			TotalUnread: 1,
			ByProject:   map[string]int64{"proj-1": 1},
			UpdatedAt:   now,
		},
		theme: daemonlink.ThemeState{ID: "honeycomb-dark", Available: []string{"honeycomb-dark", "honeycomb-light"}},
	}

	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			ctx := r.Context()
			for {
				select {
				case <-ctx.Done():
					return
				case ev := <-d.eventCh:
					raw, err := json.Marshal(ev)
					if err != nil {
						continue
					}
					if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
						return
					}
				}
			}
		}
		if r.URL.Path != "/rpc" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := map[string]any{"jsonrpc": "2.0", "id": req.ID}

		d.mu.Lock()
		d.calls[req.Method]++
		if d.missing[req.Method] {
			d.mu.Unlock()
			ans["error"] = map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
			_ = json.NewEncoder(w).Encode(ans)
			return
		}
		switch req.Method {
		case daemonlink.MethodHealth:
			ans["result"] = daemonlink.Health{Status: "ok", OK: true, Version: "test"}
		case daemonlink.MethodProjectList:
			ans["result"] = []daemonlink.Project{{ID: "proj-1", Name: "HoneyComb", RootPath: "/tmp/hc", CreatedAt: now, UpdatedAt: now}}
		case daemonlink.MethodWorkList:
			offset, _ := req.Params["offset"].(float64)
			limit, _ := req.Params["limit"].(float64)
			start := int(offset)
			if start > len(d.work) {
				start = len(d.work)
			}
			end := len(d.work)
			if int(limit) > 0 && start+int(limit) < end {
				end = start + int(limit)
			}
			page := make([]daemonlink.Work, end-start)
			copy(page, d.work[start:end])
			ans["result"] = page
		case daemonlink.MethodWorkCreate:
			title, _ := req.Params["title"].(string)
			projectID, _ := req.Params["projectId"].(string)
			item := daemonlink.Work{
				WorkID:    fmt.Sprintf("work-%04d", len(d.work)+1),
				ProjectID: projectID,
				Kind:      "task",
				Title:     title,
				Status:    "open",
				Version:   1,
				CreatedAt: now,
				UpdatedAt: now,
			}
			d.work = append(d.work, item)
			ans["result"] = item
		case daemonlink.MethodSessionList:
			out := make([]daemonlink.Session, len(d.sessions))
			copy(out, d.sessions)
			ans["result"] = out
		case daemonlink.MethodBotList:
			ans["result"] = []daemonlink.NativeBot{}
		case daemonlink.MethodNotificationsList:
			out := make([]daemonlink.Notification, len(d.notifications))
			copy(out, d.notifications)
			ans["result"] = out
		case daemonlink.MethodBadgeState:
			ans["result"] = d.badge
		case daemonlink.MethodPluginContributions:
			out := make([]daemonlink.Plugin, len(d.plugins))
			copy(out, d.plugins)
			ans["result"] = out
		case daemonlink.MethodThemeGet:
			ans["result"] = d.theme
		case daemonlink.MethodAccountList:
			ans["result"] = daemonlink.AccountList{}
		case daemonlink.MethodACPList:
			ans["result"] = []daemonlink.ACPAgent{}
		case daemonlink.MethodWorkBeeModelGet:
			ans["result"] = daemonlink.WorkBeeModel{Model: "default"}
		case protocol.GenUIMethodSnapshot:
			ans["result"] = protocol.GenUISnapshot{
				BootID:    d.bootID,
				LastSeq:   d.lastSeq,
				Artifacts: []protocol.UIArtifact{},
			}
		default:
			ans["error"] = map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
		}
		d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ans)
	}))
	t.Cleanup(d.server.Close)

	parsed, err := url.Parse(d.server.URL)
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
	d.link = link
	return d
}

func (d *fakeRefreshDaemon) resetCalls() {
	d.mu.Lock()
	d.calls = map[string]int{}
	d.mu.Unlock()
}

func (d *fakeRefreshDaemon) callCount(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[method]
}

func (d *fakeRefreshDaemon) totalCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	total := 0
	for _, n := range d.calls {
		total += n
	}
	return total
}

func TestRefreshMaskForEventsClassification(t *testing.T) {
	cases := []struct {
		eventType string
		want      daemonlink.SnapshotSection
	}{
		{protocol.EventLogTruncatedType, daemonlink.SectionAll},
		{"project.registered", daemonlink.SectionProjects},
		{"work.changed", daemonlink.SectionWork},
		{daemonlink.EventPlanHexMapUpdated, daemonlink.SectionWork},
		{"session.created", daemonlink.SectionSessions | daemonlink.SectionBots},
		{"session.renamed", daemonlink.SectionSessions},
		{"session.deleted", daemonlink.SectionSessions | daemonlink.SectionBots},
		{"session.message", daemonlink.SectionSessions},
		{daemonlink.EventSessionUpdated, daemonlink.SectionSessions | daemonlink.SectionBots},
		{"session.worktree.released", daemonlink.SectionSessions},
		{daemonlink.BotEventUpdated, daemonlink.SectionBots | daemonlink.SectionSessions},
		{daemonlink.BotEventDeleted, daemonlink.SectionBots | daemonlink.SectionSessions},
		{daemonlink.BotEventEscalationCreated, daemonlink.SectionBots},
		{daemonlink.BotEventEscalationDecided, daemonlink.SectionBots},
		{"notification.created", daemonlink.SectionNotifications},
		{"notifications.read", daemonlink.SectionNotifications},
		{"plugin.changed", daemonlink.SectionPlugins},
		{"theme.changed", daemonlink.SectionTheme},
		{"acp.changed", daemonlink.SectionAgents | daemonlink.SectionAccounts},
		{daemonlink.EventAccountChanged, daemonlink.SectionAccounts},
		{"workbee.model.changed", daemonlink.SectionWorkBeeModel},
		{daemonlink.EventSessionState, 0},
		{"usage.reported", 0},
		{daemonlink.EventAgentDispatchChanged, 0},
		{daemonlink.EventMCPChanged, 0},
		{daemonlink.EventSkillChanged, 0},
		{daemonlink.EventCapabilitySyncUpdated, 0},
		{daemonlink.EventPRTrainUpdated, 0},
		{daemonlink.EventResourceBudgetChanged, 0},
		{daemonlink.EventPromptSettingsChanged, 0},
		{daemonlink.EventDispatchQuotaChanged, 0},
		{string(protocol.GenUIEventArtifactUpserted), 0},
		{string(protocol.GenUIEventArtifactPatched), 0},
		{string(protocol.GenUIEventArtifactClosed), 0},
		{string(protocol.GenUIEventActionResolved), 0},
		{string(protocol.GenUIEventIntellectDirective), 0},
		{"future.unknown.event", daemonlink.SectionAll},
	}
	for _, tc := range cases {
		got := daemonlink.RefreshMaskForEvent(daemonlink.Event{Type: tc.eventType})
		if got != tc.want {
			t.Errorf("RefreshMaskForEvent(%q) = %#x, want %#x", tc.eventType, got, tc.want)
		}
	}

	batchMask := daemonlink.RefreshMaskForEvents([]daemonlink.Event{
		{Type: "session.message"},
		{Type: "notification.created"},
		{Type: "usage.reported"},
	})
	wantBatch := daemonlink.SectionSessions | daemonlink.SectionNotifications
	if batchMask != wantBatch {
		t.Fatalf("RefreshMaskForEvents batch = %#x, want %#x", batchMask, wantBatch)
	}
	if batchMask&daemonlink.SectionWork != 0 {
		t.Fatalf("non-work event batch unexpectedly included SectionWork")
	}
}

func TestRefreshForEventsSkipsWorkListOnNonWorkEvents(t *testing.T) {
	d := newFakeRefreshDaemon(t, 550)
	ctx := context.Background()

	snap, err := d.link.LoadFull(ctx)
	if err != nil {
		t.Fatalf("LoadFull: %v", err)
	}
	if len(snap.Work) != 550 {
		t.Fatalf("initial work len = %d, want 550", len(snap.Work))
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 2 {
		t.Fatalf("initial work.list calls = %d, want 2", got)
	}

	// Notification event: only notifications + badge are re-read; work.list is skipped.
	d.mu.Lock()
	d.notifications = append(d.notifications, daemonlink.Notification{ID: "notif-2", Title: "New alert", Level: "warning"})
	d.badge.TotalUnread = 2
	d.mu.Unlock()
	d.resetCalls()

	snap, err = d.link.RefreshForEvents(ctx, snap, []daemonlink.Event{{Type: "notification.created"}})
	if err != nil {
		t.Fatalf("RefreshForEvents(notification.created): %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 0 {
		t.Fatalf("work.list calls on notification event = %d, want 0", got)
	}
	if got := d.callCount(daemonlink.MethodNotificationsList); got != 1 {
		t.Fatalf("notifications.list calls = %d, want 1", got)
	}
	if got := d.callCount(daemonlink.MethodBadgeState); got != 1 {
		t.Fatalf("badge_state calls = %d, want 1", got)
	}
	if d.callCount(daemonlink.MethodSessionList) != 0 || d.callCount(daemonlink.MethodHealth) != 0 {
		t.Fatalf("unexpected unrelated RPCs on notification event: %+v", d.calls)
	}
	if len(snap.Notifications) != 2 || snap.Badge.TotalUnread != 2 || len(snap.Work) != 550 {
		t.Fatalf("notification refresh result = notifs:%d badge:%d work:%d", len(snap.Notifications), snap.Badge.TotalUnread, len(snap.Work))
	}

	// Session message event: only session.list is re-read; work.list is skipped.
	d.mu.Lock()
	d.sessions[0].MessageCount = 7
	d.mu.Unlock()
	d.resetCalls()

	snap, err = d.link.RefreshForEvents(ctx, snap, []daemonlink.Event{{Type: "session.message"}})
	if err != nil {
		t.Fatalf("RefreshForEvents(session.message): %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 0 {
		t.Fatalf("work.list calls on session.message = %d, want 0", got)
	}
	if got := d.callCount(daemonlink.MethodSessionList); got != 1 {
		t.Fatalf("session.list calls = %d, want 1", got)
	}
	if snap.Sessions[0].MessageCount != 7 || len(snap.Work) != 550 {
		t.Fatalf("session refresh result = msgCount:%d work:%d", snap.Sessions[0].MessageCount, len(snap.Work))
	}

	// Non-snapshot events perform zero RPCs.
	d.resetCalls()
	snap, err = d.link.RefreshForEvents(ctx, snap, []daemonlink.Event{
		{Type: daemonlink.EventSessionState},
		{Type: "usage.reported"},
	})
	if err != nil {
		t.Fatalf("RefreshForEvents(non-snapshot): %v", err)
	}
	if got := d.totalCalls(); got != 0 {
		t.Fatalf("total RPC calls for non-snapshot events = %d, want 0", got)
	}

	// Work change event re-reads paginated work.list only.
	d.mu.Lock()
	d.work = append(d.work, daemonlink.Work{WorkID: "work-0551", ProjectID: "proj-1", Kind: "task", Title: "Task 551", Status: "open"})
	d.mu.Unlock()
	d.resetCalls()

	snap, err = d.link.RefreshForEvents(ctx, snap, []daemonlink.Event{{Type: "work.changed"}})
	if err != nil {
		t.Fatalf("RefreshForEvents(work.changed): %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 2 {
		t.Fatalf("work.list calls on work.changed = %d, want 2", got)
	}
	if d.callCount(daemonlink.MethodSessionList) != 0 || d.callCount(daemonlink.MethodNotificationsList) != 0 {
		t.Fatalf("unexpected non-work RPCs on work.changed: %+v", d.calls)
	}
	if len(snap.Work) != 551 {
		t.Fatalf("work len after work.changed = %d, want 551", len(snap.Work))
	}

	// events.truncated performs a full reload.
	d.resetCalls()
	snap, err = d.link.RefreshForEvents(ctx, snap, []daemonlink.Event{{Type: protocol.EventLogTruncatedType}})
	if err != nil {
		t.Fatalf("RefreshForEvents(events.truncated): %v", err)
	}
	if d.callCount(daemonlink.MethodHealth) != 1 || d.callCount(daemonlink.MethodWorkList) != 2 || d.callCount(daemonlink.MethodSessionList) != 1 {
		t.Fatalf("events.truncated did not perform full reload: %+v", d.calls)
	}
}

func TestRefreshPreservesAndUpdatesMissingList(t *testing.T) {
	d := newFakeRefreshDaemon(t, 10)
	d.mu.Lock()
	d.missing[daemonlink.MethodPluginContributions] = true
	d.missing[daemonlink.MethodACPList] = true
	d.mu.Unlock()

	ctx := context.Background()
	snap, err := d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantMissing := []string{"plugins", "agents"}
	if !slices.Equal(snap.Missing, wantMissing) {
		t.Fatalf("initial Missing = %v, want %v", snap.Missing, wantMissing)
	}

	// Refreshing notifications must preserve plugins and agents in Missing.
	snap, err = d.link.Refresh(ctx, snap, daemonlink.SectionNotifications)
	if err != nil {
		t.Fatalf("Refresh(SectionNotifications): %v", err)
	}
	if !slices.Equal(snap.Missing, wantMissing) {
		t.Fatalf("Missing after unrelated refresh = %v, want %v", snap.Missing, wantMissing)
	}

	// Once plugins become available and are refreshed, only agents stays Missing.
	d.mu.Lock()
	delete(d.missing, daemonlink.MethodPluginContributions)
	d.plugins = []daemonlink.Plugin{{ID: "plug-1", Name: "Demo", State: "enabled"}}
	d.mu.Unlock()

	snap, err = d.link.Refresh(ctx, snap, daemonlink.SectionPlugins)
	if err != nil {
		t.Fatalf("Refresh(SectionPlugins): %v", err)
	}
	if !slices.Equal(snap.Missing, []string{"agents"}) {
		t.Fatalf("Missing after plugins refresh = %v, want [agents]", snap.Missing)
	}
	if len(snap.Plugins) != 1 || snap.Plugins[0].ID != "plug-1" {
		t.Fatalf("Plugins = %+v, want plug-1", snap.Plugins)
	}
}

func TestStreamAwareLoadAvoidsWorkListOnUnrelatedEvents(t *testing.T) {
	d := newFakeRefreshDaemon(t, 550)
	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()

	connected := make(chan bool, 4)
	resets := make(chan daemonlink.EventCursorReset, 4)
	events := d.link.SubscribeStream(streamCtx, daemonlink.StreamOptions{
		OnConnected:   func(up bool) { connected <- up },
		OnCursorReset: func(reset daemonlink.EventCursorReset) { resets <- reset },
	})

	select {
	case up := <-connected:
		if !up {
			t.Fatal("expected initial connected=true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SubscribeStream to connect")
	}

	ctx := context.Background()
	// First Load while connected populates the stream-backed cache.
	d.resetCalls()
	snap, err := d.link.Load(ctx)
	if err != nil {
		t.Fatalf("initial Load: %v", err)
	}
	if len(snap.Work) != 550 || d.callCount(daemonlink.MethodWorkList) != 2 {
		t.Fatalf("initial Load work=%d calls=%d", len(snap.Work), d.callCount(daemonlink.MethodWorkList))
	}

	// 1. session.message event: Load must skip paginated work.list.
	d.mu.Lock()
	d.sessions[0].MessageCount = 42
	d.lastSeq = 1
	d.mu.Unlock()
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 1, BootID: "boot-1", Type: "session.message"}
	<-events

	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load after session.message: %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 0 {
		t.Fatalf("work.list calls after session.message = %d, want 0", got)
	}
	if got := d.callCount(daemonlink.MethodSessionList); got != 1 {
		t.Fatalf("session.list calls after session.message = %d, want 1", got)
	}
	if snap.Sessions[0].MessageCount != 42 || len(snap.Work) != 550 {
		t.Fatalf("snap after session.message: msgCount=%d work=%d", snap.Sessions[0].MessageCount, len(snap.Work))
	}

	// 2. notification.created event: Load refreshes notifications+badge only.
	d.mu.Lock()
	d.badge.TotalUnread = 5
	d.lastSeq = 2
	d.mu.Unlock()
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 2, BootID: "boot-1", Type: "notification.created"}
	<-events

	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load after notification.created: %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 0 {
		t.Fatalf("work.list calls after notification.created = %d, want 0", got)
	}
	if snap.Badge.TotalUnread != 5 {
		t.Fatalf("badge unread = %d, want 5", snap.Badge.TotalUnread)
	}

	// 3. usage.reported event: Load performs zero RPCs.
	d.mu.Lock()
	d.lastSeq = 3
	d.mu.Unlock()
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 3, BootID: "boot-1", Type: "usage.reported"}
	<-events

	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load after usage.reported: %v", err)
	}
	if got := d.totalCalls(); got != 0 {
		t.Fatalf("RPC calls after usage.reported = %d, want 0", got)
	}

	// 3b. Explicit out-of-band Load with no new stream events reads fresh state.
	d.mu.Lock()
	d.sessions[0].Title = "Updated out-of-band"
	d.mu.Unlock()
	d.resetCalls()

	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("out-of-band Load: %v", err)
	}
	if snap.Sessions[0].Title != "Updated out-of-band" {
		t.Fatalf("out-of-band Load returned stale session title %q", snap.Sessions[0].Title)
	}
	if d.callCount(daemonlink.MethodSessionList) != 1 || d.callCount(daemonlink.MethodWorkList) != 2 {
		t.Fatalf("out-of-band Load did not perform fresh full read: %+v", d.calls)
	}

	// 4. work.changed event: Load re-reads paginated work.list and reflects the change.
	d.mu.Lock()
	d.work = append(d.work, daemonlink.Work{WorkID: "work-0551", ProjectID: "proj-1", Kind: "task", Title: "From event"})
	d.lastSeq = 4
	d.mu.Unlock()
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 4, BootID: "boot-1", Type: "work.changed"}
	<-events

	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load after work.changed: %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 2 {
		t.Fatalf("work.list calls after work.changed = %d, want 2", got)
	}
	if len(snap.Work) != 551 {
		t.Fatalf("work len after work.changed = %d, want 551", len(snap.Work))
	}

	// 5. Local mutation RPC (work.create) invalidates SectionWork immediately,
	// even before any gateway event arrives on the websocket.
	d.resetCalls()
	if _, err := d.link.CreateWork(ctx, "proj-1", "Local task", ""); err != nil {
		t.Fatalf("CreateWork: %v", err)
	}
	snap, err = d.link.Load(ctx)
	if err != nil {
		t.Fatalf("Load after local CreateWork: %v", err)
	}
	if got := d.callCount(daemonlink.MethodWorkList); got != 2 {
		t.Fatalf("work.list calls after local CreateWork = %d, want 2", got)
	}
	if len(snap.Work) != 552 {
		t.Fatalf("work len after local CreateWork = %d, want 552", len(snap.Work))
	}

	// 6. events.truncated invalidates all sections.
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 4, BootID: "boot-1", Type: protocol.EventLogTruncatedType}
	<-events

	if _, err := d.link.Load(ctx); err != nil {
		t.Fatalf("Load after events.truncated: %v", err)
	}
	if d.callCount(daemonlink.MethodHealth) != 1 || d.callCount(daemonlink.MethodWorkList) != 2 || d.callCount(daemonlink.MethodSessionList) != 1 {
		t.Fatalf("Load after events.truncated did not reload all sections: %+v", d.calls)
	}

	// 7. Daemon bootId change (cursor reset) invalidates all sections.
	d.resetCalls()
	d.eventCh <- daemonlink.Event{Seq: 1, BootID: "boot-2", Type: "usage.reported"}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot-1" || reset.BootID != "boot-2" {
			t.Fatalf("unexpected cursor reset = %+v", reset)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnCursorReset")
	}
	<-events

	if _, err := d.link.Load(ctx); err != nil {
		t.Fatalf("Load after bootId change: %v", err)
	}
	if d.callCount(daemonlink.MethodHealth) != 1 || d.callCount(daemonlink.MethodWorkList) != 2 {
		t.Fatalf("Load after bootId change did not reload all sections: %+v", d.calls)
	}

	// 8. Stopping the stream disables the stream-backed cache so Load always does a full read.
	cancelStream()
	for range events {
	}
	d.resetCalls()
	if _, err := d.link.Load(ctx); err != nil {
		t.Fatalf("Load without active stream: %v", err)
	}
	if d.callCount(daemonlink.MethodHealth) != 1 || d.callCount(daemonlink.MethodWorkList) != 2 {
		t.Fatalf("Load without active stream did not do full load: %+v", d.calls)
	}
}

func TestStreamAwareLoadConcurrentRaceSafety(t *testing.T) {
	d := newFakeRefreshDaemon(t, 25)
	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()

	connected := make(chan bool, 2)
	events := d.link.SubscribeStream(streamCtx, daemonlink.StreamOptions{
		OnConnected: func(up bool) { connected <- up },
	})
	<-connected

	ctx := context.Background()
	if _, err := d.link.Load(ctx); err != nil {
		t.Fatalf("initial Load: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range events {
		}
	}()

	types := []string{"session.message", "notification.created", "work.changed", "theme.changed", "usage.reported"}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 40; i++ {
			d.eventCh <- daemonlink.Event{Seq: int64(i), BootID: "boot-1", Type: types[i%len(types)]}
			if i%10 == 0 {
				d.link.InvalidateSnapshot()
			}
		}
	}()

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				snap, err := d.link.Load(ctx)
				if err != nil {
					t.Errorf("concurrent Load: %v", err)
					return
				}
				if len(snap.Work) != 25 {
					t.Errorf("concurrent Load work len = %d, want 25", len(snap.Work))
					return
				}
			}
		}()
	}

	time.Sleep(150 * time.Millisecond)
	cancelStream()
	wg.Wait()
}

func TestProjectRemovedEventRefreshMask(t *testing.T) {
	want := daemonlink.SectionProjects | daemonlink.SectionWork | daemonlink.SectionSessions
	if got := daemonlink.RefreshMaskForEvent(daemonlink.Event{Type: "project.removed"}); got != want {
		t.Fatalf("RefreshMaskForEvent(project.removed) = %v, want %v", got, want)
	}
}
