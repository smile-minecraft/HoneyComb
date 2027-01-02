package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// InsetRing draws the focus ring inside an element that touches its clipping
// container edges.
func InsetRing(el ui.Element) { el.FocusRingOffset(-2) }

// HoverFill paints the palette hover/press wash over an interactive element.
// Square elements (radius == 0) automatically inset their focus ring.
func HoverFill(el ui.Element, t Theme, radius float32) ui.Element {
	if radius == 0 {
		InsetRing(el)
	}
	return el.Draw(func(p *ui.Painter, r ui.Rect) {
		if p.Pressed() {
			p.Fill(r, t.peek().Active, radius)
		} else if p.Hovered() {
			p.Fill(r, t.peek().Hover, radius)
		}
	})
}

// SoftBorder returns a quiet translucent edge color that defines card depth
// without hard wireframes.
func SoftBorder(t Theme) func() s.Color {
	return func() s.Color {
		pal := t.colors()
		if pal.Dark {
			return pal.Text.Alpha(0.065)
		}
		return pal.Text.Alpha(0.045)
	}
}

// CardShadow applies layered depth to raised cards and composers.
func CardShadow(t Theme) s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := t.colors()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 2, Blur: 8, Color: pal.Rail.Alpha(0.28)},
				s.BoxShadow{Y: 12, Blur: 32, Color: pal.Rail.Alpha(0.44)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 2, Blur: 6, Color: pal.Text.Alpha(0.035)},
			s.BoxShadow{Y: 10, Blur: 28, Color: pal.Text.Alpha(0.065)},
		)
	})
}

// PanelShadow applies deeper elevation for floating overlays, popovers, and
// dialogs.
func PanelShadow(t Theme) s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := t.colors()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 4, Blur: 14, Color: pal.Rail.Alpha(0.45)},
				s.BoxShadow{Y: 16, Blur: 44, Color: pal.Rail.Alpha(0.68)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 3, Blur: 10, Color: pal.Text.Alpha(0.08)},
			s.BoxShadow{Y: 14, Blur: 36, Color: pal.Text.Alpha(0.14)},
		)
	})
}

// ChipShadow lifts an active pill button or segmented control choice.
func ChipShadow(t Theme) s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := t.colors()
		if pal.Dark {
			return s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: pal.Rail.Alpha(0.45)})
		}
		return s.Shadow(s.BoxShadow{Y: 1, Blur: 5, Color: pal.Text.Alpha(0.10)})
	})
}

// PillTrack paints the recessed capsule track behind a segmented control.
func PillTrack(t Theme) s.Attr {
	return s.Background(func() s.Color {
		pal := t.colors()
		if pal.Dark {
			return pal.Text.Alpha(0.055)
		}
		return pal.Text.Alpha(0.05)
	})
}
