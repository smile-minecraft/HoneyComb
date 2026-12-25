package studio

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Demo is the built-in sample workspace the first Studio build shows while it
// runs without a honeycombd daemon: two projects, live agent sessions, domain
// bots, a plan of tasks across every lifecycle state, a transcript with
// collapsible work groups, a small worktree with file contents and a diff,
// and the usage meters of the active session.
type Demo struct {
	Projects      []rail.ProjectSlot
	Sessions      []sidebar.Session
	Bots          []sidebar.BotDM
	Scripts       []usage.ProjectScript
	Plugins       []protocol.PluginManifest
	HexMap        protocol.PlanHexMapSnapshot
	WorkItems     []protocol.WorkItem
	Messages      []stage.BotMessage
	WorkGroups    []protocol.TurnWorkGroup
	Usage         protocol.UsageAndContextSnapshot
	Notifications []app.Notification
	Files         []deck.FileEntry
	Contents      map[string]string
	DiffPath      string
	DiffOld       string
	DiffNew       string
	PreviewURL    string
	// Artifacts are the GenUI cards the demo workspace holds: the inline cards
	// its studio-native transcript embeds and the surfaces its overlays open.
	Artifacts []protocol.UIArtifact
	// Directive is the Intellect finding the demo workspace hands the
	// controller at start, so the suggestion strip of a window with no daemon
	// explains one finding the way a live window does.
	Directive protocol.IntellectDirective
}

// demoProjectID is the project the demo workspace opens on.
const demoProjectID = "honeycomb"

// NewDemo builds the sample workspace with timestamps relative to now.
func NewDemo(now time.Time) Demo {
	started := now.Add(-9*time.Minute - 40*time.Second)
	ended := now.Add(-2 * time.Minute)
	return Demo{
		Projects: []rail.ProjectSlot{
			{ID: demoProjectID, Name: "HoneyComb", Icon: "hexagon", Accent: "accentHoney"},
			{ID: "workbee", Name: "WorkBee", Icon: "hexagon", Accent: "accentBot"},
		},
		Sessions: []sidebar.Session{
			{ID: "studio-native", Title: "studio-native-app", Agent: "claude", Tier: protocol.TierLead, Running: true, Icon: sidebar.IconSession, Unread: 2},
			{ID: "hivework-events", Title: "hivework-events", Agent: "opencode", Tier: protocol.TierLead, Icon: sidebar.IconSession},
			{ID: "workbee-release", Title: "workbee-release", Agent: "workbee", Tier: protocol.TierSubagent, Running: true, Icon: sidebar.IconSession},
			{ID: "theme-engine", Title: "theme-engine-review", Agent: "codex", Tier: protocol.TierSubagent, Icon: sidebar.IconSession, Unread: 1},
		},
		Bots: []sidebar.BotDM{
			{ID: "bot-dorothy", Title: "Dorothy", Detail: "Daily planning bot", Online: true, Unread: 3},
			{ID: "bot-openkodo", Title: "OpenKodo", Detail: "Code review bot", Online: true},
			{ID: "bot-life", Title: "Life Desk", Detail: "Personal errands", Unread: 1},
			{ID: "bot-study", Title: "Study Room", Detail: "Learning companion"},
		},
		Scripts: []usage.ProjectScript{
			{ID: "check", Name: "Check", Command: "scripts/check.sh"},
			{ID: "verify", Name: "Verify", Command: "scripts/verify.sh"},
		},
		Plugins:       demoPlugins(),
		HexMap:        demoHexMap(now),
		WorkItems:     demoWorkItems(),
		Messages:      demoMessages(started),
		WorkGroups:    demoWorkGroups(started, ended),
		Usage:         demoUsage(now),
		Notifications: demoNotifications(now),
		Files:         demoFiles(),
		Contents:      demoContents(),
		DiffPath:      "apps/desktop/internal/studio/view.go",
		DiffOld:       demoDiffOld,
		DiffNew:       demoDiffNew,
		PreviewURL:    "http://localhost:5173/",
		Artifacts:     demoGenUIArtifacts(now),
		Directive:     demoIntellectDirective(now),
	}
}

// Options returns the shell options of the demo workspace.
func (d Demo) Options(now func() time.Time, platform app.Platform) app.Options {
	cfg := app.DefaultConfig()
	cfg.Layout.WindowWidth = DefaultWindowWidth
	cfg.Layout.WindowHeight = DefaultWindowHeight
	return app.Options{
		Config:   cfg,
		Projects: d.Projects,
		Sessions: d.Sessions,
		Bots:     d.Bots,
		Scripts:  d.Scripts,
		Plugins:  d.Plugins,
		Platform: platform,
		Now:      now,
	}
}

// NewDemoShell assembles an in-memory shell loaded with the demo workspace.
// Nothing is persisted: the shell has no config path and no daemon.
func NewDemoShell(now func() time.Time, platform app.Platform) (*app.Shell, Demo, error) {
	if now == nil {
		now = time.Now
	}
	demo := NewDemo(now())
	shell, err := app.NewShell(demo.Options(now, platform))
	if err != nil {
		return nil, Demo{}, fmt.Errorf("studio: assemble demo shell: %w", err)
	}
	if err := demo.Load(shell); err != nil {
		return nil, Demo{}, err
	}
	return shell, demo, nil
}

// Load feeds the demo snapshots into a shell through its public API, the same
// path the daemon client takes.
func (d Demo) Load(shell *app.Shell) error {
	if _, err := shell.SelectProject(demoProjectID); err != nil {
		return fmt.Errorf("studio: select demo project: %w", err)
	}
	shell.ApplyHexMapSnapshot(d.HexMap)
	shell.ApplyWorkItems(d.WorkItems)
	conversation := shell.Stage().Conversation()
	for _, message := range d.Messages {
		conversation.AppendMessage(message)
	}
	for _, group := range d.WorkGroups {
		shell.Stage().UpsertWorkGroup(group)
	}
	if err := shell.ApplyUsageSnapshot(d.Usage); err != nil {
		return fmt.Errorf("studio: apply demo usage: %w", err)
	}
	for _, notification := range d.Notifications {
		if err := shell.PushNotification(notification); err != nil {
			return fmt.Errorf("studio: push demo notification: %w", err)
		}
	}
	files := shell.Deck().Files()
	if err := files.Load(d.Files); err != nil {
		return fmt.Errorf("studio: load demo files: %w", err)
	}
	for path, content := range d.Contents {
		shell.Deck().SetFileContent(path, content)
	}
	for _, dir := range d.expandedDirs() {
		if _, err := files.Expand(dir); err != nil {
			return fmt.Errorf("studio: expand demo dir %s: %w", dir, err)
		}
	}
	shell.Deck().Editor().LoadUnifiedDiff(d.DiffPath, d.unifiedDiff())
	if err := shell.Deck().Browser().Navigate(d.PreviewURL); err != nil {
		return fmt.Errorf("studio: open demo preview: %w", err)
	}
	if _, err := shell.Deck().FileClick("apps/desktop/internal/studio/view.go"); err != nil {
		return fmt.Errorf("studio: preview demo file: %w", err)
	}
	return nil
}

// expandedDirs lists the directories open in the files tree at start, parents
// first, so every opened directory is visible.
func (d Demo) expandedDirs() []string {
	seen := map[string]bool{}
	var dirs []string
	for _, entry := range d.Files {
		if !strings.HasPrefix(entry.Path, "apps/desktop/internal/studio/") {
			continue
		}
		segments := strings.Split(entry.Path, "/")
		for i := 1; i < len(segments); i++ {
			dir := strings.Join(segments[:i], "/")
			if !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], "/") < strings.Count(dirs[j], "/")
	})
	return dirs
}

// unifiedDiff renders the demo change as a unified diff for the deck model.
func (d Demo) unifiedDiff() string {
	return "--- a/" + d.DiffPath + "\n+++ b/" + d.DiffPath + "\n" + demoUnifiedHunk
}

func demoPlugins() []protocol.PluginManifest {
	return []protocol.PluginManifest{{
		ID:          "scorecard",
		Name:        "Scorecard",
		Version:     "0.3.0",
		Description: "Adds a project scorecard channel and a review notes surface.",
		Runtime:     protocol.PluginRuntimeSobek,
		Entry:       "scorecard/index.js",
		Permissions: protocol.PluginPermissions{UI: []string{"panel", "badge"}},
		Contributes: protocol.PluginContributes{
			Channels: []protocol.PluginChannelContribution{
				{ID: "scorecard", Section: "overview", Title: "Scorecard", Icon: "plugin"},
				{ID: "docs-hub", Section: "plugin-channels", Title: "docs-hub", Icon: "plugin"},
			},
			Surfaces: []protocol.PluginSurfaceContribution{
				{ID: "review-notes", Title: "Review notes", Shortcut: "N"},
			},
			UsageActions: []protocol.PluginUsageActionContribution{
				{ID: "scorecard-open", Section: "meters", Title: "Open scorecard", Command: "scorecard.open"},
			},
			Commands: []protocol.PluginCommandContribution{
				{ID: "scorecard.open", Title: "Open Scorecard", Category: "Scorecard"},
			},
		},
	}}
}

func demoHexMap(now time.Time) protocol.PlanHexMapSnapshot {
	tile := func(q, r int, id, title string, state protocol.HexTileState, bee *protocol.WorkBeeInstance) protocol.HexTile {
		return protocol.HexTile{Coord: protocol.AxialCoord{Q: q, R: r}, WorkID: id, ShortTitle: title, State: state, Bee: bee}
	}
	claudeBee := &protocol.WorkBeeInstance{
		RunID: "run-claude", Name: "Claude", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualWorkerAmber,
		Model: "claude-opus-4-6", TaskID: "stage-canvas", CurrentStep: "Reviewing layout guidelines",
		Status: protocol.WorkBeeStatusIdle, ElapsedMs: (5 * time.Minute).Milliseconds(),
		BranchName: "feat/stage-canvas", ContextPercent: 62, Steps: 18, MaxSteps: 30, Action: "idle",
	}
	gptBee := &protocol.WorkBeeInstance{
		RunID: "run-gpt", Name: "GPT", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualWorkerAmber,
		Model: "gpt-5.3-codex", TaskID: "rail-view", CurrentStep: "Running desktop test suite",
		Status: protocol.WorkBeeStatusRunning, ElapsedMs: (3 * time.Minute).Milliseconds(),
		BranchName: "feat/rail-view", ContextPercent: 48, Steps: 14, MaxSteps: 30, Action: "running",
	}
	deepseekBee := &protocol.WorkBeeInstance{
		RunID: "run-deepseek", Name: "DeepSeek", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualWorkerAmber,
		Model: "deepseek-r1", TaskID: "sidebar-view", CurrentStep: "Writing state transitions",
		Status: protocol.WorkBeeStatusRunning, ElapsedMs: (4 * time.Minute).Milliseconds(),
		BranchName: "feat/sidebar-view", ContextPercent: 54, Steps: 16, MaxSteps: 30, Action: "coding",
	}
	qwenBee := &protocol.WorkBeeInstance{
		RunID: "run-qwen", Name: "Qwen", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualWorkerAmber,
		Model: "qwen-3-coder", TaskID: "theme-switch", CurrentStep: "Planning palette tokens",
		Status: protocol.WorkBeeStatusRunning, ElapsedMs: (2 * time.Minute).Milliseconds(),
		BranchName: "feat/theme-switch", ContextPercent: 36, Steps: 9, MaxSteps: 25, Action: "thinking",
	}
	geminiLead := &protocol.WorkBeeInstance{
		RunID: "run-lead", Name: "Gemini Lead", Role: protocol.RunRoleLead, Variant: protocol.BeeVisualReviewerBlue,
		Model: "gemini-4-hydrogen", TaskID: "native-window", CurrentStep: "Inspecting subtask diffs",
		Status: protocol.WorkBeeStatusReviewing, ElapsedMs: (6 * time.Minute).Milliseconds(),
		BranchName: "feat/native-window", ContextPercent: 44, Steps: 12, MaxSteps: 40, Action: "inspecting", IsLead: true,
	}
	glmBee := &protocol.WorkBeeInstance{
		RunID: "run-glm", Name: "GLM", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualWorkerAmber,
		Model: "glm-4.5", TaskID: "usage-drawer", CurrentStep: "Verifying quota checklist",
		Status: protocol.WorkBeeStatusRunning, ElapsedMs: (7 * time.Minute).Milliseconds(),
		BranchName: "feat/usage-drawer", ContextPercent: 72, Steps: 21, MaxSteps: 30, Action: "coding",
	}
	workbeeBlocked := &protocol.WorkBeeInstance{
		RunID: "run-halted", Name: "WorkBee", Role: protocol.RunRoleWorker, Variant: protocol.BeeVisualHaltedGray,
		Model: "group/workbee", TaskID: "daemon-link", CurrentStep: "Waiting for the socket path",
		Status: protocol.WorkBeeStatusBlocked, ElapsedMs: (12 * time.Minute).Milliseconds(),
		BranchName: "feat/daemon-link", ContextPercent: 84, Steps: 28, MaxSteps: 30, Action: "blocked",
	}
	return protocol.PlanHexMapSnapshot{
		ProjectID: demoProjectID,
		PlanID:    "studio-m5",
		PlanTitle: "Studio native app",
		Tiles: []protocol.HexTile{
			// Symmetric 7-cell honeycomb: Lead Gemini at center (0,0) surrounded by 6 subagents.
			tile(0, 0, "native-window", "Native window", protocol.HexTileReview, geminiLead),
			tile(0, -1, "stage-canvas", "Stage canvas", protocol.HexTileInProgress, claudeBee),
			tile(1, -1, "rail-view", "Rail view", protocol.HexTileInProgress, gptBee),
			tile(1, 0, "sidebar-view", "Sidebar view", protocol.HexTileInProgress, deepseekBee),
			tile(-1, 0, "theme-switch", "Theme switch", protocol.HexTileInProgress, qwenBee),
			tile(-1, 1, "usage-drawer", "Usage drawer", protocol.HexTileInProgress, glmBee),
			tile(0, 1, "daemon-link", "Daemon link", protocol.HexTileBlocked, workbeeBlocked),
		},
		UpdatedAt: now,
	}
}

func demoWorkItems() []protocol.WorkItem {
	item := func(id, title string, status protocol.WorkStatus, priority protocol.Priority, owner string, acceptance ...string) protocol.WorkItem {
		return protocol.WorkItem{
			ID: id, ProjectID: demoProjectID, Kind: protocol.WorkKindTask, WorkType: protocol.WorkTypeFeature,
			Title: title, Status: status, Priority: priority, Owner: owner, PlanID: "studio-m5",
			Risk: protocol.RiskMedium, Acceptance: acceptance,
		}
	}
	return []protocol.WorkItem{
		item("native-window", "Open the native Studio window", protocol.WorkStatusInProgress, protocol.PriorityHigh, "window-bee",
			"go run opens a native window", "Closing the window exits the app"),
		item("stage-canvas", "Paint the stage draw commands", protocol.WorkStatusInProgress, protocol.PriorityNormal, "canvas-bee",
			"Hex map, board and transcript paint from stage.Render"),
		item("theme-switch", "Hot switch VS Code themes", protocol.WorkStatusReview, protocol.PriorityNormal, "reviewer-bee",
			"Every pane repaints from the active palette"),
		item("usage-drawer", "Expand the usage drawer", protocol.WorkStatusReview, protocol.PriorityLow, "lead"),
		item("daemon-link", "Link the honeycombd socket", protocol.WorkStatusBlocked, protocol.PriorityHigh, "halted-bee",
			"Studio reconnects after the daemon restarts"),
		item("deck-editor", "Highlight files in the deck editor", protocol.WorkStatusOpen, protocol.PriorityNormal, ""),
		item("headless-tests", "Cover the window with headless tests", protocol.WorkStatusOpen, protocol.PriorityNormal, ""),
		item("plugin-ui", "Render declarative plugin panels", protocol.WorkStatusOpen, protocol.PriorityLow, ""),
		item("rail-view", "Draw the project rail", protocol.WorkStatusDone, protocol.PriorityNormal, "lead"),
		item("sidebar-view", "Draw the channel sidebar", protocol.WorkStatusDone, protocol.PriorityNormal, "lead"),
		item("palette", "Command palette overlay", protocol.WorkStatusDone, protocol.PriorityNormal, "lead"),
		item("icon-atlas", "Zero-emoji icon atlas", protocol.WorkStatusDone, protocol.PriorityLow, "lead"),
	}
}

func demoMessages(started time.Time) []stage.BotMessage {
	return []stage.BotMessage{
		{
			ID: "msg-1", SessionID: "studio-native", TurnID: "turn-1", Author: "Dorothy", Badge: stage.BadgeBot,
			Timestamp: started.Add(-3 * time.Minute),
			Text:      "Morning. The Studio milestone has five tasks left; the native window is the one blocking the demo.",
		},
		{
			ID: "msg-2", SessionID: "studio-native", TurnID: "turn-1", Author: "HoneyComb", Badge: stage.BadgeApp,
			Timestamp: started.Add(-1 * time.Minute),
			Text:      "Picking it up. I will wire the shell into a MyGo window, keep every colour on the theme palette and cover the views with headless tests.",
		},
		{
			ID: "msg-3", SessionID: "studio-native", TurnID: "turn-2", Author: "OpenKodo", Badge: stage.BadgeBot,
			Timestamp: started.Add(10 * time.Minute),
			Text:      "Review is green on the theme switch. One note: keep the deck width inside 420 to 560 when the window shrinks.",
		},
	}
}

func demoWorkGroups(started, ended time.Time) []protocol.TurnWorkGroup {
	step := func(id, kind, label, detail string, ms int64, status protocol.TurnWorkGroupStatus, path string) protocol.TurnWorkStep {
		return protocol.TurnWorkStep{ID: id, Kind: kind, Label: label, Detail: detail, DurationMs: ms, Status: status, FilePath: path}
	}
	return []protocol.TurnWorkGroup{
		{
			ID: "group-1", SessionID: "studio-native", TurnID: "turn-1", Title: "Wire the Studio window",
			Status: protocol.TurnStatusCompleted, StartedAt: started, EndedAt: &ended,
			DurationMs: ended.Sub(started).Milliseconds(), Collapsed: false,
			Steps: []protocol.TurnWorkStep{
				step("s1", "read", "Read the shell controllers", "apps/desktop/internal/app", 42000, protocol.TurnStatusCompleted, ""),
				step("s2", "edit", "Add the native view package", "", 318000, protocol.TurnStatusCompleted, "apps/desktop/internal/studio/view.go"),
				step("s3", "run", "Run scripts/verify.sh", "race, isolation, cross-build", 151000, protocol.TurnStatusCompleted, ""),
			},
			SubagentResults: []protocol.SubagentResultCard{{
				RunID: "run-review", WorkID: "theme-switch", Role: "reviewer", Model: "group/workbee",
				Title: "Theme hot switch review", Verdict: protocol.VerdictApprove,
				Summary: "Palette swaps repaint every pane; no colour literals in the views.", DurationMs: 240000,
			}},
		},
		{
			ID: "group-2", SessionID: "studio-native", TurnID: "turn-2", Title: "Polish the deck editor",
			Status: protocol.TurnStatusRunning, StartedAt: ended, DurationMs: 95000, Collapsed: true,
			Steps: []protocol.TurnWorkStep{
				step("s4", "edit", "Map token colours onto the editor", "", 60000, protocol.TurnStatusCompleted, "apps/desktop/internal/studio/palette.go"),
				step("s5", "run", "Render the window headlessly", "", 35000, protocol.TurnStatusRunning, ""),
			},
		},
	}
}

func demoUsage(now time.Time) protocol.UsageAndContextSnapshot {
	resetNow := now
	reset5d := now.Add(5*24*time.Hour + 13*time.Hour)
	reset4h := now.Add(4*time.Hour + 58*time.Minute)
	reset2d := now.Add(2*24*time.Hour + 10*time.Hour)
	reset19d := now.Add(19*24*time.Hour + 7*time.Hour)
	reset6d := now.Add(6*24*time.Hour + 10*time.Hour)
	reset15d := now.Add(15*24*time.Hour + 4*time.Hour)
	return protocol.UsageAndContextSnapshot{
		SessionID: "studio-native",
		ProjectID: demoProjectID,
		Context: protocol.ContextThreshold{
			UsedTokens: 88000, MaxTokens: 200000, Percent: 44,
			PruneThresholdPercent: 65, CompactThresholdPercent: 80,
		},
		Quotas: []protocol.QuotaBucket{
			{Provider: "claude", ProviderDisplay: "Claude", Label: "Session", Window: protocol.QuotaWindowFiveHour, BillingCycle: "monthly", Used: 0, Limit: 100, Percent: 0, ResetAt: &resetNow, PaceMarkerPercent: 99},
			{Provider: "claude", ProviderDisplay: "Claude", Label: "Weekly", Window: protocol.QuotaWindowWeekly, BillingCycle: "monthly", Used: 19, Limit: 100, Percent: 19, ResetAt: &reset5d, PaceMarkerPercent: 20},
			{Provider: "claude", ProviderDisplay: "Claude", Label: "Monthly", Window: protocol.QuotaWindowMonthly, BillingCycle: "monthly", Used: 28, Limit: 100, Percent: 28, ResetAt: &reset19d, PaceMarkerPercent: 36},
			{Provider: "opencode", ProviderDisplay: "OpenCode", Label: "Go session", Window: protocol.QuotaWindowFiveHour, BillingCycle: "monthly", InfoTooltip: "OpenCode Go monthly subscription includes rolling 5-hour, weekly, and monthly quota windows.", Used: 0, Limit: 100, Percent: 0, ResetAt: &reset4h, PaceMarkerPercent: 2},
			{Provider: "opencode", ProviderDisplay: "OpenCode", Label: "Go weekly", Window: protocol.QuotaWindowWeekly, BillingCycle: "monthly", Used: 100, Limit: 100, Percent: 100, ResetAt: &reset2d, PaceMarkerPercent: 65},
			{Provider: "opencode", ProviderDisplay: "OpenCode", Label: "Go monthly", Window: protocol.QuotaWindowMonthly, BillingCycle: "monthly", Used: 67, Limit: 100, Percent: 67, ResetAt: &reset19d, PaceMarkerPercent: 36},
			{Provider: "opencode", ProviderDisplay: "OpenCode", Label: "Shared Console budget for all spend", Window: protocol.QuotaWindowMonthly, BillingCycle: "monthly", Used: 0, Limit: 100, Percent: 0, ResetAt: &reset6d, PaceMarkerPercent: 0},
			{Provider: "workbee", ProviderDisplay: "WorkBee", Label: "Monthly", Window: protocol.QuotaWindowMonthly, BillingCycle: "monthly", InfoTooltip: "WorkBee monthly subscription window resets every billing cycle.", Used: 42, Limit: 100, Percent: 42, ResetAt: &reset15d, PaceMarkerPercent: 48},
		},
		Git: &protocol.GitStatusSummary{
			Branch: "feat/studio-native-mac-app", WorktreePath: "~/HoneyComb",
			UncommittedFiles: 6, Additions: 412, Deletions: 37,
		},
		UpdatedAt: now,
	}
}

func demoNotifications(now time.Time) []app.Notification {
	return []app.Notification{
		{ID: "n-review", ProjectID: demoProjectID, Title: "Theme switch is waiting for review", Severity: app.SeverityWarning, CreatedAt: now.Add(-6 * time.Minute)},
		{ID: "n-blocked", ProjectID: demoProjectID, Title: "Daemon link hit the circuit breaker", Body: "Three identical verify failures.", Severity: app.SeverityAlert, CreatedAt: now.Add(-3 * time.Minute)},
		{ID: "n-release", ProjectID: "workbee", Title: "WorkBee release notes drafted", Severity: app.SeverityInfo, CreatedAt: now.Add(-1 * time.Minute)},
	}
}

func demoFiles() []deck.FileEntry {
	return []deck.FileEntry{
		{Path: "apps/desktop/cmd/honeycomb-studio/main.go", Status: deck.FileStatusAdded},
		{Path: "apps/desktop/cmd/honeycomb-studio/mygo.json", Status: deck.FileStatusAdded},
		{Path: "apps/desktop/internal/studio/view.go", Status: deck.FileStatusModified},
		{Path: "apps/desktop/internal/studio/palette.go", Status: deck.FileStatusAdded},
		{Path: "apps/desktop/internal/studio/demo.go", Status: deck.FileStatusAdded},
		{Path: "apps/desktop/internal/app/shell.go"},
		{Path: "apps/desktop/go.mod", Status: deck.FileStatusModified},
		{Path: "go.work", Status: deck.FileStatusModified},
		{Path: "README.md"},
	}
}

func demoContents() map[string]string {
	return map[string]string{
		"apps/desktop/internal/studio/view.go":        demoDiffNew,
		"apps/desktop/internal/studio/palette.go":     demoPaletteSource,
		"apps/desktop/internal/studio/demo.go":        "package studio\n\n// Demo is the built-in sample workspace.\ntype Demo struct {\n\tProjects []string\n}\n",
		"apps/desktop/cmd/honeycomb-studio/main.go":   demoMainSource,
		"apps/desktop/cmd/honeycomb-studio/mygo.json": "{\n  \"name\": \"HoneyComb Studio\",\n  \"version\": \"0.1.0\"\n}\n",
		"apps/desktop/internal/app/shell.go":          "package app\n\n// Shell is the assembled Studio window.\ntype Shell struct{}\n",
		"apps/desktop/go.mod":                         "module github.com/smile-minecraft/HoneyComb/apps/desktop\n\ngo 1.27.3\n\nrequire github.com/egoist/mygo v1.0.0-beta.14\n",
		"go.work":                                     "go 1.27.3\n\nuse (\n\t./pkg/protocol\n\t./apps/desktop\n)\n",
		"README.md":                                   "# HoneyComb\n\nA multi-agent studio for planning, running and reviewing work.\n",
	}
}

const demoDiffOld = `package studio

// Root is the Studio window view.
func Root(m *Model) {
	column(m)
}

func column(m *Model) {
	rail(m)
	sidebar(m)
}
`

const demoDiffNew = `package studio

// Root is the Studio window view: the rail, the sidebar, the stage and the
// deck side by side, with the command palette above them.
func Root(m *Model) {
	columns(m)
	palette(m)
}

func columns(m *Model) {
	rail(m)
	sidebar(m)
	stage(m)
	deck(m)
}
`

const demoUnifiedHunk = `@@ -1,10 +1,15 @@
 package studio

-// Root is the Studio window view.
+// Root is the Studio window view: the rail, the sidebar, the stage and the
+// deck side by side, with the command palette above them.
 func Root(m *Model) {
-	column(m)
+	columns(m)
+	palette(m)
 }

-func column(m *Model) {
+func columns(m *Model) {
 	rail(m)
 	sidebar(m)
+	stage(m)
+	deck(m)
 }
`

const demoPaletteSource = `package studio

import "strings"

// parseColor reads #rrggbb and rgba() theme colours.
func parseColor(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false // nothing to paint
	}
	return value, true
}
`

const demoMainSource = `package main

import "github.com/egoist/mygo"

func main() {
	mygo.App.WhenReady(openStudio)
	_ = mygo.App.Run()
}
`

// demoGenUIConversationSession is the demo session the inline GenUI cards are
// embedded in.
const demoGenUIConversationSession = "studio-native"

// loadGenUIDemo installs the demo workspace's inline GenUI cards in the feed
// and mirrors them into the transcript, so a window with no daemon renders the
// same cards a live window receives from the host.
func (m *Model) loadGenUIDemo() {
	for _, artifact := range m.demo.Artifacts {
		// The demo workspace is its own host, so its artifacts carry no boot id.
		m.genui.Upsert("", artifact)
	}
	m.syncConversationArtifacts()
}

// The sentences the demo acceptance test looks for in the painted window: each
// one is a line of a demo GenUI element, so a card that stops painting fails the
// test instead of passing on a label.
const (
	demoPlanComparePhrase     = "Three ways to ship the native stream."
	demoEphemeralPhrase       = "Two of the three release gates are green; the release notes gate is pending."
	demoHexDiagnosticPhrase   = "The daemon link hex is blocked: the reconnect check failed twice."
	demoInspectorPhrase       = "The usage drawer keeps its totals after the deck reopens."
	demoIntellectReasonPhrase = "Verification failed for the blocked work item; open its output."
	demoHexDiagnosticWorkID   = "daemon-link"
	demoInspectorWorkID       = "usage-drawer"
)

// loadIntellectDemo offers the demo workspace's Intellect finding to the
// controller, so a window on the demo workspace still explains a finding in the
// suggestion strip once the debounce runs out. The window mode gates the
// finding: a live or standalone window speaks only of what its daemon
// published, whatever payload it carries.
func (m *Model) loadIntellectDemo() {
	if m.mode != ModeDemo || m.demo.Directive.DedupeKey == "" {
		return
	}
	m.intellectDemoKey = m.demo.Directive.DedupeKey
	m.applyIntellectDirective(m.demo.Directive)
}

// withdrawIntellectDemo takes the demo workspace's finding back out of the
// controller when the window turns live: the finding explains the demo board,
// and a live window shows what its daemon published. The controller has no
// withdraw of its own, so the key the demo workspace offered is dismissed,
// which clears the slot it held. The key is the demo workspace's own
// observation, so a live daemon naming it would be describing the demo board
// the window just left.
func (m *Model) withdrawIntellectDemo() {
	key := m.intellectDemoKey
	if key == "" {
		return
	}
	m.intellectDemoKey = ""
	if m.shell.Intellect().Dismiss(key) {
		m.evaluateIntellect()
	}
}

// demoIntellectDirective is the diagnostic finding the demo workspace offers:
// the blocked work item of the demo board whose verifier failed, with the deck
// action that opens the verification output for it.
func demoIntellectDirective(now time.Time) protocol.IntellectDirective {
	return protocol.IntellectDirective{
		ID:         "dir_demo_daemon_link",
		ProjectID:  demoProjectID,
		Tier:       protocol.IntellectTierSuggestion,
		RuleID:     "verify_failed",
		Priority:   protocol.PriorityHigh,
		TargetArea: protocol.IntellectAreaDeck,
		Action:     "deck.open_verify_output",
		Reason:     demoIntellectReasonPhrase,
		DedupeKey:  "verify_failed:daemon-link",
		ExpiresAt:  now.Add(15 * time.Minute),
	}
}

// demoGenUIHexPopover is the diagnostic floating card the hex map opens over one
// hex: the blocked work item the verifier refused, with the evidence of the
// failure and the action that opens the verification output.
func demoGenUIHexPopover(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "hex-diagnostic-root",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:    "hex-diagnostic-badge",
				Type:  protocol.UINodeBadge,
				Text:  "Blocked",
				Props: json.RawMessage(`{"tone":"danger"}`),
			},
			{
				ID:    "hex-diagnostic-summary",
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"` + demoHexDiagnosticPhrase + `"}`),
			},
			{
				ID:    "hex-diagnostic-metric",
				Type:  protocol.UINodeMetric,
				Props: json.RawMessage(`{"label":"Failing checks","value":"2","unit":"checks","delta":"since the last merge"}`),
			},
			{
				ID:       "hex-diagnostic-open",
				Type:     protocol.UINodeButton,
				Text:     "Open the verification output",
				ActionID: "hex.open_verify_output",
			},
		},
	}
	return protocol.UIArtifact{
		ID:          "genui-hex-diagnostic",
		SurfaceKind: protocol.UISurfaceHexPopover,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		WorkID:      demoHexDiagnosticWorkID,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierBot,
		Title:       "Hex diagnostic",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "hex.open_verify_output", Target: protocol.UIActionTargetAgentReply, Label: "Open the verification output"},
		},
	}
}

// demoGenUIArtifacts are the inline GenUI cards the demo workspace streams into
// the conversation: a plan comparison, a decision card and an inline diff
// summary. They cover the three shapes a lead agent produces most often, and
// every one of them renders, patches and answers actions without a daemon.
func demoGenUIArtifacts(now time.Time) []protocol.UIArtifact {
	compareAt := now.Add(-6 * time.Minute)
	decisionAt := now.Add(-4 * time.Minute)
	diffAt := now.Add(-90 * time.Second)
	return []protocol.UIArtifact{
		demoGenUIPlanCompare(compareAt),
		demoGenUIDecision(decisionAt),
		demoGenUIDiffSummary(diffAt),
	}
}

// demoEphemeralArtifactID names the ephemeral surface the demo workspace opens
// in the deck from the Open a surface menu.
const demoEphemeralArtifactID = "genui-ephemeral-release-gates"

// openDemoSurface opens the ephemeral GenUI surface the demo workspace offers in
// the deck: the release gates card a host would have opened for the operator,
// with the approval the release waits on. A surface the window already holds is
// opened as it stands: rendering the card again would hand the operator a fresh
// pending approval and reset the decision already made on it.
func (m *Model) openDemoSurface() {
	artifact, held := m.genui.Artifact(demoEphemeralArtifactID)
	if !held {
		artifact = demoGenUIEphemeralSurface(m.now())
		m.genui.Upsert("", artifact)
	}
	if err := m.OpenDeckArtifact(artifact); err != nil {
		return
	}
	m.genui.ClaimDeckArtifact(artifact.ID)
}

// demoGenUIEphemeralSurface is the surface the demo host opens in the deck: the
// release gates with a pending approval, so the demo shows a surface the agent
// opened on its own, pinned, patched and closed again.
func demoGenUIEphemeralSurface(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "ephemeral-release-root",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":10}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:   "ephemeral-release-badge",
				Type: protocol.UINodeBadge,
				Text: "Release ready",
			},
			{
				ID:    "ephemeral-release-summary",
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"` + demoEphemeralPhrase + `"}`),
			},
			{
				ID:    "ephemeral-release-progress",
				Type:  protocol.UINodeProgress,
				Props: json.RawMessage(`{"label":"Release checks","percent":66,"tone":"info"}`),
			},
			{
				ID:    "ephemeral-release-approval",
				Type:  protocol.UINodeApproval,
				Props: json.RawMessage(`{"approvalId":"ap_demo_release_gates","title":"Approve the release","summary":"Publishing the release tags the branch and notifies the team.","risk":"medium","status":"pending","approveActionId":"release.approve","rejectActionId":"release.reject"}`),
			},
			{
				ID:       "ephemeral-release-approve",
				Type:     protocol.UINodeButton,
				Text:     "Approve the release",
				ActionID: "release.approve",
			},
			{
				ID:       "ephemeral-release-reject",
				Type:     protocol.UINodeButton,
				Text:     "Reject the release",
				ActionID: "release.reject",
			},
		},
	}
	return protocol.UIArtifact{
		ID:          demoEphemeralArtifactID,
		SurfaceKind: protocol.UISurfaceEphemeralSurface,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierBot,
		Title:       "Release gates",
		Revision:    1,
		TTLSeconds:  900,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "release.approve", Target: protocol.UIActionTargetApprovalDecision, Label: "Approve the release"},
			{ActionID: "release.reject", Target: protocol.UIActionTargetApprovalDecision, Label: "Reject the release"},
		},
	}
}

// demoSurfaceFor is the surface the demo workspace offers for one overlay of one
// work item: the diagnostic card of the blocked hex the WorkBee left for the
// operator to unblock, and the inspection block of the review item that carries
// a usage report. It answers only for those two, so every other work item reads
// as one the host has nothing to show for, the same as a live window whose
// daemon streamed no surface for it.
func demoSurfaceFor(workID string, kind protocol.UISurfaceKind, now time.Time) (protocol.UIArtifact, bool) {
	switch {
	case kind == protocol.UISurfaceHexPopover && workID == demoHexDiagnosticWorkID:
		return demoGenUIHexPopover(now.Add(-70 * time.Second)), true
	case kind == protocol.UISurfaceKanbanInspector && workID == demoInspectorWorkID:
		return demoGenUIKanbanInspector(now.Add(-50 * time.Second)), true
	}
	return protocol.UIArtifact{}, false
}

// demoGenUIKanbanInspector is the card the board inspector opens for one work
// item: its acceptance list, the review state and the action that asks the agent
// for the diff.
func demoGenUIKanbanInspector(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "kanban-inspector-root",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:    "kanban-inspector-summary",
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"` + demoInspectorPhrase + `"}`),
			},
			{
				ID:    "kanban-inspector-list",
				Type:  protocol.UINodeList,
				Props: json.RawMessage(`{"gap":4}`),
				Children: []protocol.DeclarativeUINode{
					{
						ID:    "kanban-inspector-accept-1",
						Type:  protocol.UINodeMarkdown,
						Props: json.RawMessage(`{"content":"The usage drawer opens from the deck header."}`),
					},
					{
						ID:    "kanban-inspector-accept-2",
						Type:  protocol.UINodeMarkdown,
						Props: json.RawMessage(`{"content":"Its totals match the sessions the daemon served."}`),
					},
				},
			},
			{
				ID:       "kanban-inspector-diff",
				Type:     protocol.UINodeButton,
				Text:     "Show the review diff",
				ActionID: "kanban.show_review_diff",
			},
		},
	}
	return protocol.UIArtifact{
		ID:          "genui-kanban-inspector",
		SurfaceKind: protocol.UISurfaceKanbanInspector,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		WorkID:      demoInspectorWorkID,
		OwnerActor:  "reviewer-bee",
		OwnerTier:   protocol.TierSubagent,
		Title:       "Board inspector",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "kanban.show_review_diff", Target: protocol.UIActionTargetAgentReply, Label: "Show the review diff"},
		},
	}
}

// demoGenUIPlanCompare is the plan comparison card: a markdown lead-in, a table
// of the three ways to ship the native stream, and the button that picks one.
func demoGenUIPlanCompare(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "plan-compare-card",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":10}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:    "plan-compare-lead",
				Type:  protocol.UINodeMarkdown,
				Props: json.RawMessage(`{"content":"Three ways to ship the native stream. The first one keeps the canvas transcript and is the cheapest; the second one is the one I recommend."}`),
			},
			{
				ID:    "plan-compare-table",
				Type:  protocol.UINodeTable,
				Props: json.RawMessage(`{"columns":[{"key":"plan","title":"Plan"},{"key":"cost","title":"Cost"},{"key":"risk","title":"Risk"}],"rows":[{"cells":{"plan":"Keep the canvas transcript","cost":"Half a day","risk":"No native input"}},{"cells":{"plan":"Native stream, canvas switcher","cost":"Two days","risk":"Low"}},{"cells":{"plan":"Full canvas replacement","cost":"Four days","risk":"High"}}]}`),
			},
			{
				ID:       "plan-compare-choose",
				Type:     protocol.UINodeButton,
				Text:     "Choose the native stream",
				ActionID: "plan-choose-native",
				Props:    json.RawMessage(`{"variant":"primary"}`),
			},
		},
	}
	return protocol.UIArtifact{
		ID:          "genui-plan-compare",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Plan comparison",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "plan-choose-native", Target: protocol.UIActionTargetAgentReply},
		},
	}
}

// demoGenUIDecision is the decision card: one pending approval with an approve
// and a reject action, so a click is answered by a status patch.
func demoGenUIDecision(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "decision-card",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":10}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:    "decision-approval",
				Type:  protocol.UINodeApproval,
				Props: json.RawMessage(`{"approvalId":"approval-ship-genui","title":"Ship the GenUI stream in the desktop conversation","risk":"medium","status":"pending","summary":"Adds the native stream view, the inline card renderer and the action round trip.","approveActionId":"decision-approve","rejectActionId":"decision-reject"}`),
			},
			{
				ID:    "decision-follow-up",
				Type:  protocol.UINodeCallout,
				Props: json.RawMessage(`{"tone":"info","title":"After approval"}`),
				Children: []protocol.DeclarativeUINode{
					{
						ID:    "decision-follow-up-body",
						Type:  protocol.UINodeMarkdown,
						Props: json.RawMessage(`{"content":"The deck takes the ephemeral surfaces next; the transcript keeps the inline cards."}`),
					},
				},
			},
		},
	}
	return protocol.UIArtifact{
		ID:          "genui-decision-ship",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Decision card",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "decision-approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "decision-reject", Target: protocol.UIActionTargetApprovalDecision},
		},
	}
}

// demoGenUIDiffSummary is the inline result summary: the diff of the change the
// turn made, with the metric that says how much of it there is.
func demoGenUIDiffSummary(at time.Time) protocol.UIArtifact {
	tree := protocol.DeclarativeUINode{
		ID:    "diff-summary-card",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":10}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID:   "diff-summary-badge",
				Type: protocol.UINodeBadge,
				Text: "Ready for review",
			},
			{
				ID:    "diff-summary-view",
				Type:  protocol.UINodeDiffView,
				Props: json.RawMessage(`{"path":"apps/desktop/internal/studio/stage.go","language":"go","layout":"unified","oldText":"// composerView lays a native text field over the transcript composer.\nfunc (m *Model) composerView() {\n\tui.TextInput(draft).Label(\"Message composer\")\n}","newText":"// conversationStreamView renders the stage conversation as native widgets.\nfunc (m *Model) conversationStreamView() {\n\tui.Column().Children(func() {\n\t\tm.conversationScrollView()\n\t\tm.conversationComposerView()\n\t})\n}"}`),
			},
			{
				ID:    "diff-summary-metric",
				Type:  protocol.UINodeMetric,
				Props: json.RawMessage(`{"label":"Files changed","value":"6","unit":"files","delta":"+512/-38"}`),
			},
		},
	}
	return protocol.UIArtifact{
		ID:          "genui-diff-summary",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "studio-lead",
		OwnerTier:   protocol.TierLead,
		Title:       "Inline diff summary",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree:        tree,
	}
}
