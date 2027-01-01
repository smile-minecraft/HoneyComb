package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/configstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// configOf reads the unified config through config.get.
func configOf(t *testing.T, started *testDaemon) configWire {
	t.Helper()
	raw, err := started.client.Call(context.Background(), methodConfigGet, nil)
	if err != nil {
		t.Fatalf("config.get error = %v", err)
	}
	var answer configWire
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("decoding config.get: %v", err)
	}
	return answer
}

// configSchemaOf reads the schema through config.schema.
func configSchemaOf(t *testing.T, started *testDaemon) client.ConfigSchemaView {
	t.Helper()
	raw, err := started.client.Call(context.Background(), client.MethodConfigSchema, nil)
	if err != nil {
		t.Fatalf("config.schema error = %v", err)
	}
	var view client.ConfigSchemaView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decoding config.schema: %v", err)
	}
	return view
}

// patchConfig applies one config patch over the local socket.
func patchConfig(t *testing.T, started *testDaemon, patch protocol.ConfigPatch) (protocol.ConfigPatchResult, error) {
	t.Helper()
	raw, err := started.client.Call(context.Background(), client.MethodConfigPatch, patch)
	if err != nil {
		return protocol.ConfigPatchResult{}, err
	}
	var result protocol.ConfigPatchResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decoding config.patch: %v", err)
	}
	return result, nil
}

// setMutation encodes one set mutation of a plain config field.
func setMutation(t *testing.T, path string, value any) protocol.ConfigMutation {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encoding %s: %v", path, err)
	}
	return protocol.ConfigMutation{Path: path, Op: protocol.ConfigMutationSet, Value: raw}
}

// The unified config of one data directory is served at revision 1 with the
// reflected schema, and a local caller may patch it.
func TestConfigSchemaAndGetServeTheUnifiedConfig(t *testing.T) {
	started := startTestDaemon(t, nil)
	view := configSchemaOf(t, started)
	if view.Revision != 1 {
		t.Fatalf("schema revision = %d, want 1", view.Revision)
	}
	if view.CallerScope != protocol.CallerScopeLocalStudio {
		t.Fatalf("schema caller scope = %q, want the local studio", view.CallerScope)
	}
	scale, ok := view.Schema.Field("appearance.uiScale")
	if !ok {
		t.Fatal("appearance.uiScale is missing from the served schema")
	}
	if scale.Minimum == nil || *scale.Minimum != configstore.MinUIScale {
		t.Fatalf("uiScale minimum = %v, want %v", scale.Minimum, configstore.MinUIScale)
	}
	answer := configOf(t, started)
	if answer.Revision != 1 || !answer.Writable {
		t.Fatalf("config.get = %+v, want revision 1 and a writable config", answer)
	}
	if answer.Config.Appearance.UIScale != 1 || answer.Config.Appearance.FontSize != 14 {
		t.Fatalf("defaults = %+v", answer.Config.Appearance)
	}
	if !answer.Config.Workspace.RequireTrust || !answer.Config.Workspace.LoopbackOnly {
		t.Fatalf("workspace trust boundary = %+v, want every boundary closed", answer.Config.Workspace)
	}
}

// A config.patch walks the revision forward, records the caller that made the
// change and is visible to the next read.
func TestConfigPatchAppliesAndRecordsTheCaller(t *testing.T) {
	started := startTestDaemon(t, nil)
	result, err := patchConfig(t, started, protocol.ConfigPatch{
		ExpectedRevision: 1,
		Mutations:        []protocol.ConfigMutation{setMutation(t, "appearance.fontSize", 18)},
		Reason:           "the studio font was too small",
	})
	if err != nil {
		t.Fatalf("config.patch error = %v", err)
	}
	if result.Revision != 2 || result.PreviousRevision != 1 {
		t.Fatalf("result = %+v, want revision 2 from 1", result)
	}
	if result.Origin.Kind != protocol.CallerScopeLocalStudio || strings.TrimSpace(result.Origin.ClientID) == "" {
		t.Fatalf("origin = %+v, want the local studio", result.Origin)
	}
	answer := configOf(t, started)
	if answer.Revision != 2 || answer.Config.Appearance.FontSize != 18 {
		t.Fatalf("config.get after the patch = %+v", answer.Config.Appearance)
	}
}

// The origin of a change is the caller the gateway resolved, never what the
// request claims: a client cannot make its change look like another one's.
func TestConfigPatchIgnoresAClaimedOrigin(t *testing.T) {
	started := startTestDaemon(t, nil)
	claimed := protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalLeadAgent,
		ClientID:  "not-this-client",
		SessionID: "not-this-session",
	}
	result, err := patchConfig(t, started, protocol.ConfigPatch{
		ExpectedRevision: 1,
		Origin:           claimed,
		Mutations:        []protocol.ConfigMutation{setMutation(t, "appearance.theme", "light")},
	})
	if err != nil {
		t.Fatalf("config.patch error = %v", err)
	}
	if result.Origin == claimed || result.Origin.Kind != protocol.CallerScopeLocalStudio {
		t.Fatalf("origin = %+v, want the caller the gateway resolved", result.Origin)
	}
}

// A patch built against a revision the config no longer carries is refused with
// the revision it is at now, so a client can rebuild instead of overwriting a
// change it never saw.
func TestConfigPatchRefusesAStaleRevision(t *testing.T) {
	started := startTestDaemon(t, nil)
	if _, err := patchConfig(t, started, protocol.ConfigPatch{
		ExpectedRevision: 1,
		Mutations:        []protocol.ConfigMutation{setMutation(t, "appearance.fontSize", 16)},
	}); err != nil {
		t.Fatalf("first config.patch error = %v", err)
	}
	_, err := patchConfig(t, started, protocol.ConfigPatch{
		ExpectedRevision: 1,
		Mutations:        []protocol.ConfigMutation{setMutation(t, "appearance.fontSize", 20)},
	})
	if err == nil {
		t.Fatal("a stale config.patch was accepted")
	}
	if !strings.Contains(err.Error(), "currentRevision 2") {
		t.Fatalf("stale patch error = %v, want the current revision", err)
	}
	if got := configOf(t, started).Config.Appearance.FontSize; got != 16 {
		t.Fatalf("fontSize = %d, want 16: a refused patch changes nothing", got)
	}
}

// The trust boundary of the workspace is read only for every caller, including
// the local studio, so no client and no tool can switch it off.
func TestConfigPatchRefusesTheTrustBoundary(t *testing.T) {
	started := startTestDaemon(t, nil)
	for _, path := range []string{"workspace.requireTrust", "workspace.loopbackOnly", "workspace.credentialsReadable"} {
		_, err := patchConfig(t, started, protocol.ConfigPatch{
			ExpectedRevision: 1,
			Mutations:        []protocol.ConfigMutation{setMutation(t, path, false)},
		})
		if err == nil {
			t.Fatalf("config.patch of %s was accepted", path)
		}
	}
	answer := configOf(t, started)
	if !answer.Config.Workspace.RequireTrust || !answer.Config.Workspace.LoopbackOnly {
		t.Fatalf("the workspace trust boundary changed: %+v", answer.Config.Workspace)
	}
	if answer.Revision != 1 {
		t.Fatalf("revision = %d, want 1: a refused patch writes nothing", answer.Revision)
	}
}

// A config.rollback restores the values of an earlier revision as a new revision
// of its own.
func TestConfigRollbackRestoresAnEarlierRevision(t *testing.T) {
	started := startTestDaemon(t, nil)
	if _, err := patchConfig(t, started, protocol.ConfigPatch{
		ExpectedRevision: 1,
		Mutations:        []protocol.ConfigMutation{setMutation(t, "appearance.fontSize", 22)},
	}); err != nil {
		t.Fatalf("config.patch error = %v", err)
	}
	raw, err := started.client.Call(context.Background(), client.MethodConfigRollback, protocol.ConfigRollback{
		ExpectedRevision: 2,
		TargetRevision:   1,
		Reason:           "the font was too large",
	})
	if err != nil {
		t.Fatalf("config.rollback error = %v", err)
	}
	var result protocol.ConfigRollbackResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decoding config.rollback: %v", err)
	}
	if result.Revision != 3 || result.TargetRevision != 1 {
		t.Fatalf("result = %+v, want revision 3 from target 1", result)
	}
	answer := configOf(t, started)
	if answer.Config.Appearance.FontSize != 14 {
		t.Fatalf("fontSize after the rollback = %d, want 14", answer.Config.Appearance.FontSize)
	}
	if answer.Revision != 3 {
		t.Fatalf("revision after the rollback = %d, want 3", answer.Revision)
	}
}

// The legacy studio.json of a data directory is folded into the unified config
// once, and the file is left where the studio still reads it.
func TestConfigStartFoldsLegacyStudioJSONIn(t *testing.T) {
	dir := t.TempDir()
	studio := `{"themeId":"light","uiScale":1.25,"uiFontSize":16}`
	if err := os.WriteFile(filepath.Join(dir, configstore.StudioConfigFileName), []byte(studio), 0o600); err != nil {
		t.Fatalf("writing studio.json: %v", err)
	}
	started := startTestDaemon(t, func(cfg *Config) {
		cfg.DataDir = dir
		cfg.SocketPath = filepath.Join(shortSocketDir(t), "config-migrate.sock")
	})
	answer := configOf(t, started)
	if answer.Config.Appearance.Theme != "light" || answer.Config.Appearance.UIScale != 1.25 || answer.Config.Appearance.FontSize != 16 {
		t.Fatalf("appearance after the migration = %+v", answer.Config.Appearance)
	}
	if answer.Revision != 2 {
		t.Fatalf("revision = %d, want 2: the migration is one revision of its own", answer.Revision)
	}
	if _, err := os.Stat(filepath.Join(dir, configstore.StudioConfigFileName)); err != nil {
		t.Fatalf("the legacy studio.json is gone: %v", err)
	}
	// Starting a second daemon on the same directory folds nothing in again.
	service, err := started.daemon.configService()
	if err != nil {
		t.Fatalf("configService error = %v", err)
	}
	result, err := configstore.MigrateStudioJSON(service.store, filepath.Join(dir, configstore.StudioConfigFileName))
	if err != nil {
		t.Fatalf("second migration error = %v", err)
	}
	if !result.AlreadyMigrated || result.Applied {
		t.Fatalf("second migration = %+v, want a no-op", result)
	}
}

// The ade_* methods belong to the lead agent of a project: a local studio call
// is refused by the guard rail, and the three forbidden methods are refused for
// every caller.
func TestADEConfigMethodsRefuseTheLocalStudioScope(t *testing.T) {
	started := startTestDaemon(t, nil)
	_, err := started.client.Call(context.Background(), "ade.config.get", nil)
	if err == nil {
		t.Fatal("ade.config.get served the local studio scope")
	}
	if !strings.Contains(err.Error(), "may not call ade.config.get") {
		t.Fatalf("ade.config.get error = %v, want a scope refusal", err)
	}
	_, err = started.client.Call(context.Background(), "ade.config.patch", map[string]any{
		"path":             "appearance.uiScale",
		"value":            1.5,
		"expectedRevision": 1,
	})
	if err == nil || !strings.Contains(err.Error(), "may not call ade.config.patch") {
		t.Fatalf("ade.config.patch error = %v, want a scope refusal", err)
	}
}

func TestADEForbiddenMethodsAreRefusedForEveryCaller(t *testing.T) {
	started := startTestDaemon(t, nil)
	for _, method := range []string{"ade.credential.read", "ade.workspace.trust", "ade.loopback.set"} {
		_, err := started.client.Call(context.Background(), method, map[string]any{
			"name":        "github.token",
			"projectPath": "/tmp/project",
			"enabled":     true,
		})
		if err == nil {
			t.Fatalf("%s was served", method)
		}
		if !strings.Contains(err.Error(), "never allowed") {
			t.Fatalf("%s error = %v, want a never allowed refusal", method, err)
		}
	}
}

// ade.confirm is the local half of an L2 rail: the person at this computer
// records a confirmation for one subject, and only then may a lead agent reload
// that exact plugin.
func TestADEConfirmRecordsAnL2Confirmation(t *testing.T) {
	started := startTestDaemon(t, nil)
	raw, err := started.client.Call(context.Background(), "ade.confirm", map[string]any{
		"method":  "ade.plugin.reload",
		"subject": "digest-of-one-plugin",
	})
	if err != nil {
		t.Fatalf("ade.confirm error = %v", err)
	}
	var answer struct {
		Confirmed bool   `json:"confirmed"`
		Method    string `json:"method"`
		Subject   string `json:"subject"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("decoding ade.confirm: %v", err)
	}
	if !answer.Confirmed || answer.Method != "ade.plugin.reload" || answer.Subject != "digest-of-one-plugin" {
		t.Fatalf("answer = %+v", answer)
	}
	service, err := started.daemon.configService()
	if err != nil {
		t.Fatalf("configService error = %v", err)
	}
	if !service.approvals.ApprovedSubject("ade.plugin.reload", "digest-of-one-plugin") {
		t.Fatal("the confirmation was not recorded in the shared book")
	}
	// A confirmation of an L1 method is refused: it needs none.
	if _, err := started.client.Call(context.Background(), "ade.confirm", map[string]any{
		"method":  "ade.config.patch",
		"subject": "appearance.uiScale",
	}); err == nil {
		t.Fatal("a confirmation of an L1 method was accepted")
	}
}

// The broker owned ade_* tools are installed on the firewall of the daemon and
// share the unified config with the RPC surface: a lead agent scales the
// interface through the tool surface and the config.get answer follows.
func TestADEBrokerToolsDriveTheUnifiedConfig(t *testing.T) {
	started := startTestDaemon(t, nil)
	lead := capbroker.SessionContext{
		Token:       "lead-token",
		Role:        protocol.RunRoleLead,
		ProjectID:   "alpha",
		Actor:       "lead-1",
		CallerScope: protocol.CallerScopeLocalLeadAgent,
	}
	ctx := context.Background()
	// The surface is deferred: the tool is not in the list until it is searched.
	tools, err := started.daemon.firewall.ListTools(ctx, lead)
	if err != nil {
		t.Fatalf("ListTools error = %v", err)
	}
	for _, tool := range tools {
		if tool.Name == capbroker.ADEToolConfigPatch {
			t.Fatalf("%s is in the tool list before it was searched", tool.Name)
		}
	}
	if _, err := started.daemon.firewall.CallTool(ctx, lead, capbroker.ToolSearchToolName, map[string]any{"query": "ade appearance"}); err != nil {
		t.Fatalf("tool search error = %v", err)
	}
	tools, err = started.daemon.firewall.ListTools(ctx, lead)
	if err != nil {
		t.Fatalf("ListTools after the search error = %v", err)
	}
	found := false
	for _, tool := range tools {
		if tool.Name == capbroker.ADEToolConfigPatch {
			found = true
		}
	}
	if !found {
		t.Fatal("the search did not unlock ade_config_patch")
	}
	result, err := started.daemon.firewall.CallTool(ctx, lead, capbroker.ADEToolConfigPatch, map[string]any{
		"path":             "appearance.uiScale",
		"value":            1.5,
		"expectedRevision": 1,
		"reason":           "the code panel is cramped",
	})
	if err != nil {
		t.Fatalf("ade_config_patch error = %v", err)
	}
	if result.IsError {
		t.Fatalf("ade_config_patch answered an error: %s", result.Content)
	}
	answer := configOf(t, started)
	if answer.Config.Appearance.UIScale != 1.5 {
		t.Fatalf("uiScale = %v, want 1.5", answer.Config.Appearance.UIScale)
	}
	if answer.Revision != 2 {
		t.Fatalf("revision = %d, want 2", answer.Revision)
	}
	// The appearance reset undoes the change, which is the one click undo of the
	// L1 rail.
	if _, err := started.daemon.firewall.CallTool(ctx, lead, capbroker.ADEToolAppearanceReset, map[string]any{
		"expectedRevision": 2,
	}); err != nil {
		t.Fatalf("ade_appearance_reset error = %v", err)
	}
	answer = configOf(t, started)
	if answer.Config.Appearance.UIScale != 1 {
		t.Fatalf("uiScale after the reset = %v, want 1", answer.Config.Appearance.UIScale)
	}
	// A worker never reaches the surface at all.
	worker := capbroker.SessionContext{Token: "worker-token", Role: protocol.RunRoleWorker, ProjectID: "alpha", Actor: "workbee"}
	if _, err := started.daemon.firewall.CallTool(ctx, worker, capbroker.ADEToolConfigGet, nil); err == nil {
		t.Fatal("a worker reached the ade_* tool surface")
	}
}

// A hand edited config file is folded in as its own revision, so the clients
// follow the edit without a restart.
func TestConfigHotReloadFoldsInAHandEditedFile(t *testing.T) {
	started := startTestDaemon(t, nil)
	service, err := started.daemon.configService()
	if err != nil {
		t.Fatalf("configService error = %v", err)
	}
	raw, err := os.ReadFile(service.store.Path())
	if err != nil {
		t.Fatalf("reading the config file: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decoding the config file: %v", err)
	}
	values, ok := document["values"].(map[string]any)
	if !ok {
		t.Fatalf("the config file carries no values: %v", document)
	}
	values["appearance"] = map[string]any{
		"theme":    "light",
		"uiScale":  1.25,
		"fontSize": 15,
		"colors":   map[string]any{},
	}
	edited, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the edited config: %v", err)
	}
	names := make(chan struct{}, 1)
	service.store.Subscribe(func(event protocol.ConfigChangedEvent) {
		select {
		case names <- struct{}{}:
		default:
		}
	})
	temp := service.store.Path() + ".tmp"
	if err := os.WriteFile(temp, edited, 0o600); err != nil {
		t.Fatalf("writing the edited config: %v", err)
	}
	if err := os.Rename(temp, service.store.Path()); err != nil {
		t.Fatalf("replacing the config file: %v", err)
	}
	select {
	case <-names:
	case <-time.After(hotReloadDeadline):
		t.Fatal("the hand edited config was never folded in")
	}
	answer := configOf(t, started)
	if answer.Config.Appearance.Theme != "light" {
		t.Fatalf("theme after the hand edit = %q, want light", answer.Config.Appearance.Theme)
	}
}

// hotReloadDeadline is how long one hot reload test waits for the watcher to
// fold a hand edited file in.
const hotReloadDeadline = 5 * time.Second
