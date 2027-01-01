package capbroker

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/configstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeADEBackend is an in-process ADEBackend that records what the tool surface
// asked it to do, so a test can assert that a refused call never reached it.
type fakeADEBackend struct {
	mu          sync.Mutex
	appearance  ADEAppearance
	revision    int64
	patches     []ADEPatchRequest
	resets      int
	pluginCalls []ADEPluginRequest
	bindings    map[string]ADEPluginBinding
}

func newFakeADEBackend() *fakeADEBackend {
	return &fakeADEBackend{
		appearance: ADEAppearance{Theme: "dark", UIScale: 1, FontSize: 14},
		revision:   3,
		bindings:   map[string]ADEPluginBinding{},
	}
}

func (b *fakeADEBackend) ADEAppearance() (ADEAppearance, int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.appearance, b.revision, nil
}

func (b *fakeADEBackend) ADEPatch(req ADEPatchRequest) (ADEPatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.patches = append(b.patches, req)
	previous := b.revision
	b.revision++
	return ADEPatchResult{
		Revision:         b.revision,
		PreviousRevision: previous,
		Applied:          []string{req.Path},
		ChangedAt:        time.Now().UTC(),
	}, nil
}

func (b *fakeADEBackend) ADEResetAppearance(_ protocol.ConfigOrigin, _ int64) (ADEPatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resets++
	previous := b.revision
	b.revision++
	return ADEPatchResult{Revision: b.revision, PreviousRevision: previous, ChangedAt: time.Now().UTC()}, nil
}

func (b *fakeADEBackend) ADEPluginBinding(pluginID string) (ADEPluginBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	binding, ok := b.bindings[pluginID]
	if !ok {
		return ADEPluginBinding{}, &PolicyError{Tool: "", Server: BuiltinServer, Role: "", Reason: "unknown plugin " + pluginID}
	}
	return binding, nil
}

func (b *fakeADEBackend) ADEPluginReload(_ context.Context, req ADEPluginRequest) (ADEPluginResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pluginCalls = append(b.pluginCalls, req)
	return ADEPluginResult{PluginID: req.PluginID, Generation: 2, Reloaded: true, Binding: req.Binding}, nil
}

func (b *fakeADEBackend) ADEPluginEnable(_ context.Context, req ADEPluginRequest) (ADEPluginResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pluginCalls = append(b.pluginCalls, req)
	return ADEPluginResult{PluginID: req.PluginID, Enabled: true, Binding: req.Binding}, nil
}

func newADEFirewall(t *testing.T, backend ADEBackend, approvals *gateway.ADEApprovals) *Firewall {
	t.Helper()
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if err := fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	if err := RegisterADETools(fw, backend, approvals); err != nil {
		t.Fatalf("RegisterADETools: %v", err)
	}
	return fw
}

// leadSession builds the session of a lead agent of one project.
func leadSession(project, actor string) SessionContext {
	return SessionContext{
		Token:       "token-" + actor,
		Role:        protocol.RunRoleLead,
		ProjectID:   project,
		Actor:       actor,
		CallerScope: protocol.CallerScopeLocalLeadAgent,
	}
}

// adeToolNames lists the tool names of one exposed tool list.
func adeToolNames(tools []ExposedTool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

// The ade_* surface is deferred: a lead agent does not see it until it looked
// for it, which is what keeps an agent from changing the settings of this
// computer by accident.
func TestADEToolsAreDeferredUntilSearched(t *testing.T) {
	fw := newADEFirewall(t, newFakeADEBackend(), nil)
	lead := leadSession("alpha", "lead-1")

	before, err := fw.ListTools(context.Background(), lead)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if slices.Contains(adeToolNames(before), ADEToolConfigPatch) {
		t.Fatalf("ade_config_patch was in the tool list before a search: %v", adeToolNames(before))
	}

	result, err := fw.CallTool(context.Background(), lead, ToolSearchToolName, map[string]any{"query": "ade appearance settings"})
	if err != nil {
		t.Fatalf("tool search: %v", err)
	}
	if result.IsError {
		t.Fatalf("tool search answered an error: %s", resultText(result))
	}
	if !strings.Contains(resultText(result), ADEToolConfigPatch) {
		t.Fatalf("tool search did not find ade_config_patch: %s", resultText(result))
	}

	after, err := fw.ListTools(context.Background(), lead)
	if err != nil {
		t.Fatalf("ListTools after search: %v", err)
	}
	names := adeToolNames(after)
	if !slices.Contains(names, ADEToolConfigPatch) {
		t.Fatalf("ade_config_patch was not unlocked by the search: %v", names)
	}
}

// The ade_* surface never appears for a role that is not the lead agent, not
// even through honeycomb_tool_search.
func TestADEToolsAreHiddenFromOtherRoles(t *testing.T) {
	fw := newADEFirewall(t, newFakeADEBackend(), nil)
	worker := SessionContext{Token: "token-worker", Role: protocol.RunRoleWorker, ProjectID: "alpha", Actor: "workbee"}
	result, err := fw.CallTool(context.Background(), worker, ToolSearchToolName, map[string]any{"query": "ade settings"})
	if err != nil {
		t.Fatalf("tool search: %v", err)
	}
	if strings.Contains(resultText(result), "ade_") {
		t.Fatalf("a worker found the ade_* surface: %s", resultText(result))
	}
	tools, err := fw.ListTools(context.Background(), worker)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	for _, name := range adeToolNames(tools) {
		if IsADETool(name) {
			t.Fatalf("a worker sees %s", name)
		}
	}
}

// A session that declares a caller scope other than local-lead-agent never sees
// the surface, whatever its role says.
func TestADEToolsRefuseANonLeadCallerScope(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	sess := leadSession("alpha", "lead-1")
	sess.CallerScope = protocol.CallerScopeLocalStudio
	_, err := fw.CallTool(context.Background(), sess, ADEToolConfigGet, nil)
	requirePolicyError(t, err, ADEToolConfigGet, protocol.RunRoleLead)
}

// A bot is a read only role, so the firewall refuses the ade_* tools before the
// handler ever runs.
func TestADEToolsRefuseAReadOnlyRole(t *testing.T) {
	fw := newADEFirewall(t, newFakeADEBackend(), nil)
	bot := SessionContext{Token: "token-bot", Role: protocol.RunRoleBot, ProjectID: "alpha", Actor: "bot"}
	_, err := fw.CallTool(context.Background(), bot, ADEToolConfigGet, nil)
	requirePolicyError(t, err, ADEToolConfigGet, protocol.RunRoleBot)
}

func TestADEConfigGetAnswersAppearanceAndBounds(t *testing.T) {
	fw := newADEFirewall(t, newFakeADEBackend(), nil)
	result, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigGet, nil)
	if err != nil {
		t.Fatalf("ade_config_get: %v", err)
	}
	decoded := decodeMergeTrainResult(t, result)
	if decoded["revision"].(float64) != 3 {
		t.Fatalf("revision = %v, want 3", decoded["revision"])
	}
	bounds, ok := decoded["bounds"].(map[string]any)
	if !ok {
		t.Fatalf("answer carries no bounds: %v", decoded)
	}
	if bounds["uiScaleMin"].(float64) != configstore.MinUIScale || bounds["uiScaleMax"].(float64) != configstore.MaxUIScale {
		t.Fatalf("ui scale bounds = %v..%v", bounds["uiScaleMin"], bounds["uiScaleMax"])
	}
	if bounds["fontSizeMin"].(float64) != configstore.MinFontSize || bounds["fontSizeMax"].(float64) != configstore.MaxFontSize {
		t.Fatalf("font size bounds = %v..%v", bounds["fontSizeMin"], bounds["fontSizeMax"])
	}
	if bounds["contrastMin"].(float64) != configstore.MinContrastRatio {
		t.Fatalf("contrast bound = %v, want %v", bounds["contrastMin"], configstore.MinContrastRatio)
	}
}

// L1: a value inside the bounds is applied, and an agent change is recorded with
// the lead agent as its origin.
func TestADEConfigPatchAppliesAnL1Value(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	args := map[string]any{
		"path":             "appearance.uiScale",
		"value":            1.5,
		"expectedRevision": float64(3),
		"reason":           "the code panel is cramped",
	}
	result, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigPatch, args)
	if err != nil {
		t.Fatalf("ade_config_patch: %v", err)
	}
	if result.IsError {
		t.Fatalf("ade_config_patch answered an error: %s", resultText(result))
	}
	if len(backend.patches) != 1 {
		t.Fatalf("backend patches = %d, want 1", len(backend.patches))
	}
	patch := backend.patches[0]
	if patch.Origin.Kind != protocol.CallerScopeLocalLeadAgent {
		t.Fatalf("origin kind = %q, want the lead agent", patch.Origin.Kind)
	}
	if err := patch.Origin.Validate(); err != nil {
		t.Fatalf("origin is not valid: %v", err)
	}
}

// L1: the bounds of the zoom factor and the font size are enforced by the tool
// surface itself.
func TestADEConfigPatchRefusesOutOfRangeValues(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	cases := []struct {
		name  string
		path  string
		value any
	}{
		{"scale too small", "appearance.uiScale", 0.5},
		{"scale too large", "appearance.uiScale", 2.5},
		{"font too small", "appearance.fontSize", 9},
		{"font too large", "appearance.fontSize", 33},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"path": tc.path, "value": tc.value, "expectedRevision": float64(3)}
			_, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigPatch, args)
			requirePolicyError(t, err, ADEToolConfigPatch, protocol.RunRoleLead)
		})
	}
	if len(backend.patches) != 0 {
		t.Fatalf("a refused patch reached the backend: %+v", backend.patches)
	}
}

// L1: a custom colour pair below the WCAG contrast ratio is refused.
func TestADEConfigPatchRefusesLowContrastColours(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	args := map[string]any{
		"path":             "appearance.colors",
		"key":              "editor.foreground",
		"value":            map[string]any{"foreground": "#777777", "background": "#888888"},
		"expectedRevision": float64(3),
	}
	_, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigPatch, args)
	requirePolicyError(t, err, ADEToolConfigPatch, protocol.RunRoleLead)
	if len(backend.patches) != 0 {
		t.Fatalf("a low contrast patch reached the backend: %+v", backend.patches)
	}
	args["value"] = map[string]any{"foreground": "#f5f5f5", "background": "#101010"}
	result, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigPatch, args)
	if err != nil {
		t.Fatalf("readable colour patch: %v", err)
	}
	if result.IsError {
		t.Fatalf("readable colour patch answered an error: %s", resultText(result))
	}
	if len(backend.patches) != 1 || backend.patches[0].Key != "editor.foreground" {
		t.Fatalf("backend patches = %+v", backend.patches)
	}
}

// L3: the trust boundary of the workspace is not an appearance setting, so the
// tool surface refuses the path before the config store sees it.
func TestADEConfigPatchRefusesNonAppearancePaths(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	for _, path := range []string{"workspace.requireTrust", "workspace.loopbackOnly", "plugins.reloadOnChange"} {
		args := map[string]any{"path": path, "value": true, "expectedRevision": float64(3)}
		_, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolConfigPatch, args)
		requirePolicyError(t, err, ADEToolConfigPatch, protocol.RunRoleLead)
	}
	if len(backend.patches) != 0 {
		t.Fatalf("a patch outside the appearance settings reached the backend: %+v", backend.patches)
	}
}

func TestADEAppearanceResetUndoesAnL1Change(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	result, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolAppearanceReset,
		map[string]any{"expectedRevision": float64(3)})
	if err != nil {
		t.Fatalf("ade_appearance_reset: %v", err)
	}
	if result.IsError {
		t.Fatalf("ade_appearance_reset answered an error: %s", resultText(result))
	}
	if backend.resets != 1 {
		t.Fatalf("resets = %d, want 1", backend.resets)
	}
	// The studio is the surface whose emergency shortcut resets the appearance,
	// so the tool surface of the lead agent is the only one that has to be open.
	_, err = fw.CallTool(context.Background(), SessionContext{
		Token: "token-cli", Role: protocol.RunRoleLead, ProjectID: "alpha", Actor: "cli-lead",
	}, ADEToolAppearanceReset, map[string]any{"expectedRevision": float64(3)})
	if err != nil {
		t.Fatalf("reset without a declared caller scope: %v", err)
	}
}

// L2: a plugin reload is bound to the permission set and the file hash of the
// plugin, and it needs a confirmation for exactly that binding.
func TestADEPluginReloadNeedsAConfirmationForTheBinding(t *testing.T) {
	backend := newFakeADEBackend()
	binding := ADEPluginBinding{
		PluginID:    "ccswitch",
		Permissions: []string{"fs.read:plugins", "net.none"},
		FileHash:    "hash-a",
		Digest:      "digest-a",
	}
	backend.bindings["ccswitch"] = binding
	approvals := gateway.NewADEApprovals()
	fw := newADEFirewall(t, backend, approvals)
	lead := leadSession("alpha", "lead-1")
	args := map[string]any{"pluginId": "ccswitch", "bindingDigest": "digest-a"}

	// Without a confirmation the call is refused.
	_, err := fw.CallTool(context.Background(), lead, ADEToolPluginReload, args)
	requirePolicyError(t, err, ADEToolPluginReload, protocol.RunRoleLead)
	if len(backend.pluginCalls) != 0 {
		t.Fatalf("an unconfirmed reload reached the backend: %+v", backend.pluginCalls)
	}

	// A binding digest that does not match the plugin on disk is refused: the
	// files or the permissions changed since the agent read them.
	if err := approvals.Grant(gateway.ADEApproval{
		Method:     gateway.MethodADEPluginReload,
		Subject:    binding.Digest,
		ApprovedBy: protocol.CallerScopeLocalStudio,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	_, err = fw.CallTool(context.Background(), lead, ADEToolPluginReload,
		map[string]any{"pluginId": "ccswitch", "bindingDigest": "digest-old"})
	requirePolicyError(t, err, ADEToolPluginReload, protocol.RunRoleLead)

	// The confirmation is single use, so it was not spent by the refused call.
	if err := approvals.Grant(gateway.ADEApproval{
		Method:     gateway.MethodADEPluginReload,
		Subject:    binding.Digest,
		ApprovedBy: protocol.CallerScopeLocalStudio,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	result, err := fw.CallTool(context.Background(), lead, ADEToolPluginReload, args)
	if err != nil {
		t.Fatalf("confirmed reload: %v", err)
	}
	if result.IsError {
		t.Fatalf("confirmed reload answered an error: %s", resultText(result))
	}
	if len(backend.pluginCalls) != 1 {
		t.Fatalf("backend reloads = %d, want 1", len(backend.pluginCalls))
	}
	// The confirmation is spent, so the same reload needs a new one.
	_, err = fw.CallTool(context.Background(), lead, ADEToolPluginReload, args)
	requirePolicyError(t, err, ADEToolPluginReload, protocol.RunRoleLead)
}

// L2: a plugin whose permissions grew or whose files changed is a new binding,
// so the confirmation of the earlier version does not carry over.
func TestADEPluginReloadRefusesAWidenedPermissionSet(t *testing.T) {
	backend := newFakeADEBackend()
	approvals := gateway.NewADEApprovals()
	if err := approvals.Grant(gateway.ADEApproval{
		Method:     gateway.MethodADEPluginEnable,
		Subject:    "digest-before",
		ApprovedBy: protocol.CallerScopeLocalStudio,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	backend.bindings["ccswitch"] = ADEPluginBinding{
		PluginID:    "ccswitch",
		Permissions: []string{"fs.read:plugins", "net.none", "shell.exec"},
		FileHash:    "hash-b",
		Digest:      "digest-after",
	}
	fw := newADEFirewall(t, backend, approvals)
	// The agent still names the digest it read before the plugin changed.
	_, err := fw.CallTool(context.Background(), leadSession("alpha", "lead-1"), ADEToolPluginEnable,
		map[string]any{"pluginId": "ccswitch", "bindingDigest": "digest-before"})
	if err == nil {
		t.Fatal("a plugin whose binding changed was enabled on the old confirmation")
	}
	if len(backend.pluginCalls) != 0 {
		t.Fatalf("a widened plugin reached the backend: %+v", backend.pluginCalls)
	}
}

// L3: the three forbidden tools answer a policy refusal for every caller.
func TestADEL3ToolsAreAlwaysRefused(t *testing.T) {
	backend := newFakeADEBackend()
	fw := newADEFirewall(t, backend, nil)
	lead := leadSession("alpha", "lead-1")
	for _, tool := range []string{ADEToolCredentialRead, ADEToolWorkspaceTrust, ADEToolLoopbackSet} {
		result, err := fw.CallTool(context.Background(), lead, tool, map[string]any{
			"name":        "github.token",
			"projectPath": "/tmp/project",
			"enabled":     true,
			"address":     "0.0.0.0:7727",
		})
		if err == nil {
			t.Fatalf("%s was served: %s", tool, resultText(result))
		}
		requirePolicyError(t, err, tool, protocol.RunRoleLead)
		if !strings.Contains(err.Error(), "never allowed") {
			t.Fatalf("%s refusal = %v, want a never allowed message", tool, err)
		}
	}
}

// The tool descriptions of the forbidden tools say so, so an agent reading the
// catalog is told before it tries.
func TestADEToolSpecsDescribeTheRails(t *testing.T) {
	specs := ADETools()
	if len(specs) != 8 {
		t.Fatalf("ade tool count = %d, want 8", len(specs))
	}
	for _, spec := range specs {
		if !IsADETool(spec.Name) {
			t.Fatalf("%s is not an ade_* tool name", spec.Name)
		}
		if len(spec.InputSchema) == 0 || !json.Valid(spec.InputSchema) {
			t.Fatalf("%s has no valid input schema", spec.Name)
		}
	}
	for _, name := range []string{ADEToolCredentialRead, ADEToolWorkspaceTrust, ADEToolLoopbackSet} {
		spec, ok := slicesBinarySearchADETool(specs, name)
		if !ok {
			t.Fatalf("%s has no builtin description", name)
		}
		if !strings.Contains(spec.Description, "Refused") {
			t.Fatalf("%s description does not say it is refused: %q", name, spec.Description)
		}
	}
}

// slicesBinarySearchADETool finds one tool description by name.
func slicesBinarySearchADETool(specs []BuiltinTool, name string) (BuiltinTool, bool) {
	for _, spec := range specs {
		if spec.Name == name {
			return spec, true
		}
	}
	return BuiltinTool{}, false
}
