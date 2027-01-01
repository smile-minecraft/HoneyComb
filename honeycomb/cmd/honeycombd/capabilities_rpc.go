package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capimport"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// capabilityWriteMu serialises the writes of the capability surface. The
// capability document and the record beside it change together, so one write at
// a time keeps a reader from seeing half of a change.
var capabilityWriteMu sync.Mutex

// capabilityGovernanceFileName holds what capabilities.json has no field for:
// the label and the switch of every skill folder, and the display name and the
// delivery mode of a server. The capability store stays the one authority for
// what a server and a skill are; this file only decorates them.
const capabilityGovernanceFileName = "capability-governance.json"

// capabilityGovernanceVersion is the shape of capability-governance.json this
// build writes.
const capabilityGovernanceVersion = 1

// Bounds of the capability surface. A read never waits long for an upstream, and
// a probe of one server is bounded so a call always answers.
const (
	// capabilityToolCountTimeout bounds the tool count a read asks of a server
	// that is already running.
	capabilityToolCountTimeout = 1500 * time.Millisecond
	// capabilityMCPTestTimeout bounds one mcp.test probe.
	capabilityMCPTestTimeout = 30 * time.Second
	// capabilityMCPTestToolLimit caps how many tool names mcp.test reports.
	capabilityMCPTestToolLimit = 200
)

// capabilityServerMeta is the part of a managed server the capability document
// does not carry.
type capabilityServerMeta struct {
	DisplayName string `json:"displayName,omitempty"`
	Delivery    string `json:"delivery,omitempty"`
}

// capabilityGovernance is the document of capability-governance.json.
type capabilityGovernance struct {
	Version int `json:"version"`
	// SkillSources is the ordered list of external folders the catalog scans,
	// with the label and the switch of each one.
	SkillSources []client.SkillSourceConfig `json:"skillSources,omitempty"`
	// Servers is the display name and the delivery mode of a managed server, by
	// server id.
	Servers map[string]capabilityServerMeta `json:"servers,omitempty"`
}

// capabilityChangeEvent is the payload of mcp.changed and skill.changed: what
// changed, so a client that already holds a snapshot knows what to refetch.
type capabilityChangeEvent struct {
	Subject string `json:"subject,omitempty"`
	Action  string `json:"action,omitempty"`
}

// capabilitySyncEvent is the payload of capability.sync.updated: the projection
// of the canonical skills onto the isolated accounts as it stands.
type capabilitySyncEvent struct {
	Accounts []client.SkillSyncAccountStatus `json:"accounts"`
}

// registerCapabilityMethods installs the capability governance surface. The five
// reads are served on both listeners, because a paired device reads what this
// computer governs; the ten writes stay on the trusted unix socket alone, since
// they carry credentials, executable commands and the overrides that decide what
// an isolated agent may run.
func (d *Daemon) registerCapabilityMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodCapabilitySnapshot:    d.handleCapabilitySnapshot,
		client.MethodMCPList:               d.handleMCPList,
		client.MethodSkillList:             d.handleSkillList,
		client.MethodSkillGet:              d.handleSkillGet,
		client.MethodCapabilityBindingsGet: d.handleCapabilityBindingsGet,
	}
	writes := map[string]gateway.RPCHandlerFunc{
		client.MethodMCPUpsert:               d.handleMCPUpsert,
		client.MethodMCPRemove:               d.handleMCPRemove,
		client.MethodMCPTest:                 d.handleMCPTest,
		client.MethodSkillUpsert:             d.handleSkillUpsert,
		client.MethodSkillRemove:             d.handleSkillRemove,
		client.MethodSkillSourcesSet:         d.handleSkillSourcesSet,
		client.MethodSkillSync:               d.handleSkillSync,
		client.MethodCapabilityBindingsSet:   d.handleCapabilityBindingsSet,
		client.MethodCapabilityImportPreview: d.handleCapabilityImportPreview,
		client.MethodCapabilityImportApply:   d.handleCapabilityImportApply,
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

// handleCapabilitySnapshot answers capability.snapshot.
func (d *Daemon) handleCapabilitySnapshot(ctx context.Context, _ json.RawMessage) (any, error) {
	snapshot, err := d.capabilitySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

// capabilitySnapshot reads everything the daemon governs over MCP and skills in
// one pass, with every credential masked.
func (d *Daemon) capabilitySnapshot(ctx context.Context) (client.CapabilitySnapshot, error) {
	servers, err := d.mcpServerViews(ctx)
	if err != nil {
		return client.CapabilitySnapshot{}, internalError(err)
	}
	skills, err := d.skillSummaries()
	if err != nil {
		return client.CapabilitySnapshot{}, internalError(err)
	}
	sources, err := d.skillSourceConfigs()
	if err != nil {
		return client.CapabilitySnapshot{}, internalError(err)
	}
	bindings, err := d.capabilityBindings()
	if err != nil {
		return client.CapabilitySnapshot{}, internalError(err)
	}
	accountSync, err := d.skillSyncStatuses()
	if err != nil {
		return client.CapabilitySnapshot{}, internalError(err)
	}
	return client.CapabilitySnapshot{
		Servers:       servers,
		Skills:        skills,
		SkillSources:  sources,
		PlacementMode: placementModeName(),
		// The canonical store is the master copy of every skill and no agent
		// writes it: a link into it is read-only for the agent that follows it.
		ProtectCanonicalReadOnly: true,
		Bindings:                 bindings,
		AccountSync:              accountSync,
	}, nil
}

// handleMCPList answers mcp.list.
func (d *Daemon) handleMCPList(ctx context.Context, _ json.RawMessage) (any, error) {
	views, err := d.mcpServerViews(ctx)
	if err != nil {
		return nil, internalError(err)
	}
	return views, nil
}

// mcpServerViews reports every managed server as the masked view the daemon
// shows. No credential the secret store holds is ever part of one.
func (d *Daemon) mcpServerViews(ctx context.Context) ([]client.ManagedMCPServerView, error) {
	servers := d.capabilities.Servers()
	governance, err := d.loadCapabilityGovernance()
	if err != nil {
		return nil, err
	}
	health := d.poolHealth()
	views := make([]client.ManagedMCPServerView, 0, len(servers))
	for _, server := range servers {
		view := maskedServerView(server, governance.Servers[server.ID])
		if status, ok := health[server.ID]; ok {
			view.Health = mcpHealthName(status)
			view.Error = status.Error
			view.ToolCount = d.poolToolCount(ctx, server.ID, status)
		}
		views = append(views, view)
	}
	return views, nil
}

// maskedServerView turns one managed server into the view the daemon shows. The
// keys the secret store holds are named and their values stay in the daemon: an
// environment value whose key is a credential, and every header, is left out.
// A credential argument and a credential URL keep their place in the view as the
// mask, because a client edits a server by sending the view back. The rule is
// the one the store applies when it splits a server, so a view can never show a
// value the file does not hold either.
func maskedServerView(server ManagedMCPServer, meta capabilityServerMeta) client.ManagedMCPServerView {
	public := make(map[string]string, len(server.Env))
	declared := keySet(server.SecretEnvKeys)
	var secretEnvKeys []string
	for key, value := range server.Env {
		if sensitiveEnvName(key) || declared[key] {
			secretEnvKeys = append(secretEnvKeys, key)
			continue
		}
		public[key] = value
	}
	slices.Sort(secretEnvKeys)
	secretHeaderKeys := make([]string, 0, len(server.Headers))
	for key := range server.Headers {
		secretHeaderKeys = append(secretHeaderKeys, key)
	}
	slices.Sort(secretHeaderKeys)
	if len(public) == 0 {
		public = nil
	}
	if len(secretEnvKeys) == 0 {
		secretEnvKeys = nil
	}
	if len(secretHeaderKeys) == 0 {
		secretHeaderKeys = nil
	}
	args := slices.Clone(server.Args)
	for _, index := range server.SecretArgIndexes {
		if index < 0 || index >= len(args) {
			continue
		}
		args[index] = capimport.MaskedValue
	}
	url := server.URL
	if server.SecretURL {
		url = capimport.MaskURL(server.URL).Preview
	}
	return client.ManagedMCPServerView{
		ID:               server.ID,
		DisplayName:      meta.DisplayName,
		Enabled:          server.Enabled,
		Command:          server.Command,
		Args:             args,
		URL:              url,
		Env:              public,
		SecretEnvKeys:    secretEnvKeys,
		SecretHeaderKeys: secretHeaderKeys,
		ReadOnly:         server.ReadOnly,
		Exposure:         server.Exposure,
		Scopes:           slices.Clone(server.Scopes),
		Delivery:         meta.Delivery,
		Health:           client.MCPHealthUnknown,
	}
}

// keySet turns a key list into a lookup set.
func keySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	return set
}

// poolHealth reports the health counters of every pooled server. It reads the
// counters the pool holds and launches nothing.
func (d *Daemon) poolHealth() map[string]capbroker.HealthStatus {
	pool := d.capabilityPool()
	if pool == nil {
		return nil
	}
	statuses := pool.Snapshot()
	out := make(map[string]capbroker.HealthStatus, len(statuses))
	for _, status := range statuses {
		out[status.Name] = status
	}
	return out
}

// capabilityPool reports the shared connection pool of the capability firewall.
func (d *Daemon) capabilityPool() *capbroker.Pool {
	if d.firewall == nil {
		return nil
	}
	return d.firewall.Pool()
}

// mcpHealthName words the health of one pooled server for a client.
func mcpHealthName(status capbroker.HealthStatus) string {
	switch {
	case status.Healthy && status.Launches == 0:
		// The server never ran, so nothing is known about it yet.
		return client.MCPHealthUnknown
	case status.Healthy:
		return client.MCPHealthHealthy
	default:
		return client.MCPHealthUnreachable
	}
}

// poolToolCount reports how many tools the pool holds for one server. It asks a
// server that is already running alone, so a read never launches a process.
func (d *Daemon) poolToolCount(ctx context.Context, id string, status capbroker.HealthStatus) int {
	pool := d.capabilityPool()
	if pool == nil || status.Launches == 0 {
		return 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, capabilityToolCountTimeout)
	defer cancel()
	tools, err := pool.ListTools(probeCtx, id)
	if err != nil {
		return 0
	}
	return len(tools)
}

// handleMCPUpsert answers mcp.upsert.
func (d *Daemon) handleMCPUpsert(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.MCPServerUpsert
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	view, err := d.upsertMCPServer(ctx, p)
	if err != nil {
		return nil, err
	}
	return view, nil
}

// upsertMCPServer stores one managed server. The values of the keys the caller
// sends as secrets go to the encrypted store, and the document keeps their names
// alone, so a reader of capabilities.json learns which keys a server needs and
// never what they hold.
func (d *Daemon) upsertMCPServer(ctx context.Context, p client.MCPServerUpsert) (client.ManagedMCPServerView, error) {
	id := strings.TrimSpace(p.ID)
	if !validManagedServerID(id) {
		return client.ManagedMCPServerView{}, invalidParams("mcp server id %q: use letters, digits, dashes, dots and underscores", p.ID)
	}
	if strings.TrimSpace(p.Command) == "" && strings.TrimSpace(p.URL) == "" {
		return client.ManagedMCPServerView{}, invalidParams("mcp server %q needs a command or a url", id)
	}
	exposure := strings.TrimSpace(p.Exposure)
	if err := protocol.ValidateMCPExposure(exposure); err != nil {
		return client.ManagedMCPServerView{}, invalidParams("mcp server %q: exposure %v", id, err)
	}

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	servers := d.capabilities.Servers()
	next := make([]ManagedMCPServer, 0, len(servers)+1)
	existing := ManagedMCPServer{}
	found := false
	for _, server := range servers {
		if server.ID == id {
			existing, found = server, true
			continue
		}
		next = append(next, server)
	}
	merged := mergeMCPServer(existing, found, p, id, exposure)
	next = append(next, merged)
	if err := validateManagedServers(next); err != nil {
		return client.ManagedMCPServerView{}, invalidParams("%v", err)
	}
	if err := d.capabilities.SetServers(next); err != nil {
		return client.ManagedMCPServerView{}, internalError(err)
	}
	if err := d.reconcileCapabilities(); err != nil {
		return client.ManagedMCPServerView{}, internalError(err)
	}
	meta := capabilityServerMeta{
		DisplayName: strings.TrimSpace(p.DisplayName),
		Delivery:    strings.TrimSpace(p.Delivery),
	}
	if err := d.updateCapabilityGovernance(func(governance *capabilityGovernance) {
		if meta == (capabilityServerMeta{}) {
			delete(governance.Servers, id)
			return
		}
		if governance.Servers == nil {
			governance.Servers = map[string]capabilityServerMeta{}
		}
		governance.Servers[id] = meta
	}); err != nil {
		return client.ManagedMCPServerView{}, internalError(err)
	}
	view := maskedServerView(merged, meta)
	if status, ok := d.poolHealth()[id]; ok {
		view.Health = mcpHealthName(status)
		view.Error = status.Error
		view.ToolCount = d.poolToolCount(ctx, id, status)
	}
	d.publish(client.EventMCPChanged, capabilityChangeEvent{Subject: id, Action: "upsert"})
	return view, nil
}

// mergeMCPServer applies one upsert to the server that holds the id. The value
// of a secret key already stored stays until the caller clears it or sends a new
// one, because a client never reads a credential back and so can never send one
// again.
func mergeMCPServer(existing ManagedMCPServer, found bool, p client.MCPServerUpsert, id, exposure string) ManagedMCPServer {
	server := ManagedMCPServer{ID: id}
	if found {
		server = existing.clone()
	}
	server.ID = id
	server.Enabled = p.Enabled
	server.Command = strings.TrimSpace(p.Command)
	server.Args, server.SecretArgIndexes = mergeMCPServerArgs(existing, found, p)
	server.URL, server.SecretURL = mergeMCPServerURL(existing, found, p)
	server.Scopes = slices.Clone(p.Scopes)
	server.ReadOnly = p.ReadOnly
	server.Exposure = exposure
	server.Env, server.SecretEnvKeys = mergeMCPServerEnv(existing, found, p)
	server.Headers = mergeMCPServerHeaders(existing, found, p)
	return server
}

// mergeMCPServerArgs builds the argument list of a server from what the caller
// sent and what the store already holds. A client never reads a credential
// argument back, so it can only send the mask of a position it saw masked:
// sending the mask back must not replace the credential with the mask itself.
// The result also names the positions that hold a credential, recomputed from
// the arguments the store is about to hold.
func mergeMCPServerArgs(existing ManagedMCPServer, found bool, p client.MCPServerUpsert) ([]string, []int) {
	args := slices.Clone(p.Args)
	if found {
		stored := make(map[int]bool, len(existing.SecretArgIndexes))
		for _, index := range existing.SecretArgIndexes {
			stored[index] = true
		}
		for index := range args {
			if !stored[index] || strings.TrimSpace(args[index]) != capimport.MaskedValue {
				continue
			}
			if index < len(existing.Args) {
				args[index] = existing.Args[index]
			}
		}
	}
	masked := capimport.MaskArgs(args)
	return args, masked.SecretIndexes
}

// mergeMCPServerURL keeps the stored endpoint when the caller sends the masked
// preview of it back: the client never saw the credential in the URL, so the
// preview is the only value it can echo. The second result marks a URL that
// carries a credential, which is what the store keeps out of the file.
func mergeMCPServerURL(existing ManagedMCPServer, found bool, p client.MCPServerUpsert) (string, bool) {
	raw := strings.TrimSpace(p.URL)
	if found && existing.SecretURL && raw != "" && raw == capimport.MaskURL(existing.URL).Preview {
		raw = existing.URL
	}
	return raw, capimport.MaskURL(raw).Masked
}

// mergeMCPServerEnv builds the environment of a server from what the caller sent
// and what the store already holds: a cleared key is dropped, a key the caller
// sends wins, and every other stored credential is kept. The second result names
// the keys the caller sent as secrets, so a key the store was told to keep in
// the secret store stays there even when its name reads like a plain variable.
func mergeMCPServerEnv(existing ManagedMCPServer, found bool, p client.MCPServerUpsert) (map[string]string, []string) {
	env := map[string]string{}
	cleared := keySet(p.ClearSecretEnvKeys)
	declared := keySet(existing.SecretEnvKeys)
	secret := map[string]bool{}
	if found {
		for key, value := range existing.Env {
			if cleared[key] {
				continue
			}
			if !sensitiveEnvName(key) && !declared[key] {
				continue
			}
			env[key] = value
			secret[key] = true
		}
	}
	// A key the caller sends as a plain variable is a plain variable from now
	// on, and a key it sends as a secret is a secret, whatever it is named.
	for key, value := range p.Env {
		env[key] = value
		delete(secret, key)
	}
	for key, value := range p.SecretEnv {
		env[key] = value
		secret[key] = true
	}
	if len(env) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(secret))
	for key := range secret {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if len(keys) == 0 {
		keys = nil
	}
	return env, keys
}

// mergeMCPServerHeaders builds the headers of a server the same way. Every header
// of an MCP server is a credential until proven otherwise, so the document never
// holds one.
func mergeMCPServerHeaders(existing ManagedMCPServer, found bool, p client.MCPServerUpsert) map[string]string {
	headers := map[string]string{}
	cleared := keySet(p.ClearSecretHeaderKeys)
	if found {
		for key, value := range existing.Headers {
			if cleared[key] {
				continue
			}
			headers[key] = value
		}
	}
	for key, value := range p.Headers {
		headers[key] = value
	}
	for key, value := range p.SecretHeaders {
		headers[key] = value
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// validateManagedServers checks every server the document would hold, so a
// broken one never reaches the file and leaves the pool half configured.
func validateManagedServers(servers []ManagedMCPServer) error {
	for _, server := range servers {
		if !validManagedServerID(server.ID) {
			return fmt.Errorf("mcp server %q: use letters, digits, dashes, dots and underscores", server.ID)
		}
		// The scopes of a server are checked here, before the document is
		// written, because the pool refuses them later: a scope the broker does
		// not know would leave the file holding a server the firewall can never
		// load, and the server would stay listed while it works nowhere.
		for _, scope := range server.Scopes {
			if err := capbroker.ValidateScope(scope); err != nil {
				return fmt.Errorf("mcp server %q: scope %q: %w", server.ID, scope, err)
			}
		}
		if !server.Enabled {
			continue
		}
		if err := server.spec().Validate(); err != nil {
			return fmt.Errorf("mcp server %q: %w", server.ID, err)
		}
	}
	return nil
}

// handleMCPRemove answers mcp.remove.
func (d *Daemon) handleMCPRemove(_ context.Context, params json.RawMessage) (any, error) {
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

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	servers := d.capabilities.Servers()
	next := make([]ManagedMCPServer, 0, len(servers))
	found := false
	for _, server := range servers {
		if server.ID == id {
			found = true
			continue
		}
		next = append(next, server)
	}
	if !found {
		return nil, notFound("mcp server %q is not managed here", id)
	}
	// The store drops the entry of a server it no longer names, so the keys of
	// this one leave the secret store with it.
	if err := d.capabilities.SetServers(next); err != nil {
		return nil, internalError(err)
	}
	if err := d.reconcileCapabilities(); err != nil {
		return nil, internalError(err)
	}
	if err := d.updateCapabilityGovernance(func(governance *capabilityGovernance) {
		delete(governance.Servers, id)
	}); err != nil {
		return nil, internalError(err)
	}
	d.publish(client.EventMCPChanged, capabilityChangeEvent{Subject: id, Action: "remove"})
	return map[string]any{"ok": true, "id": id}, nil
}

// handleMCPTest answers mcp.test.
func (d *Daemon) handleMCPTest(ctx context.Context, params json.RawMessage) (any, error) {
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
	if _, ok := d.managedServer(id); !ok {
		return nil, notFound("mcp server %q is not managed here", id)
	}
	pool := d.capabilityPool()
	if pool == nil {
		return nil, internalError(errors.New("honeycombd: the capability firewall carries no pool"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, capabilityMCPTestTimeout)
	defer cancel()
	started := time.Now()
	tools, err := pool.ListTools(probeCtx, id)
	result := client.MCPTestResult{ID: id, LatencyMs: time.Since(started).Milliseconds()}
	if err != nil {
		// A server that does not answer is a result, not a failed call: the
		// caller asked what happened to it.
		result.Error = err.Error()
		return result, nil
	}
	result.Healthy = true
	result.ToolCount = len(tools)
	for _, tool := range tools {
		if len(result.Tools) >= capabilityMCPTestToolLimit {
			break
		}
		result.Tools = append(result.Tools, tool.Name)
	}
	return result, nil
}

// managedServer reports one server of the capability store.
func (d *Daemon) managedServer(id string) (ManagedMCPServer, bool) {
	for _, server := range d.capabilities.Servers() {
		if server.ID == id {
			return server, true
		}
	}
	return ManagedMCPServer{}, false
}

// handleCapabilityBindingsGet answers capability.bindings.get.
func (d *Daemon) handleCapabilityBindingsGet(_ context.Context, _ json.RawMessage) (any, error) {
	bindings, err := d.capabilityBindings()
	if err != nil {
		return nil, internalError(err)
	}
	return bindings, nil
}

// capabilityBindings reports the four layers of scope overrides exactly as the
// document holds them. The global layer is the switch of every server together
// with the global skill lists, because that is how the document spells it.
func (d *Daemon) capabilityBindings() (client.CapabilityBindings, error) {
	config, err := d.capabilities.Config()
	if err != nil {
		return client.CapabilityBindings{}, err
	}
	return client.CapabilityBindings{
		Global:   globalScopeOverride(config),
		Projects: scopeOverrideMap(config.Projects),
		Agents:   scopeOverrideMap(config.Agents),
		Accounts: scopeOverrideMap(config.Accounts),
	}, nil
}

// globalScopeOverride spells the global layer of the document as one scope
// override.
func globalScopeOverride(config CapabilitiesConfig) client.ScopeOverride {
	var global client.ScopeOverride
	for _, server := range config.Servers {
		if server.Enabled {
			global.EnableMCP = append(global.EnableMCP, server.ID)
		} else {
			global.DisableMCP = append(global.DisableMCP, server.ID)
		}
		if server.ReadOnly {
			global.ReadOnlyMCP = append(global.ReadOnlyMCP, server.ID)
		}
	}
	global.EnableSkills = slices.Clone(config.Skills.Enabled)
	global.DisableSkills = slices.Clone(config.Skills.Disabled)
	return global
}

// scopeOverrideMap converts one layer of the document for the wire.
func scopeOverrideMap(layer map[string]ScopeOverride) map[string]client.ScopeOverride {
	if len(layer) == 0 {
		return nil
	}
	out := make(map[string]client.ScopeOverride, len(layer))
	for key, override := range layer {
		out[key] = client.ScopeOverride{
			EnableMCP:            slices.Clone(override.EnableMCP),
			DisableMCP:           slices.Clone(override.DisableMCP),
			ReadOnlyMCP:          slices.Clone(override.ReadOnlyMCP),
			EnableSkills:         slices.Clone(override.EnableSkills),
			DisableSkills:        slices.Clone(override.DisableSkills),
			ToolExposureOverride: override.ToolExposureOverride,
		}
	}
	return out
}

// scopeOverrideFromWire converts one layer of a bindings write back into the
// document shape.
func scopeOverrideFromWire(in client.ScopeOverride) (ScopeOverride, error) {
	exposure := strings.TrimSpace(in.ToolExposureOverride)
	if err := protocol.ValidateMCPExposure(exposure); err != nil {
		return ScopeOverride{}, fmt.Errorf("toolExposureOverride %w", err)
	}
	return ScopeOverride{
		EnableMCP:            trimmedList(in.EnableMCP),
		DisableMCP:           trimmedList(in.DisableMCP),
		ReadOnlyMCP:          trimmedList(in.ReadOnlyMCP),
		EnableSkills:         trimmedList(in.EnableSkills),
		DisableSkills:        trimmedList(in.DisableSkills),
		ToolExposureOverride: exposure,
	}, nil
}

// trimmedList drops the blank entries of a name list and trims the rest.
func trimmedList(in []string) []string {
	var out []string
	for _, entry := range in {
		if entry = strings.TrimSpace(entry); entry != "" {
			out = append(out, entry)
		}
	}
	return out
}

// handleCapabilityBindingsSet answers capability.bindings.set.
func (d *Daemon) handleCapabilityBindingsSet(_ context.Context, params json.RawMessage) (any, error) {
	var p client.CapabilityBindings
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	global, err := scopeOverrideFromWire(p.Global)
	if err != nil {
		return nil, invalidParams("global %v", err)
	}
	layers := map[string]map[string]client.ScopeOverride{
		"projects": p.Projects,
		"agents":   p.Agents,
		"accounts": p.Accounts,
	}
	converted := make(map[string]map[string]ScopeOverride, len(layers))
	for name, layer := range layers {
		if len(layer) == 0 {
			continue
		}
		out := make(map[string]ScopeOverride, len(layer))
		for key, override := range layer {
			key = strings.TrimSpace(key)
			if key == "" {
				return nil, invalidParams("%s: a layer needs a key", name)
			}
			value, err := scopeOverrideFromWire(override)
			if err != nil {
				return nil, invalidParams("%s[%q]: %v", name, key, err)
			}
			out[key] = value
		}
		converted[name] = out
	}

	capabilityWriteMu.Lock()
	defer capabilityWriteMu.Unlock()

	if err := d.updateCapabilities(func(next *CapabilitiesConfig) error {
		// The global layer decides the switch and the read-only flag of every
		// server, and a name this computer does not manage is ignored: a binding
		// narrows what exists and never invents a server.
		enabled := keySet(global.EnableMCP)
		disabled := keySet(global.DisableMCP)
		readOnly := keySet(global.ReadOnlyMCP)
		for i := range next.Servers {
			id := next.Servers[i].ID
			if enabled[id] {
				next.Servers[i].Enabled = true
			}
			if disabled[id] {
				next.Servers[i].Enabled = false
			}
			next.Servers[i].ReadOnly = readOnly[id]
		}
		next.Skills.Enabled = slices.Clone(global.EnableSkills)
		next.Skills.Disabled = slices.Clone(global.DisableSkills)
		next.Projects = converted["projects"]
		next.Agents = converted["agents"]
		next.Accounts = converted["accounts"]
		return nil
	}); err != nil {
		return nil, internalError(err)
	}
	if err := d.reconcileCapabilities(); err != nil {
		return nil, internalError(err)
	}
	d.publish(client.EventMCPChanged, capabilityChangeEvent{Action: "bindings"})
	d.publish(client.EventSkillChanged, capabilityChangeEvent{Action: "bindings"})
	bindings, err := d.capabilityBindings()
	if err != nil {
		return nil, internalError(err)
	}
	return bindings, nil
}

// updateCapabilities applies one change to capabilities.json under the store
// lock and persists it. The change works on a copy, so a caller never edits the
// live document in place and a failed write leaves the document as it was.
func (d *Daemon) updateCapabilities(mutate func(next *CapabilitiesConfig) error) error {
	if d.capabilities == nil {
		return errors.New("honeycombd: the capability store is not open")
	}
	store := d.capabilities
	store.mu.Lock()
	defer store.mu.Unlock()
	next := cloneCapabilitiesConfig(store.state)
	if err := mutate(&next); err != nil {
		return err
	}
	if next.Version == 0 {
		next.Version = capabilitiesVersion
	}
	previous := store.state
	store.state = next
	if err := store.persistLocked(); err != nil {
		store.state = previous
		return err
	}
	return nil
}

// cloneCapabilitiesConfig copies the document, so a change to the copy shares no
// map and no slice with the document it came from.
func cloneCapabilitiesConfig(in CapabilitiesConfig) CapabilitiesConfig {
	out := in
	out.Servers = make([]ManagedMCPServer, 0, len(in.Servers))
	for _, server := range in.Servers {
		out.Servers = append(out.Servers, server.clone())
	}
	out.Skills.Paths = slices.Clone(in.Skills.Paths)
	out.Skills.Enabled = slices.Clone(in.Skills.Enabled)
	out.Skills.Disabled = slices.Clone(in.Skills.Disabled)
	out.Projects = cloneScopeOverrideMap(in.Projects)
	out.Agents = cloneScopeOverrideMap(in.Agents)
	out.Accounts = cloneScopeOverrideMap(in.Accounts)
	return out
}

// cloneScopeOverrideMap copies one layer of scope overrides.
func cloneScopeOverrideMap(in map[string]ScopeOverride) map[string]ScopeOverride {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]ScopeOverride, len(in))
	for key, override := range in {
		out[key] = ScopeOverride{
			EnableMCP:            slices.Clone(override.EnableMCP),
			DisableMCP:           slices.Clone(override.DisableMCP),
			ReadOnlyMCP:          slices.Clone(override.ReadOnlyMCP),
			EnableSkills:         slices.Clone(override.EnableSkills),
			DisableSkills:        slices.Clone(override.DisableSkills),
			ToolExposureOverride: override.ToolExposureOverride,
		}
	}
	return out
}

// capabilityGovernancePath is the record beside the capability document.
func (d *Daemon) capabilityGovernancePath() string {
	return filepath.Join(d.cfg.DataDir, capabilityGovernanceFileName)
}

// loadCapabilityGovernance reads capability-governance.json. A missing file is an
// empty record, while a damaged one is reported instead of silently replaced.
func (d *Daemon) loadCapabilityGovernance() (capabilityGovernance, error) {
	governance := capabilityGovernance{Version: capabilityGovernanceVersion}
	raw, err := os.ReadFile(d.capabilityGovernancePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return governance, nil
		}
		return capabilityGovernance{}, fmt.Errorf("honeycombd: read %s: %w", capabilityGovernanceFileName, err)
	}
	if len(raw) == 0 {
		return governance, nil
	}
	if err := json.Unmarshal(raw, &governance); err != nil {
		return capabilityGovernance{}, fmt.Errorf("honeycombd: decode %s: %w", capabilityGovernanceFileName, err)
	}
	if governance.Version == 0 {
		governance.Version = capabilityGovernanceVersion
	}
	return governance, nil
}

// updateCapabilityGovernance changes the record beside the capability document.
// Callers hold capabilityWriteMu.
func (d *Daemon) updateCapabilityGovernance(mutate func(governance *capabilityGovernance)) error {
	governance, err := d.loadCapabilityGovernance()
	if err != nil {
		return err
	}
	mutate(&governance)
	governance.Version = capabilityGovernanceVersion
	return writeCapabilityJSON(d.capabilityGovernancePath(), governance)
}

// writeCapabilityJSON replaces one document of the data directory atomically.
func writeCapabilityJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode %s: %w", filepath.Base(path), err)
	}
	return writeCapabilityFile(path, append(raw, '\n'), 0o600)
}

// writeCapabilityFile replaces one file of the data directory atomically: the
// bytes are written and synced to a temporary file and renamed over the target,
// so a reader sees either the old file or the new one.
func writeCapabilityFile(path string, raw []byte, mode os.FileMode) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("honeycombd: create the capability directory: %w", err)
		}
	}
	temp := path + ".tmp"
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("honeycombd: write %s: %w", filepath.Base(path), err)
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("honeycombd: write %s: %w", filepath.Base(path), err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("honeycombd: write %s: %w", filepath.Base(path), err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("honeycombd: write %s: %w", filepath.Base(path), err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("honeycombd: write %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("honeycombd: replace %s: %w", filepath.Base(path), err)
	}
	return nil
}
