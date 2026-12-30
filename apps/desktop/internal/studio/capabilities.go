package studio

import (
	"context"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// capabilityProbeTimeout bounds mcp.test, which launches the server through the
// shared connection pool and waits for it to announce its tools.
const capabilityProbeTimeout = 30 * time.Second

// capabilityNoDaemonNotice is what the Capabilities page says while the window
// has no background service to ask.
const capabilityNoDaemonNotice = "Background service is not connected yet. Check Settings > General, then reload."

// capabilityUnsupportedNotice is what the page says when an older background
// service does not serve the capability control plane.
const capabilityUnsupportedNotice = "This background service version does not manage MCP servers or skills yet. Update the background service to use this page."

// The two views of the Skills page: the catalog of canonical skills, and the
// folders it scans with the sync that projects them onto the accounts.
const (
	skillsSubTabCatalog     = "catalog"
	skillsSubTabSourcesSync = "sources-sync"
)

// mcpServerForm is the add or edit form of one MCP server. Secrets are write
// only: the form never shows a stored value, only the key names the daemon
// holds and a mark to forget one.
type mcpServerForm struct {
	open          bool
	editing       bool
	id            *ui.Signal[string]
	displayName   *ui.Signal[string]
	enabled       *ui.Signal[bool]
	transport     *ui.Signal[string]
	command       *ui.Signal[string]
	args          *ui.Signal[string]
	url           *ui.Signal[string]
	env           *ui.Signal[string]
	headers       *ui.Signal[string]
	secretEnv     *ui.Signal[string]
	secretHeaders *ui.Signal[string]
	readOnly      *ui.Signal[bool]
	exposure      *ui.Signal[string]
	scopes        *ui.Signal[string]
	// storedSecretEnv and storedSecretHeaders name the keys the daemon holds
	// for the server being edited; clearSecretEnv and clearSecretHeaders mark
	// the ones the person asked to forget.
	storedSecretEnv     []string
	storedSecretHeaders []string
	clearSecretEnv      map[string]bool
	clearSecretHeaders  map[string]bool
	busy                bool
	problem             string
}

// newMCPServerForm seeds an empty MCP server form.
func newMCPServerForm() *mcpServerForm {
	return &mcpServerForm{
		id:                 ui.NewSignal(""),
		displayName:        ui.NewSignal(""),
		enabled:            ui.NewSignal(true),
		transport:          ui.NewSignal(daemonlink.MCPTransportStdio),
		command:            ui.NewSignal(""),
		args:               ui.NewSignal(""),
		url:                ui.NewSignal(""),
		env:                ui.NewSignal(""),
		headers:            ui.NewSignal(""),
		secretEnv:          ui.NewSignal(""),
		secretHeaders:      ui.NewSignal(""),
		readOnly:           ui.NewSignal(false),
		exposure:           ui.NewSignal(daemonlink.MCPExposureAuto),
		scopes:             ui.NewSignal(""),
		clearSecretEnv:     map[string]bool{},
		clearSecretHeaders: map[string]bool{},
	}
}

// reset clears the form for a new server.
func (f *mcpServerForm) reset() {
	f.editing = false
	f.id.Set("")
	f.displayName.Set("")
	f.enabled.Set(true)
	f.transport.Set(daemonlink.MCPTransportStdio)
	f.command.Set("")
	f.args.Set("")
	f.url.Set("")
	f.env.Set("")
	f.headers.Set("")
	f.secretEnv.Set("")
	f.secretHeaders.Set("")
	f.readOnly.Set(false)
	f.exposure.Set(daemonlink.MCPExposureAuto)
	f.scopes.Set("")
	f.storedSecretEnv = nil
	f.storedSecretHeaders = nil
	f.clearSecretEnv = map[string]bool{}
	f.clearSecretHeaders = map[string]bool{}
	f.problem = ""
}

// skillForm is the add or edit form of one canonical skill.
type skillForm struct {
	open        bool
	editing     bool
	name        *ui.Signal[string]
	description *ui.Signal[string]
	content     *ui.Signal[string]
	triggers    *ui.Signal[string]
	stackTags   *ui.Signal[string]
	roles       *ui.Signal[string]
	disabled    *ui.Signal[bool]
	busy        bool
	problem     string
}

// newSkillForm seeds an empty canonical skill form.
func newSkillForm() *skillForm {
	return &skillForm{
		name:        ui.NewSignal(""),
		description: ui.NewSignal(""),
		content:     ui.NewSignal(""),
		triggers:    ui.NewSignal(""),
		stackTags:   ui.NewSignal(""),
		roles:       ui.NewSignal(""),
		disabled:    ui.NewSignal(false),
	}
}

// reset clears the skill form for a new skill.
func (f *skillForm) reset() {
	f.editing = false
	f.name.Set("")
	f.description.Set("")
	f.content.Set("")
	f.triggers.Set("")
	f.stackTags.Set("")
	f.roles.Set("")
	f.disabled.Set(false)
	f.problem = ""
}

// capabilityImportState is the masked import wizard of one page: the source
// locations the person added, the preview the daemon answered, the candidates
// they ticked, the conflict strategy and the answer of the apply. Each page owns
// one, so the MCP wizard and the skill wizard never share a source list.
type capabilityImportState struct {
	// open reports whether the wizard is expanded. It starts collapsed, so the
	// page keeps its room for the catalog it holds.
	open bool
	// kind names what this wizard imports: mcp servers or skills.
	kind string
	path *ui.Signal[string]
	// sources keeps the whole source of each location, so a preset may name a
	// parser and a label, not a path alone.
	sources   *ui.Signal[[]daemonlink.CapabilityImportSource]
	preview   *ui.Signal[daemonlink.CapabilityImportPreviewResult]
	previewed bool
	// selections marks the ticked candidates by their import key.
	selections map[string]bool
	strategy   *ui.Signal[string]
	result     *ui.Signal[daemonlink.CapabilityImportApplyResult]
	applied    bool
	busy       bool
	problem    string
}

// newCapabilityImportState seeds a collapsed import wizard of one kind.
func newCapabilityImportState(kind string) *capabilityImportState {
	return &capabilityImportState{
		kind:       kind,
		path:       ui.NewSignal(""),
		sources:    ui.NewSignalFunc([]daemonlink.CapabilityImportSource{}, slices.Equal),
		preview:    ui.NewSignalFunc(daemonlink.CapabilityImportPreviewResult{}, nil),
		selections: map[string]bool{},
		strategy:   ui.NewSignal(daemonlink.CapabilityImportSkip),
		result:     ui.NewSignalFunc(daemonlink.CapabilityImportApplyResult{}, nil),
	}
}

// capabilitiesState holds the capability picture the daemon reported and what
// the Capabilities page holds while the person edits it. The picture is one
// snapshot read, which every capability event asks for again.
type capabilitiesState struct {
	// rev counts the changes of the plain state below, so a binding that reads
	// it re-renders when a test answer or an opened row changes.
	rev         *ui.Signal[uint64]
	notice      *ui.Signal[string]
	snapshot    *ui.Signal[daemonlink.CapabilitySnapshot]
	loaded      bool
	unsupported bool

	mcp   *mcpServerForm
	skill *skillForm

	// sourcePath is the folder field the person adds an external skill source
	// from.
	sourcePath *ui.Signal[string]
	// mcpFilter narrows the MCP server list, skillFilter the skill catalog.
	// They stay apart, so a search on one page never hides rows of the other.
	mcpFilter   *ui.Signal[string]
	skillFilter *ui.Signal[string]
	// skillsSubTab names the view of the Skills page that is showing.
	skillsSubTab *ui.Signal[string]
	// homeDir resolves the home folder of the person, so the import shortcuts
	// read the folders of the other tools. A test swaps it for a fake folder.
	homeDir func() (string, error)
	// tests holds the answer of the last mcp.test of one server, by server id,
	// worded for the row that asked.
	tests map[string]string
	// expanded marks the accounts whose per-account capability control is open.
	expanded map[string]bool
	// mcpImport and skillImport are the two masked import wizards, one per page.
	mcpImport   *capabilityImportState
	skillImport *capabilityImportState
}

// newCapabilitiesState seeds an empty capability page.
func newCapabilitiesState() capabilitiesState {
	return capabilitiesState{
		rev:          ui.NewSignal(uint64(0)),
		notice:       ui.NewSignal(""),
		snapshot:     ui.NewSignalFunc(daemonlink.CapabilitySnapshot{}, nil),
		mcp:          newMCPServerForm(),
		skill:        newSkillForm(),
		sourcePath:   ui.NewSignal(""),
		mcpFilter:    ui.NewSignal(""),
		skillFilter:  ui.NewSignal(""),
		skillsSubTab: ui.NewSignal(skillsSubTabCatalog),
		homeDir:      os.UserHomeDir,
		tests:        map[string]string{},
		expanded:     map[string]bool{},
		mcpImport:    newCapabilityImportState(daemonlink.CapabilityImportKindMCP),
		skillImport:  newCapabilityImportState(daemonlink.CapabilityImportKindSkill),
	}
}

// bumpCapabilities asks every binding of the capability pages to read again.
func (m *Model) bumpCapabilities() {
	m.capabilities.rev.Set(m.capabilities.rev.Peek() + 1)
}

// setSkillsSubTab switches the Skills page between its catalog and its sources
// and sync view.
func (m *Model) setSkillsSubTab(id string) {
	m.capabilities.skillsSubTab.Set(id)
}

// toggleMCPImport expands or collapses the import wizard of the MCP page.
func (m *Model) toggleMCPImport() {
	m.toggleCapabilityImport(m.capabilities.mcpImport)
}

// toggleSkillImport expands or collapses the import wizard of the Skills page.
func (m *Model) toggleSkillImport() {
	m.toggleCapabilityImport(m.capabilities.skillImport)
}

// toggleCapabilityImport expands or collapses one import wizard.
func (m *Model) toggleCapabilityImport(state *capabilityImportState) {
	state.open = !state.open
	m.bumpCapabilities()
}

// capabilitiesAvailable reports the daemon link, recording why the page is
// read-only when there is none.
func (m *Model) capabilitiesAvailable() *daemonlink.Link {
	link := m.registryLink()
	if link == nil {
		m.capabilities.notice.Set(m.t(capabilityNoDaemonNotice))
	}
	return link
}

// refreshCapabilities reads the whole capability picture from the daemon. A
// daemon that predates capability.snapshot leaves the page saying so instead of
// failing the window.
func (m *Model) refreshCapabilities(link *daemonlink.Link, ctx context.Context) {
	if link == nil {
		return
	}
	snapshot, err := link.CapabilitySnapshot(ctx)
	if err != nil {
		if daemonlink.IsMethodNotFound(err) {
			m.capabilities.unsupported = true
			m.capabilities.loaded = true
			m.capabilities.snapshot.Set(daemonlink.CapabilitySnapshot{})
			m.bumpCapabilities()
			return
		}
		m.capabilities.notice.Set(err.Error())
		m.bumpCapabilities()
		return
	}
	m.applyCapabilitySnapshot(snapshot)
}

// applyCapabilitySnapshot takes one capability picture as the state on screen.
func (m *Model) applyCapabilitySnapshot(snapshot daemonlink.CapabilitySnapshot) {
	m.capabilities.snapshot.Set(snapshot)
	m.capabilities.loaded = true
	m.capabilities.unsupported = false
	m.bumpCapabilities()
}

// reloadCapabilities reads the capability picture again after the daemon
// reported that the MCP servers, the skill catalog or the projection of the
// skills onto an account changed.
func (m *Model) reloadCapabilities() {
	link := m.registryLink()
	if link == nil {
		return
	}
	m.async(func() func() {
		ctx, cancel := linkContext()
		defer cancel()
		snapshot, err := link.CapabilitySnapshot(ctx)
		return func() {
			if err != nil {
				if daemonlink.IsMethodNotFound(err) {
					m.capabilities.unsupported = true
					m.capabilities.loaded = true
					m.bumpCapabilities()
					return
				}
				m.capabilities.notice.Set(err.Error())
				m.bumpCapabilities()
				return
			}
			m.applyCapabilitySnapshot(snapshot)
		}
	})
}

// capabilityFailure records the outcome of one capability action. A daemon that
// predates the control plane is reported as an unsupported page instead of a
// failure.
func (m *Model) capabilityFailure(err error) {
	if err == nil {
		return
	}
	if daemonlink.IsMethodNotFound(err) {
		m.capabilities.unsupported = true
		m.capabilities.notice.Set(m.t(capabilityUnsupportedNotice))
		m.bumpCapabilities()
		return
	}
	m.capabilities.notice.Set(err.Error())
	m.bumpCapabilities()
}

// capabilityNotice records the outcome of one capability action that worked.
func (m *Model) capabilityNotice(text string) {
	m.capabilities.notice.Set(text)
	m.bumpCapabilities()
}

// ---------------------------------------------------------------------------
// MCP servers
// ---------------------------------------------------------------------------

// setMCPServerEnabled turns one MCP server on or off. The stored secrets stay
// with the daemon: the upsert carries no secret value, so nothing is rewritten.
func (m *Model) setMCPServerEnabled(server daemonlink.ManagedMCPServerView, enabled bool) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	payload := mcpUpsertFromView(server)
	payload.Enabled = enabled
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.MCPUpsert(ctx, payload); err != nil {
		m.capabilityFailure(err)
		return
	}
	m.capabilityNotice(m.tf("%s is now %s.", mcpServerTitle(server), m.t(mcpEnabledWord(enabled))))
	m.reloadCapabilities()
}

// setMCPExposure switches how the tools of one server reach an agent.
func (m *Model) setMCPExposure(server daemonlink.ManagedMCPServerView, exposure string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	payload := mcpUpsertFromView(server)
	payload.Exposure = exposure
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.MCPUpsert(ctx, payload); err != nil {
		m.capabilityFailure(err)
		return
	}
	m.capabilityNotice(m.tf("%s exposes its tools as %s.", mcpServerTitle(server), m.t(exposureLabel(exposure))))
	m.reloadCapabilities()
}

// testMCPServer probes one server through the shared connection pool and keeps
// the answer on its row.
func (m *Model) testMCPServer(id string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), capabilityProbeTimeout)
	defer cancel()
	m.capabilities.tests[id] = m.t("Testing the server.")
	m.bumpCapabilities()
	result, err := link.MCPTest(ctx, id)
	if err != nil {
		m.capabilities.tests[id] = err.Error()
		m.bumpCapabilities()
		return
	}
	m.capabilities.tests[id] = mcpTestSummary(m, result)
	m.bumpCapabilities()
}

// removeMCPServer removes one MCP server and the secrets it holds.
func (m *Model) removeMCPServer(id string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	if err := link.MCPRemove(ctx, id); err != nil {
		m.capabilityFailure(err)
		return
	}
	delete(m.capabilities.tests, id)
	m.capabilityNotice(m.tf("Removed the %s MCP server.", id))
	m.reloadCapabilities()
}

// startMCPServerForm opens the form for a new server. A window without a
// background service still opens it, so the person sees what a server needs,
// and the page says why nothing can be stored yet.
func (m *Model) startMCPServerForm() {
	m.capabilitiesAvailable()
	m.capabilities.mcp.reset()
	m.capabilities.mcp.open = true
	m.bumpCapabilities()
}

// editMCPServer fills the form with one stored server. Every secret stays with
// the daemon: only the key names it holds are shown, with a mark to forget one.
func (m *Model) editMCPServer(server daemonlink.ManagedMCPServerView) {
	form := m.capabilities.mcp
	form.reset()
	form.open = true
	form.editing = true
	form.id.Set(server.ID)
	form.displayName.Set(server.DisplayName)
	form.enabled.Set(server.Enabled)
	form.transport.Set(server.Transport())
	form.command.Set(server.Command)
	form.args.Set(strings.Join(server.Args, " "))
	form.url.Set(server.URL)
	form.env.Set(formatKeyValueLines(server.Env))
	form.headers.Set(formatHeaderLines(server.Headers))
	form.readOnly.Set(server.ReadOnly)
	form.exposure.Set(capabilityExposure(server.Exposure))
	form.scopes.Set(strings.Join(server.Scopes, ", "))
	form.storedSecretEnv = slices.Clone(server.SecretEnvKeys)
	form.storedSecretHeaders = slices.Clone(server.SecretHeaderKeys)
	m.bumpCapabilities()
}

// closeMCPServerForm closes the form and forgets what was typed in it.
func (m *Model) closeMCPServerForm() {
	m.capabilities.mcp.open = false
	m.capabilities.mcp.reset()
	m.bumpCapabilities()
}

// saveMCPServerForm stores the server the form describes. A secret typed into
// the form goes to the daemon's secret store and is never shown again.
func (m *Model) saveMCPServerForm() {
	form := m.capabilities.mcp
	id := strings.TrimSpace(form.id.Peek())
	if id == "" {
		form.problem = m.t("Enter an id for the MCP server.")
		m.bumpCapabilities()
		return
	}
	transport := form.transport.Peek()
	command := strings.TrimSpace(form.command.Peek())
	url := strings.TrimSpace(form.url.Peek())
	if transport == daemonlink.MCPTransportHTTP {
		if url == "" {
			form.problem = m.t("Enter the URL of the HTTP MCP server.")
			m.bumpCapabilities()
			return
		}
		command = ""
	} else {
		if command == "" {
			form.problem = m.t("Enter the command of the stdio MCP server.")
			m.bumpCapabilities()
			return
		}
		url = ""
	}
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	payload := daemonlink.MCPServerUpsert{
		ID:                    id,
		DisplayName:           strings.TrimSpace(form.displayName.Peek()),
		Enabled:               form.enabled.Peek(),
		Command:               command,
		Args:                  parseCapabilityList(form.args.Peek()),
		URL:                   url,
		Env:                   parseKeyValueLines(form.env.Peek()),
		Headers:               parseHeaderLines(form.headers.Peek()),
		SecretEnv:             parseKeyValueLines(form.secretEnv.Peek()),
		SecretHeaders:         parseHeaderLines(form.secretHeaders.Peek()),
		ReadOnly:              form.readOnly.Peek(),
		Exposure:              capabilityExposure(form.exposure.Peek()),
		Scopes:                parseCapabilityList(form.scopes.Peek()),
		ClearSecretEnvKeys:    form.clearedKeys(form.clearSecretEnv, form.storedSecretEnv),
		ClearSecretHeaderKeys: form.clearedKeys(form.clearSecretHeaders, form.storedSecretHeaders),
	}
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.MCPUpsert(ctx, payload); err != nil {
		form.problem = err.Error()
		m.bumpCapabilities()
		return
	}
	form.open = false
	form.reset()
	m.capabilityNotice(m.tf("Saved the %s MCP server.", id))
	m.reloadCapabilities()
}

// clearedKeys returns the stored secret keys the person asked to forget.
func (f *mcpServerForm) clearedKeys(marks map[string]bool, stored []string) []string {
	var out []string
	for _, key := range stored {
		if marks[key] {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// toggleClearSecret marks one stored secret key of the server being edited as
// one to forget.
func (m *Model) toggleClearSecret(key string, env bool) {
	form := m.capabilities.mcp
	marks := form.clearSecretHeaders
	if env {
		marks = form.clearSecretEnv
	}
	marks[key] = !marks[key]
	m.bumpCapabilities()
}

// mcpUpsertFromView builds the upsert that stores one server again with the
// settings a view already carries. No secret value is in it: the daemon keeps
// what its secret store holds.
func mcpUpsertFromView(server daemonlink.ManagedMCPServerView) daemonlink.MCPServerUpsert {
	return daemonlink.MCPServerUpsert{
		ID:          server.ID,
		DisplayName: server.DisplayName,
		Enabled:     server.Enabled,
		Command:     server.Command,
		Args:        slices.Clone(server.Args),
		URL:         server.URL,
		Env:         server.Env,
		Headers:     server.Headers,
		ReadOnly:    server.ReadOnly,
		Exposure:    capabilityExposure(server.Exposure),
		Scopes:      slices.Clone(server.Scopes),
		Delivery:    server.Delivery,
	}
}

// ---------------------------------------------------------------------------
// Skills
// ---------------------------------------------------------------------------

// startSkillForm opens the form for a new canonical skill.
func (m *Model) startSkillForm() {
	m.capabilitiesAvailable()
	m.capabilities.skill.reset()
	m.capabilities.skill.open = true
	m.bumpCapabilities()
}

// editSkill reads one skill with its body and fills the form with it.
func (m *Model) editSkill(name string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	detail, err := link.SkillGet(ctx, name)
	if err != nil {
		m.capabilityFailure(err)
		return
	}
	form := m.capabilities.skill
	form.reset()
	form.open = true
	form.editing = true
	form.name.Set(detail.Name)
	form.description.Set(detail.Description)
	form.content.Set(detail.Content)
	form.triggers.Set(strings.Join(detail.Triggers, ", "))
	form.stackTags.Set(strings.Join(detail.StackTags, ", "))
	form.roles.Set(strings.Join(detail.Roles, ", "))
	form.disabled.Set(detail.Disabled)
	m.bumpCapabilities()
}

// closeSkillForm closes the skill form and forgets what was typed in it.
func (m *Model) closeSkillForm() {
	m.capabilities.skill.open = false
	m.capabilities.skill.reset()
	m.bumpCapabilities()
}

// saveSkillForm stores the canonical skill the form describes.
func (m *Model) saveSkillForm() {
	form := m.capabilities.skill
	name := strings.TrimSpace(form.name.Peek())
	if name == "" {
		form.problem = m.t("Enter a name for the skill.")
		m.bumpCapabilities()
		return
	}
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	payload := daemonlink.SkillUpsert{
		Name:        name,
		Description: strings.TrimSpace(form.description.Peek()),
		Layer:       "canonical",
		Content:     form.content.Peek(),
		Triggers:    parseCapabilityList(form.triggers.Peek()),
		StackTags:   parseCapabilityList(form.stackTags.Peek()),
		Roles:       parseCapabilityList(form.roles.Peek()),
		Disabled:    form.disabled.Peek(),
	}
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.SkillUpsert(ctx, payload); err != nil {
		form.problem = err.Error()
		m.bumpCapabilities()
		return
	}
	form.open = false
	form.reset()
	m.capabilityNotice(m.tf("Saved the %s skill.", name))
	m.reloadCapabilities()
}

// removeSkill removes one canonical skill and the projections it made.
func (m *Model) removeSkill(name string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	if err := link.SkillRemove(ctx, name); err != nil {
		m.capabilityFailure(err)
		return
	}
	m.capabilityNotice(m.tf("Removed the %s skill.", name))
	m.reloadCapabilities()
}

// addSkillSource adds one folder to the ordered list of folders the skill
// catalog scans.
func (m *Model) addSkillSource() {
	path := strings.TrimSpace(m.capabilities.sourcePath.Peek())
	if path == "" {
		m.capabilityNotice(m.t("Enter the folder of the skill source first."))
		return
	}
	sources := slices.Clone(m.capabilities.snapshot.Peek().SkillSources)
	for _, source := range sources {
		if source.Path == path {
			m.capabilityNotice(m.tf("The skill source %s is already listed.", path))
			return
		}
	}
	sources = append(sources, daemonlink.SkillSourceConfig{Path: path, Enabled: true})
	m.storeSkillSources(sources, m.tf("Added the skill source %s.", path))
}

// toggleSkillSource turns one skill source folder on or off.
func (m *Model) toggleSkillSource(path string) {
	sources := slices.Clone(m.capabilities.snapshot.Peek().SkillSources)
	for i := range sources {
		if sources[i].Path == path {
			sources[i].Enabled = !sources[i].Enabled
		}
	}
	m.storeSkillSources(sources, m.tf("Updated the skill source %s.", path))
}

// removeSkillSource drops one folder from the list the catalog scans.
func (m *Model) removeSkillSource(path string) {
	kept := make([]daemonlink.SkillSourceConfig, 0, len(m.capabilities.snapshot.Peek().SkillSources))
	for _, source := range m.capabilities.snapshot.Peek().SkillSources {
		if source.Path != path {
			kept = append(kept, source)
		}
	}
	m.storeSkillSources(kept, m.tf("Removed the skill source %s.", path))
}

// storeSkillSources replaces the ordered list of scanned folders and takes the
// list the daemon stored as the new one.
func (m *Model) storeSkillSources(sources []daemonlink.SkillSourceConfig, notice string) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	stored, err := link.SkillSourcesSet(ctx, sources)
	if err != nil {
		m.capabilityFailure(err)
		return
	}
	snapshot := m.capabilities.snapshot.Peek()
	snapshot.SkillSources = stored
	m.capabilities.snapshot.Set(snapshot)
	m.capabilities.sourcePath.Set("")
	m.capabilityNotice(notice)
	m.reloadCapabilities()
}

// syncSkills projects the canonical skills onto the isolated accounts and takes
// the state the daemon reports as the new one.
func (m *Model) syncSkills(force bool) {
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), capabilityProbeTimeout)
	defer cancel()
	statuses, err := link.SkillSync(ctx, daemonlink.SkillSyncParams{Force: force})
	if err != nil {
		m.capabilityFailure(err)
		return
	}
	snapshot := m.capabilities.snapshot.Peek()
	snapshot.AccountSync = statuses
	m.capabilities.snapshot.Set(snapshot)
	m.capabilityNotice(m.tf("Projected the skill catalog onto %d account(s).", len(statuses)))
	m.bumpCapabilities()
}

// ---------------------------------------------------------------------------
// Per-account capability overrides
// ---------------------------------------------------------------------------

// toggleAccountCapabilities opens or closes the capability control of one
// isolated account.
func (m *Model) toggleAccountCapabilities(accountID string) {
	if accountID == "" {
		return
	}
	m.capabilities.expanded[accountID] = !m.capabilities.expanded[accountID]
	m.bumpCapabilities()
	// The account rows of the Agents page are drawn outside the capability
	// page, so they read the window revision rather than the capability one.
	m.refresh()
}

// accountCapabilitiesOpen reports whether the capability control of one account
// shows.
func (m *Model) accountCapabilitiesOpen(accountID string) bool {
	return m.capabilities.expanded[accountID]
}

// setAccountMCPEnabled turns one MCP server on or off for one isolated account.
func (m *Model) setAccountMCPEnabled(accountID, serverID string, enabled bool) {
	m.updateAccountBindings(accountID, func(override *daemonlink.ScopeOverride) {
		if enabled {
			override.DisableMCP = removeCapabilityName(override.DisableMCP, serverID)
			override.EnableMCP = addCapabilityName(override.EnableMCP, serverID)
			return
		}
		override.EnableMCP = removeCapabilityName(override.EnableMCP, serverID)
		override.DisableMCP = addCapabilityName(override.DisableMCP, serverID)
	})
}

// setAccountMCPReadOnly tightens one MCP server to read-only for one isolated
// account, or lifts the tightening again.
func (m *Model) setAccountMCPReadOnly(accountID, serverID string, readOnly bool) {
	m.updateAccountBindings(accountID, func(override *daemonlink.ScopeOverride) {
		if readOnly {
			override.ReadOnlyMCP = addCapabilityName(override.ReadOnlyMCP, serverID)
			return
		}
		override.ReadOnlyMCP = removeCapabilityName(override.ReadOnlyMCP, serverID)
	})
}

// setAccountSkillEnabled turns one skill on or off for one isolated account.
func (m *Model) setAccountSkillEnabled(accountID, name string, enabled bool) {
	m.updateAccountBindings(accountID, func(override *daemonlink.ScopeOverride) {
		if enabled {
			override.DisableSkills = removeCapabilityName(override.DisableSkills, name)
			override.EnableSkills = addCapabilityName(override.EnableSkills, name)
			return
		}
		override.EnableSkills = removeCapabilityName(override.EnableSkills, name)
		override.DisableSkills = addCapabilityName(override.DisableSkills, name)
	})
}

// updateAccountBindings edits the account layer of the four scope overrides and
// stores the whole set again, taking the answer of the daemon as the new one.
func (m *Model) updateAccountBindings(accountID string, mutate func(*daemonlink.ScopeOverride)) {
	if strings.TrimSpace(accountID) == "" {
		return
	}
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	bindings := m.capabilities.snapshot.Peek().Bindings
	if bindings.Accounts == nil {
		bindings.Accounts = map[string]daemonlink.ScopeOverride{}
	}
	override := bindings.Accounts[accountID]
	mutate(&override)
	if scopeOverrideEmpty(override) {
		delete(bindings.Accounts, accountID)
	} else {
		bindings.Accounts[accountID] = override
	}
	ctx, cancel := linkContext()
	defer cancel()
	stored, err := link.CapabilityBindingsSet(ctx, bindings)
	if err != nil {
		m.capabilityFailure(err)
		return
	}
	snapshot := m.capabilities.snapshot.Peek()
	snapshot.Bindings = stored
	m.capabilities.snapshot.Set(snapshot)
	m.capabilityNotice(m.t("Updated the capabilities of the account."))
	m.bumpCapabilities()
}

// scopeOverrideEmpty reports whether one scope layer overrides nothing, which
// is a layer the daemon does not have to store.
func scopeOverrideEmpty(override daemonlink.ScopeOverride) bool {
	return len(override.EnableMCP) == 0 && len(override.DisableMCP) == 0 && len(override.ReadOnlyMCP) == 0 &&
		len(override.EnableSkills) == 0 && len(override.DisableSkills) == 0 &&
		strings.TrimSpace(override.ToolExposureOverride) == ""
}

// addCapabilityName adds one name to a scope list, keeping it sorted and
// without a duplicate.
func addCapabilityName(list []string, name string) []string {
	if name == "" || slices.Contains(list, name) {
		return list
	}
	out := append(slices.Clone(list), name)
	sort.Strings(out)
	return out
}

// removeCapabilityName drops one name from a scope list.
func removeCapabilityName(list []string, name string) []string {
	if !slices.Contains(list, name) {
		return list
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != name {
			out = append(out, item)
		}
	}
	return out
}

// effectiveMCP is what one isolated account may use of one MCP server after the
// scope layers are folded onto the catalog.
type effectiveMCP struct {
	Server   daemonlink.ManagedMCPServerView
	Enabled  bool
	ReadOnly bool
	// DecidedBy names the narrowest layer that decided, empty when the server
	// setting stands.
	DecidedBy string
}

// effectiveSkill is what one isolated account may use of one skill after the
// scope layers are folded onto the catalog.
type effectiveSkill struct {
	Skill     daemonlink.SkillSummary
	Enabled   bool
	DecidedBy string
}

// namedScopeOverride is one layer of the scope overrides with the name the
// window shows for it.
type namedScopeOverride struct {
	Name     string
	Override daemonlink.ScopeOverride
}

// capabilityScopeLayers lists the layers that decide what one isolated account
// may use, narrowest last: the global default, the overrides of its agent and
// its own. The project layer belongs to a project and is applied by the daemon
// inside one.
func capabilityScopeLayers(bindings daemonlink.CapabilityBindings, agent, accountID string) []namedScopeOverride {
	layers := []namedScopeOverride{{Name: "Global", Override: bindings.Global}}
	if override, ok := bindings.Agents[agent]; ok {
		layers = append(layers, namedScopeOverride{Name: "Agent", Override: override})
	}
	if override, ok := bindings.Accounts[accountID]; ok {
		layers = append(layers, namedScopeOverride{Name: "Account", Override: override})
	}
	return layers
}

// effectiveCapabilitiesFor folds the scope overrides onto the catalog and
// reports what one isolated account may use.
func effectiveCapabilitiesFor(snapshot daemonlink.CapabilitySnapshot, agent, accountID string) ([]effectiveMCP, []effectiveSkill) {
	layers := capabilityScopeLayers(snapshot.Bindings, agent, accountID)
	servers := make([]effectiveMCP, 0, len(snapshot.Servers))
	for _, server := range snapshot.Servers {
		entry := effectiveMCP{Server: server, Enabled: server.Enabled, ReadOnly: server.ReadOnly}
		for _, layer := range layers {
			if slices.Contains(layer.Override.EnableMCP, server.ID) {
				entry.Enabled, entry.DecidedBy = true, layer.Name
			}
			if slices.Contains(layer.Override.DisableMCP, server.ID) {
				entry.Enabled, entry.DecidedBy = false, layer.Name
			}
			if slices.Contains(layer.Override.ReadOnlyMCP, server.ID) {
				entry.ReadOnly, entry.DecidedBy = true, layer.Name
			}
		}
		servers = append(servers, entry)
	}
	skills := make([]effectiveSkill, 0, len(snapshot.Skills))
	for _, skill := range snapshot.Skills {
		entry := effectiveSkill{Skill: skill, Enabled: !skill.Disabled}
		for _, layer := range layers {
			if slices.Contains(layer.Override.EnableSkills, skill.Name) {
				entry.Enabled, entry.DecidedBy = true, layer.Name
			}
			if slices.Contains(layer.Override.DisableSkills, skill.Name) {
				entry.Enabled, entry.DecidedBy = false, layer.Name
			}
		}
		skills = append(skills, entry)
	}
	return servers, skills
}

// ---------------------------------------------------------------------------
// Masked import
// ---------------------------------------------------------------------------

// addImportSource adds the typed path to the sources the import wizard reads.
func (m *Model) addImportSource(state *capabilityImportState) {
	path := strings.TrimSpace(state.path.Peek())
	if path == "" {
		state.problem = m.t("Enter a file or folder to import first.")
		m.bumpCapabilities()
		return
	}
	sources := slices.Clone(state.sources.Peek())
	for _, listed := range sources {
		if listed.Path == path {
			state.problem = m.tf("The import source %s is already listed.", path)
			m.bumpCapabilities()
			return
		}
	}
	sources = append(sources, daemonlink.CapabilityImportSource{Path: path})
	state.sources.Set(sources)
	state.path.Set("")
	state.problem = ""
	m.bumpCapabilities()
}

// removeImportSource drops one source from the import wizard.
func (m *Model) removeImportSource(state *capabilityImportState, path string) {
	kept := make([]daemonlink.CapabilityImportSource, 0, len(state.sources.Peek()))
	for _, source := range state.sources.Peek() {
		if source.Path != path {
			kept = append(kept, source)
		}
	}
	state.sources.Set(kept)
	state.previewed = false
	state.applied = false
	state.selections = map[string]bool{}
	m.bumpCapabilities()
}

// importSources copies the listed sources into the list the daemon reads.
func (m *Model) importSources(state *capabilityImportState) []daemonlink.CapabilityImportSource {
	return slices.Clone(state.sources.Peek())
}

// importPresetsForKind lists the shortcut sources one wizard offers: the
// configuration files the MCP page imports and the skill folders the Skills
// page scans. Any other kind offers none.
func importPresetsForKind(kind string) []capabilityImportPreset {
	switch kind {
	case daemonlink.CapabilityImportKindMCP:
		return mcpImportPresets()
	case daemonlink.CapabilityImportKindSkill:
		return skillImportPresets()
	default:
		return nil
	}
}

// importKindNoun names what one wizard imports, so a shortcut button and a
// refusal both say which page they belong to.
func importKindNoun(kind string) string {
	if kind == daemonlink.CapabilityImportKindSkill {
		return "skills"
	}
	return "MCP servers"
}

// importPresetSource resolves one shortcut against the home folder of the
// window, which a test swaps for a fake one, so no test reads the home of
// whoever runs it.
func (m *Model) importPresetSource(preset capabilityImportPreset) (daemonlink.CapabilityImportSource, error) {
	source, err := resolveImportPresetSource(preset, m.capabilities.homeDir)
	if err != nil {
		return daemonlink.CapabilityImportSource{}, err
	}
	source.Label = preset.Label
	return source, nil
}

// importFromPreset adds the source of one shortcut and previews it, so a single
// press reaches the candidates another tool already keeps on this machine. A
// shortcut of the other kind is refused, so the MCP wizard never lists a skill
// folder and the Skills wizard never lists a config file.
func (m *Model) importFromPreset(state *capabilityImportState, preset capabilityImportPreset) {
	if preset.Kind != "" && preset.Kind != state.kind {
		state.problem = m.tf("The %s shortcut imports %s only.", capabilityImportPresetName(preset), importKindNoun(preset.Kind))
		m.bumpCapabilities()
		return
	}
	source, err := m.importPresetSource(preset)
	if err != nil {
		state.problem = err.Error()
		m.bumpCapabilities()
		return
	}
	sources := slices.Clone(state.sources.Peek())
	listed := false
	for _, existing := range sources {
		if existing.Path == source.Path {
			listed = true
			break
		}
	}
	if !listed {
		sources = append(sources, source)
		state.sources.Set(sources)
	}
	state.path.Set("")
	state.problem = ""
	m.previewCapabilityImport(state)
}

// previewCapabilityImport reads the listed sources and keeps the masked preview
// of the kind this wizard imports alone, so a candidate or a conflict of the
// other kind never reaches its list, its ticked set or an apply.
func (m *Model) previewCapabilityImport(state *capabilityImportState) {
	sources := m.importSources(state)
	if len(sources) == 0 {
		state.problem = m.t("Add a file or folder to import first.")
		m.bumpCapabilities()
		return
	}
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	preview, err := link.CapabilityImportPreview(ctx, sources)
	if err != nil {
		state.problem = err.Error()
		state.previewed = false
		m.bumpCapabilities()
		return
	}
	state.preview.Set(filterImportPreviewByKind(preview, state.kind))
	state.strategy.Set(daemonlink.CapabilityImportSkip)
	state.previewed = true
	state.applied = false
	state.problem = ""
	state.selections = map[string]bool{}
	for _, key := range readyImportKeysForKind(preview, state.kind) {
		state.selections[key] = true
	}
	m.bumpCapabilities()
}

// capabilityImportReadyKeys lists every ready candidate of the preview across
// all kinds.
func capabilityImportReadyKeys(preview daemonlink.CapabilityImportPreviewResult) []string {
	return readyImportKeysForKind(preview, "")
}

// capabilityImportKey names one candidate in the ticked set, so two candidates
// of the same name from two sources stay apart.
func capabilityImportKey(kind, name, source string) string {
	return kind + "\u0000" + name + "\u0000" + source
}

// toggleImportCandidate ticks or unticks one candidate of the preview.
func (m *Model) toggleImportCandidate(state *capabilityImportState, key string) {
	state.selections[key] = !state.selections[key]
	m.bumpCapabilities()
}

// setImportStrategy picks how an apply settles a collision with a stored
// capability.
func (m *Model) setImportStrategy(state *capabilityImportState, strategy string) {
	state.strategy.Set(strategy)
	m.bumpCapabilities()
}

// applyCapabilityImport stores the ticked candidates with the strategy the
// person picked and keeps the answer of the daemon.
func (m *Model) applyCapabilityImport(state *capabilityImportState) {
	sources := m.importSources(state)
	if len(sources) == 0 {
		state.problem = m.t("Add a file or folder to import first.")
		m.bumpCapabilities()
		return
	}
	link := m.capabilitiesAvailable()
	if link == nil {
		return
	}
	params := daemonlink.CapabilityImportApplyParams{
		Sources:    sources,
		Selections: m.importSelections(state),
		OnConflict: state.strategy.Peek(),
	}
	ctx, cancel := linkContext()
	defer cancel()
	result, err := link.CapabilityImportApply(ctx, params)
	if err != nil {
		state.problem = err.Error()
		m.bumpCapabilities()
		return
	}
	state.result.Set(result)
	state.applied = true
	state.problem = ""
	if result.Snapshot != nil {
		m.applyCapabilitySnapshot(*result.Snapshot)
	} else {
		m.reloadCapabilities()
	}
	m.capabilityNotice(m.tf("Imported %d capability(ies).", len(result.Imported)+len(result.Overwritten)))
}

// importSelections turns the ticked candidates of the preview into the
// selection list an apply takes, keeping the kind the wizard imports alone.
func (m *Model) importSelections(state *capabilityImportState) []daemonlink.CapabilityImportSelection {
	return importSelectionsForKind(state.preview.Peek(), state.selections, state.kind)
}

// ---------------------------------------------------------------------------
// Labels and parsing
// ---------------------------------------------------------------------------

// mcpServerTitle names one MCP server in a row: its display name when it has
// one, its id otherwise.
func mcpServerTitle(server daemonlink.ManagedMCPServerView) string {
	if name := strings.TrimSpace(server.DisplayName); name != "" {
		return name
	}
	return server.ID
}

// capabilityExposure normalizes the exposure mode of a server, falling back to
// the automatic one when the daemon sent none.
func capabilityExposure(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	for _, mode := range daemonlink.MCPExposureValues() {
		if normalized == mode {
			return mode
		}
	}
	return daemonlink.MCPExposureAuto
}

// exposureLabel names one exposure mode in plain words.
func exposureLabel(exposure string) string {
	switch capabilityExposure(exposure) {
	case daemonlink.MCPExposureEager:
		return "Eager"
	case daemonlink.MCPExposureDeferred:
		return "Deferred"
	default:
		return "Auto"
	}
}

// mcpHealthLabel names the pooled connection health of one server.
func mcpHealthLabel(health string) string {
	switch strings.ToLower(strings.TrimSpace(health)) {
	case daemonlink.MCPHealthHealthy:
		return "Healthy"
	case daemonlink.MCPHealthDegraded:
		return "Degraded"
	case daemonlink.MCPHealthUnreachable:
		return "Unreachable"
	default:
		return "Unknown"
	}
}

// mcpHealthToken names the palette token the health of one server is drawn in.
func mcpHealthToken(health string) string {
	switch strings.ToLower(strings.TrimSpace(health)) {
	case daemonlink.MCPHealthHealthy:
		return "statusSuccess"
	case daemonlink.MCPHealthDegraded:
		return "statusReview"
	case daemonlink.MCPHealthUnreachable:
		return "signalRed"
	default:
		return "textMuted"
	}
}

// mcpEnabledWord names one side of the enabled switch.
func mcpEnabledWord(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// mcpTestSummary words the answer of one mcp.test for the row that asked.
func mcpTestSummary(m *Model, result daemonlink.MCPTestResult) string {
	if !result.Healthy {
		reason := strings.TrimSpace(result.Error)
		if reason == "" {
			reason = m.t("The server did not answer.")
		}
		return m.tf("Test failed after %d ms: %s", result.LatencyMs, reason)
	}
	summary := m.tf("Test passed in %d ms, %d tools.", result.LatencyMs, result.ToolCount)
	if len(result.Tools) > 0 {
		summary += " " + strings.Join(result.Tools, ", ")
	}
	return summary
}

// skillSyncStatusLabel names the projection state of one account.
func skillSyncStatusLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case daemonlink.SkillSyncStatusSynced:
		return "Synced"
	case daemonlink.SkillSyncStatusConflict:
		return "Conflict"
	case daemonlink.SkillSyncStatusFailed:
		return "Failed"
	case daemonlink.SkillSyncStatusPending:
		return "Pending"
	default:
		return "Unknown"
	}
}

// skillSyncStatusToken names the palette token a projection state is drawn in.
func skillSyncStatusToken(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case daemonlink.SkillSyncStatusSynced:
		return "statusSuccess"
	case daemonlink.SkillSyncStatusConflict:
		return "statusReview"
	case daemonlink.SkillSyncStatusFailed:
		return "signalRed"
	default:
		return "textMuted"
	}
}

// skillSyncMechanismLabel names how one skill reached an account: a symlink or a
// Windows junction when the platform has one, a digest checked copy otherwise.
func skillSyncMechanismLabel(mechanism string) string {
	switch strings.ToLower(strings.TrimSpace(mechanism)) {
	case daemonlink.SkillSyncMechanismSymlink:
		return "Symlink"
	case daemonlink.SkillSyncMechanismJunction:
		return "Junction"
	case daemonlink.SkillSyncMechanismCopy:
		return "Copy"
	default:
		return ""
	}
}

// parseCapabilityList reads a comma or newline separated list into its items.
func parseCapabilityList(text string) []string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == '\n' || r == ';'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if item := strings.TrimSpace(field); item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseKeyValueLines reads KEY=VALUE lines into a map. Blank lines and lines
// that start with a hash are skipped, so a pasted block stays readable.
func parseKeyValueLines(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		out[key] = strings.TrimSpace(value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseHeaderLines reads KEY: VALUE lines into a map.
func parseHeaderLines(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		out[key] = strings.TrimSpace(value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// formatKeyValueLines renders a map as KEY=VALUE lines, sorted so the field a
// person edits keeps one order.
func formatKeyValueLines(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+"="+values[key])
	}
	return strings.Join(lines, "\n")
}

// formatHeaderLines renders a header map as KEY: VALUE lines, sorted.
func formatHeaderLines(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+": "+values[key])
	}
	return strings.Join(lines, "\n")
}

// capabilityPreviewSummary counts every candidate and conflict across both
// sections in one sentence.
func capabilityPreviewSummary(m *Model, preview daemonlink.CapabilityImportPreviewResult) string {
	conflicts := len(preview.MCP.Conflicts) + len(preview.Skills.Conflicts)
	return m.tf("Found %d MCP server(s) and %d skill(s), with %d conflict(s).", len(preview.MCP.Servers), len(preview.Skills.Skills), conflicts)
}
