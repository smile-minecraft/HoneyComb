package gateway

import "context"

// Identity kinds a gateway request can carry.
const (
	// IdentityKindLocal is the trusted local transport: the unix socket owned by
	// the same user as the daemon.
	IdentityKindLocal = "local"
	// IdentityKindDevice is a paired device that presented its bearer token.
	IdentityKindDevice = "device"
)

// Identity is the authenticated caller of one gateway method. It is resolved by
// the gateway from the transport (see Server.authenticate) and handed to method
// handlers through the request context, which is the only source of caller
// identity a handler may trust: an actor named inside request params is a claim,
// not a fact.
type Identity struct {
	kind string
	id   string
	name string
}

// LocalIdentity reports the operator on the trusted local transport.
func LocalIdentity() Identity {
	return Identity{kind: IdentityKindLocal}
}

// DeviceIdentity reports one paired device that authenticated with its token.
func DeviceIdentity(id, name string) Identity {
	return Identity{kind: IdentityKindDevice, id: id, name: name}
}

// Kind reports which identity class authenticated the request, or an empty
// string for a request that carries none.
func (i Identity) Kind() string { return i.kind }

// DeviceID reports the paired device id, empty for the local transport.
func (i Identity) DeviceID() string { return i.id }

// DeviceName reports the paired device name, empty for the local transport.
func (i Identity) DeviceName() string { return i.name }

// Trusted reports whether the identity was established by the gateway.
func (i Identity) Trusted() bool { return i.kind != "" }

// Actor reports the actor string downstream components record for this caller,
// such as the GenUI runtime or an escalation approval chain.
func (i Identity) Actor() string {
	switch i.kind {
	case IdentityKindDevice:
		if i.id == "" {
			return IdentityKindDevice
		}
		return IdentityKindDevice + ":" + i.id
	case IdentityKindLocal:
		return IdentityKindLocal
	default:
		return ""
	}
}

// identityKey is the context key of the request identity.
type identityKey struct{}

// WithIdentity stores the authenticated caller in ctx. The gateway calls it
// after authentication; components that hand a context to another layer in a
// test use it to stand in for an authenticated connection.
func WithIdentity(ctx context.Context, identity Identity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, identityKey{}, identity)
}

// IdentityFromContext reports the authenticated caller of ctx. ok is false when
// the context did not come through the gateway, which is why callers must refuse
// to act on a missing identity instead of inventing one.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	identity, ok := ctx.Value(identityKey{}).(Identity)
	if !ok || !identity.Trusted() {
		return Identity{}, false
	}
	return identity, true
}

// ActorFromContext reports the trusted actor string of ctx, if any.
func ActorFromContext(ctx context.Context) (string, bool) {
	identity, ok := IdentityFromContext(ctx)
	if !ok {
		return "", false
	}
	return identity.Actor(), true
}
