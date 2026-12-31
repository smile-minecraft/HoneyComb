package stage

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// TestEmptyStatesAreLocalizedAndWrapped proves the empty-state guidance of both
// stage views follows the host locale and wraps long sentences instead of
// cutting them mid-word.
func TestEmptyStatesAreLocalizedAndWrapped(t *testing.T) {
	const locale = i18n.LocaleZhTW
	body := i18n.T(locale, "The tasks your agents track show up here, from Open to Done.")
	title := i18n.T(locale, "No work items yet")
	if title == "No work items yet" || body == "The tasks your agents track show up here, from Open to Done." {
		t.Fatalf("zh-TW catalog is missing the kanban empty-state copy")
	}

	ctrl := NewController(Rect{Width: 1000, Height: 760})
	ctrl.SetLocale(locale)
	if err := ctrl.SetView(ViewKanban); err != nil {
		t.Fatalf("SetView(ViewKanban) = %v", err)
	}
	commands := ctrl.Render(0)
	if got := commandText(commands, "kanban.empty.title"); got != title {
		t.Fatalf("kanban title = %q, want %q", got, title)
	}
	joined := joinedBodyLines(commands, "kanban.empty.body")
	if joined != body {
		t.Fatalf("kanban body = %q, want full sentence %q", joined, body)
	}
	if got := commandText(commands, "kanban.empty.hint"); got != i18n.T(locale, "Start a session and ask for a plan.") {
		t.Fatalf("kanban hint = %q", got)
	}

	if err := ctrl.SetView(ViewHexMap); err != nil {
		t.Fatalf("SetView(ViewHexMap) = %v", err)
	}
	commands = ctrl.Render(0)
	if got := commandText(commands, "hex.empty.title"); got != i18n.T(locale, "No plan tiles yet") {
		t.Fatalf("hex title = %q", got)
	}
	if got := joinedBodyLines(commands, "hex.empty.body"); got != i18n.T(locale, "Each task of a plan becomes a tile on this map.") {
		t.Fatalf("hex body = %q", got)
	}
	if got := commandText(commands, "hex.empty.hint"); got != i18n.T(locale, "Start a session and ask for a plan.") {
		t.Fatalf("hex hint = %q", got)
	}
}

// TestEmptyStateBodyWrapsInsteadOfTruncating checks the English body, which
// does not fit on one line at the card width, across multiple lines.
func TestEmptyStateBodyWrapsInsteadOfTruncating(t *testing.T) {
	ctrl := NewController(Rect{Width: 1000, Height: 760})
	ctrl.SetLocale(i18n.LocaleEN)
	if err := ctrl.SetView(ViewKanban); err != nil {
		t.Fatalf("SetView(ViewKanban) = %v", err)
	}
	commands := ctrl.Render(0)
	body := i18n.T(i18n.LocaleEN, "The tasks your agents track show up here, from Open to Done.")
	if got := joinedBodyLines(commands, "kanban.empty.body"); got != body {
		t.Fatalf("wrapped English body = %q, want %q", got, body)
	}
	if len(commandsWithTag(commands, "kanban.empty.body.line2")) == 0 {
		t.Fatalf("expected the long English body to wrap onto a second line")
	}
	for _, cmd := range commandsWithTag(commands, "kanban.empty.body") {
		if strings.HasSuffix(cmd.Text, "...") {
			t.Fatalf("empty-state body is still truncated: %q", cmd.Text)
		}
	}
}

func commandText(commands []DrawCommand, tag string) string {
	found := commandsWithTag(commands, tag)
	if len(found) != 1 {
		return ""
	}
	return found[0].Text
}

func joinedBodyLines(commands []DrawCommand, tag string) string {
	var parts []string
	for _, cmd := range commands {
		if cmd.Tag == tag || strings.HasPrefix(cmd.Tag, tag+".line") {
			parts = append(parts, cmd.Text)
		}
	}
	return strings.Join(parts, " ")
}
