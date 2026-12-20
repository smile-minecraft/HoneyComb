package genui

import "errors"

// ErrSessionIDInvalid reports a session id that is empty or longer than
// MaxSessionIDLength.
var ErrSessionIDInvalid = errors.New("genui: invalid session id")

// ErrActorRequired reports a HandleAction call that carried no trusted actor.
var ErrActorRequired = errors.New("genui: the handle action call requires the authenticated actor")

// ErrValuesTooLarge reports a UIActionEvent whose values exceed
// MaxActionValuesBytes.
var ErrValuesTooLarge = errors.New("genui: action values exceed the size limit")

// ErrRequestIDInvalid reports a requestId that is longer than
// MaxRequestIDLength.
var ErrRequestIDInvalid = errors.New("genui: invalid request id")

// ErrTTLTooLong reports an ephemeral surface whose ttlSeconds exceeds
// MaxEphemeralTTL.
var ErrTTLTooLong = errors.New("genui: the ephemeral ttl is longer than the limit")

// ErrSessionArtifactLimit reports a render of a new artifact id in a session
// that already holds MaxSessionArtifacts non-ephemeral artifacts.
var ErrSessionArtifactLimit = errors.New("genui: the session holds too many artifacts")

// ErrArtifactNotFound reports that no open artifact carries the requested id.
var ErrArtifactNotFound = errors.New("genui: artifact not found")

// ErrArtifactConflict reports that an artifact id is already filed under a
// different session, which the runtime never allows.
var ErrArtifactConflict = errors.New("genui: artifact belongs to another session")

// ErrSessionMismatch reports that the caller named a session that does not own
// the artifact it addressed.
var ErrSessionMismatch = errors.New("genui: session mismatch")

// ErrRevisionConflict reports that a patch was computed against a revision
// that is no longer current. Nothing is applied.
var ErrRevisionConflict = errors.New("genui: artifact revision conflict")

// ErrInvalidArtifact reports an artifact that failed pkg/protocol validation or
// the host action-binding rules.
var ErrInvalidArtifact = errors.New("genui: invalid artifact")

// ErrInvalidPatch reports a UIPatch that could not be applied atomically.
var ErrInvalidPatch = errors.New("genui: invalid ui patch")

// ErrTTLRequired reports an ephemeral surface rendered without ttlSeconds.
var ErrTTLRequired = errors.New("genui: an ephemeral surface requires a positive ttlSeconds")

// ErrForgedApproval reports an agent-authored tree that tries to set an
// approval status directly. Only the HandleAction decision path may do that.
var ErrForgedApproval = errors.New("genui: approval status can only be changed by a handled action")

// ErrActionUnbound reports a tree action id that is not listed in the
// artifact's ResolvedActions.
var ErrActionUnbound = errors.New("genui: tree action id is missing from resolvedActions")

// ErrActionTargetMismatch reports an event whose Target disagrees with the
// ResolvedAction it names.
var ErrActionTargetMismatch = errors.New("genui: action target does not match the resolved action")

// ErrActionNodeMismatch reports an event whose node does not expose the
// action id it names.
var ErrActionNodeMismatch = errors.New("genui: the node does not expose the named action")

// ErrArtifactStoreRequired reports a Runtime constructed without a store.
var ErrArtifactStoreRequired = errors.New("genui: an artifact store is required")
