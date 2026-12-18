package app

import "errors"

// Tab identifies one destination in the bottom tab bar, in bar order.
type Tab string

// Bottom tab bar destinations.
const (
	TabBots      Tab = "bots"
	TabHive      Tab = "hive"
	TabApprovals Tab = "approvals"
	TabUsage     Tab = "usage"
)

// ErrUnknownTab reports a tab that is not part of the bottom tab bar.
var ErrUnknownTab = errors.New("app: unknown tab")

// tabOrder is the bottom tab bar order.
var tabOrder = []Tab{TabBots, TabHive, TabApprovals, TabUsage}

// TabValues returns the bottom tab bar order.
func TabValues() []Tab {
	tabs := make([]Tab, len(tabOrder))
	copy(tabs, tabOrder)
	return tabs
}

// IsValid reports whether t is a defined tab.
func (t Tab) IsValid() bool {
	for _, tab := range tabOrder {
		if tab == t {
			return true
		}
	}
	return false
}

// Title returns the label rendered on the tab bar button.
func (t Tab) Title() string {
	switch t {
	case TabBots:
		return "Bots"
	case TabHive:
		return "Hive"
	case TabApprovals:
		return "Approvals"
	case TabUsage:
		return "Usage"
	}
	return ""
}

// TabItem is the rendered state of one bottom tab button.
type TabItem struct {
	// Tab is the destination the button selects.
	Tab Tab
	// Title is the button label.
	Title string
	// Selected reports whether the destination is currently shown.
	Selected bool
	// Badge is the red badge counter. Zero hides the badge.
	Badge int64
}
