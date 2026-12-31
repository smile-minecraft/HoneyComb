package studio

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// capabilityDaemon is a loopback JSON-RPC daemon that answers the capability
// control plane from canned data. It starts no process, reads no home directory
// and writes no file, so a capability test stays apart from whoever runs it.
type capabilityDaemon struct {
	mu      sync.Mutex
	methods []string
	params  map[string]json.RawMessage
	answers map[string]string
}

// capabilityStub starts the stub and dials it. Every method it was not given an
// answer for is refused with method-not-found, which is what an older daemon
// answers too.
func capabilityStub(t *testing.T, answers map[string]string) (*capabilityDaemon, *daemonlink.Link) {
	t.Helper()
	stub := &capabilityDaemon{params: map[string]json.RawMessage{}, answers: map[string]string{}}
	for method, answer := range answers {
		stub.answers[method] = answer
	}
	// The registry reads that come before the capability picture answer with
	// empty lists, so the page is reached the way a window reaches it.
	for method, answer := range map[string]string{
		"credentials.status":      "{}",
		"subscriptions.list":      "[]",
		"subscriptions.models":    "[]",
		"workbee.model.get":       "{}",
		"acp.list":                "[]",
		"magpie.status":           "{}",
		"magpie.quotas":           "{}",
		"companion.status":        "{}",
		"agents.list":             "[]",
		"mcp.list":                "[]",
		"skill.list":              "[]",
		"capability.bindings.get": "{}",
	} {
		if _, given := stub.answers[method]; !given {
			stub.answers[method] = answer
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		stub.mu.Lock()
		stub.methods = append(stub.methods, request.Method)
		stub.params[request.Method] = request.Params
		answer, known := stub.answers[request.Method]
		stub.mu.Unlock()
		payload := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		if known {
			payload["result"] = json.RawMessage(answer)
		} else {
			payload["error"] = &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found: " + request.Method}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the stub url: %v", err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("stub port: %v", err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: "127.0.0.1", Port: port}, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return stub, link
}

// sent decodes the params the stub received for one method.
func (d *capabilityDaemon) sent(t *testing.T, method string, out any) {
	t.Helper()
	d.mu.Lock()
	raw, ok := d.params[method]
	d.mu.Unlock()
	if !ok {
		t.Fatalf("the stub never received %s", method)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode the params of %s: %v", method, err)
	}
}

// answered reports whether the stub was asked for one method.
func (d *capabilityDaemon) answered(method string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.params[method]
	return ok
}

// capabilitySnapshotAnswer is one capability picture: two MCP servers, one of
// them with a stored secret, a skill, an external skill source and one account
// whose skills conflict.
const capabilitySnapshotAnswer = `{
  "servers": [{
    "id": "github",
    "displayName": "GitHub",
    "enabled": true,
    "command": "npx",
    "args": ["-y", "server-github"],
    "env": {"LOG_LEVEL": "info"},
    "secretEnvKeys": ["GITHUB_TOKEN"],
    "readOnly": false,
    "exposure": "deferred",
    "scopes": ["global"],
    "delivery": "link",
    "health": "healthy",
    "toolCount": 12
  }, {
    "id": "notion",
    "enabled": false,
    "url": "https://mcp.notion.example/mcp",
    "secretHeaderKeys": ["Authorization"],
    "readOnly": true,
    "exposure": "auto",
    "health": "unreachable",
    "toolCount": 0,
    "error": "dial tcp: connection refused"
  }],
  "skills": [{
    "name": "release-notes",
    "description": "Writes the release notes of a version.",
    "layer": "canonical",
    "bodyTokens": 420,
    "lazyLoad": true,
    "triggers": ["release"]
  }],
  "skillSources": [{"path": "/srv/skills", "enabled": true, "label": "team"}],
  "placementMode": "symlink",
  "protectCanonicalReadOnly": true,
  "bindings": {
    "global": {"disableMcp": ["notion"]},
    "agents": {"claude": {"enableSkills": ["release-notes"]}},
    "accounts": {"acc-1": {"enableMcp": ["notion"], "readOnlyMcp": ["github"]}}
  },
  "accountSync": [{
    "accountId": "acc-1",
    "agent": "claude",
    "accountName": "Work",
    "status": "conflict",
    "mechanism": "symlink",
    "items": [{"skill": "release-notes", "target": "/acc/skills/release-notes", "status": "conflict", "mechanism": "symlink", "error": "the folder holds a file the daemon did not write"}]
  }]
}`

// capabilityModel is a Studio window on the stub, with the account list the
// Agents page needs so the per-account capability control can be opened.
func capabilityModel(t *testing.T, answers map[string]string) (*Model, *ui.Tester, *capabilityDaemon) {
	t.Helper()
	stub, link := capabilityStub(t, answers)
	model, tt := newTestWindow(t)
	model.mode = ModeLive
	model.live.link = link
	return model, tt, stub
}

// openMCPPage walks the settings navigation to the MCP page.
func openMCPPage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the MCP settings page")
}

// openSkillsPage walks the settings navigation to the Skills page, which opens
// on the catalog view.
func openSkillsPage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the Skills settings page")
}

// showSkillSourcesSync switches the Skills page to the view that holds the
// folders the catalog scans and the sync onto the isolated accounts.
func showSkillSourcesSync(t *testing.T, tt *ui.Tester) {
	t.Helper()
	pressInSettings(t, tt, "Show skill sources and sync")
}

// pressInSettings scrolls one control of the settings page into view and clicks
// it, the way a person would have to on a page longer than the panel.
func pressInSettings(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	reveal(t, tt, "Settings body", name)
	press(t, tt, name)
}

// TestCapabilitiesPageListsServersHealthToolsAndModes proves the Capabilities
// page draws every MCP server the daemon reported: its id and name, how healthy
// its pooled connection is, its transport, how many tools it announced and the
// exposure mode that is in force.
func TestCapabilitiesPageListsServersHealthToolsAndModes(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
	})
	openMCPPage(t, tt)
	if !stub.answered(daemonlink.MethodCapabilitySnapshot) {
		t.Fatalf("the page never asked the daemon for the capability picture")
	}
	if !model.capabilities.loaded {
		t.Fatalf("the capability picture never arrived")
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"GitHub", "github", "Healthy", "stdio", "12 tools", "Deferred", "notion", "Unreachable", "Read-only"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the MCP server list is missing %q: %q", want, texts)
		}
	}
	if strings.Contains(texts, "s3cr3t") {
		t.Errorf("a secret value reached the page: %q", texts)
	}
}

// TestCapabilitiesPageStaysUsableWithoutADaemon proves the page explains itself
// when the window has no background service to ask, instead of failing.
func TestCapabilitiesPageStaysUsableWithoutADaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	openMCPPage(t, tt)
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "The MCP servers show here once the background service runs.") {
		t.Errorf("the page does not explain the missing background service: %q", texts)
	}
	pressInSettings(t, tt, "Add an MCP server")
	if got := model.capabilities.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Errorf("notice = %q, want the not connected explanation", got)
	}
}

// TestMCPServerFormKeepsSecretsWriteOnly proves the edit form shows the key
// names the daemon holds a secret under and never a value, and that a secret
// typed into the form reaches the daemon in the upsert alone.
func TestMCPServerFormKeepsSecretsWriteOnly(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodMCPUpsert:          `{"id":"github","enabled":true,"command":"npx","secretEnvKeys":["GITHUB_TOKEN","NEW_TOKEN"],"health":"healthy"}`,
	})
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Edit the github MCP server")
	if !model.capabilities.mcp.open {
		t.Fatalf("the edit form of the github server never opened")
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "GITHUB_TOKEN") {
		t.Errorf("the form does not name the stored secret key: %q", texts)
	}
	if !strings.Contains(texts, "Stored secret environment keys") {
		t.Errorf("the form does not say the key is stored: %q", texts)
	}
	if !strings.Contains(texts, "Clear") {
		t.Errorf("the form offers no mark to forget a stored secret: %q", texts)
	}
	model.capabilities.mcp.secretEnv.Set("NEW_TOKEN=top-secret-value")
	pressInCatalogDrawer(t, tt, "Save the MCP server")
	var sent daemonlink.MCPServerUpsert
	stub.sent(t, daemonlink.MethodMCPUpsert, &sent)
	if sent.SecretEnv["NEW_TOKEN"] != "top-secret-value" {
		t.Errorf("the upsert carried %v, want the typed secret", sent.SecretEnv)
	}
	if sent.ID != "github" || sent.Command != "npx" {
		t.Errorf("the upsert carried %+v, want the github stdio server", sent)
	}
	if strings.Contains(strings.Join(tt.Texts(), " | "), "top-secret-value") {
		t.Errorf("the typed secret came back to the page")
	}
}

// TestMCPRowControlsWriteTheServerBack proves the row controls store what they
// change: the enabled switch, the exposure mode, and a probe that keeps its
// latency and tool count on the row.
func TestMCPRowControlsWriteTheServerBack(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodMCPUpsert:          `{"id":"github","enabled":false,"command":"npx","health":"healthy"}`,
		daemonlink.MethodMCPTest:            `{"id":"github","healthy":true,"latencyMs":38,"toolCount":2,"tools":["create_issue","list_issues"]}`,
		daemonlink.MethodMCPRemove:          `{"ok":true}`,
	})
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Turn the github MCP server on or off")
	var sent daemonlink.MCPServerUpsert
	stub.sent(t, daemonlink.MethodMCPUpsert, &sent)
	if sent.Enabled {
		t.Errorf("the upsert left the server enabled, want it turned off")
	}
	if len(sent.SecretEnv) != 0 || len(sent.SecretHeaders) != 0 {
		t.Errorf("the switch rewrote secrets: %v %v", sent.SecretEnv, sent.SecretHeaders)
	}
	pressInSettings(t, tt, "Expose the github tools as Eager")
	stub.sent(t, daemonlink.MethodMCPUpsert, &sent)
	if sent.Exposure != daemonlink.MCPExposureEager {
		t.Errorf("exposure sent = %q, want eager", sent.Exposure)
	}
	pressInSettings(t, tt, "Test the github MCP server")
	if got := model.capabilities.tests["github"]; !strings.Contains(got, "38 ms") || !strings.Contains(got, "2 tools") {
		t.Errorf("test answer = %q, want the latency and the tool count", got)
	}
	pressInSettings(t, tt, "Remove the github MCP server")
	if !stub.answered(daemonlink.MethodMCPRemove) {
		t.Errorf("the remove button never asked the daemon to remove the server")
	}
}

// TestSkillsCatalogWritesAndRemovesASkill proves the catalog view of the Skills
// page: the canonical skill with its size, the form that writes one and the mark
// that removes it.
func TestSkillsCatalogWritesAndRemovesASkill(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodSkillGet:           `{"name":"release-notes","description":"Writes the release notes of a version.","layer":"canonical","content":"# Release notes","triggers":["release"],"stackTags":["go"],"roles":["writer"],"disabled":false}`,
		daemonlink.MethodSkillUpsert:        `{"name":"deploy-notes","layer":"canonical"}`,
		daemonlink.MethodSkillRemove:        `{"ok":true}`,
	})
	openSkillsPage(t, tt)
	if got := model.capabilities.skillsSubTab.Peek(); got != skillsSubTabCatalog {
		t.Fatalf("the Skills page opened on %q, want the catalog", got)
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"release-notes", "420 tokens", "Lazy load", "canonical"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the Skills catalog is missing %q: %q", want, texts)
		}
	}
	pressInSettings(t, tt, "Edit the release-notes skill")
	if !model.capabilities.skill.open || !model.capabilities.skill.editing {
		t.Fatalf("the edit form of the release-notes skill never opened")
	}
	if got := model.capabilities.skill.name.Peek(); got != "release-notes" {
		t.Errorf("the edit form holds %q, want the skill the daemon sent", got)
	}
	pressInCatalogDrawer(t, tt, "Cancel editing the skill")
	pressInSettings(t, tt, "Add a canonical skill")
	model.capabilities.skill.name.Set("deploy-notes")
	pressInCatalogDrawer(t, tt, "Save the skill")
	var sent daemonlink.SkillUpsert
	stub.sent(t, daemonlink.MethodSkillUpsert, &sent)
	if sent.Name != "deploy-notes" || sent.Layer != "canonical" {
		t.Errorf("the skill upsert carried %+v, want the canonical deploy-notes skill", sent)
	}
	pressInSettings(t, tt, "Remove the release-notes skill")
	if !stub.answered(daemonlink.MethodSkillRemove) {
		t.Errorf("the remove button never asked the daemon to remove the skill")
	}
}

// TestSkillSourcesAndSyncViewProveTheFoldersAndTheProjection proves the Sources
// & Sync view of the Skills page: the external folder the catalog scans, the
// per-account sync state with its mechanism and the projection the Sync button
// asks for.
func TestSkillSourcesAndSyncView(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodSkillSync:          `[{"accountId":"acc-1","agent":"claude","accountName":"Work","status":"synced","mechanism":"copy","items":[{"skill":"release-notes","status":"synced","mechanism":"copy"}]}]`,
		daemonlink.MethodSkillSourcesSet:    `[{"path":"/srv/skills","enabled":true,"label":"team"},{"path":"/opt/more-skills","enabled":true}]`,
	})
	openSkillsPage(t, tt)
	showSkillSourcesSync(t, tt)
	if got := model.capabilities.skillsSubTab.Peek(); got != skillsSubTabSourcesSync {
		t.Fatalf("the Skills page stayed on %q, want the sources and sync view", got)
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"/srv/skills", "team", "Conflict", "Symlink", "Work"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the sources and sync view is missing %q: %q", want, texts)
		}
	}
	if !strings.Contains(texts, "the folder holds a file the daemon did not write") {
		t.Errorf("the sync card hides the reason a skill conflicted: %q", texts)
	}
	pressInSettings(t, tt, "Sync the canonical skills onto the accounts")
	if !stub.answered(daemonlink.MethodSkillSync) {
		t.Fatalf("the Sync button never asked the daemon to project the catalog")
	}
	if got := model.capabilities.snapshot.Peek().AccountSync; len(got) != 1 || got[0].Status != daemonlink.SkillSyncStatusSynced {
		t.Errorf("sync state = %+v, want the synced account the daemon reported", got)
	}
	pressInSettings(t, tt, "Project every skill again, even where the digest matches")
	if !stub.answered(daemonlink.MethodSkillSync) {
		t.Errorf("the Force sync button never asked the daemon to project the catalog again")
	}
	model.capabilities.sourcePath.Set("/opt/more-skills")
	pressInSettings(t, tt, "Add the skill source folder")
	var sent daemonlink.SkillSourcesSet
	stub.sent(t, daemonlink.MethodSkillSourcesSet, &sent)
	if len(sent.Sources) != 2 || sent.Sources[1].Path != "/opt/more-skills" {
		t.Errorf("skill sources sent = %+v, want the added folder after the stored one", sent.Sources)
	}
}

// capabilityImportPreviewAnswer is one masked preview that names an MCP server
// and a skill, with the conflict the two sources of the server cause and the one
// the two skill folders cause. Each wizard is meant to show the section of its
// own kind alone.
const capabilityImportPreviewAnswer = `{
  "mcp": {
    "servers": [{"preview": {"name": "github", "command": "npx", "args": ["-y", "server-github"], "secretEnvKeys": ["GITHUB_TOKEN"], "source": {"format": "claude-json", "path": "/srv/other/.claude.json", "pointer": "mcpServers.github"}, "status": "ready"}}],
    "conflicts": [{"kind": "duplicate-source", "subject": "github", "detail": "two sources declare github", "sources": []}],
    "sourcesScanned": 1
  },
  "skills": {
    "skills": [{"name": "release-notes", "path": "/srv/other/skills/release-notes/SKILL.md", "root": "/srv/other/skills", "source": {"format": "skill-dir", "path": "/srv/other/skills"}, "status": "ready"}],
    "conflicts": [{"kind": "name-collision", "subject": "release-notes", "detail": "two skill folders declare release-notes", "sources": []}],
    "rootsScanned": 1,
    "entriesVisited": 3
  }
}`

// capabilityImportApplyAnswer is the answer of an apply that stored the server,
// skipped the skill and refused one broken selection.
const capabilityImportApplyAnswer = `{"imported":[{"kind":"mcp","name":"github"}],"skipped":[{"kind":"skill","name":"release-notes"}],"failed":[{"selection":{"kind":"mcp","name":"broken"},"error":"the command is missing"}],"snapshot":` + capabilitySnapshotAnswer + `}`

// TestMCPImportWizardStaysCollapsedUntilOpened proves the import of the MCP page
// starts collapsed, so the server list keeps the page, and that the heading
// button opens the wizard of its own page alone.
func TestMCPImportWizardStaysCollapsedUntilOpened(t *testing.T) {
	model, tt, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
	})
	openMCPPage(t, tt)
	if model.capabilities.mcpImport.open || model.capabilities.skillImport.open {
		t.Fatalf("an import wizard started open")
	}
	if texts := strings.Join(tt.Texts(), " | "); strings.Contains(texts, "Copy existing MCP servers") {
		t.Errorf("the MCP import wizard is open before the button was pressed: %q", texts)
	}
	if _, ok := tt.Find("Custom config file path"); ok {
		t.Error("the MCP import wizard shows its path field before it was opened")
	}
	pressInSettings(t, tt, "Import MCP servers from other tools")
	if !model.capabilities.mcpImport.open {
		t.Fatal("the heading button never opened the MCP import wizard")
	}
	if model.capabilities.skillImport.open {
		t.Error("opening the MCP import wizard opened the skill import wizard too")
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "Copy existing MCP servers from another AI tool into HoneyComb.") {
		t.Errorf("the opened wizard does not say what it copies: %q", texts)
	}
	if !strings.Contains(texts, "Close import") {
		t.Errorf("the heading button does not offer to close the wizard: %q", texts)
	}
	pressInSettings(t, tt, "Import MCP servers from other tools")
	if model.capabilities.mcpImport.open {
		t.Error("the heading button never closed the MCP import wizard")
	}
}

// TestMCPImportWizardPreviewsAndApplies proves the masked import of the MCP
// page: the preview names the server and its masked secrets, the ticked
// candidate and the conflict strategy travel to the apply, and the answer of
// the daemon is shown.
func TestMCPImportWizardPreviewsAndApplies(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot:      capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
		daemonlink.MethodCapabilityImportApply:   capabilityImportApplyAnswer,
	})
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Import MCP servers from other tools")
	model.capabilities.mcpImport.path.Set("/srv/other/.claude.json")
	pressInSettings(t, tt, "Add the import source")
	pressInSettings(t, tt, "Preview the import")
	if !model.capabilities.mcpImport.previewed {
		t.Fatalf("the preview never arrived")
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"github", "1 masked secret(s)", "two sources declare github", "Selected"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the preview is missing %q: %q", want, texts)
		}
	}
	if strings.Contains(texts, "release-notes") {
		t.Errorf("the MCP wizard shows a skill candidate: %q", texts)
	}
	if strings.Contains(texts, "two skill folders declare release-notes") {
		t.Errorf("the MCP wizard shows a skill conflict: %q", texts)
	}
	if strings.Contains(texts, "Bearer ") {
		t.Errorf("a credential reached the preview: %q", texts)
	}
	pressInSettings(t, tt, "Resolve a conflict by overwrite")
	pressInSettings(t, tt, "Apply the import")
	var sent daemonlink.CapabilityImportApplyParams
	stub.sent(t, daemonlink.MethodCapabilityImportApply, &sent)
	if sent.OnConflict != daemonlink.CapabilityImportOverwrite {
		t.Errorf("conflict strategy = %q, want overwrite", sent.OnConflict)
	}
	if len(sent.Selections) != 1 || sent.Selections[0].Kind != daemonlink.CapabilityImportKindMCP || sent.Selections[0].Name != "github" {
		t.Errorf("selections = %+v, want the ticked github server alone", sent.Selections)
	}
	if len(sent.Sources) != 1 || sent.Sources[0].Path != "/srv/other/.claude.json" {
		t.Errorf("sources = %+v, want the added source", sent.Sources)
	}
	texts = strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"Imported 1, overwritten 0, skipped 1, failed 1.", "the command is missing"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the apply result is missing %q: %q", want, texts)
		}
	}
}

// TestSkillImportWizardPreviewsAndApplies proves the masked import of the Skills
// page: it stays collapsed until the heading button opens it, it previews the
// skill folder alone and it applies the ticked skill.
func TestSkillImportWizardPreviewsAndApplies(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot:      capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
		daemonlink.MethodCapabilityImportApply:   capabilityImportApplyAnswer,
	})
	openSkillsPage(t, tt)
	if model.capabilities.skillImport.open {
		t.Fatalf("the skill import wizard started open")
	}
	if texts := strings.Join(tt.Texts(), " | "); strings.Contains(texts, "Copy existing SKILL.md folders") {
		t.Errorf("the skill import wizard is open before the button was pressed: %q", texts)
	}
	pressInSettings(t, tt, "Import skills from other tools")
	if !model.capabilities.skillImport.open {
		t.Fatal("the heading button never opened the skill import wizard")
	}
	if model.capabilities.mcpImport.open {
		t.Error("opening the skill import wizard opened the MCP import wizard too")
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "Copy existing SKILL.md folders from another AI tool into HoneyComb. Original folders are never modified.") {
		t.Errorf("the opened wizard does not say what it copies: %q", texts)
	}
	model.capabilities.skillImport.path.Set("/srv/other/skills")
	pressInSettings(t, tt, "Add the import source")
	pressInSettings(t, tt, "Preview the import")
	if !model.capabilities.skillImport.previewed {
		t.Fatalf("the preview never arrived")
	}
	texts = strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"release-notes", "Selected"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the skill preview is missing %q: %q", want, texts)
		}
	}
	if strings.Contains(texts, "1 masked secret(s)") {
		t.Errorf("the skill wizard shows an MCP candidate: %q", texts)
	}
	if strings.Contains(texts, "two sources declare github") {
		t.Errorf("the skill wizard shows an MCP conflict: %q", texts)
	}
	pressInSettings(t, tt, "Apply the import")
	var sent daemonlink.CapabilityImportApplyParams
	stub.sent(t, daemonlink.MethodCapabilityImportApply, &sent)
	if len(sent.Selections) != 1 || sent.Selections[0].Kind != daemonlink.CapabilityImportKindSkill || sent.Selections[0].Name != "release-notes" {
		t.Errorf("selections = %+v, want the ticked release-notes skill alone", sent.Selections)
	}
	if len(sent.Sources) != 1 || sent.Sources[0].Path != "/srv/other/skills" {
		t.Errorf("sources = %+v, want the added folder", sent.Sources)
	}
}

// importShortcutLabel names the shortcut button of one preset the way the
// wizard of its kind offers it, so a test presses what a person presses.
func importShortcutLabel(preset capabilityImportPreset) string {
	return "Scan " + preset.Label + " for " + importKindNoun(preset.Kind)
}

// TestMCPImportShortcutButtonsScanTheInjectedHome proves the MCP wizard offers
// the config file of every other tool as a shortcut: one press resolves the
// path under the injected home folder, lists the source with its parser and
// previews it, so a person never types a path another tool already knows and no
// test reads the home of whoever runs it.
func TestMCPImportShortcutButtonsScanTheInjectedHome(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot:      capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
	})
	model.capabilities.homeDir = func() (string, error) { return fakeHome, nil }
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Import MCP servers from other tools")

	for _, preset := range mcpImportPresets() {
		if _, ok := tt.Find(importShortcutLabel(preset)); !ok {
			t.Errorf("the MCP wizard offers no shortcut for %s", preset.Label)
		}
	}
	if _, ok := tt.Find("Scan Claude Code for skills"); ok {
		t.Error("the MCP wizard offers a skill shortcut")
	}

	pressInSettings(t, tt, "Scan Cursor for MCP servers")
	want := filepath.Join(fakeHome, filepath.FromSlash(".cursor/mcp.json"))
	sources := model.capabilities.mcpImport.sources.Peek()
	if len(sources) != 1 {
		t.Fatalf("sources = %+v, want the cursor config file alone", sources)
	}
	if sources[0].Path != want || sources[0].Format != "cursor-json" || sources[0].Label != "Cursor" {
		t.Errorf("source = %+v, want %q parsed as cursor-json and labelled Cursor", sources[0], want)
	}
	if !model.capabilities.mcpImport.previewed {
		t.Fatal("the shortcut never previewed the source it listed")
	}
	var sent daemonlink.CapabilityImportPreviewParams
	stub.sent(t, daemonlink.MethodCapabilityImportPreview, &sent)
	if len(sent.Sources) != 1 || sent.Sources[0].Path != want {
		t.Errorf("preview sources = %+v, want %q", sent.Sources, want)
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "github") || !strings.Contains(texts, "Selected") {
		t.Errorf("the shortcut preview is missing the MCP candidate: %q", texts)
	}
	if strings.Contains(texts, "release-notes") {
		t.Errorf("the MCP shortcut preview shows a skill: %q", texts)
	}
	if len(model.capabilities.skillImport.sources.Peek()) != 0 || model.capabilities.skillImport.previewed {
		t.Error("the MCP shortcut reached the skill import wizard")
	}

	// A second press of the same shortcut keeps one source, so a person who
	// presses twice never lists the same config file twice.
	pressInSettings(t, tt, "Scan Cursor for MCP servers")
	if again := model.capabilities.mcpImport.sources.Peek(); len(again) != 1 {
		t.Errorf("sources after a second press = %+v, want the config file once", again)
	}
}

// TestSkillImportShortcutButtonsScanTheInjectedHome proves the Skills wizard
// offers the skill folder of every other tool as a shortcut: one press resolves
// the folder under the injected home folder, lists it and previews the skill
// alone.
func TestSkillImportShortcutButtonsScanTheInjectedHome(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot:      capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
	})
	model.capabilities.homeDir = func() (string, error) { return fakeHome, nil }
	openSkillsPage(t, tt)
	pressInSettings(t, tt, "Import skills from other tools")

	for _, preset := range skillImportPresets() {
		if _, ok := tt.Find(importShortcutLabel(preset)); !ok {
			t.Errorf("the Skills wizard offers no shortcut for %s", preset.Label)
		}
	}
	if _, ok := tt.Find("Scan OpenCode for MCP servers"); ok {
		t.Error("the Skills wizard offers an MCP shortcut")
	}

	pressInSettings(t, tt, "Scan Claude Code for skills")
	want := filepath.Join(fakeHome, filepath.FromSlash(".claude/skills"))
	sources := model.capabilities.skillImport.sources.Peek()
	if len(sources) != 1 {
		t.Fatalf("sources = %+v, want the claude skill folder alone", sources)
	}
	if sources[0].Path != want || sources[0].Format != "skill-dir" || sources[0].Label != "Claude Code" {
		t.Errorf("source = %+v, want %q scanned as skill-dir and labelled Claude Code", sources[0], want)
	}
	if !model.capabilities.skillImport.previewed {
		t.Fatal("the shortcut never previewed the folder it listed")
	}
	var sent daemonlink.CapabilityImportPreviewParams
	stub.sent(t, daemonlink.MethodCapabilityImportPreview, &sent)
	if len(sent.Sources) != 1 || sent.Sources[0].Path != want {
		t.Errorf("preview sources = %+v, want %q", sent.Sources, want)
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "release-notes") || !strings.Contains(texts, "Selected") {
		t.Errorf("the shortcut preview is missing the skill candidate: %q", texts)
	}
	if strings.Contains(texts, "1 masked secret(s)") {
		t.Errorf("the skill shortcut preview shows an MCP server: %q", texts)
	}
	if len(model.capabilities.mcpImport.sources.Peek()) != 0 || model.capabilities.mcpImport.previewed {
		t.Error("the skill shortcut reached the MCP import wizard")
	}
}

// TestImportShortcutRefusesTheOtherKind proves a shortcut never crosses the two
// wizards: the MCP wizard refuses a skill folder and the Skills wizard refuses
// a config file, so a source list holds the sources of its own kind alone.
func TestImportShortcutRefusesTheOtherKind(t *testing.T) {
	model, _, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
	})
	model.capabilities.homeDir = func() (string, error) { return fakeHome, nil }

	mcp := model.capabilities.mcpImport
	model.importFromPreset(mcp, skillImportPresets()[0])
	if len(mcp.sources.Peek()) != 0 || mcp.previewed {
		t.Errorf("the MCP wizard listed a skill folder: %+v", mcp.sources.Peek())
	}
	if !strings.Contains(mcp.problem, "Claude Code") || !strings.Contains(mcp.problem, "skills") {
		t.Errorf("problem = %q, want it to name the refused shortcut and its kind", mcp.problem)
	}

	skill := model.capabilities.skillImport
	model.importFromPreset(skill, mcpImportPresets()[0])
	if len(skill.sources.Peek()) != 0 || skill.previewed {
		t.Errorf("the Skills wizard listed a config file: %+v", skill.sources.Peek())
	}
	if !strings.Contains(skill.problem, "MCP servers") {
		t.Errorf("problem = %q, want it to name the kind the shortcut imports", skill.problem)
	}
}

// TestImportShortcutReportsABadHomeDirectory proves a shortcut that cannot
// resolve the home folder says why and lists nothing, rather than guessing a
// path under a home it never learned.
func TestImportShortcutReportsABadHomeDirectory(t *testing.T) {
	model, _, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
	})
	model.capabilities.homeDir = func() (string, error) { return "", errors.New("no home directory") }
	mcp := model.capabilities.mcpImport
	model.importFromPreset(mcp, mcpImportPresets()[0])
	if len(mcp.sources.Peek()) != 0 || mcp.previewed {
		t.Errorf("the shortcut listed a source without a home folder: %+v", mcp.sources.Peek())
	}
	if !strings.Contains(mcp.problem, "no home directory") {
		t.Errorf("problem = %q, want the failure of the home folder lookup", mcp.problem)
	}
}

// TestImportPreviewKeepsOneKindOfCandidateAndConflict proves the preview one
// wizard keeps carries its own kind alone: the MCP wizard lists the server and
// its conflict without the skill and its conflict, the Skills wizard the other
// way round, and the ticked set it seeds holds the ready candidates of that kind
// alone.
func TestImportPreviewKeepsOneKindOfCandidateAndConflict(t *testing.T) {
	model, _, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot:      capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: capabilityImportPreviewAnswer,
	})
	mcp := model.capabilities.mcpImport
	mcp.sources.Set([]daemonlink.CapabilityImportSource{{Path: "/srv/other/.claude.json", Format: "claude-json"}})
	model.previewCapabilityImport(mcp)
	mcpPreview := mcp.preview.Peek()
	if len(mcpPreview.MCP.Servers) != 1 || len(mcpPreview.MCP.Conflicts) != 1 {
		t.Errorf("the MCP wizard kept %+v, want the server and its conflict", mcpPreview.MCP)
	}
	if len(mcpPreview.Skills.Skills) != 0 || len(mcpPreview.Skills.Conflicts) != 0 {
		t.Errorf("the MCP wizard kept skills: %+v", mcpPreview.Skills)
	}
	if len(mcp.selections) != 1 {
		t.Errorf("ticked keys = %v, want the ready MCP server alone", mcp.selections)
	}

	skill := model.capabilities.skillImport
	skill.sources.Set([]daemonlink.CapabilityImportSource{{Path: "/srv/other/skills", Format: "skill-dir"}})
	model.previewCapabilityImport(skill)
	skillPreview := skill.preview.Peek()
	if len(skillPreview.Skills.Skills) != 1 || len(skillPreview.Skills.Conflicts) != 1 {
		t.Errorf("the Skills wizard kept %+v, want the skill and its conflict", skillPreview.Skills)
	}
	if len(skillPreview.MCP.Servers) != 0 || len(skillPreview.MCP.Conflicts) != 0 {
		t.Errorf("the Skills wizard kept MCP servers: %+v", skillPreview.MCP)
	}
	if len(skill.selections) != 1 {
		t.Errorf("ticked keys = %v, want the ready skill alone", skill.selections)
	}
}

// TestImportSelectionsKeepTheKindOfTheWizard proves an apply of one wizard
// carries the ticked candidates of its own kind alone, whatever else the ticked
// set of a mixed preview holds.
func TestImportSelectionsKeepTheKindOfTheWizard(t *testing.T) {
	model, _, _ := capabilityModel(t, nil)
	preview := mixedImportPreview()
	for _, kind := range []string{daemonlink.CapabilityImportKindMCP, daemonlink.CapabilityImportKindSkill} {
		state := newCapabilityImportState(kind)
		state.preview.Set(preview)
		for _, key := range capabilityImportReadyKeys(preview) {
			state.selections[key] = true
		}
		got := model.importSelections(state)
		if len(got) != 1 {
			t.Fatalf("importSelections(%q) = %+v, want the one ready candidate of that kind", kind, got)
		}
		if got[0].Kind != kind {
			t.Errorf("importSelections(%q) = %+v, want the %s candidate alone", kind, got, kind)
		}
	}
}

// TestAccountCapabilityOverridesWriteTheAccountLayer proves the per-account
// control of Settings > Agents: the effective list folds the global, agent and
// account layers, and turning a server off or tightening it to read-only writes
// the account layer of the bindings alone.
func TestAccountCapabilityOverridesWriteTheAccountLayer(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityBindingsSet: `{
		  "global": {"disableMcp": ["notion"]},
		  "agents": {"claude": {"enableSkills": ["release-notes"]}},
		  "accounts": {"acc-1": {"disableMcp": ["github"], "readOnlyMcp": ["github"]}}
		}`,
	})
	model.applyAccounts(daemonlink.Snapshot{Accounts: daemonlink.AccountList{
		Agents: []daemonlink.AccountAgent{{
			ID: "claude", DisplayName: "Claude Code", Supported: true,
			Accounts: []daemonlink.Account{{ID: "acc-1", Agent: "claude", Name: "Work"}},
		}},
	}}, model.beginAccountsRead())
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents settings page")
	press(t, tt, "Settings section Accounts")
	reveal(t, tt, "Settings body", "Capabilities of Work")
	press(t, tt, "Capabilities of Work")
	if !model.accountCapabilitiesOpen("acc-1") {
		t.Fatalf("the capability control of the Work account never opened")
	}
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "set by Account") {
		t.Errorf("the effective list does not say which layer decided: %q", texts)
	}
	pressInSettings(t, tt, "Turn the github MCP server on or off for Work")
	var sent daemonlink.CapabilityBindings
	stub.sent(t, daemonlink.MethodCapabilityBindingsSet, &sent)
	override := sent.Accounts["acc-1"]
	if len(override.DisableMCP) != 1 || override.DisableMCP[0] != "github" {
		t.Errorf("account layer = %+v, want github disabled", override)
	}
	if len(sent.Global.DisableMCP) != 1 || len(sent.Agents["claude"].EnableSkills) != 1 {
		t.Errorf("the other layers changed: %+v", sent)
	}
	pressInSettings(t, tt, "Turn the release-notes skill on or off for Work")
	stub.sent(t, daemonlink.MethodCapabilityBindingsSet, &sent)
	if got := sent.Accounts["acc-1"]; len(got.DisableSkills) != 1 || got.DisableSkills[0] != "release-notes" {
		t.Errorf("account skill layer = %+v, want release-notes disabled", got)
	}
	if got := model.capabilities.snapshot.Peek().Bindings.Account("acc-1"); len(got.DisableMCP) != 1 || len(got.ReadOnlyMCP) != 1 {
		t.Errorf("the page kept %+v, want the bindings the daemon stored", got)
	}
}

// TestDefaultAccountExplainsItsIsolation proves the default sign-in row of
// Settings > Agents says what it is and that HoneyComb never writes to the
// folder it already has.
func TestDefaultAccountExplainsItsIsolation(t *testing.T) {
	model, tt, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
	})
	model.applyAccounts(daemonlink.Snapshot{Accounts: daemonlink.AccountList{
		Agents: []daemonlink.AccountAgent{{ID: "claude", DisplayName: "Claude Code", Supported: true}},
	}}, model.beginAccountsRead())
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents settings page")
	press(t, tt, "Settings section Accounts")
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"Default account", "HoneyComb never writes to that folder", "dynamic injection"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the default account row is missing %q: %q", want, texts)
		}
	}
}

// TestCapabilityEventsReloadTheSnapshot proves the three capability events ask
// for a fresh capability picture: the daemon says the MCP servers, the skills or
// the projection onto an account changed, and the page reads the snapshot again.
func TestCapabilityEventsReloadTheSnapshot(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
	})
	openMCPPage(t, tt)
	before := len(tt.Texts())
	if before == 0 {
		t.Fatalf("the page rendered nothing")
	}
	model.capabilities.snapshot.Set(daemonlink.CapabilitySnapshot{})
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventMCPChanged}}, daemonlink.Snapshot{})
	waitUntil(t, tt, 3*time.Second, func() bool {
		return len(model.capabilities.snapshot.Peek().Servers) == 2
	}, "the capability picture to be read again after the MCP event")
	model.capabilities.snapshot.Set(daemonlink.CapabilitySnapshot{})
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventCapabilitySyncUpdated}}, daemonlink.Snapshot{})
	waitUntil(t, tt, 3*time.Second, func() bool {
		return len(model.capabilities.snapshot.Peek().AccountSync) == 1
	}, "the capability picture to be read again after the sync event")
	model.capabilities.snapshot.Set(daemonlink.CapabilitySnapshot{})
	model.applyEvents([]daemonlink.Event{{Type: daemonlink.EventSkillChanged}}, daemonlink.Snapshot{})
	waitUntil(t, tt, 3*time.Second, func() bool {
		return len(model.capabilities.snapshot.Peek().Skills) == 1
	}, "the capability picture to be read again after the skill event")
	if !stub.answered(daemonlink.MethodCapabilitySnapshot) {
		t.Errorf("the events never asked for the capability picture")
	}
}

// TestCapabilityParsingAndLabelsAreStable pins the parsing the forms depend on
// and the words the rows show, so a wording change is a test failure and not a
// silent gap.
func TestCapabilityParsingAndLabelsAreStable(t *testing.T) {
	if got := parseKeyValueLines("A=1\n# note\n\nB = two words\nbroken\n"); len(got) != 2 || got["A"] != "1" || got["B"] != "two words" {
		t.Errorf("parseKeyValueLines = %v, want A and B alone", got)
	}
	if got := parseHeaderLines("Accept: application/json\nAuthorization: Bearer x"); got["Authorization"] != "Bearer x" {
		t.Errorf("parseHeaderLines = %v, want the Authorization header", got)
	}
	if got := parseCapabilityList("one, two\nthree;four"); len(got) != 4 || got[3] != "four" {
		t.Errorf("parseCapabilityList = %v, want four items", got)
	}
	if got := parseCapabilityList("  ,  "); got != nil {
		t.Errorf("parseCapabilityList of a blank list = %v, want nil", got)
	}
	if got := formatKeyValueLines(map[string]string{"B": "2", "A": "1"}); got != "A=1\nB=2" {
		t.Errorf("formatKeyValueLines = %q, want the keys sorted", got)
	}
	if got := formatHeaderLines(map[string]string{"B": "2", "A": "1"}); got != "A: 1\nB: 2" {
		t.Errorf("formatHeaderLines = %q, want the keys sorted", got)
	}
	for value, want := range map[string]string{
		"":                        daemonlink.MCPExposureAuto,
		"eager":                   daemonlink.MCPExposureEager,
		"DEFERRED":                daemonlink.MCPExposureDeferred,
		"something else entirely": daemonlink.MCPExposureAuto,
	} {
		if got := capabilityExposure(value); got != want {
			t.Errorf("capabilityExposure(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{
		"healthy": "Healthy", "degraded": "Degraded", "unreachable": "Unreachable", "": "Unknown", "odd": "Unknown",
	} {
		if got := mcpHealthLabel(value); got != want {
			t.Errorf("mcpHealthLabel(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{
		"synced": "Synced", "conflict": "Conflict", "failed": "Failed", "pending": "Pending", "": "Unknown",
	} {
		if got := skillSyncStatusLabel(value); got != want {
			t.Errorf("skillSyncStatusLabel(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{
		"symlink": "Symlink", "junction": "Junction", "copy": "Copy", "": "",
	} {
		if got := skillSyncMechanismLabel(value); got != want {
			t.Errorf("skillSyncMechanismLabel(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{"skip": "Skip", "rename": "Rename", "overwrite": "Overwrite", "": "Skip"} {
		if got := strategyLabel(value); got != want {
			t.Errorf("strategyLabel(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{"ready": "Ready", "invalid": "Invalid", "disabled": "Disabled", "": "Unknown"} {
		if got := importStatusLabel(value); got != want {
			t.Errorf("importStatusLabel(%q) = %q, want %q", value, got, want)
		}
	}
}

// TestEffectiveCapabilitiesFoldTheScopeLayers pins the folding the per-account
// control shows: the narrowest layer wins, a read-only tightening is never
// lifted by a wider layer, and an empty override changes nothing.
func TestEffectiveCapabilitiesFoldTheScopeLayers(t *testing.T) {
	snapshot := daemonlink.CapabilitySnapshot{
		Servers: []daemonlink.ManagedMCPServerView{
			{ID: "github", Enabled: true},
			{ID: "notion", Enabled: false},
			{ID: "filesystem", Enabled: true, ReadOnly: true},
		},
		Skills: []daemonlink.SkillSummary{{Name: "release-notes"}, {Name: "legacy", Disabled: true}},
		Bindings: daemonlink.CapabilityBindings{
			Global: daemonlink.ScopeOverride{DisableMCP: []string{"notion"}, DisableSkills: []string{"legacy"}},
			Agents: map[string]daemonlink.ScopeOverride{
				"claude": {EnableMCP: []string{"notion"}, DisableMCP: []string{"filesystem"}},
			},
			Accounts: map[string]daemonlink.ScopeOverride{
				"acc-1": {EnableMCP: []string{"filesystem"}, ReadOnlyMCP: []string{"github"}, EnableSkills: []string{"legacy"}},
			},
		},
	}
	servers, skills := effectiveCapabilitiesFor(snapshot, "claude", "acc-1")
	byID := map[string]effectiveMCP{}
	for _, entry := range servers {
		byID[entry.Server.ID] = entry
	}
	if !byID["github"].Enabled || !byID["github"].ReadOnly || byID["github"].DecidedBy != "Account" {
		t.Errorf("github = %+v, want it enabled and read-only by the account layer", byID["github"])
	}
	if !byID["notion"].Enabled || byID["notion"].DecidedBy != "Agent" {
		t.Errorf("notion = %+v, want the agent layer to have turned it on", byID["notion"])
	}
	if !byID["filesystem"].Enabled || !byID["filesystem"].ReadOnly || byID["filesystem"].DecidedBy != "Account" {
		t.Errorf("filesystem = %+v, want the account layer to have turned it back on", byID["filesystem"])
	}
	byName := map[string]effectiveSkill{}
	for _, entry := range skills {
		byName[entry.Skill.Name] = entry
	}
	if !byName["release-notes"].Enabled {
		t.Errorf("release-notes = %+v, want it enabled", byName["release-notes"])
	}
	if !byName["legacy"].Enabled || byName["legacy"].DecidedBy != "Account" {
		t.Errorf("legacy = %+v, want the account layer to have turned it on", byName["legacy"])
	}
	// An account with no layer of its own inherits the global and agent layers.
	servers, _ = effectiveCapabilitiesFor(snapshot, "claude", "acc-other")
	for _, entry := range servers {
		if entry.Server.ID == "notion" && !entry.Enabled {
			t.Errorf("notion = %+v, want the agent layer to apply to every account of the agent", entry)
		}
		if entry.Server.ID == "filesystem" && entry.Enabled {
			t.Errorf("filesystem = %+v, want the agent layer to keep it off", entry)
		}
	}
}

// TestCapabilityScopeListsStaySorted proves the scope lists of one layer stay
// sorted and free of duplicates, so the same switch twice stores the same set.
func TestCapabilityScopeListsStaySorted(t *testing.T) {
	list := addCapabilityName(nil, "github")
	list = addCapabilityName(list, "notion")
	list = addCapabilityName(list, "github")
	if strings.Join(list, ",") != "github,notion" {
		t.Errorf("list = %v, want github then notion without a duplicate", list)
	}
	list = removeCapabilityName(list, "github")
	if strings.Join(list, ",") != "notion" {
		t.Errorf("list = %v, want notion alone", list)
	}
	if got := removeCapabilityName(list, "absent"); len(got) != 1 {
		t.Errorf("removing an absent name changed the list: %v", got)
	}
	if !scopeOverrideEmpty(daemonlink.ScopeOverride{}) {
		t.Errorf("an empty override should report empty")
	}
	if scopeOverrideEmpty(daemonlink.ScopeOverride{ReadOnlyMCP: []string{"github"}}) {
		t.Errorf("an override that tightens a server is not empty")
	}
}
