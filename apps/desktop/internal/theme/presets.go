package theme

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// Workbench and ANSI colours come from the same defaults as Companion.
// Studio adds TextMate scopes without changing the wire format.
// Token baselines shared by the built-in presets and the parser fallback
// ladder.
var (
	baselineHoney     = protocol.MidnightPlumPalette().AccentHoney
	baselineBot       = protocol.MidnightPlumPalette().AccentBot
	baselineSignalRed = protocol.MidnightPlumPalette().SignalRed
	baselineSuccess   = protocol.MidnightPlumPalette().StatusSuccess
	baselineReview    = protocol.MidnightPlumPalette().StatusReview
)

// Built-in theme identifiers.
const (
	// PresetMidnightPlumDarkID is the default dark theme.
	PresetMidnightPlumDarkID = protocol.MidnightPlumID
	// PresetDaylightHoneycombID is the default light theme.
	PresetDaylightHoneycombID = protocol.DaylightHoneycombID
)

// Preset pairs a selectable theme entry with its compiled palette.
type Preset struct {
	Entry   ThemeEntry
	Palette *Palette
}

func workbench(p protocol.ThemePalette, rules []TokenColorRule) *Palette {
	return &Palette{
		PreserveHoneyAccent: p.PreserveHoneyAccent,
		BgRail:              p.BgRail,
		BgSidebar:           p.BgSidebar,
		BgCanvas:            p.BgCanvas,
		BgDeck:              p.BgDeck,
		BgSurface:           p.BgSurface,
		BgElevated:          p.BgElevated,
		BgHover:             p.BgHover,
		BgActive:            p.BgActive,
		BorderHairline:      p.BorderHairline,
		BorderDefault:       p.BorderDefault,
		TextPrimary:         p.TextPrimary,
		TextSecondary:       p.TextSecondary,
		TextMuted:           p.TextMuted,
		AccentHoney:         p.AccentHoney,
		AccentBot:           p.AccentBot,
		SignalRed:           p.SignalRed,
		StatusSuccess:       p.StatusSuccess,
		StatusReview:        p.StatusReview,
		TrackBg:             p.TrackBg,
		TrackFill:           p.TrackFill,
		ANSI:                ANSIPalette(p.ANSI), TokenColors: rules,
	}
}

// MidnightPlumDark returns a fresh copy of the default dark palette.
func MidnightPlumDark() *Palette {
	base := protocol.MidnightPlumPalette()
	return workbench(base, []TokenColorRule{
		{
			Name:     "Comment",
			Scope:    []string{"comment", "punctuation.definition.comment"},
			Settings: TokenStyleSettings{Foreground: base.TextMuted, FontStyle: "italic"},
		},
		{
			Name:     "Keyword",
			Scope:    []string{"keyword", "storage.type", "storage.modifier", "keyword.control"},
			Settings: TokenStyleSettings{Foreground: baselineHoney},
		},
		{
			Name:     "String",
			Scope:    []string{"string", "string.quoted", "string.template"},
			Settings: TokenStyleSettings{Foreground: baselineSuccess},
		},
		{
			Name:     "Constant",
			Scope:    []string{"constant.numeric", "constant.language", "constant.character"},
			Settings: TokenStyleSettings{Foreground: baselineReview},
		},
		{
			Name:     "Function",
			Scope:    []string{"entity.name.function", "support.function", "meta.function-call"},
			Settings: TokenStyleSettings{Foreground: "#C79BFF"},
		},
		{
			Name:     "Type",
			Scope:    []string{"entity.name.type", "entity.name.class", "support.type"},
			Settings: TokenStyleSettings{Foreground: base.TextPrimary},
		},
		{
			Name:     "Parameter",
			Scope:    []string{"variable.parameter", "variable.other"},
			Settings: TokenStyleSettings{Foreground: base.TextSecondary},
		},
		{
			Name:     "Invalid",
			Scope:    []string{"invalid", "invalid.illegal"},
			Settings: TokenStyleSettings{Foreground: baselineSignalRed},
		},
	})
}

// DaylightHoneycomb returns a fresh copy of the default light palette.
func DaylightHoneycomb() *Palette {
	base := protocol.DaylightHoneycombPalette()
	return workbench(base, []TokenColorRule{
		{
			Name:     "Comment",
			Scope:    []string{"comment", "punctuation.definition.comment"},
			Settings: TokenStyleSettings{Foreground: base.TextMuted, FontStyle: "italic"},
		},
		{
			Name:     "Keyword",
			Scope:    []string{"keyword", "storage.type", "storage.modifier", "keyword.control"},
			Settings: TokenStyleSettings{Foreground: base.AccentHoney},
		},
		{
			Name:     "String",
			Scope:    []string{"string", "string.quoted", "string.template"},
			Settings: TokenStyleSettings{Foreground: base.StatusSuccess},
		},
		{
			Name:     "Constant",
			Scope:    []string{"constant.numeric", "constant.language", "constant.character"},
			Settings: TokenStyleSettings{Foreground: base.StatusReview},
		},
		{
			Name:     "Function",
			Scope:    []string{"entity.name.function", "support.function", "meta.function-call"},
			Settings: TokenStyleSettings{Foreground: "#6B3FB0"},
		},
		{
			Name:     "Type",
			Scope:    []string{"entity.name.type", "entity.name.class", "support.type"},
			Settings: TokenStyleSettings{Foreground: base.TextPrimary},
		},
		{
			Name:     "Parameter",
			Scope:    []string{"variable.parameter", "variable.other"},
			Settings: TokenStyleSettings{Foreground: base.TextSecondary},
		},
		{
			Name:     "Invalid",
			Scope:    []string{"invalid", "invalid.illegal"},
			Settings: TokenStyleSettings{Foreground: base.SignalRed},
		},
	})
}

// BuiltinPresets returns every compiled-in theme with fresh palettes.
func BuiltinPresets() []Preset {
	return []Preset{
		{
			Entry: ThemeEntry{
				ID:     PresetMidnightPlumDarkID,
				Name:   "Midnight Plum Dark",
				Kind:   KindDark,
				Source: SourcePreset,
			},
			Palette: MidnightPlumDark(),
		},
		{
			Entry: ThemeEntry{
				ID:     PresetDaylightHoneycombID,
				Name:   "Daylight Honeycomb",
				Kind:   KindLight,
				Source: SourcePreset,
			},
			Palette: DaylightHoneycomb(),
		},
		{
			Entry: ThemeEntry{
				ID:     PresetHoneycombContrastID,
				Name:   "Honeycomb Contrast",
				Kind:   KindHCDark,
				Source: SourcePreset,
			},
			Palette: HoneycombContrast(),
		},
		{
			Entry: ThemeEntry{
				ID:     PresetPaperHiveID,
				Name:   "Paper Hive Light",
				Kind:   KindLight,
				Source: SourcePreset,
			},
			Palette: PaperHive(),
		},
	}
}

// BuiltinPalette returns a fresh copy of a compiled-in palette by theme ID.
func BuiltinPalette(id string) (*Palette, bool) {
	switch id {
	case PresetMidnightPlumDarkID:
		return MidnightPlumDark(), true
	case PresetDaylightHoneycombID:
		return DaylightHoneycomb(), true
	case PresetHoneycombContrastID:
		return HoneycombContrast(), true
	case PresetPaperHiveID:
		return PaperHive(), true
	default:
		return nil, false
	}
}

// BuiltinEntry returns the metadata of a compiled-in theme by theme ID.
func BuiltinEntry(id string) (ThemeEntry, bool) {
	for _, preset := range BuiltinPresets() {
		if preset.Entry.ID == id {
			return preset.Entry, true
		}
	}
	return ThemeEntry{}, false
}

// paletteForKind returns the baseline palette the parser falls back to for a
// theme kind. Dark kinds seed from Midnight Plum Dark, light kinds from
// Daylight Honeycomb.
func paletteForKind(kind Kind) *Palette {
	if kind.IsDark() {
		return MidnightPlumDark()
	}
	return DaylightHoneycomb()
}
