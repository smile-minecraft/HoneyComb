package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fixedClock is the deterministic clock every shell test injects.
func fixedClock() time.Time {
	return time.Date(2024, 5, 20, 9, 30, 0, 0, time.UTC)
}

// The scanned theme fixture points the honey accent at a colour no built-in
// preset uses, so a test can tell a pinned accent from the theme's own.
const (
	customHoneyThemeID      = "test-honey-override"
	customHoneyAccentValue  = "#39D353"
	customHoneyThemeFixture = `{
  "name": "Test Honey Override",
  "type": "dark",
  "colors": {
    "editor.background": "#12121A",
    "editor.foreground": "#EDEDF5",
    "honeycomb.amber": "#39D353"
  }
}`
)

// testThemeEntries writes the scanned theme fixture into a temporary directory
// and returns the catalog the settings window offers next to the presets.
func testThemeEntries(t *testing.T) []theme.ThemeEntry {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "test-honey-override.json")
	if err := os.WriteFile(path, []byte(customHoneyThemeFixture), 0o600); err != nil {
		t.Fatalf("write theme fixture: %v", err)
	}
	return []theme.ThemeEntry{{
		ID:     customHoneyThemeID,
		Name:   "Test Honey Override",
		Kind:   theme.KindDark,
		Source: theme.SourceCustom,
		Path:   path,
		Root:   dir,
	}}
}

// testProjects are the rail project slots of a test shell.
func testProjects() []rail.ProjectSlot {
	return []rail.ProjectSlot{
		{ID: "proj-alpha", Name: "Alpha", Icon: "hexagon", Accent: "accentHoney"},
		{ID: "proj-beta", Name: "Beta", Icon: "hexagon", Accent: "accentBot"},
	}
}

// testSessions are the main agent sessions of the sidebar.
func testSessions() []sidebar.Session {
	return []sidebar.Session{
		{ID: "sess-alpha-1", Title: "Assemble the deck", Tier: protocol.TierLead, Running: true, Icon: sidebar.IconSession, Unread: 2},
		{ID: "sess-alpha-2", Title: "Theme hot switch", Tier: protocol.TierSubagent, Icon: sidebar.IconSession},
	}
}

// testBots are the bot direct message entries of the sidebar.
func testBots() []sidebar.BotDM {
	return []sidebar.BotDM{
		{ID: "bot-reviewer", Title: "Reviewer Bee", Detail: "waiting for review", Online: true, Unread: 1},
		{ID: "bot-planner", Title: "Planner Bee", Detail: "idle"},
	}
}

// testScripts are the project scripts of the usage drawer.
func testScripts() []usage.ProjectScript {
	return []usage.ProjectScript{
		{ID: "script-test", Name: "Test", Command: "go test ./..."},
		{ID: "script-build", Name: "Build", Command: "go build ./..."},
	}
}

// testPlugins are the installed plugin manifests.
func testPlugins() []protocol.PluginManifest {
	return []protocol.PluginManifest{
		{
			ID:          "board-notes",
			Name:        "Board Notes",
			Version:     "1.2.0",
			Description: "Shows review notes next to the task board.",
			Runtime:     protocol.PluginRuntimeSobek,
			Entry:       "notes/index.js",
			Permissions: protocol.PluginPermissions{UI: []string{"panel", "badge"}},
			Contributes: protocol.PluginContributes{
				Channels: []protocol.PluginChannelContribution{
					{ID: "notes-board", Section: "overview", Title: "Notes", Icon: "plugin"},
				},
				Surfaces: []protocol.PluginSurfaceContribution{
					{ID: "notes", Title: "Notes", Shortcut: "N"},
				},
				UsageActions: []protocol.PluginUsageActionContribution{
					{ID: "notes-open", Section: "tools", Title: "Open notes", Command: "notes.open"},
				},
				Commands: []protocol.PluginCommandContribution{
					{ID: "notes.open", Title: "Open Board Notes", Category: "Plugins", Keybinding: "N"},
				},
			},
		},
		{
			ID:          "deploy-bridge",
			Name:        "Deploy Bridge",
			Version:     "0.4.1",
			Description: "Publishes the worktree to a remote host.",
			Runtime:     protocol.PluginRuntimeWasm,
			Entry:       "deploy/bridge.wasm",
			Permissions: protocol.PluginPermissions{
				UI:        []string{"panel"},
				Workspace: []string{"read-worktree", "write-dist"},
				Network:   []string{"publish-host"},
			},
			Contributes: protocol.PluginContributes{
				Commands: []protocol.PluginCommandContribution{
					{ID: "deploy.now", Title: "Deploy Current Worktree", Category: "Deploy"},
				},
			},
		},
	}
}

// testUsageSnapshot is a valid usage panel projection.
func testUsageSnapshot() protocol.UsageAndContextSnapshot {
	return protocol.UsageAndContextSnapshot{
		SessionID: "sess-alpha-1",
		ProjectID: "proj-alpha",
		Context: protocol.ContextThreshold{
			UsedTokens:              42000,
			MaxTokens:               200000,
			Percent:                 21,
			PruneThresholdPercent:   60,
			CompactThresholdPercent: 80,
		},
		Quotas: []protocol.QuotaBucket{
			{Provider: "studio", Label: "Weekly", Window: protocol.QuotaWindowWeekly, Used: 12, Limit: 40, Percent: 30, PaceMarkerPercent: 25},
		},
		Git: &protocol.GitStatusSummary{
			Branch:           "feat/desktop-studio-assembly",
			WorktreePath:     "/tmp/worktree",
			UncommittedFiles: 3,
			Additions:        120,
			Deletions:        18,
		},
		UpdatedAt: fixedClock(),
	}
}

// testHexSnapshot is a valid hex map projection with two tiles.
func testHexSnapshot() protocol.PlanHexMapSnapshot {
	return protocol.PlanHexMapSnapshot{
		ProjectID: "proj-alpha",
		PlanID:    "roadmap-alpha",
		PlanTitle: "Studio assembly",
		Tiles: []protocol.HexTile{
			{
				Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-a", ShortTitle: "Assemble shell",
				State: protocol.HexTileInProgress,
				Bee: &protocol.WorkBeeInstance{
					RunID: "run-a", Name: "Worker Bee", Role: "implementer",
					Variant: protocol.BeeVisualWorkerAmber, Status: protocol.WorkBeeStatusRunning,
					ElapsedMs: 61000,
				},
			},
			{
				Coord: protocol.AxialCoord{Q: 1, R: 0}, WorkID: "task-b", ShortTitle: "Review shell",
				State: protocol.HexTileReview,
			},
		},
		UpdatedAt: fixedClock(),
	}
}

// testWorkItems are the kanban work items, one per lifecycle column.
func testWorkItems() []protocol.WorkItem {
	items := []protocol.WorkItem{
		{ID: "task-a", Title: "Assemble shell", WorkType: protocol.WorkTypeFeature, Status: protocol.WorkStatusInProgress, Priority: protocol.PriorityNormal},
		{ID: "task-b", Title: "Review shell", WorkType: protocol.WorkTypeFeature, Status: protocol.WorkStatusReview, Priority: protocol.PriorityNormal},
		{ID: "work-c", Title: "Ship shell", WorkType: protocol.WorkTypeFeature, Status: protocol.WorkStatusOpen, Priority: protocol.PriorityNormal},
	}
	return items
}

// newTestShell assembles a shell backed by a temporary config directory.
func newTestShell(t *testing.T) *Shell {
	t.Helper()
	shell, err := NewShell(testShellOptions(t))
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	return shell
}

// testShellOptions builds the options a test shell is assembled from.
func testShellOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		ConfigPath:   t.TempDir() + "/studio.json",
		ThemeEntries: testThemeEntries(t),
		Projects:     testProjects(),
		Sessions:     testSessions(),
		Bots:         testBots(),
		Scripts:      testScripts(),
		Plugins:      testPlugins(),
		Platform:     PlatformLinux,
		Now:          fixedClock,
	}
}
