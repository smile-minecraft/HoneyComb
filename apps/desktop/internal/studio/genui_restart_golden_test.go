package studio

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// studioRestartGoldenPath is the shared restart snapshot fixture the daemon
// acceptance test compares its restarted daemon against: the genui.snapshot of
// the boot that replaced the seeded one, carrying the cards it restored and the
// approval it serves decided. The desktop feed replays the very file the daemon
// side wrote.
const studioRestartGoldenPath = "../../../../honeycomb/cmd/honeycombd/testdata/genui_restart_snapshot.golden.json"

// readStudioRestartGolden decodes the shared restart snapshot the way a window
// receives it after the daemon came back on a new boot.
func readStudioRestartGolden(t *testing.T) protocol.GenUISnapshot {
	t.Helper()
	raw, err := os.ReadFile(studioRestartGoldenPath)
	if err != nil {
		t.Fatalf("read the shared restart snapshot %s: %v", studioRestartGoldenPath, err)
	}
	var snapshot protocol.GenUISnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode the shared restart snapshot: %v", err)
	}
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("the shared restart snapshot is not valid: %v", err)
	}
	return snapshot
}

// studioRestartApproval decodes the approval of one artifact tree, if the
// artifact carries an approval at all.
func studioRestartApproval(t *testing.T, node protocol.DeclarativeUINode) (protocol.ApprovalProps, bool) {
	t.Helper()
	if node.Type == protocol.UINodeApproval && len(node.Props) > 0 {
		var props protocol.ApprovalProps
		if err := json.Unmarshal(node.Props, &props); err != nil {
			t.Fatalf("decode the approval of node %s: %v", node.ID, err)
		}
		return props, true
	}
	for _, child := range node.Children {
		if props, ok := studioRestartApproval(t, child); ok {
			return props, true
		}
	}
	return protocol.ApprovalProps{}, false
}

// TestFeedRestoresTheDecidedCardOfTheSharedRestartSnapshot replays the restart
// snapshot fixture into the desktop feed: the feed of the boot that is gone
// adopts the snapshot of the boot that replaced it, resets its cursor to the
// new boot's sequence numbers, drops the card of the old boot and holds the
// card the new boot restored with the approval the host decided.
func TestFeedRestoresTheDecidedCardOfTheSharedRestartSnapshot(t *testing.T) {
	restart := readStudioRestartGolden(t)
	if len(restart.Artifacts) == 0 {
		t.Fatal("the shared restart snapshot carries no card to restore")
	}
	model := genuiSyncModel(t)
	before := feedArtifact(t, "art_feed_before_restart", protocol.UISurfaceInline, "sess_feed_before_restart", 3)
	if applied, _, _ := model.genui.ApplySnapshot(protocol.GenUISnapshot{
		BootID: "boot-before-restart", LastSeq: 12, Artifacts: []protocol.UIArtifact{before},
	}); !applied {
		t.Fatal("the feed refused the snapshot of the boot before the restart")
	}

	applied, stale, dropped := model.genui.ApplySnapshot(restart)
	if !applied || stale {
		t.Fatalf("ApplySnapshot(restart) = applied %t, stale %t, want the snapshot of the new boot applied", applied, stale)
	}
	if len(dropped) != 1 || dropped[0] != before.ID {
		t.Fatalf("dropped after the restart = %v, want only the card of the old boot %q", dropped, before.ID)
	}
	bootID, lastSeq := model.genui.Cursor()
	if bootID != restart.BootID || lastSeq != restart.LastSeq {
		t.Fatalf("Cursor() after the restart = %q at %d, want %q at %d", bootID, lastSeq, restart.BootID, restart.LastSeq)
	}
	if model.genui.Len() != len(restart.Artifacts) {
		t.Fatalf("Len() after the restart = %d, want the %d restored cards", model.genui.Len(), len(restart.Artifacts))
	}
	for _, want := range restart.Artifacts {
		held, ok := model.genui.Artifact(want.ID)
		if !ok || held.Revision != want.Revision {
			t.Fatalf("restored card %s = %+v, %v, want the revision %d the new boot serves", want.ID, held, ok, want.Revision)
		}
	}

	decidedID := ""
	for _, want := range restart.Artifacts {
		if props, ok := studioRestartApproval(t, want.Tree); ok && props.Status == protocol.ApprovalStatusApproved {
			decidedID = want.ID
		}
	}
	if decidedID == "" {
		t.Fatal("the shared restart snapshot serves no card with a decided approval")
	}
	restored, held := model.genui.Artifact(decidedID)
	if !held {
		t.Fatalf("the feed dropped the decided card %s the restarted daemon restored", decidedID)
	}
	props, ok := studioRestartApproval(t, restored.Tree)
	if !ok || props.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("restored approval of %s = %+v, %v, want the approval the host decided", decidedID, props, ok)
	}
}
