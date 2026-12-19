package main

import (
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ackSeed is the badge projection the acknowledgement tests start from.
func ackSeed() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 6,
		BotDMUnread: 2,
		ByDomain:    map[string]int64{"work": 3, "life": 1},
		ByProject:   map[string]int64{"proj-a": 4},
		ByChannel:   map[string]int64{"chan-1": 2},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
}

// TestApplyReadAck pins the acknowledgement arithmetic, including the refusal of
// an underflow instead of a silent clamp.
func TestApplyReadAck(t *testing.T) {
	now := testTime.Add(time.Hour)
	cases := []struct {
		name      string
		ack       client.ReadAck
		wantTotal int64
		wantDM    int64
		wantWork  int64
		wantLife  int64
		wantAlert bool
		wantErr   bool
	}{
		{
			name:      "an empty ack clears the whole mailbox",
			ack:       client.ReadAck{},
			wantTotal: 0,
			wantDM:    0,
			wantAlert: false,
		},
		{
			name:      "a domain ack lowers that domain and the total",
			ack:       client.ReadAck{Count: 2, Domain: "work"},
			wantTotal: 4,
			wantDM:    2,
			wantWork:  1,
			wantLife:  1,
			wantAlert: true,
		},
		{
			name:      "a project ack lowers that project and the total",
			ack:       client.ReadAck{Count: 4, ProjectID: "proj-a"},
			wantTotal: 2,
			wantDM:    2,
			wantWork:  3,
			wantLife:  1,
			wantAlert: true,
		},
		{
			name:      "a channel ack lowers that channel and the total",
			ack:       client.ReadAck{Count: 2, ChannelID: "chan-1"},
			wantTotal: 4,
			wantDM:    2,
			wantWork:  3,
			wantLife:  1,
			wantAlert: true,
		},
		{
			name:      "an unscoped ack counts the ids it names",
			ack:       client.ReadAck{IDs: []string{"n-1", "n-2"}},
			wantTotal: 4,
			wantDM:    0,
			wantWork:  3,
			wantLife:  1,
			wantAlert: true,
		},
		{
			name:      "a scoped ack that names nothing leaves the counters alone",
			ack:       client.ReadAck{Domain: "work"},
			wantTotal: 6,
			wantDM:    2,
			wantWork:  3,
			wantLife:  1,
			wantAlert: true,
		},
		{
			name:    "a domain ack beyond the domain count is refused",
			ack:     client.ReadAck{Count: 4, Domain: "work"},
			wantErr: true,
		},
		{
			name:    "an ack for an unknown domain is refused",
			ack:     client.ReadAck{Count: 1, Domain: "study"},
			wantErr: true,
		},
		{
			name:    "a negative count is refused",
			ack:     client.ReadAck{Count: -1},
			wantErr: true,
		},
		{
			name:    "an unscoped ack beyond the total is refused",
			ack:     client.ReadAck{Count: 7},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seed := ackSeed()
			got, err := applyReadAck(seed, tc.ack, now)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("applyReadAck() = %+v, want an error", got)
				}
				if !errors.Is(err, ErrNegativeAck) && err.Error() == "" {
					t.Fatalf("applyReadAck() error = %v, want a described refusal", err)
				}
				if seed.TotalUnread != 6 || seed.ByDomain["work"] != 3 {
					t.Fatalf("the seed projection was mutated: %+v", seed)
				}
				return
			}
			if err != nil {
				t.Fatalf("applyReadAck() error = %v", err)
			}
			if got.TotalUnread != tc.wantTotal {
				t.Fatalf("TotalUnread = %d, want %d", got.TotalUnread, tc.wantTotal)
			}
			if got.BotDMUnread != tc.wantDM {
				t.Fatalf("BotDMUnread = %d, want %d", got.BotDMUnread, tc.wantDM)
			}
			if got.ByDomain["work"] != tc.wantWork || got.ByDomain["life"] != tc.wantLife {
				t.Fatalf("ByDomain = %+v, want work=%d life=%d", got.ByDomain, tc.wantWork, tc.wantLife)
			}
			if got.HasAlert != tc.wantAlert {
				t.Fatalf("HasAlert = %v, want %v", got.HasAlert, tc.wantAlert)
			}
			if !got.UpdatedAt.Equal(now.UTC()) {
				t.Fatalf("UpdatedAt = %v, want %v", got.UpdatedAt, now.UTC())
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("the acknowledged projection is invalid: %v", err)
			}
			// The seed map stays untouched, which is what lets a caller retry.
			if seed.ByDomain["work"] != 3 {
				t.Fatalf("the seed projection was mutated: %+v", seed.ByDomain)
			}
		})
	}
}

// TestApplyReadAckDropsAClearedBucket proves an emptied bucket is removed from
// the projection instead of lingering as a zero entry.
func TestApplyReadAckDropsAClearedBucket(t *testing.T) {
	seed := ackSeed()
	got, err := applyReadAck(seed, client.ReadAck{Count: 2, ChannelID: "chan-1"}, testTime)
	if err != nil {
		t.Fatalf("applyReadAck() error = %v", err)
	}
	if got.ByChannel != nil {
		t.Fatalf("ByChannel = %+v, want the cleared bucket removed", got.ByChannel)
	}
	if len(seed.ByChannel) != 1 {
		t.Fatalf("the seed ByChannel = %+v, want it unchanged", seed.ByChannel)
	}
}

// TestApplyReadAckStampsTheGivenClock proves the projection carries the clock it
// was handed rather than a wall clock of its own.
func TestApplyReadAckStampsTheGivenClock(t *testing.T) {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	got, err := applyReadAck(ackSeed(), client.ReadAck{Count: 1}, now)
	if err != nil {
		t.Fatalf("applyReadAck() error = %v", err)
	}
	if !got.UpdatedAt.Equal(now) {
		t.Fatalf("UpdatedAt = %v, want %v", got.UpdatedAt, now)
	}
}
