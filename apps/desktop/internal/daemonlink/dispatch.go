package daemonlink

import "context"

// JSON-RPC methods behind the switch that lets agents hand work to each other.
const (
	// MethodAgentDispatchGet tells whether agents may hand work to each other.
	MethodAgentDispatchGet = "agent.dispatch.get"
	// MethodAgentDispatchSet turns that on or off.
	MethodAgentDispatchSet = "agent.dispatch.set"
)

// EventAgentDispatchChanged is the event honeycombd publishes when that switch
// was set, in this window or elsewhere.
const EventAgentDispatchChanged = "agent.dispatch.changed"

// AgentDispatch is whether an agent may hand work to another agent.
type AgentDispatch struct {
	Enabled bool `json:"enabled"`
}

// AgentDispatch reads whether agents may hand work to each other.
func (l *Link) AgentDispatch(ctx context.Context) (AgentDispatch, error) {
	var out AgentDispatch
	err := l.Call(ctx, MethodAgentDispatchGet, nil, &out)
	return out, err
}

// SetAgentDispatch turns handing work to other agents on or off.
func (l *Link) SetAgentDispatch(ctx context.Context, enabled bool) (AgentDispatch, error) {
	var out AgentDispatch
	err := l.Call(ctx, MethodAgentDispatchSet, AgentDispatch{Enabled: enabled}, &out)
	return out, err
}
