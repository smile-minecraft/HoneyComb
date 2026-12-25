package studio

import (
	"fmt"
	"math"
	"strconv"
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

// beeBudgetRatio returns the continuous outer capacity bar progress in [0, 1]
// and a compact label (such as "44%" or "12/40") from context usage or step budget.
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

// parseHexColor parses a #RRGGBB hex string into a MyGo s.Color.
func parseHexColor(hex string) s.Color {
	clean := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(clean) != 6 {
		return s.RGB(128, 128, 128)
	}
	v, err := strconv.ParseUint(clean, 16, 32)
	if err != nil {
		return s.RGB(128, 128, 128)
	}
	return s.RGB(uint8((v>>16)&0xff), uint8((v>>8)&0xff), uint8(v&0xff))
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

// hexRoundedPath builds a closed pointy-top hexagon path with softly rounded
// corners, starting cleanly from the top vertex (12 o'clock) clockwise so a
// trimmed stroke forms one unbroken continuous context capacity strip.
func hexRoundedPath(cx, cy, r, cornerFraction float32) ui.Path {
	verts := hexVertices(cx, cy, r)
	if cornerFraction <= 0 || cornerFraction > 0.25 {
		cornerFraction = 0.08
	}
	var path ui.Path
	// Start cleanly at the midpoint of the top vertex curve (V0) so Trim(0, ratio)
	// begins strictly at 12 o'clock and glides clockwise continuously.
	v0Prev := lerpHexPt(verts[0], verts[5], cornerFraction)
	v0Next := lerpHexPt(verts[0], verts[1], cornerFraction)
	topMid := lerpHexPt(lerpHexPt(v0Prev, verts[0], 0.5), lerpHexPt(verts[0], v0Next, 0.5), 0.5)
	path.MoveTo(topMid.x, topMid.y)
	path.QuadTo(
		(verts[0].x+v0Next.x)/2, (verts[0].y+v0Next.y)/2,
		v0Next.x, v0Next.y,
	)
	for i := 1; i <= 5; i++ {
		prev := verts[i-1]
		curr := verts[i]
		next := verts[(i+1)%6]
		enter := lerpHexPt(curr, prev, cornerFraction)
		exit := lerpHexPt(curr, next, cornerFraction)
		path.LineTo(enter.x, enter.y)
		path.QuadTo(curr.x, curr.y, exit.x, exit.y)
	}
	path.LineTo(v0Prev.x, v0Prev.y)
	path.QuadTo(
		(v0Prev.x+verts[0].x)/2, (v0Prev.y+verts[0].y)/2,
		topMid.x, topMid.y,
	)
	path.Close()
	return path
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

// paintSlantedBevelText draws crisp text centered at (mx, my) rotated flush
// along an isometric 30-degree bevel face (angleRad = +pi/6 for bottom-left,
// -pi/6 for bottom-right).
func paintSlantedBevelText(p *ui.Painter, text string, mx, my float32, angleRad float64, fontSize, maxW float32, weight s.Weight, col, shadowCol s.Color) {
	if text == "" || maxW <= 8 {
		return
	}
	layout := p.ShapeText(text, s.Of(s.FontSize(fontSize), s.FontWeight(weight), s.SingleLine(true)), maxW)
	cos := float32(math.Cos(angleRad))
	sin := float32(math.Sin(angleRad))
	mat := ui.Matrix{
		A: cos, B: sin,
		C: -sin, D: cos,
		X: mx, Y: my,
	}
	p.Transform(mat, func() {
		tx := -layout.Width / 2
		ty := -layout.Height / 2
		if shadowCol.A > 0 {
			p.Text(layout, tx, ty+0.9, shadowCol)
		}
		p.Text(layout, tx, ty, col)
	})
}

// paintHexMascotOverlay paints the live Honeycomb view: ONLY active agent tiles
// are rendered as model-themed 3D isometric cube dioramas with a continuous
// outer hexagonal context capacity bar and 30-degree slanted bevel labels.
// Text-only unoccupied tiles are intentionally omitted so the honeycomb stays
// focused, sculptural, and immediately scannable.
func paintHexMascotOverlay(p *ui.Painter, pal *Palette, controller *stage.Controller, dx, dy float32, timeMs int64, reduceMotion bool, emptyMessage string) {
	hm := controller.HexMap()
	snap := hm.Snapshot()
	bounds := controller.Bounds()
	layout := hm.Layout()
	r := float32(layout.Radius)
	if r < 18 {
		return
	}

	activeByTask := activeBeeLookup(snap)
	selectedWorkID := hm.Selection().WorkID
	drawn := 0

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
		drawn++

		center := layout.Center(tile.Coord)
		cx := float32(center.X) + dx
		cy := float32(center.Y) + dy

		kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
		action := assets.DetectMascotAction(bee.Action, string(bee.Status), bee.Role, bee.CurrentStep)
		theme := assets.MascotThemeFor(kind)
		ratio, budgetLabel, hasBudget := beeBudgetRatio(*bee)
		isLead := bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead)
		isSelected := selectedWorkID != "" && selectedWorkID == tile.WorkID

		// Concentric 3D hexagonal housing geometry:
		// - rOut: sculpted outer silhouette with crisp dark honeycomb seam between tiles
		// - rBar: continuous recessed context capacity bar hugging the outer bevel edge
		// - rIn:  deep hollow isometric cube room cavity aligned pixel-for-pixel to MascotSVG
		rOut := r - 1.2
		rBar := rOut * 0.960
		rIn := rOut * 0.745

		outVerts := hexVertices(cx, cy, rOut)
		inVerts := hexVertices(cx, cy, rIn)
		outerPath := hexPathFromVerts(outVerts)
		innerPath := hexPathFromVerts(inVerts)

		// 1. Sculpted 6-facet directional-lit 3D hexagonal bevel housing.
		facetCols := [6]s.Color{
			parseHexColor(theme.RimTopRight),
			parseHexColor(theme.RimRight),
			parseHexColor(theme.RimBottomRight),
			parseHexColor(theme.RimBottomLeft),
			parseHexColor(theme.RimLeft),
			parseHexColor(theme.RimTopLeft),
		}
		for i := 0; i < 6; i++ {
			next := (i + 1) % 6
			facet := quadPath(outVerts[i], outVerts[next], inVerts[next], inVerts[i])
			p.FillPath(&facet, facetCols[i])
		}

		// 2. Deep 3D isometric cube room interior + animated chibi AI-girl inside U0..U5.
		p.ClipPath(&innerPath, func() {
			frame := mascotFrameFor(*bee, timeMs, reduceMotion)
			if svg := mascotSVG(kind, action, frame); svg != nil {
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

		// 3. Crisp 3D inner cavity contour & miter corner seams.
		outlineCol := parseHexColor(theme.Outline)
		p.StrokePath(&innerPath, 1.5, outlineCol.Alpha(0.90))
		miterCol := outlineCol.Alpha(0.50)
		for i := 0; i < 6; i++ {
			p.Line(outVerts[i].x, outVerts[i].y, inVerts[i].x, inVerts[i].y, 1.1, miterCol)
		}

		// 4. CONTINUOUS outer hexagonal context capacity bar recessed cleanly into the rim.
		barW := rOut * 0.048
		if barW < 3.0 {
			barW = 3.0
		}
		if barW > 5.6 {
			barW = 5.6
		}
		groovePath := hexRoundedPath(cx, cy, rBar, 0.075)
		groovePath.Cap(ui.RoundCap).Join(ui.RoundJoin)
		grooveCol := parseHexColor(theme.GrooveDark)
		p.StrokePath(&groovePath, barW+1.8, grooveCol.Alpha(0.92))

		if hasBudget && ratio > 0 {
			barFillCol := parseHexColor(theme.BarFill)
			barHiCol := parseHexColor(theme.BarHighlight)
			if bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.85 {
				barFillCol = pal.Danger
				barHiCol = s.RGB(255, 224, 224)
			}
			fillPath := hexRoundedPath(cx, cy, rBar, 0.075)
			fillPath.Cap(ui.RoundCap).Join(ui.RoundJoin).Trim(0, ratio)
			p.StrokePath(&fillPath, barW, barFillCol)

			// Subtle continuous specular filament along the center of the capacity bar.
			hiPath := hexRoundedPath(cx, cy, rBar, 0.075)
			hiPath.Cap(ui.RoundCap).Join(ui.RoundJoin).Trim(0, ratio)
			p.StrokePath(&hiPath, barW*0.36, barHiCol.Alpha(0.76))
		}

		// 5. Crisp dark outer silhouette edge + subtle lead/selection emphasis.
		p.StrokePath(&outerPath, 1.5, outlineCol)
		if isLead {
			var crown ui.Path
			crown.MoveTo(outVerts[5].x, outVerts[5].y)
			crown.LineTo(outVerts[0].x, outVerts[0].y)
			crown.LineTo(outVerts[1].x, outVerts[1].y)
			crown.Cap(ui.RoundCap).Join(ui.RoundJoin)
			p.StrokePath(&crown, 2.0, parseHexColor(theme.BarHighlight).Alpha(0.85))
		}
		if isSelected {
			selPath := hexPathFromVerts(hexVertices(cx, cy, rOut+2.2))
			p.StrokePath(&selPath, 2.0, pal.Honey)
		}

		// 6. Slanted 30-degree 3D bevel typography matching the reference:
		//    - Bottom-left face (V4 -> V3, +30 deg): crisp white model name ("Claude", "GPT", ...)
		//    - Bottom-right face (V3 -> V2, -30 deg): compact context capacity readout ("44%", "62%", ...)
		if rOut >= 46 {
			fontSize := rOut * 0.122
			if fontSize < 7.8 {
				fontSize = 7.8
			}
			if fontSize > 11.0 {
				fontSize = 11.0
			}
			maxEdgeW := rOut * 0.72
			shadowCol := outlineCol.Alpha(0.65)
			whiteCol := s.RGB(252, 253, 255)

			// Bottom-left bevel face midpoint tucked cleanly between inner cavity and outer capacity bar.
			o43 := lerpHexPt(outVerts[4], outVerts[3], 0.5)
			i43 := lerpHexPt(inVerts[4], inVerts[3], 0.5)
			m43 := lerpHexPt(i43, o43, 0.38)
			paintSlantedBevelText(p, theme.Label, m43.x, m43.y, math.Pi/6, fontSize, maxEdgeW, s.Semibold, whiteCol, shadowCol)

			// Bottom-right bevel face midpoint for compact capacity readout.
			if hasBudget && budgetLabel != "" {
				o32 := lerpHexPt(outVerts[3], outVerts[2], 0.5)
				i32 := lerpHexPt(inVerts[3], inVerts[2], 0.5)
				m32 := lerpHexPt(i32, o32, 0.38)
				pctCol := whiteCol.Alpha(0.92)
				if bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.85 {
					pctCol = s.RGB(255, 224, 224)
				}
				paintSlantedBevelText(p, budgetLabel, m32.x, m32.y, -math.Pi/6, fontSize*0.92, maxEdgeW, s.Medium, pctCol, shadowCol)
			}
		}
	}

	// Clean minimal empty state when no agents are active (never render confusing text-only hex grids).
	if drawn == 0 && emptyMessage != "" {
		msgLayout := p.ShapeText(emptyMessage, s.Of(s.FontSize(13), s.FontWeight(s.Regular), s.SingleLine(true)), float32(bounds.Width)-48)
		mx := float32(bounds.X+bounds.Width/2) + dx - msgLayout.Width/2
		my := float32(bounds.Y+bounds.Height/2) + dy - msgLayout.Height/2
		p.Text(msgLayout, mx, my, pal.Muted)
	}
}
