package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// DefaultSteerQueueCapacity is how many steering instructions Steer may queue
// before it reports the queue as full.
const DefaultSteerQueueCapacity = 16

// Steering failures.
var (
	// ErrSessionClosed reports a Steer call on a session that already ended.
	ErrSessionClosed = errors.New("agent: session is closed")
	// ErrInvalidSteer reports a blank steering instruction.
	ErrInvalidSteer = errors.New("agent: steering text is required")
	// ErrSteerQueueFull reports that every slot of the bounded steering queue is
	// taken.
	ErrSteerQueueFull = errors.New("agent: steer queue is full")
)

// Steer queues a steering instruction for the running session.
//
// Steering is non-destructive: a tool that is already running is never
// interrupted, and the transcript is never rewritten. The loop injects the
// queued instructions as user messages after the tool results of the current
// step are written and before the next model request is sent, so the model
// keeps every result it already has and only changes direction.
//
// Steer is safe for concurrent use. It returns ErrInvalidSteer for blank text,
// ErrSessionClosed once the session ended and ErrSteerQueueFull when the
// bounded queue is full.
func (s *Session) Steer(text string) error {
	instruction := strings.TrimSpace(text)
	if instruction == "" {
		return ErrInvalidSteer
	}

	limit := s.cfg.SteerQueueCapacity
	if limit <= 0 {
		limit = DefaultSteerQueueCapacity
	}

	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	if s.steerClosed {
		return ErrSessionClosed
	}
	if len(s.steerQueue) >= limit {
		return fmt.Errorf("%w: %d instructions are already waiting", ErrSteerQueueFull, len(s.steerQueue))
	}
	s.steerQueue = append(s.steerQueue, instruction)
	return nil
}

// PendingSteer returns how many steering instructions wait for the next step
// boundary.
func (s *Session) PendingSteer() int {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	return len(s.steerQueue)
}

// closeSteer marks the session as finished, so a later Steer fails instead of
// queueing an instruction no step will ever inject. It is idempotent.
func (s *Session) closeSteer() {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	s.steerClosed = true
	s.steerQueue = nil
}

// applySteer drains the steering queue into the transcript and reports how many
// instructions were injected.
//
// Every instruction becomes a user message that follows the tool results of the
// step that just finished. A new instruction is progress by definition, so the
// stalled counters are reset: a worker that was told to change direction is not
// a worker stuck in a loop.
func (s *Session) applySteer(ctx context.Context, step int64) int {
	s.steerMu.Lock()
	if len(s.steerQueue) == 0 {
		s.steerMu.Unlock()
		return 0
	}
	pending := s.steerQueue
	s.steerQueue = nil
	s.steerMu.Unlock()

	totalBytes := 0
	for _, instruction := range pending {
		s.appendMessage(llm.TextMessage(llm.RoleUser, instruction))
		totalBytes += len(instruction)
	}
	s.resetProgress()
	s.emit(ctx, EventRunSteered, map[string]any{
		"step":     step,
		"messages": len(pending),
		"bytes":    totalBytes,
	})
	return len(pending)
}

// resetProgress clears the stalled detector, which must not be held by a
// caller.
func (s *Session) resetProgress() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastFingerprint = ""
	s.unchangedSteps = 0
	s.consecutiveErrors = 0
}
