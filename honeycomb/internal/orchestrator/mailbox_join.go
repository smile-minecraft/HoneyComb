package orchestrator

import (
	"context"
	"errors"
)

// JoinedMailboxes asks one mailbox after another for the agent of a message.
type JoinedMailboxes struct {
	boxes []AgentMailbox
}

// JoinMailboxes mounts several mailboxes as one. The first one with a live
// agent for the session takes the message; the others never see it, so a
// message is delivered at most once.
func JoinMailboxes(boxes ...AgentMailbox) JoinedMailboxes {
	joined := JoinedMailboxes{}
	for _, box := range boxes {
		if box != nil {
			joined.boxes = append(joined.boxes, box)
		}
	}
	return joined
}

// Deliver implements AgentMailbox.
func (j JoinedMailboxes) Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	for _, box := range j.boxes {
		delivery, err := box.Deliver(ctx, msg)
		if errors.Is(err, ErrSessionInactive) {
			continue
		}
		return delivery, err
	}
	return AgentDelivery{}, ErrSessionInactive
}

// BindStudio binds a studio session in the first mailbox that can.
func (j JoinedMailboxes) BindStudio(domainID, sessionID string) (string, bool) {
	for _, box := range j.boxes {
		if binder, ok := box.(agentMailboxBinder); ok {
			if bound, ok := binder.BindStudio(domainID, sessionID); ok {
				return bound, true
			}
		}
	}
	return "", false
}
