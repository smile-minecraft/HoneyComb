package mobileui

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// TestHaltArmSurvivesTabNavigation walks the emergency halt across the tab bar:
// Usage arms it, the armed bar follows the operator to
// Usage and to Hive, and the cancel tap works from a tab that never showed the
// arm control. Nothing in the walk halts or resumes the fleet.
func TestHaltArmSurvivesTabNavigation(t *testing.T) {
	// The header carries its own copy of the arm label as a literal; the usage
	// section names the idle control through internal/app.
	const (
		headerArmLabel  = "Arm emergency halt"
		cancelHaltLabel = "Cancel halt"
	)

	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	kill := h.ctl.Usage().KillSwitch()

	// Arm the switch from the Settings sheet.
	if got := h.ctl.ActiveTab(); got != app.TabBots {
		t.Fatalf("first tab = %s, want bots", got)
	}
	h.wantNoText(headerArmLabel)
	h.openSettings()
	h.click(app.KillSwitchLabelIdle)
	if kill.State() != app.KillSwitchArmed {
		t.Fatalf("state after the Settings tap = %s, want armed", kill.State())
	}
	if h.halts != 0 {
		t.Fatal("arming from Settings halted the fleet")
	}

	// The armed bar follows the operator to Usage and then to Hive.
	h.selectTab(app.TabUsage)
	h.wantText(KillSwitchArmedPrompt)
	h.wantText(cancelHaltLabel)
	h.wantNoText(headerArmLabel)

	h.selectTab(app.TabHive)
	if kill.State() != app.KillSwitchArmed {
		t.Fatalf("state on Hive = %s, want armed", kill.State())
	}
	h.wantText(KillSwitchArmedPrompt)
	h.wantText(cancelHaltLabel)
	h.wantNoText(headerArmLabel)

	// Cancelling works from a tab that never showed the arm control.
	h.click(cancelHaltLabel)
	if kill.State() != app.KillSwitchIdle {
		t.Fatalf("state after cancel = %s, want idle", kill.State())
	}
	h.wantNoText(KillSwitchArmedPrompt)
	if h.halts != 0 {
		t.Fatal("cancelling the arm halted the fleet")
	}
	if h.resumes != 0 {
		t.Fatalf("OnResume calls = %d, want 0", h.resumes)
	}

	// Idle on Usage keeps the page clear of the kill switch; Settings owns it.
	h.selectTab(app.TabUsage)
	h.wantNoText(app.KillSwitchLabelIdle)
	h.wantNoText(headerArmLabel)

	h.openSettings()
	h.wantText(app.KillSwitchLabelIdle)
	h.wantNoText(headerArmLabel)
	arms := 0
	for _, text := range h.tt.Texts() {
		if text == app.KillSwitchLabelIdle || text == headerArmLabel {
			arms++
		}
	}
	if arms != 1 {
		t.Fatalf("arm controls in Settings idle = %d, want 1; texts %q", arms, h.tt.Texts())
	}
}

func TestOfflineHaltCannotDispatchOrResume(t *testing.T) {
	h := newHarness(t)
	h.openSettings()
	h.wantText("Offline. Run status unknown.")
	h.wantNoText(app.KillSwitchLabelIdle)
	h.model.armKillSwitch()
	if h.ctl.Usage().KillSwitch().State() != app.KillSwitchIdle {
		t.Fatal("armed offline")
	}
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	h.click(app.KillSwitchLabelIdle)
	h.model.SetLink(LinkState{})
	h.tt.Frame()
	h.model.confirmKillSwitch()
	h.wantNoText(app.KillSwitchLabelArmed)
	h.wantNoText(KillSwitchResumeLabel)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	if h.ctl.Usage().KillSwitch().Armed() {
		t.Fatal("reconnected with a stale confirmation")
	}
	if h.halts != 0 || h.resumes != 0 {
		t.Fatal("dispatched offline")
	}
}

func TestNoRemoteHaltWithoutTransport(t *testing.T) {
	h := newHarness(t)
	h.model.opts.Hooks = Hooks{}
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	h.openSettings()
	h.wantText("Remote halt unavailable. Stop runs on your computer.")
	h.wantNoText(app.KillSwitchLabelIdle)
}
