package mobileui

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestUsageHidesMetersWithoutCapacity checks that an empty usage state shows no
// fake progress and no zero thresholds.
func TestUsageHidesMetersWithoutCapacity(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.wantText(UsageNoContextCapacity)
	h.wantNoText("0 of 0 tokens")
	h.wantNoText("Prune at 0%")
	h.wantNoText("compact at 0%")
}

// TestUsageQuotaWithoutLimitHidesTrack checks that a bucket without a limit
// shows no track and no percentage.
func TestUsageQuotaWithoutLimitHidesTrack(t *testing.T) {
	h := newHarness(t)
	snapshot := testUsageSnapshot()
	snapshot.Quotas = []protocol.QuotaBucket{{
		Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour,
		Used: 0, Limit: 0, Percent: 0, PaceMarkerPercent: 0,
	}}
	h.apply(app.KindUsageUpdated, snapshot)
	h.selectTab(app.TabUsage)
	h.wantText("Claude Max")
	h.wantText(UsageNoQuotaCapacity)
	h.wantNoText("0 of 0")
}

// TestUsageMarksOverLimitAndAheadOfPace checks that a bucket past its limit is
// called out and that an ahead-of-pace bucket keeps its pace note.
func TestUsageMarksOverLimitAndAheadOfPace(t *testing.T) {
	h := newHarness(t)
	snapshot := testUsageSnapshot()
	snapshot.Quotas = []protocol.QuotaBucket{
		{Provider: "openai", Label: "Codex Pro", Window: protocol.QuotaWindowDaily, Used: 120, Limit: 100, Percent: 100, PaceMarkerPercent: 60},
		{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour, Used: 88, Limit: 100, Percent: 88, PaceMarkerPercent: 60},
	}
	h.apply(app.KindUsageUpdated, snapshot)
	h.selectTab(app.TabUsage)
	h.wantText("120 of 100")
	h.wantText(UsageOverLimitLabel)
	h.wantText("88 of 100, ahead of pace")
}

// TestUsageOfflineNotice checks that the meters say when the broker is offline.
func TestUsageOfflineNotice(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.wantText(UsageOfflineNotice)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(UsageOfflineNotice)
}

// TestUsageTabletKeepsOneColumn checks that the tablet layout drops the sidebar
// that only held the halt entry.
func TestUsageTabletKeepsOneColumn(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(768, 1024)
	h.apply(app.KindUsageUpdated, testUsageSnapshot())
	h.selectTab(app.TabUsage)
	h.wantText("120K of 200K tokens")
	h.wantText("Kill switch")
	card, ok := h.tt.Find("Kill switch card")
	if !ok {
		t.Fatal("tablet usage view has no kill switch card")
	}
	if card.X > 400 {
		t.Fatalf("kill switch card %v sits in a right sidebar", card)
	}
}
