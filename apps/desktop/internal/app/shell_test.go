package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// bellSlot finds the notification bell slot in a rail render.
func bellSlot(t *testing.T, shell *Shell) rail.Slot {
	t.Helper()
	for _, slot := range shell.Rail().Slots(shell.Layout().WindowHeight) {
		if slot.Kind == rail.KindNotificationBell {
			return slot
		}
	}
	t.Fatalf("the rail has no notification bell slot")
	return rail.Slot{}
}

// projectSlot finds the rail slot of one project.
func projectSlot(t *testing.T, shell *Shell, id string) rail.Slot {
	t.Helper()
	for _, slot := range shell.Rail().Slots(shell.Layout().WindowHeight) {
		if slot.Kind == rail.KindProject && slot.ID == id {
			return slot
		}
	}
	t.Fatalf("the rail has no slot for project %q", id)
	return rail.Slot{}
}

func TestNewShellAssemblesFourColumns(t *testing.T) {
	shell := newTestShell(t)
	layout := shell.Layout()
	if layout.RailWidth != RailWidth {
		t.Fatalf("rail width = %.0f, want %d", layout.RailWidth, RailWidth)
	}
	if layout.SidebarWidth != SidebarWidth {
		t.Fatalf("sidebar width = %.0f, want %d", layout.SidebarWidth, SidebarWidth)
	}
	if layout.DeckWidth != float64(DeckDefaultWidth) {
		t.Fatalf("deck width = %.0f, want %d", layout.DeckWidth, DeckDefaultWidth)
	}
	if want := LayoutDefaultWidth - RailWidth - SidebarWidth - DeckDefaultWidth; layout.StageWidth != float64(want) {
		t.Fatalf("stage width = %.0f, want %d", layout.StageWidth, want)
	}
	bounds := shell.Bounds()
	if bounds.Rail.X != 0 || bounds.Rail.Width != RailWidth {
		t.Fatalf("rail bounds = %+v", bounds.Rail)
	}
	if bounds.Sidebar.X != bounds.Rail.Right() {
		t.Fatalf("sidebar must start where the rail ends: %+v", bounds.Sidebar)
	}
	if bounds.Stage.X != bounds.Sidebar.Right() {
		t.Fatalf("stage must start where the sidebar ends: %+v", bounds.Stage)
	}
	if bounds.Deck.X != bounds.Stage.Right() {
		t.Fatalf("deck must be flush right of the stage: %+v", bounds.Deck)
	}
	if bounds.Deck.Right() != layout.WindowWidth {
		t.Fatalf("deck right edge = %.0f, want %.0f", bounds.Deck.Right(), layout.WindowWidth)
	}
	if bounds.Usage.Width != SidebarWidth {
		t.Fatalf("usage drawer must sit in the sidebar column: %+v", bounds.Usage)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("the shell must open on the hex map, got %q", shell.Stage().View())
	}
}

func TestSelectProjectSyncsSidebarAndStage(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SelectProject("proj-beta"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	if shell.Rail().ActiveProjectID() != "proj-beta" {
		t.Fatalf("active project = %q", shell.Rail().ActiveProjectID())
	}
	if shell.Rail().Mode() != rail.ModeProject {
		t.Fatalf("rail mode = %q", shell.Rail().Mode())
	}
	if shell.Sidebar().Mode() != rail.ModeProject {
		t.Fatalf("sidebar mode = %q", shell.Sidebar().Mode())
	}
	if shell.Sidebar().SelectedID() != sidebar.ChannelHexMapID {
		t.Fatalf("sidebar selection = %q, want %q", shell.Sidebar().SelectedID(), sidebar.ChannelHexMapID)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("stage view = %q", shell.Stage().View())
	}
	if _, err := shell.SelectProject("proj-missing"); err == nil {
		t.Fatalf("selecting an unknown project must fail")
	}
}

func TestToggleBotDMSwitchesSidebarAndStage(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM failed: %v", err)
	}
	if shell.Rail().Mode() != rail.ModeBotDM {
		t.Fatalf("rail mode = %q, want %q", shell.Rail().Mode(), rail.ModeBotDM)
	}
	if shell.Sidebar().Mode() != rail.ModeBotDM {
		t.Fatalf("sidebar mode = %q, want %q", shell.Sidebar().Mode(), rail.ModeBotDM)
	}
	if shell.Stage().View() != stage.ViewConversation {
		t.Fatalf("stage view = %q, want conversation", shell.Stage().View())
	}
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM back failed: %v", err)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("stage view = %q, want hex map", shell.Stage().View())
	}
}

func TestSelectChannelSwitchesStageView(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	if _, err := shell.SelectChannel(sidebar.ChannelTaskBoardID); err != nil {
		t.Fatalf("SelectChannel failed: %v", err)
	}
	if shell.Stage().View() != stage.ViewKanban {
		t.Fatalf("stage view = %q, want kanban", shell.Stage().View())
	}
	if _, err := shell.SelectChannel(sidebar.ChannelHexMapID); err != nil {
		t.Fatalf("SelectChannel failed: %v", err)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("stage view = %q, want hex map", shell.Stage().View())
	}
	if _, err := shell.SelectChannel("sess-alpha-1"); err != nil {
		t.Fatalf("SelectChannel session failed: %v", err)
	}
	if shell.Stage().View() != stage.ViewConversation {
		t.Fatalf("stage view = %q, want conversation after selecting a session", shell.Stage().View())
	}
}

func TestUsageChangesUncommittedOpensDeckDiff(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.ApplyUsageSnapshot(testUsageSnapshot()); err != nil {
		t.Fatalf("ApplyUsageSnapshot failed: %v", err)
	}
	actions, err := shell.ActivateUsageRow(usage.RowChanges)
	if err != nil {
		t.Fatalf("ActivateUsageRow failed: %v", err)
	}
	opened := false
	for _, action := range actions {
		if action.Kind == usage.ActionOpenDiff {
			opened = true
		}
	}
	if !opened {
		t.Fatalf("the Changes Uncommitted row must offer an open diff action, got %v", actions)
	}
	if shell.Deck().Active() != deck.TabEditor {
		t.Fatalf("deck active tab = %q, want %q", shell.Deck().Active(), deck.TabEditor)
	}
	if shell.Deck().Editor().Mode() != deck.EditorModeDiff {
		t.Fatalf("editor mode = %q, want %q", shell.Deck().Editor().Mode(), deck.EditorModeDiff)
	}
}

func TestHexMapCardButtonsOpenDeckTabs(t *testing.T) {
	shell := newTestShell(t)
	shell.ApplyHexMapSnapshot(testHexSnapshot())
	if _, err := shell.LocateInHexMap("task-a"); err != nil {
		t.Fatalf("LocateInHexMap failed: %v", err)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("stage view = %q, want hex map", shell.Stage().View())
	}
	selection := shell.Stage().HexMap().Selection()
	if selection.WorkID != "task-a" {
		t.Fatalf("hex selection = %q, want work-a", selection.WorkID)
	}
	tests := []struct {
		label     string
		wantTab   deck.TabID
		wantMode  deck.EditorMode
		actionIdx int
	}{
		{label: "Diff", wantTab: deck.TabEditor, wantMode: deck.EditorModeDiff, actionIdx: 0},
		{label: "Terminal", wantTab: deck.TabTerminal, actionIdx: 1},
	}
	for _, test := range tests {
		t.Run(test.label, func(t *testing.T) {
			card, ok := shell.Stage().HexMap().Card()
			if !ok {
				t.Fatalf("the hex map has no info card")
			}
			if len(card.Actions) <= test.actionIdx {
				t.Fatalf("the info card has %d actions, want at least %d", len(card.Actions), test.actionIdx+1)
			}
			button := card.Actions[test.actionIdx]
			if button.Label != test.label {
				t.Fatalf("action[%d] = %q, want %q", test.actionIdx, button.Label, test.label)
			}
			outcome, err := shell.ClickStage(button.Rect.Center())
			if err != nil {
				t.Fatalf("ClickStage failed: %v", err)
			}
			if outcome.Action != stage.ActionOpenDeck {
				t.Fatalf("outcome action = %q, want %q", outcome.Action, stage.ActionOpenDeck)
			}
			if shell.Deck().Active() != test.wantTab {
				t.Fatalf("deck active tab = %q, want %q", shell.Deck().Active(), test.wantTab)
			}
			if test.wantMode != "" && shell.Deck().Editor().Mode() != test.wantMode {
				t.Fatalf("editor mode = %q, want %q", shell.Deck().Editor().Mode(), test.wantMode)
			}
		})
	}
}

func TestKanbanLocateInHexMapJumpsBackToHive(t *testing.T) {
	shell := newTestShell(t)
	shell.ApplyHexMapSnapshot(testHexSnapshot())
	shell.ApplyWorkItems(testWorkItems())
	if err := shell.SetStageView(stage.ViewKanban); err != nil {
		t.Fatalf("SetStageView failed: %v", err)
	}
	if !shell.Stage().Kanban().ToggleCard("task-b") {
		t.Fatal("task-b is not on the board")
	}
	var button stage.Button
	found := false
	for _, column := range shell.Stage().Kanban().Columns() {
		for _, card := range column.Cards {
			for _, action := range card.Actions {
				if action.Action == stage.ActionLocateInHexMap && action.WorkID == "task-b" {
					button = action
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("no kanban card offers Locate in Hex Map for work-b")
	}
	outcome, err := shell.ClickStage(button.Rect.Center())
	if err != nil {
		t.Fatalf("ClickStage failed: %v", err)
	}
	if outcome.Action != stage.ActionLocateInHexMap {
		t.Fatalf("outcome action = %q, want %q", outcome.Action, stage.ActionLocateInHexMap)
	}
	if outcome.WorkID != "task-b" {
		t.Fatalf("outcome work = %q, want work-b", outcome.WorkID)
	}
	if shell.Stage().View() != stage.ViewHexMap {
		t.Fatalf("stage view = %q, want hex map", shell.Stage().View())
	}
	if selection := shell.Stage().HexMap().Selection(); selection.WorkID != "task-b" {
		t.Fatalf("hex selection = %q, want work-b", selection.WorkID)
	}
}

func TestDividerDragPersistsDeckWidth(t *testing.T) {
	opts := testShellOptions(t)
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	width, err := shell.DragDivider(60)
	if err != nil {
		t.Fatalf("DragDivider failed: %v", err)
	}
	if width != DeckDefaultWidth+60 {
		t.Fatalf("deck width = %d, want %d", width, DeckDefaultWidth+60)
	}
	if clamped, err := shell.DragDivider(400); err != nil || clamped != DeckMaxWidth {
		t.Fatalf("DragDivider beyond the maximum = %d (%v), want %d", clamped, err, DeckMaxWidth)
	}
	if clamped, err := shell.DragDivider(-500); err != nil || clamped != DeckMinWidth {
		t.Fatalf("DragDivider below the minimum = %d (%v), want %d", clamped, err, DeckMinWidth)
	}
	if _, err := shell.SetDeckWidth(500); err != nil {
		t.Fatalf("SetDeckWidth failed: %v", err)
	}
	raw, err := os.ReadFile(opts.ConfigPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var persisted Config
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if persisted.Layout.DeckWidth != 500 {
		t.Fatalf("persisted deck width = %d, want 500", persisted.Layout.DeckWidth)
	}
	reopened, err := NewShell(opts)
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if reopened.Deck().Width() != 500 {
		t.Fatalf("reopened deck width = %d, want 500", reopened.Deck().Width())
	}
	if got := reopened.Layout().DeckWidth; got != 500 {
		t.Fatalf("reopened layout deck width = %.0f, want 500", got)
	}
}

func TestSidebarWidthDragPersistAndLegacyConfig(t *testing.T) {
	opts := testShellOptions(t)
	// Seed a legacy studio.json that has no sidebarWidth field.
	legacy := `{
  "version": 1,
  "layout": {
    "windowWidth": 1440,
    "windowHeight": 900,
    "deckWidth": 460,
    "deckCollapsed": false,
    "sidebarCollapsed": false,
    "usageExpanded": false,
    "stageView": "hex_map"
  },
  "settings": {}
}
`
	if err := os.WriteFile(opts.ConfigPath, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell from legacy config failed: %v", err)
	}
	if got := shell.Sidebar().ExpandedWidth(); got != SidebarDefaultWidth {
		t.Fatalf("legacy sidebar width = %.0f, want default %d", got, SidebarDefaultWidth)
	}
	if got := shell.Deck().Width(); got != 460 {
		t.Fatalf("legacy deck width = %d, want 460", got)
	}

	width, err := shell.DragSidebarDivider(52)
	if err != nil {
		t.Fatalf("DragSidebarDivider(+52) failed: %v", err)
	}
	if width != 300 {
		t.Fatalf("sidebar width = %d, want 300", width)
	}
	if clamped, err := shell.DragSidebarDivider(500); err != nil || clamped != SidebarMaxWidth {
		t.Fatalf("DragSidebarDivider beyond max = %d (%v), want %d", clamped, err, SidebarMaxWidth)
	}
	if clamped, err := shell.DragSidebarDivider(-500); err != nil || clamped != SidebarMinWidth {
		t.Fatalf("DragSidebarDivider below min = %d (%v), want %d", clamped, err, SidebarMinWidth)
	}

	// Live resize updates memory without rewriting disk until CommitLayout.
	if live := shell.SetSidebarWidthLive(340); live != 340 {
		t.Fatalf("SetSidebarWidthLive(340) = %d, want 340", live)
	}
	rawBefore, err := os.ReadFile(opts.ConfigPath)
	if err != nil {
		t.Fatalf("read config before commit: %v", err)
	}
	var beforeCfg Config
	if err := json.Unmarshal(rawBefore, &beforeCfg); err != nil {
		t.Fatalf("decode config before commit: %v", err)
	}
	if beforeCfg.Layout.SidebarWidth != SidebarMinWidth {
		t.Fatalf("live resize wrote config early: got %d, want %d", beforeCfg.Layout.SidebarWidth, SidebarMinWidth)
	}
	if err := shell.CommitLayout(); err != nil {
		t.Fatalf("CommitLayout failed: %v", err)
	}

	reopened, err := NewShell(opts)
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if got := reopened.Sidebar().ExpandedWidth(); got != 340 {
		t.Fatalf("reopened sidebar width = %.0f, want 340", got)
	}
	if got := reopened.Bounds().Usage.Width; got != 340 {
		t.Fatalf("reopened usage bounds width = %.0f, want 340", got)
	}
}

func TestLayoutProtectsStageMinWidthWithWidePanes(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.ResizeWindow(1200, 800); err != nil {
		t.Fatalf("ResizeWindow failed: %v", err)
	}
	if _, err := shell.SetSidebarWidth(SidebarMaxWidth); err != nil {
		t.Fatalf("SetSidebarWidth failed: %v", err)
	}
	if _, err := shell.SetDeckWidth(DeckMaxWidth); err != nil {
		t.Fatalf("SetDeckWidth failed: %v", err)
	}
	layout := shell.Layout()
	if layout.StageWidth < StageMinWidth {
		t.Fatalf("stage width = %.0f, want at least %d", layout.StageWidth, StageMinWidth)
	}
	if layout.SidebarWidth < SidebarMinWidth || layout.DeckWidth < DeckMinWidth {
		t.Fatalf("pane widths dropped below minimums: sidebar=%.0f deck=%.0f", layout.SidebarWidth, layout.DeckWidth)
	}
	if total := layout.RailWidth + layout.SidebarWidth + layout.StageWidth + layout.DeckWidth; total != layout.WindowWidth {
		t.Fatalf("column sum = %.0f, want window width %.0f", total, layout.WindowWidth)
	}
}

func TestSidebarCollapseAndDeckCollapsePersist(t *testing.T) {
	opts := testShellOptions(t)
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	collapsed, err := shell.ToggleSidebar()
	if err != nil || !collapsed {
		t.Fatalf("ToggleSidebar = %v (%v), want collapsed", collapsed, err)
	}
	if shell.Layout().SidebarWidth != 0 {
		t.Fatalf("collapsed sidebar width = %.0f, want 0", shell.Layout().SidebarWidth)
	}
	if shell.Layout().StageWidth != float64(LayoutDefaultWidth-RailWidth-DeckDefaultWidth) {
		t.Fatalf("stage width = %.0f, want the sidebar pixels back", shell.Layout().StageWidth)
	}
	deckCollapsed, err := shell.ToggleDeck()
	if err != nil || !deckCollapsed {
		t.Fatalf("ToggleDeck = %v (%v), want collapsed", deckCollapsed, err)
	}
	if shell.Layout().DeckWidth != 0 {
		t.Fatalf("collapsed deck width = %.0f, want 0", shell.Layout().DeckWidth)
	}
	expanded, err := shell.ToggleUsage()
	if err != nil || !expanded {
		t.Fatalf("ToggleUsage = %v (%v), want expanded", expanded, err)
	}
	if shell.Layout().UsageHeight != UsageDrawerHeight {
		t.Fatalf("usage height = %.0f, want %d", shell.Layout().UsageHeight, UsageDrawerHeight)
	}
	reopened, err := NewShell(opts)
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if !reopened.Sidebar().Collapsed() {
		t.Fatalf("the collapsed sidebar must survive a restart")
	}
	if !reopened.Deck().Collapsed() {
		t.Fatalf("the collapsed deck must survive a restart")
	}
	if !reopened.Usage().Expanded() {
		t.Fatalf("the expanded usage drawer must survive a restart")
	}
}

func TestNotificationCenterDrivesRailBellAndProjectDots(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	if err := shell.ApplyBadgeState(testBadgeState()); err != nil {
		t.Fatalf("ApplyBadgeState failed: %v", err)
	}
	if err := shell.PushNotification(Notification{
		ID: "note-alpha-1", ProjectID: "proj-alpha", ChannelID: sidebar.ChannelTaskBoardID,
		Domain: "work", Title: "task-a is waiting for review", Severity: SeverityAlert,
	}); err != nil {
		t.Fatalf("PushNotification failed: %v", err)
	}
	if err := shell.PushNotification(Notification{
		ID: "note-bot-1", Domain: DomainBotDM, Title: "Reviewer Bee needs a decision", Severity: SeverityWarning,
	}); err != nil {
		t.Fatalf("PushNotification failed: %v", err)
	}
	if shell.Notifications().Unread() != 4 {
		t.Fatalf("unread = %d, want 4", shell.Notifications().Unread())
	}
	bell := bellSlot(t, shell)
	if !bell.Badge.Visible || bell.Badge.Count != 4 {
		t.Fatalf("bell badge = %+v, want a visible count of 4", bell.Badge)
	}
	if dot := projectSlot(t, shell, "proj-alpha").Badge; dot.Count != 3 {
		t.Fatalf("proj-alpha badge = %+v, want 3 (2 daemon + 1 pushed)", dot)
	}

	if !shell.ToggleNotifications() {
		t.Fatalf("ToggleNotifications must open the drawer")
	}
	if len(shell.Notifications().Items()) != 2 {
		t.Fatalf("items = %d, want 2", len(shell.Notifications().Items()))
	}
	ack, err := shell.AcknowledgeNotification("note-bot-1")
	if err != nil {
		t.Fatalf("AcknowledgeNotification failed: %v", err)
	}
	if ack.Count != 1 || ack.Domain != DomainBotDM {
		t.Fatalf("ack = %+v", ack)
	}
	if shell.Notifications().Unread() != 3 {
		t.Fatalf("unread after one ack = %d, want 3", shell.Notifications().Unread())
	}
	if bell := bellSlot(t, shell); bell.Badge.Count != 3 {
		t.Fatalf("bell badge after one ack = %+v, want 3", bell.Badge)
	}
	state, ok := shell.Notifications().BadgeState()
	if !ok {
		t.Fatalf("the badge state must be available")
	}
	if state.BotDMUnread != 0 {
		t.Fatalf("bot dm unread = %d, want 0", state.BotDMUnread)
	}
	if _, err := shell.AcknowledgeNotification("note-bot-1"); err != nil {
		t.Fatalf("re-acking a read notification must be a no-op: %v", err)
	}
	if shell.Notifications().Unread() != 3 {
		t.Fatalf("re-acking must not decrement twice, unread = %d", shell.Notifications().Unread())
	}
	if _, err := shell.AcknowledgeNotification("note-ghost"); err == nil {
		t.Fatalf("acking an unknown notification must fail")
	}
	all, err := shell.AcknowledgeAll()
	if err != nil {
		t.Fatalf("AcknowledgeAll failed: %v", err)
	}
	if all.Count != 1 {
		t.Fatalf("AcknowledgeAll count = %d, want the remaining unread item", all.Count)
	}
	if shell.Notifications().Unread() != 0 {
		t.Fatalf("unread after ack all = %d, want 0", shell.Notifications().Unread())
	}
	if bell := bellSlot(t, shell); bell.Badge.Visible {
		t.Fatalf("bell badge after ack all = %+v, want hidden", bell.Badge)
	}
	if dot := projectSlot(t, shell, "proj-alpha").Badge; dot.Visible && dot.Count > 0 {
		t.Fatalf("project dot after ack all = %+v, want cleared", dot)
	}
	if len(shell.Notifications().UnreadItems()) != 0 {
		t.Fatalf("unread items after ack all = %d, want 0", len(shell.Notifications().UnreadItems()))
	}
}

func TestNotificationRejectsInvalidInput(t *testing.T) {
	shell := newTestShell(t)
	tests := []Notification{
		{ID: "", Title: "x", Severity: SeverityInfo},
		{ID: "a", Title: "", Severity: SeverityInfo},
		{ID: "b", Title: "x", Severity: "panic"},
		{ID: "c", Title: "shipped \U0001F600", Severity: SeverityInfo},
	}
	for _, item := range tests {
		if err := shell.PushNotification(item); err == nil {
			t.Fatalf("notification %+v must be rejected", item)
		}
	}
	bad := testBadgeState()
	bad.TotalUnread = -1
	if err := shell.ApplyBadgeState(bad); err == nil {
		t.Fatalf("a negative badge state must be rejected")
	}
	duplicate := Notification{ID: "dup", Title: "first", Severity: SeverityInfo}
	if err := shell.PushNotification(duplicate); err != nil {
		t.Fatalf("PushNotification failed: %v", err)
	}
	duplicate.Title = "second"
	if err := shell.PushNotification(duplicate); err == nil {
		t.Fatalf("a duplicate notification id must be rejected")
	}
}

func TestThemeHotSwitchRepaintsWithoutRestart(t *testing.T) {
	shell := newTestShell(t)
	before := shell.ActivePalette()
	if before == nil {
		t.Fatalf("the shell must start with an active palette")
	}
	if shell.Settings().ActiveTheme().ID != theme.PresetMidnightPlumDarkID {
		t.Fatalf("default theme = %q, want %q", shell.Settings().ActiveTheme().ID, theme.PresetMidnightPlumDarkID)
	}
	update, err := shell.SelectTheme(theme.PresetDaylightHoneycombID)
	if err != nil {
		t.Fatalf("SelectTheme failed: %v", err)
	}
	if update.Palette == nil || update.Entry.ID != theme.PresetDaylightHoneycombID {
		t.Fatalf("update = %+v", update)
	}
	if shell.ActivePalette() == before {
		t.Fatalf("the active palette must change after a hot switch")
	}
	if shell.ActivePalette().BgRail == before.BgRail && shell.ActivePalette().TextPrimary == before.TextPrimary {
		t.Fatalf("the palette colours must change after a hot switch")
	}
	if got := shell.Deck().Editor().Highlighter().Rules(); len(got) == 0 {
		t.Fatalf("the deck editor must receive the theme token rules")
	}
	if len(shell.TokenRules()) == 0 {
		t.Fatalf("the shell must expose the theme token rules")
	}
	if shell.ThemeGeneration() != update.Generation {
		t.Fatalf("theme generation = %d, want %d", shell.ThemeGeneration(), update.Generation)
	}
	if _, err := shell.SelectTheme("no-such-theme"); err == nil {
		t.Fatalf("an unknown theme must be rejected")
	}
	if shell.Settings().ActiveTheme().ID != theme.PresetDaylightHoneycombID {
		t.Fatalf("a rejected switch must not change the active theme")
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if reopened.Settings().ActiveTheme().ID != theme.PresetDaylightHoneycombID {
		t.Fatalf("the selected theme must survive a restart, got %q", reopened.Settings().ActiveTheme().ID)
	}
}

func TestPreserveHoneyAccentLock(t *testing.T) {
	shell := newTestShell(t)
	if shell.Settings().PreserveHoneyAccent() {
		t.Fatalf("the accent lock must start off")
	}
	if _, err := shell.SelectTheme(customHoneyThemeID); err != nil {
		t.Fatalf("SelectTheme failed: %v", err)
	}
	freeAccent := shell.ActivePalette().AccentHoney
	if freeAccent != customHoneyAccentValue {
		t.Fatalf("the scanned theme accent = %q, want %q", freeAccent, customHoneyAccentValue)
	}
	if _, err := shell.SetPreserveHoneyAccent(true); err != nil {
		t.Fatalf("SetPreserveHoneyAccent failed: %v", err)
	}
	if !shell.Settings().PreserveHoneyAccent() {
		t.Fatalf("the accent lock must report as enabled")
	}
	lockedAccent := shell.ActivePalette().AccentHoney
	if want := fixedHoneyAccent(); lockedAccent != want {
		t.Fatalf("locked accent = %q, want the Midnight Plum amber %q", lockedAccent, want)
	}
	if lockedAccent == freeAccent {
		t.Fatalf("locking the accent must override the theme accent")
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if !reopened.Settings().PreserveHoneyAccent() {
		t.Fatalf("the accent lock must survive a restart")
	}
	if reopened.ActivePalette().AccentHoney != lockedAccent {
		t.Fatalf("reopened accent = %q, want %q", reopened.ActivePalette().AccentHoney, lockedAccent)
	}
	if _, err := reopened.SetPreserveHoneyAccent(false); err != nil {
		t.Fatalf("releasing the accent lock failed: %v", err)
	}
	if got := reopened.ActivePalette().AccentHoney; got != freeAccent {
		t.Fatalf("released accent = %q, want the theme accent %q", got, freeAccent)
	}
}

// fixedHoneyAccent returns the amber of the Midnight Plum Dark preset, which is
// the accent the lock pins scanned themes to.
func fixedHoneyAccent() string {
	return theme.MidnightPlumDark().AccentHoney
}

func TestSettingsWindowListsScannedThemes(t *testing.T) {
	dir := t.TempDir()
	writeScannedTheme(t, dir)
	entries, err := DiscoverThemes(theme.ScanOptions{ThemesDir: dir})
	if err != nil {
		t.Fatalf("DiscoverThemes failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("scanned %d themes, want 1", len(entries))
	}
	opts := testShellOptions(t)
	opts.ThemeEntries = entries
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	themes := shell.Settings().Themes()
	if len(themes) < 3 {
		t.Fatalf("theme list = %d entries, want the two presets plus the scanned theme", len(themes))
	}
	var scannedID string
	hasPreset := false
	for _, option := range themes {
		if option.ID == theme.PresetMidnightPlumDarkID {
			hasPreset = true
		}
		if option.Source == theme.SourceCustom {
			scannedID = option.ID
		}
	}
	if !hasPreset {
		t.Fatalf("the built-in Midnight Plum preset must be listed")
	}
	if scannedID == "" {
		t.Fatalf("the scanned theme must be listed")
	}
	update, err := shell.SelectTheme(scannedID)
	if err != nil {
		t.Fatalf("SelectTheme(scanned) failed: %v", err)
	}
	if update.Entry.Source != theme.SourceCustom {
		t.Fatalf("scanned theme source = %q", update.Entry.Source)
	}
	if shell.ActivePalette().BgRail == "" {
		t.Fatalf("the scanned theme must resolve a full palette")
	}
}

// writeScannedTheme drops one loose VS Code theme file into dir.
func writeScannedTheme(t *testing.T, dir string) {
	t.Helper()
	body := `{
  "name": "Harbour Dusk",
  "type": "dark",
  "colors": {
    "editor.background": "#101418",
    "editor.foreground": "#e6edf3",
    "statusBar.background": "#161b22",
    "panel.background": "#12171d",
    "sideBar.background": "#0d1117",
    "terminal.background": "#0b0f14"
  },
  "tokenColors": []
}`
	if err := os.WriteFile(dir+"/harbour-dusk.json", []byte(body), 0o600); err != nil {
		t.Fatalf("write scanned theme: %v", err)
	}
}

func TestStatusSnapshot(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.ApplyBadgeState(testBadgeState()); err != nil {
		t.Fatalf("ApplyBadgeState failed: %v", err)
	}
	shell.ApplyWorkItems(testWorkItems())
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	status := shell.Status()
	if status.ActiveProject != "proj-alpha" {
		t.Fatalf("status project = %q", status.ActiveProject)
	}
	if status.ActiveBees != 1 || status.PendingReview != 1 {
		t.Fatalf("status bees = %d/%d, want 1 active and 1 pending review", status.ActiveBees, status.PendingReview)
	}
	if status.Unread != 2 {
		t.Fatalf("status unread = %d, want 2", status.Unread)
	}
	if status.BadgeState == nil || status.BadgeState.TotalUnread != 2 {
		t.Fatalf("status badge state = %+v", status.BadgeState)
	}
	if len(status.Themes) < 2 {
		t.Fatalf("status themes = %d, want the built-in presets", len(status.Themes))
	}
	if len(status.Menu.MenuBar) == 0 || len(status.Menu.Tray.Items) == 0 {
		t.Fatalf("status menu must carry both a menu bar and a tray")
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	if !strings.Contains(string(encoded), "\"activeProject\":\"proj-alpha\"") {
		t.Fatalf("status JSON is missing the active project: %s", encoded)
	}
}

// testShellOptionsFrom builds options that reuse an existing config file.
func testShellOptionsFrom(t *testing.T, configPath string) Options {
	t.Helper()
	opts := testShellOptions(t)
	opts.ConfigPath = configPath
	return opts
}

// testBadgeState is the badge snapshot the fake daemon reports.
func testBadgeState() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 2,
		BotDMUnread: 0,
		ByDomain:    map[string]int64{"work": 2},
		ByProject:   map[string]int64{"proj-alpha": 2},
		ByChannel:   map[string]int64{sidebar.ChannelTaskBoardID: 2},
		HasAlert:    false,
		UpdatedAt:   fixedClock(),
	}
}

func TestPaletteHandlesSpaceKeys(t *testing.T) {
	shell, err := NewShell(testShellOptions(t))
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	if _, err := shell.HandleKey(KeyEvent{Key: "k", Modifiers: ModCmd}); err != nil {
		t.Fatalf("open palette: %v", err)
	}
	for _, key := range []string{"o", "p", " ", "d", "space", "f"} {
		res, err := shell.HandleKey(KeyEvent{Key: key})
		if err != nil || !res.Handled {
			t.Fatalf("HandleKey(%q) = (%+v, %v), want handled", key, res, err)
		}
	}
	if got := shell.Palette().Query(); got != "op d f" {
		t.Fatalf("palette query = %q, want %q", got, "op d f")
	}
}

func TestShellConnectsToLocalDaemonUDS(t *testing.T) {
	dir, err := os.MkdirTemp("", "hc-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req rpcRequest
			if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
				http.Error(w, decErr.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: DaemonRPCVersion,
				ID:      req.ID,
				Result:  json.RawMessage(`{"ok":true}`),
			})
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	connector, err := NewConnector(Endpoint{SocketPath: sock}, nil)
	if err != nil {
		t.Fatalf("NewConnector failed: %v", err)
	}
	opts := testShellOptions(t)
	opts.Daemon = connector
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	if err := shell.ConnectDaemon(context.Background()); err != nil {
		t.Fatalf("ConnectDaemon failed: %v", err)
	}
	status := shell.Status()
	if !status.DaemonConnected || status.DaemonEndpoint != "unix://"+sock {
		t.Fatalf("status daemon fields = (%v, %q), want (true, %q)", status.DaemonConnected, status.DaemonEndpoint, "unix://"+sock)
	}
	if err := shell.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if shell.Status().DaemonConnected {
		t.Fatal("DaemonConnected = true after Shutdown, want false")
	}
}

func TestAccentChoiceRestoresAndResets(t *testing.T) {
	shell := newTestShell(t)
	orig := shell.ActivePalette().AccentHoney
	if _, err := shell.SetAccentToken("statusReview"); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatal(err)
	}
	if p := reopened.ActivePalette(); p.AccentHoney != p.StatusReview || p.AccentHoney == orig {
		t.Fatal("accent not restored")
	}
	if _, err := reopened.SetAccentToken("textPrimary"); err == nil {
		t.Fatal("unexpected token accepted")
	}
	if _, err := reopened.SetAccentToken(""); err != nil || reopened.ActivePalette().AccentHoney != orig {
		t.Fatalf("reset accent: %v", err)
	}
}

func TestCustomAccentPersistence(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SetAccentToken("#1284F5"); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.SelectTheme(customHoneyThemeID); err != nil {
		t.Fatal(err)
	}
	if got := reopened.ActivePalette().AccentHoney; got != "#1284F5" {
		t.Fatalf("lost custom colour: %s", got)
	}
}

// botTestShell builds a shell whose sidebar holds the bots of this computer
// beside one session a native bot runs, which must never reach the project
// session list.
func botTestShell(t *testing.T) *Shell {
	t.Helper()
	opts := testShellOptions(t)
	opts.Sessions = append(opts.Sessions, sidebar.Session{
		ID: "sess-bot-1", Title: "Reviewer", Kind: sidebar.SessionKindBot, Tier: protocol.TierBot, Icon: sidebar.IconBot,
	})
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	return shell
}

// botRowByID finds one bot row of the shell's bot list.
func botRowByID(t *testing.T, rows []sidebar.BotDM, id string) sidebar.BotDM {
	t.Helper()
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("the bot list holds no row %q (%d rows)", id, len(rows))
	return sidebar.BotDM{}
}

// sidebarRowByID finds one rendered row of the sidebar across every section.
func sidebarRowByID(t *testing.T, shell *Shell, id string) sidebar.Row {
	t.Helper()
	for _, section := range shell.Sidebar().Sections() {
		for _, row := range section.Rows {
			if row.ID == id {
				return row
			}
		}
	}
	t.Fatalf("the sidebar renders no row %q", id)
	return sidebar.Row{}
}

// TestSidebarSessionsDropBotSessions proves a session a bot runs never reaches
// the project session list of the sidebar, while it stays in the session list
// the shell knows.
func TestSidebarSessionsDropBotSessions(t *testing.T) {
	shell := botTestShell(t)
	rows := shell.SidebarSessions()
	if len(rows) != len(testSessions()) {
		t.Fatalf("sidebar sessions = %+v, want the %d project sessions", rows, len(testSessions()))
	}
	for _, row := range rows {
		if row.ID == "sess-bot-1" || row.Kind == sidebar.SessionKindBot {
			t.Errorf("session row = %+v, want the bot session left out", row)
		}
	}
	if len(shell.Sessions()) != len(testSessions())+1 {
		t.Errorf("known sessions = %d, want the bot session kept in the session list", len(shell.Sessions()))
	}
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	for _, section := range shell.Sidebar().Sections() {
		for _, row := range section.Rows {
			if row.ID == "sess-bot-1" {
				t.Fatalf("the project session section renders the bot session %+v", row)
			}
		}
	}
}

// TestReplaceWorkspaceCachesTheBotsOfThisComputer proves the workspace fills the
// bot cache the shell updates from events, and that the sidebar shows exactly
// those bots with the unread count the badge projection set.
func TestReplaceWorkspaceCachesTheBotsOfThisComputer(t *testing.T) {
	shell := newTestShell(t)
	ws := Workspace{
		Projects: testProjects(),
		Sessions: testSessions(),
		Bots: []sidebar.BotDM{
			{ID: "bot-1", Title: "Reviewer", Detail: "reviews changes", Unread: 3},
		},
		LocalBots: []LocalBot{
			{ID: "bot-1", Name: "Reviewer", Description: "reviews changes", Domain: "work", Status: sidebar.BotStatusRunning, Enabled: true},
			{ID: "bot-2", Name: "Planner"},
		},
		Plugins: testPlugins(),
	}
	if err := shell.ReplaceWorkspace(ws); err != nil {
		t.Fatalf("ReplaceWorkspace failed: %v", err)
	}
	cached := shell.LocalBots()
	if len(cached) != 2 {
		t.Fatalf("cached bots = %+v, want the two bots the daemon reported", cached)
	}
	if cached[0].Kind != sidebar.BotKindNative || cached[1].Kind != sidebar.BotKindNative {
		t.Errorf("cached kinds = %q/%q, want every bot read as one the user created", cached[0].Kind, cached[1].Kind)
	}
	rows := shell.Bots()
	reviewer := botRowByID(t, rows, "bot-1")
	if reviewer.Title != "Reviewer" || reviewer.Detail != "reviews changes" || reviewer.Domain != "work" {
		t.Errorf("reviewer row = %+v, want the bot the daemon reported", reviewer)
	}
	if reviewer.Status != sidebar.BotStatusRunning || reviewer.Kind != sidebar.BotKindNative {
		t.Errorf("reviewer row = %+v, want its live status and its kind", reviewer)
	}
	if reviewer.Unread != 3 {
		t.Errorf("reviewer unread = %d, want the badge count of the workspace row", reviewer.Unread)
	}
	planner := botRowByID(t, rows, "bot-2")
	if planner.Title != "Planner" || planner.Domain != "" || planner.Status != "" {
		t.Errorf("planner row = %+v, want an ordinary bot with no domain and no session", planner)
	}
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM failed: %v", err)
	}
	rendered := sidebarRowByID(t, shell, "bot-1")
	if rendered.Status != sidebar.BotStatusRunning || rendered.DotToken != sidebar.TokenStatusSuccess {
		t.Errorf("rendered bot row = %+v, want the running status light", rendered)
	}
}

// TestApplyBotEventUpdatesTheCachedBots proves the bot events of the gateway
// stream drive the bot cache and the sidebar list, and that an event that names
// nothing is refused instead of cached.
func TestApplyBotEventUpdatesTheCachedBots(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.SetLocalBots([]LocalBot{{ID: "bot-1", Name: "Reviewer", Status: sidebar.BotStatusIdle}}); err != nil {
		t.Fatalf("SetLocalBots failed: %v", err)
	}
	seeded := botRowByID(t, shell.Bots(), "bot-reviewer")
	if seeded.Unread != 1 {
		t.Errorf("seeded bot unread = %d, want the row the shell was assembled with kept", seeded.Unread)
	}

	if err := shell.ApplyBotEvent(BotEvent{
		Kind: BotEventUpdated,
		Bot:  LocalBot{ID: "bot-1", Name: "Reviewer", Description: "reviews changes", Status: sidebar.BotStatusRunning},
	}); err != nil {
		t.Fatalf("bot.updated failed: %v", err)
	}
	cached := shell.LocalBots()
	if len(cached) != 1 || cached[0].Status != sidebar.BotStatusRunning || cached[0].Kind != sidebar.BotKindNative {
		t.Fatalf("cached bots = %+v, want the bot updated in place", cached)
	}
	row := botRowByID(t, shell.Bots(), "bot-1")
	if row.Status != sidebar.BotStatusRunning || row.Title != "Reviewer" || row.Detail != "reviews changes" {
		t.Errorf("bot row = %+v, want the updated bot", row)
	}

	if err := shell.ApplyBotEvent(BotEvent{Kind: BotEventUpdated, Bot: LocalBot{ID: "bot-2", Name: "Planner"}}); err != nil {
		t.Fatalf("bot.updated of a new bot failed: %v", err)
	}
	if len(shell.LocalBots()) != 2 {
		t.Errorf("cached bots = %+v, want the new bot appended", shell.LocalBots())
	}
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM failed: %v", err)
	}
	if got := sidebarRowByID(t, shell, "bot-1"); got.Status != sidebar.BotStatusRunning || got.DotToken != sidebar.TokenStatusSuccess {
		t.Errorf("rendered bot row = %+v, want the running status light", got)
	}

	if err := shell.ApplyBotEvent(BotEvent{
		Kind:       BotEventEscalationCreated,
		Escalation: BotEscalation{ID: "esc-1", BotID: "bot-1", Title: "Ship it?"},
	}); err != nil {
		t.Fatalf("bot.escalation.created failed: %v", err)
	}
	escalations := shell.BotEscalations()
	if len(escalations) != 1 || !escalations[0].Pending() || escalations[0].BotID != "bot-1" {
		t.Fatalf("escalations = %+v, want the pending escalation of bot-1", escalations)
	}
	if err := shell.ApplyBotEvent(BotEvent{
		Kind: BotEventEscalationDecided,
		Escalation: BotEscalation{
			ID: "esc-1", BotID: "bot-1", Status: BotEscalationApproved, Decision: "approve", Note: "go ahead",
		},
	}); err != nil {
		t.Fatalf("bot.escalation.decided failed: %v", err)
	}
	escalations = shell.BotEscalations()
	if len(escalations) != 1 || escalations[0].Pending() || escalations[0].Status != BotEscalationApproved {
		t.Errorf("escalations = %+v, want the answered escalation replaced in place", escalations)
	}

	if err := shell.ApplyBotEvent(BotEvent{Kind: BotEventDeleted, BotID: "bot-1"}); err != nil {
		t.Fatalf("bot.deleted failed: %v", err)
	}
	cached = shell.LocalBots()
	if len(cached) != 1 || cached[0].ID != "bot-2" {
		t.Errorf("cached bots = %+v, want only the bot that was not deleted", cached)
	}
	if len(shell.BotEscalations()) != 0 {
		t.Errorf("escalations = %+v, want the escalations of the deleted bot dropped", shell.BotEscalations())
	}
	for _, row := range shell.Bots() {
		if row.ID == "bot-1" {
			t.Errorf("bot list still holds the deleted row %+v", row)
		}
	}

	for _, ev := range []BotEvent{{Kind: "bot.mystery"}, {Kind: BotEventUpdated}, {Kind: BotEventDeleted}} {
		if err := shell.ApplyBotEvent(ev); err == nil {
			t.Errorf("ApplyBotEvent(%+v) must fail: the event names no bot", ev)
		}
	}
}
