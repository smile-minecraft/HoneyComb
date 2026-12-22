package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The identifiers of the acceptance fixture the agent renders through the
// VirtualMCP presentation tools.
const (
	acceptArtifactID      = "art_accept_rollout"
	acceptStackNodeID     = "stack_accept_rollout"
	acceptMarkdownID      = "md_accept_rollout"
	acceptReplyActionID   = "act_accept_ask"
	acceptApprovalID      = "approval_accept_escalation"
	acceptApproveActionID = "act_accept_approve"
	acceptRejectActionID  = "act_accept_reject"
	acceptCodeArtifact    = "art_accept_code"
	acceptCodeNodeID      = "code_accept_lines"
	acceptDiffArtifact    = "art_accept_diff"
	acceptDiffNodeID      = "diff_accept_revisions"
	acceptFormNodeID      = "form_accept_note"
	acceptFormActionID    = "act_accept_note"
	acceptProjectID       = "prj_acceptance"
	acceptWorkID          = "work_acceptance"
)

// acceptanceSession is one broker session of a run role bound to the acceptance
// project and work item.
func acceptanceSession(t *testing.T, fw *capbroker.Firewall, actor, role string) capbroker.SessionContext {
	t.Helper()
	session, err := fw.IssueSession(capbroker.SessionContext{
		Actor:     actor,
		Role:      role,
		ProjectID: acceptProjectID,
		WorkID:    acceptWorkID,
	})
	if err != nil {
		t.Fatalf("IssueSession(%s) error = %v", role, err)
	}
	return session
}

// acceptanceEndpoint reads the capability firewall and the VirtualMCP
// endpoint the daemon itself wired to its GenUI runtime. The fixture never
// builds its own: a daemon that stops exposing GenUI through the virtual MCP
// fails here instead of passing on an endpoint the test assembled.
func acceptanceEndpoint(t *testing.T, daemon *Daemon) (*capbroker.Firewall, *capbroker.VirtualMCP) {
	t.Helper()
	fw := daemon.Firewall()
	endpoint := daemon.VirtualMCP()
	if fw == nil || endpoint == nil {
		t.Fatalf("daemon Firewall()/VirtualMCP() = %v / %v, want the endpoint the daemon wired", fw, endpoint)
	}
	return fw, endpoint
}

// mcpToolAnswer is the JSON-RPC envelope of one VirtualMCP answer.
type mcpToolAnswer struct {
	Result *capbroker.ToolResult `json:"result"`
	Error  *mcpToolError         `json:"error"`
}

// mcpToolError is the JSON-RPC error object of one VirtualMCP answer.
type mcpToolError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// callMCPTool posts one tools/call to the VirtualMCP endpoint of a session.
func callMCPTool(t *testing.T, endpoint http.Handler, token, tool string, args map[string]any) mcpToolAnswer {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		t.Fatalf("encode the tool call: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp/"+token, bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	endpoint.ServeHTTP(recorder, req)
	var answer mcpToolAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode the tool answer %q: %v", recorder.Body.String(), err)
	}
	return answer
}

// mcpToolPayload decodes the JSON document one successful tool result carries.
func mcpToolPayload(t *testing.T, answer mcpToolAnswer, dst any) {
	t.Helper()
	if answer.Error != nil {
		t.Fatalf("the tool call failed: %d %s", answer.Error.Code, answer.Error.Message)
	}
	if answer.Result == nil || len(answer.Result.Content) == 0 {
		t.Fatalf("the tool answer carries no result: %+v", answer)
	}
	if answer.Result.IsError {
		t.Fatalf("the tool call reported an error: %q", answer.Result.Content[0].Text)
	}
	if err := json.Unmarshal([]byte(answer.Result.Content[0].Text), dst); err != nil {
		t.Fatalf("decode the tool payload %q: %v", answer.Result.Content[0].Text, err)
	}
}

// mcpToolFailure reports the failure of a refused tool call, whether the refusal
// came as a JSON-RPC error or as an error tool result.
func mcpToolFailure(t *testing.T, answer mcpToolAnswer) (code int, message string) {
	t.Helper()
	if answer.Error != nil {
		return answer.Error.Code, answer.Error.Message
	}
	if answer.Result == nil || len(answer.Result.Content) == 0 {
		t.Fatalf("the tool answer carries neither a result nor an error: %+v", answer)
	}
	if !answer.Result.IsError {
		t.Fatalf("the tool call succeeded: %q", answer.Result.Content[0].Text)
	}
	return 0, answer.Result.Content[0].Text
}

// acceptanceRolloutTree is the inline artifact an agent renders: a markdown body
// and the reply action a button exposes.
func acceptanceRolloutTree(t *testing.T) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:    acceptStackNodeID,
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:    acceptMarkdownID,
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"Rollout **step 1** of 3 is green."}`),
			},
			{
				ID:       acceptReplyActionID,
				Type:     protocol.UINodeButton,
				Text:     "Ask the agent",
				ActionID: acceptReplyActionID,
				Props:    json.RawMessage(`{"variant":"primary"}`),
			},
		},
	}
}

// textPointer returns a pointer to value, for the optional patch fields.
func textPointer(value string) *string { return &value }

// loggedGenUIEvent is the part of one logged gateway event the acceptance tests
// read.
type loggedGenUIEvent struct {
	Seq     int64
	BootID  string
	Payload json.RawMessage
}

// genuiEventsOfType decodes every event of the daemon event log that carries one
// GenUI event type.
func genuiEventsOfType(t *testing.T, daemon *Daemon, kind protocol.GenUIEventType) []loggedGenUIEvent {
	t.Helper()
	stored, err := daemon.events.ListAfter(testContext(t), 0)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	out := make([]loggedGenUIEvent, 0, len(stored))
	for _, ev := range stored {
		if ev.Type != string(kind) {
			continue
		}
		out = append(out, loggedGenUIEvent{Seq: ev.Seq, BootID: ev.BootID, Payload: ev.Payload})
	}
	return out
}

// TestGenUIVirtualMCPRenderAndPatchReachTheDaemonGateway is the closed loop of
// the agent side of GenUI: an agent calls the VirtualMCP presentation tools, the
// runtime stores the artifact, and every gateway client sees it in the snapshot
// and on the event log it resumes from.
func TestGenUIVirtualMCPRenderAndPatchReachTheDaemonGateway(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	fw, endpoint := acceptanceEndpoint(t, daemon)
	lead := acceptanceSession(t, fw, "agent-lead", protocol.RunRoleLead)

	renderPayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptArtifactID,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout status",
		"tree":        acceptanceRolloutTree(t),
		"resolvedActions": []map[string]any{
			{"actionId": acceptReplyActionID, "label": "Ask the agent", "target": string(protocol.UIActionTargetAgentReply)},
		},
	})
	var rendered protocol.UIArtifact
	mcpToolPayload(t, renderPayload, &rendered)
	if rendered.Revision != 1 || rendered.ID != acceptArtifactID {
		t.Fatalf("rendered artifact = %+v, want revision 1 of %q", rendered, acceptArtifactID)
	}
	if rendered.OwnerTier != protocol.TierLead || rendered.OwnerActor != "agent-lead" {
		t.Fatalf("rendered identity = %s %s, want the lead session identity", rendered.OwnerTier, rendered.OwnerActor)
	}

	// The desktop and mobile gateways read the card from the snapshot.
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	served := artifactByID(t, snapshot, acceptArtifactID)
	if served.Revision != rendered.Revision || served.SessionID != rendered.SessionID {
		t.Fatalf("snapshot artifact = %+v, want the rendered revision of its session", served)
	}
	if snapshot.BootID != daemon.events.BootID() || snapshot.LastSeq != daemon.events.LastSeq() {
		t.Fatalf("snapshot cursor = %s/%d, want the gateway cursor %s/%d",
			snapshot.BootID, snapshot.LastSeq, daemon.events.BootID(), daemon.events.LastSeq())
	}
	upserted := genuiEventsOfType(t, daemon, protocol.GenUIEventArtifactUpserted)
	if len(upserted) != 1 {
		t.Fatalf("artifact.upserted events = %d, want the one render", len(upserted))
	}
	if upserted[0].Seq > snapshot.LastSeq {
		t.Fatalf("snapshot cursor %d is behind the render event %d", snapshot.LastSeq, upserted[0].Seq)
	}

	// A patch from the same agent reaches the same clients one revision later.
	patchPayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolPatch, map[string]any{
		"artifactId":   acceptArtifactID,
		"baseRevision": rendered.Revision,
		"patch": protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: acceptReplyActionID, Text: textPointer("Ask the rollout lead")},
		}},
	})
	var patched protocol.UIArtifact
	mcpToolPayload(t, patchPayload, &patched)
	if patched.Revision != rendered.Revision+1 {
		t.Fatalf("patched revision = %d, want %d", patched.Revision, rendered.Revision+1)
	}
	after, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the patch error = %v", err)
	}
	if got := artifactByID(t, after, acceptArtifactID); got.Revision != patched.Revision {
		t.Fatalf("snapshot revision after the patch = %d, want %d", got.Revision, patched.Revision)
	}
	if events := genuiEventsOfType(t, daemon, protocol.GenUIEventArtifactPatched); len(events) != 1 {
		t.Fatalf("artifact.patched events = %d, want the one patch", len(events))
	}

	// A patch against a base revision the client no longer holds is refused and
	// leaves the stored artifact alone, which is what lets the client refetch.
	stalePayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolPatch, map[string]any{
		"artifactId":   acceptArtifactID,
		"baseRevision": rendered.Revision,
		"patch": protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: acceptReplyActionID, Text: textPointer("stale write")},
		}},
	})
	if _, message := mcpToolFailure(t, stalePayload); message == "" {
		t.Fatal("the stale patch was refused without a message")
	}
	final, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the stale patch error = %v", err)
	}
	if got := artifactByID(t, final, acceptArtifactID); got.Revision != patched.Revision {
		t.Fatalf("revision after the refused patch = %d, want %d", got.Revision, patched.Revision)
	}
}

// acceptanceEscalationTree is the escalation card a bot or reviewer may present:
// an approval node whose decisions are bound to the resolved actions.
func acceptanceEscalationTree(t *testing.T) protocol.DeclarativeUINode {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      acceptApprovalID,
		Title:           "Escalate the rollout",
		Summary:         "The bot asks the operator to release the rollout.",
		Risk:            protocol.ApprovalRiskLow,
		Status:          protocol.ApprovalStatusPending,
		ApproveActionID: acceptApproveActionID,
		RejectActionID:  acceptRejectActionID,
	})
	if err != nil {
		t.Fatalf("encode the approval props: %v", err)
	}
	return protocol.DeclarativeUINode{
		ID:    acceptStackNodeID,
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{ID: acceptApprovalID, Type: protocol.UINodeApproval, Props: props},
		},
	}
}

// policyDeniedCode is the JSON-RPC code the broker firewall answers with when a
// run role presents beyond its matrix row.
const policyDeniedCode = -32003

// acceptanceFormTree is an artifact tree carrying a form node.
func acceptanceFormTree(t *testing.T) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:   acceptStackNodeID,
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{ID: "form_accept_role", Type: protocol.UINodeForm},
		},
	}
}

// TestGenUIFirewallHoldsBotAndReviewerPresentationRoles proves the L1 bot and
// the L3 reviewer cannot present beyond their matrix rows: the refusal comes
// from the firewall on the VirtualMCP path and nothing is stored.
func TestGenUIFirewallHoldsBotAndReviewerPresentationRoles(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	fw, endpoint := acceptanceEndpoint(t, daemon)

	bot := acceptanceSession(t, fw, "bot-l1", protocol.RunRoleBot)
	reviewer := acceptanceSession(t, fw, "reviewer-l3", protocol.RunRoleReviewer)

	// A bot may present inline cards but never a form an operator could type
	// into on its behalf.
	botForm := callMCPTool(t, endpoint, bot.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_bot_form",
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Bot form",
		"tree":        acceptanceFormTree(t),
	})
	if code, message := mcpToolFailure(t, botForm); code != policyDeniedCode || !strings.Contains(message, "may not present form node") {
		t.Fatalf("bot form render = code %d %q, want the firewall refusal", code, message)
	}

	// A bot may not open a full-surface card either.
	botDeck := callMCPTool(t, endpoint, bot.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_bot_deck",
		"surfaceKind": string(protocol.UISurfaceKanbanInspector),
		"title":       "Bot deck",
		"tree":        acceptanceRolloutTree(t),
	})
	if code, message := mcpToolFailure(t, botDeck); code != policyDeniedCode || !strings.Contains(message, "may not present surface kind") {
		t.Fatalf("bot deck render = code %d %q, want the firewall refusal", code, message)
	}

	// A reviewer may present an inline card but not a hex popover over the map,
	// and not a form.
	reviewerPopover := callMCPTool(t, endpoint, reviewer.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_reviewer_popover",
		"surfaceKind": string(protocol.UISurfaceHexPopover),
		"title":       "Reviewer popover",
		"tree":        acceptanceRolloutTree(t),
	})
	if code, message := mcpToolFailure(t, reviewerPopover); code != policyDeniedCode || !strings.Contains(message, "may not present surface kind") {
		t.Fatalf("reviewer popover render = code %d %q, want the firewall refusal", code, message)
	}
	reviewerForm := callMCPTool(t, endpoint, reviewer.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_reviewer_form",
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Reviewer form",
		"tree":        acceptanceFormTree(t),
	})
	if code, message := mcpToolFailure(t, reviewerForm); code != policyDeniedCode || !strings.Contains(message, "may not present form node") {
		t.Fatalf("reviewer form render = code %d %q, want the firewall refusal", code, message)
	}

	// The refusals left nothing behind: the snapshot stays empty, so no client
	// ever saw the out-of-role cards.
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if len(snapshot.Artifacts) != 0 {
		t.Fatalf("snapshot artifacts = %d, want none after the refusals", len(snapshot.Artifacts))
	}
	if events := genuiEventsOfType(t, daemon, protocol.GenUIEventArtifactUpserted); len(events) != 0 {
		t.Fatalf("artifact.upserted events = %d, want none after the refusals", len(events))
	}

	// The same roles keep what their matrix row grants them: both may present
	// an inline card bound to their own work item with an approval action.
	for _, role := range []struct {
		name    string
		session capbroker.SessionContext
		tier    protocol.AgentTier
	}{
		{name: "bot", session: bot, tier: protocol.TierBot},
		{name: "reviewer", session: reviewer, tier: protocol.TierSubagent},
	} {
		payload := callMCPTool(t, endpoint, role.session.Token, capbroker.UIToolRender, map[string]any{
			"artifactId":  "art_accept_" + role.name + "_inline",
			"surfaceKind": string(protocol.UISurfaceInline),
			"title":       "Escalation",
			"tree":        acceptanceEscalationTree(t),
			"resolvedActions": []map[string]any{
				{"actionId": acceptApproveActionID, "label": "Approve", "target": string(protocol.UIActionTargetApprovalDecision)},
				{"actionId": acceptRejectActionID, "label": "Reject", "target": string(protocol.UIActionTargetApprovalDecision)},
			},
		})
		var stored protocol.UIArtifact
		mcpToolPayload(t, payload, &stored)
		if stored.WorkID != acceptWorkID || stored.OwnerTier != role.tier || stored.OwnerActor != role.session.Actor {
			t.Fatalf("%s inline card = %+v, want the work-bound card of its own tier and actor", role.name, stored)
		}
	}
}

// acceptanceLiteralTree is the code and diff card whose literal revisions carry
// markup: a renderer must show those bytes verbatim, never run them.
func acceptanceLiteralTree(t *testing.T) protocol.DeclarativeUINode {
	t.Helper()
	return protocol.DeclarativeUINode{
		ID:   acceptStackNodeID,
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{
				ID:    acceptCodeNodeID,
				Type:  protocol.UINodeCodeView,
				Props: json.RawMessage(`{"language":"html","lines":["<svg onload=alert(1)>","<button onclick=steal()>Pay</button>","const total = 1;"]}`),
			},
			{
				ID:    acceptDiffNodeID,
				Type:  protocol.UINodeDiffView,
				Props: json.RawMessage(`{"path":"web/index.html","oldText":"<svg width=1><rect/></svg>","newText":"<svg width=2 onclick=track()><rect/></svg>"}`),
			},
		},
	}
}

// TestGenUILiteralMarkupPassesWhileEmojiAndInlineHandlersAreRefused is the
// screening boundary of the presentation surface: markup inside the literal
// revisions of codeView and diffView is stored verbatim, an emoji anywhere in the
// card is refused, and an inline event handler key never becomes a prop.
func TestGenUILiteralMarkupPassesWhileEmojiAndInlineHandlersAreRefused(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	fw, endpoint := acceptanceEndpoint(t, daemon)
	lead := acceptanceSession(t, fw, "agent-lead", protocol.RunRoleLead)

	payload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptCodeArtifact,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout diff",
		"tree":        acceptanceLiteralTree(t),
	})
	var stored protocol.UIArtifact
	mcpToolPayload(t, payload, &stored)
	codeLines := propStringSlice(t, nodeByID(t, stored.Tree, acceptCodeNodeID), "lines")
	if len(codeLines) != 3 || codeLines[0] != "<svg onload=alert(1)>" || codeLines[1] != "<button onclick=steal()>Pay</button>" {
		t.Fatalf("stored code view lines = %q, want the literal markup kept verbatim", codeLines)
	}
	if newText := propString(t, nodeByID(t, stored.Tree, acceptDiffNodeID), "newText"); newText != "<svg width=2 onclick=track()><rect/></svg>" {
		t.Fatalf("stored diff view newText = %q, want the literal revision kept verbatim", newText)
	}

	// Every client reads the same verbatim bytes back from the snapshot.
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	served := artifactByID(t, snapshot, acceptCodeArtifact)
	if newText := propString(t, nodeByID(t, served.Tree, acceptDiffNodeID), "newText"); newText != "<svg width=2 onclick=track()><rect/></svg>" {
		t.Fatalf("served diff view newText = %q, want the literal revision", newText)
	}

	// An emoji in a prose node is refused before anything is stored.
	emojiTree := protocol.DeclarativeUINode{
		ID:   acceptStackNodeID,
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{
				ID:    acceptMarkdownID,
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"Rollout is green \u2705"}`),
			},
		},
	}
	emojiPayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_emoji",
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Emoji card",
		"tree":        emojiTree,
	})
	if _, message := mcpToolFailure(t, emojiPayload); !strings.Contains(message, "emoji") {
		t.Fatalf("emoji render refusal = %q, want an emoji refusal", message)
	}

	// An emoji in the literal body of a code view is refused too.
	literalEmoji := protocol.DeclarativeUINode{
		ID:    acceptCodeNodeID,
		Type:  protocol.UINodeCodeView,
		Props: json.RawMessage(`{"language":"text","lines":["shipped \ud83d\ude80"]}`),
	}
	literalEmojiPayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_literal_emoji",
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Emoji code",
		"tree":        literalEmoji,
	})
	if _, message := mcpToolFailure(t, literalEmojiPayload); !strings.Contains(message, "emoji") {
		t.Fatalf("literal emoji render refusal = %q, want an emoji refusal", message)
	}

	// An inline event handler never becomes a prop key of a stored node.
	handlerProps := protocol.DeclarativeUINode{
		ID:    acceptMarkdownID,
		Type:  protocol.UINodeButton,
		Text:  "Pay",
		Props: json.RawMessage(`{"onclick":"steal()"}`),
	}
	handlerPayload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  "art_accept_handler",
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Handler card",
		"tree":        handlerProps,
	})
	if _, message := mcpToolFailure(t, handlerPayload); message == "" {
		t.Fatal("the inline event handler prop was accepted")
	}

	// None of the refusals reached the store or the event log.
	after, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the refusals error = %v", err)
	}
	if len(after.Artifacts) != 1 {
		t.Fatalf("snapshot artifacts = %d, want only the literal markup card", len(after.Artifacts))
	}
	if events := genuiEventsOfType(t, daemon, protocol.GenUIEventArtifactUpserted); len(events) != 1 {
		t.Fatalf("artifact.upserted events = %d, want only the literal markup card", len(events))
	}
}

// propString decodes one string prop of a node.
func propString(t *testing.T, node protocol.DeclarativeUINode, key string) string {
	t.Helper()
	props := propMap(t, node)
	value, ok := props[key].(string)
	if !ok {
		t.Fatalf("node %q prop %q = %#v, want a string", node.ID, key, props[key])
	}
	return value
}

// propStringSlice decodes one string-list prop of a node.
func propStringSlice(t *testing.T, node protocol.DeclarativeUINode, key string) []string {
	t.Helper()
	props := propMap(t, node)
	raw, ok := props[key].([]any)
	if !ok {
		t.Fatalf("node %q prop %q = %#v, want a string list", node.ID, key, props[key])
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("node %q prop %q item = %#v, want a string", node.ID, key, item)
		}
		out = append(out, text)
	}
	return out
}

// propMap decodes the props of one node.
func propMap(t *testing.T, node protocol.DeclarativeUINode) map[string]any {
	t.Helper()
	var props map[string]any
	if err := json.Unmarshal(node.Props, &props); err != nil {
		t.Fatalf("decode the props of node %q: %v", node.ID, err)
	}
	return props
}

// nodeByID finds one node of an artifact tree by its id.
func nodeByID(t *testing.T, root protocol.DeclarativeUINode, id string) protocol.DeclarativeUINode {
	t.Helper()
	if root.ID == id {
		return root
	}
	for _, child := range root.Children {
		if found := findNode(child, id); found != nil {
			return *found
		}
	}
	t.Fatalf("node %q is missing from the artifact tree", id)
	return protocol.DeclarativeUINode{}
}

// findNode walks one subtree looking for the node id.
func findNode(node protocol.DeclarativeUINode, id string) *protocol.DeclarativeUINode {
	if node.ID == id {
		return &node
	}
	for _, child := range node.Children {
		if found := findNode(child, id); found != nil {
			return found
		}
	}
	return nil
}

// acceptanceSeedDecidedCard renders one escalation card through a runtime that
// applies decisions and approves it, so the store on disk holds a decided card.
func acceptanceSeedDecidedCard(t *testing.T, dir string) protocol.UIArtifact {
	t.Helper()
	ctx := testContext(t)
	store, err := genui.NewFileStore(filepath.Join(dir, genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	seed, err := genui.NewRuntime(store,
		genui.WithClock(func() time.Time { return testTime }),
		genui.WithActionRouter(genui.ActionRouterFunc(genuiDecidingRouter)))
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	rendered, err := seed.Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	ack, err := seed.HandleAction(ctx, "human:seed", protocol.UIActionEvent{
		RequestID:       "req_accept_seed",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:seed",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("seeded decision ack = %+v, want delivered", ack)
	}
	decided, found, err := seed.Artifact(ctx, genuiTestArtifactID)
	if err != nil || !found {
		t.Fatalf("Artifact() = %v, %v, want the decided card", found, err)
	}
	return decided
}

// acceptanceRestartGoldenPath is the shared restart snapshot fixture: the
// genui.snapshot of the boot that replaced the seeded one, with the decided
// card it restored. The phone and the desktop clients replay the very same file
// in their own tests, so a drift in what a restarted daemon serves fails here
// first.
var acceptanceRestartGoldenPath = filepath.Join("testdata", "genui_restart_snapshot.golden.json")

// acceptanceGoldenBootID stands in for the boot id of the restarted daemon,
// which it mints when it starts. The clients compare boot ids for equality and
// nothing else, so the fixture keeps a stable placeholder where the real value
// would be and every other field is the daemon's own.
const acceptanceGoldenBootID = "boot-restarted-acceptance"

// acceptanceUpdateGolden is the -update flag of this package's tests: it
// rewrites the shared restart snapshot fixture from the daemon under test. A
// regular run only reads the fixture, so a snapshot that drifted fails the test
// instead of quietly rewriting the file it checks against.
var acceptanceUpdateGolden = flag.Bool("update", false, "rewrite the shared GenUI restart snapshot fixture")

// acceptanceRestartGolden encodes the snapshot a restarted daemon serves the
// way the shared fixture stores it: indented, one trailing newline, and the
// boot id the restarted daemon minted replaced by the placeholder the clients
// read back.
func acceptanceRestartGolden(t *testing.T, snapshot protocol.GenUISnapshot) []byte {
	t.Helper()
	snapshot.BootID = acceptanceGoldenBootID
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatalf("encode the restarted snapshot: %v", err)
	}
	return append(encoded, '\n')
}

// acceptanceCheckRestartGolden compares the snapshot a restarted daemon serves
// with the shared fixture the phone and the desktop replay, or rewrites the
// fixture when the test runs with -update.
func acceptanceCheckRestartGolden(t *testing.T, snapshot protocol.GenUISnapshot) {
	t.Helper()
	got := acceptanceRestartGolden(t, snapshot)
	if *acceptanceUpdateGolden {
		if err := os.WriteFile(acceptanceRestartGoldenPath, got, 0o644); err != nil {
			t.Fatalf("write %s: %v", acceptanceRestartGoldenPath, err)
		}
		return
	}
	want, err := os.ReadFile(acceptanceRestartGoldenPath)
	if err != nil {
		t.Fatalf("read the shared restart snapshot %s: %v\nthe restarted daemon serves:\n%s", acceptanceRestartGoldenPath, err, got)
	}
	// A checkout without line-ending conversion may hand the fixture over with
	// CRLF line endings; the snapshot itself is the same JSON either way.
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		t.Fatalf("the restarted snapshot differs from %s; regenerate it with -update\nthe restarted daemon serves:\n%s", acceptanceRestartGoldenPath, got)
	}
}

// TestGenUIRestartedDaemonRewindsTheStaleCursorAndRestoresTheDecidedCard is the
// recovery half of the loop: a daemon that restarts over the same data directory
// comes up under a new boot id, a client that still carries the cursor of the
// earlier boot is answered from the first event of the new boot instead of an
// empty backlog, and the snapshot of the new boot still serves the decided card.
func TestGenUIRestartedDaemonRewindsTheStaleCursorAndRestoresTheDecidedCard(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	decided := acceptanceSeedDecidedCard(t, dir)

	first := genuiTestDaemon(t, dir, &bytes.Buffer{})
	firstClient := genuiTestClient(t, first)
	// The first boot renders one card of its own, so its event log has a cursor
	// a client would carry across the restart.
	firstFW, firstEndpoint := acceptanceEndpoint(t, first)
	firstLead := acceptanceSession(t, firstFW, "agent-lead", protocol.RunRoleLead)
	renderPayload := callMCPTool(t, firstEndpoint, firstLead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptArtifactID,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout status",
		"tree":        acceptanceRolloutTree(t),
		"resolvedActions": []map[string]any{
			{"actionId": acceptReplyActionID, "label": "Ask the agent", "target": string(protocol.UIActionTargetAgentReply)},
		},
	})
	var firstRendered protocol.UIArtifact
	mcpToolPayload(t, renderPayload, &firstRendered)
	// A patch lifts the cursor of the first boot past the single event a fresh
	// boot publishes.
	patchPayload := callMCPTool(t, firstEndpoint, firstLead.Token, capbroker.UIToolPatch, map[string]any{
		"artifactId":   acceptArtifactID,
		"baseRevision": firstRendered.Revision,
		"patch": protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: acceptReplyActionID, Text: textPointer("Ask the rollout lead")},
		}},
	})
	var firstPatched protocol.UIArtifact
	mcpToolPayload(t, patchPayload, &firstPatched)
	before, err := firstClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if before.BootID == "" || before.LastSeq <= 0 {
		t.Fatalf("first boot snapshot cursor = %s/%d, want a boot id and a positive cursor", before.BootID, before.LastSeq)
	}
	// A client of the first boot also resumes its own event stream.
	resumed, err := firstClient.ListEvents(ctx, 0)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	for _, ev := range resumed {
		if ev.BootID != before.BootID {
			t.Fatalf("first boot event %d carries boot id %q, want %q", ev.Seq, ev.BootID, before.BootID)
		}
	}
	closeTestDaemon(t, first)

	second := genuiTestDaemon(t, dir, &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, second) })
	secondClient := genuiTestClient(t, second)
	after, err := secondClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the restart error = %v", err)
	}
	if after.BootID == before.BootID {
		t.Fatalf("the restarted daemon kept the boot id %q", after.BootID)
	}
	if !protocol.ShouldResetEventCursor(before.BootID, after.BootID) {
		t.Fatalf("the boot change %q -> %q is not reported as a cursor reset", before.BootID, after.BootID)
	}

	// The restarted daemon still serves the decided card with its decision.
	restored := artifactByID(t, after, genuiTestArtifactID)
	if restored.Revision != decided.Revision {
		t.Fatalf("restored revision = %d, want %d", restored.Revision, decided.Revision)
	}
	if got := approvalStatusOf(t, restored); got != protocol.ApprovalStatusApproved {
		t.Fatalf("restored approval status = %q, want approved", got)
	}
	// The snapshot of the restarted boot is the shared fixture the phone and
	// the desktop clients replay: it pins the boot id, the cursor and the
	// decided card they restore after a restart.
	acceptanceCheckRestartGolden(t, after)

	// The restarted daemon renders one card of its own, so its event log carries
	// a cursor that a client resuming from the earlier boot has already passed.
	secondFW, secondEndpoint := acceptanceEndpoint(t, second)
	secondLead := acceptanceSession(t, secondFW, "agent-lead", protocol.RunRoleLead)
	secondRender := callMCPTool(t, secondEndpoint, secondLead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptCodeArtifact,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout status",
		"tree":        acceptanceLiteralTree(t),
	})
	var secondRendered protocol.UIArtifact
	mcpToolPayload(t, secondRender, &secondRendered)
	live, err := secondClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() of the second boot error = %v", err)
	}
	if live.LastSeq >= before.LastSeq {
		t.Fatalf("new boot cursor %d did not restart below the earlier cursor %d", live.LastSeq, before.LastSeq)
	}

	// A client that resumes with the cursor of the earlier boot is answered from
	// the first event of the new boot, so it can rebuild its record instead of
	// waiting on a stream that is already behind its cursor.
	var replayed []gatewayListedEvent
	localRPC(t, second, client.MethodListEvents, map[string]int64{"lastSeq": before.LastSeq}, &replayed)
	if len(replayed) == 0 {
		t.Fatal("the stale cursor of the earlier boot silenced the restarted stream")
	}
	if replayed[0].Seq != 1 || replayed[0].BootID != after.BootID {
		t.Fatalf("replayed event = %d of boot %q, want the first event of boot %q", replayed[0].Seq, replayed[0].BootID, after.BootID)
	}
}

// gatewayListedEvent is one event of the events.list answer a client decodes.
type gatewayListedEvent struct {
	Seq    int64           `json:"seq"`
	Type   string          `json:"type"`
	BootID string          `json:"bootId"`
	Data   json.RawMessage `json:"data"`
}

// localRPC posts one JSON-RPC call to the trusted local transport of a daemon.
func localRPC(t *testing.T, daemon *Daemon, method string, params any, dst any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("encode the %s call: %v", method, err)
	}
	recorder := httptest.NewRecorder()
	daemon.LocalHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body)))
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode the %s answer %q: %v", method, recorder.Body.String(), err)
	}
	if answer.Error != nil {
		t.Fatalf("%s failed: %d %s", method, answer.Error.Code, answer.Error.Message)
	}
	if err := json.Unmarshal(answer.Result, dst); err != nil {
		t.Fatalf("decode the %s result %s: %v", method, answer.Result, err)
	}
}

// TestGenUIDuplicateClickReplaysTheSameAckWithoutASecondRoute is the idempotency
// boundary of the presentation surface at the daemon: the same click dispatched
// twice answers the same decision, changes no revision and appends no event any
// client would act on. The router therefore sees one click, which
// TestHandleActionApprovalDecisionWritesStatusAndResolvesOnce pins for a runtime
// that delivers decisions; a decision on a card that is already decided answers
// already_resolved, which TestDaemonServesADecidedApprovalCardAfterARestart pins
// at the daemon.
func TestGenUIDuplicateClickReplaysTheSameAckWithoutASecondRoute(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	fw, endpoint := acceptanceEndpoint(t, daemon)
	lead := acceptanceSession(t, fw, "agent-lead", protocol.RunRoleLead)

	payload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptArtifactID,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout status",
		"tree":        acceptanceRolloutTree(t),
		"resolvedActions": []map[string]any{
			{"actionId": acceptReplyActionID, "label": "Open the rollout", "target": string(protocol.UIActionTargetUINavigate)},
		},
	})
	var rendered protocol.UIArtifact
	mcpToolPayload(t, payload, &rendered)

	click := protocol.UIActionEvent{
		RequestID:       "req_accept_click_once",
		ArtifactID:      acceptArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          acceptReplyActionID,
		ActionID:        acceptReplyActionID,
		Target:          protocol.UIActionTargetUINavigate,
		Actor:           "human:operator",
		Timestamp:       testTime,
	}
	firstAck, err := daemonClient.DispatchGenUIAction(ctx, click)
	if err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}
	if firstAck.Status != protocol.UIActionAckDelivered {
		t.Fatalf("first click ack = %+v, want a delivered navigation", firstAck)
	}
	settledSeq := daemon.events.LastSeq()

	// The operator's second click on the same button is answered with the same
	// decision: nothing is routed again and no client is told the card changed.
	repeatAck, err := daemonClient.DispatchGenUIAction(ctx, click)
	if err != nil {
		t.Fatalf("DispatchGenUIAction() of the repeat error = %v", err)
	}
	if repeatAck != firstAck {
		t.Fatalf("repeat click ack = %+v, want the ack of the first click %+v", repeatAck, firstAck)
	}
	if daemon.events.LastSeq() != settledSeq {
		t.Fatalf("the repeat click appended an event: cursor %d, want %d", daemon.events.LastSeq(), settledSeq)
	}
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if got := artifactByID(t, snapshot, acceptArtifactID); got.Revision != rendered.Revision {
		t.Fatalf("artifact revision after the repeat click = %d, want %d", got.Revision, rendered.Revision)
	}
}

// TestRemoteClientReceivesTheGenUICardOverHTTPAndWebSocket runs the client path
// a paired desktop or mobile device uses: the authenticated HTTP endpoint of the
// daemon answers the GenUI snapshot, and the websocket event stream announces the
// card the agent rendered through the VirtualMCP presentation tools.
func TestRemoteClientReceivesTheGenUICardOverHTTPAndWebSocket(t *testing.T) {
	ctx := testContext(t)
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	code, _, err := daemon.Pairing().CreatePairingCode("acceptance-device")
	if err != nil {
		t.Fatalf("CreatePairingCode() error = %v", err)
	}
	token, _, err := daemon.Pairing().Exchange(code, "acceptance-device")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	server := httptest.NewServer(daemon.RemoteHandler())
	t.Cleanup(server.Close)
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               server.URL,
		Token:                 token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	stream, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}

	// The agent renders the card after the device is already listening.
	fw, endpoint := acceptanceEndpoint(t, daemon)
	lead := acceptanceSession(t, fw, "agent-lead", protocol.RunRoleLead)
	payload := callMCPTool(t, endpoint, lead.Token, capbroker.UIToolRender, map[string]any{
		"artifactId":  acceptArtifactID,
		"surfaceKind": string(protocol.UISurfaceInline),
		"title":       "Rollout status",
		"tree":        acceptanceRolloutTree(t),
		"resolvedActions": []map[string]any{
			{"actionId": acceptReplyActionID, "label": "Ask the agent", "target": string(protocol.UIActionTargetAgentReply)},
		},
	})
	var rendered protocol.UIArtifact
	mcpToolPayload(t, payload, &rendered)

	// The card arrives on the websocket stream the device listens to.
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var announced client.Event
	for {
		select {
		case ev, ok := <-stream:
			if !ok {
				t.Fatal("the event stream closed before the card was announced")
			}
			if ev.Type != string(protocol.GenUIEventArtifactUpserted) {
				continue
			}
			announced = ev
		case <-deadline.Done():
			t.Fatal("the device never received the rendered card on its event stream")
		}
		break
	}
	if announced.BootID != daemon.events.BootID() {
		t.Fatalf("announced event boot = %q, want %q", announced.BootID, daemon.events.BootID())
	}

	// The snapshot the device reads next serves the very same revision.
	snapshot, err := remote.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() over HTTP error = %v", err)
	}
	if snapshot.BootID != announced.BootID {
		t.Fatalf("snapshot boot = %q, want %q", snapshot.BootID, announced.BootID)
	}
	served := artifactByID(t, snapshot, acceptArtifactID)
	if served.Revision != rendered.Revision {
		t.Fatalf("served revision = %d, want %d", served.Revision, rendered.Revision)
	}
	if nodeByID(t, served.Tree, acceptReplyActionID).Text != "Ask the agent" {
		t.Fatalf("served button = %+v, want the rendered label", nodeByID(t, served.Tree, acceptReplyActionID))
	}
}

// TestGenUIRepeatedApprovalAndSingleUseFormAnswerAlreadyResolvedOnce is the
// idempotency boundary an operator's double tap meets: the decision of an
// approval and the submission of a single-use form each reach the agent once,
// and the repeat of either answers already_resolved, so the agent is never
// woken a second time for the same gesture.
func TestGenUIRepeatedApprovalAndSingleUseFormAnswerAlreadyResolvedOnce(t *testing.T) {
	ctx := testContext(t)
	store, err := genui.NewFileStore(filepath.Join(t.TempDir(), genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	routes := 0
	router := genui.ActionRouterFunc(func(context.Context, protocol.UIActionEvent, protocol.UIArtifact) (protocol.UIActionAck, error) {
		routes++
		return protocol.UIActionAck{Status: protocol.UIActionAckDelivered}, nil
	})
	runtime, err := genui.NewRuntime(store,
		genui.WithClock(func() time.Time { return testTime }),
		genui.WithActionRouter(router),
	)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}

	// 1. The approval decision routes once, and the second tap on the same
	// approval answers already_resolved without waking the agent again.
	approval, err := runtime.Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render(approval) error = %v", err)
	}
	decide := func(requestID string) protocol.UIActionAck {
		t.Helper()
		ack, err := runtime.HandleAction(ctx, "human:operator", protocol.UIActionEvent{
			RequestID:       requestID,
			ArtifactID:      genuiTestArtifactID,
			ArtifactVersion: approval.Revision,
			NodeID:          genuiTestApprovalID,
			ActionID:        genuiTestApproveAct,
			Target:          protocol.UIActionTargetApprovalDecision,
			Actor:           "human:operator",
			Timestamp:       testTime,
		})
		if err != nil {
			t.Fatalf("HandleAction(%s) error = %v", requestID, err)
		}
		return ack
	}
	if ack := decide("req_accept_approve_once"); ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("first approval decision ack = %+v, want delivered", ack)
	}
	if routes != 1 {
		t.Fatalf("router calls after the first decision = %d, want 1", routes)
	}
	again := decide("req_accept_approve_twice")
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second approval decision ack = %+v, want already_resolved", again)
	}
	if again.UpdatedRevision != 0 {
		t.Fatalf("second approval decision updated revision = %d, want 0", again.UpdatedRevision)
	}
	if routes != 1 {
		t.Fatalf("router calls after the repeat = %d, want the approval to route once", routes)
	}

	// 2. A single-use form submit routes once, and the repeat answers
	// already_resolved without waking the agent again.
	form := protocol.UIArtifact{
		ID:          acceptArtifactID + "_form",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   acceptProjectID,
		SessionID:   genuiTestSessionID,
		WorkID:      acceptWorkID,
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       "Record the review note",
		Tree: protocol.DeclarativeUINode{
			ID:    acceptStackNodeID,
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{
					ID:       acceptFormNodeID,
					Type:     protocol.UINodeForm,
					ActionID: acceptFormActionID,
					Props: json.RawMessage(`{"singleUse":true,"submitLabel":"Add note",` +
						`"fields":[{"name":"note","label":"Note","kind":"text"}]}`),
				},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: acceptFormActionID, Label: "Add note", Target: protocol.UIActionTargetAgentReply},
		},
	}
	rendered, err := runtime.Render(ctx, form)
	if err != nil {
		t.Fatalf("Render(form) error = %v", err)
	}
	submit := func(requestID string) protocol.UIActionAck {
		t.Helper()
		ack, err := runtime.HandleAction(ctx, "human:operator", protocol.UIActionEvent{
			RequestID:       requestID,
			ArtifactID:      form.ID,
			ArtifactVersion: rendered.Revision,
			NodeID:          acceptFormNodeID,
			ActionID:        acceptFormActionID,
			Target:          protocol.UIActionTargetAgentReply,
			Values:          map[string]string{"note": "Traditional Chinese IME verified"},
			Actor:           "human:operator",
			Timestamp:       testTime,
		})
		if err != nil {
			t.Fatalf("HandleAction(%s) error = %v", requestID, err)
		}
		return ack
	}
	if ack := submit("req_accept_form_once"); ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("first form submit ack = %+v, want delivered", ack)
	}
	if routes != 2 {
		t.Fatalf("router calls after the first submit = %d, want 2", routes)
	}
	if ack := submit("req_accept_form_twice"); ack.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second form submit ack = %+v, want already_resolved", ack)
	}
	if routes != 2 {
		t.Fatalf("router calls after the repeated submit = %d, want the single-use form to route once", routes)
	}
}
