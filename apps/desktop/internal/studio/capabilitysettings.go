package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// capabilityPageNotices draws what both capability pages say before their own
// controls: the notice of an older background service that cannot serve the
// control plane, and the answer of the last action.
func (m *Model) capabilityPageNotices() {
	ui.Dynamic(func() {
		m.capabilities.rev.Get()
		if m.capabilities.unsupported {
			m.settingsHint(capabilityUnsupportedNotice)
		}
	})
	ui.Text(m.capabilities.notice).Hidden(func() bool { return m.capabilities.notice.Get() == "" }).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
	)
}

// settingsMCPPage holds the MCP servers the background service manages, the
// search that narrows them, the form that writes one and the masked import of
// the configuration another AI tool wrote. The import stays collapsed until the
// heading button opens it, so the server list keeps the page.
func (m *Model) settingsMCPPage() {
	m.capabilityPageNotices()
	ui.TextInput(m.capabilities.mcpFilter).Label("Search MCP servers").Placeholder(m.tDyn("Search MCP servers")).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(36), s.Radius(cornerControl))
	m.catalogHeading("MCP servers",
		catalogHeadingAction{
			icon:    "folder",
			text:    m.importToggleText(m.capabilities.mcpImport),
			label:   "Import MCP servers from other tools",
			onClick: m.toggleMCPImport,
		},
		catalogHeadingAction{icon: "plus", text: m.tDyn("Add MCP server"), label: "Add an MCP server", onClick: m.startMCPServerForm},
	)
	ui.Dynamic(func() {
		m.capabilities.rev.Get()
		if !m.capabilities.mcpImport.open {
			return
		}
		m.capabilityImportView(m.capabilities.mcpImport)
	})
	m.settingsCard("MCP servers", func() {
		ui.Dynamic(func() { m.mcpServersSection() })
	})
}

// settingsSkillsPage holds the canonical skill catalog and the folders the
// catalog scans, with the sync that projects the skills onto the isolated
// accounts. The pill switch at the top keeps the catalog on a view of its own.
func (m *Model) settingsSkillsPage() {
	m.capabilityPageNotices()
	m.skillsSubTabRow()
	ui.Dynamic(func() {
		m.capabilities.rev.Get()
		if m.capabilities.skillsSubTab.Get() == skillsSubTabSourcesSync {
			m.skillSourcesSyncView()
			return
		}
		m.skillsCatalogView()
	})
}

// skillsSubTabRow draws the pill switch between the skill catalog and the
// sources and sync view.
func (m *Model) skillsSubTabRow() {
	ui.Dynamic(func() {
		showing := m.capabilities.skillsSubTab.Get()
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Skills view").Style(
			s.Align(s.Start), s.Padding(3), s.Gap(2), s.Radius(cornerPill), m.jellyPillTrack(),
		).Children(func() {
			for _, tab := range []struct{ ID, Text, Label string }{
				{ID: skillsSubTabCatalog, Text: "Catalog", Label: "Show the Skills catalog"},
				{ID: skillsSubTabSourcesSync, Text: "Sources & Sync", Label: "Show skill sources and sync"},
			} {
				id, text, label := tab.ID, tab.Text, tab.Label
				btn := asChoice(ui.Row(), showing == id).Label(label).Style(
					s.Height(26), s.Padding(0, 12), s.Align(s.Center), s.Radius(cornerPill), s.Cursor(s.CursorPointer), jellyButtonMotion(),
				).OnClick(func() { m.setSkillsSubTab(id) })
				ink := "textMuted"
				if showing == id {
					btn.Style(s.Background(m.tok("bgElevated")), m.jellyChipShadow())
					ink = "textPrimary"
				} else {
					m.hoverFill(btn, 12)
				}
				btn.Children(func() {
					ui.Text(m.tDyn(text)).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok(ink)))
				})
			}
		})
	})
}

// skillsCatalogView holds the search that narrows the catalog, the heading that
// opens the skill import and the canonical skills themselves.
func (m *Model) skillsCatalogView() {
	ui.TextInput(m.capabilities.skillFilter).Label("Search skills").Placeholder(m.tDyn("Search skills")).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(36), s.Radius(cornerControl))
	m.catalogHeading("Skills",
		catalogHeadingAction{
			icon:    "folder",
			text:    m.importToggleText(m.capabilities.skillImport),
			label:   "Import skills from other tools",
			onClick: m.toggleSkillImport,
		},
		catalogHeadingAction{icon: "plus", text: m.tDyn("Add skill"), label: "Add a canonical skill", onClick: m.startSkillForm},
	)
	if m.capabilities.skillImport.open {
		m.capabilityImportView(m.capabilities.skillImport)
	}
	m.settingsCard("Skills", func() {
		ui.Dynamic(func() { m.skillsSection() })
	})
}

// skillSourcesSyncView holds the two blocks the Sources & Sync view is made of:
// the external folders the catalog scans, and the projection of the skills onto
// the isolated accounts.
func (m *Model) skillSourcesSyncView() {
	m.settingsHeading("Skill sources")
	m.settingsCard("Skill sources", func() {
		ui.Dynamic(func() { m.skillSourcesSection() })
	})
	m.settingsHeading("Skill sync")
	m.settingsCard("Skill sync", func() {
		ui.Dynamic(func() { m.skillSyncSection() })
	})
}

// importToggleText words the heading button of an import wizard, so it says what
// the next press does.
func (m *Model) importToggleText(state *capabilityImportState) func() string {
	return func() string {
		m.capabilities.rev.Get()
		if state.open {
			return m.t("Close import")
		}
		return m.t("Import from other tools")
	}
}

// mcpServersSection lists the managed MCP servers with their connection pool
// health, their tool exposure and the controls that test, edit and remove them.
func (m *Model) mcpServersSection() {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		return
	}
	snapshot := m.capabilities.snapshot.Get()
	switch {
	case !m.capabilities.loaded:
		m.settingsHint("The MCP servers show here once the background service runs.")
	case len(snapshot.Servers) == 0:
		m.settingsHint("No MCP server yet. Add one here, or import the configuration of another tool.")
	}
	if len(snapshot.Servers) > 0 {
		m.catalogList(m.capabilities.mcpFilter, func(query string) int {
			count := 0
			for _, server := range snapshot.Servers {
				if !strings.Contains(strings.ToLower(server.ID+" "+server.DisplayName+" "+server.Transport()), query) {
					continue
				}
				m.mcpServerRow(server)
				count++
			}
			return count
		})
	}
}

// catalogHeadingAction is one button of a catalog heading row: the icon it
// shows, the words it draws, the name assistive technology reads and what a
// press does.
type catalogHeadingAction struct {
	icon    string
	text    func() string
	label   string
	onClick func()
}

// catalogHeading draws the title of a catalog section with the buttons that act
// on it along the right edge.
func (m *Model) catalogHeading(title string, actions ...catalogHeadingAction) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		ui.Text(m.tDyn(title)).Style(m.uiText(14, s.FontWeight(s.Semibold)), s.NoShrink(true), s.TextColor(m.tok("textPrimary")))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			for _, action := range actions {
				btn := asButton(ui.Row()).Label(action.label).Tooltip(m.tDyn(action.label)).Style(
					s.MinHeight(30), s.Padding(4, 12), s.Gap(6), s.Radius(cornerPill), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.06) }),
					jellyButtonMotion(),
				).OnClick(action.onClick)
				m.hoverFill(btn, 15)
				btn.Children(func() {
					m.iconView(action.icon, 14, "accentHoney")
					ui.Text(action.text).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
				})
			}
		})
	})
}

// Only the rows depend on the filter. Editors retain focus and unsaved values.
func (m *Model) catalogList(filter *ui.Signal[string], build func(string) int) {
	ui.Dynamic(func() {
		query := strings.ToLower(strings.TrimSpace(filter.Get()))
		ui.Column().Style(s.Width(s.Fill), s.Radius(cornerCard), s.Overflow(s.Clip), s.Background(m.tok("bgSurface")), m.jellyCardShadow()).Children(func() {
			if build(query) == 0 {
				ui.Text(m.t("No matches")).Style(m.metaText(), s.Padding(14), s.TextColor(m.tok("textMuted")))
			}
		})
	})
}

func (m *Model) catalogIcon(icon string) {
	ui.Box().Style(s.Width(36), s.Height(36), s.Radius(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(m.tok("bgElevated"))).Children(func() {
		m.iconView(icon, 20, "textSecondary")
	})
}

func (m *Model) catalogAction(icon, label, tip string, action func()) {
	m.iconButton(icon, label, never, action).Tooltip(m.tDyn(tip))
}

func (m *Model) catalogSwitch(label string, on bool, action func()) {
	side, fill, ink := s.Start, "borderHairline", "textSecondary"
	if on {
		side, fill, ink = s.End, "accentHoney", "bgCanvas"
	}
	asSwitch(asButton(ui.Row()), func() bool { return on }).Label(label).Style(
		s.Width(42), s.Height(28), s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer), jellyButtonMotion(),
	).OnClick(action).Children(func() {
		ui.Row().Style(s.Width(42), s.Height(24), s.Radius(12), s.Background(m.tok(fill)), s.Padding(3), s.Justify(side), ui.Animate(jellySpring)).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18), s.Radius(9), s.Background(m.tok(ink)))
		})
	})
}

func (m *Model) catalogRow(label string, content func()) {
	ui.Row().Label(label).Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Padding(12, 14), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(content)
}

func (m *Model) catalogMeta(text string) {
	ui.Text(text).Style(m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
}

func (m *Model) mcpServerRow(server daemonlink.ManagedMCPServerView) {
	id := server.ID
	m.catalogRow("MCP server "+id, func() {
		icon := "terminal"
		if server.Transport() == daemonlink.MCPTransportHTTP {
			icon = "browser"
		}
		m.catalogIcon(icon)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
				ui.Text(mcpServerTitle(server)).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))).TooltipTruncated()
				token := mcpHealthToken(server.Health)
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(m.tok(token)))
				ui.Text(m.t(mcpHealthLabel(server.Health))).Tooltip(m.tDyn("Connection pool health of this MCP server.")).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok(token)))
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				if mcpServerTitle(server) != id {
					m.catalogMeta(id)
				}
				m.catalogMeta(server.Transport())
				m.catalogMeta(m.tf("%d tools", server.ToolCount))
				if server.ReadOnly {
					m.catalogMeta(m.t("Read-only"))
				}
			})
			if answer := m.capabilities.tests[id]; answer != "" {
				ui.Text(answer).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			}
			if server.Error != "" {
				ui.Text(server.Error).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			}
		})
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Tool exposure of "+id).Style(s.Align(s.Center), s.Padding(3), s.Gap(2), s.Radius(cornerPill), m.jellyPillTrack()).Children(func() {
			for _, mode := range daemonlink.MCPExposureValues() {
				active := capabilityExposure(server.Exposure) == mode
				btn := asChoice(ui.Row(), active).Label("Expose the "+id+" tools as "+exposureLabel(mode)).Style(s.Height(24), s.Padding(0, 9), s.Align(s.Center), s.Radius(cornerPill), s.Cursor(s.CursorPointer), jellyButtonMotion()).OnClick(func() { m.setMCPExposure(server, mode) })
				ink := "textMuted"
				if active {
					btn.Style(s.Background(m.tok("bgElevated")), m.jellyChipShadow())
					ink = "textPrimary"
				} else {
					m.hoverFill(btn, 12)
				}
				btn.Children(func() {
					ui.Text(m.t(exposureLabel(mode))).Style(m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok(ink)))
				})
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			m.catalogAction("reload", "Test the "+id+" MCP server", "Test", func() { m.testMCPServer(id) })
			m.catalogAction("editor", "Edit the "+id+" MCP server", "Edit", func() { m.editMCPServer(server) })
			m.catalogAction("trash", "Remove the "+id+" MCP server", "Remove", func() { m.removeMCPServer(id) })
		})
		m.catalogSwitch("Turn the "+id+" MCP server on or off", server.Enabled, func() { m.setMCPServerEnabled(server, !server.Enabled) })
	})
}

// mcpServerFormView draws the add or edit form of one MCP server inside the
// right-hand drawer of the settings window, so the server list stays on screen
// behind it. A secret is write only: the form shows the key names the daemon
// holds and a mark to forget one, and never a stored value.
func (m *Model) mcpServerFormView() {
	form := m.capabilities.mcp
	if !form.open {
		return
	}
	ui.Column().Label("MCP server form").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text(func() string {
			if form.editing {
				return m.t("Edit the MCP server")
			}
			return m.t("New MCP server")
		}).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.TextInput(form.id).Placeholder(m.tDyn("Server id")).Label("MCP server id").Style(s.MinWidth(0))
		ui.TextInput(form.displayName).Placeholder(m.tDyn("Display name (optional)")).Label("MCP server display name").Style(s.MinWidth(0))
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("MCP server transport").Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, transport := range daemonlink.MCPTransports() {
				option := transport
				m.textButtonDyn(func() string { return option }, func() bool {
					return form.transport.Get() == option
				}, func() {
					form.transport.Set(option)
				}).Label("Use the " + option + " transport")
			}
		})
		ui.Dynamic(func() {
			if form.transport.Get() == daemonlink.MCPTransportHTTP {
				ui.TextInput(form.url).Placeholder(m.tDyn("Streamable HTTP URL")).Label("MCP server URL").Style(s.MinWidth(0))
				return
			}
			ui.TextInput(form.command).Placeholder(m.tDyn("Command")).Label("MCP server command").Style(s.MinWidth(0))
			ui.TextInput(form.args).Placeholder(m.tDyn("Arguments, space separated")).Label("MCP server arguments").Style(s.MinWidth(0))
		})
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("MCP server tool exposure").Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, mode := range daemonlink.MCPExposureValues() {
				exposure := mode
				m.textButtonDyn(func() string { return m.t(exposureLabel(exposure)) }, func() bool {
					return capabilityExposure(form.exposure.Get()) == exposure
				}, func() {
					form.exposure.Set(exposure)
				}).Label("Expose the tools as " + exposureLabel(exposure))
			}
		})
		ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Checkbox(form.enabled, m.t("Enabled"))
			ui.Checkbox(form.readOnly, m.t("Read-only"))
		})
		m.capabilityTextArea(form.env, "MCP server environment", "KEY=VALUE per line, plain values only")
		m.capabilityTextArea(form.headers, "MCP server headers", "Key: value per line, plain values only")
		m.capabilityTextArea(form.secretEnv, "MCP server secret environment", "KEY=VALUE per line, stored in the secret store")
		m.capabilityTextArea(form.secretHeaders, "MCP server secret headers", "Key: value per line, stored in the secret store")
		ui.TextInput(form.scopes).Placeholder(m.tDyn("Scopes, comma separated")).Label("MCP server scopes").Style(s.MinWidth(0))
		m.mcpStoredSecretsView("Stored secret environment keys", form.storedSecretEnv, form.clearSecretEnv, true)
		m.mcpStoredSecretsView("Stored secret header keys", form.storedSecretHeaders, form.clearSecretHeaders, false)
		ui.Text(form.problem).Hidden(func() bool { return form.problem == "" }).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("Save"), never, func() { m.saveMCPServerForm() }).Label("Save the MCP server")
			m.textButtonDyn(m.tDyn("Cancel"), never, func() { m.closeMCPServerForm() }).Label("Cancel editing the MCP server")
		})
	})
}

// capabilityTextArea draws one multi-line field of the Capabilities page.
func (m *Model) capabilityTextArea(field *ui.Signal[string], label, placeholder string) {
	ui.Column().Label(label).Style(s.Gap(2)).Children(func() {
		ui.Text(m.t(label)).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
		ui.TextArea(field).Lines(2, 4).Label(label).Placeholder(m.tDyn(placeholder)).Style(
			m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.Radius(6),
		)
	})
}

// mcpStoredSecretsView lists the key names the daemon holds a secret under for
// the server being edited, each with the mark that forgets it. The value of a
// stored secret is never shown, nor read back.
func (m *Model) mcpStoredSecretsView(title string, keys []string, marks map[string]bool, env bool) {
	if len(keys) == 0 {
		return
	}
	ui.Column().Label(title).Style(s.Gap(2)).Children(func() {
		ui.Text(m.t(title)).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
		for _, key := range keys {
			name := key
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(name).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textPrimary")))
				ui.Text(m.t("Stored")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				m.textButtonDyn(func() string {
					if marks[name] {
						return m.t("Keep")
					}
					return m.t("Clear")
				}, func() bool { return marks[name] }, func() {
					m.toggleClearSecret(name, env)
				}).Label("Forget the stored secret " + name)
			})
		}
	})
}

// skillsSection lists the canonical skills of the catalog with the controls that
// write, edit and remove one.
func (m *Model) skillsSection() {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		return
	}
	snapshot := m.capabilities.snapshot.Get()
	switch {
	case !m.capabilities.loaded:
		m.settingsHint("The skills show here once the background service runs.")
	case len(snapshot.Skills) == 0:
		m.settingsHint("No skill in the catalog yet. Write one here, or add a folder that holds SKILL.md files.")
	}
	if len(snapshot.Skills) > 0 {
		m.catalogList(m.capabilities.skillFilter, func(query string) int {
			count := 0
			for _, skill := range snapshot.Skills {
				if !strings.Contains(strings.ToLower(skill.Name+" "+skill.Description+" "+skill.Layer), query) {
					continue
				}
				m.skillRow(skill)
				count++
			}
			return count
		})
	}
}

// skillSourcesSection lists the external folders the catalog scans, each with the
// switch that turns it on or off and the mark that removes it, and the field
// that adds another folder.
func (m *Model) skillSourcesSection() {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		return
	}
	snapshot := m.capabilities.snapshot.Get()
	m.settingsHint("The catalog scans these folders in order. A folder outside the canonical one is read only.")
	for _, source := range snapshot.SkillSources {
		path := source.Path
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0)).Children(func() {
			ui.Text(path).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
			if source.Label != "" {
				ui.Text(source.Label).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
			m.catalogAction("close", "Remove the skill source "+path, "Remove", func() { m.removeSkillSource(path) })
			m.catalogSwitch("Turn the skill source "+path+" on or off", source.Enabled, func() { m.toggleSkillSource(path) })
		})
	}
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.capabilities.sourcePath).Placeholder(m.tDyn("Folder of a skill source")).Label("Skill source folder").Style(s.Grow(1), s.MinWidth(0))
		m.textButtonDyn(m.tDyn("Add source"), never, func() { m.addSkillSource() }).Label("Add the skill source folder")
	})
}

// skillRow draws one canonical skill: what it is, how large its body is and
// what the person can do to it.
func (m *Model) skillRow(skill daemonlink.SkillSummary) {
	name := skill.Name
	m.catalogRow("Skill "+name, func() {
		m.catalogIcon("capabilities")
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Text(name).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))).TooltipTruncated()
				if skill.Layer != "" {
					m.catalogMeta(skill.Layer)
				}
				if skill.Disabled {
					ui.Text(m.t("Disabled")).Style(m.metaText(), s.TextColor(m.tok("statusReview")))
				}
			})
			if description := strings.TrimSpace(skill.Description); description != "" {
				m.catalogMeta(description)
			}
		})
		ui.Column().Style(s.Align(s.End), s.Gap(3)).Children(func() {
			m.catalogMeta(m.tf("%d tokens", skill.BodyTokens))
			if skill.LazyLoad {
				m.catalogMeta(m.t("Lazy load"))
			}
		})
		ui.Row().Style(s.NoShrink(true)).Children(func() {
			m.catalogAction("editor", "Edit the "+name+" skill", "Edit", func() { m.editSkill(name) })
			m.catalogAction("close", "Remove the "+name+" skill", "Remove", func() { m.removeSkill(name) })
		})
	})
}

// skillFormView draws the add or edit form of one canonical skill inside the
// right-hand drawer of the settings window, so the catalog stays on screen
// behind it.
func (m *Model) skillFormView() {
	form := m.capabilities.skill
	if !form.open {
		return
	}
	ui.Column().Label("Skill form").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text(func() string {
			if form.editing {
				return m.t("Edit the skill")
			}
			return m.t("New skill")
		}).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.TextInput(form.name).Placeholder(m.tDyn("Skill name")).Label("Skill name").Style(s.MinWidth(0))
		ui.TextInput(form.description).Placeholder(m.tDyn("Description")).Label("Skill description").Style(s.MinWidth(0))
		m.capabilityTextArea(form.content, "Skill body", "The markdown body of the skill")
		ui.TextInput(form.triggers).Placeholder(m.tDyn("Triggers, comma separated")).Label("Skill triggers").Style(s.MinWidth(0))
		ui.TextInput(form.stackTags).Placeholder(m.tDyn("Stack tags, comma separated")).Label("Skill stack tags").Style(s.MinWidth(0))
		ui.TextInput(form.roles).Placeholder(m.tDyn("Roles, comma separated")).Label("Skill roles").Style(s.MinWidth(0))
		ui.Checkbox(form.disabled, m.t("Disabled"))
		ui.Text(form.problem).Hidden(func() bool { return form.problem == "" }).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
		)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("Save"), never, func() { m.saveSkillForm() }).Label("Save the skill")
			m.textButtonDyn(m.tDyn("Cancel"), never, func() { m.closeSkillForm() }).Label("Cancel editing the skill")
		})
	})
}

// skillSyncSection shows how the canonical skills reach the isolated accounts,
// which mechanism each platform uses and what every account holds now, with the
// control that projects the catalog again.
func (m *Model) skillSyncSection() {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		return
	}
	snapshot := m.capabilities.snapshot.Get()
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
		m.textButtonDyn(m.tDyn("Sync"), never, func() { m.syncSkills(false) }).Label("Sync the canonical skills onto the accounts")
		m.textButtonDyn(m.tDyn("Force sync"), never, func() { m.syncSkills(true) }).Label("Project every skill again, even where the digest matches")
	})
	if mode := skillSyncMechanismLabel(snapshot.PlacementMode); mode != "" {
		m.settingsHint(m.tf("This platform projects skills with %s.", mode))
	}
	if snapshot.ProtectCanonicalReadOnly {
		m.settingsHint("The canonical skill folder is never written by an agent.")
	}
	if len(snapshot.AccountSync) == 0 {
		m.settingsHint("No account has been projected yet. Sync to project the catalog onto every isolated account.")
		return
	}
	for _, account := range snapshot.AccountSync {
		m.skillSyncAccountRow(account)
	}
}

// skillSyncAccountRow draws the projection state of one isolated account.
func (m *Model) skillSyncAccountRow(account daemonlink.SkillSyncAccountStatus) {
	name := strings.TrimSpace(account.AccountName)
	if name == "" {
		name = account.AccountID
	}
	ui.Column().Label("Skill sync of "+name).Style(s.Gap(2), s.Padding(4, 0)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Text(name).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
			ui.Text(m.t(skillSyncStatusLabel(account.Status))).Style(
				m.metaText(), s.NoShrink(true), s.TextColor(m.tok(skillSyncStatusToken(account.Status))),
			)
			if mechanism := skillSyncMechanismLabel(account.Mechanism); mechanism != "" {
				ui.Text(m.t(mechanism)).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
			ui.Text(m.tf("%d skills", len(account.Items))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			if account.Agent != "" {
				ui.Text(account.Agent).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
		})
		if account.Error != "" {
			ui.Text(account.Error).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
		for _, item := range account.Items {
			if item.Status == daemonlink.SkillSyncStatusSynced && item.Error == "" {
				continue
			}
			line := item.Skill + "  -  " + m.t(skillSyncStatusLabel(item.Status))
			if item.Error != "" {
				line += ": " + item.Error
			}
			ui.Text(line).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok(skillSyncStatusToken(item.Status))))
		}
	})
}

// capabilityImportCopy is the plain wording of one import wizard: what it
// copies, and what it never touches.
type capabilityImportCopy struct {
	intro       string
	pathLabel   string
	placeholder string
}

// importCopy words the import wizard of one kind.
func importCopy(kind string) capabilityImportCopy {
	if kind == daemonlink.CapabilityImportKindSkill {
		return capabilityImportCopy{
			intro:       "Copy existing SKILL.md folders from another AI tool into HoneyComb. Original folders are never modified.",
			pathLabel:   "Custom skill folder path",
			placeholder: "Folder that holds SKILL.md files",
		}
	}
	return capabilityImportCopy{
		intro:       "Copy existing MCP servers from another AI tool into HoneyComb. Secrets are masked before saving to the secret store, and original files are never modified.",
		pathLabel:   "Custom config file path",
		placeholder: "Configuration file of another AI tool",
	}
}

// importPresetRow draws the shortcut buttons of one import wizard: the config
// files and skill folders another AI tool already keeps under the home folder.
// One press resolves the path, lists it and previews it, so a person never has
// to type a path the other tool already knows.
func (m *Model) importPresetRow(state *capabilityImportState) {
	presets := importPresetsForKind(state.kind)
	if len(presets) == 0 {
		return
	}
	ui.Row().Label("Import shortcuts").Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		for _, preset := range presets {
			shortcut := preset
			m.textButtonDyn(m.tDyn(shortcut.Label), never, func() {
				m.importFromPreset(state, shortcut)
			}).Label("Scan " + shortcut.Label + " for " + importKindNoun(shortcut.Kind))
		}
	})
}

// capabilityImportView is the masked import wizard of one page: the source
// locations, the preview with every secret masked, the conflict strategy and the
// answer of the apply. It draws the candidates of its own kind alone.
func (m *Model) capabilityImportView(state *capabilityImportState) {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		return
	}
	words := importCopy(state.kind)
	ui.Column().Label("Import from other tools").Style(s.Gap(8), s.Padding(12), s.Radius(cornerCard), s.Background(m.tok("bgSurface")), m.jellyCardShadow()).Children(func() {
		m.settingsHint(words.intro)
		m.importPresetRow(state)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(state.path).Placeholder(m.tDyn(words.placeholder)).Label(words.pathLabel).Style(s.Grow(1), s.MinWidth(0))
			m.textButtonDyn(m.tDyn("Add source"), never, func() { m.addImportSource(state) }).Label("Add the import source")
		})
		for _, listed := range state.sources.Get() {
			source := listed
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0)).Children(func() {
				ui.Text(source.Path).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
				if source.Label != "" {
					ui.Text(source.Label).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				m.textButtonDyn(m.tDyn("Remove"), never, func() { m.removeImportSource(state, source.Path) }).Label("Remove the import source " + source.Path)
			})
		}
		m.capabilityImportControls(state)
	})
}

// capabilityImportControls draws the buttons, the conflict strategy and the
// answer of one import wizard, so a page reads the same way whether it imports
// MCP servers or skills.
func (m *Model) capabilityImportControls(state *capabilityImportState) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
		m.textButtonDyn(m.tDyn("Preview"), never, func() { m.previewCapabilityImport(state) }).Label("Preview the import")
		m.textButtonDyn(m.tDyn("Apply"), never, func() { m.applyCapabilityImport(state) }).Label("Apply the import")
	})
	ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label("Import conflict strategy").Style(s.Gap(6), s.Wrap(true)).Children(func() {
		for _, strategy := range daemonlink.CapabilityImportStrategies() {
			option := strategy
			m.textButtonDyn(func() string { return m.t(strategyLabel(option)) }, func() bool {
				return state.strategy.Get() == option
			}, func() {
				m.setImportStrategy(state, option)
			}).Label("Resolve a conflict by " + option)
		}
	})
	ui.Text(state.problem).Hidden(func() bool { return state.problem == "" }).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
	)
	if !state.previewed {
		return
	}
	preview := state.preview.Get()
	m.settingsHint(importPreviewSummaryForKind(m, preview, state.kind))
	if state.kind == daemonlink.CapabilityImportKindSkill {
		for _, candidate := range preview.Skills.Skills {
			m.importSkillCandidateRow(state, candidate)
		}
		for _, conflict := range preview.Skills.Conflicts {
			m.importConflictRow(conflict)
		}
	} else {
		for _, candidate := range preview.MCP.Servers {
			m.importMCPCandidateRow(state, candidate)
		}
		for _, conflict := range preview.MCP.Conflicts {
			m.importConflictRow(conflict)
		}
	}
	if state.applied {
		m.importResultView(state)
	}
}

// importMCPCandidateRow draws one scanned MCP server with the tick that selects
// it. The preview it shows is masked: no credential value is ever in it.
func (m *Model) importMCPCandidateRow(state *capabilityImportState, candidate daemonlink.CapabilityImportMCPServerCandidate) {
	server := candidate.Preview
	key := capabilityImportKey(daemonlink.CapabilityImportKindMCP, server.Name, server.Source.Path)
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0), s.Wrap(true)).Children(func() {
		m.importTickButton(state, key, server.Name)
		ui.Text(server.Name).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.t(importStatusLabel(server.Status))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		if server.URL != "" {
			ui.Text(server.URL).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		} else {
			ui.Text(server.Command).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		}
		if len(server.SecretEnvKeys) > 0 || len(server.SecretHeaderKeys) > 0 {
			ui.Text(m.tf("%d masked secret(s)", len(server.SecretEnvKeys)+len(server.SecretHeaderKeys))).Style(
				m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")),
			)
		}
		ui.Text(server.Source.Path).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
		if server.Problem != "" {
			ui.Text(server.Problem).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
	})
}

// importSkillCandidateRow draws one scanned SKILL.md with the tick that selects
// it.
func (m *Model) importSkillCandidateRow(state *capabilityImportState, candidate daemonlink.CapabilityImportSkillCandidate) {
	key := capabilityImportKey(daemonlink.CapabilityImportKindSkill, candidate.Name, candidate.Path)
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0), s.Wrap(true)).Children(func() {
		m.importTickButton(state, key, candidate.Name)
		ui.Text(candidate.Name).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.t(importStatusLabel(candidate.Status))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		ui.Text(candidate.Path).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
		if candidate.Problem != "" {
			ui.Text(candidate.Problem).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
	})
}

// importTickButton is the tick of one import candidate.
func (m *Model) importTickButton(state *capabilityImportState, key, name string) {
	ticked := func() bool { return state.selections[key] }
	m.textButtonDyn(func() string {
		if ticked() {
			return m.t("Selected")
		}
		return m.t("Select")
	}, ticked, func() { m.toggleImportCandidate(state, key) }).Label("Import " + name)
}

// importConflictRow words one conflict the preview found, so the person knows
// what an apply would have to settle.
func (m *Model) importConflictRow(conflict daemonlink.CapabilityImportConflict) {
	line := conflict.Subject + "  -  " + conflict.Kind + ": " + conflict.Detail
	ui.Text(line).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("statusReview")))
}

// importResultView words what the last apply stored, skipped, overwrote and
// refused.
func (m *Model) importResultView(state *capabilityImportState) {
	result := state.result.Get()
	ui.Column().Label("Import result").Style(s.Gap(2)).Children(func() {
		ui.Text(m.tf("Imported %d, overwritten %d, skipped %d, failed %d.", len(result.Imported), len(result.Overwritten), len(result.Skipped), len(result.Failed))).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
		)
		for _, failure := range result.Failed {
			ui.Text(failure.Selection.Kind+" "+failure.Selection.Name+": "+failure.Error).Style(
				m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
			)
		}
	})
}

// strategyLabel names one import conflict strategy in plain words.
func strategyLabel(strategy string) string {
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case daemonlink.CapabilityImportRename:
		return "Rename"
	case daemonlink.CapabilityImportOverwrite:
		return "Overwrite"
	default:
		return "Skip"
	}
}

// importStatusLabel names the state of one scanned import candidate.
func importStatusLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case daemonlink.CapabilityImportStatusReady:
		return "Ready"
	case daemonlink.CapabilityImportStatusInvalid:
		return "Invalid"
	case daemonlink.CapabilityImportStatusDisabled:
		return "Disabled"
	default:
		return "Unknown"
	}
}

// accountCapabilitiesView draws the per-account capability control of one
// isolated account: the effective MCP servers and skills the account inherits
// from the global, agent and account layers, with the switches that turn one of
// them on or off and tighten an MCP server to read-only for this account alone.
func (m *Model) accountCapabilitiesView(agent, accountID, accountName string) {
	m.capabilities.rev.Get()
	if m.capabilities.unsupported {
		m.settingsHint(capabilityUnsupportedNotice)
		return
	}
	if !m.capabilities.loaded {
		m.settingsHint("The capabilities of the account show here once the background service runs.")
		return
	}
	snapshot := m.capabilities.snapshot.Get()
	servers, skills := effectiveCapabilitiesFor(snapshot, agent, accountID)
	ui.Column().Label("Capabilities of "+accountName).Style(s.Gap(4), s.Padding(4, 0, 4, 4)).Children(func() {
		m.settingsHint("Effective list after the global, agent and account overrides. Project overrides apply inside a project.")
		if len(servers) == 0 && len(skills) == 0 {
			m.settingsHint("The background service reports no MCP server and no skill yet.")
		}
		for _, entry := range servers {
			server := entry.Server
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(server.ID).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textPrimary")))
				ui.Text(m.t(mcpHealthLabel(server.Health))).Style(
					m.metaText(), s.NoShrink(true), s.TextColor(m.tok(mcpHealthToken(server.Health))),
				)
				if entry.ReadOnly {
					ui.Text(m.t("Read-only")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textSecondary")))
				}
				if entry.DecidedBy != "" {
					ui.Text(m.tf("set by %s", m.t(entry.DecidedBy))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				asSwitch(m.textButtonDyn(m.tDyn("Enabled"), func() bool { return entry.Enabled }, func() {
					m.setAccountMCPEnabled(accountID, server.ID, !entry.Enabled)
				}).Label("Turn the "+server.ID+" MCP server on or off for "+accountName), func() bool { return entry.Enabled })
				m.textButtonDyn(m.tDyn("Read-only"), func() bool { return entry.ReadOnly }, func() {
					m.setAccountMCPReadOnly(accountID, server.ID, !entry.ReadOnly)
				}).Label("Tighten the " + server.ID + " MCP server to read-only for " + accountName)
			})
		}
		for _, entry := range skills {
			skill := entry.Skill
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(skill.Name).Style(m.monoText(), s.NoShrink(true), s.TextColor(m.tok("textPrimary")))
				if entry.DecidedBy != "" {
					ui.Text(m.tf("set by %s", m.t(entry.DecidedBy))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				asSwitch(m.textButtonDyn(m.tDyn("Enabled"), func() bool { return entry.Enabled }, func() {
					m.setAccountSkillEnabled(accountID, skill.Name, !entry.Enabled)
				}).Label("Turn the "+skill.Name+" skill on or off for "+accountName), func() bool { return entry.Enabled })
			})
		}
	})
}
