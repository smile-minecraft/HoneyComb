package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Severity ranks how loud a notification is in the drawer.
type Severity string

// Severity levels of a notification.
const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityAlert   Severity = "alert"
)

// DomainBotDM is the badge domain of a bot direct message.
const DomainBotDM = "bot_dm"

// Notification is one entry of the global notification centre drawer.
type Notification struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId,omitempty"`
	ChannelID string    `json:"channelId,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	Domain    string    `json:"domain,omitempty"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Severity  Severity  `json:"severity"`
	CreatedAt time.Time `json:"createdAt"`
	Read      bool      `json:"read"`
}

// Validate reports whether the notification can be shown in the drawer.
func (n Notification) Validate() error {
	if strings.TrimSpace(n.ID) == "" {
		return fmt.Errorf("app: notification id is required")
	}
	if strings.TrimSpace(n.Title) == "" {
		return fmt.Errorf("app: notification %q needs a title", n.ID)
	}
	switch n.Severity {
	case SeverityInfo, SeverityWarning, SeverityAlert:
	case "":
		return fmt.Errorf("app: notification %q needs a severity", n.ID)
	default:
		return fmt.Errorf("app: notification %q has unknown severity %q", n.ID, n.Severity)
	}
	if err := assets.ValidateZeroEmojiIn("notification."+n.ID+".title", []byte(n.Title)); err != nil {
		return err
	}
	if err := assets.ValidateZeroEmojiIn("notification."+n.ID+".body", []byte(n.Body)); err != nil {
		return err
	}
	return nil
}

// AckResult is the read acknowledgement the shell hands to the daemon and to
// the rail so the bell and the project dots stay in step.
type AckResult struct {
	IDs       []string `json:"ids,omitempty"`
	Count     int64    `json:"count"`
	ProjectID string   `json:"projectId,omitempty"`
	ChannelID string   `json:"channelId,omitempty"`
	Domain    string   `json:"domain,omitempty"`
}

// NotificationCenter aggregates the itemised notifications and the daemon
// badge counters into the single protocol.NotificationBadgeState that drives
// the rail bell and the per-project red dots.
type NotificationCenter struct {
	now         func() time.Time
	items       []Notification
	counters    protocol.NotificationBadgeState
	hasCounters bool
	open        bool
	// reported has the entries that were read here and that the daemon does not
	// list as read yet.
	reported map[string]bool
}

// NewNotificationCenter builds an empty centre. A nil clock falls back to
// time.Now so tests can inject a deterministic clock.
func NewNotificationCenter(now func() time.Time) *NotificationCenter {
	if now == nil {
		now = time.Now
	}
	return &NotificationCenter{now: now}
}

// Open opens the drawer.
func (c *NotificationCenter) Open() { c.open = true }

// Close closes the drawer.
func (c *NotificationCenter) Close() { c.open = false }

// ToggleOpen flips the drawer and returns the new state.
func (c *NotificationCenter) ToggleOpen() bool {
	c.open = !c.open
	return c.open
}

// IsOpen reports whether the drawer is visible.
func (c *NotificationCenter) IsOpen() bool { return c.open }

// ApplyState adopts the daemon's badge counters. The counters stay the
// authoritative totals; the itemised list keeps providing the per-entry view.
func (c *NotificationCenter) ApplyState(state protocol.NotificationBadgeState) error {
	if err := state.Validate(); err != nil {
		return fmt.Errorf("app: invalid badge state: %w", err)
	}
	c.counters = cloneBadgeState(state)
	c.hasCounters = true
	return nil
}

// Add appends one itemised notification and bumps the counters by one.
func (c *NotificationCenter) Add(item Notification) error {
	if err := item.Validate(); err != nil {
		return err
	}
	for i := range c.items {
		if c.items[i].ID == item.ID {
			return fmt.Errorf("app: notification %q already exists", item.ID)
		}
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = c.now()
	}
	item.CreatedAt = item.CreatedAt.UTC()
	c.items = append(c.items, item)
	c.bump(item)
	return nil
}

// bump increments the counters for one new notification.
func (c *NotificationCenter) bump(item Notification) {
	if !c.hasCounters {
		c.counters = protocol.NotificationBadgeState{ByDomain: map[string]int64{}, ByProject: map[string]int64{}, ByChannel: map[string]int64{}}
		c.hasCounters = true
	}
	if c.counters.ByDomain == nil {
		c.counters.ByDomain = map[string]int64{}
	}
	if c.counters.ByProject == nil {
		c.counters.ByProject = map[string]int64{}
	}
	if c.counters.ByChannel == nil {
		c.counters.ByChannel = map[string]int64{}
	}
	c.counters.TotalUnread++
	if item.Domain == DomainBotDM {
		c.counters.BotDMUnread++
	}
	if item.Domain != "" {
		c.counters.ByDomain[item.Domain]++
	}
	if item.ProjectID != "" {
		c.counters.ByProject[item.ProjectID]++
	}
	if item.ChannelID != "" {
		c.counters.ByChannel[item.ChannelID]++
	}
	if item.Severity == SeverityAlert {
		c.counters.HasAlert = true
	}
	c.touch(item.CreatedAt)
}

// touch keeps the badge timestamp at the newest known event.
func (c *NotificationCenter) touch(at time.Time) {
	at = at.UTC()
	if c.counters.UpdatedAt.Before(at) {
		c.counters.UpdatedAt = at
	}
}

// Items returns a copy of the notification list in arrival order.
func (c *NotificationCenter) Items() []Notification {
	return append([]Notification(nil), c.items...)
}

// UnreadItems returns the unread notifications in arrival order.
func (c *NotificationCenter) UnreadItems() []Notification {
	out := make([]Notification, 0, len(c.items))
	for _, item := range c.items {
		if !item.Read {
			out = append(out, item)
		}
	}
	return out
}

// Find returns one notification of the drawer.
func (c *NotificationCenter) Find(id string) (Notification, bool) {
	for _, item := range c.items {
		if item.ID == id {
			return item, true
		}
	}
	return Notification{}, false
}

// Unread returns the total unread count across every project and channel.
func (c *NotificationCenter) Unread() int64 { return c.counters.TotalUnread }

// UnreadForProject returns the unread count of one project, driving its red dot.
func (c *NotificationCenter) UnreadForProject(projectID string) int64 {
	if c.counters.ByProject == nil {
		return 0
	}
	return c.counters.ByProject[projectID]
}

// BadgeState returns the aggregated badge snapshot and whether any state has
// been observed yet.
func (c *NotificationCenter) BadgeState() (protocol.NotificationBadgeState, bool) {
	if !c.hasCounters {
		return protocol.NotificationBadgeState{}, false
	}
	state := cloneBadgeState(c.counters)
	state.UpdatedAt = state.UpdatedAt.UTC()
	return state, true
}

// Ack marks one notification read and decrements every counter it contributed
// to, which is what turns the rail bell and the project dot down by one.
func (c *NotificationCenter) Ack(id string) (AckResult, error) {
	for i := range c.items {
		item := &c.items[i]
		if item.ID != id {
			continue
		}
		result := AckResult{ProjectID: item.ProjectID, ChannelID: item.ChannelID, Domain: item.Domain}
		if item.Read {
			return result, nil
		}
		item.Read = true
		c.decrement(*item, 1)
		result.IDs = []string{item.ID}
		result.Count = 1
		return result, nil
	}
	return AckResult{}, fmt.Errorf("app: unknown notification %q", id)
}

// AckAll marks every notification read and zeroes the counters, clearing the
// rail bell and every project dot at once.
func (c *NotificationCenter) AckAll() AckResult {
	result := AckResult{}
	for i := range c.items {
		if c.items[i].Read {
			continue
		}
		c.items[i].Read = true
		result.IDs = append(result.IDs, c.items[i].ID)
		result.Count++
	}
	if c.hasCounters {
		updated := c.counters.UpdatedAt
		if updated.IsZero() {
			updated = c.now()
		}
		c.counters = protocol.NotificationBadgeState{
			ByDomain:  map[string]int64{},
			ByProject: map[string]int64{},
			ByChannel: map[string]int64{},
			UpdatedAt: updated,
		}
	}
	return result
}

// decrement removes n from the total and from every bucket the item belongs to.
func (c *NotificationCenter) decrement(item Notification, n int64) {
	if !c.hasCounters || n <= 0 {
		return
	}
	c.counters.TotalUnread = floorZero(c.counters.TotalUnread - n)
	if item.Domain == DomainBotDM {
		c.counters.BotDMUnread = floorZero(c.counters.BotDMUnread - n)
	}
	decBucket(c.counters.ByDomain, item.Domain, n)
	decBucket(c.counters.ByProject, item.ProjectID, n)
	decBucket(c.counters.ByChannel, item.ChannelID, n)
	c.counters.HasAlert = false
	for _, other := range c.items {
		if !other.Read && other.Severity == SeverityAlert {
			c.counters.HasAlert = true
			break
		}
	}
	c.touch(c.now())
}

// decBucket decrements one counter bucket, dropping empty buckets so the JSON
// snapshot stays free of zero entries.
func decBucket(buckets map[string]int64, key string, n int64) {
	if buckets == nil || key == "" {
		return
	}
	value, ok := buckets[key]
	if !ok {
		return
	}
	value = floorZero(value - n)
	if value == 0 {
		delete(buckets, key)
		return
	}
	buckets[key] = value
}

// floorZero clamps a counter at zero.
func floorZero(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// cloneBadgeState deep copies the protocol badge state so callers cannot
// mutate the centre's counters through the maps they receive.
func cloneBadgeState(state protocol.NotificationBadgeState) protocol.NotificationBadgeState {
	out := state
	out.ByDomain = cloneCounters(state.ByDomain)
	out.ByProject = cloneCounters(state.ByProject)
	out.ByChannel = cloneCounters(state.ByChannel)
	return out
}

// cloneCounters deep copies one counter map.
func cloneCounters(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// Sync replaces the itemised list with the daemon's feed, which starts with the
// newest entry, and adopts its badge counters as the authoritative totals. An entry that was read here stays read
// until the daemon has heard of it: the feed may be from just before.
func (c *NotificationCenter) Sync(items []Notification, state protocol.NotificationBadgeState) error {
	if err := state.Validate(); err != nil {
		return fmt.Errorf("app: invalid badge state: %w", err)
	}
	next := make([]Notification, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		if err := item.Validate(); err != nil {
			return err
		}
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		item.CreatedAt = item.CreatedAt.UTC()
		next = append(next, item)
	}
	// Of two entries from the same moment, only the feed knows the newer one.
	slices.Reverse(next)
	slices.SortStableFunc(next, func(a, b Notification) int { return a.CreatedAt.Compare(b.CreatedAt) })
	c.items = next
	c.counters = cloneBadgeState(state)
	c.hasCounters = true
	reported := c.reported
	c.reported = nil
	for i := range c.items {
		if item := &c.items[i]; reported[item.ID] && !item.Read {
			c.report(item.ID)
			item.Read = true
			c.decrement(*item, 1)
		}
	}
	return nil
}

// Report keeps the entries of an acknowledgement read while the daemon is told.
func (c *NotificationCenter) Report(ack AckResult) {
	for _, id := range ack.IDs {
		c.report(id)
	}
}

// report keeps one entry read until the daemon lists it as read.
func (c *NotificationCenter) report(id string) {
	if c.reported == nil {
		c.reported = map[string]bool{}
	}
	c.reported[id] = true
}

// Unack takes back an acknowledgement that did not reach the daemon: its
// entries are unread again, so the user can read them once more.
func (c *NotificationCenter) Unack(ack AckResult) {
	for _, id := range ack.IDs {
		if !c.reported[id] {
			continue
		}
		delete(c.reported, id)
		for i := range c.items {
			if c.items[i].ID == id {
				c.items[i].Read = false
				c.bump(c.items[i])
			}
		}
	}
}
