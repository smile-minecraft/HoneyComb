package app

import (
	"slices"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// notificationFixture builds a centre seeded with the daemon badge state.
func notificationFixture(t *testing.T) *NotificationCenter {
	t.Helper()
	centre := NewNotificationCenter(fixedClock)
	if err := centre.ApplyState(testBadgeState()); err != nil {
		t.Fatalf("ApplyState failed: %v", err)
	}
	items := []Notification{
		{ID: "n-work", ProjectID: "proj-alpha", ChannelID: "task-board", Domain: "work", Title: "Work needs review", Severity: SeverityWarning},
		{ID: "n-bot", Domain: DomainBotDM, Title: "Reviewer Bee replied", Severity: SeverityInfo},
		{ID: "n-alert", ProjectID: "proj-alpha", ChannelID: "task-board", Domain: "work", Title: "Worker halted", Severity: SeverityAlert},
	}
	for _, item := range items {
		if err := centre.Add(item); err != nil {
			t.Fatalf("Add(%q) failed: %v", item.ID, err)
		}
	}
	return centre
}

func TestNotificationValidateRejectsBadInput(t *testing.T) {
	table := []struct {
		name string
		item Notification
	}{
		{name: "missing id", item: Notification{Title: "No id", Severity: SeverityInfo}},
		{name: "missing title", item: Notification{ID: "n1", Severity: SeverityInfo}},
		{name: "missing severity", item: Notification{ID: "n1", Title: "No severity"}},
		{name: "unknown severity", item: Notification{ID: "n1", Title: "Odd", Severity: Severity("loud")}},
		{name: "emoji in title", item: Notification{ID: "n1", Title: "Bee " + string(rune(0x1F41D)), Severity: SeverityInfo}},
		{name: "emoji in body", item: Notification{ID: "n1", Title: "Fine", Body: string(rune(0x1F600)), Severity: SeverityInfo}},
	}
	centre := NewNotificationCenter(fixedClock)
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.item.Validate(); err == nil {
				t.Fatal("Validate accepted an invalid notification")
			}
			if err := centre.Add(tc.item); err == nil {
				t.Fatal("Add accepted an invalid notification")
			}
		})
	}
	valid := Notification{ID: "n1", Title: "Review queued", Severity: SeverityInfo}
	if err := centre.Add(valid); err != nil {
		t.Fatalf("Add rejected a valid notification: %v", err)
	}
	if err := centre.Add(valid); err == nil {
		t.Fatal("Add accepted a duplicate notification id")
	}
}

func TestNotificationAddBumpsEveryCounter(t *testing.T) {
	centre := notificationFixture(t)
	if got := centre.Unread(); got != 5 {
		t.Fatalf("unread total = %d, want 2 seeded plus 3 added", got)
	}
	if got := centre.UnreadForProject("proj-alpha"); got != 4 {
		t.Fatalf("proj-alpha unread = %d, want 2 seeded plus 2 added", got)
	}
	if got := len(centre.UnreadItems()); got != 3 {
		t.Fatalf("unread items = %d, want the 3 added notifications", got)
	}
	state, ok := centre.BadgeState()
	if !ok {
		t.Fatal("a centre with counters must report a badge state")
	}
	if state.TotalUnread != 5 || state.ByProject["proj-alpha"] != 4 {
		t.Fatalf("badge state = %+v", state)
	}
	if !state.HasAlert {
		t.Fatal("an unread alert notification must raise HasAlert")
	}
	items := centre.Items()
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	if items[0].CreatedAt != fixedClock().UTC() {
		t.Fatalf("CreatedAt = %v, want the injected clock", items[0].CreatedAt)
	}
}

func TestNotificationAckDecrementsTheBellAndTheProjectDot(t *testing.T) {
	centre := notificationFixture(t)
	result, err := centre.Ack("n-work")
	if err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if result.Count != 1 || len(result.IDs) != 1 || result.IDs[0] != "n-work" {
		t.Fatalf("AckResult = %+v", result)
	}
	if result.ProjectID != "proj-alpha" || result.ChannelID != "task-board" || result.Domain != "work" {
		t.Fatalf("AckResult must carry the item's buckets, got %+v", result)
	}
	state, _ := centre.BadgeState()
	if state.TotalUnread != 4 {
		t.Fatalf("unread total = %d, want 4", state.TotalUnread)
	}
	if state.ByProject["proj-alpha"] != 3 {
		t.Fatalf("proj-alpha unread = %d, want 3", state.ByProject["proj-alpha"])
	}
	if state.ByChannel["task-board"] != 3 {
		t.Fatalf("task-board unread = %d, want 3", state.ByChannel["task-board"])
	}
	if !state.HasAlert {
		t.Fatal("the remaining alert must keep HasAlert raised")
	}
	again, err := centre.Ack("n-work")
	if err != nil {
		t.Fatalf("acking a read notification must be idempotent: %v", err)
	}
	if again.Count != 0 {
		t.Fatalf("the second ack counted %d, want 0", again.Count)
	}
	if state, _ := centre.BadgeState(); state.TotalUnread != 4 {
		t.Fatalf("a repeated ack must not decrement twice, got %d", state.TotalUnread)
	}
	if _, err := centre.Ack("no-such-notification"); err == nil {
		t.Fatal("acking an unknown notification must fail")
	}

	if _, err := centre.Ack("n-alert"); err != nil {
		t.Fatalf("Ack(alert) failed: %v", err)
	}
	if state, _ := centre.BadgeState(); state.HasAlert {
		t.Fatal("acking the last alert must clear HasAlert")
	}
}

func TestNotificationAckAllZeroesTheCounters(t *testing.T) {
	centre := notificationFixture(t)
	result := centre.AckAll()
	if result.Count != 3 {
		t.Fatalf("AckAll counted %d notifications, want 3", result.Count)
	}
	state, ok := centre.BadgeState()
	if !ok {
		t.Fatal("the centre must still report a badge state")
	}
	if state.TotalUnread != 0 || len(state.ByProject) != 0 || len(state.ByChannel) != 0 || len(state.ByDomain) != 0 {
		t.Fatalf("AckAll left counters behind: %+v", state)
	}
	if state.HasAlert {
		t.Fatal("AckAll must clear the alert flag")
	}
	if len(centre.UnreadItems()) != 0 {
		t.Fatalf("AckAll left %d items unread", len(centre.UnreadItems()))
	}
	if again := centre.AckAll(); again.Count != 0 {
		t.Fatalf("a second AckAll counted %d, want 0", again.Count)
	}
}

func TestNotificationApplyStateRejectsInvalidSnapshot(t *testing.T) {
	centre := NewNotificationCenter(fixedClock)
	if _, ok := centre.BadgeState(); ok {
		t.Fatal("a fresh centre carries no badge state")
	}
	if err := centre.ApplyState(testBadgeState()); err != nil {
		t.Fatalf("ApplyState failed: %v", err)
	}
	if err := centre.ApplyState(testBadgeState()); err != nil {
		t.Fatalf("ApplyState must accept a repeated snapshot: %v", err)
	}
	invalid := testBadgeState()
	invalid.TotalUnread = -1
	if err := centre.ApplyState(invalid); err == nil {
		t.Fatal("ApplyState must reject a negative unread counter")
	}
	state, ok := centre.BadgeState()
	if !ok {
		t.Fatal("the centre must keep its counters after a rejected snapshot")
	}
	if state.TotalUnread != 2 {
		t.Fatalf("unread total = %d, want the previous snapshot of 2", state.TotalUnread)
	}
}

func TestNotificationDrawerTogglesAndKeepsTimestamps(t *testing.T) {
	centre := NewNotificationCenter(nil)
	if centre.IsOpen() {
		t.Fatal("the drawer starts closed")
	}
	if !centre.ToggleOpen() || !centre.IsOpen() {
		t.Fatal("ToggleOpen must open the drawer")
	}
	if centre.ToggleOpen() || centre.IsOpen() {
		t.Fatal("ToggleOpen must close the drawer again")
	}
	centre.Open()
	centre.Close()
	if centre.IsOpen() {
		t.Fatal("Close must hide the drawer")
	}
	if err := centre.ApplyState(testBadgeState()); err != nil {
		t.Fatalf("ApplyState failed: %v", err)
	}
	state, _ := centre.BadgeState()
	if !state.UpdatedAt.Equal(fixedClock().UTC()) {
		t.Fatalf("UpdatedAt = %v, want %v", state.UpdatedAt, fixedClock().UTC())
	}
}

// TestSyncKeepsWhatIsBeingReported proves a feed from before the daemon heard
// of an acknowledgement does not bring the entry back.
// TestSyncKeepsTheOrderOfOneMoment covers entries that share a timestamp, which
// the coarse clock of Windows gives to notifications in quick succession.
func TestSyncKeepsTheOrderOfOneMoment(t *testing.T) {
	at := fixedClock()
	centre := NewNotificationCenter(fixedClock)
	var feed []Notification
	for _, id := range []string{"newest", "second", "first"} {
		feed = append(feed, Notification{ID: id, Title: id, Severity: SeverityInfo, CreatedAt: at})
	}
	feed = append(feed, Notification{ID: "earlier", Title: "earlier", Severity: SeverityInfo, CreatedAt: at.Add(-time.Minute)})
	if err := centre.Sync(feed, protocol.NotificationBadgeState{TotalUnread: 4, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range centre.Items() {
		got = append(got, item.ID)
	}
	if want := []string{"earlier", "first", "second", "newest"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
}

func TestSyncKeepsWhatIsBeingReported(t *testing.T) {
	at := fixedClock()
	centre := NewNotificationCenter(fixedClock)
	sync := func(read ...string) {
		t.Helper()
		badge := protocol.NotificationBadgeState{UpdatedAt: at}
		var items []Notification
		for i, id := range []string{"old", "older-unread", "newest"} {
			item := Notification{ID: id, Title: id, Severity: SeverityInfo, CreatedAt: at.Add(time.Duration(i) * time.Minute)}
			item.Read = slices.Contains(read, id)
			if !item.Read {
				badge.TotalUnread++
			}
			items = append(items, item)
		}
		if err := centre.Sync(items, badge); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(when string, want ...string) {
		t.Helper()
		var got []string
		for _, item := range centre.UnreadItems() {
			got = append(got, item.ID)
		}
		if !slices.Equal(got, want) || centre.Unread() != int64(len(want)) {
			t.Errorf("%s: unread = %v, counted %d, want %v", when, got, centre.Unread(), want)
		}
	}

	sync("old")
	expect("the daemon knows which one was read", "older-unread", "newest")
	ack, err := centre.Ack("older-unread")
	if err != nil {
		t.Fatal(err)
	}
	centre.Report(ack)
	sync("old")
	sync("old")
	expect("before the daemon heard", "newest")
	sync("old", "older-unread")
	expect("after the daemon heard", "newest")

	centre.Unack(ack)
	expect("a late failure of something the daemon lists as read", "newest")

	ack = centre.AckAll()
	centre.Report(ack)
	sync("old", "older-unread")
	expect("everything read")
	centre.Unack(ack)
	expect("the daemon did not hear", "newest")
	sync("old", "older-unread")
	expect("the next look", "newest")
}
