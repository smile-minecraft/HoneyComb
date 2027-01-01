package session

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// gateway is an in-process honeycombd: it answers the JSON-RPC methods a paired
// phone may call over POST /rpc and streams its event log over the websocket the
// companion dials, the way the remote gateway of the daemon does.
type gateway struct {
	t      *testing.T
	server *httptest.Server
	token  string
	code   string

	mu          sync.Mutex
	bootID      string
	seq         int64
	events      []client.Event
	sessions    []client.Session
	bots        []client.BotInfo
	projects    []client.Project
	agents      []client.ACPAgentInfo
	messages    map[string][]client.SessionMessage
	states      map[string]client.SessionState
	badge       protocol.NotificationBadgeState
	snapshot    protocol.GenUISnapshot
	snapshotErr bool

	// hexMaps are the active hex maps the gateway holds by project, and
	// hexMapLatest names the project that changed last, which is what
	// gateway.activePlanHexMap("") answers.
	hexMaps      map[string]protocol.PlanHexMapSnapshot
	hexMapLatest string
	// hexMapParams is every projectId the companion asked for.
	hexMapParams []string

	// calls is every RPC method the gateway served, in arrival order.
	calls []string
	// answers is every permission answer the gateway accepted.
	answers []recordedAnswer
	// cancels is the session id of every stop the gateway accepted.
	cancels []string
	// creates is every session.create the gateway served.
	creates []client.SessionCreate
	// sessionOptions are the options agent.options answers with, and
	// optionAsks is every question the companion put to it.
	sessionOptions []client.AgentOption
	optionAsks     []client.AgentOptionsParams
	// sends is every session.send the gateway served.
	sends []client.SessionMessage
	// escalations is the escalation list the gateway serves.
	escalations []client.BotEscalation
	// decisions is every bot.escalation.decide the gateway served.
	decisions []recordedDecision
	// usage are the usage snapshots the gateway holds by session id, which is
	// what usage.get answers and what an agent reports with usage.report.
	usage map[string]protocol.UsageAndContextSnapshot
	// themeID is the theme the gateway reports, empty for the one honeycombd
	// reports before anyone sets one.
	themeID string
	// protocolVersion is the protocol version the gateway reports in
	// system.health, empty for the one this build speaks.
	protocolVersion string
	// readAcks is every notifications.mark_read the gateway served.
	readAcks []client.ReadAck
	// dispatched is every genui.dispatchAction the gateway served.
	dispatched []protocol.UIActionEvent
	// resumes is the last_seq of every websocket dial.
	resumes []int64
	// refuse makes every RPC answer 401, as a revoked device credential does.
	refuse bool
	// failRPCs answers these methods with the given JSON-RPC error.
	failRPCs map[string]*client.RPCError
	// subs are the live event streams, wake them on every published event.
	subs map[chan client.Event]struct{}
	// conns are the open websocket connections, so a test can drop them.
	conns map[*websocket.Conn]struct{}
	// holds stops handing live events to the open streams while they are still
	// appended to the log, as a network path that silently drops them does.
	holds bool
}

// recordedAnswer is one session.permission.respond the gateway served.
type recordedAnswer struct {
	SessionID    string
	PermissionID string
	ChoiceID     string
}

// recordedDecision is one bot.escalation.decide the gateway served.
type recordedDecision struct {
	EscalationID string
	Decision     string
}

// newGateway starts one fake honeycombd that accepts code and issues token.
func newGateway(t *testing.T) *gateway {
	t.Helper()
	g := &gateway{
		t:        t,
		token:    "device-token-secret",
		code:     "123456",
		bootID:   "boot-1",
		messages: make(map[string][]client.SessionMessage),
		states:   make(map[string]client.SessionState),
		badge:    testBadge(0),
		snapshot: protocol.GenUISnapshot{BootID: "boot-1"},
		hexMaps:  make(map[string]protocol.PlanHexMapSnapshot),
		usage:    make(map[string]protocol.UsageAndContextSnapshot),
		subs:     make(map[chan client.Event]struct{}),
		conns:    make(map[*websocket.Conn]struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(remote.RPCPath, g.serveRPC)
	mux.HandleFunc(remote.SocketPath, g.serveSocket)
	g.server = httptest.NewServer(mux)
	t.Cleanup(g.close)
	return g
}

// close stops the fake gateway and every connection it still holds.
func (g *gateway) close() {
	if g.server == nil {
		return
	}
	g.server.Close()
	g.server = nil
}

// URL returns the broker origin the companion dials.
func (g *gateway) URL() string { return g.server.URL }

// config returns a session configuration that reaches this gateway with the
// given pairing code, using storage for the device credential.
func (g *gateway) config(storage remote.TokenStorage, code string) Config {
	g.t.Helper()
	return Config{
		Endpoint:   g.URL(),
		Policy:     remote.Policy{AllowInsecureLoopback: true},
		Code:       code,
		DeviceName: "phone",
		Tokens:     storage,
		Reconnect:  client.ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond},
	}
}

// serveRPC answers one JSON-RPC request of the gateway.
func (g *gateway) serveRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "malformed request", http.StatusBadRequest)
		return
	}
	g.mu.Lock()
	g.calls = append(g.calls, request.Method)
	refuse := g.refuse
	failure := g.failRPCs[request.Method]
	g.mu.Unlock()
	if refuse {
		http.Error(w, "the device credential was revoked", http.StatusUnauthorized)
		return
	}
	if failure != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": client.JSONRPCVersion, "id": request.ID, "error": failure})
		return
	}
	result, rpcErr := g.answer(request.Method, request.Params, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	if rpcErr != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": client.JSONRPCVersion, "id": request.ID, "error": rpcErr})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": client.JSONRPCVersion, "id": request.ID, "result": result})
}

// answer serves one method the paired-device allow-list covers.
func (g *gateway) answer(method string, params json.RawMessage, auth string) (any, *client.RPCError) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch method {
	case client.MethodPairingExchange:
		var in struct {
			Code       string `json:"code"`
			DeviceName string `json:"deviceName"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		if g.token == "" || in.Code != g.code {
			return nil, rpcError(client.CodeUnauthorized, "the pairing code is not valid")
		}
		return client.PairingResult{Token: g.token, DeviceID: "device-phone", DeviceName: in.DeviceName}, nil
	case client.MethodPing:
		return map[string]string{"bootId": g.bootID}, nil
	case client.MethodSessionList:
		if g.sessions == nil {
			return []client.Session{}, nil
		}
		return g.sessions, nil
	case client.MethodBotList:
		if g.bots == nil {
			return []client.BotInfo{}, nil
		}
		return g.bots, nil
	case client.MethodBotEscalationList:
		if g.escalations == nil {
			return []client.BotEscalation{}, nil
		}
		return g.escalations, nil
	case client.MethodBotEscalationDecide:
		var in client.BotEscalationDecideParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		status := client.BotEscalationApproved
		if in.Decision == client.BotEscalationReject {
			status = client.BotEscalationRejected
		}
		g.decisions = append(g.decisions, recordedDecision{EscalationID: in.EscalationID, Decision: in.Decision})
		decided := client.BotEscalation{ID: in.EscalationID, Status: status, Decision: in.Decision}
		for i := range g.escalations {
			if g.escalations[i].ID == in.EscalationID {
				g.escalations[i].Status = status
				g.escalations[i].Decision = in.Decision
				decided = g.escalations[i]
				break
			}
		}
		return decided, nil
	case client.MethodSessionMessages:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		messages := g.messages[in.SessionID]
		if messages == nil {
			return []client.SessionMessage{}, nil
		}
		return messages, nil
	case client.MethodSessionState:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		state, ok := g.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		return state, nil
	case client.MethodProjectList:
		if g.projects == nil {
			return []client.Project{}, nil
		}
		return g.projects, nil
	case client.MethodACPList:
		if g.agents == nil {
			return []client.ACPAgentInfo{}, nil
		}
		return g.agents, nil
	case client.MethodAgentOptions:
		var in client.AgentOptionsParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		g.optionAsks = append(g.optionAsks, in)
		if g.sessionOptions == nil {
			return []client.AgentOption{}, nil
		}
		return g.sessionOptions, nil
	case client.MethodSessionCreate:
		var in client.SessionCreate
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		g.creates = append(g.creates, in)
		created := client.Session{
			ID:        fmt.Sprintf("session-new-%d", len(g.creates)),
			ProjectID: in.ProjectID,
			Title:     in.Title,
			Agent:     in.Agent,
		}
		g.sessions = append(g.sessions, created)
		return created, nil
	case client.MethodSessionSend:
		var in struct {
			SessionID string `json:"sessionId"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		message := client.SessionMessage{
			ID:        fmt.Sprintf("message-new-%d", len(g.sends)+1),
			SessionID: in.SessionID,
			Role:      client.SessionRoleUser,
			Text:      in.Text,
		}
		// The daemon stores the message and announces it; the event of the
		// publish below is what a refetch sees as well as the stream does.
		g.sends = append(g.sends, message)
		return message, nil
	case client.MethodNotificationBadgeState:
		return g.badge, nil
	case client.MethodNotificationsMarkRead:
		var ack client.ReadAck
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &ack); err != nil {
				return nil, rpcError(client.CodeInvalidParams, err.Error())
			}
		}
		g.readAcks = append(g.readAcks, ack)
		// The daemon answers the badge that is left and publishes it.
		g.badge = testBadge(0)
		return map[string]any{"ok": true, "totalUnread": 0}, nil
	case client.MethodUsageGet:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		snap, ok := g.usage[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no usage is reported for session "+in.SessionID)
		}
		return snap, nil
	case client.MethodThemeGet:
		id := g.themeID
		if id == "" {
			id = protocol.MidnightPlumID
		}
		return map[string]any{"id": id, "available": protocol.ThemeCatalogIDs()}, nil
	case client.MethodSystemHealth:
		version := g.protocolVersion
		if version == "" {
			version = protocol.Version
		}
		return map[string]any{"status": "ok", "ok": true, "protocolVersion": version, "version": "test"}, nil
	case client.MethodGenUIDispatchAction:
		var event protocol.UIActionEvent
		if err := json.Unmarshal(params, &event); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		g.dispatched = append(g.dispatched, event)
		return protocol.UIActionAck{RequestID: event.RequestID, Status: protocol.UIActionAckDelivered}, nil
	case client.MethodGenUISnapshot:
		if g.snapshotErr {
			return nil, rpcError(client.CodeInternalError, "the snapshot is not ready")
		}
		return g.snapshot, nil
	case client.MethodActivePlanHexMap:
		var in struct {
			ProjectID string `json:"projectId"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, rpcError(client.CodeInvalidParams, err.Error())
			}
		}
		project := strings.TrimSpace(in.ProjectID)
		g.hexMapParams = append(g.hexMapParams, project)
		if project == "" {
			project = g.hexMapLatest
		}
		snap, ok := g.hexMaps[project]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "active plan hex map not found")
		}
		return snap, nil
	case client.MethodSessionPermissionRespond:
		var in struct {
			SessionID    string `json:"sessionId"`
			PermissionID string `json:"permissionId"`
			ChoiceID     string `json:"choiceId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		state, ok := g.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		if _, ok := state.Permission(in.PermissionID); !ok {
			return nil, rpcError(client.CodeInvalidParams, "the agent is not waiting on that question")
		}
		g.answers = append(g.answers, recordedAnswer{SessionID: in.SessionID, PermissionID: in.PermissionID, ChoiceID: in.ChoiceID})
		remaining := make([]client.SessionPermission, 0, len(state.Permissions))
		for _, question := range state.Permissions {
			if question.ID != in.PermissionID {
				remaining = append(remaining, question)
			}
		}
		state.Permissions = remaining
		if state.Status == client.SessionStatusAwaitingPermission {
			// The agent goes on with the turn the answer unblocked.
			state.Status = client.SessionStatusRunning
		}
		g.states[state.SessionID] = state
		return map[string]bool{"ok": true}, nil
	case client.MethodSessionCancel:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		g.cancels = append(g.cancels, in.SessionID)
		state, ok := g.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		// A stopped turn leaves the agent resting without questions.
		state.Status = client.SessionStatusIdle
		state.Permissions = nil
		g.states[state.SessionID] = state
		return map[string]bool{"ok": true}, nil
	default:
		_ = auth
		return nil, rpcError(client.CodeMethodNotFound, method+" is not served to a paired device")
	}
}

// serveSocket streams the event log the way the gateway does: the backlog after
// last_seq, then every live event until the connection ends.
func (g *gateway) serveSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	var lastSeq int64
	if raw := r.URL.Query().Get(remote.LastSeqParam); raw != "" {
		lastSeq, _ = strconv.ParseInt(raw, 10, 64)
	}
	live := make(chan client.Event, 256)
	g.mu.Lock()
	g.resumes = append(g.resumes, lastSeq)
	g.subs[live] = struct{}{}
	g.conns[conn] = struct{}{}
	backlog := g.afterLocked(lastSeq)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.subs, live)
		delete(g.conns, conn)
		g.mu.Unlock()
	}()

	ctx := r.Context()
	write := func(event client.Event) bool {
		raw, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			return false
		}
		return conn.Write(ctx, websocket.MessageText, raw) == nil
	}
	for _, event := range backlog {
		if !write(event) {
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-live:
			if !write(event) {
				return
			}
		}
	}
}

// afterLocked returns the backlog of one cursor, with the truncation notice the
// daemon sends when it no longer holds every event after it. The caller holds
// the mutex.
func (g *gateway) afterLocked(cursor int64) []client.Event {
	out := make([]client.Event, 0, len(g.events)+1)
	if cursor > 0 && len(g.events) > 0 && g.events[0].Seq > cursor+1 {
		payload, err := json.Marshal(protocol.EventLogTruncated{AfterSeq: cursor, FirstSeq: g.events[0].Seq})
		if err != nil {
			g.t.Errorf("marshal truncation notice: %v", err)
		}
		out = append(out, client.Event{
			Seq: cursor, BootID: g.bootID, Type: protocol.EventLogTruncatedType,
			Payload: payload, Timestamp: time.Now().UTC(),
		})
	}
	for _, event := range g.events {
		if event.Seq > cursor {
			out = append(out, event)
		}
	}
	return out
}

// publish appends one event to the log and hands it to every live stream.
func (g *gateway) publish(eventType string, payload any) client.Event {
	g.t.Helper()
	var raw json.RawMessage
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			g.t.Fatalf("marshal %s payload: %v", eventType, err)
		}
		raw = encoded
	}
	g.mu.Lock()
	g.seq++
	event := client.Event{Seq: g.seq, BootID: g.bootID, Type: eventType, Payload: raw, Timestamp: time.Now().UTC()}
	g.events = append(g.events, event)
	if eventType == eventSessionMessage {
		// A real daemon stores the message before it announces it, so a full
		// refetch after a reconnect sees it as well as the event stream does.
		var message client.SessionMessage
		if err := json.Unmarshal(raw, &message); err == nil && message.SessionID != "" {
			g.messages[message.SessionID] = append(g.messages[message.SessionID], message)
		}
	}
	subs := make([]chan client.Event, 0, len(g.subs))
	if !g.holds {
		for sub := range g.subs {
			subs = append(subs, sub)
		}
	}
	g.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub <- event:
		default:
		}
	}
	return event
}

// dropUnapplied removes every event the daemon no longer holds, keeping the
// newest keep, which is what makes it answer events.truncated to a cursor that
// lies before them.
func (g *gateway) dropUnapplied(keep int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if keep >= len(g.events) {
		return
	}
	dropped := make([]client.Event, keep)
	copy(dropped, g.events[len(g.events)-keep:])
	g.events = dropped
}

// restart boots the fake daemon again in the same data directory: sequence
// numbers start over, the boot id changes and the open connections are closed,
// exactly like a daemon restart the phone has to notice.
func (g *gateway) restart(bootID string) {
	g.mu.Lock()
	g.bootID = bootID
	g.seq = 0
	g.events = nil
	g.snapshot.BootID = bootID
	g.snapshot.LastSeq = 0
	conns := make([]*websocket.Conn, 0, len(g.conns))
	for conn := range g.conns {
		conns = append(conns, conn)
	}
	g.mu.Unlock()
	for _, conn := range conns {
		_ = conn.CloseNow()
	}
}

// hold stops handing live events to the open streams. They stay in the log, so
// the next subscription answers them or the truncation notice instead.
func (g *gateway) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.holds = true
}

// disconnect drops every open event stream, as a broken network path does.
func (g *gateway) disconnect() {
	// The phone counts as connected once its own end of the handshake is done,
	// which can be before the handler here has noted the connection. Dropping
	// nothing would leave a test waiting for a drop that never comes.
	var conns []*websocket.Conn
	for deadline := time.Now().Add(testTimeout); len(conns) == 0 && time.Now().Before(deadline); {
		g.mu.Lock()
		for conn := range g.conns {
			conns = append(conns, conn)
		}
		g.mu.Unlock()
		if len(conns) == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	for _, conn := range conns {
		_ = conn.CloseNow()
	}
}

// setSessions replaces the session list the gateway serves.
func (g *gateway) setSessions(sessions ...client.Session) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sessions = sessions
}

// setMessages replaces the transcript the gateway serves for one session.
func (g *gateway) setMessages(sessionID string, messages ...client.SessionMessage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.messages[sessionID] = messages
}

// setState replaces the live state the gateway serves for one session.
func (g *gateway) setState(state client.SessionState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.states[state.SessionID] = state
}

// setBots replaces the bot list the gateway serves.
func (g *gateway) setBots(bots ...client.BotInfo) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bots = bots
}

// setEscalations replaces the escalation list the gateway serves.
func (g *gateway) setEscalations(escalations ...client.BotEscalation) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.escalations = escalations
}

// recordedDecisions returns every escalation decision the gateway accepted.
func (g *gateway) recordedDecisions() []recordedDecision {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]recordedDecision, len(g.decisions))
	copy(out, g.decisions)
	return out
}

// setProjects replaces the project list the gateway serves.
func (g *gateway) setProjects(projects ...client.Project) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.projects = projects
}

// setAgents replaces the coding agent list the gateway serves.
func (g *gateway) setAgents(agents ...client.ACPAgentInfo) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.agents = agents
}

// setAgentOptions makes the gateway answer agent.options with these options.
func (g *gateway) setAgentOptions(options ...client.AgentOption) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sessionOptions = options
}

// recordedOptionAsks returns every agent.options question the gateway served.
func (g *gateway) recordedOptionAsks() []client.AgentOptionsParams {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]client.AgentOptionsParams(nil), g.optionAsks...)
}

// recordedCreates returns every session.create the gateway served.
func (g *gateway) recordedCreates() []client.SessionCreate {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]client.SessionCreate, len(g.creates))
	copy(out, g.creates)
	return out
}

// recordedSends returns every session.send the gateway served.
func (g *gateway) recordedSends() []client.SessionMessage {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]client.SessionMessage, len(g.sends))
	copy(out, g.sends)
	return out
}

// setBadge replaces the badge the gateway serves.
func (g *gateway) setBadge(badge protocol.NotificationBadgeState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.badge = badge
}

// setSnapshot replaces the GenUI snapshot the gateway serves.
func (g *gateway) setSnapshot(snapshot protocol.GenUISnapshot) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.snapshot = snapshot
}

// setHexMap stores the active hex map of one project as the map that changed
// last, the way the daemon does after a work or session write.
func (g *gateway) setHexMap(projectID string, snapshot protocol.PlanHexMapSnapshot) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hexMaps[projectID] = snapshot
	g.hexMapLatest = projectID
}

// recordedHexMapParams returns every projectId the companion asked for.
func (g *gateway) recordedHexMapParams() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, len(g.hexMapParams))
	copy(out, g.hexMapParams)
	return out
}

// refuseRPC makes every later RPC answer 401.
func (g *gateway) refuseRPC() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refuse = true
}

// failRPC makes one method answer a JSON-RPC error until clearFailure is called.
func (g *gateway) failRPC(method string, code int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failRPCs == nil {
		g.failRPCs = make(map[string]*client.RPCError)
	}
	g.failRPCs[method] = rpcError(code, method+" is broken")
}

// clearFailure serves every method again.
func (g *gateway) clearFailure() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failRPCs = nil
}

// countCalls reports how often one method was served.
func (g *gateway) countCalls(method string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for _, call := range g.calls {
		if call == method {
			count++
		}
	}
	return count
}

// recordedResumes returns the last_seq of every websocket dial.
func (g *gateway) recordedResumes() []int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]int64, len(g.resumes))
	copy(out, g.resumes)
	return out
}

// recordedAnswers returns every permission answer the gateway accepted.
func (g *gateway) recordedAnswers() []recordedAnswer {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]recordedAnswer, len(g.answers))
	copy(out, g.answers)
	return out
}

// recordedCancels returns the session id of every stop the gateway accepted.
func (g *gateway) recordedCancels() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, len(g.cancels))
	copy(out, g.cancels)
	return out
}

// rpcError builds one JSON-RPC error answer.
func rpcError(code int, message string) *client.RPCError {
	return &client.RPCError{Code: code, Message: message}
}
