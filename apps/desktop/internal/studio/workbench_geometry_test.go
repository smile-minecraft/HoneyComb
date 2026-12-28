package studio

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestWorkbenchGeometryAcrossThemes(t *testing.T) {
	for _, size := range []ui.Size{{Width: 960, Height: 640}, {Width: 1280, Height: 800}, {Width: 1440, Height: 900}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			m, tt := sizedWindow(t, size.Width, size.Height)
			if !m.Shell().SidebarVisible() {
				click(t, tt, "Show sidebar")
			}
			click(t, tt, "studio-native-app")
			for _, dark := range []bool{true, false} {
				if !dark {
					click(t, tt, "Settings")
					click(t, tt, "Open the Appearance settings page")
					click(t, tt, "Theme Daylight Honeycomb")
					click(t, tt, "Close settings")
				}
				tt.Frame()
				if m.Palette().Dark != dark {
					t.Fatal("theme switch did not reach canvas")
				}
				viewport := ui.Rect{W: size.Width, H: size.Height}
				inside := func(parent ui.Rect, name string) ui.Rect {
					t.Helper()
					r := box(t, tt, name)
					if r.W <= 0 || r.H <= 0 || r.X < parent.X-.5 || r.Y < parent.Y-.5 || r.X+r.W > parent.X+parent.W+.5 || r.Y+r.H > parent.Y+parent.H+.5 {
						t.Errorf("%s %v outside %v", name, r, parent)
					}
					return r
				}
				left := float32(0)
				for _, name := range []string{"Project rail", "Sidebar", "Stage", "Workspace deck"} {
					if name == "Sidebar" && !m.Shell().SidebarVisible() || name == "Workspace deck" && m.Shell().Deck().Collapsed() {
						continue
					}
					r := inside(viewport, name)
					if r.X < left-.5 {
						t.Errorf("%s begins at %.1f before %.1f", name, r.X, left)
					}
					left = r.X + r.W
				}
				header := inside(viewport, "Stage header")
				composer := inside(viewport, "Conversation composer")
				inside(composer, "Message composer")
				inside(composer, "Send message")
				if composer.Y < header.Y+header.H {
					t.Fatal("composer crosses header")
				}
				// Content may scroll vertically. Its horizontal bounds must always fit the stage.
				canvas := box(t, tt, "Stage")
				card := box(t, tt, "GenUI card genui-decision-ship")
				if card.X < canvas.X || card.X+card.W > canvas.X+canvas.W {
					t.Fatalf("card %v crosses stage %v", card, canvas)
				}
				approval := inside(card, "Approval approval-ship-genui")
				a, b := inside(approval, "Approve"), inside(approval, "Reject")
				if a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H {
					t.Fatalf("approval targets overlap: %v %v", a, b)
				}
				for _, name := range []string{"Approve", "Reject"} {
					if _, ok := tt.AccessByRole(ui.RoleButton, name); !ok {
						t.Errorf("missing accessible button %s", name)
					}
				}
			}
		})
	}
}

func TestResolvedRoomAnimationAndLensGeometry(t *testing.T) {
	c := stage.NewController(stage.Rect{Width: 450, Height: 384})
	bee := protocol.WorkBeeInstance{RunID: "test", TaskID: "worker", Status: protocol.WorkBeeStatusRunning}
	snap := protocol.PlanHexMapSnapshot{Tiles: []protocol.HexTile{{WorkID: "worker", ShortTitle: "核對長分支與變更內容 Review session", State: protocol.HexTileInProgress}}, ActiveBees: []protocol.WorkBeeInstance{bee}}
	c.ApplyHexMapSnapshot(snap)
	if !hasFloatingBees(c) {
		t.Fatal("worker resolved from active list did not animate")
	}
	hm := c.HexMap()
	for _, lens := range stage.LensValues() {
		if err := hm.SetLens(lens); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, cmd := range hm.Render(0) {
			if cmd.Tag != "hex.title" && cmd.Tag != "hex.lens.label" {
				continue
			}
			n++
			r := cmd.Rect
			for _, x := range []float64{r.X, r.Right()} {
				for _, y := range []float64{r.Y, r.Bottom()} {
					if !hm.Layout().Contains(hm.Layout().Origin, stage.Point{X: x, Y: y}) {
						t.Fatalf("label %v crosses the %s hex", r, lens)
					}
				}
			}
		}
		if lens == stage.LensStatus && n != 0 || lens != stage.LensStatus && n != 2 {
			t.Fatalf("lens %s has %d labels", lens, n)
		}
	}
	bee.Status = protocol.WorkBeeStatusPaused
	snap.Tiles[0].Bee = &bee
	c.ApplyHexMapSnapshot(snap)
	if hasFloatingBees(c) {
		t.Fatal("static override should stop animation")
	}
}

func TestRoomGaugeInsets(t *testing.T) {
	for _, radius := range []float32{20, 54, 98} {
		track := roomTrack(0, 0, radius)
		top := track.Bounds()
		pad := radius * .072 * 1.58 / 2
		if top.X >= 0 || top.X+top.W <= 0 || top.Y+top.H+pad >= -radius*.4 || -top.Y+pad >= radius || -top.Y-pad <= radius*.74 {
			t.Fatalf("single continuous track %v leaves top bevel at radius %g", top, radius)
		}
	}
}

func TestStandbyRoomWithoutWorkers(t *testing.T) {
	m, tt := sizedWindow(t, 960, 640)
	tt.Frame()
	controller := m.Shell().Stage()
	tile := protocol.HexTile{WorkID: "waiting", State: protocol.HexTileOpen, ShortTitle: "尚未開始 New session with a very long branch name"}
	controller.ApplyHexMapSnapshot(protocol.PlanHexMapSnapshot{Tiles: []protocol.HexTile{tile}})
	tt.Frame()
	if hasFloatingBees(controller) {
		t.Fatal("vacant room requested animation")
	}
	hm := controller.HexMap()
	for _, cmd := range hm.Render(0) {
		if cmd.Tag == "hex.title" || cmd.Text == tile.ShortTitle {
			t.Fatal("vacant room displays a title")
		}
	}
	center := hm.Layout().Origin
	cx, cy := float32(center.X)+m.stageOffset.X, float32(center.Y)+m.stageOffset.Y
	r := float32(hm.Layout().Radius) - 2
	picture := tt.Image()
	// Sample away from antialiased edges and glyphs. A plain text hexagon
	// has a single flat fill at all four locations.
	colors := map[[3]uint32]bool{}
	for _, pt := range []hexPt{{-.20, -.48}, {.20, -.48}, {-.43, -.25}, {0, .57}} {
		red, green, blue, _ := picture.At(int(cx+pt.x*r), int(cy+pt.y*r)).RGBA()
		colors[[3]uint32{red, green, blue}] = true
	}
	if len(colors) != 4 {
		t.Fatalf("expected two walls, a window and a floor at %v, got %v", center, colors)
	}
	if hit := hm.Click(center); hit.WorkID != tile.WorkID || hm.Selection().Kind != stage.SelectionTile {
		t.Fatal("the empty desk must select its task")
	}
}

func TestRoomNameplatesFollowCubeFaces(t *testing.T) {
	for _, side := range []float32{-1, 1} {
		m := bevelProjection(0, 0, 100, side)
		if m.C != 0 || m.D != 1 {
			t.Fatal("vertical letter stems must follow the posts")
		}
		for _, x := range []float32{-39, 39} {
			for _, y := range []float32{-11, 11} {
				// Project the maximum label box. On both faces the inner
				// and outer baselines are y = radius - abs(x) / sqrt(3).
				px, py := m.X+m.A*x, m.Y+m.B*x+y
				depth := py + side*px/1.7320508
				if side*px <= 0 || side*px >= 86.61 || depth <= 74 || depth >= 100 {
					t.Errorf("label crossed cube face %g at %g, %g", side, px, py)
				}
			}
		}
	}
}

func TestMiddleTruncatePathPreservesFilename(t *testing.T) {
	full := "apps/desktop/internal/studio/view.go"
	if got := middleTruncatePath(full, 60); got != full {
		t.Fatalf("untruncated = %q, want %q", got, full)
	}
	for _, budget := range []int{26, 18, 12} {
		got := middleTruncatePath(full, budget)
		if len([]rune(got)) > budget {
			t.Errorf("budget %d produced %q (%d runes)", budget, got, len([]rune(got)))
		}
		if budget >= 14 && got[len(got)-len("view.go"):] != "view.go" {
			t.Errorf("budget %d lost filename: %q", budget, got)
		}
	}
}

func TestRoomUrgentDistinguishesAbnormalRooms(t *testing.T) {
	normal := protocol.HexTile{State: protocol.HexTileInProgress}
	bee := protocol.WorkBeeInstance{Status: protocol.WorkBeeStatusRunning}
	if b, r := roomUrgent(normal, bee, 0.44); b || r {
		t.Fatalf("healthy room flagged urgent: blocked=%v review=%v", b, r)
	}
	if b, _ := roomUrgent(normal, bee, 0.84); !b {
		t.Fatal("over-budget room should be flagged blocked/urgent")
	}
	if _, r := roomUrgent(protocol.HexTile{State: protocol.HexTileReview}, bee, 0.35); !r {
		t.Fatal("review room should be flagged review/urgent")
	}
}
