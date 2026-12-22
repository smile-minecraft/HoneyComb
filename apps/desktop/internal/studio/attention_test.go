package studio

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// desktopRecorder is a desktop that remembers what the window asked of it.
type desktopRecorder struct {
	focused   bool
	alerts    []Alert
	withdrawn []string
	badge     int64
}

func (d *desktopRecorder) host() AttentionHost {
	return AttentionHost{
		Focused:  func() bool { return d.focused },
		Alert:    func(alert Alert) { d.alerts = append(d.alerts, alert) },
		Withdraw: func(id string) { d.withdrawn = append(d.withdrawn, id) },
		Badge:    func(unread int64) { d.badge = unread },
	}
}

// attentionWindow is a live window without a mounted view: every request to the
// daemon runs inline, and the test decides when the window looks at it again.
type attentionWindow struct {
	*Model
	t       *testing.T
	daemon  *daemonlink.Link
	desktop *desktopRecorder
	session daemonlink.Session
}

func openAttentionWindow(t *testing.T) *attentionWindow {
	t.Helper()
	_, link, _, session, _ := startSeededDaemon(t, false)
	model, err := Open(daemontest.Context(t), Options{Platform: app.PlatformMacOS, Link: link})
	if err != nil {
		t.Fatalf("Open live: %v", err)
	}
	t.Cleanup(model.Close)
	w := &attentionWindow{Model: model, t: t, daemon: link, desktop: &desktopRecorder{}, session: session}
	model.OnAttention(w.desktop.host())
	return w
}

// push stores a notification on the daemon and returns its id.
func (w *attentionWindow) push(params map[string]any) string {
	w.t.Helper()
	var item daemonlink.Notification
	if err := w.daemon.Call(daemontest.Context(w.t), daemonlink.MethodNotificationsPush, params, &item); err != nil {
		w.t.Fatalf("notifications.push: %v", err)
	}
	return item.ID
}

// look applies what the daemon has now, as an event would.
func (w *attentionWindow) look(events ...daemonlink.Event) {
	w.t.Helper()
	snap, err := w.daemon.Load(daemontest.Context(w.t))
	if err != nil {
		w.t.Fatal(err)
	}
	w.applyEvents(events, snap)
}

// unread is the count the daemon keeps.
func (w *attentionWindow) unread() int64 {
	w.t.Helper()
	snap, err := w.daemon.Load(daemontest.Context(w.t))
	if err != nil {
		w.t.Fatal(err)
	}
	return snap.Badge.TotalUnread
}

func (w *attentionWindow) open(sessionID string) {
	w.t.Helper()
	w.act(func() error { return w.showSession(sessionID) })
	if w.live.session != sessionID {
		w.t.Fatalf("open session = %q, want %q", w.live.session, sessionID)
	}
}

func TestNewNotificationAlertsOnce(t *testing.T) {
	w := openAttentionWindow(t)
	if len(w.desktop.alerts) != 0 || w.desktop.badge != 1 {
		t.Fatalf("a window that opens shows alerts %+v and badge %d, want no alert for old news and badge 1",
			w.desktop.alerts, w.desktop.badge)
	}
	id := w.push(map[string]any{"title": "Codex is done", "body": "live-session", "sessionId": w.session.ID, "projectId": w.session.ProjectID})
	w.look()
	w.look()
	want := []Alert{{ID: id, Group: w.session.ID, Title: "Codex is done", Body: "live-session"}}
	if !reflect.DeepEqual(w.desktop.alerts, want) {
		t.Errorf("alerts = %+v, want %+v", w.desktop.alerts, want)
	}
	if w.desktop.badge != 2 {
		t.Errorf("badge = %d, want 2", w.desktop.badge)
	}
}

func TestOpenConversationIsReadWhileTheUserLooksAtIt(t *testing.T) {
	w := openAttentionWindow(t)
	w.open(w.session.ID)

	w.desktop.focused = true
	w.push(map[string]any{"title": "Codex is done", "sessionId": w.session.ID})
	w.look()
	if len(w.desktop.alerts) != 0 || w.desktop.badge != 1 || w.unread() != 1 {
		t.Errorf("alerts = %+v, badge %d, daemon %d: want the open conversation read without an alert",
			w.desktop.alerts, w.desktop.badge, w.unread())
	}

	w.desktop.focused = false
	id := w.push(map[string]any{"title": "Codex is waiting for your answer", "sessionId": w.session.ID})
	w.look()
	if len(w.desktop.alerts) != 1 || w.desktop.badge != 2 {
		t.Fatalf("alerts = %+v, badge %d: want an alert while the user is away", w.desktop.alerts, w.desktop.badge)
	}
	w.desktop.focused = true
	w.Focused()
	if !reflect.DeepEqual(w.desktop.withdrawn, []string{id}) || w.desktop.badge != 1 || w.unread() != 1 {
		t.Errorf("withdrawn = %v, badge %d, daemon %d: want the alert gone once the user is back",
			w.desktop.withdrawn, w.desktop.badge, w.unread())
	}
}

func TestOpenNotificationShowsItsConversation(t *testing.T) {
	w := openAttentionWindow(t)
	ctx := daemontest.Context(t)
	other, err := w.daemon.RegisterProject(ctx, "Garden", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := w.daemon.CreateSession(ctx, other.ID, "Plant roses", "")
	if err != nil {
		t.Fatal(err)
	}
	id := w.push(map[string]any{"title": "Codex is done", "sessionId": session.ID, "projectId": other.ID})
	w.look()
	w.Shell().OpenSettings()
	w.Shell().OpenNotifications()

	w.OpenNotification(id)
	if w.live.session != session.ID || w.Shell().Rail().ActiveProjectID() != other.ID {
		t.Errorf("open session %q of project %q, want %q of %q (status %q)",
			w.live.session, w.Shell().Rail().ActiveProjectID(), session.ID, other.ID, w.status.Peek())
	}
	if w.Shell().Notifications().IsOpen() || w.Shell().SettingsOpen() {
		t.Error("the conversation is still covered")
	}
	w.look()
	if item, ok := w.Shell().Notifications().Find(id); !ok || !item.Read {
		t.Errorf("notification = %+v, want it read", item)
	}
	if w.desktop.badge != 1 || w.unread() != 1 {
		t.Errorf("badge %d, daemon %d, want 1", w.desktop.badge, w.unread())
	}
}

func TestOpenNotificationWithoutAConversation(t *testing.T) {
	w := openAttentionWindow(t)
	w.OpenNotification("notification-of-another-day")
	if !w.Shell().Notifications().IsOpen() {
		t.Error("an unknown notification does not lead to the drawer")
	}
	id := w.push(map[string]any{"title": "Codex is done", "sessionId": "session-gone"})
	w.look()
	w.OpenNotification(id)
	if got := w.status.Peek(); got != "This conversation does not exist any more." {
		t.Errorf("status = %q", got)
	}
}

func TestManyNotificationsAlertForTheNewest(t *testing.T) {
	w := openAttentionWindow(t)
	var ids []string
	for range maxAlertsAtOnce + 2 {
		ids = append(ids, w.push(map[string]any{"title": "Codex is done"}))
	}
	w.look()
	var alerted []string
	for _, alert := range w.desktop.alerts {
		alerted = append(alerted, alert.ID)
	}
	if want := ids[len(ids)-maxAlertsAtOnce:]; !reflect.DeepEqual(alerted, want) {
		t.Errorf("alerted = %v, want %v", alerted, want)
	}
	if want := int64(len(ids) + 1); w.desktop.badge != want {
		t.Errorf("badge = %d, want %d", w.desktop.badge, want)
	}
}

// TestMoreUnreadThanAListShowsCanBeCleared leaves the user away for long.
func TestMoreUnreadThanAListShowsCanBeCleared(t *testing.T) {
	w := openAttentionWindow(t)
	const pushes = 130
	for range pushes {
		w.push(map[string]any{"title": "Codex is done", "projectId": w.session.ProjectID})
	}
	w.look()
	if w.desktop.badge != pushes+1 || len(w.shell.Notifications().UnreadItems()) != pushes+1 {
		t.Fatalf("badge = %d, listed unread = %d, want %d", w.desktop.badge, len(w.shell.Notifications().UnreadItems()), pushes+1)
	}
	// This one comes in while the user reaches for the button.
	late := w.push(map[string]any{"title": "Codex is waiting for your answer"})
	w.act(func() error {
		ack, err := w.shell.AcknowledgeAll()
		w.markReadOnDaemon(ack)
		return err
	})
	if w.unread() != 1 {
		t.Errorf("the daemon counts %d unread, want only the late one", w.unread())
	}
	w.look()
	if item, _ := w.shell.Notifications().Find(late); item.Read || w.desktop.badge != 1 {
		t.Errorf("late notification = %+v, badge %d, want it unread", item, w.desktop.badge)
	}
}

// TestReadingAgainAfterTheDaemonDidNotHear loses one acknowledgement.
func TestReadingAgainAfterTheDaemonDidNotHear(t *testing.T) {
	w := openAttentionWindow(t)
	id := w.push(map[string]any{"title": "Codex is done", "projectId": w.session.ProjectID})
	w.look()

	gone, err := daemonlink.Dial(app.Endpoint{SocketPath: filepath.Join(t.TempDir(), "gone.sock")}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	w.live.link = gone
	w.act(func() error { return w.readNotification(id) })
	if item, _ := w.shell.Notifications().Find(id); item.Read || w.desktop.badge != 2 || w.shell.Rail().ProjectUnread(w.session.ProjectID) != 2 {
		t.Errorf("notification = %+v, badge %d, want it unread as on the daemon", item, w.desktop.badge)
	}

	w.live.link = w.daemon
	w.act(func() error { return w.readNotification(id) })
	w.look()
	if item, _ := w.shell.Notifications().Find(id); !item.Read || w.desktop.badge != 1 || w.unread() != 1 {
		t.Errorf("notification = %+v, badge %d, daemon %d: want it read", item, w.desktop.badge, w.unread())
	}
}

// TestLateUsageAnswerIsDropped lets the answer about the conversation the user
// left arrive after the one about the conversation they opened.
func TestLateUsageAnswerIsDropped(t *testing.T) {
	w := openAttentionWindow(t)
	for _, session := range []string{"left", "opened"} {
		usage := protocol.UsageAndContextSnapshot{
			SessionID: session, ProjectID: w.session.ProjectID, UpdatedAt: time.Now(),
			Context: protocol.ContextThreshold{UsedTokens: 10, MaxTokens: 100, Percent: 10},
		}
		if err := w.daemon.Call(daemontest.Context(t), daemonlink.MethodUsageReport, usage, nil); err != nil {
			t.Fatal(err)
		}
	}
	answers := make(chan func(), 1)
	w.post = func(apply func()) { answers <- apply }
	w.loadUsage("left")
	late := <-answers
	w.loadUsage("opened")
	(<-answers)()
	late()
	if usage, ok := w.shell.Usage().Snapshot(); !ok || usage.SessionID != "opened" {
		t.Errorf("usage = %+v, want the one of the open conversation", usage)
	}
}

func TestEmojiInANotificationDoesNotStopTheWindow(t *testing.T) {
	w := openAttentionWindow(t)
	bee, family := string(rune(0x1F41D)), string([]rune{0x1F468, 0x200D, 0x1F469})
	w.push(map[string]any{"title": "Codex is done", "body": "Fix the " + bee + " logo " + family})
	w.push(map[string]any{"title": bee})
	w.look()
	if status := w.status.Peek(); status != "" {
		t.Fatalf("status = %q, want the snapshot applied", status)
	}
	if len(w.desktop.alerts) != 2 || w.desktop.alerts[0].Body != "Fix the logo" || w.desktop.alerts[1].Title != "Notification" {
		t.Errorf("alerts = %+v", w.desktop.alerts)
	}
}

func TestMissingEventsReloadTheOpenConversation(t *testing.T) {
	w := openAttentionWindow(t)
	w.open(w.session.ID)
	before := len(w.Shell().Stage().Conversation().Messages())
	if _, err := w.daemon.Send(daemontest.Context(t), w.session.ID, "Sent while events were lost"); err != nil {
		t.Fatal(err)
	}
	w.look(daemonlink.Event{Type: daemonlink.EventSessionUpdated})
	if got := len(w.Shell().Stage().Conversation().Messages()); got != before {
		t.Fatalf("messages = %d before the gap was reported, want %d", got, before)
	}
	w.look(daemonlink.Event{Type: protocol.EventLogTruncatedType})
	messages := w.Shell().Stage().Conversation().Messages()
	if len(messages) != before+1 || messages[before].Text != "Sent while events were lost" {
		t.Errorf("messages = %+v, want the lost one too", messages)
	}
}

// TestRestartedDaemonReloadsTheOpenConversation restarts the daemon with a
// message in between that no event of the last boot tells about.
func TestRestartedDaemonReloadsTheOpenConversation(t *testing.T) {
	daemon, link, project, session, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: link})
	model.act(func() error { return model.showSession(session.ID) })
	waitUntil(t, tt, daemonlink.DefaultTimeout, func() bool {
		// The stream has to know the first boot before another one counts as a
		// restart.
		_ = link.Call(context.Background(), daemonlink.MethodSessionCreate,
			map[string]any{"projectId": project.ID, "title": "probe"}, nil)
		return model.LiveReloads() > 0
	}, "the stream delivers events")
	daemon.Stop()

	const text = "Sent while the window was not connected"
	aside := daemontest.StartIn(t, daemontest.Binary(t), daemon.DataDir, daemon.Socket+"2")
	other, err := daemonlink.Dial(app.Endpoint{SocketPath: aside.Socket}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Send(daemontest.Context(t), session.ID, text); err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	aside.Stop()

	daemontest.StartIn(t, daemontest.Binary(t), daemon.DataDir, daemon.Socket)
	waitUntil(t, tt, 4*daemonlink.DefaultTimeout, func() bool {
		for _, message := range model.Shell().Stage().Conversation().Messages() {
			if message.Text == text {
				return true
			}
		}
		return false
	}, "the open conversation has the message")
}

func TestLoadAgainOutlastsFailures(t *testing.T) {
	attempts, reported := 0, 0
	snap, ok := loadAgain(context.Background(), func(context.Context) (daemonlink.Snapshot, error) {
		if attempts++; attempts < 3 {
			return daemonlink.Snapshot{}, errors.New("not yet")
		}
		return daemonlink.Snapshot{Projects: []daemonlink.Project{{ID: "p"}}}, nil
	}, func(error) { reported++ })
	if !ok || len(snap.Projects) != 1 || attempts != 3 || reported != 1 {
		t.Errorf("ok %v, projects %d, attempts %d, reported %d; want the third answer and one report",
			ok, len(snap.Projects), attempts, reported)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if _, ok := loadAgain(ctx, func(context.Context) (daemonlink.Snapshot, error) {
		cancel()
		return daemonlink.Snapshot{}, context.Canceled
	}, func(error) { t.Error("a closed window reports a failure") }); ok {
		t.Error("a closed window got a snapshot")
	}
}

func TestDrawerStartsWithTheNewestNotification(t *testing.T) {
	_, link, _, _, _ := startSeededDaemon(t, false)
	for _, title := range []string{"First", "Second"} {
		if err := link.Call(daemontest.Context(t), daemonlink.MethodNotificationsPush, map[string]any{"title": title}, nil); err != nil {
			t.Fatal(err)
		}
	}
	model, tt := openLiveWindow(t, Options{Link: link})
	model.act(func() error { model.Shell().OpenNotifications(); return nil })
	waitUntil(t, tt, daemonlink.DefaultTimeout, func() bool { return tt.HasText("First") }, "the drawer is open")
	texts := tt.Texts()
	first, second := slices.Index(texts, "First"), slices.Index(texts, "Second")
	if second < 0 || second > first {
		t.Errorf("First is text %d and Second %d of %q", first, second, texts)
	}
}

func TestSinceWhenUsesTheClockOfTheUser(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 30, 0, 0, time.Local)
	if got := sinceWhen(now.Add(-time.Hour).UTC(), now); got != "08:30" {
		t.Errorf("an hour ago = %q", got)
	}
	if got := sinceWhen(now.Add(-24*time.Hour).UTC(), now); got != "Dec 21, 09:30" {
		t.Errorf("a day ago = %q", got)
	}
}
