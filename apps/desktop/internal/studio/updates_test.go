package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestUpdatesCardWorksTheHost drives the card of the settings page that looks
// for updates and changes what happens by itself.
func TestUpdatesCardWorksTheHost(t *testing.T) {
	enabled, checks, installs, looked := true, true, false, 0
	host := UpdateHost{
		Version:         "1.2.3",
		Enabled:         func() bool { return enabled },
		Check:           func() { looked++ },
		AutomaticChecks: func() bool { return checks }, SetAutomaticChecks: func(on bool) { checks = on },
		AutomaticInstalls: func() bool { return installs }, SetAutomaticInstalls: func(on bool) { installs = on },
	}
	open := func() *ui.Tester {
		model := standaloneWindow(t)
		model.OnUpdates(host)
		tt := ui.NewTesterWith(func() {
			ui.Column().Children(model.updatesSection)
		}, 700, 500, ui.TesterOptions{Dark: true, Now: fixedNow()})
		t.Cleanup(tt.Close)
		tt.Frame()
		return tt
	}
	tt := open()
	for _, label := range []string{"Check for updates", "Toggle automatic update checks", "Toggle automatic update installs"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		tt.Frame()
	}
	if looked != 1 || checks || !installs {
		t.Errorf("looked %d times, checks %v, installs %v; want 1, false, true", looked, checks, installs)
	}

	enabled = false
	tt = open()
	if err := tt.Click("Check for updates"); err == nil {
		t.Error("a copy that can not update itself offers to look for updates")
	}
}
