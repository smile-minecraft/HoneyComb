package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestWorkGroupClassifyDiffLines(t *testing.T) {
	for _, tc := range []struct {
		line string
		want diffLineKind
	}{
		{"@@ -1,3 +1,4 @@", diffLineHunk},
		{"--- a/main.go", diffLineHeader},
		{"+++ b/main.go", diffLineHeader},
		{"+added line", diffLineAdded},
		{"-removed line", diffLineRemoved},
		{" context line", diffLineContext},
	} {
		if got := classifyDiffLine(tc.line); got != tc.want {
			t.Errorf("classifyDiffLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestWorkGroupExpandableStepShowsInputOutputDiffCopyAndDeckLink(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.SetClipboard("")
	tmp := t.TempDir()
	model.ws.root = tmp
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}
	tt.Frame()

	diffText := "@@ -1,2 +1,3 @@\n-oldLine()\n+newLine()\n context()\n"
	longThought := "First line of deep reasoning about the refactor.\nSecond line with the complete plan that must not be cut off into half a sentence."
	model.Shell().Stage().UpsertWorkGroup(protocol.TurnWorkGroup{
		ID: "turn-expand", SessionID: demoGenUIConversationSession, TurnID: "turn-expand",
		Status: protocol.TurnStatusCompleted, StartedAt: fixedNow(), DurationMs: 1200,
		Steps: []protocol.TurnWorkStep{
			{
				ID: "think-1", Kind: "thinking", Label: "Thinking",
				Detail: longThought, Status: protocol.TurnStatusCompleted,
			},
			{
				ID: "edit-1", Kind: "edit", Label: "Edit main.go",
				ToolName: "apply_patch", FilePath: "main.go",
				Input:  `{"path":"main.go","op":"replace"}`,
				Output: "patched main.go with 1 hunk",
				Diff:   diffText,
				Status: protocol.TurnStatusCompleted, DurationMs: 420,
			},
		},
	})
	model.refresh()
	tt.Frame()
	tt.Frame()

	// Thinking block starts collapsed for long multi-line thoughts and expands on click.
	scrollIntoView(t, model, tt, "Show full thinking")
	if tt.HasText("Second line with the complete plan") {
		t.Fatal("long thinking was already expanded before clicking")
	}
	tt.Click("Thinking")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Second line with the complete plan") {
		t.Fatalf("expanded thinking missing full text: %q", tt.Texts())
	}

	// Tool step starts collapsed; clicking expands Input, Output, and Diff.
	scrollIntoView(t, model, tt, "Edit main.go")
	if tt.HasText("patched main.go with 1 hunk") {
		t.Fatal("tool step output was visible before expanding")
	}
	tt.Click("Edit main.go")
	tt.Frame()
	tt.Frame()
	scrollIntoView(t, model, tt, "patched main.go with 1 hunk")
	for _, want := range []string{`{"path":"main.go","op":"replace"}`, "patched main.go with 1 hunk", "+newLine()", "-oldLine()", "@@ -1,2 +1,3 @@"} {
		if !tt.HasText(want) {
			t.Errorf("expanded step missing %q in %q", want, tt.Texts())
		}
	}

	// Clicking Copy diff puts the diff text on the clipboard.
	scrollIntoView(t, model, tt, "Copy diff")
	tt.Click("Copy diff")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.Clipboard() == diffText },
		"copy diff did not write diff to clipboard")

	// Clicking the FilePath link opens main.go in the Deck editor.
	scrollIntoView(t, model, tt, "main.go")
	tt.Click("main.go")
	tt.Frame()
	tt.Frame()
	if model.Shell().Deck().Collapsed() {
		t.Error("clicking FilePath link left Deck collapsed")
	}
	if got := model.Shell().Deck().Editor().Path(); got != "main.go" {
		t.Errorf("Deck editor path = %q, want main.go", got)
	}
}

func TestStepDeckPathRejectsPathsOutsideProjectRoot(t *testing.T) {
	const root = "/repo/garden"
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"relative in project", "apps/main.go", "apps/main.go"},
		{"relative with dot prefix", "./Dockerfile", "Dockerfile"},
		{"relative with space", "docs/Release Notes.md", "docs/Release Notes.md"},
		{"absolute inside project", "/repo/garden/apps/main.go", "apps/main.go"},
		{"session worktree path", "/Users/smile/.honeycomb/worktrees/sessions/s1/apps/main.go", "apps/main.go"},
		{"parent escape", "../other/secret.txt", ""},
		{"sibling prefix", "/repo/garden-other/apps/main.go", ""},
		{"absolute outside", "/etc/hosts", ""},
	} {
		if got := stepDeckPath(tc.path, root); got != tc.want {
			t.Errorf("%s: stepDeckPath(%q, %q) = %q, want %q", tc.name, tc.path, root, got, tc.want)
		}
	}
}
