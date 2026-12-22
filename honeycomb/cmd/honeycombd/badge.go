package main

import (
	"errors"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// domainBotDM is the notification domain of a bot direct message.
const domainBotDM = "bot_dm"

// ErrNegativeAck reports a read acknowledgement for more notifications than are
// unread. The ack is refused instead of clamped, so a client that lost count
// hears of it.
var ErrNegativeAck = errors.New("honeycombd: read acknowledgement exceeds the unread count")

// Badge counts the unread notifications.
func (f *notificationFeed) Badge() protocol.NotificationBadgeState {
	f.mu.Lock()
	defer f.mu.Unlock()
	badge := protocol.NotificationBadgeState{UpdatedAt: f.state.UpdatedAt}
	if badge.UpdatedAt.IsZero() {
		badge.UpdatedAt = f.now().UTC()
	}
	bump := func(counts *map[string]int64, key string) {
		if key == "" {
			return
		}
		if *counts == nil {
			*counts = map[string]int64{}
		}
		(*counts)[key]++
	}
	for _, item := range f.state.Items {
		if item.Read {
			continue
		}
		badge.TotalUnread++
		if item.Domain == domainBotDM {
			badge.BotDMUnread++
		}
		badge.HasAlert = badge.HasAlert || item.Alert
		bump(&badge.ByProject, item.ProjectID)
		bump(&badge.ByChannel, item.ChannelID)
		bump(&badge.ByDomain, item.Domain)
	}
	return badge
}

// MarkRead applies one notifications.mark_read acknowledgement:
//
//   - with ids, those notifications are read. One that is already read, or that
//     the feed no longer has, needs nothing, so an ack can be sent again.
//   - with a count, that many of the newest unread notifications in its scope
//     are read. More than there are is refused.
//   - with a scope alone, nothing is read.
//   - with nothing at all, everything is read.
func (f *notificationFeed) MarkRead(ack client.ReadAck) error {
	if ack.Count < 0 {
		return invalidParams("%v", ErrNegativeAck)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	scoped := ack.Domain != "" || ack.ProjectID != "" || ack.ChannelID != ""
	named := make(map[string]bool, len(ack.IDs))
	for _, id := range ack.IDs {
		named[id] = true
	}
	left := ack.Count
	next := notificationFile{NextID: f.state.NextID, UpdatedAt: f.now().UTC()}
	next.Items = append(make([]client.NotificationItem, 0, len(f.state.Items)), f.state.Items...)
	changed := false
	for i := len(next.Items) - 1; i >= 0; i-- {
		item := &next.Items[i]
		if item.Read {
			continue
		}
		switch {
		case len(named) > 0:
			item.Read = named[item.ID]
		case ack.Count > 0:
			if left > 0 && inScope(*item, ack) {
				item.Read = true
				left--
			}
		default:
			item.Read = !scoped
		}
		changed = changed || item.Read
	}
	if len(named) == 0 && left > 0 {
		return invalidParams("%v", fmt.Errorf("%w: %d more than there are", ErrNegativeAck, left))
	}
	if !changed {
		return nil
	}
	if err := f.write(next); err != nil {
		return internalError(err)
	}
	f.state = next
	return nil
}

// inScope reports whether a notification belongs to everything the ack names.
func inScope(item client.NotificationItem, ack client.ReadAck) bool {
	return (ack.Domain == "" || item.Domain == ack.Domain) &&
		(ack.ProjectID == "" || item.ProjectID == ack.ProjectID) &&
		(ack.ChannelID == "" || item.ChannelID == ack.ChannelID)
}
