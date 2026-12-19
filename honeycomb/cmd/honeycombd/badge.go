package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrNegativeAck reports a read acknowledgement that would drive a badge
// counter below zero. The ack is refused instead of clamped, so a client never
// silently loses a notification.
var ErrNegativeAck = errors.New("honeycombd: read acknowledgement exceeds the unread count")

// applyReadAck applies one notifications.mark_read acknowledgement to a badge
// projection and returns the next state. An ack that names nothing marks
// everything read, which is what a shell sends when the user clears the whole
// mailbox. A scoped ack decrements that bucket and the total, and an ack that
// would underflow a counter is refused.
func applyReadAck(state protocol.NotificationBadgeState, ack client.ReadAck, now time.Time) (protocol.NotificationBadgeState, error) {
	next := cloneBadge(state)
	next.UpdatedAt = now.UTC()

	scoped := ack.Domain != "" || ack.ProjectID != "" || ack.ChannelID != ""
	amount := ack.Count
	if amount < 0 {
		return protocol.NotificationBadgeState{}, ErrNegativeAck
	}
	if amount == 0 {
		amount = int64(len(ack.IDs))
	}
	if !scoped && amount == 0 {
		// Nothing was named: the whole mailbox is read.
		next.TotalUnread = 0
		next.BotDMUnread = 0
		next.ByDomain = nil
		next.ByProject = nil
		next.ByChannel = nil
		next.HasAlert = false
		return next, nil
	}
	if amount == 0 {
		return next, nil
	}

	if ack.Domain != "" {
		if err := decrement(&next.ByDomain, ack.Domain, amount); err != nil {
			return protocol.NotificationBadgeState{}, fmt.Errorf("byDomain %q: %w", ack.Domain, err)
		}
	}
	if ack.ProjectID != "" {
		if err := decrement(&next.ByProject, ack.ProjectID, amount); err != nil {
			return protocol.NotificationBadgeState{}, fmt.Errorf("byProject %q: %w", ack.ProjectID, err)
		}
	}
	if ack.ChannelID != "" {
		if err := decrement(&next.ByChannel, ack.ChannelID, amount); err != nil {
			return protocol.NotificationBadgeState{}, fmt.Errorf("byChannel %q: %w", ack.ChannelID, err)
		}
	}
	if next.TotalUnread < amount {
		return protocol.NotificationBadgeState{}, fmt.Errorf("totalUnread: %w", ErrNegativeAck)
	}
	next.TotalUnread -= amount
	if !scoped {
		next.BotDMUnread = maxInt64(0, next.BotDMUnread-amount)
	}
	if err := next.Validate(); err != nil {
		return protocol.NotificationBadgeState{}, err
	}
	return next, nil
}

// decrement subtracts amount from one counter of a badge map, dropping the key
// once it reaches zero, and refuses to go below zero.
func decrement(counts *map[string]int64, key string, amount int64) error {
	if *counts == nil {
		return ErrNegativeAck
	}
	current, ok := (*counts)[key]
	if !ok {
		return ErrNegativeAck
	}
	if current < amount {
		return ErrNegativeAck
	}
	if current == amount {
		delete(*counts, key)
		if len(*counts) == 0 {
			*counts = nil
		}
		return nil
	}
	(*counts)[key] = current - amount
	return nil
}

// maxInt64 reports the larger of a and b.
func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
