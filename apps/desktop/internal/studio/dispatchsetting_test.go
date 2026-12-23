package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

const dispatchSettingName = "Let agents hand work to other agents"

// openDispatchSetting opens the page of the settings the switch is on.
func openDispatchSetting(t *testing.T, change func(*wtFake)) *dispatchWindow {
	t.Helper()
	w := openDispatchWindow(t, change)
	press(t, w.tt, "Settings")
	press(t, w.tt, "Open the Agents & ACP settings page")
	return w
}

// switchButton finds the button of the setting, whose name is the text beside it.
func (w *dispatchWindow) switchButton() (ui.AccessInfo, bool) {
	w.tt.Frame()
	for _, info := range w.tt.AccessAll() {
		if info.Name == dispatchSettingName && info.Role == ui.RoleButton {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

// switchState is "On" or "Off" as the switch says it, or empty without one.
func (w *dispatchWindow) switchState() string {
	button, ok := w.switchButton()
	switch {
	case !ok:
		return ""
	case button.Checked:
		return "On"
	default:
		return "Off"
	}
}

func (w *dispatchWindow) pressSwitch() {
	w.t.Helper()
	reveal(w.t, w.tt, "Settings body", dispatchSettingName)
	button, ok := w.switchButton()
	if !ok {
		w.t.Fatal("no switch")
	}
	w.tt.ClickAt(button.Bounds.Center())
	w.tt.Frame()
}

func (w *dispatchWindow) waitSwitch(state string) {
	w.t.Helper()
	waitUntil(w.t, w.tt, 5*time.Second, func() bool { return w.switchState() == state }, "the switch to be "+state)
}

func (w *dispatchWindow) says(text string) bool {
	return strings.Contains(strings.Join(w.tt.Texts(), " "), text)
}

func TestTheUserTurnsHandingWorkOnAndOff(t *testing.T) {
	w := openDispatchSetting(t, func(f *wtFake) { f.dispatch = &daemonlink.AgentDispatch{Enabled: true} })
	w.waitSwitch("On")
	for _, text := range []string{"shows below the one it came from", "usage limits of the agent that does the work", "open a new session to use it"} {
		if !w.says(text) {
			t.Errorf("the setting does not say %q", text)
		}
	}
	w.pressSwitch()
	w.waitSwitch("Off")
	w.pressSwitch()
	w.waitSwitch("On")
	calls := w.fake.recorded(daemonlink.MethodAgentDispatchSet)
	if len(calls) != 2 || calls[0].params["enabled"] != false || calls[1].params["enabled"] != true {
		t.Errorf("agent.dispatch.set = %+v", calls)
	}

	// Another window turned it off.
	w.fake.mu.Lock()
	w.fake.dispatch.Enabled = false
	w.fake.mu.Unlock()
	w.applyEvents([]daemonlink.Event{{Type: daemonlink.EventAgentDispatchChanged}}, w.fake.snapshot())
	w.waitSwitch("Off")
}

func TestAChangeThatIsNotStoredLeavesTheSwitch(t *testing.T) {
	w := openDispatchSetting(t, func(f *wtFake) { f.dispatch = &daemonlink.AgentDispatch{Enabled: true} })
	w.waitSwitch("On")
	w.fake.mu.Lock()
	w.fake.dispatchErr = "the disk is full"
	w.fake.mu.Unlock()
	w.pressSwitch()
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.says("Could not save this setting: ") && w.says("the disk is full")
	}, "the reason")
	w.waitSwitch("On")
}

func TestASettingThatCanNotBeReadIsAskedForAgain(t *testing.T) {
	w := openDispatchSetting(t, func(f *wtFake) { f.dispatchErr = "try later" })
	waitUntil(t, w.tt, 5*time.Second, func() bool { return w.says("Could not read this setting: ") && w.says("try later") }, "the reason")
	if got := w.switchState(); got != "" {
		t.Errorf("the switch shows %q without knowing", got)
	}
	w.fake.mu.Lock()
	w.fake.dispatchErr, w.fake.dispatch = "", &daemonlink.AgentDispatch{}
	w.fake.mu.Unlock()
	reveal(t, w.tt, "Settings body", "Read the handing work setting again")
	press(t, w.tt, "Read the handing work setting again")
	w.waitSwitch("Off")
	if w.says("Could not read") {
		t.Error("the reason stayed after the setting was read")
	}
}

func TestAnOlderServiceOffersNoSwitch(t *testing.T) {
	w := openDispatchSetting(t, nil)
	waitUntil(t, w.tt, 5*time.Second, func() bool { return w.says("cannot hand work to each other yet") }, "the explanation")
	if got := w.switchState(); got != "" {
		t.Errorf("the switch shows %q", got)
	}
}

func TestTheSwitchWaitsForTheService(t *testing.T) {
	_, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents & ACP settings page")
	if !tt.HasText("This setting shows here once the background service runs.") {
		t.Errorf("without a service the page says %q", tt.Texts())
	}
}
