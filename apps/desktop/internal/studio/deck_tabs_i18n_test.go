package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// TestDeckTabsKeepReadableTitlesAt1280 proves a crowded tab strip still says
// which tab is which: every tab keeps room for a few letters of its title and
// the ellipsis that says the rest is cut, instead of collapsing to its icon.
func TestDeckTabsKeepReadableTitlesAt1280(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	for _, surface := range []string{deck.SurfaceIDTerminal, deck.SurfaceIDPullRequest} {
		if _, err := model.Shell().Deck().OpenSurface(surface); err != nil {
			t.Fatalf("OpenSurface(%s): %v", surface, err)
		}
	}
	model.refresh()
	tt.Frame()

	active := model.Shell().Deck().Active()
	tabs := model.Shell().Deck().Tabs()
	if len(tabs) < 6 {
		t.Fatalf("fixture needs a crowded strip, got %d tabs", len(tabs))
	}
	for _, tab := range tabs {
		info, ok := tt.AccessByRole(ui.RoleTab, tab.Title)
		if !ok {
			t.Fatalf("tab %q is not exposed as a tab", tab.Title)
		}
		chrome := float32(deckTabChromeWidth)
		if tab.ID == active {
			chrome += deckTabCloseWidth
		}
		if got := info.Bounds.W - chrome; got < deckTabTitleMinWidth {
			t.Errorf("tab %q is %v wide, leaving %v for its title, want at least %v", tab.Title, info.Bounds.W, got, deckTabTitleMinWidth)
		}
	}
}

// TestDeckTabNamesAreReadInTheActiveLanguage proves the tabs say what they open
// to assistive technology in the language the window runs in, so a zh-TW window
// does not read an English tab.
func TestDeckTabNamesAreReadInTheActiveLanguage(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	model.setLocale(i18n.LocaleZhTW)
	tt.Frame()

	for _, tab := range model.Shell().Deck().Tabs() {
		name := i18n.T(i18n.LocaleZhTW, tab.Title)
		if name == tab.Title {
			continue
		}
		if _, ok := tt.AccessByRole(ui.RoleTab, name); !ok {
			t.Errorf("the %q tab is not read as %q in zh-TW", tab.Title, name)
		}
		if _, ok := tt.AccessByRole(ui.RoleTab, tab.Title); ok {
			t.Errorf("the %q tab is still read in English in zh-TW", tab.Title)
		}
	}
}
