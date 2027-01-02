package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capimport"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// capabilitiesFileName holds the unified capability settings of the daemon: the
// MCP servers it runs for its agents, the skill folders it indexes, and the
// policy that narrows both for a project, an agent or an account.
const capabilitiesFileName = "capabilities.json"

// legacyCapabilitiesFileName is the capabilities.toml of an earlier version. It
// is imported once, into the unified store, so a user who configured servers
// there keeps them.
const legacyCapabilitiesFileName = "capabilities.toml"

// capabilitiesVersion is the shape of capabilities.json this build writes.
const capabilitiesVersion = 1

// mcpSecretPrefix names the secret store entry of one managed MCP server. The
// payload holds the values of its credentials and nothing else.
const mcpSecretPrefix = "mcp/"

// ManagedMCPServer is one MCP server of the unified store.
//
// Its credentials never reach capabilities.json. The values of its sensitive
// environment variables, of every HTTP header, of the arguments a credential
// flag carries and of a URL carrying a token all live in the encrypted secret
// store under mcp/<id>; the file names them through SecretEnvKeys,
// SecretHeaderKeys, SecretArgIndexes and SecretURL only, so a reader of the file
// learns which keys a server needs and never what they hold.
type ManagedMCPServer struct {
	// ID is the name the pool, the policy layers and the secret store know the
	// server by.
	ID string `json:"id"`
	// Enabled tells whether the server runs for the sessions the policy admits.
	Enabled bool `json:"enabled"`
	// Command, Args and Env describe a stdio server.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// URL and Headers describe a streamable HTTP server.
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Scopes are the conjunction of scope keys the firewall checks before it
	// lets a session see the server. Empty marks the server as global.
	Scopes []string `json:"scopes,omitempty"`
	// ReadOnly marks a server whose tools never write state.
	ReadOnly bool `json:"readOnly"`
	// Exposure selects when the broker lists the tools of the server: "auto",
	// "eager" or "deferred". Empty means "auto".
	Exposure string `json:"exposure,omitempty"`
	// SecretEnvKeys names the variables of Env whose values live in the secret
	// store.
	SecretEnvKeys []string `json:"secretEnvKeys,omitempty"`
	// SecretHeaderKeys names the headers of Headers whose values live in the
	// secret store.
	SecretHeaderKeys []string `json:"secretHeaderKeys,omitempty"`
	// SecretArgIndexes names the positions of Args whose values live in the
	// secret store. Args holds the masked preview at those positions.
	SecretArgIndexes []int `json:"secretArgIndexes,omitempty"`
	// SecretURL marks a URL whose value carries a credential: URL holds the
	// masked preview and the secret store holds the endpoint itself.
	SecretURL bool `json:"secretURL,omitempty"`
}

// spec returns the broker spec of the server. The credentials of the server are
// in Env and Headers already, because loading them merged them back from the
// secret store.
func (m ManagedMCPServer) spec() protocol.MCPServerSpec {
	return protocol.MCPServerSpec{
		Name:     m.ID,
		Command:  m.Command,
		Args:     slices.Clone(m.Args),
		URL:      m.URL,
		Env:      maps.Clone(m.Env),
		Headers:  maps.Clone(m.Headers),
		Scopes:   slices.Clone(m.Scopes),
		ReadOnly: m.ReadOnly,
		Exposure: m.Exposure,
	}
}

// clone returns a copy that shares no map and no slice with the server.
func (m ManagedMCPServer) clone() ManagedMCPServer {
	out := m
	out.Args = slices.Clone(m.Args)
	out.Scopes = slices.Clone(m.Scopes)
	out.Env = maps.Clone(m.Env)
	out.Headers = maps.Clone(m.Headers)
	out.SecretEnvKeys = slices.Clone(m.SecretEnvKeys)
	out.SecretHeaderKeys = slices.Clone(m.SecretHeaderKeys)
	out.SecretArgIndexes = slices.Clone(m.SecretArgIndexes)
	return out
}

// ManagedSkillsConfig is the [skills] layer of the unified store.
type ManagedSkillsConfig struct {
	// Paths are the skill folders the compiler indexes. A path is used as it is
	// written: nothing here reaches into the home folder of the person at this
	// computer.
	Paths []string `json:"paths,omitempty"`
	// LazyLoad keeps skill bodies out of the prompt prefix and loads them on
	// demand.
	LazyLoad bool `json:"lazyLoad"`
	// Enabled names the skills allowed for everybody before a project, an agent
	// or an account narrows them.
	Enabled []string `json:"enabled,omitempty"`
	// Disabled names the skills turned off for everybody. A name that is both
	// enabled and disabled is disabled.
	Disabled []string `json:"disabled,omitempty"`
}

// ScopeOverride narrows the capabilities of one project, one agent or one
// account. Every layer may add names it enables and take away names it
// disables; a name a single layer both enables and disables is disabled, so a
// policy that contradicts itself never widens what a session may do.
type ScopeOverride struct {
	// EnableMCP names the servers this layer adds.
	EnableMCP []string `json:"enableMCP,omitempty"`
	// DisableMCP names the servers this layer takes away.
	DisableMCP []string `json:"disableMCP,omitempty"`
	// EnableSkills names the skills this layer adds.
	EnableSkills []string `json:"enableSkills,omitempty"`
	// DisableSkills names the skills this layer takes away.
	DisableSkills []string `json:"disableSkills,omitempty"`
	// ReadOnlyMCP names the servers whose tools may not write for this layer.
	// The list is a union: a layer can make a server read-only and no layer can
	// make it writable again.
	ReadOnlyMCP []string `json:"readOnlyMCP,omitempty"`
	// ToolExposureOverride replaces how the tools of this layer's sessions are
	// listed: "", "eager" or "deferred". The most specific layer that names one
	// wins.
	ToolExposureOverride string `json:"toolExposureOverride,omitempty"`
}

// CapabilitiesConfig is the document of capabilities.json.
type CapabilitiesConfig struct {
	// Version is the shape of the document.
	Version int `json:"version"`
	// Servers are the managed MCP servers.
	Servers []ManagedMCPServer `json:"servers,omitempty"`
	// Skills holds the skill folders and their global switches.
	Skills ManagedSkillsConfig `json:"skills"`
	// Projects, Agents and Accounts narrow the global layer for one project, one
	// agent or one account of an agent.
	Projects map[string]ScopeOverride `json:"projects,omitempty"`
	Agents   map[string]ScopeOverride `json:"agents,omitempty"`
	Accounts map[string]ScopeOverride `json:"accounts,omitempty"`
}

// configured reports whether the store names anything at all. A store nobody
// has configured offers an agent no server, so the daemon adds no capability
// bridge to it and an installation that never used the store keeps exactly the
// servers it had.
func (c CapabilitiesConfig) configured() bool {
	if len(c.Skills.Paths) > 0 {
		return true
	}
	for _, server := range c.Servers {
		if server.Enabled {
			return true
		}
	}
	return false
}

// PolicyScope names the layers a binding is resolved for. An empty field names
// no layer, so a session of a project that has no override is resolved from the
// global layer alone.
type PolicyScope struct {
	// ProjectID selects the projects layer.
	ProjectID string
	// AgentID selects the agents layer.
	AgentID string
	// AccountID selects the accounts layer.
	AccountID string
}

// CapabilityBindings is the policy of one session, after the four layers of the
// store are merged: Global, then Project, Agent and Account.
type CapabilityBindings struct {
	// Servers are the MCP servers the session may use, in the declaration order
	// of capabilities.json.
	Servers []string `json:"servers"`
	// Skills are the skill names the session may load, sorted.
	Skills []string `json:"skills"`
	// ReadOnlyMCP are the servers of Servers whose tools may not write for this
	// session, sorted. The firewall role gate is what finally refuses a write.
	ReadOnlyMCP []string `json:"readOnlyMCP,omitempty"`
	// ToolExposure is how the broker lists the tools of the session: "", "eager"
	// or "deferred".
	ToolExposure string `json:"toolExposure,omitempty"`
}

// Resolve merges the four layers of the store for one session. It is a pure
// function of the document: the same document and the same scope always resolve
// to the same bindings, in the same order.
//
// A layer never widens what a less specific layer tightened: ReadOnlyMCP is a
// union that no layer can take back, and a name a single layer both enables and
// disables is disabled.
func (c CapabilitiesConfig) Resolve(scope PolicyScope) (CapabilityBindings, error) {
	servers := make(map[string]bool, len(c.Servers))
	readOnly := make(map[string]bool, len(c.Servers))
	for _, server := range c.Servers {
		servers[server.ID] = server.Enabled
		if server.ReadOnly {
			readOnly[server.ID] = true
		}
	}
	skills := make(map[string]bool, len(c.Skills.Enabled))
	for _, name := range c.Skills.Enabled {
		if name = strings.TrimSpace(name); name != "" {
			skills[name] = true
		}
	}
	for _, name := range c.Skills.Disabled {
		delete(skills, strings.TrimSpace(name))
	}

	exposure := ""
	layers := make([]ScopeOverride, 0, 3)
	for _, pick := range []struct {
		id    string
		layer map[string]ScopeOverride
	}{
		{strings.TrimSpace(scope.ProjectID), c.Projects},
		{strings.TrimSpace(scope.AgentID), c.Agents},
		{strings.TrimSpace(scope.AccountID), c.Accounts},
	} {
		if pick.id == "" {
			continue
		}
		if layer, ok := pick.layer[pick.id]; ok {
			layers = append(layers, layer)
		}
	}
	for _, layer := range layers {
		if err := layer.apply(servers, skills, readOnly, &exposure); err != nil {
			return CapabilityBindings{}, err
		}
	}

	bindings := CapabilityBindings{ToolExposure: exposure}
	for _, server := range c.Servers {
		if !servers[server.ID] {
			continue
		}
		bindings.Servers = append(bindings.Servers, server.ID)
		if readOnly[server.ID] {
			bindings.ReadOnlyMCP = append(bindings.ReadOnlyMCP, server.ID)
		}
	}
	slices.Sort(bindings.ReadOnlyMCP)
	bindings.Skills = make([]string, 0, len(skills))
	for name := range skills {
		bindings.Skills = append(bindings.Skills, name)
	}
	slices.Sort(bindings.Skills)
	return bindings, nil
}

// apply merges one layer over the sets a less specific layer left. A name the
// layer both enables and disables is disabled.
func (o ScopeOverride) apply(servers, skills, readOnly map[string]bool, exposure *string) error {
	for _, id := range o.EnableMCP {
		if id = strings.TrimSpace(id); id != "" && !names(o.DisableMCP, id) {
			servers[id] = true
		}
	}
	for _, id := range o.DisableMCP {
		if id = strings.TrimSpace(id); id != "" {
			delete(servers, id)
		}
	}
	for _, name := range o.EnableSkills {
		if name = strings.TrimSpace(name); name != "" && !names(o.DisableSkills, name) {
			skills[name] = true
		}
	}
	for _, name := range o.DisableSkills {
		if name = strings.TrimSpace(name); name != "" {
			delete(skills, name)
		}
	}
	for _, id := range o.ReadOnlyMCP {
		if id = strings.TrimSpace(id); id != "" {
			readOnly[id] = true
		}
	}
	if value := strings.TrimSpace(o.ToolExposureOverride); value != "" {
		if err := protocol.ValidateMCPExposure(value); err != nil {
			return fmt.Errorf("honeycombd: capabilities: toolExposureOverride %w", err)
		}
		*exposure = value
	}
	return nil
}

// names reports whether list holds name.
func names(list []string, name string) bool {
	for _, entry := range list {
		if strings.TrimSpace(entry) == name {
			return true
		}
	}
	return false
}

// mcpSecretPayload is what the secret store holds under mcp/<id>: the values of
// the credentials of one server, and nothing else.
type mcpSecretPayload struct {
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Args holds the raw argument of every masked position, keyed by the
	// decimal index of that position.
	Args map[string]string `json:"args,omitempty"`
	// URL holds the raw endpoint when the URL carries a credential.
	URL string `json:"url,omitempty"`
}

// capabilitiesStore owns capabilities.json and the credentials of the servers
// it names. Every write stores the credentials in the encrypted store first and
// then replaces the file, so a crash leaves either the old file or the new one
// and never a file that names a key the store does not hold.
type capabilitiesStore struct {
	mu      sync.Mutex
	path    string
	state   CapabilitiesConfig
	secrets *secretstore.Store
}

// capabilitiesLoadOptions collects the optional dependencies of
// loadCapabilities.
type capabilitiesLoadOptions struct {
	secrets *secretstore.Store
}

// capabilitiesOption configures loadCapabilities.
type capabilitiesOption func(*capabilitiesLoadOptions)

// withCapabilitiesSecretStore wires the encrypted store that holds the
// credentials of the managed servers.
func withCapabilitiesSecretStore(store *secretstore.Store) capabilitiesOption {
	return func(options *capabilitiesLoadOptions) {
		options.secrets = store
	}
}

// loadCapabilities reads capabilities.json. A missing file yields an empty
// store, while a corrupt file is reported instead of silently replaced. When a
// secret store is supplied, the credentials of every server are merged back into
// memory, and any credential the file still holds is moved into the store.
func loadCapabilities(path string, options ...capabilitiesOption) (*capabilitiesStore, error) {
	loadOptions := capabilitiesLoadOptions{}
	for _, option := range options {
		if option != nil {
			option(&loadOptions)
		}
	}
	store := &capabilitiesStore{
		path:    path,
		state:   CapabilitiesConfig{Version: capabilitiesVersion},
		secrets: loadOptions.secrets,
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read capabilities: %w", err)
	}
	if len(raw) == 0 {
		return store, nil
	}
	var state CapabilitiesConfig
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("honeycombd: decode capabilities %s: %w", path, err)
	}
	if state.Version == 0 {
		state.Version = capabilitiesVersion
	}
	for i := range state.Servers {
		state.Servers[i] = state.Servers[i].clone()
		store.readSecrets(&state.Servers[i])
	}
	store.state = state
	if err := store.migratePlaintextSecrets(); err != nil {
		return nil, err
	}
	return store, nil
}

// readSecrets merges the credentials the store holds into one server. Only the
// keys the file names are taken, so an entry of the store can never add a
// variable the file never declared.
func (s *capabilitiesStore) readSecrets(server *ManagedMCPServer) {
	if s.secrets == nil || (len(server.SecretEnvKeys) == 0 && len(server.SecretHeaderKeys) == 0 &&
		len(server.SecretArgIndexes) == 0 && !server.SecretURL) {
		return
	}
	raw, err := s.secrets.Get(mcpSecretPrefix + server.ID)
	if err != nil {
		// A credential the store can not read stays absent: the server starts
		// without it and fails, which is the safe direction.
		return
	}
	var payload mcpSecretPayload
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return
	}
	for _, name := range server.SecretEnvKeys {
		if value, ok := payload.Env[name]; ok {
			if server.Env == nil {
				server.Env = map[string]string{}
			}
			server.Env[name] = value
		}
	}
	for _, name := range server.SecretHeaderKeys {
		if value, ok := payload.Headers[name]; ok {
			if server.Headers == nil {
				server.Headers = map[string]string{}
			}
			server.Headers[name] = value
		}
	}
	// The file holds the masked preview of a credential argument and of a
	// credential URL, so the position it names takes the raw value the store
	// captured; a position the store does not know stays as the file holds it.
	for _, index := range server.SecretArgIndexes {
		if index < 0 || index >= len(server.Args) {
			continue
		}
		if value, ok := payload.Args[strconv.Itoa(index)]; ok {
			server.Args[index] = value
		}
	}
	if server.SecretURL && payload.URL != "" {
		server.URL = payload.URL
	}
}

// migratePlaintextSecrets moves credentials a hand edit or an older file left in
// capabilities.json into the encrypted store. It leaves the file alone while the
// store can not be written, because the file is then their only copy.
func (s *capabilitiesStore) migratePlaintextSecrets() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil || !s.secrets.Status().Ready || !s.state.hasPlaintextSecrets() {
		return nil
	}
	return s.persistLocked()
}

// hasPlaintextSecrets reports whether the document holds a credential of its own.
func (c CapabilitiesConfig) hasPlaintextSecrets() bool {
	for _, server := range c.Servers {
		declared := keySet(server.SecretEnvKeys)
		for name, value := range server.Env {
			if value != "" && (sensitiveEnvName(name) || declared[name]) {
				return true
			}
		}
		for _, value := range server.Headers {
			if value != "" {
				return true
			}
		}
		// A file written before the arguments and the URL were masked still
		// carries their credentials in the clear: a credential argument or a
		// credential URL in the document is one that has to move into the store.
		if len(capimport.MaskArgs(server.Args).SecretIndexes) > 0 {
			return true
		}
		if capimport.MaskURL(server.URL).Masked {
			return true
		}
	}
	return false
}

// splitSecrets returns the copy of the document that may reach the disk, with
// every credential replaced by the name of its key, together with the payloads
// the secret store takes.
func (c CapabilitiesConfig) splitSecrets() (CapabilitiesConfig, map[string]string, error) {
	clean := c
	clean.Servers = make([]ManagedMCPServer, 0, len(c.Servers))
	payloads := make(map[string]string, len(c.Servers))
	seen := make(map[string]bool, len(c.Servers))
	for _, server := range c.Servers {
		id := strings.TrimSpace(server.ID)
		if !validManagedServerID(id) {
			return CapabilitiesConfig{}, nil, fmt.Errorf("honeycombd: capabilities: %q is not a server id: use letters, digits, dashes, dots and underscores", server.ID)
		}
		if seen[id] {
			return CapabilitiesConfig{}, nil, fmt.Errorf("honeycombd: capabilities: two servers are named %q", id)
		}
		seen[id] = true
		secret := mcpSecretPayload{}
		public := make(map[string]string, len(server.Env))
		envKeys := make([]string, 0, len(server.Env))
		// A key the store already knows as a secret stays one, whatever it is
		// named: the name of a variable says what its value is likely to be and
		// never what the caller promised about it.
		declared := keySet(server.SecretEnvKeys)
		for name, value := range server.Env {
			if !sensitiveEnvName(name) && !declared[name] {
				public[name] = value
				continue
			}
			if secret.Env == nil {
				secret.Env = map[string]string{}
			}
			secret.Env[name] = value
			envKeys = append(envKeys, name)
		}
		headerKeys := make([]string, 0, len(server.Headers))
		for name, value := range server.Headers {
			if secret.Headers == nil {
				secret.Headers = map[string]string{}
			}
			secret.Headers[name] = value
			headerKeys = append(headerKeys, name)
		}
		// An argument and an endpoint URL carry a credential the same way a
		// variable and a header do: the file keeps the masked preview named by
		// the metadata and the raw value goes to the store.
		maskedArgs := capimport.MaskArgs(server.Args)
		maskedURL := capimport.MaskURL(server.URL)
		secret.Args = maskedArgs.Secrets
		secret.URL = maskedURL.Secret
		slices.Sort(envKeys)
		slices.Sort(headerKeys)
		one := server.clone()
		one.ID = id
		one.Env = public
		if len(one.Env) == 0 {
			one.Env = nil
		}
		// No header value is ever written: a header of an MCP server is a
		// credential until proven otherwise.
		one.Headers = nil
		one.SecretEnvKeys = envKeys
		if len(envKeys) == 0 {
			one.SecretEnvKeys = nil
		}
		one.SecretHeaderKeys = headerKeys
		if len(headerKeys) == 0 {
			one.SecretHeaderKeys = nil
		}
		one.Args = maskedArgs.Preview
		if len(one.Args) == 0 {
			one.Args = nil
		}
		one.SecretArgIndexes = slices.Clone(maskedArgs.SecretIndexes)
		if len(one.SecretArgIndexes) == 0 {
			one.SecretArgIndexes = nil
		}
		one.URL = maskedURL.Preview
		one.SecretURL = maskedURL.Masked
		clean.Servers = append(clean.Servers, one)
		if len(envKeys) > 0 || len(headerKeys) > 0 || len(secret.Args) > 0 || secret.URL != "" {
			raw, err := json.Marshal(secret)
			if err != nil {
				return CapabilitiesConfig{}, nil, fmt.Errorf("honeycombd: capabilities: encode the keys of %q: %w", id, err)
			}
			payloads[mcpSecretPrefix+id] = string(raw)
		}
	}
	return clean, payloads, nil
}

// validManagedServerID reports a server id the file, the pool and the secret
// store can all carry.
func validManagedServerID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, letter := range id {
		switch {
		case letter >= 'a' && letter <= 'z', letter >= 'A' && letter <= 'Z',
			letter >= '0' && letter <= '9', letter == '-', letter == '_', letter == '.':
		default:
			return false
		}
	}
	return true
}

// sensitiveEnvName reports whether the value of an environment variable may be
// a credential. A name that looks like one goes to the secret store, and so does
// a name this list does not know: the cost of hiding a harmless value is one
// read of the store, while the cost of writing a key into a readable file is
// permanent.
func sensitiveEnvName(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return true
	}
	for _, marker := range []string{
		"TOKEN", "SECRET", "PASSWORD", "PASSWD", "PASSPHRASE", "APIKEY", "API_KEY",
		"KEY", "CREDENTIAL", "AUTH", "COOKIE", "SESSION", "PRIVATE", "SIGNATURE",
		"CERT", "BEARER", "WEBHOOK", "DSN", "CONNECTION",
	} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// SetServers replaces the managed servers of the store in one write. The
// credentials of every server go to the secret store before the file is
// replaced, so capabilities.json never holds one.
func (s *capabilitiesStore) SetServers(servers []ManagedMCPServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Servers = make([]ManagedMCPServer, 0, len(servers))
	for _, server := range servers {
		next.Servers = append(next.Servers, server.clone())
	}
	if next.Version == 0 {
		next.Version = capabilitiesVersion
	}
	previous := s.state
	s.state = next
	if err := s.persistLocked(); err != nil {
		s.state = previous
		return err
	}
	return nil
}

// configured reports whether the store names anything an agent could use.
func (s *capabilitiesStore) configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.configured()
}

// Servers reports the managed servers, with the credentials the secret store
// holds merged back in.
func (s *capabilitiesStore) Servers() []ManagedMCPServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ManagedMCPServer, 0, len(s.state.Servers))
	for _, server := range s.state.Servers {
		out = append(out, server.clone())
	}
	return out
}

// Config reports the document as capabilities.json holds it, with every
// credential replaced by the name of its key.
func (s *capabilitiesStore) Config() (CapabilitiesConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean, _, err := s.state.splitSecrets()
	if err != nil {
		return CapabilitiesConfig{}, err
	}
	return clean, nil
}

// Resolve merges the four policy layers of the store for one scope.
func (s *capabilitiesStore) Resolve(scope PolicyScope) (CapabilityBindings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Resolve(scope)
}

// UpstreamSpecs returns the broker specs of the enabled servers. A server the
// broker refuses is an error for the whole batch, so a broken document leaves
// the pool empty instead of running the half of it that happens to be valid.
func (s *capabilitiesStore) UpstreamSpecs() ([]protocol.MCPServerSpec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	specs := make([]protocol.MCPServerSpec, 0, len(s.state.Servers))
	for _, server := range s.state.Servers {
		if !server.Enabled {
			continue
		}
		spec := server.spec()
		if err := spec.Validate(); err != nil {
			return nil, fmt.Errorf("honeycombd: capabilities: server %q: %w", server.ID, err)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// skillsRoot reports the canonical skill store of this data directory. It sits
// beside capabilities.json, so it is derived from the path of the document the
// store already owns.
func (s *capabilitiesStore) skillsRoot() string {
	return filepath.Join(filepath.Dir(s.path), skillDirName)
}

// skillSourceKey normalizes one skill folder into the key the deduplication of
// skillSources compares, so the same folder written two ways is indexed once.
func skillSourceKey(path string) string {
	cleaned := filepath.Clean(path)
	if abs, err := filepath.Abs(cleaned); err == nil {
		return abs
	}
	return cleaned
}

// skillSources returns the skill folders the compiler indexes: the canonical
// store the daemon owns first, so a skill hc skill add wrote is indexed without
// a restart, then every folder the capability document names. A folder listed
// twice is indexed once. A path is used as it is written: nothing here expands a
// home folder or reads one.
func (s *capabilitiesStore) skillSources() []capbroker.SkillSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	sources := make([]capbroker.SkillSource, 0, len(s.state.Skills.Paths)+1)
	seen := make(map[string]bool, len(s.state.Skills.Paths)+1)
	add := func(path string) {
		key := skillSourceKey(path)
		if seen[key] {
			return
		}
		seen[key] = true
		sources = append(sources, capbroker.SkillSource{Root: path, Layer: protocol.KnowledgeLayerGlobal})
	}
	add(s.skillsRoot())
	for _, path := range s.state.Skills.Paths {
		if path = strings.TrimSpace(path); path != "" {
			add(path)
		}
	}
	return sources
}

// ImportLegacyTOML imports a capabilities.toml of an earlier version into the
// store. Every server it holds is enabled, and the credentials it wrote in plain
// text move into the secret store on the write that follows, so the user keeps
// what was configured and nothing secret stays readable.
func (s *capabilitiesStore) ImportLegacyTOML(path string) error {
	legacy, err := capbroker.LoadCapabilities(path)
	if err != nil {
		return fmt.Errorf("honeycombd: import %s: %w", path, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Servers = make([]ManagedMCPServer, 0, len(legacy.Servers))
	for _, spec := range legacy.Servers {
		if !validManagedServerID(spec.Name) {
			return fmt.Errorf("honeycombd: import %s: %q is not a server id", path, spec.Name)
		}
		next.Servers = append(next.Servers, ManagedMCPServer{
			ID:       spec.Name,
			Enabled:  true,
			Command:  spec.Command,
			Args:     slices.Clone(spec.Args),
			URL:      spec.URL,
			Env:      maps.Clone(spec.Env),
			Headers:  maps.Clone(spec.Headers),
			Scopes:   slices.Clone(spec.Scopes),
			ReadOnly: spec.ReadOnly,
			Exposure: spec.Exposure,
		})
	}
	if len(legacy.Skills.Paths) > 0 {
		next.Skills.Paths = slices.Clone(legacy.Skills.Paths)
	}
	if legacy.Skills.LazyLoadSet {
		next.Skills.LazyLoad = legacy.Skills.LazyLoad
	}
	if next.Version == 0 {
		next.Version = capabilitiesVersion
	}
	previous := s.state
	s.state = next
	if err := s.persistLocked(); err != nil {
		s.state = previous
		return err
	}
	return nil
}

// importLegacyTOMLIfAbsent imports the old capabilities.toml when the unified
// store has no file of its own yet. It reports whether it imported one.
func (s *capabilitiesStore) importLegacyTOMLIfAbsent(path string) (bool, error) {
	if _, err := os.Stat(s.path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("honeycombd: read capabilities: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("honeycombd: read %s: %w", path, err)
	}
	if err := s.ImportLegacyTOML(path); err != nil {
		return false, err
	}
	return true, nil
}

// persistLocked stores the credentials and then replaces the file atomically.
// Callers must hold s.mu.
func (s *capabilitiesStore) persistLocked() error {
	clean, payloads, err := s.state.splitSecrets()
	if err != nil {
		return err
	}
	if len(payloads) > 0 {
		if s.secrets == nil {
			return errors.New("honeycombd: capabilities: the credential store is required to hold the keys of a managed mcp server")
		}
		if err := s.secrets.PutMany(payloads); err != nil {
			return fmt.Errorf("honeycombd: capabilities: store the keys of the managed mcp servers: %w", err)
		}
	}
	s.dropOrphanSecrets(payloads)
	return writeCapabilitiesFile(s.path, clean)
}

// dropOrphanSecrets removes the entries of servers the store no longer names.
// It is best effort: an entry nobody reads is no risk, and a store that can not
// be listed is one this write must not fail on.
func (s *capabilitiesStore) dropOrphanSecrets(kept map[string]string) {
	if s.secrets == nil || !s.secrets.Status().Ready {
		return
	}
	ids, err := s.secrets.IDs()
	if err != nil {
		return
	}
	for _, id := range ids {
		if !strings.HasPrefix(id, mcpSecretPrefix) {
			continue
		}
		if _, ok := kept[id]; ok {
			continue
		}
		_ = s.secrets.Delete(id)
	}
}

// writeCapabilitiesFile atomically replaces capabilities.json.
func writeCapabilitiesFile(path string, config CapabilitiesConfig) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("honeycombd: create the capabilities directory: %w", err)
		}
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode capabilities: %w", err)
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("honeycombd: write capabilities: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write capabilities: %w", err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write capabilities: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write capabilities: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write capabilities: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: replace capabilities: %w", err)
	}
	return nil
}

// reconcileCapabilities loads the enabled MCP servers of the unified store into
// the pool of the firewall. The whole batch is applied or none of it, so a
// document that names one server the broker refuses leaves the pool as it was
// and no half of a broken file reaches an agent.
func (d *Daemon) reconcileCapabilities() error {
	if d.firewall == nil || d.capabilities == nil {
		return nil
	}
	pool := d.firewall.Pool()
	if pool == nil {
		return errors.New("honeycombd: the capability firewall carries no pool")
	}
	specs, err := d.capabilities.UpstreamSpecs()
	if err != nil {
		return err
	}
	return pool.Reconcile(specs)
}
