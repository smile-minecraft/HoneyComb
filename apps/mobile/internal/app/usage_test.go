package app

import (
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestUsageStateAppliesSnapshotAndMeters(t *testing.T) {
	clock := newTestClock()
	state := NewUsageState(clock.Now)
	if got := state.KillSwitch().State(); got != KillSwitchIdle {
		t.Fatalf("fresh kill switch state = %q, want %q", got, KillSwitchIdle)
	}
	if got := len(state.Quotas()); got != 0 {
		t.Fatalf("fresh quotas = %d, want 0", got)
	}
	if got := state.SessionID(); got != "" {
		t.Fatalf("fresh session id = %q, want empty", got)
	}
	if got := state.Context().Percent; got != 0 {
		t.Fatalf("fresh context percent = %f, want 0", got)
	}

	if err := state.ApplySnapshot(testUsageSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	if got := state.SessionID(); got != "session-core" {
		t.Fatalf("SessionID = %q", got)
	}

	quotas := state.Quotas()
	if len(quotas) != 2 {
		t.Fatalf("quotas = %d, want 2", len(quotas))
	}
	fiveHour := quotas[0]
	if fiveHour.Provider != "anthropic" || fiveHour.Window != protocol.QuotaWindowFiveHour {
		t.Fatalf("first quota = %+v", fiveHour)
	}
	if fiveHour.Percent != 42 {
		t.Errorf("five hour percent = %f, want 42", fiveHour.Percent)
	}
	if fiveHour.Fill != TokenTrackFill || fiveHour.Track != TokenTrackBg || fiveHour.Text != TokenTextPrimary {
		t.Errorf("meter tokens = %q / %q / %q", fiveHour.Fill, fiveHour.Track, fiveHour.Text)
	}
	if fiveHour.OverPace {
		t.Error("42 percent against a 50 percent pace marker reports over pace")
	}
	if fiveHour.ResetAt == nil || !fiveHour.ResetAt.Equal(testTime.Add(3*time.Hour)) {
		t.Errorf("reset timestamp = %v", fiveHour.ResetAt)
	}

	daily := quotas[1]
	if daily.Window != protocol.QuotaWindowDaily {
		t.Fatalf("second quota window = %q", daily.Window)
	}
	if !daily.OverPace {
		t.Error("88 percent against a 60 percent pace marker does not report over pace")
	}
	if daily.ResetAt != nil {
		t.Errorf("reset timestamp = %v, want nil", daily.ResetAt)
	}
	if daily.Fill != TokenTrackFill {
		t.Errorf("eighty eight percent fill = %q, want %q", daily.Fill, TokenTrackFill)
	}

	meter, ok := state.QuotaFor("anthropic", protocol.QuotaWindowDaily)
	if !ok || meter.Percent != 88 {
		t.Fatalf("QuotaFor = %+v (ok=%t)", meter, ok)
	}
	if _, ok := state.QuotaFor("anthropic", protocol.QuotaWindowWeekly); ok {
		t.Fatal("QuotaFor returned a window that is not in the snapshot")
	}

	context := state.Context()
	if context.UsedTokens != 120000 || context.MaxTokens != 200000 {
		t.Fatalf("context tokens = %d / %d", context.UsedTokens, context.MaxTokens)
	}
	if context.Percent != 60 {
		t.Fatalf("context percent = %f, want 60", context.Percent)
	}
	if context.PruneThresholdPercent != 65 || context.CompactThresholdPercent != 80 {
		t.Fatalf("thresholds = %f / %f", context.PruneThresholdPercent, context.CompactThresholdPercent)
	}
	if context.NeedsPrune || context.NeedsCompact {
		t.Fatalf("60 percent reports prune=%t compact=%t", context.NeedsPrune, context.NeedsCompact)
	}
	if context.Fill != TokenTrackFill {
		t.Fatalf("calm context fill = %q, want %q", context.Fill, TokenTrackFill)
	}

	if err := state.ApplySnapshot(protocol.UsageAndContextSnapshot{}); err == nil {
		t.Fatal("ApplySnapshot accepted an empty snapshot")
	}
	if got := state.SessionID(); got != "session-core" {
		t.Fatalf("SessionID = %q after a rejected snapshot", got)
	}
	if got := len(state.Quotas()); got != 2 {
		t.Fatalf("quotas = %d after a rejected snapshot, want 2", got)
	}
}

func TestUsageStateQuotaMeterAtFullUsage(t *testing.T) {
	snapshot := testUsageSnapshot()
	snapshot.Quotas[1].Used = 100
	snapshot.Quotas[1].Percent = 100
	snapshot.Quotas[0].PaceMarkerPercent = 42

	state := NewUsageState(nil)
	if err := state.ApplySnapshot(snapshot); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	quotas := state.Quotas()
	if quotas[1].Fill != TokenSignalRed {
		t.Errorf("exhausted quota fill = %q, want %q", quotas[1].Fill, TokenSignalRed)
	}
	if !quotas[1].OverPace {
		t.Error("an exhausted quota does not report over pace")
	}
	if quotas[0].OverPace {
		t.Error("42 percent against a 42 percent pace marker reports over pace")
	}
	if quotas[0].Fill != TokenTrackFill {
		t.Errorf("quota on pace fill = %q, want %q", quotas[0].Fill, TokenTrackFill)
	}
}

func TestUsageStateContextMeterThresholds(t *testing.T) {
	cases := []struct {
		name        string
		percent     float64
		wantFill    Token
		wantPrune   bool
		wantCompact bool
	}{
		{name: "well below the thresholds", percent: 40, wantFill: TokenTrackFill},
		{name: "just below the prune threshold", percent: 64, wantFill: TokenTrackFill},
		{name: "at the prune threshold", percent: 65, wantFill: TokenStatusReview, wantPrune: true},
		{name: "between the thresholds", percent: 70, wantFill: TokenStatusReview, wantPrune: true},
		{name: "at the compact threshold", percent: 80, wantFill: TokenSignalRed, wantPrune: true, wantCompact: true},
		{name: "full window", percent: 100, wantFill: TokenSignalRed, wantPrune: true, wantCompact: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := testUsageSnapshot()
			snapshot.Context.Percent = tc.percent
			state := NewUsageState(nil)
			if err := state.ApplySnapshot(snapshot); err != nil {
				t.Fatalf("ApplySnapshot: %v", err)
			}
			context := state.Context()
			if context.Fill != tc.wantFill {
				t.Errorf("fill = %q, want %q", context.Fill, tc.wantFill)
			}
			if context.NeedsPrune != tc.wantPrune {
				t.Errorf("NeedsPrune = %t, want %t", context.NeedsPrune, tc.wantPrune)
			}
			if context.NeedsCompact != tc.wantCompact {
				t.Errorf("NeedsCompact = %t, want %t", context.NeedsCompact, tc.wantCompact)
			}
			if context.Track != TokenTrackBg || context.Text != TokenTextPrimary {
				t.Errorf("meter tokens = %q / %q", context.Track, context.Text)
			}
		})
	}
}

func TestKillSwitchNeedsTwoTaps(t *testing.T) {
	clock := newTestClock()
	kill := NewKillSwitch(clock.Now)
	if got := kill.Label(); got != KillSwitchLabelIdle {
		t.Fatalf("idle label = %q", got)
	}
	if _, err := kill.Confirm(); !errors.Is(err, ErrKillSwitchNotArmed) {
		t.Fatalf("Confirm on an idle switch = %v, want %v", err, ErrKillSwitchNotArmed)
	}
	if kill.Engaged() {
		t.Fatal("Confirm engaged an idle switch")
	}

	state, err := kill.Request()
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if state != KillSwitchArmed || !kill.Armed() || kill.Engaged() {
		t.Fatalf("state after Request = %q", state)
	}
	if got := kill.Label(); got != KillSwitchLabelArmed {
		t.Fatalf("armed label = %q", got)
	}
	deadline, ok := kill.ArmedUntil()
	if !ok || !deadline.Equal(testTime.Add(KillSwitchConfirmWindow)) {
		t.Fatalf("ArmedUntil = %v (ok=%t)", deadline, ok)
	}
	if _, err := kill.Request(); !errors.Is(err, ErrKillSwitchArmed) {
		t.Fatalf("Request on an armed switch = %v, want %v", err, ErrKillSwitchArmed)
	}

	clock.Advance(2 * time.Second)
	state, err = kill.Confirm()
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if state != KillSwitchEngaged || !kill.Engaged() || kill.Armed() {
		t.Fatalf("state after Confirm = %q", state)
	}
	if got := kill.Label(); got != KillSwitchLabelEngaged {
		t.Fatalf("engaged label = %q", got)
	}
	if _, ok := kill.ArmedUntil(); ok {
		t.Fatal("an engaged switch still reports an arm deadline")
	}
	if _, err := kill.Confirm(); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("Confirm on an engaged switch = %v, want %v", err, ErrKillSwitchEngaged)
	}
	if _, err := kill.Request(); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("Request on an engaged switch = %v, want %v", err, ErrKillSwitchEngaged)
	}
	if err := kill.Cancel(); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("Cancel on an engaged switch = %v, want %v", err, ErrKillSwitchEngaged)
	}
	if err := kill.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got := kill.State(); got != KillSwitchIdle {
		t.Fatalf("state after Release = %q", got)
	}
	if err := kill.Release(); !errors.Is(err, ErrKillSwitchNotEngaged) {
		t.Fatalf("Release on an idle switch = %v, want %v", err, ErrKillSwitchNotEngaged)
	}
}

func TestKillSwitchArmExpires(t *testing.T) {
	clock := newTestClock()
	kill := NewKillSwitch(clock.Now)
	if _, err := kill.Request(); err != nil {
		t.Fatalf("Request: %v", err)
	}
	clock.Advance(KillSwitchConfirmWindow)
	if kill.Armed() {
		t.Fatal("the switch stays armed once the confirmation window elapsed")
	}
	if got := kill.State(); got != KillSwitchIdle {
		t.Fatalf("state after the window = %q, want %q", got, KillSwitchIdle)
	}
	if _, err := kill.Confirm(); !errors.Is(err, ErrKillSwitchNotArmed) {
		t.Fatalf("Confirm after the window = %v, want %v", err, ErrKillSwitchNotArmed)
	}

	// A confirmation tap that lands after the window is rejected as expired.
	if _, err := kill.Request(); err != nil {
		t.Fatalf("Request: %v", err)
	}
	clock.Advance(KillSwitchConfirmWindow + time.Second)
	if _, err := kill.Confirm(); !errors.Is(err, ErrKillSwitchExpired) {
		t.Fatalf("Confirm past the window = %v, want %v", err, ErrKillSwitchExpired)
	}
	if kill.Engaged() {
		t.Fatal("an expired confirmation engaged the switch")
	}
}

func TestKillSwitchCancelDisarms(t *testing.T) {
	kill := NewKillSwitch(nil)
	if err := kill.Cancel(); err != nil {
		t.Fatalf("Cancel on an idle switch = %v", err)
	}
	if _, err := kill.Request(); err != nil {
		t.Fatalf("Request: %v", err)
	}
	if err := kill.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if kill.Armed() {
		t.Fatal("Cancel left the switch armed")
	}
	if _, err := kill.Confirm(); !errors.Is(err, ErrKillSwitchNotArmed) {
		t.Fatalf("Confirm after Cancel = %v, want %v", err, ErrKillSwitchNotArmed)
	}
}

func TestUsageStateExposesKillSwitch(t *testing.T) {
	clock := newTestClock()
	state := NewUsageState(clock.Now)
	if err := state.ApplySnapshot(testUsageSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	kill := state.KillSwitch()
	if _, err := kill.Request(); err != nil {
		t.Fatalf("Request: %v", err)
	}
	if !state.KillSwitch().Armed() {
		t.Fatal("the usage panel kill switch is not armed")
	}
	if _, err := state.KillSwitch().Confirm(); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if !state.KillSwitch().Engaged() {
		t.Fatal("the usage panel kill switch is not engaged")
	}
}
