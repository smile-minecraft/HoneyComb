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

// onBootReset drops the GenUI surfaces of the boot that is gone and refetches
// the snapshot of the new one. The artifacts and the revisions of the previous
// boot died with it, so the store is emptied before anything else happens: the
// fresh revision 1 the new boot publishes must never be refused by a revision
// guard of the old one.
//
// A snapshot refetch that fails is returned to the reconnect loop, which keeps
// the reset pending and retries it at the start of the next session instead of
// dropping it silently. The cursor was already rewound, so the next session
// replays the new boot from its first event in the meantime.
func (s *Session) onBootReset(ctx context.Context, reset remote.BootReset) error {
	s.ctl.ResetGenUIBoot(reset.BootID)
	ctx, cancel := context.WithTimeout(ctx, remote.DefaultRPCTimeout)
	defer cancel()
	if _, err := s.Snapshot(ctx); err != nil {
		if s.hooks.OnSnapshotError != nil {
			s.hooks.OnSnapshotError(err)
		}
		return err
	}
	return nil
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
//
// A JSON-RPC error that the broker itself answered is a refusal of this very
// request, for example an invalid parameter: it is reported as
// genui.ErrActionRejected and the view does not ask for another tap. Only a
// failure that never got an answer may be retried under the same request id.
func (s *Session) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	ack, err := s.rpc.DispatchGenUIAction(ctx, event)
	switch {
	case err == nil:
		return ack, nil
	case errors.Is(err, remote.ErrActionNotAuthorised), errors.Is(err, remote.ErrUnauthorized):
		return protocol.UIActionAck{}, fmt.Errorf("%w: %v", genui.ErrNotAuthorised, err)
	case isBrokerRefusal(err):
		return protocol.UIActionAck{}, fmt.Errorf("%w: %v", genui.ErrActionRejected, err)
	default:
		return protocol.UIActionAck{}, fmt.Errorf("%w: %v", genui.ErrRetryable, err)
	}
}

// isBrokerRefusal reports whether the broker answered with a JSON-RPC error.
// The request reached it and was refused, so the same request id can only be
// refused again.
func isBrokerRefusal(err error) bool {
	var rpcErr *remote.RPCError
	return errors.As(err, &rpcErr)
}
