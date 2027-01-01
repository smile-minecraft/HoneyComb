package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// PluginState describes the lifecycle state of one plugin known to the host.
type PluginState string

// The lifecycle states a plugin moves through.
const (
	// StateUntrusted is a project plugin blocked by workspace trust.
	StateUntrusted PluginState = "untrusted"
	// StateLoaded is a plugin whose runtime is prepared but not enabled.
	StateLoaded PluginState = "loaded"
	// StateEnabled is a plugin serving commands, events, and surfaces.
	StateEnabled PluginState = "enabled"
	// StateDisabled is a plugin that was enabled and then stopped.
	StateDisabled PluginState = "disabled"
	// StateFailed is a plugin the host could not prepare or start.
	StateFailed PluginState = "failed"
)

// PluginStatus is the operator-facing view of one plugin.
type PluginStatus struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Version       string      `json:"version"`
	Source        Source      `json:"source"`
	Dir           string      `json:"dir"`
	Runtime       string      `json:"runtime"`
	State         PluginState `json:"state"`
	Trusted       bool        `json:"trusted"`
	Contributions int         `json:"contributions"`
	Denials       int64       `json:"denials"`
	Reason        string      `json:"reason,omitempty"`
}

// Options configures a Host. Either UserRoot or ProjectPath must be set; the
// host never guesses a root it was not given.
type Options struct {
	// UserRoot is the user plugin directory, usually ~/.honeycomb/plugins.
	UserRoot string
	// ProjectPath is the workspace whose .honeycomb/plugins directory is scanned.
	ProjectPath string
	// Trust gates project plugins. A nil store trusts no workspace.
	Trust *TrustStore
	// Sink receives plugin audit events.
	Sink protocol.EventSink
	// Sandbox bounds embedded sobek invocations.
	Sandbox SandboxLimits
	// Process bounds the out-of-process runtime supervisor.
	Process ProcessLimits
	// HostCall services host.call requests that passed the firewall.
	HostCall HostCallFunc
	// Approvals records the binding of each workspace plugin the person at this
	// computer approved. A nil store means no workspace plugin is approved, so a
	// reload of one needs a confirmation instead of running unapproved.
	Approvals *ApprovalStore
}

// LoadReport summarizes one LoadAll pass.
type LoadReport struct {
	// Loaded lists the plugin ids whose runtime is prepared.
	Loaded []string `json:"loaded"`
	// Blocked lists untrusted and unloadable plugins with their reasons.
	Blocked []Rejection `json:"blocked"`
	// Rejected lists directories that failed discovery.
	Rejected []Rejection `json:"rejected"`
}

// EventDispatchResult is the outcome of one event hook invocation.
type EventDispatchResult struct {
	// PluginID owns the hook.
	PluginID string `json:"pluginId"`
	// HookID is the contributed hook id.
	HookID string `json:"hookId"`
	// Handler is the handler name declared by the hook.
	Handler string `json:"handler"`
	// Result is the JSON the handler returned, when it returned one.
	Result json.RawMessage `json:"result,omitempty"`
	// Error explains why this hook failed. A failure never stops other hooks.
	Error string `json:"error,omitempty"`
}

// hostAuditPayload is the shared audit payload of discovery, trust, and
// lifecycle events.
type hostAuditPayload struct {
	PluginID    string `json:"pluginId,omitempty"`
	Source      string `json:"source,omitempty"`
	Runtime     string `json:"runtime,omitempty"`
	ProjectPath string `json:"projectPath,omitempty"`
	Reason      string `json:"reason,omitempty"`
	At          string `json:"at"`
}

// pluginEntry is one plugin the host knows about.
type pluginEntry struct {
	candidate Candidate
	state     PluginState
	runtime   Runtime
	reason    string
}

// Host is the unified plugin host. It discovers plugins, enforces workspace
// trust, owns the permission firewall, the extension point registry, and the
// declarative UI bridge, and drives whichever runtime a plugin declared.
type Host struct {
	opts       Options
	auditor    *Auditor
	firewall   *Firewall
	registry   *Registry
	ui         *UIBridge
	discoverer *Discoverer

	mu      sync.Mutex
	plugins map[string]*pluginEntry
	order   []string
	closed  bool
	// generations maps a plugin id to the generation that is serving it, so an
	// invocation is always tied to the generation it belongs to and a retired
	// generation stops instead of writing into the one that replaced it.
	generations map[string]*generation
	// generationSeq counts up across every reload of the whole host.
	generationSeq uint64
}

// NewHost returns a host for the configured roots. The returned host has no
// plugins loaded until LoadAll runs, and grants no permissions until Enable.
func NewHost(opts Options) (*Host, error) {
	if strings.TrimSpace(opts.UserRoot) == "" && strings.TrimSpace(opts.ProjectPath) == "" {
		return nil, errors.New("plugins: host requires a user root or a project path")
	}
	opts.Sandbox = opts.Sandbox.WithDefaults()
	opts.Process = opts.Process.WithDefaults()
	auditor := NewAuditor(opts.Sink)
	firewall := NewFirewall(auditor)
	return &Host{
		opts:     opts,
		auditor:  auditor,
		firewall: firewall,
		registry: NewRegistry(firewall),
		ui:       NewUIBridge(auditor),
		discoverer: &Discoverer{
			UserRoot:    opts.UserRoot,
			ProjectPath: opts.ProjectPath,
			Trust:       opts.Trust,
			Auditor:     auditor,
		},
		plugins:     make(map[string]*pluginEntry),
		generations: make(map[string]*generation),
	}, nil
}

// Auditor exposes the audit publisher of the host.
func (h *Host) Auditor() *Auditor { return h.auditor }

// Firewall exposes the permission firewall of the host.
func (h *Host) Firewall() *Firewall { return h.firewall }

// Registry exposes the extension point registry of the host.
func (h *Host) Registry() *Registry { return h.registry }

// UI exposes the declarative UI bridge of the host.
func (h *Host) UI() *UIBridge { return h.ui }

// Trust exposes the workspace trust store of the host, which may be nil.
func (h *Host) Trust() *TrustStore { return h.opts.Trust }

// Options reports the options the host was built with.
func (h *Host) Options() Options { return h.opts }

// LoadAll discovers every plugin and prepares the runtime of each trusted one.
// Project plugins without an approved workspace, and plugins whose runtime
// cannot be prepared, are reported as blocked and never executed.
func (h *Host) LoadAll(ctx context.Context) (LoadReport, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return LoadReport{}, ErrHostClosed
	}
	h.mu.Unlock()

	discovery, err := h.discoverer.Discover(ctx)
	if err != nil {
		return LoadReport{}, err
	}
	report := LoadReport{Rejected: discovery.Rejected}
	for _, candidate := range discovery.Plugins {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if !candidate.Trusted {
			reason := "workspace is not trusted; approve the workspace to load project plugins"
			report.Blocked = append(report.Blocked, Rejection{
				Path:   candidate.Manifest.Path,
				ID:     candidate.ID,
				Reason: reason,
				Err:    ErrWorkspaceNotTrusted,
			})
			h.recordBlocked(candidate, StateUntrusted, reason)
			_ = h.auditor.Emit(ctx, EventPluginTrustDenied, hostAuditPayload{
				PluginID:    candidate.ID,
				Source:      string(candidate.Source),
				Runtime:     string(candidate.Manifest.Runtime),
				ProjectPath: h.opts.ProjectPath,
				Reason:      reason,
				At:          time.Now().UTC().Format(time.RFC3339Nano),
			})
			continue
		}
		if err := h.load(ctx, candidate); err != nil {
			report.Blocked = append(report.Blocked, Rejection{
				Path:   candidate.Manifest.Path,
				ID:     candidate.ID,
				Reason: err.Error(),
				Err:    err,
			})
			continue
		}
		report.Loaded = append(report.Loaded, candidate.ID)
	}
	return report, nil
}

// recordBlocked remembers a plugin the host refused or failed to prepare, so
// Plugins can report it with the right lifecycle state.
func (h *Host) recordBlocked(candidate Candidate, state PluginState, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.plugins[candidate.ID]; exists {
		return
	}
	h.plugins[candidate.ID] = &pluginEntry{
		candidate: candidate,
		state:     state,
		reason:    reason,
	}
	h.order = append(h.order, candidate.ID)
}

// load prepares the runtime of one trusted candidate and records it as loaded.
func (h *Host) load(ctx context.Context, candidate Candidate) error {
	runtime, err := h.prepareRuntime(candidate)
	if err != nil {
		h.recordBlocked(candidate, StateFailed, err.Error())
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrHostClosed
	}
	if existing, exists := h.plugins[candidate.ID]; exists {
		// A placeholder left by an untrusted or unloadable scan is replaced
		// once the workspace is approved, so trust never has to be granted
		// before the first scan.
		if existing.runtime != nil || existing.state == StateLoaded || existing.state == StateEnabled {
			return fmt.Errorf("%w: plugin %s is already loaded", ErrRegistryConflict, candidate.ID)
		}
	}
	h.plugins[candidate.ID] = &pluginEntry{
		candidate: candidate,
		state:     StateLoaded,
		runtime:   runtime,
	}
	// Every loaded runtime serves as one generation with its own context, so a
	// reload replaces a generation instead of sharing one.
	h.assignGenerationLocked(candidate, runtime)
	for _, id := range h.order {
		if id == candidate.ID {
			return nil
		}
	}
	h.order = append(h.order, candidate.ID)
	return nil
}

// prepareRuntime builds the runtime a manifest declared. Every asset path is
// already contained by the manifest and registry checks; the entry is resolved
// again so a symlink swapped in after discovery still cannot escape.
func (h *Host) prepareRuntime(candidate Candidate) (Runtime, error) {
	entry, err := ResolveAsset(candidate.Dir, candidate.Manifest.Entry)
	if err != nil {
		return nil, fmt.Errorf("plugins: %s entry: %w", candidate.ID, err)
	}
	if err := requireRegularFile(entry); err != nil {
		return nil, fmt.Errorf("plugins: %s entry: %w", candidate.ID, err)
	}
	switch candidate.Manifest.Runtime {
	case protocol.PluginRuntimeSobek:
		return newSobekRuntime(candidate.ID, candidate.Dir, entry, h.opts.Sandbox, h.firewall, h.auditor, h.opts.HostCall)
	case protocol.PluginRuntimeProcess:
		return newProcessRuntime(candidate.ID, candidate.Dir, entry, candidate.Manifest.PluginManifest, h.opts.Process, h.auditor)
	default:
		return nil, fmt.Errorf("%w: runtime %q is not hosted", ErrInvalidManifest, candidate.Manifest.Runtime)
	}
}

// Enable grants a plugin its declared permissions, registers its
// contributions, and starts its runtime. Registration is atomic: a refused
// capability or a conflicting id leaves the plugin disabled.
func (h *Host) Enable(ctx context.Context, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.enableLocked(ctx, id)
}

// enableLocked grants a plugin its permissions, registers its contributions, and
// starts its runtime. Callers must hold h.mu.
func (h *Host) enableLocked(ctx context.Context, id string) error {
	if h.closed {
		return ErrHostClosed
	}
	entry, ok := h.plugins[id]
	if !ok {
		return fmt.Errorf("plugins: unknown plugin %s", id)
	}
	switch entry.state {
	case StateEnabled:
		return nil
	case StateUntrusted:
		return fmt.Errorf("%w: project plugin %s needs an approved workspace", ErrWorkspaceNotTrusted, id)
	}
	if entry.runtime == nil {
		runtime, err := h.prepareRuntime(entry.candidate)
		if err != nil {
			entry.state = StateFailed
			entry.reason = err.Error()
			return err
		}
		entry.runtime = runtime
		h.assignGenerationLocked(entry.candidate, runtime)
	}
	manifest := entry.candidate.Manifest
	h.firewall.Grant(id, manifest.Permissions)
	if err := h.registry.Register(ctx, Registration{
		PluginID:    id,
		Dir:         entry.candidate.Dir,
		Contributes: manifest.Contributes,
	}); err != nil {
		h.firewall.Revoke(id)
		return err
	}
	if processRuntime, ok := entry.runtime.(*processRuntime); ok {
		if err := processRuntime.Start(ctx); err != nil {
			h.registry.Unregister(id)
			h.firewall.Revoke(id)
			entry.state = StateFailed
			entry.reason = err.Error()
			return err
		}
	}
	entry.state = StateEnabled
	entry.reason = ""
	_ = h.auditor.Emit(ctx, EventPluginEnabled, hostAuditPayload{
		PluginID: id,
		Source:   string(entry.candidate.Source),
		Runtime:  string(manifest.Runtime),
		At:       time.Now().UTC().Format(time.RFC3339Nano),
	})
	return nil
}

// Disable stops a plugin: its contributions, permissions, and runtime are all
// released. A disabled plugin can be enabled again later.
func (h *Host) Disable(ctx context.Context, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.disableLocked(ctx, id, EventPluginDisabled)
}

// disableLocked releases every resource of one plugin. Callers must hold h.mu.
func (h *Host) disableLocked(ctx context.Context, id string, eventKind string) error {
	entry, ok := h.plugins[id]
	if !ok {
		return fmt.Errorf("plugins: unknown plugin %s", id)
	}
	if entry.state != StateEnabled {
		return nil
	}
	h.registry.Unregister(id)
	h.firewall.Revoke(id)
	h.ui.Reset(id)
	entry.state = StateDisabled
	_ = h.auditor.Emit(ctx, eventKind, hostAuditPayload{
		PluginID: id,
		Source:   string(entry.candidate.Source),
		Runtime:  string(entry.candidate.Manifest.Runtime),
		At:       time.Now().UTC().Format(time.RFC3339Nano),
	})
	if entry.runtime != nil {
		runtime := entry.runtime
		entry.runtime = nil
		if err := runtime.Close(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Unload removes a plugin from the host entirely, releasing everything Disable
// releases and forgetting the plugin.
func (h *Host) Unload(ctx context.Context, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.plugins[id]; !ok {
		return fmt.Errorf("plugins: unknown plugin %s", id)
	}
	if err := h.disableLocked(ctx, id, EventPluginUnloaded); err != nil {
		return err
	}
	delete(h.plugins, id)
	for i, registered := range h.order {
		if registered == id {
			h.order = append(h.order[:i], h.order[i+1:]...)
			break
		}
	}
	return nil
}

// Plugins reports every plugin the host knows about, in discovery order.
func (h *Host) Plugins() []PluginStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]PluginStatus, 0, len(h.order))
	for _, id := range h.order {
		entry, ok := h.plugins[id]
		if !ok {
			continue
		}
		status := PluginStatus{
			ID:            entry.candidate.ID,
			Name:          entry.candidate.Manifest.Name,
			Version:       entry.candidate.Manifest.Version,
			Source:        entry.candidate.Source,
			Dir:           entry.candidate.Dir,
			Runtime:       string(entry.candidate.Manifest.Runtime),
			State:         entry.state,
			Trusted:       entry.candidate.Trusted,
			Contributions: h.registry.count(id),
			Denials:       h.firewall.Denials(id),
			Reason:        entry.reason,
		}
		out = append(out, status)
	}
	return out
}

// enabledRuntime returns the runtime of an enabled plugin.
func (h *Host) enabledRuntime(id string) (Runtime, *pluginEntry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, ErrHostClosed
	}
	entry, ok := h.plugins[id]
	if !ok {
		return nil, nil, fmt.Errorf("plugins: unknown plugin %s", id)
	}
	if entry.state != StateEnabled || entry.runtime == nil {
		return nil, nil, fmt.Errorf("%w: plugin %s is not enabled", ErrRuntimeUnavailable, id)
	}
	return entry.runtime, entry, nil
}

// closedError reports ErrHostClosed once the host has been closed, so every
// entry point refuses work with the same error.
func (h *Host) closedError() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrHostClosed
	}
	return nil
}

// DispatchEvent delivers a domain event to every hook subscribed to it. A hook
// that fails is reported in its own result and never stops the other hooks.
func (h *Host) DispatchEvent(ctx context.Context, kind string, payload json.RawMessage) ([]EventDispatchResult, error) {
	eventKind := strings.TrimSpace(kind)
	if eventKind == "" {
		return nil, errors.New("plugins: event kind is required")
	}
	if err := h.closedError(); err != nil {
		return nil, err
	}
	hooks := h.registry.EventHooksFor(eventKind)
	results := make([]EventDispatchResult, 0, len(hooks))
	for _, hook := range hooks {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		result := EventDispatchResult{
			PluginID: hook.PluginID,
			HookID:   hook.Contribution.ID,
			Handler:  hook.Contribution.Handler,
		}
		runtime, _, err := h.enabledRuntime(hook.PluginID)
		if err != nil {
			result.Error = err.Error()
			results = append(results, result)
			continue
		}
		// The invocation is tied to the generation that is serving the plugin:
		// a hook that is still running when the plugin is reloaded stops with
		// the generation it belongs to.
		callCtx, release := h.invocationContext(ctx, hook.PluginID)
		output, err := runtime.Invoke(callCtx, Invocation{
			Kind:    InvocationEvent,
			Name:    hook.Contribution.Handler,
			Payload: payload,
		})
		release()
		if err != nil {
			result.Error = err.Error()
			results = append(results, result)
			continue
		}
		result.Result = output
		results = append(results, result)
	}
	return results, nil
}

// InvokeCommand runs a registered command on its owning plugin.
func (h *Host) InvokeCommand(ctx context.Context, commandID string, payload json.RawMessage) (json.RawMessage, error) {
	if err := h.closedError(); err != nil {
		return nil, err
	}
	command, ok := h.registry.Command(commandID)
	if !ok {
		return nil, fmt.Errorf("%w: command %q", ErrHandlerNotFound, commandID)
	}
	runtime, _, err := h.enabledRuntime(command.PluginID)
	if err != nil {
		return nil, err
	}
	callCtx, release := h.invocationContext(ctx, command.PluginID)
	defer release()
	return runtime.Invoke(callCtx, Invocation{
		Kind:    InvocationCommand,
		Name:    strings.TrimSpace(commandID),
		Payload: payload,
	})
}

// RenderSurface asks the owning plugin for a declarative UI tree, validates it,
// and publishes the incremental patches against the previous render.
func (h *Host) RenderSurface(ctx context.Context, surfaceID string, payload json.RawMessage) (protocol.DeclarativeUINode, error) {
	var node protocol.DeclarativeUINode
	if err := h.closedError(); err != nil {
		return node, err
	}
	id := strings.TrimSpace(surfaceID)
	surface, ok := h.registry.Surface(id)
	if !ok {
		return node, fmt.Errorf("%w: surface %q", ErrHandlerNotFound, surfaceID)
	}
	runtime, entry, err := h.enabledRuntime(surface.PluginID)
	if err != nil {
		return node, err
	}
	raw, err := runtime.Invoke(ctx, Invocation{
		Kind:    InvocationSurface,
		Name:    id,
		Payload: payload,
	})
	if err != nil {
		return node, err
	}
	if len(raw) == 0 {
		return node, fmt.Errorf("%w: surface %q rendered nothing", ErrUIContract, id)
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return node, fmt.Errorf("%w: surface %q returned invalid JSON: %v", ErrUIContract, id, err)
	}
	if err := ValidateUINode(node, entry.candidate.Dir); err != nil {
		return node, err
	}
	if _, err := h.ui.Apply(ctx, surface.PluginID, id, &node, entry.candidate.Dir); err != nil {
		return node, err
	}
	return node, nil
}

// ApproveWorkspace records an explicit user decision to trust the project
// plugins of projectPath. An empty path approves the host's own project.
func (h *Host) ApproveWorkspace(ctx context.Context, projectPath string) error {
	target := strings.TrimSpace(projectPath)
	if target == "" {
		target = h.opts.ProjectPath
	}
	if target == "" {
		return errors.New("plugins: no workspace to approve")
	}
	if h.opts.Trust == nil {
		return errors.New("plugins: host has no trust store")
	}
	if err := h.opts.Trust.ApproveWorkspace(target); err != nil {
		return err
	}
	_ = h.auditor.Emit(ctx, EventPluginTrustApproved, hostAuditPayload{
		ProjectPath: target,
		At:          time.Now().UTC().Format(time.RFC3339Nano),
	})
	return nil
}

// Close stops every plugin and releases its runtime. Later calls fail with
// ErrHostClosed.
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	entries := make([]*pluginEntry, 0, len(h.order))
	for _, id := range h.order {
		entry, ok := h.plugins[id]
		if !ok {
			continue
		}
		entries = append(entries, entry)
	}
	h.plugins = make(map[string]*pluginEntry)
	h.order = nil
	h.mu.Unlock()

	var firstErr error
	for _, entry := range entries {
		id := entry.candidate.ID
		h.registry.Unregister(id)
		h.firewall.Revoke(id)
		h.ui.Reset(id)
		if entry.runtime == nil {
			continue
		}
		if err := entry.runtime.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
