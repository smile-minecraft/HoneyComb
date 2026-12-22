package studio

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// onboardingView draws the setup wizard: four pages that walk a first run from
// starting honeycombd through subscriptions, agents and the appearance, and a
// footer that skips, steps back or moves on.
func (m *Model) onboardingView() {
	ui.Dialog(m.wizardOpen, func(panel ui.Element) {
		panel.Label("Setup wizard").Style(
			s.Width(660), s.MaxWidth(s.Percent(94)), s.Height(560), s.MaxHeight(s.Percent(90)),
			s.Padding(16), s.Gap(12), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			s.Shadow(s.BoxShadow{Y: 12, Blur: 34, Color: s.RGBA(0, 0, 0, 0.4)}),
		)
		m.wizardProgress()
		ui.ScrollView().Label("Setup wizard body").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() { m.wizardPage() })
		})
		m.wizardFooter()
	})
}

// OpenOnboarding opens the setup wizard: the first run of a clean install, the
// menu bar item, the settings panel and the command palette all reach it here.
func (m *Model) OpenOnboarding() {
	m.act(func() error {
		m.shell.OpenOnboarding()
		return nil
	})
}

// OpenOnboardingOnFirstRun opens the wizard when this install has never
// finished it, so a clean start always offers the four setup pages. The demo
// workspace is a showcase of finished work, so it opens without the wizard.
func (m *Model) OpenOnboardingOnFirstRun() {
	if m.mode == ModeDemo || m.shell.Onboarding().Completed() {
		return
	}
	m.OpenOnboarding()
}

// wizardSnapshot reads the wizard state the shell holds right now.
func (m *Model) wizardSnapshot() app.OnboardingSnapshot {
	m.rev.Get()
	return m.shell.Onboarding().Snapshot()
}

// wizardProgress draws the wizard's page indicator: a numbered row of the four
// pages with the current one marked.
func (m *Model) wizardProgress() {
	ui.Row().Label("Setup wizard progress").Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			snapshot := m.wizardSnapshot()
			for _, step := range snapshot.Steps {
				index, title, current, toured := step.Index, step.Title, step.Current, step.Toured
				badge := func() s.Color {
					switch {
					case current:
						return m.pal.Get().Honey
					case toured:
						return m.pal.Get().Success
					default:
						return m.pal.Get().Hairline
					}
				}
				row := ui.Row().Label("Wizard step "+title).Style(
					s.Padding(4, 8), s.Radius(cornerControl), s.Gap(6), s.Align(s.Center),
					s.Background(func() s.Color {
						if current {
							return m.pal.Get().Active
						}
						return s.Transparent
					}),
					s.Cursor(s.CursorPointer),
				).OnClick(func() {
					m.act(func() error {
						_, err := m.shell.Onboarding().GoTo(step.ID)
						return err
					})
				})
				row.Children(func() {
					ui.Row().Style(
						s.Width(16), s.Height(16), s.Radius(8), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
						s.Background(func() s.Color { return badge() }),
					).Children(func() {
						ui.Text(fmt.Sprintf("%d", index+1)).Style(
							m.uiText(10, s.FontWeight(s.Bold), s.NoWrap(true)),
							s.TextColor(func() s.Color {
								if current || toured {
									return m.pal.Get().Canvas
								}
								return m.pal.Get().TextSecondary
							}),
						)
					})
					ui.Text(title).Style(
						m.metaText(),
						s.TextColor(func() s.Color {
							if current {
								return m.pal.Get().Text
							}
							return m.pal.Get().TextSecondary
						}),
					)
				})
			}
		})
	})
}

// wizardPage draws the open page of the wizard.
func (m *Model) wizardPage() {
	snapshot := m.wizardSnapshot()
	if !snapshot.Open {
		return
	}
	ui.Column().Style(s.Gap(10), s.Padding(2)).Children(func() {
		switch snapshot.Step {
		case app.OnboardingStepServices:
			m.wizardServicesStep()
		case app.OnboardingStepSubscriptions:
			m.wizardSubscriptionsStep()
		case app.OnboardingStepAgents:
			m.wizardAgentsStep()
		case app.OnboardingStepAppearance:
			m.wizardAppearanceStep()
		}
	})
}

// wizardHeading draws one wizard page heading with its summary.
func (m *Model) wizardHeading(title, summary string) {
	ui.Text(title).Style(m.uiText(16, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
	ui.Text(summary).Style(m.uiText(12, s.SingleLine(false)), s.TextColor(m.tok("textSecondary")))
}

// wizardServicesStep reports the honeycombd start state, the data directory and
// the background behaviour, with the button that starts the daemon.
func (m *Model) wizardServicesStep() {
	m.wizardHeading("Local services", "HoneyComb Studio starts honeycombd for you. When it is not running, Studio opens an empty workspace instead of inventing one.")
	m.settingsCard("honeycombd", func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			state := m.ServiceState()
			ui.Box().Style(s.Width(9), s.Height(9), s.Radius(5), s.NoShrink(true),
				s.Background(m.tok(serviceToken(state))))
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("Service: "+state).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
				ui.Text(m.ServiceDetail()).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			})
			if m.CanStartDaemon() && state != serviceStarting {
				m.textButton("Retry Start Daemon", func() bool { return false }, func() {
					m.retryDaemon()
				}).Label("Retry starting honeycombd")
			}
		})
		ui.Text("Data directory: "+m.displayDataDir()).Style(m.monoText(), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary"))).TooltipTruncated()
		if binary := m.DaemonBinary(); binary != "" {
			ui.Text("Executable: "+binary).Style(m.monoText(), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
		} else {
			m.settingsHint("No honeycombd executable was found next to Studio, in HONEYCOMBD_BIN or on PATH. Install honeycombd, then press Retry Start Daemon.")
		}
	})
	m.settingsCard("Background running", func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("Stay in the menu bar when the window closes").Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
				m.settingsHint("Closing the window hides it and keeps honeycombd running; Quit from the menu bar ends both.")
			})
			m.textButton("Background run", func() bool { return m.read().Settings().BackgroundRun() }, func() {
				m.act(func() error {
					_, err := m.shell.SetBackgroundRun(!m.shell.Settings().BackgroundRun())
					return err
				})
			}).Label("Toggle background running")
		})
	})
}

// serviceToken maps a service state onto the palette token that colours it.
func serviceToken(state string) string {
	switch state {
	case serviceConnected:
		return "statusSuccess"
	case serviceStarting:
		return "statusReview"
	default:
		return "signalRed"
	}
}

// displayDataDir is the data directory the Services page shows.
func (m *Model) displayDataDir() string {
	if dir := strings.TrimSpace(m.DataDir()); dir != "" {
		return dir
	}
	return "not set"
}

// wizardSubscriptionsStep offers the subscription import form, the API key
// form and the WorkBee model picker.
func (m *Model) wizardSubscriptionsStep() {
	m.wizardHeading("Plans and models", "Import a subscription or save an API key, discover its models, then choose the one WorkBee runs with.")
	m.settingsHeading("Subscriptions")
	m.settingsCard("Import a subscription", func() {
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, vendor := range subscriptionVendors {
				id, title := vendor.ID, vendor.Title
				m.textButton(title, func() bool { return m.registry.subVendor.Get() == id }, func() {
					m.registry.subVendor.Set(id)
				}).Label("Use the " + title + " vendor")
			}
		})
		ui.TextInput(m.registry.subBaseURL).Placeholder("Base URL (blank uses the vendor default)").
			Label("Subscription base URL").Style(s.MinWidth(0))
		ui.TextInput(m.registry.subToken).Placeholder("Token").Label("Subscription token").Style(s.MinWidth(0))
		ui.TextInput(m.registry.document).Placeholder("Or paste a subscription JSON").
			OnSubmit(func() {
				m.act(func() error {
					m.importSubscription()
					return nil
				})
			}).Label("Subscription document").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8)).Children(func() {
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
	})
	m.settingsHeading("API Keys")
	m.settingsCard("Save an API key", func() {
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
		ui.TextInput(m.registry.apiKey).Placeholder("API key").Label("API key").Style(s.MinWidth(0))
		ui.Row().Style(s.Gap(8)).Children(func() {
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
			}).Label("Discover models for the API key")
		})
		m.settingsHint("Magpie is an API gateway: pick it, then enter the gateway base URL and the key it issued. Every API key is stored under its own plan id.")
	})
	m.settingsNotice()
	m.settingsCard("WorkBee model", func() {
		current := m.registry.workbee.Get()
		label := "No model selected yet"
		if current != "" {
			label = "WorkBee runs " + current
		}
		ui.Text(label).Style(m.bodyText(), s.TextColor(m.tok("textPrimary")))
		m.modelsSection()
	})
}

// wizardAgentsStep shows the mainstream agent inventory, the ACP registry
// search and the custom agent form.
func (m *Model) wizardAgentsStep() {
	m.wizardHeading("Agents", "HoneyComb detects the eight mainstream agents, searches the ACP registry and accepts any ACP server of your own.")
	m.settingsCard("Detected agents", func() {
		m.agentRows()
	})
	m.settingsCard("ACP registry", func() {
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
		m.registryResults()
	})
	m.settingsCard("Custom ACP agent", func() {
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
	})
}

// wizardAppearanceStep offers the theme, the interface zoom, the three font
// roles and the background running switch.
func (m *Model) wizardAppearanceStep() {
	m.wizardHeading("Appearance", "Pick a theme, set the interface zoom and tune the interface, code and terminal fonts. Everything applies at once.")
	m.settingsCard("Theme", func() {
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, option := range m.read().Settings().Themes() {
				id := option.ID
				m.textButton(option.Name, func() bool { return m.read().Themes().Active().ID == id }, func() {
					m.act(func() error {
						_, err := m.shell.SelectTheme(id)
						return err
					})
				}).Label("Use the " + option.Name + " theme")
			}
		})
	})
	m.settingsCard("Interface zoom", func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton("Zoom out", func() bool { return false }, func() { m.adjustZoom(-1) }).Label("Zoom out")
			ui.Text(func() string { return fmt.Sprintf("%d%%", int(m.appearance().UIScale*100+0.5)) }).Style(
				m.uiText(13, s.FontWeight(s.Semibold), s.MinWidth(52), s.Justify(s.Center)), s.TextColor(m.tok("textPrimary")))
			m.textButton("Zoom in", func() bool { return false }, func() { m.adjustZoom(1) }).Label("Zoom in")
			m.textButton("Reset", func() bool { return false }, func() {
				m.act(func() error {
					_, err := m.shell.ZoomReset()
					return err
				})
			}).Label("Reset the interface zoom")
		})
	})
	m.settingsCard("Fonts", func() {
		m.fontQuickRow("Interface", app.FontRoleUI, func() string { return m.appearance().UIFontFamily })
		m.fontQuickRow("Code", app.FontRoleCode, func() string { return m.appearance().CodeFontFamily })
		m.fontQuickRow("Terminal", app.FontRoleTerminal, func() string { return m.appearance().TerminalFontFamily })
	})
}

// fontQuickRow draws one font role's preset choices for the wizard.
func (m *Model) fontQuickRow(title, role string, current func() string) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		ui.Text(title).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, option := range m.shell.Settings().FontPresets() {
				if option.Role != role {
					continue
				}
				family := option.Family
				m.textButton(option.Label, func() bool { return current() == family }, func() {
					m.setFontFamily(role, family)
				}).Label("Use " + option.Label + " for " + title)
			}
		})
	})
}

// wizardFooter draws the wizard's Skip, Back and Next or Finish buttons.
func (m *Model) wizardFooter() {
	ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			snapshot := m.wizardSnapshot()
			m.textButton("Skip", func() bool { return false }, func() {
				m.act(func() error {
					m.shell.SkipOnboarding()
					return nil
				})
			}).Label("Skip the setup wizard")
			ui.Box().Style(s.Grow(1))
			if snapshot.Index > 0 {
				m.textButton("Back", func() bool { return false }, func() {
					m.act(func() error {
						m.shell.Onboarding().Prev()
						return nil
					})
				}).Label("Back to the previous step")
			}
			label := "Next"
			if snapshot.Index >= snapshot.Total-1 {
				label = "Finish Setup"
			}
			m.textButton(label, func() bool { return false }, func() {
				m.act(func() error {
					m.shell.Onboarding().Next()
					return nil
				})
			}).Label(label)
		})
	})
}
