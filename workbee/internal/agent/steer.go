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
// queued instructions as user messages at the next step boundary, before the
// model request of that step is sent, so the model keeps every result it
// already has and only changes direction. An instruction accepted before Run is
// therefore part of the very first request, and one that arrives while the
// model answers a turn without tool calls keeps the turn open instead of being
// dropped. Whatever is still queued when the run stops is written into the
// transcript before the last checkpoint, so a retry from that snapshot keeps the
// direction the caller asked for.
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
// step that just finished, or the assistant turn that would have ended the run.
// A new instruction is progress by definition, so the stalled counters are
// reset: a worker that was told to change direction is not a worker stuck in a
// loop.
func (s *Session) applySteer(ctx context.Context, step int64) int {
	return s.drainSteer(ctx, step, true)
}

// flushSteer drains every steering instruction that is still queued into the
// transcript and reports how many were written.
//
// The loop calls it when the run stops, including when a step fails or the
// caller cancels it: Steer already accepted those instructions, so they have to
// reach the checkpoint the host resumes from instead of vanishing with the
// queue. No model request follows a flush, so the stalled detector is left
// alone.
func (s *Session) flushSteer(ctx context.Context, step int64) int {
	return s.drainSteer(ctx, step, false)
}

// flushAndCloseSteer atomically closes the steering queue and drains any
// already-accepted instructions into the transcript, eliminating any race
// window where a concurrent Steer could return nil and then be discarded.
func (s *Session) flushAndCloseSteer(ctx context.Context, step int64) int {
	return s.drainPendingSteer(ctx, step, s.closeAndTakeSteer(), false)
}

// drainSteer moves every queued steering instruction into the transcript as a
// user message, in the order Steer accepted them, and reports how many were
// written.
//
// takeSteer releases the queue lock before appendMessage acquires the
// transcript lock, so steerMu and mu are never held at the same time.
func (s *Session) drainSteer(ctx context.Context, step int64, resetStalled bool) int {
	return s.drainPendingSteer(ctx, step, s.takeSteer(), resetStalled)
}

// drainPendingSteer writes already-taken steering instructions into the
// transcript and emits EventRunSteered.
func (s *Session) drainPendingSteer(ctx context.Context, step int64, pending []string, resetStalled bool) int {
	if len(pending) == 0 {
		return 0
	}

	totalBytes := 0
	for _, instruction := range pending {
		s.appendMessage(llm.TextMessage(llm.RoleUser, instruction))
		totalBytes += len(instruction)
	}
	if resetStalled {
		s.resetProgress()
	}
	s.emit(ctx, EventRunSteered, map[string]any{
		"step":     step,
		"messages": len(pending),
		"bytes":    totalBytes,
	})
	return len(pending)
}

// closeAndTakeSteer atomically marks the session closed for further steering
// and returns any queued instructions that had already been accepted.
func (s *Session) closeAndTakeSteer() []string {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	s.steerClosed = true
	if len(s.steerQueue) == 0 {
		s.steerQueue = nil
		return nil
	}
	pending := s.steerQueue
	s.steerQueue = nil
	return pending
}

// takeSteer removes every queued steering instruction and returns them in the
// order Steer accepted them.
func (s *Session) takeSteer() []string {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	if len(s.steerQueue) == 0 {
		return nil
	}
	pending := s.steerQueue
	s.steerQueue = nil
	return pending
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
