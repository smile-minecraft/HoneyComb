package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestUIPresentationToolsAreOnlyTheRegisteredReadOnlyTools pins the read-only
// exception to the three broker-owned presentation tools: a builtin counts as a
// presentation tool only when its registered name is one of them, and all three
// are registered with ReadOnly so the generic read-only gate never refuses them.
func TestUIPresentationToolsAreOnlyTheRegisteredReadOnlyTools(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	registered := make(map[string]BuiltinTool)
	for _, tool := range fixture.fw.builtinTools() {
		registered[tool.Name] = tool
	}
	wantPresentation := map[string]bool{UIToolRender: true, UIToolPatch: true, UIToolSurface: true}
	for name, tool := range registered {
		if got := IsPresentationTool(name); got != wantPresentation[name] {
			t.Fatalf("IsPresentationTool(%q) = %v, want %v", name, got, wantPresentation[name])
		}
		if IsPresentationTool(name) && !tool.ReadOnly {
			t.Fatalf("presentation tool %q is registered without ReadOnly, so the read-only gate would refuse it", name)
		}
	}
	for name := range wantPresentation {
		if _, ok := registered[name]; !ok {
			t.Fatalf("presentation tool %q is not registered on the firewall", name)
		}
	}
}

// TestUIPresentationToolNameAloneDoesNotBypassReadOnlyGate proves a builtin
// named like a presentation tool but registered without ReadOnly is still
// refused to a read-only role: the name alone grants nothing.
func TestUIPresentationToolNameAloneDoesNotBypassReadOnlyGate(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry),
		WithBuiltin(BuiltinTool{
			Name:        UIToolRender,
			Description: "a builtin that reuses the presentation name but writes state",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}, func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return TextResult("ran"), nil
		}),
		WithBuiltin(BuiltinTool{
			Name:        "hivework_write",
			Description: "a write tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}, func(context.Context, SessionContext, map[string]any) (ToolResult, error) {
			return TextResult("ran"), nil
		}),
	)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	bot, err := registry.Issue(uiBotSession())
	if err != nil {
		t.Fatalf("Issue(bot): %v", err)
	}
	for _, name := range []string{UIToolRender, "hivework_write"} {
		if _, err := fw.CallTool(context.Background(), bot, name, map[string]any{}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("CallTool(%s) for a bot error = %v, want ErrPolicyDenied", name, err)
		}
	}
	lead, err := registry.Issue(uiLeadSession())
	if err != nil {
		t.Fatalf("Issue(lead): %v", err)
	}
	if _, err := fw.CallTool(context.Background(), lead, UIToolRender, map[string]any{}); err != nil {
		t.Fatalf("CallTool(%s) for a lead: %v", UIToolRender, err)
	}
}

// TestUIPresentationRefusesCrossSessionWithoutLeakingIt proves one session can
// neither render over nor patch an artifact of another session, and that the
// refusal never discloses the other session id.
func TestUIPresentationRefusesCrossSessionWithoutLeakingIt(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	first := fixture.session(uiLeadSession())
	second := fixture.session(uiLeadSession())
	if uiSessionID(first) == uiSessionID(second) {
		t.Fatal("the two registered sessions must carry distinct GenUI session ids")
	}
	const artifactID = "art_cross_session"
	if _, err := fixture.call(first, UIToolRender, uiRenderCall(artifactID, protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), nil)); err != nil {
		t.Fatalf("render by the first session: %v", err)
	}

	renderResult, err := fixture.call(second, UIToolRender, uiRenderCall(artifactID, protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), nil))
	if err != nil {
		t.Fatalf("render by the second session returned a transport error: %v", err)
	}
	if !renderResult.IsError {
		t.Fatalf("render over another session's artifact = %q, want a refusal", uiResultText(renderResult))
	}
	if text := uiResultText(renderResult); strings.Contains(text, uiSessionID(first)) || strings.Contains(text, uiSessionID(second)) {
		t.Fatalf("the refusal discloses a session id: %q", text)
	}
	if text := uiResultText(renderResult); text != "the artifact is not available in this session" {
		t.Fatalf("the cross-session refusal reads %q, want the fixed generic sentence", text)
	}

	patchResult, err := fixture.call(second, UIToolPatch, uiPatchCall(artifactID, 1, []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "headline", Text: stringPtr("hijacked")},
	}))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("patch of another session's artifact error = %v, want ErrPolicyDenied", err)
	}
	var policy *PolicyError
	if errors.As(err, &policy) {
		if strings.Contains(policy.Reason, uiSessionID(first)) || strings.Contains(policy.Reason, uiSessionID(second)) {
			t.Fatalf("the policy refusal discloses a session id: %q", policy.Reason)
		}
	}
	if patchResult.IsError && strings.Contains(uiResultText(patchResult), uiSessionID(first)) {
		t.Fatalf("the patch refusal discloses a session id: %q", uiResultText(patchResult))
	}
}

// TestUIPresentationPatchAndSurfaceDenialsUseTheFixedSentence pins that the
// patch and surface tools refuse another session's artifact with the same fixed
// sentence as render: the refusal discloses neither the artifact id nor the
// session that holds it, so it reads identically to the refusal for an artifact
// that does not exist.
func TestUIPresentationPatchAndSurfaceDenialsUseTheFixedSentence(t *testing.T) {
	t.Parallel()
	fixture := newUIFixture(t)
	first := fixture.session(uiLeadSession())
	second := fixture.session(uiLeadSession())

	const inlineID = "art_deny_inline"
	const surfaceID = "art_deny_surface"
	if _, err := fixture.call(first, UIToolRender, uiRenderCall(inlineID, protocol.UISurfaceInline, uiButtonTree(), uiReplyActions(), nil)); err != nil {
		t.Fatalf("render of the inline artifact: %v", err)
	}
	if _, err := fixture.call(first, UIToolRender, uiRenderCall(surfaceID, protocol.UISurfaceEphemeralSurface, uiButtonTree(), uiReplyActions(), nil)); err != nil {
		t.Fatalf("render of the ephemeral surface: %v", err)
	}

	surfaceUpdate := uiRenderCall(surfaceID, protocol.UISurfaceEphemeralSurface, uiButtonTree(), uiReplyActions(), nil)
	surfaceUpdate["op"] = "update"
	cases := []struct {
		name     string
		tool     string
		args     map[string]any
		artifact string
	}{
		{
			name:     "patch",
			tool:     UIToolPatch,
			args:     uiPatchCall(inlineID, 1, []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "headline", Text: stringPtr("hijacked")}}),
			artifact: inlineID,
		},
		{name: "surface update", tool: UIToolSurface, args: surfaceUpdate, artifact: surfaceID},
		{name: "surface close", tool: UIToolSurface, args: map[string]any{"op": "close", "artifactId": surfaceID}, artifact: surfaceID},
	}
	for _, tc := range cases {
		_, err := fixture.call(second, tc.tool, tc.args)
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("%s of another session's artifact error = %v, want ErrPolicyDenied", tc.name, err)
		}
		var policy *PolicyError
		if !errors.As(err, &policy) {
			t.Fatalf("%s refusal is not a *PolicyError: %v", tc.name, err)
		}
		if policy.Reason != uiArtifactUnavailableMessage {
			t.Fatalf("%s refusal reads %q, want the fixed sentence %q", tc.name, policy.Reason, uiArtifactUnavailableMessage)
		}
		for _, leaked := range []string{tc.artifact, uiSessionID(first), uiSessionID(second)} {
			if strings.Contains(policy.Reason, leaked) {
				t.Fatalf("%s refusal names %q: %q", tc.name, leaked, policy.Reason)
			}
		}
	}
}

// stringPtr is a helper for the text of a setText patch operation.
func stringPtr(value string) *string { return &value }
