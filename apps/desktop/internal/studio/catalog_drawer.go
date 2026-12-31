package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The drawer the add and edit forms of the Bots, MCP and Skills pages open in.
// A form takes the right edge of the settings window instead of a row of the
// page, so the list it belongs to stays on screen behind the scrim while the
// person writes.
const (
	// catalogDrawerWidth is the width of the drawer. It is fixed rather than
	// sized from the page, so a form keeps the same measure while the list it
	// covers changes length.
	catalogDrawerWidth = 440
	// catalogDrawerMaxPercent is the share of the settings window the drawer
	// takes at most, so a narrow window still shows the list beside it.
	catalogDrawerMaxPercent = 92
	// catalogDrawerPadding is the room around the form inside the drawer.
	catalogDrawerPadding = 16
	// catalogDrawerGap is the space between the blocks of the drawer.
	catalogDrawerGap = 10
)

// catalogDrawerPage names the settings page whose catalog form is open, or the
// empty string while no form is open. It reads the same state the pages read,
// so a binding that calls it re-renders on the frame a form opens or closes.
func (m *Model) catalogDrawerPage() string {
	switch tab := normalizeSettingsTab(m.settingsTab.Get()); tab {
	case settingsTabBots:
		state := m.botsPanel()
		state.rev.Get()
		if state.editor.open {
			return tab
		}
	case settingsTabMCP:
		m.capabilities.rev.Get()
		if m.capabilities.mcp.open {
			return tab
		}
	case settingsTabSkills:
		m.capabilities.rev.Get()
		if m.capabilities.skill.open && m.capabilities.skillsSubTab.Get() == skillsSubTabCatalog {
			return tab
		}
	}
	return ""
}

// catalogDrawerOpen reports whether the drawer holds a form of this window.
func (m *Model) catalogDrawerOpen() bool {
	return m.catalogDrawerPage() != ""
}

// closeCatalogDrawer cancels the form the drawer holds and leaves the list
// behind it as it was. The scrim and the cancel control of a form both lead
// here.
func (m *Model) closeCatalogDrawer() {
	switch normalizeSettingsTab(m.settingsTab.Get()) {
	case settingsTabBots:
		m.closeBotEditor()
	case settingsTabMCP:
		m.closeMCPServerForm()
	case settingsTabSkills:
		m.closeSkillForm()
	}
}

// catalogDrawer draws the right-hand drawer that holds the add and edit form of
// a bot, an MCP server or a skill. The list the form belongs to stays visible
// under the scrim, which takes the clicks that would reach it, and the form
// scrolls inside the drawer until the person saves or cancels it.
func (m *Model) catalogDrawer() {
	ui.Show(m.catalogDrawerOpen, func() {
		ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		).Children(func() {
			asButton(ui.Box()).TabStop(false).FocusRing(false).Label("Dismiss the form and return to the list").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Rail.Alpha(0.4)
					}
					return pal.Text.Alpha(0.16)
				}),
			).OnClick(m.closeCatalogDrawer)
			ui.Column().Label("Catalog drawer").Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0),
				s.Width(catalogDrawerWidth), s.MaxWidth(s.Percent(catalogDrawerMaxPercent)),
				s.Padding(catalogDrawerPadding), s.Gap(catalogDrawerGap),
				s.Background(m.tok("bgElevated")),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.tok("borderDefault")),
				m.panelShadow(),
			).Children(func() {
				ui.ScrollView().Label("Catalog drawer body").Style(
					s.Grow(1), s.Basis(0), s.MinHeight(0),
				).Children(func() {
					ui.Dynamic(func() { m.catalogDrawerBody() })
				})
			})
		})
	})
}

// catalogDrawerBody draws the form of the page the drawer opened on. It runs
// again whenever that page changes, so what stopped the last save shows on the
// frame it was refused.
func (m *Model) catalogDrawerBody() {
	switch m.catalogDrawerPage() {
	case settingsTabBots:
		m.botsEditorView()
	case settingsTabMCP:
		m.mcpServerFormView()
	case settingsTabSkills:
		m.skillFormView()
	}
}
