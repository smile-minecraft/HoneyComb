package studio

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	windowBounds := ui.Rect{W: DefaultWindowWidth, H: DefaultWindowHeight}
	assertInWindow := func(name, label string, r ui.Rect) {
		t.Helper()
		if r.W <= 0 || r.H <= 0 {
			t.Fatalf("%s: %q has zero-sized bounds %+v", name, label, r)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.W > windowBounds.W+1 || r.Y+r.H > windowBounds.H+1 {
			t.Fatalf("%s: %q bounds %+v exceed window %+v", name, label, r, windowBounds)
		}
	}

	snapshotDir := os.Getenv("HONEYCOMB_UI_SNAPSHOT_DIR")
	assertFrame := func(name string) {
		t.Helper()
		tt.Frame()
		img := tt.Image()
		if !isNonEmptyRenderedImage(img) {
			t.Fatalf("%s: rendered image is empty or uniform", name)
		}
		if img.Bounds().Dx() != DefaultWindowWidth || img.Bounds().Dy() != DefaultWindowHeight {
			t.Fatalf("%s: image size = %dx%d, want %dx%d", name, img.Bounds().Dx(), img.Bounds().Dy(), DefaultWindowWidth, DefaultWindowHeight)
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
	addTaskRect, ok := tt.Find("Add task")
	if !ok {
		t.Fatal("02-task-board: Add task button not found in layout")
	}
	assertInWindow("02-task-board", "Add task", addTaskRect)
	if addTaskRect.H < 24 {
		t.Fatalf("02-task-board: Add task button height = %.1f, want >= 24", addTaskRect.H)
	}
	model.closeTaskComposer()

	// 3. Failed send preserves unsent draft in its original conversation.
	if _, err := model.Shell().SelectChannel("sess-a"); err != nil {
		t.Fatalf("SelectChannel(sess-a): %v", err)
	}
	model.refresh()
	tt.Frame()
	model.sendMessageAttachments("Keep this draft in A", nil)

	if _, err := model.Shell().SelectChannel("sess-b"); err != nil {
		t.Fatalf("SelectChannel(sess-b): %v", err)
	}
	model.setComposerDraft("Draft in B")
	model.refresh()
	deadline := time.Now().Add(5 * time.Second)
	for model.sessionDrafts["sess-a"] != "Keep this draft in A" {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for failed send to restore sess-a draft (got %q)", model.sessionDrafts["sess-a"])
		}
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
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
	// Verify settings section tabs preserve >= tabHeight (32px) hit area, stay
	// within window bounds, and do not overlap sibling tabs in the tab row.
	var sectionTabRects []ui.Rect
	var sectionTabNames []string
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleTab || info.Offscreen {
			continue
		}
		assertInWindow("04-settings", info.Name, info.Bounds)
		if strings.HasPrefix(info.Name, "Settings section ") {
			if info.Bounds.H < tabHeight {
				t.Fatalf("04-settings: settings tab %q height = %.1f, want >= %d", info.Name, info.Bounds.H, tabHeight)
			}
			sectionTabRects = append(sectionTabRects, info.Bounds)
			sectionTabNames = append(sectionTabNames, info.Name)
		}
	}
	if len(sectionTabRects) < 2 {
		t.Fatalf("04-settings: expected at least 2 Appearance section tabs, found %v", sectionTabNames)
	}
	for i := 0; i < len(sectionTabRects); i++ {
		for j := i + 1; j < len(sectionTabRects); j++ {
			if !sectionTabRects[i].Intersect(sectionTabRects[j]).Empty() {
				t.Fatalf("04-settings: tabs %q (%+v) and %q (%+v) overlap",
					sectionTabNames[i], sectionTabRects[i], sectionTabNames[j], sectionTabRects[j])
			}
		}
	}
}

// TestStudioTabHeightMatchesFrameConstant guards against silent tab hit-area
// regressions between uikit.Tab and studio's frame.go tabHeight constant (32px).
func TestStudioTabHeightMatchesFrameConstant(t *testing.T) {
	model := standaloneWindow(t)
	tt := ui.NewTester(func() {
		tabRow().Children(func() {
			model.tab("Overview", func() bool { return true }, func() {})
			model.tab("Details", func() bool { return false }, func() {})
		})
	}, 360, 80)
	t.Cleanup(tt.Close)
	tt.Frame()

	overview, okA := tt.Find("Overview")
	details, okB := tt.Find("Details")
	if !okA || !okB {
		t.Fatalf("tabs missing from layout: overview=%v details=%v", okA, okB)
	}
	if overview.H != tabHeight || details.H != tabHeight {
		t.Fatalf("tab heights = (%.1f, %.1f), want %d", overview.H, details.H, tabHeight)
	}
	if overview.W <= 0 || details.W <= 0 {
		t.Fatalf("tab has zero width: overview=%+v details=%+v", overview, details)
	}
	if !overview.Intersect(details).Empty() {
		t.Fatalf("tabs overlap: overview=%+v details=%+v", overview, details)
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
