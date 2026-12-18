package theme

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeThemeFile stores a fixture under a temporary directory.
func writeThemeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func mustParse(t *testing.T, path string, opts ParseOptions) *ParseResult {
	t.Helper()
	result, err := ParseFile(path, opts)
	if err != nil {
		t.Fatalf("ParseFile(%q) returned error: %v", path, err)
	}
	if result == nil || result.Palette == nil {
		t.Fatalf("ParseFile(%q) returned no palette", path)
	}
	return result
}

func contrastAgainst(t *testing.T, foreground, background string) float64 {
	t.Helper()
	fg, ok := parseColor(foreground)
	if !ok {
		t.Fatalf("%q is not a colour", foreground)
	}
	bg, ok := parseColor(background)
	if !ok {
		t.Fatalf("%q is not a colour", background)
	}
	return contrastRatio(fg, bg)
}

func lightnessOf(t *testing.T, color string) float64 {
	t.Helper()
	parsed, ok := parseColor(color)
	if !ok {
		t.Fatalf("%q is not a colour", color)
	}
	return rgbToHSL(parsed).l
}

func TestParseDarkThemeMapsWorkbenchColors(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "fixture-dark.json"), `{
  "name": "Fixture Dark",
  "type": "dark",
  "colors": {
    "activityBar.background": "#101018",
    "sideBar.background": "#14141F",
    "editor.background": "#181824",
    "panel.background": "#12121C",
    "editorWidget.background": "#1F1F2E",
    "menu.background": "#252536",
    "list.hoverBackground": "#FFFFFF0F",
    "list.activeSelectionBackground": "#FFFFFF1F",
    "sideBar.border": "#2A2A3A",
    "widget.border": "#33334A",
    "editor.foreground": "#F2F2FA",
    "sideBar.foreground": "#BEBEDA",
    "editorLineNumber.foreground": "#6F6F8A",
    "honeycomb.amber": "#D6992F",
    "button.background": "#3B82F6",
    "errorForeground": "#FF5555",
    "gitDecoration.addedResourceForeground": "#2FBF71",
    "editorInfo.foreground": "#4FB6FF",
    "scrollbarSlider.background": "#FFFFFF22",
    "progressBar.background": "#8A7CFF",
    "terminal.ansiGreen": "#22CC88",
    "terminal.ansiBlack": "#0A0A12"
  },
  "tokenColors": [
    {
      "name": "Comment",
      "scope": "comment, punctuation.definition.comment",
      "settings": {
        "foreground": "#6F6F8A",
        "fontStyle": "italic"
      }
    },
    {
      "name": "String",
      "scope": [
        "string",
        "string.quoted"
      ],
      "settings": {
        "foreground": "#2FBF71"
      }
    },
    {
      "name": "Noop",
      "scope": [
        "noop"
      ],
      "settings": {}
    },
    {
      "scope": "keyword",
      "settings": {
        "foreground": "#E5A93B"
      }
    }
  ],
  "semanticTokenColors": {
    "variable.readonly": "#9AD1FF",
    "class.builtin": {
      "foreground": "#FFBB66",
      "bold": true,
      "italic": true
    },
    "broken.value": 17
  }
}`)

	result := mustParse(t, path, ParseOptions{})
	if result.Kind != KindDark {
		t.Errorf("kind = %q, want %q", result.Kind, KindDark)
	}
	if result.Name != "Fixture Dark" {
		t.Errorf("name = %q, want Fixture Dark", result.Name)
	}
	if len(result.IncludeChain) != 1 || result.IncludeChain[0] != path {
		t.Errorf("include chain = %v, want one entry for %s", result.IncludeChain, path)
	}

	palette := result.Palette
	tokens := []struct {
		name string
		got  string
		want string
	}{
		{"bgRail", palette.BgRail, "#101018"},
		{"bgSidebar", palette.BgSidebar, "#14141F"},
		{"bgCanvas", palette.BgCanvas, "#181824"},
		{"bgDeck", palette.BgDeck, "#12121C"},
		{"bgSurface", palette.BgSurface, "#1F1F2E"},
		{"bgElevated", palette.BgElevated, "#252536"},
		{"bgHover", palette.BgHover, "rgba(255,255,255,0.059)"},
		{"bgActive", palette.BgActive, "rgba(255,255,255,0.122)"},
		{"borderHairline", palette.BorderHairline, "#2A2A3A"},
		{"borderDefault", palette.BorderDefault, "#33334A"},
		{"textPrimary", palette.TextPrimary, "#F2F2FA"},
		{"textSecondary", palette.TextSecondary, "#BEBEDA"},
		{"textMuted", palette.TextMuted, "#6F6F8A"},
		{"accentHoney", palette.AccentHoney, "#D6992F"},
		{"accentBot", palette.AccentBot, "#3B82F6"},
		{"signalRed", palette.SignalRed, "#FF5555"},
		{"statusSuccess", palette.StatusSuccess, "#2FBF71"},
		{"statusReview", palette.StatusReview, "#4FB6FF"},
		{"trackBg", palette.TrackBg, "rgba(255,255,255,0.133)"},
		{"trackFill", palette.TrackFill, "#8A7CFF"},
	}
	for _, token := range tokens {
		if token.got != token.want {
			t.Errorf("%s = %q, want %q", token.name, token.got, token.want)
		}
	}

	if palette.ANSI.Green != "#22CC88" {
		t.Errorf("ANSI green = %q, want #22CC88", palette.ANSI.Green)
	}
	if palette.ANSI.Black != "#0A0A12" {
		t.Errorf("ANSI black = %q, want #0A0A12", palette.ANSI.Black)
	}
	if palette.ANSI.Red != MidnightPlumDark().ANSI.Red {
		t.Errorf("ANSI red = %q, want the baseline fallback %q", palette.ANSI.Red, MidnightPlumDark().ANSI.Red)
	}

	if len(palette.TokenColors) != 3 {
		t.Fatalf("token rules = %d, want 3 (the empty rule is dropped)", len(palette.TokenColors))
	}
	if got := palette.TokenColors[0].Scope; len(got) != 2 || got[0] != "comment" || got[1] != "punctuation.definition.comment" {
		t.Errorf("comma separated scope = %v", got)
	}
	if got := palette.TokenColors[1].Scope; len(got) != 2 || got[0] != "string" || got[1] != "string.quoted" {
		t.Errorf("array scope = %v", got)
	}
	if palette.TokenColors[2].Name != "" || len(palette.TokenColors[2].Scope) != 1 || palette.TokenColors[2].Scope[0] != "keyword" {
		t.Errorf("unnamed rule = %+v", palette.TokenColors[2])
	}

	semantic := result.SemanticTokenColors
	if len(semantic) != 2 {
		t.Fatalf("semantic token colors = %d, want 2", len(semantic))
	}
	if got := semantic["variable.readonly"]; got.Foreground != "#9AD1FF" {
		t.Errorf("variable.readonly = %+v", got)
	}
	if got := semantic["class.builtin"]; got.Foreground != "#FFBB66" || got.FontStyle != "bold italic" {
		t.Errorf("class.builtin = %+v", got)
	}
}

func TestParseLightThemeDerivesLadder(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "fixture-light.json"), `{
  "name": "Fixture Light",
  "type": "light",
  "colors": {
    "editor.background": "#FAF8F2",
    "editor.foreground": "#24203A",
    "sideBar.foreground": "#4A4460",
    "editorLineNumber.foreground": "#7A7392",
    "focusBorder": "#3F7BD8",
    "button.background": "#3F7BD8"
  }
}`)

	result := mustParse(t, path, ParseOptions{})
	if result.Kind != KindLight {
		t.Errorf("kind = %q, want %q", result.Kind, KindLight)
	}
	palette := result.Palette
	if palette.BgCanvas != "#FAF8F2" {
		t.Errorf("bgCanvas = %q, want #FAF8F2", palette.BgCanvas)
	}
	if lightnessOf(t, palette.BgSidebar) >= lightnessOf(t, palette.BgCanvas) {
		t.Errorf("light sidebar %q should be darker than canvas %q", palette.BgSidebar, palette.BgCanvas)
	}
	if lightnessOf(t, palette.BgRail) >= lightnessOf(t, palette.BgSidebar) {
		t.Errorf("light rail %q should be darker than sidebar %q", palette.BgRail, palette.BgSidebar)
	}
	if lightnessOf(t, palette.BgElevated) >= lightnessOf(t, palette.BgCanvas) {
		t.Errorf("light elevated %q should be darker than canvas %q", palette.BgElevated, palette.BgCanvas)
	}
	if palette.AccentHoney != "#3F7BD8" {
		t.Errorf("accentHoney = %q, want the focusBorder fallback #3F7BD8", palette.AccentHoney)
	}
	if palette.AccentBot != "#3F7BD8" {
		t.Errorf("accentBot = %q, want #3F7BD8", palette.AccentBot)
	}
	if palette.SignalRed != DaylightHoneycomb().SignalRed {
		t.Errorf("signalRed = %q, want the light baseline %q", palette.SignalRed, DaylightHoneycomb().SignalRed)
	}
	for _, surface := range []string{palette.BgCanvas, palette.BgSidebar, palette.BgSurface, palette.BgElevated} {
		if ratio := contrastAgainst(t, palette.TextPrimary, surface); ratio < contrastPrimaryMin {
			t.Errorf("textPrimary on %q contrast = %.2f, want >= %.2f", surface, ratio, contrastPrimaryMin)
		}
	}
}

func TestParseHighContrastKinds(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		typ    string
		want   Kind
		colors map[string]string
	}{
		{
			name:   "high contrast dark",
			typ:    "hc",
			want:   KindHCDark,
			colors: map[string]string{"editor.background": "#000000", "editor.foreground": "#FFFFFF", "contrastBorder": "#FFFFFF", "focusBorder": "#FFBF00"},
		},
		{
			name:   "high contrast light",
			typ:    "hc-light",
			want:   KindHCLight,
			colors: map[string]string{"editor.background": "#FFFFFF", "editor.foreground": "#111111", "contrastBorder": "#111111", "focusBorder": "#A05C00"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{"name": tc.name, "type": tc.typ, "colors": tc.colors}
			encoded, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal fixture: %v", err)
			}
			themePath := writeThemeFile(t, filepath.Join(dir, slugify(tc.name)+".json"), string(encoded))
			result := mustParse(t, themePath, ParseOptions{})
			if result.Kind != tc.want {
				t.Errorf("kind = %q, want %q", result.Kind, tc.want)
			}
			if tc.want == KindHCDark && result.Palette.BorderHairline != "#FFFFFF" {
				t.Errorf("borderHairline = %q, want the contrastBorder colour #FFFFFF", result.Palette.BorderHairline)
			}
			if tc.want == KindHCLight && result.Palette.BorderHairline != "#111111" {
				t.Errorf("borderHairline = %q, want the contrastBorder colour #111111", result.Palette.BorderHairline)
			}
		})
	}
}

func TestParseInfersKindWithoutTypeField(t *testing.T) {
	dir := t.TempDir()
	lightPath := writeThemeFile(t, filepath.Join(dir, "inferred-light.json"), `{"name": "Inferred Light", "colors": {"editor.background": "#F7F5EF", "editor.foreground": "#1F1B2C"}}`)
	if result := mustParse(t, lightPath, ParseOptions{}); result.Kind != KindLight {
		t.Errorf("inferred kind = %q, want %q", result.Kind, KindLight)
	}
	darkPath := writeThemeFile(t, filepath.Join(dir, "inferred-dark.json"), `{"name": "Inferred Dark", "colors": {"editor.background": "#0C0C12", "editor.foreground": "#ECECF5"}}`)
	if result := mustParse(t, darkPath, ParseOptions{}); result.Kind != KindDark {
		t.Errorf("inferred kind = %q, want %q", result.Kind, KindDark)
	}
	emptyPath := writeThemeFile(t, filepath.Join(dir, "empty.json"), `{"name": "Empty"}`)
	if result := mustParse(t, emptyPath, ParseOptions{}); result.Kind != KindDark {
		t.Errorf("empty theme kind = %q, want %q", result.Kind, KindDark)
	}
}

func TestIncludeChainMergesAndOverrides(t *testing.T) {
	dir := t.TempDir()
	basePath := writeThemeFile(t, filepath.Join(dir, "base.json"), `{
  "name": "Base",
  "type": "dark",
  "colors": {
    "editor.background": "#15151F",
    "editor.foreground": "#E8E8F2",
    "sideBar.background": "#1B1B26",
    "sideBar.foreground": "#A0A0B8",
    "honeycomb.amber": "#FFB020",
    "button.background": "#4C6FFF"
  },
  "tokenColors": [
    {
      "name": "Comment",
      "scope": "comment",
      "settings": {
        "foreground": "#70708A"
      }
    },
    {
      "name": "Keyword",
      "scope": [
        "keyword"
      ],
      "settings": {
        "foreground": "#D9A13B"
      }
    }
  ]
}`)
	childPath := writeThemeFile(t, filepath.Join(dir, "child.json"), `{
  "name": "Child",
  "type": "dark",
  "include": "./base.json",
  "colors": {
    "editor.background": "#101018",
    "honeycomb.amber": "#33CC66"
  },
  "tokenColors": [
    {
      "name": "Keyword",
      "scope": [
        "keyword"
      ],
      "settings": {
        "foreground": "#FFEE88"
      }
    },
    {
      "name": "Number",
      "scope": [
        "constant.numeric"
      ],
      "settings": {
        "foreground": "#8FD4FF"
      }
    }
  ]
}`)

	result := mustParse(t, childPath, ParseOptions{})
	if result.Name != "Child" {
		t.Errorf("name = %q, want Child", result.Name)
	}
	if len(result.IncludeChain) != 2 || result.IncludeChain[0] != basePath || result.IncludeChain[1] != childPath {
		t.Errorf("include chain = %v, want base then child", result.IncludeChain)
	}
	palette := result.Palette
	if palette.BgCanvas != "#101018" {
		t.Errorf("bgCanvas = %q, want the child override #101018", palette.BgCanvas)
	}
	if palette.BgSidebar != "#1B1B26" {
		t.Errorf("bgSidebar = %q, want the base colour #1B1B26", palette.BgSidebar)
	}
	if palette.AccentHoney != "#33CC66" {
		t.Errorf("accentHoney = %q, want the child override #33CC66", palette.AccentHoney)
	}
	if palette.AccentBot != "#4C6FFF" {
		t.Errorf("accentBot = %q, want the base colour #4C6FFF", palette.AccentBot)
	}
	if len(palette.TokenColors) != 3 {
		t.Fatalf("token rules = %d, want 3", len(palette.TokenColors))
	}
	if got := palette.TokenColors[0]; got.Name != "Comment" || got.Settings.Foreground != "#70708A" {
		t.Errorf("rule 0 = %+v, want the base comment rule", got)
	}
	if got := palette.TokenColors[1]; got.Name != "Keyword" || got.Settings.Foreground != "#FFEE88" {
		t.Errorf("rule 1 = %+v, want the child keyword override", got)
	}
	if got := palette.TokenColors[2]; got.Name != "Number" || got.Settings.Foreground != "#8FD4FF" {
		t.Errorf("rule 2 = %+v, want the appended child rule", got)
	}
}

func TestIncludeChainInSubdirectory(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, filepath.Join(dir, "shared", "base.json"), `{
  "name": "Base",
  "type": "dark",
  "colors": {
    "editor.background": "#010203",
    "editor.foreground": "#F0F0F5"
  }
}`)
	childPath := writeThemeFile(t, filepath.Join(dir, "themes", "child.json"), `{
  "name": "Child",
  "include": "../shared/base.json",
  "colors": {}
}`)
	result := mustParse(t, childPath, ParseOptions{Root: dir})
	if result.Palette.BgCanvas != "#010203" {
		t.Errorf("bgCanvas = %q, want the base value through a relative include", result.Palette.BgCanvas)
	}
	if result.Kind != KindDark {
		t.Errorf("kind = %q, want dark inherited from the base theme", result.Kind)
	}
}

func TestIncludeCycleIsRejected(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, filepath.Join(dir, "a.json"), `{
  "name": "A",
  "type": "dark",
  "include": "./b.json",
  "colors": {}
}`)
	writeThemeFile(t, filepath.Join(dir, "b.json"), `{
  "name": "B",
  "type": "dark",
  "include": "./a.json",
  "colors": {}
}`)
	_, err := ParseFile(filepath.Join(dir, "a.json"), ParseOptions{})
	if err == nil {
		t.Fatal("cyclic includes should fail")
	}
	if !strings.Contains(err.Error(), "cycle") {
		t.Errorf("error %q should mention the cycle", err.Error())
	}
}

func TestIncludeDepthIsCapped(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, filepath.Join(dir, "level1.json"), `{
  "name": "1",
  "type": "dark",
  "colors": {
    "editor.background": "#121212"
  }
}`)
	writeThemeFile(t, filepath.Join(dir, "level2.json"), `{
  "name": "2",
  "type": "dark",
  "include": "./level1.json",
  "colors": {}
}`)
	writeThemeFile(t, filepath.Join(dir, "level3.json"), `{
  "name": "3",
  "type": "dark",
  "include": "./level2.json",
  "colors": {}
}`)
	level4 := writeThemeFile(t, filepath.Join(dir, "level4.json"), `{
  "name": "4",
  "type": "dark",
  "include": "./level3.json",
  "colors": {}
}`)

	if _, err := ParseFile(level4, ParseOptions{MaxIncludeDepth: 2}); err == nil {
		t.Fatal("an include chain deeper than the limit should fail")
	} else if !strings.Contains(err.Error(), "deeper than") {
		t.Errorf("error %q should mention the depth limit", err.Error())
	}
	if _, err := ParseFile(level4, ParseOptions{MaxIncludeDepth: 4}); err != nil {
		t.Errorf("a chain within the limit should parse: %v", err)
	}
}

func TestIncludeEscapeIsRejected(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, filepath.Join(dir, "outside.json"), `{
  "name": "Outside",
  "type": "dark",
  "colors": {
    "editor.background": "#020202"
  }
}`)
	themesDir := filepath.Join(dir, "themes")
	childPath := writeThemeFile(t, filepath.Join(themesDir, "child.json"), `{
  "name": "Child",
  "type": "dark",
  "include": "../outside.json",
  "colors": {}
}`)

	_, err := ParseFile(childPath, ParseOptions{Root: themesDir})
	if err == nil {
		t.Fatal("an include escaping the root should fail")
	}
	if !strings.Contains(err.Error(), "escapes") {
		t.Errorf("error %q should mention the escape", err.Error())
	}
}

func TestAbsoluteIncludeIsRejected(t *testing.T) {
	dir := t.TempDir()
	absTarget := writeThemeFile(t, filepath.Join(dir, "base.json"), `{
  "name": "Base",
  "type": "dark",
  "colors": {}
}`)
	payload := map[string]any{"name": "Child", "type": "dark", "include": absTarget, "colors": map[string]string{}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	childPath := writeThemeFile(t, filepath.Join(dir, "child.json"), string(encoded))

	if _, err := ParseFile(childPath, ParseOptions{Root: dir}); err == nil {
		t.Fatal("an absolute include should fail")
	} else if !strings.Contains(err.Error(), "relative") {
		t.Errorf("error %q should mention that includes must be relative", err.Error())
	}
}

func TestContrastFallbackRaisesUnreadableText(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "dim.json"), `{
  "name": "Dim",
  "type": "dark",
  "colors": {
    "editor.background": "#1A1726",
    "editor.foreground": "#201D2C",
    "sideBar.foreground": "#1E1B28",
    "editorLineNumber.foreground": "#1C1926"
  }
}`)
	palette := mustParse(t, path, ParseOptions{}).Palette
	if palette.TextPrimary == "#201D2C" {
		t.Error("textPrimary should have been lifted away from the canvas")
	}
	for _, surface := range []string{palette.BgCanvas, palette.BgSidebar, palette.BgSurface, palette.BgElevated} {
		if ratio := contrastAgainst(t, palette.TextPrimary, surface); ratio < contrastPrimaryMin {
			t.Errorf("textPrimary on %q contrast = %.2f, want >= %.2f", surface, ratio, contrastPrimaryMin)
		}
		if ratio := contrastAgainst(t, palette.TextSecondary, surface); ratio < contrastSecondaryMin {
			t.Errorf("textSecondary on %q contrast = %.2f, want >= %.2f", surface, ratio, contrastSecondaryMin)
		}
		if ratio := contrastAgainst(t, palette.TextMuted, surface); ratio < contrastMutedMin {
			t.Errorf("textMuted on %q contrast = %.2f, want >= %.2f", surface, ratio, contrastMutedMin)
		}
	}
}

func TestMissingKeysUseLightnessLadder(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "sparse.json"), `{"name": "Sparse", "type": "dark", "colors": {"editor.background": "#101014"}}`)
	result := mustParse(t, path, ParseOptions{})
	palette := result.Palette

	for _, name := range TokenNames() {
		value := tokenValue(t, palette, name)
		if _, ok := normalizeColor(value); !ok {
			t.Errorf("token %q resolved to a non-colour value %q", name, value)
		}
	}
	if palette.AccentHoney != baselineHoney || palette.AccentBot != baselineBot {
		t.Errorf("accents = %q/%q, want the baseline honey and bot colours", palette.AccentHoney, palette.AccentBot)
	}
	if palette.SignalRed != baselineSignalRed || palette.StatusSuccess != baselineSuccess {
		t.Errorf("status colours = %q/%q, want the baseline values", palette.SignalRed, palette.StatusSuccess)
	}
	if palette.StatusReview != baselineReview {
		t.Errorf("statusReview = %q, want the baseline %q", palette.StatusReview, baselineReview)
	}
	if palette.ANSI != MidnightPlumDark().ANSI {
		t.Error("a dark theme without terminal colours should inherit the baseline ANSI palette")
	}
	if len(palette.TokenColors) != 0 {
		t.Errorf("token rules = %d, want 0", len(palette.TokenColors))
	}

	rail := lightnessOf(t, palette.BgRail)
	canvas := lightnessOf(t, palette.BgCanvas)
	sidebar := lightnessOf(t, palette.BgSidebar)
	surface := lightnessOf(t, palette.BgSurface)
	elevated := lightnessOf(t, palette.BgElevated)
	if rail >= canvas || canvas >= sidebar || sidebar >= surface || surface >= elevated {
		t.Errorf("dark ladder out of order: rail=%.3f canvas=%.3f sidebar=%.3f surface=%.3f elevated=%.3f",
			rail, canvas, sidebar, surface, elevated)
	}
}

func TestPreserveHoneyAccent(t *testing.T) {
	dir := t.TempDir()
	withHoney := writeThemeFile(t, filepath.Join(dir, "honey.json"), `{
  "name": "Honey Override",
  "type": "dark",
  "colors": {
    "editor.background": "#12121A",
    "editor.foreground": "#EDEDF5",
    "honeycomb.amber": "#39D353",
    "focusBorder": "#FF00FF"
  }
}`)
	withoutHoney := writeThemeFile(t, filepath.Join(dir, "focus.json"), `{
  "name": "Focus Only",
  "type": "dark",
  "colors": {
    "editor.background": "#12121A",
    "editor.foreground": "#EDEDF5",
    "focusBorder": "#FF00FF"
  }
}`)
	plain := writeThemeFile(t, filepath.Join(dir, "plain.json"), `{
  "name": "Plain",
  "type": "dark",
  "colors": {
    "editor.background": "#12121A",
    "editor.foreground": "#EDEDF5"
  }
}`)

	relaxed := mustParse(t, withHoney, ParseOptions{}).Palette
	if relaxed.AccentHoney != "#39D353" {
		t.Errorf("accentHoney = %q, want the theme value #39D353", relaxed.AccentHoney)
	}
	if relaxed.PreserveHoneyAccent {
		t.Error("preserveHoneyAccent should be false when not requested")
	}

	pinned := mustParse(t, withHoney, ParseOptions{PreserveHoneyAccent: true}).Palette
	if pinned.AccentHoney != baselineHoney {
		t.Errorf("accentHoney = %q, want the pinned baseline %q", pinned.AccentHoney, baselineHoney)
	}
	if !pinned.PreserveHoneyAccent {
		t.Error("preserveHoneyAccent should be recorded on the palette")
	}

	focus := mustParse(t, withoutHoney, ParseOptions{}).Palette
	if focus.AccentHoney != "#FF00FF" {
		t.Errorf("accentHoney = %q, want the focusBorder fallback #FF00FF", focus.AccentHoney)
	}
	pinnedFocus := mustParse(t, withoutHoney, ParseOptions{PreserveHoneyAccent: true}).Palette
	if pinnedFocus.AccentHoney != baselineHoney {
		t.Errorf("pinned accentHoney without honeycomb.amber = %q, want %q", pinnedFocus.AccentHoney, baselineHoney)
	}

	plainPalette := mustParse(t, plain, ParseOptions{}).Palette
	if plainPalette.AccentHoney != baselineHoney {
		t.Errorf("accentHoney = %q, want the baseline %q", plainPalette.AccentHoney, baselineHoney)
	}
}

func TestTokenColorsPathStringIsIgnored(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "tmtheme.json"), `{
  "name": "tmTheme reference",
  "type": "dark",
  "colors": {
    "editor.background": "#101018",
    "editor.foreground": "#F0F0F8"
  },
  "tokenColors": "./syntax.tmTheme"
}`)
	palette := mustParse(t, path, ParseOptions{}).Palette
	if len(palette.TokenColors) != 0 {
		t.Errorf("token rules = %d, want 0 for a tmTheme reference", len(palette.TokenColors))
	}
}

func TestParseBytesWithoutBaseDir(t *testing.T) {
	src := []byte(`{"name": "Inline", "type": "dark", "colors": {"editor.background": "#12121C", "editor.foreground": "#EEEEF8"}}`)
	result, err := ParseBytes(src, "", ParseOptions{})
	if err != nil {
		t.Fatalf("ParseBytes returned error: %v", err)
	}
	if result.Palette.BgCanvas != "#12121C" {
		t.Errorf("bgCanvas = %q, want #12121C", result.Palette.BgCanvas)
	}

	withInclude := []byte(`{"name": "Inline Include", "type": "dark", "include": "./base.json", "colors": {}}`)
	if _, err := ParseBytes(withInclude, "", ParseOptions{}); err == nil {
		t.Error("an include without a base directory should fail")
	}
}

func TestParseErrors(t *testing.T) {
	dir := t.TempDir()
	brokenPath := writeThemeFile(t, filepath.Join(dir, "broken.json"), `{"name": "Broken", "colors": {"editor.background": }`)
	missingInclude := writeThemeFile(t, filepath.Join(dir, "missing.json"), `{
  "name": "Missing",
  "type": "dark",
  "include": "./nope.json",
  "colors": {}
}`)

	cases := []struct {
		name    string
		path    string
		wantSub string
	}{
		{"empty path", "", "empty theme path"},
		{"missing file", filepath.Join(dir, "absent.json"), "read"},
		{"broken json", brokenPath, "parse"},
		{"missing include", missingInclude, "read"},
		{"directory", dir, "read"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseFile(tc.path, ParseOptions{})
			if err == nil {
				t.Fatal("ParseFile should fail")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q should contain %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestParseANSIAndTranslucentFallbacks(t *testing.T) {
	dir := t.TempDir()
	path := writeThemeFile(t, filepath.Join(dir, "ansi.json"), `{
  "name": "ANSI",
  "type": "dark",
  "colors": {
    "editor.background": "#13131D",
    "editor.foreground": "#EFEFF9",
    "terminal.ansiRed": "#E11D48",
    "terminal.ansiBrightCyan": "#67E8F9"
  }
}`)
	palette := mustParse(t, path, ParseOptions{}).Palette
	if palette.ANSI.Red != "#E11D48" {
		t.Errorf("ANSI red = %q, want #E11D48", palette.ANSI.Red)
	}
	if palette.ANSI.BrightCyan != "#67E8F9" {
		t.Errorf("ANSI bright cyan = %q, want #67E8F9", palette.ANSI.BrightCyan)
	}
	if palette.ANSI.Blue != MidnightPlumDark().ANSI.Blue {
		t.Errorf("ANSI blue = %q, want the baseline %q", palette.ANSI.Blue, MidnightPlumDark().ANSI.Blue)
	}
	for _, token := range []struct {
		name  string
		value string
	}{
		{"bgHover", palette.BgHover},
		{"bgActive", palette.BgActive},
		{"borderHairline", palette.BorderHairline},
		{"borderDefault", palette.BorderDefault},
		{"trackBg", palette.TrackBg},
	} {
		if !strings.HasPrefix(token.value, "rgba(") {
			t.Errorf("%s = %q, want a translucent rgba fallback", token.name, token.value)
		}
	}
	if palette.TrackFill == "" {
		t.Error("trackFill should fall back to the secondary text colour")
	}
}

// tokenValue reads a design token by its canonical name.
func tokenValue(t *testing.T, palette *Palette, name string) string {
	t.Helper()
	if _, ok := (&Palette{}).tokenField(name); !ok {
		t.Fatalf("unknown token %q", name)
	}
	switch normalizeTokenName(name) {
	case "bgrail":
		return palette.BgRail
	case "bgsidebar":
		return palette.BgSidebar
	case "bgcanvas":
		return palette.BgCanvas
	case "bgdeck":
		return palette.BgDeck
	case "bgsurface":
		return palette.BgSurface
	case "bgelevated":
		return palette.BgElevated
	case "bghover":
		return palette.BgHover
	case "bgactive":
		return palette.BgActive
	case "borderhairline":
		return palette.BorderHairline
	case "borderdefault":
		return palette.BorderDefault
	case "textprimary":
		return palette.TextPrimary
	case "textsecondary":
		return palette.TextSecondary
	case "textmuted":
		return palette.TextMuted
	case "accenthoney":
		return palette.AccentHoney
	case "accentbot":
		return palette.AccentBot
	case "signalred":
		return palette.SignalRed
	case "statussuccess":
		return palette.StatusSuccess
	case "statusreview":
		return palette.StatusReview
	case "trackbg":
		return palette.TrackBg
	case "trackfill":
		return palette.TrackFill
	default:
		t.Fatalf("unhandled token %q", name)
		return ""
	}
}
