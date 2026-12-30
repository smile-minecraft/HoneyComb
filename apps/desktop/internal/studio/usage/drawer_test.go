package usage

import (
	"testing"

	uiusage "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
)

// TestHandleChevronPointsTheWayTheDrawerMoves proves the handle arrow tells the
// user which way the card will go: up while the drawer is shut, down once it is
// open.
func TestHandleChevronPointsTheWayTheDrawerMoves(t *testing.T) {
	if got := HandleChevron(false); got != ChevronClosed {
		t.Errorf("closed handle arrow = %q, want %q", got, ChevronClosed)
	}
	if got := HandleChevron(true); got != ChevronOpen {
		t.Errorf("open handle arrow = %q, want %q", got, ChevronOpen)
	}
}

// TestDrawableSectionsDropsASectionWithNothingInIt proves the drawer never
// draws the title of a section that has no rows, as the Git section is before
// any project reports a branch, while the order of the rest stands.
func TestDrawableSectionsDropsASectionWithoutRows(t *testing.T) {
	sections := []uiusage.SectionView{
		section(uiusage.SectionTools, "Tools", row("Local Host")),
		section(uiusage.SectionGit, "Git"),
		section(uiusage.SectionMeters, "Meters", row("Context")),
	}
	got := DrawableSections(sections)
	if len(got) != 2 {
		t.Fatalf("drawable sections = %d, want 2: %+v", len(got), got)
	}
	if got[0].Section != uiusage.SectionTools || got[1].Section != uiusage.SectionMeters {
		t.Errorf("drawable sections = %q, %q, want Tools then Meters", got[0].Section, got[1].Section)
	}
	for _, section := range got {
		if len(section.Rows) == 0 {
			t.Errorf("section %q reached the drawer without a row", section.Title)
		}
	}
}

// TestDrawableSectionsKeepsAGitSectionThatHasRows proves a project with a
// branch still gets its Git rows.
func TestDrawableSectionsKeepsAGitSectionThatHasRows(t *testing.T) {
	sections := []uiusage.SectionView{
		section(uiusage.SectionGit, "Git", row("Switch Branch"), row("Publish repository")),
	}
	got := DrawableSections(sections)
	if len(got) != 1 || len(got[0].Rows) != 2 {
		t.Fatalf("drawable sections = %+v, want the Git section with its two rows", got)
	}
}

// TestDrawableSectionsHandlesNothingAtAll proves a drawer without sections
// stays empty instead of inventing one.
func TestDrawableSectionsHandlesNoSections(t *testing.T) {
	if got := DrawableSections(nil); len(got) != 0 {
		t.Errorf("drawable sections = %+v, want none", got)
	}
}

// TestStateKeySpellsBothWaysASwitchCanBe proves a switch names its state with a
// key the i18n catalogue carries, so on and off read in the active language
// instead of living in the colour of a dot.
func TestStateKeySpellsBothWaysASwitchCanBe(t *testing.T) {
	if got := StateKey(true); got != "On" {
		t.Errorf("on state key = %q, want On", got)
	}
	if got := StateKey(false); got != "Off" {
		t.Errorf("off state key = %q, want Off", got)
	}
}

// TestTooltipJoinsWhatAControlHasToSay proves a tooltip reads as its name when
// there is nothing else to say, and keeps the state or the reason beside the
// name when there is, without a dangling separator for a missing part.
func TestTooltipJoinsWhatAControlHasToSay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parts []string
		want  string
	}{
		{"a name alone", []string{"Deck"}, "Deck"},
		{"a switch and its state", []string{"Toggle Intellect Auto-follow", "On"}, "Toggle Intellect Auto-follow · On"},
		{"a shut control and its reason", []string{"Deck", "The task board takes the whole stage, so the workspace deck stays closed."}, "Deck · The task board takes the whole stage, so the workspace deck stays closed."},
		{"an empty part drops out", []string{"Toggle Usage Drawer", "", "  "}, "Toggle Usage Drawer"},
	} {
		if got := Tooltip(tc.parts...); got != tc.want {
			t.Errorf("%s: tooltip = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// section builds a drawer section with the given rows.
func section(kind uiusage.Section, title string, rows ...uiusage.Row) uiusage.SectionView {
	return uiusage.SectionView{Section: kind, Title: title, Rows: rows}
}

// row builds one drawer row named title.
func row(title string) uiusage.Row {
	return uiusage.Row{ID: title, Kind: uiusage.RowKindAction, Title: title}
}
