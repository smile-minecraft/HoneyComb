package uikit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Concentric corner radii shared across Studio panels, cards, controls, and pills.
const (
	CornerControl = 8
	CornerCard    = 10
	CornerPanel   = 12
	CornerPill    = 999
)

// Spring is the standard tactile MyGo spring transition for buttons, discs,
// and interactive chips.
var Spring = &ui.Transition{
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

// ButtonMotion adds subtle hover inflation and press compression with a spring
// release for buttons and pill tabs.
func ButtonMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.03)),
		s.Pressed(s.ScaleX(1.035), s.ScaleY(0.93)),
		ui.Animate(Spring),
	)
}

// DiscMotion gives circular icon buttons and rail tiles a livelier bounce.
func DiscMotion() s.Attr {
	return s.Of(
		s.Hover(s.Scale(1.08)),
		s.Pressed(s.ScaleX(1.06), s.ScaleY(0.90)),
		ui.Animate(Spring),
	)
}

// RowMotion keeps list rows responsive on press without horizontal overflow.
func RowMotion() s.Attr {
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

// PanelEnter gives floating panels and dialogs a gentle spring pop-in.
func PanelEnter() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(0.95), s.Y(8)),
		s.Exit(s.Opacity(0), s.Scale(0.97), s.Y(4)),
		ui.Animate(jellySurfaceTransition),
	)
}
