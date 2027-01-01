package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// eventACPChanged is published whenever a custom ACP agent joins or leaves the
// daemon and whenever a connector is installed, so a shell refetches the agent
// list.
const eventACPChanged = "acp.changed"

// ACP change actions reported on the event stream.
const (
	acpActionRegistered = "registered"
	acpActionRemoved    = "removed"
)

// acpState is the ACP view of one daemon: the provider capability matrix, the
// agent catalog and the ids the built-in provider declarations cover.
type acpState struct {
	mu       sync.Mutex
	matrix   *acp.Matrix
	registry *acp.Registry
	standard map[string]struct{}
}

// acpChangeEvent is the payload of acp.changed.
type acpChangeEvent struct {
	Action string               `json:"action"`
	ID     string               `json:"id"`
	Agent  *client.ACPAgentInfo `json:"agent,omitempty"`
}

// newACPState builds the provider matrix and the agent catalog of a daemon and
// replays the custom agents a previous run persisted. An invalid persisted spec
// is reported instead of silently dropped, which matches how a corrupt settings
// file is treated.
func newACPState(custom []acp.CustomAgentSpec) (*acpState, error) {
	matrix := acp.DefaultMatrix()
	standard := make(map[string]struct{}, matrix.Len())
	for _, id := range matrix.IDs() {
		standard[id] = struct{}{}
	}
	registry := acp.DefaultRegistry()
	// Every agent the catalog offers is an agent the daemon can start. An entry
	// the capability matrix does not declare is declared from the command the
	// catalog states and with no capability promised beyond it, so a person who
	// installed an agent from the list can name it in a session and in a bot
	// instead of reading that the daemon does not know it.
	for _, entry := range registry.Entries() {
		if _, err := matrix.Lookup(entry.ID); err == nil {
			continue
		}
		if err := matrix.Register(catalogCapabilities(entry)); err != nil {
			return nil, fmt.Errorf("honeycombd: declare the catalog agent %q: %w", entry.ID, err)
		}
	}
	for _, spec := range custom {
		if err := spec.Validate(); err != nil {
			return nil, fmt.Errorf("honeycombd: restore the custom ACP agent %q: %w", spec.ID, err)
		}
		if err := matrix.RegisterCustom(spec); err != nil {
			return nil, fmt.Errorf("honeycombd: restore the custom ACP agent %q: %w", spec.ID, err)
		}
		if err := registry.RegisterCustom(spec); err != nil {
			return nil, fmt.Errorf("honeycombd: restore the custom ACP agent %q: %w", spec.ID, err)
		}
	}
	return &acpState{matrix: matrix, registry: registry, standard: standard}, nil
}

// catalogCapabilities declares a catalog agent the capability matrix does not
// know. The declaration carries only what the catalog states — the id, the name
// and the command — and promises nothing else: an agent reports what it supports
// over the protocol, and a declaration that guessed would be a promise the daemon
// could not keep.
func catalogCapabilities(entry acp.RegistryEntry) acp.ProviderCapabilities {
	name := strings.TrimSpace(entry.DisplayName)
	if name == "" {
		name = entry.ID
	}
	return acp.ProviderCapabilities{
		ID:          entry.ID,
		DisplayName: name,
		Command:     entry.Command,
		Args:        append([]string(nil), entry.Args...),
	}
}

// acpClientOptions reports the options every ACP client this daemon starts
// carries. The isolated MCP configuration of a provider that cannot take
// mcpServers over the protocol is written below the data directory, so a running
// daemon leaves no provider state on the system disk.
func (d *Daemon) acpClientOptions() []acp.Option {
	return []acp.Option{
		acp.WithTempRoot(d.ACPIsolationTempDir()),
		acp.WithProcessEnv(d.agentProcessEnv),
	}
}

// registerACPMethods installs the ACP reads on both listeners and the custom
// agent writes on the trusted local one: registering an executable is a
// privileged action a paired device never reaches.
func (d *Daemon) registerACPMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodACPList:           d.handleACPList,
		client.MethodACPRegistrySearch: d.handleACPRegistrySearch,
	}
	writes := map[string]gateway.RPCHandlerFunc{
		client.MethodACPRegister: d.handleACPRegister,
		client.MethodACPRemove:   d.handleACPRemove,
		client.MethodACPInstall:  d.handleACPInstall,
	}
	for name, handler := range reads {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range writes {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleACPList answers acp.list: every ACP agent the daemon knows, with the
// agents found on this host marked installed. The catalog covers every
// built-in provider plus the custom agents the user registered.
func (d *Daemon) handleACPList(_ context.Context, _ json.RawMessage) (any, error) {
	state, err := d.acpState()
	if err != nil {
		return nil, err
	}
	state.registry.DetectInstalled(d.lookPath)
	entries := state.registry.Entries()
	out := make([]client.ACPAgentInfo, 0, len(entries))
	for _, entry := range entries {
		out = append(out, d.acpAgentInfo(state, entry))
	}
	return out, nil
}

// handleACPRegistrySearch answers acp.registry.search. An installed-only search
// probes the host first, because the catalog only knows what was probed.
func (d *Daemon) handleACPRegistrySearch(_ context.Context, params json.RawMessage) (any, error) {
	var p client.ACPRegistrySearchParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	state, err := d.acpState()
	if err != nil {
		return nil, err
	}
	if p.InstalledOnly {
		state.registry.DetectInstalled(d.lookPath)
	}
	entries := state.registry.Search(p.Query, acp.SearchOptions{
		Tags:          p.Tags,
		Category:      p.Category,
		InstalledOnly: p.InstalledOnly,
		Limit:         p.Limit,
	})
	out := make([]client.ACPAgentInfo, 0, len(entries))
	for _, entry := range entries {
		out = append(out, d.acpAgentInfo(state, entry))
	}
	return out, nil
}

// handleACPRegister answers acp.register: it validates a custom ACP agent,
// declares it in the provider matrix, adds it to the catalog and persists it. A
// failed write leaves the matrix and the catalog as they were.
func (d *Daemon) handleACPRegister(_ context.Context, params json.RawMessage) (any, error) {
	var spec acp.CustomAgentSpec
	if err := decodeParams(params, &spec); err != nil {
		return nil, err
	}
	if err := spec.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	state, err := d.acpState()
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(spec.ID)
	state.mu.Lock()
	previous, hadPrevious := findCustomAgentSpec(state.registry.ListCustom(), id)
	if err := state.matrix.RegisterCustom(spec); err != nil {
		state.mu.Unlock()
		return nil, invalidParams("%v", err)
	}
	if err := state.registry.RegisterCustom(spec); err != nil {
		restoreErr := restoreCustomAgent(state, id, previous, hadPrevious)
		state.mu.Unlock()
		if restoreErr != nil {
			return nil, invalidParams("%v (restoring the previous agent failed: %v)", err, restoreErr)
		}
		return nil, invalidParams("%v", err)
	}
	if err := d.settings.SetCustomAgents(state.registry.ListCustom()); err != nil {
		restoreErr := restoreCustomAgent(state, id, previous, hadPrevious)
		state.mu.Unlock()
		return nil, internalError(errors.Join(err, restoreErr))
	}
	entry, err := state.registry.Lookup(id)
	state.mu.Unlock()
	if err != nil {
		return nil, internalError(err)
	}
	_, _, entry.Installed = entry.ResolveCommand(d.lookPath)
	info := d.acpAgentInfo(state, entry)
	d.agentOptions.forget()
	d.publish(eventACPChanged, acpChangeEvent{Action: acpActionRegistered, ID: entry.ID, Agent: &info})
	return info, nil
}

// handleACPRemove answers acp.remove: it drops a custom ACP agent from the
// provider matrix and the catalog and persists the remaining ones.
func (d *Daemon) handleACPRemove(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, invalidParams("id is required")
	}
	state, err := d.acpState()
	if err != nil {
		return nil, err
	}
	state.mu.Lock()
	previous, ok := findCustomAgentSpec(state.registry.ListCustom(), id)
	if !ok {
		state.mu.Unlock()
		return nil, notFound("custom ACP agent %q is not registered", id)
	}
	if err := state.matrix.RemoveCustom(id); err != nil && !errors.Is(err, acp.ErrUnknownCustomAgent) {
		state.mu.Unlock()
		return nil, internalError(err)
	}
	if err := state.registry.RemoveCustom(id); err != nil {
		state.mu.Unlock()
		return nil, internalError(err)
	}
	if err := d.settings.SetCustomAgents(state.registry.ListCustom()); err != nil {
		restoreErr := restoreCustomAgent(state, id, previous, true)
		state.mu.Unlock()
		return nil, internalError(errors.Join(err, restoreErr))
	}
	state.mu.Unlock()
	d.agentOptions.forget()
	d.publish(eventACPChanged, acpChangeEvent{Action: acpActionRemoved, ID: id})
	return client.ACPRemoveResult{OK: true, ID: id}, nil
}

// acpState reports the ACP state of the daemon.
func (d *Daemon) acpState() (*acpState, error) {
	if d.acp == nil {
		return nil, internalError(errors.New("the ACP state is not configured"))
	}
	return d.acp, nil
}

// acpAgentInfo builds the read model of one catalog entry. The capability flags
// come from the provider matrix, so an agent the matrix cannot declare reports
// no capabilities instead of guessed ones.
func (d *Daemon) acpAgentInfo(state *acpState, entry acp.RegistryEntry) client.ACPAgentInfo {
	_, standard := state.standard[entry.ID]
	info := client.ACPAgentInfo{
		ID:          entry.ID,
		DisplayName: entry.DisplayName,
		Description: entry.Description,
		Command:     entry.Command,
		Args:        append([]string(nil), entry.Args...),
		InstallHint: entry.InstallHint,
		Homepage:    entry.Homepage,
		Icon:        entry.Icon,
		Tags:        append([]string(nil), entry.Tags...),
		Category:    entry.Category,
		Featured:    entry.Featured,
		Installed:   entry.Installed,
		Source:      entry.Source,
		Custom:      entry.Source == acp.RegistrySourceCustom,
		Standard:    standard,
	}
	if caps, err := state.matrix.Lookup(entry.ID); err == nil {
		info.SupportsSessionLoad = caps.SupportsSessionLoad
		info.SupportsDynamicMCP = caps.SupportsDynamicMCP
		info.SupportsModelSelection = caps.SupportsModelSelection
		info.SupportsThoughtLevel = caps.SupportsThoughtLevel
	}
	// The read model publishes the protocol range the entry declares and the
	// environment it may set, with every sensitive value masked: the host
	// negotiates against the first and gates the second, and both are decided
	// by the declaration instead of by a guessed default.
	if spec := entry.EffectiveProtocol(); !spec.IsZero() {
		info.Protocol = spec
	}
	if overrides := entry.EffectiveEnvOverrides(); len(overrides) > 0 {
		info.EnvOverrides = overrides.Redacted()
	}
	if entry.Connector != nil {
		d.connectorInfo(&info, entry)
	}
	return info
}

// findCustomAgentSpec returns the custom spec registered under id.
func findCustomAgentSpec(specs []acp.CustomAgentSpec, id string) (acp.CustomAgentSpec, bool) {
	for _, spec := range specs {
		if strings.TrimSpace(spec.ID) == id {
			return spec, true
		}
	}
	return acp.CustomAgentSpec{}, false
}

// restoreCustomAgent puts back the custom agent a failed write took away, so the
// in-memory state never drifts from settings.json.
func restoreCustomAgent(state *acpState, id string, previous acp.CustomAgentSpec, hadPrevious bool) error {
	if !hadPrevious {
		var errs []error
		if err := state.matrix.RemoveCustom(id); err != nil && !errors.Is(err, acp.ErrUnknownCustomAgent) {
			errs = append(errs, err)
		}
		if err := state.registry.RemoveCustom(id); err != nil && !errors.Is(err, acp.ErrUnknownCustomAgent) {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	var errs []error
	if err := state.matrix.RegisterCustom(previous); err != nil {
		errs = append(errs, err)
	}
	if err := state.registry.RegisterCustom(previous); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// commandInstalled reports whether the daemon finds command on its PATH. A test
// installs d.lookPath, so no test depends on the host toolchain.
func (d *Daemon) commandInstalled(command string) bool {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false
	}
	lookPath := d.lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	_, err := lookPath(trimmed)
	return err == nil
}
