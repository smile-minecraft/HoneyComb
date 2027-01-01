package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func leadAgentContext(scope protocol.CallerScope, sessionID string) context.Context {
	caller := ResolveCaller(LocalIdentity(), callerHeader(string(scope), "client-1", sessionID))
	return WithCaller(context.Background(), caller)
}

func okHandler(called *bool) RPCHandlerFunc {
	return func(context.Context, json.RawMessage) (any, error) {
		*called = true
		return map[string]any{"ok": true}, nil
	}
}

func rpcCode(t *testing.T, err error) int {
	t.Helper()
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error = %v, want a JSON-RPC error", err)
	}
	return rpcErr.Code
}

// Every ade_* method carries a rail, and the rails are what the plan asked for:
// the appearance settings of an agent are L1, a plugin reload is L2, and a
// credential read, a workspace trust switch and the loopback switch are L3.
func TestADEGuardTableCoversEveryRail(t *testing.T) {
	expect := map[string]ADETier{
		MethodADEConfigGet:       ADETierRealtime,
		MethodADEConfigPatch:     ADETierRealtime,
		MethodADEAppearanceReset: ADETierRealtime,
		MethodADEPluginReload:    ADETierLocalConfirm,
		MethodADEPluginEnable:    ADETierLocalConfirm,
		MethodADECredentialRead:  ADETierForbidden,
		MethodADEWorkspaceTrust:  ADETierForbidden,
		MethodADELoopbackSet:     ADETierForbidden,
	}
	for method, tier := range expect {
		guard, ok := ADEGuardFor(method)
		if !ok {
			t.Fatalf("%s has no guard rail", method)
		}
		if guard.Tier != tier {
			t.Fatalf("%s tier = %q, want %q", method, guard.Tier, tier)
		}
	}
	for _, guard := range ADEGuards() {
		if guard.Tier == ADETierLocalConfirm && guard.SubjectParam == "" {
			t.Fatalf("%s is L2 without naming what a confirmation is about", guard.Method)
		}
		if guard.Tier == ADETierForbidden && guard.Allows(protocol.CallerScopeLocalStudio) {
			t.Fatalf("%s is L3 and must allow no scope", guard.Method)
		}
	}
}

// The tool surface of the lead agent is the only scope an ade_* method serves.
func TestADEGuardRefusesEveryOtherCallerScope(t *testing.T) {
	rail := NewADEGuardRail(nil)
	params := json.RawMessage(`{"pluginId":"ccswitch"}`)
	scopes := []protocol.CallerScope{
		protocol.CallerScopeLocalStudio,
		protocol.CallerScopeLocalCLI,
	}
	for _, scope := range scopes {
		for _, method := range []string{MethodADEConfigGet, MethodADEConfigPatch, MethodADEPluginReload} {
			called := false
			handler := rail.Wrap(method, okHandler(&called))
			_, err := handler(leadAgentContext(scope, "sess-1"), params)
			if err == nil {
				t.Fatalf("%s served caller scope %q", method, scope)
			}
			if code := rpcCode(t, err); code != CodeADEPolicyDenied {
				t.Fatalf("%s for scope %q error code = %d, want %d", method, scope, code, CodeADEPolicyDenied)
			}
			if called {
				t.Fatalf("%s ran the handler for caller scope %q", method, scope)
			}
		}
	}
	// A paired phone is paired-mobile, whatever it declares, and it never
	// reaches the settings surface of this computer.
	device := WithCaller(context.Background(), ResolveCaller(DeviceIdentity("device-1", "phone"), nil))
	for _, method := range []string{MethodADEConfigGet, MethodADEConfigPatch, MethodADEPluginReload} {
		called := false
		handler := rail.Wrap(method, okHandler(&called))
		_, err := handler(device, params)
		if err == nil {
			t.Fatalf("%s served a paired device", method)
		}
		if code := rpcCode(t, err); code != CodeADEPolicyDenied {
			t.Fatalf("%s for a paired device error code = %d, want %d", method, code, CodeADEPolicyDenied)
		}
		if called {
			t.Fatalf("%s ran the handler for a paired device", method)
		}
	}
}

func TestADEGuardServesTheLeadAgentScope(t *testing.T) {
	rail := NewADEGuardRail(nil)
	called := false
	handler := rail.Wrap(MethodADEConfigGet, okHandler(&called))
	result, err := handler(leadAgentContext(protocol.CallerScopeLocalLeadAgent, "sess-1"), nil)
	if err != nil {
		t.Fatalf("lead agent call: %v", err)
	}
	if !called || result == nil {
		t.Fatalf("handler called = %v, result = %v", called, result)
	}
}

// An unauthenticated context is refused instead of being given the default
// scope: a handler that never came through the gateway has no caller at all.
func TestADEGuardRefusesAContextWithoutACaller(t *testing.T) {
	rail := NewADEGuardRail(nil)
	called := false
	handler := rail.Wrap(MethodADEConfigGet, okHandler(&called))
	_, err := handler(context.Background(), nil)
	if err == nil {
		t.Fatal("a context without a caller was served")
	}
	if code := rpcCode(t, err); code != codeUnauthorized {
		t.Fatalf("error code = %d, want %d", code, codeUnauthorized)
	}
	if called {
		t.Fatal("the handler ran without a caller")
	}
}

// L3 is refused for every caller, including the lead agent, and the refusal
// says the method is never allowed rather than that a scope is missing.
func TestADEGuardRefusesL3ForTheLeadAgent(t *testing.T) {
	rail := NewADEGuardRail(nil)
	for _, method := range []string{MethodADECredentialRead, MethodADEWorkspaceTrust, MethodADELoopbackSet} {
		called := false
		handler := rail.Wrap(method, okHandler(&called))
		_, err := handler(leadAgentContext(protocol.CallerScopeLocalLeadAgent, "sess-1"), nil)
		if err == nil {
			t.Fatalf("%s was served", method)
		}
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("%s error = %v", method, err)
		}
		if rpcErr.Code != CodeADEPolicyDenied {
			t.Fatalf("%s error code = %d, want %d", method, rpcErr.Code, CodeADEPolicyDenied)
		}
		if called {
			t.Fatalf("%s ran the handler", method)
		}
	}
}

// A new ade_* method that nobody gave a rail to is refused, so forgetting a
// single table entry fails closed.
func TestADEGuardRefusesAnUndeclaredADEMethod(t *testing.T) {
	rail := NewADEGuardRail(nil)
	called := false
	handler := rail.Wrap("ade.something.new", okHandler(&called))
	_, err := handler(leadAgentContext(protocol.CallerScopeLocalLeadAgent, "sess-1"), nil)
	if err == nil {
		t.Fatal("an undeclared ade_* method was served")
	}
	if code := rpcCode(t, err); code != CodeADEPolicyDenied {
		t.Fatalf("error code = %d, want %d", code, CodeADEPolicyDenied)
	}
	if called {
		t.Fatal("the handler ran without a rail")
	}
	if !IsADEMethod("ade.anything") || IsADEMethod("config.patch") {
		t.Fatal("IsADEMethod does not recognise the ade_* namespace")
	}
}

// An L2 method needs a confirmation the person at this computer gave, for this
// exact session and this exact subject.
func TestADEGuardL2NeedsALocalConfirmation(t *testing.T) {
	approvals := NewADEApprovals()
	rail := NewADEGuardRail(approvals)
	params := json.RawMessage(`{"pluginId":"ccswitch"}`)
	lead := leadAgentContext(protocol.CallerScopeLocalLeadAgent, "sess-1")

	called := false
	handler := rail.Wrap(MethodADEPluginReload, okHandler(&called))
	if _, err := handler(lead, params); err == nil {
		t.Fatal("an unconfirmed plugin reload was served")
	}
	if called {
		t.Fatal("the handler ran without a confirmation")
	}

	if err := approvals.Grant(ADEApproval{
		Method:     MethodADEPluginReload,
		SessionID:  "sess-1",
		Subject:    "ccswitch",
		ApprovedBy: protocol.CallerScopeLocalStudio,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if _, err := handler(lead, params); err != nil {
		t.Fatalf("confirmed plugin reload: %v", err)
	}
	if !called {
		t.Fatal("the confirmed handler did not run")
	}
	// The confirmation is single use, so approving one reload never approves the
	// next one.
	called = false
	if _, err := handler(lead, params); err == nil {
		t.Fatal("the confirmation was reused for a second reload")
	}
}

// A confirmation is bound to one session and one subject: a confirmation for one
// plugin does not approve another, and one session cannot spend another's.
func TestADEApprovalsAreBoundToSessionAndSubject(t *testing.T) {
	approvals := NewADEApprovals()
	if err := approvals.Grant(ADEApproval{
		Method:     MethodADEPluginReload,
		SessionID:  "sess-1",
		Subject:    "ccswitch",
		ApprovedBy: protocol.CallerScopeLocalStudio,
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if approvals.Approved(MethodADEPluginReload, "sess-2", "ccswitch") {
		t.Fatal("a confirmation was usable from another session")
	}
	if approvals.Approved(MethodADEPluginReload, "sess-1", "magpie") {
		t.Fatal("a confirmation was usable for another plugin")
	}
	if !approvals.Approved(MethodADEPluginReload, "sess-1", "ccswitch") {
		t.Fatal("the confirmation was not usable for the session it was given to")
	}
}

// Only a local surface may confirm: an agent or a paired phone can never
// confirm its own action.
func TestADEApprovalsRefuseNonLocalConfirmation(t *testing.T) {
	approvals := NewADEApprovals()
	for _, scope := range []protocol.CallerScope{
		protocol.CallerScopeLocalLeadAgent,
		protocol.CallerScopePairedMobile,
		"",
	} {
		err := approvals.Grant(ADEApproval{
			Method:     MethodADEPluginReload,
			SessionID:  "sess-1",
			Subject:    "ccswitch",
			ApprovedBy: scope,
		})
		if err == nil {
			t.Fatalf("scope %q confirmed an L2 action", scope)
		}
	}
}

// A confirmation expires, so an approval of yesterday cannot approve a plugin
// reload today.
func TestADEApprovalsExpire(t *testing.T) {
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	approvals := NewADEApprovals().WithClock(func() time.Time { return now })
	if err := approvals.Grant(ADEApproval{
		Method:     MethodADEPluginReload,
		SessionID:  "sess-1",
		Subject:    "ccswitch",
		ApprovedBy: protocol.CallerScopeLocalStudio,
		ExpiresAt:  now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if approvals.Approved(MethodADEPluginReload, "sess-1", "ccswitch") {
		t.Fatal("an expired confirmation was accepted")
	}
}

// The confirmation method itself stays on the trusted local transport: the lead
// agent may not call ade.confirm to approve its own L2 action.
func TestADEConfirmIsALocalSurfaceMethod(t *testing.T) {
	rail := NewADEGuardRail(nil)
	called := false
	handler := rail.Wrap(MethodADEConfirm, okHandler(&called))
	_, err := handler(leadAgentContext(protocol.CallerScopeLocalLeadAgent, "sess-1"), nil)
	if err == nil {
		t.Fatal("the lead agent confirmed an L2 action for itself")
	}
	if code := rpcCode(t, err); code != CodeADEPolicyDenied {
		t.Fatalf("error code = %d, want %d", code, CodeADEPolicyDenied)
	}
	if _, err := handler(leadAgentContext(protocol.CallerScopeLocalStudio, "local"), nil); err != nil {
		t.Fatalf("the local studio could not confirm: %v", err)
	}
	if !called {
		t.Fatal("the confirm handler did not run for the local studio")
	}
}
