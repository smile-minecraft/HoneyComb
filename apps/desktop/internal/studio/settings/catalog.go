// Package settings holds the pure presentation catalog, search matching,
// section tab strip, and numeric stepper controls of the Studio settings view.
//
// Like studioparts and uikit, this package never imports studio; callers pass
// narrow callbacks and a uikit.Theme so the settings presentation layer can be
// tested independently of *studio.Model.
package settings

import "strings"

// Page identifiers for the left navigation rail of the settings overlay.
// Legacy identifiers remain exported and map cleanly through NormalizeTab.
const (
	TabGeneral      = "general"
	TabAppearance   = "appearance"
	TabAgents       = "agents"
	TabBots         = "bots"
	TabModels       = "models"
	TabIntegrations = "integrations"
	TabMCP          = "mcp"
	TabSkills       = "skills"
	TabResources    = "resources"

	TabCapabilities  = "capabilities"
	TabFonts         = "fonts"
	TabSubscriptions = "subscriptions"
	TabAPIKeys       = "api-keys"
	TabBackground    = "background"
)

// Layout constants shared across settings pages.
const (
	Inset    = 24
	NavWidth = 196
)

// Page describes one top-level settings category in the left navigation rail.
type Page struct {
	ID    string
	Label string
	Icon  string
}

// Pages lists every top-level settings category in display order.
var Pages = []Page{
	{ID: TabGeneral, Label: "General", Icon: "settings"},
	{ID: TabAppearance, Label: "Appearance", Icon: "appearance"},
	{ID: TabAgents, Label: "Agents", Icon: "bot"},
	{ID: TabBots, Label: "Bots", Icon: "session"},
	{ID: TabModels, Label: "Models & Keys", Icon: "key"},
	{ID: TabIntegrations, Label: "Integrations", Icon: "plug"},
	{ID: TabMCP, Label: "MCP", Icon: "capabilities"},
	{ID: TabSkills, Label: "Skills", Icon: "sparkles"},
	{ID: TabResources, Label: "Resources", Icon: "usage"},
}

// Sections maps a normalized page ID to its ordered section tabs. The first
// entry is the default landing section when none is selected.
var Sections = map[string][]string{
	TabAgents:       {"Agent list", "Handoffs", "Agent instructions", "Swarm concurrency", "Accounts"},
	TabIntegrations: {"Mobile Companion", "Plugins", "Magpie Gateway", "CC Switch"},
	TabResources:    {"Resource overview", "Resource limits"},
	TabAppearance:   {"Colour theme", "Typography", "Profile", "Import VS Code theme"},
	TabModels:       {"Linked accounts", "WorkBee model"},
}

// NormalizeTab maps legacy settings tab IDs onto the current page catalog.
func NormalizeTab(id string) string {
	switch id {
	case TabGeneral, TabBackground:
		return TabGeneral
	case TabAppearance, TabFonts:
		return TabAppearance
	case TabAgents:
		return TabAgents
	case TabBots:
		return TabBots
	case TabModels, TabSubscriptions, TabAPIKeys:
		return TabModels
	case TabIntegrations:
		return TabIntegrations
	case TabMCP, TabCapabilities:
		return TabMCP
	case TabSkills:
		return TabSkills
	case TabResources:
		return TabResources
	default:
		return TabGeneral
	}
}

// PageTitle returns the display label for a normalized settings tab ID.
func PageTitle(id string) string {
	norm := NormalizeTab(id)
	for _, page := range Pages {
		if page.ID == norm {
			return page.Label
		}
	}
	return "General"
}

// ActiveSection resolves the currently displayed section of a page, falling
// back to the page's first section when selected is empty.
func ActiveSection(page, selected string) string {
	items := Sections[NormalizeTab(page)]
	if selected == "" && len(items) > 0 {
		return items[0]
	}
	return selected
}

// Destination identifies one searchable target in the settings catalog.
type Destination struct {
	Page  string
	Label string
}

// MatchDestinations returns every settings page, section, and alias matching
// query against both English keys and their translated labels.
func MatchDestinations(query string, translate func(string) string) []Destination {
	q := strings.ToLower(strings.TrimSpace(query))
	var matches []Destination
	for _, p := range Pages {
		labels := append([]string{p.Label}, Sections[p.ID]...)
		switch p.ID {
		case TabModels:
			labels = append(labels, "Subscriptions", "API Keys", "Link account")
		case TabGeneral:
			labels = append(labels, "Language", "Background service", "Menu bar")
		case TabAppearance:
			labels = append(labels, "Accent colour", "Interface zoom")
		case TabSkills:
			labels = append(labels, "Sources & Sync")
		}
		for _, label := range labels {
			haystack := label
			if translate != nil {
				haystack += " " + translate(label)
			}
			if strings.Contains(strings.ToLower(haystack), q) {
				matches = append(matches, Destination{Page: p.ID, Label: label})
			}
		}
	}
	return matches
}
