package studio

import (
	s "github.com/egoist/mygo/style"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
)

// Jelly visual tokens shared across Studio views. Rectangular containers use
// crisp, restrained concentric radii (panel -> card -> control), while full
// pills are reserved for compact chips, segmented switchers and compact pills.
const (
	cornerCard = uikit.CornerCard
	cornerPill = uikit.CornerPill
)

var jellySpring = uikit.Spring

// jellyButtonMotion adds a subtle tactile inflate on hover and squishy press
// compression (wide, slightly flattened) that springs back on release.
func jellyButtonMotion() s.Attr { return uikit.ButtonMotion() }

// jellyDiscMotion gives circular icon buttons and rail tiles a livelier bounce.
func jellyDiscMotion() s.Attr { return uikit.DiscMotion() }

// jellyRowMotion keeps list rows soft and responsive without horizontal overflow.
func jellyRowMotion() s.Attr { return uikit.RowMotion() }

// jellyPanelEnter gives floating panels and dialogs a gentle spring pop-in.
func jellyPanelEnter() s.Attr { return uikit.PanelEnter() }

// jellySoftBorder returns a whisper-quiet translucent edge (rgba ~0.045 light,
// ~0.065 dark) that defines depth without drawing hard rectangular wireframes.
func (m *Model) jellySoftBorder() func() s.Color { return uikit.SoftBorder(m.uiTheme()) }

// jellyCardShadow adds soft layered depth to raised cards and composers without
// relying on heavy hairline borders.
func (m *Model) jellyCardShadow() s.Attr { return uikit.CardShadow(m.uiTheme()) }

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
func (m *Model) jellyPillTrack() s.Attr { return uikit.PillTrack(m.uiTheme()) }

// jellyChipShadow lifts the active choice inside a segmented pill track.
func (m *Model) jellyChipShadow() s.Attr { return uikit.ChipShadow(m.uiTheme()) }
