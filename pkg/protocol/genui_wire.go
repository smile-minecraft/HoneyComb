package protocol

import (
	"fmt"
	"strings"
)

// GenUIEventType names one event of the GenUI transport stream that honeycombd
// publishes and that the desktop daemonlink and the mobile remote client
// consume. The stream is the Event envelope of telemetry.go: Kind carries the
// GenUIEventType value and Payload carries the JSON encoding of the payload
// type bound to it.
//
// The event type to payload binding is:
//
//	genui.artifact.upserted   UIArtifact           newest revision of the whole
//	                                               artifact; a resolved approval
//	                                               is reflected by the
//	                                               props.status of the tree
//	genui.artifact.patched    UIArtifactPatched    one atomic patch against
//	                                               the revision it was cut from
//	genui.artifact.closed     UIArtifactClosed     the artifact is no longer
//	                                               served
//	genui.action.resolved     UIActionResolved     the outcome of one
//	                                               dispatched action
//	intellect.directive       IntellectDirective   one Intellect UI nudge
//
// A client applies artifact.patched only when its BaseRevision equals the
// revision it holds locally; a gap means events were missed or the artifact was
// recreated, so the client drops its local copy and calls genui.snapshot again.
type GenUIEventType string

const (
	// GenUIEventArtifactUpserted publishes the newest revision of a whole
	// artifact. It is the only event that may create an artifact on a client.
	GenUIEventArtifactUpserted GenUIEventType = "genui.artifact.upserted"
	// GenUIEventArtifactPatched publishes one atomic UIPatch computed against
	// the revision named by UIArtifactPatched.BaseRevision.
	GenUIEventArtifactPatched GenUIEventType = "genui.artifact.patched"
	// GenUIEventArtifactClosed publishes the retirement of an artifact, for
	// example because its session ended or its TTL expired.
	GenUIEventArtifactClosed GenUIEventType = "genui.artifact.closed"
	// GenUIEventActionResolved publishes the outcome of one dispatched action.
	GenUIEventActionResolved GenUIEventType = "genui.action.resolved"
	// GenUIEventIntellectDirective publishes one Intellect UI nudge.
	GenUIEventIntellectDirective GenUIEventType = "intellect.directive"
)

var genUIEventTypes = newEnumSet("eventType",
	GenUIEventArtifactUpserted, GenUIEventArtifactPatched, GenUIEventArtifactClosed,
	GenUIEventActionResolved, GenUIEventIntellectDirective)

// GenUIEventTypeValues returns every defined GenUI event type.
func GenUIEventTypeValues() []GenUIEventType { return genUIEventTypes.Values() }

// IsValid reports whether t is a defined GenUI event type.
func (t GenUIEventType) IsValid() bool { return genUIEventTypes.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined GenUI event
// type.
func (t GenUIEventType) Validate() error { return genUIEventTypes.Validate(t) }

// UIArtifactPatched is the payload of genui.artifact.patched: one atomic patch
// that turns BaseRevision of an artifact into Revision. Revision is always
// BaseRevision plus one, so a client that lost an intermediate event sees the
// mismatch and resynchronises with genui.snapshot instead of applying the
// patch on top of a stale tree.
type UIArtifactPatched struct {
	ArtifactID   string  `json:"artifactId"`
	SessionID    string  `json:"sessionId"`
	BaseRevision int     `json:"baseRevision"`
	Revision     int     `json:"revision"`
	Patch        UIPatch `json:"patch"`
}

// Validate returns a *ValidationError describing every invalid field. The
// patch must be non-empty and every one of its operations must be valid.
func (p UIArtifactPatched) Validate() error {
	var v ValidationError
	requireField(&v, "artifactId", p.ArtifactID)
	requireField(&v, "sessionId", p.SessionID)
	requirePositive(&v, "baseRevision", p.BaseRevision)
	requirePositive(&v, "revision", p.Revision)
	if p.Revision != p.BaseRevision+1 {
		v.add("revision", fmt.Sprintf("must be baseRevision+1 (got %d for baseRevision %d)", p.Revision, p.BaseRevision))
	}
	v.absorb("patch", p.Patch.Validate())
	return v.err()
}

// UIArtifactClosed is the payload of genui.artifact.closed: the artifact named
// by ArtifactID must be dropped by every client holding it. Reason is an
// optional human-readable explanation such as "session_ended" or "expired".
type UIArtifactClosed struct {
	ArtifactID string `json:"artifactId"`
	SessionID  string `json:"sessionId"`
	Reason     string `json:"reason,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (c UIArtifactClosed) Validate() error {
	var v ValidationError
	requireField(&v, "artifactId", c.ArtifactID)
	requireField(&v, "sessionId", c.SessionID)
	if err := strictTextError(c.Reason); err != nil {
		v.add("reason", err.Error())
	}
	return v.err()
}

// UIActionResolved is the payload of genui.action.resolved: the terminal
// outcome of the UIActionEvent whose RequestID it carries. Revision is the
// artifact revision the resolution produced and stays zero when resolving the
// action did not change the artifact.
type UIActionResolved struct {
	RequestID  string            `json:"requestId"`
	ArtifactID string            `json:"artifactId"`
	NodeID     string            `json:"nodeId"`
	ActionID   string            `json:"actionId"`
	Status     UIActionAckStatus `json:"status"`
	Revision   int               `json:"revision,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field. NodeID
// follows the same rules as a tree node id: a required, bounded, plain text
// handle without surrounding whitespace.
func (r UIActionResolved) Validate() error {
	var v ValidationError
	requireField(&v, "requestId", r.RequestID)
	requireField(&v, "artifactId", r.ArtifactID)
	if err := nodeIDError(r.NodeID); err != nil {
		v.add("nodeId", err.Error())
	}
	requireField(&v, "actionId", r.ActionID)
	uiActionAckStatuses.collect(&v, "status", r.Status)
	requireNonNegative(&v, "revision", r.Revision)
	return v.err()
}

// GenUI RPC method names shared by the honeycombd gateway, the desktop
// daemonlink client and the mobile remote client.
const (
	// GenUIMethodSnapshot returns a GenUISnapshot carrying the boot id, the
	// last sequence number the host emitted and every live artifact. It takes
	// a GenUISnapshotRequest.
	GenUIMethodSnapshot = "genui.snapshot"
	// GenUIMethodDispatchAction carries a UIActionEvent and returns the
	// UIActionAck for it; the two types are used directly, so the method needs
	// no wrapper of its own.
	GenUIMethodDispatchAction = "genui.dispatchAction"
	// GenUIMethodCloseSurface carries a GenUICloseSurfaceRequest and returns
	// the GenUICloseSurfaceResult for it.
	GenUIMethodCloseSurface = "genui.closeSurface"
)

// GenUISnapshotRequest is the parameter of genui.snapshot. Both filters are
// optional: an empty ProjectID and an empty SessionID request every live
// artifact of the host.
type GenUISnapshotRequest struct {
	ProjectID string `json:"projectId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (r GenUISnapshotRequest) Validate() error {
	var v ValidationError
	if err := strictTextError(r.ProjectID); err != nil {
		v.add("projectId", err.Error())
	}
	if err := strictTextError(r.SessionID); err != nil {
		v.add("sessionId", err.Error())
	}
	return v.err()
}

// GenUISnapshot is the result of genui.snapshot: the complete set of artifacts
// a client should hold after the call, tagged with the host boot id and the
// last event sequence number the host had emitted when the snapshot was taken.
//
// Events the client already saw before the snapshot may be replayed after it;
// event sequence numbers are not comparable across host boots. ShouldResetEventCursor
// decides whether the cursor must be rewound, and lastSeq is the cursor to
// resume from.
type GenUISnapshot struct {
	BootID    string       `json:"bootId"`
	LastSeq   int64        `json:"lastSeq"`
	Artifacts []UIArtifact `json:"artifacts,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field. Artifact
// ids must be unique, because the snapshot is the whole set of artifacts a
// client holds.
func (s GenUISnapshot) Validate() error {
	var v ValidationError
	requireField(&v, "bootId", s.BootID)
	requireNonNegative(&v, "lastSeq", s.LastSeq)
	seen := make(map[string]int, len(s.Artifacts))
	for i, artifact := range s.Artifacts {
		v.absorb(fmt.Sprintf("artifacts[%d]", i), artifact.Validate())
		id := strings.TrimSpace(artifact.ID)
		if id == "" {
			continue
		}
		if first, taken := seen[id]; taken {
			v.add(fmt.Sprintf("artifacts[%d].id", i),
				fmt.Sprintf("duplicates the artifact id of artifacts[%d] (got %q)", first, id))
			continue
		}
		seen[id] = i
	}
	return v.err()
}

// GenUICloseSurfaceRequest is the parameter of genui.closeSurface: the caller
// asks the host to retire one artifact, for example because the user dismissed
// the surface it is rendered into.
type GenUICloseSurfaceRequest struct {
	ArtifactID string `json:"artifactId"`
}

// Validate returns a *ValidationError describing every invalid field.
func (r GenUICloseSurfaceRequest) Validate() error {
	var v ValidationError
	requireField(&v, "artifactId", r.ArtifactID)
	return v.err()
}

// GenUICloseSurfaceResult is the result of genui.closeSurface. Closed is true
// when the host retired the artifact and false when there was nothing left to
// close, for example because an earlier close or TTL expiry already removed
// it; a bool has no invalid value, so the result carries no Validate method.
type GenUICloseSurfaceResult struct {
	Closed bool `json:"closed"`
}

// ShouldResetEventCursor reports whether a client must rewind its event cursor
// because the host it talks to is not the host the cursor was built against.
// It returns true only when both boot ids are known and differ; an unknown
// boot id on either side means there is no evidence of a restart, so the cursor
// is kept.
//
// When it returns true the client sets its last sequence number to zero and
// calls genui.snapshot again, because sequence numbers restart on every host
// boot and a cursor from the previous boot would silently skip or replay
// events.
func ShouldResetEventCursor(knownBootID, observedBootID string) bool {
	if knownBootID == "" || observedBootID == "" {
		return false
	}
	return knownBootID != observedBootID
}
