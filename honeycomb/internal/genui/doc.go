// Package genui owns the HoneyComb GenUI runtime: the host-side state machine
// that turns agent-authored UI artifacts into validated, revisioned,
// session-scoped presentation state and publishes GenUI transport events for
// the gateway to fan out.
//
// The package is pure Go with no cgo. It depends only on the standard library
// and pkg/protocol, so honeycomb, hivework and workbee stay free of UI code.
//
// Runtime responsibilities:
//
//   - Render creates or replaces a whole artifact and bumps its revision.
//   - Patch applies one atomic pkg/protocol UIPatch against an exact base
//     revision; a stale base revision is an explicit error and nothing changes.
//   - Close retires an artifact. Ephemeral surfaces are also retired when their
//     TTL elapses or when a session exceeds its LRU cap.
//   - HandleAction validates a UIActionEvent against the stored tree, enforces
//     requestId idempotency, drives the injected ActionRouter and records the
//     decision so a single-decision control cannot be decided twice. The actor
//     is always the value the trusted transport layer passes in, never the one
//     the event claims; the gateway must hand over the actor of the verified
//     connection. Before the ActionRouter runs, the host persists an in-flight
//     placeholder under the requestId (status "queued"); a retry that meets it -
//     in the same process or after a restart - replays that ack and never
//     delivers the action twice. A router failure is settled as the final
//     "error" ack of the requestId, so the client retries under a new one.
//   - Snapshot returns the artifacts a client should hold, tagged with BootID
//     and the last emitted event sequence number.
//
// The Runtime is also the Host that pkg/protocol.UIArtifact.Validate documents:
// every action id a tree node exposes must be listed in the artifact's
// ResolvedActions, and the action's Target must match the ResolvedAction the
// event names.
//
// Persistence is owned by an ArtifactStore. The default FileStore writes one
// JSON document per session id through temp-file-plus-rename so a daemon
// restart loses neither artifacts nor the requestId idempotency records.
// RequestIds are keyed by the pair (sessionId, requestId), capped per session
// and expired by TTL, and only the closed-artifact cold path ever looks at more
// than the session the event names. An approvalId the session has decided is
// recorded once and for all: no later render or patch may reopen it, whatever
// node id it is rendered under.
//
// Limits: a session id is refused above MaxSessionIDLength bytes, and the
// values of one UIActionEvent above MaxActionValuesBytes.
// Authorization (which run role may present which surface) and delivery of the
// resolved action to its target live outside this package: the capbroker
// firewall enforces the role matrix and T2B implements ActionRouter.
package genui
