package agentsession

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// startOver starts the conversation of the session over. The waiter is
// registered before the turn that is going away is stopped, so a worker that
// finishes that turn finds the request waiting instead of the message that
// stands behind it. The turn belongs to the conversation that goes away, so it
// ends here; the agent process goes with it, and the caller is answered once the
// worker has forgotten the conversation, so the next message opens a new one.
func (s *session) startOver(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	done := make(chan error, 1)
	s.resets = append(s.resets, done)
	current := s.turn
	first := s.active && !current.stopped
	var client *acp.Client
	acpSession := ""
	if first {
		current.stopped = true
		client, acpSession = current.client, current.acpSession
	}
	s.mu.Unlock()
	// A worker with nothing to do sleeps until something wakes it, and a reset
	// is not a message it wakes for.
	select {
	case s.wake <- struct{}{}:
	default:
	}
	if first {
		s.askToStop(current, client, acpSession)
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
// over, and reports whether there was one. The waiters are collected before
// the conversation is rebuilt, so a caller that arrives while that happens
// waits for a rebuild of its own instead of being answered by this one.
func (s *session) takeReset() bool {
	s.mu.Lock()
	waiters := s.resets
	s.resets = nil
	s.mu.Unlock()
	if len(waiters) == 0 {
		return false
	}
	err := s.rebuild()
	for _, done := range waiters {
		done <- err
	}
	return true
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
