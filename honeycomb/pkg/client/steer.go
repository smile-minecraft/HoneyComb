package client

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane method that steers an agent session whose turn is still
// running.
//
// A user types into a session while its agent works, so the control plane has
// to accept that text without ending the turn: session.steer hands the message
// to the run that is executing now, holds it for the next turn, or cancels the
// turn and resumes the session with the new instruction. The wire shape is
// frozen here so the daemon, the CLI and the desktop studio agree on it:
//
//   - session.steer takes a protocol.SteerRequest and answers a
//     protocol.SteerResult.
//
// A paired device may call it. Steering a session is the same say a paired
// device already has when it posts a message of its own user or stops the turn
// it runs, and the daemon holds the call to that narrower rule itself, because
// the allow-list names methods and not what a call may carry.
const (
	// MethodSessionSteer delivers a steering message to a session whose agent
	// is working.
	MethodSessionSteer = "session.steer"
)

// SteerPairedDeviceMethods lists the steering methods a paired device may call.
// The group is named apart from PairedDeviceMethods so a test can pin what
// steering adds to the remote allow-list, and so the list stays visible next to
// the method it names.
func SteerPairedDeviceMethods() []string { return []string{MethodSessionSteer} }

// SteerSession hands a steering message to a session whose agent is working and
// reports how the daemon delivered it.
//
// The request is normalized and validated before it leaves the client, so a
// message that names no session, carries no text, exceeds
// protocol.MaxSteerTextBytes or asks to touch a running turn without naming its
// run never reaches the daemon. An omitted delivery mode resolves to
// protocol.DefaultSteerDeliveryMode, which holds the text until the running
// turn reaches a safe boundary.
func (b *rpcBase) SteerSession(ctx context.Context, req protocol.SteerRequest) (protocol.SteerResult, error) {
	normalized := req.Normalize()
	if err := normalized.Validate(); err != nil {
		return protocol.SteerResult{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out protocol.SteerResult
	if err := b.callInto(ctx, MethodSessionSteer, normalized, &out); err != nil {
		return protocol.SteerResult{}, err
	}
	return out, nil
}
