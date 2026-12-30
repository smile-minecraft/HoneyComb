package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors reported by the connection pool.
var (
	// ErrUnknownServer is returned for a server name the pool does not manage.
	ErrUnknownServer = errors.New("capbroker: unknown mcp server")
	// ErrPoolClosed is returned once Close has been called.
	ErrPoolClosed = errors.New("capbroker: pool closed")
	// ErrUpstreamDown is returned when an upstream cannot be reached or relaunched.
	ErrUpstreamDown = errors.New("capbroker: upstream unavailable")
	// ErrNoLauncher is returned when a spec must be launched but no Launcher is set.
	ErrNoLauncher = errors.New("capbroker: no upstream launcher configured")
)

// ToolAnnotations mirrors the MCP tool hints that drive the capability firewall.
type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool `json:"idempotentHint,omitempty"`
}

// ToolDescriptor describes one tool exposed by an upstream MCP server.
// BindContext is a HoneyComb extension: when set, the broker overwrites the
// actor, project_id, and work_id arguments with the session identity before
// dispatching the call.
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations ToolAnnotations `json:"annotations,omitempty"`
	BindContext bool            `json:"bindContext,omitempty"`
}

// ToolContent is one content block of a tool result.
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ToolResult is the outcome of an upstream or broker-owned tool call.
type ToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// TextResult builds a result with a single text content block.
func TextResult(text string) ToolResult {
	return ToolResult{Content: []ToolContent{{Type: "text", Text: text}}}
}

// ErrorResult builds a tool-level failure that is reported to the caller
// without marking the upstream connection as unhealthy.
func ErrorResult(text string) ToolResult {
	return ToolResult{Content: []ToolContent{{Type: "text", Text: text}}, IsError: true}
}

// Upstream is one live connection to an MCP server.
//
// CallTool must return an error only for transport or protocol failures. A tool
// that ran and failed reports the failure through ToolResult.IsError so that
// the pool never drops a healthy connection because of a tool-level error.
type Upstream interface {
	ListTools(ctx context.Context) ([]ToolDescriptor, error)
	CallTool(ctx context.Context, name string, args map[string]any) (ToolResult, error)
	Ping(ctx context.Context) error
	Close() error
}

// Launcher opens a new upstream connection for a server spec. Tests inject a
// mock launcher so no external Node or Python process is ever started.
type Launcher func(ctx context.Context, spec protocol.MCPServerSpec) (Upstream, error)

// Pool tuning defaults.
const (
	defaultBaseBackoff  = 50 * time.Millisecond
	defaultMaxBackoff   = 2 * time.Second
	defaultMaxAttempts  = 3
	defaultToolCacheTTL = 30 * time.Second
)

// PoolOption customizes a Pool.
type PoolOption func(*Pool)

// WithBaseBackoff sets the first reconnect delay.
func WithBaseBackoff(d time.Duration) PoolOption {
	return func(p *Pool) { p.baseBackoff = d }
}

// WithMaxBackoff caps the exponential reconnect delay.
func WithMaxBackoff(d time.Duration) PoolOption {
	return func(p *Pool) { p.maxBackoff = d }
}

// WithMaxAttempts sets how many launches are tried per acquisition.
func WithMaxAttempts(n int) PoolOption {
	return func(p *Pool) { p.maxAttempts = n }
}

// WithToolCacheTTL sets how long a tools/list response is reused. A value of
// zero or less disables caching.
func WithToolCacheTTL(d time.Duration) PoolOption {
	return func(p *Pool) { p.toolCacheTTL = d }
}

// WithPoolClock overrides the clock used for tool cache expiry.
func WithPoolClock(now func() time.Time) PoolOption {
	return func(p *Pool) {
		if now != nil {
			p.now = now
		}
	}
}

// Pool keeps at most one shared connection per configured MCP server and
// multiplexes every session onto it.
type Pool struct {
	launcher     Launcher
	baseBackoff  time.Duration
	maxBackoff   time.Duration
	maxAttempts  int
	toolCacheTTL time.Duration
	idleTTL      time.Duration
	now          func() time.Time

	mu          sync.Mutex
	closed      bool
	entries     map[string]*poolEntry
	order       []string
	reconcileMu sync.Mutex
}

// poolEntry owns the connection state of exactly one server.
type poolEntry struct {
	name string
	spec protocol.MCPServerSpec

	mu         sync.Mutex
	conn       Upstream
	launches   int
	reconnects int
	failures   int
	dropped    bool
	healthy    bool
	retired    bool
	lastErr    error
	tools      []ToolDescriptor
	toolsAt    time.Time
	// knownTools remembers the last tool list the upstream reported. It
	// survives an idle sleep so ListTools can answer without relaunching the
	// upstream, and is cleared whenever the connection is dropped, reset or
	// retired.
	knownTools []ToolDescriptor
	// inFlight counts the requests currently running on conn and lastUsed is
	// the last moment the entry was launched or used. Both are driven by
	// p.now() so tests can inject a clock.
	inFlight int
	lastUsed time.Time
}

// HealthStatus reports the state of one pooled server.
type HealthStatus struct {
	Name        string `json:"name"`
	Healthy     bool   `json:"healthy"`
	Reconnected bool   `json:"reconnected,omitempty"`
	Launches    int    `json:"launches"`
	Reconnects  int    `json:"reconnects"`
	Failures    int    `json:"failures"`
	Error       string `json:"error,omitempty"`
}

// NewPool builds a pool over the given specs. Specs are validated and must not
// repeat a server name.
func NewPool(launcher Launcher, specs []protocol.MCPServerSpec, opts ...PoolOption) (*Pool, error) {
	p := &Pool{
		launcher:     launcher,
		baseBackoff:  defaultBaseBackoff,
		maxBackoff:   defaultMaxBackoff,
		maxAttempts:  defaultMaxAttempts,
		toolCacheTTL: defaultToolCacheTTL,
		now:          time.Now,
		entries:      make(map[string]*poolEntry, len(specs)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if p.baseBackoff <= 0 {
		p.baseBackoff = defaultBaseBackoff
	}
	if p.maxBackoff < p.baseBackoff {
		p.maxBackoff = p.baseBackoff
	}
	if p.maxAttempts < 1 {
		p.maxAttempts = 1
	}
	if err := validatePoolSpecs(specs); err != nil {
		return nil, err
	}
	for _, spec := range specs {
		p.entries[spec.Name] = &poolEntry{name: spec.Name, spec: spec, healthy: true}
		p.order = append(p.order, spec.Name)
	}
	return p, nil
}

// validatePoolSpecs checks a whole server list before a pool applies any part
// of it, so a single invalid entry never leaves the pool half reconfigured.
func validatePoolSpecs(specs []protocol.MCPServerSpec) error {
	seen := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		if err := spec.Validate(); err != nil {
			return fmt.Errorf("capbroker: pool spec %q: %w", spec.Name, err)
		}
		for _, scope := range spec.Scopes {
			if err := validateScope(scope); err != nil {
				return fmt.Errorf("capbroker: pool spec %q: scope %q: %w", spec.Name, scope, err)
			}
		}
		if _, dup := seen[spec.Name]; dup {
			return fmt.Errorf("capbroker: duplicate mcp server %q", spec.Name)
		}
		seen[spec.Name] = struct{}{}
	}
	return nil
}

// Names returns the pooled server names in declaration order.
func (p *Pool) Names() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.order...)
}

// Spec returns the spec of a pooled server.
func (p *Pool) Spec(name string) (protocol.MCPServerSpec, bool) {
	p.mu.Lock()
	entry, ok := p.entries[name]
	p.mu.Unlock()
	if !ok {
		return protocol.MCPServerSpec{}, false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.spec, true
}

// changedEntry pairs a pooled server with the spec that replaces its own.
type changedEntry struct {
	entry *poolEntry
	spec  protocol.MCPServerSpec
}

// Reconcile applies a new server list to the pool.
//
// The whole batch is validated first: when any spec is malformed, repeats a
// server name, or carries an unknown scope the pool is left untouched and the
// call fails closed. Otherwise servers that are new are added, servers whose
// spec changed have their connection closed and their entry rebuilt, servers
// that disappeared are closed and removed, and servers whose spec did not
// change keep the live upstream connection they already have, so no session
// sees an interruption for a server that was not touched.
func (p *Pool) Reconcile(specs []protocol.MCPServerSpec) error {
	if err := validatePoolSpecs(specs); err != nil {
		return err
	}
	p.reconcileMu.Lock()
	defer p.reconcileMu.Unlock()

	desired := make(map[string]protocol.MCPServerSpec, len(specs))
	order := make([]string, 0, len(specs))
	for _, spec := range specs {
		desired[spec.Name] = spec
		order = append(order, spec.Name)
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrPoolClosed
	}
	var removed []*poolEntry
	for _, name := range p.order {
		if _, keep := desired[name]; keep {
			continue
		}
		if entry := p.entries[name]; entry != nil {
			removed = append(removed, entry)
		}
		delete(p.entries, name)
	}
	var changed []changedEntry
	for _, spec := range specs {
		entry, ok := p.entries[spec.Name]
		if !ok {
			p.entries[spec.Name] = &poolEntry{name: spec.Name, spec: spec, healthy: true}
			continue
		}
		if entry.matchesSpec(spec) {
			continue
		}
		changed = append(changed, changedEntry{entry: entry, spec: spec})
	}
	p.order = order
	p.mu.Unlock()

	var errs []error
	for _, entry := range removed {
		if err := entry.retire(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", entry.name, err))
		}
	}
	for _, item := range changed {
		if err := item.entry.reset(item.spec); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", item.entry.name, err))
		}
	}
	return errors.Join(errs...)
}

// matchesSpec reports whether the entry already serves the given spec.
func (e *poolEntry) matchesSpec(spec protocol.MCPServerSpec) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return specEqual(e.spec, spec)
}

// retire marks an entry as gone from the pool and closes its connection. A
// later acquisition that still holds the old entry observes the retired flag
// instead of launching an upstream nobody would ever close.
func (e *poolEntry) retire() error {
	e.mu.Lock()
	e.retired = true
	conn := e.conn
	e.conn = nil
	e.tools = nil
	e.toolsAt = time.Time{}
	e.knownTools = nil
	e.healthy = false
	e.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Close()
}

// reset moves an entry onto a new spec, dropping the connection of the old one.
func (e *poolEntry) reset(spec protocol.MCPServerSpec) error {
	e.mu.Lock()
	conn := e.conn
	e.conn = nil
	e.spec = spec
	e.tools = nil
	e.toolsAt = time.Time{}
	e.knownTools = nil
	e.healthy = true
	e.lastErr = nil
	e.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Close()
}

// specEqual reports whether two server specs describe the same upstream.
func specEqual(a, b protocol.MCPServerSpec) bool {
	if a.Name != b.Name || a.Command != b.Command || a.URL != b.URL || a.ReadOnly != b.ReadOnly || a.Exposure != b.Exposure {
		return false
	}
	return slices.Equal(a.Args, b.Args) &&
		slices.Equal(a.Scopes, b.Scopes) &&
		maps.Equal(a.Env, b.Env) &&
		maps.Equal(a.Headers, b.Headers)
}

func (p *Pool) entry(name string) (*poolEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrPoolClosed
	}
	entry, ok := p.entries[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownServer, name)
	}
	return entry, nil
}

// Acquire returns the shared upstream connection for a server, launching it on
// first use. Ten concurrent sessions share the single returned instance.
func (p *Pool) Acquire(ctx context.Context, name string) (Upstream, error) {
	entry, err := p.entry(name)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.retired {
		return nil, fmt.Errorf("%w: %s", ErrUnknownServer, name)
	}
	if entry.conn != nil {
		return entry.conn, nil
	}
	return p.launchLocked(ctx, entry)
}

// ListTools returns the tools of one server, served from cache while the entry
// is fresh. A sleeping entry answers from the tool list it remembered before
// going to sleep, so listing tools never relaunches an idle upstream.
func (p *Pool) ListTools(ctx context.Context, name string) ([]ToolDescriptor, error) {
	entry, err := p.entry(name)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	if cached, ok := entry.cachedToolsLocked(p.toolCacheTTL, p.now()); ok {
		entry.mu.Unlock()
		return cached, nil
	}
	if entry.sleepingLocked() && len(entry.knownTools) > 0 {
		known := cloneTools(entry.knownTools)
		entry.mu.Unlock()
		return known, nil
	}
	entry.mu.Unlock()
	conn, err := p.acquireInFlight(ctx, entry)
	if err != nil {
		return nil, err
	}
	tools, err := conn.ListTools(ctx)
	entry.endUse(p.now())
	if err != nil {
		p.drop(entry, conn, err)
		return nil, fmt.Errorf("%w: %s: %v", ErrUpstreamDown, name, err)
	}
	entry.mu.Lock()
	if entry.conn == conn {
		entry.tools = tools
		entry.toolsAt = p.now()
		entry.knownTools = cloneTools(tools)
		entry.healthy = true
		entry.lastErr = nil
	}
	entry.mu.Unlock()
	return tools, nil
}

// CallTool invokes a tool on a pooled server. A transport failure drops the
// connection and retries once on a freshly launched upstream.
func (p *Pool) CallTool(ctx context.Context, server, tool string, args map[string]any) (ToolResult, error) {
	entry, err := p.entry(server)
	if err != nil {
		return ToolResult{}, err
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return ToolResult{}, err
		}
		conn, err := p.acquireInFlight(ctx, entry)
		if err != nil {
			return ToolResult{}, err
		}
		result, err := conn.CallTool(ctx, tool, args)
		entry.endUse(p.now())
		if err == nil {
			return result, nil
		}
		lastErr = err
		p.drop(entry, conn, err)
	}
	return ToolResult{}, fmt.Errorf("%w: %s: %v", ErrUpstreamDown, server, lastErr)
}

// HealthCheck pings every pooled server, relaunching any that fails, and
// returns one status per server in declaration order.
func (p *Pool) HealthCheck(ctx context.Context) []HealthStatus {
	names := p.Names()
	statuses := make([]HealthStatus, 0, len(names))
	for _, name := range names {
		entry, err := p.entry(name)
		if err != nil {
			statuses = append(statuses, HealthStatus{Name: name, Healthy: false, Error: err.Error()})
			continue
		}
		statuses = append(statuses, p.checkOne(ctx, entry))
	}
	return statuses
}

func (p *Pool) checkOne(ctx context.Context, entry *poolEntry) HealthStatus {
	reconnected := false
	conn, err := p.pingEntry(ctx, entry)
	if err != nil && conn != nil {
		p.drop(entry, conn, err)
		reconnected = true
		conn, err = p.pingEntry(ctx, entry)
		if err != nil && conn != nil {
			p.drop(entry, conn, err)
		}
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	status := HealthStatus{
		Name:        entry.name,
		Healthy:     err == nil,
		Reconnected: reconnected && err == nil,
		Launches:    entry.launches,
		Reconnects:  entry.reconnects,
		Failures:    entry.failures,
	}
	if err != nil {
		status.Error = err.Error()
	}
	return status
}

// Snapshot reports the current per-server counters without touching upstreams.
func (p *Pool) Snapshot() []HealthStatus {
	names := p.Names()
	statuses := make([]HealthStatus, 0, len(names))
	for _, name := range names {
		entry, err := p.entry(name)
		if err != nil {
			statuses = append(statuses, HealthStatus{Name: name, Error: err.Error()})
			continue
		}
		entry.mu.Lock()
		status := HealthStatus{
			Name:       entry.name,
			Healthy:    entry.healthy,
			Launches:   entry.launches,
			Reconnects: entry.reconnects,
			Failures:   entry.failures,
		}
		if entry.lastErr != nil {
			status.Error = entry.lastErr.Error()
		}
		entry.mu.Unlock()
		statuses = append(statuses, status)
	}
	return statuses
}

// Close closes every upstream connection and rejects further acquisitions.
// Calling Close more than once is safe.
func (p *Pool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	entries := make([]*poolEntry, 0, len(p.order))
	for _, name := range p.order {
		entries = append(entries, p.entries[name])
	}
	p.mu.Unlock()

	var errs []error
	for _, entry := range entries {
		entry.mu.Lock()
		conn := entry.conn
		entry.conn = nil
		entry.tools = nil
		entry.toolsAt = time.Time{}
		entry.knownTools = nil
		entry.mu.Unlock()
		if conn == nil {
			continue
		}
		if err := conn.Close(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", entry.name, err))
		}
	}
	return errors.Join(errs...)
}

// launchLocked launches a connection with exponential backoff. The caller holds
// entry.mu.
func (p *Pool) launchLocked(ctx context.Context, entry *poolEntry) (Upstream, error) {
	if entry.retired {
		return nil, fmt.Errorf("%w: %s", ErrUnknownServer, entry.name)
	}
	if p.launcher == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoLauncher, entry.name)
	}
	backoff := p.baseBackoff
	var lastErr error
	for attempt := 1; attempt <= p.maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := p.launcher(ctx, entry.spec)
		if err == nil && conn == nil {
			err = errors.New("launcher returned no upstream")
		}
		if err == nil {
			entry.conn = conn
			entry.launches++
			if entry.dropped {
				entry.reconnects++
				entry.dropped = false
			}
			entry.healthy = true
			entry.lastErr = nil
			entry.tools = nil
			entry.toolsAt = time.Time{}
			entry.lastUsed = p.now()
			return conn, nil
		}
		lastErr = err
		entry.failures++
		entry.lastErr = err
		entry.healthy = false
		if attempt == p.maxAttempts {
			break
		}
		if sleepErr := sleepCtx(ctx, backoff); sleepErr != nil {
			return nil, fmt.Errorf("%w: %s: %v (%v)", ErrUpstreamDown, entry.name, lastErr, sleepErr)
		}
		backoff = nextBackoff(backoff, p.maxBackoff)
	}
	return nil, fmt.Errorf("%w: %s: %v", ErrUpstreamDown, entry.name, lastErr)
}

// drop discards a broken connection so the next acquisition relaunches it.
func (p *Pool) drop(entry *poolEntry, conn Upstream, cause error) {
	entry.mu.Lock()
	if entry.conn == conn {
		entry.conn = nil
		entry.dropped = true
	}
	entry.healthy = false
	entry.failures++
	entry.lastErr = cause
	entry.tools = nil
	entry.toolsAt = time.Time{}
	entry.knownTools = nil
	entry.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (e *poolEntry) cachedToolsLocked(ttl time.Duration, now time.Time) ([]ToolDescriptor, bool) {
	if ttl <= 0 || e.tools == nil || e.toolsAt.IsZero() {
		return nil, false
	}
	if now.Sub(e.toolsAt) >= ttl {
		return nil, false
	}
	return e.tools, true
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	if current <= 0 {
		current = defaultBaseBackoff
	}
	next := current * 2
	if next > max {
		return max
	}
	return next
}
