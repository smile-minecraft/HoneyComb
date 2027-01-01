package gateway

import (
	"sort"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The routes a client reaches the gateway on. The caller scope says who a
// caller is; the kind says which route it is here on right now, so a screen
// listing the connected clients of this computer tells the studio that holds
// the event stream apart from the CLI that just made one call.
const (
	ClientKindRPC    = "rpc"
	ClientKindEvents = "events"
	ClientKindPTY    = "pty"
)

// The transports a caller arrives on, as reported by ConnectedClient.Transport.
const (
	TransportLocal  = "local"
	TransportPaired = "paired"
)

// clientIdleTTL is how long a caller the gateway has not heard from is still
// reported as connected. An RPC call is one short request, so a local surface
// is listed while it keeps calling; a client that holds a live stream is never
// aged out here, because a stream that is quiet is still a connection.
const clientIdleTTL = 2 * time.Minute

// ConnectedClient is one client the gateway serves right now: the scope it was
// resolved to, the client and session it named and the route it is here on.
// The studio, the CLI, a lead agent and every paired device are listed side by
// side, which is what makes several clients of one daemon visible instead of
// each of them assuming it is alone.
type ConnectedClient struct {
	// Scope is the caller scope the gateway resolved for this client.
	Scope protocol.CallerScope `json:"scope"`
	// ClientID is the client instance the caller announced, or the scope when
	// it announced none.
	ClientID string `json:"clientId"`
	// SessionID is the session the caller acts in.
	SessionID string `json:"sessionId,omitempty"`
	// Kind is the route this client came in on: rpc, events or pty.
	Kind string `json:"kind"`
	// Transport is local for a client of this computer and paired for a device.
	Transport string `json:"transport"`
	// DeviceID names the paired device and is empty for a local client.
	DeviceID string `json:"deviceId,omitempty"`
	// Source is the network source of the client when it came over TCP.
	Source string `json:"source,omitempty"`
	// Streams counts the live streams this client holds open right now.
	Streams int `json:"streams"`
	// Since is when the gateway first saw this client.
	Since time.Time `json:"since"`
	// LastSeen is the newest call of this client.
	LastSeen time.Time `json:"lastSeen"`
}

// clientEntry is one client the registry follows.
type clientEntry struct {
	client  ConnectedClient
	streams int
}

// ClientRegistry is the live view of the clients one gateway serves at the
// same time. Every caller the gateway resolved a scope for is recorded here
// together with that scope, so several clients of one daemon are accounted for
// side by side.
type ClientRegistry struct {
	mu      sync.Mutex
	now     func() time.Time
	ttl     time.Duration
	callers map[string]*clientEntry
}

// NewClientRegistry returns an empty registry with the default idle window.
func NewClientRegistry() *ClientRegistry {
	return &ClientRegistry{
		now:     time.Now,
		ttl:     clientIdleTTL,
		callers: make(map[string]*clientEntry),
	}
}

// registryKey identifies one client across calls: the scope it was resolved to
// and the client instance it announced.
func registryKey(caller Caller) string {
	return string(caller.Scope()) + "|" + caller.ClientID()
}

// transportOf reports the transport a caller arrived on.
func transportOf(caller Caller) string {
	if caller.Paired() {
		return TransportPaired
	}
	return TransportLocal
}

// connectedClient builds the record the registry keeps of one caller.
func connectedClient(caller Caller, kind, source string, at time.Time) ConnectedClient {
	client := ConnectedClient{
		Scope:     caller.Scope(),
		ClientID:  caller.ClientID(),
		SessionID: caller.SessionID(),
		Kind:      kind,
		Transport: transportOf(caller),
		Source:    source,
		Since:     at,
		LastSeen:  at,
	}
	if identity := caller.Identity(); identity.Kind() == IdentityKindDevice {
		client.DeviceID = identity.DeviceID()
	}
	return client
}

// Touch records one call of a client the gateway resolved a scope for. A caller
// with no resolved scope is not a client of this computer, so nothing is
// recorded for it: the registry never lists what the gateway could not
// authorise.
func (r *ClientRegistry) Touch(caller Caller, source string) {
	if r == nil || !caller.Trusted() {
		return
	}
	at := r.now()
	key := registryKey(caller)
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.callers[key]
	if !ok {
		entry = &clientEntry{client: connectedClient(caller, ClientKindRPC, source, at)}
		r.callers[key] = entry
	}
	entry.client.LastSeen = at
	entry.client.SessionID = caller.SessionID()
	if source != "" {
		entry.client.Source = source
	}
}

// AttachStream records one live stream of a client and returns the function
// that releases it. The client is live from here until the returned function
// runs, whatever the idle window says.
func (r *ClientRegistry) AttachStream(caller Caller, kind, source string) func() {
	if r == nil || !caller.Trusted() {
		return func() {}
	}
	at := r.now()
	key := registryKey(caller)
	r.mu.Lock()
	entry, ok := r.callers[key]
	if !ok {
		entry = &clientEntry{client: connectedClient(caller, kind, source, at)}
		r.callers[key] = entry
	}
	entry.streams++
	entry.client.LastSeen = at
	entry.client.SessionID = caller.SessionID()
	if source != "" {
		entry.client.Source = source
	}
	r.mu.Unlock()
	released := false
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if released {
			return
		}
		released = true
		live, ok := r.callers[key]
		if !ok {
			return
		}
		if live.streams > 0 {
			live.streams--
		}
		live.client.LastSeen = r.now()
	}
}

// Snapshot lists the clients the gateway serves right now, ordered so two
// snapshots of the same set compare equal: by scope, then client id, then
// route. A caller that has been quiet for longer than the idle window and
// holds no stream is dropped from the registry here.
func (r *ClientRegistry) Snapshot() []ConnectedClient {
	if r == nil {
		return nil
	}
	at := r.now()
	r.mu.Lock()
	out := make([]ConnectedClient, 0, len(r.callers))
	for key, entry := range r.callers {
		if entry.streams == 0 && at.Sub(entry.client.LastSeen) > r.ttl {
			delete(r.callers, key)
			continue
		}
		client := entry.client
		client.Streams = entry.streams
		out = append(out, client)
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].ClientID != out[j].ClientID {
			return out[i].ClientID < out[j].ClientID
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Since.Before(out[j].Since)
	})
	return out
}

// Scopes counts the connected clients of every caller scope. It is how a
// caller asks whether the studio, the CLI, a lead agent and any paired device
// are here at the same time.
func (r *ClientRegistry) Scopes() map[protocol.CallerScope]int {
	counts := make(map[protocol.CallerScope]int)
	for _, client := range r.Snapshot() {
		counts[client.Scope]++
	}
	return counts
}
