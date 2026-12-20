package orchestrator

import "context"

// mailbox is a typed bounded channel that carries messages to exactly one actor
// goroutine. The channel is the only way into an actor: callers never read or
// write the state of an actor, so there is nothing to lock and nothing to race
// on. A bound on the buffer keeps a slow actor from letting an unbounded queue
// grow, and every send gives up when its context is done so a caller can never
// be pinned to a stalled actor.
type mailbox[T any] struct {
	ch chan T
}

// newMailbox builds a mailbox that buffers capacity messages. A non-positive
// capacity selects DefaultMailboxCapacity.
func newMailbox[T any](capacity int) *mailbox[T] {
	if capacity <= 0 {
		capacity = DefaultMailboxCapacity
	}
	return &mailbox[T]{ch: make(chan T, capacity)}
}

// send hands msg to the actor, or gives up when ctx is done.
func (m *mailbox[T]) send(ctx context.Context, msg T) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case m.ch <- msg:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// trySend hands msg to the actor without waiting and reports whether the actor
// took it. A caller that must never block - a worker reporting a turn to the
// actor that owns the session it ran on - drops the message instead of waiting
// for room.
func (m *mailbox[T]) trySend(msg T) bool {
	select {
	case m.ch <- msg:
		return true
	default:
		return false
	}
}

// recv reports the channel an actor receives its messages from.
func (m *mailbox[T]) recv() <-chan T { return m.ch }

// await waits for one reply on a buffered reply channel, or gives up when ctx is
// done. Every reply channel of the tree is buffered with one slot, so a caller
// that gave up never blocks the actor that answered it.
func await[T any](ctx context.Context, reply <-chan T) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case out, ok := <-reply:
		if !ok {
			return zero, ErrClosed
		}
		return out, nil
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// newReply builds the buffered reply channel of one request.
func newReply[T any]() chan T { return make(chan T, 1) }

// replySend answers one request without blocking. A reply that nobody is waiting
// for any more is dropped.
func replySend[T any](reply chan T, value T) {
	if reply == nil {
		return
	}
	select {
	case reply <- value:
	default:
	}
}
