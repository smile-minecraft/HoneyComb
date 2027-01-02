package acpserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// MethodSessionSteer injects a steering instruction into the run a session is
// waiting for. The instruction is applied at the next step boundary, so the run
// keeps its transcript and its tool results and only changes direction.
const MethodSessionSteer = "session/steer"

// Server defaults.
const (
	// DefaultProtocolVersion is the ACP protocol revision reported by initialize.
	DefaultProtocolVersion = 1
	// DefaultMaxMessageBytes bounds one JSON-RPC message read from the input.
	DefaultMaxMessageBytes = 8 << 20
	// DefaultShutdownTimeout bounds how long Close waits for the runs of an
	// in-flight prompt to settle.
	DefaultShutdownTimeout = 5 * time.Second
)

// ACP stop reasons reported in the result of session/prompt.
const (
	StopEndTurn         = "end_turn"
	StopMaxTurnRequests = "max_turn_requests"
	StopCancelled       = "cancelled"
)

// RunDefaults seeds the run of a prompt when the session does not carry the
// value itself.
type RunDefaults struct {
	Model          string
	WorktreePath   string
	BranchName     string
	ProjectID      string
	WorkID         string
	Role           protocol.SubagentRole
	ScopePaths     []string
	AllowedPresets []string
	// LocalIPC opts the spawned runs into macOS local IPC (loopback sockets,
	// unix sockets in writable directories and PTYs); it is off by default
	// and is never read from a session or prompt parameter.
	LocalIPC bool
	// Careful is the careful mode a new session starts with. A client can pick
	// another value for its session.
	Careful    bool
	Budget     swarm.BudgetSpec
	MCPServers []protocol.MCPServerSpec
	// TelemetrySink and EventSink receive the run records of a prompt. They are
	// the embedded mode sinks of the standalone server; nil drops the records.
	TelemetrySink protocol.TelemetrySink
	EventSink     protocol.EventSink
}

// Config configures an ACP server.
type Config struct {
	// Broker executes the prompts. It is required.
	Broker swarm.Broker
	// DataDir stores the session snapshots under <DataDir>/sessions. Empty keeps
	// every session in memory only.
	DataDir string
	// AgentName, AgentTitle and AgentVersion identify the server in initialize.
	AgentName    string
	AgentTitle   string
	AgentVersion string
	// ProtocolVersion is the ACP revision reported by initialize.
	ProtocolVersion int
	// Defaults seeds prompts.
	Defaults RunDefaults
	// In and Out are the JSON-RPC streams of the server. They default to
	// os.Stdin and os.Stdout in the CLI.
	In  io.Reader
	Out io.Writer
	// Now returns the current time. Nil selects time.Now.
	Now func() time.Time
	// MaxMessageBytes bounds one JSON-RPC message. Zero selects
	// DefaultMaxMessageBytes.
	MaxMessageBytes int
	// ShutdownTimeout bounds how long Close waits for the runs of an in-flight
	// prompt. Zero selects DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
}

// normalized applies the documented defaults.
func (c Config) normalized() Config {
	out := c
	if out.AgentName == "" {
		out.AgentName = swarm.Name
	}
	if out.AgentTitle == "" {
		out.AgentTitle = "WorkBee"
	}
	if out.AgentVersion == "" {
		out.AgentVersion = swarm.Version
	}
	if out.ProtocolVersion == 0 {
		out.ProtocolVersion = DefaultProtocolVersion
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.MaxMessageBytes <= 0 {
		out.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if out.ShutdownTimeout <= 0 {
		out.ShutdownTimeout = DefaultShutdownTimeout
	}
	return out
}

// Server is the ACP endpoint of WorkBee. It reads newline delimited JSON-RPC 2.0
// messages, dispatches every request on its own goroutine and writes responses
// and session/update notifications back in one serialized stream.
//
// Server is safe for concurrent use.
type Server struct {
	cfg    Config
	broker swarm.Broker
	now    func() time.Time
	out    *connection
	store  *sessionStore

	ctx    context.Context
	cancel context.CancelFunc

	wg        sync.WaitGroup
	closeOnce sync.Once
	closed    atomic.Bool
}

// New validates cfg and builds a server.
func New(cfg Config) (*Server, error) {
	if cfg.Broker == nil {
		return nil, fmt.Errorf("acpserver: %w: broker is required", swarm.ErrInvalidSpec)
	}
	if cfg.In == nil {
		return nil, fmt.Errorf("acpserver: %w: input stream is required", swarm.ErrInvalidSpec)
	}
	if cfg.Out == nil {
		return nil, fmt.Errorf("acpserver: %w: output stream is required", swarm.ErrInvalidSpec)
	}
	normalized := cfg.normalized()
	store, err := newSessionStore(normalized.DataDir, normalized.Now)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		cfg:    normalized,
		broker: normalized.Broker,
		now:    normalized.Now,
		out:    newConnection(normalized.Out),
		store:  store,
		ctx:    ctx,
		cancel: cancel,
	}, nil
}

// Serve reads the input stream until it ends, the caller context is done or the
// server is closed. It returns nil on a clean end of input.
func (s *Server) Serve(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.cancel()
		case <-stop:
		}
	}()
	defer close(stop)

	scanner := bufio.NewScanner(s.cfg.In)
	scanner.Buffer(make([]byte, 0, 64*1024), s.cfg.MaxMessageBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		s.dispatch(append([]byte(nil), line...))
		if s.ctx.Err() != nil {
			break
		}
	}
	// The input ended or the server is stopping: answer the requests already
	// accepted before returning, so a client that half closes its write side
	// still receives every response.
	drainInFlight(&s.wg, s.cfg.ShutdownTimeout)
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("acpserver: read input: %w", err)
	}
	return nil
}

// drainInFlight waits for the in-flight requests up to limit and reports
// whether they all finished.
func drainInFlight(wg *sync.WaitGroup, limit time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	if limit <= 0 {
		<-done
		return true
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// Close stops the server: it cancels the in-flight prompts and waits for their
// runs to settle. It is idempotent and leaves no goroutine behind.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cancel()
		s.wg.Wait()
	})
	return nil
}

// SessionSnapshot reports the persisted state of one session.
func (s *Server) SessionSnapshot(sessionID string) (SessionSnapshot, bool) {
	session, ok := s.store.lookup(sessionID)
	if !ok {
		return SessionSnapshot{}, false
	}
	return session.Snapshot(), true
}

// dispatch parses one message and answers it on its own goroutine.
func (s *Server) dispatch(payload []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		_ = s.out.send(errorResponse(nil, newError(codeParseError, "invalid JSON: "+err.Error(), nil)))
		return
	}
	if strings.TrimSpace(msg.Method) == "" {
		_ = s.out.send(errorResponse(msg.ID, newError(codeInvalidRequest, "method is required", nil)))
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		result, rpcErr := s.handle(msg)
		if !msg.expectsResponse() {
			return
		}
		if rpcErr != nil {
			_ = s.out.send(errorResponse(msg.ID, rpcErr))
			return
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			_ = s.out.send(errorResponse(msg.ID, newError(codeInternalError, "encode result: "+err.Error(), nil)))
			return
		}
		_ = s.out.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: encoded})
	}()
}

// expectsResponse reports whether a message is a request rather than a
// notification.
func (m rpcMessage) expectsResponse() bool {
	if len(m.ID) == 0 {
		return false
	}
	return string(bytes.TrimSpace(m.ID)) != "null"
}

// handle routes one message to its method.
func (s *Server) handle(msg rpcMessage) (any, *rpcError) {
	switch msg.Method {
	case MethodInitialize:
		return s.handleInitialize(msg.Params)
	case MethodSessionNew:
		return s.handleSessionNew(msg.Params)
	case MethodSessionLoad:
		return s.handleSessionLoad(msg.Params)
	case MethodSetConfigOption:
		return s.handleSetConfigOption(msg.Params)
	case MethodSessionPrompt:
		return s.handleSessionPrompt(msg.Params)
	case MethodSessionCancel:
		return s.handleSessionCancel(msg.Params)
	case MethodSessionSteer:
		return s.handleSessionSteer(msg.Params)
	default:
		return nil, newError(codeMethodNotFound, fmt.Sprintf("unknown method %q", msg.Method), map[string]any{"method": msg.Method})
	}
}

// handleInitialize answers the handshake of the client.
func (s *Server) handleInitialize(params json.RawMessage) (any, *rpcError) {
	var request struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	return initializeResult{
		ProtocolVersion: s.cfg.ProtocolVersion,
		AgentCapabilities: agentCapabilities{
			LoadSession: true,
			// A prompt may be steered while it runs, so the client learns from
			// the handshake that session/steer is available.
			PromptCapabilities: promptCapabilities{Steer: true},
		},
		AgentInfo: agentInfo{
			Name:    s.cfg.AgentName,
			Title:   s.cfg.AgentTitle,
			Version: s.cfg.AgentVersion,
		},
		AuthMethods: []any{},
	}, nil
}

// handleSessionNew creates a session with the attribution of the request.
func (s *Server) handleSessionNew(params json.RawMessage) (any, *rpcError) {
	var request newSessionParams
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	now := s.now()
	mcpServers := orDefaultServers(request.MCPServers, s.cfg.Defaults.MCPServers)
	if rpcErr := validateMCPServers(MethodSessionNew, mcpServers); rpcErr != nil {
		return nil, rpcErr
	}
	worktreePath := firstNonEmpty(request.WorktreePath, s.cfg.Defaults.WorktreePath, request.Cwd)
	snapshot := SessionSnapshot{
		SessionID:      newSessionID(),
		ProjectID:      firstNonEmpty(request.ProjectID, s.cfg.Defaults.ProjectID, defaultProjectID(worktreePath)),
		WorkID:         firstNonEmpty(request.WorkID, s.cfg.Defaults.WorkID),
		Cwd:            strings.TrimSpace(request.Cwd),
		WorktreePath:   worktreePath,
		BranchName:     firstNonEmpty(request.BranchName, s.cfg.Defaults.BranchName),
		ScopePaths:     orDefaultStrings(request.ScopePaths, s.cfg.Defaults.ScopePaths),
		AllowedPresets: orDefaultStrings(request.AllowedPresets, s.cfg.Defaults.AllowedPresets),
		Role:           firstNonEmpty(request.Role, string(s.cfg.Defaults.Role), string(protocol.RoleWorker)),
		Model:          firstNonEmpty(request.Model, s.cfg.Defaults.Model),
		MCPServers:     mcpServers,
		Careful:        s.cfg.Defaults.Careful,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	session := newSessionState(snapshot)
	s.store.add(session)
	if err := s.store.save(session); err != nil {
		return nil, newError(codeInternalError, err.Error(), nil)
	}
	return newSessionResult{SessionID: snapshot.SessionID, ConfigOptions: configOptions(snapshot)}, nil
}

// handleSessionLoad resumes an existing session in place. A session the server
// knows neither in memory nor on disk reports a session error.
func (s *Server) handleSessionLoad(params json.RawMessage) (any, *rpcError) {
	var request struct {
		sessionRefParams
		MCPServers *acpMCPServers `json:"mcpServers"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, newError(codeInvalidParams, "session/load: sessionId is required", nil)
	}
	if request.MCPServers != nil {
		if rpcErr := validateMCPServers(MethodSessionLoad, *request.MCPServers); rpcErr != nil {
			return nil, rpcErr
		}
	}
	session, err := s.store.load(sessionID)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return nil, sessionMissingError(sessionID)
		}
		return nil, newError(codeInternalError, "session/load: "+err.Error(), nil)
	}
	if request.MCPServers != nil {
		session.setMCPServers(*request.MCPServers, s.now())
		if err := s.store.save(session); err != nil {
			return nil, newError(codeInternalError, "session/load: "+err.Error(), nil)
		}
	}
	snapshot := session.Snapshot()
	// ACP gives the client the conversation of a loaded session as message
	// chunks before it answers the load, so the client shows the same transcript
	// the server continues.
	s.replayHistory(sessionID, snapshot.Turns)
	return loadSessionResult{
		SessionID:  snapshot.SessionID,
		Loaded:     true,
		Turns:      len(snapshot.Turns),
		ProjectID:  snapshot.ProjectID,
		WorkID:     snapshot.WorkID,
		BranchName: snapshot.BranchName,

		ConfigOptions: configOptions(snapshot),
	}, nil
}

// handleSessionPrompt dispatches one prompt as a bee run and streams its
// progress until the run finished.
func (s *Server) handleSessionPrompt(params json.RawMessage) (any, *rpcError) {
	var request promptParams
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, newError(codeInvalidParams, "session/prompt: sessionId is required", nil)
	}
	session, ok := s.store.lookup(sessionID)
	if !ok {
		return nil, sessionMissingError(sessionID)
	}
	// Reserve the run before spawning it: the broker lists a run as active as
	// soon as Spawn accepted it, so a second prompt of the same session has to
	// be refused from the moment the run is reserved rather than after the
	// handle came back.
	runID := newRunID()
	if existing, reserved := session.beginRun(runID); !reserved {
		return nil, newError(codeInvalidRequest, "session/prompt: the session already has an active prompt", map[string]any{
			"sessionId": sessionID,
			"runId":     existing,
		})
	}
	// Every path below either fails before the run starts or returns after the
	// run settled, so the reservation is dropped when the prompt handler ends. A
	// run that outlives the shutdown budget keeps it: dropping the reservation
	// while the bee is still alive would let a second prompt of the same session
	// start a second run next to it.
	releaseRun := true
	defer func() {
		if releaseRun {
			session.clearActiveRun(runID)
		}
	}()

	promptText := joinPromptBlocks(request)
	cleaned, tracking := swarm.ParsePrompt(promptText)
	if strings.TrimSpace(cleaned) == "" {
		return nil, newError(codeInvalidParams, "session/prompt: the prompt carries no task text", nil)
	}
	if tracking != nil {
		session.applyTracking(*tracking)
	}

	snapshot := session.Snapshot()
	spec := s.buildRunSpec(snapshot, cleaned, runID, sessionID, s.checkpointSink(session))
	handle, spawnErr := s.broker.Spawn(s.ctx, spec)
	if spawnErr != nil {
		return nil, newError(codeInternalError, "session/prompt: "+spawnErr.Error(), map[string]any{"runId": runID})
	}

	startedAt := s.now()
	status, waitErr := handle.Wait(s.ctx)
	settled := waitErr == nil
	if waitErr != nil {
		// The server is closing or the caller went away. Stop the bee and let it
		// settle, so no run outlives the request that started it.
		_ = s.broker.Cancel(context.Background(), runID)
		settleCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		settledStatus, settleErr := handle.Wait(settleCtx)
		cancel()
		if settleErr == nil {
			status = settledStatus
			settled = true
		}
	}
	if !settled {
		// The bee is still alive after the shutdown budget, so the status Wait
		// reported with the error is the zero value of the type. Its empty state
		// reads as a finished turn, and a turn that was never finished must not be
		// reported as one: it is cancelled with the reason instead. The session
		// stays reserved until the bee really ended, and the reservation is
		// dropped then, so the session becomes usable again on its own.
		status = canceledRunStatus(runID, waitErr)
		releaseRun = false
		go func() {
			_, _ = handle.Wait(context.Background())
			session.clearActiveRun(runID)
		}()
	}

	if status.FinalMessage != "" {
		update := agentMessageChunk(runID, status.FinalMessage)
		update.Status = string(status.State)
		s.notifyUpdate(sessionID, update)
	}

	endedAt := s.now()
	turn := Turn{
		Prompt:       cleaned,
		RunID:        runID,
		State:        string(status.State),
		StopReason:   status.StopReason,
		FinalMessage: status.FinalMessage,
		Steps:        status.Steps,
		StartedAt:    startedAt,
		EndedAt:      &endedAt,
	}
	if tracking != nil {
		copied := *tracking
		turn.Tracking = &copied
	}
	snap := session.appendTurn(turn, endedAt)
	if err := s.store.save(session); err != nil {
		return nil, newError(codeInternalError, "session/prompt: "+err.Error(), nil)
	}
	// A run that failed is an error, not an answer: a client that only reads the
	// result would show an empty turn and call the session idle. A run the user
	// cancelled stays a result, because stopping is what they asked for.
	if status.State == swarm.StateFailed {
		return nil, runFailedError(status, runID)
	}

	return promptResult{
		StopReason:        acpStopReason(status),
		WorkbeeStopReason: status.StopReason,
		State:             string(status.State),
		Error:             status.Error,
		RunID:             runID,
		FinalMessage:      status.FinalMessage,
		Steps:             status.Steps,
		WorkID:            snap.WorkID,
		ProjectID:         snap.ProjectID,
		BranchName:        snap.BranchName,
		ExecQueueWaitMs:   status.ExecQueueWaitMs,
		RAMThrottleMs:     status.RAMThrottleMs,
	}, nil
}

// handleSessionCancel cancels the run a session is waiting for.
func (s *Server) handleSessionCancel(params json.RawMessage) (any, *rpcError) {
	var request sessionRefParams
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, newError(codeInvalidParams, "session/cancel: sessionId is required", nil)
	}
	session, ok := s.store.lookup(sessionID)
	if !ok {
		return nil, sessionMissingError(sessionID)
	}
	runID := session.ActiveRun()
	if runID == "" {
		return cancelResult{SessionID: sessionID}, nil
	}
	if err := s.broker.Cancel(context.Background(), runID); err != nil && !errors.Is(err, swarm.ErrRunNotFound) {
		return nil, newError(codeInternalError, "session/cancel: "+err.Error(), map[string]any{"runId": runID})
	}
	return cancelResult{SessionID: sessionID, Canceled: true, RunID: runID}, nil
}

// checkpointSink builds the OnCheckpoint hook of one prompt. Every checkpoint
// the bee reports lands in the session snapshot and is written to disk at once,
// so a run that fails, is cancelled or is restarted still leaves the newest
// transcript behind. The hook runs inside the bee, so a checkpoint that cannot
// be written is not fatal: the turn end save reports the failure.
func (s *Server) checkpointSink(session *sessionState) func(ctx context.Context, cp agent.TranscriptCheckpoint) {
	return func(_ context.Context, cp agent.TranscriptCheckpoint) {
		session.applyCheckpoint(cp.Messages, cp.Steps, s.now())
		_ = s.store.save(session)
	}
}

// handleSessionSteer injects a steering instruction into the run a session is
// waiting for. The instruction reaches the model after the tool results of the
// step that is running, so the run keeps every result it already has and only
// changes direction. A session without an active run has nothing to steer and
// reports a state error.
func (s *Server) handleSessionSteer(params json.RawMessage) (any, *rpcError) {
	var request steerParams
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, newError(codeInvalidParams, "session/steer: sessionId is required", nil)
	}
	session, ok := s.store.lookup(sessionID)
	if !ok {
		return nil, sessionMissingError(sessionID)
	}
	instruction := strings.TrimSpace(joinPromptBlocks(promptParams{
		Prompt: request.Prompt,
		Text:   request.Text,
	}))
	if instruction == "" {
		return nil, newError(codeInvalidParams, "session/steer: the instruction carries no text", nil)
	}
	runID := session.ActiveRun()
	if runID == "" {
		return nil, newError(codeInvalidRequest, "session/steer: the session has no active prompt to steer", map[string]any{
			"sessionId": sessionID,
		})
	}
	if err := s.broker.Steer(s.ctx, runID, instruction); err != nil {
		data := map[string]any{"sessionId": sessionID, "runId": runID}
		if errors.Is(err, swarm.ErrRunNotSteerable) || errors.Is(err, agent.ErrSessionClosed) {
			return nil, newError(codeInvalidRequest, "session/steer: "+err.Error(), data)
		}
		return nil, newError(codeInternalError, "session/steer: "+err.Error(), data)
	}
	s.notifyUpdate(sessionID, Update{
		SessionUpdate: UpdateProgress,
		RunID:         runID,
		Kind:          agent.EventRunSteered,
		Text:          instruction,
		Status:        "running",
	})
	return steerResult{SessionID: sessionID, Accepted: true, RunID: runID, Steered: true}, nil
}

// buildRunSpec builds the bee run of one prompt. The tracking attribution of the
// prompt wins over the session attribution, which wins over the server defaults.
// The newest checkpoint of the session seeds the transcript, so a follow-up
// turn, a session/load restart and a retry after a failed run continue the same
// conversation instead of starting from an empty one.
func (s *Server) buildRunSpec(snapshot SessionSnapshot, prompt string, runID string, sessionID string, onCheckpoint func(context.Context, agent.TranscriptCheckpoint)) swarm.RunSpec {
	sink := &runEventSink{
		server:    s,
		sessionID: sessionID,
		runID:     runID,
		next:      s.cfg.Defaults.EventSink,
	}
	role := protocol.SubagentRole(snapshot.Role)
	if !role.IsValid() {
		role = protocol.RoleWorker
	}
	return swarm.RunSpec{
		RunID:           runID,
		ProjectID:       snapshot.ProjectID,
		WorkID:          snapshot.WorkID,
		Role:            role,
		Model:           snapshot.Model,
		Prompt:          prompt,
		WorktreePath:    snapshot.WorktreePath,
		BranchName:      snapshot.BranchName,
		ScopePaths:      scopePathsOrDefault(snapshot.ScopePaths),
		AllowedPresets:  append([]string(nil), snapshot.AllowedPresets...),
		LocalIPC:        s.cfg.Defaults.LocalIPC,
		Careful:         snapshot.Careful,
		Budget:          s.cfg.Defaults.Budget,
		MCPServers:      cloneMCPServers(snapshot.MCPServers),
		EventSink:       sink,
		TelemetrySink:   s.cfg.Defaults.TelemetrySink,
		InitialMessages: copyMessages(snapshot.CheckpointMessages),
		OnCheckpoint:    onCheckpoint,
	}
}

// replayHistory streams the turns of a loaded session back to the client. A
// session/load that answered without them would leave the client with an empty
// transcript while the server continued the real one.
func (s *Server) replayHistory(sessionID string, turns []Turn) {
	for _, turn := range turns {
		if strings.TrimSpace(turn.Prompt) != "" {
			s.notifyUpdate(sessionID, userMessageChunk(turn.Prompt))
		}
		if strings.TrimSpace(turn.FinalMessage) != "" {
			s.notifyUpdate(sessionID, agentMessageChunk(turn.RunID, turn.FinalMessage))
		}
	}
}

// notifyUpdate streams one session/update notification to the client.
func (s *Server) notifyUpdate(sessionID string, update Update) {
	params, err := json.Marshal(updateParams{SessionID: sessionID, Update: update})
	if err != nil {
		return
	}
	_ = s.out.send(rpcMessage{JSONRPC: "2.0", Method: MethodSessionUpdate, Params: params})
}

// connection serializes the writes of one JSON-RPC stream.
type connection struct {
	mu  sync.Mutex
	enc *json.Encoder
}

// newConnection builds a serialized writer for w.
func newConnection(w io.Writer) *connection {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &connection{enc: enc}
}

// send writes one JSON-RPC message as a single line.
func (c *connection) send(msg rpcMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enc.Encode(msg)
}

// runEventSink turns the events of one bee run into session/update
// notifications and mirrors them into the configured default sink.
type runEventSink struct {
	server    *Server
	sessionID string
	runID     string
	next      protocol.EventSink
}

// EmitEvent implements protocol.EventSink.
func (sink *runEventSink) EmitEvent(ctx context.Context, ev protocol.Event) error {
	sink.server.notifyUpdate(sink.sessionID, normalizeEvent(sink.runID, ev))
	if sink.next == nil {
		return nil
	}
	return sink.next.EmitEvent(ctx, ev)
}

// Request and result shapes of the supported methods.
type newSessionParams struct {
	Cwd            string        `json:"cwd"`
	ProjectID      string        `json:"projectId,omitempty"`
	WorkID         string        `json:"workId,omitempty"`
	WorktreePath   string        `json:"worktreePath,omitempty"`
	BranchName     string        `json:"branchName,omitempty"`
	Role           string        `json:"role,omitempty"`
	Model          string        `json:"model,omitempty"`
	ScopePaths     []string      `json:"scopePaths,omitempty"`
	AllowedPresets []string      `json:"allowedPresets,omitempty"`
	MCPServers     acpMCPServers `json:"mcpServers,omitempty"`
}

type sessionRefParams struct {
	SessionID string `json:"sessionId"`
}

type promptParams struct {
	SessionID string        `json:"sessionId"`
	Prompt    []promptBlock `json:"prompt,omitempty"`
	Text      string        `json:"text,omitempty"`
}

type promptBlock struct {
	Type string `json:"type,omitempty"`
	Text string `json:"text,omitempty"`
}

type newSessionResult struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []configOption `json:"configOptions"`
}

type loadSessionResult struct {
	SessionID  string `json:"sessionId"`
	Loaded     bool   `json:"loaded"`
	Turns      int    `json:"turns"`
	ProjectID  string `json:"projectId,omitempty"`
	WorkID     string `json:"workId,omitempty"`
	BranchName string `json:"branchName,omitempty"`

	ConfigOptions []configOption `json:"configOptions"`
}

type promptResult struct {
	StopReason        string `json:"stopReason"`
	WorkbeeStopReason string `json:"workbeeStopReason,omitempty"`
	State             string `json:"state,omitempty"`
	Error             string `json:"error,omitempty"`
	RunID             string `json:"runId,omitempty"`
	FinalMessage      string `json:"finalMessage,omitempty"`
	Steps             int64  `json:"steps"`
	WorkID            string `json:"workId,omitempty"`
	ProjectID         string `json:"projectId,omitempty"`
	BranchName        string `json:"branchName,omitempty"`
	ExecQueueWaitMs   int64  `json:"execQueueWaitMs"`
	RAMThrottleMs     int64  `json:"ramThrottleMs"`
}

type cancelResult struct {
	SessionID string `json:"sessionId"`
	Canceled  bool   `json:"canceled"`
	RunID     string `json:"runId,omitempty"`
}

type updateParams struct {
	SessionID string `json:"sessionId"`
	Update    Update `json:"update"`
}

type initializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
	AgentInfo         agentInfo         `json:"agentInfo"`
	AuthMethods       []any             `json:"authMethods"`
}

type agentCapabilities struct {
	LoadSession        bool               `json:"loadSession"`
	PromptCapabilities promptCapabilities `json:"promptCapabilities"`
}

type promptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
	// Steer reports that session/steer may redirect a prompt that is still
	// running.
	Steer bool `json:"steer"`
}

// steerParams is the request of session/steer. The instruction is either one
// text block list, the way a prompt carries it, or the plain text field.
type steerParams struct {
	SessionID string        `json:"sessionId"`
	Prompt    []promptBlock `json:"prompt,omitempty"`
	Text      string        `json:"text,omitempty"`
}

// steerResult reports the steering instruction the active run accepted.
type steerResult struct {
	SessionID string `json:"sessionId"`
	// Accepted is the ACP session/steer answer a host reads to know the
	// instruction reached the running turn.
	Accepted bool   `json:"accepted"`
	RunID    string `json:"runId,omitempty"`
	// Steered is the flag earlier WorkBee versions answered with; it stays so
	// a client written against them keeps reading the same answer.
	Steered bool `json:"steered"`
}

type agentInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// defaultProjectID derives a project identifier from a worktree path, so a
// standalone session always records the project of its runs.
func defaultProjectID(worktreePath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(worktreePath))
	base := filepath.Base(cleaned)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "workbee"
	}
	return base
}

// defaultScopePaths is the write scope of a session that carries none: the
// worktree root is the isolation boundary of a standalone session.
func defaultScopePaths() []string { return []string{"**"} }

// scopePathsOrDefault copies scope paths, falling back to defaultScopePaths.
func scopePathsOrDefault(values []string) []string {
	if len(values) == 0 {
		return defaultScopePaths()
	}
	return append([]string(nil), values...)
}

// decodeParams decodes optional JSON-RPC params into target.
func decodeParams(params json.RawMessage, target any) *rpcError {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if err := json.Unmarshal(trimmed, target); err != nil {
		return newError(codeInvalidParams, "invalid params: "+err.Error(), nil)
	}
	return nil
}

// acpStopReason maps a WorkBee run status to the ACP stop reason vocabulary.
// Only a run that reached the completed state ends its turn normally: any other
// state, including the empty state of a run that was never seen to finish, is
// reported as cancelled rather than as an end_turn the client would believe.
func acpStopReason(status swarm.RunStatus) string {
	if status.State != swarm.StateCompleted {
		return StopCancelled
	}
	switch status.StopReason {
	case "max_steps":
		return StopMaxTurnRequests
	case "time_limit", "budget_exceeded", "stalled":
		return StopCancelled
	default:
		return StopEndTurn
	}
}

// canceledRunStatus reports the status of a run the server stopped waiting for.
// The run was asked to stop and did not settle within the shutdown budget, so
// its turn is cancelled with the reason instead of being reported as finished.
func canceledRunStatus(runID string, cause error) swarm.RunStatus {
	status := swarm.RunStatus{
		RunID:      runID,
		State:      swarm.StateCanceled,
		StopReason: agent.StopCanceled,
	}
	if cause != nil {
		status.Error = cause.Error()
	}
	return status
}

// joinPromptBlocks joins the text blocks of a prompt request.
func joinPromptBlocks(request promptParams) string {
	parts := make([]string, 0, len(request.Prompt)+1)
	for _, block := range request.Prompt {
		switch strings.ToLower(strings.TrimSpace(block.Type)) {
		case "", "text":
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		}
	}
	if len(parts) == 0 && request.Text != "" {
		parts = append(parts, request.Text)
	}
	return strings.Join(parts, "\n")
}

// firstNonEmpty returns the first non blank candidate.
func firstNonEmpty(candidates ...string) string {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return ""
}

// orDefaultStrings returns values when it has an entry, otherwise fallback.
func orDefaultStrings(values []string, fallback []string) []string {
	if len(values) > 0 {
		return append([]string(nil), values...)
	}
	return append([]string(nil), fallback...)
}

// validateMCPServers checks every MCP server declaration at the RPC boundary.
func validateMCPServers(method string, servers []protocol.MCPServerSpec) *rpcError {
	for i, spec := range servers {
		if err := spec.Validate(); err != nil {
			return newError(codeInvalidParams, fmt.Sprintf("%s: mcpServers[%d]: %v", method, i, err), nil)
		}
	}
	return nil
}

// orDefaultServers returns values when it has an entry, otherwise fallback.
func orDefaultServers(values []protocol.MCPServerSpec, fallback []protocol.MCPServerSpec) []protocol.MCPServerSpec {
	if len(values) > 0 {
		return cloneMCPServers(values)
	}
	return cloneMCPServers(fallback)
}

// newRunID generates the run identifier of one prompt.
func newRunID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UnixNano())
	}
	return "run-" + hex.EncodeToString(buf[:])
}
