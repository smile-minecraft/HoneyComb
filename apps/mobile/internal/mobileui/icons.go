package mobileui

import (
	"embed"
	"strings"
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

// workspaceIcon recolors the shared Jelly glyph geometry against the current
// theme. The cache lives with the palette so changing accents discards it.
func (p *Palette) workspaceIcon(name string) *ui.SVG {
	if cached, ok := p.workspaceIcons.Load(name); ok {
		return cached.(*ui.SVG)
	}
	data, err := iconAssets.ReadFile("assets/icons/" + name + ".svg")
	if err != nil {
		return nil
	}
	switch name {
	case "plus", "arrow-left", "chevron-up", "chevron-down", "chevron-right":
		if p.Dark {
			return loadIconSVG(name)
		}
		data = []byte(strings.ReplaceAll(string(data), `stroke="white"`, `stroke="`+accentHex(p.Color(app.TokenTextPrimary))+`"`))
	}
	accent := app.TokenAccentBot
	if name == "folder" || name == "send" {
		accent = app.TokenAccentHoney
	}
	replacer := strings.NewReplacer(
		"workspace-accent", accentHex(p.Color(accent)),
		"workspace-highlight", accentHex(p.Color(app.TokenBgCanvas)),
		"#339CFF", accentHex(p.Color(accent)),
	)
	svg, err := ui.ParseSVG([]byte(replacer.Replace(string(data))))
	if err == nil {
		p.workspaceIcons.Store(name, svg)
	}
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

// composeGlyph draws a rounded square-and-pen icon in color so it stays sharp
// and high-contrast against coloured button fills such as the honey New pill.
func composeGlyph(p *ui.Painter, r ui.Rect, color s.Color) {
	box := new(ui.Path)
	x, y := grid(r, 12, 4.5)
	box.MoveTo(x, y)
	x, y = grid(r, 7, 4.5)
	box.LineTo(x, y)
	cx, cy := grid(r, 4.5, 4.5)
	x, y = grid(r, 4.5, 7)
	box.QuadTo(cx, cy, x, y)
	x, y = grid(r, 4.5, 17)
	box.LineTo(x, y)
	cx, cy = grid(r, 4.5, 19.5)
	x, y = grid(r, 7, 19.5)
	box.QuadTo(cx, cy, x, y)
	x, y = grid(r, 17, 19.5)
	box.LineTo(x, y)
	cx, cy = grid(r, 19.5, 19.5)
	x, y = grid(r, 19.5, 17)
	box.QuadTo(cx, cy, x, y)
	x, y = grid(r, 19.5, 12)
	box.LineTo(x, y)
	p.StrokePath(box, 1.9, color)

	pen := new(ui.Path)
	x, y = grid(r, 11, 13)
	pen.MoveTo(x, y)
	x, y = grid(r, 19.5, 4.5)
	pen.LineTo(x, y)
	p.StrokePath(pen, 2.0, color)
}

// inkIcon paints a monochrome vector glyph using a live colour function.
func (m *Model) inkIcon(size float32, color func() s.Color, draw func(*ui.Painter, ui.Rect, s.Color)) {
	box := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, r, color())
	})
	ui.Effect(func() {
		m.pal.Get()
		box.Repaint()
	})
}
