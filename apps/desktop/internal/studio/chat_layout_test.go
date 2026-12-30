package studio

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestCompactConversationLayout(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	appendUserMessage(t, m, tt, "bubble", "Hello")
	row, ok := tt.Find("Message bubble")
	if !ok {
		t.Fatal("missing user message")
	}
	bubble, ok := tt.Find("Outgoing bubble")
	if !ok || bubble.X < row.X+row.W/2 || bubble.X+bubble.W > row.X+row.W+1 {
		t.Errorf("short outgoing message not on right: %v in %v", bubble, row)
	}
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunRunning, AgentName: "Codex"}
	m.refresh()
	tt.Frame()
	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatal("missing composer")
	}
	hint, ok := tt.Find("Session run")
	if !ok || hint.H > 28 || hint.Y < composer.Y+composer.H-1 || !tt.HasText("Codex is working") {
		t.Errorf("working hint %v, composer %v", hint, composer)
	}
}

func TestActivityAndTableContent(t *testing.T) {
	if got := conversationStepIconName(protocol.TurnWorkStep{Kind: "thinking", Label: "Thinking", Detail: "Read diff"}); got != "inspect" {
		t.Errorf("thinking icon %s", got)
	}
	cells := splitTableRow("| **Wave** | `a|b` | x\\|y |")
	if len(cells) != 3 || cells[1] != "`a|b`" || cells[2] != "x|y" {
		t.Errorf("table cells %q", cells)
	}
	m, tt := conversationWindow(t)
	tt.Frame()
	appendUserMessage(t, m, tt, "table", "| **Wave** | `scopePaths` |\n|:---|---:|\n| **One** | `cmd/**` |")
	if raw := strings.Join(tt.Texts(), " "); strings.Contains(raw, "**Wave**") || strings.Contains(raw, "`scopePaths`") {
		t.Error("visible Markdown in table")
	}
}

func TestActivitySummaryKeepsUsefulOutput(t *testing.T) {
	for _, tc := range []struct{ label, detail, want, summary string }{
		{"File ../../../../Users/me/.honeycomb/worktrees/sessions/session-8/apps/main.go", "Showing lines 1-20", "Read apps/main.go", "Showing lines 1-20"},
		{"MCP Tool work_create", `{"summary":"Created","data":{"verbose":true}}`, "Work create", "Created"},
		{"MCP Tool work_create", `{"data":{"long":`, "Work create", ""},
		{"go test ./...", "exit 1", "go test ./...", "exit 1"},
	} {
		label, detail := activitySummary(protocol.TurnWorkStep{Label: tc.label, Detail: tc.detail})
		if label != tc.want || detail != tc.summary {
			t.Errorf("got %q %q, want %q %q", label, detail, tc.want, tc.summary)
		}
	}
	seen := map[string]bool{}
	for kind, portrait := range chatPortraits() {
		if !portrait.valid() {
			t.Errorf("invalid portrait %s", kind)
		}
		seen[string(assets.CompanionSVG(kind))] = true
	}
	if len(seen) != 8 {
		t.Errorf("got %d distinct portraits", len(seen))
	}
}

func TestCatalogFilterKeepsEditor(t *testing.T) {
	m, tt, _ := capabilityModel(t, map[string]string{daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer})
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Edit the github MCP server")
	m.capabilities.mcpFilter.Set("NOTION")
	tt.Frame()
	if _, ok := tt.Find("MCP server github"); ok {
		t.Error("unmatched server still shown")
	}
	for _, label := range []string{"MCP server notion", "MCP server form"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing %s", label)
		}
	}
}

// TestSkillFilterKeepsEditor proves the search of the Skills page narrows the
// catalog alone: the form the person is filling stays open while the rows go.
func TestSkillFilterKeepsEditor(t *testing.T) {
	m, tt, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodSkillGet:           `{"name":"release-notes","description":"Writes the release notes of a version.","layer":"canonical","content":"# Release notes"}`,
	})
	openSkillsPage(t, tt)
	pressInSettings(t, tt, "Edit the release-notes skill")
	m.capabilities.skillFilter.Set("NOTHING MATCHES THIS")
	tt.Frame()
	if _, ok := tt.Find("Skill release-notes"); ok {
		t.Error("unmatched skill still shown")
	}
	if _, ok := tt.Find("Skill form"); !ok {
		t.Error("missing Skill form")
	}
}

func TestCustomAccentValues(t *testing.T) {
	m, tt := newTestWindow(t)
	tt.Frame()
	press(t, tt, "Settings")
	press(t, tt, "Open the Appearance settings page")
	m.accentDraft.text.Set("18, 132, 245")
	tt.Frame()
	pressInSettings(t, tt, "Apply accent")
	if got := m.shell.ActivePalette().AccentHoney; got != "#1284F5" {
		t.Fatalf("RGB became %q", got)
	}
	m.accentDraft.text.Set("256,0,0")
	if _, ok := m.accentDraft.value(); ok {
		t.Fatal("accepted invalid RGB")
	}
	m.accentDraft.text.Set("#ab23cd")
	tt.Frame()
	pressInSettings(t, tt, "Apply accent")
	if got := m.shell.ActivePalette().AccentHoney; got != "#AB23CD" {
		t.Fatalf("HEX became %q", got)
	}
	pressInSettings(t, tt, "RGB / HEX")
	tt.Frame()
}
