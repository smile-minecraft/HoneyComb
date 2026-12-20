package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// bootProbeTimeout bounds the health probe the reconnect loop runs before every
// session. A probe that times out keeps the cursor, so a slow broker costs a
// replay instead of a wrong cursor.
const bootProbeTimeout = 5 * time.Second

// probeBoot asks the broker which boot its event sequence numbers belong to.
func (s *Session) probeBoot(ctx context.Context) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, bootProbeTimeout)
	defer cancel()
	return s.rpc.BootID(probeCtx)
}

// onBootReset refetches the GenUI snapshot after the reconnect loop rewound the
// cursor for a new broker boot. The artifacts of the previous boot are gone and
// the sequence numbers of the new one start again at one, so a patch received
// next can only be placed on a fresh snapshot.
func (s *Session) onBootReset(ctx context.Context, reset remote.BootReset) error {
	ctx, cancel := context.WithTimeout(ctx, remote.DefaultRPCTimeout)
	defer cancel()
	_, err := s.Snapshot(ctx)
	return err
}

// Snapshot fetches genui.snapshot from the broker and replaces the surfaces the
// controller holds. The pairing credential travels on the validated endpoint
// origin, so the snapshot never crosses the tailnet boundary of the stream.
func (s *Session) Snapshot(ctx context.Context) (protocol.GenUISnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snapshot, err := s.rpc.Snapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		return protocol.GenUISnapshot{}, err
	}
	if err := s.ctl.ApplyGenUISnapshot(snapshot); err != nil {
		return protocol.GenUISnapshot{}, err
	}
	if s.hooks.OnSnapshot != nil {
		s.hooks.OnSnapshot(snapshot)
	}
	return snapshot, nil
}

// primeGenUI seeds the GenUI surfaces of a fresh pairing. A broker that serves
// its event stream without genui.snapshot leaves the section empty, so the
// failure is not reported: the stream is what the pairing agreed on.
func (s *Session) primeGenUI(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, remote.DefaultRPCTimeout)
	defer cancel()
	_, _ = s.Snapshot(ctx)
}

// resync re-reads the GenUI snapshot after an event the phone could not place on
// the artifacts it held, for example a patch whose base revision it never saw.
func (s *Session) resync() {
	ctx := s.streamContext()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, remote.DefaultRPCTimeout)
	defer cancel()
	if _, err := s.Snapshot(ctx); err != nil && s.hooks.OnSnapshotError != nil {
		s.hooks.OnSnapshotError(err)
	}
}

// DispatchGenUIAction sends one GenUI action to the broker under the request id
// the controller prepared, which is the action's idempotency key: a resend is
// applied at most once. A broker that refuses actions from this device is
// reported as genui.ErrNotAuthorised, so the view can roll the optimistic lock
// back and say why.
func (s *Session) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	ack, err := s.rpc.DispatchGenUIAction(ctx, event)
	switch {
	case err == nil:
		return ack, nil
	case errors.Is(err, remote.ErrActionNotAuthorised), errors.Is(err, remote.ErrUnauthorized):
		return protocol.UIActionAck{}, fmt.Errorf("%w: %v", genui.ErrNotAuthorised, err)
	default:
		return protocol.UIActionAck{}, fmt.Errorf("%w: %v", genui.ErrRetryable, err)
	}
}
