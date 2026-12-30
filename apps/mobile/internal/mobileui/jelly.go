package mobileui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// Concentric Jelly radius tokens shared across phone and tablet companion views.
// Every nested surface steps inward by its padding: panel 14 -> card 10 ->
// control 8. Full-pill rounding is reserved for tiny counters and short chips,
// never for long list rows or wide buttons.
const (
	mobileCornerPanel   = 14
	mobileCornerCard    = 10
	mobileCornerControl = 8
	mobileCornerPill    = 999
)

// mobileRoundedFontFamily gives the companion interface a warm, friendly
// rounded typeface matching desktop Studio across Apple and cross-platform hosts.
const mobileRoundedFontFamily = "jf open 粉圓, jf open huninn, SF Pro Rounded, Hiragino Maru Gothic ProN, Plus Jakarta Sans, Nunito, Quicksand, M PLUS Rounded 1c, PingFang TC, system-ui"

// mobileJellyTap adds a soft squishy press compression.
func mobileJellyTap() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.02)),
		s.Pressed(s.ScaleX(1.03), s.ScaleY(0.94)),
	)
}

// mobileJellyDiscMotion gives rail tiles a livelier tactile bounce.
func mobileJellyDiscMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.06)),
		s.Pressed(s.ScaleX(1.05), s.ScaleY(0.91)),
	)
}

// mobileJellyPress gives icon-only buttons a soft press compression without a
// hover scale, so their 44 DIP touch target keeps its exact bounds and edge
// alignment in every state.
func mobileJellyPress() s.Attr {
	return s.Pressed(s.Scale(0.94))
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

// mobileJellySurface is the shared surface treatment for raised jelly cards:
// a soft tinted ground, a barely visible edge and a wide diffuse shadow.
func (m *Model) mobileJellySurface() s.Attr {
	return s.Of(
		s.Radius(mobileCornerCard),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		m.mobileCardShadow(),
	)
}

// mobilePillTrack returns the soft recessed capsule background for segmented controls.
func (m *Model) mobilePillTrack() func() s.Color {
	return func() s.Color {
		return m.pal.Get().Color(app.TokenTextPrimary).Alpha(0.055)
	}
}

// jellyIconView renders one full-color embedded Jelly SVG at size x size.
func (m *Model) jellyIconView(name string, size float32) {
	switch name {
	case "files", "folder", "terminal", "send":
		ui.DynamicOn(m.pal.Get, func(p *Palette) {
			if svg := p.workspaceIcon(name); svg != nil {
				ui.Image(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
			}
		})
		return
	}
	if svg := loadIconSVG(name); svg != nil {
		ui.Image(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
	}
}

// tabJellyIcon maps a destination onto its full-colour Jelly icon.
func tabJellyIcon(tab app.Tab) string {
	switch tab {
	case app.TabBots:
		return "bot"
	case app.TabHive:
		return "hex-map"
	case app.TabAgent:
		return "session"
	case app.TabUsage:
		return "usage"
	default:
		return "sparkles"
	}
}

// emptyJellyState is the illustrated placeholder of an empty screen: one
// soft jelly card with a full-colour icon, a short title, a single line of
// guidance and an optional compact action beside it. Whitespace replaces the
// old bare centred text and structural hairlines.
func (m *Model) emptyJellyState(icon, title, detail, actionLabel string, action func()) {
	m.emptyJellyStateWithDetail(icon, title, detail, "", actionLabel, action)
}

// emptyJellyStateWithDetail adds a second muted line, such as an offline
// explanation, without merging it into the guidance sentence.
func (m *Model) emptyJellyStateWithDetail(icon, title, detail, extra, actionLabel string, action func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(16, 16, 8, 16)).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(24, 20), s.Gap(10), s.Align(s.Center),
			m.mobileJellySurface(),
		).Children(func() {
			ui.Box().Style(
				s.Width(52), s.Height(52), s.Radius(26), s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color {
					return m.pal.Get().Color(app.TokenAccentHoney).Alpha(0.12)
				}),
			).Children(func() {
				m.jellyIconView(icon, 28)
			})
			ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextAlign(s.Center))
			ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.45), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
			if extra != "" {
				ui.Text(extra).Style(s.FontSize(12), s.LineHeight(1.4), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
			}
			if actionLabel != "" && action != nil {
				ui.Row().Role(ui.RoleButton).Label(actionLabel).Style(
					s.MinHeight(38), s.Margin(6, 0, 0, 0), s.Padding(0, 16), s.Gap(8),
					s.Radius(mobileCornerControl), s.Align(s.Center), s.Justify(s.Center),
					s.Cursor(s.CursorPointer), mobileJellyTap(),
					s.Background(func() s.Color {
						return m.pal.Get().Color(app.TokenAccentHoney).Alpha(0.18)
					}),
					s.TextColor(m.tok(app.TokenTextPrimary)),
				).OnClick(action).Children(func() {
					ui.Text(actionLabel).Style(s.FontSize(13), s.FontWeight(s.Medium))
				})
			}
		})
	})
}
