package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The GenUI surface of the daemon. The names are the protocol ones, so a client
// and a server can never drift apart.
const (
	// MethodGenUISnapshot returns every live GenUI artifact plus the event
	// cursor a reconnecting client resumes from.
	MethodGenUISnapshot = protocol.GenUIMethodSnapshot
	// MethodGenUIDispatchAction dispatches one UI action to the host.
	MethodGenUIDispatchAction = protocol.GenUIMethodDispatchAction
	// MethodGenUICloseSurface retires one GenUI artifact.
	MethodGenUICloseSurface = protocol.GenUIMethodCloseSurface
)

// GenUISnapshot returns the complete set of GenUI artifacts the daemon holds and
// the cursor to resume its event stream from. BootID names the daemon boot and
// LastSeq the newest event of that boot, which is what makes a reconnect after a
// restart safe: the caller compares BootID with the boot of its cursor through
// protocol.ShouldResetEventCursor and rewinds the cursor when it changed.
func (b *rpcBase) GenUISnapshot(ctx context.Context, req protocol.GenUISnapshotRequest) (protocol.GenUISnapshot, error) {
	var snapshot protocol.GenUISnapshot
	if err := b.callInto(ctx, MethodGenUISnapshot, req, &snapshot); err != nil {
		return protocol.GenUISnapshot{}, err
	}
	return snapshot, nil
}

// DispatchGenUIAction dispatches one UI action and returns the host ack. The
// actor of the event is ignored by the host: it records the authenticated
// connection identity instead, so the caller cannot act in someone else's name.
func (b *rpcBase) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	var ack protocol.UIActionAck
	if err := b.callInto(ctx, MethodGenUIDispatchAction, event, &ack); err != nil {
		return protocol.UIActionAck{}, err
	}
	return ack, nil
}

// CloseGenUISurface retires one artifact on the host. A surface that is already
// gone answers Closed false instead of an error.
func (b *rpcBase) CloseGenUISurface(ctx context.Context, artifactID string) (protocol.GenUICloseSurfaceResult, error) {
	if strings.TrimSpace(artifactID) == "" {
		return protocol.GenUICloseSurfaceResult{}, fmt.Errorf("%w: artifact id is required", ErrInvalidConfig)
	}
	var result protocol.GenUICloseSurfaceResult
	req := protocol.GenUICloseSurfaceRequest{ArtifactID: artifactID}
	if err := b.callInto(ctx, MethodGenUICloseSurface, req, &result); err != nil {
		return protocol.GenUICloseSurfaceResult{}, err
	}
	return result, nil
}
