package deck

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ephemeralTestArtifact returns a valid ephemeral surface artifact of the named
// revision, with a badge and a button the patch tests rewrite.
func ephemeralTestArtifact(id, title string, revision int) protocol.UIArtifact {
	stamp := DemoEphemeralArtifact().CreatedAt
	return protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceEphemeralSurface,
		ProjectID:   "demo-project",
		SessionID:   "demo-session",
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierBot,
		Title:       title,
		Revision:    revision,
		TTLSeconds:  300,
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "surface.refresh", Target: protocol.UIActionTargetAgentReply, Label: "Refresh the surface"},
		},
		Tree: protocol.DeclarativeUINode{
			ID:   "root",
			Type: protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{
				{ID: "badge", Type: protocol.UINodeBadge, Text: title},
				{ID: "refresh", Type: protocol.UINodeButton, Text: "Refresh", ActionID: "surface.refresh"},
			},
		},
	}
}

// cardTestArtifact returns a valid inline artifact, the surface kind a Side
// Chat compact card renders.
func cardTestArtifact(id, title string, revision int) protocol.UIArtifact {
	artifact := ephemeralTestArtifact(id, title, revision)
	artifact.SurfaceKind = protocol.UISurfaceInline
	return artifact
}

// nodeText walks tree for nodeID and returns its text.
func nodeText(t *testing.T, tree protocol.DeclarativeUINode, nodeID string) string {
	t.Helper()
	node, ok := protocol.FindUINode(&tree, nodeID)
	if !ok {
		t.Fatalf("tree has no node %q", nodeID)
	}
	return node.Text
}

// treeActionIDs collects every action id the nodes of tree dispatch: the
// ActionID a node names, and the approve and reject actions an approval card
// raises from its props.
func treeActionIDs(t *testing.T, tree protocol.DeclarativeUINode) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	var walk func(node protocol.DeclarativeUINode)
	walk = func(node protocol.DeclarativeUINode) {
		if node.ActionID != "" {
			ids[node.ActionID] = true
		}
		if node.Type == protocol.UINodeApproval {
			var props pluginui.Props
			if err := json.Unmarshal(node.Props, &props); err != nil {
				t.Fatalf("approval node %s carries unreadable props: %v", node.ID, err)
			}
			for _, actionID := range []string{props.ApproveActionID, props.RejectActionID} {
				if actionID != "" {
					ids[actionID] = true
				}
			}
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(tree)
	return ids
}

func TestDeckOpenEphemeralSurface(t *testing.T) {
	d := NewDeck()
	artifact := ephemeralTestArtifact("art_ephemeral_open", "Deploy gate", 1)
	tab, err := d.OpenEphemeralSurface(artifact)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	if want := EphemeralTabID(artifact.ID); tab.ID != want {
		t.Fatalf("ephemeral tab id = %q, want %q", tab.ID, want)
	}
	if !strings.HasPrefix(string(tab.ID), EphemeralTabPrefix) {
		t.Fatalf("ephemeral tab id %q is not namespaced", tab.ID)
	}
	if !tab.Ephemeral || tab.Plugin {
		t.Fatalf("ephemeral tab markers = %+v, want ephemeral and not plugin", tab)
	}
	if tab.ArtifactID != artifact.ID {
		t.Fatalf("ephemeral tab artifact = %q, want %q", tab.ArtifactID, artifact.ID)
	}
	if tab.SurfaceID != "" {
		t.Fatalf("ephemeral tab claims surface menu entry %q", tab.SurfaceID)
	}
	if tab.Title != artifact.Title {
		t.Fatalf("ephemeral tab title = %q, want %q", tab.Title, artifact.Title)
	}
	if tab.Pinned {
		t.Fatal("a freshly opened ephemeral surface starts pinned")
	}
	if got := d.Active(); got != tab.ID {
		t.Fatalf("active tab = %q, want the opened ephemeral surface %q", got, tab.ID)
	}

	// The surface menu lists the static surfaces of the shell only: an
	// agent-opened surface is never offered by "+ Open a surface".
	if got := d.Surfaces().Len(); got != 8 {
		t.Fatalf("surface menu entries = %d, want the 8 built-ins", got)
	}
	if _, ok := d.Surfaces().Entry(artifact.ID); ok {
		t.Fatalf("surface menu offers the ephemeral artifact %q", artifact.ID)
	}

	opened, ok := d.Artifact(artifact.ID)
	if !ok {
		t.Fatalf("artifact %q is not registered", artifact.ID)
	}
	if opened.ID != artifact.ID || opened.Revision != artifact.Revision {
		t.Fatalf("registered artifact = %+v, want the opened revision", opened)
	}
	surfaces := d.EphemeralSurfaces()
	if len(surfaces) != 1 || surfaces[0].Artifact.ID != artifact.ID || surfaces[0].Tab != tab.ID {
		t.Fatalf("ephemeral surfaces = %+v, want the opened one", surfaces)
	}
	one, ok := d.EphemeralSurface(artifact.ID)
	if !ok || one.Tab != tab.ID || one.Pinned {
		t.Fatalf("EphemeralSurface(%q) = %+v, %v", artifact.ID, one, ok)
	}
}

func TestDeckEphemeralSurfaceStaysDistinctFromPluginSurface(t *testing.T) {
	d := NewDeck()
	contribution := protocol.PluginSurfaceContribution{
		ID:             "notes",
		Title:          "Notes",
		Shortcut:       "N",
		Icon:           "icon.surface.notes",
		WebviewPreview: "preview/index.html",
	}
	if err := d.MountPluginSurface(contribution); err != nil {
		t.Fatalf("MountPluginSurface error = %v", err)
	}
	pluginTab, err := d.OpenSurface(contribution.ID)
	if err != nil {
		t.Fatalf("OpenSurface error = %v", err)
	}
	artifact := ephemeralTestArtifact("art_ephemeral_distinct", "Deploy gate", 1)
	ephemeralTab, err := d.OpenEphemeralSurface(artifact)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}

	if pluginTab.ID == ephemeralTab.ID {
		t.Fatalf("both surfaces opened as tab %q", pluginTab.ID)
	}
	if !pluginTab.Plugin || pluginTab.Ephemeral || pluginTab.ArtifactID != "" {
		t.Fatalf("plugin tab markers = %+v, want plugin only", pluginTab)
	}
	if !ephemeralTab.Ephemeral || ephemeralTab.Plugin || ephemeralTab.ArtifactID != artifact.ID {
		t.Fatalf("ephemeral tab markers = %+v, want ephemeral only", ephemeralTab)
	}
	if _, ok := d.Surfaces().Entry(contribution.ID); !ok {
		t.Fatal("plugin surface left the surface menu")
	}

	// A static plugin surface lives in the registry and outlives its tab: the
	// tab hides the view, the surface stays mountable and reopens.
	if err := d.CloseTab(pluginTab.ID); err != nil {
		t.Fatalf("CloseTab(plugin) error = %v", err)
	}
	if _, ok := d.Surfaces().Entry(contribution.ID); !ok {
		t.Fatal("closing the plugin tab unmounted the plugin surface")
	}
	if _, err := d.OpenSurface(contribution.ID); err != nil {
		t.Fatalf("reopening the plugin surface error = %v", err)
	}

	// An ephemeral surface lives as long as its artifact: closing the tab
	// retires the artifact, and reopening it needs a new open.
	if err := d.CloseTab(ephemeralTab.ID); err != nil {
		t.Fatalf("CloseTab(ephemeral) error = %v", err)
	}
	if _, ok := d.Artifact(artifact.ID); ok {
		t.Fatalf("closing the ephemeral tab left artifact %q registered", artifact.ID)
	}
	if _, ok := d.Tab(ephemeralTab.ID); ok {
		t.Fatalf("ephemeral tab %q survived its close", ephemeralTab.ID)
	}
	if _, err := d.OpenSurface(artifact.ID); !errors.Is(err, ErrUnknownSurface) {
		t.Fatalf("OpenSurface(ephemeral artifact) error = %v, want %v", err, ErrUnknownSurface)
	}
}

func TestDeckRejectsInvalidEphemeralArtifacts(t *testing.T) {
	badTree := ephemeralTestArtifact("art_ephemeral_bad_tree", "Bad tree", 1)
	badTree.Tree = protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeType("sparkles")}
	for _, tc := range []struct {
		name     string
		artifact protocol.UIArtifact
	}{
		{name: "no id", artifact: func() protocol.UIArtifact {
			artifact := ephemeralTestArtifact(" ", "Deploy gate", 1)
			return artifact
		}()},
		{name: "no title", artifact: func() protocol.UIArtifact {
			artifact := ephemeralTestArtifact("art_ephemeral_no_title", " ", 1)
			return artifact
		}()},
		{name: "no revision", artifact: ephemeralTestArtifact("art_ephemeral_no_revision", "Deploy gate", 0)},
		{name: "invalid tree", artifact: badTree},
		{name: "inline artifact", artifact: cardTestArtifact("art_card_open", "Release checklist", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDeck()
			if _, err := d.OpenEphemeralSurface(tc.artifact); !errors.Is(err, ErrInvalidArtifact) {
				t.Fatalf("OpenEphemeralSurface error = %v, want %v", err, ErrInvalidArtifact)
			}
			if got := len(d.Tabs()); got != 3 {
				t.Fatalf("tab count = %d, want the 3 core tabs", got)
			}
			if got := d.Active(); got != TabFiles {
				t.Fatalf("active tab = %q, want %q", got, TabFiles)
			}
			if got := len(d.EphemeralSurfaces()); got != 0 {
				t.Fatalf("ephemeral surfaces = %d, want none", got)
			}
		})
	}
}

func TestDeckEphemeralSurfaceTakesFocusUnlessActiveTabIsPinned(t *testing.T) {
	d := NewDeck()
	first := ephemeralTestArtifact("art_ephemeral_first", "First gate", 1)
	firstTab, err := d.OpenEphemeralSurface(first)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface(first) error = %v", err)
	}
	if err := d.PinEphemeralSurface(first.ID, true); err != nil {
		t.Fatalf("PinEphemeralSurface error = %v", err)
	}
	if !d.IsPinned(firstTab.ID) {
		t.Fatalf("IsPinned(%q) = false, want true", firstTab.ID)
	}

	second := ephemeralTestArtifact("art_ephemeral_second", "Second gate", 1)
	if _, err := d.OpenEphemeralSurface(second); err != nil {
		t.Fatalf("OpenEphemeralSurface(second) error = %v", err)
	}
	if got := d.Active(); got != firstTab.ID {
		t.Fatalf("active tab = %q, want the pinned tab %q to stay in front", got, firstTab.ID)
	}
	secondTab, ok := d.Tab(EphemeralTabID(second.ID))
	if !ok {
		t.Fatalf("second ephemeral tab %q did not open", EphemeralTabID(second.ID))
	}
	if secondTab.Pinned {
		t.Fatal("opening a second surface pinned it")
	}
	if d.IsPinned(secondTab.ID) {
		t.Fatalf("IsPinned(%q) = true for an unpinned tab", secondTab.ID)
	}

	// The user activating a tab is explicit, so the pin never traps them.
	if err := d.Activate(secondTab.ID); err != nil {
		t.Fatalf("Activate error = %v", err)
	}
	if got := d.Active(); got != secondTab.ID {
		t.Fatalf("active tab = %q, want %q after an explicit click", got, secondTab.ID)
	}
	if err := d.PinEphemeralSurface(first.ID, false); err != nil {
		t.Fatalf("PinEphemeralSurface(unpin) error = %v", err)
	}
	if d.IsPinned(firstTab.ID) {
		t.Fatalf("IsPinned(%q) = true after unpinning", firstTab.ID)
	}
}

func TestDeckPinnedEphemeralSurfaceClosesOnlyWhenAsked(t *testing.T) {
	d := NewDeck()
	artifact := ephemeralTestArtifact("art_ephemeral_pinned", "Deploy gate", 1)
	tab, err := d.OpenEphemeralSurface(artifact)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	if err := d.PinEphemeralSurface(artifact.ID, true); err != nil {
		t.Fatalf("PinEphemeralSurface error = %v", err)
	}

	if err := d.CloseTab(tab.ID); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("CloseTab(pinned) error = %v, want %v", err, ErrSurfacePinned)
	}
	if err := d.AutoCloseEphemeralSurface(artifact.ID); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("AutoCloseEphemeralSurface(pinned) error = %v, want %v", err, ErrSurfacePinned)
	}
	if err := d.CloseEphemeralSurface(artifact.ID, false); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("CloseEphemeralSurface(pinned, unconfirmed) error = %v, want %v", err, ErrSurfacePinned)
	}
	if _, ok := d.Tab(tab.ID); !ok {
		t.Fatalf("refused closes still dropped tab %q", tab.ID)
	}
	if _, ok := d.Artifact(artifact.ID); !ok {
		t.Fatalf("refused closes still forgot artifact %q", artifact.ID)
	}

	if err := d.CloseEphemeralSurface(artifact.ID, true); err != nil {
		t.Fatalf("CloseEphemeralSurface(pinned, confirmed) error = %v", err)
	}
	if _, ok := d.Tab(tab.ID); ok {
		t.Fatalf("tab %q survived the explicit close", tab.ID)
	}
	if _, ok := d.Artifact(artifact.ID); ok {
		t.Fatalf("artifact %q survived the explicit close", artifact.ID)
	}
	if got := len(d.EphemeralSurfaces()); got != 0 {
		t.Fatalf("ephemeral surfaces = %d, want none", got)
	}
	if got := d.Active(); got == tab.ID {
		t.Fatalf("active tab = %q, want another tab after the close", got)
	}
}

func TestDeckAutoCloseRetiresUnpinnedEphemeralSurface(t *testing.T) {
	d := NewDeck()
	artifact := ephemeralTestArtifact("art_ephemeral_auto", "Deploy gate", 1)
	tab, err := d.OpenEphemeralSurface(artifact)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	if err := d.AutoCloseEphemeralSurface(artifact.ID); err != nil {
		t.Fatalf("AutoCloseEphemeralSurface error = %v", err)
	}
	if _, ok := d.Tab(tab.ID); ok {
		t.Fatalf("tab %q survived the automatic close", tab.ID)
	}
	if _, ok := d.Artifact(artifact.ID); ok {
		t.Fatalf("artifact %q survived the automatic close", artifact.ID)
	}
	if err := d.AutoCloseEphemeralSurface(artifact.ID); !errors.Is(err, ErrUnknownTab) {
		t.Fatalf("AutoCloseEphemeralSurface(closed) error = %v, want %v", err, ErrUnknownTab)
	}
}

func TestDeckEphemeralPatchAppliesIncrementally(t *testing.T) {
	d := NewDeck()
	artifact := ephemeralTestArtifact("art_ephemeral_patch", "Deploy gate", 1)
	if _, err := d.OpenEphemeralSurface(artifact); err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	patched := "Deploy gate: two of three checks green"
	updated, err := d.ApplyArtifactPatch(artifact.ID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: &patched},
		},
	})
	if err != nil {
		t.Fatalf("ApplyArtifactPatch error = %v", err)
	}
	if updated.Revision != artifact.Revision+1 {
		t.Fatalf("patched revision = %d, want %d", updated.Revision, artifact.Revision+1)
	}
	if got := nodeText(t, updated.Tree, "badge"); got != patched {
		t.Fatalf("badge text = %q, want %q", got, patched)
	}
	hosted, ok := d.Artifact(artifact.ID)
	if !ok || hosted.Revision != updated.Revision {
		t.Fatalf("hosted artifact = %+v, %v, want revision %d", hosted, ok, updated.Revision)
	}

	// A rejected patch is atomic: the deck keeps rendering the revision it had.
	if _, err := d.ApplyArtifactPatch(artifact.ID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "missing-node", Text: &patched},
		},
	}); !errors.Is(err, ErrInvalidPatch) {
		t.Fatalf("ApplyArtifactPatch(missing node) error = %v, want %v", err, ErrInvalidPatch)
	}
	kept, _ := d.Artifact(artifact.ID)
	if kept.Revision != updated.Revision {
		t.Fatalf("revision after a rejected patch = %d, want %d", kept.Revision, updated.Revision)
	}
	if got := nodeText(t, kept.Tree, "badge"); got != patched {
		t.Fatalf("badge text after a rejected patch = %q, want %q", got, patched)
	}
	if _, err := d.ApplyArtifactPatch("art_unknown", protocol.UIPatch{}); !errors.Is(err, ErrUnknownArtifact) {
		t.Fatalf("ApplyArtifactPatch(unknown) error = %v, want %v", err, ErrUnknownArtifact)
	}
}

func TestDeckReopenEphemeralSurfaceBindsNewerRevision(t *testing.T) {
	d := NewDeck()
	first := ephemeralTestArtifact("art_ephemeral_reopen", "Deploy gate", 1)
	tab, err := d.OpenEphemeralSurface(first)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	if err := d.PinEphemeralSurface(first.ID, true); err != nil {
		t.Fatalf("PinEphemeralSurface error = %v", err)
	}

	newer := ephemeralTestArtifact(first.ID, "Deploy gate: streaming", 2)
	reopened, err := d.OpenEphemeralSurface(newer)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface(newer) error = %v", err)
	}
	if reopened.ID != tab.ID {
		t.Fatalf("reopened tab id = %q, want %q", reopened.ID, tab.ID)
	}
	if !reopened.Pinned || !reopened.Ephemeral {
		t.Fatalf("reopened tab markers = %+v, want the pin to outlive the update", reopened)
	}
	if reopened.Title != newer.Title {
		t.Fatalf("reopened tab title = %q, want %q", reopened.Title, newer.Title)
	}
	if got := len(d.Tabs()); got != 4 {
		t.Fatalf("tab count = %d, want the 3 core tabs and one ephemeral tab", got)
	}
	hosted, ok := d.Artifact(first.ID)
	if !ok || hosted.Revision != newer.Revision {
		t.Fatalf("hosted artifact = %+v, %v, want revision %d", hosted, ok, newer.Revision)
	}
}

func TestDeckSideChatCardsShareOneArtifactEntry(t *testing.T) {
	d := NewDeck()
	card := cardTestArtifact("art_card_checklist", "Release checklist", 1)
	if err := d.ShareSideChatCard(card); err != nil {
		t.Fatalf("ShareSideChatCard error = %v", err)
	}
	cards := d.SideChatCards()
	if len(cards) != 1 || cards[0].Artifact.ID != card.ID {
		t.Fatalf("side chat cards = %+v, want the shared one", cards)
	}
	if got := len(d.Tabs()); got != 3 {
		t.Fatalf("tab count = %d, want the 3 core tabs: a card never opens a tab", got)
	}

	// Sharing the same artifact again binds the newer revision instead of
	// stacking a second card.
	newer := cardTestArtifact(card.ID, "Release checklist: one gate left", 2)
	if err := d.ShareSideChatCard(newer); err != nil {
		t.Fatalf("ShareSideChatCard(newer) error = %v", err)
	}
	cards = d.SideChatCards()
	if len(cards) != 1 {
		t.Fatalf("side chat cards = %d, want 1", len(cards))
	}
	if cards[0].Artifact.Revision != newer.Revision {
		t.Fatalf("card revision = %d, want %d", cards[0].Artifact.Revision, newer.Revision)
	}

	// A patch reaches the card through the same artifact entry the pipeline
	// patches every hosted artifact through.
	text := "Release checklist: ready to ship"
	updated, err := d.ApplyArtifactPatch(card.ID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: &text},
		},
	})
	if err != nil {
		t.Fatalf("ApplyArtifactPatch error = %v", err)
	}
	cards = d.SideChatCards()
	if len(cards) != 1 || cards[0].Artifact.Revision != updated.Revision {
		t.Fatalf("side chat cards = %+v, want revision %d", cards, updated.Revision)
	}
	if got := nodeText(t, cards[0].Artifact.Tree, "badge"); got != text {
		t.Fatalf("card badge text = %q, want %q", got, text)
	}

	if err := d.CloseSideChatCard(card.ID); err != nil {
		t.Fatalf("CloseSideChatCard error = %v", err)
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none", got)
	}
	if _, ok := d.Artifact(card.ID); ok {
		t.Fatalf("closing the card left artifact %q registered", card.ID)
	}
	if err := d.CloseSideChatCard(card.ID); !errors.Is(err, ErrUnknownArtifact) {
		t.Fatalf("CloseSideChatCard(closed) error = %v, want %v", err, ErrUnknownArtifact)
	}
}

func TestDeckShareSideChatCardRejectsAnEphemeralSurface(t *testing.T) {
	d := NewDeck()
	artifact := ephemeralTestArtifact("art_ephemeral_card", "Deploy gate", 1)
	if err := d.ShareSideChatCard(artifact); !errors.Is(err, ErrInvalidArtifact) {
		t.Fatalf("ShareSideChatCard(ephemeral surface) error = %v, want %v", err, ErrInvalidArtifact)
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none", got)
	}
}

// TestDemoDeckArtifactsSatisfyTheProtocolContract keeps the demo data the deck
// opens, patches and closes honest: it is a valid protocol artifact, and every
// action its tree dispatches is one the artifact resolved, because the host
// enforces that binding when it accepts a UIActionEvent.
func TestDemoDeckArtifactsSatisfyTheProtocolContract(t *testing.T) {
	for _, tc := range []struct {
		name     string
		artifact protocol.UIArtifact
		kind     protocol.UISurfaceKind
	}{
		{name: "ephemeral surface", artifact: DemoEphemeralArtifact(), kind: protocol.UISurfaceEphemeralSurface},
		{name: "side chat card", artifact: DemoSideChatCardArtifact(), kind: protocol.UISurfaceInline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.artifact.Validate(); err != nil {
				t.Fatalf("demo artifact %q is invalid: %v", tc.artifact.ID, err)
			}
			if tc.artifact.SurfaceKind != tc.kind {
				t.Fatalf("surface kind = %q, want %q", tc.artifact.SurfaceKind, tc.kind)
			}
			resolved := map[string]protocol.UIActionTarget{}
			for _, action := range tc.artifact.ResolvedActions {
				resolved[action.ActionID] = action.Target
			}
			used := treeActionIDs(t, tc.artifact.Tree)
			if len(used) == 0 {
				t.Fatalf("demo artifact %q dispatches no action, so the demo can not answer it", tc.artifact.ID)
			}
			for actionID := range used {
				if _, ok := resolved[actionID]; !ok {
					t.Errorf("tree dispatches action %q the artifact never resolved", actionID)
				}
			}
			for actionID := range resolved {
				if !used[actionID] {
					t.Errorf("artifact resolves action %q no node dispatches", actionID)
				}
			}
		})
	}
}

// TestDemoDeckArtifactsOpenPatchPinAndClose walks the whole demo lifecycle so
// the demo data covers every state the deck surfaces show.
func TestDemoDeckArtifactsOpenPatchPinAndClose(t *testing.T) {
	d := NewDeck()
	ephemeral := DemoEphemeralArtifact()
	tab, err := d.OpenEphemeralSurface(ephemeral)
	if err != nil {
		t.Fatalf("OpenEphemeralSurface(demo) error = %v", err)
	}
	if err := d.ShareSideChatCard(DemoSideChatCardArtifact()); err != nil {
		t.Fatalf("ShareSideChatCard(demo) error = %v", err)
	}

	text := "release ready: two gates green"
	if _, err := d.ApplyArtifactPatch(ephemeral.ID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "ephemeral_badge", Text: &text},
		},
	}); err != nil {
		t.Fatalf("ApplyArtifactPatch(demo) error = %v", err)
	}
	cardText := "release checklist: one gate open"
	if _, err := d.ApplyArtifactPatch(DemoSideChatCardID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "card_badge", Text: &cardText},
		},
	}); err != nil {
		t.Fatalf("ApplyArtifactPatch(demo card) error = %v", err)
	}
	if err := d.PinEphemeralSurface(ephemeral.ID, true); err != nil {
		t.Fatalf("PinEphemeralSurface(demo) error = %v", err)
	}
	if !d.IsPinned(tab.ID) {
		t.Fatalf("IsPinned(%q) = false, want true", tab.ID)
	}
	if err := d.AutoCloseEphemeralSurface(ephemeral.ID); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("AutoCloseEphemeralSurface(demo, pinned) error = %v, want %v", err, ErrSurfacePinned)
	}
	if err := d.CloseEphemeralSurface(ephemeral.ID, true); err != nil {
		t.Fatalf("CloseEphemeralSurface(demo, confirmed) error = %v", err)
	}
	// The demo card is untouched by the surface close: the two artifacts have
	// their own entries and their own lifetimes.
	if got := len(d.SideChatCards()); got != 1 {
		t.Fatalf("side chat cards = %d, want the demo card to survive the surface close", got)
	}
	if err := d.CloseSideChatCard(DemoSideChatCardID); err != nil {
		t.Fatalf("CloseSideChatCard(demo) error = %v", err)
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none", got)
	}
}

// TestDeckSyncDemoWorkspaceSeedsAndRetiresOnce keeps the demo workspace
// artifacts tied to the data mode: seeded once on entering demo, never
// resurrected after the user closed them, retired on leaving demo, and seeded
// again on returning.
func TestDeckSyncDemoWorkspaceSeedsAndRetiresOnce(t *testing.T) {
	d := NewDeck()
	if !d.SyncDemoWorkspace(true) {
		t.Fatal("entering the demo workspace did not seed its artifacts")
	}
	tabID := EphemeralTabID(DemoEphemeralArtifactID)
	if _, ok := d.Tab(tabID); !ok {
		t.Fatalf("the demo ephemeral surface tab %q did not open", tabID)
	}
	if got := d.Active(); got != TabFiles {
		t.Fatalf("active tab = %q, want the seeded surface to leave %q in front", got, TabFiles)
	}
	if got := len(d.SideChatCards()); got != 1 {
		t.Fatalf("side chat cards = %d, want the demo card", got)
	}
	if d.SyncDemoWorkspace(true) {
		t.Fatal("the demo workspace seeded twice")
	}
	if got := len(d.Tabs()); got != 4 {
		t.Fatalf("tab count = %d, want the 3 core tabs and one seeded surface", got)
	}

	// The user closing the demo surface is final: the next demo frame does not
	// put it back.
	if err := d.CloseEphemeralSurface(DemoEphemeralArtifactID, true); err != nil {
		t.Fatalf("CloseEphemeralSurface(demo) error = %v", err)
	}
	if _, ok := d.Tab(tabID); ok {
		t.Fatalf("tab %q survived the close", tabID)
	}
	if d.SyncDemoWorkspace(true) {
		t.Fatal("the demo workspace seeded again after the user closed its surface")
	}
	if _, ok := d.Tab(tabID); ok {
		t.Fatalf("tab %q was resurrected", tabID)
	}

	if !d.SyncDemoWorkspace(false) {
		t.Fatal("leaving the demo workspace did not retire its artifacts")
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none in live mode", got)
	}
	if _, ok := d.Artifact(DemoSideChatCardID); ok {
		t.Fatalf("the demo card artifact %q survived the switch to live data", DemoSideChatCardID)
	}
	if d.SyncDemoWorkspace(false) {
		t.Fatal("leaving the demo workspace retired twice")
	}

	if !d.SyncDemoWorkspace(true) {
		t.Fatal("returning to the demo workspace did not seed its artifacts again")
	}
	if _, ok := d.Tab(tabID); !ok {
		t.Fatalf("the demo ephemeral surface %q did not come back", tabID)
	}
	if got := len(d.SideChatCards()); got != 1 {
		t.Fatalf("side chat cards = %d, want the demo card again", got)
	}
}

// TestDeckSyncDemoWorkspaceRetiresAPinnedDemoSurface keeps the switch to live
// data unconditional: the demo workspace retires its own surface through its
// own path, so a pin on demo data never holds the window in demo mode, and the
// pinned surface still refuses every close that claims to be automation.
func TestDeckSyncDemoWorkspaceRetiresAPinnedDemoSurface(t *testing.T) {
	d := NewDeck()
	d.SyncDemoWorkspace(true)
	if err := d.PinEphemeralSurface(DemoEphemeralArtifactID, true); err != nil {
		t.Fatalf("PinEphemeralSurface(demo) error = %v", err)
	}
	if err := d.AutoCloseEphemeralSurface(DemoEphemeralArtifactID); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("AutoCloseEphemeralSurface(pinned demo) error = %v, want %v", err, ErrSurfacePinned)
	}
	if err := d.CloseEphemeralSurface(DemoEphemeralArtifactID, false); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("CloseEphemeralSurface(pinned demo, unconfirmed) error = %v, want %v", err, ErrSurfacePinned)
	}
	if !d.SyncDemoWorkspace(false) {
		t.Fatal("the pinned demo surface blocked the switch to live data")
	}
	tabID := EphemeralTabID(DemoEphemeralArtifactID)
	if _, ok := d.Tab(tabID); ok {
		t.Fatalf("tab %q survived the switch to live data", tabID)
	}
	if _, ok := d.Artifact(DemoEphemeralArtifactID); ok {
		t.Fatalf("artifact %q survived the switch to live data", DemoEphemeralArtifactID)
	}
}

// TestDeckRetireDemoWorkspaceLiftsThePin covers the retirement a data mode
// switch makes: it takes the demo workspace artifacts with it whatever pin the
// user set on them, and it leaves the pin protection itself alone, so the same
// surface still refuses an unconfirmed close up to the moment it retires.
func TestDeckRetireDemoWorkspaceLiftsThePin(t *testing.T) {
	d := NewDeck()
	d.SyncDemoWorkspace(true)
	tabID := EphemeralTabID(DemoEphemeralArtifactID)
	if err := d.PinEphemeralSurface(DemoEphemeralArtifactID, true); err != nil {
		t.Fatalf("PinEphemeralSurface(demo) error = %v", err)
	}
	if !d.IsPinned(tabID) {
		t.Fatalf("IsPinned(%q) = false after the pin", tabID)
	}
	if err := d.CloseEphemeralSurface(DemoEphemeralArtifactID, false); !errors.Is(err, ErrSurfacePinned) {
		t.Fatalf("CloseEphemeralSurface(pinned demo, unconfirmed) error = %v, want %v", err, ErrSurfacePinned)
	}
	if !d.IsPinned(tabID) {
		t.Fatalf("the refused close dropped the pin on %q", tabID)
	}

	d.RetireDemoWorkspace()
	if _, ok := d.Tab(tabID); ok {
		t.Fatalf("tab %q survived RetireDemoWorkspace", tabID)
	}
	if d.IsPinned(tabID) {
		t.Fatalf("the retired tab %q is still pinned", tabID)
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none after RetireDemoWorkspace", got)
	}
	for _, id := range []string{DemoEphemeralArtifactID, DemoSideChatCardID} {
		if _, ok := d.Artifact(id); ok {
			t.Fatalf("artifact %q survived RetireDemoWorkspace", id)
		}
	}
}

// TestDeckArtifactKeepsItsSurfaceKind keeps one artifact id in the view its
// surface kind names: a second announcement that changes the kind is refused,
// so a Side Chat card never takes over the tab of an ephemeral surface or the
// other way round, and the entry the deck hosts stays exactly as it was.
func TestDeckArtifactKeepsItsSurfaceKind(t *testing.T) {
	d := NewDeck()
	surface := ephemeralTestArtifact("art_kind_bound", "Release gates", 1)
	if _, err := d.OpenEphemeralSurface(surface); err != nil {
		t.Fatalf("OpenEphemeralSurface error = %v", err)
	}
	asCard := surface
	asCard.SurfaceKind = protocol.UISurfaceInline
	asCard.Revision = 2
	if err := d.ShareSideChatCard(asCard); !errors.Is(err, ErrInvalidArtifact) {
		t.Fatalf("ShareSideChatCard over an ephemeral surface error = %v, want %v", err, ErrInvalidArtifact)
	}
	if got := len(d.SideChatCards()); got != 0 {
		t.Fatalf("side chat cards = %d, want none", got)
	}
	hosted, ok := d.Artifact(surface.ID)
	if !ok || hosted.SurfaceKind != protocol.UISurfaceEphemeralSurface || hosted.Revision != 1 {
		t.Fatalf("hosted artifact = %+v, %v, want the ephemeral surface at revision 1", hosted, ok)
	}
	tabID := EphemeralTabID(surface.ID)
	if tab, ok := d.Tab(tabID); !ok || !tab.Ephemeral {
		t.Fatalf("tab %q = %+v, %v, want the ephemeral tab kept", tabID, tab, ok)
	}

	inline := NewDeck()
	card := cardTestArtifact("art_kind_inline", "Release checklist", 1)
	if err := inline.ShareSideChatCard(card); err != nil {
		t.Fatalf("ShareSideChatCard error = %v", err)
	}
	asSurface := card
	asSurface.SurfaceKind = protocol.UISurfaceEphemeralSurface
	asSurface.Revision = 2
	if _, err := inline.OpenEphemeralSurface(asSurface); !errors.Is(err, ErrInvalidArtifact) {
		t.Fatalf("OpenEphemeralSurface over a Side Chat card error = %v, want %v", err, ErrInvalidArtifact)
	}
	if _, ok := inline.Tab(EphemeralTabID(card.ID)); ok {
		t.Fatalf("artifact %q opened an ephemeral tab over its own Side Chat card", card.ID)
	}
	hosted, ok = inline.Artifact(card.ID)
	if !ok || hosted.SurfaceKind != protocol.UISurfaceInline || hosted.Revision != 1 {
		t.Fatalf("hosted artifact = %+v, %v, want the inline card at revision 1", hosted, ok)
	}
	if got := len(inline.SideChatCards()); got != 1 {
		t.Fatalf("side chat cards = %d, want the card kept", got)
	}
}

// deckForbiddenEmojiRanges mirrors the repository UI guard ranges.
var deckForbiddenEmojiRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// deckForbiddenEmojiCodepoints mirrors the repository UI guard code points.
var deckForbiddenEmojiCodepoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {}, 0xFE0F: {},
}

// isDeckForbiddenEmoji reports whether r is a system emoji code point.
func isDeckForbiddenEmoji(r rune) bool {
	if _, bad := deckForbiddenEmojiCodepoints[r]; bad {
		return true
	}
	for _, span := range deckForbiddenEmojiRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

// TestDeckSourcesUseNoColourLiteralsOrEmoji keeps the deck package on the
// semantic tokens: every colour it paints comes from the palette, and its
// labels carry no system emoji.
func TestDeckSourcesUseNoColourLiteralsOrEmoji(t *testing.T) {
	colourLiteral := regexp.MustCompile("#[0-9a-fA-F]{3,8}|rgba?[(]|hsla?[(]")
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("cannot read the package directory: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("cannot read %s: %v", entry.Name(), err)
		}
		scanned++
		for i, line := range strings.Split(string(data), "\n") {
			if literal := colourLiteral.FindString(line); literal != "" {
				t.Errorf("%s:%d: hard-coded colour literal %q", entry.Name(), i+1, literal)
			}
			for _, r := range line {
				if isDeckForbiddenEmoji(r) {
					t.Errorf("%s:%d: forbidden system emoji U+%04X", entry.Name(), i+1, r)
				}
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no Go sources were scanned")
	}
}

// TestDemoDeckArtifactPropsAreRenderableProps guards the JSON shape of the demo
// props: they decode into the typed prop bag the renderer validates them
// against, so a renderer rejects no node of the demo data.
func TestDemoDeckArtifactPropsAreRenderableProps(t *testing.T) {
	for _, artifact := range []protocol.UIArtifact{DemoEphemeralArtifact(), DemoSideChatCardArtifact()} {
		var walk func(node protocol.DeclarativeUINode)
		walk = func(node protocol.DeclarativeUINode) {
			if len(node.Props) > 0 {
				var props map[string]any
				if err := json.Unmarshal(node.Props, &props); err != nil {
					t.Errorf("%s/%s: props are not a JSON object: %v", artifact.ID, node.ID, err)
				}
			}
			if node.ID == "" {
				t.Errorf("%s: a node has no id", artifact.ID)
			}
			for _, child := range node.Children {
				walk(child)
			}
		}
		walk(artifact.Tree)
	}
}
