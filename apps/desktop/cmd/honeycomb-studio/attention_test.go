package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// TestMain runs the tests inside an app on a desktop that is not there, so the
// calls to the system are made for real and seen by nobody.
func TestMain(m *testing.M) { os.Exit(apptest.Run(m)) }

func TestAlertReachesTheSystemAndIsTakenBack(t *testing.T) {
	apptest.Reset()
	alerts := systemAlerts{}
	alerts.show(studio.Alert{ID: "notification-1", Group: "session-1", Title: "Codex is done", Body: "Fix the parser"})
	deadline := time.Now().Add(5 * time.Second)
	for len(apptest.Notifications()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	shown := apptest.Notifications()
	if len(shown) != 1 || shown[0].ID != "notification-1" || shown[0].Group != "session-1" ||
		shown[0].Title != "Codex is done" || shown[0].Body != "Fix the parser" {
		t.Fatalf("notifications = %+v", shown)
	}
	alerts.withdraw("notification-1")
	if left := apptest.Notifications(); len(left) != 0 || len(alerts) != 0 {
		t.Errorf("notifications = %+v after they were read, %d remembered", left, len(alerts))
	}
}

func TestIconCountsUnreadNotifications(t *testing.T) {
	apptest.Reset()
	model, err := studio.NewDemoModel(time.Now, app.PlatformMacOS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	window := mygo.NewWindow(mygo.WindowOptions{Content: ui.View(model.View)})
	t.Cleanup(window.Close)
	var unread int64
	// The window draws on the main thread, and the model belongs to it.
	mygo.RunOnMain(func() {
		err = model.Shell().PushNotification(app.Notification{ID: "n", Title: "Codex is done", Severity: app.SeverityInfo})
		unread = model.Shell().Notifications().Unread()
		newStudioWindow(model, window).callForAttention()
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := apptest.Badge(), strconv.FormatInt(unread, 10); got != want {
		t.Errorf("badge = %q, want %q", got, want)
	}
}
