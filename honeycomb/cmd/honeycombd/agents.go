package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworkspace"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Values of Config.DefaultAgent besides an agent id.
const (
	// AgentNone keeps every session a plain transcript without an agent.
	AgentNone = "none"
	// AgentAuto uses the first installed agent of agentPreference.
	AgentAuto = "auto"
)

// workspacesDirName is the directory of the data directory that holds the
// working copy of every session.
const workspacesDirName = "workspaces"

// codeRefused answers a call that is valid and cannot be done right now: the
// agent is busy, the changes moved on, or the project conflicts with them.
const codeRefused = -32010

// agentPreference is the order AgentAuto looks for an agent in. An agent that
// is missing here comes after these, in catalog order.
var agentPreference = []string{"opencode", "claude", "codex"}

// openAgentSessions builds the manager of the live agents, or leaves it out
// when sessions stay plain transcripts.
func (d *Daemon) openAgentSessions() error {
	if d.cfg.DefaultAgent == AgentNone {
		return nil
	}
	workspaces, err := sessionworkspace.NewManager(filepath.Join(d.cfg.DataDir, workspacesDirName))
	if err != nil {
		return fmt.Errorf("honeycombd: %w", err)
	}
	d.agents, err = agentsession.New(agentsession.Config{
		Store:      agentStore{d: d},
		Workspaces: workspaces,
		AgentFor:   d.agentFor,
		Publish: func(topic agentsession.Topic, sessionID string) {
			d.publish(string(topic), map[string]string{"sessionId": sessionID})
		},
		ClientOptions: d.acpClientOptions(),
	})
	if err != nil {
		return fmt.Errorf("honeycombd: %w", err)
	}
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
	if !d.commandInstalled(caps.Command) {
		hint := ""
		if entry, err := d.acp.registry.Lookup(id); err == nil && entry.InstallHint != "" {
			hint = " " + strings.TrimRight(entry.InstallHint, ".") + "."
		}
		return acp.ProviderCapabilities{}, fmt.Errorf("%s is not installed: the command %s was not found.%s", caps.DisplayName, caps.Command, hint)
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
		if caps, err := d.acp.matrix.Lookup(id); err == nil && d.commandInstalled(caps.Command) {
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
	root := ""
	if hive, err := s.d.engine(); err == nil {
		if projects, err := hive.ListProjects(context.Background()); err == nil {
			for _, project := range projects {
				if project.ID == record.Session.ProjectID {
					root = project.RootPath
				}
			}
		}
	}
	return agentsession.Session{
		ID: id, Title: record.Session.Title, ProjectRoot: root,
		Agent: record.Session.Agent, ResumeID: record.ResumeID,
	}, true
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
		out = append(out, agentsession.Message{Role: message.Role, Text: message.Text})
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
	message, err := s.d.sessions.Send(in)
	if err != nil {
		return err
	}
	s.d.publish(eventSessionMessage, message)
	return nil
}

// registerAgentMethods installs the methods of the live agents. What an agent
// does can be read by a paired device; steering it and deciding about its
// changes stays on the trusted local socket.
func (d *Daemon) registerAgentMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodSessionState:   d.handleSessionState,
		client.MethodSessionChanges: d.handleSessionChanges,
	}
	writes := map[string]gateway.RPCHandlerFunc{
		client.MethodSessionCancel:            d.handleSessionCancel,
		client.MethodSessionPermissionRespond: d.handleSessionPermissionRespond,
		client.MethodSessionChangesApply:      d.handleSessionChangesApply,
		client.MethodSessionChangesDiscard:    d.handleSessionChangesDiscard,
	}
	for name, handler := range reads {
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		writes[name] = handler
	}
	for name, handler := range writes {
		if err := d.local.RegisterMethod(name, handler); err != nil {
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
	Digest       string `json:"digest"`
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
	case errors.Is(err, agentsession.ErrBusy), errors.Is(err, agentsession.ErrNoTurn),
		errors.Is(err, agentsession.ErrUnknownPermission), errors.Is(err, agentsession.ErrClosed),
		errors.Is(err, sessionworkspace.ErrStale), errors.Is(err, sessionworkspace.ErrConflict),
		errors.Is(err, sessionworkspace.ErrNoChanges), errors.Is(err, sessionworkspace.ErrNotFound),
		errors.Is(err, sessionworkspace.ErrNestedRepository), errors.Is(err, sessionworkspace.ErrOutsideCheckout),
		errors.Is(err, sessionworkspace.ErrGitMissing), errors.Is(err, sessionworkspace.ErrNotRepository),
		errors.Is(err, sessionworkspace.ErrNoCommits):
		return &gateway.RPCError{Code: codeRefused, Message: err.Error()}
	}
	return internalError(err)
}

var agentOK = map[string]bool{"ok": true}

// handleSessionState answers session.state.
func (d *Daemon) handleSessionState(_ context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	state, err := agents.State(p.SessionID)
	if err != nil {
		return nil, agentError(err)
	}
	return state, nil
}

// handleSessionCancel answers session.cancel.
func (d *Daemon) handleSessionCancel(_ context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	return agentOK, agentError(agents.Cancel(p.SessionID))
}

// handleSessionPermissionRespond answers session.permission.respond.
func (d *Daemon) handleSessionPermissionRespond(_ context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	return agentOK, agentError(agents.Respond(p.SessionID, p.PermissionID, p.ChoiceID))
}

// handleSessionChanges answers session.changes.
func (d *Daemon) handleSessionChanges(ctx context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	changes, err := agents.Changes(ctx, p.SessionID)
	if err != nil {
		return nil, agentError(err)
	}
	out := client.SessionChanges{
		SessionID: p.SessionID, Digest: changes.Digest, Diff: changes.Diff, Truncated: changes.Truncated,
		Files: make([]client.SessionFileChange, 0, len(changes.Files)),
	}
	for _, file := range changes.Files {
		out.Files = append(out.Files, client.SessionFileChange{
			Path: file.Path, Status: string(file.Status), Additions: file.Additions, Deletions: file.Deletions, Binary: file.Binary,
		})
	}
	return out, nil
}

// handleSessionChangesApply answers session.changes.apply.
func (d *Daemon) handleSessionChangesApply(ctx context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	return agentOK, agentError(agents.Apply(ctx, p.SessionID, p.Digest))
}

// handleSessionChangesDiscard answers session.changes.discard.
func (d *Daemon) handleSessionChangesDiscard(ctx context.Context, params json.RawMessage) (any, error) {
	p, agents, err := d.agentCall(params)
	if err != nil {
		return nil, err
	}
	return agentOK, agentError(agents.Discard(ctx, p.SessionID, p.Digest))
}

// checkSessionAgent refuses a session for an agent nobody declared.
func (d *Daemon) checkSessionAgent(id string) error {
	if id == "" {
		return nil
	}
	if _, err := d.acp.matrix.Lookup(id); err != nil {
		return invalidParams("the coding agent %q is not known", id)
	}
	return nil
}
