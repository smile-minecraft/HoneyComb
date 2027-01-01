package plugins

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// generation is one loaded generation of one plugin.
//
// Every generation owns a context that is cancelled the moment the generation is
// retired, so a goroutine, a timer or a callback of the generation that was
// replaced stops instead of writing into the generation that replaced it. A
// generation id makes that visible in the audit log and in an error: an
// invocation of a retired generation is refused, never silently served.
type generation struct {
	pluginID string
	id       uint64
	runtime  Runtime
	binding  PluginBinding

	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	retired bool
}

// newGeneration starts one generation of one plugin with its own context.
func newGeneration(pluginID string, id uint64, runtime Runtime, binding PluginBinding) *generation {
	ctx, cancel := context.WithCancel(context.Background())
	return &generation{
		pluginID: pluginID,
		id:       id,
		runtime:  runtime,
		binding:  binding,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// ID reports the generation id, which counts up across every reload of the
// whole host.
func (g *generation) ID() uint64 { return g.id }

// Context reports the context of the generation. It is cancelled when the
// generation is retired.
func (g *generation) Context() context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ctx
}

// Active reports whether the generation is still the current one.
func (g *generation) Active() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.retired
}

// Retire cancels the context of the generation, so everything it started stops.
// Retiring a generation twice is not an error.
func (g *generation) Retire() {
	g.mu.Lock()
	if !g.retired {
		g.retired = true
		g.cancel()
	}
	g.mu.Unlock()
}

// Derive returns the context of one invocation of this generation: it is
// derived from ctx and cancelled as soon as the generation is retired. The
// returned release function must be called when the invocation is done.
//
// context.AfterFunc is what makes this cheap: the callback is registered once
// and never needs a goroutine of its own to watch the generation.
func (g *generation) Derive(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !g.Active() {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		return cancelled, func() {}
	}
	derived, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.Context(), cancel)
	return derived, func() {
		stop()
		cancel()
	}
}

// ReloadReport describes what one plugin reload did.
type ReloadReport struct {
	// PluginID is the plugin that was reloaded.
	PluginID string `json:"pluginId"`
	// Generation is the generation id of the runtime that is serving now.
	Generation uint64 `json:"generation"`
	// Runtime is the runtime the plugin declared.
	Runtime protocol.PluginRuntime `json:"runtime"`
	// Binding is the permission set and file hash the reloaded plugin carries.
	Binding PluginBinding `json:"binding"`
	// WasEnabled reports whether the plugin was running before the reload.
	WasEnabled bool `json:"wasEnabled"`
	// Restarted reports that the plugin was started again after it stopped.
	Restarted bool `json:"restarted"`
	// At is when the reload was applied.
	At string `json:"at"`
}

// Generation reports the generation id of one plugin, or zero when the plugin is
// not loaded.
func (h *Host) Generation(id string) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if generation, ok := h.generations[id]; ok {
		return generation.ID()
	}
	return 0
}

// Reload loads one plugin again: its manifest is read from disk, its files are
// hashed again, its runtime is replaced and, when it was running, it is started
// again.
//
// An embedded sobek plugin gets a new generation with its own context, and the
// context of the generation it replaces is cancelled, so nothing the old script
// started outlives it. An out-of-process plugin is a singleton: it is stopped
// first and started again only after it stopped, so two processes of one plugin
// never run at the same time. There is no blue-green switch for it, because the
// port and the socket a plugin claims belong to one process.
//
// A workspace plugin needs a confirmation of the exact permission set and file
// hash it carries now; a plugin of the user's own root does not.
func (h *Host) Reload(ctx context.Context, id string) (ReloadReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ReloadReport{}, ErrHostClosed
	}
	entry, ok := h.plugins[id]
	if !ok {
		return ReloadReport{}, fmt.Errorf("plugins: unknown plugin %s", id)
	}
	if entry.state == StateUntrusted {
		return ReloadReport{}, fmt.Errorf("%w: project plugin %s needs an approved workspace", ErrWorkspaceNotTrusted, id)
	}
	wasEnabled := entry.state == StateEnabled
	report := ReloadReport{
		PluginID:   id,
		WasEnabled: wasEnabled,
		At:         time.Now().UTC().Format(time.RFC3339Nano),
	}

	// Stop first, start later: an out-of-process plugin claims one socket or one
	// port, so the old runtime has to be gone before the new one is prepared.
	if wasEnabled {
		if err := h.disableLocked(ctx, id, EventPluginRuntimeRestart); err != nil {
			return report, err
		}
	}
	if previous, ok := h.generations[id]; ok {
		previous.Retire()
		delete(h.generations, id)
	}
	if entry.runtime != nil {
		runtime := entry.runtime
		entry.runtime = nil
		if err := runtime.Close(ctx); err != nil {
			entry.state = StateFailed
			entry.reason = err.Error()
			return report, err
		}
	}

	manifest, err := LoadManifest(entry.candidate.Dir)
	if err != nil {
		entry.state = StateFailed
		entry.reason = err.Error()
		return report, err
	}
	candidate := entry.candidate
	candidate.Manifest = manifest
	binding, err := NewPluginBinding(candidate)
	if err != nil {
		entry.state = StateFailed
		entry.reason = err.Error()
		return report, err
	}
	if err := h.requireApproval(candidate, binding); err != nil {
		entry.state = StateFailed
		entry.reason = err.Error()
		return report, err
	}
	runtime, err := h.prepareRuntime(candidate)
	if err != nil {
		entry.state = StateFailed
		entry.reason = err.Error()
		return report, err
	}
	h.generationSeq++
	entry.candidate = candidate
	entry.runtime = runtime
	entry.state = StateLoaded
	entry.reason = ""
	h.generations[id] = newGeneration(id, h.generationSeq, runtime, binding)
	report.Generation = h.generationSeq
	report.Runtime = manifest.Runtime
	report.Binding = binding
	if wasEnabled {
		if err := h.enableLocked(ctx, id); err != nil {
			entry.state = StateFailed
			entry.reason = err.Error()
			return report, err
		}
		report.Restarted = true
	}
	_ = h.auditor.Emit(ctx, EventPluginRuntimeRestart, hostAuditPayload{
		PluginID: id,
		Source:   string(candidate.Source),
		Runtime:  string(manifest.Runtime),
		Reason:   fmt.Sprintf("generation %d", report.Generation),
		At:       report.At,
	})
	return report, nil
}

// invocationContext derives the context of one invocation of one plugin from the
// generation the plugin is serving with, so a call that is in flight when the
// plugin is reloaded stops instead of running into the generation that replaced
// it.
func (h *Host) invocationContext(ctx context.Context, id string) (context.Context, func()) {
	h.mu.Lock()
	current := h.generations[id]
	h.mu.Unlock()
	if current == nil {
		return ctx, func() {}
	}
	return current.Derive(ctx)
}

// Binding reports the binding of one plugin as its files are on disk now: the
// manifest is read again and the files are hashed again, which is exactly what a
// reload compares against. An approval or a confirmation therefore names the
// plugin as it is, not as it was when it was last loaded.
func (h *Host) Binding(id string) (PluginBinding, error) {
	h.mu.Lock()
	entry, ok := h.plugins[id]
	h.mu.Unlock()
	if !ok {
		return PluginBinding{}, fmt.Errorf("plugins: unknown plugin %s", id)
	}
	manifest, err := LoadManifest(entry.candidate.Dir)
	if err != nil {
		return PluginBinding{}, err
	}
	candidate := entry.candidate
	candidate.Manifest = manifest
	return NewPluginBinding(candidate)
}

// assignGenerationLocked ties one plugin to a fresh generation, so a loaded
// runtime always serves as exactly one generation. Callers must hold h.mu.
func (h *Host) assignGenerationLocked(candidate Candidate, runtime Runtime) {
	binding, err := NewPluginBinding(candidate)
	if err != nil {
		// A plugin whose files cannot be hashed still gets a generation; the
		// empty binding then refuses any action that would need an approval,
		// which is the fail closed direction.
		binding = PluginBinding{PluginID: candidate.ID}
	}
	h.generationSeq++
	h.generations[candidate.ID] = newGeneration(candidate.ID, h.generationSeq, runtime, binding)
}

// ErrNoGeneration reports an invocation of a plugin that has no generation,
// which is what a plugin that was never loaded or was unloaded looks like.
var ErrNoGeneration = errors.New("plugins: plugin has no generation")
