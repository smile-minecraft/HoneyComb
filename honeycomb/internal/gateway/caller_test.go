package gateway

import (
	"context"
	"net/http"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func callerHeader(scope, clientID, sessionID string) http.Header {
	header := http.Header{}
	if scope != "" {
		header.Set(HeaderCallerScope, scope)
	}
	if clientID != "" {
		header.Set(HeaderClientID, clientID)
	}
	if sessionID != "" {
		header.Set(HeaderSessionID, sessionID)
	}
	return header
}

// A trusted local connection that declares nothing is the studio, which is what
// the desktop has always been.
func TestResolveCallerLocalDefaultsToStudio(t *testing.T) {
	caller := ResolveCaller(LocalIdentity(), http.Header{})
	if caller.Scope() != protocol.CallerScopeLocalStudio {
		t.Fatalf("scope = %q, want %q", caller.Scope(), protocol.CallerScopeLocalStudio)
	}
	if caller.ClientID() != string(protocol.CallerScopeLocalStudio) {
		t.Fatalf("clientID = %q", caller.ClientID())
	}
	if !caller.Local() || caller.Paired() || !caller.Trusted() {
		t.Fatalf("unexpected flags: local=%v paired=%v trusted=%v", caller.Local(), caller.Paired(), caller.Trusted())
	}
	if caller.RejectedScope() != "" {
		t.Fatalf("rejected = %q, want empty", caller.RejectedScope())
	}
}

// Every local surface may declare itself, and the declaration reaches the RPC
// context with the client and session it named.
func TestResolveCallerLocalDeclaredScopes(t *testing.T) {
	cases := []protocol.CallerScope{
		protocol.CallerScopeLocalStudio,
		protocol.CallerScopeLocalCLI,
		protocol.CallerScopeLocalLeadAgent,
	}
	for _, scope := range cases {
		caller := ResolveCaller(LocalIdentity(), callerHeader(string(scope), "client-1", "sess-1"))
		if caller.Scope() != scope {
			t.Fatalf("scope = %q, want %q", caller.Scope(), scope)
		}
		if caller.ClientID() != "client-1" || caller.SessionID() != "sess-1" {
			t.Fatalf("clientID = %q, sessionID = %q", caller.ClientID(), caller.SessionID())
		}
		if !caller.Local() {
			t.Fatalf("scope %q is not local", scope)
		}
		ctx := WithCaller(context.Background(), caller)
		got, ok := CallerFromContext(ctx)
		if !ok || got.Scope() != scope || got.ClientID() != "client-1" {
			t.Fatalf("CallerFromContext = %+v, ok = %v", got, ok)
		}
		if fromScope, ok := CallerScopeFromContext(ctx); !ok || fromScope != scope {
			t.Fatalf("CallerScopeFromContext = %q, ok = %v", fromScope, ok)
		}
	}
}

// A paired device is paired-mobile whatever it declares: the scope comes from
// the device token and from nothing else.
func TestResolveCallerDeviceIsAlwaysPairedMobile(t *testing.T) {
	identity := DeviceIdentity("dev-1", "Phone")
	for _, declared := range []string{"", "local-studio", "local-cli", "local-lead-agent", "paired-mobile", "bogus"} {
		caller := ResolveCaller(identity, callerHeader(declared, "claimed-client", "claimed-session"))
		if caller.Scope() != protocol.CallerScopePairedMobile {
			t.Fatalf("declared %q: scope = %q, want paired-mobile", declared, caller.Scope())
		}
		if caller.Local() || !caller.Paired() {
			t.Fatalf("declared %q: local = %v, paired = %v", declared, caller.Local(), caller.Paired())
		}
		if caller.ClientID() != "claimed-client" {
			t.Fatalf("clientID = %q, want claimed-client", caller.ClientID())
		}
		if caller.RejectedScope() != "" {
			t.Fatalf("declared %q: rejected = %q, want empty", declared, caller.RejectedScope())
		}
	}
	caller := ResolveCaller(identity, http.Header{})
	if caller.ClientID() != "dev-1" || caller.SessionID() != "dev-1" {
		t.Fatalf("clientID = %q, sessionID = %q, want the device id", caller.ClientID(), caller.SessionID())
	}
}

// The local transport never becomes a paired device, and an unknown or
// non-local declaration is fail-closed: no scope, so no permission.
func TestResolveCallerLocalRejectsInvalidDeclaration(t *testing.T) {
	for _, declared := range []string{"paired-mobile", "unknown", "LOCAL-CLI"} {
		caller := ResolveCaller(LocalIdentity(), callerHeader(declared, "", ""))
		if caller.Scope() != "" {
			t.Fatalf("declared %q: scope = %q, want empty", declared, caller.Scope())
		}
		if caller.RejectedScope() != declared {
			t.Fatalf("declared %q: rejected = %q", declared, caller.RejectedScope())
		}
		if caller.Trusted() {
			t.Fatalf("declared %q: caller must not be trusted", declared)
		}
		if caller.Paired() {
			t.Fatalf("declared %q: a local connection is never paired", declared)
		}
		field := protocol.ConfigField{WriteScopes: []protocol.CallerScope{protocol.CallerScopeLocalCLI}}
		if caller.CanWriteConfig(field) {
			t.Fatalf("declared %q: rejected caller may not write config", declared)
		}
		ctx := WithCaller(context.Background(), caller)
		if _, ok := CallerFromContext(ctx); ok {
			t.Fatalf("declared %q: CallerFromContext must refuse an untrusted caller", declared)
		}
	}
}

// The permission check and the origin come from the same resolved scope, so the
// ade_* guard rails and config.changed agree on who the caller is.
func TestCallerPermissionAndOrigin(t *testing.T) {
	field := protocol.ConfigField{WriteScopes: []protocol.CallerScope{protocol.CallerScopeLocalCLI}}
	cli := ResolveCaller(LocalIdentity(), callerHeader(string(protocol.CallerScopeLocalCLI), "hc-1", "sess-9"))
	if !cli.CanWriteConfig(field) {
		t.Fatal("local-cli must be able to write a local-cli field")
	}
	origin := cli.ConfigOrigin()
	if origin.Kind != protocol.CallerScopeLocalCLI || origin.ClientID != "hc-1" || origin.SessionID != "sess-9" {
		t.Fatalf("origin = %+v", origin)
	}
	if err := origin.Validate(); err != nil {
		t.Fatalf("origin.Validate() = %v", err)
	}

	phone := ResolveCaller(DeviceIdentity("dev-2", "Phone"), http.Header{})
	if phone.CanWriteConfig(field) {
		t.Fatal("paired-mobile must not write a local-cli field")
	}
	if err := phone.ConfigOrigin().Validate(); err != nil {
		t.Fatalf("device origin.Validate() = %v", err)
	}

	studio := ResolveCaller(LocalIdentity(), http.Header{})
	if studio.CanWriteConfig(field) {
		t.Fatal("local-studio must not write a local-cli field")
	}
}

// A context that did not come through the gateway carries no caller, so a
// handler refuses instead of assuming one.
func TestCallerFromContextWithoutGateway(t *testing.T) {
	if _, ok := CallerFromContext(context.Background()); ok {
		t.Fatal("background context must not carry a caller")
	}
	if _, ok := CallerFromContext(nil); ok {
		t.Fatal("nil context must not carry a caller")
	}
	ctx := WithCaller(context.Background(), Caller{identity: LocalIdentity()})
	if _, ok := CallerFromContext(ctx); ok {
		t.Fatal("a caller without a resolved scope must not be trusted")
	}
}
