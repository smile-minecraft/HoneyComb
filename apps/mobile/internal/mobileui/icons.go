package mobileui

import (
	"embed"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// iconStroke is the line width of vector helper glyphs on a 24 px grid.
const iconStroke = 1.5

// grid maps a point of the 24 unit icon grid into r.
func grid(r ui.Rect, x, y float32) (float32, float32) {
	return r.X + x*r.W/24, r.Y + y*r.H/24
}

// polyline strokes the points of the icon grid as one line, with the round
// caps and joins a path has by default.
func polyline(p *ui.Painter, r ui.Rect, color s.Color, closed bool, points ...[2]float32) {
	if len(points) < 2 {
		return
	}
	path := new(ui.Path)
	x, y := grid(r, points[0][0], points[0][1])
	path.MoveTo(x, y)
	for _, pt := range points[1:] {
		x, y = grid(r, pt[0], pt[1])
		path.LineTo(x, y)
	}
	if closed {
		path.Close()
	}
	p.StrokePath(path, iconStroke, color)
}

//go:embed assets/icons/*.svg
var iconAssets embed.FS

var parsedIcons sync.Map

// loadIconSVG parses and caches one embedded full-color Jelly vector icon.
// These SVGs match the shared HoneyComb Jelly icon set so phone, tablet and
// desktop Studio render identical iconography.
func loadIconSVG(name string) *ui.SVG {
	if cached, ok := parsedIcons.Load(name); ok {
		svg, _ := cached.(*ui.SVG)
		return svg
	}
	var svg *ui.SVG
	if data, err := iconAssets.ReadFile("assets/icons/" + name + ".svg"); err == nil {
		if parsed, err := ui.ParseSVG(data); err == nil {
			svg = parsed
		}
	}
	parsedIcons.Store(name, svg)
	return svg
}

func drawEmbeddedIcon(name string, p *ui.Painter, r ui.Rect, _ s.Color) {
	if svg := loadIconSVG(name); svg != nil {
		p.Image(svg, r, ui.Contain)
	}
}

// tabIcon returns the line icon of a bottom tab or sidebar channel.
func tabIcon(tab app.Tab) func(p *ui.Painter, r ui.Rect, color s.Color) {
	switch tab {
	case app.TabBots:
		return botIcon
	case app.TabHive:
		return hiveIcon
	case app.TabAgent:
		return agentIcon
	case app.TabUsage:
		return usageIcon
	}
	return nil
}

// botIcon draws the Bot DM / assistant robot glyph.
func botIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("bot", p, r, color)
}

// hiveIcon draws the dual-cell hexagonal hive map glyph.
func hiveIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("hex-map", p, r, color)
}

// agentIcon draws the session conversation bubble glyph.
func agentIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("session", p, r, color)
}

// searchIcon draws the search magnifier glyph.
func searchIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("search", p, r, color)
}

// settingsIcon draws the 6-tooth settings gear glyph.
func settingsIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("settings", p, r, color)
}

// panelRightIcon draws the collapsible deck panel toggle glyph.
func panelRightIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("panel-right", p, r, color)
}

// usageIcon draws the rising telemetry bar usage glyph.
func usageIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("usage", p, r, color)
}

// reloadIcon draws the reset countdown arrow glyph used inside quota bars.
func reloadIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("reload", p, r, color)
}

// arrowLeftIcon draws the back navigation arrow glyph.
func arrowLeftIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("arrow-left", p, r, color)
}

// checkIcon draws the confirmation checkmark glyph.
func checkIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	drawEmbeddedIcon("check", p, r, color)
}
