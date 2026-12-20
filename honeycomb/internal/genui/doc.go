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
//
//   - Patch applies one atomic pkg/protocol UIPatch against an exact base
//     revision; a stale base revision is an explicit error and nothing changes.
//
//   - Close retires an artifact. Ephemeral surfaces are also retired when their
//     TTL elapses or when a session exceeds its LRU cap.
//
//   - HandleAction validates a UIActionEvent against the stored tree, enforces
//     requestId idempotency, drives the injected ActionRouter and records the
//     decision so a single-decision control cannot be decided twice. A decision
//     the router answers queued stays pending until SettleAction reports it. The actor
//     is always the value the trusted transport layer passes in, never the one
//     the event claims; the gateway must hand over the actor of the verified
//     connection. Before the ActionRouter runs, the host persists an in-flight
//     placeholder under the requestId (status "queued"); a retry that meets it -
//     in the same process or after a restart - replays that ack and never
//     delivers the action twice. A placeholder that outlives
//     DefaultPendingRequestTTL is settled as an "error" ack instead of blocking
//     its requestId for ever. A router failure is settled as the final "error"
//     ack of the requestId, so the client retries under a new one.
//
//     An approval is decided once per approvalId, not per node id: the session
//     records every approvalId it decided, so a card re-rendered under another
//     node id - or under the same node id with a new approvalId - behaves
//     accordingly. A single-use form ({"singleUse": true}) is decided once per
//     form identity: its node id, plus the optional formId prop, so a tree that
//     replaces the form content with a new formId starts a fresh form.
//
//     A queued approval decision is held, not decided: while the ActionRouter
//     answers "queued" the card keeps its pending status and its revision, the
//     approvalId is locked against a second decision (which is answered
//     "already_resolved"), and the pending decision is persisted with the
//     session. Only the terminal outcome the router reports back through
//     SettleAction settles it, and that outcome names both the session and the
//     requestId: the idempotency key of a decision is the pair, so two sessions
//     that use the same requestId settle independently. "delivered" writes the
//     decided status into the card only while the node still carries the
//     approvalId the decision was made on - a patch that replaced the card in
//     the meantime leaves the replacement pending - then bumps the revision and
//     marks the approvalId decided; "denied" or "error" withdraws the decision
//     so the card can be decided again under a new requestId. A pending decision
//     a later boot finds in its store belongs to the worker of the boot that
//     queued it, so loading the session withdraws it, publishes the error
//     resolution and reports it to the host with a reason that says the outcome
//     is unknown, because the supervisor may already have applied it.
//
//     A decided form identity is remembered by the artifact, not by its tree:
//     it stays decided for the life of the artifact even when a render stops
//     carrying the form, so a form that comes back - or a client resending the
//     old formId under a new requestId - is still answered "already_resolved"
//     instead of routing a second submission. The remembered identities are
//     bounded by MaxResolvedFormKeys, oldest first.
//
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
// restart loses neither artifacts nor the requestId idempotency records, plus a
// small ownership index (artifactId to sessionId) next to them.
//
// RequestIds are keyed by the pair (sessionId, requestId) and live in the
// session document. Deduplication therefore holds only inside the retention
// window: a record is capped per session (DefaultMaxProcessedRequests) and
// expires after DefaultProcessedRequestTTL. A request that is re-sent after its
// record was dropped is routed again, which is harmless for a single-decision
// control (the decision is recorded separately by approvalId or form identity
// and answers "already_resolved") but can repeat the work of an ordinary
// action. Clients that need exactly-once behaviour for such an action must
// keep their own record and not re-send it outside the window.
//
// The ownership index is what keeps a lookup inside one session: a request
// naming only an artifact id reaches the session that owns it and reads no
// other session document. That holds for a closed artifact too - the index
// keeps recently retired ids - so a late duplicate replays the ack its owner
// recorded and never another session's ack. An artifact id the index does not
// know answers "not open" without touching the store.
//
// The index is read once, at startup, and repaired there: an artifact id a
// session document holds while the index has no owner for it - the crash window
// between the session rename and the index rename - is filed back under the
// session that holds it, and the repaired index is persisted before the runtime
// answers its first request. A session document holding an artifact id the
// index files under another session keeps loading: that one artifact is skipped
// and recorded (Runtime.IndexConflicts) instead of failing the whole session or
// Snapshot, and Render consults the index first, so an artifact id can never
// gain a second owner.
//
// An approvalId the session has decided is recorded once and for all: no later
// render or patch may reopen it, whatever node id it is rendered under.
//
// Limits: a session id is refused above MaxSessionIDLength bytes, a requestId
// above MaxRequestIDLength bytes and the values of one UIActionEvent above
// MaxActionValuesBytes; an ephemeral surface may not ask for more than
// MaxEphemeralTTL, and a session may hold at most MaxSessionArtifacts
// non-ephemeral artifacts.
//
// Authorization (which run role may present which surface) and delivery of the
// resolved action to its target live outside this package: the capbroker
// firewall enforces the role matrix and T2B implements ActionRouter, whose
// RouteAction runs while the Runtime lock is held and must return promptly.
package genui
