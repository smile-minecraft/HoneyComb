package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	hpty "github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// --- Event sourcing ---

// GatewayEvent is one sequenced entry in the event log. Seq is assigned by
// the EventSource starting at 1 and never reused inside one daemon boot.
//
// BootID names the boot the sequence number belongs to. Sequence numbers are
// only comparable inside one boot: after a restart Seq starts at 1 again, so a
// client that carries a cursor from another boot must rewind it instead of
// resuming (protocol.ShouldResetEventCursor decides that). Clients therefore
// store BootID next to their last sequence number.
type GatewayEvent struct {
	Seq       int64           `json:"seq"`
	BootID    string          `json:"bootId,omitempty"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
}

// EventSource is the read side of the event log. Subscribe must deliver
// every event with Seq greater than afterSeq — first the backlog, then live
// events — until ctx is cancelled, so a reconnecting client that passes its
// last seen sequence loses nothing.
type EventSource interface {
	ListAfter(ctx context.Context, afterSeq int64) ([]GatewayEvent, error)
	Subscribe(ctx context.Context, afterSeq int64) (<-chan GatewayEvent, error)
}

// BootIDProvider is implemented by an EventSource that tags every event with
// the boot it was emitted in. A source without one reports an empty boot id,
// which means clients cannot detect a restart and keep their cursor.
type BootIDProvider interface {
	BootID() string
}

// LastSeqProvider is implemented by an EventSource that can report the newest
// sequence number it assigned without scanning its backlog.
type LastSeqProvider interface {
	LastSeq() int64
}

// The size of an event log that was not given one. A daemon runs for weeks, so
// the log keeps the newest events and lets the old ones go.
const (
	DefaultMaxEvents = 10_000
	DefaultMaxBytes  = 32 << 20
)

// subscriberBuffer is how many live events a subscriber may fall behind before
// its stream ends.
const subscriberBuffer = 4096

// EventLogLimits bounds a MemoryEventSource. Zero values select the defaults.
type EventLogLimits struct {
	MaxEvents int
	// MaxBytes bounds the payloads of the events together.
	MaxBytes int
}

// MemoryEventSource is an EventSource that holds the newest events in memory.
// Every instance is one boot: it carries a fresh boot id, and its sequence
// numbers start at 1 again.
type MemoryEventSource struct {
	limits EventLogLimits
	bootID string

	mu      sync.Mutex
	events  []GatewayEvent
	bytes   int
	subs    map[chan GatewayEvent]struct{}
	nextSeq int64
}

var (
	_ EventSource     = (*MemoryEventSource)(nil)
	_ BootIDProvider  = (*MemoryEventSource)(nil)
	_ LastSeqProvider = (*MemoryEventSource)(nil)
)

// NewMemoryEventSource returns an empty event log of the default size.
func NewMemoryEventSource() *MemoryEventSource {
	return NewBoundedEventSource(EventLogLimits{})
}

// NewBoundedEventSource returns an empty in-memory event log for one boot. The
// boot id is drawn from crypto/rand, so two sources built in the same process,
// in the same millisecond, still never share one.
func NewBoundedEventSource(limits EventLogLimits) *MemoryEventSource {
	if limits.MaxEvents <= 0 {
		limits.MaxEvents = DefaultMaxEvents
	}
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = DefaultMaxBytes
	}
	return &MemoryEventSource{
		limits: limits,
		subs:   make(map[chan GatewayEvent]struct{}),
		bootID: newBootID(),
	}
}

// newBootID draws one boot id from crypto/rand. A failing entropy source falls
// back to a monotonic counter plus the clock, so a boot id is never empty: an
// empty one would silently disable restart detection on the client.
func newBootID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err == nil {
		return "boot_" + hex.EncodeToString(buf)
	}
	fallback := atomic.AddUint64(&bootFallbackSeq, 1)
	return fmt.Sprintf("boot_fallback_%d_%d", time.Now().UTC().UnixNano(), fallback)
}

// bootFallbackSeq keeps fallback boot ids distinct when crypto/rand is broken.
var bootFallbackSeq uint64

// BootID reports the boot id every event of this source carries.
func (s *MemoryEventSource) BootID() string { return s.bootID }

// LastSeq reports the newest sequence number the source assigned, or 0 for an
// empty log.
func (s *MemoryEventSource) LastSeq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextSeq
}

// Append assigns the next sequence number of this boot, tags the event with the
// boot id, stores it, and broadcasts it to live subscribers.
func (s *MemoryEventSource) Append(ev GatewayEvent) GatewayEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextSeq++
	ev.Seq = s.nextSeq
	ev.BootID = s.bootID
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.Payload != nil {
		cp := make(json.RawMessage, len(ev.Payload))
		copy(cp, ev.Payload)
		ev.Payload = cp
	}
	s.events = append(s.events, ev)
	s.bytes += len(ev.Payload)
	s.trim()
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Skipping one event would leave a hole nobody notices. Ending the
			// stream makes the client come back with its cursor, and that
			// answer is complete or says that it is not.
			delete(s.subs, ch)
			close(ch)
		}
	}
	return ev
}

// trim drops the oldest events until the log fits its limits. The newest event
// stays even when it is larger than the whole limit. The caller holds the
// mutex.
func (s *MemoryEventSource) trim() {
	for len(s.events) > 1 && (len(s.events) > s.limits.MaxEvents || s.bytes > s.limits.MaxBytes) {
		s.bytes -= len(s.events[0].Payload)
		s.events[0] = GatewayEvent{}
		s.events = s.events[1:]
	}
}

// after returns the events a cursor has not seen. When some of them are gone,
// the first one is an events.truncated notice. A cursor of zero asks for
// whatever there is, so it misses nothing. The caller holds the mutex.
func (s *MemoryEventSource) after(cursor int64) []GatewayEvent {
	out := make([]GatewayEvent, 0)
	if cursor > 0 && len(s.events) > 0 && s.events[0].Seq > cursor+1 {
		// Two integers always encode.
		payload, _ := json.Marshal(protocol.EventLogTruncated{AfterSeq: cursor, FirstSeq: s.events[0].Seq})
		out = append(out, GatewayEvent{
			Seq: cursor, BootID: s.bootID, Type: protocol.EventLogTruncatedType,
			Payload: payload, Timestamp: time.Now().UTC(),
		})
	}
	for _, ev := range s.events {
		if ev.Seq > cursor {
			out = append(out, ev)
		}
	}
	return out
}

// ListAfter returns every event the log holds with Seq greater than afterSeq,
// after an events.truncated notice when the log no longer holds all of them. The
// cursor belongs to this boot: a cursor carried over from a previous boot can
// point past the newest event of this one, which answers an empty backlog and
// is defined behaviour. The client notices the restart by comparing the boot id
// of the events it receives with the one its cursor was built against.
func (s *MemoryEventSource) ListAfter(ctx context.Context, afterSeq int64) ([]GatewayEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.after(afterSeq), nil
}

// Subscribe streams what ListAfter returns, followed by live events. The stream
// ends when ctx does, or when the subscriber falls too far behind; it then
// subscribes again from the last event it saw.
func (s *MemoryEventSource) Subscribe(ctx context.Context, afterSeq int64) (<-chan GatewayEvent, error) {
	in := make(chan GatewayEvent, subscriberBuffer)
	s.mu.Lock()
	backlog := s.after(afterSeq)
	s.subs[in] = struct{}{}
	s.mu.Unlock()

	out := make(chan GatewayEvent, 64)
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.subs, in)
			s.mu.Unlock()
			close(out)
		}()
		for _, ev := range backlog {
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-in:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// --- JSON-RPC ---

// JSON-RPC 2.0 error codes, plus gateway-specific codes in the -32000 range.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	codeUnauthorized   = -32001
	codeNotFound       = -32004
)

// RPCError is a JSON-RPC error object. Handler functions may return one to
// control the code and message sent to the client.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
}

// RPCHandlerFunc handles one typed RPC method. params is the raw JSON params
// value; the returned value is marshalled as the result.
type RPCHandlerFunc func(ctx context.Context, params json.RawMessage) (any, error)

// PTYProvider looks up a live PTY session by ID. *pty.Manager satisfies it.
type PTYProvider interface {
	Session(id string) (*hpty.Session, bool)
}

// ScopedPTYProvider is an optional extension of PTYProvider that checks
// whether the authenticated caller owns or may attach to the live PTY session.
type ScopedPTYProvider interface {
	PTYProvider
	SessionFor(identity Identity, id string) (*hpty.Session, bool)
}

// ServerConfig wires a gateway Server. Zero values get safe defaults:
// an in-memory event log, a fresh read model store, and no authentication
// (trusted local transport, for example a UDS owned by the same user).
type ServerConfig struct {
	Events     EventSource
	Pairing    *PairingManager
	ReadModels *ReadModelStore
	PTY        PTYProvider
	// RequireAuth demands a valid device token on every method except
	// pairing.exchange. It needs a Pairing manager.
	RequireAuth bool
	// AllowedMethods, when not nil, is the complete list of methods this server
	// serves. Every other registered method is refused as if it did not exist,
	// which is how a paired device is held to the allow-list of what it may do
	// instead of trusting every method a daemon happens to register. A nil slice
	// serves every registered method, and an empty non-nil slice serves none.
	AllowedMethods []string
	// MaxBodyBytes bounds one JSON-RPC request body. Zero means
	// DefaultMaxBodyBytes. A server reachable from outside the machine keeps
	// the default; a daemon raises it for the local socket alone, so a message
	// that carries images fits while a paired device posts no more than before.
	MaxBodyBytes int
	// WebDir is the directory of the companion web bundle this server serves on
	// its own origin: the page a browser opens beside the API and the event
	// stream. Empty serves no page. A directory without an index.html is
	// reported and skipped, so a daemon whose bundle was not built still serves
	// its API.
	WebDir string
	// Log records every call that failed inside the daemon: the method and the
	// error, never the params, which carry conversations and credentials. Nil
	// records nothing.
	Log *slog.Logger
}

// DefaultMaxBodyBytes bounds the JSON-RPC request body of a server that was
// not given one. It is the size a paired device may post, and what every
// server serves unless the daemon raises it for the socket only the local
// window reaches, where one message carries its images.
const DefaultMaxBodyBytes = 1 << 20

// Server is the HTTP JSON-RPC + WebSocket gateway.
type Server struct {
	events       EventSource
	pairing      *PairingManager
	readModels   *ReadModelStore
	pty          PTYProvider
	requireAuth  bool
	allowed      map[string]struct{}
	maxBodyBytes int
	web          http.Handler
	log          *slog.Logger

	mu       sync.RWMutex
	handlers map[string]RPCHandlerFunc

	// streamsMu guards the live streams opened by paired devices, so a revoked
	// device loses its event and terminal streams the moment the revocation is
	// recorded instead of when the connection happens to notice.
	streamsMu sync.Mutex
	streams   map[string]map[*deviceStream]struct{}

	// clients is the live view of every client this gateway serves at the same
	// time, together with the caller scope each of them was resolved to. It is
	// never nil, so a handler can ask who else is connected without checking.
	clients *ClientRegistry
}

// deviceStream is one open stream of a paired device.
type deviceStream struct {
	cancel context.CancelFunc
}

// NewServer builds a Server with its built-in methods registered.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.RequireAuth && cfg.Pairing == nil {
		return nil, errors.New("gateway: RequireAuth needs a Pairing manager")
	}
	s := &Server{
		events:       cfg.Events,
		pairing:      cfg.Pairing,
		readModels:   cfg.ReadModels,
		pty:          cfg.PTY,
		requireAuth:  cfg.RequireAuth,
		allowed:      allowedMethodSet(cfg.AllowedMethods),
		maxBodyBytes: cfg.MaxBodyBytes,
		log:          cfg.Log,
		handlers:     make(map[string]RPCHandlerFunc),
		streams:      make(map[string]map[*deviceStream]struct{}),
		clients:      NewClientRegistry(),
	}
	if s.maxBodyBytes <= 0 {
		s.maxBodyBytes = DefaultMaxBodyBytes
	}
	if s.events == nil {
		s.events = NewMemoryEventSource()
	}
	if s.pairing == nil {
		s.pairing = NewPairingManager()
	}
	if s.readModels == nil {
		s.readModels = NewReadModelStore()
	}
	if cfg.WebDir != "" {
		bundle, err := newWebBundle(cfg.WebDir)
		if err != nil {
			// The API and the event stream are served either way, so a bundle
			// that is not there is reported instead of keeping the gateway from
			// starting. A browser that opens the origin gets the same not-found
			// it would get without a bundle at all.
			if s.log != nil {
				s.log.Warn("web bundle not served", "dir", cfg.WebDir, "error", err)
			}
		} else {
			s.web = bundle
		}
	}
	// A revoked device has to lose the streams it holds now, not on its next
	// reconnect attempt.
	s.pairing.AddRevokeListener(s.closeDeviceStreams)
	s.registerBuiltins()
	return s, nil
}

// allowedMethodSet turns the configured allow-list into a lookup set. A nil
// slice keeps the zero set, which is what serves every registered method.
func allowedMethodSet(methods []string) map[string]struct{} {
	if methods == nil {
		return nil
	}
	set := make(map[string]struct{}, len(methods))
	for _, name := range methods {
		set[name] = struct{}{}
	}
	return set
}

// BodyLimit reports the most one JSON-RPC request body may take on this
// server: the configured size, or the default when none was given.
func (s *Server) BodyLimit() int { return s.maxBodyBytes }

// methodAllowed reports whether the server serves method at all.
func (s *Server) methodAllowed(method string) bool {
	if s.allowed == nil {
		return true
	}
	_, ok := s.allowed[method]
	return ok
}

// trackDeviceStream registers the cancel function of one open stream of a
// paired device and returns the function that releases it. The local transport
// has no device to revoke, so its streams are left alone.
func (s *Server) trackDeviceStream(identity Identity, cancel context.CancelFunc) func() {
	if identity.Kind() != IdentityKindDevice {
		return func() {}
	}
	entry := &deviceStream{cancel: cancel}
	s.streamsMu.Lock()
	if s.streams == nil {
		s.streams = make(map[string]map[*deviceStream]struct{})
	}
	if s.streams[identity.DeviceID()] == nil {
		s.streams[identity.DeviceID()] = make(map[*deviceStream]struct{})
	}
	s.streams[identity.DeviceID()][entry] = struct{}{}
	s.streamsMu.Unlock()
	return func() {
		s.streamsMu.Lock()
		defer s.streamsMu.Unlock()
		if set := s.streams[identity.DeviceID()]; set != nil {
			delete(set, entry)
			if len(set) == 0 {
				delete(s.streams, identity.DeviceID())
			}
		}
	}
}

// closeDeviceStreams cancels every live stream of one revoked device.
func (s *Server) closeDeviceStreams(deviceID string) {
	s.streamsMu.Lock()
	entries := make([]*deviceStream, 0, len(s.streams[deviceID]))
	for entry := range s.streams[deviceID] {
		entries = append(entries, entry)
	}
	s.streamsMu.Unlock()
	for _, entry := range entries {
		entry.cancel()
	}
}

// Clients reports the clients this gateway serves right now, with the caller
// scope of each of them. The answer is one snapshot: several clients connect
// to one daemon at the same time, and this is how a caller sees them.
func (s *Server) Clients() []ConnectedClient {
	return s.clients.Snapshot()
}

func (s *Server) registerBuiltins() {
	s.handlers["gateway.ping"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		return pingResult{OK: true, BootID: s.EventBootID()}, nil
	}
	// Who is connected right now, with the caller scope of each client. The
	// studio, the CLI, a lead agent and any paired device are listed beside
	// each other, which is what lets a caller see that it is not alone on this
	// daemon. The remote gateway refuses this method: it is not on the
	// allow-list a paired device is held to.
	s.handlers["gateway.clients"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		return s.Clients(), nil
	}
	s.handlers["gateway.listEvents"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			LastSeq  *int64 `json:"lastSeq"`
			AfterSeq *int64 `json:"afterSeq"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
			}
		}
		after := int64(0)
		if p.AfterSeq != nil {
			after = *p.AfterSeq
		} else if p.LastSeq != nil {
			after = *p.LastSeq
		}
		if after < 0 {
			return nil, &RPCError{Code: codeInvalidParams, Message: "lastSeq must be non-negative"}
		}
		// A cursor past the newest sequence number of this boot cannot come
		// from this boot: sequence numbers restart on every boot, so replaying
		// from 0 is what lets a client carrying an earlier cursor see the events
		// of this boot instead of an empty backlog.
		after = s.rewindStaleCursor(ctx, after)
		events, err := s.events.ListAfter(ctx, after)
		if err != nil {
			return nil, err
		}
		if events == nil {
			events = []GatewayEvent{}
		}
		return events, nil
	}
	s.handlers["gateway.notificationBadge"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		state, ok := s.readModels.NotificationBadge()
		if !ok {
			return nil, &RPCError{Code: codeNotFound, Message: "notification badge not available"}
		}
		return state, nil
	}
	s.handlers["gateway.usageSnapshot"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.SessionID == "" {
			return nil, &RPCError{Code: codeInvalidParams, Message: "sessionId is required"}
		}
		snap, ok := s.readModels.UsageSnapshot(p.SessionID)
		if !ok {
			return nil, &RPCError{Code: codeNotFound, Message: "usage snapshot not found"}
		}
		return snap, nil
	}
	s.handlers["gateway.planHexMap"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			PlanID string `json:"planId"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.PlanID == "" {
			return nil, &RPCError{Code: codeInvalidParams, Message: "planId is required"}
		}
		snap, ok := s.readModels.PlanHexMap(p.PlanID)
		if !ok {
			return nil, &RPCError{Code: codeNotFound, Message: "plan hex map not found"}
		}
		return snap, nil
	}
	// The map a shell follows is the one of a project, or of the project that
	// changed last when the caller names none: a phone that has just connected
	// reads it before the first update of the event stream arrives.
	s.handlers["gateway.activePlanHexMap"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ProjectID string `json:"projectId"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
			}
		}
		snap, ok := s.readModels.ActivePlanHexMap(strings.TrimSpace(p.ProjectID))
		if !ok {
			return nil, &RPCError{Code: codeNotFound, Message: "active plan hex map not found"}
		}
		return snap, nil
	}
	s.handlers["pairing.exchange"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Code       string `json:"code"`
			DeviceName string `json:"deviceName"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
		token, dev, err := s.pairing.ExchangeFrom(remoteSource(ctx), p.Code, p.DeviceName)
		if err != nil {
			return nil, &RPCError{Code: codeUnauthorized, Message: err.Error()}
		}
		return map[string]string{
			"token":      token,
			"deviceId":   dev.ID,
			"deviceName": dev.Name,
		}, nil
	}
}

// RegisterMethod adds a handler. Registering the same name twice is an error.
func (s *Server) RegisterMethod(name string, fn RPCHandlerFunc) error {
	if name == "" {
		return errors.New("gateway: method name is required")
	}
	if fn == nil {
		return errors.New("gateway: handler is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.handlers[name]; exists {
		return fmt.Errorf("gateway: method %q already registered", name)
	}
	s.handlers[name] = fn
	return nil
}

// defaultReadHeaderTimeout bounds how long a client may take to send the
// headers of a request. A connection that opens and then says nothing would
// otherwise hold a goroutine for as long as it likes, so the listener that
// answers the network gives up on it. A request body is not bounded here: an
// RPC call carries a whole message, and BodyLimit is what bounds that.
const defaultReadHeaderTimeout = 10 * time.Second

// Serve accepts connections on l until it is closed.
func (s *Server) Serve(l net.Listener) error {
	return s.httpServer().Serve(l)
}

// httpServer is the HTTP server Serve runs. It is never the bare handler: a
// client that opens a connection and never finishes its headers would hold that
// connection for as long as it liked, so the headers have to arrive inside
// ReadHeaderTimeout. A request body is not timed here, because an RPC call
// carries a whole message; BodyLimit is what bounds it.
func (s *Server) httpServer() *http.Server {
	return &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: defaultReadHeaderTimeout,
	}
}

// Handler returns the gateway HTTP routing: POST /rpc, GET /events,
// GET /ws for the event stream, /pty/{id} for terminal streaming, and
// GET /healthz. A configured companion web bundle is served under / for every
// path those routes do not claim, so a phone opens the page and reaches the API
// on one origin.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", s.handleRPC)
	mux.HandleFunc("GET /events", s.handleEventsHTTP)
	mux.HandleFunc("GET /ws", s.handleEventsWS)
	mux.HandleFunc("/pty/", s.handlePTYWS)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, pingResult{OK: true, BootID: s.EventBootID()})
	})
	if s.web != nil {
		// Every route above is more specific than "/", so the bundle never
		// shadows the API, the event stream or the liveness probe.
		mux.Handle("/", s.web)
	}
	return mux
}

// pingResult is the liveness handshake of a gateway. BootID names the boot the
// gateway's event sequence numbers belong to, so a client that reconnects also
// learns whether its cursor is still comparable.
type pingResult struct {
	OK     bool   `json:"ok"`
	BootID string `json:"bootId,omitempty"`
}

// EventBootID reports the boot id of the event log, or an empty string when the
// configured EventSource does not tag its events with one.
func (s *Server) EventBootID() string {
	if provider, ok := s.events.(BootIDProvider); ok {
		return provider.BootID()
	}
	return ""
}

// EventLastSeq reports the newest sequence number the event log assigned. It
// returns 0 for an empty log. Callers that answer a GenUI snapshot use it to
// tell a reconnecting client where its cursor stands.
func (s *Server) EventLastSeq(ctx context.Context) (int64, error) {
	if provider, ok := s.events.(LastSeqProvider); ok {
		return provider.LastSeq(), nil
	}
	events, err := s.events.ListAfter(ctx, 0)
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, nil
	}
	return events[len(events)-1].Seq, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// authorize enforces the device token when RequireAuth is set and reports the
// authenticated caller.
func (s *Server) authorize(r *http.Request) (Identity, error) {
	return s.authenticate(r)
}

// authenticate resolves the trusted caller of one request. On the trusted local
// transport every request is the local operator; when RequireAuth is set the
// identity comes from the device token and from nothing else. Method handlers
// receive the result through the context (see IdentityFromContext) and must
// never read a caller identity out of request params.
func (s *Server) authenticate(r *http.Request) (Identity, error) {
	if !s.requireAuth {
		return LocalIdentity(), nil
	}
	token := ""
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if token == "" {
		token = r.Header.Get("X-Device-Token")
	}
	if token == "" {
		return Identity{}, &RPCError{Code: codeUnauthorized, Message: "missing device token"}
	}
	device, err := s.pairing.Authenticate(token)
	if err != nil {
		return Identity{}, &RPCError{Code: codeUnauthorized, Message: "invalid device token"}
	}
	return DeviceIdentity(device.ID, device.Name), nil
}

// allowedOrigin reports whether a request may reach the routes that answer with
// the state of the daemon. A request without an Origin header does not come from
// a page in a browser — a script, the desktop app and a caller on the local
// socket send none — and is let through. A request that carries one has to name
// the host this gateway serves: a page on another origin, a page on the same
// host over another port and the opaque "null" origin of a sandboxed frame are
// all refused. A cross-site page could not read our answer anyway; what it can
// do is make the browser send a request that changes something, and that is what
// this check, and the body the RPC route accepts, stop.
func allowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if strings.EqualFold(origin, "null") {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	return strings.EqualFold(canonicalOriginHost(parsed.Host, scheme), canonicalOriginHost(r.Host, requestScheme(r)))
}

// requestScheme reports the scheme a request arrived on. Only TLS turns it into
// https, which is the scheme the page of the bundle was loaded with.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// canonicalOriginHost normalises host[:port] for comparison: the default port of
// a scheme is implied by it, so "daemon.test" and "daemon.test:80" name one host
// over http.
func canonicalOriginHost(host, scheme string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return ""
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		return name
	}
	return host
}

// jsonBody reports whether a request announces the JSON body the RPC route
// reads. A browser that posts a form sends application/x-www-form-urlencoded
// and a cross-site fetch that stays simple sends text/plain, so anything but
// application/json is refused before the body is read. A browser always sends a
// content type with a body and Sec-Fetch-* with every request, so a request that
// sends neither — a local tool, a test, the desktop app — keeps working, and
// every cross-site request was refused by allowedOrigin before it got here.
func jsonBody(r *http.Request) bool {
	raw := strings.TrimSpace(r.Header.Get("Content-Type"))
	if raw == "" {
		return r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Sec-Fetch-Mode") == ""
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

// remoteSourceKey carries the network source of a request down to the method
// handlers, which never see the *http.Request itself.
type remoteSourceKey struct{}

// withRemoteSource stamps ctx with the address a request came from, so a handler
// that answers an unauthenticated method can be held to that source.
func withRemoteSource(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, remoteSourceKey{}, clientSource(r))
}

// remoteSource reports the source ctx carries, or an empty string for a call
// that did not come over HTTP.
func remoteSource(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	source, _ := ctx.Value(remoteSourceKey{}).(string)
	return source
}

// clientSource is the network source of a request: the address of the peer,
// without the port it happened to use. A header that names a source
// (X-Forwarded-For) is never read here, because the caller writes it: trusting
// one would hand out a fresh attempt count for every single guess.
func clientSource(r *http.Request) string {
	if r == nil {
		return ""
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	if !allowedOrigin(r) {
		writeJSON(w, http.StatusForbidden, errorResponse(nil, codeInvalidRequest, "cross-origin request refused"))
		return
	}
	if !jsonBody(r) {
		writeJSON(w, http.StatusUnsupportedMediaType, errorResponse(nil, codeInvalidRequest, "Content-Type must be application/json"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(s.maxBodyBytes)))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse(nil, codeParseError, "request body too large or unreadable"))
		return
	}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		var batch []rpcRequest
		if err := json.Unmarshal(body, &batch); err != nil {
			writeJSON(w, http.StatusOK, errorResponse(nil, codeParseError, err.Error()))
			return
		}
		responses := make([]rpcResponse, 0, len(batch))
		for i := range batch {
			responses = append(responses, s.dispatch(r.Context(), r, &batch[i]))
		}
		writeJSON(w, http.StatusOK, responses)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusOK, errorResponse(nil, codeParseError, err.Error()))
		return
	}
	resp := s.dispatch(r.Context(), r, &req)
	status := http.StatusOK
	if resp.Error != nil && resp.Error.Code == codeUnauthorized {
		status = http.StatusUnauthorized
	}
	writeJSON(w, status, resp)
}

func errorResponse(id json.RawMessage, code int, message string) rpcResponse {
	return rpcResponse{
		JSONRPC: "2.0",
		Error:   &RPCError{Code: code, Message: message},
		ID:      id,
	}
}

func (s *Server) dispatch(ctx context.Context, r *http.Request, req *rpcRequest) (resp rpcResponse) {
	// The handlers below see params and nothing else of the request, so the
	// source it came from travels in the context.
	ctx = withRemoteSource(ctx, r)
	resp.JSONRPC = "2.0"
	resp.ID = req.ID
	defer func() {
		if rec := recover(); rec != nil {
			resp.Result = nil
			resp.Error = &RPCError{Code: codeInternalError, Message: "internal error"}
			s.logFailure(req.Method, fmt.Errorf("panic: %v", rec))
		} else if resp.Error != nil && resp.Error.Code == codeInternalError {
			s.logFailure(req.Method, resp.Error)
		}
	}()
	if req.Method == "" {
		resp.Error = &RPCError{Code: codeInvalidRequest, Message: "method is required"}
		return resp
	}
	if req.Method != "pairing.exchange" {
		identity, err := s.authenticate(r)
		if err != nil {
			var rerr *RPCError
			if errors.As(err, &rerr) {
				resp.Error = rerr
			} else {
				resp.Error = &RPCError{Code: codeUnauthorized, Message: err.Error()}
			}
			return resp
		}
		ctx = WithIdentity(ctx, identity)
		// The caller scope is resolved once, from the authenticated identity and
		// the headers of this request, and travels with the request context so
		// every handler authorises the same caller the same way.
		caller := ResolveCaller(identity, r.Header)
		if rejected := caller.RejectedScope(); rejected != "" || !caller.Trusted() {
			// A caller whose scope the gateway did not accept is refused here,
			// in front of every handler and before the client registry sees it:
			// a rejected declaration fails closed instead of relying on each
			// handler to check the caller again.
			if rejected == "" {
				rejected = "untrusted caller"
			}
			resp.Error = &RPCError{Code: codeUnauthorized, Message: "caller scope not accepted: " + rejected}
			return resp
		}
		ctx = WithCaller(ctx, caller)
		// Several clients share one daemon, so every caller is recorded with the
		// scope it was resolved to: the registry is what tells them apart.
		s.clients.Touch(caller, clientSource(r))
	}
	s.mu.RLock()
	handler, ok := s.handlers[req.Method]
	s.mu.RUnlock()
	if !ok || !s.methodAllowed(req.Method) {
		// A method outside the allow-list is answered exactly like one that does
		// not exist, so a paired device learns nothing about what honeycombd
		// could do on its local socket.
		resp.Error = &RPCError{Code: codeMethodNotFound, Message: "method not found: " + req.Method}
		return resp
	}
	result, err := handler(ctx, req.Params)
	if err != nil {
		var rerr *RPCError
		if errors.As(err, &rerr) {
			resp.Error = rerr
		} else {
			resp.Error = &RPCError{Code: codeInternalError, Message: err.Error()}
		}
		return resp
	}
	raw, merr := json.Marshal(result)
	if merr != nil {
		resp.Error = &RPCError{Code: codeInternalError, Message: merr.Error()}
		return resp
	}
	if result == nil {
		raw = json.RawMessage("null")
	}
	resp.Result = raw
	return resp
}

func (s *Server) logFailure(method string, err error) {
	if s.log != nil {
		s.log.Error("call failed", "method", method, "error", err)
	}
}

func parseLastSeq(r *http.Request) (int64, error) {
	for _, key := range []string{"last_seq", "after_seq", "lastSeq"} {
		v := r.URL.Query().Get(key)
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid %s value %q", key, v)
		}
		return n, nil
	}
	return 0, nil
}

// rewindStaleCursor keeps a cursor that points past the newest sequence number
// of this boot from silencing a stream. Sequence numbers restart on every boot,
// so a client that still carries the cursor of an earlier boot - a liveness
// probe that failed across the restart, a reconnect that missed it - would
// otherwise be answered with an empty backlog and then wait for an event that
// never arrives, because every new event of this boot is already behind its
// cursor. The cursor cannot belong to this boot, so the stream restarts from the
// first event: the boot id every event carries tells the client to rewind its
// own record.
func (s *Server) rewindStaleCursor(ctx context.Context, after int64) int64 {
	if after <= 0 {
		return after
	}
	last, err := s.EventLastSeq(ctx)
	if err != nil {
		return after
	}
	if after > last {
		return 0
	}
	return after
}

func (s *Server) handleEventsHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
		return
	}
	if _, err := s.authorize(r); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	after, err := parseLastSeq(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	after = s.rewindStaleCursor(r.Context(), after)
	events, err := s.events.ListAfter(r.Context(), after)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if events == nil {
		events = []GatewayEvent{}
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleEventsWS(w http.ResponseWriter, r *http.Request) {
	identity, authErr := s.authorize(r)
	// A browser cannot set a header on a WebSocket, so it asks for the
	// first-frame handshake instead: the upgrade is accepted without a
	// credential, and the connection stays silent until its first frame
	// carried one (see wsauth.go). A request that presents no header and did
	// not ask for the handshake is refused here, before any upgrade.
	frameAuth := wantsFrameAuth(r)
	if authErr != nil && !frameAuth {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	after, err := parseLastSeq(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if frameAuth {
		if authErr != nil {
			identity, err = s.authenticateFrame(ctx, conn)
			if err != nil {
				closeFrameAuth(conn, err)
				return
			}
		}
		// The client waits for the acknowledgement of the handshake before it
		// reads the stream, so it goes out before any event can be written.
		if err := ackFrameAuth(ctx, conn); err != nil {
			return
		}
	}
	release := s.trackDeviceStream(identity, cancel)
	defer release()
	// The event stream is a connection of its own: the client is connected from
	// here on, whatever its caller scope, and gone when the stream ends.
	detach := s.clients.AttachStream(ResolveCaller(identity, r.Header), ClientKindEvents, clientSource(r))
	defer detach()
	if frameAuth {
		if identity.Kind() == IdentityKindDevice && !s.deviceStillPaired(identity.DeviceID()) {
			// Revoked between the handshake and the tracking: the revocation
			// did not see this stream, so it ends here.
			return
		}
	} else if _, err := s.authorize(r); err != nil {
		// Revoked between the first check and the tracking: the revocation did
		// not see this stream, so it ends here.
		return
	}
	stream, err := s.events.Subscribe(ctx, s.rewindStaleCursor(ctx, after))
	if err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-stream:
			if !ok {
				return
			}
			raw, merr := json.Marshal(ev)
			if merr != nil {
				return
			}
			if werr := conn.Write(ctx, websocket.MessageText, raw); werr != nil {
				return
			}
		}
	}
}

type ptyControl struct {
	Type string `json:"type"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

func (s *Server) handlePTYWS(w http.ResponseWriter, r *http.Request) {
	identity, err := s.authorize(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/pty/"), "/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing session id"})
		return
	}
	if s.pty == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pty sessions not configured"})
		return
	}
	var (
		session *hpty.Session
		ok      bool
	)
	if scoped, isScoped := s.pty.(ScopedPTYProvider); isScoped {
		session, ok = scoped.SessionFor(identity, id)
	} else {
		session, ok = s.pty.Session(id)
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	release := s.trackDeviceStream(identity, cancel)
	defer release()
	// One terminal may be attached by the client that opened it and the person
	// at this computer at the same time, so the attachment is recorded as one
	// connection of that caller instead of being assumed to be the only one.
	detach := s.clients.AttachStream(ResolveCaller(identity, r.Header), ClientKindPTY, clientSource(r))
	defer detach()
	if _, err := s.authorize(r); err != nil {
		// Revoked between the first check and the tracking: the revocation did
		// not see this stream, so it ends here.
		return
	}
	done := make(chan struct{}, 2)

	// Session -> client: binary output frames, text title/exit frames.
	go func() {
		defer func() { done <- struct{}{} }()
		events := session.Events()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				switch ev.Kind {
				case hpty.EventOutput:
					if werr := conn.Write(ctx, websocket.MessageBinary, ev.Data); werr != nil {
						return
					}
				case hpty.EventTitle:
					raw, _ := json.Marshal(map[string]string{"type": "title", "title": ev.Title})
					if werr := conn.Write(ctx, websocket.MessageText, raw); werr != nil {
						return
					}
				case hpty.EventExit:
					raw, _ := json.Marshal(map[string]any{"type": "exit", "exitCode": ev.ExitCode})
					_ = conn.Write(ctx, websocket.MessageText, raw)
					return
				}
			}
		}
	}()

	// Client -> session: binary input frames, text resize frames.
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			typ, data, rerr := conn.Read(ctx)
			if rerr != nil {
				return
			}
			switch typ {
			case websocket.MessageBinary:
				if _, werr := session.Write(data); werr != nil {
					return
				}
			case websocket.MessageText:
				var ctl ptyControl
				if jerr := json.Unmarshal(data, &ctl); jerr == nil && ctl.Type == "resize" {
					_ = session.Resize(ctl.Cols, ctl.Rows)
				}
			}
		}
	}()

	<-done
	cancel()
}
