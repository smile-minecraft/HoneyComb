package studio

import (
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiFeed is the window's GenUI artifact store: the artifacts the daemon
// published, keyed by artifact id, kept in publication order, plus the
// terminal outcome of the actions the window dispatched.
//
// The feed is pure state. It performs no I/O and knows nothing about the
// renderer, so the whole stream protocol (snapshot, upsert, patch, close,
// resolve) is testable without a daemon and without a window. genui_feed_live.go
// is what feeds it from the daemonlink stream, and conversation_view.go reads
// the inline artifacts out of it.
//
// Which surface an artifact belongs to is decided by its SurfaceKind: inline
// artifacts render inside the conversation stream, every other kind stays in
// the feed for the deck to claim. The feed never renders a deck surface itself.
type genuiFeed struct {
	mu        sync.Mutex
	artifacts map[string]protocol.UIArtifact
	// order keeps the publication order of the artifacts the feed holds, so the
	// stream and the deck render a snapshot in the order the host produced it.
	order []string
	// resolved keeps the latest outcome of every action request id the window
	// dispatched, so a late genui.action.resolved or a repeated ack reads the
	// same answer.
	resolved map[string]protocol.UIActionResolved
	// bootID and lastSeq are the host cursor the held artifacts are consistent
	// with: the boot that produced them and the last event sequence applied.
	bootID  string
	lastSeq int64
	// snapshots counts the full snapshots applied, and resyncs the pulls the
	// feed asked for because a patch no longer lined up with a revision.
	snapshots int
	resyncs   int
}

// newGenUIFeed makes an empty artifact store.
func newGenUIFeed() *genuiFeed {
	return &genuiFeed{
		artifacts: map[string]protocol.UIArtifact{},
		resolved:  map[string]protocol.UIActionResolved{},
	}
}

// ApplySnapshot replaces the whole set of held artifacts with the snapshot.
// An artifact the snapshot does not list is gone: the snapshot is the complete
// set the host serves, so a card the user still sees must have come from it.
func (f *genuiFeed) ApplySnapshot(snapshot protocol.GenUISnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	artifacts := make(map[string]protocol.UIArtifact, len(snapshot.Artifacts))
	order := make([]string, 0, len(snapshot.Artifacts))
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID == "" {
			continue
		}
		if _, taken := artifacts[artifact.ID]; taken {
			continue
		}
		artifacts[artifact.ID] = cloneGenUIArtifact(artifact)
		order = append(order, artifact.ID)
	}
	f.artifacts = artifacts
	f.order = order
	if snapshot.BootID != f.bootID {
		// A new boot is a new host process: its sequence numbers start over,
		// so the snapshot's cursor replaces the one the old boot left behind.
		f.bootID = snapshot.BootID
		f.lastSeq = snapshot.LastSeq
	} else if snapshot.LastSeq > f.lastSeq {
		f.lastSeq = snapshot.LastSeq
	}
	f.snapshots++
}

// Upsert installs the newest revision of one artifact and reports whether the
// held state changed. A revision older than the one already held is a replay
// and is ignored, so a stream that redelivers events never rewinds a card.
func (f *genuiFeed) Upsert(artifact protocol.UIArtifact) bool {
	if artifact.ID == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	current, held := f.artifacts[artifact.ID]
	if held && artifact.Revision < current.Revision {
		return false
	}
	f.artifacts[artifact.ID] = cloneGenUIArtifact(artifact)
	if !held {
		f.order = append(f.order, artifact.ID)
	}
	return true
}

// ApplyPatch folds one genui.artifact.patched event into the held artifact and
// reports whether the tree changed and whether the feed lost the revision the
// patch was built against.
//
// A patch applies only on top of the revision it names. When the held revision
// is ahead of the patch, the event is a replay of something already applied;
// when it is not the base revision at all, or when the patch itself no longer
// applies to the tree, the window has lost events and must pull a snapshot
// again instead of guessing.
func (f *genuiFeed) ApplyPatch(patched protocol.UIArtifactPatched) (applied bool, needSnapshot bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	current, held := f.artifacts[patched.ArtifactID]
	if !held {
		// A patch never creates an artifact, so an unknown id means the window
		// missed the upsert that opened it.
		return false, true
	}
	if patched.BaseRevision != current.Revision {
		if patched.Revision <= current.Revision {
			return false, false
		}
		return false, true
	}
	tree, err := protocol.ApplyUIPatch(current.Tree, patched.Patch)
	if err != nil {
		// The host built this patch against a tree the window no longer has;
		// the snapshot is the only state the two can agree on again.
		return false, true
	}
	current.Tree = tree
	current.Revision = patched.Revision
	f.artifacts[patched.ArtifactID] = current
	return true, false
}

// Close drops one artifact and reports whether it was held. The event is the
// host retiring a surface, so the card leaves the stream even when no
// snapshot follows it.
func (f *genuiFeed) Close(artifactID string) bool {
	if artifactID == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, held := f.artifacts[artifactID]; !held {
		return false
	}
	delete(f.artifacts, artifactID)
	for i, id := range f.order {
		if id == artifactID {
			f.order = append(f.order[:i], f.order[i+1:]...)
			break
		}
	}
	return true
}

// Resolve records the terminal outcome of one dispatched action.
func (f *genuiFeed) Resolve(resolved protocol.UIActionResolved) {
	if resolved.RequestID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resolved == nil {
		f.resolved = map[string]protocol.UIActionResolved{}
	}
	f.resolved[resolved.RequestID] = resolved
}

// Resolved returns the outcome already recorded for one action request id.
func (f *genuiFeed) Resolved(requestID string) (protocol.UIActionResolved, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resolved, ok := f.resolved[requestID]
	return resolved, ok
}

// Artifact returns one held artifact.
func (f *genuiFeed) Artifact(artifactID string) (protocol.UIArtifact, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	artifact, ok := f.artifacts[artifactID]
	if !ok {
		return protocol.UIArtifact{}, false
	}
	return cloneGenUIArtifact(artifact), true
}

// Artifacts returns every held artifact in publication order.
func (f *genuiFeed) Artifacts() []protocol.UIArtifact { return f.artifactsOf("", "") }

// Inline returns the inline artifacts of one session in publication order. An
// empty session id returns the inline artifacts of every session.
func (f *genuiFeed) Inline(sessionID string) []protocol.UIArtifact {
	return f.artifactsOf(protocol.UISurfaceInline, sessionID)
}

// Surfaces returns every artifact that is not inline: the ephemeral surfaces,
// the hex popovers, the board inspectors, the spot widgets and the
// notification actions the deck claims. The conversation stream never renders
// them, so they stay in the feed until the deck asks for them.
func (f *genuiFeed) Surfaces() []protocol.UIArtifact {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]protocol.UIArtifact, 0, len(f.order))
	for _, id := range f.order {
		artifact, held := f.artifacts[id]
		if !held || artifact.SurfaceKind == protocol.UISurfaceInline {
			continue
		}
		out = append(out, cloneGenUIArtifact(artifact))
	}
	return out
}

// artifactsOf returns the held artifacts of one surface kind and session. An
// empty kind or session matches every value, so Artifacts is the call with
// both empty.
func (f *genuiFeed) artifactsOf(kind protocol.UISurfaceKind, sessionID string) []protocol.UIArtifact {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]protocol.UIArtifact, 0, len(f.order))
	for _, id := range f.order {
		artifact, held := f.artifacts[id]
		if !held {
			continue
		}
		if kind != "" && artifact.SurfaceKind != kind {
			continue
		}
		if sessionID != "" && artifact.SessionID != sessionID {
			continue
		}
		out = append(out, cloneGenUIArtifact(artifact))
	}
	return out
}

// Cursor returns the host boot id and the last event sequence the held
// artifacts are consistent with, which is where a resubscribe resumes.
func (f *genuiFeed) Cursor() (bootID string, lastSeq int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bootID, f.lastSeq
}

// AdvanceCursor records the newest event sequence the window applied.
func (f *genuiFeed) AdvanceCursor(seq int64) {
	if seq <= 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if seq > f.lastSeq {
		f.lastSeq = seq
	}
}

// NoteResync counts a snapshot pull the feed asked for because a patch no
// longer lined up with the held revision.
func (f *genuiFeed) NoteResync() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resyncs++
}

// Stats reports how many snapshots the feed applied and how many resyncs it
// asked for, so a test can assert the recovery path ran.
func (f *genuiFeed) Stats() (snapshots, resyncs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshots, f.resyncs
}

// Len returns how many artifacts the feed holds.
func (f *genuiFeed) Len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.artifacts)
}

// cloneGenUIArtifact copies an artifact so a caller can never mutate the state
// the feed holds through a tree the two share.
func cloneGenUIArtifact(artifact protocol.UIArtifact) protocol.UIArtifact {
	out := artifact
	if len(artifact.ResolvedActions) > 0 {
		out.ResolvedActions = append([]protocol.UIResolvedAction(nil), artifact.ResolvedActions...)
	}
	out.Tree = cloneGenUINode(artifact.Tree)
	return out
}

// cloneGenUINode copies one declarative node and its children, including the
// props blob, which is a byte slice the host and the feed would otherwise share.
func cloneGenUINode(node protocol.DeclarativeUINode) protocol.DeclarativeUINode {
	out := node
	if len(node.Props) > 0 {
		out.Props = append([]byte(nil), node.Props...)
	}
	if len(node.Children) > 0 {
		out.Children = make([]protocol.DeclarativeUINode, len(node.Children))
		for i, child := range node.Children {
			out.Children[i] = cloneGenUINode(child)
		}
	}
	return out
}
