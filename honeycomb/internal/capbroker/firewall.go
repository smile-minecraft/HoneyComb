package capbroker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultSessionTTL is the lifetime of a freshly issued session token.
const DefaultSessionTTL = 30 * time.Minute

// tokenPrefix marks broker-issued session tokens.
const tokenPrefix = "hcs_"

// Audit event kinds emitted by the firewall.
const (
	// EventKindPolicyDenied reports a tools/call the firewall refused.
	EventKindPolicyDenied = "mcp.policy_denied"
	// EventKindTokenRejected reports a request whose session token was unusable.
	EventKindTokenRejected = "mcp.token_rejected"
	// EventKindUpstreamError reports an upstream that could not list its tools.
	EventKindUpstreamError = "mcp.upstream_error"
)

// BuiltinServer is the provenance name used for broker-owned tools.
const BuiltinServer = "honeycomb"

// toolSeparator joins a server name and an upstream tool name in the exposed
// tool name, for example "context7__resolve-library-id".
const toolSeparator = "__"

// Errors reported by the session registry and the firewall.
var (
	// ErrTokenInvalid is returned for a token the registry never issued.
	ErrTokenInvalid = errors.New("capbroker: session token is invalid")
	// ErrTokenExpired is returned for a token past its expiry.
	ErrTokenExpired = errors.New("capbroker: session token expired")
	// ErrTokenRevoked is returned for a token that was revoked.
	ErrTokenRevoked = errors.New("capbroker: session token revoked")
	// ErrPolicyDenied is the sentinel wrapped by every PolicyError.
	ErrPolicyDenied = errors.New("capbroker: policy denied")
	// ErrUnknownTool is returned when a tool name resolves to nothing.
	ErrUnknownTool = errors.New("capbroker: unknown tool")
	// ErrSessionInvalid is returned when a session context is unusable.
	ErrSessionInvalid = errors.New("capbroker: invalid session context")
)

// SessionContext is the broker-side identity of one agent session. It is the
// only source of truth for actor, project, and work binding: arguments an agent
// sends are always overwritten with these values.
type SessionContext struct {
	Token      string    `json:"-"`
	ExpiresAt  time.Time `json:"expiresAt"`
	DomainID   string    `json:"domainId,omitempty"`
	ProjectID  string    `json:"projectId,omitempty"`
	WorkID     string    `json:"workId,omitempty"`
	Actor      string    `json:"actor,omitempty"`
	Role       string    `json:"role"`
	ScopePaths []string  `json:"scopePaths,omitempty"`
	// ToolExposure selects how the broker lists this session's upstream tools.
	// An empty value means ExposureAuto, which defers them once the session can
	// see more than DeferredThreshold of them.
	ToolExposure string `json:"toolExposure,omitempty"`
	// DeferredThreshold overrides how many upstream tools a session may see
	// before they are deferred. A non-positive value means
	// DefaultDeferredThreshold.
	DeferredThreshold int `json:"deferredThreshold,omitempty"`
	// CallerScope is the scope of the caller that issued this session. It is
	// empty when the issuing path did not declare one; the ade_* tool surface is
	// served only to a session whose role is the lead agent and whose caller
	// scope, when it is declared, is local-lead-agent.
	CallerScope protocol.CallerScope `json:"callerScope,omitempty"`
}

// Validate reports whether the session context is structurally usable.
func (s SessionContext) Validate() error {
	if strings.TrimSpace(s.Actor) == "" {
		return fmt.Errorf("%w: actor is required", ErrSessionInvalid)
	}
	if strings.TrimSpace(s.Role) == "" {
		return fmt.Errorf("%w: role is required", ErrSessionInvalid)
	}
	if err := protocol.ValidateRunRole(s.Role); err != nil {
		return fmt.Errorf("%w: %v", ErrSessionInvalid, err)
	}
	if err := protocol.ValidateMCPExposure(strings.TrimSpace(s.ToolExposure)); err != nil {
		return fmt.Errorf("%w: toolExposure %v", ErrSessionInvalid, err)
	}
	if s.DeferredThreshold < 0 {
		return fmt.Errorf("%w: deferredThreshold must not be negative (got %d)", ErrSessionInvalid, s.DeferredThreshold)
	}
	return nil
}

// IsReadOnlyRole reports whether a role may never run a tool with write side
// effects. L1 bots and L3 reviewers are read-only by construction. The GenUI
// presentation tools (see IsPresentationTool) are registered with ReadOnly set,
// so this gate never blocks them; the presentation role matrix in ui_tools.go
// decides what a bot or reviewer may actually present.
func IsReadOnlyRole(role string) bool {
	switch role {
	case protocol.RunRoleBot, protocol.RunRoleReviewer:
		return true
	default:
		return false
	}
}

// --- session registry ----------------------------------------------------

type sessionRecord struct {
	tokenHash string
	ctx       SessionContext
	issuedAt  time.Time
}

// SessionRegistry issues, validates, and revokes short-lived session tokens.
// Tokens are indexed strictly by their SHA-256 hex digest so revoked entries
// never retain plaintext tokens and expired entries are pruned automatically.
type SessionRegistry struct {
	mu       sync.RWMutex
	sessions map[string]*sessionRecord
	revoked  map[string]time.Time
	ttl      time.Duration
	now      func() time.Time
	entropy  io.Reader
}

// SessionOption customizes a SessionRegistry.
type SessionOption func(*SessionRegistry)

// WithSessionTTL sets the default lifetime applied to issued tokens.
func WithSessionTTL(ttl time.Duration) SessionOption {
	return func(r *SessionRegistry) { r.ttl = ttl }
}

// WithSessionClock overrides the clock used for expiry and revocation.
func WithSessionClock(now func() time.Time) SessionOption {
	return func(r *SessionRegistry) {
		if now != nil {
			r.now = now
		}
	}
}

// WithSessionEntropy overrides the randomness source used for token bytes.
func WithSessionEntropy(r io.Reader) SessionOption {
	return func(reg *SessionRegistry) {
		if r != nil {
			reg.entropy = r
		}
	}
}

// NewSessionRegistry builds an empty registry.
func NewSessionRegistry(opts ...SessionOption) *SessionRegistry {
	r := &SessionRegistry{
		sessions: make(map[string]*sessionRecord),
		revoked:  make(map[string]time.Time),
		ttl:      DefaultSessionTTL,
		now:      time.Now,
		entropy:  rand.Reader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.ttl <= 0 {
		r.ttl = DefaultSessionTTL
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.entropy == nil {
		r.entropy = rand.Reader
	}
	return r
}

// Issue mints a session token and stamps its expiry. A caller-supplied Token is
// rejected when it collides with an existing session.
func (r *SessionRegistry) Issue(sess SessionContext) (SessionContext, error) {
	if err := sess.Validate(); err != nil {
		return SessionContext{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneLocked(now)
	out := sess
	if out.Token == "" {
		token, err := r.newTokenLocked()
		if err != nil {
			return SessionContext{}, err
		}
		out.Token = token
	}
	digest := digestToken(out.Token)
	if _, dup := r.sessions[digest]; dup {
		return SessionContext{}, errors.New("capbroker: session token already issued")
	}
	if _, rev := r.revoked[digest]; rev {
		return SessionContext{}, errors.New("capbroker: session token was revoked")
	}
	if out.ExpiresAt.IsZero() {
		out.ExpiresAt = now.Add(r.ttl)
	}
	if !out.ExpiresAt.After(now) {
		return SessionContext{}, errors.New("capbroker: session expiry must be in the future")
	}
	out.ScopePaths = append([]string(nil), sess.ScopePaths...)
	r.sessions[digest] = &sessionRecord{tokenHash: digest, ctx: out, issuedAt: now}
	return out, nil
}

// Validate resolves a token to its session context in O(1) via its SHA-256
// digest, comparing the stored digest with crypto/subtle.
func (r *SessionRegistry) Validate(token string) (SessionContext, error) {
	if token == "" {
		return SessionContext{}, ErrTokenInvalid
	}
	digest := digestToken(token)
	given := []byte(digest)

	r.mu.RLock()
	defer r.mu.RUnlock()

	now := r.now()
	if exp, ok := r.revoked[digest]; ok && now.Before(exp) {
		return SessionContext{}, ErrTokenRevoked
	}
	rec, ok := r.sessions[digest]
	if !ok {
		return SessionContext{}, ErrTokenInvalid
	}
	if subtle.ConstantTimeCompare([]byte(rec.tokenHash), given) != 1 {
		return SessionContext{}, ErrTokenInvalid
	}
	if !now.Before(rec.ctx.ExpiresAt) {
		return SessionContext{}, ErrTokenExpired
	}
	out := rec.ctx
	out.ScopePaths = append([]string(nil), rec.ctx.ScopePaths...)
	return out, nil
}

// Revoke invalidates a token immediately without retaining the plaintext token.
// Revoking twice is not an error.
func (r *SessionRegistry) Revoke(token string) error {
	if token == "" {
		return ErrTokenInvalid
	}
	digest := digestToken(token)
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.pruneLocked(now)
	if rec, ok := r.sessions[digest]; ok {
		delete(r.sessions, digest)
		r.revoked[digest] = rec.ctx.ExpiresAt
		return nil
	}
	if exp, ok := r.revoked[digest]; ok && now.Before(exp) {
		return nil
	}
	return ErrTokenInvalid
}

// Len reports how many unexpired sessions the registry currently holds.
func (r *SessionRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := r.now()
	live := 0
	for _, rec := range r.sessions {
		if now.Before(rec.ctx.ExpiresAt) {
			live++
		}
	}
	return live
}

// Prune drops expired session and revocation records immediately.
func (r *SessionRegistry) Prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now())
}

// digests returns the token digest of every unexpired session, so a caller that
// keeps per-session state can drop the state of sessions that are gone.
func (r *SessionRegistry) digests() map[string]struct{} {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := r.now()
	out := make(map[string]struct{}, len(r.sessions))
	for digest, rec := range r.sessions {
		if now.Before(rec.ctx.ExpiresAt) {
			out[digest] = struct{}{}
		}
	}
	return out
}

func (r *SessionRegistry) pruneLocked(now time.Time) {
	for digest, rec := range r.sessions {
		if !now.Before(rec.ctx.ExpiresAt) {
			delete(r.sessions, digest)
		}
	}
	for digest, exp := range r.revoked {
		if !now.Before(exp) {
			delete(r.revoked, digest)
		}
	}
}

func digestToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (r *SessionRegistry) newTokenLocked() (string, error) {
	buf := make([]byte, 32)
	if _, err := io.ReadFull(r.entropy, buf); err != nil {
		return "", fmt.Errorf("capbroker: generate session token: %w", err)
	}
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(buf)
	if _, dup := r.sessions[token]; dup {
		return "", errors.New("capbroker: generated duplicate session token")
	}
	if _, dup := r.revoked[token]; dup {
		return "", errors.New("capbroker: generated revoked session token")
	}
	return token, nil
}

// --- policy errors -------------------------------------------------------

// PolicyError is the protocol-level refusal returned by the firewall. It wraps
// ErrPolicyDenied and names the blocked tool, server, role, and reason.
type PolicyError struct {
	Tool   string
	Server string
	Role   string
	Reason string
}

// Error implements the error interface.
func (e *PolicyError) Error() string {
	return fmt.Sprintf("capbroker: policy denied tool %q (role %s, server %s): %s",
		e.Tool, e.Role, e.Server, e.Reason)
}

// Unwrap exposes the ErrPolicyDenied sentinel.
func (e *PolicyError) Unwrap() error { return ErrPolicyDenied }

// --- builtin tools -------------------------------------------------------

// BuiltinHandler runs a broker-owned tool with firewall-bound arguments.
type BuiltinHandler func(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error)

// BuiltinTool describes a tool the broker owns rather than proxies.
type BuiltinTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	ReadOnly    bool
	BindContext bool
}

// defaultBuiltins returns the HoneyComb HiveWork tools every session sees,
// subject to the read-only firewall.
func defaultBuiltins() []BuiltinTool {
	return []BuiltinTool{
		{
			Name:        "hivework_work_get",
			Description: "Read one work item with its acceptance criteria and evidence.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"work_id":{"type":"string"}},"required":["work_id"]}`),
		},
		{
			Name:        "hivework_work_list",
			Description: "List work items bound to the caller project.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"}}}`),
		},
		{
			Name:        "hivework_knowledge_search",
			Description: "Search decisions, pitfalls, and reference notes by scope path.",
			ReadOnly:    true,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		},
		{
			Name:        "hivework_work_update",
			Description: "Update the status, owner, or handoff of a work item.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"},"handoff":{"type":"string"}}}`),
		},
		{
			Name:        "hivework_work_complete",
			Description: "Close a work item with its resolution and completed commit.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"resolution":{"type":"string"}},"required":["resolution"]}`),
		},
		{
			Name:        "hivework_evidence_add",
			Description: "Attach verification evidence to a work item.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"summary":{"type":"string"}},"required":["kind","summary"]}`),
		},
		{
			Name:        "hivework_ruling_record",
			Description: "Record a local design ruling made during implementation.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"category":{"type":"string"},"summary":{"type":"string"}},"required":["category","summary"]}`),
		},
		{
			Name:        "hivework_signal_note",
			Description: "Record a pitfall or insight for future runs.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"summary":{"type":"string"}},"required":["kind","summary"]}`),
		},
		{
			Name:        "hivework_handoff_write",
			Description: "Write a handoff note for the next session on a work item.",
			ReadOnly:    false,
			BindContext: true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`),
		},
	}
}

// --- firewall ------------------------------------------------------------

// ExposedTool is a tool as one session sees it, including the annotations the
// firewall derived for it.
type ExposedTool struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	InputSchema json.RawMessage   `json:"inputSchema,omitempty"`
	Annotations exposedAnnotation `json:"annotations"`
}

// exposedAnnotation is the wire shape of the MCP tool annotations.
type exposedAnnotation struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
}

// Firewall enforces per-session capability policy at the protocol layer and
// routes allowed calls to the shared pool.
type Firewall struct {
	registry *SessionRegistry
	pool     *Pool
	sinks    []protocol.EventSink

	mu       sync.RWMutex
	builtins []BuiltinTool
	handlers map[string]BuiltinHandler

	// deferred holds the tools each session unlocked with honeycomb_tool_search
	// and the hook that announces a change to them.
	deferred *deferredState

	// hiveWork is the adapter that serves the broker-owned hivework_* tools from
	// a real HiveWork engine. It is nil unless the host opted in with
	// WithHiveWorkEngine, which keeps the stub tool surface the broker ships by
	// default untouched.
	hiveWork *HiveWorkAdapter

	// limit bounds the byte size of the results this firewall returns and
	// spills oversized output to disk. It is nil unless WithMaxToolResultBytes
	// configured it, which keeps the default call path byte-for-byte unchanged.
	limit *toolResultLimit

	denies atomic.Int64
	seq    atomic.Int64
	ids    atomic.Uint64
	now    func() time.Time
}

// FirewallOption customizes a Firewall.
type FirewallOption func(*Firewall)

// WithEventSinks attaches audit event sinks. Every policy decision is emitted
// to each sink.
func WithEventSinks(sinks ...protocol.EventSink) FirewallOption {
	return func(f *Firewall) {
		for _, sink := range sinks {
			if sink != nil {
				f.sinks = append(f.sinks, sink)
			}
		}
	}
}

// WithSessionRegistry attaches a pre-populated session registry.
func WithSessionRegistry(reg *SessionRegistry) FirewallOption {
	return func(f *Firewall) {
		if reg != nil {
			f.registry = reg
		}
	}
}

// WithBuiltin registers a broker-owned tool and its handler. A tool with the
// same name replaces the default registration.
func WithBuiltin(tool BuiltinTool, handler BuiltinHandler) FirewallOption {
	return func(f *Firewall) {
		f.builtins = append(f.builtins, tool)
		if handler != nil {
			if f.handlers == nil {
				f.handlers = make(map[string]BuiltinHandler)
			}
			f.handlers[tool.Name] = handler
		}
	}
}

// WithFirewallClock overrides the clock used for audit event timestamps.
func WithFirewallClock(now func() time.Time) FirewallOption {
	return func(f *Firewall) {
		if now != nil {
			f.now = now
		}
	}
}

// NewFirewall builds a firewall over the shared pool. A nil pool is allowed and
// simply means the broker exposes no upstream servers.
func NewFirewall(pool *Pool, opts ...FirewallOption) (*Firewall, error) {
	f := &Firewall{
		pool:     pool,
		handlers: make(map[string]BuiltinHandler),
		deferred: newDeferredState(),
		now:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	if f.registry == nil {
		f.registry = NewSessionRegistry()
	}
	if f.now == nil {
		f.now = time.Now
	}
	merged := make([]BuiltinTool, 0, len(f.builtins)+16)
	index := make(map[string]int, len(f.builtins)+16)
	for _, tool := range append(defaultBuiltins(), f.builtins...) {
		if strings.TrimSpace(tool.Name) == "" {
			return nil, errors.New("capbroker: builtin tool name is required")
		}
		if i, dup := index[tool.Name]; dup {
			merged[i] = tool
			continue
		}
		index[tool.Name] = len(merged)
		merged = append(merged, tool)
	}
	f.builtins = merged
	if f.hiveWork != nil {
		if err := f.RegisterHiveWorkAdapter(f.hiveWork); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// Registry returns the session registry the firewall validates tokens with.
func (f *Firewall) Registry() *SessionRegistry { return f.registry }

// Pool returns the shared upstream pool.
func (f *Firewall) Pool() *Pool { return f.pool }

// IssueSession mints a short-lived session token for a session context.
func (f *Firewall) IssueSession(sess SessionContext) (SessionContext, error) {
	return f.registry.Issue(sess)
}

// ValidateToken resolves a token to its session context.
func (f *Firewall) ValidateToken(token string) (SessionContext, error) {
	return f.registry.Validate(token)
}

// RevokeSession invalidates a session token immediately and drops everything
// the session unlocked with honeycomb_tool_search.
func (f *Firewall) RevokeSession(token string) error {
	err := f.registry.Revoke(token)
	f.deferred.forget(digestToken(token))
	return err
}

// Prune drops expired session records and the deferred-tool state of every
// session that is gone.
func (f *Firewall) Prune() {
	f.registry.Prune()
	f.deferred.retain(f.registry.digests())
}

// UnlockedTools lists the tools a session token unlocked with
// honeycomb_tool_search, in name order.
func (f *Firewall) UnlockedTools(token string) []string {
	if token == "" {
		return nil
	}
	set := f.deferred.tools(digestToken(token))
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// PolicyDenies reports how many tools/call requests the firewall refused.
func (f *Firewall) PolicyDenies() int64 { return f.denies.Load() }

// RegisterBuiltin installs or replaces a broker-owned tool.
func (f *Firewall) RegisterBuiltin(tool BuiltinTool, handler BuiltinHandler) error {
	if strings.TrimSpace(tool.Name) == "" {
		return errors.New("capbroker: builtin tool name is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.builtins {
		if f.builtins[i].Name == tool.Name {
			f.builtins[i] = tool
			if handler != nil {
				f.handlers[tool.Name] = handler
			}
			return nil
		}
	}
	f.builtins = append(f.builtins, tool)
	if handler != nil {
		f.handlers[tool.Name] = handler
	}
	return nil
}

// RegisterHiveWorkAdapter installs the whole broker-owned hivework_* surface
// on the firewall and connects it to a real HiveWork engine.
//
// The adapter carries the read and write core plus the two Lead planning tools
// LeadHiveWorkTools names explicitly, hivework_work_create and
// hivework_work_ready, so a Lead surface never depends on the adapter's own
// ordering. Every tool keeps its ReadOnly flag, which is what keeps the write
// tools out of a read-only role's catalog and behind the firewall's policy
// denial when it tries to call one anyway.
func (f *Firewall) RegisterHiveWorkAdapter(adapter *HiveWorkAdapter) error {
	if adapter == nil {
		return errors.New("capbroker: hivework adapter is required")
	}
	handlers := adapter.Handlers()
	installed := make(map[string]bool, len(handlers))
	install := func(tool BuiltinTool) error {
		if installed[tool.Name] {
			return nil
		}
		installed[tool.Name] = true
		return f.RegisterBuiltin(tool, handlers[tool.Name])
	}
	for _, tool := range adapter.Tools() {
		if err := install(tool); err != nil {
			return err
		}
	}
	for _, tool := range LeadHiveWorkTools() {
		if err := install(tool); err != nil {
			return err
		}
	}
	return nil
}

// WithHiveWorkEngine attaches the HiveWork adapter that serves the broker-owned
// hivework_* tools from eng. A firewall built without it keeps the stub tool
// descriptions the broker ships and answers every hivework_* call with
// ErrUnknownTool, so a host that owns a HiveWork engine opts in explicitly.
func WithHiveWorkEngine(eng engine.Engine) FirewallOption {
	return func(f *Firewall) {
		f.hiveWork = NewHiveWorkHandlers(eng)
	}
}

// ListTools returns the tools a session may see. Write tools are absent for
// read-only roles, and tools of servers outside the session scope never appear.
// Under deferred exposure only the broker's own tools, the tools of eagerly
// exposed servers, and the tools the session unlocked with
// honeycomb_tool_search appear.
func (f *Firewall) ListTools(ctx context.Context, sess SessionContext) ([]ExposedTool, error) {
	if err := sess.Validate(); err != nil {
		return nil, err
	}
	builtins, upstream, deferredServer := f.catalog(ctx, sess)
	// The ade_* surface is deferred on top of the exposure mode of the session:
	// it is not in the tool list of a lead agent until honeycomb_tool_search
	// unlocked it, so the agent meets it by looking for it and not by accident.
	unlocked := f.deferred.tools(sessionDigest(sess))
	exposed := make([]ExposedTool, 0, len(builtins)+len(upstream))
	for _, tool := range builtins {
		if IsADETool(tool.Name) {
			if _, ok := unlocked[tool.Name]; !ok {
				continue
			}
		}
		exposed = append(exposed, tool)
	}
	if !f.deferredExposure(sess, len(upstream), deferredServer) {
		for _, entry := range upstream {
			exposed = append(exposed, entry.tool)
		}
		return exposed, nil
	}
	for _, entry := range upstream {
		if entry.eager {
			exposed = append(exposed, entry.tool)
			continue
		}
		if _, ok := unlocked[entry.tool.Name]; ok {
			exposed = append(exposed, entry.tool)
		}
	}
	return exposed, nil
}

// CallTool enforces the protocol-level firewall and dispatches an allowed call.
func (f *Firewall) CallTool(ctx context.Context, sess SessionContext, name string, args map[string]any) (ToolResult, error) {
	if err := sess.Validate(); err != nil {
		return ToolResult{}, err
	}
	target, found := f.lookup(ctx, sess, name)
	if !found {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, name)
	}
	if target.denyReason != "" {
		if target.denyPolicy {
			f.recordDeny(ctx, sess, name, target, target.denyReason)
			return ToolResult{}, &PolicyError{
				Tool:   name,
				Server: target.server,
				Role:   sess.Role,
				Reason: target.denyReason,
			}
		}
		return ToolResult{}, fmt.Errorf("%w: %s: %s", ErrUpstreamDown, target.server, target.denyReason)
	}
	callArgs := args
	if callArgs == nil {
		callArgs = make(map[string]any)
	}
	if target.bindContext {
		callArgs = bindSessionContext(sess, callArgs)
	}
	if target.builtin {
		if target.handler == nil {
			return ToolResult{}, fmt.Errorf("%w: %s has no handler in this broker", ErrUnknownTool, name)
		}
		handlerCtx := withDenyRecorder(ctx)
		result, err := target.handler(handlerCtx, sess, callArgs)
		if err != nil {
			// A handler that refuses the call is a policy decision, so the deny
			// is counted and audited here unless the handler already recorded
			// it on its own way out.
			var policyErr *PolicyError
			if errors.As(err, &policyErr) && !denyRecorded(handlerCtx) {
				f.recordDeny(ctx, sess, name, target, policyErr.Reason)
			}
			return ToolResult{}, err
		}
		return f.limitToolResult(name, target.tool, result), nil
	}
	result, err := f.pool.CallTool(ctx, target.server, target.tool, callArgs)
	if err != nil {
		return ToolResult{}, err
	}
	return f.limitToolResult(name, target.tool, result), nil
}

// splitExposedName resolves an exposed tool name back to its server and
// upstream tool name. The longest matching server prefix wins so that a server
// whose own name contains the separator still resolves correctly.
func (f *Firewall) splitExposedName(name string) (server, tool string, ok bool) {
	if f.pool == nil {
		return "", "", false
	}
	best := ""
	for _, candidate := range f.pool.Names() {
		if !strings.HasPrefix(name, candidate+toolSeparator) {
			continue
		}
		if len(candidate) > len(best) {
			best = candidate
		}
	}
	if best == "" {
		return "", "", false
	}
	tool = strings.TrimPrefix(name, best+toolSeparator)
	if tool == "" {
		return "", "", false
	}
	return best, tool, true
}

// callTarget is the resolution of a requested tool name for one session.
type callTarget struct {
	server      string
	tool        string
	readOnly    bool
	bindContext bool
	builtin     bool
	handler     BuiltinHandler
	denyPolicy  bool
	denyReason  string
}

// lookup resolves a requested tool name, recording why a known tool is refused.
func (f *Firewall) lookup(ctx context.Context, sess SessionContext, name string) (callTarget, bool) {
	if tool, handler, ok := f.builtin(name); ok {
		target := callTarget{
			server:      BuiltinServer,
			tool:        tool.Name,
			readOnly:    tool.ReadOnly,
			bindContext: tool.BindContext || strings.HasPrefix(tool.Name, "hivework_"),
			builtin:     true,
			handler:     handler,
		}
		// A read-only role may not call a builtin that writes state. The GenUI
		// presentation tools carry ReadOnly, so they pass this gate and are
		// limited by the presentation role matrix in ui_tools.go instead.
		if IsReadOnlyRole(sess.Role) && !tool.ReadOnly {
			target.denyPolicy = true
			target.denyReason = fmt.Sprintf("role %q is read-only and tool %q writes state", sess.Role, name)
		}
		return target, true
	}
	server, toolName, ok := f.splitExposedName(name)
	if !ok {
		return callTarget{}, false
	}
	spec, exists := f.pool.Spec(server)
	if !exists {
		return callTarget{}, false
	}
	target := callTarget{server: server, tool: toolName}
	if !specVisible(spec, sess) {
		target.denyPolicy = true
		target.denyReason = fmt.Sprintf("server %q is outside the scope of this session", server)
		return target, true
	}
	tools, err := f.pool.ListTools(ctx, server)
	if err != nil {
		target.denyReason = err.Error()
		return target, true
	}
	for _, tool := range tools {
		if tool.Name != toolName {
			continue
		}
		target.readOnly = classifyReadOnly(spec, tool)
		target.bindContext = tool.BindContext
		if IsReadOnlyRole(sess.Role) && !target.readOnly {
			target.denyPolicy = true
			target.denyReason = fmt.Sprintf("role %q is read-only and tool %q writes state", sess.Role, name)
		}
		return target, true
	}
	return callTarget{}, false
}

func (f *Firewall) builtinTools() []BuiltinTool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]BuiltinTool(nil), f.builtins...)
}

func (f *Firewall) builtin(name string) (BuiltinTool, BuiltinHandler, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, tool := range f.builtins {
		if tool.Name == name {
			return tool, f.handlers[name], true
		}
	}
	return BuiltinTool{}, nil, false
}

// denyRecorder marks that the refusal of one tools/call is already counted, so
// a handler that records its own deny is not counted a second time when its
// *PolicyError reaches CallTool.
type denyRecorder struct{ recorded atomic.Bool }

// denyRecorderKey carries the marker of one call in its context.
type denyRecorderKey struct{}

// withDenyRecorder returns ctx with the deny marker of the call it belongs to. A
// call nested inside another one shares the marker of its caller, so one
// top-level request is denied at most once.
func withDenyRecorder(ctx context.Context) context.Context {
	if _, ok := ctx.Value(denyRecorderKey{}).(*denyRecorder); ok {
		return ctx
	}
	return context.WithValue(ctx, denyRecorderKey{}, &denyRecorder{})
}

// markDenyRecorded notes that the refusal of the current call is already counted.
func markDenyRecorded(ctx context.Context) {
	if recorder, ok := ctx.Value(denyRecorderKey{}).(*denyRecorder); ok {
		recorder.recorded.Store(true)
	}
}

// denyRecorded reports whether the refusal of the current call is already counted.
func denyRecorded(ctx context.Context) bool {
	recorder, ok := ctx.Value(denyRecorderKey{}).(*denyRecorder)
	return ok && recorder.recorded.Load()
}

// recordDeny increments the deny counter and emits the audit event.
func (f *Firewall) recordDeny(ctx context.Context, sess SessionContext, name string, target callTarget, reason string) {
	markDenyRecorded(ctx)
	denies := f.denies.Add(1)
	payload := map[string]any{
		"tool":     name,
		"server":   target.server,
		"role":     sess.Role,
		"readOnly": target.readOnly,
		"denies":   denies,
		"reason":   reason,
	}
	if target.tool != name {
		payload["upstreamTool"] = target.tool
	}
	f.emit(ctx, sess, EventKindPolicyDenied, payload)
}

// emitTokenRejected records an unusable session token on the audit stream. The
// raw token is never part of the event.
func (f *Firewall) emitTokenRejected(ctx context.Context, err error) {
	f.emit(ctx, SessionContext{}, EventKindTokenRejected, map[string]any{
		"error": err.Error(),
	})
}

// emit publishes one audit event to every configured sink.
func (f *Firewall) emit(ctx context.Context, sess SessionContext, kind string, payload map[string]any) {
	if len(f.sinks) == 0 {
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		body = json.RawMessage("{}")
	}
	seq := f.seq.Add(1)
	event := protocol.Event{
		Seq:       seq,
		EventID:   f.newEventID(seq),
		DomainID:  sess.DomainID,
		ProjectID: sess.ProjectID,
		WorkID:    sess.WorkID,
		SessionID: sessionFingerprint(sess.Token),
		Kind:      kind,
		Actor:     sess.Actor,
		Payload:   body,
		CreatedAt: f.now(),
	}
	for _, sink := range f.sinks {
		_ = sink.EmitEvent(ctx, event)
	}
}

func (f *Firewall) newEventID(seq int64) string {
	buf := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, buf); err == nil {
		return "evt-" + hex.EncodeToString(buf)
	}
	return fmt.Sprintf("evt-%d-%d", seq, f.ids.Add(1))
}

// sessionFingerprint derives a stable, non-reversible session id from a token so
// audit events can correlate a session without leaking the token itself.
func sessionFingerprint(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return "sf-" + hex.EncodeToString(sum[:6])
}

// specVisible reports whether a server scope list admits the session. Every
// listed scope must match; an empty list admits every session.
func specVisible(spec protocol.MCPServerSpec, sess SessionContext) bool {
	for _, scope := range spec.Scopes {
		key, value, ok := strings.Cut(scope, ":")
		if !ok {
			return false
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case scopeDomain:
			if sess.DomainID != value {
				return false
			}
		case scopeProject:
			if sess.ProjectID != value {
				return false
			}
		case scopeWork:
			if sess.WorkID != value {
				return false
			}
		case scopeActor:
			if sess.Actor != value {
				return false
			}
		case scopeRole:
			if sess.Role != value {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// classifyReadOnly decides whether a tool may write. Only explicit upstream
// annotations or an operator-declared read-only server spec allow a tool for
// read-only roles; tool-name heuristics are never trusted to grant access.
func classifyReadOnly(spec protocol.MCPServerSpec, tool ToolDescriptor) bool {
	if tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint {
		return false
	}
	if tool.Annotations.ReadOnlyHint != nil {
		return *tool.Annotations.ReadOnlyHint
	}
	return spec.ReadOnly
}

func exposedName(server, tool string) string {
	return server + toolSeparator + tool
}

func exposedTool(name, description string, schema json.RawMessage, readOnly bool) ExposedTool {
	return ExposedTool{
		Name:        name,
		Description: description,
		InputSchema: schema,
		Annotations: exposedAnnotation{ReadOnlyHint: readOnly, DestructiveHint: !readOnly},
	}
}

// bindSessionContext overwrites the identity arguments with the broker-side
// session identity. A value the agent forged is discarded, and an identity the
// session does not carry is removed rather than passed through.
func bindSessionContext(sess SessionContext, args map[string]any) map[string]any {
	bound := make(map[string]any, len(args)+4)
	for key, value := range args {
		bound[key] = value
	}
	bound["actor"] = sess.Actor
	setOrDelete(bound, "domain_id", sess.DomainID)
	setOrDelete(bound, "project_id", sess.ProjectID)
	setOrDelete(bound, "work_id", sess.WorkID)
	return bound
}

func setOrDelete(m map[string]any, key, value string) {
	if value == "" {
		delete(m, key)
		return
	}
	m[key] = value
}
