package studio

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// The pages of the settings panel, in the order its tab row shows them.
const (
	settingsTabAppearance    = "appearance"
	settingsTabFonts         = "fonts"
	settingsTabSubscriptions = "subscriptions"
	settingsTabAPIKeys       = "api-keys"
	settingsTabAgents        = "agents"
	settingsTabBackground    = "background"
)

// settingsPages names the settings panel pages for its tab row.
var settingsPages = []struct {
	ID    string
	Label string
}{
	{ID: settingsTabAppearance, Label: "Appearance & Zoom"},
	{ID: settingsTabFonts, Label: "Fonts"},
	{ID: settingsTabSubscriptions, Label: "Subscriptions"},
	{ID: settingsTabAPIKeys, Label: "API Keys"},
	{ID: settingsTabAgents, Label: "Agents & ACP"},
	{ID: settingsTabBackground, Label: "Background & Plugins"},
}

// typographyState holds the custom family fields of the three text roles, so a
// family typed into a field is applied when its row submits it.
type typographyState struct {
	ui   *ui.Signal[string]
	code *ui.Signal[string]
	term *ui.Signal[string]
}

// newTypographyState seeds the custom family fields.
func newTypographyState() typographyState {
	return typographyState{
		ui:   ui.NewSignal(""),
		code: ui.NewSignal(""),
		term: ui.NewSignal(""),
	}
}

// settingsInset is the left edge every line of the settings panel shares.
const settingsInset = 16

// settingsView draws the settings panel the gear opens: the tab row, the
// open page, and the plugin and data source rows the background page shows.
func (m *Model) settingsView() {
	ui.Show(func() bool { return m.read().SettingsOpen() }, func() {
		m.floatingPanel(m.shell.CloseSettings).Label("Settings").Style(
			s.Position(s.Absolute), s.Left(8), s.Bottom(app.UsageHandleHeight+8), s.Width(600), s.Height(592), s.MaxHeight(s.Percent(88)),
			s.Padding(14, 0), s.Gap(10), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.35)}),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Align(s.Center), s.Padding(0, settingsInset)).Children(func() {
				ui.Text("Settings").Style(m.titleText(), s.Grow(1), s.TextColor(m.tok("textPrimary")))
				m.textButton("Close", func() bool { return false }, func() {
					m.act(func() error {
						m.shell.CloseSettings()
						return nil
					})
				}).Label("Close settings")
			})
			m.settingsTabRow()
			ui.ScrollView().Label("Settings body").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Gap(12), s.Padding(4, settingsInset)).Children(func() {
					m.settingsPage(settingsTabAppearance, m.settingsAppearancePage)
					m.settingsPage(settingsTabFonts, m.settingsFontsPage)
					m.settingsPage(settingsTabSubscriptions, m.settingsSubscriptionsPage)
					m.settingsPage(settingsTabAPIKeys, m.settingsAPIKeysPage)
					m.settingsPage(settingsTabAgents, m.settingsAgentsPage)
					m.settingsPage(settingsTabBackground, m.settingsBackgroundPage)
				})
			})
			ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
				m.metaText(), s.SingleLine(false), s.Padding(0, settingsInset), s.TextColor(m.tok("signalRed")),
			)
		})
	})
}

// settingsTabRow draws the page tabs, wrapping the row across the panel width.
func (m *Model) settingsTabRow() {
	tabRow().Label("Settings tabs").Style(
		s.Gap(16), s.NoShrink(true), s.Wrap(true), s.Padding(0, settingsInset),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		for _, page := range settingsPages {
			id, label := page.ID, page.Label
			m.tab(label, func() bool { return m.settingsTab.Get() == id }, func() {
				m.settingsTab.Set(id)
				if id == settingsTabSubscriptions || id == settingsTabAPIKeys || id == settingsTabAgents || id == settingsTabBackground {
					m.refreshRegistry()
				}
			}).Label("Open the " + label + " settings page")
		}
	})
}

// settingsPage draws one settings page while its tab is the open one.
func (m *Model) settingsPage(id string, build func()) {
	ui.Show(func() bool { return m.settingsTab.Get() == id }, func() {
		ui.Column().Label("Settings page " + id).Style(s.Gap(10)).Children(build)
	})
}

// settingsHeading draws one section heading of a settings page.
func (m *Model) settingsHeading(title string) {
	ui.Text(title).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.Padding(8, 0, 0, 0), s.TextColor(m.tok("textPrimary")))
}

// settingsHint draws a short explanation under a control.
func (m *Model) settingsHint(text string) {
	ui.Text(text).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
}

// settingsCard groups the controls of one section under its heading.
func (m *Model) settingsCard(label string, build func()) {
	ui.Column().Label(label).Style(s.Gap(8)).Children(build)
}

// settingsNotice draws the subscription and agent panel notice, when one is
// set.
func (m *Model) settingsNotice() {
	ui.Text(m.registry.notice).Hidden(func() bool { return m.registry.notice.Get() == "" }).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
	)
}

// settingsAppearancePage holds the interface zoom, the colour theme, the accent
// lock and the VS Code theme import.
func (m *Model) settingsAppearancePage() {
	importTheme := func() {
		m.act(func() error {
			_, err := m.shell.ImportTheme(m.themeImport.Peek())
			if err == nil {
				m.themeImport.Set("")
				m.registerStudioCommands()
			}
			return err
		})
	}
	m.settingsHeading("Interface zoom")
	m.settingsCard("Zoom controls", func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton("Zoom out", func() bool { return false }, func() { m.adjustZoom(-1) }).Label("Zoom out")
			ui.Text(func() string { return fmt.Sprintf("%d%%", int(m.read().Zoom()*100+0.5)) }).Style(
				m.uiText(13, s.FontWeight(s.Semibold), s.MinWidth(52), s.Justify(s.Center)),
				s.TextColor(m.tok("textPrimary")),
			)
			m.textButton("Zoom in", func() bool { return false }, func() { m.adjustZoom(1) }).Label("Zoom in")
			m.textButton("Reset", func() bool { return false }, func() {
				m.act(func() error {
					_, err := m.shell.ZoomReset()
					return err
				})
			}).Label("Reset the interface zoom")
		})
		m.settingsHint("Cmd +, Cmd -, Cmd 0 zoom the whole window: panes, buttons, icons and text together.")
		ui.Show(func() bool { return m.read().ZoomHeld() }, func() {
			m.settingsHint("This window has no room for more. Make it larger to zoom further.")
		})
	})
	m.settingsHeading("Colour theme")
	ui.Dynamic(func() {
		ui.Column().Role(ui.RoleRadioGroup).FocusGroup(ui.Vertical).Label("Colour themes").Children(func() {
			for _, option := range m.read().Settings().Themes() {
				m.themeRow(option)
			}
		})
	})
	m.settingsHeading("Import VS Code theme (JSON / JSONC)")
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.themeImport).Placeholder("Path to *-color-theme.json or .jsonc").
			OnSubmit(importTheme).Label("Import VS Code theme path").Style(s.Grow(1), s.MinWidth(0))
		m.textButton("Import", func() bool { return false }, importTheme).Label("Import theme")
	})
	m.settingsCard("Accent", func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text("Keep the amber accent on every theme").Style(m.uiText(12, s.Grow(1)), s.TextColor(m.tok("textSecondary")))
			on := func() bool { return m.read().Settings().PreserveHoneyAccent() }
			asSwitch(m.textButton("Accent lock", on, func() {
				m.act(func() error {
					_, err := m.shell.SetPreserveHoneyAccent(!m.shell.Settings().PreserveHoneyAccent())
					return err
				})
			}), on)
		})
	})
}

// adjustZoom steps the interface zoom one notch in or out.
func (m *Model) adjustZoom(direction int) {
	m.act(func() error {
		if direction < 0 {
			_, err := m.shell.ZoomOut()
			return err
		}
		_, err := m.shell.ZoomIn()
		return err
	})
}

// currentFonts is the typography the settings hold right now.
func (m *Model) currentFonts() app.FontSettings {
	a := m.appearance()
	return app.FontSettings{
		UIFontFamily:       a.UIFontFamily,
		CodeFontFamily:     a.CodeFontFamily,
		TerminalFontFamily: a.TerminalFontFamily,
		UIFontSize:         a.UIFontSize,
		CodeFontSize:       a.CodeFontSize,
		TerminalFontSize:   a.TerminalFontSize,
	}
}

// applyFonts stores a typography change through the shell.
func (m *Model) applyFonts(change func(fonts *app.FontSettings)) {
	m.act(func() error {
		fonts := m.currentFonts()
		change(&fonts)
		_, err := m.shell.SetFonts(fonts)
		return err
	})
}

// setFontFamily picks one family for one of the three text roles.
func (m *Model) setFontFamily(role, family string) {
	family = strings.TrimSpace(family)
	if family == "" {
		return
	}
	m.applyFonts(func(fonts *app.FontSettings) {
		switch role {
		case app.FontRoleUI:
			fonts.UIFontFamily = family
		case app.FontRoleCode:
			fonts.CodeFontFamily = family
		case app.FontRoleTerminal:
			fonts.TerminalFontFamily = family
		}
	})
}

// stepFontSize nudges one text role's font size by one point.
func (m *Model) stepFontSize(role string, direction int) {
	m.applyFonts(func(fonts *app.FontSettings) {
		switch role {
		case app.FontRoleUI:
			fonts.UIFontSize = clampFontSize(fonts.UIFontSize+direction, app.MinUIFontSize, app.MaxUIFontSize)
		case app.FontRoleCode:
			fonts.CodeFontSize = clampFontSize(fonts.CodeFontSize+direction, app.MinCodeFontSize, app.MaxCodeFontSize)
		case app.FontRoleTerminal:
			fonts.TerminalFontSize = clampFontSize(fonts.TerminalFontSize+direction, app.MinTerminalFontSize, app.MaxTerminalFontSize)
		}
	})
}

// clampFontSize keeps one font size inside its role's range.
func clampFontSize(size, low, high int) int {
	if size < low {
		return low
	}
	if size > high {
		return high
	}
	return size
}

// settingsFontsPage holds the three text roles: the interface, the code editor
// and the terminal.
func (m *Model) settingsFontsPage() {
	m.settingsHeading("Typography")
	m.settingsHint("Each role has its own family and size. Changes apply at once to the window, the code editor and the terminal.")
	m.fontRoleCard("Interface text", app.FontRoleUI, m.fonts.ui, func() int { return m.appearance().UIFontSize }, func() string { return m.appearance().UIFontFamily })
	m.fontRoleCard("Code and diff", app.FontRoleCode, m.fonts.code, func() int { return m.appearance().CodeFontSize }, func() string { return m.appearance().CodeFontFamily })
	m.fontRoleCard("Terminal", app.FontRoleTerminal, m.fonts.term, func() int { return m.appearance().TerminalFontSize }, func() string { return m.appearance().TerminalFontFamily })
}

// fontRoleCard draws one text role: its size stepper, the preset families and
// a field for any other installed family.
func (m *Model) fontRoleCard(title, role string, field *ui.Signal[string], size func() int, current func() string) {
	m.settingsCard(title+" font", func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
				ui.Text(func() string {
					if fontMissing(installedFamilies(), current()) {
						return current() + " is not installed, so the system font is used"
					}
					return current()
				}).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			})
			m.textButton("Smaller", func() bool { return false }, func() { m.stepFontSize(role, -1) }).Label("Smaller " + title + " font")
			ui.Text(func() string { return fmt.Sprintf("%d pt", size()) }).Style(
				m.metaText(), s.MinWidth(44), s.Justify(s.Center), s.TextColor(m.tok("textSecondary")),
			)
			m.textButton("Larger", func() bool { return false }, func() { m.stepFontSize(role, 1) }).Label("Larger " + title + " font")
		})
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, option := range m.shell.Settings().FontPresets() {
				if option.Role != role {
					continue
				}
				family := option.Family
				m.textButton(option.Label, func() bool { return current() == family }, func() {
					m.setFontFamily(role, family)
				}).Label("Use " + option.Label)
			}
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(field).Placeholder("Custom family name").
				OnSubmit(func() { m.setFontFamily(role, field.Peek()) }).
				Label("Custom "+title+" family").Style(s.Grow(1), s.MinWidth(0))
			m.textButton("Apply", func() bool { return false }, func() {
				m.setFontFamily(role, field.Peek())
			}).Label("Apply the custom " + title + " family")
		})
	})
}

// settingsSubscriptionsPage holds the subscription import form, the stored
// plans and the WorkBee model selection.
func (m *Model) settingsSubscriptionsPage() {
	ui.Dynamic(func() {
		if m.registry.unsupported.Get() {
			m.settingsHint(unsupportedNotice)
		}
	})
	m.credentialNotice()
	m.settingsHeading("Import a subscription")
	m.settingsCard("Subscription form", func() {
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, vendor := range subscriptionVendors {
				id, title := vendor.ID, vendor.Title
				m.textButton(title, func() bool { return m.registry.subVendor.Get() == id }, func() {
					m.registry.subVendor.Set(id)
				}).Label("Use the " + title + " vendor")
			}
		})
		ui.Dynamic(func() {
			if subscriptionVendorByID(m.registry.subVendor.Get()).Kind != "openkodo" {
				return
			}
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, option := range openKodoProtocols {
					protocol := option
					m.textButton(protocol, func() bool { return openKodoProtocol(m.registry.subProtocol.Get()) == protocol }, func() {
						m.registry.subProtocol.Set(protocol)
					}).Label("Use the " + protocol + " protocol for OpenKodo")
				}
			})
			m.settingsHint("OpenKodo speaks openai-responses (recommended), openai and anthropic. Pick the protocol your deployment serves.")
		})
		ui.TextInput(m.registry.subBaseURL).Placeholder("Base URL (blank uses the vendor default)").
			Label("Subscription base URL").Style(s.MinWidth(0))
		ui.TextInput(m.registry.subToken).Placeholder("Token").
			Password(true).Label("Subscription token").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton("Save subscription", func() bool { return false }, func() {
				m.act(func() error {
					m.importSubscription()
					return nil
				})
			}).Label("Save the subscription")
			m.textButton("Discover models", func() bool { return false }, func() {
				m.act(func() error {
					m.discoverModels()
					return nil
				})
			}).Label("Discover the models of every plan")
		})
		m.settingsHint("A subscription is a coding plan you pay for: OpenCode Go, Command Code, OpenKodo or Copilot. Pick the plan, paste the token it issued, and leave the base URL blank to use its own endpoint.")
		m.authPolicyLegend()
	})
	m.settingsHeading("Paste a subscription document")
	m.settingsCard("Subscription document", func() {
		ui.TextInput(m.registry.document).Placeholder("Paste a subscription JSON").
			OnSubmit(func() {
				m.act(func() error {
					m.importSubscription()
					return nil
				})
			}).Label("Subscription document").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.textButton("Import document", func() bool { return false }, func() {
				m.act(func() error {
					m.importSubscription()
					return nil
				})
			}).Label("Import the subscription document")
		})
	})
	m.settingsNotice()
	m.settingsHeading("WorkBee model")
	m.settingsCard("WorkBee model", func() {
		ui.Dynamic(func() {
			current := m.registry.workbee.Get()
			label := "No model selected yet"
			if current != "" {
				label = "WorkBee runs " + current
			}
			ui.Text(label).Style(m.bodyText(), s.TextColor(m.tok("textPrimary")))
			m.modelsSection()
			m.plansSection(m.subscriptionPlans(), "Subscription")
		})
	})
}

// settingsAPIKeysPage holds the API key form, the stored API key plans and
// the WorkBee model selection.
func (m *Model) settingsAPIKeysPage() {
	ui.Dynamic(func() {
		if m.registry.unsupported.Get() {
			m.settingsHint(unsupportedNotice)
		}
	})
	m.credentialNotice()
	m.settingsHeading("Save an API key")
	m.settingsCard("API key form", func() {
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, vendor := range apiKeyVendors {
				id, title := vendor.ID, vendor.Title
				m.textButton(title, func() bool { return m.registry.keyVendor.Get() == id }, func() {
					m.registry.keyVendor.Set(id)
				}).Label("Use the " + title + " vendor")
			}
		})
		ui.TextInput(m.registry.keyBaseURL).Placeholder("Base URL (blank uses the vendor default)").
			Label("API key base URL").Style(s.MinWidth(0))
		ui.TextInput(m.registry.apiKey).Placeholder("API key").
			Password(true).Label("API key").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton("Save API key", func() bool { return false }, func() {
				m.act(func() error {
					m.saveAPIKey()
					return nil
				})
			}).Label("Save the API key")
			m.textButton("Discover models", func() bool { return false }, func() {
				m.act(func() error {
					m.discoverModels()
					return nil
				})
			}).Label("Discover the models of every plan")
		})
		m.settingsHint("An API key plan is stored under its own plan id, so it can sit beside a subscription for the same vendor. Magpie is a gateway: pick it and enter the gateway base URL and the key it issued.")
		m.authPolicyLegend()
	})
	m.settingsNotice()
	m.settingsHeading("WorkBee model")
	m.settingsCard("WorkBee model", func() {
		ui.Dynamic(func() {
			current := m.registry.workbee.Get()
			label := "No model selected yet"
			if current != "" {
				label = "WorkBee runs " + current
			}
			ui.Text(label).Style(m.bodyText(), s.TextColor(m.tok("textPrimary")))
			m.modelsSection()
			m.plansSection(m.apiKeyPlans(), "API key")
		})
	})
}

// modelsSection lists the discovered models as one-click WorkBee choices.
func (m *Model) modelsSection() {
	models := m.registry.models.Get()
	if len(models) == 0 {
		m.settingsHint("No models discovered yet. Save a subscription or an API key and discover its models.")
		return
	}
	ui.Column().Role(ui.RoleRadioGroup).FocusGroup(ui.Vertical).Label("Models").Style(s.Gap(4)).Children(func() {
		for _, model := range models {
			id := model.ID
			if id == "" {
				continue
			}
			title := model.Title()
			subtitle := id + "  ·  " + authTypeLabel(model.ResolvedAuthType())
			if model.PlanName != "" {
				subtitle += "  ·  " + model.PlanName
			}
			row := asChoice(ui.Row(), m.registry.workbee.Peek() == id).Label("Model "+id).Style(
				s.Padding(6, settingsInset), s.Margin(0, -settingsInset), s.Gap(8), s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if m.registry.workbee.Get() == id {
						return m.pal.Get().Active
					}
					return s.Transparent
				}),
			).OnClick(func() { m.selectWorkBeeModel(id) })
			m.hoverFill(row, 0)
			row.Children(func() {
				ui.Text(title).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1)), s.TextColor(m.tok("textPrimary")))
				ui.Text(subtitle).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			})
		}
	})
}

// plansSection lists the stored plans, each with a remove action.
func (m *Model) plansSection(plans []daemonlink.SubscriptionPlan, noun string) {
	if len(plans) == 0 {
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		for _, plan := range plans {
			id := plan.ID
			if id == "" {
				continue
			}
			row := ui.Row().Style(s.Padding(6, 0), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(planTitle(plan)).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1)), s.TextColor(m.tok("textPrimary")))
				ui.Text(authPolicyLabel(plan)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				if plan.CredentialPreview != "" {
					ui.Text(plan.CredentialPreview).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				}
				ui.Text(plan.Kind).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				if strings.ToLower(strings.TrimSpace(plan.Kind)) == "commandcode" {
					zdr := "ZDR off"
					action := "Turn ZDR on"
					if plan.ZDR {
						zdr = "ZDR on"
						action = "Turn ZDR off"
					}
					ui.Text(zdr).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
					m.textButton(zdr, func() bool { return plan.ZDR }, func() { m.togglePlanZDR(plan) }).Label(action + " for " + id)
				}
				for _, option := range openKodoProtocolOptions(plan) {
					protocol := option
					m.textButton(protocol, func() bool { return plan.ResolvedProtocol() == protocol }, func() {
						m.setPlanProtocol(plan, protocol)
					}).Label("Use the " + protocol + " protocol for " + id)
				}
				m.textButton("Remove", func() bool { return false }, func() { m.deleteSubscription(id) }).Label("Remove the " + id + " " + strings.ToLower(noun))
			})
			row.Label(noun + " " + id)
			if plan.CredentialState == daemonlink.CredentialNeedsReentry {
				m.reentryForm(plan)
			}
		}
	})
}

// authTypeLabel names a plan classification for a model row subtitle.
func authTypeLabel(authType string) string {
	if authType == daemonlink.AuthTypeSubscription {
		return "Subscription"
	}
	return "API Key"
}

// planTitle names a stored plan, falling back to its identifier.
func planTitle(plan daemonlink.SubscriptionPlan) string {
	if name := strings.TrimSpace(plan.Name); name != "" {
		return name
	}
	return plan.ID
}

// settingsAgentsPage lists the ACP agents, searches the registry and registers
// a custom agent.
func (m *Model) settingsAgentsPage() {
	ui.Dynamic(func() {
		if m.registry.unsupported.Get() {
			m.settingsHint(unsupportedNotice)
		}
	})
	m.settingsHeading("ACP agents")
	m.settingsCard("Agent inventory", func() {
		ui.Dynamic(func() { m.agentRows() })
	})
	m.settingsHeading("Handing work between agents")
	m.readDispatchSwitch()
	m.settingsCard("Handing work between agents", func() {
		ui.Dynamic(func() { m.dispatchSetting() })
	})
	m.settingsHeading("Accounts")
	ui.Dynamic(func() { m.accountsSection() })
	m.settingsHeading("ACP registry")
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.registry.query).Placeholder("Search the ACP registry").
			OnSubmit(func() {
				m.act(func() error {
					m.searchAgents()
					return nil
				})
			}).Label("ACP registry search").Style(s.Grow(1), s.MinWidth(0))
		m.textButton("Search", func() bool { return false }, func() {
			m.act(func() error {
				m.searchAgents()
				return nil
			})
		}).Label("Search the ACP registry")
	})
	m.settingsNotice()
	ui.Dynamic(func() { m.registryResults() })
	m.settingsHeading("Custom ACP agent")
	m.settingsCard("Custom agent form", func() {
		ui.TextInput(m.registry.customID).Placeholder("Agent id").Label("Custom ACP agent id").Style(s.MinWidth(0))
		ui.TextInput(m.registry.customCMD).Placeholder("Command, for example my-agent").Label("Custom ACP agent command").Style(s.MinWidth(0))
		ui.TextInput(m.registry.customArg).Placeholder("Arguments, for example --stdio").Label("Custom ACP agent arguments").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.textButton("Register agent", func() bool { return false }, func() {
				m.act(func() error {
					m.registerCustomAgent()
					return nil
				})
			}).Label("Register the custom ACP agent")
		})
		m.settingsHint("Any ACP server works: HoneyComb starts the command and speaks ACP over its stdio.")
	})
}

// agentRows draws every agent the daemon knows.
func (m *Model) agentRows() {
	agents := slices.Clone(m.registry.agents.Get())
	if len(agents) == 0 {
		m.settingsHint("The agents show here once the background service runs.")
		return
	}
	m.sortAgents(agents)
	ui.Column().Children(func() {
		for _, agent := range agents {
			m.agentRow(agent)
		}
	})
}

// agentBadge draws the installed or missing state of one ACP agent.
func (m *Model) agentBadge(agent daemonlink.ACPAgent) {
	label := "Not installed"
	color := "textMuted"
	if agent.Installed {
		label = "Installed"
		color = "statusSuccess"
	}
	ui.Text(label).Style(m.metaText(), s.NoWrap(true), s.TextColor(m.tok(color)))
}

// registryResults lists the entries one ACP registry search returned.
func (m *Model) registryResults() {
	results := m.registry.results.Get()
	if len(results) == 0 {
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		for _, entry := range results {
			ui.Row().Style(s.Padding(6, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(entry.Title()).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
					summary := entry.ID
					if entry.Category != "" {
						summary = entry.ID + "  ·  " + entry.Category
					}
					if entry.Description != "" {
						summary = summary + "  ·  " + entry.Description
					}
					ui.Text(summary).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				})
				m.agentBadge(entry)
			})
		}
	})
}

// settingsBackgroundPage holds the background running switch, the plugins and
// the data source row.
func (m *Model) settingsBackgroundPage() {
	m.settingsHeading("Background service")
	m.settingsCard("Service", func() {
		ui.Dynamic(func() {
			m.read()
			m.serviceRow("")
			if dir := strings.TrimSpace(m.DataDir()); dir != "" {
				ui.Text("Data directory: "+dir).Style(m.monoText(), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary"))).TooltipTruncated()
			}
		})
	})
	m.settingsHeading("Background running")
	m.settingsCard("Menu bar presence", func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("Keep running in the menu bar").Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
				m.settingsHint("With this on, closing the window hides it to the menu bar instead of quitting.")
			})
			on := func() bool { return m.read().Settings().BackgroundRun() }
			asSwitch(m.textButton("Background run", on, func() {
				m.act(func() error {
					_, err := m.shell.SetBackgroundRun(!m.shell.Settings().BackgroundRun())
					return err
				})
			}), on).Label("Toggle background running")
		})
	})
	m.updatesSection()
	m.settingsHeading("Plugins")
	ui.Dynamic(func() {
		m.read()
		if m.mode == ModeLive {
			livePlugins := m.Snapshot().Plugins
			if len(livePlugins) == 0 {
				m.settingsHint("No plugins installed on honeycombd.")
				return
			}
			for _, plugin := range livePlugins {
				m.livePluginRow(plugin)
			}
			return
		}
		plugins := m.shell.Settings().Plugins()
		if len(plugins) == 0 {
			m.settingsHint("No plugins installed.")
			return
		}
		for _, plugin := range plugins {
			m.localPluginRow(plugin)
		}
	})
	m.settingsHeading("Magpie Gateway")
	m.settingsCard("Magpie gateway", func() {
		ui.Dynamic(func() { m.magpieStatusSection() })
	})
	m.settingsHeading("CC Switch")
	m.settingsCard("CC Switch", func() {
		ui.Dynamic(func() { m.ccswitchSection() })
	})
}
