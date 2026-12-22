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
}

// notificationFeed keeps the newest notifications. The unread counters live in
// the badge projection; the feed is what the notification drawer lists.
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
	next := notificationFile{NextID: f.state.NextID + 1}
	item := client.NotificationItem{
		ID: fmt.Sprintf("notification-%d", next.NextID), Title: title, Body: strings.TrimSpace(in.Body),
		Level: level, ProjectID: strings.TrimSpace(in.ProjectID), ChannelID: strings.TrimSpace(in.ChannelID),
		Domain: strings.TrimSpace(in.Domain), SessionID: strings.TrimSpace(in.SessionID),
		Alert: in.Alert || level == client.NotificationError, CreatedAt: f.now().UTC(),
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

// Drop takes a notification back that could not be counted.
func (f *notificationFeed) Drop(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := notificationFile{NextID: f.state.NextID}
	for _, item := range f.state.Items {
		if item.ID != id {
			next.Items = append(next.Items, item)
		}
	}
	if err := f.write(next); err != nil {
		return internalError(err)
	}
	f.state = next
	return nil
}

// Empty reports whether there is nothing to list.
func (f *notificationFeed) Empty() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.state.Items) == 0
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

// countUnread adds one pushed notification to the badge projection.
func countUnread(state protocol.NotificationBadgeState, item client.NotificationItem, now time.Time) protocol.NotificationBadgeState {
	next := cloneBadge(state)
	next.TotalUnread++
	bump := func(counts *map[string]int64, key string) {
		if key == "" {
			return
		}
		if *counts == nil {
			*counts = map[string]int64{}
		}
		(*counts)[key]++
	}
	bump(&next.ByProject, item.ProjectID)
	bump(&next.ByChannel, item.ChannelID)
	bump(&next.ByDomain, item.Domain)
	if item.Alert {
		next.HasAlert = true
	}
	next.UpdatedAt = now.UTC()
	return next
}

// updateBadge replaces the badge projection by what change makes of it, in
// memory and on disk. Agents and clients count at the same time, so the whole
// step is one.
func (d *Daemon) updateBadge(change func(protocol.NotificationBadgeState) (protocol.NotificationBadgeState, error)) (protocol.NotificationBadgeState, error) {
	d.badgeMu.Lock()
	defer d.badgeMu.Unlock()
	return d.updateBadgeLocked(change)
}

// updateBadgeLocked is updateBadge for a caller that already holds badgeMu.
func (d *Daemon) updateBadgeLocked(change func(protocol.NotificationBadgeState) (protocol.NotificationBadgeState, error)) (protocol.NotificationBadgeState, error) {
	next, err := change(d.currentBadge())
	if err != nil {
		return next, invalidParams("%v", err)
	}
	if err := d.settings.SetBadge(next); err != nil {
		return next, internalError(err)
	}
	if err := d.readModels.SetNotificationBadge(next); err != nil {
		return next, internalError(err)
	}
	d.setBadge(next)
	return next, nil
}

// notify adds one notification to the feed, counts it as unread and tells every
// shell. The feed push and the badge increment happen under badgeMu so a
// listing never observes an item before it is counted.
func (d *Daemon) notify(in client.NotificationPush) (client.NotificationItem, error) {
	d.badgeMu.Lock()
	item, err := d.notifications.Push(in)
	if err != nil {
		d.badgeMu.Unlock()
		return item, err
	}
	if _, err := d.updateBadgeLocked(func(state protocol.NotificationBadgeState) (protocol.NotificationBadgeState, error) {
		return countUnread(state, item, d.now()), nil
	}); err != nil {
		// What is listed as new must be counted, or nobody hears of it.
		err = errors.Join(err, d.notifications.Drop(item.ID))
		d.badgeMu.Unlock()
		return item, err
	}
	d.badgeMu.Unlock()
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
