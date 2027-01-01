package studio

import (
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// The pages of the settings view, in the order the left navigation shows them.
// Legacy page IDs remain as constants and map through normalizeSettingsTab.
const (
	settingsTabGeneral      = "general"
	settingsTabAppearance   = "appearance"
	settingsTabAgents       = "agents"
	settingsTabBots         = "bots"
	settingsTabModels       = "models"
	settingsTabIntegrations = "integrations"
	settingsTabMCP          = "mcp"
	settingsTabSkills       = "skills"
	settingsTabResources    = "resources"

	// Legacy tab IDs kept for backward-compatible internal callers.
	settingsTabCapabilities  = "capabilities"
	settingsTabFonts         = "fonts"
	settingsTabSubscriptions = "subscriptions"
	settingsTabAPIKeys       = "api-keys"
	settingsTabBackground    = "background"
)

// listPreviewLimit is the number of rows shown before offering "Show more".
const listPreviewLimit = 8

// settingsPages names the settings categories shown in the left rail of the
// centered settings view, each with the vector icon of its row.
var settingsPages = []struct {
	ID    string
	Label string
	Icon  string
}{
	{ID: settingsTabGeneral, Label: "General", Icon: "settings"},
	{ID: settingsTabAppearance, Label: "Appearance", Icon: "appearance"},
	{ID: settingsTabAgents, Label: "Agents", Icon: "bot"},
	{ID: settingsTabBots, Label: "Bots", Icon: "session"},
	{ID: settingsTabModels, Label: "Models & Keys", Icon: "key"},
	{ID: settingsTabIntegrations, Label: "Integrations", Icon: "plug"},
	{ID: settingsTabMCP, Label: "MCP", Icon: "capabilities"},
	{ID: settingsTabSkills, Label: "Skills", Icon: "sparkles"},
	{ID: settingsTabResources, Label: "Resources", Icon: "usage"},
}

// normalizeSettingsTab maps legacy settings page IDs onto the current pages so
// callers using older constants still land on the right page.
func normalizeSettingsTab(id string) string {
	switch id {
	case settingsTabGeneral, settingsTabBackground:
		return settingsTabGeneral
	case settingsTabAppearance, settingsTabFonts:
		return settingsTabAppearance
	case settingsTabAgents:
		return settingsTabAgents
	case settingsTabBots:
		return settingsTabBots
	case settingsTabModels, settingsTabSubscriptions, settingsTabAPIKeys:
		return settingsTabModels
	case settingsTabIntegrations:
		return settingsTabIntegrations
	case settingsTabMCP, settingsTabCapabilities:
		return settingsTabMCP
	case settingsTabSkills:
		return settingsTabSkills
	case settingsTabResources:
		return settingsTabResources
	default:
		return settingsTabGeneral
	}
}

// settingsPageTitle returns the display label for a normalized settings tab ID.
func settingsPageTitle(id string) string {
	norm := normalizeSettingsTab(id)
	for _, page := range settingsPages {
		if page.ID == norm {
			return page.Label
		}
	}
	return "General"
}

// typographyState holds the family fields of the three text roles: each searches
// the installed families and applies the one pressed or the name typed into
// it.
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

// settingsInset is the horizontal padding every settings content section shares.
const settingsInset = 24

// settingsNavWidth is the fixed width of the left navigation column.
const settingsNavWidth = 196

// settingsView draws the centered two-column settings overlay with a dimmed
// backdrop that closes on click or Escape.
func (m *Model) settingsView() {
	ui.Show(func() bool { return m.read().SettingsOpen() }, func() {
		closeSettings := func() {
			m.act(func() error {
				m.cancelBotDelete()
				m.shell.CloseSettings()
				return nil
			})
		}
		ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			asButton(ui.Box()).TabStop(false).FocusRing(false).Label("Close settings backdrop").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Rail.Alpha(0.64)
					}
					return pal.Text.Alpha(0.22)
				}),
			).OnClick(closeSettings)
			m.floatingPanel(m.shell.CloseSettings).Label("Settings").Style(
				s.Width(960), s.MaxWidth(s.Percent(92)), s.Height(712), s.MaxHeight(s.Percent(88)),
				s.Overflow(s.Clip), s.Radius(18),
				s.Background(m.tok("bgCanvas")),
				m.panelShadow(),
				jellyPanelEnter(),
			).Children(func() {
				ui.Row().Style(fillBox).Children(func() {
					m.settingsNavColumn()
					m.settingsContentColumn(closeSettings)
				})
				m.catalogDrawer()
			})
			m.botsDeleteConfirmView()
		})
	})
}

// settingsNavColumn draws the fixed-width left category list.
func (m *Model) settingsNavColumn() {
	ui.Column().Label("Settings navigation").Style(
		s.Width(settingsNavWidth), s.NoShrink(true), s.Height(s.Fill),
		s.Padding(16, 12), s.Gap(8),
		s.Background(m.tok("bgSidebar")),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Padding(0, 8, 6, 8)).Children(func() {
			m.iconView("hex-map", 26, "accentHoney")
			ui.Text(m.tDyn("Settings")).Style(m.uiText(20, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
		})
		m.settingsSearch()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Basis(0)).Children(func() {
			ui.Column().Role(ui.RoleTabList).FocusGroup(ui.Vertical).Label("Settings tabs").Style(s.Gap(3)).Children(func() {
				for _, page := range settingsPages {
					id, label, icon := page.ID, page.Label, page.Icon
					if heading := map[string]string{"general": "Preferences", "agents": "Workspace", "integrations": "Tools and services"}[id]; heading != "" {
						ui.Text(m.tDyn(heading)).Style(s.Padding(9, 10, 3, 10), m.metaText(), s.TextColor(m.tok("textMuted")))
					}
					active := func() bool { return normalizeSettingsTab(m.settingsTab.Get()) == id }
					rowLabel := func() string { return m.tf("Open the %s settings page", m.t(label)) }
					row := ui.Row().Focusable().Role(ui.RoleTab).Checked(active).Label(rowLabel).Style(
						s.Width(s.Fill), s.MinHeight(36), s.Padding(4, 10), s.Gap(10), s.Radius(cornerControl),
						s.Align(s.Center), s.Cursor(s.CursorPointer),
						s.Background(func() s.Color {
							if active() {
								pal := m.pal.Get()
								return pal.Honey.Alpha(0.15).Over(pal.Active)
							}
							return s.Transparent
						}),
						jellyRowMotion(),
					).OnClick(func() {
						m.selectSettings(id, "")
					})
					m.hoverFill(row, cornerControl)
					row.Children(func() {
						m.iconView(icon, 18, "textMuted")
						ui.Text(m.tDyn(label)).Style(
							m.uiText(13, s.FontWeight(func() s.Weight {
								if active() {
									return s.Semibold
								}
								return s.Medium
							}), s.SingleLine(true)),
							s.TextColor(func() s.Color {
								if active() {
									return m.pal.Get().Honey
								}
								return m.pal.Get().TextSecondary
							}),
						)
					})
				}
			})
		})
		profile := ui.Row().Role(ui.RoleButton).Focusable().Label("Open settings profile").Style(s.NoShrink(true), s.Cursor(s.CursorPointer), s.Padding(10, 6), s.Align(s.Center), s.Gap(10), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline"))).OnClick(func() { m.selectSettings(settingsTabAppearance, "Profile") })
		m.hoverFill(profile, cornerControl)
		profile.Children(func() {
			ui.Dynamic(func() { m.read(); m.userAvatarView(32, defaultUserAvatarName, "Profile picture", "Profile initial") })
			ui.Text(m.tDyn("Profile")).Style(m.bodyText(), s.Grow(1), s.TextColor(m.tok("textPrimary")))
			m.iconView("chevron-right", 14, "textSecondary")
		})
	})
}

// settingsContentColumn draws the right-hand shared content container.
func (m *Model) settingsContentColumn(closeSettings func()) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(
			s.Height(60), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Padding(0, settingsInset), s.Gap(8),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text(func() string {
				return m.t(settingsPageTitle(m.settingsTab.Get()))
			}).Style(m.uiText(21, s.FontWeight(s.Semibold)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			m.iconButton("close", "Close settings", never, closeSettings).Tooltip(m.tDyn("Close"))
		})
		m.settingsTabs()
		ui.DynamicOn(func() string { return m.settingsTab.Get() + "/" + m.settingsNav.section.Get() }, func(_ string) {
			ui.ScrollView().Label("Settings body").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Gap(16), s.Padding(16, settingsInset, 24, settingsInset)).Children(func() {
					m.settingsPage(settingsTabGeneral, m.settingsGeneralPage)
					m.settingsPage(settingsTabAppearance, m.settingsAppearancePage)
					m.settingsPage(settingsTabAgents, m.settingsAgentsPage)
					m.settingsPage(settingsTabBots, m.settingsBotsPage)
					m.settingsPage(settingsTabModels, m.settingsModelsPage)
					m.settingsPage(settingsTabIntegrations, m.settingsIntegrationsPage)
					m.settingsPage(settingsTabMCP, m.settingsMCPPage)
					m.settingsPage(settingsTabSkills, m.settingsSkillsPage)
					m.settingsPage(settingsTabResources, m.settingsResourcesPage)
				})
			})
		})
		ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
			m.metaText(), s.SingleLine(false), s.Padding(6, settingsInset, 10, settingsInset), s.TextColor(m.tok("signalRed")),
		)
	})
}

// settingsPage draws one settings page while its category is open.
func (m *Model) settingsPage(id string, build func()) {
	ui.Show(func() bool { return normalizeSettingsTab(m.settingsTab.Get()) == id }, func() {
		ui.Column().Label("Settings page " + id).Style(s.Gap(12)).Children(build)
	})
}

// settingsHeading draws one section heading of a settings page.
func (m *Model) settingsHeading(title string) {
	ui.Text(m.tDyn(title)).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.Padding(6, 0, 0, 0), s.TextColor(m.tok("textPrimary")))
}

// settingsHint draws a short status or empty-state line in a settings section.
func (m *Model) settingsHint(text string) {
	ui.Text(m.tDyn(text)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
}

// languagePluginLabel names a language plugin in the selector.
func languagePluginLabel(plugin i18n.LanguagePlugin) string {
	if label := strings.TrimSpace(plugin.NativeLabel); label != "" {
		return label
	}
	if label := strings.TrimSpace(plugin.EnglishName); label != "" {
		return label
	}
	return string(plugin.Code)
}

// languageSourceLabel names where an active language plugin came from.
func languageSourceLabel(source i18n.Source) string {
	switch source {
	case i18n.SourcePlugin:
		return "Plugin"
	case i18n.SourceLocalDir:
		return "Custom"
	default:
		return "Built-in"
	}
}

// languageCoverage returns how complete the active plugin's translation is,
// or -1 when there is nothing meaningful to report.
func languageCoverage(plugin i18n.LanguagePlugin) int {
	if strings.EqualFold(string(plugin.Code), string(i18n.LocaleEN)) || plugin.TotalKeys <= 0 {
		return -1
	}
	percent := plugin.TranslatedCount * 100 / plugin.TotalKeys
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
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

// settingsGeneralPage holds the display language, background service status,
// menu bar running toggle, updates and data directory.
func (m *Model) settingsGeneralPage() {
	m.settingsHeading("Language")
	m.settingsCard("Language selector", func() {
		ui.Dynamic(func() {
			m.read()
			plugins := m.shell.LocalePlugins()
			if len(plugins) == 0 {
				for _, opt := range i18n.Supported() {
					plugins = append(plugins, i18n.LanguagePlugin{
						Code: opt.Code, NativeLabel: opt.NativeLabel, Source: i18n.SourceBuiltin,
					})
				}
			}
			ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Interface language").Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, plugin := range plugins {
					code, label := plugin.Code, languagePluginLabel(plugin)
					active := func() bool { return m.locale() == code }
					asChoice(m.textButton(label, active, func() {
						m.setLocale(code)
					}), active()).Label("Language " + string(code))
				}
			})
			activeCode := m.locale()
			var active *i18n.LanguagePlugin
			for i := range plugins {
				if plugins[i].Code == activeCode {
					active = &plugins[i]
					break
				}
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if active != nil {
					ui.Text(m.t(languageSourceLabel(active.Source))).Style(
						m.metaText(), s.Padding(1, 6), s.Radius(4), s.Background(m.tok("bgActive")), s.TextColor(m.tok("textSecondary")),
					)
					if percent := languageCoverage(*active); percent >= 0 {
						ui.Text(m.tf("%d%% translated", percent)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
					}
				}
				m.textButtonDyn(m.tDyn("Reload language packs"), never, m.reloadLocales).Label("Reload language packs")
				ui.Text(m.localeNotice).Hidden(func() bool { return m.localeNotice.Get() == "" }).Style(
					m.metaText(), s.SingleLine(false), s.TextColor(m.tok("statusSuccess")),
				)
			})
			ui.Text(func() string {
				return m.tf("Drop language packs in %s or install a HoneyComb plugin with contributes.locales.", m.localePacksDir())
			}).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		})
	})
	m.settingsHeading("Background service")
	m.settingsCard("Service", func() {
		ui.Dynamic(func() {
			m.read()
			m.serviceRow("")
			if dir := strings.TrimSpace(m.DataDir()); dir != "" {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(m.t("Data directory")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.NoShrink(true), s.TextColor(m.tok("textSecondary")))
					ui.Text(dir).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
				})
			}
		})
	})
	m.settingsHeading("Menu bar")
	m.settingsCard("Menu bar presence", func() {
		ui.Row().Tooltip(m.tDyn("When enabled, closing the window hides it to the menu bar instead of quitting.")).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(m.tDyn("Keep running in the menu bar")).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
			on := func() bool { return m.read().Settings().BackgroundRun() }
			ui.Dynamic(func() {
				m.catalogSwitch("Toggle background running", on(), func() {
					m.act(func() error {
						_, err := m.shell.SetBackgroundRun(!m.shell.Settings().BackgroundRun())
						return err
					})
				})
			})
		})
	})
	m.updatesSection()
	m.settingsHeading("Third-party fonts")
	m.settingsCard("Third-party fonts", func() {
		ui.Text(m.tDyn("HoneyComb Studio bundles Latin-subset variable fonts: Inter (UI) and Fira Code (code and terminal), licensed under SIL OFL 1.1. CJK and Emoji use your system fonts.")).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")),
		)
		ui.Text(m.tDyn("License texts: THIRD_PARTY_LICENSES/Inter-OFL.txt, THIRD_PARTY_LICENSES/FiraCode-OFL.txt")).Style(
			m.codeText(11, s.SingleLine(false)), s.TextColor(m.tok("textMuted")),
		)
	})
}

// userAvatarPreviewSide is the side of the round preview the settings panel
// shows of the avatar the person using the window chose.
const userAvatarPreviewSide = 56

// settingsAppearancePage holds the profile avatar, colour theme, VS Code theme
// import, accent lock, interface zoom and typography.
func (m *Model) settingsAppearancePage() {
	if m.sectionIs("Profile") {
		m.avatarSection()
		return
	}
	if m.sectionIs("Typography") {
		m.typographyControls()
		return
	}
	if m.sectionIs("Import VS Code theme") {
		m.importThemeControls()
		return
	}
	m.themeControls()
	ui.Row().Style(s.Align(s.Center), s.Gap(10), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")), s.Padding(12, 0, 0, 0)).Children(func() {
		ui.Text(m.tDyn("Interface text")).Style(m.uiText(13, s.FontWeight(s.Medium), s.Grow(1)), s.TextColor(m.tok("textPrimary")))
		ui.Text(func() string { return m.appearance().UIFontFamily }).Style(m.bodyText(), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
		m.textButtonDyn(m.tDyn("Typography"), never, func() { m.settingsNav.section.Set("Typography") }).Label("Edit typography")
	})
	m.zoomControls()
	m.fontPreview()
}
func (m *Model) importThemeControls() {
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
	m.settingsHeading("Import VS Code theme")
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.themeImport).Placeholder(m.tDyn("Path to *-color-theme.json or .jsonc")).
			OnSubmit(importTheme).Label("Import VS Code theme path").Style(s.Grow(1), s.MinWidth(0))
		m.textButtonDyn(m.tDyn("Import theme"), never, importTheme).Label(m.tDyn("Import theme"))
	})
}
func (m *Model) themeControls() {
	m.settingsHeading("Colour theme")
	ui.Dynamic(func() {
		themes := m.read().Settings().Themes()
		expanded := m.themesExpanded.Get()
		visible := visibleThemeOptions(themes, expanded)
		ui.Column().Role(ui.RoleRadioGroup).FocusGroup(ui.Vertical).Label("Colour themes").Children(func() {
			m.themeGallery(visible)
		})
		if len(themes) > listPreviewLimit {
			label := m.tf("Show more (%d)", len(themes)-len(visible))
			if expanded {
				label = m.t("Show less")
			}
			ui.Row().Style(s.Padding(4, 0, 0, 0)).Children(func() {
				m.textButton(label, never, func() {
					m.themesExpanded.Set(!expanded)
				}).Label(showMoreButtonLabel("themes", expanded))
			})
		}
	})
	m.settingsHeading("Accent colour")
	ui.Dynamic(func() {
		settings := m.read().Settings()
		locked := settings.PreserveHoneyAccent()
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Accent colour").Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			for _, choice := range []struct{ token, name string }{{"", "Theme default"}, {"accentBot", "Indigo"}, {"statusReview", "Blue"}, {"statusSuccess", "Green"}, {"signalRed", "Red"}} {
				selected := !locked && settings.AccentToken() == choice.token
				row := asChoice(ui.Row(), selected).Label(m.t(choice.name)).Tooltip(m.t(choice.name)).Disabled(locked).Style(s.MinWidth(36), s.Height(36), s.Padding(0, 8), s.Align(s.Center), s.Justify(s.Center), s.Radius(18), s.Cursor(s.CursorPointer), jellyDiscMotion())
				if selected {
					row.Style(s.BorderWidth(2), s.BorderColor(m.tok("textPrimary")))
				}
				row.OnClick(func() {
					m.act(func() error {
						_, err := m.shell.SetAccentToken(choice.token)
						if err == nil {
							m.accentDraft.reset(m.shell.ActivePalette().AccentHoney)
						}
						return err
					})
				}).Children(func() {
					if choice.token == "" {
						ui.Text(m.t(choice.name)).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
						return
					}
					ui.Box().Style(s.Width(19), s.Height(19), s.Radius(10), s.Background(m.tok(choice.token)))
				})
			}
		})
	})
	m.customAccent()
	m.settingsCard("Accent", func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(m.tDyn("Keep the amber accent on every theme")).Style(m.uiText(12, s.Grow(1)), s.TextColor(m.tok("textSecondary")))
			on := func() bool { return m.read().Settings().PreserveHoneyAccent() }
			ui.Dynamic(func() {
				m.catalogSwitch("Accent lock", on(), func() {
					m.act(func() error {
						_, err := m.shell.SetPreserveHoneyAccent(!m.shell.Settings().PreserveHoneyAccent())
						return err
					})
				})
			})
		})
	})
}

// zoomPercent is the interface zoom as the whole percent the settings panel
// shows: 1.25 is 125.
func zoomPercent(scale float64) int {
	return int(math.Round(scale * 100))
}

// setZoomPercent stores the interface zoom a person typed, as a percentage of
// the shipped zoom: 125 is 1.25.
func (m *Model) setZoomPercent(percent int) {
	m.act(func() error {
		_, err := m.shell.SetUIScale(float64(percent) / 100)
		return err
	})
}

func (m *Model) zoomControls() {
	m.settingsCard("Zoom controls", func() {
		ui.Row().Tooltip(m.tDyn("Shortcuts: Cmd +, Cmd -, Cmd 0")).Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.tDyn("Interface zoom")).Style(m.uiText(13, s.FontWeight(s.Medium), s.Grow(1)), s.TextColor(m.tok("textPrimary")))
			m.numberStepper(settingsStepper{
				field:   m.numbers.zoom,
				label:   "Interface zoom percent",
				unit:    "%",
				smaller: m.tDyn("Zoom out"),
				larger:  m.tDyn("Zoom in"),
				low:     zoomPercent(app.MinUIScale),
				high:    zoomPercent(app.MaxUIScale),
				value:   func() int { return zoomPercent(m.read().Zoom()) },
				step:    m.adjustZoom,
				commit:  m.setZoomPercent,
			})
			m.textButtonDyn(m.tDyn("Reset"), never, func() {
				m.act(func() error {
					_, err := m.shell.ZoomReset()
					return err
				})
			}).Label("Reset the interface zoom")
		})
		ui.Show(func() bool { return m.read().ZoomHeld() }, func() {
			m.settingsHint("This window has no room for more. Make it larger to zoom further.")
		})
	})
}
func (m *Model) typographyControls() {
	m.settingsHeading("Typography")
	m.fontRoleCard("Interface text", app.FontRoleUI, m.fonts.ui, func() int { return m.appearance().UIFontSize }, func() string { return m.appearance().UIFontFamily })
	m.fontRoleCard("Code and diff", app.FontRoleCode, m.fonts.code, func() int { return m.appearance().CodeFontSize }, func() string { return m.appearance().CodeFontFamily })
	m.fontRoleCard("Terminal", app.FontRoleTerminal, m.fonts.term, func() int { return m.appearance().TerminalFontSize }, func() string { return m.appearance().TerminalFontFamily })
}

// visibleThemeOptions returns the themes to render: all when expanded, or the
// first listPreviewLimit items (always keeping the active theme visible).
func visibleThemeOptions(themes []app.ThemeOption, expanded bool) []app.ThemeOption {
	if expanded || len(themes) <= listPreviewLimit {
		return themes
	}
	visible := make([]app.ThemeOption, 0, listPreviewLimit)
	activeIncluded := false
	for i := 0; i < listPreviewLimit; i++ {
		if themes[i].Active {
			activeIncluded = true
		}
		visible = append(visible, themes[i])
	}
	if !activeIncluded {
		for _, option := range themes[listPreviewLimit:] {
			if option.Active {
				visible[listPreviewLimit-1] = option
				break
			}
		}
	}
	return visible
}

// showMoreButtonLabel gives each "Show more" / "Show less" button a stable
// accessibility label scoped to its list.
func showMoreButtonLabel(list string, expanded bool) string {
	if expanded {
		return "Show less " + list
	}
	return "Show more " + list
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

// fontSizeRange is the smallest and the largest size one text role takes, in
// points.
func fontSizeRange(role string) (low, high int) {
	switch role {
	case app.FontRoleCode:
		return app.MinCodeFontSize, app.MaxCodeFontSize
	case app.FontRoleTerminal:
		return app.MinTerminalFontSize, app.MaxTerminalFontSize
	default:
		return app.MinUIFontSize, app.MaxUIFontSize
	}
}

// fontSizePoints is the size one text role is set in, in points.
func fontSizePoints(role string, fonts app.FontSettings) int {
	switch role {
	case app.FontRoleCode:
		return fonts.CodeFontSize
	case app.FontRoleTerminal:
		return fonts.TerminalFontSize
	default:
		return fonts.UIFontSize
	}
}

// setFontSize stores one text role's size in points, held to the range the role
// takes.
func (m *Model) setFontSize(role string, points int) {
	low, high := fontSizeRange(role)
	points = clampFontSize(points, low, high)
	m.applyFonts(func(fonts *app.FontSettings) {
		switch role {
		case app.FontRoleCode:
			fonts.CodeFontSize = points
		case app.FontRoleTerminal:
			fonts.TerminalFontSize = points
		default:
			fonts.UIFontSize = points
		}
	})
}

// stepFontSize nudges one text role's font size by one point.
func (m *Model) stepFontSize(role string, direction int) {
	m.setFontSize(role, fontSizePoints(role, m.currentFonts())+direction)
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

// fontRoleCard draws one text role matching modern editor typography settings:
// title and short description on the left, compact font picker and size stepper
// on the right, and a realistic live preview container below.
func (m *Model) fontRoleCard(title, role string, field *ui.Signal[string], size func() int, current func() string) {
	desc := "Everything outside code blocks and the terminal."
	systemDefault := systemUIFallback
	bundledDefault := app.DefaultUIFontFamily
	switch role {
	case app.FontRoleCode:
		desc = "Code blocks, diffs, and file previews."
		systemDefault = monospaceFamily
		bundledDefault = app.DefaultCodeFontFamily
	case app.FontRoleTerminal:
		desc = "Integrated shell output and prompts."
		systemDefault = monospaceFamily
		bundledDefault = app.DefaultTerminalFontFamily
	}
	ui.Column().Label(title+" font").Style(
		s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Radius(12),
		s.Background(m.tok("bgSurface")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(160), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(m.tDyn(title)).Style(m.uiText(14, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
					ui.Show(func() bool { return !strings.EqualFold(strings.TrimSpace(current()), systemDefault) }, func() {
						m.textButtonDyn(m.tDyn("System default"), never, func() {
							m.setFontFamily(role, systemDefault)
						}).Label("Use system default for " + title).Style(s.Height(22), s.Padding(0, 8), m.uiText(11, s.FontWeight(s.Medium)))
					})
					ui.Show(func() bool { return !strings.EqualFold(strings.TrimSpace(current()), bundledDefault) }, func() {
						m.textButtonDyn(func() string { return m.tf("Reset to %s", bundledDefault) }, never, func() {
							m.setFontFamily(role, bundledDefault)
						}).Label("Reset " + title + " font to " + bundledDefault).Style(s.Height(22), s.Padding(0, 8), m.uiText(11, s.FontWeight(s.Medium)))
					})
				})
				ui.Text(func() string {
					if fontMissing(installedFamilies(), current()) {
						return m.tf("%s is not installed, using system font", current())
					}
					return m.t(desc)
				}).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(168), s.NoShrink(true)).Children(func() {
					m.fontFamilyMenu(title, role, field, current)
				})
				low, high := fontSizeRange(role)
				m.numberStepper(settingsStepper{
					field:   m.numbers.fontSize(role),
					label:   title + " font size in points",
					unit:    "pt",
					smaller: func() string { return "Smaller " + title + " font" },
					larger:  func() string { return "Larger " + title + " font" },
					low:     low,
					high:    high,
					value:   size,
					step:    func(direction int) { m.stepFontSize(role, direction) },
					commit:  func(points int) { m.setFontSize(role, points) },
				})
			})
		})
		switch role {
		case app.FontRoleCode:
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text(m.tDyn("Programming ligatures")).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textSecondary")))
				on := func() bool { return m.read().Settings().CodeLigatures() }
				ui.Dynamic(func() {
					m.catalogSwitch("Toggle code ligatures", on(), func() {
						m.act(func() error {
							_, err := m.shell.SetCodeLigatures(!m.shell.CodeLigatures())
							return err
						})
					})
				})
			})
			m.codeDiffSampleCard(title, size, current)
		case app.FontRoleTerminal:
			m.terminalSampleCard(title, size, current)
		default:
			m.interfaceSampleCard(title, size)
		}
	})
}

// Static typography specimen text kept outside inline UI literals so font
// previews exercise Latin glyphs, digits, ligatures, and terminal alignment.
const (
	fontSampleFileName   = "src/formatUser.go"
	fontSampleRemoved    = "-1"
	fontSampleAdded      = "+1"
	fontSampleArrow      = "→"
	fontSampleHost       = "honeycomb"
	fontSampleBranch     = "git:(main)"
	fontSampleCommand    = "go test ./..."
	fontSampleOK         = "ok"
	fontSamplePkg        = "apps/desktop/internal/studio"
	fontSampleDuration   = "1.24s"
	fontSamplePassed     = "85 passed"
	fontSampleWarnings   = "2 warnings"
	fontSampleFailed     = "0 failed"
	fontSampleCJKPreview = "蜂巢任務 01 · 0123456789 · 清晰的介面文字預覽"
)

func (m *Model) interfaceSampleCard(title string, size func() int) {
	ui.Column().Label(title+" sample").Style(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(4), s.Radius(10),
		s.Background(m.tok("bgCanvas")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Text(m.tDyn("Fix the flaky test in surface_test.go and align header spacing before shipping.")).Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Font(m.uiFontFamily()), s.FontSize(float32(size())), s.LineHeight(1.45), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
		}))
		ui.Text(fontSampleCJKPreview).Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Font(m.uiFontFamily()), s.FontSize(float32(size())), s.FontFeatures("tnum"), s.LineHeight(1.45), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
		}))
	})
}

func (m *Model) codeDiffSampleCard(title string, size func() int, current func() string) {
	fontAttr := func() s.Attr {
		return s.Of(s.Font(m.monoFontFamily(current())), s.FontSize(float32(size())), s.FontFeatures(m.codeFontFeatures()))
	}
	ui.Column().Label(title+" sample").Style(
		s.Width(s.Fill), s.Radius(10), s.Overflow(s.Clip),
		s.Background(m.tok("bgCanvas")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Background(m.tok("bgElevated")),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text(fontSampleFileName).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textPrimary")))
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Text(fontSampleRemoved).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("signalRed")))
				ui.Text(fontSampleAdded).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("statusSuccess")))
			})
		})
		type codeTok struct {
			text  string
			color string
		}
		line := func(num string, bar string, bg func() s.Color, toks ...codeTok) {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(2, 12, 2, 0), s.Gap(0), s.Align(s.Center),
				s.Background(bg),
			).Children(func() {
				barBg := func() s.Color {
					if bar == "" {
						return s.Transparent
					}
					return m.tok(bar)()
				}
				ui.Box().Style(s.Width(3), s.Height(18), s.NoShrink(true), s.Background(barBg))
				ui.Text(num).Style(s.Dynamic(fontAttr), s.Width(26), s.Padding(0, 0, 0, 9), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Overflow(s.ClipX)).Children(func() {
					for _, tok := range toks {
						ui.Text(tok.text).Style(s.Dynamic(fontAttr), s.SingleLine(true), s.TextColor(m.tok(tok.color)))
					}
				})
			})
		}
		transparent := func() s.Color { return s.Transparent }
		removedBg := func() s.Color { return m.pal.Get().Danger.Alpha(0.14) }
		addedBg := func() s.Color { return m.pal.Get().Success.Alpha(0.14) }
		ui.Column().Style(s.Width(s.Fill), s.Padding(6, 0)).Children(func() {
			line("1", "", transparent,
				codeTok{"func\u00a0", "accentBot"},
				codeTok{"formatUser", "statusReview"},
				codeTok{"(u\u00a0", "textPrimary"},
				codeTok{"User", "accentHoney"},
				codeTok{")\u00a0", "textPrimary"},
				codeTok{"string", "accentHoney"},
				codeTok{"\u00a0{", "textPrimary"},
			)
			line("2", "signalRed", removedBg,
				codeTok{"\u00a0\u00a0\u00a0\u00a0", "textPrimary"},
				codeTok{"return\u00a0", "accentBot"},
				codeTok{"strings", "textSecondary"},
				codeTok{".", "textPrimary"},
				codeTok{"ToUpper", "statusReview"},
				codeTok{"(u.Name)", "textPrimary"},
			)
			line("2", "statusSuccess", addedBg,
				codeTok{"\u00a0\u00a0\u00a0\u00a0", "textPrimary"},
				codeTok{"return\u00a0", "accentBot"},
				codeTok{"u.Name\u00a0+\u00a0", "textPrimary"},
				codeTok{`"<"`, "statusSuccess"},
				codeTok{"\u00a0+\u00a0u.Email\u00a0+\u00a0", "textPrimary"},
				codeTok{`">"`, "statusSuccess"},
				codeTok{"\u00a0\u00a0//\u00a0!=\u00a0->\u00a00O\u00a01lI", "textMuted"},
			)
			line("3", "", transparent, codeTok{"}", "textPrimary"})
		})
	})
}

func (m *Model) terminalSampleCard(title string, size func() int, current func() string) {
	fontAttr := func() s.Attr {
		return s.Of(s.Font(m.monoFontFamily(current())), s.FontSize(float32(size())), s.FontFeatures(terminalFontFeatures))
	}
	ui.Column().Label(title+" sample").Style(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(6), s.Radius(10),
		s.Background(m.tok("bgCanvas")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(fontSampleArrow).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("statusSuccess")))
			ui.Text(fontSampleHost).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("accentHoney")))
			ui.Text(fontSampleBranch).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textMuted")))
			ui.Text(fontSampleCommand).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textPrimary")))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fontSampleOK).Style(s.Dynamic(fontAttr), s.FontWeight(s.Semibold), s.TextColor(m.tok("statusSuccess")))
			ui.Text(fontSamplePkg).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textSecondary")))
			ui.Text(fontSampleDuration).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textMuted")))
		})
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(fontSamplePassed).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("statusSuccess")))
			ui.Text(fontSampleWarnings).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("accentHoney")))
			ui.Text(fontSampleFailed).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("textMuted")))
		})
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(fontSampleArrow).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("statusSuccess")))
			ui.Text(fontSampleHost).Style(s.Dynamic(fontAttr), s.TextColor(m.tok("accentHoney")))
			ui.Box().Style(s.Width(7), s.Height(14), s.Radius(1), s.Background(m.tok("textSecondary")))
		})
	})
}

// fontFamilyMenu draws the family picker of one text role: a field that
// searches the installed families and applies the one pressed.
// A system that reports no family keeps the plain field it always had,
// so the name of a family can still be typed.
func (m *Model) fontFamilyMenu(title, role string, field *ui.Signal[string], current func() string) {
	if len(systemFontFamilies()) == 0 {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(field).Placeholder(m.tDyn("Custom family name")).
				OnSubmit(func() { m.setFontFamily(role, field.Peek()) }).
				Label("Custom "+title+" family").Style(s.Grow(1), s.MinWidth(0))
			m.textButtonDyn(m.tDyn("Apply"), never, func() {
				m.setFontFamily(role, field.Peek())
			}).Label("Apply the custom " + title + " family")
		})
		return
	}
	m.settingsPicker(settingsPicker{
		label:       m.tf("Search %s fonts", m.t(title)),
		placeholder: m.tDyn("Search fonts"),
		empty:       "No installed font matches",
		options:     func(search string) []string { return fontChoices(role, search) },
		current:     current,
		apply: func(family string) {
			m.setFontFamily(role, family)
			field.Set("")
		},
	})
}

// settingsModelsPage holds WorkBee model selection (once), subscriptions and
// API keys.
func (m *Model) settingsModelsPage() {
	ui.Dynamic(func() {
		if m.registry.unsupported.Get() {
			m.settingsHint(unsupportedNotice)
		}
	})
	m.credentialNotice()
	m.settingsNotice()
	if m.sectionIs("WorkBee model") {
		m.settingsCard("WorkBee model selector", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					if current := m.registry.workbee.Get(); current != "" {
						return m.tf("WorkBee runs %s", current)
					}
					return m.t("No model selected yet")
				}).Style(m.bodyText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
				m.textButtonDyn(m.tDyn("Discover models"), never, func() {
					m.act(func() error {
						m.discoverModels()
						return nil
					})
				}).Label("Discover the models of every plan")
			})
			ui.Dynamic(func() {
				m.modelsSection()
			})
		})
		return
	}
	ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Text(m.tDyn("Subscriptions")).Style(m.uiText(14, s.Grow(1), s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
		m.textButtonDyn(m.tDyn("Link account"), never, func() { m.settingsNav.linking.Set(true) }).Label("Link account")
	})
	ui.Dynamic(func() {
		plans := m.subscriptionPlans()
		if len(plans) == 0 {
			m.settingsHint("No linked subscriptions")
		}
		m.plansSection(plans, "Subscription")
	})
	m.settingsHeading("API Keys")
	ui.Dynamic(func() {
		plans := m.apiKeyPlans()
		if len(plans) == 0 {
			m.settingsHint("No linked API keys")
		}
		m.plansSection(plans, "API key")
	})
	ui.DialogBase(m.settingsNav.linking, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Align(s.End), s.Justify(s.Center), s.Background(func() s.Color { return m.pal.Get().Rail.Alpha(0.54) }), s.Padding(16))
		panel.Label("Account editor").Style(s.Width(460), s.MaxWidth(s.Percent(96)), s.Height(s.Fill), s.MaxHeight(712), s.Padding(20), s.Gap(14), s.Radius(18), s.Background(m.tok("bgElevated")), m.panelShadow())
		ui.Row().Style(s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(m.tDyn("Link account")).Style(m.uiText(18, s.Grow(1), s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
			m.iconButton("close", "Close account editor", never, func() { m.settingsNav.linking.Set(false) }).Tooltip(m.tDyn("Close"))
		})
		ui.ScrollView().Label("Account editor body").Style(s.MinHeight(0), s.Grow(1), s.Basis(0)).Children(func() {
			ui.Column().Style(s.Gap(12)).Children(m.credentialForms)
		})
		m.settingsNotice()
	})
}

func (m *Model) credentialForms() {
	api := m.registry.useAPIKey
	ui.Row().Style(s.Padding(4, 0, 6, 0)).Children(func() {
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Credential mode").Style(
			s.Padding(3), s.Gap(4), s.Radius(cornerPill),
			s.Background(m.tok("bgActive")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			segment := func(title, label string, active func() bool, pick func()) {
				btn := asChoice(ui.Row(), active()).Label(label).Style(
					s.MinHeight(28), s.Padding(4, 14), s.Radius(cornerPill), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(func() s.Color {
						if active() {
							return m.pal.Get().Surface
						}
						return s.Transparent
					}),
					jellyButtonMotion(),
				).OnClick(pick)
				m.hoverFill(btn, cornerPill)
				btn.Children(func() {
					ui.Text(m.tDyn(title)).Style(
						m.uiText(13, s.SingleLine(true)),
						s.FontWeight(func() s.Weight {
							if active() {
								return s.Semibold
							}
							return s.Medium
						}),
						s.TextColor(func() s.Color {
							if active() {
								return m.pal.Get().Text
							}
							return m.pal.Get().TextSecondary
						}),
					)
				})
			}
			segment("Subscriptions", "Use subscription credentials", func() bool { return !api.Get() }, func() { api.Set(false) })
			segment("API Keys", "Use API key credentials", api.Get, func() { api.Set(true) })
		})
	})
	ui.Show(func() bool { return !api.Get() }, func() {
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
				ui.Row().Tooltip(m.tDyn("Pick the wire protocol your OpenKodo deployment serves (openai-responses recommended).")).Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, option := range openKodoProtocols {
						protocol := option
						m.textButton(protocol, func() bool { return openKodoProtocol(m.registry.subProtocol.Get()) == protocol }, func() {
							m.registry.subProtocol.Set(protocol)
						}).Label("Use the " + protocol + " protocol for OpenKodo")
					}
				})
			})
			ui.Text(m.tDyn("Base URL (optional)")).Style(m.uiText(12.5, s.FontWeight(s.Medium)), s.TextColor(m.tok("textSecondary")))
			ui.TextInput(m.registry.subBaseURL).Placeholder("https://api.example.com/v1").
				Label("Subscription base URL").Style(s.MinWidth(0), s.Radius(cornerControl))
			ui.Text(m.tDyn("Token")).Style(m.uiText(12.5, s.FontWeight(s.Medium)), s.TextColor(m.tok("textSecondary")))
			ui.TextInput(m.registry.subToken).Placeholder("sk-...").
				Password(true).Label("Subscription token").Style(s.MinWidth(0), s.Radius(cornerControl))
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				m.textButtonDyn(m.tDyn("Save subscription"), never, func() {
					m.act(func() error {
						m.importSubscription()
						return nil
					})
				}).Label("Save the subscription")
			})

		})
		m.settingsHeading("Subscription document")
		m.settingsCard("Subscription document", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(m.registry.document).Placeholder(m.tDyn("Paste a subscription JSON")).
					OnSubmit(func() {
						m.act(func() error {
							m.importSubscription()
							return nil
						})
					}).Label("Subscription document").Style(s.Grow(1), s.MinWidth(0), s.Radius(cornerControl))
				m.textButtonDyn(m.tDyn("Import document"), never, func() {
					m.act(func() error {
						m.importSubscription()
						return nil
					})
				}).Label("Import the subscription document")
			})
		})
	})
	ui.Show(api.Get, func() {
		m.settingsCard("API key form", func() {
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, vendor := range apiKeyVendors {
					id, title := vendor.ID, vendor.Title
					m.textButton(title, func() bool { return m.registry.keyVendor.Get() == id }, func() {
						m.registry.keyVendor.Set(id)
					}).Label("Use the " + title + " vendor")
				}
			})
			ui.Text(m.tDyn("Base URL (optional)")).Style(m.uiText(12.5, s.FontWeight(s.Medium)), s.TextColor(m.tok("textSecondary")))
			ui.TextInput(m.registry.keyBaseURL).Placeholder("https://api.example.com/v1").
				Label("API key base URL").Style(s.MinWidth(0), s.Radius(cornerControl))
			ui.Text(m.tDyn("API key")).Style(m.uiText(12.5, s.FontWeight(s.Medium)), s.TextColor(m.tok("textSecondary")))
			ui.TextInput(m.registry.apiKey).Placeholder("sk-...").
				Password(true).Label("API key").Style(s.MinWidth(0), s.Radius(cornerControl))
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				m.textButtonDyn(m.tDyn("Save API key"), never, func() {
					m.act(func() error {
						m.saveAPIKey()
						return nil
					})
				}).Label("Save the API key")
			})

		})
	})
}

// modelsSection lists the discovered models as one-click WorkBee choices.
func (m *Model) modelsSection() {
	models := m.registry.models.Get()
	if len(models) == 0 {
		m.settingsHint("No models discovered yet. Save a subscription or API key and discover models.")
		return
	}
	expanded := m.modelsExpanded.Get()
	current := m.registry.workbee.Get()
	visible := visibleModels(models, current, expanded)
	ui.Column().Role(ui.RoleRadioGroup).FocusGroup(ui.Vertical).Label("Models").Style(s.Gap(2)).Children(func() {
		for _, model := range visible {
			id := model.ID
			if id == "" {
				continue
			}
			title := model.Title()
			row := asChoice(ui.Row(), current == id).Label("Model "+id).Style(
				s.Padding(6, settingsInset), s.Margin(0, -settingsInset), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if m.registry.workbee.Get() == id {
						return m.pal.Get().Active
					}
					return s.Transparent
				}),
			).OnClick(func() { m.selectWorkBeeModel(id) })
			m.hoverFill(row, 0)
			row.Children(func() {
				ui.Text(title).Style(m.uiText(12, s.FontWeight(s.Regular), s.Grow(1), s.MinWidth(0), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
				ui.Text(id).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				ui.Text(m.t(authTypeLabel(model.ResolvedAuthType()))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				if model.PlanName != "" {
					ui.Text(model.PlanName).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
			})
		}
	})
	if len(models) > listPreviewLimit {
		label := m.tf("Show more (%d)", len(models)-len(visible))
		if expanded {
			label = m.t("Show less")
		}
		ui.Row().Style(s.Padding(4, 0, 0, 0)).Children(func() {
			m.textButton(label, never, func() {
				m.modelsExpanded.Set(!expanded)
			}).Label(showMoreButtonLabel("models", expanded))
		})
	}
}

// visibleModels returns the models to render: all when expanded, or the first
// listPreviewLimit items (always keeping the currently selected WorkBee model
// visible).
func visibleModels(models []daemonlink.SubscriptionModel, selectedID string, expanded bool) []daemonlink.SubscriptionModel {
	if expanded || len(models) <= listPreviewLimit {
		return models
	}
	visible := make([]daemonlink.SubscriptionModel, 0, listPreviewLimit)
	selectedIncluded := selectedID == ""
	for i := 0; i < listPreviewLimit; i++ {
		if models[i].ID == selectedID {
			selectedIncluded = true
		}
		visible = append(visible, models[i])
	}
	if !selectedIncluded {
		for _, model := range models[listPreviewLimit:] {
			if model.ID == selectedID {
				visible[listPreviewLimit-1] = model
				break
			}
		}
	}
	return visible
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
				ui.Text(m.t(authPolicyLabel(plan))).Tooltip(m.tDyn(authPolicyTooltip)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				if plan.CredentialPreview != "" {
					ui.Text(plan.CredentialPreview).Style(m.monoText(), s.TextColor(m.tok("textMuted")))
				}
				ui.Text(plan.Kind).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				if strings.ToLower(strings.TrimSpace(plan.Kind)) == "commandcode" {
					zdr := "ZDR off"
					action := "Turn ZDR on"
					if plan.ZDR {
						zdr = "ZDR on"
						action = "Turn ZDR off"
					}
					m.textButton(m.t(zdr), func() bool { return plan.ZDR }, func() { m.togglePlanZDR(plan) }).Label(action + " for " + id)
				}
				for _, option := range openKodoProtocolOptions(plan) {
					protocol := option
					m.textButton(protocol, func() bool { return plan.ResolvedProtocol() == protocol }, func() {
						m.setPlanProtocol(plan, protocol)
					}).Label("Use the " + protocol + " protocol for " + id)
				}
				m.textButton("Remove", never, func() { m.deleteSubscription(id) }).Label("Remove the " + id + " " + strings.ToLower(noun))
			})
			row.Label(noun + " " + id)
			if plan.CredentialState == daemonlink.CredentialNeedsReentry {
				m.reentryForm(plan)
			}
		}
	})
}

// authTypeLabel names a plan classification for a model row.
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

// settingsAgentsPage lists installed and known agents, agent handoff, accounts,
// registry search and custom agent registration.
func (m *Model) settingsAgentsPage() {
	ui.Dynamic(func() {
		if m.registry.unsupported.Get() {
			m.settingsHint(unsupportedNotice)
		}
	})
	ui.DynamicOn(func() bool { m.rev.Get(); return m.registryLink() != nil }, func(connected bool) {
		if !connected {
			m.serviceRow(m.t("Background service: "))
			m.settingsHint("Handing work between agents · Agent instructions · Swarm concurrency · Accounts")
			return
		}
		switch {
		case m.sectionIs("Agent list"):
			m.agentFilters()
			m.settingsCard("Agent inventory", func() {
				ui.Dynamic(func() { m.agentRows() })
			})
		case m.sectionIs("Handoffs"):
			m.settingsHeading("Handing work between agents")
			m.readDispatchSwitch()
			m.settingsCard("Handing work between agents", func() {
				ui.Dynamic(func() { m.dispatchSetting() })
			})
		case m.sectionIs("Agent instructions"):
			m.settingsHeading("Agent instructions")
			m.showPromptSettings()
			m.settingsCard("Agent instructions", func() {
				ui.Dynamic(func() { m.promptInstructionSection() })
			})
		case m.sectionIs("Swarm concurrency"):
			m.settingsHeading("Swarm concurrency")
			m.showSwarmQuota()
			m.settingsCard("Swarm concurrency", func() {
				ui.Dynamic(func() { m.swarmQuotaSection() })
			})
		case m.sectionIs("Accounts"):
			m.settingsHeading("Accounts")
			ui.Dynamic(func() { m.accountsSection() })
		}
	})
	if !m.sectionIs("Agent list") {
		return
	}
	m.settingsHeading("Agent registry")
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.registry.query).Placeholder(m.tDyn("Search the agent registry")).
			OnSubmit(func() {
				m.act(func() error {
					m.searchAgents()
					return nil
				})
			}).Label("Agent registry search").Style(s.Grow(1), s.MinWidth(0), s.Radius(cornerControl))
		m.textButton("Search", never, func() {
			m.act(func() error {
				m.searchAgents()
				return nil
			})
		}).Label("Search the agent registry")
	})
	m.settingsNotice()
	ui.Dynamic(func() { m.registryResults() })
	m.settingsHeading("Custom agent")
	m.settingsCard("Custom agent form", func() {
		ui.TextInput(m.registry.customID).Placeholder(m.tDyn("Agent id")).Label("Custom agent id").Style(s.MinWidth(0))
		ui.TextInput(m.registry.customCMD).Placeholder(m.tDyn("Command, for example my-agent")).Label("Custom agent command").Style(s.MinWidth(0))
		ui.TextInput(m.registry.customArg).Placeholder(m.tDyn("Arguments, for example --stdio")).Label("Custom agent arguments").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8)).Children(func() {
			m.textButton("Register agent", never, func() {
				m.act(func() error {
					m.registerCustomAgent()
					return nil
				})
			}).Label("Register custom agent")
		})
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
	q := strings.ToLower(strings.TrimSpace(m.settingsNav.agentQuery.Get()))
	f := m.settingsNav.filter.Get()
	agents = slices.DeleteFunc(agents, func(a daemonlink.ACPAgent) bool {
		return (f == "Installed" && !a.Installed) || (f == "Not installed" && a.Installed) || !strings.Contains(strings.ToLower(a.Title()+" "+a.ID), q)
	})
	if len(agents) == 0 {
		m.settingsHint("No matching agents")
		return
	}
	ui.Column().Children(func() {
		usedPrimary := false
		for _, agent := range agents {
			allowPrimary := !usedPrimary && m.agentStage(agent) == agentNeedsConnector
			if allowPrimary {
				usedPrimary = true
			}
			m.agentRow(agent, allowPrimary)
		}
	})
}

// agentBadge draws the installed or missing state of one agent.
func (m *Model) agentBadge(agent daemonlink.ACPAgent) {
	label := m.t("Not installed")
	color := "textMuted"
	if agent.Installed {
		label = m.t("Installed")
		color = "statusSuccess"
	}
	ui.Text(label).Style(m.metaText(), s.NoWrap(true), s.TextColor(m.tok(color)))
}

// registryResults lists the entries one agent registry search returned.
func (m *Model) registryResults() {
	results := m.registry.results.Get()
	if len(results) == 0 {
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		for _, entry := range results {
			ui.Row().Style(s.Padding(6, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(entry.Title()).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
						ui.Text(entry.ID).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
						if entry.Category != "" {
							ui.Text(entry.Category).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
						}
					})
					if entry.Description != "" {
						ui.Text(entry.Description).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					}
				})
				m.agentBadge(entry)
			})
		}
	})
}

// settingsIntegrationsPage holds plugins, Magpie Gateway and CC Switch.
func (m *Model) settingsIntegrationsPage() {
	switch {
	case m.sectionIs("Mobile Companion"):
		m.settingsHeading("Mobile Companion")
		m.settingsCard("Mobile companion", func() {
			ui.Dynamic(func() { m.mobileCompanionSection() })
		})
	case m.sectionIs("Plugins"):
		m.settingsHeading("Plugins")
		ui.Dynamic(func() {
			m.read()
			if m.mode == ModeLive {
				livePlugins := m.Snapshot().Plugins
				if len(livePlugins) == 0 {
					m.settingsHint("No plugins installed.")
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
	case m.sectionIs("Magpie Gateway"):
		m.settingsHeading("Magpie Gateway")
		m.settingsCard("Magpie gateway", func() {
			ui.Dynamic(func() { m.magpieStatusSection() })
		})
	case m.sectionIs("CC Switch"):
		m.settingsHeading("CC Switch")
		m.settingsCard("CC Switch", func() {
			ui.Dynamic(func() { m.ccswitchSection() })
		})
	}
}

// settingsResourcesPage holds the Resource efficiency panel: what honeycombd
// observes of this computer right now and the limits it throttles agents,
// embedded WorkBee sessions and shared MCP servers under.
func (m *Model) settingsResourcesPage() {
	m.settingsHeading("Resource efficiency")
	m.settingsCard("Resource efficiency", func() {
		ui.Dynamic(func() { m.resourceEfficiencySection() })
	})
}
