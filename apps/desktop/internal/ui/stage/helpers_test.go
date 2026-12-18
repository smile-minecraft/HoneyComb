package stage

import (
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testNow is the fixed timestamp used by transcript fixtures.
var testNow = time.Date(2025, time.March, 14, 9, 26, 0, 0, time.UTC)

// testPalette returns a palette whose slots carry readable palette keys rather
// than colour literals, so tests can prove that views emit semantic tokens and
// never embed colours.
func testPalette() protocol.ThemePalette {
	return protocol.ThemePalette{
		ID:             "test-palette",
		Name:           "Test Palette",
		BgCanvas:       "palette.bgCanvas",
		BgSurface:      "palette.bgSurface",
		BgElevated:     "palette.bgElevated",
		BgHover:        "palette.bgHover",
		BgActive:       "palette.bgActive",
		BorderHairline: "palette.borderHairline",
		BorderDefault:  "palette.borderDefault",
		TextPrimary:    "palette.textPrimary",
		TextSecondary:  "palette.textSecondary",
		TextMuted:      "palette.textMuted",
		AccentHoney:    "palette.accentHoney",
		AccentBot:      "palette.accentBot",
		SignalRed:      "palette.signalRed",
		StatusSuccess:  "palette.statusSuccess",
		StatusReview:   "palette.statusReview",
		TrackBg:        "palette.trackBg",
		TrackFill:      "palette.trackFill",
	}
}

// testHexSnapshot returns a plan with five tiles across every tile state and
// one WorkBee attached to the in-progress tile.
func testHexSnapshot() protocol.PlanHexMapSnapshot {
	worker := protocol.WorkBeeInstance{
		RunID:       "run-worker",
		Name:        "WorkBee Amber",
		Role:        protocol.RunRoleWorker,
		Variant:     protocol.BeeVisualWorkerAmber,
		Model:       "test-model",
		TaskID:      "task-b",
		CurrentStep: "Wiring kanban columns",
		Status:      protocol.WorkBeeStatusRunning,
		ElapsedMs:   580000,
	}
	return protocol.PlanHexMapSnapshot{
		ProjectID: "proj-1",
		PlanID:    "plan-1",
		PlanTitle: "Stage views",
		UpdatedAt: testNow,
		Tiles: []protocol.HexTile{
			{Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-a", ShortTitle: "Hex map", State: protocol.HexTileDone},
			{Coord: protocol.AxialCoord{Q: 1, R: 0}, WorkID: "task-b", ShortTitle: "Kanban board", State: protocol.HexTileInProgress, Bee: &worker},
			{Coord: protocol.AxialCoord{Q: 0, R: 1}, WorkID: "task-c", ShortTitle: "Conversation", State: protocol.HexTileReview},
			{Coord: protocol.AxialCoord{Q: 1, R: -1}, WorkID: "task-d", ShortTitle: "Blocked path", State: protocol.HexTileBlocked},
			{Coord: protocol.AxialCoord{Q: -1, R: 1}, WorkID: "task-e", ShortTitle: "Open slot", State: protocol.HexTileOpen},
		},
	}
}

// testWorkItem builds a work item for the board fixtures.
func testWorkItem(id string, status protocol.WorkStatus) protocol.WorkItem {
	return protocol.WorkItem{
		ID:        id,
		Title:     "Title " + id,
		WorkType:  protocol.WorkTypeFeature,
		Status:    status,
		Priority:  protocol.PriorityNormal,
		CreatedAt: testNow,
		UpdatedAt: testNow,
	}
}

// testWorkItems returns one item per lifecycle status plus an extra done item.
func testWorkItems() []protocol.WorkItem {
	return []protocol.WorkItem{
		testWorkItem("task-a", protocol.WorkStatusOpen),
		testWorkItem("task-b", protocol.WorkStatusInProgress),
		testWorkItem("task-c", protocol.WorkStatusReview),
		testWorkItem("task-d", protocol.WorkStatusBlocked),
		testWorkItem("task-e", protocol.WorkStatusDone),
		testWorkItem("task-f", protocol.WorkStatusDone),
	}
}

// assertASCII fails when value holds any character outside printable ASCII,
// which keeps system emoji and decorative glyphs out of stage copy.
func assertASCII(t *testing.T, label, value string) {
	t.Helper()
	for _, r := range value {
		if r < 0x20 || r > 0x7e {
			t.Fatalf("%s contains non-ASCII rune %U in %q", label, r, value)
		}
	}
}

// assertNoColourLiteral fails when value looks like a hardcoded colour.
func assertNoColourLiteral(t *testing.T, label, value string) {
	t.Helper()
	lowered := strings.ToLower(value)
	if strings.Contains(lowered, "#") || strings.Contains(lowered, "rgb(") || strings.Contains(lowered, "hsl(") {
		t.Fatalf("%s embeds a colour literal in %q", label, value)
	}
}

// assertCommandsUseTokens checks every emitted primitive against the theme
// palette contract: paints are valid stage tokens that resolve, tags and copy
// are plain ASCII, and nothing embeds a colour literal.
func assertCommandsUseTokens(t *testing.T, commands []DrawCommand) {
	t.Helper()
	palette := testPalette()
	if len(commands) == 0 {
		t.Fatalf("expected at least one draw command")
	}
	for i, command := range commands {
		where := "command " + command.Tag
		if where == "command " {
			where = "command"
		}
		assertASCII(t, where+" tag", command.Tag)
		assertNoColourLiteral(t, where+" tag", command.Tag)
		if command.Kind == DrawText {
			assertASCII(t, where+" text", command.Text)
			assertNoColourLiteral(t, where+" text", command.Text)
		}
		for _, field := range []struct {
			name  string
			token Token
		}{
			{"fill", command.Fill},
			{"stroke", command.Stroke},
			{"text", command.TextToken},
		} {
			if field.token == TokenNone {
				continue
			}
			if !field.token.Valid() {
				t.Fatalf("%s (index %d) %s token %q is not a stage token", where, i, field.name, field.token)
			}
			resolved, ok := field.token.Resolve(palette)
			if !ok || strings.TrimSpace(resolved) == "" {
				t.Fatalf("%s (index %d) %s token %q does not resolve", where, i, field.name, field.token)
			}
		}
	}
}

// commandsWithTag returns every command carrying tag.
func commandsWithTag(commands []DrawCommand, tag string) []DrawCommand {
	out := make([]DrawCommand, 0, 4)
	for _, command := range commands {
		if command.Tag == tag {
			out = append(out, command)
		}
	}
	return out
}
