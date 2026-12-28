package mobileui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// Concentric Jelly radius tokens shared across phone and tablet companion views.
// Rectangular surfaces stay crisp and restrained; full-pill rounding is reserved
// for compact chips, segmented tracks, and compact action pills.
const (
	mobileCornerPanel   = 11
	mobileCornerCard    = 9
	mobileCornerControl = 7
	mobileCornerPill    = 999
)

// mobileRoundedFontFamily gives the companion interface a warm, friendly
// rounded typeface matching desktop Studio across Apple and cross-platform hosts.
const mobileRoundedFontFamily = "SF Pro Rounded, Hiragino Maru Gothic ProN, Plus Jakarta Sans, Nunito, Quicksand, M PLUS Rounded 1c, PingFang TC, system-ui"

// mobileJellyTap adds a soft squishy press compression.
func mobileJellyTap() s.Attr {
	return s.Pressed(s.ScaleX(1.03), s.ScaleY(0.94))
}

// mobileJellyDiscMotion gives rail tiles and icon buttons a livelier tactile bounce.
func mobileJellyDiscMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.06)),
		s.Pressed(s.ScaleX(1.05), s.ScaleY(0.91)),
	)
}

// mobileJellyRowMotion keeps list rows responsive on tap without shifting bounds.
func mobileJellyRowMotion() s.Attr {
	return s.Pressed(s.Scale(0.985))
}

// mobileSoftBorder returns a whisper-quiet translucent edge that separates
// raised cards without drawing hard rectangular wireframes.
func (m *Model) mobileSoftBorder() func() s.Color {
	return func() s.Color {
		pal := m.pal.Get()
		if pal.Dark {
			return pal.Color(app.TokenTextPrimary).Alpha(0.065)
		}
		return pal.Color(app.TokenTextPrimary).Alpha(0.045)
	}
}

// mobileCardShadow adds subtle layered elevation to floating companion cards.
func (m *Model) mobileCardShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 2, Blur: 8, Color: pal.Color(app.TokenBgRail).Alpha(0.28)},
				s.BoxShadow{Y: 10, Blur: 28, Color: pal.Color(app.TokenBgRail).Alpha(0.42)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 2, Blur: 6, Color: pal.Color(app.TokenTextPrimary).Alpha(0.035)},
			s.BoxShadow{Y: 10, Blur: 26, Color: pal.Color(app.TokenTextPrimary).Alpha(0.065)},
		)
	})
}

// mobilePillTrack returns the soft recessed capsule background for segmented controls.
func (m *Model) mobilePillTrack() func() s.Color {
	return func() s.Color {
		return m.pal.Get().Color(app.TokenTextPrimary).Alpha(0.055)
	}
}

// jellyIconView renders one full-color embedded Jelly SVG at size x size.
func (m *Model) jellyIconView(name string, size float32) {
	if svg := loadIconSVG(name); svg != nil {
		ui.Image(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
	}
}
