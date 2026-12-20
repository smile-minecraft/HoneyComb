package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// feedDeckModel returns a demo window with the whole feed installed, the way a
// snapshot install leaves a live window: no view is mounted, so the posted work
// of an event runs inline and the test can drive open, patch and close in order.
func feedDeckModel(t *testing.T, artifacts ...protocol.UIArtifact) *Model {
	t.Helper()
	model := genuiSyncModel(t)
	model.genui.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-1", LastSeq: 1, Artifacts: artifacts})
	model.syncFeedDeckArtifacts()
	return model
}

// genuiDeckEvent wraps one payload as the transport event of a boot sequence
// number.
func genuiDeckEvent(t *testing.T, kind protocol.GenUIEventType, seq int64, payload any) daemonlink.Event {
	t.Helper()
	return daemonlink.Event{
		Type:    string(kind),
		BootID:  "boot-1",
		Seq:     seq,
		Payload: genuiEventPayload(t, payload),
	}
}

// sideChatCard returns the compact card the Side Chat surface shows for one
// artifact, and whether it is there at all.
func sideChatCard(model *Model, artifactID string) (deck.SideChatCard, bool) {
	for _, card := range model.Shell().Deck().SideChatCards() {
		if card.Artifact.ID == artifactID {
			return card, true
		}
	}
	return deck.SideChatCard{}, false
}

// TestFeedSurfaceOpensPatchesAndClosesInTheDeck proves the deck is the host of
// the ephemeral surfaces of the feed: a snapshot installs its tab, a patch the
// stream sends lands on the revision the deck hosts, and the close event the
// host sends takes the tab away with the artifact.
func TestFeedSurfaceOpensPatchesAndClosesInTheDeck(t *testing.T) {
	surface := feedArtifact(t, "art-surface", protocol.UISurfaceEphemeralSurface, "studio-lead", 1)
	model := feedDeckModel(t, surface)
	tabID := deck.EphemeralTabID(surface.ID)

	if _, hosted := model.Shell().Deck().Artifact(surface.ID); !hosted {
		t.Fatal("the ephemeral surface of the feed never reached the deck")
	}
	if _, open := model.Shell().Deck().Tab(tabID); !open {
		t.Fatalf("the deck opened no tab for the feed surface (tabs %+v)", model.Shell().Deck().Tabs())
	}
	if got := model.Shell().Deck().Active(); got != tabID {
		t.Errorf("active tab = %q, want the surface tab %q", got, tabID)
	}

	// The host streams the next revision of the surface it opened.
	patched := feedPatch(t, surface, "Surface, revised")
	if need := model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactPatched, 2, patched)); need {
		t.Fatal("the patch asked for a fresh snapshot")
	}
	hosted, ok := model.Shell().Deck().Artifact(surface.ID)
	if !ok {
		t.Fatal("the patch forgot the surface the deck hosted")
	}
	if hosted.Revision != patched.Revision {
		t.Errorf("deck revision = %d, want %d", hosted.Revision, patched.Revision)
	}
	if got := hosted.Tree.Children[0].Text; got != "Surface, revised" {
		t.Errorf("deck tree still shows %q after the patch", got)
	}

	// The host retires the artifact: the tab goes with it and the claim ends.
	model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactClosed, 3, protocol.UIArtifactClosed{
		ArtifactID: surface.ID,
		SessionID:  surface.SessionID,
	}))
	if _, open := model.Shell().Deck().Tab(tabID); open {
		t.Error("the deck kept the tab of a surface the host closed")
	}
	if _, hosted := model.Shell().Deck().Artifact(surface.ID); hosted {
		t.Error("the deck kept the artifact of a surface the host closed")
	}
	if model.genui.DeckClaimed(surface.ID) {
		t.Error("the deck claim outlived the artifact the host closed")
	}
}

// TestUserClosedSurfaceStaysClosedWhenTheHostStreamsAgain proves a surface the
// user closed stays closed: the claim outlives the close, so the next revision
// the host streams for the same artifact does not reopen the tab the user shut.
func TestUserClosedSurfaceStaysClosedWhenTheHostStreamsAgain(t *testing.T) {
	surface := feedArtifact(t, "art-surface", protocol.UISurfaceEphemeralSurface, "studio-lead", 1)
	model := feedDeckModel(t, surface)
	tabID := deck.EphemeralTabID(surface.ID)
	if _, open := model.Shell().Deck().Tab(tabID); !open {
		t.Fatal("the deck did not open the feed surface the test needs")
	}

	model.closeEphemeralSurface(surface.ID, true)
	if _, open := model.Shell().Deck().Tab(tabID); open {
		t.Fatal("the user close left the surface tab open")
	}

	// The host re-announces the artifact it never learned the user closed.
	revised := feedArtifact(t, "art-surface", protocol.UISurfaceEphemeralSurface, "studio-lead", 2)
	model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactUpserted, 2, revised))
	if _, open := model.Shell().Deck().Tab(tabID); open {
		t.Error("a revision the host streamed reopened the surface the user closed")
	}
	// The feed still holds the newer revision, so the surface is not lost to
	// the next snapshot either: only the deck's tab stays shut.
	if held, ok := model.genui.Artifact(surface.ID); !ok || held.Revision != revised.Revision {
		t.Errorf("feed revision = %d (held %v), want %d", held.Revision, ok, revised.Revision)
	}

	// Once the host retires it, a surface that takes the same id later is a
	// new surface to the deck and opens again.
	model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactClosed, 3, protocol.UIArtifactClosed{
		ArtifactID: surface.ID,
		SessionID:  surface.SessionID,
	}))
	if model.genui.DeckClaimed(surface.ID) {
		t.Error("the deck claim outlived the artifact the host closed")
	}
	fresh := feedArtifact(t, "art-surface", protocol.UISurfaceEphemeralSurface, "studio-lead", 1)
	model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactUpserted, 4, fresh))
	if _, open := model.Shell().Deck().Tab(tabID); !open {
		t.Error("a surface that took the id after the host retired the old one never opened")
	}
}

// TestSharedSideChatCardFollowsTheStreamingInlineArtifact proves the Side Chat
// card follows the artifact it was shared for: sharing it is the deck taking an
// inline artifact over from the feed, so the patch the host streams reaches the
// card, and the card goes away with the artifact the host closes. An inline
// artifact that was never shared stays with the transcript alone.
func TestSharedSideChatCardFollowsTheStreamingInlineArtifact(t *testing.T) {
	inline := feedArtifact(t, "art-inline", protocol.UISurfaceInline, "studio-lead", 1)
	model := feedDeckModel(t, inline)

	if _, shared := sideChatCard(model, inline.ID); shared {
		t.Fatal("an inline artifact entered the Side Chat before the user shared it")
	}

	if err := model.ShareSideChatCard(inline); err != nil {
		t.Fatalf("ShareSideChatCard: %v", err)
	}
	card, shared := sideChatCard(model, inline.ID)
	if !shared {
		t.Fatal("the shared card is not on the Side Chat surface")
	}
	if card.Artifact.Revision != inline.Revision {
		t.Errorf("shared card revision = %d, want %d", card.Artifact.Revision, inline.Revision)
	}

	patched := feedPatch(t, inline, "Inline, revised")
	if need := model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactPatched, 2, patched)); need {
		t.Fatal("the patch asked for a fresh snapshot")
	}
	card, shared = sideChatCard(model, inline.ID)
	if !shared {
		t.Fatal("the patch dropped the shared card")
	}
	if card.Artifact.Revision != patched.Revision {
		t.Errorf("shared card revision = %d, want %d", card.Artifact.Revision, patched.Revision)
	}
	if got := card.Artifact.Tree.Children[0].Text; got != "Inline, revised" {
		t.Errorf("shared card still shows %q after the patch", got)
	}

	model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventArtifactClosed, 3, protocol.UIArtifactClosed{
		ArtifactID: inline.ID,
		SessionID:  inline.SessionID,
	}))
	if _, shared := sideChatCard(model, inline.ID); shared {
		t.Error("the shared card outlived the artifact the host closed")
	}
	if model.genui.DeckClaimed(inline.ID) {
		t.Error("the deck claim outlived the artifact the host closed")
	}
}
