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
//     decision so a single-decision control cannot be decided twice.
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
// Authorization (which run role may present which surface) and delivery of the
// resolved action to its target live outside this package: the capbroker
// firewall enforces the role matrix and T2B implements ActionRouter.
package genui
