package daemonlink

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// GenUISnapshot pulls the whole artifact set of the host together with its boot
// id and the sequence number the snapshot was taken at. Hosts answer it through
// protocol.GenUIMethodSnapshot.
func (l *Link) GenUISnapshot(ctx context.Context, req protocol.GenUISnapshotRequest) (protocol.GenUISnapshot, error) {
	if err := req.Validate(); err != nil {
		return protocol.GenUISnapshot{}, fmt.Errorf("daemonlink: invalid genui.snapshot request: %w", err)
	}
	var snapshot protocol.GenUISnapshot
	if err := l.Call(ctx, protocol.GenUIMethodSnapshot, req, &snapshot); err != nil {
		return protocol.GenUISnapshot{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return protocol.GenUISnapshot{}, fmt.Errorf("daemonlink: genui.snapshot answered an invalid snapshot: %w", err)
	}
	return snapshot, nil
}

// DispatchGenUIAction delivers one user interaction on a rendered artifact and
// returns the host acknowledgement. The event request id is the idempotency key,
// so retrying the same event is safe.
func (l *Link) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	if err := event.Validate(); err != nil {
		return protocol.UIActionAck{}, fmt.Errorf("daemonlink: invalid genui.dispatchAction event: %w", err)
	}
	var ack protocol.UIActionAck
	if err := l.Call(ctx, protocol.GenUIMethodDispatchAction, event, &ack); err != nil {
		return protocol.UIActionAck{}, err
	}
	if err := ack.Validate(); err != nil {
		return protocol.UIActionAck{}, fmt.Errorf("daemonlink: genui.dispatchAction answered an invalid ack: %w", err)
	}
	return ack, nil
}

// CloseGenUISurface asks the host to retire one artifact, for example because
// the user dismissed the surface it renders into. A false Closed answer means
// the artifact was already gone and is not an error.
func (l *Link) CloseGenUISurface(ctx context.Context, artifactID string) (protocol.GenUICloseSurfaceResult, error) {
	req := protocol.GenUICloseSurfaceRequest{ArtifactID: strings.TrimSpace(artifactID)}
	if err := req.Validate(); err != nil {
		return protocol.GenUICloseSurfaceResult{}, fmt.Errorf("daemonlink: invalid genui.closeSurface request: %w", err)
	}
	var result protocol.GenUICloseSurfaceResult
	if err := l.Call(ctx, protocol.GenUIMethodCloseSurface, req, &result); err != nil {
		return protocol.GenUICloseSurfaceResult{}, err
	}
	return result, nil
}
