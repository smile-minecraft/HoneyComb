package studio

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Jelly visual tokens shared across Studio views. Rectangular containers use
// crisp, restrained concentric radii (panel -> card -> control), while full
// pills are reserved for compact chips, segmented switchers and compact pills.
const (
	cornerCard = 10
	cornerPill = 999
)

// jellyRoundedFontFamily gives the default Studio interface a warm, legible
// rounded typeface on macOS/iOS (SF Pro Rounded + Hiragino Maru Gothic ProN)
// with graceful cross-platform rounded fallbacks.
const jellyRoundedFontFamily = "jf open 粉圓, jf open huninn, SF Pro Rounded, Hiragino Maru Gothic ProN, Plus Jakarta Sans, Nunito, Quicksand, M PLUS Rounded 1c, PingFang TC, system-ui"

// jellySpring is the native mygo spring transition used by buttons, discs and pills.
// Duration is intentionally zero so mygo runs its velocity-preserving spring solver.
var jellySpring = &ui.Transition{
	Animation: ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 260 * time.Millisecond,
			Bounce:   0.22,
		},
	},
	Colors:  true,
	Opacity: true,
	Radius:  true,
	Shadow:  true,
	Pose:    true,
}

// jellySurfaceTransition smoothly springs floating overlays entering and leaving.
var jellySurfaceTransition = &ui.Transition{
	Animation: ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 280 * time.Millisecond,
			Bounce:   0.14,
		},
	},
	ExitDuration: 140 * time.Millisecond,
	Opacity:      true,
	Pose:         true,
}

// jellyButtonMotion adds a subtle tactile inflate on hover and squishy press
// compression (wide, slightly flattened) that springs back on release.
func jellyButtonMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.03)),
		s.Pressed(s.ScaleX(1.035), s.ScaleY(0.93)),
		ui.Animate(jellySpring),
	)
}

// jellyDiscMotion gives circular icon buttons and rail tiles a livelier bounce.
func jellyDiscMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.08)),
		s.Pressed(s.ScaleX(1.06), s.ScaleY(0.90)),
		ui.Animate(jellySpring),
	)
}

// jellyRowMotion keeps list rows soft and responsive without horizontal overflow.
func jellyRowMotion() s.Attr {
	return s.Of(
		s.Pressed(s.Scale(0.985)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Spring: ui.SpringOptions{
					Duration: 200 * time.Millisecond,
					Bounce:   0.10,
				},
			},
			Colors: true,
			Radius: true,
			Pose:   true,
		}),
	)
}

// jellyPanelEnter gives floating panels and dialogs a gentle spring pop-in.
func jellyPanelEnter() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(0.95), s.Y(8)),
		s.Exit(s.Opacity(0), s.Scale(0.97), s.Y(4)),
		ui.Animate(jellySurfaceTransition),
	)
}

// jellySoftBorder returns a whisper-quiet translucent edge (rgba ~0.045 light,
// ~0.065 dark) that defines depth without drawing hard rectangular wireframes.
func (m *Model) jellySoftBorder() func() s.Color {
	return func() s.Color {
		pal := m.pal.Get()
		if pal.Dark {
			return pal.Text.Alpha(0.065)
		}
		return pal.Text.Alpha(0.045)
	}
}

// jellyCardShadow adds soft layered depth to raised cards and composers without
// relying on heavy hairline borders.
func (m *Model) jellyCardShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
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

// statusCardShadow gives the bottom-left branch and context status card crisp
// separation against the sidebar surface in both light and dark themes.
func (m *Model) statusCardShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 2, Blur: 8, Color: pal.Rail.Alpha(0.45)},
				s.BoxShadow{Y: 8, Blur: 22, Color: pal.Rail.Alpha(0.55)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 1, Blur: 4, Color: pal.Text.Alpha(0.08)},
			s.BoxShadow{Y: 6, Blur: 16, Color: pal.Text.Alpha(0.10)},
		)
	})
}

// jellyPillTrack paints the soft recessed capsule track behind segmented controls.
func (m *Model) jellyPillTrack() s.Attr {
	return s.Background(func() s.Color {
		pal := m.pal.Get()
		if pal.Dark {
			return pal.Text.Alpha(0.055)
		}
		return pal.Text.Alpha(0.05)
	})
}

// jellyChipShadow lifts the active choice inside a segmented pill track.
func (m *Model) jellyChipShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		if pal.Dark {
			return s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: pal.Rail.Alpha(0.45)})
		}
		return s.Shadow(s.BoxShadow{Y: 1, Blur: 5, Color: pal.Text.Alpha(0.10)})
	})
}
