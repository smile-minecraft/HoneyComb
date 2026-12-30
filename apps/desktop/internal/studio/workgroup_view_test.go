package studio

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestWorkGroupStepIconsHandleKinds(t *testing.T) {
	for _, tc := range []struct {
		name string
		step protocol.TurnWorkStep
		want string
	}{
		{"thinking kind", protocol.TurnWorkStep{Kind: "thinking", Label: "Thinking", Detail: "Read diff", Status: protocol.TurnStatusCompleted}, "inspect"},
		{"reasoning kind", protocol.TurnWorkStep{Kind: "reasoning", Label: "Reasoning", Detail: "Run command", Status: protocol.TurnStatusCompleted}, "inspect"},
		{"thinking label on a tool call", protocol.TurnWorkStep{Kind: "tool_call", Label: "Thinking", Detail: "Read file", Status: protocol.TurnStatusCompleted}, "inspect"},
		{"tool call mcp tool", protocol.TurnWorkStep{Kind: "tool_call", Label: "MCP Tool work_create", Detail: "Read file", Status: protocol.TurnStatusCompleted}, "plug"},
		{"tool result file", protocol.TurnWorkStep{Kind: "tool_result", Label: "File apps/main.go", Status: protocol.TurnStatusCompleted}, "files"},
		{"tool call command label wins over detail", protocol.TurnWorkStep{Kind: "tool_call", Label: "Run scripts/verify.sh", Detail: "Read file", Status: protocol.TurnStatusCompleted}, "terminal"},
		{"tool call result prefix", protocol.TurnWorkStep{Kind: "tool_result", Label: "Result bash", Detail: "edit file", Status: protocol.TurnStatusCompleted}, "terminal"},
		{"file change", protocol.TurnWorkStep{Kind: "file_change", Label: "Changed apps/main.go", Status: protocol.TurnStatusCompleted}, "files"},
		{"permission request", protocol.TurnWorkStep{Kind: "permission_request", Label: "Ask", Status: protocol.TurnStatusCompleted}, "warning"},
		{"error", protocol.TurnWorkStep{Kind: "error", Label: "Something broke", Status: protocol.TurnStatusCompleted}, "warning"},
		{"subagent report", protocol.TurnWorkStep{Kind: "subagent_report", Label: "Report", Status: protocol.TurnStatusCompleted}, "bot"},
		{"failed step keeps warning", protocol.TurnWorkStep{Kind: "thinking", Label: "Thinking", Status: protocol.TurnStatusFailed}, "warning"},
		{"cancelled step pauses", protocol.TurnWorkStep{Kind: "file_change", Label: "Changed", Status: protocol.TurnStatusCancelled}, "pause"},
	} {
		if got := conversationStepIconName(tc.step); got != tc.want {
			t.Errorf("%s: icon = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWorkGroupStepTokensUseMutedAccentAndRed(t *testing.T) {
	if got := conversationStepToken(protocol.TurnStatusCompleted); got != "textMuted" {
		t.Errorf("completed token = %q, want textMuted", got)
	}
	if got := conversationStepToken(protocol.TurnStatusRunning); got != "accentBot" {
		t.Errorf("running token = %q, want accentBot", got)
	}
	if got := conversationStepToken(protocol.TurnStatusFailed); got != "signalRed" {
		t.Errorf("failed token = %q, want the red danger token", got)
	}
}

func TestActivitySummaryCleansPathsToolsAndPayloads(t *testing.T) {
	for _, tc := range []struct {
		name       string
		step       protocol.TurnWorkStep
		wantLabel  string
		wantDetail string
	}{
		{
			"deep worktree path",
			protocol.TurnWorkStep{Label: "File ../../../../../../Users/smile/.honeycomb/worktrees/sessions/session-9/apps/desktop/internal/studio/view.go", Detail: "Showing lines 1-20"},
			"Read apps/desktop/internal/studio/view.go", "Showing lines 1-20",
		},
		{
			"mcp tool with smilework prefix",
			protocol.TurnWorkStep{Label: "MCP Tool smilework_work_get", Detail: "smilework_work_get"},
			"Work get", "",
		},
		{
			"call prefix",
			protocol.TurnWorkStep{Label: "Call work_create", Detail: "work_create"},
			"Work create", "",
		},
		{
			"success json summary",
			protocol.TurnWorkStep{Label: "MCP Tool verify_run", Detail: `{"summary":"All checks passed","data":{"raw":true}}`},
			"Verify run", "All checks passed",
		},
		{
			"success json without summary is hidden",
			protocol.TurnWorkStep{Label: "MCP Tool work_list", Detail: `{"data":{"rows":[1,2,3]}}`},
			"Work list", "",
		},
		{
			"failed json error",
			protocol.TurnWorkStep{Label: "MCP Tool work_update", Detail: `{"error":"VERSION_CONFLICT"}`, Status: protocol.TurnStatusFailed},
			"Work update", "VERSION_CONFLICT",
		},
		{
			"truncated json is hidden",
			protocol.TurnWorkStep{Label: "MCP Tool work_get", Detail: `{"data":{"long":`},
			"Work get", "",
		},
		{
			"thinking shows its content",
			protocol.TurnWorkStep{Kind: "thinking", Label: "Thinking", Detail: "Inspecting the patch"},
			"Inspecting the patch", "",
		},
		{
			"success exit noise is dropped",
			protocol.TurnWorkStep{Label: "go test ./...", Detail: "Command exited with code 0"},
			"go test ./...", "",
		},
		{
			"failed exit stays",
			protocol.TurnWorkStep{Label: "go test ./...", Detail: "exit 1", Status: protocol.TurnStatusFailed},
			"go test ./...", "exit 1",
		},
		{
			"leading parent dirs are dropped",
			protocol.TurnWorkStep{Label: "File ../../../../notes/todo.md", Detail: ""},
			"Read notes/todo.md", "",
		},
	} {
		label, detail := activitySummary(tc.step)
		if label != tc.wantLabel || detail != tc.wantDetail {
			t.Errorf("%s: got %q %q, want %q %q", tc.name, label, detail, tc.wantLabel, tc.wantDetail)
		}
	}
	if label, detail := activitySummaryAt(protocol.TurnWorkStep{Label: "File /repo/garden/apps/main.go", Detail: "/repo/garden/log.txt"}, "/repo/garden"); label != "Read apps/main.go" || detail != "log.txt" {
		t.Errorf("workspace root cleanup: got %q %q", label, detail)
	}
}

func TestWorkGroupActivitySummaryNamesTheTurn(t *testing.T) {
	m, _ := newTestWindow(t)
	steps := []protocol.TurnWorkStep{
		{Kind: "read", Label: "Read a", Status: protocol.TurnStatusCompleted},
		{Kind: "read", Label: "Read b", Status: protocol.TurnStatusCompleted},
		{Kind: "run", Label: "Run checks", Status: protocol.TurnStatusFailed},
		{Kind: "tool_call", Label: "MCP Tool work_create", Status: protocol.TurnStatusCompleted},
		{Kind: "tool_call", Label: "MCP Tool work_update", Status: protocol.TurnStatusCompleted},
	}
	if got := m.workgroupActivitySummary(steps); got != "Read 2 file(s), ran 1 command(s) and used 2 MCP tool(s)" {
		t.Errorf("summary = %q", got)
	}
	if got := workgroupActivityIcon(steps); got != "plug" {
		t.Errorf("summary icon = %q, want plug", got)
	}
	edited := []protocol.TurnWorkStep{
		{Kind: "edit", Label: "Edit a", Status: protocol.TurnStatusCompleted},
		{Kind: "search", Label: "Search b", Status: protocol.TurnStatusCompleted},
	}
	if got := m.workgroupActivitySummary(edited); got != "Edited 1 file(s) and searched 1 time(s)" {
		t.Errorf("edited summary = %q", got)
	}
	if got := m.workgroupActivitySummary(nil); got != "" {
		t.Errorf("empty summary = %q", got)
	}
}

func TestWorkGroupLongShowsSummaryAndBoundedActivityScroll(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	steps := make([]protocol.TurnWorkStep, 0, 14)
	for i := range 9 {
		steps = append(steps, protocol.TurnWorkStep{ID: "read-" + string(rune('a'+i)), Kind: "read", Label: "Read a source file", Status: protocol.TurnStatusCompleted})
	}
	for i := range 2 {
		steps = append(steps, protocol.TurnWorkStep{ID: "run-" + string(rune('a'+i)), Kind: "run", Label: "Run the checks", Status: protocol.TurnStatusCompleted})
	}
	for i := range 2 {
		steps = append(steps, protocol.TurnWorkStep{ID: "mcp-" + string(rune('a'+i)), Kind: "tool_call", Label: "MCP Tool work_get", Status: protocol.TurnStatusCompleted})
	}
	steps = append(steps, protocol.TurnWorkStep{
		ID: "last", Kind: "read", Status: protocol.TurnStatusCompleted,
		Label: "File ../../../../../../Users/smile/.honeycomb/worktrees/sessions/session-9/apps/desktop/internal/studio/view.go",
	})
	model.Shell().Stage().UpsertWorkGroup(protocol.TurnWorkGroup{
		ID: "turn-long", SessionID: demoGenUIConversationSession, TurnID: "turn-long",
		Status: protocol.TurnStatusCompleted, StartedAt: fixedNow(), DurationMs: 60000,
		Steps: steps,
	})
	model.refresh()
	tt.Frame()
	tt.Frame()

	const summary = "Read 10 file(s), ran 2 command(s) and used 2 MCP tool(s)"
	scrollIntoView(t, model, tt, summary)
	if !tt.HasText(summary) {
		t.Fatalf("the long work group misses its activity summary: %q", tt.Texts())
	}
	scrollIntoView(t, model, tt, "Read apps/desktop/internal/studio/view.go")
	if raw := strings.Join(tt.Texts(), " "); strings.Contains(raw, "../../../../") {
		t.Errorf("the work group still shows a relative worktree path: %q", raw)
	}
	history, ok := tt.Find("Activity history")
	if !ok {
		t.Fatal("the long work group has no bounded activity scroll area")
	}
	if history.H > workgroupScrollHeight+1 {
		t.Errorf("activity history height = %v, want at most %v", history.H, workgroupScrollHeight)
	}
}

func TestWorkGroupShortSkipsActivitySummary(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	steps := []protocol.TurnWorkStep{
		{ID: "s1", Kind: "read", Label: "Read the shell controllers", Status: protocol.TurnStatusCompleted},
		{ID: "s2", Kind: "edit", Label: "Add the native view package", Status: protocol.TurnStatusCompleted},
		{ID: "s3", Kind: "run", Label: "Run scripts/verify.sh", Status: protocol.TurnStatusCompleted},
	}
	model.Shell().Stage().UpsertWorkGroup(protocol.TurnWorkGroup{
		ID: "turn-short", SessionID: demoGenUIConversationSession, TurnID: "turn-short",
		Status: protocol.TurnStatusCompleted, StartedAt: fixedNow(), DurationMs: 20000,
		Steps: steps,
	})
	model.refresh()
	tt.Frame()
	tt.Frame()
	if tt.HasText("Read 1 file(s), edited 1 file(s) and ran 1 command(s)") {
		t.Error("a short work group showed an activity summary header")
	}
	if _, ok := tt.Find("Activity history"); ok {
		t.Error("a short work group used the bounded activity scroll area")
	}
}
