package studio

import (
	"github.com/egoist/mygo/ui"

	studiosettings "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/settings"
)

type settingsNavigation struct {
	section, query, agentQuery, filter *ui.Signal[string]
	searching, linking                 *ui.Signal[bool]
}

func newSettingsNavigation() settingsNavigation {
	return settingsNavigation{section: ui.NewSignal(""), query: ui.NewSignal(""), agentQuery: ui.NewSignal(""), filter: ui.NewSignal("All"), searching: ui.NewSignal(false), linking: ui.NewSignal(false)}
}

// The first section is the landing view. Search and the section tabs share
// these destinations so they cannot disagree about where to open a control.
var settingSections = studiosettings.Sections

func (m *Model) selectSettings(page, section string) {
	m.settingsNav.section.Set(section)
	m.settingsTab.Set(page)
	if page == settingsTabBots {
		m.refreshBots()
	}
	if page != settingsTabAppearance && page != settingsTabResources && page != settingsTabBots {
		m.refreshRegistry()
	}
}

func (m *Model) sectionIs(label string) bool {
	return studiosettings.ActiveSection(m.settingsTab.Get(), m.settingsNav.section.Get()) == label
}

func (m *Model) settingsTabs() {
	studiosettings.SectionTabs(m.uiTheme(), m.settingsTab.Get, m.sectionIs, m.settingsNav.section.Set, m.tDyn)
}

type settingsDestination = studiosettings.Destination

func (m *Model) settingsMatches() []settingsDestination {
	return studiosettings.MatchDestinations(m.settingsNav.query.Get(), m.t)
}

func (m *Model) settingsSearch() {
	nav := m.settingsNav
	choose := func(d settingsDestination) {
		nav.searching.Set(false)
		section := d.Label
		if section == settingsPageTitle(d.Page) {
			section = ""
		}
		switch d.Page {
		case settingsTabAppearance:
			if section == "Accent colour" || section == "Interface zoom" {
				section = "Colour theme"
			}
		case settingsTabModels:
			if section == "Subscriptions" || section == "API Keys" || section == "Link account" {
				m.registry.useAPIKey.Set(section == "API Keys")
				section = ""
				nav.linking.Set(true)
			}
		case settingsTabSkills:
			if section == "Sources & Sync" {
				m.setSkillsSubTab(skillsSubTabSourcesSync)
			} else {
				m.setSkillsSubTab(skillsSubTabCatalog)
			}
		}
		m.selectSettings(d.Page, section)
	}
	studiosettings.SearchControl(m.uiTheme(), studiosettings.SearchProps{
		Query:        nav.query,
		Open:         nav.searching,
		Translate:    m.t,
		TranslateDyn: m.tDyn,
		SearchIcon:   func() { m.iconView("search", 16, "textSecondary") },
		OnChoose:     choose,
	})
}
