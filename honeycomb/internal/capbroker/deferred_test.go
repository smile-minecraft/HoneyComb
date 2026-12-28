package capbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// manyTools builds n read-only upstream tools named tool_00, tool_01, ...
func manyTools(n int) []ToolDescriptor {
	tools := make([]ToolDescriptor, 0, n)
	for i := 0; i < n; i++ {
		tools = append(tools, ToolDescriptor{
			Name:        fmt.Sprintf("tool_%02d", i),
			Description: fmt.Sprintf("Upstream tool number %d.", i),
			Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)},
		})
	}
	return tools
}

// workerSession is a session that may call write tools.
func workerSession() SessionContext {
	return SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-1",
		Actor: "worker-agent", Role: protocol.RunRoleWorker,
	}
}

// botSession is a read-only session.
func botSession() SessionContext {
	return SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-1",
		Actor: "bot-agent", Role: protocol.RunRoleBot,
	}
}

// searchResultOf decodes the JSON body of a honeycomb_tool_search answer.
func searchResultOf(t *testing.T, result ToolResult) toolSearchResult {
	t.Helper()
	if result.IsError {
		t.Fatalf("honeycomb_tool_search failed: %+v", result.Content)
	}
	if len(result.Content) != 1 {
		t.Fatalf("honeycomb_tool_search returned %d content blocks, want 1", len(result.Content))
	}
	var out toolSearchResult
	if err := json.Unmarshal([]byte(result.Content[0].Text), &out); err != nil {
		t.Fatalf("decode honeycomb_tool_search answer %q: %v", result.Content[0].Text, err)
	}
	return out
}

func searchNames(result toolSearchResult) []string {
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func hasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestDeferredExposureStaysEagerAtTheThreshold pins that a session which can see
// exactly the threshold of upstream tools still gets them listed.
func TestDeferredExposureStaysEagerAtTheThreshold(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "cluster", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
		map[string][]ToolDescriptor{"cluster": manyTools(DefaultDeferredThreshold)})
	sess := rig.issue(t, workerSession())

	listed := toolNames(mustListTools(t, rig.fw, sess))
	if len(listed) != len(manyTools(DefaultDeferredThreshold))+len(defaultBuiltins()) {
		t.Fatalf("listed %d tools, want every upstream tool and every builtin: %v", len(listed), listed)
	}
	if !hasString(listed, "cluster__tool_00") || !hasString(listed, "cluster__tool_14") {
		t.Fatalf("an upstream tool is missing from the list: %v", listed)
	}
}

// TestDeferredExposureEngagesAboveTheThreshold pins that one tool past the
// threshold defers the whole upstream catalog until a search unlocks a tool.
func TestDeferredExposureEngagesAboveTheThreshold(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "cluster", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
		map[string][]ToolDescriptor{"cluster": manyTools(DefaultDeferredThreshold + 1)})
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	sess := rig.issue(t, workerSession())

	listed := mustListTools(t, rig.fw, sess)
	for _, tool := range listed {
		if tool.Name == "cluster__tool_00" {
			t.Fatalf("an upstream tool was listed while the session is deferred: %v", toolNames(listed))
		}
	}
	for _, want := range []string{ToolSearchToolName, ToolCallToolName} {
		if !containsTool(listed, want) {
			t.Fatalf("the deferred broker tool %q is missing: %v", want, toolNames(listed))
		}
	}

	result, err := rig.fw.CallTool(context.Background(), sess, ToolSearchToolName, map[string]any{"query": "tool_07"})
	if err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}
	found := searchResultOf(t, result)
	if got := searchNames(found); len(got) != 1 || got[0] != "cluster__tool_07" {
		t.Fatalf("search found %v, want only cluster__tool_07", got)
	}
	if !hasString(found.Unlocked, "cluster__tool_07") {
		t.Fatalf("unlocked = %v, want cluster__tool_07", found.Unlocked)
	}

	after := toolNames(mustListTools(t, rig.fw, sess))
	if !hasString(after, "cluster__tool_07") {
		t.Fatalf("the unlocked tool is still hidden: %v", after)
	}
	if hasString(after, "cluster__tool_00") {
		t.Fatalf("a tool nobody searched for was listed: %v", after)
	}
}

// TestDeferredExposureHonoursExplicitModes pins every explicit choice: an eager
// server, a deferred server, and a session that overrides the automatic rule.
func TestDeferredExposureHonoursExplicitModes(t *testing.T) {
	t.Parallel()

	t.Run("an eager server is listed past the threshold", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		spec.Exposure = ExposureEager
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(DefaultDeferredThreshold + 5)})
		sess := rig.issue(t, workerSession())
		if listed := toolNames(mustListTools(t, rig.fw, sess)); !hasString(listed, "cluster__tool_19") {
			t.Fatalf("an eager server was deferred: %v", listed)
		}
	})

	t.Run("a deferred server is hidden below the threshold", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		spec.Exposure = ExposureDeferred
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(1)})
		sess := rig.issue(t, workerSession())
		if listed := toolNames(mustListTools(t, rig.fw, sess)); hasString(listed, "cluster__tool_00") {
			t.Fatalf("a deferred server was listed: %v", listed)
		}
	})

	t.Run("a session may ask for deferred exposure itself", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(2)})
		sess := workerSession()
		sess.ToolExposure = ExposureDeferred
		issued := rig.issue(t, sess)
		if listed := toolNames(mustListTools(t, rig.fw, issued)); hasString(listed, "cluster__tool_00") {
			t.Fatalf("a session asking for deferred exposure was listed eagerly: %v", listed)
		}
	})

	t.Run("a session may ask for eager exposure itself", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(DefaultDeferredThreshold + 5)})
		sess := workerSession()
		sess.ToolExposure = ExposureEager
		issued := rig.issue(t, sess)
		if listed := toolNames(mustListTools(t, rig.fw, issued)); !hasString(listed, "cluster__tool_19") {
			t.Fatalf("a session asking for eager exposure was deferred: %v", listed)
		}
	})

	t.Run("a session may lower its own threshold", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(3)})
		sess := workerSession()
		sess.DeferredThreshold = 2
		issued := rig.issue(t, sess)
		if listed := toolNames(mustListTools(t, rig.fw, issued)); hasString(listed, "cluster__tool_00") {
			t.Fatalf("a lowered threshold did not defer the tools: %v", listed)
		}
	})

	t.Run("an eager server stays visible beside a deferred one", func(t *testing.T) {
		t.Parallel()
		eager := testSpec(t, "eager", nil, true)
		eager.Exposure = ExposureEager
		bulk := testSpec(t, "bulk", nil, true)
		rig := newFirewallRig(t, []protocol.MCPServerSpec{eager, bulk}, map[string][]ToolDescriptor{
			"eager": {{Name: "ping", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
			"bulk":  manyTools(DefaultDeferredThreshold + 1),
		})
		sess := rig.issue(t, workerSession())
		listed := toolNames(mustListTools(t, rig.fw, sess))
		if !hasString(listed, "eager__ping") {
			t.Fatalf("the eager server was deferred with the others: %v", listed)
		}
		if hasString(listed, "bulk__tool_00") {
			t.Fatalf("the bulk server was not deferred: %v", listed)
		}
	})

	t.Run("an unknown exposure is refused", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "cluster", nil, true)
		rig := newFirewallRig(t, []protocol.MCPServerSpec{spec},
			map[string][]ToolDescriptor{"cluster": manyTools(1)})
		sess := workerSession()
		sess.ToolExposure = "lazy"
		if _, err := rig.fw.IssueSession(sess); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("IssueSession with an unknown exposure = %v, want ErrSessionInvalid", err)
		}
		sess.ToolExposure = ""
		sess.DeferredThreshold = -1
		if _, err := rig.fw.IssueSession(sess); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("IssueSession with a negative threshold = %v, want ErrSessionInvalid", err)
		}
	})
}

// TestToolSearchUnlocksAndAnnouncesOnce pins the scoring, the unlock, and that
// the list_changed hook fires only when an unlock made a hidden tool visible.
func TestToolSearchUnlocksAndAnnouncesOnce(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Description: "List the issues of a repository.",
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "get_issue", Description: "Read one issue.",
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "list_pulls", Description: "List the pull requests of a repository.",
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		},
	})
	var announced []string
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}

	sess := workerSession()
	sess.ToolExposure = ExposureDeferred
	issued := rig.issue(t, sess)
	rig.fw.deferred.mu.Lock()
	rig.fw.deferred.hook = func(digest string) { announced = append(announced, digest) }
	rig.fw.deferred.mu.Unlock()

	result, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "issue"})
	if err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}
	found := searchResultOf(t, result)
	names := searchNames(found)
	if len(names) != 2 {
		t.Fatalf("search found %v, want the two issue tools", names)
	}
	if !hasString(names, "github__list_issues") || !hasString(names, "github__get_issue") {
		t.Fatalf("search found %v, want both issue tools", names)
	}
	if len(found.Tools[0].InputSchema) != 0 && !json.Valid(found.Tools[0].InputSchema) {
		t.Fatalf("the answer carries an invalid input schema: %s", found.Tools[0].InputSchema)
	}
	if len(announced) != 1 || announced[0] != digestToken(issued.Token) {
		t.Fatalf("list_changed hook calls = %v, want one call with the session digest", announced)
	}
	if got := rig.fw.UnlockedTools(issued.Token); len(got) != 2 {
		t.Fatalf("unlocked tools = %v, want the two issue tools", got)
	}

	// The same search again unlocks nothing new, so nothing is announced.
	if _, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "issue"}); err != nil {
		t.Fatalf("second honeycomb_tool_search: %v", err)
	}
	if len(announced) != 1 {
		t.Fatalf("list_changed hook calls = %v, want the second search to stay silent", announced)
	}

	listed := toolNames(mustListTools(t, rig.fw, issued))
	for _, want := range []string{"github__list_issues", "github__get_issue"} {
		if !hasString(listed, want) {
			t.Fatalf("unlocked tool %q is missing from the list: %v", want, listed)
		}
	}
	if hasString(listed, "github__list_pulls") {
		t.Fatalf("an unsearched tool was listed: %v", listed)
	}
}

// TestToolSearchFiltersByServerAndClampsLimit pins the server filter and the
// cap on how many matches one search returns.
func TestToolSearchFiltersByServerAndClampsLimit(t *testing.T) {
	t.Parallel()
	alpha := testSpec(t, "alpha", nil, true)
	beta := testSpec(t, "beta", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{alpha, beta}, map[string][]ToolDescriptor{
		"alpha": manyTools(DefaultDeferredThreshold),
		"beta":  manyTools(DefaultDeferredThreshold),
	})
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	sess := workerSession()
	sess.ToolExposure = ExposureDeferred
	issued := rig.issue(t, sess)

	all, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "tool"})
	if err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}
	if got := searchResultOf(t, all).Tools; len(got) != maxToolSearchResults {
		t.Fatalf("matches = %d, want the cap of %d", len(got), maxToolSearchResults)
	}

	only, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName,
		map[string]any{"query": "tool", "server": "beta", "limit": 3})
	if err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}
	found := searchResultOf(t, only)
	if len(found.Tools) != 3 {
		t.Fatalf("matches = %d, want the requested 3", len(found.Tools))
	}
	for _, tool := range found.Tools {
		if tool.Server != "beta" {
			t.Fatalf("a match came from %q, want only beta", tool.Server)
		}
	}

	empty, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "  "})
	if err != nil {
		t.Fatalf("honeycomb_tool_search with an empty query: %v", err)
	}
	if !empty.IsError {
		t.Fatalf("an empty query answered with %+v, want a tool error", empty)
	}
}

// TestToolCallProxiesThroughTheFirewall pins that honeycomb_tool_call reaches
// the upstream exactly as a direct call would, identity binding included.
func TestToolCallProxiesThroughTheFirewall(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {
			{Name: "record_note", BindContext: true,
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		},
	})
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	sess := workerSession()
	sess.ToolExposure = ExposureDeferred
	issued := rig.issue(t, sess)

	result, err := rig.fw.CallTool(context.Background(), issued, ToolCallToolName, map[string]any{
		"name":      "github__record_note",
		"arguments": map[string]any{"note": "hello", "actor": "forged", "work_id": "other"},
	})
	if err != nil {
		t.Fatalf("honeycomb_tool_call: %v", err)
	}
	if result.IsError {
		t.Fatalf("honeycomb_tool_call reported an error: %+v", result.Content)
	}
	call, ok := rig.launcher.firstUpstream().lastCall()
	if !ok {
		t.Fatal("the upstream was never called")
	}
	if call.Tool != "record_note" {
		t.Fatalf("upstream tool = %q, want record_note", call.Tool)
	}
	if call.Args["note"] != "hello" {
		t.Fatalf("arguments = %v, want the note passed through", call.Args)
	}
	if call.Args["actor"] != "worker-agent" || call.Args["work_id"] != "task-1" {
		t.Fatalf("arguments = %v, want the session identity bound over the forged one", call.Args)
	}
}

// TestToolCallRefusesToCallItself pins that the broker's deferred tools are not
// reachable through honeycomb_tool_call, so there is no way to nest calls.
func TestToolCallRefusesToCallItself(t *testing.T) {
	t.Parallel()
	rig := newFirewallRig(t, nil, nil)
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	issued := rig.issue(t, workerSession())

	for _, name := range []string{ToolCallToolName, ToolSearchToolName} {
		_, err := rig.fw.CallTool(context.Background(), issued, ToolCallToolName, map[string]any{"name": name})
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("honeycomb_tool_call(%q) = %v, want ErrPolicyDenied", name, err)
		}
	}
	if got := rig.fw.PolicyDenies(); got != 2 {
		t.Fatalf("PolicyDenies = %d, want 2", got)
	}
	if events := rig.sink.byKind(EventKindPolicyDenied); len(events) != 2 {
		t.Fatalf("policy denied events = %d, want 2", len(events))
	}
}

// TestReadOnlyRolesCannotReachWriteToolsThroughDeferredTools pins the red line:
// a read-only role neither finds a write tool by searching nor calls one
// through honeycomb_tool_call, and the refusal is counted and audited.
func TestReadOnlyRolesCannotReachWriteToolsThroughDeferredTools(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Description: "List issues.",
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "create_issue", Description: "Create an issue.",
				Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true)}},
		},
	})
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}

	for _, role := range []string{protocol.RunRoleBot, protocol.RunRoleReviewer} {
		sess := botSession()
		sess.Role = role
		sess.ToolExposure = ExposureDeferred
		issued := rig.issue(t, sess)

		result, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "issue"})
		if err != nil {
			t.Fatalf("honeycomb_tool_search as %s: %v", role, err)
		}
		found := searchResultOf(t, result)
		if names := searchNames(found); hasString(names, "github__create_issue") {
			t.Fatalf("%s found a write tool: %v", role, names)
		}
		if !hasString(searchNames(found), "github__list_issues") {
			t.Fatalf("%s did not find the read tool: %v", role, searchNames(found))
		}

		before := rig.fw.PolicyDenies()
		_, err = rig.fw.CallTool(context.Background(), issued, ToolCallToolName, map[string]any{
			"name":      "github__create_issue",
			"arguments": map[string]any{"title": "sneak"},
		})
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("honeycomb_tool_call of a write tool as %s = %v, want ErrPolicyDenied", role, err)
		}
		if got := rig.fw.PolicyDenies(); got != before+1 {
			t.Fatalf("PolicyDenies = %d, want %d", got, before+1)
		}
		if count := rig.launcher.launchCount(); count != 1 {
			t.Fatalf("launches = %d, want the shared upstream to be launched once", count)
		}
	}
	if events := rig.sink.byKind(EventKindPolicyDenied); len(events) < 2 {
		t.Fatalf("policy denied events = %d, want one per refused role", len(events))
	}
	if call, ok := rig.launcher.firstUpstream().lastCall(); ok && call.Tool == "create_issue" {
		t.Fatalf("the write tool reached the upstream: %+v", call)
	}
}

// TestRevokeSessionForgetsUnlockedTools pins that a revoked session keeps none
// of what it unlocked.
func TestRevokeSessionForgetsUnlockedTools(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {{Name: "list_issues", Description: "List issues.",
			Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	})
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	sess := workerSession()
	sess.ToolExposure = ExposureDeferred
	issued := rig.issue(t, sess)

	if _, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "issues"}); err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}
	if got := rig.fw.UnlockedTools(issued.Token); len(got) != 1 {
		t.Fatalf("unlocked tools = %v, want one", got)
	}

	if err := rig.fw.RevokeSession(issued.Token); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if got := rig.fw.UnlockedTools(issued.Token); len(got) != 0 {
		t.Fatalf("unlocked tools after revoking = %v, want none", got)
	}
	if _, err := rig.fw.ValidateToken(issued.Token); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("ValidateToken after revoking = %v, want ErrTokenRevoked", err)
	}
}

// TestPruneForgetsUnlockedToolsOfExpiredSessions pins that the deferred state of
// a session that is gone does not outlive it.
func TestPruneForgetsUnlockedToolsOfExpiredSessions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	registry := NewSessionRegistry(
		WithSessionTTL(time.Minute),
		WithSessionClock(func() time.Time { return now }),
	)
	spec := testSpec(t, "github", nil, true)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {{Name: "list_issues", Description: "List issues.",
			Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	}, WithSessionRegistry(registry))
	if err := rig.fw.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools: %v", err)
	}
	sess := workerSession()
	sess.ToolExposure = ExposureDeferred
	issued := rig.issue(t, sess)
	if _, err := rig.fw.CallTool(context.Background(), issued, ToolSearchToolName, map[string]any{"query": "issues"}); err != nil {
		t.Fatalf("honeycomb_tool_search: %v", err)
	}

	now = now.Add(2 * time.Minute)
	rig.fw.Prune()
	if got := rig.fw.UnlockedTools(issued.Token); len(got) != 0 {
		t.Fatalf("unlocked tools of an expired session = %v, want none", got)
	}
	if got := registry.Len(); got != 0 {
		t.Fatalf("live sessions = %d, want 0", got)
	}
}

// TestVirtualMCPExposesTheDeferredTools pins that the MCP endpoint registers both
// deferred broker tools for every role and that a deferred search works over
// JSON-RPC.
func TestVirtualMCPExposesTheDeferredTools(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	for name, token := range map[string]string{
		"bot": rig.bot.Token, "worker": rig.worker.Token, "reviewer": rig.reviewer.Token,
	} {
		listed := rig.tools(token)
		for _, want := range []string{ToolSearchToolName, ToolCallToolName} {
			if !hasName(listed, want) {
				t.Fatalf("%s tools/list is missing %q: %v", name, want, listed)
			}
		}
	}
}

// TestVirtualMCPDeferredSearchUnlocksOverJSONRPC pins the whole path over the
// HTTP endpoint: a deferred session lists no upstream tool, a search unlocks
// one, and the next tools/list shows it.
func TestVirtualMCPDeferredSearchUnlocksOverJSONRPC(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "cluster", nil, true)
	launcher := newMockLauncher(map[string][]ToolDescriptor{"cluster": manyTools(DefaultDeferredThreshold + 1)})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	t.Cleanup(func() { _ = pool.Close() })
	fw, err := NewFirewall(pool)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	vmc, err := NewVirtualMCP(fw, nil)
	if err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	server := httptest.NewServer(vmc)
	t.Cleanup(server.Close)

	sess := workerSession()
	issued := mustIssue(t, fw, sess)

	post := func(payload any) []byte {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		resp, err := server.Client().Post(server.URL+"/mcp/"+issued.Token, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, raw)
		}
		return raw
	}

	var listed struct {
		Result struct {
			Tools []ExposedTool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(post(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}), &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if containsTool(listed.Result.Tools, "cluster__tool_00") {
		t.Fatalf("the deferred session was listed an upstream tool: %v", toolNames(listed.Result.Tools))
	}

	var called struct {
		Result ToolResult `json:"result"`
	}
	if err := json.Unmarshal(post(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": ToolSearchToolName, "arguments": map[string]any{"query": "tool_03"}},
	}), &called); err != nil {
		t.Fatalf("decode tools/call: %v", err)
	}
	found := searchResultOf(t, called.Result)
	if !hasString(searchNames(found), "cluster__tool_03") {
		t.Fatalf("search found %v, want cluster__tool_03", searchNames(found))
	}

	if err := json.Unmarshal(post(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}), &listed); err != nil {
		t.Fatalf("decode second tools/list: %v", err)
	}
	if !containsTool(listed.Result.Tools, "cluster__tool_03") {
		t.Fatalf("the unlocked tool is missing after the search: %v", toolNames(listed.Result.Tools))
	}
}
