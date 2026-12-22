package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func (d *agentDaemon) notifications() []client.NotificationItem {
	d.t.Helper()
	var items []client.NotificationItem
	d.call(client.MethodNotificationsList, nil, &items)
	return items
}

func (d *agentDaemon) unread() int64 {
	d.t.Helper()
	var badge protocol.NotificationBadgeState
	d.call(client.MethodNotificationBadgeState, nil, &badge)
	return badge.TotalUnread
}

// expect waits until a session caused exactly these notifications, newest last.
func (d *agentDaemon) expect(session string, want ...string) []client.NotificationItem {
	d.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var got []client.NotificationItem
		var titles []string
		for _, item := range d.notifications() {
			if item.SessionID == session {
				got = append([]client.NotificationItem{item}, got...)
				titles = append([]string{item.Title}, titles...)
			}
		}
		if strings.Join(titles, "|") == strings.Join(want, "|") {
			return got
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("notifications = %q, want %q", titles, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (d *agentDaemon) session(title string) string {
	d.t.Helper()
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": title}, &session)
	return session.ID
}

func (d *agentDaemon) send(session, text string) {
	d.t.Helper()
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session, "text": text}, nil)
}

func (d *agentDaemon) reach(session string, status agentsession.Status) agentsession.State {
	d.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": session}, &state)
		if state.Status == status {
			return state
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the session never got %s: %+v", status, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAnAgentThatWantsAttentionNotifies(t *testing.T) {
	d := startAgentDaemon(t)

	done := d.session("Roses")
	d.send(done, "say hello")
	d.rest(done)
	item := d.expect(done, "Test Agent is done")[0]
	if item.Body != "Roses" || item.ProjectID != d.project.ID || item.Level != client.NotificationSuccess || item.Alert {
		t.Errorf("notification = %+v", item)
	}

	failed := d.session("Tulips")
	d.send(failed, "crash")
	d.rest(failed)
	if item := d.expect(failed, "Test Agent could not finish")[0]; item.Level != client.NotificationError || !item.Alert {
		t.Errorf("notification = %+v", item)
	}

	asked := d.session("Lilies")
	d.send(asked, "ask")
	state := d.reach(asked, agentsession.StatusAwaitingPermission)
	if item := d.expect(asked, "Test Agent is waiting for your answer")[0]; !item.Alert {
		t.Errorf("notification = %+v", item)
	}
	d.call(client.MethodSessionPermissionRespond, map[string]string{
		"sessionId": asked, "permissionId": state.Permissions[0].ID, "choiceId": "once",
	}, nil)
	d.rest(asked)
	d.expect(asked, "Test Agent is waiting for your answer", "Test Agent is done")
	if got, want := d.unread(), int64(len(d.notifications())); got != want {
		t.Errorf("unread = %d, listed = %d", got, want)
	}
}

// TestWhatTheUserEndedDoesNotNotify ends turns by hand: whoever did that knows.
func TestWhatTheUserEndedDoesNotNotify(t *testing.T) {
	d := startAgentDaemon(t)

	stopped := d.session("Stopped")
	d.send(stopped, "hang")
	d.reach(stopped, agentsession.StatusRunning)
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": stopped}, nil)
	d.rest(stopped)

	refused := d.session("Refused")
	d.send(refused, "ask strict")
	state := d.reach(refused, agentsession.StatusAwaitingPermission)
	d.call(client.MethodSessionPermissionRespond, map[string]string{
		"sessionId": refused, "permissionId": state.Permissions[0].ID, "choiceId": "never",
	}, nil)
	d.rest(refused)

	// A later turn proves that nothing is still on its way.
	after := d.session("After")
	d.send(after, "say hello")
	d.expect(after, "Test Agent is done")
	d.expect(stopped)
	d.expect(refused, "Test Agent is waiting for your answer")
}

func TestNotificationsOutliveTheDaemon(t *testing.T) {
	started := startTestDaemon(t, nil)
	var first client.NotificationItem
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "One", SessionID: "session-1"}, &first)
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Two"}, nil)
	dir := started.dir
	if err := started.daemon.Close(testContext(t)); err != nil {
		t.Fatal(err)
	}

	again := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	var third client.NotificationItem
	call(t, again, client.MethodNotificationsPush, client.NotificationPush{Title: "Three"}, &third)
	var items []client.NotificationItem
	call(t, again, client.MethodNotificationsList, nil, &items)
	if len(items) != 3 || items[0].Title != "Three" || items[2] != first {
		t.Fatalf("notifications = %+v", items)
	}
	if third.ID == items[1].ID || third.ID == first.ID {
		t.Errorf("the id %s was given twice", third.ID)
	}
	var badge protocol.NotificationBadgeState
	call(t, again, client.MethodNotificationBadgeState, nil, &badge)
	if badge.TotalUnread != 3 {
		t.Errorf("unread = %d", badge.TotalUnread)
	}
}

func TestBrokenNotificationsDoNotStopTheDaemon(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Lost"}, nil)
	dir := started.dir
	if err := started.daemon.Close(testContext(t)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, notificationsFileName)
	if err := os.WriteFile(path, []byte(`{"items":[{`), 0o600); err != nil {
		t.Fatal(err)
	}

	again := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	var badge protocol.NotificationBadgeState
	call(t, again, client.MethodNotificationBadgeState, nil, &badge)
	var items []client.NotificationItem
	call(t, again, client.MethodNotificationsList, nil, &items)
	if len(items) != 0 || badge.TotalUnread != 0 {
		t.Errorf("listed = %d, unread = %d, want nothing", len(items), badge.TotalUnread)
	}
	if raw, err := os.ReadFile(path + ".broken"); err != nil || string(raw) != `{"items":[{` {
		t.Errorf("the broken file was not kept: %q, %v", raw, err)
	}
}

// TestUnreadWithoutNotificationsStartsOver opens the data of a version that kept
// the count alone.
func TestUnreadWithoutNotificationsStartsOver(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Lost"}, nil)
	dir := started.dir
	if err := started.daemon.Close(testContext(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, notificationsFileName)); err != nil {
		t.Fatal(err)
	}
	again := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dir })
	var badge protocol.NotificationBadgeState
	call(t, again, client.MethodNotificationBadgeState, nil, &badge)
	if badge.TotalUnread != 0 {
		t.Errorf("unread = %d, want nothing", badge.TotalUnread)
	}
}

func TestANotificationThatCanNotBeCountedIsNotListed(t *testing.T) {
	started := startTestDaemon(t, nil)
	call(t, started, client.MethodNotificationsPush, client.NotificationPush{Title: "Kept"}, nil)
	settings := started.daemon.settings
	settings.mu.Lock()
	path := settings.path
	// A file in the place of the directory.
	settings.path = filepath.Join(path, "settings.json")
	settings.mu.Unlock()
	if _, err := started.daemon.notify(client.NotificationPush{Title: "Uncounted"}); err == nil {
		t.Fatal("the count was not stored and nobody was told")
	}
	settings.mu.Lock()
	settings.path = path
	settings.mu.Unlock()
	items := started.daemon.notifications.List(0)
	if len(items) != 1 || items[0].Title != "Kept" || started.daemon.currentBadge().TotalUnread != 1 {
		t.Errorf("listed = %+v, unread = %d", items, started.daemon.currentBadge().TotalUnread)
	}
}

func TestTheFeedKeepsTheNewest(t *testing.T) {
	feed, err := loadNotifications(filepath.Join(t.TempDir(), notificationsFileName), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxNotifications+20; i++ {
		if _, err := feed.Push(client.NotificationPush{Title: "tick"}); err != nil {
			t.Fatal(err)
		}
	}
	items := feed.List(maxNotifications * 2)
	if len(items) != maxNotifications || items[0].ID != "notification-520" {
		t.Errorf("kept %d, newest %s", len(items), items[0].ID)
	}
}

// TestUnreadCountsEveryNotification pushes from many sides at once.
func TestUnreadCountsEveryNotification(t *testing.T) {
	started := startTestDaemon(t, nil)
	const pushes = 40
	var wait sync.WaitGroup
	failures := make(chan error, pushes)
	for i := 0; i < pushes; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := started.daemon.notify(client.NotificationPush{Title: "tick"})
			failures <- err
		}()
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := started.daemon.currentBadge().TotalUnread; got != pushes {
		t.Errorf("unread = %d, want %d", got, pushes)
	}
}

// TestTheLogKeepsSecrets runs a day in the life of a daemon and reads its log.
func TestTheLogKeepsSecrets(t *testing.T) {
	d := startAgentDaemon(t)
	session := d.session("Private title")
	d.send(session, "say the-users-words")
	d.rest(session)
	d.expect(session, "Test Agent is done")
	d.send(session, "crash the-users-words")
	d.rest(session)
	d.expect(session, "Test Agent is done", "Test Agent could not finish")
	var pairing struct{ Code string }
	d.call(client.MethodPairingCreate, map[string]string{"deviceName": "phone"}, &pairing)
	if err := d.daemon.local.RegisterMethod("test.fail", func(context.Context, json.RawMessage) (any, error) {
		return nil, errors.New("upstream refused api_key=the-provider-key")
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.try("test.fail", map[string]string{"text": "the-params"}, nil); err == nil {
		t.Fatal("the failing call succeeded")
	}
	dir := d.dir
	if err := d.daemon.Close(testContext(t)); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, logsDirName, logFileName))
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	for _, want := range []string{"daemon started", "moment=started", "moment=done", "moment=failed", session, "method=test.fail", "upstream refused", "daemon stopped"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log misses %q", want)
		}
	}
	for _, secret := range []string{"the-users-words", "Private title", "the-provider-key", "the-params", pairing.Code} {
		if secret == "" || strings.Contains(log, secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
	if t.Failed() {
		t.Log(log)
	}
}

func TestADaemonWithoutALogFileStillStarts(t *testing.T) {
	var said strings.Builder
	started := startTestDaemon(t, func(cfg *Config) {
		cfg.Log = &said
		if err := os.WriteFile(filepath.Join(cfg.DataDir, logsDirName), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	call(t, started, client.MethodNotificationsList, nil, nil)
	if !strings.Contains(said.String(), "without a log file") {
		t.Errorf("the daemon said %q", said.String())
	}
}
