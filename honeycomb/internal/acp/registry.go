package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sentinel errors returned by the ACP registry and custom agent API. Callers
// compare with errors.Is.
var (
	// ErrInvalidCustomAgent reports a malformed CustomAgentSpec.
	ErrInvalidCustomAgent = errors.New("acp: invalid custom agent")
	// ErrUnknownCustomAgent reports a custom agent id that is not registered.
	ErrUnknownCustomAgent = errors.New("acp: unknown custom agent")
	// ErrInvalidRegistryEntry reports a malformed RegistryEntry.
	ErrInvalidRegistryEntry = errors.New("acp: invalid registry entry")
	// ErrUnknownRegistryEntry reports a registry id that is not in the catalog.
	ErrUnknownRegistryEntry = errors.New("acp: unknown registry entry")
	// ErrInvalidRegistryEndpoint reports a remote registry URL that cannot be
	// fetched.
	ErrInvalidRegistryEndpoint = errors.New("acp: invalid registry endpoint")
	// ErrRegistryFetch reports a failed or malformed remote registry response.
	ErrRegistryFetch = errors.New("acp: registry fetch failed")
)

// Registry entry sources.
const (
	// RegistrySourceBuiltin marks an entry from the bundled catalog snapshot.
	RegistrySourceBuiltin = "builtin"
	// RegistrySourceRemote marks an entry merged from a remote registry.
	RegistrySourceRemote = "remote"
	// RegistrySourceCustom marks an entry registered by the user.
	RegistrySourceCustom = "custom"
)

// Registry entry categories.
const (
	RegistryCategoryCore      = "core"
	RegistryCategoryCommunity = "community"
	RegistryCategoryEditor    = "editor"
	RegistryCategoryCustom    = "custom"
)

// maxRegistryResponseBytes bounds how much of a remote registry response is
// read, so a hostile or broken endpoint cannot exhaust host memory.
const maxRegistryResponseBytes = 4 << 20

// defaultRegistryTimeout is used when FetchRemote is called without an
// injected http.Client.
const defaultRegistryTimeout = 15 * time.Second

// DefaultACPRegistryURL is the official ACP Registry document. HoneyComb reads
// provider metadata and provider logos from it instead of drawing its own.
const DefaultACPRegistryURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

// DefaultACPRegistryIconBaseURL resolves the relative icon paths the official
// ACP Registry document publishes.
const DefaultACPRegistryIconBaseURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/"

// CustomAgentSpec declares an arbitrary ACP executable the host should be able
// to run. It is the user facing form of ProviderCapabilities: it carries no
// streaming event map, so the provider independent default vocabulary is used.
type CustomAgentSpec struct {
	// ID is the stable provider identifier used by AgentProfile.ProviderID.
	ID string `json:"id"`
	// DisplayName is the human readable name shown in pickers. Defaults to ID.
	DisplayName string `json:"displayName,omitempty"`
	// Description is a short human readable summary of the agent.
	Description string `json:"description,omitempty"`
	// Command is the executable that speaks ACP on stdio.
	Command string `json:"command"`
	// Args are the arguments passed to Command to start ACP mode.
	Args []string `json:"args,omitempty"`
	// Env is applied to the session profile when the agent is started.
	Env map[string]string `json:"env,omitempty"`
	// SupportsSessionLoad reports whether the agent accepts session/load.
	SupportsSessionLoad bool `json:"supportsSessionLoad"`
	// SupportsDynamicMCP reports whether mcpServers can be sent in session/new.
	SupportsDynamicMCP bool `json:"supportsDynamicMCP"`
	// SupportsModelSelection reports whether a model can be selected per session.
	SupportsModelSelection bool `json:"supportsModelSelection"`
	// SupportsThoughtLevel reports whether a reasoning effort can be selected.
	SupportsThoughtLevel bool `json:"supportsThoughtLevel"`
}

// Validate returns an error wrapping ErrInvalidCustomAgent when the spec cannot
// be used to start an ACP agent.
func (s CustomAgentSpec) Validate() error {
	id := strings.TrimSpace(s.ID)
	if id == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidCustomAgent)
	}
	if strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("%w: id %q must not contain whitespace", ErrInvalidCustomAgent, s.ID)
	}
	if strings.TrimSpace(s.Command) == "" {
		return fmt.Errorf("%w: custom agent %q requires a command", ErrInvalidCustomAgent, id)
	}
	for key := range s.Env {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("%w: custom agent %q declares an empty env key", ErrInvalidCustomAgent, id)
		}
	}
	return nil
}

// ProviderCapabilities converts the spec into the declaration the host client
// consumes. The result validates whenever Validate does.
func (s CustomAgentSpec) ProviderCapabilities() ProviderCapabilities {
	id := strings.TrimSpace(s.ID)
	display := strings.TrimSpace(s.DisplayName)
	if display == "" {
		display = id
	}
	return ProviderCapabilities{
		ID:                     id,
		DisplayName:            display,
		Command:                strings.TrimSpace(s.Command),
		Args:                   append([]string(nil), s.Args...),
		SupportsSessionLoad:    s.SupportsSessionLoad,
		SupportsDynamicMCP:     s.SupportsDynamicMCP,
		SupportsModelSelection: s.SupportsModelSelection,
		SupportsThoughtLevel:   s.SupportsThoughtLevel,
	}
}

// normalized returns a deep copy with trimmed identity and command fields.
func (s CustomAgentSpec) normalized() CustomAgentSpec {
	out := s.clone()
	out.ID = strings.TrimSpace(out.ID)
	out.DisplayName = strings.TrimSpace(out.DisplayName)
	out.Command = strings.TrimSpace(out.Command)
	if out.DisplayName == "" {
		out.DisplayName = out.ID
	}
	return out
}

// Profile builds the session profile that starts the agent in workingDir with
// the spec environment applied.
func (s CustomAgentSpec) Profile(workingDir string) (AgentProfile, error) {
	if err := s.Validate(); err != nil {
		return AgentProfile{}, err
	}
	norm := s.normalized()
	profile := AgentProfile{
		ProviderID: norm.ID,
		WorkingDir: workingDir,
	}
	if len(norm.Env) > 0 {
		profile.Env = make(map[string]string, len(norm.Env))
		for key, value := range norm.Env {
			profile.Env[key] = value
		}
	}
	if err := profile.Validate(); err != nil {
		return AgentProfile{}, err
	}
	return profile, nil
}

// clone returns a deep copy of the spec.
func (s CustomAgentSpec) clone() CustomAgentSpec {
	out := s
	out.Args = append([]string(nil), s.Args...)
	if s.Env != nil {
		out.Env = make(map[string]string, len(s.Env))
		for key, value := range s.Env {
			out.Env[key] = value
		}
	}
	return out
}

// LegacyCommand is an earlier entrypoint of an agent that is still accepted
// when it is installed under its old name. Args replaces the entry's current
// Args when launching through this command.
type LegacyCommand struct {
	// Command is the earlier executable name.
	Command string `json:"command"`
	// Args are the arguments of that executable.
	Args []string `json:"args,omitempty"`
}

// Connector describes a program that speaks ACP for an agent which does not do
// so itself.
type Connector struct {
	// Packages are the npm packages that provide the command.
	Packages []string
	// CLI is the command of the agent the user has to have, and be signed in
	// to, for the connector to be of use.
	CLI string
	// CLIHint is the command that installs the agent.
	CLIHint string
	// Protocol is the ACP protocol range the connector speaks. The zero value
	// means no declaration and negotiates the host default.
	Protocol protocol.ACPProtocolSpec
	// EnvOverrides is the environment the connector may set for itself. It is
	// declared in the code of honeycombd and never read from a remote registry,
	// so a registry document cannot inject an environment variable.
	EnvOverrides protocol.EnvOverrides
}

// RegistryEntry describes one ACP agent in the discovery catalog.
type RegistryEntry struct {
	// ID is the stable agent identifier, matching ProviderCapabilities.ID.
	ID string `json:"id"`
	// DisplayName is the human readable agent name.
	DisplayName string `json:"displayName"`
	// Description is a short human readable summary.
	Description string `json:"description,omitempty"`
	// Command is the executable that speaks ACP on stdio.
	Command string `json:"command"`
	// LegacyCommands are earlier commands still accepted as an installed
	// agent, so existing installs remain usable after a command rename.
	LegacyCommands []LegacyCommand `json:"legacyCommands,omitempty"`
	// Args are the arguments passed to Command to start ACP mode.
	Args []string `json:"args,omitempty"`
	// InstallHint describes how a user installs the agent CLI.
	InstallHint string `json:"installHint,omitempty"`
	// Connector is set when Command is not the agent itself but a separate
	// program that speaks ACP for it. It never comes from a remote registry:
	// honeycombd installs its packages.
	Connector *Connector `json:"-"`
	// Protocol is the ACP protocol range the agent declares. A remote registry
	// may publish it, because it only narrows the versions the host offers;
	// Validate rejects an impossible range on decode.
	Protocol protocol.ACPProtocolSpec `json:"protocol,omitzero"`
	// EnvOverrides is the environment the agent process may set. It never comes
	// from a remote registry: a registry document that could set environment
	// variables could try to redirect a credential.
	EnvOverrides protocol.EnvOverrides `json:"-"`
	// Homepage is the project URL.
	Homepage string `json:"homepage,omitempty"`
	// Icon is the provider logo URL published by the official ACP Registry. It
	// is empty for providers the registry does not list.
	Icon string `json:"icon,omitempty"`
	// Tags are free form keywords used by Search.
	Tags []string `json:"tags,omitempty"`
	// Category groups the entry, for example "core" or "community".
	Category string `json:"category,omitempty"`
	// Featured marks catalog entries the host should surface first.
	Featured bool `json:"featured,omitempty"`
	// Installed reports whether Command was found in the system PATH.
	Installed bool `json:"installed,omitempty"`
	// Source records where the entry came from: builtin, remote, or custom.
	Source string `json:"source,omitempty"`
}

// Validate returns an error wrapping ErrInvalidRegistryEntry when the entry
// cannot be discovered or launched.
func (e RegistryEntry) Validate() error {
	id := strings.TrimSpace(e.ID)
	if id == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidRegistryEntry)
	}
	if strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("%w: id %q must not contain whitespace", ErrInvalidRegistryEntry, e.ID)
	}
	if strings.TrimSpace(e.Command) == "" {
		return fmt.Errorf("%w: entry %q requires a command", ErrInvalidRegistryEntry, id)
	}
	if err := e.Protocol.Validate(); err != nil {
		return fmt.Errorf("%w: entry %q declares an invalid ACP protocol range: %v", ErrInvalidRegistryEntry, id, err)
	}
	if err := e.EnvOverrides.Validate(); err != nil {
		return fmt.Errorf("%w: entry %q declares invalid environment overrides: %v", ErrInvalidRegistryEntry, id, err)
	}
	if e.Connector != nil {
		if err := e.Connector.Protocol.Validate(); err != nil {
			return fmt.Errorf("%w: entry %q connector declares an invalid ACP protocol range: %v", ErrInvalidRegistryEntry, id, err)
		}
		if err := e.Connector.EnvOverrides.Validate(); err != nil {
			return fmt.Errorf("%w: entry %q connector declares invalid environment overrides: %v", ErrInvalidRegistryEntry, id, err)
		}
	}
	return nil
}

// clone returns a deep copy of the entry.
func (e RegistryEntry) clone() RegistryEntry {
	out := e
	out.LegacyCommands = make([]LegacyCommand, len(e.LegacyCommands))
	for i, legacy := range e.LegacyCommands {
		out.LegacyCommands[i] = LegacyCommand{Command: legacy.Command, Args: append([]string(nil), legacy.Args...)}
	}
	out.Args = append([]string(nil), e.Args...)
	out.Tags = append([]string(nil), e.Tags...)
	out.EnvOverrides = e.EnvOverrides.Clone()
	if e.Connector != nil {
		connector := *e.Connector
		connector.Packages = append([]string(nil), e.Connector.Packages...)
		connector.EnvOverrides = e.Connector.EnvOverrides.Clone()
		out.Connector = &connector
	}
	return out
}

// EffectiveEnvOverrides returns the environment overrides the entry may apply,
// with a connector declaration folded in: the connector runs the agent, so its
// overrides stand and the entry adds to them. An entry override wins over a
// connector override of the same variable, because the entry is the more
// specific declaration.
func (e RegistryEntry) EffectiveEnvOverrides() protocol.EnvOverrides {
	if e.Connector == nil || len(e.Connector.EnvOverrides) == 0 {
		return e.EnvOverrides.Clone()
	}
	if len(e.EnvOverrides) == 0 {
		return e.Connector.EnvOverrides.Clone()
	}
	out := e.Connector.EnvOverrides.Clone()
	for name, override := range e.EnvOverrides {
		out[name] = override
	}
	return out
}

// EffectiveProtocol returns the ACP protocol range the entry declares, or the
// range of its connector when the entry declares none.
func (e RegistryEntry) EffectiveProtocol() protocol.ACPProtocolSpec {
	if !e.Protocol.IsZero() || e.Connector == nil {
		return e.Protocol
	}
	return e.Connector.Protocol
}

// normalized returns a deep copy with trimmed identity and command fields.
func (e RegistryEntry) normalized() RegistryEntry {
	out := e.clone()
	out.ID = strings.TrimSpace(out.ID)
	out.DisplayName = strings.TrimSpace(out.DisplayName)
	if out.DisplayName == "" {
		out.DisplayName = out.ID
	}
	out.Command = strings.TrimSpace(out.Command)
	legacy := make([]LegacyCommand, 0, len(out.LegacyCommands))
	for _, command := range out.LegacyCommands {
		command.Command = strings.TrimSpace(command.Command)
		if command.Command != "" {
			legacy = append(legacy, command)
		}
	}
	out.LegacyCommands = legacy
	out.Category = strings.TrimSpace(out.Category)
	out.Icon = strings.TrimSpace(out.Icon)
	out.Source = strings.TrimSpace(out.Source)
	return out
}

// CustomSpec converts the entry into a CustomAgentSpec so a catalog entry can
// be registered in a Matrix or Registry.
func (e RegistryEntry) CustomSpec() CustomAgentSpec {
	norm := e.normalized()
	return CustomAgentSpec{
		ID:          norm.ID,
		DisplayName: norm.DisplayName,
		Description: norm.Description,
		Command:     norm.Command,
		Args:        append([]string(nil), norm.Args...),
	}
}

// SearchOptions filters and orders a Registry.Search call. The zero value
// searches the whole catalog.
type SearchOptions struct {
	// Tags requires every listed tag, matched case-insensitively.
	Tags []string
	// Category limits results to one category, matched case-insensitively.
	Category string
	// InstalledOnly limits results to agents found on this machine.
	InstalledOnly bool
	// Limit caps the number of returned entries. Zero means no limit.
	Limit int
}

// Registry is a concurrency safe catalog of ACP agents: a bundled snapshot of
// well known agents, optionally merged with a remote registry, plus the custom
// agents a user registered.
type Registry struct {
	mu      sync.RWMutex
	entries map[string]RegistryEntry
	custom  map[string]customRegistryEntry
}

// customRegistryEntry is the record kept for a user registered agent so that
// RemoveCustom can undo it.
type customRegistryEntry struct {
	spec        CustomAgentSpec
	previous    RegistryEntry
	hasPrevious bool
}

// NewRegistry returns a catalog holding entries. Entries that fail Validate are
// skipped, which lets callers hand over a bundled snapshot directly.
func NewRegistry(entries ...RegistryEntry) *Registry {
	registry := &Registry{
		entries: make(map[string]RegistryEntry, len(entries)),
		custom:  make(map[string]customRegistryEntry),
	}
	for _, entry := range entries {
		if entry.Validate() != nil {
			continue
		}
		norm := entry.normalized()
		if norm.Source == "" {
			norm.Source = RegistrySourceBuiltin
		}
		registry.entries[norm.ID] = norm
	}
	return registry
}

// DefaultRegistry returns a catalog preloaded with the bundled ACP agent
// snapshot from DefaultRegistryEntries.
func DefaultRegistry() *Registry {
	return NewRegistry(DefaultRegistryEntries()...)
}

// Register validates and stores entry under its ID, replacing any previous
// declaration with that ID.
func (r *Registry) Register(entry RegistryEntry) error {
	if err := entry.Validate(); err != nil {
		return err
	}
	norm := entry.normalized()
	if norm.Source == "" {
		norm.Source = RegistrySourceBuiltin
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[norm.ID] = norm
	return nil
}

// Lookup returns the catalog entry stored under id, wrapped in
// ErrUnknownRegistryEntry when id is unknown.
func (r *Registry) Lookup(id string) (RegistryEntry, error) {
	key := strings.TrimSpace(id)
	r.mu.RLock()
	entry, ok := r.entries[key]
	r.mu.RUnlock()
	if !ok {
		return RegistryEntry{}, fmt.Errorf("%w: %q", ErrUnknownRegistryEntry, id)
	}
	return entry.clone(), nil
}

// Entries returns every catalog entry in sorted id order.
func (r *Registry) Entries() []RegistryEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshotLocked()
}

// Len returns the number of catalog entries.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

// snapshotLocked returns the sorted catalog. The caller must hold r.mu.
func (r *Registry) snapshotLocked() []RegistryEntry {
	entries := make([]RegistryEntry, 0, len(r.entries))
	for _, entry := range r.entries {
		entries = append(entries, entry.clone())
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return entries
}

// Search returns the catalog entries matching query and opts, ordered by
// relevance: an exact id match first, then id and display name prefixes,
// featured entries, and installed entries, with the id as a stable tie break.
// Every whitespace separated query token must appear in the id, display name,
// description, command, category, or tags. An empty query matches everything.
func (r *Registry) Search(query string, opts SearchOptions) []RegistryEntry {
	needle := strings.ToLower(strings.TrimSpace(query))
	tokens := strings.Fields(needle)

	type scored struct {
		entry RegistryEntry
		score int
	}
	r.mu.RLock()
	matches := make([]scored, 0, len(r.entries))
	for _, entry := range r.entries {
		if opts.InstalledOnly && !entry.Installed {
			continue
		}
		if opts.Category != "" && !strings.EqualFold(entry.Category, strings.TrimSpace(opts.Category)) {
			continue
		}
		if !hasEveryTag(entry, opts.Tags) {
			continue
		}
		if !matchesEveryToken(entry, tokens) {
			continue
		}
		matches = append(matches, scored{entry: entry.clone(), score: entryScore(entry, needle)})
	}
	r.mu.RUnlock()

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].entry.ID < matches[j].entry.ID
	})
	limit := len(matches)
	if opts.Limit > 0 && opts.Limit < limit {
		limit = opts.Limit
	}
	results := make([]RegistryEntry, 0, limit)
	for i := 0; i < limit; i++ {
		results = append(results, matches[i].entry)
	}
	return results
}

// hasEveryTag reports whether entry carries every requested tag.
func hasEveryTag(entry RegistryEntry, tags []string) bool {
	for _, want := range tags {
		wanted := strings.ToLower(strings.TrimSpace(want))
		if wanted == "" {
			continue
		}
		found := false
		for _, tag := range entry.Tags {
			if strings.ToLower(strings.TrimSpace(tag)) == wanted {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// matchesEveryToken reports whether every query token appears somewhere in the
// searchable text of entry.
func matchesEveryToken(entry RegistryEntry, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		entry.ID,
		entry.DisplayName,
		entry.Description,
		entry.Command,
		entry.Category,
		strings.Join(entry.Tags, " "),
	}, " \n"))
	for _, token := range tokens {
		if !strings.Contains(haystack, token) {
			return false
		}
	}
	return true
}

// entryScore ranks how well entry matches the lowered query. Featured and
// installed entries win ties even when the query is empty.
func entryScore(entry RegistryEntry, needle string) int {
	score := 0
	if entry.Featured {
		score += 50
	}
	if entry.Installed {
		score += 20
	}
	if needle == "" {
		return score
	}
	id := strings.ToLower(entry.ID)
	display := strings.ToLower(entry.DisplayName)
	switch {
	case id == needle:
		score += 1000
	case strings.HasPrefix(id, needle):
		score += 500
	case strings.Contains(id, needle):
		score += 300
	}
	switch {
	case display == needle:
		score += 800
	case strings.HasPrefix(display, needle):
		score += 400
	case strings.Contains(display, needle):
		score += 200
	}
	if strings.Contains(strings.ToLower(entry.Description), needle) {
		score += 100
	}
	if strings.Contains(strings.ToLower(entry.Command), needle) {
		score += 80
	}
	for _, tag := range entry.Tags {
		if strings.ToLower(strings.TrimSpace(tag)) == needle {
			score += 60
			break
		}
	}
	return score
}

// FetchRemote downloads a remote ACP registry JSON document, merges it into the
// local catalog, and returns the merged catalog in sorted id order. The
// document is either a JSON array of entries or an object with an "entries"
// array. A nil httpClient uses a client with a bounded timeout, and tests inject
// their own client to stay off the network.
func (r *Registry) FetchRemote(ctx context.Context, endpoint string, httpClient *http.Client) ([]RegistryEntry, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context is required", ErrRegistryFetch)
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("%w: %q must be an absolute http(s) URL", ErrInvalidRegistryEndpoint, endpoint)
	}
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: defaultRegistryTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRegistryEndpoint, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRegistryFetch, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxRegistryResponseBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: endpoint returned status %d", ErrRegistryFetch, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: reading response: %v", ErrRegistryFetch, err)
	}
	if len(body) > maxRegistryResponseBytes {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrRegistryFetch, maxRegistryResponseBytes)
	}
	entries, err := decodeRegistryEntries(body)
	if err != nil {
		return nil, err
	}
	for i, entry := range entries {
		if err := entry.Validate(); err != nil {
			return nil, fmt.Errorf("%w: entry %d: %w", ErrRegistryFetch, i, err)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range entries {
		merged := entry.normalized()
		// Remote registries are untrusted for local installation state and source.
		merged.Source = RegistrySourceRemote
		merged.Installed = false
		if customRec, isCustom := r.custom[merged.ID]; isCustom {
			if customRec.hasPrevious && customRec.previous.Command == merged.Command && customRec.previous.Installed {
				merged.Installed = true
			}
			customRec.previous = merged
			customRec.hasPrevious = true
			r.custom[merged.ID] = customRec
			continue
		}
		if existing, ok := r.entries[merged.ID]; ok && existing.Command == merged.Command && existing.Installed {
			merged.Installed = true
		}
		r.entries[merged.ID] = merged
	}
	return r.snapshotLocked(), nil
}

// decodeRegistryEntries parses either a bare array of entries or an object
// carrying an "entries" array.
func decodeRegistryEntries(body []byte) ([]RegistryEntry, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: response body is empty", ErrRegistryFetch)
	}
	if trimmed[0] == '[' {
		var entries []RegistryEntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("%w: decoding entries: %v", ErrRegistryFetch, err)
		}
		return entries, nil
	}
	var envelope struct {
		Entries []RegistryEntry         `json:"entries"`
		Agents  []officialRegistryAgent `json:"agents"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, fmt.Errorf("%w: decoding registry document: %v", ErrRegistryFetch, err)
	}
	switch {
	case envelope.Entries != nil:
		return envelope.Entries, nil
	case envelope.Agents != nil:
		return decodeOfficialRegistryAgents(envelope.Agents), nil
	default:
		return nil, fmt.Errorf("%w: registry document has no entries field", ErrRegistryFetch)
	}
}

// officialRegistryAgent mirrors one agent of the official ACP Registry v1
// document, which lists its providers under an "agents" array.
type officialRegistryAgent struct {
	// ID is the registry identifier of the provider.
	ID string `json:"id"`
	// Name is the human readable provider name.
	Name string `json:"name"`
	// Description is a short summary of the provider.
	Description string `json:"description"`
	// Icon is the provider logo, published as a CDN URL or a relative path.
	Icon string `json:"icon"`
	// Website is the project page.
	Website string `json:"website"`
	// Repository is the source repository, used when Website is empty.
	Repository string `json:"repository"`
	// Distribution lists every way the provider can be launched.
	Distribution officialDistribution `json:"distribution"`
}

// officialDistribution lists the launches the official ACP Registry publishes
// for one agent: two package managers and a native binary per platform.
type officialDistribution struct {
	// Npx runs the agent through npx.
	Npx *officialPackage `json:"npx"`
	// Uvx runs the agent through uvx.
	Uvx *officialPackage `json:"uvx"`
	// Binary maps a platform key such as "darwin-aarch64" onto a download.
	Binary map[string]officialBinary `json:"binary"`
}

// officialPackage is one package manager launch of an official registry agent.
type officialPackage struct {
	// Package is the package the manager installs.
	Package string `json:"package"`
	// Args are extra arguments passed after the package name.
	Args []string `json:"args"`
}

// officialBinary is one native download of an official registry agent.
type officialBinary struct {
	// Cmd is the executable of the archive, often prefixed with "./".
	Cmd string `json:"cmd"`
	// Args are the arguments passed to Cmd.
	Args []string `json:"args"`
}

// decodeOfficialRegistryAgents converts the agents of an official ACP Registry
// v1 document into catalog entries. Entries without an identifier or without a
// launch command are dropped: they could never be started.
func decodeOfficialRegistryAgents(agents []officialRegistryAgent) []RegistryEntry {
	entries := make([]RegistryEntry, 0, len(agents))
	for _, agent := range agents {
		id := strings.TrimSpace(agent.ID)
		if id == "" {
			continue
		}
		command, args := agent.Distribution.commandArgs(runtime.GOOS, runtime.GOARCH)
		if command == "" {
			continue
		}
		homepage := strings.TrimSpace(agent.Website)
		if homepage == "" {
			homepage = strings.TrimSpace(agent.Repository)
		}
		entries = append(entries, RegistryEntry{
			ID:          id,
			DisplayName: strings.TrimSpace(agent.Name),
			Description: strings.TrimSpace(agent.Description),
			Command:     command,
			Args:        args,
			Homepage:    homepage,
			Icon:        officialIconURL(agent.Icon),
			Category:    RegistryCategoryCommunity,
		})
	}
	return entries
}

// officialIconURL resolves the icon of an official registry entry. The registry
// publishes both absolute CDN URLs and paths relative to the CDN root.
func officialIconURL(raw string) string {
	icon := strings.TrimSpace(raw)
	if icon == "" {
		return ""
	}
	if parsed, err := url.Parse(icon); err == nil && parsed.Scheme != "" {
		return icon
	}
	return DefaultACPRegistryIconBaseURL + strings.TrimLeft(icon, "/")
}

// commandArgs picks the launch command of the entry for one platform: the
// native binary the registry ships for it, else a package manager invocation.
// Both results are empty when the entry publishes no launch at all.
func (d officialDistribution) commandArgs(goos, goarch string) (string, []string) {
	if target, ok := d.binaryFor(goos, goarch); ok {
		if cmd, args := target.launch(); cmd != "" {
			return cmd, args
		}
	}
	if d.Npx != nil {
		if pkg := strings.TrimSpace(d.Npx.Package); pkg != "" {
			return "npx", append([]string{"-y", pkg}, trimRegistryArgs(d.Npx.Args)...)
		}
	}
	if d.Uvx != nil {
		if pkg := strings.TrimSpace(d.Uvx.Package); pkg != "" {
			return "uvx", append([]string{pkg}, trimRegistryArgs(d.Uvx.Args)...)
		}
	}
	keys := make([]string, 0, len(d.Binary))
	for key := range d.Binary {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if cmd, args := d.Binary[key].launch(); cmd != "" {
			return cmd, args
		}
	}
	return "", nil
}

// binaryFor looks up the binary the registry publishes for one platform. Its
// keys combine the operating system with the architecture name it uses, for
// example "darwin-aarch64" or "windows-x86_64".
func (d officialDistribution) binaryFor(goos, goarch string) (officialBinary, bool) {
	for _, arch := range registryArchNames(goarch) {
		if target, ok := d.Binary[goos+"-"+arch]; ok {
			return target, true
		}
	}
	return officialBinary{}, false
}

// registryArchNames lists the architecture spellings the official registry
// uses for one Go architecture, most specific first.
func registryArchNames(goarch string) []string {
	switch goarch {
	case "amd64":
		return []string{"x86_64", "amd64", "x64"}
	case "arm64":
		return []string{"aarch64", "arm64"}
	case "386":
		return []string{"x86", "i686", "386"}
	default:
		return []string{goarch}
	}
}

// launch returns the executable and arguments of a binary download, without
// the relative path prefix the archives use.
func (b officialBinary) launch() (string, []string) {
	cmd := strings.TrimPrefix(strings.TrimSpace(b.Cmd), "./")
	if cmd == "" {
		return "", nil
	}
	return cmd, trimRegistryArgs(b.Args)
}

// trimRegistryArgs copies args without blank entries.
func trimRegistryArgs(args []string) []string {
	var out []string
	for _, arg := range args {
		if trimmed := strings.TrimSpace(arg); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ResolveCommand returns the command and arguments to launch the entry with.
// The current command wins when the host has it; otherwise the first installed
// legacy command is used with its own arguments. A nil lookPath uses
// exec.LookPath.
func (e RegistryEntry) ResolveCommand(lookPath func(string) (string, error)) (string, []string, bool) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	norm := e.normalized()
	if norm.Command != "" {
		if _, err := lookPath(norm.Command); err == nil {
			return norm.Command, append([]string(nil), norm.Args...), true
		}
	}
	for _, legacy := range norm.LegacyCommands {
		if _, err := lookPath(legacy.Command); err == nil {
			return legacy.Command, append([]string(nil), legacy.Args...), true
		}
	}
	return "", nil, false
}

// DetectInstalled probes every catalog entry with lookPath, stores the result
// on the cached entries, and returns the agents that were found in sorted id
// order. An entry counts as installed when its current command or any legacy
// command resolves on the host. A nil lookPath uses exec.LookPath.
func (r *Registry) DetectInstalled(lookPath func(string) (string, error)) []RegistryEntry {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	probed := r.Entries()
	found := make([]RegistryEntry, 0, len(probed))
	for i := range probed {
		_, _, probed[i].Installed = probed[i].ResolveCommand(lookPath)
		if probed[i].Installed {
			found = append(found, probed[i])
		}
	}

	r.mu.Lock()
	for _, entry := range probed {
		current, ok := r.entries[entry.ID]
		if !ok || current.Command != entry.Command {
			// The catalog changed while probing, so the observation is stale.
			continue
		}
		current.Installed = entry.Installed
		r.entries[entry.ID] = current
	}
	r.mu.Unlock()
	return found
}

// RegisterCustom validates spec and adds it to the catalog as a custom entry,
// replacing any previous entry with the same id.
func (r *Registry) RegisterCustom(spec CustomAgentSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	spec = spec.normalized()
	entry := RegistryEntry{
		ID:          spec.ID,
		DisplayName: spec.DisplayName,
		Description: spec.Description,
		Command:     spec.Command,
		Args:        append([]string(nil), spec.Args...),
		Tags:        []string{"custom", "acp"},
		Category:    RegistryCategoryCustom,
		Source:      RegistrySourceCustom,
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	record := customRegistryEntry{spec: spec}
	if prior, ok := r.custom[spec.ID]; ok {
		record.previous, record.hasPrevious = prior.previous, prior.hasPrevious
	} else if existing, ok := r.entries[spec.ID]; ok {
		record.previous, record.hasPrevious = existing.clone(), true
	}
	r.entries[spec.ID] = entry
	r.custom[spec.ID] = record
	return nil
}

// RemoveCustom drops the custom agent registered under id and restores the
// catalog entry it replaced, if any. It wraps ErrUnknownCustomAgent when id is
// not a registered custom agent.
func (r *Registry) RemoveCustom(id string) error {
	key := strings.TrimSpace(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.custom[key]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownCustomAgent, id)
	}
	delete(r.custom, key)
	if record.hasPrevious {
		r.entries[key] = record.previous.clone()
		return nil
	}
	delete(r.entries, key)
	return nil
}

// ListCustom returns the registered custom agent specs in sorted id order.
func (r *Registry) ListCustom() []CustomAgentSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]CustomAgentSpec, 0, len(r.custom))
	for _, record := range r.custom {
		specs = append(specs, record.spec.clone())
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
	return specs
}

// DefaultRegistryEntries returns the bundled ACP agent snapshot. The slice is
// rebuilt on every call so callers can never share mutable state. It covers the
// nine standard HoneyComb providers plus well known community ACP agents.
func DefaultRegistryEntries() []RegistryEntry {
	return []RegistryEntry{
		{
			ID:          "amp",
			DisplayName: "Amp",
			Description: "Sourcegraph Amp exposed over ACP by the community amp-acp adapter (requires the Amp CLI).",
			Command:     "amp-acp",
			InstallHint: "Install the Amp CLI from https://ampcode.com/manual#get-started, then: npm install -g amp-acp",
			Homepage:    "https://github.com/tao12345666333/amp-acp",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/amp-acp.svg",
			Tags:        []string{"acp", "coding", "cli"},
			Category:    RegistryCategoryCore,
			Featured:    true,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:             "antigravity",
			DisplayName:    "Antigravity",
			Description:    "Google Antigravity CLI exposed over ACP through agy acp.",
			Command:        "agy",
			LegacyCommands: []LegacyCommand{{Command: "antigravity", Args: []string{"acp"}}},
			Args:           []string{"acp"},
			InstallHint:    "Install the Antigravity CLI with curl -fsSL https://antigravity.google/cli/install.sh | bash; ACP setup is documented at https://antigravity.google/docs/ide/extensions/acp/",
			Homepage:       "https://antigravity.google",
			Icon:           "https://cdn.agentclientprotocol.com/registry/v1/latest/antigravity-acp.svg",
			Tags:           []string{"acp", "coding", "cli"},
			Category:       RegistryCategoryCore,
			Source:         RegistrySourceBuiltin,
		},
		{
			ID:             "claude",
			DisplayName:    "Claude Code",
			Description:    "Anthropic Claude Code exposed over ACP by the official claude-agent-acp adapter.",
			Command:        "claude-agent-acp",
			LegacyCommands: []LegacyCommand{{Command: "claude-code-acp"}},
			InstallHint:    "npm install -g @agentclientprotocol/claude-agent-acp",
			Connector: &Connector{
				Packages: []string{"@agentclientprotocol/claude-agent-acp"},
				CLI:      "claude", CLIHint: "npm install -g @anthropic-ai/claude-code",
			},
			Homepage: "https://github.com/agentclientprotocol/claude-agent-acp",
			Icon:     "https://cdn.agentclientprotocol.com/registry/v1/latest/claude-acp.svg",
			Tags:     []string{"acp", "coding", "anthropic", "cli"},
			Category: RegistryCategoryCore,
			Featured: true,
			Source:   RegistrySourceBuiltin,
		},
		{
			ID:          "codex",
			DisplayName: "Codex",
			Description: "OpenAI Codex CLI exposed over ACP by the official codex-acp adapter.",
			Command:     "codex-acp",
			InstallHint: "npm install -g @agentclientprotocol/codex-acp",
			Connector: &Connector{
				Packages: []string{"@agentclientprotocol/codex-acp"},
				CLI:      "codex", CLIHint: "npm install -g @openai/codex",
			},
			Homepage: "https://github.com/agentclientprotocol/codex-acp",
			Icon:     "https://cdn.agentclientprotocol.com/registry/v1/latest/codex-acp.svg",
			Tags:     []string{"acp", "coding", "openai", "cli"},
			Category: RegistryCategoryCore,
			Featured: true,
			Source:   RegistrySourceBuiltin,
		},
		{
			ID:          "omp",
			DisplayName: "omp",
			Description: "oh-my-pi terminal coding agent with a built-in ACP mode (omp acp). Move credentials with omp auth export and omp auth import (agent.db credential store); PI_CONFIG_DIR (default .omp) and PI_CODING_AGENT_DIR relocate its config.",
			Command:     "omp",
			Args:        []string{"acp"},
			InstallHint: "npm install -g @oh-my-pi/pi-coding-agent",
			Homepage:    "https://github.com/can1357/oh-my-pi",
			Tags:        []string{"acp", "coding", "cli"},
			Category:    RegistryCategoryCore,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "openclaw",
			DisplayName: "OpenClaw",
			Description: "OpenClaw agent runtime exposed over ACP.",
			Command:     "openclaw",
			Args:        []string{"acp"},
			InstallHint: "Install the OpenClaw CLI with curl -fsSL https://openclaw.ai/install.sh | bash, or with npm install -g openclaw@latest --allow-scripts=openclaw",
			Homepage:    "https://github.com/openclaw/openclaw",
			Tags:        []string{"acp", "coding", "cli"},
			Category:    RegistryCategoryCore,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "opencode",
			DisplayName: "OpenCode",
			Description: "OpenCode terminal agent with a built-in ACP server. Run opencode acp --login (the same as opencode auth login) before the first session; once it exits 0 the client reconnects.",
			Command:     "opencode",
			Args:        []string{"acp"},
			InstallHint: "curl -fsSL https://opencode.ai/install | bash",
			Homepage:    "https://opencode.ai",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/opencode.svg",
			Tags:        []string{"acp", "coding", "cli", "open-source"},
			Category:    RegistryCategoryCore,
			Featured:    true,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "pi",
			DisplayName: "Pi",
			Description: "Pi coding agent exposed over ACP by the community pi-acp adapter.",
			Command:     "pi-acp",
			InstallHint: "npm install -g @earendil-works/pi-coding-agent pi-acp",
			Connector: &Connector{
				Packages: []string{"pi-acp"},
				CLI:      "pi", CLIHint: "npm install -g @earendil-works/pi-coding-agent",
			},
			Homepage: "https://github.com/svkozak/pi-acp",
			Icon:     "https://cdn.agentclientprotocol.com/registry/v1/latest/pi-acp.svg",
			Tags:     []string{"acp", "coding", "cli"},
			Category: RegistryCategoryCore,
			Source:   RegistrySourceBuiltin,
		},
		{
			ID:          "workbee",
			DisplayName: "WorkBee",
			Description: "WorkBee worker agent speaking ACP, the HoneyComb reference agent.",
			Command:     "workbee",
			Args:        []string{"acp"},
			InstallHint: "Build workbee from the HoneyComb repository",
			Homepage:    "https://github.com/smile-minecraft/HoneyComb",
			Tags:        []string{"acp", "coding", "honeycomb", "cli"},
			Category:    RegistryCategoryCore,
			Featured:    true,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "cline",
			DisplayName: "Cline",
			Description: "Cline autonomous coding agent with an ACP mode. Isolate its data with --config <path> (default ~/.cline) or --data-dir <path>, or with the CLINE_DIR and CLINE_DATA_DIR environment variables.",
			Command:     "cline",
			Args:        []string{"--acp"},
			InstallHint: "npm install -g cline",
			Homepage:    "https://cline.bot",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/cline.svg",
			Tags:        []string{"acp", "coding", "cli", "open-source"},
			Category:    RegistryCategoryCommunity,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "cursor-agent",
			DisplayName: "Cursor Agent",
			Description: "Cursor command line agent exposed over ACP through cursor-agent acp.",
			Command:     "cursor-agent",
			Args:        []string{"acp"},
			InstallHint: "curl https://cursor.com/install -fsS | bash",
			Homepage:    "https://cursor.com/docs/cli/acp",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/cursor.svg",
			Tags:        []string{"acp", "coding", "cli"},
			Category:    RegistryCategoryCommunity,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "gemini",
			DisplayName: "Gemini CLI",
			Description: "Google Gemini CLI with a built-in ACP mode (--acp).",
			Command:     "gemini",
			Args:        []string{"--acp"},
			InstallHint: "npm install -g @google/gemini-cli",
			Homepage:    "https://github.com/google-gemini/gemini-cli",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/gemini.svg",
			Tags:        []string{"acp", "coding", "google", "cli", "open-source"},
			Category:    RegistryCategoryCommunity,
			Featured:    true,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "goose",
			DisplayName: "Goose",
			Description: "Block Goose local agent with ACP support.",
			Command:     "goose",
			Args:        []string{"acp"},
			InstallHint: "brew install block-goose-cli",
			Homepage:    "https://block.github.io/goose",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/goose.svg",
			Tags:        []string{"acp", "coding", "cli", "open-source"},
			Category:    RegistryCategoryCommunity,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:          "kimi",
			DisplayName: "Kimi Code",
			Description: "Moonshot Kimi Code CLI agent with a built-in ACP mode (kimi acp). Sign in with kimi acp --login (device-code flow); KIMI_CODE_HOME relocates its config and credential folder.",
			Command:     "kimi",
			Args:        []string{"acp"},
			InstallHint: "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash",
			Homepage:    "https://github.com/MoonshotAI/kimi-code",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/kimi-code.svg",
			Tags:        []string{"acp", "coding", "cli", "open-source"},
			Category:    RegistryCategoryCommunity,
			Source:      RegistrySourceBuiltin,
		},
		{
			ID:             "kiro",
			DisplayName:    "Kiro",
			Description:    "Kiro CLI agent exposed over ACP through kiro-cli acp.",
			Command:        "kiro-cli",
			LegacyCommands: []LegacyCommand{{Command: "kiro", Args: []string{"acp"}}},
			Args:           []string{"acp"},
			InstallHint:    "Install the Kiro CLI from https://kiro.dev/docs/cli/acp/",
			Homepage:       "https://kiro.dev",
			Icon:           "https://cdn.agentclientprotocol.com/registry/v1/latest/kiro.svg",
			Tags:           []string{"acp", "coding", "cli"},
			Category:       RegistryCategoryCommunity,
			Source:         RegistrySourceBuiltin,
		},
		{
			ID:          "qwen",
			DisplayName: "Qwen Code",
			Description: "Qwen Code CLI agent with a built-in ACP mode (--acp).",
			Command:     "qwen",
			Args:        []string{"--acp"},
			InstallHint: "npm install -g @qwen-code/qwen-code",
			Homepage:    "https://github.com/QwenLM/qwen-code",
			Icon:        "https://cdn.agentclientprotocol.com/registry/v1/latest/qwen-code.svg",
			Tags:        []string{"acp", "coding", "cli", "open-source"},
			Category:    RegistryCategoryCommunity,
			Source:      RegistrySourceBuiltin,
		},
	}
}
