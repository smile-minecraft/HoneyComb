package plugins

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Permission classes, matching the four groups of protocol.PluginPermissions.
const (
	// PermissionClassUI covers declarative UI and extension point registration.
	PermissionClassUI = "ui"
	// PermissionClassHiveWork covers HiveWork data access.
	PermissionClassHiveWork = "hiveWork"
	// PermissionClassWorkspace covers project workspace file access.
	PermissionClassWorkspace = "workspace"
	// PermissionClassNetwork covers outbound network access.
	PermissionClassNetwork = "network"
)

// Capability tokens the host knows how to check. A plugin only receives the
// capabilities its manifest lists, and every unlisted capability is denied.
const (
	// CapabilityChannelRegister registers a rail channel extension point.
	CapabilityChannelRegister = "channel.register"
	// CapabilitySurfaceRegister registers a main surface extension point.
	CapabilitySurfaceRegister = "surface.register"
	// CapabilityUsageActionRegister registers a usage panel action.
	CapabilityUsageActionRegister = "usageAction.register"
	// CapabilityCommandRegister registers a palette command.
	CapabilityCommandRegister = "command.register"
	// CapabilityEventHookSubscribe subscribes a handler to domain events.
	CapabilityEventHookSubscribe = "eventHook.subscribe"
	// CapabilityThemeRegister registers a VS Code colour theme.
	CapabilityThemeRegister = "theme.register"
	// CapabilityProviderRegister registers an MCP, skill or bot provider.
	CapabilityProviderRegister = "provider.register"
	// CapabilityWebviewPreview renders the declared WebviewPreview asset.
	CapabilityWebviewPreview = "surface.webviewPreview"
	// CapabilityUIRender renders a declarative UI tree.
	CapabilityUIRender = "ui.render"
	// CapabilityWorkRead reads HiveWork records.
	CapabilityWorkRead = "work.read"
	// CapabilityWorkWrite mutates HiveWork records.
	CapabilityWorkWrite = "work.write"
	// CapabilityWorkspaceRead reads files inside the project workspace.
	CapabilityWorkspaceRead = "workspace.read"
	// CapabilityWorkspaceWrite writes files inside the project workspace.
	CapabilityWorkspaceWrite = "workspace.write"
	// CapabilityNetworkConnect opens an outbound connection to a whitelisted host.
	CapabilityNetworkConnect = "net.connect"
)

// permissionClasses lists every class the firewall understands.
var permissionClasses = map[string]struct{}{
	PermissionClassUI:        {},
	PermissionClassHiveWork:  {},
	PermissionClassWorkspace: {},
	PermissionClassNetwork:   {},
}

// PermissionDeniedError reports a capability the firewall refused. Every
// instance carries the running denial count for the plugin.
type PermissionDeniedError struct {
	// PluginID is the plugin that asked for the capability.
	PluginID string
	// Class is the permission class of the request.
	Class string
	// Capability is the concrete capability token or network host.
	Capability string
	// Reason explains the refusal.
	Reason string
	// Denials is the plugin's denial count after this refusal.
	Denials int64
}

// Error implements the error interface.
func (e *PermissionDeniedError) Error() string {
	return fmt.Sprintf("plugins: permission denied for %s (%s/%s): %s (denials=%d)",
		e.PluginID, e.Class, e.Capability, e.Reason, e.Denials)
}

// Unwrap keeps errors.Is(err, ErrPermissionDenied) working.
func (e *PermissionDeniedError) Unwrap() error { return ErrPermissionDenied }

// grantSet holds the capabilities a plugin was granted per class.
type grantSet struct {
	declared  protocol.PluginPermissions
	ui        map[string]struct{}
	hiveWork  map[string]struct{}
	workspace map[string]struct{}
	network   map[string]struct{}
}

// newGrantSet builds the lookup tables for one plugin manifest.
func newGrantSet(perms protocol.PluginPermissions) *grantSet {
	return &grantSet{
		declared:  clonePermissions(perms),
		ui:        tokenSet(perms.UI, false),
		hiveWork:  tokenSet(perms.HiveWork, false),
		workspace: tokenSet(perms.Workspace, false),
		network:   tokenSet(perms.Network, true),
	}
}

// clonePermissions copies every slice so callers cannot mutate firewall state.
func clonePermissions(perms protocol.PluginPermissions) protocol.PluginPermissions {
	return protocol.PluginPermissions{
		UI:        append([]string(nil), perms.UI...),
		HiveWork:  append([]string(nil), perms.HiveWork...),
		Workspace: append([]string(nil), perms.Workspace...),
		Network:   append([]string(nil), perms.Network...),
	}
}

// tokenSet normalises permission entries into a lookup table. Network hosts are
// case-folded; capability tokens are matched exactly after trimming.
func tokenSet(entries []string, foldCase bool) map[string]struct{} {
	set := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if foldCase {
			trimmed = strings.ToLower(trimmed)
		}
		set[trimmed] = struct{}{}
	}
	return set
}

// permissionDeniedPayload is the audit payload of a refused capability.
type permissionDeniedPayload struct {
	PluginID   string `json:"pluginId"`
	Class      string `json:"class"`
	Capability string `json:"capability"`
	Reason     string `json:"reason"`
	Denials    int64  `json:"denials"`
	At         string `json:"at"`
}

// Firewall is the least-privilege gate of the plugin host. It grants exactly
// the capabilities a manifest declares, denies everything else, counts every
// refusal, and publishes an audit event for each one. Network access is denied
// outright until a manifest whitelists the host.
type Firewall struct {
	mu           sync.RWMutex
	auditor      *Auditor
	grants       map[string]*grantSet
	denials      map[string]int64
	pluginDenies map[string]int64
	totalDenies  int64
	now          func() time.Time
}

// NewFirewall returns a firewall with no grants: every plugin is denied until
// Grant is called.
func NewFirewall(auditor *Auditor) *Firewall {
	return &Firewall{
		auditor:      auditor,
		grants:       make(map[string]*grantSet),
		denials:      make(map[string]int64),
		pluginDenies: make(map[string]int64),
		now:          time.Now,
	}
}

// Grant installs the permissions a plugin declared. Granting replaces any
// earlier grant for the same plugin.
func (f *Firewall) Grant(pluginID string, perms protocol.PluginPermissions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[pluginID] = newGrantSet(perms)
}

// Revoke removes every grant of a plugin, so later checks are denied.
func (f *Firewall) Revoke(pluginID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.grants, pluginID)
}

// Grants returns a copy of the permissions currently granted to a plugin.
func (f *Firewall) Grants(pluginID string) (protocol.PluginPermissions, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	grant, ok := f.grants[pluginID]
	if !ok {
		return protocol.PluginPermissions{}, false
	}
	return clonePermissions(grant.declared), true
}

// Check reports whether pluginID may exercise capability in class. A nil error
// means the capability is granted.
func (f *Firewall) Check(ctx context.Context, pluginID, class, capability string) error {
	if class == PermissionClassNetwork {
		return f.AllowNetwork(ctx, pluginID, capability)
	}
	if _, known := permissionClasses[class]; !known {
		return f.deny(ctx, pluginID, class, capability, "unknown permission class")
	}
	token := strings.TrimSpace(capability)
	if token == "" {
		return f.deny(ctx, pluginID, class, capability, "empty capability")
	}
	f.mu.RLock()
	grant, granted := f.grants[pluginID]
	var allowed bool
	if granted {
		switch class {
		case PermissionClassUI:
			_, allowed = grant.ui[token]
		case PermissionClassHiveWork:
			_, allowed = grant.hiveWork[token]
		case PermissionClassWorkspace:
			_, allowed = grant.workspace[token]
		}
	}
	f.mu.RUnlock()
	if !granted {
		return f.deny(ctx, pluginID, class, token, "manifest declares no permissions")
	}
	if !allowed {
		return f.deny(ctx, pluginID, class, token, "capability is not declared in plugin.toml")
	}
	return nil
}

// AllowUI reports whether a plugin may use a UI capability.
func (f *Firewall) AllowUI(ctx context.Context, pluginID, capability string) error {
	return f.Check(ctx, pluginID, PermissionClassUI, capability)
}

// AllowHiveWork reports whether a plugin may use a HiveWork capability.
func (f *Firewall) AllowHiveWork(ctx context.Context, pluginID, capability string) error {
	return f.Check(ctx, pluginID, PermissionClassHiveWork, capability)
}

// AllowWorkspace reports whether a plugin may use a workspace capability.
func (f *Firewall) AllowWorkspace(ctx context.Context, pluginID, capability string) error {
	return f.Check(ctx, pluginID, PermissionClassWorkspace, capability)
}

// AllowNetwork reports whether a plugin may reach host. The default is a hard
// deny: only hosts listed verbatim in the manifest's network whitelist pass.
func (f *Firewall) AllowNetwork(ctx context.Context, pluginID, host string) error {
	normalised := strings.ToLower(strings.TrimSpace(host))
	if normalised == "" {
		return f.deny(ctx, pluginID, PermissionClassNetwork, host, "empty network host")
	}
	if strings.ContainsAny(normalised, " /\\") {
		return f.deny(ctx, pluginID, PermissionClassNetwork, normalised, "malformed network host")
	}
	f.mu.RLock()
	grant, granted := f.grants[pluginID]
	var allowed bool
	if granted {
		_, allowed = grant.network[normalised]
	}
	f.mu.RUnlock()
	if !granted {
		return f.deny(ctx, pluginID, PermissionClassNetwork, normalised, "manifest declares no network whitelist")
	}
	if !allowed {
		return f.deny(ctx, pluginID, PermissionClassNetwork, normalised, "host is not whitelisted in plugin.toml")
	}
	return nil
}

// deny counts a refusal and publishes its audit event.
func (f *Firewall) deny(ctx context.Context, pluginID, class, capability, reason string) error {
	key := class + "\x00" + pluginID + "\x00" + capability
	f.mu.Lock()
	f.denials[key]++
	f.pluginDenies[pluginID]++
	f.totalDenies++
	denials := f.pluginDenies[pluginID]
	f.mu.Unlock()
	if f.auditor != nil {
		payload := permissionDeniedPayload{
			PluginID:   pluginID,
			Class:      class,
			Capability: capability,
			Reason:     reason,
			Denials:    denials,
			At:         f.now().UTC().Format(time.RFC3339Nano),
		}
		// The refusal already happened; a failing event sink must not turn a
		// denial into an allowance, so the emission error is only counted.
		_ = f.auditor.Emit(ctx, EventPluginPermissionDenied, payload)
	}
	return &PermissionDeniedError{
		PluginID:   pluginID,
		Class:      class,
		Capability: capability,
		Reason:     reason,
		Denials:    denials,
	}
}

// Denials reports how many capability checks a plugin has lost.
func (f *Firewall) Denials(pluginID string) int64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.pluginDenies[pluginID]
}

// TotalDenials reports the denials across every plugin.
func (f *Firewall) TotalDenials() int64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.totalDenies
}

// DeniedCapabilities reports the denial count per class and capability for one
// plugin, so an operator can see what a plugin keeps asking for.
func (f *Firewall) DeniedCapabilities(pluginID string) map[string]int64 {
	prefix := "\x00" + pluginID + "\x00"
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make(map[string]int64)
	for key, count := range f.denials {
		index := strings.Index(key, prefix)
		if index < 0 {
			continue
		}
		class := key[:index]
		capability := key[index+len(prefix):]
		out[class+"/"+capability] = count
	}
	return out
}
