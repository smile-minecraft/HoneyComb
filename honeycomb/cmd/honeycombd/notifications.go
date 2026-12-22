package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The file and the limits of the notification feed.
const (
	notificationsFileName  = "notifications.json"
	maxNotifications       = 500
	defaultNotificationTop = 100
)

// notificationFile is the on-disk shape of notifications.json, oldest first.
type notificationFile struct {
	Items  []client.NotificationItem `json:"items"`
	NextID int64                     `json:"nextId"`
	// UpdatedAt is when a notification last came in or was read.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// notificationFeed keeps the newest notifications and which of them were read.
// It is the only record of what is unread: the badge counts its entries, so the
// counter and the notification drawer can not disagree.
type notificationFeed struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state notificationFile
}

// loadNotifications reads the feed. A file that can not be used is moved out of
// the way and reported next to an empty feed: old notifications are not worth
// a daemon that does not start.
func loadNotifications(path string, now func() time.Time) (*notificationFeed, error) {
	feed := &notificationFeed{path: path, now: now}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return feed, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &feed.state)
	}
	if err != nil {
		feed.state = notificationFile{}
		return feed, errors.Join(fmt.Errorf("read notifications: %w", err), os.Rename(path, path+".broken"))
	}
	return feed, nil
}

// Push adds one notification.
func (f *notificationFeed) Push(in client.NotificationPush) (client.NotificationItem, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return client.NotificationItem{}, invalidParams("title is required")
	}
	level := strings.TrimSpace(in.Level)
	switch level {
	case "":
		level = client.NotificationInfo
	case client.NotificationInfo, client.NotificationSuccess, client.NotificationWarning, client.NotificationError:
	default:
		return client.NotificationItem{}, invalidParams("level %q is unknown", level)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	next := notificationFile{NextID: f.state.NextID + 1, UpdatedAt: f.now().UTC()}
	item := client.NotificationItem{
		ID: fmt.Sprintf("notification-%d", next.NextID), Title: title, Body: strings.TrimSpace(in.Body),
		Level: level, ProjectID: strings.TrimSpace(in.ProjectID), ChannelID: strings.TrimSpace(in.ChannelID),
		Domain: strings.TrimSpace(in.Domain), SessionID: strings.TrimSpace(in.SessionID),
		Alert: in.Alert || level == client.NotificationError, CreatedAt: next.UpdatedAt,
	}
	kept := f.state.Items
	if over := len(kept) + 1 - maxNotifications; over > 0 {
		kept = kept[over:]
	}
	next.Items = append(append(make([]client.NotificationItem, 0, len(kept)+1), kept...), item)
	if err := f.write(next); err != nil {
		return client.NotificationItem{}, internalError(err)
	}
	f.state = next
	return item, nil
}

// write replaces the file. The caller holds the mutex.
func (f *notificationFeed) write(state notificationFile) error {
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode notifications: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o750); err != nil {
		return fmt.Errorf("create the notifications directory: %w", err)
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("write notifications: %w", err)
	}
	if err := os.Rename(tmp, f.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace notifications: %w", err)
	}
	return nil
}

// List returns the newest limit notifications, newest first.
func (f *notificationFeed) List(limit int) []client.NotificationItem {
	if limit <= 0 {
		limit = defaultNotificationTop
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	items := f.state.Items
	out := make([]client.NotificationItem, 0, minInt(limit, len(items)))
	for i := len(items) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, items[i])
	}
	return out
}

// currentBadge reports the unread counters of the feed.
func (d *Daemon) currentBadge() protocol.NotificationBadgeState {
	return d.notifications.Badge()
}

// syncBadge hands the unread counters to the read models. Agents and clients
// change the feed at the same time, so reading and storing them is one step:
// the last one to leave has stored the newest counters.
func (d *Daemon) syncBadge() (protocol.NotificationBadgeState, error) {
	d.badgeMu.Lock()
	defer d.badgeMu.Unlock()
	badge := d.notifications.Badge()
	return badge, d.readModels.SetNotificationBadge(badge)
}

// notify adds one unread notification to the feed and tells every shell.
func (d *Daemon) notify(in client.NotificationPush) (client.NotificationItem, error) {
	item, err := d.notifications.Push(in)
	if err != nil {
		return item, err
	}
	if _, err := d.syncBadge(); err != nil {
		return item, internalError(err)
	}
	d.publish(eventNotificationCreated, item)
	return item, nil
}

// announceTurn logs a moment of a turn, and notifies the user of the ones that
// want attention. Neither says what the conversation is about beyond its title.
func (d *Daemon) announceTurn(sessionID, agentName string, moment agentsession.Moment) {
	d.logger.Info("agent turn", "session", sessionID, "agent", agentName, "moment", string(moment))
	in := client.NotificationPush{SessionID: sessionID}
	switch moment {
	case agentsession.MomentDone:
		in.Title, in.Level = agentName+" is done", client.NotificationSuccess
	case agentsession.MomentFailed:
		in.Title, in.Level = agentName+" could not finish", client.NotificationError
	case agentsession.MomentWaiting:
		in.Title, in.Level, in.Alert = agentName+" is waiting for your answer", client.NotificationWarning, true
	default:
		return
	}
	if record, ok := d.sessions.Find(sessionID); ok {
		in.Body, in.ProjectID = record.Session.Title, record.Session.ProjectID
	}
	if _, err := d.notify(in); err != nil {
		d.logger.Error("notification lost", "session", sessionID, daemonlog.ErrorKey, err)
	}
}
