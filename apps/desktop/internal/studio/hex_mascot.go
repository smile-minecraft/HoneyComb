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
	lens := hm.Lens()
	data := hm.LensData()
	maxTokens := maxRoomTokens(lens, data)
	pulse := float32(0.65)
	if !reduceMotion && timeMs > 0 {
		pulse = 0.5 + 0.5*float32(math.Sin(2*math.Pi*float64(timeMs)/2400.0))
	}
	for center, tile := range hm.Rooms {
		cx, cy := float32(center.X)+dx, float32(center.Y)+dy
		r := float32(hm.Layout().Radius) - 2
		cell, _ := hm.Cell(tile.Coord)
		decor := roomDecorFor(pal, lens, tile, cell, data, maxTokens)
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
			// A solid crown stays visible when the user disables motion.
			x, y := cx, cy-r*.86
			var crown ui.Path
			for i, q := range [][2]float32{{-.18, -.08}, {-.08, -.015}, {0, -.14}, {.08, -.015}, {.18, -.08}, {.14, .075}, {-.14, .075}} {
				if i == 0 {
					crown.MoveTo(x+q[0]*r, y+q[1]*r)
				} else {
					crown.LineTo(x+q[0]*r, y+q[1]*r)
				}
			}
			crown.Close()
			p.FillPath(&crown, pal.Honey)
			p.Fill(ui.Rect{X: x - r*.14, Y: y + r*.095, W: r * .28, H: r * .035}, pal.Honey, 1)
		}
		m.bevelLabel(p, pal, decor.left, cx, cy, r, -1, false)
		m.bevelLabel(p, pal, decor.right, cx, cy, r, 1, decor.tabular)
	}
	return flights.paint(p, timeMs, float32(hm.Layout().Radius), pal.Honey, pal.Review, pal.Text, pal.Canvas)
}

// maxRoomTokens is the busiest per-task token count the token cost lens scales
// its heat against. It stays zero while the desktop holds no per-task usage.
func maxRoomTokens(lens stage.Lens, data stage.LensData) int64 {
	if lens != stage.LensTokenCost {
		return 0
	}
	var maxTokens int64
	for _, tokens := range data.Tokens {
		if tokens > maxTokens {
			maxTokens = tokens
		}
	}
	return maxTokens
}

// roomDecorFor resolves the lens finish of one room. Every lens paints the same
// 3D room; the decor carries what the projection changes, so switching lens
// recolours the honeycomb instead of flattening it.
func roomDecorFor(pal *Palette, lens stage.Lens, tile protocol.HexTile, cell stage.LensCell, data stage.LensData, maxTokens int64) roomDecor {
	if tile.Bee == nil {
		return vacantRoomDecor(pal, lens, tile, cell, data, maxTokens)
	}
	bee := *tile.Bee
	kind := assets.DetectMascot(bee.Model, bee.Name, bee.Role)
	model := assets.MascotDisplayName(kind)
	tint := pal.mascotTint(kind)
	switch lens {
	case stage.LensRisk:
		return riskRoomDecor(pal, cell, data.Risk[tile.WorkID], tint, model)
	case stage.LensTokenCost:
		return tokenRoomDecor(pal, cell, data.Tokens[tile.WorkID], maxTokens, &bee, tint, model)
	case stage.LensCriticalPath:
		return criticalRoomDecor(pal, tile, cell, tint, model)
	default:
		return statusRoomDecor(pal, tile, bee, tint, model)
	}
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

// riskRoomDecor finishes a room for the risk lens: the shell warms towards the
// level, the rim carries the level colour, and the lower right bevel states the
// level in one word so the riskiest rooms read first.
func riskRoomDecor(pal *Palette, cell stage.LensCell, risk protocol.RiskLevel, tint s.Color, left string) roomDecor {
	decor := roomDecor{tint: pal.Muted, shell: pal.Surface.Mix(pal.Muted, .44), rim: pal.Muted, left: left, right: "--", tabular: true}
	if !cell.Known {
		return decor
	}
	switch risk {
	case protocol.RiskHigh:
		high := roomWarningColor(pal)
		decor.tint = high
		decor.shell = tint.Mix(high, .64)
		decor.rim = high
		decor.urgent = true
		decor.hasGauge = true
		decor.gauge = 1
		decor.signal = high
		decor.right = "HIGH"
	case protocol.RiskMedium:
		medium := pal.Honey.Mix(pal.Muted, .24)
		decor.tint = medium
		decor.shell = tint.Mix(medium, .48)
		decor.rim = medium
		decor.hasGauge = true
		decor.gauge = .60
		decor.signal = medium
		decor.right = "MED"
	default:
		low := pal.Success.Mix(pal.Muted, .34)
		decor.tint = low
		decor.shell = tint.Mix(low, .44)
		decor.rim = low
		decor.hasGauge = true
		decor.gauge = .25
		decor.signal = low
		decor.right = "LOW"
	}
	return decor
}

// tokenRoomDecor finishes a room for the token cost lens. A task with a real
// per-task count shows its heat against the busiest task; a room without one
// falls back to the context its worker is burning, so the lens still answers
// which agent spends the most. A room with neither stays a calm grey room.
func tokenRoomDecor(pal *Palette, cell stage.LensCell, tokens, maxTokens int64, bee *protocol.WorkBeeInstance, tint s.Color, left string) roomDecor {
	quiet := pal.Muted.Mix(pal.Surface, .22)
	decor := roomDecor{
		tint: quiet, shell: pal.Surface.Mix(pal.Muted, .42), rim: pal.Muted.Mix(pal.Surface, .34),
		left: left, right: "--", tabular: true,
	}
	if cell.Known {
		heat := float32(.12)
		if maxTokens > 0 {
			heat = float32(tokens) / float32(maxTokens)
		}
		heat = min(1, max(.12, heat))
		decor.shell, decor.rim, decor.urgent = tokenHeatPaint(pal, heat, .75, .40, tint)
		decor.tint = decor.rim
		decor.hasGauge = true
		decor.gauge = heat
		decor.signal = decor.rim
		decor.right = cell.Text()
		return decor
	}
	if bee != nil {
		if ratio, budget, ok := beeBudgetRatio(*bee); ok {
			decor.shell, decor.rim, decor.urgent = tokenHeatPaint(pal, ratio, .80, .55, tint)
			decor.tint = decor.rim
			decor.hasGauge = true
			decor.gauge = ratio
			decor.signal = decor.rim
			decor.right = budget
		}
	}
	return decor
}

// tokenHeatPaint maps a burn ratio to the shell, rim and alert state of a token
// cost room: coral red over the hot mark, warm gold over the warm mark, cool
// blue below.
func tokenHeatPaint(pal *Palette, heat, hotAt, warmAt float32, tint s.Color) (shell, rim s.Color, urgent bool) {
	switch {
	case heat >= hotAt:
		hot := roomWarningColor(pal)
		return tint.Mix(hot, .56), hot, true
	case heat >= warmAt:
		warm := pal.Honey.Mix(pal.Muted, .18)
		return tint.Mix(warm, .42), warm, false
	default:
		cool := pal.Review.Mix(pal.Muted, .22)
		return tint.Mix(cool, .34), cool, false
	}
}

// criticalRoomDecor finishes a room for the critical path lens: a blocked room
// shouts, a room waiting on outstanding work answers in the review blue, and
// every other room recedes so the chain stands out.
func criticalRoomDecor(pal *Palette, tile protocol.HexTile, cell stage.LensCell, tint s.Color, left string) roomDecor {
	quiet := pal.Muted.Mix(pal.Surface, .22)
	decor := roomDecor{
		tint: quiet, shell: pal.Surface.Mix(pal.Muted, .40), rim: pal.Muted.Mix(pal.Surface, .30),
		left: left, right: "--", tabular: true,
	}
	if tile.State == protocol.HexTileBlocked {
		blocked := roomWarningColor(pal)
		decor.tint = blocked
		decor.shell = tint.Mix(blocked, .58)
		decor.rim = blocked
		decor.urgent = true
		decor.hasGauge = true
		decor.gauge = 1
		decor.signal = blocked
		decor.right = "BLOCKED"
		return decor
	}
	if cell.Alert {
		decor.tint = pal.Review
		decor.shell = tint.Mix(pal.Review, .46)
		decor.rim = pal.Review
		decor.urgent = true
		decor.right = cell.Text()
	}
	return decor
}

// vacantRoomDecor finishes a room with no worker. The status lens keeps the
// calm state-coloured standby room; the data lenses carry their projection on
// the shell, the rim and the lower bevels, so an empty room still reads as a
// room and still answers the lens.
func vacantRoomDecor(pal *Palette, lens stage.Lens, tile protocol.HexTile, cell stage.LensCell, data stage.LensData, maxTokens int64) roomDecor {
	tint := roomStateTint(pal, tile)
	room := pal.Surface.Mix(tint, .46)
	switch lens {
	case stage.LensRisk:
		return riskRoomDecor(pal, cell, data.Risk[tile.WorkID], tint, tile.ShortTitle)
	case stage.LensTokenCost:
		return tokenRoomDecor(pal, cell, data.Tokens[tile.WorkID], maxTokens, nil, tint, tile.ShortTitle)
	case stage.LensCriticalPath:
		return criticalRoomDecor(pal, tile, cell, tint, tile.ShortTitle)
	default:
		return roomDecor{tint: tint, shell: room, rim: room}
	}
}
