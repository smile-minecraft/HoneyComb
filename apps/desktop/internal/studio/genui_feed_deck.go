package studio

import (
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// forgetGenUIArtifactState drops the shared component state of an artifact no
// host renders any more. The deck, the Side Chat surface and the transcript all
// read the window's one GenUIStateStore, so one host may not clear the state of
// an artifact another host still shows: an artifact loses its state only once it
// left both the deck and the feed.
func (m *Model) forgetGenUIArtifactState(artifactID string) {
	if artifactID == "" {
		return
	}
	if _, hosted := m.shell.Deck().Artifact(artifactID); hosted {
		return
	}
	if _, held := m.genui.Artifact(artifactID); held {
		return
	}
	m.genuiState.Forget(artifactID)
}

// deckShowsCard reports whether the Side Chat surface shows a compact card of
// one artifact.
func (m *Model) deckShowsCard(artifactID string) bool {
	for _, card := range m.shell.Deck().SideChatCards() {
		if card.Artifact.ID == artifactID {
			return true
		}
	}
	return false
}

// adoptFeedDeckArtifact hands one feed artifact to the deck host that renders
// it, so the deck follows the stream instead of a copy of it.
//
// The deck hosts two of the feed's surface kinds. An ephemeral surface is the
// host asking for a deck tab, so the deck opens it on first sight and keeps the
// tab at the revision the host streams. A compact Side Chat card is the user's
// own arrangement, so the deck only follows an inline artifact there once the
// card was shared: the transcript owns inline artifacts otherwise, and a stream
// of them never fills the Side Chat by itself.
//
// A surface the user closed stays closed. Its claim outlives the close, so the
// next revision the host streams for it does not reopen it.
func (m *Model) adoptFeedDeckArtifact(artifact protocol.UIArtifact) {
	switch artifact.SurfaceKind {
	case protocol.UISurfaceEphemeralSurface:
		if m.genui.DeckClaimed(artifact.ID) {
			if _, hosted := m.shell.Deck().Artifact(artifact.ID); !hosted {
				return
			}
		}
		if err := m.OpenDeckArtifact(artifact); err != nil {
			return
		}
		m.genui.ClaimDeckArtifact(artifact.ID)
	case protocol.UISurfaceInline:
		// A Side Chat card is the user's own arrangement: the claim records
		// that the deck follows this artifact, so an inline artifact the user
		// never shared never fills the Side Chat by itself.
		//
		// Whoever adds a control that closes a Side Chat card must drop the
		// claim with it (DropDeckClaim), the way the reconciler does once the
		// host retired the artifact. A claim left behind would reopen the card
		// on the next revision the host streams, which breaks the rule that a
		// surface the user closed stays closed.
		if !m.genui.DeckClaimed(artifact.ID) {
			return
		}
		if err := m.ShareSideChatCard(artifact); err != nil {
			return
		}
	}
}

// applyFeedDeckPatch hands one GenUI patch, which the feed already applied, to
// the revision the deck hosts. The deck applies a patch to the revision it hosts
// as it stands, so the patch only lands while the deck is still on the patched
// base; a deck entry that fell behind is rebound to the tree the feed holds
// instead of being patched onto the wrong revision.
func (m *Model) applyFeedDeckPatch(patched protocol.UIArtifactPatched) {
	artifactID := strings.TrimSpace(patched.ArtifactID)
	if artifactID == "" || !m.genui.DeckClaimed(artifactID) {
		return
	}
	hosted, ok := m.shell.Deck().Artifact(artifactID)
	if !ok {
		return
	}
	if hosted.Revision != patched.BaseRevision {
		if artifact, held := m.genui.Artifact(artifactID); held {
			m.adoptFeedDeckArtifact(artifact)
		}
		return
	}
	_ = m.ApplyDeckArtifactPatch(artifactID, patched.Patch)
}

// retireFeedDeckArtifact closes the deck host of an artifact the feed dropped.
// The host is the one that retired the artifact, so the deck closes its tab or
// its compact card without asking the host to release it again, and a surface
// the user pinned is not spared: the artifact it shows is gone.
func (m *Model) retireFeedDeckArtifact(artifactID string) {
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" || !m.genui.DeckClaimed(artifactID) {
		return
	}
	defer m.genui.DropDeckClaim(artifactID)
	hosted, ok := m.shell.Deck().Artifact(artifactID)
	if !ok {
		return
	}
	state := m.deckArtifactState()
	switch hosted.SurfaceKind {
	case protocol.UISurfaceEphemeralSurface:
		_ = m.deckAct(func() error {
			if err := m.shell.Deck().CloseEphemeralSurface(artifactID, true); err != nil {
				return err
			}
			m.forgetDeckArtifact(state, artifactID)
			return nil
		})
	case protocol.UISurfaceInline:
		_ = m.deckAct(func() error {
			if err := m.shell.Deck().CloseSideChatCard(artifactID); err != nil {
				return err
			}
			m.forgetDeckArtifact(state, artifactID)
			return nil
		})
	}
}

// syncFeedDeckArtifacts reconciles the deck with a whole feed, the way a
// snapshot install leaves it: every hostable artifact the feed serves is opened
// or rebound, and every surface the deck took from the feed is closed once the
// feed stopped serving it. Both halves are idempotent, so the reconciler runs
// after a snapshot and after a single stream event alike.
func (m *Model) syncFeedDeckArtifacts() {
	for _, artifact := range m.genui.Artifacts() {
		switch artifact.SurfaceKind {
		case protocol.UISurfaceEphemeralSurface, protocol.UISurfaceInline:
			m.adoptFeedDeckArtifact(artifact)
		}
	}
	for _, artifactID := range m.genui.DeckClaims() {
		if _, held := m.genui.Artifact(artifactID); held {
			continue
		}
		m.retireFeedDeckArtifact(artifactID)
	}
}
