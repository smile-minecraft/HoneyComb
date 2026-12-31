package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
var settingSections = map[string][]string{
	settingsTabAgents:       {"Agent list", "Handoffs", "Agent instructions", "Swarm concurrency", "Accounts"},
	settingsTabIntegrations: {"Mobile Companion", "Plugins", "Magpie Gateway", "CC Switch"},
	settingsTabResources:    {"Resource overview", "Resource limits"},
	settingsTabAppearance:   {"Colour theme", "Typography", "Profile", "Import VS Code theme"},
	settingsTabModels:       {"Linked accounts", "WorkBee model"},
}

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
	section := m.settingsNav.section.Get()
	items := settingSections[m.settingsTab.Get()]
	if section == "" && len(items) > 0 {
		section = items[0]
	}
	return section == label
}

func (m *Model) settingsTabs() {
	ui.DynamicOn(m.settingsTab.Get, func(page string) {
		if len(settingSections[page]) == 0 {
			return
		}
		ui.Row().Role(ui.RoleTabList).FocusGroup(ui.Horizontal).Style(s.Padding(0, settingsInset), s.Gap(4), s.Wrap(true), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
			for _, label := range settingSections[page] {
				active := func() bool { return m.sectionIs(label) }
				tab := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label("Settings section "+label).Style(s.Padding(10, 8), s.Cursor(s.CursorPointer),
					s.BorderWidth(0, 0, 2, 0), s.BorderColor(func() s.Color {
						if active() {
							return m.pal.Get().Honey
						}
						return s.Transparent
					}),
				).OnClick(func() { m.settingsNav.section.Set(label) })
				m.hoverFill(tab, cornerControl)
				tab.Children(func() {
					ui.Text(m.tDyn(label)).Style(m.uiText(13, s.FontWeight(s.Medium)), s.TextColor(func() s.Color {
						if active() {
							return m.pal.Get().Honey
						}
						return m.pal.Get().TextSecondary
					}))
				})
			}
		})
	})
}

type settingsDestination struct{ page, label string }

func (m *Model) settingsMatches() []settingsDestination {
	q := strings.ToLower(strings.TrimSpace(m.settingsNav.query.Get()))
	var matches []settingsDestination
	for _, p := range settingsPages {
		labels := append([]string{p.Label}, settingSections[p.ID]...)
		switch p.ID {
		case settingsTabModels:
			labels = append(labels, "Subscriptions", "API Keys", "Link account")
		case settingsTabGeneral:
			labels = append(labels, "Language", "Background service", "Menu bar")
		case settingsTabAppearance:
			labels = append(labels, "Accent colour", "Interface zoom")
		case settingsTabSkills:
			labels = append(labels, "Sources & Sync")
		}
		for _, label := range labels {
			if strings.Contains(strings.ToLower(label+" "+m.t(label)), q) {
				matches = append(matches, settingsDestination{p.ID, label})
			}
		}
	}
	return matches
}
func (m *Model) settingsSearch() {
	nav := m.settingsNav
	open := func() { nav.query.Set(""); nav.searching.Set(true) }
	ui.Shortcut(0, ui.KeySlash, open)
	ui.Row().Focusable().Role(ui.RoleButton).Label("Search settings").Style(s.Align(s.Center), s.Height(36), s.Gap(8), s.Padding(0, 10), s.Radius(cornerControl), s.Background(m.tok("bgSurface")), s.Cursor(s.CursorPointer)).OnClick(open).Children(func() {
		m.iconView("search", 16, "textSecondary")
		ui.Text(m.tDyn("Search settings")).Style(m.uiText(12, s.Grow(1), s.SingleLine(true)), s.TextColor(m.tok("textSecondary")))
		ui.Text("/").Style(m.monoText(), s.TextColor(m.tok("textMuted")))
	})
	choose := func(d settingsDestination) {
		nav.searching.Set(false)
		section := d.label
		if section == settingsPageTitle(d.page) {
			section = ""
		}
		switch d.page {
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
		m.selectSettings(d.page, section)
	}
	ui.Dialog(nav.searching, func(panel ui.Element) {
		panel.Label("Settings search").Style(s.Width(480), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(80)), s.Padding(14), s.Gap(8), s.Radius(16), s.Background(m.tok("bgElevated")), m.panelShadow())
		input := ui.TextInput(nav.query).Placeholder(m.tDyn("Search settings")).OnSubmit(func() {
			if hits := m.settingsMatches(); len(hits) > 0 {
				choose(hits[0])
			}
		})
		input.Label("Settings query").Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true))
		input.Focus()
		ui.ScrollView().Style(s.Height(390), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				hits := m.settingsMatches()
				if len(hits) == 0 {
					m.settingsHint("No matching settings")
				}
				for _, d := range hits {
					item := ui.Row().Focusable().Role(ui.RoleButton).Label("Find settings: "+d.label).Style(s.Height(38), s.Align(s.Center), s.Padding(0, 10), s.Gap(10), s.Cursor(s.CursorPointer)).OnClick(func() { choose(d) })
					m.hoverFill(item, cornerControl)
					item.Children(func() {
						ui.Text(m.tDyn(d.label)).Style(m.bodyText(), s.Grow(1), s.TextColor(m.tok("textPrimary")))
						ui.Text(m.tDyn(settingsPageTitle(d.page))).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					})
				}
			})
		})
	})
}
