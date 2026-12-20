package deck

import (
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// EphemeralTabPrefix namespaces the tab id of an agent-opened surface, so an
// ephemeral tab can never collide with a core tab or a plugin surface tab: a
// plugin surface claims "plugin:" + its contribution id, an ephemeral surface
// "ephemeral:" + its artifact id.
const EphemeralTabPrefix = "ephemeral:"

// Ephemeral surface and GenUI card errors.
var (
	ErrInvalidArtifact = errors.New("deck: invalid genui artifact")
	ErrInvalidPatch    = errors.New("deck: invalid genui patch")
	ErrUnknownArtifact = errors.New("deck: unknown genui artifact")
	ErrSurfacePinned   = errors.New("deck: ephemeral surface is pinned")
)

// EphemeralTabID returns the tab id the ephemeral surface of artifactID opens
// as.
func EphemeralTabID(artifactID string) TabID {
	return TabID(EphemeralTabPrefix + strings.TrimSpace(artifactID))
}

// deckArtifact is one GenUI artifact the deck hosts with its presentation: the
// ephemeral tab it renders in, the compact Side Chat card it renders as, or
// both. One artifact owns one entry, so a revision announced twice or a patch
// applied once never forks a second copy of its tree.
type deckArtifact struct {
	artifact protocol.UIArtifact
	// card reports whether the Side Chat surface renders a compact card of the
	// artifact.
	card bool
}

// adopt binds the entry to the newer revision of the artifact. An artifact
// keeps its surface kind for its whole life: the kind decides which view hosts
// it, so a revision that changed it would move one artifact id from a deck tab
// to a Side Chat card (or back) without the view it was announced for following,
// and the entry refuses it instead of hosting a view it never opened.
func (a *deckArtifact) adopt(artifact protocol.UIArtifact) error {
	if a.artifact.ID != "" {
		if artifact.SurfaceKind != a.artifact.SurfaceKind {
			return fmt.Errorf("%w: %s is hosted as %q, not %q",
				ErrInvalidArtifact, artifact.ID, a.artifact.SurfaceKind, artifact.SurfaceKind)
		}
		if artifact.Revision < a.artifact.Revision {
			return nil
		}
	}
	a.artifact = artifact
	return nil
}

// EphemeralSurface is the deck view of one agent-opened GenUI surface: the
// artifact it currently shows, the tab it renders in and whether the user
// pinned that tab.
type EphemeralSurface struct {
	Artifact protocol.UIArtifact
	Tab      TabID
	Pinned   bool
}

// SideChatCard is one GenUI artifact the Side Chat surface renders as a compact
// card beside its messages, sharing the component state and the action pipeline
// of the deck and the conversation.
type SideChatCard struct {
	Artifact protocol.UIArtifact
}

// ephemeralArtifact validates the artifact a deck tab opens: an ephemeral
// surface is the surface kind an agent addresses to a transient side surface,
// never an inline card or a popover.
func ephemeralArtifact(artifact protocol.UIArtifact) (protocol.UIArtifact, error) {
	normalized, err := normalizeArtifact(artifact)
	if err != nil {
		return protocol.UIArtifact{}, err
	}
	if normalized.SurfaceKind != protocol.UISurfaceEphemeralSurface {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s has surface kind %q, want %q",
			ErrInvalidArtifact, normalized.ID, normalized.SurfaceKind, protocol.UISurfaceEphemeralSurface)
	}
	return normalized, nil
}

// cardArtifact validates the artifact a Side Chat card renders: the compact
// card is the inline surface kind, so a popover or a dashboard widget never
// turns up in the message stream.
func cardArtifact(artifact protocol.UIArtifact) (protocol.UIArtifact, error) {
	normalized, err := normalizeArtifact(artifact)
	if err != nil {
		return protocol.UIArtifact{}, err
	}
	if normalized.SurfaceKind != protocol.UISurfaceInline {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s has surface kind %q, want %q",
			ErrInvalidArtifact, normalized.ID, normalized.SurfaceKind, protocol.UISurfaceInline)
	}
	return normalized, nil
}

// normalizeArtifact trims the handles of an artifact and rejects the one the
// deck can not open: an artifact without an id or a title has no tab to name,
// one without a revision has nothing to patch against, and one whose tree fails
// the protocol contract would paint an unsafe node.
func normalizeArtifact(artifact protocol.UIArtifact) (protocol.UIArtifact, error) {
	artifact.ID = strings.TrimSpace(artifact.ID)
	artifact.Title = strings.TrimSpace(artifact.Title)
	switch {
	case artifact.ID == "":
		return protocol.UIArtifact{}, fmt.Errorf("%w: the artifact has no id", ErrInvalidArtifact)
	case artifact.Title == "":
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s has no title", ErrInvalidArtifact, artifact.ID)
	case artifact.Revision < 1:
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s has revision %d, want one or more", ErrInvalidArtifact, artifact.ID, artifact.Revision)
	}
	if err := protocol.ValidateUITree(artifact.Tree); err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s: %w", ErrInvalidArtifact, artifact.ID, err)
	}
	return artifact, nil
}

// OpenEphemeralSurface opens the tab of one agent-owned GenUI artifact and
// activates it, or binds the tab the artifact already owns to the newer
// revision, which is how a stream that re-announces an artifact updates it.
//
// The opened surface takes the focus only when the user is not sitting on a
// pinned tab: a pinned tab is never switched away for an agent-opened surface.
// The tab id is namespaced, so an ephemeral surface never shadows a core tab or
// a plugin surface, and it stays out of the "+ Open a surface" menu, which only
// lists the static surfaces of the shell.
func (d *Deck) OpenEphemeralSurface(artifact protocol.UIArtifact) (Tab, error) {
	normalized, err := ephemeralArtifact(artifact)
	if err != nil {
		return Tab{}, err
	}
	d.ensureArtifacts()
	entry, ok := d.artifacts[normalized.ID]
	if !ok {
		entry = &deckArtifact{}
	}
	if err := entry.adopt(normalized); err != nil {
		return Tab{}, err
	}
	d.artifacts[normalized.ID] = entry
	tab := Tab{
		ID:         EphemeralTabID(normalized.ID),
		Title:      entry.artifact.Title,
		ArtifactID: normalized.ID,
		Ephemeral:  true,
	}
	if index := d.tabIndex(tab.ID); index >= 0 {
		// Re-opening an open surface binds its tab to the newer revision; the
		// pin the user set outlives the update.
		tab.Pinned = d.tabs[index].Pinned
		d.tabs[index] = tab
	} else if err := d.addTab(tab); err != nil {
		return Tab{}, err
	}
	if d.active == "" || d.active == tab.ID || !d.IsPinned(d.active) {
		d.active = tab.ID
	}
	return tab, nil
}

// ShareSideChatCard gives the Side Chat surface a compact card of one inline
// GenUI artifact. The card renders the artifact entry the deck hosts, keyed by
// artifact id, so the card and the ephemeral surface of the deck answer to one
// state; sharing it again binds it to the newer revision instead of adding a
// second card.
func (d *Deck) ShareSideChatCard(artifact protocol.UIArtifact) error {
	normalized, err := cardArtifact(artifact)
	if err != nil {
		return err
	}
	d.ensureArtifacts()
	entry, ok := d.artifacts[normalized.ID]
	if !ok {
		entry = &deckArtifact{}
	}
	if err := entry.adopt(normalized); err != nil {
		return err
	}
	d.artifacts[normalized.ID] = entry
	if !entry.card {
		entry.card = true
		d.sideChatIDs = append(d.sideChatIDs, normalized.ID)
	}
	return nil
}

// CloseSideChatCard removes one compact card from the Side Chat surface. The
// artifact entry survives while a deck tab still shows it.
func (d *Deck) CloseSideChatCard(artifactID string) error {
	id := strings.TrimSpace(artifactID)
	entry, ok := d.artifacts[id]
	if !ok || !entry.card {
		return fmt.Errorf("%w: %s", ErrUnknownArtifact, id)
	}
	entry.card = false
	kept := d.sideChatIDs[:0]
	for _, cardID := range d.sideChatIDs {
		if cardID != id {
			kept = append(kept, cardID)
		}
	}
	d.sideChatIDs = kept
	d.forgetArtifact(id)
	return nil
}

// SideChatCards returns the compact cards of the Side Chat surface in stacking
// order, each carrying the artifact revision it currently renders.
func (d *Deck) SideChatCards() []SideChatCard {
	cards := make([]SideChatCard, 0, len(d.sideChatIDs))
	for _, id := range d.sideChatIDs {
		entry, ok := d.artifacts[id]
		if !ok {
			continue
		}
		cards = append(cards, SideChatCard{Artifact: entry.artifact})
	}
	return cards
}

// Artifact returns the artifact the deck currently hosts under artifactID,
// whichever surface renders it.
func (d *Deck) Artifact(artifactID string) (protocol.UIArtifact, bool) {
	entry, ok := d.artifacts[strings.TrimSpace(artifactID)]
	if !ok {
		return protocol.UIArtifact{}, false
	}
	return entry.artifact, true
}

// ApplyArtifactPatch applies one incremental GenUI patch to a hosted artifact
// and bumps its revision. protocol.ApplyUIPatch is the single implementation of
// the patch semantics and it is atomic, so a rejected patch leaves the artifact
// the deck renders on the revision it already showed. The updated artifact is
// returned so a caller can see the revision its patch produced.
//
// The patch is applied to the revision the deck hosts as it stands: the deck
// does not check the base revision the patch was computed against, so the
// caller must confirm that the artifact it is patching is still on that base
// before it hands the patch over.
func (d *Deck) ApplyArtifactPatch(artifactID string, patch protocol.UIPatch) (protocol.UIArtifact, error) {
	id := strings.TrimSpace(artifactID)
	entry, ok := d.artifacts[id]
	if !ok {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s", ErrUnknownArtifact, id)
	}
	tree, err := protocol.ApplyUIPatch(entry.artifact.Tree, patch)
	if err != nil {
		return protocol.UIArtifact{}, fmt.Errorf("%w: %s: %w", ErrInvalidPatch, entry.artifact.ID, err)
	}
	next := entry.artifact
	next.Tree = tree
	next.Revision = entry.artifact.Revision + 1
	entry.artifact = next
	return next, nil
}

// EphemeralSurfaces returns every open ephemeral surface in tab strip order.
func (d *Deck) EphemeralSurfaces() []EphemeralSurface {
	surfaces := make([]EphemeralSurface, 0, len(d.tabs))
	for _, tab := range d.tabs {
		if !tab.Ephemeral {
			continue
		}
		entry, ok := d.artifacts[tab.ArtifactID]
		if !ok {
			continue
		}
		surfaces = append(surfaces, EphemeralSurface{Artifact: entry.artifact, Tab: tab.ID, Pinned: tab.Pinned})
	}
	return surfaces
}

// EphemeralSurface returns the open ephemeral surface of artifactID.
func (d *Deck) EphemeralSurface(artifactID string) (EphemeralSurface, bool) {
	id := strings.TrimSpace(artifactID)
	tab, ok := d.Tab(EphemeralTabID(id))
	if !ok || !tab.Ephemeral {
		return EphemeralSurface{}, false
	}
	entry, ok := d.artifacts[id]
	if !ok {
		return EphemeralSurface{}, false
	}
	return EphemeralSurface{Artifact: entry.artifact, Tab: tab.ID, Pinned: tab.Pinned}, true
}

// PinEphemeralSurface pins or unpins the tab of one ephemeral surface.
//
// The pin is the guarantee the Intellect quiet rules lean on: a pinned tab is
// never switched away by automation and closes only through the explicit close
// of CloseEphemeralSurface, so an agent surface can not replace the work the
// user pinned while they are reading it.
func (d *Deck) PinEphemeralSurface(artifactID string, pinned bool) error {
	tabID := EphemeralTabID(artifactID)
	index := d.tabIndex(tabID)
	if index < 0 || !d.tabs[index].Ephemeral {
		return fmt.Errorf("%w: %s", ErrUnknownTab, tabID)
	}
	d.tabs[index].Pinned = pinned
	return nil
}

// IsPinned reports whether the tab is pinned. Only an ephemeral surface carries
// a pin, so a core tab and a plugin surface tab are never pinned.
func (d *Deck) IsPinned(tab TabID) bool {
	found, ok := d.Tab(tab)
	return ok && found.Ephemeral && found.Pinned
}

// CloseEphemeralSurface closes one ephemeral surface on the user's request and
// retires its artifact once nothing else renders it. confirmed names whether
// the user asked for the close of a pinned surface explicitly: a pinned surface
// needs that explicit close, so an unconfirmed close is refused instead of
// silently dropping the tab the user protected.
//
// The caller retires the artifact on the host too (daemonlink.CloseGenUISurface)
// in live mode; the deck itself never talks to the daemon.
func (d *Deck) CloseEphemeralSurface(artifactID string, confirmed bool) error {
	id := strings.TrimSpace(artifactID)
	tabID := EphemeralTabID(id)
	tab, ok := d.Tab(tabID)
	if !ok || !tab.Ephemeral {
		return fmt.Errorf("%w: %s", ErrUnknownTab, tabID)
	}
	if tab.Pinned {
		if !confirmed {
			return fmt.Errorf("%w: %s needs the user to close it explicitly", ErrSurfacePinned, id)
		}
		// The explicit close lifts the pin first: the tab strip refuses to drop
		// a pinned tab, which is what keeps every other close path honest.
		if err := d.PinEphemeralSurface(id, false); err != nil {
			return err
		}
	}
	return d.CloseTab(tabID)
}

// AutoCloseEphemeralSurface retires an ephemeral surface on behalf of
// automation: a TTL expiry, an agent turn that ended or an Intellect switch. A
// pinned surface is always refused, whatever the reason the automation gives,
// so only the user closes what they pinned.
func (d *Deck) AutoCloseEphemeralSurface(artifactID string) error {
	id := strings.TrimSpace(artifactID)
	if d.IsPinned(EphemeralTabID(id)) {
		return fmt.Errorf("%w: %s", ErrSurfacePinned, id)
	}
	return d.CloseEphemeralSurface(id, false)
}

// retireEphemeralSurface closes one ephemeral surface because the workspace
// that opened it is gone, as a data mode switch does. It is not a close the
// user asked for: the pin the user set outlives automation, not the workspace
// the surface belongs to, so the retirement lifts the pin before it drops the
// tab.
func (d *Deck) retireEphemeralSurface(artifactID string) {
	id := strings.TrimSpace(artifactID)
	tabID := EphemeralTabID(id)
	if tab, ok := d.Tab(tabID); ok && tab.Ephemeral && tab.Pinned {
		_ = d.PinEphemeralSurface(id, false)
	}
	_ = d.CloseTab(tabID)
}

// tabIndex returns the strip index of tabID, or -1 when the tab is not open.
func (d *Deck) tabIndex(id TabID) int {
	for i, tab := range d.tabs {
		if tab.ID == id {
			return i
		}
	}
	return -1
}

// ensureArtifacts makes the artifact map usable for a Deck that was not built
// by NewDeck.
func (d *Deck) ensureArtifacts() {
	if d.artifacts == nil {
		d.artifacts = make(map[string]*deckArtifact)
	}
}

// forgetArtifact drops the entry of artifactID once neither a deck tab nor a
// Side Chat card shows the artifact, so a closed surface leaves no state
// behind.
func (d *Deck) forgetArtifact(artifactID string) {
	entry, ok := d.artifacts[artifactID]
	if !ok {
		return
	}
	if entry.card {
		return
	}
	if _, open := d.Tab(EphemeralTabID(artifactID)); open {
		return
	}
	delete(d.artifacts, artifactID)
}
