// Package usage holds the presentation rules of the Studio usage drawer and of
// the Intellect switches that sit beside it in the stage header: which way the
// drawer handle arrow points, which drawer sections have something to draw, how
// a switch spells its state, and how a control's tooltip is put together. The
// rules are pure so the window and its tests read them the same way.
package usage

import (
	"strings"

	uiusage "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
)

// Chevron keys the usage drawer handle carries.
const (
	// ChevronClosed is the handle arrow while the drawer is shut: it points the
	// way the drawer grows from the bottom of the sidebar.
	ChevronClosed = "chevron-up"
	// ChevronOpen is the handle arrow once the drawer is open: it points the way
	// the drawer folds back to the handle.
	ChevronOpen = "chevron-down"
)

// State keys of a switch. Both keys are in the i18n catalogue.
const (
	// StateOn is the word a switch reads while it is on.
	StateOn = "On"
	// StateOff is the word a switch reads while it is off.
	StateOff = "Off"
)

// TooltipSeparator stands between the parts of a tooltip.
const TooltipSeparator = " · "

// HandleChevron names the arrow of the usage drawer handle.
func HandleChevron(open bool) string {
	if open {
		return ChevronOpen
	}
	return ChevronClosed
}

// DrawableSections returns the sections that have at least one row, in the
// order they were given. A section without rows would leave its title over
// empty space, so it never reaches the drawer.
func DrawableSections(sections []uiusage.SectionView) []uiusage.SectionView {
	drawable := make([]uiusage.SectionView, 0, len(sections))
	for _, section := range sections {
		if len(section.Rows) == 0 {
			continue
		}
		drawable = append(drawable, section)
	}
	return drawable
}

// StateKey returns the i18n key of the word a switch shows for its state.
func StateKey(on bool) string {
	if on {
		return StateOn
	}
	return StateOff
}

// Tooltip joins the parts of a control's tooltip: what the control is, and
// whatever else the user has to read off it, such as the state of a switch or
// the reason it stays shut. Empty parts drop out, so a control with nothing
// else to say reads as its name alone.
func Tooltip(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, TooltipSeparator)
}
