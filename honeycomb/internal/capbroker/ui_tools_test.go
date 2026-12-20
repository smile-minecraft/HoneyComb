package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// uiFixture is one firewall with a fresh in-memory GenUI runtime behind the
// presentation tools.
type uiFixture struct {
	t        *testing.T
	registry *SessionRegistry
	fw       *Firewall
	rt       *genui.Runtime
}

func newUIFixture(t *testing.T) *uiFixture {
	t.Helper()
	rt, err := genui.NewRuntime(genui.NewMemoryStore())
	if err != nil {
		t.Fatalf("genui.NewRuntime: %v", err)
	}
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, nil, WithVirtualMCPGenUI(rt)); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	return &uiFixture{t: t, registry: registry, fw: fw, rt: rt}
}

func (f *uiFixture) session(sess SessionContext) SessionContext {
	f.t.Helper()
	issued, err := f.registry.Issue(sess)
	if err != nil {
		f.t.Fatalf("Issue(%+v): %v", sess, err)
	}
	return issued
}

func (f *uiFixture) call(sess SessionContext, tool string, args map[string]any) (ToolResult, error) {
	f.t.Helper()
	return f.fw.CallTool(context.Background(), sess, tool, args)
}

func (f *uiFixture) artifact(id string) (protocol.UIArtifact, bool) {
	f.t.Helper()
	artifact, found, err := f.rt.Artifact(context.Background(), id)
	if err != nil {
		f.t.Fatalf("Artifact(%s): %v", id, err)
	}
	return artifact, found
}

func uiBotSession() SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "bot", Role: protocol.RunRoleBot}
}

func uiLeadSession() SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "lead", Role: protocol.RunRoleLead}
}

func uiWorkerSession(workID string) SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", WorkID: workID, Actor: "workbee", Role: protocol.RunRoleWorker}
}

func uiReviewerSession(workID string) SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", WorkID: workID, Actor: "reviewer", Role: protocol.RunRoleReviewer}
}

// uiButtonTree is a stack with a text badge and one button bound to act_refresh.
func uiButtonTree() protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID:   "root",
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{ID: "headline", Type: protocol.UINodeBadge, Text: "review summary"},
			{ID: "refresh", Type: protocol.UINodeButton, Text: "Refresh", ActionID: "act_refresh"},
		},
	}
}

// uiApprovalProps encodes one approval card with the given decision status.
func uiApprovalProps(t *testing.T, status protocol.ApprovalStatus) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      "apr_1",
		Title:           "Merge pull request 59",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          status,
		Summary:         "Touches the plugin host",
		ApproveActionID: "act_approve",
		RejectActionID:  "act_reject",
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	return encoded
}

// uiApprovalTree is a stack carrying one approval card with the given status.
func uiApprovalTree(t *testing.T, status protocol.ApprovalStatus) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:   "root",
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{ID: "approval", Type: protocol.UINodeApproval, Props: uiApprovalProps(t, status)},
		},
	}
}

// uiFormTree is a stack carrying one form node bound to act_submit.
func uiFormTree() protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID:   "root",
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{ID: "form", Type: protocol.UINodeForm, ActionID: "act_submit", Props: json.RawMessage(`{"fields":[{"name":"note"}]}`)},
		},
	}
}

func uiReplyActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{{ActionID: "act_refresh", Target: protocol.UIActionTargetAgentReply, Label: "Refresh"}}
}

func uiNavigateActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{{ActionID: "act_refresh", Target: protocol.UIActionTargetUINavigate, Label: "Refresh"}}
}

func uiApprovalActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{
		{ActionID: "act_approve", Target: protocol.UIActionTargetApprovalDecision, Label: "Approve"},
		{ActionID: "act_reject", Target: protocol.UIActionTargetApprovalDecision, Label: "Reject"},
	}
}

func uiFormActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{{ActionID: "act_submit", Target: protocol.UIActionTargetAgentReply, Label: "Submit"}}
}

// uiRenderCall builds the honeycomb_ui_render arguments for one case.
func uiRenderCall(artifactID string, kind protocol.UISurfaceKind, tree protocol.DeclarativeUINode, actions []protocol.UIResolvedAction, extra map[string]any) map[string]any {
	args := map[string]any{
		"artifactId":      artifactID,
		"surfaceKind":     string(kind),
		"title":           "Review summary",
		"tree":            tree,
		"resolvedActions": actions,
	}
	if kind == protocol.UISurfaceEphemeralSurface {
		args["ttlSeconds"] = 60
	}
	for key, value := range extra {
		args[key] = value
	}
	return args
}

// uiResultText returns the text content of a tool result.
func uiResultText(result ToolResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	return result.Content[len(result.Content)-1].Text
}

// uiDecodedArtifact decodes the JSON document a presentation tool returns.
func uiDecodedArtifact(t *testing.T, result ToolResult) protocol.UIArtifact {
	t.Helper()
	var artifact protocol.UIArtifact
	if err := json.Unmarshal([]byte(uiResultText(result)), &artifact); err != nil {
		t.Fatalf("decode tool result %q: %v", uiResultText(result), err)
	}
	return artifact
}

// uiMatrixCase is one cell of the presentation role matrix.
type uiMatrixCase struct {
	name    string
	session SessionContext
	kind    protocol.UISurfaceKind
	tree    func(t *testing.T) protocol.DeclarativeUINode
	actions []protocol.UIResolvedAction
	extra   map[string]any
	allowed bool
}

// TestUIPresentationRoleMatrix walks every cell of the GenUI presentation role
// matrix: each allowed cell proves the render is stored and each denied cell
// proves the firewall answers ErrPolicyDenied.
func TestUIPresentationRoleMatrix(t *testing.T) {
	t.Parallel()
	button := func(*testing.T) protocol.DeclarativeUINode { return uiButtonTree() }
	form := func(*testing.T) protocol.DeclarativeUINode { return uiFormTree() }
	approval := func(t *testing.T) protocol.DeclarativeUINode {
		return uiApprovalTree(t, protocol.ApprovalStatusPending)
	}
	cases := []uiMatrixCase{
		{name: "L1_bot_allows_inline_summary", session: uiBotSession(), kind: protocol.UISurfaceInline, tree: button, actions: uiReplyActions(), allowed: true},
		{name: "L1_bot_allows_inline_navigate", session: uiBotSession(), kind: protocol.UISurfaceInline, tree: button, actions: uiNavigateActions(), allowed: true},
		{name: "L1_bot_allows_spot_widget_approval", session: uiBotSession(), kind: protocol.UISurfaceSpotWidget, tree: approval, actions: uiApprovalActions(), allowed: true},
		{name: "L1_bot_denies_hex_popover", session: uiBotSession(), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L1_bot_denies_ephemeral_surface", session: uiBotSession(), kind: protocol.UISurfaceEphemeralSurface, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L1_bot_denies_kanban_inspector", session: uiBotSession(), kind: protocol.UISurfaceKanbanInspector, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L1_bot_denies_notification_action", session: uiBotSession(), kind: protocol.UISurfaceNotificationAction, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L1_bot_denies_form_node", session: uiBotSession(), kind: protocol.UISurfaceInline, tree: form, actions: uiFormActions(), allowed: false},
		{name: "L2_lead_allows_inline_form", session: uiLeadSession(), kind: protocol.UISurfaceInline, tree: form, actions: uiFormActions(), allowed: true},
		{name: "L2_lead_allows_spot_widget_approval", session: uiLeadSession(), kind: protocol.UISurfaceSpotWidget, tree: approval, actions: uiApprovalActions(), allowed: true},
		{name: "L2_lead_allows_hex_popover", session: uiLeadSession(), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), allowed: true},
		{name: "L2_lead_allows_kanban_inspector", session: uiLeadSession(), kind: protocol.UISurfaceKanbanInspector, tree: button, actions: uiNavigateActions(), allowed: true},
		{name: "L2_lead_allows_notification_action", session: uiLeadSession(), kind: protocol.UISurfaceNotificationAction, tree: button, actions: uiNavigateActions(), allowed: true},
		{name: "L2_lead_allows_ephemeral_surface", session: uiLeadSession(), kind: protocol.UISurfaceEphemeralSurface, tree: button, actions: uiReplyActions(), allowed: true},
		{name: "L3_worker_allows_own_work_hex_popover", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), allowed: true},
		{name: "L3_worker_allows_own_work_navigate", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiNavigateActions(), allowed: true},
		{name: "L3_worker_allows_own_work_form", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: form, actions: uiFormActions(), allowed: true},
		{name: "L3_worker_denies_ephemeral_surface", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceEphemeralSurface, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_worker_denies_inline", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceInline, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_worker_denies_spot_widget", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceSpotWidget, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_worker_denies_approval_node", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: approval, actions: uiApprovalActions(), allowed: false},
		{name: "L3_worker_denies_approval_decision_target", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiApprovalActions(), allowed: false},
		{name: "L3_worker_denies_without_work_binding", session: uiWorkerSession(""), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_worker_denies_other_work_claim", session: uiWorkerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), extra: map[string]any{"workId": "task-8"}, allowed: false},
		{name: "L3_reviewer_allows_inline_summary", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceInline, tree: button, actions: uiReplyActions(), allowed: true},
		{name: "L3_reviewer_allows_inline_navigate", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceInline, tree: button, actions: uiNavigateActions(), allowed: true},
		{name: "L3_reviewer_allows_inline_approval_card", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceInline, tree: approval, actions: uiApprovalActions(), allowed: true},
		{name: "L3_reviewer_denies_form_node", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceInline, tree: form, actions: uiFormActions(), allowed: false},
		{name: "L3_reviewer_denies_hex_popover", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceHexPopover, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_reviewer_denies_ephemeral_surface", session: uiReviewerSession("task-7"), kind: protocol.UISurfaceEphemeralSurface, tree: button, actions: uiReplyActions(), allowed: false},
		{name: "L3_reviewer_denies_without_work_binding", session: uiReviewerSession(""), kind: protocol.UISurfaceInline, tree: button, actions: uiReplyActions(), allowed: false},
	}
	fixture := newUIFixture(t)
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sess := fixture.session(tc.session)
			args := uiRenderCall("art_"+tc.name, tc.kind, tc.tree(t), tc.actions, tc.extra)
			result, err := fixture.call(sess, UIToolRender, args)
			if tc.allowed {
				if err != nil {
					t.Fatalf("render denied: %v", err)
				}
				if result.IsError {
					t.Fatalf("render tool error = %q, want a stored artifact", uiResultText(result))
				}
				if _, found := fixture.artifact("art_" + tc.name); !found {
					t.Fatal("render succeeded but no artifact was stored")
				}
				return
			}
			if !errors.Is(err, ErrPolicyDenied) {
				t.Fatalf("render error = %v (%q), want ErrPolicyDenied", err, uiResultText(result))
			}
			if _, found := fixture.artifact("art_" + tc.name); found {
				t.Fatal("a denied render stored an artifact")
			}
		})
	}
}

// TestUIPresentationOverwritesIdentity proves the session context is the only
// source of the artifact identity fields: matching claims are overwritten with
// the same value and a contradicting claim is denied.
func TestUIPresentationOverwritesIdentity(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	sess := fixture.session(uiBotSession())
	matching := uiRenderCall("art_identity", protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), map[string]any{
		"projectId":  "alpha",
		"sessionId":  uiSessionID(sess),
		"ownerActor": "bot",
		"ownerTier":  string(protocol.TierBot),
	})
	result, err := fixture.call(sess, UIToolRender, matching)
	if err != nil {
		t.Fatalf("render with matching claims: %v", err)
	}
	if result.IsError {
		t.Fatalf("render tool error = %q", uiResultText(result))
	}
	stored, found := fixture.artifact("art_identity")
	if !found {
		t.Fatal("render did not store the artifact")
	}
	if stored.ProjectID != "alpha" || stored.SessionID != uiSessionID(sess) || stored.OwnerActor != "bot" ||
		stored.OwnerTier != protocol.TierBot || stored.WorkID != "" {
		t.Fatalf("stored identity = %+v, want the session identity", stored)
	}

	forged := []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{name: "cross_project", extra: map[string]any{"projectId": "beta"}, want: "cross-project"},
		{name: "cross_session", extra: map[string]any{"sessionId": "sess-foreign"}, want: "cross-session"},
		{name: "cross_work", extra: map[string]any{"workId": "task-9"}, want: "cross-work"},
		{name: "impersonated_actor", extra: map[string]any{"ownerActor": "lead"}, want: "impersonation"},
		{name: "escalated_tier", extra: map[string]any{"ownerTier": string(protocol.TierLead)}, want: "tier escalation"},
	}
	for _, tc := range forged {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			artifactID := "art_forged_" + tc.name
			args := uiRenderCall(artifactID, protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), tc.extra)
			_, err := fixture.call(sess, UIToolRender, args)
			if !errors.Is(err, ErrPolicyDenied) {
				t.Fatalf("render error = %v, want ErrPolicyDenied", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("reason = %q, want it to mention %q", err.Error(), tc.want)
			}
			if _, found := fixture.artifact(artifactID); found {
				t.Fatal("a forged identity claim stored an artifact")
			}
		})
	}

	t.Run("worker_work_binding_is_forced", func(t *testing.T) {
		worker := fixture.session(uiWorkerSession("task-7"))
		args := uiRenderCall("art_worker_work", protocol.UISurfaceHexPopover, uiButtonTree(), uiReplyActions(), nil)
		if _, err := fixture.call(worker, UIToolRender, args); err != nil {
			t.Fatalf("worker render: %v", err)
		}
		stored, found := fixture.artifact("art_worker_work")
		if !found {
			t.Fatal("worker render did not store the artifact")
		}
		if stored.WorkID != "task-7" || stored.OwnerTier != protocol.TierSubagent || stored.OwnerActor != "workbee" {
			t.Fatalf("stored = %+v, want the worker session identity", stored)
		}
	})
}

// TestUIPresentationRefusesForgedApprovalSignOff proves an agent cannot move an
// approval card out of pending by rendering or patching a decided status.
func TestUIPresentationRefusesForgedApprovalSignOff(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	sess := fixture.session(uiLeadSession())
	const artifactID = "art_approval"
	pending := uiRenderCall(artifactID, protocol.UISurfaceInline, uiApprovalTree(t, protocol.ApprovalStatusPending), uiApprovalActions(), nil)
	if _, err := fixture.call(sess, UIToolRender, pending); err != nil {
		t.Fatalf("render pending approval: %v", err)
	}

	for _, status := range []protocol.ApprovalStatus{protocol.ApprovalStatusApproved, protocol.ApprovalStatusRejected} {
		forged := uiRenderCall(artifactID, protocol.UISurfaceInline, uiApprovalTree(t, status), uiApprovalActions(), nil)
		if _, err := fixture.call(sess, UIToolRender, forged); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("render %s approval = %v, want ErrPolicyDenied", status, err)
		}
	}

	for _, status := range []protocol.ApprovalStatus{protocol.ApprovalStatusApproved, protocol.ApprovalStatusRejected} {
		props := uiApprovalProps(t, status)
		args := uiPatchCall(artifactID, 1, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetProps, NodeID: "approval", Props: props}})
		if _, err := fixture.call(sess, UIToolPatch, args); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("patch to %s status = %v, want ErrPolicyDenied", status, err)
		}
	}

	stored, found := fixture.artifact(artifactID)
	if !found {
		t.Fatal("the pending artifact disappeared")
	}
	if stored.Revision != 1 {
		t.Fatalf("revision = %d, want 1 after refused sign-offs", stored.Revision)
	}
	var decoded protocol.ApprovalProps
	for i := range stored.Tree.Children {
		if stored.Tree.Children[i].ID == "approval" {
			if err := json.Unmarshal(stored.Tree.Children[i].Props, &decoded); err != nil {
				t.Fatalf("decode stored approval props: %v", err)
			}
		}
	}
	if decoded.Status != protocol.ApprovalStatusPending {
		t.Fatalf("stored approval status = %q, want pending", decoded.Status)
	}
}

// TestUIPresentationPatchFlow proves a patch is applied at the exact base
// revision, reports a stale revision as a tool error, and cannot widen what the
// calling role may present.
func TestUIPresentationPatchFlow(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	sess := fixture.session(uiBotSession())
	const artifactID = "art_patch"
	args := uiRenderCall(artifactID, protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), nil)
	if _, err := fixture.call(sess, UIToolRender, args); err != nil {
		t.Fatalf("render: %v", err)
	}

	first := "Reload"
	patchArgs := uiPatchCall(artifactID, 1, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "refresh", Text: &first}})
	result, err := fixture.call(sess, UIToolPatch, patchArgs)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if result.IsError {
		t.Fatalf("patch tool error = %q", uiResultText(result))
	}
	stored := uiDecodedArtifact(t, result)
	if stored.Revision != 2 || stored.Tree.Children[1].Text != "Reload" {
		t.Fatalf("patched artifact = %+v, want revision 2 with text Reload", stored)
	}

	t.Run("stale base revision is refused without a change", func(t *testing.T) {
		second := "Again"
		stale := uiPatchCall(artifactID, 1, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "refresh", Text: &second}})
		result, err := fixture.call(sess, UIToolPatch, stale)
		if err != nil {
			t.Fatalf("stale patch returned a transport error: %v", err)
		}
		if !result.IsError {
			t.Fatalf("stale patch result = %+v, want a tool error", result)
		}
		current, found := fixture.artifact(artifactID)
		if !found || current.Revision != 2 || current.Tree.Children[1].Text != "Reload" {
			t.Fatalf("artifact changed after a stale patch: %+v", current)
		}
	})

	t.Run("a patch cannot add a form a bot may not present", func(t *testing.T) {
		form := protocol.DeclarativeUINode{ID: "form", Type: protocol.UINodeForm, ActionID: "act_submit"}
		widening := uiPatchCall(artifactID, 2, []protocol.UIPatchOperation{{
			Op:       protocol.UIPatchOpInsert,
			ParentID: "root",
			Node:     &form,
		}})
		if _, err := fixture.call(sess, UIToolPatch, widening); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("widening patch = %v, want ErrPolicyDenied", err)
		}
		current, found := fixture.artifact(artifactID)
		if !found || current.Revision != 2 || len(current.Tree.Children) != 2 {
			t.Fatalf("artifact changed after a denied patch: %+v", current)
		}
	})

	t.Run("unknown artifact is a tool error", func(t *testing.T) {
		text := "Nope"
		missing := uiPatchCall("art_missing", 1, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "refresh", Text: &text}})
		result, err := fixture.call(sess, UIToolPatch, missing)
		if err != nil {
			t.Fatalf("missing patch returned a transport error: %v", err)
		}
		if !result.IsError {
			t.Fatalf("missing patch result = %+v, want a tool error", result)
		}
	})

	t.Run("another session cannot patch the artifact", func(t *testing.T) {
		text := "Hijacked"
		other := fixture.session(uiLeadSession())
		cross := uiPatchCall(artifactID, 2, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "refresh", Text: &text}})
		if _, err := fixture.call(other, UIToolPatch, cross); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("cross-session patch = %v, want ErrPolicyDenied", err)
		}
		current, found := fixture.artifact(artifactID)
		if !found || current.Revision != 2 || current.Tree.Children[1].Text != "Reload" {
			t.Fatalf("artifact changed after a cross-session patch: %+v", current)
		}
	})
}

// uiPatchCall builds the honeycomb_ui_patch arguments.
func uiPatchCall(artifactID string, baseRevision int, ops []protocol.UIPatchOperation) map[string]any {
	return map[string]any{
		"artifactId":   artifactID,
		"baseRevision": baseRevision,
		"patch":        protocol.UIPatch{Ops: ops},
	}
}

// TestUIPresentationSurfaceLifecycle proves honeycomb_ui_surface opens, updates
// and closes an ephemeral surface for a lead and is refused to every other role.
func TestUIPresentationSurfaceLifecycle(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	lead := fixture.session(uiLeadSession())
	const artifactID = "surface_1"

	open := uiRenderCall(artifactID, protocol.UISurfaceEphemeralSurface, uiButtonTree(), uiReplyActions(), map[string]any{"op": "open"})
	if _, err := fixture.call(lead, UIToolSurface, open); err != nil {
		t.Fatalf("surface open: %v", err)
	}
	opened, found := fixture.artifact(artifactID)
	if !found || opened.SurfaceKind != protocol.UISurfaceEphemeralSurface || opened.Revision != 1 || opened.TTLSeconds != 60 {
		t.Fatalf("opened surface = %+v, want an ephemeral surface at revision 1 with a 60s TTL", opened)
	}

	updated := uiRenderCall(artifactID, protocol.UISurfaceInline, uiFormTree(), uiFormActions(), map[string]any{"op": "update", "ttlSeconds": 120})
	if _, err := fixture.call(lead, UIToolSurface, updated); err != nil {
		t.Fatalf("surface update: %v", err)
	}
	current, found := fixture.artifact(artifactID)
	if !found || current.Revision != 2 || current.TTLSeconds != 120 || current.SurfaceKind != protocol.UISurfaceEphemeralSurface {
		t.Fatalf("updated surface = %+v, want revision 2, a 120s TTL and the ephemeral kind forced", current)
	}

	for _, tc := range []struct {
		name    string
		session SessionContext
	}{
		{name: "bot", session: uiBotSession()},
		{name: "worker", session: uiWorkerSession("task-7")},
		{name: "reviewer", session: uiReviewerSession("task-7")},
	} {
		tc := tc
		t.Run("denies_ephemeral_surface_to_"+tc.name, func(t *testing.T) {
			sess := fixture.session(tc.session)
			id := "surface_" + tc.name
			args := uiRenderCall(id, protocol.UISurfaceEphemeralSurface, uiButtonTree(), uiReplyActions(), map[string]any{"op": "open"})
			if _, err := fixture.call(sess, UIToolSurface, args); !errors.Is(err, ErrPolicyDenied) {
				t.Fatalf("surface open = %v, want ErrPolicyDenied", err)
			}
			if _, found := fixture.artifact(id); found {
				t.Fatal("a denied surface open stored an artifact")
			}
			closeArgs := map[string]any{"op": "close", "artifactId": artifactID}
			if _, err := fixture.call(sess, UIToolSurface, closeArgs); !errors.Is(err, ErrPolicyDenied) {
				t.Fatalf("foreign surface close = %v, want ErrPolicyDenied", err)
			}
		})
	}

	closedResult, err := fixture.call(lead, UIToolSurface, map[string]any{"op": "close", "artifactId": artifactID, "reason": "done"})
	if err != nil {
		t.Fatalf("surface close: %v", err)
	}
	if closedResult.IsError || !strings.Contains(uiResultText(closedResult), `"closed":true`) {
		t.Fatalf("close result = %q, want a closed acknowledgement", uiResultText(closedResult))
	}
	if _, found := fixture.artifact(artifactID); found {
		t.Fatal("a closed surface is still open")
	}
}

// TestUIPresentationToolsAreListedForReadOnlyRoles proves the presentation tools
// are safe presentation tools, listed with a read-only hint even for a bot.
func TestUIPresentationToolsAreListedForReadOnlyRoles(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	sess := fixture.session(uiBotSession())
	tools, err := fixture.fw.ListTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	listed := make(map[string]ExposedTool, len(tools))
	for _, tool := range tools {
		listed[tool.Name] = tool
	}
	for _, name := range []string{UIToolRender, UIToolPatch, UIToolSurface} {
		if !IsPresentationTool(name) {
			t.Fatalf("IsPresentationTool(%q) = false, want true", name)
		}
		tool, ok := listed[name]
		if !ok {
			t.Fatalf("tools/list for a bot omitted %q", name)
		}
		if !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint {
			t.Fatalf("%s annotations = %+v, want a read-only non-destructive hint", name, tool.Annotations)
		}
	}
	if IsPresentationTool("hivework_write") {
		t.Fatal("IsPresentationTool(hivework_write) = true, want false")
	}
}

// TestUIPresentationWithoutRuntime proves the presentation tools stay callable
// but answer with a tool error until a runtime is attached.
func TestUIPresentationWithoutRuntime(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, nil); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	sess, err := registry.Issue(uiBotSession())
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	args := uiRenderCall("art_no_runtime", protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), nil)
	result, err := fw.CallTool(context.Background(), sess, UIToolRender, args)
	if err != nil {
		t.Fatalf("CallTool returned a transport error: %v", err)
	}
	if !result.IsError || !strings.Contains(uiResultText(result), "not configured") {
		t.Fatalf("result = %+v, want a not configured tool error", result)
	}
}

// TestUISessionIDFallbackIsHashedAndBounded pins that a session without a token
// still gets a stable GenUI session id, and that no actor name can push that id
// past genui.MaxSessionIDLength or leak into it.
func TestUISessionIDFallbackIsHashedAndBounded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("actor-", 100)
	derived := uiSessionID(SessionContext{Actor: long})
	if derived == "" {
		t.Fatal("a session with an actor and no token must still get a GenUI session id")
	}
	if len(derived) > genui.MaxSessionIDLength {
		t.Fatalf("session id is %d bytes, want at most %d", len(derived), genui.MaxSessionIDLength)
	}
	if strings.Contains(derived, strings.Repeat("actor-", 3)) {
		t.Fatalf("the session id carries the raw actor name: %q", derived)
	}
	if again := uiSessionID(SessionContext{Actor: long}); again != derived {
		t.Fatalf("the derived id is not stable: %q vs %q", again, derived)
	}
	if other := uiSessionID(SessionContext{Actor: long + "x"}); other == derived {
		t.Fatalf("two different actors share the session id %q", derived)
	}
	if token := uiSessionID(SessionContext{Token: long, Actor: long}); len(token) > genui.MaxSessionIDLength || strings.Contains(token, strings.Repeat("actor-", 3)) {
		t.Fatalf("a token session derived an unbounded id: %q", token)
	}
	if empty := uiSessionID(SessionContext{}); empty != "" {
		t.Fatalf("a session with neither token nor actor derived %q, want no GenUI session", empty)
	}
}
