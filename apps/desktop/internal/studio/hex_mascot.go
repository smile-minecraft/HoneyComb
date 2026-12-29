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

func roomWarningColor(pal *Palette) s.Color {
	return pal.Danger.Mix(pal.Text, .28).Mix(pal.Canvas, .12)
}

// beeBudgetColor maps budget ratio and role to a semantic palette colour.
func beeBudgetColor(pal *Palette, bee protocol.WorkBeeInstance, ratio float32, tint s.Color) s.Color {
	switch {
	case bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.80:
		return roomWarningColor(pal)
	case bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead):
		return pal.Bot
	case bee.Status == protocol.WorkBeeStatusReviewing || strings.EqualFold(bee.Role, protocol.RunRoleReviewer):
		return pal.Review
	default:
		return tint.Mix(pal.Text, .24)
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

// The rim is .26r deep. Project the baseline along the face and keep
// vertical strokes parallel to the room posts. A rotation tilts both axes.
func bevelProjection(cx, cy, r, side float32) ui.Matrix {
	const cos = .8660254
	return ui.Matrix{A: cos, B: -side * .5, D: 1, X: cx + side*cos*r*.5, Y: cy + r*.62}
}

// Draw directly on the lower cube face. Omit labels that would cross a seam.
func (m *Model) bevelLabel(p *ui.Painter, pal *Palette, label string, cx, cy, r, side float32, tabular bool) {
	if label == "" || r < 54 {
		return
	}
	extra := []s.Attr{s.FontWeight(s.Bold), s.SingleLine(true)}
	if tabular {
		extra = append(extra, s.FontFeatures("tnum"))
	}
	layout := p.ShapeText(label, m.uiConstText(min(14, max(10, r*.145)), extra...), 0)
	if layout.Width > r*.78 || layout.Height > r*.22 {
		return
	}
	x, y := -layout.Width/2, -layout.Height/2
	p.Transform(bevelProjection(cx, cy, r, side), func() {
		p.Text(layout, x, y, pal.Text)
	})
}

// roomUrgent reports whether an occupied room needs immediate operator
// attention (blocked, over budget, or awaiting review).
func roomUrgent(tile protocol.HexTile, bee protocol.WorkBeeInstance, ratio float32) (blocked, review bool) {
	if tile.State == protocol.HexTileBlocked || bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.80 {
		return true, false
	}
	if tile.State == protocol.HexTileReview || bee.Status == protocol.WorkBeeStatusReviewing {
		return false, true
	}
	return false, false
}

// Frames are cached by illustration, pose and frame. The shell, activity
// and telemetry are painted separately so a theme change needs no SVG parses.
func (m *Model) paintHexMascotOverlay(p *ui.Painter, pal *Palette, controller *stage.Controller, dx, dy float32, timeMs int64, reduceMotion bool) bool {
	var flights hiveFlights
	hm := controller.HexMap()
	pulse := float32(0.65)
	if !reduceMotion && timeMs > 0 {
		pulse = 0.5 + 0.5*float32(math.Sin(2*math.Pi*float64(timeMs)/2400.0))
	}
	for center, tile := range hm.Rooms {
		cx, cy := float32(center.X)+dx, float32(center.Y)+dy
		r := float32(hm.Layout().Radius) - 2
		decor := roomDecorFor(pal, tile)
		if tile.Bee == nil {
			m.paintStandbyRoom(p, pal, tile, cx, cy, r, decor, pulse)
			continue
		}
		bee := *tile.Bee
		if !reduceMotion {
			flights.add(cx, cy, bee.IsLead, bee.Role, bee.Status)
		}
		kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
		action := assets.DetectMascotAction(bee.Action, string(bee.Status), bee.Role, bee.CurrentStep)
		if bee.Status == protocol.WorkBeeStatusBlocked || bee.Status == protocol.WorkBeeStatusPaused {
			action = assets.ActionBlocked
		}
		svg := mascotSVG(kind, action, mascotFrameFor(bee, timeMs, reduceMotion))
		if svg == nil {
			continue
		}
		inner := paintRoomShell(p, pal, cx, cy, r, decor.shell, decor.rim, decor.urgent, pulse)
		size := 2 * inner / assets.MascotHexRadiusRatio
		cavity := roundedRoom(hexVertices(cx, cy, inner))
		p.ClipPath(&cavity, func() {
			p.Image(svg, ui.Rect{X: cx - size/2, Y: cy - size/2, W: size, H: size}, ui.Contain)
		})
		if decor.hasGauge {
			paintRoomGauge(p, pal, cx, cy, r, decor.gauge, decor.shell, decor.signal)
		}
		if bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead) {
			mirrored := kind == assets.MascotOpenAI || kind == assets.MascotDeepSeek
			paintLeadCrown(p, pal, cx, cy, r, mirrored)
		}
		m.bevelLabel(p, pal, decor.left, cx, cy, r, -1, false)
		m.bevelLabel(p, pal, decor.right, cx, cy, r, 1, decor.tabular)
	}
	return flights.paint(p, timeMs, float32(hm.Layout().Radius), pal.Honey, pal.Review, pal.Text, pal.Canvas)
}

// paintLeadCrown draws a plump, rounded Jelly crown sitting directly atop the
// lead character's head and matching her gentle head tilt. It stays static and
// legible even when reduced motion is enabled.
func paintLeadCrown(p *ui.Painter, pal *Palette, cx, cy, r float32, mirrored bool) {
	dir := float32(1)
	if mirrored {
		dir = -1
	}
	// Seat the crown directly on the character's head (SVG head origin (79,82),
	// hair crown at local (0,-48), rotated 10 deg; mirrored for OpenAI/DeepSeek).
	x := cx - dir*r*0.095
	y := cy - r*0.50
	angle := float64(dir) * 10.0 * math.Pi / 180.0
	cosA, sinA := float32(math.Cos(angle)), float32(math.Sin(angle))
	w := r * 0.25
	h := r * 0.165

	p.Transform(ui.Matrix{A: cosA, B: sinA, C: -sinA, D: cosA, X: x, Y: y}, func() {
		// Soft cushion body built from rounded curves so every peak and valley
		// reads plump and smooth rather than spiky.
		body := func(ox, oy, scale float32) ui.Path {
			sw, sh := w*scale, h*scale
			var path ui.Path
			path.MoveTo(ox-sw*0.76, oy+sh*0.42)
			// Left outer lobe curving up to the left tip.
			path.QuadTo(ox-sw*0.96, oy-sh*0.18, ox-sw*0.66, oy-sh*0.42)
			path.QuadTo(ox-sw*0.46, oy-sh*0.52, ox-sw*0.34, oy-sh*0.14)
			// Soft valley rising into the tall rounded center dome.
			path.QuadTo(ox-sw*0.24, oy+sh*0.04, ox-sw*0.14, oy-sh*0.42)
			path.QuadTo(ox, oy-sh*0.92, ox+sw*0.14, oy-sh*0.42)
			// Right valley rising into the right outer lobe.
			path.QuadTo(ox+sw*0.24, oy+sh*0.04, ox+sw*0.34, oy-sh*0.14)
			path.QuadTo(ox+sw*0.46, oy-sh*0.52, ox+sw*0.66, oy-sh*0.42)
			path.QuadTo(ox+sw*0.96, oy-sh*0.18, ox+sw*0.76, oy+sh*0.42)
			// Gently arched base band hugging the curve of the head.
			path.QuadTo(ox, oy+sh*0.64, ox-sw*0.76, oy+sh*0.42)
			path.Close()
			return path
		}

		// Warm outline shadow so the golden crown stays crisp on bright hair.
		shadowColor := pal.Honey.Mix(pal.Rail, 0.42)
		shadowPath := body(0, h*0.10, 1.07)
		p.FillPath(&shadowPath, shadowColor)

		// Main golden Jelly crown fill.
		crownPath := body(0, 0, 1.0)
		p.FillPath(&crownPath, pal.Honey)

		// Soft specular puff near the center dome for tactile Jelly depth.
		highlight := pal.Honey.Mix(pal.Text, 0.35)
		if !pal.Dark {
			highlight = pal.Honey.Mix(pal.Canvas, 0.42)
		}
		var sheen ui.Path
		sheen.Circle(-w*0.06, -h*0.34, h*0.14)
		p.FillPath(&sheen, highlight.Alpha(0.70))

		// Plump golden pearls resting smoothly on the three crown peaks.
		for _, pearl := range [][3]float32{
			{-0.64, -0.48, 0.16},
			{0, -0.78, 0.20},
			{0.64, -0.48, 0.16},
		} {
			var ring, dot ui.Path
			ring.Circle(w*pearl[0], h*pearl[1], h*pearl[2]*1.25)
			p.FillPath(&ring, shadowColor.Alpha(0.55))
			dot.Circle(w*pearl[0], h*pearl[1], h*pearl[2])
			p.FillPath(&dot, pal.Honey.Mix(highlight, 0.25))
		}

		// Rounded cushion band across the base with a tiny center gem.
		bandRect := ui.Rect{X: -w * 0.78, Y: h * 0.24, W: w * 1.56, H: h * 0.34}
		p.Fill(bandRect, shadowColor.Alpha(0.32), h*0.17)
		p.Fill(ui.Rect{X: -w * 0.76, Y: h * 0.20, W: w * 1.52, H: h * 0.30}, pal.Honey, h*0.15)
		var gem ui.Path
		gem.Circle(0, h*0.35, h*0.10)
		p.FillPath(&gem, highlight)
	})
}

// roomDecorFor resolves the finish of one room: the calm standby room for a
// task with no worker, or the state-coloured room of a running bee.
func roomDecorFor(pal *Palette, tile protocol.HexTile) roomDecor {
	if tile.Bee == nil {
		return vacantRoomDecor(pal, tile)
	}
	bee := *tile.Bee
	kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
	model := assets.MascotDisplayName(kind)
	tint := pal.mascotTint(kind)
	return statusRoomDecor(pal, tile, bee, tint, model)
}

// statusRoomDecor keeps the resting projection: the room wears the colours of
// its tile state, a lead wears honey, and a blocked or awaiting-review room
// breathes an alert halo.
func statusRoomDecor(pal *Palette, tile protocol.HexTile, bee protocol.WorkBeeInstance, tint s.Color, model string) roomDecor {
	ratio, budget, available := beeBudgetRatio(bee)
	lead := bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead)
	blocked, review := roomUrgent(tile, bee, ratio)
	// The rim wears the semantic colour of the tile state, so a room and the
	// board column of the same task never disagree; an open room reads neutral.
	status := roomStateTint(pal, tile)
	if lead && !blocked {
		status = pal.Honey
	}
	shell := tint
	if blocked {
		status = roomWarningColor(pal)
	} else if review {
		status = pal.Review
	} else {
		// Mute healthy running frames by ~28% so blocked or awaiting-review
		// rooms visually jump out on first scan.
		shell = tint.Mix(pal.Surface, 0.28)
		status = status.Mix(pal.Surface, 0.34)
	}
	return roomDecor{
		tint:     tint,
		shell:    shell,
		rim:      status,
		urgent:   blocked || review,
		gauge:    ratio,
		signal:   beeBudgetColor(pal, bee, ratio, tint),
		hasGauge: available,
		left:     model,
		right:    budget,
		tabular:  true,
	}
}

// vacantRoomDecor finishes a room with no worker: the calm state-coloured
// standby room.
func vacantRoomDecor(pal *Palette, tile protocol.HexTile) roomDecor {
	tint := roomStateTint(pal, tile)
	room := pal.Surface.Mix(tint, .46)
	return roomDecor{tint: tint, shell: room, rim: room}
}
