package studio

import (
	"fmt"
	"math"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type mascotCacheKey struct {
	kind   assets.MascotKind
	action assets.MascotAction
	frame  int
}

var mascotSVGCache sync.Map

// mascotSVG returns the cached parsed *ui.SVG for one character, action, and
// animation frame.
func mascotSVG(kind assets.MascotKind, action assets.MascotAction, frame int) *ui.SVG {
	if frame < 0 {
		frame = 0
	}
	key := mascotCacheKey{
		kind:   kind,
		action: action,
		frame:  frame % assets.MascotFrameCount,
	}
	if cached, ok := mascotSVGCache.Load(key); ok {
		svg, _ := cached.(*ui.SVG)
		return svg
	}
	raw := assets.MascotSVG(kind, action, key.frame)
	parsed, err := ui.ParseSVG(raw)
	if err != nil {
		return nil
	}
	mascotSVGCache.Store(key, parsed)
	return parsed
}

// mascotFrameFor resolves the current animation frame (0..3) at timeMs. Static
// or reduced-motion bees hold frame 0.
func mascotFrameFor(bee protocol.WorkBeeInstance, timeMs int64, reduceMotion bool) int {
	if reduceMotion || timeMs <= 0 {
		return 0
	}
	switch bee.Status {
	case protocol.WorkBeeStatusBlocked, protocol.WorkBeeStatusPaused, protocol.WorkBeeStatusIdle:
		return 0
	}
	// Stagger phase per run ID so neighbouring AI-girls animate naturally out of sync.
	phaseShift := int64(0)
	for i := 0; i < len(bee.RunID); i++ {
		phaseShift += int64(bee.RunID[i]) * 37
	}
	const framePeriodMs = 300
	return int(((timeMs + phaseShift) / framePeriodMs) % assets.MascotFrameCount)
}

// beeBudgetRatio returns the perimeter gauge progress in [0, 1] and a compact
// label (such as "44%" or "12/40") from context usage or step budget.
func beeBudgetRatio(bee protocol.WorkBeeInstance) (float32, string, bool) {
	if bee.ContextPercent > 0 {
		pct := bee.ContextPercent
		if pct > 100 {
			pct = 100
		}
		return float32(pct / 100.0), fmt.Sprintf("%.0f%%", pct), true
	}
	if bee.MaxSteps > 0 && bee.Steps >= 0 {
		ratio := float64(bee.Steps) / float64(bee.MaxSteps)
		if ratio > 1 {
			ratio = 1
		}
		return float32(ratio), fmt.Sprintf("%d/%d", bee.Steps, bee.MaxSteps), true
	}
	return 0, "", false
}

// beeBudgetColor maps budget ratio and role to a semantic palette colour.
func beeBudgetColor(pal *Palette, bee protocol.WorkBeeInstance, ratio float32) s.Color {
	switch {
	case bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.80:
		return pal.Danger
	case bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead):
		return pal.Bot
	case bee.Status == protocol.WorkBeeStatusReviewing || strings.EqualFold(bee.Role, protocol.RunRoleReviewer):
		return pal.Review
	default:
		return pal.Honey
	}
}

// paintHexMascotOverlay paints the double-bordered hexagon room interior,
// perimeter context/step budget gauge, and model-detected animated AI-girl
// illustration inside every active tile of the hex map.
func paintHexMascotOverlay(p *ui.Painter, pal *Palette, controller *stage.Controller, dx, dy float32, timeMs int64, reduceMotion bool) {
	hm := controller.HexMap()
	snap := hm.Snapshot()
	if len(snap.Tiles) == 0 {
		return
	}
	layout := hm.Layout()
	r := float32(layout.Radius)
	if r < 18 {
		return
	}

	// Build a lookup from WorkID -> ActiveBee when Bee is stored on ActiveBees.
	activeByTask := make(map[string]protocol.WorkBeeInstance, len(snap.ActiveBees))
	for _, b := range snap.ActiveBees {
		if b.TaskID != "" {
			activeByTask[b.TaskID] = b
		}
	}

	for _, tile := range snap.Tiles {
		bee := tile.Bee
		if bee == nil {
			if found, ok := activeByTask[tile.WorkID]; ok {
				copyBee := found
				bee = &copyBee
			}
		}
		if bee == nil {
			continue
		}
		center := layout.Center(tile.Coord)
		cx := float32(center.X) + dx
		cy := float32(center.Y) + dy

		// Build outer and inner pointy-top hexagon paths starting at top vertex (-90 deg).
		outerPath := hexPolygonPath(cx, cy, r-1.5)
		innerPath := hexPolygonPath(cx, cy, r*0.87)

		// Subtle isometric room depth corner lines inside the inner hexagon.
		p.ClipPath(&innerPath, func() {
			wallCol := pal.Hairline.Alpha(0.55)
			topX, topY := cx, cy-r*0.87
			backY := cy + r*0.18
			p.Line(topX, topY, cx, backY, 1, wallCol)
			p.Line(cx, backY, cx-r*0.76, cy+r*0.44, 1, wallCol)
			p.Line(cx, backY, cx+r*0.76, cy+r*0.44, 1, wallCol)

			// Detect model -> AI-girl character & live action -> animated SVG frame.
			kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
			action := assets.DetectMascotAction(bee.Action, string(bee.Status), bee.Role, bee.CurrentStep)
			frame := mascotFrameFor(*bee, timeMs, reduceMotion)
			if svg := mascotSVG(kind, action, frame); svg != nil {
				imgSize := r * 1.48
				imgRect := ui.Rect{
					X: cx - imgSize/2,
					Y: cy - imgSize*0.54,
					W: imgSize,
					H: imgSize,
				}
				p.Image(svg, imgRect, ui.Contain)
			}
		})

		// Inner subtle bezel outline.
		p.StrokePath(&innerPath, 1.2, pal.Hairline)

		// Outer hexagon perimeter gauge showing context % or step budget.
		ratio, budgetLabel, hasBudget := beeBudgetRatio(*bee)
		strokeW := float32(3.4)
		if r < 40 {
			strokeW = 2.4
		}
		if hasBudget {
			p.StrokePath(&outerPath, strokeW, pal.TrackBg)
			if ratio > 0 {
				arc := hexPolygonPath(cx, cy, r-1.5)
				arc.Cap(ui.RoundCap).Join(ui.RoundJoin).Trim(0, ratio)
				p.StrokePath(&arc, strokeW, beeBudgetColor(pal, *bee, ratio))
			}
		} else if bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead) {
			p.StrokePath(&outerPath, 2.5, pal.Bot)
		}

		// Lead hub outer accent ring so the main agent at center stands out clearly.
		if bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead) {
			halo := hexPolygonPath(cx, cy, r+3.2)
			p.StrokePath(&halo, 1.4, pal.Bot.Alpha(0.75))
		}

		// Compact budget readout tucked neatly at the top vertex inside the border.
		if hasBudget && r >= 48 {
			labelLayout := p.ShapeText(budgetLabel, s.Of(s.FontSize(9.5), s.FontWeight(s.Semibold), s.SingleLine(true)), r)
			pillW := labelLayout.Width + 8
			pillH := float32(14)
			pillRect := ui.Rect{
				X: cx - pillW/2,
				Y: cy - r*0.86 + 3,
				W: pillW,
				H: pillH,
			}
			p.Fill(pillRect, pal.Elevated.Alpha(0.88), 4)
			p.Text(labelLayout, pillRect.X+4, pillRect.Y+(pillH-labelLayout.Height)/2, beeBudgetColor(pal, *bee, ratio))
		}
	}
}

// hexPolygonPath constructs a closed pointy-top hexagon ui.Path centered at
// (cx, cy) with radius r, starting from the top vertex and tracing clockwise.
func hexPolygonPath(cx, cy, r float32) ui.Path {
	var path ui.Path
	for i := 0; i < 6; i++ {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		x := cx + r*float32(math.Cos(angle))
		y := cy + r*float32(math.Sin(angle))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	path.Close()
	return path
}
