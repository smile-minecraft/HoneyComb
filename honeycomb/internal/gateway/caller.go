package gateway

import (
	"context"
	"net/http"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Request headers a local client uses to declare which local surface it is.
// A paired device never declares its scope: the gateway derives paired-mobile
// from the device token alone, so a phone cannot claim to be a local surface.
const (
	HeaderCallerScope = "X-Honeycomb-Caller-Scope"
	HeaderClientID    = "X-Honeycomb-Client-Id"
	HeaderSessionID   = "X-Honeycomb-Session-Id"
)

// Caller is the owner of one gateway request: the authenticated transport
// identity plus the caller scope the gateway resolved for it. Handlers read it
// through CallerFromContext; it is the single input both the ade_* guard rails
// and the config.changed origin tracking use, so one permission rule decides
// both instead of each feature inventing its own.
type Caller struct {
	identity  Identity
	scope     protocol.CallerScope
	clientID  string
	sessionID string
	// rejected holds the scope a local caller declared that the gateway did not
	// accept. A rejected declaration is fail-closed: the scope stays empty, so
	// every permission check refuses instead of quietly granting the default.
	rejected string
}

// ResolveCaller builds the caller of one request from its authenticated
// identity and the headers it sent.
//
// A paired device is always paired-mobile and its declared headers are ignored.
// A trusted local connection defaults to local-studio when it declares nothing,
// and may declare any local scope; paired-mobile is never accepted on the local
// transport, and an unknown or non-local declaration is rejected.
func ResolveCaller(identity Identity, header http.Header) Caller {
	clientID := strings.TrimSpace(header.Get(HeaderClientID))
	sessionID := strings.TrimSpace(header.Get(HeaderSessionID))
	if identity.Kind() == IdentityKindDevice {
		if clientID == "" {
			clientID = identity.DeviceID()
		}
		if sessionID == "" {
			sessionID = identity.DeviceID()
		}
		return Caller{
			identity:  identity,
			scope:     protocol.CallerScopePairedMobile,
			clientID:  clientID,
			sessionID: sessionID,
		}
	}
	if !identity.Trusted() {
		return Caller{identity: identity}
	}
	declared := protocol.CallerScope(strings.TrimSpace(header.Get(HeaderCallerScope)))
	scope := protocol.CallerScopeLocalStudio
	rejected := ""
	switch {
	case declared == "":
	case declared.IsValid() && declared.Local():
		scope = declared
	default:
		scope = ""
		rejected = string(declared)
	}
	if clientID == "" {
		clientID = string(scope)
	}
	if sessionID == "" {
		sessionID = "local"
	}
	return Caller{
		identity:  identity,
		scope:     scope,
		clientID:  clientID,
		sessionID: sessionID,
		rejected:  rejected,
	}
}

// Identity reports the authenticated transport identity of the caller.
func (c Caller) Identity() Identity { return c.identity }

// Scope reports the resolved caller scope. It is empty for an unauthenticated
// caller and for a local caller whose declared scope was rejected.
func (c Caller) Scope() protocol.CallerScope { return c.scope }

// ClientID reports the client instance the gateway attributed the call to.
func (c Caller) ClientID() string { return c.clientID }

// SessionID reports the session the caller acted in.
func (c Caller) SessionID() string { return c.sessionID }

// RejectedScope reports the scope a local caller declared that was not
// accepted, or an empty string when the declaration was fine.
func (c Caller) RejectedScope() string { return c.rejected }

// Local reports whether the caller is one of the surfaces on this computer.
func (c Caller) Local() bool { return c.scope.Local() }

// Paired reports whether the caller is a paired device.
func (c Caller) Paired() bool { return c.scope == protocol.CallerScopePairedMobile }

// Trusted reports whether the gateway resolved a usable scope for the caller.
func (c Caller) Trusted() bool { return c.identity.Trusted() && c.scope != "" }

// CanWriteConfig reports whether the caller may patch cfgField. A caller with
// no scope, such as one whose declaration was rejected, may write nothing.
func (c Caller) CanWriteConfig(field protocol.ConfigField) bool {
	if !c.Trusted() {
		return false
	}
	return field.WritableBy(c.scope)
}

// ConfigOrigin reports the origin to record for a config change this caller
// makes, so config.changed tells every client who made the change.
func (c Caller) ConfigOrigin() protocol.ConfigOrigin {
	return protocol.ConfigOrigin{
		Kind:      c.scope,
		ClientID:  c.clientID,
		SessionID: c.sessionID,
	}
}

// callerKey is the context key of the resolved caller.
type callerKey struct{}

// WithCaller stores the resolved caller in ctx.
func WithCaller(ctx context.Context, caller Caller) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerKey{}, caller)
}

// CallerFromContext reports the caller of ctx. ok is false when the context did
// not come through the gateway, so a handler must refuse instead of inventing a
// caller.
func CallerFromContext(ctx context.Context) (Caller, bool) {
	if ctx == nil {
		return Caller{}, false
	}
	caller, ok := ctx.Value(callerKey{}).(Caller)
	if !ok || !caller.Trusted() {
		return Caller{}, false
	}
	return caller, true
}

// CallerScopeFromContext reports the resolved caller scope of ctx, if any.
func CallerScopeFromContext(ctx context.Context) (protocol.CallerScope, bool) {
	caller, ok := CallerFromContext(ctx)
	if !ok {
		return "", false
	}
	return caller.Scope(), true
}
