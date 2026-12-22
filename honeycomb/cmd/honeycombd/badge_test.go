package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// answerCode is the code a handler that returns err answers with.
func answerCode(err error) int {
	var answer *gateway.RPCError
	if errors.As(err, &answer) {
		return answer.Code
	}
	return 0
}

// ackFeed has six unread notifications, notification-1 being the oldest.
func ackFeed(t *testing.T, now func() time.Time) *notificationFeed {
	t.Helper()
	feed, err := loadNotifications(filepath.Join(t.TempDir(), notificationsFileName), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []client.NotificationPush{
		{Title: "1", Domain: "work", ProjectID: "proj-a", Level: client.NotificationError},
		{Title: "2", Domain: "work", ProjectID: "proj-a", ChannelID: "chan-1"},
		{Title: "3", Domain: "work", ProjectID: "proj-a"},
		{Title: "4", Domain: "life", ProjectID: "proj-a", ChannelID: "chan-1"},
		{Title: "5", Domain: domainBotDM},
		{Title: "6", Domain: domainBotDM},
	} {
		if _, err := feed.Push(in); err != nil {
			t.Fatal(err)
		}
	}
	return feed
}

func TestBadgeCountsTheUnread(t *testing.T) {
	badge := ackFeed(t, func() time.Time { return testTime }).Badge()
	want := protocol.NotificationBadgeState{
		TotalUnread: 6, BotDMUnread: 2, HasAlert: true, UpdatedAt: testTime.UTC(),
		ByDomain:  map[string]int64{"work": 3, "life": 1, domainBotDM: 2},
		ByProject: map[string]int64{"proj-a": 4},
		ByChannel: map[string]int64{"chan-1": 2},
	}
	if !reflect.DeepEqual(badge, want) {
		t.Errorf("badge = %+v, want %+v", badge, want)
	}
	if err := badge.Validate(); err != nil {
		t.Error(err)
	}
}

// TestMarkRead names what is unread after an acknowledgement by its title.
func TestMarkRead(t *testing.T) {
	cases := []struct {
		name   string
		ack    client.ReadAck
		unread string
		refuse bool
	}{
		{name: "nothing named reads everything", ack: client.ReadAck{}, unread: ""},
		{name: "ids read what they name", ack: client.ReadAck{IDs: []string{"notification-1", "notification-5"}}, unread: "2346"},
		{name: "ids win over a count and a scope", ack: client.ReadAck{IDs: []string{"notification-1"}, Count: 9, Domain: "life"}, unread: "23456"},
		{name: "ids that are gone need nothing", ack: client.ReadAck{IDs: []string{"notification-99"}}, unread: "123456"},
		{name: "a count reads the newest", ack: client.ReadAck{Count: 2}, unread: "1234"},
		{name: "a count in a domain", ack: client.ReadAck{Count: 2, Domain: "work"}, unread: "1456"},
		{name: "a count in a project", ack: client.ReadAck{Count: 4, ProjectID: "proj-a"}, unread: "56"},
		{name: "a count in a channel", ack: client.ReadAck{Count: 1, ChannelID: "chan-1"}, unread: "12356"},
		{name: "a scope alone reads nothing", ack: client.ReadAck{Domain: "work"}, unread: "123456"},
		{name: "more than the domain has", ack: client.ReadAck{Count: 4, Domain: "work"}, unread: "123456", refuse: true},
		{name: "a domain nobody has", ack: client.ReadAck{Count: 1, Domain: "study"}, unread: "123456", refuse: true},
		{name: "more than there are", ack: client.ReadAck{Count: 7}, unread: "123456", refuse: true},
		{name: "a negative count", ack: client.ReadAck{Count: -1}, unread: "123456", refuse: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			feed := ackFeed(t, time.Now)
			err := feed.MarkRead(tc.ack)
			if tc.refuse != (answerCode(err) == codeInvalidParams) || (!tc.refuse && err != nil) {
				t.Fatalf("MarkRead() error = %v, refused want %v", err, tc.refuse)
			}
			stored, err := loadNotifications(feed.path, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			for _, from := range []*notificationFeed{feed, stored} {
				var titles strings.Builder
				for _, item := range from.state.Items {
					if !item.Read {
						titles.WriteString(item.Title)
					}
				}
				if titles.String() != tc.unread || from.Badge().TotalUnread != int64(len(tc.unread)) {
					t.Errorf("unread = %q, counted %d, want %q", titles.String(), from.Badge().TotalUnread, tc.unread)
				}
			}
		})
	}
}

// TestMarkReadCanBeSentAgain covers a client whose first answer was lost.
func TestMarkReadCanBeSentAgain(t *testing.T) {
	now := testTime
	feed := ackFeed(t, func() time.Time { return now })
	now = testTime.Add(time.Hour)
	ack := client.ReadAck{IDs: []string{"notification-1"}, Count: 1}
	if err := feed.MarkRead(ack); err != nil {
		t.Fatal(err)
	}
	first := feed.Badge()
	if first.TotalUnread != 5 || first.HasAlert || !first.UpdatedAt.Equal(now) {
		t.Errorf("badge = %+v, want five unread without the alert, as of the acknowledgement", first)
	}
	now = now.Add(time.Hour)
	if err := feed.MarkRead(ack); err != nil {
		t.Fatal(err)
	}
	if again := feed.Badge(); !reflect.DeepEqual(again, first) {
		t.Errorf("badge after the same acknowledgement = %+v, want %+v", again, first)
	}
}

// TestMarkReadThatCanNotBeStoredReadsNothing keeps memory and disk the same.
func TestMarkReadThatCanNotBeStoredReadsNothing(t *testing.T) {
	feed := ackFeed(t, time.Now)
	// A directory in the place of the temporary file.
	if err := os.Mkdir(feed.path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := feed.MarkRead(client.ReadAck{}); answerCode(err) != codeInternalError {
		t.Fatalf("MarkRead() error = %v, want an internal error", err)
	}
	if got := feed.Badge().TotalUnread; got != 6 {
		t.Errorf("unread = %d, want 6", got)
	}
}
