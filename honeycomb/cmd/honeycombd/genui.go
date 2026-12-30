package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// eventGenUIAudit is the event type the host appends when the session action
// router settles a GenUI action on its own behalf: a refused approval decision, a
// client side navigation, or the terminal outcome of an approval decision or a
// reply it queued. The audit record is the host's own trail; the client sees the
// action itself through two genui.action.resolved events of the same requestId,
// the queued one the runtime publishes inside HandleAction and the terminal one
// published once the queued work finished - by the runtime for an approval
// decision it held queued, by the router for the rest.
const eventGenUIAudit = "genui.action.audit"

// genuiPublisher forwards the GenUI transport events of the runtime into the
// daemon event log, which is the same log GET /events and GET /ws serve. The
// event type is the protocol constant itself, so a client can switch on
// protocol.GenUIEventArtifactUpserted and friends without a second mapping.
//
// The publication ignores context cancellation on purpose: the event log is the
// durable record of what the runtime already applied, so an abandoned caller
// must not be able to swallow the event.
type genuiPublisher struct {
	events *gateway.MemoryEventSource
}

// Publish encodes payload and appends it to the daemon event log.
func (p genuiPublisher) Publish(_ context.Context, kind protocol.GenUIEventType, payload any) error {
	if p.events == nil {
		return nil
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("honeycombd: encode %s payload: %w", kind, err)
	}
	p.events.Append(gateway.GatewayEvent{
		Type:    string(kind),
		Payload: encoded,
	})
	return nil
}

// newGenUIRuntime builds the GenUI runtime of one daemon boot. The store lives in
// the genui/ directory of the data directory, the publisher writes into the
// gateway event log, and every action is routed through the session action
// router so a GenUI action and a Studio session message share one delivery path.
func newGenUIRuntime(dataDir string, now func() time.Time, events *gateway.MemoryEventSource, router *orchestrator.SessionActionRouter) (*genui.Runtime, error) {
	store, err := genui.NewFileStore(dataDir)
	if err != nil {
		return nil, err
	}
	runtime, err := genui.NewRuntime(store,
		genui.WithPublisher(genuiPublisher{events: events}),
		genui.WithActionRouter(router),
		genui.WithBootID(events.BootID()),
		genui.WithClock(now),
		genui.WithAbandonedDecisionObserver(func(abandoned genui.AbandonedDecision) {
			recordAbandonedDecisionAudit(events, abandoned)
		}),
	)
	if err != nil {
		return nil, err
	}
	// A queued approval decision is settled by the runtime that recorded it as
	// pending: the router reports the terminal outcome from its worker
	// goroutine, outside the runtime lock, and the runtime applies or withdraws
	// the decision. The router cannot be given the runtime at construction
	// because the runtime is built on top of the router.
	if router != nil {
		router.SetActionSettler(runtime)
	}
	return runtime, nil
}

// recordAbandonedDecisionAudit appends one audit record for a queued approval
// decision a boot found still pending in its store. The decision belongs to a
// router worker of the previous boot, so it was withdrawn: the card stays
// pending and the operator gets a trail of the decision that never settled.
func recordAbandonedDecisionAudit(events *gateway.MemoryEventSource, abandoned genui.AbandonedDecision) {
	if events == nil {
		return
	}
	encoded, err := json.Marshal(orchestrator.AuditRecord{
		RequestID:  abandoned.RequestID,
		ArtifactID: abandoned.ArtifactID,
		NodeID:     abandoned.NodeID,
		ActionID:   abandoned.ActionID,
		Target:     protocol.UIActionTargetApprovalDecision,
		Actor:      abandoned.Actor,
		Outcome:    "approval_decision_abandoned",
		Status:     protocol.UIActionAckError,
		CardID:     abandoned.ApprovalID,
		Detail:     abandoned.Reason,
		At:         abandoned.At,
	})
	if err != nil {
		return
	}
	events.Append(gateway.GatewayEvent{Type: eventGenUIAudit, Payload: encoded, Timestamp: abandoned.At})
}

// logIndexConflicts writes one structured line per artifact the GenUI runtime
// skipped while it repaired the ownership index. A skipped artifact stays on
// disk but is invisible to its session, so an operator has to be able to see
// which artifact, which session, which recorded owner and why it was skipped.
// conflictsLogged counts the reported entries: the runtime keeps the most recent
// conflicts when its bounded list wraps, so a shorter list means it wrapped and
// the report starts over.
//
// Every GenUI handler calls this on its own connection, so the log is shared
// state: logMu covers both the counter and the writes, which keeps the reported
// entries gap-free and keeps one handler from writing into the log while another
// is writing a line.
func (d *Daemon) logIndexConflicts() {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	if d.genui == nil || d.log == nil {
		return
	}
	conflicts := d.genui.IndexConflicts()
	if len(conflicts) < d.conflictsLogged {
		d.conflictsLogged = 0
	}
	for _, conflict := range conflicts[d.conflictsLogged:] {
		fmt.Fprintf(d.log, "honeycombd: genui index conflict artifactId=%s session=%s owner=%s reason=%s\n",
			quoteLogValue(conflict.ArtifactID),
			quoteLogValue(conflict.SessionID),
			quoteLogValue(conflict.Owner),
			quoteLogValue(conflict.Reason))
		d.logger.Warn("genui index conflict", "artifact", conflict.ArtifactID, "session", conflict.SessionID,
			"owner", conflict.Owner, "reason", conflict.Reason)
	}
	d.conflictsLogged = len(conflicts)
}

// quoteLogValue renders one structured log field value. A value with a space or
// a quote is quoted and escaped, so one conflict line can always be split into
// its key=value fields again.
func quoteLogValue(value string) string {
	if value == "" {
		return "\"\""
	}
	if !strings.ContainsAny(value, " \"=\t\n") {
		return value
	}
	return strconv.Quote(value)
}

// recordGenUIAudit appends one session action router record to the event log.
// Every paired device reads that log, and the detail of a failed reply is the
// error of an agent, which may quote the settings path it was started with.
func (d *Daemon) recordGenUIAudit(record orchestrator.AuditRecord) {
	record.Detail = d.maskAccountPath(record.Detail)
	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	d.events.Append(gateway.GatewayEvent{
		Type:      eventGenUIAudit,
		Payload:   encoded,
		Timestamp: record.At,
	})
}

// registerGenUIMethods installs the GenUI presentation surface on the trusted
// local gateway and the device surface on the authenticated remote one.
//
// A paired device may read the surfaces of the daemon and answer a card: the
// snapshot and the action dispatch are served on both listeners, and the action
// is handled by the same runtime as an operator's, so the idempotency key, the
// ResolvedAction match and the artifact version of a phone are checked exactly
// like those of the desktop. The actor the runtime records for a device action
// is the identity the gateway authenticated (device:<id>) and never the actor
// the event claims for itself.
//
// Closing a surface stays on the trusted socket: answering a card is part of
// resolving it, retiring the card of another participant is not.
func (d *Daemon) registerGenUIMethods() error {
	local := map[string]gateway.RPCHandlerFunc{
		client.MethodGenUISnapshot:       d.handleGenUISnapshot,
		client.MethodGenUIDispatchAction: d.handleGenUIDispatchAction,
		client.MethodGenUICloseSurface:   d.handleGenUICloseSurface,
	}
	for name, handler := range local {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	remote := map[string]gateway.RPCHandlerFunc{
		client.MethodGenUISnapshot:       d.handleGenUISnapshot,
		client.MethodGenUIDispatchAction: d.handleGenUIDispatchAction,
	}
	for name, handler := range remote {
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleGenUISnapshot answers genui.snapshot: every live artifact of the daemon
// plus the cursor a reconnecting client resumes from. The boot id and the last
// sequence number are the ones of the gateway event log, because that is the
// cursor the client holds; the runtime's own boot id and sequence never leave
// this handler.
func (d *Daemon) handleGenUISnapshot(ctx context.Context, params json.RawMessage) (any, error) {
	var req protocol.GenUISnapshotRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	// The cursor is read before the snapshot, not after: an event that lands
	// between the two is then replayed to the client, which the client can
	// deduplicate, instead of being skipped, which no client can recover.
	lastSeq, err := d.local.EventLastSeq(ctx)
	if err != nil {
		return nil, internalError(err)
	}
	snapshot, err := d.genui.Snapshot(ctx, strings.TrimSpace(req.ProjectID), strings.TrimSpace(req.SessionID))
	if err != nil {
		return nil, genuiError(err)
	}
	snapshot.BootID = d.events.BootID()
	snapshot.LastSeq = lastSeq
	if err := snapshot.Validate(); err != nil {
		return nil, internalError(err)
	}
	// Serving the snapshot loads the session documents the snapshot covers, so
	// it is the place a quarantined artifact first shows up.
	d.logIndexConflicts()
	return snapshot, nil
}

// handleGenUIDispatchAction answers genui.dispatchAction on both listeners. The
// actor handed to the runtime is the authenticated connection identity and
// nothing else: the local operator on the trusted socket, the paired device
// (device:<id>) on the authenticated one. Whatever the caller wrote into the
// actor field of the event is overwritten by the runtime, so a client cannot
// approve an escalation card on someone else's behalf.
func (d *Daemon) handleGenUIDispatchAction(ctx context.Context, params json.RawMessage) (any, error) {
	var event protocol.UIActionEvent
	if err := decodeParams(params, &event); err != nil {
		return nil, err
	}
	if err := event.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	actor, ok := gateway.ActorFromContext(ctx)
	if !ok {
		return nil, &gateway.RPCError{
			Code:    codeUnauthorized,
			Message: "genui.dispatchAction needs an authenticated connection identity",
		}
	}
	// A paired device answers a card as itself. The runtime records the actor it
	// is handed in the audit trail of the artifact and in the approval chain of
	// the card, so a device action has to name the device the gateway
	// authenticated (device:<id>): an action that arrived without one would be
	// recorded under a name nobody proved.
	if identity, ok := gateway.IdentityFromContext(ctx); ok && identity.Kind() == gateway.IdentityKindDevice {
		if identity.DeviceID() == "" || actor != identity.Actor() ||
			!strings.HasPrefix(actor, gateway.IdentityKindDevice+":") {
			return nil, &gateway.RPCError{
				Code:    codeUnauthorized,
				Message: "genui.dispatchAction from a paired device needs the identity of that device",
			}
		}
	}
	ack, err := d.genui.HandleAction(ctx, actor, event)
	if err != nil {
		return nil, genuiError(err)
	}
	d.logIndexConflicts()
	return ack, nil
}

// handleGenUICloseSurface answers genui.closeSurface.
func (d *Daemon) handleGenUICloseSurface(ctx context.Context, params json.RawMessage) (any, error) {
	var req protocol.GenUICloseSurfaceRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	closed, err := d.genui.Close(ctx, genui.CloseRequest{
		ArtifactID: strings.TrimSpace(req.ArtifactID),
		Reason:     "closed by the client",
	})
	if err != nil {
		return nil, genuiError(err)
	}
	d.logIndexConflicts()
	return protocol.GenUICloseSurfaceResult{Closed: closed}, nil
}

// genuiError maps a GenUI runtime failure onto a JSON-RPC error. A refused
// action is the caller's fault; a store failure is the daemon's.
func genuiError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, genui.ErrArtifactNotFound),
		errors.Is(err, genui.ErrArtifactConflict),
		errors.Is(err, genui.ErrSessionMismatch),
		errors.Is(err, genui.ErrRevisionConflict):
		return &gateway.RPCError{Code: codeNotFound, Message: err.Error()}
	case errors.Is(err, genui.ErrInvalidArtifact),
		errors.Is(err, genui.ErrSessionIDInvalid),
		errors.Is(err, genui.ErrInvalidPatch),
		errors.Is(err, genui.ErrActionUnbound),
		errors.Is(err, genui.ErrActionTargetMismatch),
		errors.Is(err, genui.ErrActionNodeMismatch),
		errors.Is(err, genui.ErrForgedApproval),
		errors.Is(err, genui.ErrRequestIDInvalid),
		errors.Is(err, genui.ErrValuesTooLarge),
		errors.Is(err, genui.ErrTTLRequired),
		errors.Is(err, genui.ErrTTLTooLong),
		errors.Is(err, genui.ErrSessionArtifactLimit),
		errors.Is(err, genui.ErrActorRequired):
		return invalidParams("%v", err)
	default:
		return internalError(err)
	}
}
