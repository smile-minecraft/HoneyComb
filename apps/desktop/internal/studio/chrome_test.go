package studio

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// The view tabs are painted on the canvas and the buttons beside them are
// widgets, so nothing but the shared density keeps them apart.
func TestStageTabsNeverSitUnderTheButtons(t *testing.T) {
	for _, collapsed := range []bool{false, true} {
		for _, width := range []float32{960, 1100, 1200, 1366, 1512, 1920} {
			t.Run(fmt.Sprintf("width %v deck collapsed %t", width, collapsed), func(t *testing.T) {
				model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(model.Close)
				tt := ui.NewTesterWith(model.View, width, 800, ui.TesterOptions{Dark: true, Now: fixedNow()})
				t.Cleanup(tt.Close)
				if collapsed {
					click(t, tt, "Deck")
				}
				tt.Frame()

				tabs := model.Shell().Stage().SwitcherRight()
				stageBox, ok := tt.Find("Stage")
				if !ok {
					t.Fatal("stage not found")
				}
				right := stageBox.X + float32(tabs-model.Shell().Stage().Bounds().X)
				for _, name := range []string{"Command palette  Cmd K", "Deck", "Auto-follow toggle", "Mute Intellect"} {
					button, shown := tt.Find(name)
					if name == "Deck" && !shown {
						t.Error("the deck button must stay reachable at every width")
					}
					if shown && button.X < right {
						t.Errorf("%s starts at %v, under the tabs that end at %v", name, button.X, right)
					}
				}
			})
		}
	}
}
