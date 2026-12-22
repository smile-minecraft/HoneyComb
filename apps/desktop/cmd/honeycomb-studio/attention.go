package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// callForAttention lets the model reach a user who is not looking at the
// window: with notifications of the system and a number on the app icon.
func (w *studioWindow) callForAttention() {
	alerts := systemAlerts{}
	w.model.OnAttention(studio.AttentionHost{
		Focused:  w.window.IsFocused,
		Alert:    alerts.show,
		Withdraw: alerts.withdraw,
		Badge:    func(unread int64) { mygo.App.SetBadgeCount(int(unread)) },
	})
	w.window.OnFocus(w.model.Focused)
}

// systemAlerts are the notifications this run handed to the system, by id. A
// notification goes away only through the value that was shown. It belongs to
// the main thread.
type systemAlerts map[string]systemAlert

type systemAlert struct {
	notification *mygo.Notification
	// giveUp stops waiting for the user to allow notifications.
	giveUp context.CancelFunc
}

// show hands a notification to the system. The first one asks the user for
// permission and waits for the answer, so nothing here waits for it. A user who
// said no is not told about it again.
func (a systemAlerts) show(alert studio.Alert) {
	if !mygo.NotificationsSupported() {
		return
	}
	ctx, giveUp := context.WithCancel(context.Background())
	shown := systemAlert{giveUp: giveUp, notification: mygo.NewNotification(mygo.NotificationOptions{
		ID: alert.ID, Group: alert.Group, Title: alert.Title, Body: alert.Body,
	})}
	a[alert.ID] = shown
	go func() {
		err := shown.notification.ShowContext(ctx)
		if err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "honeycomb-studio: notification not shown: %v\n", err)
		}
	}()
}

// withdraw takes a notification back, also one that still waits for permission.
func (a systemAlerts) withdraw(id string) {
	if shown, ok := a[id]; ok {
		delete(a, id)
		shown.giveUp()
		shown.notification.Close()
	}
}
