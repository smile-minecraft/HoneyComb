package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	hpty "github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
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

// MemoryEventSource is an in-memory EventSource for tests and embedded use.
// Every instance is one boot: it carries a fresh boot id, and its sequence
// numbers start at 1 again.
type MemoryEventSource struct {
	mu      sync.Mutex
	events  []GatewayEvent
	subs    map[chan GatewayEvent]struct{}
	nextSeq int64
	bootID  string
}

var (
	_ EventSource     = (*MemoryEventSource)(nil)
	_ BootIDProvider  = (*MemoryEventSource)(nil)
	_ LastSeqProvider = (*MemoryEventSource)(nil)
)

// NewMemoryEventSource returns an empty in-memory event log for one boot. The
// boot id is drawn from crypto/rand, so two sources built in the same process,
// in the same millisecond, still never share one.
func NewMemoryEventSource() *MemoryEventSource {
	return &MemoryEventSource{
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
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// A subscriber more than 4096 events behind drops live
			// delivery; it can resync with ListAfter(lastSeq).
		}
	}
	return ev
}

// ListAfter returns every stored event with Seq greater than afterSeq. The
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
	out := make([]GatewayEvent, 0)
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

// Subscribe streams the backlog after afterSeq followed by live events.
func (s *MemoryEventSource) Subscribe(ctx context.Context, afterSeq int64) (<-chan GatewayEvent, error) {
	s.mu.Lock()
	backlog := make([]GatewayEvent, 0)
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			backlog = append(backlog, ev)
		}
	}
	in := make(chan GatewayEvent, 4096)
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
			case ev := <-in:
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
}

// Server is the HTTP JSON-RPC + WebSocket gateway.
type Server struct {
	events      EventSource
	pairing     *PairingManager
	readModels  *ReadModelStore
	pty         PTYProvider
	requireAuth bool

	mu       sync.RWMutex
	handlers map[string]RPCHandlerFunc
}

// NewServer builds a Server with its built-in methods registered.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.RequireAuth && cfg.Pairing == nil {
		return nil, errors.New("gateway: RequireAuth needs a Pairing manager")
	}
	s := &Server{
		events:      cfg.Events,
		pairing:     cfg.Pairing,
		readModels:  cfg.ReadModels,
		pty:         cfg.PTY,
		requireAuth: cfg.RequireAuth,
		handlers:    make(map[string]RPCHandlerFunc),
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
	s.registerBuiltins()
	return s, nil
}

func (s *Server) registerBuiltins() {
	s.handlers["gateway.ping"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		return pingResult{OK: true, BootID: s.EventBootID()}, nil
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
	s.handlers["pairing.exchange"] = func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Code       string `json:"code"`
			DeviceName string `json:"deviceName"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
		token, dev, err := s.pairing.Exchange(p.Code, p.DeviceName)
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

// Serve accepts connections on l until it is closed.
func (s *Server) Serve(l net.Listener) error {
	return http.Serve(l, s.Handler())
}

// Handler returns the gateway HTTP routing: POST /rpc, GET /events,
// GET /ws for the event stream, /pty/{id} for terminal streaming, and
// GET /healthz.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", s.handleRPC)
	mux.HandleFunc("GET /events", s.handleEventsHTTP)
	mux.HandleFunc("GET /ws", s.handleEventsWS)
	mux.HandleFunc("/pty/", s.handlePTYWS)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, pingResult{OK: true, BootID: s.EventBootID()})
	})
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

// authorize enforces the device token when RequireAuth is set.
func (s *Server) authorize(r *http.Request) error {
	_, err := s.authenticate(r)
	return err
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

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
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
	resp.JSONRPC = "2.0"
	resp.ID = req.ID
	defer func() {
		if rec := recover(); rec != nil {
			resp.Result = nil
			resp.Error = &RPCError{Code: codeInternalError, Message: "internal error"}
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
	}
	s.mu.RLock()
	handler, ok := s.handlers[req.Method]
	s.mu.RUnlock()
	if !ok {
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
	if err := s.authorize(r); err != nil {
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
	if err := s.authorize(r); err != nil {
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
	if err := s.authorize(r); err != nil {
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
	session, ok := s.pty.Session(id)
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
