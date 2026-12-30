package agentsession

import (
	"context"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Steer hands one message to the agent of a session that the user wrote into
// while it works, and says how the message reached it. A session that is idle
// takes it like any other message (queued). A session whose agent is inside a
// turn is steered without losing anything:
//
//   - an agent that takes a runtime steering message (session/steer) gets it
//     while its turn keeps streaming, and the turn is not touched (in_flight);
//   - an agent that can not take one is cut short in a controlled way and goes
//     on with the message at once, in the conversation it already holds
//     (interrupt_and_resume), with everything that waited behind the turn kept
//     in the order it was written.
//
// The message of a conversation that handed this one out is refused with
// ErrUsersTurn once the user writes into the session, like every other write of
// a parent agent: SteerDispatched is the door for that one.
func (m *Manager) Steer(ctx context.Context, id string, msg orchestrator.SessionMessage) (protocol.SteerResult, error) {
	return m.steer(ctx, id, msg, false)
}

// SteerDispatched steers a conversation that another one handed out, the way
// the user steers it. From the moment the user writes into the session until
// the agent has answered, the turn is the user's and ErrUsersTurn is returned
// instead of overwriting what the user asked for.
func (m *Manager) SteerDispatched(ctx context.Context, id string, msg orchestrator.SessionMessage) (protocol.SteerResult, error) {
	return m.steer(ctx, id, msg, true)
}

// steer sends the message of either door to the live side of one session.
func (m *Manager) steer(ctx context.Context, id string, msg orchestrator.SessionMessage, dispatched bool) (protocol.SteerResult, error) {
	live, err := m.session(id, true)
	if err != nil {
		return protocol.SteerResult{}, err
	}
	if strings.TrimSpace(msg.SessionID) == "" {
		msg.SessionID = id
	}
	return live.steer(ctx, msg, dispatched)
}

// steer carries one message into the session: into the turn that runs now when
// the agent takes a steering message, and otherwise into the front of what
// waits, which is what a steered conversation goes on with.
func (s *session) steer(ctx context.Context, msg orchestrator.SessionMessage, dispatched bool) (protocol.SteerResult, error) {
	item := queued{msg: msg, promptID: promptIDFrom(ctx), dispatched: dispatched}
	s.mu.Lock()
	switch {
	case dispatched && s.usersTurn():
		s.mu.Unlock()
		return protocol.SteerResult{}, ErrUsersTurn
	case s.closed:
		s.mu.Unlock()
		return protocol.SteerResult{}, ErrClosed
	}
	current, active := s.turn, s.active
	var (
		stopped    bool
		client     *acp.Client
		acpSession string
		runID      string
	)
	if active && current != nil {
		stopped = current.stopped
		client = current.client
		acpSession = current.acpSession
		runID = current.id
	}
	s.mu.Unlock()
	if !active || current == nil {
		// Nothing runs, so the message waits and opens the turn of its own.
		return s.steerQueued(item)
	}
	// Do not inject in-flight into a turn that is already stopping, or when the
	// message carries image attachments that session/steer cannot deliver: fall
	// back to steerByInterrupt so neither the steering text nor attachments are
	// dropped.
	if !stopped && len(msg.Attachments) == 0 {
		if result, steered := s.steerInFlight(ctx, client, acpSession, runID, msg); steered {
			return result, nil
		} else if err := ctx.Err(); err != nil {
			// The caller gave up before the message reached the agent, so nothing
			// was steered and nothing waits behind it.
			return protocol.SteerResult{}, err
		}
	}
	return s.steerByInterrupt(item)
}

// steerQueued puts the message behind what already waits and reports the
// ordinary queued delivery.
func (s *session) steerQueued(item queued) (protocol.SteerResult, error) {
	if err := s.enqueue(item); err != nil {
		return protocol.SteerResult{}, err
	}
	return protocol.SteerResult{
		SessionID: s.id, Mode: protocol.SteerDeliveryQueued, Accepted: true, AcceptedAt: s.m.cfg.Now(),
	}, nil
}

// steerInFlight hands the message to the turn that runs now. It reports false
// when the agent of the turn does not take steering messages, or did not take
// this one, so the caller cuts the turn short in a controlled way instead: a
// message that was not taken is never dropped. The call is made without the
// lock of the session, so the events of the running turn keep being folded in
// while the agent answers.
func (s *session) steerInFlight(ctx context.Context, client *acp.Client, acpSession, runID string, msg orchestrator.SessionMessage) (protocol.SteerResult, bool) {
	text := strings.TrimSpace(msg.Text)
	if client == nil || acpSession == "" || text == "" || len(msg.Attachments) > 0 || !client.SupportsSteer() {
		return protocol.SteerResult{}, false
	}
	steered, err := client.Steer(ctx, acpSession, text)
	if err != nil || !steered.Accepted {
		// A provider that answers session/steer with method not found is
		// reported as unsupported by the client, so it lands here too.
		return protocol.SteerResult{}, false
	}
	// The turn took the message, so nothing waits behind it any more.
	msg.Settle(nil)
	return protocol.SteerResult{
		SessionID: s.id, RunID: runID, Mode: protocol.SteerDeliveryInFlight,
		Accepted: true, AcceptedAt: s.m.cfg.Now(),
	}, true
}

// steerByInterrupt cuts the running turn short in a controlled way and puts the
// message in front of everything that waits behind it, so the conversation goes
// on with the new instruction and nothing that was already queued is lost. The
// turn ends the way a stopped turn does, so the agent process and the
// conversation it holds stay: the next turn goes on in the same conversation,
// and an agent that can not resume is briefed with the transcript and with the
// partial reply of the turn that was cut.
func (s *session) steerByInterrupt(item queued) (protocol.SteerResult, error) {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return protocol.SteerResult{}, ErrClosed
	case item.dispatched && s.usersTurn():
		s.mu.Unlock()
		return protocol.SteerResult{}, ErrUsersTurn
	case len(s.queue) >= queueCapacity:
		s.mu.Unlock()
		return protocol.SteerResult{}, errQueueFull
	}
	current := s.turn
	if !s.active || current == nil {
		// The turn ended while the message was on its way, so it waits like
		// any other message instead of cutting short a turn that is over.
		s.mu.Unlock()
		return s.steerQueued(item)
	}
	item.steered = true
	s.queue = append([]queued{item}, s.queue...)
	s.lastActiveAt = s.m.cfg.Now()
	first := !current.stopped
	current.stopped, current.steered = true, true
	client, acpSession, runID := current.client, current.acpSession, current.id
	s.mu.Unlock()
	if first {
		// The agent is asked to end its turn first, so a process that listens
		// keeps the conversation it holds.
		s.askToStop(current, client, acpSession)
	}
	s.publish(TopicUpdated)
	return protocol.SteerResult{
		SessionID: s.id, RunID: runID, Mode: protocol.SteerDeliveryInterruptAndResume,
		Accepted: true, Interrupted: true, AcceptedAt: s.m.cfg.Now(),
	}, nil
}
