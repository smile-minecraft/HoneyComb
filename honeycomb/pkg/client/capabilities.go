package client

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Control-plane methods of the unified MCP and Skill management of honeycombd.
// They extend the control plane without changing any earlier method, so a
// daemon that predates one answers method-not-found.
//
// The first group is read-only: it reports what the daemon holds and what it
// would do, and a paired device may call it. The second group writes the
// configuration of this computer - the MCP servers, their secrets, the skill
// catalog and the per-scope overrides - and stays on the trusted local
// transport alone. Nothing in the second group is named by
// PairedDeviceMethods.
const (
	// MethodCapabilitySnapshot returns the whole capability picture: the MCP
	// servers, the skill catalog, the bindings and the account sync state.
	MethodCapabilitySnapshot = "capability.snapshot"
	// MethodMCPList lists the managed MCP servers as masked views.
	MethodMCPList = "mcp.list"
	// MethodSkillList lists the canonical skills the daemon serves.
	MethodSkillList = "skill.list"
	// MethodSkillGet returns one skill with its body.
	MethodSkillGet = "skill.get"
	// MethodCapabilityBindingsGet returns the four layers of scope overrides.
	MethodCapabilityBindingsGet = "capability.bindings.get"

	// MethodMCPUpsert stores one MCP server. It carries secrets, so only the
	// trusted local transport has it.
	MethodMCPUpsert = "mcp.upsert"
	// MethodMCPRemove removes one MCP server and the secrets it holds.
	MethodMCPRemove = "mcp.remove"
	// MethodMCPTest probes one MCP server through the shared connection pool.
	MethodMCPTest = "mcp.test"
	// MethodSkillUpsert writes one canonical skill.
	MethodSkillUpsert = "skill.upsert"
	// MethodSkillRemove removes one canonical skill.
	MethodSkillRemove = "skill.remove"
	// MethodSkillSourcesSet replaces the ordered folders the skill catalog
	// scans.
	MethodSkillSourcesSet = "skill.sources.set"
	// MethodSkillSync projects the canonical skills onto the isolated accounts.
	MethodSkillSync = "skill.sync"
	// MethodCapabilityBindingsSet replaces the four layers of scope overrides.
	MethodCapabilityBindingsSet = "capability.bindings.set"
	// MethodCapabilityImportPreview reads a foreign MCP or skill folder and
	// reports what an import would store, with every secret masked.
	MethodCapabilityImportPreview = "capability.import.preview"
	// MethodCapabilityImportApply imports the selected candidates.
	MethodCapabilityImportApply = "capability.import.apply"
)

// CapabilityReadOnlyMethods lists the capability methods a paired device may
// call. The write methods above are deliberately absent: a paired device reads
// what this computer governs and never edits it.
func CapabilityReadOnlyMethods() []string {
	return []string{
		MethodCapabilitySnapshot,
		MethodMCPList,
		MethodSkillList,
		MethodSkillGet,
		MethodCapabilityBindingsGet,
	}
}

// CapabilityPrivilegedMethods lists the capability methods that stay on the
// trusted local transport. They carry secrets, executable commands or the
// overrides that decide what an isolated agent may run, so a paired device
// must never reach one.
func CapabilityPrivilegedMethods() []string {
	return []string{
		MethodMCPUpsert,
		MethodMCPRemove,
		MethodMCPTest,
		MethodSkillUpsert,
		MethodSkillRemove,
		MethodSkillSourcesSet,
		MethodSkillSync,
		MethodCapabilityBindingsSet,
		MethodCapabilityImportPreview,
		MethodCapabilityImportApply,
	}
}

// Events the daemon appends when the capability picture changes, so a client
// rebuilds the snapshot it caches instead of polling for it.
const (
	// EventMCPChanged reports that the MCP server list or one server changed.
	EventMCPChanged = "mcp.changed"
	// EventSkillChanged reports that the skill catalog changed.
	EventSkillChanged = "skill.changed"
	// EventCapabilitySyncUpdated reports that the projection of the canonical
	// skills onto an account finished or failed.
	EventCapabilitySyncUpdated = "capability.sync.updated"
)

// Health states of a pooled MCP connection, as ManagedMCPServerView.Health
// reports them.
const (
	// MCPHealthUnknown means the server has not been probed yet.
	MCPHealthUnknown = "unknown"
	// MCPHealthHealthy means the last probe succeeded.
	MCPHealthHealthy = "healthy"
	// MCPHealthDegraded means the server answers but lost tools.
	MCPHealthDegraded = "degraded"
	// MCPHealthUnreachable means the last probe failed.
	MCPHealthUnreachable = "unreachable"
)

// Sync states of one projected skill, as SkillSyncItemStatus.Status reports
// them.
const (
	SkillSyncStatusSynced   = "synced"
	SkillSyncStatusConflict = "conflict"
	SkillSyncStatusFailed   = "failed"
	SkillSyncStatusPending  = "pending"
)

// Placement mechanisms the daemon uses to project a canonical skill onto an
// account. A symlink or a Windows junction is preferred; a digest-checked copy
// is the fallback.
const (
	SkillSyncMechanismSymlink  = "symlink"
	SkillSyncMechanismJunction = "junction"
	SkillSyncMechanismCopy     = "copy"
)

// Conflict strategies of capability.import.apply.
const (
	// CapabilityImportSkip leaves the stored capability alone.
	CapabilityImportSkip = "skip"
	// CapabilityImportRename stores the candidate under a free identifier.
	CapabilityImportRename = "rename"
	// CapabilityImportOverwrite replaces the stored capability.
	CapabilityImportOverwrite = "overwrite"
)

// ManagedMCPServerView is one managed MCP server as the daemon shows it. Every
// secret is masked: SecretEnvKeys and SecretHeaderKeys name the keys whose
// values the daemon holds in its secret store, and Env and Headers carry the
// plain values alone.
type ManagedMCPServerView struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Enabled     bool   `json:"enabled"`
	// Command and Args describe a stdio server, URL a streamable HTTP one.
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	URL     string   `json:"url,omitempty"`
	// Env and Headers hold the plain values; a secret is never one of them.
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// SecretEnvKeys and SecretHeaderKeys name the keys whose values live in
	// the secret store of the daemon.
	SecretEnvKeys    []string `json:"secretEnvKeys,omitempty"`
	SecretHeaderKeys []string `json:"secretHeaderKeys,omitempty"`
	// ReadOnly tells that every tool of the server is announced read-only.
	ReadOnly bool `json:"readOnly"`
	// Exposure is how the tools reach the agent: eager in the tool list or
	// deferred behind the tool search.
	Exposure string `json:"exposure,omitempty"`
	// Scopes names the layers the server is bound to.
	Scopes []string `json:"scopes,omitempty"`
	// Delivery is how the server reaches an isolated account.
	Delivery  string `json:"delivery,omitempty"`
	Health    string `json:"health,omitempty"`
	ToolCount int    `json:"toolCount"`
	Error     string `json:"error,omitempty"`
}

// MCPServerUpsert is the payload of mcp.upsert. It is the one place a secret
// enters the daemon: SecretEnv and SecretHeaders carry the plaintext of a key
// the secret store holds, and the ClearSecretEnvKeys and
// ClearSecretHeaderKeys lists name the keys to forget. It is served on the
// trusted local transport alone.
type MCPServerUpsert struct {
	ID          string            `json:"id"`
	DisplayName string            `json:"displayName,omitempty"`
	Enabled     bool              `json:"enabled"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	URL         string            `json:"url,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	// SecretEnv and SecretHeaders are written to the secret store and never
	// echoed back by the daemon.
	SecretEnv     map[string]string `json:"secretEnv,omitempty"`
	SecretHeaders map[string]string `json:"secretHeaders,omitempty"`
	// ClearSecretEnvKeys and ClearSecretHeaderKeys name the stored keys to
	// remove.
	ClearSecretEnvKeys    []string `json:"clearSecretEnvKeys,omitempty"`
	ClearSecretHeaderKeys []string `json:"clearSecretHeaderKeys,omitempty"`
	ReadOnly              bool     `json:"readOnly,omitempty"`
	Exposure              string   `json:"exposure,omitempty"`
	Scopes                []string `json:"scopes,omitempty"`
	Delivery              string   `json:"delivery,omitempty"`
}

// MCPTestResult is the answer of mcp.test: the health of one MCP server as the
// shared connection pool measured it.
type MCPTestResult struct {
	ID        string `json:"id"`
	Healthy   bool   `json:"healthy"`
	LatencyMs int64  `json:"latencyMs"`
	ToolCount int    `json:"toolCount"`
	// Tools names the tools the server announced, bounded by the daemon.
	Tools []string `json:"tools,omitempty"`
	Error string   `json:"error,omitempty"`
}

// SkillSourceConfig is one folder the canonical skill catalog scans.
type SkillSourceConfig struct {
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	Label   string `json:"label,omitempty"`
}

// SkillSummary is one canonical skill without its body.
type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Layer names where the skill came from, for example canonical or project.
	Layer string `json:"layer,omitempty"`
	// Path is the folder the skill was read from.
	Path string `json:"path,omitempty"`
	// BodyTokens is the size of the body in tokens, which tells whether the
	// body stays out of the tool list.
	BodyTokens int64 `json:"bodyTokens"`
	// LazyLoad tells that the body is withheld from the tool list and read
	// with a skill load call.
	LazyLoad  bool     `json:"lazyLoad,omitempty"`
	Disabled  bool     `json:"disabled,omitempty"`
	Triggers  []string `json:"triggers,omitempty"`
	StackTags []string `json:"stackTags,omitempty"`
	Roles     []string `json:"roles,omitempty"`
}

// SkillDetail is one canonical skill with its body, as skill.get and
// skill.upsert serve it.
type SkillDetail struct {
	SkillSummary
	// Content is the markdown body of the skill.
	Content string `json:"content,omitempty"`
}

// SkillUpsert is the payload of skill.upsert: one canonical skill as the
// person at this computer wrote it.
type SkillUpsert struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Layer       string   `json:"layer,omitempty"`
	Content     string   `json:"content,omitempty"`
	Triggers    []string `json:"triggers,omitempty"`
	StackTags   []string `json:"stackTags,omitempty"`
	Roles       []string `json:"roles,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
}

// SkillListParams filters skill.list. A zero filter lists every enabled skill.
type SkillListParams struct {
	Query string `json:"query,omitempty"`
	Layer string `json:"layer,omitempty"`
	Role  string `json:"role,omitempty"`
	// IncludeDisabled lists the skills a scope turned off as well.
	IncludeDisabled bool `json:"includeDisabled,omitempty"`
}

// SkillSourcesSet is the payload of skill.sources.set: the complete ordered
// list of folders the catalog scans, replacing the stored one.
type SkillSourcesSet struct {
	Sources []SkillSourceConfig `json:"sources"`
}

// SkillSyncParams selects the accounts skill.sync projects onto. An empty
// AccountIDs list projects onto every isolated account.
type SkillSyncParams struct {
	AccountIDs []string `json:"accountIds,omitempty"`
	// Force projects again even where the digest already matches.
	Force bool `json:"force,omitempty"`
}

// SkillSyncItemStatus is the projection of one canonical skill onto one
// account.
type SkillSyncItemStatus struct {
	Skill string `json:"skill"`
	// Target is the path the account reads the skill from.
	Target    string `json:"target,omitempty"`
	Status    string `json:"status"`
	Mechanism string `json:"mechanism,omitempty"`
	// Digest is the content digest of the projected copy, which tells a
	// conflict from a stale projection.
	Digest    string    `json:"digest,omitempty"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// SkillSyncAccountStatus is the projection of the whole catalog onto one
// isolated account.
type SkillSyncAccountStatus struct {
	AccountID   string                `json:"accountId"`
	Agent       string                `json:"agent,omitempty"`
	AccountName string                `json:"accountName,omitempty"`
	Status      string                `json:"status"`
	Mechanism   string                `json:"mechanism,omitempty"`
	Items       []SkillSyncItemStatus `json:"items,omitempty"`
	UpdatedAt   time.Time             `json:"updatedAt,omitempty"`
	Error       string                `json:"error,omitempty"`
}

// ScopeOverride is what one scope turns on, off or read-only. It is the
// payload of every layer of CapabilityBindings.
type ScopeOverride struct {
	EnableMCP     []string `json:"enableMcp,omitempty"`
	DisableMCP    []string `json:"disableMcp,omitempty"`
	ReadOnlyMCP   []string `json:"readOnlyMcp,omitempty"`
	EnableSkills  []string `json:"enableSkills,omitempty"`
	DisableSkills []string `json:"disableSkills,omitempty"`
	// ToolExposureOverride overrides how the tools of the scope reach the
	// agent. Empty leaves the server setting in place.
	ToolExposureOverride string `json:"toolExposureOverride,omitempty"`
}

// CapabilityBindings are the four layers of scope overrides: the global
// default, then per project, per agent and per account, narrowest last.
type CapabilityBindings struct {
	Global   ScopeOverride            `json:"global"`
	Projects map[string]ScopeOverride `json:"projects,omitempty"`
	Agents   map[string]ScopeOverride `json:"agents,omitempty"`
	Accounts map[string]ScopeOverride `json:"accounts,omitempty"`
}

// CapabilitySnapshot is the answer of capability.snapshot: everything the
// daemon governs over MCP and skills in one read, so a client rebuilds its
// view from a single call and then follows the capability events.
type CapabilitySnapshot struct {
	Servers      []ManagedMCPServerView `json:"servers"`
	Skills       []SkillSummary         `json:"skills"`
	SkillSources []SkillSourceConfig    `json:"skillSources,omitempty"`
	// PlacementMode is the projection the daemon prefers on this platform,
	// for example symlink or copy.
	PlacementMode string `json:"placementMode,omitempty"`
	// ProtectCanonicalReadOnly tells that the canonical skill folder is never
	// written by an agent.
	ProtectCanonicalReadOnly bool                     `json:"protectCanonicalReadOnly"`
	Bindings                 CapabilityBindings       `json:"bindings"`
	AccountSync              []SkillSyncAccountStatus `json:"accountSync,omitempty"`
}

// CapabilityImportSource is one location an import reads: a configuration file
// or a skill folder. The path is always injected by the caller, so the daemon
// never resolves the home directory of a person on its own.
type CapabilityImportSource struct {
	// Path is the file or folder the import reads from.
	Path string `json:"path"`
	// Format names the parser, for example claude-json, codex-toml or
	// skill-dir. Empty lets the daemon derive it from Path.
	Format string `json:"format,omitempty"`
	// Label is an optional human readable tag such as claude or cursor.
	Label string `json:"label,omitempty"`
}

// CapabilityImportSourceRef records where one candidate was read from.
type CapabilityImportSourceRef struct {
	Format string `json:"format"`
	// Path is the file the candidate was read from. For a skill it is the
	// SKILL.md.
	Path  string `json:"path"`
	Label string `json:"label,omitempty"`
	// Pointer locates the entry inside Path, for example "mcpServers.github".
	Pointer string `json:"pointer,omitempty"`
}

// CapabilityImportPreviewParams selects the locations
// capability.import.preview reads.
type CapabilityImportPreviewParams struct {
	Sources []CapabilityImportSource `json:"sources"`
}

// CapabilityImportMCPServer is the masked view of one imported MCP server. A
// credential value is never in it: the key is listed in SecretEnvKeys or
// SecretHeaderKeys, the position in SecretArgIndexes or the URL in SecretURL,
// and every value is a placeholder.
type CapabilityImportMCPServer struct {
	Name              string                    `json:"name"`
	Command           string                    `json:"command,omitempty"`
	Args              []string                  `json:"args,omitempty"`
	URL               string                    `json:"url,omitempty"`
	Env               map[string]string         `json:"env,omitempty"`
	Headers           map[string]string         `json:"headers,omitempty"`
	Scopes            []string                  `json:"scopes,omitempty"`
	ReadOnly          bool                      `json:"readOnly"`
	SecretEnvKeys     []string                  `json:"secretEnvKeys,omitempty"`
	SecretHeaderKeys  []string                  `json:"secretHeaderKeys,omitempty"`
	SecretArgIndexes  []int                     `json:"secretArgIndexes,omitempty"`
	SecretURL         bool                      `json:"secretUrl,omitempty"`
	BearerTokenEnvVar string                    `json:"bearerTokenEnvVar,omitempty"`
	Source            CapabilityImportSourceRef `json:"source"`
	Status            string                    `json:"status"`
	Problem           string                    `json:"problem,omitempty"`
}

// CapabilityImportMCPServerCandidate is one scanned MCP server entry. It holds
// the masked preview alone: the raw credentials a scan captured never leave the
// daemon.
type CapabilityImportMCPServerCandidate struct {
	Preview CapabilityImportMCPServer `json:"preview"`
}

// CapabilityImportSkillCandidate is one SKILL.md file an import scan found.
type CapabilityImportSkillCandidate struct {
	Name        string                    `json:"name"`
	Description string                    `json:"description,omitempty"`
	Path        string                    `json:"path"`
	Root        string                    `json:"root"`
	Source      CapabilityImportSourceRef `json:"source"`
	Status      string                    `json:"status"`
	Problem     string                    `json:"problem,omitempty"`
}

// CapabilityImportConflict is one disagreement between the scanned sources: a
// duplicate, a divergent declaration, a duplicate source or a name collision.
type CapabilityImportConflict struct {
	Kind    string                      `json:"kind"`
	Subject string                      `json:"subject"`
	Detail  string                      `json:"detail"`
	Sources []CapabilityImportSourceRef `json:"sources"`
}

// CapabilityImportMCPResult is the MCP section of an import preview.
type CapabilityImportMCPResult struct {
	Servers        []CapabilityImportMCPServerCandidate `json:"servers"`
	Conflicts      []CapabilityImportConflict           `json:"conflicts,omitempty"`
	SourcesScanned int                                  `json:"sourcesScanned"`
}

// CapabilityImportSkillResult is the skill section of an import preview.
type CapabilityImportSkillResult struct {
	Skills         []CapabilityImportSkillCandidate `json:"skills"`
	Conflicts      []CapabilityImportConflict       `json:"conflicts,omitempty"`
	Skipped        []string                         `json:"skipped,omitempty"`
	RootsScanned   int                              `json:"rootsScanned"`
	EntriesVisited int                              `json:"entriesVisited"`
	Truncated      bool                             `json:"truncated,omitempty"`
}

// CapabilityImportPreviewResult is the answer of capability.import.preview:
// every candidate with its secrets masked, plus the conflicts a person has to
// settle before an apply.
type CapabilityImportPreviewResult struct {
	MCP    CapabilityImportMCPResult   `json:"mcp"`
	Skills CapabilityImportSkillResult `json:"skills"`
}

// CapabilityImportSelection names one candidate an apply may store. It is what
// a person ticks in the preview and what the apply reports back.
type CapabilityImportSelection struct {
	// Kind names what the candidate is: mcp or skill.
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Source is the file the candidate was read from, which tells two
	// candidates of the same name apart.
	Source string `json:"source,omitempty"`
}

// CapabilityImportApplyParams is the payload of capability.import.apply.
type CapabilityImportApplyParams struct {
	// Sources are the locations the apply reads, the same ones the preview
	// scanned.
	Sources []CapabilityImportSource `json:"sources"`
	// Selections names the candidates to import. Empty imports every ready
	// candidate that has no conflict.
	Selections []CapabilityImportSelection `json:"selections,omitempty"`
	// OnConflict is the strategy for a candidate that collides with a stored
	// capability: skip, rename or overwrite. Empty selects skip.
	OnConflict string `json:"onConflict,omitempty"`
}

// CapabilityImportFailure is one candidate an apply refused or could not store.
type CapabilityImportFailure struct {
	Selection CapabilityImportSelection `json:"selection"`
	Error     string                    `json:"error"`
}

// CapabilityImportApplyResult is the answer of capability.import.apply.
type CapabilityImportApplyResult struct {
	Imported    []CapabilityImportSelection `json:"imported,omitempty"`
	Skipped     []CapabilityImportSelection `json:"skipped,omitempty"`
	Overwritten []CapabilityImportSelection `json:"overwritten,omitempty"`
	// Renamed maps the name a candidate asked for to the free one it was
	// stored under.
	Renamed map[string]string         `json:"renamed,omitempty"`
	Failed  []CapabilityImportFailure `json:"failed,omitempty"`
	// Snapshot is the capability picture as it stands after the apply.
	Snapshot *CapabilitySnapshot `json:"snapshot,omitempty"`
}

// Candidate statuses of an import preview.
const (
	CapabilityImportStatusReady    = "ready"
	CapabilityImportStatusInvalid  = "invalid"
	CapabilityImportStatusDisabled = "disabled"
)

// CapabilityImportKindMCP and CapabilityImportKindSkill name what an import
// candidate is.
const (
	CapabilityImportKindMCP   = "mcp"
	CapabilityImportKindSkill = "skill"
)

// The conflict kinds of an import preview that block a candidate: two sources
// that declare one server differently, and two skill files that claim one name.
// No apply settles either on its own.
const (
	CapabilityImportConflictDivergent     = "divergent"
	CapabilityImportConflictNameCollision = "name-collision"
)

// CapabilitySnapshot returns the whole capability picture of the daemon in one
// read.
func (b *rpcBase) CapabilitySnapshot(ctx context.Context) (CapabilitySnapshot, error) {
	var out CapabilitySnapshot
	return out, b.callInto(ctx, MethodCapabilitySnapshot, nil, &out)
}

// MCPList lists the managed MCP servers as masked views.
func (b *rpcBase) MCPList(ctx context.Context) ([]ManagedMCPServerView, error) {
	var out []ManagedMCPServerView
	if err := b.callInto(ctx, MethodMCPList, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MCPUpsert stores one MCP server and returns it as the masked view the daemon
// shows from then on. A secret it carries is written to the secret store and
// is never echoed back.
func (b *rpcBase) MCPUpsert(ctx context.Context, server MCPServerUpsert) (ManagedMCPServerView, error) {
	if strings.TrimSpace(server.ID) == "" {
		return ManagedMCPServerView{}, fmt.Errorf("%w: mcp server id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(server.Command) == "" && strings.TrimSpace(server.URL) == "" {
		return ManagedMCPServerView{}, fmt.Errorf("%w: mcp server needs a command or a url", ErrInvalidConfig)
	}
	var out ManagedMCPServerView
	return out, b.callInto(ctx, MethodMCPUpsert, server, &out)
}

// MCPRemove removes one MCP server and forgets the secrets it holds.
func (b *rpcBase) MCPRemove(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: mcp server id is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodMCPRemove, map[string]string{"id": id})
	return err
}

// MCPTest probes one MCP server through the shared connection pool and reports
// what it announced.
func (b *rpcBase) MCPTest(ctx context.Context, id string) (MCPTestResult, error) {
	if strings.TrimSpace(id) == "" {
		return MCPTestResult{}, fmt.Errorf("%w: mcp server id is required", ErrInvalidConfig)
	}
	var out MCPTestResult
	return out, b.callInto(ctx, MethodMCPTest, map[string]string{"id": id}, &out)
}

// SkillList lists the canonical skills matching the filter, without their
// bodies.
func (b *rpcBase) SkillList(ctx context.Context, params SkillListParams) ([]SkillSummary, error) {
	var out []SkillSummary
	if err := b.callInto(ctx, MethodSkillList, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SkillGet returns one canonical skill with its body.
func (b *rpcBase) SkillGet(ctx context.Context, name string) (SkillDetail, error) {
	if strings.TrimSpace(name) == "" {
		return SkillDetail{}, fmt.Errorf("%w: skill name is required", ErrInvalidConfig)
	}
	var out SkillDetail
	return out, b.callInto(ctx, MethodSkillGet, map[string]string{"name": name}, &out)
}

// SkillUpsert writes one canonical skill and returns it as the daemon stores
// it.
func (b *rpcBase) SkillUpsert(ctx context.Context, skill SkillUpsert) (SkillDetail, error) {
	if strings.TrimSpace(skill.Name) == "" {
		return SkillDetail{}, fmt.Errorf("%w: skill name is required", ErrInvalidConfig)
	}
	var out SkillDetail
	return out, b.callInto(ctx, MethodSkillUpsert, skill, &out)
}

// SkillRemove removes one canonical skill and the projections it made.
func (b *rpcBase) SkillRemove(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: skill name is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodSkillRemove, map[string]string{"name": name})
	return err
}

// SkillSourcesSet replaces the ordered folders the skill catalog scans and
// returns the stored list.
func (b *rpcBase) SkillSourcesSet(ctx context.Context, sources []SkillSourceConfig) ([]SkillSourceConfig, error) {
	for i, source := range sources {
		if strings.TrimSpace(source.Path) == "" {
			return nil, fmt.Errorf("%w: skill source %d needs a path", ErrInvalidConfig, i)
		}
	}
	payload := SkillSourcesSet{Sources: sources}
	if payload.Sources == nil {
		payload.Sources = []SkillSourceConfig{}
	}
	var out []SkillSourceConfig
	if err := b.callInto(ctx, MethodSkillSourcesSet, payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SkillSync projects the canonical skills onto the isolated accounts and
// reports the state of every account.
func (b *rpcBase) SkillSync(ctx context.Context, params SkillSyncParams) ([]SkillSyncAccountStatus, error) {
	var out []SkillSyncAccountStatus
	if err := b.callInto(ctx, MethodSkillSync, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CapabilityBindingsGet returns the four layers of scope overrides.
func (b *rpcBase) CapabilityBindingsGet(ctx context.Context) (CapabilityBindings, error) {
	var out CapabilityBindings
	return out, b.callInto(ctx, MethodCapabilityBindingsGet, nil, &out)
}

// CapabilityBindingsSet replaces the four layers of scope overrides and returns
// what the daemon stores.
func (b *rpcBase) CapabilityBindingsSet(ctx context.Context, bindings CapabilityBindings) (CapabilityBindings, error) {
	var out CapabilityBindings
	return out, b.callInto(ctx, MethodCapabilityBindingsSet, bindings, &out)
}

// validateImportSources refuses an import that names no location or a location
// without a path, because the daemon resolves no home directory on its own.
func validateImportSources(sources []CapabilityImportSource) error {
	if len(sources) == 0 {
		return fmt.Errorf("%w: at least one import source is required", ErrInvalidConfig)
	}
	for i, source := range sources {
		if strings.TrimSpace(source.Path) == "" {
			return fmt.Errorf("%w: import source %d needs a path", ErrInvalidConfig, i)
		}
	}
	return nil
}

// CapabilityImportPreview reads the foreign MCP and skill locations and reports
// what an import would store, with every secret masked.
func (b *rpcBase) CapabilityImportPreview(ctx context.Context, params CapabilityImportPreviewParams) (CapabilityImportPreviewResult, error) {
	if err := validateImportSources(params.Sources); err != nil {
		return CapabilityImportPreviewResult{}, err
	}
	var out CapabilityImportPreviewResult
	return out, b.callInto(ctx, MethodCapabilityImportPreview, params, &out)
}

// CapabilityImportApply imports the selected candidates of the same locations
// the preview scanned, resolving a collision with the strategy the caller
// chose.
func (b *rpcBase) CapabilityImportApply(ctx context.Context, params CapabilityImportApplyParams) (CapabilityImportApplyResult, error) {
	if err := validateImportSources(params.Sources); err != nil {
		return CapabilityImportApplyResult{}, err
	}
	if strategy := strings.TrimSpace(params.OnConflict); strategy != "" {
		switch strategy {
		case CapabilityImportSkip, CapabilityImportRename, CapabilityImportOverwrite:
		default:
			return CapabilityImportApplyResult{}, fmt.Errorf("%w: unknown conflict strategy %q", ErrInvalidConfig, strategy)
		}
	}
	var out CapabilityImportApplyResult
	return out, b.callInto(ctx, MethodCapabilityImportApply, params, &out)
}
