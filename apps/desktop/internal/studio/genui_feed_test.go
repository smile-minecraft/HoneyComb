package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// feedArtifact builds a valid inline GenUI artifact of one revision, with a
// single badge node so a patch has a node to talk about.
func feedArtifact(t *testing.T, id string, kind protocol.UISurfaceKind, session string, revision int) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: kind,
		ProjectID:   "honeycomb",
		SessionID:   session,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Card " + id,
		Revision:    revision,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    id + "-root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{ID: id + "-badge", Type: protocol.UINodeBadge, Text: "Card " + id},
			},
		},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("test artifact %q is not valid: %v", id, err)
	}
	return artifact
}

// feedPatch builds the patch that moves one artifact to its next revision by
// renaming its badge.
func feedPatch(t *testing.T, artifact protocol.UIArtifact, text string) protocol.UIArtifactPatched {
	t.Helper()
	label := text
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    artifact.SessionID,
		BaseRevision: artifact.Revision,
		Revision:     artifact.Revision + 1,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: artifact.ID + "-badge",
			Text:   &label,
		}}},
	}
	if err := patched.Validate(); err != nil {
		t.Fatalf("test patch is not valid: %v", err)
	}
	return patched
}

func TestGenUIFeedAppliesTheTransportUpdates(t *testing.T) {
	feed := newGenUIFeed()
	plan := feedArtifact(t, "art-plan", protocol.UISurfaceInline, "studio-native", 1)
	decision := feedArtifact(t, "art-decision", protocol.UISurfaceInline, "studio-native", 1)

	// A snapshot is the whole set: everything it lists is held, in its order.
	feed.ApplySnapshot(protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   4,
		Artifacts: []protocol.UIArtifact{plan, decision},
	})
	if feed.Len() != 2 {
		t.Fatalf("feed holds %d artifacts after the snapshot, want 2", feed.Len())
	}
	held := feed.Artifacts()
	if len(held) != 2 || held[0].ID != "art-plan" || held[1].ID != "art-decision" {
		t.Fatalf("artifact order after the snapshot = %+v", held)
	}
	if boot, seq := feed.Cursor(); boot != "boot-1" || seq != 4 {
		t.Errorf("cursor = %q/%d, want boot-1/4", boot, seq)
	}

	// An upsert of a new artifact appends it at the tail.
	diff := feedArtifact(t, "art-diff", protocol.UISurfaceInline, "studio-native", 1)
	if !feed.Upsert(diff) {
		t.Fatal("Upsert reported no change for a new artifact")
	}
	if ids := feedIDs(feed.Artifacts()); ids != "art-plan,art-decision,art-diff" {
		t.Errorf("artifact order after the upsert = %q", ids)
	}

	// A patch rewrites the held tree and moves the revision on.
	applied, needSnapshot := feed.ApplyPatch(feedPatch(t, plan, "Plan, revised"))
	if !applied || needSnapshot {
		t.Fatalf("ApplyPatch = applied %v, needSnapshot %v", applied, needSnapshot)
	}
	patched, ok := feed.Artifact("art-plan")
	if !ok {
		t.Fatal("the patched artifact left the feed")
	}
	if patched.Revision != 2 {
		t.Errorf("revision after the patch = %d, want 2", patched.Revision)
	}
	if got := patched.Tree.Children[0].Text; got != "Plan, revised" {
		t.Errorf("patched badge text = %q", got)
	}
	if original := plan.Tree.Children[0].Text; original != "Card art-plan" {
		t.Errorf("the feed mutated the artifact it was handed: %q", original)
	}

	// A close drops the artifact, and the order closes up.
	if !feed.Close("art-decision") {
		t.Fatal("Close reported no change")
	}
	if feed.Close("art-decision") {
		t.Error("Close reported a change for the artifact it already dropped")
	}
	if ids := feedIDs(feed.Artifacts()); ids != "art-plan,art-diff" {
		t.Errorf("artifact order after the close = %q", ids)
	}
	if _, ok := feed.Artifact("art-decision"); ok {
		t.Error("the closed artifact is still held")
	}

	// A resolved action is remembered by its request id.
	feed.Resolve(protocol.UIActionResolved{
		RequestID:  "studio-1",
		ArtifactID: "art-plan",
		NodeID:     "art-plan-badge",
		ActionID:   "plan-choose",
		Status:     protocol.UIActionAckDelivered,
		Revision:   2,
	})
	resolved, ok := feed.Resolved("studio-1")
	if !ok || resolved.Status != protocol.UIActionAckDelivered || resolved.Revision != 2 {
		t.Errorf("resolved action = %+v, %v", resolved, ok)
	}
	if _, ok := feed.Resolved("studio-404"); ok {
		t.Error("Resolved reported an outcome for a request id that never ran")
	}
}

func TestGenUIFeedAsksForASnapshotWhenItLosesTheBaseRevision(t *testing.T) {
	feed := newGenUIFeed()
	plan := feedArtifact(t, "art-plan", protocol.UISurfaceInline, "studio-native", 1)
	feed.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: []protocol.UIArtifact{plan}})

	// A patch for an artifact the feed never saw means the upsert was missed.
	orphan := feedPatch(t, feedArtifact(t, "art-orphan", protocol.UISurfaceInline, "studio-native", 1), "Orphan")
	if applied, needSnapshot := feed.ApplyPatch(orphan); applied || !needSnapshot {
		t.Errorf("patch for an unknown artifact = applied %v, needSnapshot %v, want false/true", applied, needSnapshot)
	}

	// A patch built against a revision the feed never held is a gap.
	ahead := protocol.UIArtifactPatched{
		ArtifactID:   "art-plan",
		SessionID:    "studio-native",
		BaseRevision: 7,
		Revision:     8,
		Patch:        feedPatch(t, plan, "Too far ahead").Patch,
	}
	if applied, needSnapshot := feed.ApplyPatch(ahead); applied || !needSnapshot {
		t.Errorf("patch past the held revision = applied %v, needSnapshot %v, want false/true", applied, needSnapshot)
	}

	// A patch the tree no longer accepts is a gap too: the window cannot
	// reconstruct what it missed.
	ghost := "Ghost"
	broken := protocol.UIArtifactPatched{
		ArtifactID:   "art-plan",
		SessionID:    "studio-native",
		BaseRevision: 1,
		Revision:     2,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: "no-such-node",
			Text:   &ghost,
		}}},
	}
	if applied, needSnapshot := feed.ApplyPatch(broken); applied || !needSnapshot {
		t.Errorf("patch that does not apply = applied %v, needSnapshot %v, want false/true", applied, needSnapshot)
	}
	if held, _ := feed.Artifact("art-plan"); held.Revision != 1 {
		t.Errorf("a refused patch moved the revision to %d", held.Revision)
	}

	// A replay of something already applied is neither a change nor a gap.
	feed.ApplyPatch(feedPatch(t, plan, "First move"))
	replay := feedPatch(t, plan, "First move")
	if applied, needSnapshot := feed.ApplyPatch(replay); applied || needSnapshot {
		t.Errorf("replayed patch = applied %v, needSnapshot %v, want false/false", applied, needSnapshot)
	}
	// And an upsert that is behind the held revision never rewinds the card.
	if feed.Upsert(plan) {
		t.Error("Upsert accepted a revision older than the one it held")
	}
	if held, _ := feed.Artifact("art-plan"); held.Revision != 2 {
		t.Errorf("revision after the replayed upsert = %d, want 2", held.Revision)
	}
}

func TestGenUIFeedSplitsInlineCardsFromDeckSurfaces(t *testing.T) {
	feed := newGenUIFeed()
	inline := feedArtifact(t, "art-inline", protocol.UISurfaceInline, "studio-native", 1)
	other := feedArtifact(t, "art-other-session", protocol.UISurfaceInline, "hivework-events", 1)
	popover := feedArtifact(t, "art-popover", protocol.UISurfaceHexPopover, "studio-native", 1)
	ephemeral := feedArtifact(t, "art-ephemeral", protocol.UISurfaceEphemeralSurface, "studio-native", 1)
	feed.ApplySnapshot(protocol.GenUISnapshot{
		BootID:    "boot-1",
		LastSeq:   9,
		Artifacts: []protocol.UIArtifact{inline, other, popover, ephemeral},
	})

	if ids := feedIDs(feed.Inline("studio-native")); ids != "art-inline" {
		t.Errorf("inline cards of the session = %q, want art-inline", ids)
	}
	if ids := feedIDs(feed.Inline("hivework-events")); ids != "art-other-session" {
		t.Errorf("inline cards of the other session = %q", ids)
	}
	// The deck keeps the surfaces the conversation stream never renders.
	if ids := feedIDs(feed.Surfaces()); ids != "art-popover,art-ephemeral" {
		t.Errorf("deck surfaces = %q, want art-popover,art-ephemeral", ids)
	}
	// An empty session id is every session, which is what the deck asks for.
	if ids := feedIDs(feed.Inline("")); ids != "art-inline,art-other-session" {
		t.Errorf("inline cards of every session = %q", ids)
	}
}

func TestGenUIFeedSnapshotReplacesTheHeldSet(t *testing.T) {
	feed := newGenUIFeed()
	stale := feedArtifact(t, "art-stale", protocol.UISurfaceInline, "studio-native", 1)
	kept := feedArtifact(t, "art-kept", protocol.UISurfaceInline, "studio-native", 1)
	feed.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 3, Artifacts: []protocol.UIArtifact{stale, kept}})

	// A second snapshot from a restarted host is the new truth: what it no
	// longer lists is gone, and the cursor follows the new boot.
	fresh := feedArtifact(t, "art-fresh", protocol.UISurfaceInline, "studio-native", 1)
	feed.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-2", LastSeq: 1, Artifacts: []protocol.UIArtifact{kept, fresh}})
	if ids := feedIDs(feed.Artifacts()); ids != "art-kept,art-fresh" {
		t.Errorf("artifacts after the second snapshot = %q", ids)
	}
	if boot, seq := feed.Cursor(); boot != "boot-2" || seq != 1 {
		t.Errorf("cursor after the restart = %q/%d, want boot-2/1", boot, seq)
	}
	if snapshots, resyncs := feed.Stats(); snapshots != 2 || resyncs != 0 {
		t.Errorf("stats = snapshots %d, resyncs %d, want 2/0", snapshots, resyncs)
	}

	// The cursor never rewinds on the same boot, so a resubscribe resumes from
	// the newest event the window applied.
	feed.AdvanceCursor(6)
	feed.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-2", LastSeq: 4, Artifacts: []protocol.UIArtifact{kept}})
	if _, seq := feed.Cursor(); seq != 6 {
		t.Errorf("cursor rewound to %d on the same boot", seq)
	}
	feed.NoteResync()
	if _, resyncs := feed.Stats(); resyncs != 1 {
		t.Errorf("resyncs = %d, want 1", resyncs)
	}
}

// feedIDs joins the artifact ids of a feed listing for easy comparison.
func feedIDs(artifacts []protocol.UIArtifact) string {
	out := ""
	for i, artifact := range artifacts {
		if i > 0 {
			out += ","
		}
		out += artifact.ID
	}
	return out
}
