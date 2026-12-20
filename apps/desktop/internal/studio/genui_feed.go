package studio

import (
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiActionLimit bounds how many action request ids the feed remembers. The
// records are answers the host already gave, so the oldest is evicted first: a
// snapshot or a boot change empties the whole map, and no card may depend on an
// outcome the window has forgotten.
const genuiActionLimit = 256

// genuiFeed is the window's GenUI artifact store: the artifacts the daemon
// published, keyed by artifact id, kept in publication order, plus what the
// window remembers of the actions it dispatched.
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
//
// Every stream event carries the boot id of the host process that emitted it.
// Revision and sequence numbers only mean something inside one boot, so the
// feed refuses the events of any other boot: what it holds came from the boot
// it names, and only a snapshot can bring a new boot's artifacts in.
type genuiFeed struct {
	mu        sync.Mutex
	artifacts map[string]protocol.UIArtifact
	// order keeps the publication order of the artifacts the feed holds, so the
	// stream and the deck render a snapshot in the order the host produced it.
	order []string
	// actions keeps what the window knows of every action request id: the card
	// and the approval a request the window raised belonged to, and the outcome
	// the host answered with. A late genui.action.resolved or a repeated ack
	// reads the same answer.
	actions map[string]*genuiActionRecord
	// actionOrder keeps the request ids in the order they were first seen, so
	// the oldest record is dropped once the map is full.
	actionOrder []string
	// lastLines keeps the newest outcome the host answered per artifact id, so
	// an overlay that dispatched an action reports the result beside the card
	// it came from without keeping a second record of the round trip.
	lastLines map[string]string
	// deckClaims records the artifact ids whose surface the deck took over from
	// the feed: an ephemeral surface the deck opened, or a compact card the deck
	// follows. A claim outlives a surface the user closed, so the next revision
	// the host streams does not reopen a surface the user shut, and it ends when
	// the feed stops serving the artifact.
	deckClaims map[string]bool
	// bootID and lastSeq are the host cursor the held artifacts are consistent
	// with: the boot that produced them and the last event sequence applied.
	bootID  string
	lastSeq int64
	// retired marks the held artifacts as belonging to a host boot that is
	// gone. Until a snapshot of the new boot lands the feed accepts neither an
	// upsert nor a patch: a revision of the old boot means nothing next to a
	// card of the new one.
	retired bool
	// snapshots counts the full snapshots applied, and resyncs the pulls the
	// feed asked for because a patch no longer lined up with a revision.
	snapshots int
	resyncs   int
}

// genuiActionRecord is what the window remembers of one action request id: the
// card and the approval the window raised it against, when it raised it, and
// the outcome the host answered with.
type genuiActionRecord struct {
	dispatched bool
	artifactID string
	approvalID string
	resolved   protocol.UIActionResolved
	answered   bool
}

// newGenUIFeed makes an empty artifact store.
func newGenUIFeed() *genuiFeed {
	return &genuiFeed{
		artifacts: map[string]protocol.UIArtifact{},
		actions:   map[string]*genuiActionRecord{},
	}
}

// ApplySnapshot replaces the whole set of held artifacts with the snapshot, and
// reports whether it was applied, whether it was behind the stream, and which
// artifacts the host no longer serves.
//
// An artifact the snapshot does not list is gone: the snapshot is the complete
// set the host serves, so a card the user still sees must have come from it.
//
// A snapshot whose LastSeq is older than the event sequence the window already
// applied on the same boot is refused: the stream has overtaken it, so applying
// it would drop the cards the stream added since and rewind the ones it
// patched. The window asks for a fresh snapshot instead, and the answer to the
// request it already has is the one that lands.
func (f *genuiFeed) ApplySnapshot(snapshot protocol.GenUISnapshot) (applied, stale bool, dropped []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.retired && snapshot.BootID == f.bootID && snapshot.LastSeq < f.lastSeq {
		return false, true, nil
	}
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
	for _, id := range f.order {
		if _, kept := artifacts[id]; !kept {
			dropped = append(dropped, id)
		}
	}
	f.artifacts = artifacts
	f.order = order
	// The snapshot is the whole truth of its boot: the outcomes the window
	// remembered answer requests the host has already settled, so they go with
	// the artifacts they described.
	f.actions = map[string]*genuiActionRecord{}
	f.actionOrder = nil
	f.lastLines = nil
	if snapshot.BootID != f.bootID || f.retired {
		// A new boot is a new host process: its sequence numbers start over,
		// so the snapshot's cursor replaces the one the old boot left behind.
		f.bootID = snapshot.BootID
		f.lastSeq = snapshot.LastSeq
		f.retired = false
	} else if snapshot.LastSeq > f.lastSeq {
		f.lastSeq = snapshot.LastSeq
	}
	f.snapshots++
	return true, false, dropped
}

// Upsert installs the newest revision of one artifact the stream delivered on
// boot bootID and reports whether the held state changed.
//
// An event of another boot is refused, and so is any event while the boot the
// feed was told is dead has no snapshot yet: the revision numbers of a host
// process that is gone say nothing about the cards the window holds. A revision
// older than the one already held is a replay and is ignored, so a stream that
// redelivers events never rewinds a card.
func (f *genuiFeed) Upsert(bootID string, artifact protocol.UIArtifact) bool {
	if artifact.ID == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.retired || !f.bootOK(bootID) {
		return false
	}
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

// bootOK reports whether an event stamped with bootID belongs to the host boot
// the feed holds. An event without a boot id comes from a host that does not
// stamp them, and a feed that has never applied a snapshot holds nothing a boot
// could contradict, so both are accepted.
func (f *genuiFeed) bootOK(bootID string) bool {
	return bootID == "" || f.bootID == "" || bootID == f.bootID
}

// ApplyPatch folds one genui.artifact.patched event of boot bootID into the held
// artifact and reports whether the tree changed and whether the feed lost the
// revision the patch was built against.
//
// A patch applies only on top of the revision it names. When the held revision
// is ahead of the patch, the event is a replay of something already applied;
// when it is not the base revision at all, or when the patch itself no longer
// applies to the tree, the window has lost events and must pull a snapshot
// again instead of guessing.
func (f *genuiFeed) ApplyPatch(bootID string, patched protocol.UIArtifactPatched) (applied bool, needSnapshot bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.retired {
		// The boot these revisions belong to is gone: the snapshot the cursor
		// reset asked for is the only state the window can still apply.
		return false, true
	}
	if !f.bootOK(bootID) {
		// A patch of another boot is the replay of a host process that is gone.
		// It says nothing about the held card, and the snapshot of this boot
		// already settles it.
		return false, false
	}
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

// Close drops one artifact the host retired on boot bootID and reports whether
// it was held. The event is the host retiring a surface, so the card leaves the
// stream even when no snapshot follows it.
func (f *genuiFeed) Close(bootID, artifactID string) bool {
	if artifactID == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.retired || !f.bootOK(bootID) {
		return false
	}
	if _, held := f.artifacts[artifactID]; !held {
		return false
	}
	delete(f.artifacts, artifactID)
	delete(f.lastLines, artifactID)
	for i, id := range f.order {
		if id == artifactID {
			f.order = append(f.order[:i], f.order[i+1:]...)
			break
		}
	}
	return true
}

// NoteDispatch records an action the window itself raised, so a later answer
// can be traced back to the card it came from and the approval it decides.
func (f *genuiFeed) NoteDispatch(requestID, artifactID, approvalID string) {
	if requestID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.action(requestID)
	record.dispatched = true
	record.artifactID = artifactID
	record.approvalID = approvalID
}

// Resolve records the terminal outcome of one dispatched action.
func (f *genuiFeed) Resolve(resolved protocol.UIActionResolved) {
	if resolved.RequestID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.action(resolved.RequestID)
	record.resolved = resolved
	record.answered = true
	artifactID := record.artifactID
	if artifactID == "" {
		artifactID = resolved.ArtifactID
	}
	if artifactID == "" {
		return
	}
	status := strings.TrimSpace(string(resolved.Status))
	if status == "" {
		return
	}
	if f.lastLines == nil {
		f.lastLines = map[string]string{}
	}
	f.lastLines[artifactID] = status
}

// ClaimDeckArtifact records that the deck hosts the surface of one feed
// artifact, so later revisions of it reach the deck and a surface the user
// closed stays closed until the feed drops the artifact.
func (f *genuiFeed) ClaimDeckArtifact(artifactID string) {
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deckClaims == nil {
		f.deckClaims = map[string]bool{}
	}
	f.deckClaims[artifactID] = true
}

// DeckClaimed reports whether the deck hosts, or hosted, the surface of one
// feed artifact.
func (f *genuiFeed) DeckClaimed(artifactID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deckClaims[strings.TrimSpace(artifactID)]
}

// DropDeckClaim forgets the deck claim of one artifact, once the feed stopped
// serving it and the deck let its host go.
func (f *genuiFeed) DropDeckClaim(artifactID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.deckClaims, strings.TrimSpace(artifactID))
}

// DeckClaims returns the artifact ids the deck claimed, in sorted order so the
// reconciler walks them the same way every time.
func (f *genuiFeed) DeckClaims() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.deckClaims))
	for id := range f.deckClaims {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// LastActionLine returns the newest outcome the host answered for the actions
// of one artifact, so an overlay can report the round trip beside the card it
// dispatched from.
func (f *genuiFeed) LastActionLine(artifactID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastLines[artifactID]
}

// Resolved returns the outcome already recorded for one action request id.
func (f *genuiFeed) Resolved(requestID string) (protocol.UIActionResolved, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, ok := f.actions[requestID]
	if !ok || !record.answered {
		return protocol.UIActionResolved{}, false
	}
	return record.resolved, true
}

// DispatchedAction reports the card and the approval one request id the window
// raised belonged to, which is what turns a genui.action.resolved into the
// decision it has to clear.
func (f *genuiFeed) DispatchedAction(requestID string) (artifactID, approvalID string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, found := f.actions[requestID]
	if !found || !record.dispatched {
		return "", "", false
	}
	return record.artifactID, record.approvalID, true
}

// action returns the record of one request id, making it, and dropping the
// oldest record once the map is full.
func (f *genuiFeed) action(requestID string) *genuiActionRecord {
	if f.actions == nil {
		f.actions = map[string]*genuiActionRecord{}
	}
	if record, ok := f.actions[requestID]; ok {
		return record
	}
	for len(f.actionOrder) >= genuiActionLimit {
		delete(f.actions, f.actionOrder[0])
		f.actionOrder = f.actionOrder[1:]
	}
	record := &genuiActionRecord{}
	f.actions[requestID] = record
	f.actionOrder = append(f.actionOrder, requestID)
	return record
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

// SurfaceOfKind returns the held artifacts of one non-inline surface kind that
// belong to one work item, in publication order. An artifact belongs to the
// item its WorkID names; an empty work id matches nothing, so an artifact that
// names no work item never attaches itself to every tile of the map.
func (f *genuiFeed) SurfaceOfKind(kind protocol.UISurfaceKind, workID string) []protocol.UIArtifact {
	workID = strings.TrimSpace(workID)
	if kind == "" || kind == protocol.UISurfaceInline || workID == "" {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]protocol.UIArtifact, 0, len(f.order))
	for _, id := range f.order {
		artifact, held := f.artifacts[id]
		if !held || artifact.SurfaceKind != kind || strings.TrimSpace(artifact.WorkID) != workID {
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

// AdvanceCursor records the newest event sequence the window applied. An event
// of another boot contributes nothing to this boot's cursor, and neither does
// one that arrives while the boot it belongs to is retired.
func (f *genuiFeed) AdvanceCursor(bootID string, seq int64) {
	if seq <= 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.retired || !f.bootOK(bootID) {
		return
	}
	if seq > f.lastSeq {
		f.lastSeq = seq
	}
}

// InvalidateBoot marks every held artifact as belonging to a host boot that is
// gone, as a cursor reset reports. The artifacts stay on screen and stay
// untouched until the snapshot of the new boot replaces them: a revision number
// of the old boot means nothing next to a card of the new one.
func (f *genuiFeed) InvalidateBoot(bootID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired = true
	if bootID != "" {
		f.bootID = bootID
	}
	f.lastSeq = 0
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
