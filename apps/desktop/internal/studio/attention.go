package studio

import (
	"context"
	"errors"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// maxAlertsAtOnce bounds how many notifications reach the desktop together. A
// computer that wakes up after a night of work shows the newest ones; the drawer
// and the counter have the rest.
const maxAlertsAtOnce = 3

// Alert is one notification for the desktop.
type Alert struct {
	// ID is what a click hands to Model.OpenNotification.
	ID string
	// Group is the conversation the alert is about, if it is about one.
	Group string
	Title string
	Body  string
}

// AttentionHost reaches a user who may be looking at another app. Its functions
// run on the main thread and must not wait for the user.
type AttentionHost struct {
	// Focused reports whether the user is in the window.
	Focused func() bool
	// Alert shows a notification on the desktop.
	Alert func(Alert)
	// Withdraw takes back an alert the user has no more use for.
	Withdraw func(id string)
	// Badge shows the number of unread notifications on the app icon.
	Badge func(unread int64)
}

// attentionState is what the window told its host.
type attentionState struct {
	host *AttentionHost
	// seen has the notifications of the last look, nil before the first one.
	seen map[string]bool
	// alerted has the alerts that were not withdrawn.
	alerted map[string]bool
	badge   int64
}

// OnAttention sets the host that reaches the user outside of the window.
func (m *Model) OnAttention(host AttentionHost) {
	m.attention.host = &host
	host.Badge(m.shell.Notifications().Unread())
	m.attention.badge = m.shell.Notifications().Unread()
	m.attend()
}

// Focused tells the window that the user came to it.
func (m *Model) Focused() {
	m.attend()
	m.refreshAgents()
	m.renewPullRequests()
	m.refresh()
}

// attend brings the desktop in step with the notifications. What the user is
// looking at counts as read, a new notification about anything else becomes an
// alert, and an alert that was read in the meantime goes away. The
// notifications a window finds when it opens are old news: they only count.
func (m *Model) attend() {
	host := m.attention.host
	if m.mode != ModeLive {
		return
	}
	center := m.shell.Notifications()
	if host != nil && host.Focused() && m.selectedSessionOpen() {
		for _, item := range center.UnreadItems() {
			if item.SessionID == m.live.session {
				if err := m.readNotification(item.ID); err != nil {
					m.status.Set(err.Error())
				}
			}
		}
	}
	items := center.Items()
	seen := make(map[string]bool, len(items))
	var fresh []app.Notification
	for _, item := range items {
		seen[item.ID] = true
		if m.attention.seen != nil && !m.attention.seen[item.ID] && !item.Read {
			fresh = append(fresh, item)
		}
	}
	m.attention.seen = seen
	if host == nil {
		return
	}
	if len(fresh) > maxAlertsAtOnce {
		fresh = fresh[len(fresh)-maxAlertsAtOnce:]
	}
	for _, item := range fresh {
		if m.attention.alerted == nil {
			m.attention.alerted = map[string]bool{}
		}
		m.attention.alerted[item.ID] = true
		host.Alert(Alert{ID: item.ID, Group: item.SessionID, Title: item.Title, Body: item.Body})
	}
	for id := range m.attention.alerted {
		if item, ok := center.Find(id); !ok || item.Read {
			delete(m.attention.alerted, id)
			host.Withdraw(id)
		}
	}
	m.showUnread()
}

// showUnread brings the number on the app icon up to date.
func (m *Model) showUnread() {
	unread := m.shell.Notifications().Unread()
	if m.attention.host == nil || unread == m.attention.badge {
		return
	}
	m.attention.badge = unread
	m.attention.host.Badge(unread)
}

// selectedSessionOpen reports whether the stage shows a conversation.
func (m *Model) selectedSessionOpen() bool {
	_, ok := m.selectedSession()
	return ok && m.live.session == m.shell.Sidebar().SelectedID()
}

// OpenNotification reads a notification and shows the conversation it is about.
// One without a conversation, or that the window does not know, is looked up in
// the drawer.
func (m *Model) OpenNotification(id string) {
	m.act(func() error {
		item, ok := m.shell.Notifications().Find(id)
		if ok {
			if err := m.readNotification(id); err != nil {
				return err
			}
		}
		if item.SessionID == "" {
			m.shell.OpenNotifications()
			return nil
		}
		m.shell.CloseNotifications()
		m.shell.CloseSettings()
		return m.showSession(item.SessionID)
	})
}

// showSession opens a conversation of any project.
func (m *Model) showSession(sessionID string) error {
	for _, session := range m.Snapshot().Sessions {
		if session.ID != sessionID {
			continue
		}
		if m.shell.Rail().Mode() != rail.ModeProject || m.shell.Rail().ActiveProjectID() != session.ProjectID {
			if _, err := m.shell.SelectProject(session.ProjectID); err != nil {
				return err
			}
			m.applyProjectData()
		}
		_, err := m.shell.SelectChannel(sessionID)
		return err
	}
	return errors.New("This conversation does not exist any more.")
}

// readNotification marks one notification read, here and on the daemon.
func (m *Model) readNotification(id string) error {
	ack, err := m.shell.AcknowledgeNotification(id)
	if err == nil {
		m.markReadOnDaemon(ack)
	}
	return err
}

// markReadOnDaemon reports notification acknowledgements back to honeycombd.
func (m *Model) markReadOnDaemon(ack app.AckResult) {
	if m.mode != ModeLive || m.live.link == nil || ack.Count <= 0 {
		return
	}
	link := m.live.link
	m.shell.Notifications().Report(ack)
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.MarkRead(ctx, ack)
		if err == nil {
			return nil
		}
		return func() {
			m.status.Set(m.tf("Could not mark the notification read: %s", reason(err)))
			// This does not attend: that would read the open conversation again
			// and ask a daemon that does not answer in a loop.
			if err := m.shell.RetractAcknowledgement(ack); err != nil {
				m.status.Set(err.Error())
			}
			m.showUnread()
			m.refresh()
		}
	})
}
