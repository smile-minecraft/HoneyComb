package engine

import (
	"context"
	"encoding/json"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Subscribe replays every committed event with a sequence number greater than
// afterSeq and then streams newly committed events, in strictly increasing
// sequence order.
//
// The returned channel yields protocol events and is closed when ctx is
// cancelled or the subscription fails. Callers own the context: cancelling it
// is what releases the subscription, so a consumer that stops reading must
// cancel.
func (e *engine) Subscribe(ctx context.Context, afterSeq int64) (<-chan protocol.Event, error) {
	source, err := e.store.Subscribe(ctx, afterSeq)
	if err != nil {
		return nil, err
	}

	out := make(chan protocol.Event)
	go func() {
		defer close(out)
		for record := range source {
			select {
			case out <- eventFromRecord(record):
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// eventFromRecord converts a stored event into the protocol envelope.
func eventFromRecord(record store.EventRecord) protocol.Event {
	payload := record.Payload
	if payload == "" {
		payload = "{}"
	}
	raw := json.RawMessage(payload)
	if !json.Valid(raw) {
		raw = json.RawMessage("{}")
	}
	return protocol.Event{
		Seq:       record.Seq,
		EventID:   record.EventID,
		DomainID:  record.DomainID,
		ProjectID: record.ProjectID,
		WorkID:    record.WorkID,
		SessionID: record.SessionID,
		Kind:      record.Kind,
		Actor:     record.Actor,
		Payload:   raw,
		CreatedAt: record.CreatedAt,
	}
}
