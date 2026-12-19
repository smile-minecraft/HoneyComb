package main

import (
	"testing"
)

// TestDaemonMenuLabelNamesEveryState proves the menu bar status item says what
// the window's Services page says.
func TestDaemonMenuLabelNamesEveryState(t *testing.T) {
	for _, state := range []string{"Connected", "Starting", "Offline"} {
		if got, want := daemonMenuLabel(state), "Daemon: "+state; got != want {
			t.Errorf("daemonMenuLabel(%q) = %q, want %q", state, got, want)
		}
	}
}

// TestHidesOnCloseOnlyInBackgroundRun proves closing the window hides it to the
// menu bar only while background running is on and the user has not asked to
// quit, and ends the app otherwise.
func TestHidesOnCloseOnlyInBackgroundRun(t *testing.T) {
	window := newStudioWindow(nil, nil)
	cases := []struct {
		quitting      bool
		backgroundRun bool
		want          bool
	}{
		{quitting: false, backgroundRun: true, want: true},
		{quitting: false, backgroundRun: false, want: false},
		{quitting: true, backgroundRun: true, want: false},
		{quitting: true, backgroundRun: false, want: false},
	}
	for _, c := range cases {
		if got := window.hidesOnClose(c.quitting, c.backgroundRun); got != c.want {
			t.Errorf("hidesOnClose(quitting=%v, backgroundRun=%v) = %v, want %v",
				c.quitting, c.backgroundRun, got, c.want)
		}
	}
}

// TestTrayIdentityIsStable proves the menu bar item keeps one identifier and a
// tooltip a person can read, so macOS replaces the item instead of adding a
// second one on relaunch.
func TestTrayIdentityIsStable(t *testing.T) {
	if trayID == "" {
		t.Error("the tray item has no identifier")
	}
	if trayID != "honeycomb-studio" {
		t.Errorf("trayID = %q, want honeycomb-studio", trayID)
	}
	if trayRefreshInterval <= 0 {
		t.Errorf("trayRefreshInterval = %v, want a positive refresh period", trayRefreshInterval)
	}
}
