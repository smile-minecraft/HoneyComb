package mobileui

import (
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"testing"
	"time"
)

func TestHaltRemainingTimeAndCancellation(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	h.openSettings()
	h.click(app.KillSwitchLabelIdle)
	h.wantText("5s")
	h.clock.Advance(2 * time.Second)
	h.tt.Advance(2 * time.Second)
	h.tt.Frame()
	h.wantText("3s")
	h.click("Cancel halt")
	h.clock.Advance(6 * time.Second)
	h.tt.Advance(6 * time.Second)
	h.wantNoText("3s")
	if h.halts != 0 || h.ctl.Usage().KillSwitch().State() != app.KillSwitchIdle {
		t.Fatal("countdown changed fleet after cancel")
	}
}

func TestUsageMissingVersusEmpty(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.wantText("No quota reported yet.")
	h.wantNoText("0 of 0 tokens")
	snap := testUsageSnapshot()
	snap.Quotas[0].Used = 0
	snap.Quotas[0].Percent = 0
	h.apply(app.KindUsageUpdated, snap)
	h.wantText("Claude Max")
	h.wantNoText("No quota reported yet.")
}
