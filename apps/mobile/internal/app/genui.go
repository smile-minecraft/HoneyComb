package app

import (
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// GenUI returns the companion's view of the declarative GenUI surfaces
// honeycombd serves: the artifacts of the current broker boot, the decision
// cards that wait for a human, and the actions the operator raised on them.
func (c *Controller) GenUI() *genui.Store { return c.genui }

// ApplyGenUISnapshot replaces the held GenUI surfaces with one genui.snapshot
// answer. The session calls it when it pairs and again after every broker boot
// change, because sequence numbers restart there and a patch from the new boot
// can not be placed on the artifacts of the old one.
func (c *Controller) ApplyGenUISnapshot(snapshot protocol.GenUISnapshot) error {
	return c.genui.ApplySnapshot(snapshot)
}

// ResetGenUIBoot drops every GenUI surface of the broker boot that is gone and
// adopts the boot that replaced it. The session calls it before it refetches
// the snapshot of the new boot, so the artifacts of the old one can never
// outlive their boot: revisions and sequence numbers restart with the boot, and
// a failure of the snapshot refetch must not keep a dead card on screen. It
// returns how many artifacts were dropped.
func (c *Controller) ResetGenUIBoot(bootID string) int {
	return c.genui.ResetBoot(bootID)
}

// DecisionCards returns up to limit agent generated cards that wait for a human
// decision, the most urgent first. limit is clamped to the 1..3 cards the
// Approvals and Bots screens aggregate.
func (c *Controller) DecisionCards(limit int) []genui.DecisionCard {
	return c.genui.DecisionCards(limit)
}

// isGenUIEventKind reports whether an event carries a GenUI surface change.
func isGenUIEventKind(kind string) bool {
	switch protocol.GenUIEventType(kind) {
	case protocol.GenUIEventArtifactUpserted,
		protocol.GenUIEventArtifactPatched,
		protocol.GenUIEventArtifactClosed,
		protocol.GenUIEventActionResolved:
		return true
	default:
		return false
	}
}
