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

type hexPt struct {
	x, y float32
}

func hexVertices(cx, cy, r float32) [6]hexPt {
	var pts [6]hexPt
	for i := 0; i < 6; i++ {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		pts[i] = hexPt{
			x: cx + r*float32(math.Cos(angle)),
			y: cy + r*float32(math.Sin(angle)),
		}
	}
	return pts
}

func lerpHexPt(a, b hexPt, t float32) hexPt {
	return hexPt{
		x: a.x + (b.x-a.x)*t,
		y: a.y + (b.y-a.y)*t,
	}
}

func quadPath(a, b, c, d hexPt) ui.Path {
	var path ui.Path
	path.MoveTo(a.x, a.y)
	path.LineTo(b.x, b.y)
	path.LineTo(c.x, c.y)
	path.LineTo(d.x, d.y)
	path.Close()
	return path
}

func hexPathFromVerts(pts [6]hexPt) ui.Path {
	var path ui.Path
	for i, pt := range pts {
		if i == 0 {
			path.MoveTo(pt.x, pt.y)
		} else {
			path.LineTo(pt.x, pt.y)
		}
	}
	path.Close()
	return path
}

// paintEmptyHexCubeDepth adds subtle 3D hollow-cube interior corner lines to
// non-active plan tiles so the entire honeycomb reads as one cohesive
// isometric cube grid while keeping active AI-girl rooms the visual focus.
func paintEmptyHexCubeDepth(p *ui.Painter, pal *Palette, controller *stage.Controller, dx, dy float32) {
	hm := controller.HexMap()
	snap := hm.Snapshot()
	if len(snap.Tiles) == 0 {
		return
	}
	layout := hm.Layout()
	r := float32(layout.Radius)
	if r < 24 {
		return
	}
	activeByTask := activeBeeLookup(snap)
	for _, tile := range snap.Tiles {
		if tile.Bee != nil {
			continue
		}
		if _, ok := activeByTask[tile.WorkID]; ok {
			continue
		}
		center := layout.Center(tile.Coord)
		cx := float32(center.X) + dx
		cy := float32(center.Y) + dy
		rIn := (r - 1.0) * 0.87
		inVerts := hexVertices(cx, cy, rIn)
		innerPath := hexPathFromVerts(inVerts)
		// Subtle interior cube seams (U0->C, C->U4, C->U2) and inner bezel line.
		crease := pal.Hairline.Alpha(0.32)
		p.Line(inVerts[0].x, inVerts[0].y, cx, cy, 1, crease)
		p.Line(cx, cy, inVerts[4].x, inVerts[4].y, 1, crease)
		p.Line(cx, cy, inVerts[2].x, inVerts[2].y, 1, crease)
		p.StrokePath(&innerPath, 1, pal.Hairline.Alpha(0.28))
	}
}

func activeBeeLookup(snap protocol.PlanHexMapSnapshot) map[string]protocol.WorkBeeInstance {
	activeByTask := make(map[string]protocol.WorkBeeInstance, len(snap.ActiveBees))
	for _, b := range snap.ActiveBees {
		if b.TaskID != "" {
			activeByTask[b.TaskID] = b
		}
	}
	return activeByTask
}

func hasActiveBeeTile(snap protocol.PlanHexMapSnapshot, activeByTask map[string]protocol.WorkBeeInstance, tileCenter stage.Point, layout stage.HexLayout) bool {
	for _, tile := range snap.Tiles {
		bee := tile.Bee
		if bee == nil {
			if found, ok := activeByTask[tile.WorkID]; ok {
				b := found
				bee = &b
			}
		}
		if bee == nil {
			continue
		}
		c := layout.Center(tile.Coord)
		if math.Abs(c.X-tileCenter.X) < 1.5 && math.Abs(c.Y-tileCenter.Y) < 1.5 {
			return true
		}
	}
	return false
}

// paintHexMascotOverlay paints the 3D beveled hexagonal cube frame, diagonal-
// hatched clockwise context/step budget gauge inside the rim channel, exact
// pixel-aligned isometric cube room SVG with animated AI-girl, and clean
// non-overlapping budget & task readouts for every active tile.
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

	activeByTask := activeBeeLookup(snap)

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

		// Outer hexagon (cube silhouette) & inner hexagon (open room cavity).
		// Leave a crisp 2.2px gutter between neighbouring cubes matching the sketch,
		// with an 18.5% thick beveled rim wall forming the 3D hollow cube frame.
		rOut := r - 2.2
		rIn := rOut * 0.815
		outVerts := hexVertices(cx, cy, rOut)
		inVerts := hexVertices(cx, cy, rIn)
		outerPath := hexPathFromVerts(outVerts)
		innerPath := hexPathFromVerts(inVerts)

		// 1. Paint the 6 base 3D beveled rim wall faces with directional lighting.
		// Faces 0 (top-right) & 5 (top-left) catch upper light; faces 2 & 3 sit in deeper shade.
		rimAlphas := [6]float32{0.92, 0.78, 0.64, 0.68, 0.82, 0.96}
		rimBase := pal.Elevated
		for i := 0; i < 6; i++ {
			next := (i + 1) % 6
			facet := quadPath(outVerts[i], outVerts[next], inVerts[next], inVerts[i])
			p.FillPath(&facet, rimBase.Alpha(rimAlphas[i]))
		}

		// 2. Paint the clockwise context/step budget gauge INSIDE the thick 3D bevel rim
		// with diagonal architectural hatch strokes matching the hand-drawn reference.
		ratio, budgetLabel, hasBudget := beeBudgetRatio(*bee)
		budgetCol := beeBudgetColor(pal, *bee, ratio)
		isLead := bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead)
		if hasBudget && ratio > 0 {
			fillAlphas := [6]float32{0.96, 0.86, 0.76, 0.78, 0.88, 1.0}
			hatchCol := pal.Canvas.Alpha(0.32)
			for i := 0; i < 6; i++ {
				segFill := ratio*6 - float32(i)
				if segFill <= 0 {
					break
				}
				if segFill > 1 {
					segFill = 1
				}
				next := (i + 1) % 6
				vEnd := lerpHexPt(outVerts[i], outVerts[next], segFill)
				uEnd := lerpHexPt(inVerts[i], inVerts[next], segFill)
				filledFacet := quadPath(outVerts[i], vEnd, uEnd, inVerts[i])
				p.FillPath(&filledFacet, budgetCol.Alpha(fillAlphas[i]))

				// Crisp diagonal hatch marks inside the filled bevel rim channel.
				p.ClipPath(&filledFacet, func() {
					const steps = 6
					for h := 0; h <= steps; h++ {
						t0 := float32(h) / float32(steps)
						t1 := t0 + 0.16
						if t0 > segFill+0.16 {
							break
						}
						a := lerpHexPt(outVerts[i], outVerts[next], t0)
						bPt := lerpHexPt(inVerts[i], inVerts[next], t1)
						p.Line(a.x, a.y, bPt.x, bPt.y, 1.25, hatchCol)
					}
				})
			}
		} else if isLead {
			for i := 0; i < 6; i++ {
				next := (i + 1) % 6
				facet := quadPath(outVerts[i], outVerts[next], inVerts[next], inVerts[i])
				p.FillPath(&facet, pal.Bot.Alpha(0.42))
			}
		}

		// 3. Paint the pixel-aligned 3D isometric cube room + animated chibi AI-girl inside U0..U5.
		p.ClipPath(&innerPath, func() {
			kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
			action := assets.DetectMascotAction(bee.Action, string(bee.Status), bee.Role, bee.CurrentStep)
			frame := mascotFrameFor(*bee, timeMs, reduceMotion)
			if svg := mascotSVG(kind, action, frame); svg != nil {
				// Align SVG inner cube radius (96 of 100 half-viewBox) exactly to rIn.
				imgSize := rIn * 2.0 / float32(assets.MascotHexRadiusRatio)
				imgRect := ui.Rect{
					X: cx - imgSize/2,
					Y: cy - imgSize/2,
					W: imgSize,
					H: imgSize,
				}
				p.Image(svg, imgRect, ui.Contain)
			}
		})

		// 4. Crisp 3D architectural edge strokes: outer contour, inner cavity contour,
		// and all 6 miter bevel lines connecting outer corners to inner corners.
		outerEdgeCol := pal.Border
		if isLead {
			outerEdgeCol = pal.Bot
		} else if bee.Status == protocol.WorkBeeStatusBlocked {
			outerEdgeCol = pal.Danger
		}
		p.StrokePath(&outerPath, 1.6, outerEdgeCol)
		p.StrokePath(&innerPath, 1.2, pal.Hairline.Alpha(0.95))
		miterCol := pal.Hairline.Alpha(0.75)
		for i := 0; i < 6; i++ {
			p.Line(outVerts[i].x, outVerts[i].y, inVerts[i].x, inVerts[i].y, 1.1, miterCol)
		}

		// Lead hub outer accent hex frame tucked cleanly inside the cube gutter.
		if isLead {
			halo := hexPathFromVerts(hexVertices(cx, cy, rOut+1.5))
			p.StrokePath(&halo, 1.3, pal.Bot.Alpha(0.85))
		}

		// 5. Top-vertex compact budget pill tucked strictly inside the upper cube bevel
		// so it never overlaps hair/headband or any neighbouring cube's bottom title.
		if hasBudget && r >= 44 {
			labelLayout := p.ShapeText(budgetLabel, s.Of(s.FontSize(8.5), s.FontWeight(s.Semibold), s.SingleLine(true)), r*0.7)
			pillW := labelLayout.Width + 7
			pillH := float32(12)
			pillRect := ui.Rect{
				X: cx - pillW/2,
				Y: cy - rOut + 3,
				W: pillW,
				H: pillH,
			}
			p.Fill(pillRect, pal.Canvas.Alpha(0.92), 3.5)
			p.Border(pillRect, budgetCol.Alpha(0.70), 1, 3.5)
			p.Text(labelLayout, pillRect.X+3.5, pillRect.Y+(pillH-labelLayout.Height)/2, budgetCol)
		}

		// 6. Compact high-contrast task title pill centred strictly inside the lower
		// cube wedge so adjacent hexes never collide with the label.
		if title := strings.TrimSpace(tile.ShortTitle); title != "" && r >= 44 {
			maxTextW := rOut * 0.96
			titleLayout := p.ShapeText(title, s.Of(s.FontSize(8.5), s.FontWeight(s.Medium), s.SingleLine(true)), maxTextW)
			pillW := titleLayout.Width + 8
			if pillW > maxTextW+8 {
				pillW = maxTextW + 8
			}
			pillH := float32(13.5)
			pillRect := ui.Rect{
				X: cx - pillW/2,
				Y: cy + rOut*0.58,
				W: pillW,
				H: pillH,
			}
			p.Fill(pillRect, pal.Canvas.Alpha(0.90), 3.5)
			p.Border(pillRect, pal.Border.Alpha(0.68), 1, 3.5)
			p.Text(titleLayout, pillRect.X+(pillW-titleLayout.Width)/2, pillRect.Y+(pillH-titleLayout.Height)/2, pal.Text)
		}
	}
}
