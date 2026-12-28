package theme

import (
	"testing"
)

func TestMidnightPlumDarkBaselineTokens(t *testing.T) {
	palette := MidnightPlumDark()
	cases := []struct {
		token string
		got   func(*Palette) string
		want  string
	}{
		{"bgRail", func(p *Palette) string { return p.BgRail }, "#100E17"},
		{"bgSidebar", func(p *Palette) string { return p.BgSidebar }, "#15121E"},
		{"bgCanvas", func(p *Palette) string { return p.BgCanvas }, "#1A1726"},
		{"bgDeck", func(p *Palette) string { return p.BgDeck }, "#15121E"},
		{"bgSurface", func(p *Palette) string { return p.BgSurface }, "#241F34"},
		{"bgElevated", func(p *Palette) string { return p.BgElevated }, "#302941"},
		{"bgHover", func(p *Palette) string { return p.BgHover }, "rgba(210,200,240,0.06)"},
		{"bgActive", func(p *Palette) string { return p.BgActive }, "rgba(210,200,240,0.11)"},
		{"borderHairline", func(p *Palette) string { return p.BorderHairline }, "rgba(218,208,248,0.09)"},
		{"borderDefault", func(p *Palette) string { return p.BorderDefault }, "rgba(218,208,248,0.17)"},
		{"textPrimary", func(p *Palette) string { return p.TextPrimary }, "#ECE9F5"},
		{"textSecondary", func(p *Palette) string { return p.TextSecondary }, "#B3ACC9"},
		{"textMuted", func(p *Palette) string { return p.TextMuted }, "#9992B2"},
		{"accentHoney", func(p *Palette) string { return p.AccentHoney }, "#E5A93B"},
		{"accentBot", func(p *Palette) string { return p.AccentBot }, "#5865F2"},
		{"signalRed", func(p *Palette) string { return p.SignalRed }, "#E5484D"},
		{"statusSuccess", func(p *Palette) string { return p.StatusSuccess }, "#30A46C"},
		{"statusReview", func(p *Palette) string { return p.StatusReview }, "#52A9FF"},
		{"trackBg", func(p *Palette) string { return p.TrackBg }, "rgba(220,212,246,0.18)"},
		{"trackFill", func(p *Palette) string { return p.TrackFill }, "#DED8F2"},
	}
	if len(cases) != len(TokenNames()) {
		t.Fatalf("baseline table covers %d tokens, TokenNames lists %d", len(cases), len(TokenNames()))
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.token, func(t *testing.T) {
			if got := tc.got(palette); got != tc.want {
				t.Errorf("Midnight Plum Dark %s = %q, want %q", tc.token, got, tc.want)
			}
		})
	}
}

func TestPresetTokenNamesAreUnique(t *testing.T) {
	names := TokenNames()
	if len(names) != 20 {
		t.Fatalf("TokenNames returned %d names, want 20", len(names))
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Errorf("duplicate token name %q", name)
		}
		seen[name] = true
	}
}

func TestBuiltinPresetsMetadata(t *testing.T) {
	presets := BuiltinPresets()
	if len(presets) != 4 {
		t.Fatalf("BuiltinPresets returned %d presets, want 4", len(presets))
	}
	if presets[2].Entry.ID != PresetHoneycombContrastID || !presets[2].Entry.Kind.IsDark() {
		t.Errorf("unexpected third preset: %+v", presets[2].Entry)
	}
	if presets[3].Entry.ID != PresetPaperHiveID || presets[3].Entry.Kind != KindLight {
		t.Errorf("unexpected fourth preset: %+v", presets[3].Entry)
	}
	first, second := presets[0], presets[1]
	if first.Entry.ID != PresetMidnightPlumDarkID || first.Entry.Name != "Midnight Plum Dark" {
		t.Errorf("unexpected first preset: %+v", first.Entry)
	}
	if first.Entry.Kind != KindDark || first.Entry.Source != SourcePreset {
		t.Errorf("first preset kind/source = %q/%q", first.Entry.Kind, first.Entry.Source)
	}
	if second.Entry.ID != PresetDaylightHoneycombID || second.Entry.Name != "Daylight Honeycomb" {
		t.Errorf("unexpected second preset: %+v", second.Entry)
	}
	if second.Entry.Kind != KindLight || second.Entry.Source != SourcePreset {
		t.Errorf("second preset kind/source = %q/%q", second.Entry.Kind, second.Entry.Source)
	}
	for _, preset := range presets {
		if preset.Palette == nil {
			t.Fatalf("preset %q has no palette", preset.Entry.ID)
		}
		if len(preset.Palette.TokenColors) == 0 {
			t.Errorf("preset %q ships no syntax colours", preset.Entry.ID)
		}
	}
}

func TestPresetsMeetContrastFloors(t *testing.T) {
	for _, preset := range BuiltinPresets() {
		preset := preset
		t.Run(preset.Entry.ID, func(t *testing.T) {
			palette := preset.Palette
			surfaces := []string{palette.BgCanvas, palette.BgSidebar, palette.BgSurface, palette.BgElevated}
			checks := []struct {
				token string
				value string
				min   float64
			}{
				{"textPrimary", palette.TextPrimary, contrastPrimaryMin},
				{"textSecondary", palette.TextSecondary, contrastSecondaryMin},
				{"textMuted", palette.TextMuted, contrastMutedMin},
			}
			for _, surface := range surfaces {
				bg, ok := parseColor(surface)
				if !ok {
					t.Fatalf("surface %q is not a colour", surface)
				}
				for _, check := range checks {
					fg, ok := parseColor(check.value)
					if !ok {
						t.Fatalf("%s %q is not a colour", check.token, check.value)
					}
					if ratio := contrastRatio(fg, bg); ratio < check.min {
						t.Errorf("%s %q on %q contrast = %.2f, want >= %.2f", check.token, check.value, surface, ratio, check.min)
					}
				}
			}
		})
	}
}

func TestBuiltinPresetLookups(t *testing.T) {
	palette, ok := BuiltinPalette(PresetDaylightHoneycombID)
	if !ok || palette == nil {
		t.Fatal("BuiltinPalette should resolve the light preset")
	}
	if palette.BgCanvas != "#FBF7EF" {
		t.Errorf("light preset canvas = %q, want #FBF7EF", palette.BgCanvas)
	}
	if _, ok := BuiltinPalette("does-not-exist"); ok {
		t.Error("BuiltinPalette should reject unknown ids")
	}
	entry, ok := BuiltinEntry(PresetMidnightPlumDarkID)
	if !ok || entry.Kind != KindDark {
		t.Errorf("BuiltinEntry returned %+v (ok=%v)", entry, ok)
	}
	if _, ok := BuiltinEntry("does-not-exist"); ok {
		t.Error("BuiltinEntry should reject unknown ids")
	}
}

func TestBuiltinPaletteReturnsFreshCopies(t *testing.T) {
	first := MidnightPlumDark()
	first.BgCanvas = "#000000"
	first.TokenColors[0].Settings.Foreground = "#FFFFFF"
	second := MidnightPlumDark()
	if second.BgCanvas != "#1A1726" {
		t.Errorf("palette state leaked between calls: %q", second.BgCanvas)
	}
	if second.TokenColors[0].Settings.Foreground != "#9992B2" {
		t.Errorf("token rule state leaked between calls: %q", second.TokenColors[0].Settings.Foreground)
	}
}

func TestPaletteCloneIsDeep(t *testing.T) {
	original := DaylightHoneycomb()
	clone := original.Clone()
	clone.BgRail = "#000000"
	clone.TokenColors[0].Scope[0] = "changed"
	if original.BgRail == "#000000" {
		t.Error("Clone shared the base field")
	}
	if original.TokenColors[0].Scope[0] == "changed" {
		t.Error("Clone shared the scope slice")
	}
	var nilPalette *Palette
	if nilPalette.Clone() != nil {
		t.Error("Clone of a nil palette should stay nil")
	}
}

func TestPaletteSetToken(t *testing.T) {
	palette := MidnightPlumDark()
	cases := []struct {
		name  string
		value string
		field func(*Palette) string
		want  string
	}{
		{"bgRail", "#0B0A10", func(p *Palette) string { return p.BgRail }, "#0B0A10"},
		{"BgCanvas", "#101014", func(p *Palette) string { return p.BgCanvas }, "#101014"},
		{"accent_honey", "rgba(229,169,59,0.5)", func(p *Palette) string { return p.AccentHoney }, "rgba(229,169,59,0.5)"},
		{"SIGNAL-RED", "#ff0000", func(p *Palette) string { return p.SignalRed }, "#FF0000"},
	}
	for _, tc := range cases {
		if err := palette.SetToken(tc.name, tc.value); err != nil {
			t.Errorf("SetToken(%q, %q) returned error: %v", tc.name, tc.value, err)
			continue
		}
		if got := tc.field(palette); got != tc.want {
			t.Errorf("SetToken(%q) left %q, want %q", tc.name, got, tc.want)
		}
	}
	if err := palette.SetToken("notAToken", "#FFFFFF"); err == nil {
		t.Error("SetToken should reject unknown tokens")
	}
	if err := palette.SetToken("bgRail", "purple-ish"); err == nil {
		t.Error("SetToken should reject invalid colours")
	}
}

func TestSharedWorkbenchTextContrast(t *testing.T) {
	for _, p := range []*Palette{MidnightPlumDark(), DaylightHoneycomb()} {
		for _, bg := range []string{p.BgRail, p.BgSidebar, p.BgCanvas, p.BgDeck, p.BgSurface, p.BgElevated} {
			for _, fg := range []string{p.TextPrimary, p.TextSecondary, p.TextMuted} {
				if ratio := contrastAgainst(t, fg, bg); ratio < 4.5 {
					t.Errorf("text %s over %s has contrast %.2f, want at least 4.5", fg, bg, ratio)
				}
			}
		}
	}
}
