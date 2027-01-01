package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/configstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Names of the broker owned ade_* tools. They are the tool surface through which
// the lead agent of a project reads and changes the settings of the computer it
// runs on, so every one of them carries a guard rail and every one of them is
// deferred: a session finds them with honeycomb_tool_search instead of having
// them in its tool list from the start.
const (
	// ADEToolConfigGet reads the appearance settings of this computer.
	ADEToolConfigGet = "ade_config_get"
	// ADEToolConfigPatch changes one L1 appearance setting.
	ADEToolConfigPatch = "ade_config_patch"
	// ADEToolAppearanceReset restores the appearance defaults: the one click
	// undo of every L1 setting.
	ADEToolAppearanceReset = "ade_appearance_reset"
	// ADEToolPluginReload reloads one plugin of this computer. L2.
	ADEToolPluginReload = "ade_plugin_reload"
	// ADEToolPluginEnable switches one plugin of this computer on. L2.
	ADEToolPluginEnable = "ade_plugin_enable"
	// ADEToolCredentialRead is the credential read of the tool surface. L3: it
	// always answers a policy refusal.
	ADEToolCredentialRead = "ade_credential_read"
	// ADEToolWorkspaceTrust is the workspace trust switch. L3: it always answers
	// a policy refusal.
	ADEToolWorkspaceTrust = "ade_workspace_trust"
	// ADEToolLoopbackSet is the loopback listener switch. L3: it always answers
	// a policy refusal.
	ADEToolLoopbackSet = "ade_loopback_set"
)

// adeL1Paths are the config paths the tool surface may patch: the appearance
// settings that take effect at once and that one emergency reset undoes. A path
// outside this list is refused by the tool surface before the config store ever
// sees it, so the trust boundary of the workspace is not reachable from a tool
// at all.
var adeL1Paths = []string{
	"appearance.theme",
	"appearance.uiScale",
	"appearance.fontSize",
	"appearance.colors",
}

// ADEAppearance is the appearance an ade_config_get answer carries.
type ADEAppearance struct {
	Theme    string                               `json:"theme"`
	UIScale  float64                              `json:"uiScale"`
	FontSize int                                  `json:"fontSize"`
	Colors   map[string]configstore.ColorOverride `json:"colors,omitempty"`
}

// ADEPatchRequest is one appearance change a tool asks for.
type ADEPatchRequest struct {
	// Path is the config path the change names; it is always one of the L1
	// appearance paths.
	Path string
	// Key names the collection entry when Path is a collection.
	Key string
	// Value is the new value as JSON.
	Value json.RawMessage
	// ExpectedRevision is the config revision the agent built the change
	// against, so a change that would overwrite another one is refused.
	ExpectedRevision int64
	// Origin is the origin recorded on the revision the change produces.
	Origin protocol.ConfigOrigin
	// Reason is the one line the config history shows.
	Reason string
}

// ADEPatchResult is the outcome of one appearance change.
type ADEPatchResult struct {
	Revision         int64     `json:"revision"`
	PreviousRevision int64     `json:"previousRevision"`
	Applied          []string  `json:"applied,omitempty"`
	ChangedAt        time.Time `json:"changedAt"`
}

// ADEPluginBinding is what an L2 plugin action is bound to: the sorted
// permission set and the hash of the files the plugin was loaded from. A
// confirmation approves exactly one binding, so a changed file or a wider
// permission set needs a new confirmation.
type ADEPluginBinding struct {
	PluginID    string   `json:"pluginId"`
	Permissions []string `json:"permissions,omitempty"`
	FileHash    string   `json:"fileHash"`
	Digest      string   `json:"digest"`
}

// ADEPluginRequest is one L2 plugin action a tool asks for.
type ADEPluginRequest struct {
	PluginID string
	Binding  ADEPluginBinding
	Origin   protocol.ConfigOrigin
}

// ADEPluginResult is the outcome of one L2 plugin action.
type ADEPluginResult struct {
	PluginID   string           `json:"pluginId"`
	Generation uint64           `json:"generation,omitempty"`
	Reloaded   bool             `json:"reloaded,omitempty"`
	Enabled    bool             `json:"enabled,omitempty"`
	Binding    ADEPluginBinding `json:"binding"`
}

// ADEBackend is what the ade_* tools act on: the unified config of this
// computer and its plugin host. The daemon implements it, so the broker does not
// know how a setting is stored or how a plugin is reloaded; it only decides who
// may ask.
type ADEBackend interface {
	// ADEAppearance reports the appearance settings and the config revision.
	ADEAppearance() (ADEAppearance, int64, error)
	// ADEPatch applies one L1 appearance change.
	ADEPatch(req ADEPatchRequest) (ADEPatchResult, error)
	// ADEResetAppearance restores the appearance defaults.
	ADEResetAppearance(origin protocol.ConfigOrigin, expectedRevision int64) (ADEPatchResult, error)
	// ADEPluginBinding reports the binding of one plugin, which is what a
	// confirmation is bound to. An unknown plugin is an error.
	ADEPluginBinding(pluginID string) (ADEPluginBinding, error)
	// ADEPluginReload reloads one plugin. The binding the agent saw is passed
	// back, so a reload whose files or permissions changed in between is
	// refused instead of quietly running something nobody approved.
	ADEPluginReload(ctx context.Context, req ADEPluginRequest) (ADEPluginResult, error)
	// ADEPluginEnable switches one plugin on.
	ADEPluginEnable(ctx context.Context, req ADEPluginRequest) (ADEPluginResult, error)
}

// Errors the ade_* tool surface reports.
var (
	// ErrADEPluginUnchanged reports a reload of a plugin whose files did not
	// change, so nothing was restarted.
	ErrADEPluginUnchanged = errors.New("capbroker: plugin files did not change")
)

// ADETools returns the builtin descriptions of the broker owned ade_* tools,
// ready to be registered on a firewall with WithBuiltin.
func ADETools() []BuiltinTool { return adeToolSpecs() }

// IsADETool reports whether a tool name belongs to the ade_* surface. The
// firewall uses it to keep the surface deferred and to serve it to the lead
// agent alone.
func IsADETool(name string) bool { return strings.HasPrefix(name, "ade_") }

// adeToolSpecs returns the builtin descriptions of the ade_* tools. The two read
// tools are read-only, so the firewall's read-only gate already refuses them for
// a bot or a reviewer; every handler additionally refuses a caller that is not
// the lead agent, because catalog visibility is not authorization.
func adeToolSpecs() []BuiltinTool {
	return []BuiltinTool{
		{
			Name:        ADEToolConfigGet,
			Description: "Read the appearance settings and config revision of this computer. Lead agent only; the settings take effect at once and one emergency reset restores the defaults.",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		{
			Name:        ADEToolConfigPatch,
			Description: "Change one appearance setting of this computer. Only appearance.theme, appearance.uiScale (0.75-2.0), appearance.fontSize (10-32) and appearance.colors (WCAG 4.5:1 contrast) may be patched. Lead agent only; the change takes effect at once and ade_appearance_reset undoes it.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"key":{"type":"string"},"value":{},"expectedRevision":{"type":"integer"},"reason":{"type":"string"}},"required":["path","value","expectedRevision"]}`),
		},
		{
			Name:        ADEToolAppearanceReset,
			Description: "Restore the appearance defaults of this computer: the one click undo of every appearance setting an agent changed. Lead agent only.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"expectedRevision":{"type":"integer"}},"required":["expectedRevision"]}`),
		},
		{
			Name:        ADEToolPluginReload,
			Description: "Reload one plugin of this computer by stopping it and starting it again. Needs a confirmation from the person at this computer, bound to the plugin's permission set and file hash. Lead agent only.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"pluginId":{"type":"string"},"bindingDigest":{"type":"string"}},"required":["pluginId","bindingDigest"]}`),
		},
		{
			Name:        ADEToolPluginEnable,
			Description: "Switch one plugin of this computer on. Needs a confirmation from the person at this computer, bound to the plugin's permission set and file hash. Lead agent only.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"pluginId":{"type":"string"},"bindingDigest":{"type":"string"}},"required":["pluginId","bindingDigest"]}`),
		},
		{
			Name:        ADEToolCredentialRead,
			Description: "Refused: a credential never leaves the secret store in plaintext, so no tool may read one.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`),
		},
		{
			Name:        ADEToolWorkspaceTrust,
			Description: "Refused: a tool may never approve a workspace on behalf of the person at this computer.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"projectPath":{"type":"string"}}}`),
		},
		{
			Name:        ADEToolLoopbackSet,
			Description: "Refused: a tool may never open the daemon listener to a network or switch its loopback restriction off.",
			ReadOnly:    false,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"enabled":{"type":"boolean"},"address":{"type":"string"}}}`),
		},
	}
}

// adeToolset runs the ade_* tools against one backend and the confirmation book
// of the daemon, so the tool surface and the RPC surface of the same action
// share one confirmation.
type adeToolset struct {
	backend   ADEBackend
	approvals *gateway.ADEApprovals
}

// RegisterADETools installs the ade_* tools on fw. The approvals store is the
// one the daemon RPC middleware reads, so a confirmation the person at this
// computer gave on the RPC surface is the confirmation the tool surface
// requires, and the other way round.
func RegisterADETools(fw *Firewall, backend ADEBackend, approvals *gateway.ADEApprovals) error {
	if fw == nil {
		return errors.New("capbroker: ade tools require a firewall")
	}
	if backend == nil {
		return errors.New("capbroker: ade tools require a backend")
	}
	if approvals == nil {
		approvals = gateway.NewADEApprovals()
	}
	toolset := &adeToolset{backend: backend, approvals: approvals}
	for _, tool := range adeToolSpecs() {
		if err := fw.RegisterBuiltin(tool, toolset.handler(tool.Name)); err != nil {
			return err
		}
	}
	return nil
}

// handler returns the BuiltinHandler of one ade_* tool name.
func (t *adeToolset) handler(name string) BuiltinHandler {
	switch name {
	case ADEToolConfigGet:
		return t.configGet
	case ADEToolConfigPatch:
		return t.configPatch
	case ADEToolAppearanceReset:
		return t.appearanceReset
	case ADEToolPluginReload:
		return t.pluginReload
	case ADEToolPluginEnable:
		return t.pluginEnable
	case ADEToolCredentialRead:
		return t.credentialRead
	case ADEToolWorkspaceTrust:
		return t.workspaceTrust
	case ADEToolLoopbackSet:
		return t.loopbackSet
	default:
		return func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
		}
	}
}

// --- authorization ---------------------------------------------------------

// deny builds the policy error of one refused ade_* call.
func (t *adeToolset) deny(tool string, sess SessionContext, format string, args ...any) error {
	return &PolicyError{
		Tool:   tool,
		Server: BuiltinServer,
		Role:   sess.Role,
		Reason: fmt.Sprintf(format, args...),
	}
}

// adeSessionAllowed reports whether a session may see the ade_* surface at
// all: the role has to be the lead agent of a project, and a declared caller
// scope has to be local-lead-agent. An empty scope means the issuing path did
// not declare one, so the role decides.
func adeSessionAllowed(sess SessionContext) bool {
	if sess.Role != protocol.RunRoleLead {
		return false
	}
	if sess.CallerScope != "" && sess.CallerScope != protocol.CallerScopeLocalLeadAgent {
		return false
	}
	return true
}

// leadAgentOnly is the exposure rule of the whole ade_* surface: only the lead
// agent of a project may read or change the settings of this computer. A
// WorkBee, a bot and a reviewer are refused, and so is a session that carries a
// caller scope other than local-lead-agent.
func (t *adeToolset) leadAgentOnly(tool string, sess SessionContext) error {
	if sess.Role != protocol.RunRoleLead {
		return t.deny(tool, sess, "role %q may not reach the settings of this computer; only %q may",
			sess.Role, protocol.RunRoleLead)
	}
	if sess.CallerScope != "" && sess.CallerScope != protocol.CallerScopeLocalLeadAgent {
		return t.deny(tool, sess, "caller scope %q may not reach %s; only %q may",
			sess.CallerScope, tool, protocol.CallerScopeLocalLeadAgent)
	}
	return nil
}

// origin builds the config origin of one ade_* change, so config.changed tells
// every client which session of which actor made it.
func (t *adeToolset) origin(sess SessionContext) protocol.ConfigOrigin {
	clientID := strings.TrimSpace(sess.Actor)
	if clientID == "" {
		clientID = "lead-agent"
	}
	sessionID := strings.TrimSpace(sess.WorkID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(sess.ProjectID)
	}
	if sessionID == "" {
		sessionID = "session"
	}
	return protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalLeadAgent,
		ClientID:  clientID,
		SessionID: sessionID,
	}
}

// forbidden is the L3 answer: the tool exists so the refusal is explicit, and it
// is refused for every caller whatever it asks for.
func (t *adeToolset) forbidden(tool string, sess SessionContext, reason string) (ToolResult, error) {
	return ToolResult{}, t.deny(tool, sess, "%s is never allowed: %s", tool, reason)
}

// int64Argument reads one whole number argument, accepting the number shapes a
// client may send in a JSON object.
func int64Argument(args map[string]any, key string) int64 {
	switch value := args[key].(type) {
	case float64:
		return int64(value)
	case int:
		return int64(value)
	case int64:
		return value
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// --- L1: appearance --------------------------------------------------------

// configGet answers the appearance settings and the revision a change has to
// name.
func (t *adeToolset) configGet(_ context.Context, sess SessionContext, _ map[string]any) (ToolResult, error) {
	if err := t.leadAgentOnly(ADEToolConfigGet, sess); err != nil {
		return ToolResult{}, err
	}
	appearance, revision, err := t.backend.ADEAppearance()
	if err != nil {
		return ToolResult{}, err
	}
	body, err := json.Marshal(map[string]any{
		"appearance": appearance,
		"revision":   revision,
		"bounds": map[string]any{
			"uiScaleMin":  configstore.MinUIScale,
			"uiScaleMax":  configstore.MaxUIScale,
			"fontSizeMin": configstore.MinFontSize,
			"fontSizeMax": configstore.MaxFontSize,
			"contrastMin": configstore.MinContrastRatio,
		},
	})
	if err != nil {
		return ErrorResult("ade_config_get could not encode its answer"), nil
	}
	return TextResult(string(body)), nil
}

// configPatch changes one L1 appearance setting. The bounds and the contrast
// ratio are checked here, so an out of range value is refused before anything is
// written, and the config store checks them again because a tool is not the only
// way a value can arrive.
func (t *adeToolset) configPatch(_ context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := t.leadAgentOnly(ADEToolConfigPatch, sess); err != nil {
		return ToolResult{}, err
	}
	path := strings.TrimSpace(stringArgument(args, "path"))
	if path == "" {
		return ErrorResult("ade_config_patch requires a path"), nil
	}
	if !slices.Contains(adeL1Paths, path) {
		return ToolResult{}, t.deny(ADEToolConfigPatch, sess,
			"%q is not an appearance setting this tool may change; only %s", path, strings.Join(adeL1Paths, ", "))
	}
	if err := configstore.ValidateConfigPath(path); err != nil {
		return ToolResult{}, t.deny(ADEToolConfigPatch, sess, "%v", err)
	}
	value, ok := args["value"]
	if !ok {
		return ErrorResult("ade_config_patch requires a value"), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ErrorResult("ade_config_patch could not encode the value"), nil
	}
	if err := checkADEL1Value(path, raw); err != nil {
		return ToolResult{}, t.deny(ADEToolConfigPatch, sess, "%v", err)
	}
	expected := int64Argument(args, "expectedRevision")
	if expected <= 0 {
		return ErrorResult("ade_config_patch requires a positive expectedRevision"), nil
	}
	result, err := t.backend.ADEPatch(ADEPatchRequest{
		Path:             path,
		Key:              strings.TrimSpace(stringArgument(args, "key")),
		Value:            raw,
		ExpectedRevision: expected,
		Origin:           t.origin(sess),
		Reason:           strings.TrimSpace(stringArgument(args, "reason")),
	})
	if err != nil {
		return ToolResult{}, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return ErrorResult("ade_config_patch could not encode its answer"), nil
	}
	return TextResult(string(body)), nil
}

// checkADEL1Value is the L1 guard rail of one value: the zoom factor stays
// between 0.75 and 2.0, the font size between 10 and 32 points, and a custom
// colour pair reaches the WCAG contrast ratio.
func checkADEL1Value(path string, raw json.RawMessage) error {
	switch path {
	case "appearance.uiScale":
		var scale float64
		if err := json.Unmarshal(raw, &scale); err != nil {
			return fmt.Errorf("appearance.uiScale must be a number")
		}
		if math.IsNaN(scale) || scale < configstore.MinUIScale || scale > configstore.MaxUIScale {
			return fmt.Errorf("appearance.uiScale %g is outside %g..%g",
				scale, configstore.MinUIScale, configstore.MaxUIScale)
		}
	case "appearance.fontSize":
		var size int
		if err := json.Unmarshal(raw, &size); err != nil {
			return fmt.Errorf("appearance.fontSize must be a whole number of points")
		}
		if size < configstore.MinFontSize || size > configstore.MaxFontSize {
			return fmt.Errorf("appearance.fontSize %d is outside %d..%d",
				size, configstore.MinFontSize, configstore.MaxFontSize)
		}
	case "appearance.theme":
		var theme string
		if err := json.Unmarshal(raw, &theme); err != nil || strings.TrimSpace(theme) == "" {
			return fmt.Errorf("appearance.theme must be a theme id")
		}
	case "appearance.colors":
		var pair configstore.ColorOverride
		if err := json.Unmarshal(raw, &pair); err != nil {
			return fmt.Errorf("appearance.colors must be a foreground and background pair")
		}
		ratio, err := configstore.ContrastRatio(pair.Foreground, pair.Background)
		if err != nil {
			return err
		}
		if ratio < configstore.MinContrastRatio {
			return fmt.Errorf("contrast %.2f:1 is below %.1f:1", ratio, configstore.MinContrastRatio)
		}
	}
	return nil
}

// appearanceReset restores the appearance defaults: the one click undo that
// keeps a bad L1 value from locking the interface.
func (t *adeToolset) appearanceReset(_ context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := t.leadAgentOnly(ADEToolAppearanceReset, sess); err != nil {
		return ToolResult{}, err
	}
	expected := int64Argument(args, "expectedRevision")
	if expected <= 0 {
		return ErrorResult("ade_appearance_reset requires a positive expectedRevision"), nil
	}
	result, err := t.backend.ADEResetAppearance(t.origin(sess), expected)
	if err != nil {
		return ToolResult{}, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return ErrorResult("ade_appearance_reset could not encode its answer"), nil
	}
	return TextResult(string(body)), nil
}

// --- L2: plugins -----------------------------------------------------------

// pluginReload reloads one plugin. The action is bound to the permission set
// and the file hash of the plugin, and it needs a confirmation from the person
// at this computer for exactly that binding: a changed file or a wider
// permission set needs a new confirmation.
func (t *adeToolset) pluginReload(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	return t.pluginAction(ctx, sess, ADEToolPluginReload, gateway.MethodADEPluginReload, args, t.backend.ADEPluginReload)
}

// pluginEnable switches one plugin on under the same rail as a reload.
func (t *adeToolset) pluginEnable(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	return t.pluginAction(ctx, sess, ADEToolPluginEnable, gateway.MethodADEPluginEnable, args, t.backend.ADEPluginEnable)
}

// pluginAction is the shared L2 rail of the two plugin tools.
func (t *adeToolset) pluginAction(
	ctx context.Context,
	sess SessionContext,
	tool, method string,
	args map[string]any,
	run func(context.Context, ADEPluginRequest) (ADEPluginResult, error),
) (ToolResult, error) {
	if err := t.leadAgentOnly(tool, sess); err != nil {
		return ToolResult{}, err
	}
	pluginID := strings.TrimSpace(stringArgument(args, "pluginId"))
	if pluginID == "" {
		return ErrorResult(tool + " requires a pluginId"), nil
	}
	binding, err := t.backend.ADEPluginBinding(pluginID)
	if err != nil {
		return ToolResult{}, err
	}
	claimed := strings.TrimSpace(stringArgument(args, "bindingDigest"))
	if claimed == "" {
		return ToolResult{}, t.deny(tool, sess,
			"%s requires the bindingDigest of %q (%s) so the confirmation is about the version that runs",
			tool, pluginID, binding.Digest)
	}
	if claimed != binding.Digest {
		return ToolResult{}, t.deny(tool, sess,
			"%q changed since it was read: permissions or files changed (%s is not %s), so it needs a new confirmation",
			pluginID, claimed, binding.Digest)
	}
	if !t.approvals.ApprovedSubject(method, binding.Digest) {
		return ToolResult{}, t.deny(tool, sess,
			"%s of %q needs a confirmation from the person at this computer for binding %s (permissions %s, files %s)",
			tool, pluginID, binding.Digest, strings.Join(binding.Permissions, ","), binding.FileHash)
	}
	result, err := run(ctx, ADEPluginRequest{PluginID: pluginID, Binding: binding, Origin: t.origin(sess)})
	if err != nil {
		return ToolResult{}, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return ErrorResult(tool + " could not encode its answer"), nil
	}
	return TextResult(string(body)), nil
}

// --- L3: never allowed -----------------------------------------------------

// credentialRead is refused for every caller: a credential never leaves the
// secret store in plaintext, so no tool may read one.
func (t *adeToolset) credentialRead(_ context.Context, sess SessionContext, _ map[string]any) (ToolResult, error) {
	return t.forbidden(ADEToolCredentialRead, sess,
		"a credential never leaves the secret store in plaintext, so no tool may read one")
}

// workspaceTrust is refused for every caller: approving a workspace is a
// decision of the person at this computer, never of an agent.
func (t *adeToolset) workspaceTrust(_ context.Context, sess SessionContext, _ map[string]any) (ToolResult, error) {
	return t.forbidden(ADEToolWorkspaceTrust, sess,
		"a workspace is approved by the person at this computer, never by a tool")
}

// loopbackSet is refused for every caller: no tool opens the daemon listener to
// a network or switches its loopback restriction off.
func (t *adeToolset) loopbackSet(_ context.Context, sess SessionContext, _ map[string]any) (ToolResult, error) {
	return t.forbidden(ADEToolLoopbackSet, sess,
		"the loopback restriction of the daemon is never switched off by a tool")
}
