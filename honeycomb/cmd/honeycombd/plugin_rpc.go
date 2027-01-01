package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// adePluginWire is the answer of the two ade_* plugin methods: what the plugin
// carries now and the generation that serves it.
type adePluginWire struct {
	// PluginID is the plugin the call was about.
	PluginID string `json:"pluginId"`
	// Generation is the generation id that serves the plugin now.
	Generation uint64 `json:"generation,omitempty"`
	// Reloaded reports that the plugin was reloaded.
	Reloaded bool `json:"reloaded,omitempty"`
	// Enabled reports that the plugin is switched on.
	Enabled bool `json:"enabled,omitempty"`
	// Binding is the permission set and the file hash the plugin carries.
	Binding plugins.PluginBinding `json:"binding"`
}

// pluginBindingOf reports the binding of one plugin as its files are on disk
// now, which is what an L2 confirmation names.
func (d *Daemon) pluginBindingOf(pluginID string) (plugins.PluginBinding, error) {
	host := d.plugins
	if host == nil {
		return plugins.PluginBinding{}, errors.New("honeycombd: this daemon has no plugin host")
	}
	return host.Binding(pluginID)
}

// handleADEPluginReload answers ade.plugin.reload. The guard rail has already
// checked the caller scope and that the person at this computer confirmed this
// exact binding; the handler refuses a plugin that changed in between, so a
// confirmation of one version never reloads another.
func (d *Daemon) handleADEPluginReload(ctx context.Context, params json.RawMessage) (any, error) {
	return d.adePluginAction(ctx, params, gateway.MethodADEPluginReload, true)
}

// handleADEPluginEnable answers ade.plugin.enable under the same rail.
func (d *Daemon) handleADEPluginEnable(ctx context.Context, params json.RawMessage) (any, error) {
	return d.adePluginAction(ctx, params, gateway.MethodADEPluginEnable, false)
}

// adePluginAction is the shared body of the two L2 plugin methods.
func (d *Daemon) adePluginAction(ctx context.Context, params json.RawMessage, method string, reload bool) (any, error) {
	host := d.plugins
	if host == nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: "this daemon has no plugin host"}
	}
	var request struct {
		PluginID      string `json:"pluginId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	pluginID := strings.TrimSpace(request.PluginID)
	if pluginID == "" {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "pluginId is required"}
	}
	binding, err := host.Binding(pluginID)
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	claimed := strings.TrimSpace(request.BindingDigest)
	if claimed == "" || claimed != binding.Digest {
		return nil, &gateway.RPCError{
			Code: gateway.CodeADEPolicyDenied,
			Message: fmt.Sprintf("%s of %q needs a confirmation of the binding on disk now (%s)",
				method, pluginID, binding.Digest),
		}
	}
	answer := adePluginWire{PluginID: pluginID, Binding: binding}
	if reload {
		report, err := host.Reload(ctx, pluginID)
		if err != nil {
			return nil, pluginRPCError(err)
		}
		answer.Generation = report.Generation
		answer.Reloaded = report.Restarted
		answer.Binding = report.Binding
	} else {
		if err := host.Enable(ctx, pluginID); err != nil {
			return nil, pluginRPCError(err)
		}
		answer.Enabled = true
		answer.Generation = host.Generation(pluginID)
	}
	d.publish(eventPluginChanged, map[string]any{"pluginId": pluginID, "generation": answer.Generation})
	return answer, nil
}

// pluginRPCError turns one plugin host failure into the RPC error a client
// understands: an approval that is missing is a policy refusal, an unknown
// plugin is an invalid-params answer.
func pluginRPCError(err error) error {
	switch {
	case errors.Is(err, plugins.ErrNeedsApproval):
		return &gateway.RPCError{Code: gateway.CodeADEPolicyDenied, Message: err.Error()}
	case errors.Is(err, plugins.ErrWorkspaceNotTrusted):
		return &gateway.RPCError{Code: gateway.CodeADEPolicyDenied, Message: err.Error()}
	default:
		return &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
}

// --- the broker backend ----------------------------------------------------

// registerBrokerTools installs the broker owned ade_* tools on the firewall of
// this daemon, sharing the backend and the confirmation book of the RPC surface.
func (s *configService) registerBrokerTools(fw *capbroker.Firewall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.brokerTools {
		return nil
	}
	if err := capbroker.RegisterADETools(fw, s, s.approvals); err != nil {
		return err
	}
	s.brokerTools = true
	return nil
}

// ADEAppearance reports the appearance settings and the revision of the config.
func (s *configService) ADEAppearance() (capbroker.ADEAppearance, int64, error) {
	settings := s.store.Settings()
	return capbroker.ADEAppearance{
		Theme:    settings.Appearance.Theme,
		UIScale:  settings.Appearance.UIScale,
		FontSize: settings.Appearance.FontSize,
		Colors:   settings.Appearance.Colors,
	}, s.store.Revision(), nil
}

// ADEPatch applies one L1 appearance change the tool surface asked for.
func (s *configService) ADEPatch(request capbroker.ADEPatchRequest) (capbroker.ADEPatchResult, error) {
	patch := protocol.ConfigPatch{
		ExpectedRevision: request.ExpectedRevision,
		Origin:           request.Origin,
		Reason:           request.Reason,
		Mutations: []protocol.ConfigMutation{{
			Path:  request.Path,
			Key:   request.Key,
			Op:    protocol.ConfigMutationSet,
			Value: request.Value,
		}},
	}
	result, err := s.store.Patch(patch)
	if err != nil {
		return capbroker.ADEPatchResult{}, toolBackendError(err)
	}
	return capbroker.ADEPatchResult{
		Revision:         result.Revision,
		PreviousRevision: result.PreviousRevision,
		Applied:          result.Applied,
		ChangedAt:        result.ChangedAt,
	}, nil
}

// ADEResetAppearance restores the appearance defaults: the one click undo of
// every L1 setting an agent changed.
func (s *configService) ADEResetAppearance(origin protocol.ConfigOrigin, expectedRevision int64) (capbroker.ADEPatchResult, error) {
	defaults := configDefaults()
	result, err := s.store.Patch(protocol.ConfigPatch{
		ExpectedRevision: expectedRevision,
		Origin:           origin,
		Reason:           "restore the appearance defaults",
		Mutations: []protocol.ConfigMutation{
			{Path: "appearance.theme", Op: protocol.ConfigMutationSet, Value: defaults.theme},
			{Path: "appearance.uiScale", Op: protocol.ConfigMutationSet, Value: defaults.uiScale},
			{Path: "appearance.fontSize", Op: protocol.ConfigMutationSet, Value: defaults.fontSize},
		},
	})
	if err != nil {
		return capbroker.ADEPatchResult{}, toolBackendError(err)
	}
	return capbroker.ADEPatchResult{
		Revision:         result.Revision,
		PreviousRevision: result.PreviousRevision,
		Applied:          result.Applied,
		ChangedAt:        result.ChangedAt,
	}, nil
}

// appearanceDefaults is the JSON of the appearance a reset restores.
type appearanceDefaults struct {
	theme    json.RawMessage
	uiScale  json.RawMessage
	fontSize json.RawMessage
}

// configDefaults encodes the appearance defaults of the settings schema.
func configDefaults() appearanceDefaults {
	settings := configstoreDefaults()
	encode := func(value any) json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			return json.RawMessage("null")
		}
		return raw
	}
	return appearanceDefaults{
		theme:    encode(settings.Appearance.Theme),
		uiScale:  encode(settings.Appearance.UIScale),
		fontSize: encode(settings.Appearance.FontSize),
	}
}

// ADEPluginBinding reports the binding of one plugin as its files are on disk
// now, which is the value a confirmation is bound to.
func (s *configService) ADEPluginBinding(pluginID string) (capbroker.ADEPluginBinding, error) {
	if s.pluginHost == nil {
		return capbroker.ADEPluginBinding{}, errors.New("honeycombd: this daemon has no plugin host")
	}
	host := s.pluginHost()
	if host == nil {
		return capbroker.ADEPluginBinding{}, errors.New("honeycombd: this daemon has no plugin host")
	}
	binding, err := host.Binding(pluginID)
	if err != nil {
		return capbroker.ADEPluginBinding{}, &capbroker.PolicyError{
			Server: capbroker.BuiltinServer,
			Reason: err.Error(),
		}
	}
	return brokerBinding(binding), nil
}

// ADEPluginReload reloads one plugin after the broker bound the call to the
// permission set and file hash the confirmation approved.
func (s *configService) ADEPluginReload(ctx context.Context, request capbroker.ADEPluginRequest) (capbroker.ADEPluginResult, error) {
	host := s.pluginHostFor()
	if host == nil {
		return capbroker.ADEPluginResult{}, errors.New("honeycombd: this daemon has no plugin host")
	}
	binding, err := host.Binding(request.PluginID)
	if err != nil {
		return capbroker.ADEPluginResult{}, err
	}
	if request.Binding.Digest != "" && binding.Digest != request.Binding.Digest {
		return capbroker.ADEPluginResult{}, &capbroker.PolicyError{
			Server: capbroker.BuiltinServer,
			Reason: fmt.Sprintf("%q changed since it was read, so the confirmation no longer covers it", request.PluginID),
		}
	}
	report, err := host.Reload(ctx, request.PluginID)
	if err != nil {
		return capbroker.ADEPluginResult{}, toolBackendError(err)
	}
	return capbroker.ADEPluginResult{
		PluginID:   report.PluginID,
		Generation: report.Generation,
		Reloaded:   report.Restarted,
		Binding:    brokerBinding(report.Binding),
	}, nil
}

// ADEPluginEnable switches one plugin on under the same binding rail.
func (s *configService) ADEPluginEnable(ctx context.Context, request capbroker.ADEPluginRequest) (capbroker.ADEPluginResult, error) {
	host := s.pluginHostFor()
	if host == nil {
		return capbroker.ADEPluginResult{}, errors.New("honeycombd: this daemon has no plugin host")
	}
	binding, err := host.Binding(request.PluginID)
	if err != nil {
		return capbroker.ADEPluginResult{}, err
	}
	if request.Binding.Digest != "" && binding.Digest != request.Binding.Digest {
		return capbroker.ADEPluginResult{}, &capbroker.PolicyError{
			Server: capbroker.BuiltinServer,
			Reason: fmt.Sprintf("%q changed since it was read, so the confirmation no longer covers it", request.PluginID),
		}
	}
	if err := host.Enable(ctx, request.PluginID); err != nil {
		return capbroker.ADEPluginResult{}, toolBackendError(err)
	}
	return capbroker.ADEPluginResult{
		PluginID:   request.PluginID,
		Generation: host.Generation(request.PluginID),
		Enabled:    true,
		Binding:    brokerBinding(binding),
	}, nil
}

// pluginHostFor reports the plugin host of the daemon, or nil when it has none.
func (s *configService) pluginHostFor() *plugins.Host {
	if s.pluginHost == nil {
		return nil
	}
	return s.pluginHost()
}

// brokerBinding converts one plugin binding into the shape the broker reports.
func brokerBinding(binding plugins.PluginBinding) capbroker.ADEPluginBinding {
	return capbroker.ADEPluginBinding{
		PluginID:    binding.PluginID,
		Permissions: binding.Permissions,
		FileHash:    binding.FileHash,
		Digest:      binding.Digest,
	}
}

// toolBackendError turns one failure of the config or the plugin host into the
// error the tool surface reports: a policy refusal stays a policy refusal, so an
// agent reads a reason instead of a stack.
func toolBackendError(err error) error {
	switch {
	case errors.Is(err, plugins.ErrNeedsApproval), errors.Is(err, plugins.ErrWorkspaceNotTrusted):
		return &capbroker.PolicyError{Server: capbroker.BuiltinServer, Reason: err.Error()}
	default:
		return err
	}
}

// pluginHotReloadInterval is how often the daemon looks for a plugin whose files
// changed while it runs: a plugin of the user root is reloaded, a workspace
// plugin only once its new binding was confirmed.
const pluginHotReloadInterval = time.Second

// watchPluginChanges reloads a plugin when the files it was loaded from changed.
// The binding digest is the dedupe: a scan that sees the same digest does
// nothing, so a plugin that is not being edited costs one hash per scan and no
// restart. A workspace plugin is left alone until its new binding is approved,
// because a changed file is exactly what a confirmation is about.
func (d *Daemon) watchPluginChanges(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = pluginHotReloadInterval
	}
	service, err := d.configService()
	if err != nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	seen := make(map[string]string)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !service.store.Settings().Plugins.ReloadOnChange {
			continue
		}
		host := d.plugins
		if host == nil {
			return
		}
		for _, status := range host.Plugins() {
			if status.State != plugins.StateEnabled {
				continue
			}
			binding, err := host.Binding(status.ID)
			if err != nil {
				continue
			}
			previous, known := seen[status.ID]
			seen[status.ID] = binding.Digest
			if !known || previous == binding.Digest {
				continue
			}
			// A reload of a workspace plugin needs the confirmation of the new
			// binding; the reload itself refuses when it is missing, so the
			// refusal is reported and the plugin keeps serving what it had.
			if _, err := host.Reload(ctx, status.ID); err != nil {
				d.logger.Info("plugin hot reload refused", "plugin", status.ID, "error", err.Error())
				continue
			}
			d.publish(eventPluginChanged, map[string]any{
				"pluginId":   status.ID,
				"generation": host.Generation(status.ID),
			})
		}
	}
}
