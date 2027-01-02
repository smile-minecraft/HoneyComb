package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC error codes the daemon returns.
const (
	codeInvalidParams = -32602
	codeInternalError = -32603
	codeNotFound      = -32004
	// codeUnauthorized reports a call that carries no authenticated connection
	// identity, which is what genui.dispatchAction refuses to act without.
	codeUnauthorized = -32001
)

// healthResult is the answer of system.health. Status is "ok" once the daemon
// serves; ProtocolVersion is the HoneyComb protocol version and RPCVersion is
// the JSON-RPC envelope version, so a shell can check either without guessing.
type healthResult struct {
	Status          string     `json:"status"`
	OK              bool       `json:"ok"`
	ProtocolVersion string     `json:"protocolVersion"`
	RPCVersion      string     `json:"rpcVersion"`
	Version         string     `json:"version"`
	UptimeSeconds   float64    `json:"uptimeSeconds"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	ListenAddr      string     `json:"listenAddr,omitempty"`
	// BootID names the daemon boot the answer came from, so a reconnecting
	// client learns whether its event cursor is still comparable.
	BootID string `json:"bootId,omitempty"`
	// Managed tells that a desktop shell looks after this daemon.
	Managed bool `json:"managed,omitempty"`
}

// pairingCodeResult is the answer of pairing.create.
type pairingCodeResult struct {
	Code       string    `json:"code"`
	DeviceName string    `json:"deviceName"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// markReadResult is the answer of notifications.mark_read.
type markReadResult struct {
	OK          bool  `json:"ok"`
	TotalUnread int64 `json:"totalUnread"`
}

// themeResult is the answer of theme.get and theme.set.
type themeResult struct {
	ID        string   `json:"id"`
	Available []string `json:"available,omitempty"`
}

// pluginListResult is the answer of plugin.list, plugin.enable and
// plugin.disable.
type pluginListResult struct {
	OK      bool                   `json:"ok,omitempty"`
	ID      string                 `json:"id,omitempty"`
	Plugins []plugins.PluginStatus `json:"plugins"`
}

// registerMethods installs the control plane on the trusted local gateway and
// the read-only subset on the authenticated remote one. A remote device may
// read the daemon state and acknowledge the notifications it has shown, so the
// badge of the phone clears, but it may never mint or revoke pairing codes,
// toggle plugins, switch the theme or move the listener it arrived on; the
// remote gateway additionally refuses every method outside
// client.PairedDeviceMethods.
func (d *Daemon) registerMethods() error {
	// Install the PTY exit hook eagerly before any RPC listener can start a
	// terminal, so even the very first fast-exiting PTY cleans up its records.
	d.watchTerminalExits()
	local := map[string]gateway.RPCHandlerFunc{
		client.MethodSystemHealth:           d.handleHealth,
		client.MethodSystemShutdown:         d.handleShutdown,
		client.MethodNotificationBadgeState: d.handleBadgeState,
		client.MethodNotificationsMarkRead:  d.handleMarkRead,
		client.MethodWorkList:               d.handleWorkList,
		client.MethodPairingCreate:          d.handlePairingCreate,
		client.MethodPairingList:            d.handlePairingList,
		client.MethodPairingRevoke:          d.handlePairingRevoke,
		// The address a device dials when it pairs, beside the code it types. The
		// hint never moves the listener: it is what the screen shows next to the
		// one-time code, and the remote gateway refuses the method.
		client.MethodPairingHint: d.handlePairingHint,
		// Who is connected right now, across both listeners: the studio, the
		// command line, a lead agent and any paired device, each with the caller
		// scope it was resolved to. It stays on the trusted local socket.
		client.MethodClientsList:   d.handleClientsList,
		client.MethodPluginList:    d.handlePluginList,
		client.MethodPluginEnable:  d.handlePluginEnable,
		client.MethodPluginDisable: d.handlePluginDisable,
		client.MethodThemeGet:      d.handleThemeGet,
		client.MethodThemeSet:      d.handleThemeSet,
		// The prompt injection policy and the two-pool swarm concurrency quota of
		// this computer are read and written here. A write takes effect at once:
		// the stored quota becomes the one this boot enforces, so a wave started
		// after it is held to the new quota without a restart.
		client.MethodPromptSettingsGet: d.handlePromptSettingsGet,
		client.MethodPromptSettingsSet: d.handlePromptSettingsSet,
		client.MethodPromptPreview:     d.handlePromptPreview,
		client.MethodDispatchQuotaGet:  d.handleDispatchQuotaGet,
		client.MethodDispatchQuotaSet:  d.handleDispatchQuotaSetNow,
		// The resource budget of this computer: how long idle agents and upstream
		// MCP connections may live, how much of a tool result the broker forwards,
		// how many heavy commands run at once and which shared caches are on. A
		// write is stored in settings.json and enforced at once, so the machine
		// follows the budget without a restart.
		client.MethodResourceBudgetGet: d.handleResourceBudgetGet,
		client.MethodResourceBudgetSet: d.handleResourceBudgetSet,
		client.MethodResourceStatus:    d.handleResourceStatus,
		// The listener of paired devices is switched from this computer alone:
		// a device that arrived through it never reads or moves it, and the
		// remote gateway refuses both methods as if they did not exist.
		client.MethodRemoteGatewayGet: d.handleRemoteGatewayGet,
		client.MethodRemoteGatewaySet: d.handleRemoteGatewaySet,
	}
	for name, handler := range local {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}

	// A paired device reads the policy and the quota this computer applies, and
	// renders a preview of the prompt a session would receive. It never changes
	// either of them: the write group stays on the trusted local socket alone.
	// Acknowledging a notification clears the unread badge across the daemon
	// (and broadcasts notifications.read so desktop and phone stay in sync).
	remote := map[string]gateway.RPCHandlerFunc{
		client.MethodSystemHealth:           d.handleHealth,
		client.MethodNotificationBadgeState: d.handleBadgeState,
		client.MethodNotificationsMarkRead:  d.handleMarkRead,
		client.MethodWorkList:               d.handleWorkList,
		client.MethodPluginList:             d.handlePluginList,
		client.MethodThemeGet:               d.handleThemeGet,
		client.MethodPromptSettingsGet:      d.handlePromptSettingsGet,
		client.MethodPromptPreview:          d.handlePromptPreview,
		client.MethodDispatchQuotaGet:       d.handleDispatchQuotaGet,
		// A paired device reads the resource budget this computer applies and what
		// it holds right now. It never replaces the budget: that stays on the
		// trusted local socket alone.
		client.MethodResourceBudgetGet: d.handleResourceBudgetGet,
		client.MethodResourceStatus:    d.handleResourceStatus,
	}
	for name, handler := range remote {
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	if err := d.registerStudioMethods(); err != nil {
		return err
	}
	if err := d.registerAgentMethods(); err != nil {
		return err
	}
	if err := d.registerDispatchMethods(); err != nil {
		return err
	}
	if err := d.registerACPMethods(); err != nil {
		return err
	}
	if err := d.registerSubscriptionMethods(); err != nil {
		return err
	}
	if err := d.registerGenUIMethods(); err != nil {
		return err
	}
	if err := d.registerIntegrationMethods(); err != nil {
		return err
	}
	if err := d.registerSteerMethods(); err != nil {
		return err
	}
	// The unified config of this computer: the four config.* methods any client
	// reads and writes through the caller scope it was resolved to, and the
	// ade_* surface the guard rails of the lead agent are wrapped in.
	if err := d.registerConfigMethods(); err != nil {
		return err
	}
	if err := d.registerMergeTrainMethods(); err != nil {
		return err
	}
	return d.registerCapabilityMethods()
}

// handleDispatchQuotaSetNow answers dispatch.quota.set and makes the stored
// quota the one this boot enforces. The handler that writes settings.json is
// the same one the control plane of the client package speaks to; this one adds
// the effect: a wave that starts after the call is held to the new quota of both
// pools, so a person raises the fan-out of a running daemon without a restart.
func (d *Daemon) handleDispatchQuotaSetNow(ctx context.Context, params json.RawMessage) (any, error) {
	answer, err := d.handleDispatchQuotaSet(ctx, params)
	if err != nil {
		return nil, err
	}
	view, ok := answer.(client.DispatchQuotaView)
	if !ok {
		return nil, internalError(errors.New("the quota the daemon stored is not the one it answers with"))
	}
	if err := d.dispatch.swarm().setPolicy(view.Policy); err != nil {
		return nil, internalError(err)
	}
	return view, nil
}

// handleHealth answers system.health.
func (d *Daemon) handleHealth(_ context.Context, _ json.RawMessage) (any, error) {
	started := d.StartedAt()
	out := healthResult{
		Status:          "starting",
		ProtocolVersion: protocol.Version,
		RPCVersion:      client.JSONRPCVersion,
		Version:         d.cfg.Version,
		ListenAddr:      d.SocketPath(),
		BootID:          d.events.BootID(),
		Managed:         d.cfg.Managed,
	}
	if !started.IsZero() {
		out.Status = "ok"
		out.OK = true
		out.UptimeSeconds = d.Uptime()
		stamp := started
		out.StartedAt = &stamp
	}
	if addr := d.Address(); addr != "" {
		out.ListenAddr = d.SocketPath() + "," + addr
	}
	return out, nil
}

// handleShutdown answers system.shutdown. The answer leaves before the daemon
// does: closing waits for the requests that run.
func (d *Daemon) handleShutdown(_ context.Context, _ json.RawMessage) (any, error) {
	d.logger.Info("daemon asked to stop")
	// The config watcher and the plugin hot reload scan stop with the daemon, so
	// a stopped daemon leaves nothing reading its files.
	d.closeConfigService()
	d.stopOnce.Do(func() { close(d.stopAsked) })
	return map[string]bool{"ok": true}, nil
}

// handleBadgeState answers notifications.badge_state.
func (d *Daemon) handleBadgeState(_ context.Context, _ json.RawMessage) (any, error) {
	state := d.currentBadge()
	if err := state.Validate(); err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	return state, nil
}

// handleMarkRead answers notifications.mark_read: it marks the acknowledged
// notifications read and reports how many are left.
func (d *Daemon) handleMarkRead(_ context.Context, params json.RawMessage) (any, error) {
	var ack client.ReadAck
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &ack); err != nil {
			return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
	}
	if err := d.notifications.MarkRead(ack); err != nil {
		return nil, err
	}
	next, err := d.syncBadge()
	if err != nil {
		return nil, internalError(err)
	}
	d.publish(eventNotificationsRead, next)
	return markReadResult{OK: true, TotalUnread: next.TotalUnread}, nil
}

// handleWorkList answers work.list by asking the HiveWork engine of the runtime.
func (d *Daemon) handleWorkList(ctx context.Context, params json.RawMessage) (any, error) {
	var filter client.WorkFilter
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &filter); err != nil {
			return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
	}
	rt := d.Runtime()
	if rt == nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: "the runtime is not open"}
	}
	hiveEngine := rt.Engine()
	if hiveEngine == nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: "the runtime opened no engine"}
	}
	items, err := hiveEngine.ListWork(ctx, engine.ListWorkInput{
		Offset:    filter.Offset,
		ProjectID: filter.ProjectID,
		ParentID:  filter.ParentID,
		Owner:     filter.Owner,
		Statuses:  filter.Statuses,
		Limit:     filter.Limit,
	})
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	if items == nil {
		items = []engine.Work{}
	}
	return items, nil
}

// handlePairingCreate mints a one-time pairing code for a device name.
func (d *Daemon) handlePairingCreate(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Name string `json:"name"`
		// DeviceName is accepted as an alias of Name.
		DeviceName string `json:"deviceName"`
	}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(p.DeviceName)
	}
	code, expiresAt, err := d.pairing.CreatePairingCode(name)
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	return pairingCodeResult{Code: code, DeviceName: name, ExpiresAt: expiresAt}, nil
}

// handlePairingList answers pairing.list with every paired device. The device
// credential itself is never part of the answer.
func (d *Daemon) handlePairingList(_ context.Context, _ json.RawMessage) (any, error) {
	devices := d.pairing.ListDevices()
	if devices == nil {
		devices = []gateway.Device{}
	}
	return map[string]any{"devices": devices}, nil
}

// handlePairingRevoke answers pairing.revoke: every credential of the device
// stops authenticating immediately.
func (d *Daemon) handlePairingRevoke(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		DeviceID string `json:"deviceId"`
		ID       string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	id := strings.TrimSpace(p.DeviceID)
	if id == "" {
		id = strings.TrimSpace(p.ID)
	}
	if id == "" {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "deviceId is required"}
	}
	if err := d.pairing.Revoke(id); err != nil {
		code := codeInternalError
		if errors.Is(err, gateway.ErrDeviceNotFound) {
			code = codeNotFound
		}
		return nil, &gateway.RPCError{Code: code, Message: err.Error()}
	}
	return map[string]any{"ok": true, "deviceId": id}, nil
}

// handlePluginList answers plugin.list.
func (d *Daemon) handlePluginList(_ context.Context, _ json.RawMessage) (any, error) {
	return pluginListResult{Plugins: pluginStatuses(d.plugins)}, nil
}

// handlePluginEnable answers plugin.enable.
func (d *Daemon) handlePluginEnable(ctx context.Context, params json.RawMessage) (any, error) {
	id, err := pluginIDFromParams(params)
	if err != nil {
		return nil, err
	}
	if err := d.plugins.Enable(ctx, id); err != nil {
		return nil, pluginError(err)
	}
	d.publish(eventPluginChanged, map[string]string{"id": id, "state": "enabled"})
	return pluginListResult{OK: true, ID: id, Plugins: pluginStatuses(d.plugins)}, nil
}

// handlePluginDisable answers plugin.disable.
func (d *Daemon) handlePluginDisable(ctx context.Context, params json.RawMessage) (any, error) {
	id, err := pluginIDFromParams(params)
	if err != nil {
		return nil, err
	}
	if err := d.plugins.Disable(ctx, id); err != nil {
		return nil, pluginError(err)
	}
	d.publish(eventPluginChanged, map[string]string{"id": id, "state": "disabled"})
	return pluginListResult{OK: true, ID: id, Plugins: pluginStatuses(d.plugins)}, nil
}

// handleThemeGet answers theme.get.
func (d *Daemon) handleThemeGet(_ context.Context, _ json.RawMessage) (any, error) {
	return themeResult{ID: d.settings.Theme(), Available: themeCatalog()}, nil
}

// handleThemeSet answers theme.set.
func (d *Daemon) handleThemeSet(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "theme id is required"}
	}
	if err := d.settings.SetTheme(id); err != nil {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	d.publish(eventThemeChanged, map[string]string{"id": id})
	return themeResult{ID: id, Available: themeCatalog()}, nil
}

// pluginStatuses lists the plugins of the host.
func pluginStatuses(host *plugins.Host) []plugins.PluginStatus {
	if host == nil {
		return []plugins.PluginStatus{}
	}
	statuses := host.Plugins()
	if statuses == nil {
		statuses = []plugins.PluginStatus{}
	}
	return statuses
}

// pluginIDFromParams reads the plugin id of a plugin.enable or plugin.disable
// request.
func pluginIDFromParams(params json.RawMessage) (string, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return "", &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return "", &gateway.RPCError{Code: codeInvalidParams, Message: "plugin id is required"}
	}
	return id, nil
}

// handleClientsList answers clients.list: every client this daemon serves right
// now, across both listeners - the local socket the studio, the command line
// and a lead agent reach, and the listener the paired devices arrive on - with
// the caller scope each of them was resolved to. One daemon serves several
// clients at once and this is the one place that says who they are.
func (d *Daemon) handleClientsList(_ context.Context, _ json.RawMessage) (any, error) {
	type key struct {
		scope    protocol.CallerScope
		clientID string
		kind     string
	}
	merged := make(map[key]gateway.ConnectedClient)
	for _, server := range []*gateway.Server{d.local, d.remote} {
		if server == nil {
			continue
		}
		for _, connected := range server.Clients() {
			entry := key{scope: connected.Scope, clientID: connected.ClientID, kind: connected.Kind}
			if existing, ok := merged[entry]; ok && !connected.LastSeen.After(existing.LastSeen) {
				continue
			}
			merged[entry] = connected
		}
	}
	out := make([]gateway.ConnectedClient, 0, len(merged))
	for _, connected := range merged {
		out = append(out, connected)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].ClientID != out[j].ClientID {
			return out[i].ClientID < out[j].ClientID
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

// pluginError maps a plugin host failure to an RPC error. An unknown plugin is
// a not-found answer rather than an internal failure.
func pluginError(err error) error {
	if err == nil {
		return nil
	}
	code := codeInternalError
	if strings.Contains(err.Error(), "unknown plugin") {
		code = codeNotFound
	}
	return &gateway.RPCError{Code: code, Message: err.Error()}
}
