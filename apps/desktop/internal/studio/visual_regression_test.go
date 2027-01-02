package studio

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestInteractiveVisualRegression exercises the core desktop Studio journeys
// headlessly through ui.Tester:
//  1. 3+ project switching via supported rail accents
//  2. Opening the task board and its New task form
//  3. Failed message send preserving the draft in its original conversation
//  4. Opening the settings overlay and navigating its sections
//
// When HONEYCOMB_UI_SNAPSHOT_DIR is set, each rendered frame is written as a
// PNG snapshot for manual or CI inspection.
func TestInteractiveVisualRegression(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.failSend("offline")
	model := planCardLiveModel(t, host)
	t.Cleanup(model.Close)

	now := fixedNow()
	snap := daemonlink.Snapshot{
		Projects: []daemonlink.Project{
			{ID: "proj-alpha", Name: "Alpha", RootPath: t.TempDir()},
			{ID: "proj-beta", Name: "Beta", RootPath: t.TempDir()},
			{ID: "proj-gamma", Name: "Gamma", RootPath: t.TempDir()},
		},
		Sessions: []daemonlink.Session{
			{ID: "sess-a", ProjectID: "proj-alpha", Title: "Alpha Lead", Agent: "claude-code", Tier: string(protocol.TierLead)},
			{ID: "sess-b", ProjectID: "proj-alpha", Title: "Alpha Review", Agent: "codex", Tier: string(protocol.TierLead)},
			{ID: "sess-c", ProjectID: "proj-gamma", Title: "Gamma Build", Agent: "claude-code", Tier: string(protocol.TierLead)},
		},
		Work: []daemonlink.Work{
			{WorkID: "work-1", ProjectID: "proj-alpha", Title: "Split Studio panels", Status: string(protocol.WorkStatusOpen), Priority: string(protocol.PriorityHigh), Version: 1, CreatedAt: now, UpdatedAt: now},
			{WorkID: "work-2", ProjectID: "proj-alpha", Title: "Verify multi-project rail", Status: string(protocol.WorkStatusInProgress), Priority: string(protocol.PriorityNormal), Version: 1, CreatedAt: now, UpdatedAt: now},
		},
	}
	if err := model.applySnapshot(snap); err != nil {
		t.Fatalf("applySnapshot(3 projects): %v", err)
	}

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{
		Dark: true,
		Now:  now,
	})
	t.Cleanup(tt.Close)
	tt.Frame()

	snapshotDir := os.Getenv("HONEYCOMB_UI_SNAPSHOT_DIR")
	assertFrame := func(name string) {
		t.Helper()
		tt.Frame()
		img := tt.Image()
		if !isNonEmptyRenderedImage(img) {
			t.Fatalf("%s: rendered image is empty or uniform", name)
		}
		if snapshotDir != "" {
			if err := os.MkdirAll(snapshotDir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", snapshotDir, err)
			}
			outPath := filepath.Join(snapshotDir, name+".png")
			f, err := os.Create(outPath)
			if err != nil {
				t.Fatalf("create snapshot %s: %v", outPath, err)
			}
			if err := png.Encode(f, img); err != nil {
				_ = f.Close()
				t.Fatalf("encode snapshot %s: %v", outPath, err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("close snapshot %s: %v", outPath, err)
			}
		}
	}

	// 1. Multi-project switching across all 3 projects.
	for _, projectID := range []string{"proj-beta", "proj-gamma", "proj-alpha"} {
		if _, err := model.Shell().SelectProject(projectID); err != nil {
			t.Fatalf("SelectProject(%s): %v", projectID, err)
		}
		if err := model.applySnapshot(snap); err != nil {
			t.Fatalf("applySnapshot after SelectProject(%s): %v", projectID, err)
		}
		model.refresh()
		if got := model.Shell().Rail().ActiveProjectID(); got != projectID {
			t.Fatalf("active project = %q, want %q", got, projectID)
		}
	}
	assertFrame("01-multi-project")

	// 2. Open the task board and its New task form.
	if _, err := model.Shell().SelectChannel(sidebar.ChannelTaskBoardID); err != nil {
		t.Fatalf("SelectChannel(task-board): %v", err)
	}
	model.refresh()
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("stage view = %q, want %q", got, stage.ViewKanban)
	}
	model.toggleTaskComposer()
	assertFrame("02-task-board")
	if !tt.HasText("Add task") {
		t.Fatalf("task board composer missing Add task button in %v", tt.Texts())
	}
	model.closeTaskComposer()

	// 3. Failed send preserves unsent draft in its original conversation.
	if _, err := model.Shell().SelectChannel("sess-a"); err != nil {
		t.Fatalf("SelectChannel(sess-a): %v", err)
	}
	model.refresh()
	tt.Frame()
	pending := make(chan func(), 2)
	prevPost := model.post
	model.post = func(fn func()) { pending <- fn }
	model.sendMessageAttachments("Keep this draft in A", nil)
	applyFailure := <-pending
	model.post = prevPost

	if _, err := model.Shell().SelectChannel("sess-b"); err != nil {
		t.Fatalf("SelectChannel(sess-b): %v", err)
	}
	model.setComposerDraft("Draft in B")
	model.refresh()
	applyFailure()
	if got := model.composerDraft.Peek(); got != "Draft in B" {
		t.Fatalf("sess-b draft = %q, want %q", got, "Draft in B")
	}
	if _, err := model.Shell().SelectChannel("sess-a"); err != nil {
		t.Fatalf("SelectChannel(sess-a return): %v", err)
	}
	model.refresh()
	if got := model.composerDraft.Peek(); got != "Keep this draft in A" {
		t.Fatalf("sess-a draft = %q, want %q", got, "Keep this draft in A")
	}
	assertFrame("03-failed-send-draft")

	// 4. Open settings and navigate to Appearance -> Typography.
	model.Shell().OpenSettings()
	model.selectSettings(settingsTabAppearance, "Typography")
	model.refresh()
	assertFrame("04-settings")
	if !model.Shell().SettingsOpen() {
		t.Fatal("settings overlay did not remain open")
	}
	if !tt.HasText("Appearance") {
		t.Fatalf("settings overlay missing Appearance label in %v", tt.Texts())
	}
}

func isNonEmptyRenderedImage(img image.Image) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	if b.Empty() {
		return false
	}
	first := img.At(b.Min.X, b.Min.Y)
	stepX := max(1, b.Dx()/32)
	stepY := max(1, b.Dy()/32)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			if img.At(x, y) != first {
				return true
			}
		}
	}
	return false
}
