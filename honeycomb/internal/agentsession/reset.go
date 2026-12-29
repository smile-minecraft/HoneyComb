package agentsession

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// startOver starts the conversation of the session over. The turn that runs
// belongs to the conversation that is going away, so it ends here; the agent
// process goes with it, and the caller is answered once the worker has
// forgotten the conversation, so the next message opens a new one.
func (s *session) startOver(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	current := s.turn
	first := s.active && !current.stopped
	var client *acp.Client
	acpSession := ""
	if first {
		current.stopped = true
		client, acpSession = current.client, current.acpSession
	}
	s.mu.Unlock()
	if first {
		s.askToStop(current, client, acpSession)
	}
	done := make(chan error, 1)
	select {
	case s.reset <- done:
	case <-ctx.Done():
		return fmt.Errorf("start the conversation of session %s over: %w", s.id, ctx.Err())
	case <-s.done:
		return ErrClosed
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("start the conversation of session %s over: %w", s.id, ctx.Err())
	case <-s.done:
		return ErrClosed
	}
}

// rebuild is what the worker does for a reset: the agent process goes and the
// conversation is forgotten, so the next message opens a new one. What the
// launch says then leads it — its prelude, its system prompt, its agent, its
// account and the picks of the session — and nothing of the old conversation
// is left to resume or to lead it.
func (s *session) rebuild() error {
	s.hangUp()
	s.mu.Lock()
	s.prelude, s.systemPrompt, s.preludePending = "", "", false
	s.readOnly = false
	// What the handshake of the process that is gone said about images says
	// nothing about the one that starts next.
	s.imagesOK, s.imagesKnown = false, false
	s.mu.Unlock()
	stored, ok := s.m.cfg.Store.Session(s.id)
	if !ok {
		return ErrUnknownSession
	}
	// The provider would pick the old conversation up again from this id.
	return s.m.cfg.Store.Bind(s.id, stored.Agent, "")
}

// takeReset answers every caller that asked for the conversation to start
// over, and reports whether there was one.
func (s *session) takeReset() bool {
	handled := false
	for {
		select {
		case done := <-s.reset:
			done <- s.rebuild()
			handled = true
		default:
			return handled
		}
	}
}

// serve does the next thing the worker has to do. A conversation that is asked
// to start over goes before any message that waits, so a message that was
// accepted before the reset is answered by the conversation that starts, not by
// the one that is going. It reports whether there was anything to do.
func (s *session) serve() bool {
	if s.takeReset() {
		return true
	}
	return s.next()
}
