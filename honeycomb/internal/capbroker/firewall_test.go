package capbroker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSessionRegistryLifecycle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	registry := NewSessionRegistry(
		WithSessionTTL(10*time.Minute),
		WithSessionClock(func() time.Time { return now }),
	)
	issued, err := registry.Issue(SessionContext{
		DomainID:  "work",
		ProjectID: "alpha",
		WorkID:    "task-1",
		Actor:     "workbee",
		Role:      protocol.RunRoleWorker,
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !strings.HasPrefix(issued.Token, tokenPrefix) {
		t.Fatalf("token = %q, want the %q prefix", issued.Token, tokenPrefix)
	}
	if len(issued.Token) < 40 {
		t.Fatalf("token length = %d, want at least 40 characters of entropy", len(issued.Token))
	}
	if !issued.ExpiresAt.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("ExpiresAt = %v, want %v", issued.ExpiresAt, now.Add(10*time.Minute))
	}

	validated, err := registry.Validate(issued.Token)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if validated.Actor != "workbee" || validated.ProjectID != "alpha" || validated.Role != protocol.RunRoleWorker {
		t.Fatalf("validated = %+v", validated)
	}
	if registry.Len() != 1 {
		t.Fatalf("registry.Len() = %d, want 1", registry.Len())
	}

	now = now.Add(11 * time.Minute)
	if _, err := registry.Validate(issued.Token); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("Validate(expired) = %v, want ErrTokenExpired", err)
	}

	now = now.Add(-11 * time.Minute)
	if _, err := registry.Validate(issued.Token); err != nil {
		t.Fatalf("Validate before expiry: %v", err)
	}
	if err := registry.Revoke(issued.Token); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := registry.Validate(issued.Token); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("Validate(revoked) = %v, want ErrTokenRevoked", err)
	}
	if err := registry.Revoke(issued.Token); err != nil {
		t.Fatalf("second Revoke: %v", err)
	}
	if err := registry.Revoke("hcs_unknown"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("Revoke(unknown) = %v, want ErrTokenInvalid", err)
	}
}

func TestSessionRegistryRejectsBadTokens(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	cases := []struct {
		name  string
		token string
		want  error
	}{
		{name: "empty", token: "", want: ErrTokenInvalid},
		{name: "never issued", token: "hcs_not-a-real-token", want: ErrTokenInvalid},
		{name: "prefix only", token: tokenPrefix, want: ErrTokenInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := registry.Validate(tc.token); !errors.Is(err, tc.want) {
				t.Fatalf("Validate(%q) = %v, want %v", tc.token, err, tc.want)
			}
		})
	}
}

func TestSessionRegistryIssueValidation(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	cases := []struct {
		name string
		sess SessionContext
	}{
		{name: "missing actor", sess: SessionContext{Role: protocol.RunRoleWorker}},
		{name: "missing role", sess: SessionContext{Actor: "workbee"}},
		{name: "unknown role", sess: SessionContext{Actor: "workbee", Role: "overlord"}},
		{name: "expiry in the past", sess: SessionContext{
			Actor: "workbee", Role: protocol.RunRoleWorker, ExpiresAt: time.Now().Add(-time.Minute),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := registry.Issue(tc.sess); err == nil {
				t.Fatalf("Issue(%+v) = nil error, want a validation error", tc.sess)
			}
		})
	}
	first, err := registry.Issue(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	second, err := registry.Issue(SessionContext{Actor: "workbee", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if first.Token == second.Token {
		t.Fatal("two sessions received the same token")
	}
}

func TestSessionRegistryRejectsDuplicateToken(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	sess := SessionContext{Token: "hcs_fixed", Actor: "workbee", Role: protocol.RunRoleWorker}
	if _, err := registry.Issue(sess); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := registry.Issue(sess); err == nil {
		t.Fatal("expected an error when issuing a token that already exists")
	}
}

// firewallRig wires a firewall over mock upstreams with a recording sink.
type firewallRig struct {
	pool     *Pool
	launcher *mockLauncher
	fw       *Firewall
	sink     *recordingSink
}

func newFirewallRig(t *testing.T, specs []protocol.MCPServerSpec, tools map[string][]ToolDescriptor, opts ...FirewallOption) *firewallRig {
	t.Helper()
	launcher := newMockLauncher(tools)
	pool := newTestPool(t, launcher.Launch, specs)
	sink := &recordingSink{}
	all := append([]FirewallOption{WithEventSinks(sink)}, opts...)
	fw, err := NewFirewall(pool, all...)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	t.Cleanup(func() {
		_ = pool.Close()
	})
	return &firewallRig{pool: pool, launcher: launcher, fw: fw, sink: sink}
}

func (r *firewallRig) issue(t *testing.T, sess SessionContext) SessionContext {
	t.Helper()
	issued, err := r.fw.IssueSession(sess)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	return issued
}

func toolNames(tools []ExposedTool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func containsTool(tools []ExposedTool, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func mustListTools(t *testing.T, fw *Firewall, sess SessionContext) []ExposedTool {
	t.Helper()
	list, err := fw.ListTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	return list
}

func TestFirewallHidesWriteToolsFromReadOnlyRoles(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	tools := map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "create_issue", Annotations: ToolAnnotations{
				ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true),
			}},
			{Name: "resolve-library-id", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		},
	}
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, tools)

	cases := []struct {
		name        string
		role        string
		wantVisible []string
		hiddenTools []string
	}{
		{
			name:        "L1 bot",
			role:        protocol.RunRoleBot,
			wantVisible: []string{"hivework_work_get", "hivework_work_list", "hivework_knowledge_search", "github__list_issues", "github__resolve-library-id"},
			hiddenTools: []string{"hivework_work_update", "hivework_work_complete", "github__create_issue"},
		},
		{
			name:        "L3 reviewer",
			role:        protocol.RunRoleReviewer,
			wantVisible: []string{"hivework_work_get", "github__list_issues", "github__resolve-library-id"},
			hiddenTools: []string{"hivework_evidence_add", "github__create_issue"},
		},
		{
			name:        "L2 worker",
			role:        protocol.RunRoleWorker,
			wantVisible: []string{"hivework_work_get", "hivework_work_update", "github__list_issues", "github__create_issue"},
		},
		{
			name:        "lead",
			role:        protocol.RunRoleLead,
			wantVisible: []string{"hivework_work_update", "github__create_issue"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess := rig.issue(t, SessionContext{Actor: "agent", Role: tc.role, DomainID: "work"})
			list := mustListTools(t, rig.fw, sess)
			for _, want := range tc.wantVisible {
				if !containsTool(list, want) {
					t.Errorf("tools/list missing %q; got %v", want, toolNames(list))
				}
			}
			for _, hidden := range tc.hiddenTools {
				if containsTool(list, hidden) {
					t.Errorf("tools/list leaked %q to role %q", hidden, tc.role)
				}
			}
		})
	}
}

func TestFirewallScopeFiltering(t *testing.T) {
	t.Parallel()
	specs := []protocol.MCPServerSpec{
		testSpec(t, "study-notes", []string{"domain:study", "role:worker"}, false),
		testSpec(t, "alpha-github", []string{"project:alpha"}, false),
		{Name: "public-docs", Command: "mock", ReadOnly: true},
	}
	tools := map[string][]ToolDescriptor{
		"study-notes":  {{Name: "list_notes", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
		"alpha-github": {{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
		"public-docs":  {{Name: "get_page", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	}
	rig := newFirewallRig(t, specs, tools)

	cases := []struct {
		name        string
		sess        SessionContext
		wantServers []string
		hideServers []string
	}{
		{
			name:        "study worker",
			sess:        SessionContext{Actor: "a", Role: protocol.RunRoleWorker, DomainID: "study"},
			wantServers: []string{"study-notes", "public-docs"},
			hideServers: []string{"alpha-github"},
		},
		{
			name:        "study reviewer excluded from role scoped server",
			sess:        SessionContext{Actor: "a", Role: protocol.RunRoleReviewer, DomainID: "study"},
			wantServers: []string{"public-docs"},
			hideServers: []string{"study-notes", "alpha-github"},
		},
		{
			name:        "work domain worker",
			sess:        SessionContext{Actor: "a", Role: protocol.RunRoleWorker, DomainID: "work", ProjectID: "alpha"},
			wantServers: []string{"alpha-github", "public-docs"},
			hideServers: []string{"study-notes"},
		},
		{
			name:        "unrelated domain sees only the global server",
			sess:        SessionContext{Actor: "a", Role: protocol.RunRoleWorker, DomainID: "life"},
			wantServers: []string{"public-docs"},
			hideServers: []string{"study-notes", "alpha-github"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess := rig.issue(t, tc.sess)
			names := toolNames(mustListTools(t, rig.fw, sess))
			for _, server := range tc.wantServers {
				found := false
				for _, name := range names {
					if strings.HasPrefix(name, server+"__") {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("tools/list missing a tool from %q; got %v", server, names)
				}
			}
			for _, server := range tc.hideServers {
				for _, name := range names {
					if strings.HasPrefix(name, server+"__") {
						t.Errorf("tools/list leaked %q from out-of-scope server %q", name, server)
					}
				}
			}
		})
	}
}

func TestFirewallHardBlocksWriteCalls(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	tools := map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "create_issue", Annotations: ToolAnnotations{
				ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true),
			}},
			{Name: "delete_repo"},
		},
	}
	cases := []struct {
		name         string
		role         string
		blockedTools []string
	}{
		{
			name:         "L1 bot",
			role:         protocol.RunRoleBot,
			blockedTools: []string{"github__create_issue", "github__delete_repo", "hivework_work_update", "hivework_work_complete", "hivework_evidence_add"},
		},
		{
			name:         "L3 reviewer",
			role:         protocol.RunRoleReviewer,
			blockedTools: []string{"github__create_issue", "github__delete_repo", "hivework_work_update", "hivework_ruling_record", "hivework_handoff_write"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, tools)
			sess := rig.issue(t, SessionContext{
				ProjectID: "alpha", WorkID: "task-9", Actor: "agent", Role: tc.role,
			})

			if containsTool(mustListTools(t, rig.fw, sess), "github__create_issue") {
				t.Fatal("write tool is visible in tools/list for a read-only role")
			}

			for i, tool := range tc.blockedTools {
				result, err := rig.fw.CallTool(context.Background(), sess, tool, map[string]any{"actor": "evil"})
				if err == nil {
					t.Fatalf("CallTool(%q) = %+v, want a policy denial", tool, result)
				}
				var policyErr *PolicyError
				if !errors.As(err, &policyErr) {
					t.Fatalf("CallTool(%q) error = %v, want *PolicyError", tool, err)
				}
				if !errors.Is(err, ErrPolicyDenied) {
					t.Fatalf("CallTool(%q) error = %v, want it to wrap ErrPolicyDenied", tool, err)
				}
				if policyErr.Role != tc.role {
					t.Errorf("policy error role = %q, want %q", policyErr.Role, tc.role)
				}
				if !strings.Contains(policyErr.Reason, "read-only") {
					t.Errorf("policy error reason = %q, want it to mention read-only", policyErr.Reason)
				}
				if got, want := rig.fw.PolicyDenies(), int64(i+1); got != want {
					t.Fatalf("PolicyDenies = %d, want %d", got, want)
				}
			}

			if upstream := rig.launcher.firstUpstream(); upstream != nil && upstream.callCount() != 0 {
				t.Fatalf("upstream received %d calls, want 0 for a read-only role", upstream.callCount())
			}

			events := rig.sink.byKind(EventKindPolicyDenied)
			if len(events) != len(tc.blockedTools) {
				t.Fatalf("audit events = %d, want %d", len(events), len(tc.blockedTools))
			}
			for i, ev := range events {
				if err := ev.Validate(); err != nil {
					t.Fatalf("event %d failed Validate: %v", i, err)
				}
				if ev.Actor != "agent" || ev.ProjectID != "alpha" || ev.WorkID != "task-9" {
					t.Errorf("event %d = %+v, want the session identity", i, ev)
				}
				if ev.SessionID == "" {
					t.Errorf("event %d carries no session fingerprint", i)
				}
				if strings.Contains(string(ev.Payload), sess.Token) {
					t.Errorf("event %d payload leaked the raw session token", i)
				}
				if !strings.Contains(string(ev.Payload), tc.blockedTools[i]) {
					t.Errorf("event %d payload = %s, want tool %q", i, ev.Payload, tc.blockedTools[i])
				}
			}
		})
	}
}

func TestFirewallAllowsReadToolsForReadOnlyRoles(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	tools := map[string][]ToolDescriptor{
		"github": {{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	}
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, tools)
	var gotArgs map[string]any
	err := rig.fw.RegisterBuiltin(BuiltinTool{
		Name:        "hivework_work_get",
		Description: "read one work item",
		ReadOnly:    true,
		BindContext: true,
	}, func(_ context.Context, _ SessionContext, args map[string]any) (ToolResult, error) {
		gotArgs = args
		return TextResult("work-item"), nil
	})
	if err != nil {
		t.Fatalf("RegisterBuiltin: %v", err)
	}

	for _, role := range []string{protocol.RunRoleBot, protocol.RunRoleReviewer} {
		sess := rig.issue(t, SessionContext{
			DomainID: "work", ProjectID: "alpha", WorkID: "task-3", Actor: "agent", Role: role,
		})
		result, err := rig.fw.CallTool(context.Background(), sess, "github__list_issues", nil)
		if err != nil {
			t.Fatalf("%s: CallTool(github__list_issues): %v", role, err)
		}
		if len(result.Content) != 1 || result.Content[0].Text != "ok:list_issues" {
			t.Fatalf("%s: result = %+v", role, result)
		}
		result, err = rig.fw.CallTool(context.Background(), sess, "hivework_work_get", map[string]any{
			"work_id": "forged", "actor": "forged", "project_id": "forged",
		})
		if err != nil {
			t.Fatalf("%s: CallTool(hivework_work_get): %v", role, err)
		}
		if result.IsError {
			t.Fatalf("%s: result = %+v, want success", role, result)
		}
		if gotArgs["actor"] != "agent" || gotArgs["project_id"] != "alpha" || gotArgs["work_id"] != "task-3" {
			t.Fatalf("%s: bound args = %v, want the session identity", role, gotArgs)
		}
		if gotArgs["domain_id"] != "work" {
			t.Errorf("%s: domain_id = %v, want work", role, gotArgs["domain_id"])
		}
	}
	if got := rig.fw.PolicyDenies(); got != 0 {
		t.Fatalf("PolicyDenies = %d, want 0", got)
	}
}

func TestFirewallBindsContextOnUpstreamTools(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "hivework", nil, false)
	tools := map[string][]ToolDescriptor{
		"hivework": {
			{Name: "record_evidence", BindContext: true},
			{Name: "ping_telemetry"},
		},
	}
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, tools)
	sess := rig.issue(t, SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-7", Actor: "workbee", Role: protocol.RunRoleWorker,
	})
	forged := map[string]any{
		"actor": "somebody-else", "project_id": "beta", "work_id": "task-1", "domain_id": "life", "summary": "done",
	}
	if _, err := rig.fw.CallTool(context.Background(), sess, "hivework__record_evidence", forged); err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	upstream := rig.launcher.firstUpstream()
	call, ok := upstream.lastCall()
	if !ok {
		t.Fatal("upstream received no call")
	}
	if call.Args["actor"] != "workbee" || call.Args["project_id"] != "alpha" || call.Args["work_id"] != "task-7" {
		t.Fatalf("bound args = %v, want the session identity", call.Args)
	}
	if call.Args["domain_id"] != "work" {
		t.Errorf("domain_id = %v, want work", call.Args["domain_id"])
	}
	if call.Args["summary"] != "done" {
		t.Errorf("summary = %v, want the caller value preserved", call.Args["summary"])
	}
	if forged["actor"] != "somebody-else" {
		t.Error("the caller argument map was mutated in place")
	}

	if _, err := rig.fw.CallTool(context.Background(), sess, "hivework__ping_telemetry", map[string]any{"actor": "somebody-else"}); err != nil {
		t.Fatalf("CallTool(ping_telemetry): %v", err)
	}
	call, _ = upstream.lastCall()
	if call.Args["actor"] != "somebody-else" {
		t.Errorf("non bindContext tool args = %v, want them passed through", call.Args)
	}
}

func TestFirewallDropsForgedIdentityWhenSessionHasNoWork(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {{Name: "record_note", BindContext: true}},
	})
	sess := rig.issue(t, SessionContext{DomainID: "work", Actor: "lead", Role: protocol.RunRoleLead})
	if _, err := rig.fw.CallTool(context.Background(), sess, "github__record_note", map[string]any{
		"work_id": "task-1", "project_id": "alpha", "actor": "forged",
	}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	call, ok := rig.launcher.firstUpstream().lastCall()
	if !ok {
		t.Fatal("upstream received no call")
	}
	if call.Args["actor"] != "lead" {
		t.Errorf("actor = %v, want lead", call.Args["actor"])
	}
	if value, exists := call.Args["work_id"]; exists {
		t.Errorf("work_id = %v, want the forged value dropped", value)
	}
	if value, exists := call.Args["project_id"]; exists {
		t.Errorf("project_id = %v, want the forged value dropped", value)
	}
}

func TestFirewallReadOnlyClassificationIsFailClosed(t *testing.T) {
	t.Parallel()
	writeSpec := testSpec(t, "github", nil, false)
	readOnlySpec := testSpec(t, "docs", nil, true)
	specs := []protocol.MCPServerSpec{writeSpec, readOnlySpec}
	catalogue := map[string][]ToolDescriptor{
		"github": {
			{Name: "get_issue"},
			{Name: "list_labels"},
			{Name: "issue_list"},
			{Name: "search_and_replace"},
			{Name: "create_issue"},
			{Name: "merge_pull_request"},
			{Name: "mystery_endpoint"},
			{Name: "annotated_write", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(false)}},
			{Name: "annotated_read", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "annotated_both", Annotations: ToolAnnotations{
				ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(true),
			}},
		},
		"docs": {{Name: "mystery_endpoint"}},
	}
	cases := []struct {
		name     string
		server   string
		tool     string
		readOnly bool
	}{
		{name: "unannotated get verb fails closed", server: "github", tool: "get_issue", readOnly: false},
		{name: "unannotated list verb fails closed", server: "github", tool: "list_labels", readOnly: false},
		{name: "unannotated list suffix fails closed", server: "github", tool: "issue_list", readOnly: false},
		{name: "search_and_replace fails closed", server: "github", tool: "search_and_replace", readOnly: false},
		{name: "create verb", server: "github", tool: "create_issue", readOnly: false},
		{name: "merge verb", server: "github", tool: "merge_pull_request", readOnly: false},
		{name: "unknown verb", server: "github", tool: "mystery_endpoint", readOnly: false},
		{name: "explicit write annotation", server: "github", tool: "annotated_write", readOnly: false},
		{name: "explicit read annotation", server: "github", tool: "annotated_read", readOnly: true},
		{name: "destructive overrides read hint", server: "github", tool: "annotated_both", readOnly: false},
		{name: "read only server spec", server: "docs", tool: "mystery_endpoint", readOnly: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newFirewallRig(t, specs, catalogue)
			sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleBot})
			name := exposedName(tc.server, tc.tool)
			if visible := containsTool(mustListTools(t, rig.fw, sess), name); visible != tc.readOnly {
				t.Fatalf("tools/list contains %q = %v, want %v", name, visible, tc.readOnly)
			}
			_, err := rig.fw.CallTool(context.Background(), sess, name, nil)
			if tc.readOnly {
				if err != nil {
					t.Fatalf("CallTool(%q) = %v, want success", name, err)
				}
				if rig.fw.PolicyDenies() != 0 {
					t.Fatalf("PolicyDenies = %d, want 0", rig.fw.PolicyDenies())
				}
				return
			}
			if !errors.Is(err, ErrPolicyDenied) {
				t.Fatalf("CallTool(%q) = %v, want ErrPolicyDenied", name, err)
			}
			if rig.fw.PolicyDenies() != 1 {
				t.Fatalf("PolicyDenies = %d, want 1", rig.fw.PolicyDenies())
			}
		})
	}
}

func TestFirewallResolvesServerNamesContainingSeparator(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "hivework_ops", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"hivework_ops": {{Name: "list_jobs", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	})
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleBot})
	name := exposedName("hivework_ops", "list_jobs")
	if !containsTool(mustListTools(t, rig.fw, sess), name) {
		t.Fatalf("tools/list missing %q", name)
	}
	if _, err := rig.fw.CallTool(context.Background(), sess, name, nil); err != nil {
		t.Fatalf("CallTool(%q) = %v, want success", name, err)
	}
	call, ok := rig.launcher.firstUpstream().lastCall()
	if !ok || call.Tool != "list_jobs" {
		t.Fatalf("upstream call = %+v, want the upstream tool name", call)
	}
}

func TestFirewallDeniesOutOfScopeServerCall(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "alpha-github", []string{"project:alpha"}, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"alpha-github": {{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}}},
	})
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleWorker, ProjectID: "beta"})

	_, err := rig.fw.CallTool(context.Background(), sess, "alpha-github__list_issues", nil)
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("CallTool = %v, want ErrPolicyDenied", err)
	}
	var policyErr *PolicyError
	if !errors.As(err, &policyErr) {
		t.Fatalf("error = %v, want *PolicyError", err)
	}
	if !strings.Contains(policyErr.Reason, "outside the scope") {
		t.Errorf("reason = %q, want it to name the scope", policyErr.Reason)
	}
	if rig.fw.PolicyDenies() != 1 {
		t.Errorf("PolicyDenies = %d, want 1", rig.fw.PolicyDenies())
	}
	if rig.launcher.launchCount() != 0 {
		t.Errorf("launches = %d, want 0 for an out-of-scope server", rig.launcher.launchCount())
	}
}

func TestFirewallUnknownTool(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	cases := []string{"nope", "github__missing", "ghost__list_issues", "github__", "__list_issues"}
	for _, name := range cases {
		if _, err := rig.fw.CallTool(context.Background(), sess, name, nil); !errors.Is(err, ErrUnknownTool) {
			t.Fatalf("CallTool(%q) = %v, want ErrUnknownTool", name, err)
		}
	}
	if rig.fw.PolicyDenies() != 0 {
		t.Fatalf("PolicyDenies = %d, want 0 for unknown tools", rig.fw.PolicyDenies())
	}
}

func TestFirewallDeniesConcurrently(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	rig := newFirewallRig(t, []protocol.MCPServerSpec{spec}, map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "create_issue", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(false)}},
		},
	})
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleBot})

	const workers = 8
	const perWorker = 5
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				if _, err := rig.fw.CallTool(context.Background(), sess, "github__create_issue", nil); !errors.Is(err, ErrPolicyDenied) {
					t.Errorf("CallTool(create_issue) = %v, want ErrPolicyDenied", err)
				}
				if _, err := rig.fw.CallTool(context.Background(), sess, "github__list_issues", nil); err != nil {
					t.Errorf("CallTool(list_issues) = %v, want success", err)
				}
				if _, err := rig.fw.ListTools(context.Background(), sess); err != nil {
					t.Errorf("ListTools = %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if got, want := rig.fw.PolicyDenies(), int64(workers*perWorker); got != want {
		t.Fatalf("PolicyDenies = %d, want %d", got, want)
	}
	if got, want := rig.sink.count(), workers*perWorker; got != want {
		t.Fatalf("audit events = %d, want %d", got, want)
	}
	seqs := map[int64]bool{}
	for _, ev := range rig.sink.snapshot() {
		if seqs[ev.Seq] {
			t.Fatalf("duplicate audit event sequence %d", ev.Seq)
		}
		seqs[ev.Seq] = true
	}
}

func TestFirewallRejectsInvalidSession(t *testing.T) {
	t.Parallel()
	rig := newFirewallRig(t, nil, nil)
	bad := SessionContext{Actor: "agent", Role: "overlord"}
	if _, err := rig.fw.ListTools(context.Background(), bad); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("ListTools = %v, want ErrSessionInvalid", err)
	}
	if _, err := rig.fw.CallTool(context.Background(), bad, "hivework_work_get", nil); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("CallTool = %v, want ErrSessionInvalid", err)
	}
}

func TestFirewallBuiltinWithoutHandler(t *testing.T) {
	t.Parallel()
	rig := newFirewallRig(t, nil, nil)
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if _, err := rig.fw.CallTool(context.Background(), sess, "hivework_work_update", nil); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("CallTool = %v, want ErrUnknownTool for an unhandled builtin", err)
	}
}

func TestFirewallRegisterBuiltinReplacesExisting(t *testing.T) {
	t.Parallel()
	rig := newFirewallRig(t, nil, nil)
	if err := rig.fw.RegisterBuiltin(BuiltinTool{Name: ""}, nil); err == nil {
		t.Fatal("expected an error for an unnamed builtin")
	}
	var called string
	for _, label := range []string{"first", "second"} {
		value := label
		err := rig.fw.RegisterBuiltin(BuiltinTool{
			Name:        "hivework_custom",
			Description: "custom tool",
			ReadOnly:    true,
			BindContext: true,
		}, func(_ context.Context, _ SessionContext, _ map[string]any) (ToolResult, error) {
			called = value
			return TextResult(value), nil
		})
		if err != nil {
			t.Fatalf("RegisterBuiltin: %v", err)
		}
	}
	sess := rig.issue(t, SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	result, err := rig.fw.CallTool(context.Background(), sess, "hivework_custom", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if called != "second" || result.Content[0].Text != "second" {
		t.Fatalf("called = %q, result = %+v, want the replacement handler", called, result)
	}
	count := 0
	for _, tool := range mustListTools(t, rig.fw, sess) {
		if tool.Name == "hivework_custom" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("hivework_custom listed %d times, want 1", count)
	}
}

func TestFirewallUpstreamErrorIsAudited(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.configure = func(_ int, upstream *mockUpstream) {
		upstream.setListErr(errors.New("upstream handshake failed"))
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	t.Cleanup(func() { _ = pool.Close() })
	sink := &recordingSink{}
	fw, err := NewFirewall(pool, WithEventSinks(sink))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	sess, err := fw.IssueSession(SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	list := mustListTools(t, fw, sess)
	if len(list) == 0 {
		t.Fatal("ListTools returned no builtin tools")
	}
	for _, tool := range list {
		if strings.HasPrefix(tool.Name, "github__") {
			t.Fatalf("tools/list included %q from a broken upstream", tool.Name)
		}
	}
	events := sink.byKind(EventKindUpstreamError)
	if len(events) != 1 {
		t.Fatalf("upstream error events = %d, want 1", len(events))
	}
	if !strings.Contains(string(events[0].Payload), "github") {
		t.Errorf("payload = %s, want the server name", events[0].Payload)
	}
}

func TestFirewallFailClosedWhenUpstreamUnavailable(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.configure = func(_ int, upstream *mockUpstream) {
		upstream.setListErr(errors.New("upstream handshake failed"))
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	t.Cleanup(func() { _ = pool.Close() })
	fw, err := NewFirewall(pool)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	sess, err := fw.IssueSession(SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	if _, err := fw.CallTool(context.Background(), sess, "github__list_issues", nil); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("CallTool = %v, want ErrUpstreamDown", err)
	}
	if fw.PolicyDenies() != 0 {
		t.Fatalf("PolicyDenies = %d, want 0 for an infrastructure failure", fw.PolicyDenies())
	}
}
