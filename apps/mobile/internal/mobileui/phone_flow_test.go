package mobileui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// Pairing stays in the header. Only Usage can start a phone halt.
func TestPhonePairAndHaltFlow(t *testing.T) {
	// Accessible names of the header and the pairing sheet controls. The
	// sheet names its buttons inline, so the test keeps the names here
	// rather than quoting the sentences the sheet shows.
	const (
		pairOpenLabel   = "Pair with broker"
		pairCancelLabel = "Cancel pairing"
		armHaltLabel    = app.KillSwitchLabelIdle
		cancelHaltLabel = "Cancel halt"
	)
	for _, size := range []ui.Size{{Width: 375, Height: 812}, {Width: 430, Height: 932}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			theme, err := DefaultTheme()
			if err != nil {
				t.Fatal(err)
			}
			var pairs, halts, resumes int
			model, err := NewModel(app.NewController(theme, nil), Options{
				Connect: func(PairRequest) error {
					pairs++
					return nil
				},
				Async: func(fn func()) { fn() },
				Hooks: Hooks{
					OnHalt:   func() { halts++ },
					OnResume: func() { resumes++ },
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(model.View, size.Width, size.Height)
			t.Cleanup(tt.Close)
			kill := model.ctl.Usage().KillSwitch()

			// click taps one control by its accessible name and settles the
			// motion of the sheet and the kill switch card.
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("click %q: %v (texts %q)", label, err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			// pairAndCancel opens the pairing sheet from the header and
			// cancels it again, and fails when the sheet stayed behind.
			pairAndCancel := func(where string) {
				t.Helper()
				click(pairOpenLabel)
				if !tt.HasText(PairSheetTitle) {
					t.Fatalf("%s: the pairing sheet did not open; texts %q", where, tt.Texts())
				}
				click(pairCancelLabel)
				if tt.HasText(PairSheetTitle) || tt.HasText(PairEndpointLabel) {
					t.Fatalf("%s: the pairing sheet stayed open; texts %q", where, tt.Texts())
				}
				if model.pair.open.Peek() {
					t.Fatalf("%s: the pairing sheet is still marked open", where)
				}
			}

			pairAndCancel("first tab")
			if pairs != 0 {
				t.Fatalf("cancelling the pairing sheet paired with the broker: calls = %d", pairs)
			}
			if state := kill.State(); state != app.KillSwitchIdle {
				t.Fatalf("cancelling the pairing sheet changed the kill switch: state = %s", state)
			}

			// The emergency halt arms from Settings (via the sidebar drawer) and cancels from the top banner.
			model.SetLink(LinkState{Online: true})
			tt.Frame()
			click("Open sidebar")
			click("Settings")
			click(armHaltLabel)
			if state := kill.State(); state != app.KillSwitchArmed {
				t.Fatalf("state after the Settings arm = %s, want armed", state)
			}
			click(cancelHaltLabel)
			if state := kill.State(); state != app.KillSwitchIdle {
				t.Fatalf("state after cancelling the arm = %s, want idle", state)
			}

			// The same two controls still work after a tab switch.
			click(app.TabHive.Title())
			if got := model.ctl.ActiveTab(); got != app.TabHive {
				t.Fatalf("active tab after tapping %s = %s", app.TabHive.Title(), got)
			}
			model.SetLink(LinkState{})
			tt.Frame()
			pairAndCancel("hive tab")
			model.SetLink(LinkState{Online: true})
			tt.Frame()
			click("Open sidebar")
			click("Settings")
			click(armHaltLabel)
			if state := kill.State(); state != app.KillSwitchArmed {
				t.Fatalf("state after the hive tab arm = %s, want armed", state)
			}
			click(cancelHaltLabel)
			if state := kill.State(); state != app.KillSwitchIdle {
				t.Fatalf("state after cancelling the arm on the hive tab = %s, want idle", state)
			}

			if pairs != 0 || halts != 0 || resumes != 0 {
				t.Fatalf("the walk paired or halted the fleet: pairs = %d halts = %d resumes = %d", pairs, halts, resumes)
			}
		})
	}
}
