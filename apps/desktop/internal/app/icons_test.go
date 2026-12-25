package app

import (
	"sort"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
)

// assertResolvableIcon fails when a UI icon key has no embedded SVG.
func assertResolvableIcon(t *testing.T, source, name string) {
	t.Helper()
	data, err := ResolveIconSVG(name)
	if err != nil {
		t.Fatalf("%s: icon %q does not resolve: %v", source, name, err)
	}
	if len(data) == 0 {
		t.Fatalf("%s: icon %q resolved to an empty SVG", source, name)
	}
	if !strings.Contains(string(data), "<svg") {
		t.Fatalf("%s: icon %q is not an SVG document", source, name)
	}
}

// TestIconAliasesResolveToEmbeddedSVG walks every key the shell accepts and
// proves each one maps onto an embedded monochrome asset.
func TestIconAliasesResolveToEmbeddedSVG(t *testing.T) {
	names := IconNames()
	if len(names) == 0 {
		t.Fatal("the icon index is empty")
	}
	for _, name := range names {
		assertResolvableIcon(t, "IconNames", name)
	}
	for _, name := range assets.ListIcons() {
		assertResolvableIcon(t, "assets.ListIcons", name)
	}
	if _, err := ResolveIconSVG("not-a-real-icon"); err == nil {
		t.Fatal("an unknown icon key must be rejected")
	}
	if _, err := ResolveIconSVG("  "); err == nil {
		t.Fatal("a blank icon key must be rejected")
	}
	if got, err := IconAssetName("icon.surface.linkedItems"); err != nil || got != "link" {
		t.Fatalf("a dotted surface icon key must derive the link asset, got %q (%v)", got, err)
	}
	if _, err := IconAssetName("icon.surface.notInstalled"); err == nil {
		t.Fatal("a dotted key without a matching asset must be rejected")
	}
}

// TestUIPackageIconConstantsResolve covers the icon keys the UI packages return
// without needing a rendered shell.
func TestUIPackageIconConstantsResolve(t *testing.T) {
	for _, name := range rail.IconKeys() {
		assertResolvableIcon(t, "rail.IconKeys", name)
	}
	for _, name := range sidebar.IconKeys() {
		assertResolvableIcon(t, "sidebar.IconKeys", name)
	}
	for _, name := range usage.IconKeys() {
		assertResolvableIcon(t, "usage.IconKeys", name)
	}
	deckIcons := []deck.IconKey{
		deck.IconBrowser, deck.IconTerminal, deck.IconFiles, deck.IconDiff,
		deck.IconPullRequest, deck.IconLinkedItems, deck.IconDevice,
		deck.IconSideChat, deck.IconEditor, deck.IconPlugin,
	}
	for _, icon := range deckIcons {
		assertResolvableIcon(t, "deck icon key", string(icon))
	}
}

// TestShellRenderedIconKeysResolve renders every pane of an assembled shell and
// resolves each icon key it emits, so a UI package cannot start emitting a key
// the shell renders as a hole.
func TestShellRenderedIconKeysResolve(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}

	seen := map[string]string{}
	record := func(source, name string) {
		if strings.TrimSpace(name) == "" {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = source
		assertResolvableIcon(t, source, name)
	}

	for _, section := range shell.Sidebar().Sections() {
		for _, row := range section.Rows {
			record("sidebar project row", row.Icon)
		}
	}
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM failed: %v", err)
	}
	for _, section := range shell.Sidebar().Sections() {
		for _, row := range section.Rows {
			record("sidebar bot row", row.Icon)
		}
	}
	record("sidebar search field", shell.Sidebar().SearchField().Icon)
	if _, err := shell.ToggleBotDM(); err != nil {
		t.Fatalf("ToggleBotDM back failed: %v", err)
	}

	for _, section := range shell.Usage().Sections() {
		for _, row := range section.Rows {
			record("usage drawer row", row.Icon)
		}
	}

	for _, tab := range shell.Deck().Tabs() {
		record("deck tab", string(tab.Icon))
	}
	for _, entry := range shell.Deck().Surfaces().Entries() {
		record("deck surface menu", string(entry.Icon))
	}

	if len(seen) == 0 {
		t.Fatal("the assembled shell reported no icon keys at all")
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	t.Logf("resolved %d icon keys rendered by the shell: %s", len(names), strings.Join(names, ", "))
}

func TestResolveAgentLogoSVG(t *testing.T) {
	logos := assets.ListAgentLogos()
	if len(logos) != 14 {
		t.Fatalf("expected 14 agent logos (13 official ACP Registry providers plus WorkBee), got %d", len(logos))
	}
	for _, id := range logos {
		data, ok := ResolveAgentLogoSVG(id)
		if !ok || len(data) == 0 {
			t.Fatalf("ResolveAgentLogoSVG(%q) = (%d bytes, %v), want non-empty ok=true", id, len(data), ok)
		}
		if _, err := ui.ParseSVG(data); err != nil {
			t.Fatalf("ResolveAgentLogoSVG(%q) produced unparseable SVG: %v", id, err)
		}
		viaIcon, err := ResolveIconSVG("agent:" + id)
		if err != nil {
			t.Fatalf("ResolveIconSVG(%q) failed: %v", "agent:"+id, err)
		}
		if string(viaIcon) != string(data) {
			t.Errorf("ResolveIconSVG(%q) differs from ResolveAgentLogoSVG(%q)", "agent:"+id, id)
		}
	}

	aliasCases := []string{
		"amp-acp", "antigravity-acp", "claude-acp", "codex-acp", "pi-acp",
		"claude-code", "CLAUDE-AGENT", "cursor", "gemini-cli", "kimi-code", "qwen-code", "openai",
	}
	for _, alias := range aliasCases {
		if data, ok := ResolveAgentLogoSVG(alias); !ok || len(data) == 0 {
			t.Errorf("ResolveAgentLogoSVG(%q) failed for known alias", alias)
		}
		if _, err := ResolveIconSVG("agent:" + alias); err != nil {
			t.Errorf("ResolveIconSVG(%q) failed for known alias: %v", "agent:"+alias, err)
		}
	}

	for _, unknown := range []string{"", "  ", "my-custom-agent", "omp", "openclaw", "../claude"} {
		if data, ok := ResolveAgentLogoSVG(unknown); ok || len(data) != 0 {
			t.Errorf("ResolveAgentLogoSVG(%q) = (%d bytes, %v), want (nil, false)", unknown, len(data), ok)
		}
		if _, err := ResolveIconSVG("agent:" + unknown); err == nil {
			t.Errorf("ResolveIconSVG(%q) should fail for unknown agent", "agent:"+unknown)
		}
	}
}
