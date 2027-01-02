package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// An agent hands work to another agent by opening a session for it. That session
// is an ordinary one - the user sees it, reads along, answers its questions,
// stops it or goes on with it - which names the session that asked for it as its
// parent.
//
// The agent reaches the daemon through an MCP server the daemon offers it when
// it starts (see dispatchserver.go). What the server may do is decided here and
// not there: every call carries a token that belongs to one session and dies
// with the agent process it was made for, and the daemon finds the parent by
// that token alone.

// Methods the dispatch server calls on the local socket. They are of no use to
// anybody without a token, so they are no part of the client package.
const (
	methodDispatchAgents = "dispatch.agents"
	methodDispatchStart  = "dispatch.start"
	methodDispatchTask   = "dispatch.task"
	methodDispatchSend   = "dispatch.send"
	methodDispatchStop   = "dispatch.stop"
)

// eventAgentDispatchChanged is published when the user turns handing work to
// other agents on or off.
const eventAgentDispatchChanged = "agent.dispatch.changed"

// Bounds of the work agents hand out.
const (
	// maxTasksPerSession is how many handed-out sessions of one parent work at
	// the same time in the peer pool. It is the default of the protocol, which a
	// person may raise: the quota the daemon enforces is the stored one, and the
	// WorkBee pool is counted apart with its own, wider default.
	maxTasksPerSession = protocol.DefaultPeerPerSession
	// maxTaskWait bounds one wait for a task. The agents give a tool between
	// half a minute and a minute, and a wait that is cut off tells them nothing.
	maxTaskWait = 25 * time.Second
	// maxModelsWait bounds how long anybody waits for an agent that has to be
	// started to say which models it has. It counts from the question, so an agent
	// that hangs holds up one call and not every one after it.
	maxModelsWait = 12 * time.Second
	// stopWait bounds how long stopping a task waits to see it stopped. An agent
	// that does not listen is closed before that.
	stopWait = 15 * time.Second
	// maxListedModels bounds the models of one agent when every agent is listed.
	maxListedModels = 15
	// maxFoundModels bounds them when one agent is asked about. An agent that
	// reaches many vendors offers hundreds, more than a tool may answer with.
	maxFoundModels = 100
	// maxTaskResultBytes bounds the reply a task answers with. The whole reply
	// is in the conversation.
	maxTaskResultBytes = 32 << 10
	// maxTaskLatestBytes bounds the look at a reply that is being written.
	maxTaskLatestBytes = 1 << 10
	// maxTaskQuestionBytes and maxTaskErrorBytes bound what else an agent words
	// itself.
	maxTaskQuestionBytes = 1 << 10
	maxTaskErrorBytes    = 2 << 10
	// maxModelNameBytes bounds the name of a model, which its agent words. An id
	// that is longer names no model a caller could repeat.
	maxModelNameBytes = 200
	// maxTaskTitleRunes bounds a title made out of the task.
	maxTaskTitleRunes = 60
)

// States of a task, as the agent that handed it out reads them.
const (
	taskRunning = "running"
	taskWaiting = "waiting_for_user"
	taskDone    = "done"
	taskFailed  = "failed"
	taskStopped = "stopped"
	// taskIdle is a task that does not run and of which this run of the daemon
	// does not know how it ended.
	taskIdle = "idle"
)

// dispatcher keeps what handing out work needs beyond the sessions themselves.
type dispatcher struct {
	ctx    context.Context
	cancel context.CancelFunc

	// mu makes giving a session work and stopping its parent take turns, so a
	// stop sees every task that was started before it, and a start that a stop
	// overtook hands nothing out.
	mu sync.Mutex
	// starting counts the tasks of a parent whose session is being made.
	starting map[string]int
	// stops counts how often a parent was stopped.
	stops map[string]int

	tokenMu sync.Mutex
	// tokens holds the session of every live token, by the hash of the token.
	tokens map[[sha256.Size]byte]string

	waitMu sync.Mutex
	// waiting holds a channel per session somebody waits for. It closes with the
	// next change of that session.
	waiting map[string]chan struct{}

	// modelsWait is maxModelsWait, except in a test.
	modelsWait time.Duration
	askMu      sync.Mutex
	// asking holds the questions about models that are on their way.
	asking map[string]*modelQuestion

	// reports keeps the progress checkpoints and the completion report each
	// dispatch posted, so the lead reads one line at a time instead of a stream.
	reports *dispatchReports
}

// modelQuestion is one agent being asked what it offers.
type modelQuestion struct {
	done chan struct{}
	// late closes when the agent has had its time. The question stays open: an
	// answer after that serves the next call.
	late    <-chan struct{}
	options []client.AgentOption
	err     error
}

func newDispatcher() *dispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &dispatcher{
		ctx: ctx, cancel: cancel,
		starting: map[string]int{}, stops: map[string]int{},
		tokens:  map[[sha256.Size]byte]string{},
		waiting: map[string]chan struct{}{},
		asking:  map[string]*modelQuestion{}, modelsWait: maxModelsWait,
		reports: newDispatchReports(nil),
	}
}

// close ends every wait and every token.
func (r *dispatcher) close() {
	r.cancel()
	r.revokeAll()
}

// issue makes a token for one session. Calling revoke ends it.
func (r *dispatcher) issue(sessionID string) (token string, revoke func(), err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("make a dispatch token: %w", err)
	}
	token = hex.EncodeToString(raw)
	key := sha256.Sum256([]byte(token))
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	r.tokens[key] = sessionID
	return token, func() {
		r.tokenMu.Lock()
		defer r.tokenMu.Unlock()
		delete(r.tokens, key)
	}, nil
}

// revokeAll ends every token there is.
func (r *dispatcher) revokeAll() {
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	clear(r.tokens)
}

// owner returns the session a token belongs to.
func (r *dispatcher) owner(token string) (string, bool) {
	key := sha256.Sum256([]byte(token))
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	id, ok := r.tokens[key]
	return id, ok
}

// forget drops everything about a session that was deleted.
func (r *dispatcher) forget(sessionID string) {
	r.tokenMu.Lock()
	for key, owner := range r.tokens {
		if owner == sessionID {
			delete(r.tokens, key)
		}
	}
	r.tokenMu.Unlock()
	r.mu.Lock()
	delete(r.stops, sessionID)
	r.mu.Unlock()
	r.changed(sessionID)
}

// changed wakes everybody who waits for a session.
func (r *dispatcher) changed(sessionID string) {
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	if waiting, ok := r.waiting[sessionID]; ok {
		close(waiting)
		delete(r.waiting, sessionID)
	}
}

// next returns a channel that closes with the next change of a session.
func (r *dispatcher) next(sessionID string) <-chan struct{} {
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	waiting, ok := r.waiting[sessionID]
	if !ok {
		waiting = make(chan struct{})
		r.waiting[sessionID] = waiting
	}
	return waiting
}

// ask puts a question to an agent, or joins the same one that is on its way. It
// goes on when the caller gives up, so the next caller finds the answer.
func (r *dispatcher) ask(key string, question func(context.Context) ([]client.AgentOption, error)) *modelQuestion {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	if asked, ok := r.asking[key]; ok {
		return asked
	}
	late, stop := context.WithTimeout(r.ctx, r.modelsWait)
	asked := &modelQuestion{done: make(chan struct{}), late: late.Done()}
	r.asking[key] = asked
	go func() {
		defer stop()
		asked.options, asked.err = question(r.ctx)
		r.askMu.Lock()
		delete(r.asking, key)
		r.askMu.Unlock()
		close(asked.done)
	}()
	return asked
}

// offerDispatch adds the dispatch server to the launch of an agent. Every
// registered provider gets the spec on launch.MCPServers so acp.Client can
// deliver it whenever the provider supports dynamic MCP (statically or via the
// initialize handshake). A session that was handed out itself never gets one:
// work is handed on once and not further.
func (d *Daemon) offerDispatch(launch *agentsession.Launch, stored agentsession.Session) {
	// A question about the options of an agent runs without a session.
	record, ok := d.sessions.Find(stored.ID)
	if !ok || record.Session.ParentID != "" || !d.settings.AgentDispatch() {
		return
	}
	if _, err := d.acp.matrix.Lookup(stored.Agent); err != nil {
		return
	}
	self, err := executablePath()
	if err != nil {
		d.logger.Warn("agent started without dispatch", "session", stored.ID, daemonlog.ErrorKey, err)
		return
	}
	token, revoke, err := d.dispatch.issue(stored.ID)
	if err != nil {
		d.logger.Warn("agent started without dispatch", "session", stored.ID, daemonlog.ErrorKey, err)
		return
	}
	if !d.settings.AgentDispatch() {
		// Turned off between the look above and here, where nobody ended this
		// token yet.
		revoke()
		return
	}
	launch.MCPServers = append(launch.MCPServers, protocol.MCPServerSpec{
		Name: dispatchServerName, Command: self, Args: []string{dispatchCommand},
		Env: map[string]string{dispatchTokenEnv: token, dispatchSocketEnv: d.SocketPath()},
	})
	launch.Secrets = append(launch.Secrets, token)
	previous := launch.Ended
	launch.Ended = func() {
		revoke()
		if previous != nil {
			previous()
		}
	}
}

// registerDispatchMethods installs the methods of the dispatch server and the
// switch of the user, all of them on the trusted local socket alone.
//
// The two swarm methods are the batch face of the same server: startBatch opens
// a whole wave of tasks with one call and waitMany waits for a whole wave with
// one call, so a lead neither walks a list one task at a time nor polls it.
func (d *Daemon) registerDispatchMethods() error {
	if err := d.registerDispatchReportMethods(); err != nil {
		return err
	}
	for name, handler := range map[string]gateway.RPCHandlerFunc{
		methodDispatchAgents:          d.handleDispatchAgents,
		methodDispatchStart:           d.handleDispatchStart,
		methodDispatchStartBatch:      d.handleDispatchStartBatch,
		methodDispatchWaitMany:        d.handleDispatchWaitMany,
		methodDispatchTask:            d.handleDispatchTask,
		methodDispatchSend:            d.handleDispatchSend,
		methodDispatchSteer:           d.handleDispatchSteer,
		methodDispatchStop:            d.handleDispatchStop,
		client.MethodAgentDispatchGet: d.handleAgentDispatchGet,
		client.MethodAgentDispatchSet: d.handleAgentDispatchSet,
	} {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleAgentDispatchGet answers agent.dispatch.get.
func (d *Daemon) handleAgentDispatchGet(_ context.Context, _ json.RawMessage) (any, error) {
	return client.AgentDispatch{Enabled: d.settings.AgentDispatch()}, nil
}

// handleAgentDispatchSet answers agent.dispatch.set. Turning it off takes effect
// at once, also for the agents that run already: their tokens end, and what they
// handed out goes on. Turning it on brings no token back, so an agent that runs
// already gets the tools with its next start.
func (d *Daemon) handleAgentDispatchSet(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if p.Enabled == nil {
		return nil, invalidParams("enabled is required")
	}
	if err := d.settings.SetAgentDispatch(*p.Enabled); err != nil {
		return nil, internalError(err)
	}
	if !*p.Enabled {
		d.dispatch.revokeAll()
	}
	state := client.AgentDispatch{Enabled: *p.Enabled}
	d.publish(eventAgentDispatchChanged, state)
	return state, nil
}

// dispatchParams is the payload of every dispatch method. Token is the only
// thing that says who is asking.
type dispatchParams struct {
	Token string `json:"token"`
	// Agent, Title, Model and OwnCopy describe a new task. Listing the agents
	// takes the first alone, and Model as a part of the names it looks for.
	Agent   string `json:"agent,omitempty"`
	Title   string `json:"title,omitempty"`
	Model   string `json:"model,omitempty"`
	OwnCopy bool   `json:"ownCopy,omitempty"`
	// Text is the task itself, or a message to it.
	Text string `json:"text,omitempty"`
	// TaskID names a task that was handed out before.
	TaskID string `json:"taskId,omitempty"`
	// ScopePaths are the paths the task may touch, as the caller declared them.
	// A task started on its own may name none; one that does is part of the
	// check a later wave of tasks is held to, so no wave writes the file it
	// works on.
	ScopePaths []string `json:"scopePaths,omitempty"`
	// WaitSeconds asks to wait for the task to rest.
	WaitSeconds int `json:"waitSeconds,omitempty"`
}

// dispatchAgent is one agent work can be handed to.
type dispatchAgent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Models are the models it offers. MoreModels counts the ones left out.
	Models       []dispatchModel `json:"models,omitempty"`
	MoreModels   int             `json:"more_models,omitempty"`
	DefaultModel string          `json:"default_model,omitempty"`
	// Note says why the models are missing.
	Note string `json:"note,omitempty"`
}

// dispatchModel is one model of an agent. ID is what starting a task takes.
type dispatchModel struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// dispatchTask is one task as the agent that handed it out reads it.
type dispatchTask struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
	// Result is what the agent answered last.
	Result string `json:"result,omitempty"`
	// Latest is the end of the reply that is being written.
	Latest string `json:"latest,omitempty"`
	// Question is what the agent waits for the user to answer.
	Question string `json:"question,omitempty"`
	Error    string `json:"error,omitempty"`
	// Folder and Branch are those of a working copy of its own.
	Folder string `json:"folder,omitempty"`
	Branch string `json:"branch,omitempty"`
	Note   string `json:"note,omitempty"`
	// SteerMode says how a steering message reached the agent of the task:
	// in_flight, interrupt_and_resume or queued. It is empty for every call
	// that is not dispatch.steer.
	SteerMode string `json:"steer_mode,omitempty"`
}

// dispatchOver answers a token that belongs to no agent that runs.
const dispatchOver = "this conversation can not hand out work: it has ended, or was started again or had its tools turned off since"

// dispatchCall decodes a call and finds the session that makes it. The token is
// the only proof there is: whatever else the caller says about itself is not
// even read.
func (d *Daemon) dispatchCall(params json.RawMessage) (dispatchParams, sessionRecord, error) {
	var p dispatchParams
	if err := decodeParams(params, &p); err != nil {
		return p, sessionRecord{}, err
	}
	if !d.settings.AgentDispatch() {
		return p, sessionRecord{}, refused(errDispatchOff)
	}
	id, ok := d.dispatch.owner(p.Token)
	p.Token = ""
	parent, found := d.sessions.Find(id)
	if !ok || !found {
		return p, sessionRecord{}, &gateway.RPCError{Code: codeUnauthorized, Message: dispatchOver}
	}
	switch {
	case d.agents == nil:
		return p, parent, refused(errors.New("this daemon runs without coding agents"))
	case parent.Session.ParentID != "":
		return p, parent, refused(errors.New("this conversation was handed out itself, so it can not hand out work"))
	}
	return p, parent, nil
}

// ownTask finds a task the caller handed out. A session of somebody else is
// answered like one that does not exist.
func (d *Daemon) ownTask(parent sessionRecord, id string) (client.Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return client.Session{}, invalidParams("a task id is required")
	}
	record, ok := d.sessions.Find(id)
	if !ok || record.Session.ParentID != parent.Session.ID {
		return client.Session{}, notFound("you handed out no task %q", id)
	}
	return record.Session, nil
}

// taskGone reports whether a task was deleted. Its agent goes first and its
// conversation last, so in between only the agent is missing.
func (d *Daemon) taskGone(id string) bool {
	_, err := d.agents.State(id)
	stopped, _ := d.deleting.Load(id)
	// The list is looked at last: the mark goes when the deletion is through.
	_, found := d.sessions.Find(id)
	return !found || stopped == true && errors.Is(err, agentsession.ErrUnknownSession)
}

// taskError words what went wrong with a task for the agent that handed it out.
// A task can be deleted during any step of a call, and each step notices that in
// its own way; the caller hears the same from all of them.
func (d *Daemon) taskError(id string, err error) error {
	var answer *gateway.RPCError
	switch {
	case d.taskGone(id):
		return notFound("the task %q was deleted", id)
	case errors.Is(err, agentsession.ErrUnknownSession):
		return refused(fmt.Errorf("the agent of the task %q is being stopped; look at the task again in a moment", id))
	case errors.As(err, &answer):
		return err
	}
	return agentError(err)
}

// handleDispatchAgents answers dispatch.agents with the agents this computer has
// and the models they offer.
func (d *Daemon) handleDispatchAgents(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	only := strings.TrimSpace(p.Agent)
	if only != "" {
		if err := d.checkDispatchAgent(only); err != nil {
			return nil, err
		}
	}
	root := d.projectRoot(parent.Session.ProjectID)
	agents := []dispatchAgent{}
	questions := []*modelQuestion{}
	for _, id := range d.dispatchAgentIDs() {
		if only != "" && id != only {
			continue
		}
		caps, err := d.acp.matrix.Lookup(id)
		if err != nil {
			continue
		}
		agent := dispatchAgent{ID: id, Name: caps.DisplayName}
		if entry, err := d.acp.registry.Lookup(id); err == nil {
			agent.Description = entry.Description
		}
		agents = append(agents, agent)
		questions = append(questions, d.askModels(id, root))
	}
	for i, asked := range questions {
		answered, err := asked.wait(ctx)
		if err != nil {
			return nil, err
		}
		if !answered {
			agents[i].Note = noteNoModelsYet
			continue
		}
		agents[i].describeModels(asked, only != "", p.Model)
	}
	return map[string]any{"agents": agents}, nil
}

// Why the models of an agent are missing. What the agent itself says about it is
// left out: it is text of another agent, and the user sees it in the app.
const (
	noteNoModelsYet = "its models can not be read right now because it has not answered yet; list the agents again in a moment, or start a task without naming a model"
	noteNoModels    = "its models can not be read right now because it did not start; the user can look into that in HoneyComb"
)

// wait waits until the agent answered or has had its time, and reports which.
func (q *modelQuestion) wait(ctx context.Context) (answered bool, err error) {
	select {
	case <-q.done:
		return true, nil
	default:
	}
	select {
	case <-q.done:
		return true, nil
	case <-q.late:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// describeModels fills in what an agent said about its models: those whose id or
// name holds the text looked for, and more of them when it was asked for alone.
func (a *dispatchAgent) describeModels(asked *modelQuestion, alone bool, search string) {
	if asked.err != nil {
		a.Note = noteNoModels
		return
	}
	option, ok := modelOption(asked.options)
	if !ok {
		a.Note = "it offers no choice of models"
		return
	}
	a.DefaultModel = option.Current
	limit, note := maxListedModels, "name this agent to list more of its models"
	if alone {
		limit, note = maxFoundModels, "look for a part of a name with model_search"
	}
	search = strings.ToLower(strings.TrimSpace(search))
	for _, choice := range option.Choices {
		if len(choice.Value) > maxModelNameBytes || !strings.Contains(strings.ToLower(choice.Value+"\n"+choice.Name), search) {
			continue
		}
		if len(a.Models) == limit {
			a.MoreModels++
			a.Note = note
			continue
		}
		model := dispatchModel{ID: choice.Value}
		if choice.Name != choice.Value {
			model.Name = firstBytes(choice.Name, maxModelNameBytes)
		}
		a.Models = append(a.Models, model)
	}
}

// modelOption finds the option that picks the model.
func modelOption(options []client.AgentOption) (client.AgentOption, bool) {
	at := slices.IndexFunc(options, func(option client.AgentOption) bool { return option.Category == client.AgentOptionModel })
	if at < 0 {
		return client.AgentOption{}, false
	}
	return options[at], true
}

// spoken words an error without the envelope of an answer around it.
func spoken(err error) string {
	var answer *gateway.RPCError
	if errors.As(err, &answer) {
		return answer.Message
	}
	return err.Error()
}

// dispatchAgentIDs names the agents that can work on this computer.
func (d *Daemon) dispatchAgentIDs() []string {
	var ids []string
	for _, id := range d.acp.matrix.IDs() {
		if caps, err := d.acp.matrix.Lookup(id); err == nil {
			if _, err := d.installedAgent(id, caps); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// checkDispatchAgent refuses an agent that can not work here, and names the ones
// that can.
func (d *Daemon) checkDispatchAgent(id string) error {
	if id == "" {
		return invalidParams("an agent is required; one of %s", strings.Join(d.dispatchAgentIDs(), ", "))
	}
	if err := d.checkSessionAgent(id); err != nil {
		return invalidParams("%s; the agents here are %s", strings.TrimRight(spoken(err), "."), strings.Join(d.dispatchAgentIDs(), ", "))
	}
	return nil
}

// askModels asks an agent what it offers in a project, in its default account.
func (d *Daemon) askModels(agent, root string) *modelQuestion {
	question := agentsession.Session{Agent: agent, ProjectRoot: root}
	return d.dispatch.ask(agentOptionsKey(question), func(ctx context.Context) ([]client.AgentOption, error) {
		return d.askAgentOptions(ctx, question, false)
	})
}

// pickModel turns the model a caller named into the option that picks it.
func (d *Daemon) pickModel(ctx context.Context, agent, root, model string) (map[string]string, error) {
	if model == "" {
		return nil, nil
	}
	asked := d.askModels(agent, root)
	answered, err := asked.wait(ctx)
	switch {
	case err != nil:
		return nil, err
	case !answered:
		return nil, refused(fmt.Errorf("%s: %s", agent, noteNoModelsYet))
	case asked.err != nil:
		return nil, refused(fmt.Errorf("%s: %s", agent, noteNoModels))
	}
	option, ok := modelOption(asked.options)
	if !ok {
		return nil, invalidParams("%s offers no choice of models; leave the model out", agent)
	}
	var known []string
	for _, choice := range option.Choices {
		if choice.Value == model {
			return map[string]string{option.ID: choice.Value}, nil
		}
		if len(known) < maxListedModels && len(choice.Value) <= maxModelNameBytes {
			known = append(known, choice.Value)
		}
	}
	return nil, invalidParams("%s has no model %q; it has %s and may have more, which listing the agents tells", agent, model, strings.Join(known, ", "))
}

// checkTaskText refuses a text no session could store, before one is made.
func checkTaskText(text string) error {
	if strings.TrimSpace(text) == "" {
		return invalidParams("the text is empty")
	}
	if len(text) > maxMessageBytes || !utf8.ValidString(text) {
		return invalidParams("the text must be valid UTF-8 of at most %d bytes; put longer material into a file and name it", maxMessageBytes)
	}
	return nil
}

// taskTitle is the title of a task: the one the caller gave, or its first line.
func taskTitle(title, text string) string {
	if title = strings.Join(strings.Fields(title), " "); title == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
		title = strings.Join(strings.Fields(first), " ")
	}
	if runes := []rune(title); len(runes) > maxTaskTitleRunes {
		title = strings.TrimSpace(string(runes[:maxTaskTitleRunes-1])) + "…"
	}
	return title
}

// swarmRoom refuses one more task of an agent when the pool of that agent is
// full. It is the look a call takes that wakes a task that rests: the task
// already has its place, so the slot is asked for and given back at once, and
// the refusal names the same two-pool count a start is held to. The caller
// holds the mutex of the dispatcher, so the look and the message that follows
// it take turns with every other start.
func (d *Daemon) swarmRoom(parentID, agent string) error {
	slots, err := d.reserveSwarm(parentID, []swarmPool{swarmPoolOf(agent)})
	if err != nil {
		return err
	}
	for _, slot := range slots {
		slot.release()
	}
	return nil
}

// stopping reports whether the agent of a session was told to stop and has not
// yet. What it asks for in the meantime is not done any more.
func (d *Daemon) stopping(sessionID string) bool {
	state, err := d.agents.State(sessionID)
	return err != nil || state.Stopping
}

// What speaks against handing out work.
var (
	errParentStopped = errors.New("this conversation was stopped, so it hands out no work now")
	// errParentBeingDeleted is a deletion the user may still be asked about and
	// may still call off, so the conversation is still there.
	errParentBeingDeleted = errors.New("this conversation is being deleted, so it hands out no work now")
	errParentDeleted      = errors.New("this conversation was deleted, so it hands out no work any more")
	errDispatchOff        = errors.New("the user turned off handing work to other agents")
	errClosing            = errors.New("HoneyComb is closing")
)

// handleDispatchStart answers dispatch.start: it opens a session for the task
// the way the user opens one, and sends the task as its first message.
func (d *Daemon) handleDispatchStart(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	agent, parentID := strings.TrimSpace(p.Agent), parent.Session.ID
	if err := d.checkDispatchAgent(agent); err != nil {
		return nil, err
	}
	if err := checkTaskText(p.Text); err != nil {
		return nil, err
	}
	// A task started on its own is counted in the same two-pool quota a wave of
	// a batch is held to: a WorkBee worker takes a slot of the WorkBee pool and
	// any other agent one of the peer pool.
	taken, slot, err := d.takeSwarmPlace(parentID, agent)
	if err != nil {
		return nil, err
	}
	defer func() {
		d.dispatch.mu.Lock()
		defer d.dispatch.mu.Unlock()
		d.dispatch.leave(taken)
		slot.release()
	}()

	options, err := d.pickModel(ctx, agent, d.projectRoot(parent.Session.ProjectID), strings.TrimSpace(p.Model))
	if err != nil {
		return nil, err
	}
	in := client.SessionCreate{
		ProjectID: parent.Session.ProjectID, Title: taskTitle(p.Title, p.Text), Agent: agent,
		Options: options, Worktree: p.OwnCopy, ParentID: parentID,
	}
	if p.OwnCopy {
		if in.BaseRef, err = d.commitOf(ctx, parent); err != nil {
			return nil, err
		}
	}
	opening, err := d.prepareSession(ctx, in)
	if err != nil {
		return nil, err
	}
	message, err := d.addTask(ctx, parent, opening, taken, p.Text)
	if err != nil {
		return nil, err
	}
	// The scope a task was handed out with outlives the call: a wave of tasks
	// that would write the same file while this one works is refused whole.
	if scopes := swarmScopePaths(p.ScopePaths); len(scopes) > 0 {
		d.dispatch.swarm().recordScope(message.SessionID, parent.Session.ProjectID, scopes)
	}
	d.logger.Info("work handed out", "session", parentID, "task", message.SessionID, "agent", agent)
	return d.taskNow(message.SessionID)
}

// place is one of the places for tasks, held while the session of a new one is
// being made.
type place struct {
	parentID string
	// stops is how often the parent had been stopped when the place was taken.
	stops int
	held  bool
	// slot is the slot of the pool of the agent, for a task started on its own.
	// It is given back with the place, so the task counts once: as a task that
	// works, and never also as a task that is still starting.
	slot *swarmSlot
}

// takeSwarmPlace takes a place for a new task and a slot of the pool of its
// agent, all of them or none. It is the single-task counterpart of
// takeSwarmPlaces, so a task started on its own is held to the same two-pool
// quota as a task of a batch.
func (d *Daemon) takeSwarmPlace(parentID, agent string) (*place, *swarmSlot, error) {
	d.dispatch.mu.Lock()
	defer d.dispatch.mu.Unlock()
	if d.stopping(parentID) {
		return nil, nil, refused(errParentStopped)
	}
	if _, deleting := d.deleting.Load(parentID); deleting {
		return nil, nil, refused(errParentBeingDeleted)
	}
	slots, err := d.reserveSwarm(parentID, []swarmPool{swarmPoolOf(agent)})
	if err != nil {
		return nil, nil, err
	}
	d.dispatch.starting[parentID]++
	return &place{parentID: parentID, stops: d.dispatch.stops[parentID], held: true, slot: slots[0]}, slots[0], nil
}

// leave gives a place back, once. The caller holds the mutex.
func (r *dispatcher) leave(taken *place) {
	if !taken.held {
		return
	}
	taken.held = false
	if r.starting[taken.parentID]--; r.starting[taken.parentID] <= 0 {
		delete(r.starting, taken.parentID)
	}
}

// addTask puts the session of a task into the list with the task in it, and
// gives the task to its agent. Until the session is in the list nobody can have
// touched it, so whatever speaks against the task by then takes it back whole.
// Afterwards it stays, whatever happens: the user may have written in it.
func (d *Daemon) addTask(ctx context.Context, parent sessionRecord, opening *openingSession, taken *place, text string) (client.SessionMessage, error) {
	d.dispatch.mu.Lock()
	defer d.dispatch.mu.Unlock()
	d.dispatch.leave(taken)
	// The place of a task started on its own carries the slot of its pool: it
	// is given back here, where the task stops being a task that is starting, so
	// no count of the pool names one task twice.
	if taken.slot != nil {
		taken.slot.release()
	}
	if err := d.mayStart(ctx, taken); err != nil {
		if left := d.dropOpening(ctx, opening); left != nil {
			d.logger.Error("the working copy of a task that never started is still there", "session", opening.session.ID, daemonlog.ErrorKey, left)
		}
		return client.SessionMessage{}, err
	}
	_, message, err := d.addSession(ctx, opening, &client.SessionSend{
		Role: client.SessionRoleUser, Author: d.authorOf(parent.Session.ID), Text: text,
	})
	if err != nil {
		return message, err
	}
	return message, d.giveTask(ctx, message)
}

// mayStart says what speaks against a task whose session is ready. The caller
// holds the mutex.
func (d *Daemon) mayStart(ctx context.Context, taken *place) error {
	_, deleting := d.deleting.Load(taken.parentID)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case d.dispatch.ctx.Err() != nil:
		return refused(errClosing)
	case !d.settings.AgentDispatch():
		return refused(errDispatchOff)
	case deleting:
		return refused(errParentBeingDeleted)
	case d.dispatch.stops[taken.parentID] != taken.stops || d.stopping(taken.parentID):
		return refused(errParentStopped)
	}
	return nil
}

// giveTask hands the first message of a task to its agent. When the agent does
// not get it, the session is left to the user as an ordinary conversation.
func (d *Daemon) giveTask(ctx context.Context, message client.SessionMessage) error {
	delivery, err := d.deliverMessage(agentsession.WithDispatched(context.WithoutCancel(ctx)), message)
	reason := undelivered(delivery)
	switch {
	case err != nil:
		reason = spoken(err)
	case reason == "":
		return nil
	}
	gone := d.taskGone(message.SessionID)
	if !gone {
		err = d.sessions.update(message.SessionID, func(record *sessionRecord) { record.Session.ParentID = "" })
	}
	if gone || errors.Is(err, errSessionNotFound) {
		return notFound("the task did not start, because its conversation %s was deleted right away", message.SessionID)
	} else if err != nil {
		d.logger.Error("a task that did not start still names its parent", "session", message.SessionID, daemonlog.ErrorKey, err)
	}
	d.publish(string(agentsession.TopicUpdated), map[string]string{"sessionId": message.SessionID})
	// The task became an ordinary conversation of the project, so its mark on
	// the map of that project changes with it.
	d.askHexMap(d.sessionProject(message.SessionID))
	return refused(fmt.Errorf("the task did not start: %s. Its conversation %s is left to the user and is no task of yours", strings.TrimRight(reason, "."), message.SessionID))
}

// undelivered says why an agent did not get a message, or nothing when it did.
func undelivered(delivery orchestrator.AgentDelivery) string {
	if delivery.State == orchestrator.DeliveryDenied || delivery.State == orchestrator.DeliverySessionInactive {
		return delivery.Message
	}
	return ""
}

// commitOf is the commit a copy for a task starts from: the one the parent
// stands on when it works in a working copy, so a task finds what the parent
// committed. Empty means that of the project folder.
func (d *Daemon) commitOf(ctx context.Context, parent sessionRecord) (string, error) {
	owner, stored := parent.workingCopy()
	if stored == nil {
		return "", nil
	}
	folder, err := d.sessionCopy(owner, stored)
	if err != nil {
		return "", refused(err)
	}
	commit, err := sessionworktree.Head(ctx, d.worktreeGit, folder)
	if err != nil {
		return "", refused(err)
	}
	return commit, nil
}

// authorOf is the name the messages of a parent carry in its tasks.
func (d *Daemon) authorOf(parentID string) string {
	if state, err := d.agents.State(parentID); err == nil && state.AgentName != "" {
		return state.AgentName
	}
	return "Agent"
}

// tell sends another message of the parent to one of its tasks.
func (d *Daemon) tell(ctx context.Context, parent sessionRecord, taskID, text string) error {
	_, delivery, err := d.sendMessage(agentsession.WithDispatched(ctx), client.SessionSend{
		SessionID: taskID, Role: client.SessionRoleUser, Author: d.authorOf(parent.Session.ID), Text: text,
	})
	if err != nil {
		return d.taskError(taskID, err)
	}
	if reason := undelivered(delivery); reason != "" {
		return d.taskError(taskID, refused(fmt.Errorf("the agent did not get the message: %s", reason)))
	}
	return nil
}

// handleDispatchTask answers dispatch.task: one task, after waiting for it when
// asked to, or every task of the caller.
func (d *Daemon) handleDispatchTask(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.TaskID) == "" {
		tasks := []dispatchTask{}
		for _, session := range d.sessions.Children(parent.Session.ID) {
			task, err := d.taskNow(session.ID)
			if err != nil {
				continue
			}
			// The list says where things stand; one task says what came out.
			task.Result, task.Latest = "", ""
			tasks = append(tasks, task)
		}
		return map[string]any{"tasks": tasks}, nil
	}
	session, err := d.ownTask(parent, p.TaskID)
	if err != nil {
		return nil, err
	}
	longest := int(maxTaskWait / time.Second)
	return d.waitForTask(ctx, session.ID, time.Duration(min(max(p.WaitSeconds, 0), longest))*time.Second)
}

// waitForTask returns a task once it rests, which is once it is neither working
// nor waiting for the user, or as it is when the time is up.
//
// A task that waits for the user has not come to rest: its agent goes on as soon
// as the answer comes, so the wait watches it the same way a wave does
// (waitForTasks) and the answer of a wait that ran out names the question.
func (d *Daemon) waitForTask(ctx context.Context, id string, wait time.Duration) (dispatchTask, error) {
	enough := time.NewTimer(wait)
	defer enough.Stop()
	for {
		// The channel comes before the look, so a change between the two counts.
		changed := d.dispatch.next(id)
		task, err := d.taskNow(id)
		if err != nil || wait <= 0 {
			return task, err
		}
		if task.Status != taskRunning && task.Status != taskWaiting {
			return task, nil
		}
		select {
		case <-changed:
		case <-enough.C:
			return d.taskNow(id)
		case <-ctx.Done():
			return dispatchTask{}, ctx.Err()
		case <-d.dispatch.ctx.Done():
			return dispatchTask{}, refused(errClosing)
		}
	}
}

// taskNow describes a task as it is.
func (d *Daemon) taskNow(id string) (dispatchTask, error) {
	record, ok := d.sessions.Find(id)
	if !ok {
		return dispatchTask{}, notFound("the task %q was deleted", id)
	}
	state, err := d.agents.State(id)
	if err != nil {
		return dispatchTask{}, d.taskError(id, err)
	}
	session := record.Session
	task := dispatchTask{TaskID: id, Title: session.Title, Agent: session.Agent, Error: firstBytes(state.Error, maxTaskErrorBytes)}
	if session.Worktree != nil {
		task.Folder, task.Branch = session.Worktree.Path, session.Worktree.Branch
	}
	switch {
	case state.Status == agentsession.StatusAwaitingPermission:
		task.Status = taskWaiting
		task.Note = "the user answers this in the conversation of the task"
		if len(state.Permissions) > 0 {
			task.Question = firstBytes(state.Permissions[0].Title, maxTaskQuestionBytes)
		}
	case state.Status.Busy():
		task.Status = taskRunning
	case state.Status == agentsession.StatusFailed:
		task.Status = taskFailed
	case state.Outcome == agentsession.MomentDone:
		task.Status = taskDone
	case state.Outcome == agentsession.MomentStopped:
		task.Status = taskStopped
	case state.Outcome == agentsession.MomentFailed:
		task.Status = taskFailed
	default:
		task.Status = taskIdle
		task.Note = "HoneyComb was started again since this task last worked, so it is not known whether it finished"
	}
	if state.Status.Busy() {
		task.Latest = lastBytes(state.Draft, maxTaskLatestBytes)
		if state.UsersTurn {
			task.Note = "the user works with this agent now"
		}
		return task, nil
	}
	task.Result = d.lastReply(id)
	if _, ok := d.sessions.Find(id); !ok {
		// Without its conversation it would read as a task that said nothing.
		return dispatchTask{}, d.taskError(id, agentsession.ErrUnknownSession)
	}
	if cut := lastBytes(task.Result, maxTaskResultBytes); cut != task.Result {
		task.Result = cut
		task.Note = strings.TrimPrefix(task.Note+"; the reply was longer, and only its end is here", "; ")
	}
	return task, nil
}

// lastReply is what the agent of a session answered to the last message.
func (d *Daemon) lastReply(id string) string {
	messages, err := d.sessions.Messages(id, 0)
	if err != nil {
		return ""
	}
	for i := len(messages) - 1; i >= 0; i-- {
		switch messages[i].Role {
		case client.SessionRoleAgent:
			return messages[i].Text
		case client.SessionRoleUser:
			return ""
		}
	}
	return ""
}

// firstBytes returns the beginning of a text, at most limit bytes of it.
func firstBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}

// lastBytes returns the end of a text, at most limit bytes of it.
func lastBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[len(text)-limit:], "")
}

// handleDispatchSend answers dispatch.send: another message for a task.
func (d *Daemon) handleDispatchSend(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	session, err := d.ownTask(parent, p.TaskID)
	if err != nil {
		return nil, err
	}
	if err := checkTaskText(p.Text); err != nil {
		return nil, err
	}
	d.dispatch.mu.Lock()
	defer d.dispatch.mu.Unlock()
	if d.stopping(parent.Session.ID) {
		return nil, refused(errParentStopped)
	}
	state, err := d.agents.State(session.ID)
	if err != nil {
		return nil, d.taskError(session.ID, err)
	}
	switch {
	case state.UsersTurn:
		return nil, refused(errors.New("the user works with this agent now; wait until it rests"))
	case !state.Status.Busy():
		// A task that works already has its place; its message waits its turn.
		if err := d.swarmRoom(parent.Session.ID, session.Agent); err != nil {
			return nil, err
		}
	}
	if err := d.tell(ctx, parent, session.ID, p.Text); err != nil {
		return nil, err
	}
	return d.taskNow(session.ID)
}

// handleDispatchStop answers dispatch.stop. A task that rests already is
// answered as it is.
func (d *Daemon) handleDispatchStop(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	session, err := d.ownTask(parent, p.TaskID)
	if err != nil {
		return nil, err
	}
	switch err := d.agents.CancelDispatched(session.ID); {
	case errors.Is(err, agentsession.ErrUsersTurn):
		return nil, refused(errors.New("the user works with this agent now, so only the user can stop it"))
	case errors.Is(err, agentsession.ErrNoTurn):
		return d.taskNow(session.ID)
	case err != nil:
		return nil, d.taskError(session.ID, err)
	}
	// The task stops here, so the map of its project shows it resting before the
	// answer goes back.
	d.askHexMap(session.ProjectID)
	return d.waitForTask(ctx, session.ID, stopWait)
}

// stopHandedOut stops what a session that was stopped handed out, and reports
// how many tasks it stopped. A task in which the user has the word goes on: the
// user stops that one where they work with it.
func (d *Daemon) stopHandedOut(parentID string) int {
	d.dispatch.mu.Lock()
	children := d.sessions.Children(parentID)
	if len(children) > 0 || d.dispatch.starting[parentID] > 0 {
		d.dispatch.stops[parentID]++
	}
	d.dispatch.mu.Unlock()
	stopped := 0
	for _, child := range children {
		if err := d.agents.CancelDispatched(child.ID); err == nil {
			stopped++
		}
	}
	return stopped
}
