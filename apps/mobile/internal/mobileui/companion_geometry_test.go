package mobileui

import (
	"fmt"
	"math"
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
				status, ok := v.tt.Find("Broker status")
				if !ok || status.X+status.W > size.Width-15 {
					t.Fatal("broker status outside header")
				}
				v.click(app.TabUsage.Title())
				arm := target(ui.RoleButton, app.KillSwitchLabelIdle)
				v.click(app.KillSwitchLabelIdle)
				confirm := target(ui.RoleButton, app.KillSwitchLabelArmed)
				cancel := target(ui.RoleButton, "Cancel halt")
				if confirm.Y < cancel.Y+cancel.H+8 || (cancel.Y < arm.Y+arm.H && arm.Y < confirm.Y+confirm.H) {
					t.Errorf("unsafe halt geometry %v %v %v", arm, cancel, confirm)
				}
				v.tt.ClickAt(ui.Point{X: arm.X + arm.W/2, Y: arm.Y + arm.H/2})
				if v.ctl.Usage().KillSwitch().State() != app.KillSwitchArmed {
					t.Fatal("a repeated tap at the same position changed halt state")
				}
				v.click("Cancel halt")
				v.click(app.TabBots.Title())
			}
		})
	}
}

// TestTabletControlsKeepDesktopMeasure checks that the tablet workspace never
// stretches a control into a full width block: the decision buttons, the
// permission choices and the kill switch keep the compact natural width of the
// desktop Studio instead of the thumb sized blocks of the phone.
func TestTabletControlsKeepDesktopMeasure(t *testing.T) {
	const width, height float32 = 1024, 768
	v := newGenUIView(t, &fakeGenUISender{})
	v.tt.Resize(width, height)
	v.apply(app.KindUsageUpdated, testUsageSnapshot())
	v.applyAgent(testSessions()...)
	if err := v.ctl.Agent().SelectSession("session-core"); err != nil {
		t.Fatal(err)
	}
	if err := v.ctl.Agent().SetState(testSessionState("session-core")); err != nil {
		t.Fatal(err)
	}
	v.model.Changed()
	v.tt.Frame()
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-tablet",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_tab", "Approve rollout", protocol.ApprovalRiskHigh)},
	})
	compact := func(role ui.AccessRole, name string) ui.Rect {
		t.Helper()
		node, ok := v.tt.AccessByRole(role, name)
		if !ok {
			t.Fatalf("no accessible control %s", name)
		}
		if node.Bounds.W > 260 {
			t.Errorf("%s is %v wide, want a compact control", name, node.Bounds)
		}
		return node.Bounds
	}
	if err := v.model.SelectTab(app.TabAgent); err != nil {
		t.Fatal(err)
	}
	v.tt.Frame()
	compact(ui.RoleButton, "GenUI reject appr_art_tab art_tab")
	compact(ui.RoleButton, "GenUI approve appr_art_tab art_tab")
	// The three permission choices of a question share one wrapped row instead
	// of three full width blocks stacked on top of each other.
	choices := []string{
		"Answer Run the test suite? with Allow this time",
		"Answer Run the test suite? with Allow for this session",
		"Answer Run the test suite? with No thanks",
	}
	first := compact(ui.RoleButton, choices[0])
	for _, name := range choices[1:] {
		next := compact(ui.RoleButton, name)
		if math.Abs(float64(next.Y-first.Y)) > 1 {
			t.Errorf("%s sits on row %.0f, want the row of %s at %.0f", name, next.Y, choices[0], first.Y)
		}
		if next.X <= first.X {
			t.Errorf("%s sits at %.0f, want it beside %s at %.0f", name, next.X, choices[0], first.X)
		}
	}
	if err := v.model.SelectTab(app.TabUsage); err != nil {
		t.Fatal(err)
	}
	v.tt.Frame()
	compact(ui.RoleButton, app.KillSwitchLabelIdle)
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
				if !ok || rail.W != railWidth || rail.H < ws.H-1 {
					t.Fatalf("tablet project rail bounds = %v in %v, want %d wide", rail, ws, railWidth)
				}
				// The rail of the desktop Studio carries no captions: the bot
				// direct message slot and the project badge are its only
				// destinations, and both are named for assistive technology.
				for _, label := range []string{railBotDMLabel, railProjectLabel} {
					node, ok := v.tt.AccessByRole(ui.RoleTab, label)
					if !ok {
						t.Fatalf("missing rail destination %s", label)
					}
					r := node.Bounds
					if r.X < rail.X-.5 || r.X+r.W > rail.X+rail.W+.5 {
						t.Errorf("rail destination %s bounds %v escape the rail %v", label, r, rail)
					}
				}
				sidebar, ok := v.tt.Find("Sidebar")
				if !ok || sidebar.W != sidebarWidth || sidebar.X < rail.X+rail.W-.5 {
					t.Fatalf("tablet studio sidebar bounds = %v, want %d wide beside %v", sidebar, sidebarWidth, rail)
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
					// The sidebar is resident on every destination, so the
					// sheet never jumps when the operator moves between them.
					if again, ok := v.tt.Find("Sidebar"); !ok || again != sidebar {
						t.Errorf("tab %s moved the studio sidebar from %v to %v", tab, sidebar, again)
					}
					header, ok := v.tt.Find("Stage header")
					if !ok || header.H != stageHeaderHeight {
						t.Errorf("tab %s stage header = %v, want %g tall", tab, header, float32(stageHeaderHeight))
					}
				}
				if err := v.model.SelectTab(app.TabHive); err != nil {
					t.Fatal(err)
				}
				v.tt.Frame()
				if _, ok := v.tt.Find("Hex map lens"); !ok {
					t.Fatal("tablet hex map has no lens switcher")
				}
				for _, lens := range hiveLensValues() {
					if _, ok := v.tt.AccessByRole(ui.RoleTab, "Hex map lens "+lens.label()); !ok {
						t.Fatalf("hex map lens switcher is missing %s", lens.label())
					}
				}
				// The deck follows the window width until the operator toggles
				// it, and the stage header control flips it either way.
				wantDeck := size.Width >= deckBreakpoint
				if _, ok := v.tt.Find("Workspace deck"); ok != wantDeck {
					t.Fatalf("deck presence = %v, want %v at %g wide", ok, wantDeck, size.Width)
				}
				v.click("Toggle deck")
				if _, ok := v.tt.Find("Workspace deck"); ok == wantDeck {
					t.Fatalf("toggling the deck left it %v at %g wide", ok, size.Width)
				}
				v.click("Toggle deck")
				if _, ok := v.tt.Find("Workspace deck"); ok != wantDeck {
					t.Fatalf("toggling the deck back left it %v at %g wide", ok, size.Width)
				}
			}
		})
	}
}

// The left gutter should have the same fill all the way to the edge, even
// on high-risk cards. Risk and permission choices must remain readable.
func TestPhoneCardGutters(t *testing.T) {
	check := func(tt *ui.Tester, label string, inset float32) {
		t.Helper()
		r := boundsOf(t, tt, label)
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / phoneWidth
		x, y := int((r.X-inset)*scale), int((r.Y+8)*scale)
		if x < 0 || y >= img.Bounds().Dy() {
			t.Fatalf("%s outside viewport: %v", label, r)
		}
		if img.RGBAAt(x, y) != img.RGBAAt(x+int(6*scale), y) {
			t.Errorf("%s has a left stripe at %d,%d", label, x, y)
		}
	}
	h := chatHarness(t)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	check(h.tt, "Agent question "+testPermission().Title, 0)
	for _, choice := range testPermission().Choices {
		h.wantText(choice.Name)
	}
	v := newGenUIView(t, &fakeGenUISender{})
	card := genuiDecisionCardArtifact(t, "art_gutter", "Release approval", protocol.ApprovalRiskHigh)
	note := protocol.DeclarativeUINode{ID: "note", Type: protocol.UINodeCallout, Text: "Review changes.", Props: genuiProps(t, protocol.CalloutProps{Tone: protocol.UIToneWarning, Title: "Review required"})}
	card.Tree.Children = append([]protocol.DeclarativeUINode{note}, card.Tree.Children...)
	v.snapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{card}})
	v.wantText("High risk")
	check(v.tt, "Decision card "+card.Title, 0)
	check(v.tt, "Review required", 12)
}

func TestPortraitAndAccentVariants(t *testing.T) {
	for _, kind := range []string{"default", "openai", "gemini", "claude", "deepseek", "kimi", "qwen", "glm"} {
		if svg := companionPortraits()[kind]; svg == nil || len(svg.Unsupported()) != 0 {
			t.Errorf("invalid portrait %s", kind)
		}
	}
	v := newGenUIView(t, &fakeGenUISender{})
	v.model.tab.Set(tabIndex(app.TabUsage))
	v.tt.Frame()
	v.click("Accent Green")
	if p := v.model.Palette(); p.Color(app.TokenAccentHoney) != p.Color(app.TokenStatusSuccess) {
		t.Fatal("missing green accent")
	}
	v.model.accentDraft.text.Set("18,132,245")
	v.tt.Frame()
	v.click("Apply accent")
	if got := accentHex(v.model.Palette().Color(app.TokenAccentHoney)); got != "#1284F5" {
		t.Fatalf("RGB became %s", got)
	}
	v.click("Accent Default")
	if p := v.model.Palette(); p.Color(app.TokenAccentHoney) != NewPalette(v.model.ctl.Theme()).Color(app.TokenAccentHoney) {
		t.Fatal("accent reset failed")
	}
}
