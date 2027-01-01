package capbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Tool exposure modes. They mirror the protocol values so a session context and
// a server spec speak the same vocabulary.
const (
	// ExposureAuto defers a session's upstream tools once it can see more of
	// them than its deferred threshold, or as soon as a visible server asks for
	// deferred exposure.
	ExposureAuto = protocol.MCPExposureAuto
	// ExposureEager always lists a server's tools.
	ExposureEager = protocol.MCPExposureEager
	// ExposureDeferred always withholds a server's tools until a session finds
	// them with honeycomb_tool_search.
	ExposureDeferred = protocol.MCPExposureDeferred
)

// Broker-owned tools that implement deferred tool exposure.
const (
	// ToolSearchToolName searches the tools a session may call and unlocks the
	// matches, so they appear in its tool list.
	ToolSearchToolName = "honeycomb_tool_search"
	// ToolCallToolName calls a tool a session found with honeycomb_tool_search,
	// for a client that cannot act on notifications/tools/list_changed.
	ToolCallToolName = "honeycomb_tool_call"
)

const (
	// DefaultDeferredThreshold is how many upstream tools a session may see
	// before the broker defers them behind a tool search.
	DefaultDeferredThreshold = 15
	// maxToolSearchResults caps how many matches one search returns.
	maxToolSearchResults = 10
)

// sessionDigest is the key the deferred state indexes a session by. A session
// without a token keeps no unlocked tools, so a context that was never issued a
// token can never share a bucket with a real session.
func sessionDigest(sess SessionContext) string {
	if sess.Token == "" {
		return ""
	}
	return digestToken(sess.Token)
}

// --- per-session unlocked tools ------------------------------------------

// deferredState holds the tools each session unlocked with
// honeycomb_tool_search, indexed by the SHA-256 digest of its session token so
// no plaintext token is retained. Its mutex is separate from the firewall's so
// a list_changed hook can call back into the firewall without deadlocking.
type deferredState struct {
	mu       sync.Mutex
	unlocked map[string]map[string]struct{}
	hook     func(tokenDigest string)
}

func newDeferredState() *deferredState {
	return &deferredState{unlocked: make(map[string]map[string]struct{})}
}

// unlock records the names for a session and returns the ones that were not
// unlocked before.
func (d *deferredState) unlock(digest string, names []string) []string {
	if digest == "" || len(names) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	set, ok := d.unlocked[digest]
	if !ok {
		set = make(map[string]struct{}, len(names))
		d.unlocked[digest] = set
	}
	added := make([]string, 0, len(names))
	for _, name := range names {
		if _, dup := set[name]; dup {
			continue
		}
		set[name] = struct{}{}
		added = append(added, name)
	}
	return added
}

// tools returns a copy of the tools a session unlocked.
func (d *deferredState) tools(digest string) map[string]struct{} {
	if digest == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	set := d.unlocked[digest]
	if len(set) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(set))
	for name := range set {
		out[name] = struct{}{}
	}
	return out
}

// forget drops everything one session unlocked.
func (d *deferredState) forget(digest string) {
	if digest == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.unlocked, digest)
}

// retain keeps the state of the listed sessions and drops the rest.
func (d *deferredState) retain(live map[string]struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for digest := range d.unlocked {
		if _, ok := live[digest]; !ok {
			delete(d.unlocked, digest)
		}
	}
}

// notify runs the list_changed hook outside the lock, so the hook may read the
// firewall while it runs.
func (d *deferredState) notify(digest string) {
	d.mu.Lock()
	hook := d.hook
	d.mu.Unlock()
	if hook != nil {
		hook(digest)
	}
}

// WithToolsListChangedHook registers the callback invoked with a session's token
// digest whenever a search unlocks a tool that was hidden from it. It is the
// hook a transport uses to send notifications/tools/list_changed.
func WithToolsListChangedHook(hook func(tokenDigest string)) FirewallOption {
	return func(f *Firewall) {
		if hook == nil || f.deferred == nil {
			return
		}
		f.deferred.hook = hook
	}
}

// --- exposure decisions ---------------------------------------------------

// serverExposure normalises a server spec's exposure mode. An unset or unknown
// mode means auto, so a spec written before exposure existed keeps behaving as
// it always did.
func serverExposure(spec protocol.MCPServerSpec) string {
	switch spec.Exposure {
	case ExposureEager:
		return ExposureEager
	case ExposureDeferred:
		return ExposureDeferred
	default:
		return ExposureAuto
	}
}

// deferredThreshold is how many upstream tools a session may see before they are
// deferred. A non-positive value means the broker default.
func deferredThreshold(sess SessionContext) int {
	if sess.DeferredThreshold > 0 {
		return sess.DeferredThreshold
	}
	return DefaultDeferredThreshold
}

// deferredExposure reports whether the broker withholds this session's upstream
// tools until honeycomb_tool_search unlocks them.
func (f *Firewall) deferredExposure(sess SessionContext, upstreamCount int, deferredServer bool) bool {
	switch strings.TrimSpace(sess.ToolExposure) {
	case ExposureDeferred:
		return true
	case ExposureEager:
		return false
	case "", ExposureAuto:
		return deferredServer || upstreamCount > deferredThreshold(sess)
	default:
		return false
	}
}

// catalogTool is one tool a session may call, with the upstream server it came
// from and whether that server is exposed eagerly.
type catalogTool struct {
	tool   ExposedTool
	server string
	eager  bool
}

// catalog splits what a session may call into the broker's own tools and the
// upstream ones, before deferred exposure withholds any of them. It also reports
// whether a server the session can see asks for deferred exposure.
func (f *Firewall) catalog(ctx context.Context, sess SessionContext) (builtins []ExposedTool, upstream []catalogTool, deferredServer bool) {
	readOnlyRole := IsReadOnlyRole(sess.Role)
	builtinList := f.builtinTools()
	builtins = make([]ExposedTool, 0, len(builtinList))
	for _, tool := range builtinList {
		if readOnlyRole && !tool.ReadOnly {
			continue
		}
		// The ade_* surface belongs to the lead agent of a project, so it is not
		// even a candidate for any other session: a worker, a bot or a reviewer
		// cannot find it with honeycomb_tool_search either.
		if IsADETool(tool.Name) && !adeSessionAllowed(sess) {
			continue
		}
		builtins = append(builtins, exposedTool(tool.Name, tool.Description, tool.InputSchema, tool.ReadOnly))
	}
	if f.pool == nil {
		return builtins, nil, false
	}
	for _, name := range f.pool.Names() {
		spec, ok := f.pool.Spec(name)
		if !ok || !specVisible(spec, sess) {
			continue
		}
		exposure := serverExposure(spec)
		if exposure == ExposureDeferred {
			deferredServer = true
		}
		tools, err := f.pool.ListTools(ctx, name)
		if err != nil {
			f.emit(ctx, sess, EventKindUpstreamError, map[string]any{
				"server": name,
				"error":  err.Error(),
			})
			continue
		}
		for _, tool := range tools {
			readOnly := classifyReadOnly(spec, tool)
			if readOnlyRole && !readOnly {
				continue
			}
			upstream = append(upstream, catalogTool{
				tool:   exposedTool(exposedName(name, tool.Name), tool.Description, tool.InputSchema, readOnly),
				server: name,
				eager:  exposure == ExposureEager,
			})
		}
	}
	return builtins, upstream, deferredServer
}

// hiddenTools is the set of upstream tool names deferred exposure withholds from
// a session right now, so a search can tell an unlock that changed the list from
// one that did not.
func (f *Firewall) hiddenTools(sess SessionContext, builtins []ExposedTool, upstream []catalogTool, deferredServer bool) map[string]struct{} {
	// The ade_* tools are deferred whatever the exposure mode of the session is,
	// so an unlock of one of them always changes the tool list of a lead agent.
	hidden := make(map[string]struct{}, len(upstream))
	for _, tool := range builtins {
		if IsADETool(tool.Name) {
			hidden[tool.Name] = struct{}{}
		}
	}
	if !f.deferredExposure(sess, len(upstream), deferredServer) {
		if len(hidden) == 0 {
			return nil
		}
		return hidden
	}
	for _, entry := range upstream {
		if entry.eager {
			continue
		}
		hidden[entry.tool.Name] = struct{}{}
	}
	return hidden
}

// --- the broker's deferred tools -----------------------------------------

// RegisterDeferredTools installs honeycomb_tool_search and honeycomb_tool_call
// on the firewall. Both are registered read-only: they unlock and dispatch, and
// every call they make still passes the firewall.
func (f *Firewall) RegisterDeferredTools() error {
	if err := f.RegisterBuiltin(toolSearchBuiltin(), f.toolSearchHandler); err != nil {
		return err
	}
	return f.RegisterBuiltin(toolCallBuiltin(), f.toolCallHandler)
}

// isDeferredMetaTool reports whether a name is one of the broker's deferred
// tools. They are never search results and never callable through
// honeycomb_tool_call.
func isDeferredMetaTool(name string) bool {
	return name == ToolSearchToolName || name == ToolCallToolName
}

func toolSearchBuiltin() BuiltinTool {
	return BuiltinTool{
		Name:        ToolSearchToolName,
		Description: "Search the tools this session may call and unlock the matches for later use.",
		ReadOnly:    true,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"server":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":10}},"required":["query"]}`),
	}
}

func toolCallBuiltin() BuiltinTool {
	return BuiltinTool{
		Name:        ToolCallToolName,
		Description: "Call a tool that honeycomb_tool_search found, through the same firewall checks as a direct call.",
		ReadOnly:    true,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"object"}},"required":["name"]}`),
	}
}

// toolSearchMatch is one tool as honeycomb_tool_search reports it.
type toolSearchMatch struct {
	Name        string          `json:"name"`
	Server      string          `json:"server,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	ReadOnly    bool            `json:"readOnlyHint"`
}

// toolSearchResult is the answer of honeycomb_tool_search.
type toolSearchResult struct {
	Query    string            `json:"query"`
	Server   string            `json:"server,omitempty"`
	Unlocked []string          `json:"unlocked,omitempty"`
	Tools    []toolSearchMatch `json:"tools"`
}

// toolSearchHandler implements honeycomb_tool_search. It searches only the tools
// the session may call, unlocks the matches for that session, and announces the
// change when an unlock made a hidden tool visible.
func (f *Firewall) toolSearchHandler(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	query := strings.TrimSpace(stringArgument(args, "query"))
	if query == "" {
		return ErrorResult("honeycomb_tool_search requires a non-empty query"), nil
	}
	server := strings.TrimSpace(stringArgument(args, "server"))
	limit := intArgument(args, "limit", maxToolSearchResults)
	if limit <= 0 {
		limit = maxToolSearchResults
	}
	if limit > maxToolSearchResults {
		limit = maxToolSearchResults
	}

	builtins, upstream, deferredServer := f.catalog(ctx, sess)
	candidates := make([]catalogTool, 0, len(builtins)+len(upstream))
	for _, tool := range builtins {
		if isDeferredMetaTool(tool.Name) {
			continue
		}
		if server != "" && server != BuiltinServer {
			continue
		}
		candidates = append(candidates, catalogTool{tool: tool, server: BuiltinServer})
	}
	for _, entry := range upstream {
		if server != "" && entry.server != server {
			continue
		}
		candidates = append(candidates, entry)
	}

	type scored struct {
		entry catalogTool
		score int
	}
	matches := make([]scored, 0, len(candidates))
	for _, entry := range candidates {
		score := scoreToolMatch(query, entry.server, entry.tool)
		if score <= 0 {
			continue
		}
		matches = append(matches, scored{entry: entry, score: score})
	}
	slices.SortStableFunc(matches, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.entry.tool.Name, b.entry.tool.Name)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}

	result := toolSearchResult{Query: query, Server: server, Tools: make([]toolSearchMatch, 0, len(matches))}
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		result.Tools = append(result.Tools, toolSearchMatch{
			Name:        match.entry.tool.Name,
			Server:      match.entry.server,
			Description: match.entry.tool.Description,
			InputSchema: match.entry.tool.InputSchema,
			ReadOnly:    match.entry.tool.Annotations.ReadOnlyHint,
		})
		names = append(names, match.entry.tool.Name)
	}

	digest := sessionDigest(sess)
	hidden := f.hiddenTools(sess, builtins, upstream, deferredServer)
	added := f.deferred.unlock(digest, names)
	result.Unlocked = added
	changed := false
	for _, name := range added {
		if _, ok := hidden[name]; ok {
			changed = true
			break
		}
	}
	if changed {
		f.deferred.notify(digest)
	}

	body, err := json.Marshal(result)
	if err != nil {
		return ErrorResult("honeycomb_tool_search could not encode its answer"), nil
	}
	return TextResult(string(body)), nil
}

// toolCallHandler implements honeycomb_tool_call. It hands the call straight to
// CallTool, so the permission, scope, read-only and context-binding checks are
// the ones a direct call gets: there is no second path to a tool.
func (f *Firewall) toolCallHandler(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	name := strings.TrimSpace(stringArgument(args, "name"))
	if name == "" {
		return ErrorResult("honeycomb_tool_call requires a tool name"), nil
	}
	if isDeferredMetaTool(name) {
		reason := fmt.Sprintf("%s may not call %q: a deferred call never reaches the broker's own search tools", ToolCallToolName, name)
		target := callTarget{server: BuiltinServer, tool: name}
		f.recordDeny(ctx, sess, name, target, reason)
		return ToolResult{}, &PolicyError{Tool: name, Server: BuiltinServer, Role: sess.Role, Reason: reason}
	}
	callArgs := map[string]any{}
	if raw, ok := args["arguments"]; ok && raw != nil {
		object, ok := raw.(map[string]any)
		if !ok {
			return ErrorResult("honeycomb_tool_call arguments must be an object"), nil
		}
		callArgs = object
	}
	return f.CallTool(ctx, sess, name, callArgs)
}

// scoreToolMatch ranks how well one tool answers a search query. The tool name
// outweighs the server name, which outweighs the description, and a name that
// equals the query beats one that merely contains it. Zero means no match.
func scoreToolMatch(query, server string, tool ExposedTool) int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 0
	}
	name := strings.ToLower(tool.Name)
	description := strings.ToLower(tool.Description)
	lowerServer := strings.ToLower(server)

	score := 0
	switch {
	case name == q:
		score += 100
	case strings.Contains(name, q):
		score += 40
	}
	if lowerServer != "" && strings.Contains(lowerServer, q) {
		score += 20
	}
	if strings.Contains(description, q) {
		score += 10
	}
	for _, token := range strings.Fields(q) {
		switch {
		case strings.Contains(name, token):
			score += 8
		case lowerServer != "" && strings.Contains(lowerServer, token):
			score += 4
		case strings.Contains(description, token):
			score += 2
		}
	}
	return score
}

// stringArgument reads a string argument, treating any other JSON type as
// absent.
func stringArgument(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return value
}

// intArgument reads an integer argument and falls back for a missing or
// non-numeric value. A decoded JSON number arrives as a float64.
func intArgument(args map[string]any, key string, fallback int) int {
	switch value := args[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	case json.Number:
		if n, err := value.Int64(); err == nil {
			return int(n)
		}
	}
	return fallback
}
