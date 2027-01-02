package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Values of Config.DefaultAgent besides an agent id.
const (
	// AgentNone keeps every session a plain transcript without an agent.
	AgentNone = "none"
	// AgentAuto uses the first installed agent of agentPreference.
	AgentAuto = "auto"
)

// codeRefused answers a call that is valid and cannot be done right now: the
// agent is not working, or does not wait for this answer.
const codeRefused = -32010

// agentPreference is the order AgentAuto looks for an agent in. An agent that
// is missing here comes after these, in catalog order.
var agentPreference = []string{"opencode", "claude", "codex"}

// agentClientOptions are the options of every ACP client this daemon starts: what
// the daemon has always given them, the stdio bridge a session falls back to
// when its agent takes no MCP server over HTTP, and - on a machine that has no
// WorkBee executable - the starter that runs WorkBee inside this process, so such
// a session costs no child process at all.
func (d *Daemon) agentClientOptions() []acp.Option {
	options := append([]acp.Option(nil), d.acpClientOptions()...)
	options = append(options, acp.WithMCPStdioFallback(capServerName, d.capStdioFallback()))
	if d.workBeeRunsInProcess() {
		options = append(options, acp.WithInProcessStarter(workBeeAgentID, d.embeddedWorkBeeStarter))
	}
	return options
}

// openAgentSessions builds the manager of the live agents, or leaves it out
// when sessions stay plain transcripts.
func (d *Daemon) openAgentSessions() error {
	if d.cfg.DefaultAgent == AgentNone {
		return nil
	}
	agents, err := agentsession.New(agentsession.Config{
		Store:     agentStore{d: d},
		AgentFor:  d.agentFor,
		LaunchFor: d.launchFor,
		OptionsSeen: func(stored agentsession.Session, options []acp.ConfigOption) {
			d.agentOptions.put(agentOptionsKey(stored), agentOptions(options), d.cfg.Now())
		},
		Publish: func(topic agentsession.Topic, sessionID string) {
			d.publish(string(topic), map[string]string{"sessionId": sessionID})
			if topic == agentsession.TopicUpdated {
				// A turn started, ended or stopped for an answer: the mark of
				// the conversation on the hex map of its project follows.
				d.dispatch.changed(sessionID)
				d.askHexMap(d.sessionProject(sessionID))
			}
		},
		Announce:      d.announceTurn,
		ClientOptions: d.agentClientOptions(),
	})
	if err != nil {
		return fmt.Errorf("honeycombd: %w", err)
	}
	d.agents = agents
	return nil
}

// agentFor resolves the agent of a session. An empty id asks for the default.
func (d *Daemon) agentFor(id string) (acp.ProviderCapabilities, error) {
	if id == "" {
		id = d.cfg.DefaultAgent
	}
	if id == AgentAuto {
		found, err := d.firstInstalledAgent()
		if err != nil {
			return acp.ProviderCapabilities{}, err
		}
		id = found
	}
	caps, err := d.acp.matrix.Lookup(id)
	if err != nil {
		return acp.ProviderCapabilities{}, fmt.Errorf("the coding agent %q is not known; pick another one in Settings", id)
	}
	installed, err := d.installedAgent(id, caps)
	if err != nil && id == workBeeAgentID && d.workBeeRunsInProcess() {
		// WorkBee of this boot runs inside this process, so a session of it
		// needs no executable on this machine.
		return caps, nil
	}
	return installed, err
}

// installedAgent resolves the executable and arguments of a declared agent.
// A catalog entry accepts its earlier command names too, so an existing
// install keeps working after a command rename. A missing agent reports every
// command that was probed and the catalog's install hint.
func (d *Daemon) installedAgent(id string, caps acp.ProviderCapabilities) (acp.ProviderCapabilities, error) {
	entry, err := d.acp.registry.Lookup(id)
	if err == nil {
		if override := connectorExecutable(d.cfg.DataDir, id); override != "" {
			caps.Command, caps.Args = launchCommand(override), append([]string(nil), entry.Args...)
			return caps, nil
		}
		if command, args, ok := entry.ResolveCommand(d.lookPath); ok {
			caps.Command, caps.Args = launchCommand(command), args
			return caps, nil
		}
		if entry.Connector != nil && d.commandInstalled(entry.Connector.CLI) {
			return acp.ProviderCapabilities{}, fmt.Errorf("%s is installed, but its connector is missing; install it in Settings, under Agents", caps.DisplayName)
		}
		commands := []string{entry.Command}
		for _, legacy := range entry.LegacyCommands {
			commands = append(commands, legacy.Command)
		}
		hint := ""
		if entry.InstallHint != "" {
			hint = " " + strings.TrimRight(entry.InstallHint, ".") + "."
		}
		if len(commands) == 1 {
			return acp.ProviderCapabilities{}, fmt.Errorf("%s is not installed: the command %s was not found.%s", caps.DisplayName, commands[0], hint)
		}
		return acp.ProviderCapabilities{}, fmt.Errorf("%s is not installed: none of the commands %s were found.%s", caps.DisplayName, strings.Join(commands, ", "), hint)
	}
	if !d.commandInstalled(caps.Command) {
		return acp.ProviderCapabilities{}, fmt.Errorf("%s is not installed: the command %s was not found", caps.DisplayName, caps.Command)
	}
	return caps, nil
}

// firstInstalledAgent picks the agent a session gets when nobody chose one.
func (d *Daemon) firstInstalledAgent() (string, error) {
	candidates := append([]string(nil), agentPreference...)
	for _, entry := range d.acp.registry.Entries() {
		candidates = append(candidates, entry.ID)
	}
	for _, id := range candidates {
		caps, err := d.acp.matrix.Lookup(id)
		if err != nil {
			continue
		}
		if _, err := d.installedAgent(id, caps); err == nil {
			return id, nil
		}
	}
	return "", errors.New("no coding agent is installed; install OpenCode from https://opencode.ai, sign in to it once, and send the message again")
}

// agentStore is the durable side of the agent sessions: the transcript store
// plus the project catalog.
type agentStore struct{ d *Daemon }

// Session implements agentsession.Store.
func (s agentStore) Session(id string) (agentsession.Session, bool) {
	record, ok := s.d.sessions.Find(id)
	if !ok {
		return agentsession.Session{}, false
	}
	workDir := ""
	switch {
	case record.Session.IsBot():
		// The conversation session of a native bot works in the isolated folder
		// of that bot. A folder that can not be reached stays empty here, and
		// launchFor refuses the launch instead of starting an agent in a folder
		// nobody named.
		if workspace, err := s.d.botWorkspace(record.Session.BotID); err == nil {
			workDir = workspace
		}
	default:
		if _, copied := record.workingCopy(); copied != nil {
			workDir = copied.Path
		}
	}
	return agentsession.Session{
		ID: id, Title: record.Session.Title, ProjectRoot: s.d.projectRoot(record.Session.ProjectID),
		WorkDir: workDir,
		Agent:   record.Session.Agent, ResumeID: record.ResumeID, Options: record.Session.Options,
		Account: record.Session.Account,
	}, true
}

// projectRoot returns the folder of a registered project, or an empty string.
func (d *Daemon) projectRoot(id string) string {
	hive, err := d.engine()
	if err != nil {
		return ""
	}
	projects, err := hive.ListProjects(context.Background())
	if err != nil {
		return ""
	}
	for _, project := range projects {
		if project.ID == id {
			return project.RootPath
		}
	}
	return ""
}

// Bind implements agentsession.Store.
func (s agentStore) Bind(id, agent, resumeID string) error {
	return s.d.sessions.update(id, func(record *sessionRecord) {
		record.Session.Agent, record.ResumeID = agent, resumeID
	})
}

// SetRunning implements agentsession.Store.
func (s agentStore) SetRunning(id string, running bool) error {
	return s.d.sessions.update(id, func(record *sessionRecord) { record.Session.Running = running })
}

// Transcript implements agentsession.Store.
func (s agentStore) Transcript(id string, limit int) []agentsession.Message {
	messages, err := s.d.sessions.Messages(id, limit)
	if err != nil {
		return nil
	}
	out := make([]agentsession.Message, 0, len(messages))
	for _, message := range messages {
		out = append(out, agentsession.Message{
			ID: message.ID, Role: message.Role, Text: message.Text,
			Images: len(message.Attachments), Files: transcriptFiles(message.Attachments),
		})
	}
	return out
}

// Reply implements agentsession.Store.
func (s agentStore) Reply(id, author, text string) error {
	return s.add(client.SessionSend{SessionID: id, Role: client.SessionRoleAgent, Author: author, Text: text})
}

// Notice implements agentsession.Store.
func (s agentStore) Notice(id, text string) error {
	return s.add(client.SessionSend{SessionID: id, Role: client.SessionRoleSystem, Author: "HoneyComb", Text: text})
}

// add stores one message and tells every shell about it.
func (s agentStore) add(in client.SessionSend) error {
	message, err := s.d.sessions.Send(in, nil)
	if err != nil {
		return err
	}
	s.d.publish(eventSessionMessage, message)
	return nil
}

// registerAgentMethods installs the methods of the live agents. A paired
// device may read what the agent does, answer the question it asked and stop
// the turn it runs; steering it - posting a message, opening a session - stays
// on the trusted local socket (and off the remote allow-list).
func (d *Daemon) registerAgentMethods() error {
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodSessionState:             d.handleSessionState,
		client.MethodSessionWorkGroups:        d.handleSessionWorkGroups,
		client.MethodSessionCancel:            d.handleSessionCancel,
		client.MethodSessionPermissionRespond: d.handleSessionPermissionRespond,
	}
	for name, handler := range methods {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// agentParams are the params of every method about a live agent.
type agentParams struct {
	SessionID    string `json:"sessionId"`
	PermissionID string `json:"permissionId"`
	ChoiceID     string `json:"choiceId"`
}

// agentCall decodes the params of one call and finds the manager.
func (d *Daemon) agentCall(params json.RawMessage) (agentParams, *agentsession.Manager, error) {
	var p agentParams
	if err := decodeParams(params, &p); err != nil {
		return p, nil, err
	}
	if p.SessionID = strings.TrimSpace(p.SessionID); p.SessionID == "" {
		return p, nil, invalidParams("sessionId is required")
	}
	if d.agents == nil {
		return p, nil, &gateway.RPCError{Code: codeRefused, Message: "this daemon runs without coding agents"}
	}
	return p, d.agents, nil
}

// agentError maps a failure of the live agents onto an answer.
func agentError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentsession.ErrUnknownSession):
		return notFound("%v", err)
	case errors.Is(err, agentsession.ErrNoTurn), errors.Is(err, agentsession.ErrUnknownPermission),
		errors.Is(err, agentsession.ErrClosed):
		return refused(err)
	}
	return internalError(err)
}

// refused answers a valid call that can not be carried out right now.
func refused(err error) error {
	return &gateway.RPCError{Code: codeRefused, Message: err.Error()}
}

var agentOK = map[string]bool{"ok": true}

// handleSessionState answers session.state. An error of an agent may quote the
// settings path it was started with, so a paired device reads it with the
// accounts folder of the data directory masked out.
func (d *Daemon) handleSessionState(ctx context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	state, err := agents.State(p.SessionID)
	if err != nil {
		return nil, agentError(err)
	}
	if identity, ok := gateway.IdentityFromContext(ctx); ok && identity.Kind() == gateway.IdentityKindDevice {
		state.Error = d.maskAccountPath(state.Error)
	}
	return state, nil
}

// handleSessionCancel answers session.cancel. Stopping a session stops what it
// handed out as well, also when its own agent rests already and only the others
// still work.
func (d *Daemon) handleSessionCancel(_ context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	err = agents.Cancel(p.SessionID)
	if err != nil && !errors.Is(err, agentsession.ErrNoTurn) {
		return nil, agentError(err)
	}
	if d.stopHandedOut(p.SessionID) > 0 {
		err = nil
	}
	return agentOK, agentError(err)
}

// handleSessionPermissionRespond answers session.permission.respond.
func (d *Daemon) handleSessionPermissionRespond(_ context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	return agentOK, agentError(agents.Respond(p.SessionID, p.PermissionID, p.ChoiceID))
}

// checkSessionAgent refuses a session for an agent nobody declared or for an
// agent this host does not have installed.
func (d *Daemon) checkSessionAgent(id string) error {
	if id == "" {
		return nil
	}
	caps, err := d.acp.matrix.Lookup(id)
	if err != nil {
		return invalidParams("the coding agent %q is not known", id)
	}
	if id == workBeeAgentID && d.workBeeRunsInProcess() {
		return nil
	}
	if _, err := d.installedAgent(id, caps); err != nil {
		return invalidParams("%v", err)
	}
	return nil
}
