package studio

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// openCapabilitiesPage walks the settings navigation to the Capabilities page.
func openCapabilitiesPage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the Capabilities settings page")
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
	openCapabilitiesPage(t, tt)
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
	openCapabilitiesPage(t, tt)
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
	openCapabilitiesPage(t, tt)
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
	pressInSettings(t, tt, "Save the MCP server")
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
	openCapabilitiesPage(t, tt)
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

// TestSkillCatalogAndSyncStateProveTheCatalogAndItsProjection proves the Skills
// and Skill sync cards: the canonical skill with its size, the external folder
// the catalog scans, the per-account sync state with its mechanism and the
// projection the Sync button asks for.
func TestSkillCatalogAndSyncState(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodSkillSync:          `[{"accountId":"acc-1","agent":"claude","accountName":"Work","status":"synced","mechanism":"copy","items":[{"skill":"release-notes","status":"synced","mechanism":"copy"}]}]`,
		daemonlink.MethodSkillSourcesSet:    `[{"path":"/srv/skills","enabled":true,"label":"team"},{"path":"/opt/more-skills","enabled":true}]`,
	})
	openCapabilitiesPage(t, tt)
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"release-notes", "420 tokens", "Lazy load", "canonical", "Conflict", "Symlink", "/srv/skills", "team"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the Skills cards are missing %q: %q", want, texts)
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
	model.capabilities.sourcePath.Set("/opt/more-skills")
	pressInSettings(t, tt, "Add the skill source folder")
	var sent daemonlink.SkillSourcesSet
	stub.sent(t, daemonlink.MethodSkillSourcesSet, &sent)
	if len(sent.Sources) != 2 || sent.Sources[1].Path != "/opt/more-skills" {
		t.Errorf("skill sources sent = %+v, want the added folder after the stored one", sent.Sources)
	}
}

// TestCapabilityImportPreviewAndApply proves the masked import wizard: the
// preview names the candidates and their masked secrets, the ticked candidate
// and the conflict strategy travel to the apply, and the answer of the daemon
// is shown.
func TestCapabilityImportPreviewAndApply(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodCapabilityImportPreview: `{
		  "mcp": {
		    "servers": [{"preview": {"name": "github", "command": "npx", "args": ["-y", "server-github"], "secretEnvKeys": ["GITHUB_TOKEN"], "source": {"format": "claude-json", "path": "/srv/other/.claude.json", "pointer": "mcpServers.github"}, "status": "ready"}}],
		    "conflicts": [{"kind": "duplicate-source", "subject": "github", "detail": "two sources declare github", "sources": []}],
		    "sourcesScanned": 1
		  },
		  "skills": {
		    "skills": [{"name": "release-notes", "path": "/srv/other/skills/release-notes/SKILL.md", "root": "/srv/other/skills", "source": {"format": "skill-dir", "path": "/srv/other/skills"}, "status": "ready"}],
		    "rootsScanned": 1,
		    "entriesVisited": 3
		  }
		}`,
		daemonlink.MethodCapabilityImportApply: `{"imported":[{"kind":"mcp","name":"github"}],"skipped":[{"kind":"skill","name":"release-notes"}],"failed":[{"selection":{"kind":"mcp","name":"broken"},"error":"the command is missing"}],"snapshot":` + capabilitySnapshotAnswer + `}`,
	})
	openCapabilitiesPage(t, tt)
	model.capabilities.imports.path.Set("/srv/other/.claude.json")
	pressInSettings(t, tt, "Add the import source")
	pressInSettings(t, tt, "Preview the import")
	if !model.capabilities.imports.previewed {
		t.Fatalf("the preview never arrived")
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"github", "1 masked secret(s)", "release-notes", "two sources declare github", "Selected"} {
		if !strings.Contains(texts, want) {
			t.Errorf("the preview is missing %q: %q", want, texts)
		}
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
	if len(sent.Selections) != 2 {
		t.Errorf("selections = %+v, want the ticked server and skill", sent.Selections)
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
	openCapabilitiesPage(t, tt)
	press(t, tt, "Open the Agents settings page")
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
	openCapabilitiesPage(t, tt)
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
