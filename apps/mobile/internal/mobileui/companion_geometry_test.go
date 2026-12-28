package mobileui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestCompanionGeometryAcrossThemes(t *testing.T) {
	for _, size := range []ui.Size{{Width: 375, Height: 812}, {Width: 390, Height: 844}, {Width: 430, Height: 932}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			v := newGenUIView(t, &fakeGenUISender{})
			v.tt.Resize(size.Width, size.Height)
			title := strings.Repeat("核對資料遷移 release/mobile-companion ", 3)
			v.model.SetLink(LinkState{Online: true, Label: strings.Repeat("Broker主機", 15)})
			v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_one", title, protocol.ApprovalRiskHigh)}})
			target := func(role ui.AccessRole, name string) ui.Rect {
				t.Helper()
				node, ok := v.tt.AccessByRole(role, name)
				if !ok {
					t.Fatalf("no accessible target %s", name)
				}
				r := node.Bounds
				if r.W < 44 || r.H < 44 || r.X < 0 || r.X+r.W > size.Width+.5 || r.Y < 0 || r.Y+r.H > size.Height+.5 {
					t.Fatalf("%s target %v", name, r)
				}
				return r
			}
			for _, pal := range BuiltinPalettes() {
				theme, err := app.NewTheme(pal)
				if err != nil {
					t.Fatal(err)
				}
				if err := v.model.ApplyTheme(theme); err != nil {
					t.Fatal(err)
				}
				v.tt.Frame()
				if v.model.Palette().Dark != (pal.Kind == protocol.ThemeKindDark) {
					t.Fatal("theme did not update")
				}
				edge := float32(0)
				for _, tab := range app.TabValues() {
					r := target(ui.RoleTab, tab.Title())
					if r.X < edge-.5 || r.W < size.Width/4-1 || r.W > size.Width/4+1 {
						t.Errorf("%s %v before edge %v or unequal width", tab, r, edge)
					}
					if v.ctl.ActiveTab() == tab {
						indicator, ok := v.tt.Find("Active tab indicator")
						if !ok {
							t.Fatal("missing tab indicator")
						}
						center := indicator.X + indicator.W/2 - r.X - r.W/2
						if center < -1 || center > 1 {
							t.Fatalf("indicator %v off center in %v", indicator, r)
						}
					}
					edge = r.X + r.W
				}
				card, ok := v.tt.Find("Decision card " + title)
				if !ok || card.X < 0 || card.X+card.W > size.Width+.5 {
					t.Fatalf("decision card bounds %v", card)
				}
				reject := target(ui.RoleButton, "GenUI reject appr_art_one art_one")
				approve := target(ui.RoleButton, "GenUI approve appr_art_one art_one")
				if reject.X < card.X || approve.X+approve.W > card.X+card.W || reject.X+reject.W+8 > approve.X || reject.Y != approve.Y || approve.Y+approve.H > card.Y+card.H {
					t.Fatalf("actions %v %v in %v", reject, approve, card)
				}
				arm := target(ui.RoleButton, "Arm emergency halt")
				status, ok := v.tt.Find("Broker status")
				if !ok || status.X+status.W > arm.X {
					t.Fatal("long broker name crowds halt")
				}
				v.click("Arm emergency halt")
				confirm := target(ui.RoleButton, app.KillSwitchLabelArmed)
				cancel := target(ui.RoleButton, "Cancel halt")
				if confirm.Y < cancel.Y+cancel.H+8 || cancel.Y < arm.Y+arm.H {
					t.Errorf("unsafe halt geometry %v %v %v", arm, cancel, confirm)
				}
				v.tt.ClickAt(ui.Point{X: arm.X + arm.W/2, Y: arm.Y + arm.H/2})
				if v.ctl.Usage().KillSwitch().State() != app.KillSwitchArmed {
					t.Fatal("a repeated tap at the same position changed halt state")
				}
				v.click("Cancel halt")
			}
		})
	}
}

func TestTabletLayoutMatchesDesktopSplit(t *testing.T) {
	for _, size := range []ui.Size{{Width: 768, Height: 1024}, {Width: 1024, Height: 768}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			v := newGenUIView(t, &fakeGenUISender{})
			v.tt.Resize(size.Width, size.Height)
			if err := v.ctl.Bots().ApplyBots(testBots()); err != nil {
				t.Fatal(err)
			}
			v.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
			v.apply(app.KindUsageUpdated, testUsageSnapshot())
			v.applyAgent(testSessions()...)
			v.snapshot(protocol.GenUISnapshot{
				BootID:    "boot-tablet",
				LastSeq:   1,
				Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_tab", "Approve rollout", protocol.ApprovalRiskHigh)},
			})
			for _, pal := range BuiltinPalettes() {
				theme, err := app.NewTheme(pal)
				if err != nil {
					t.Fatal(err)
				}
				if err := v.model.ApplyTheme(theme); err != nil {
					t.Fatal(err)
				}
				v.tt.Frame()
				ws, ok := v.tt.Find("Tablet workspace")
				if !ok || ws.W < size.Width-1 {
					t.Fatalf("tablet workspace missing or undersized: %v", ws)
				}
				rail, ok := v.tt.Find("Destinations")
				if !ok || rail.W < 56 || rail.W > 76 || rail.H < ws.H-1 {
					t.Fatalf("tablet left rail bounds = %v in %v", rail, ws)
				}
				prevY := float32(-1)
				for _, tab := range app.TabValues() {
					node, ok := v.tt.AccessByRole(ui.RoleTab, tab.Title())
					if !ok {
						t.Fatalf("missing tablet rail tab %s", tab.Title())
					}
					r := node.Bounds
					if r.X < rail.X-.5 || r.X+r.W > rail.X+rail.W+.5 || r.Y <= prevY {
						t.Errorf("rail tab %s bounds %v out of order in %v", tab.Title(), r, rail)
					}
					prevY = r.Y
				}
				for _, tab := range app.TabValues() {
					if err := v.model.SelectTab(tab); err != nil {
						t.Fatal(err)
					}
					v.tt.Frame()
					content, ok := v.tt.Find("Tab content")
					if !ok || content.X < rail.X+rail.W-.5 || content.X+content.W > size.Width+.5 {
						t.Errorf("tab %s content %v overlaps rail %v", tab, content, rail)
					}
				}
			}
		})
	}
}
