package daemonlink

import "context"

// JSON-RPC methods that let a conversation pick the options of its agent.
const (
	// MethodAgentOptions asks which options an agent offers for a project.
	MethodAgentOptions = "agent.options"
	// MethodSessionConfigure tells one session the values the user picked.
	MethodSessionConfigure = "session.configure"
)

// Categories of an agent option the composer has a menu of its own for.
const (
	AgentOptionModel        = "model"
	AgentOptionThoughtLevel = "thought_level"
	// AgentOptionCarefulMode is WorkBee's own category: ACP leaves names that
	// start with an underscore to the agents.
	AgentOptionCarefulMode = "_careful_mode"
)

// AgentOptionChoice is one value an agent option takes, as the daemon words
// it. Group is the section the choice belongs to, when the agent has them.
type AgentOptionChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// AgentOption is one thing an agent lets a conversation pick: the models it
// runs with, the effort it thinks at. Current is the value in use.
type AgentOption struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Category string              `json:"category"`
	Current  string              `json:"current,omitempty"`
	Choices  []AgentOptionChoice `json:"choices"`
}

// AgentOptionsParams is the question agent.options answers. What an agent
// offers can follow the values picked before, and can depend on the project it
// runs in, so both are part of it. Fresh asks the daemon to forget what it
// remembered and start the agent anew.
type AgentOptionsParams struct {
	Agent     string            `json:"agent"`
	ProjectID string            `json:"projectId,omitempty"`
	Options   map[string]string `json:"options,omitempty"`
	// Account is the added account of the agent to ask through. Empty asks
	// about the default account. Two accounts may offer different models.
	Account string `json:"account,omitempty"`
	Fresh   bool   `json:"fresh,omitempty"`
}

// SessionConfigureParams tells one session the values the user picked. The
// agent takes them over with the next message, not the one in flight.
type SessionConfigureParams struct {
	SessionID string            `json:"sessionId"`
	Options   map[string]string `json:"options"`
}

// AgentOptions asks the daemon which options an agent offers. The first
// question starts the agent, which takes a few seconds; the daemon remembers
// the answer afterwards.
func (l *Link) AgentOptions(ctx context.Context, params AgentOptionsParams) ([]AgentOption, error) {
	var out []AgentOption
	if err := l.Call(ctx, MethodAgentOptions, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ConfigureSession merges the values the user picked into what a session has.
// The agent takes them over with the next message.
func (l *Link) ConfigureSession(ctx context.Context, sessionID string, options map[string]string) error {
	return l.Call(ctx, MethodSessionConfigure, SessionConfigureParams{SessionID: sessionID, Options: options}, nil)
}

// CreateSessionWithOptions opens a session with the agent and the values the
// user picked for it before its first message. An empty options is the same
// request as CreateSession.
func (l *Link) CreateSessionWithOptions(ctx context.Context, projectID, title, agent string, options map[string]string) (Session, error) {
	return l.CreateSessionWithAccount(ctx, projectID, title, agent, "", options)
}

// CreateSessionWithAccount opens a session in one added account of the agent,
// with the values the user picked for it before its first message. An empty
// account is the default account of the agent, the same request as
// CreateSessionWithOptions. The account is fixed once the session exists.
func (l *Link) CreateSessionWithAccount(ctx context.Context, projectID, title, agent, account string, options map[string]string) (Session, error) {
	return l.createSession(ctx, projectID, title, agent, account, options, false)
}

// createSession is the one session.create request every way of opening a
// session sends.
func (l *Link) createSession(ctx context.Context, projectID, title, agent, account string, options map[string]string, worktree bool) (Session, error) {
	params := map[string]any{"projectId": projectID, "title": title, "agent": agent}
	if account != "" {
		params["account"] = account
	}
	if len(options) > 0 {
		params["options"] = options
	}
	if worktree {
		params["worktree"] = true
	}
	var out Session
	if err := l.Call(ctx, MethodSessionCreate, params, &out); err != nil {
		return Session{}, err
	}
	return out, nil
}
