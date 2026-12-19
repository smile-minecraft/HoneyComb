package theme

// Baseline HoneyComb palette constants and the built-in themes.
//
// Every default colour used anywhere in the desktop shell lives in this file;
// UI components read colours from an active Palette and never hard-code one.

// Token baselines shared by the built-in presets and the parser fallback
// ladder.
const (
	baselineHoney     = "#E5A93B"
	baselineBot       = "#5865F2"
	baselineSignalRed = "#E5484D"
	baselineSuccess   = "#30A46C"
	baselineReview    = "#52A9FF"
	baselineTrackBg   = "rgba(220,212,246,0.18)"
	baselineTrackFill = "#DED8F2"
)

// Built-in theme identifiers.
const (
	// PresetMidnightPlumDarkID is the default dark theme.
	PresetMidnightPlumDarkID = "midnight-plum-dark"
	// PresetDaylightHoneycombID is the default light theme.
	PresetDaylightHoneycombID = "daylight-honeycomb"
)

// Preset pairs a selectable theme entry with its compiled palette.
type Preset struct {
	Entry   ThemeEntry
	Palette *Palette
}

// MidnightPlumDark returns a fresh copy of the default dark palette.
func MidnightPlumDark() *Palette {
	return &Palette{
		BgRail:              "#100E17",
		BgSidebar:           "#15121E",
		BgCanvas:            "#1A1726",
		BgDeck:              "#15121E",
		BgSurface:           "#211C30",
		BgElevated:          "#2B243E",
		BgHover:             "rgba(210,200,240,0.06)",
		BgActive:            "rgba(210,200,240,0.11)",
		BorderHairline:      "rgba(218,208,248,0.07)",
		BorderDefault:       "rgba(218,208,248,0.14)",
		TextPrimary:         "#ECE9F5",
		TextSecondary:       "#A39CBC",
		TextMuted:           "#766F90",
		AccentHoney:         baselineHoney,
		AccentBot:           baselineBot,
		SignalRed:           baselineSignalRed,
		StatusSuccess:       baselineSuccess,
		StatusReview:        baselineReview,
		TrackBg:             baselineTrackBg,
		TrackFill:           baselineTrackFill,
		PreserveHoneyAccent: true,
		TokenColors: []TokenColorRule{
			{
				Name:     "Comment",
				Scope:    []string{"comment", "punctuation.definition.comment"},
				Settings: TokenStyleSettings{Foreground: "#766F90", FontStyle: "italic"},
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
				Settings: TokenStyleSettings{Foreground: "#ECE9F5"},
			},
			{
				Name:     "Parameter",
				Scope:    []string{"variable.parameter", "variable.other"},
				Settings: TokenStyleSettings{Foreground: "#A39CBC"},
			},
			{
				Name:     "Invalid",
				Scope:    []string{"invalid", "invalid.illegal"},
				Settings: TokenStyleSettings{Foreground: baselineSignalRed},
			},
		},
		ANSI: ANSIPalette{
			Black:         "#1A1726",
			Red:           "#E5484D",
			Green:         "#30A46C",
			Yellow:        "#E5A93B",
			Blue:          "#5865F2",
			Magenta:       "#B37FEB",
			Cyan:          "#52A9FF",
			White:         "#ECE9F5",
			BrightBlack:   "#766F90",
			BrightRed:     "#FF6B70",
			BrightGreen:   "#4CC38A",
			BrightYellow:  "#F5C05A",
			BrightBlue:    "#7C86FF",
			BrightMagenta: "#C99BFF",
			BrightCyan:    "#7BC3FF",
			BrightWhite:   "#FFFFFF",
		},
	}
}

// DaylightHoneycomb returns a fresh copy of the default light palette.
func DaylightHoneycomb() *Palette {
	return &Palette{
		BgRail:              "#EDE6D8",
		BgSidebar:           "#F5F0E6",
		BgCanvas:            "#FBF7EF",
		BgDeck:              "#F5F0E6",
		BgSurface:           "#FFFDF8",
		BgElevated:          "#FFFFFF",
		BgHover:             "rgba(60,45,10,0.06)",
		BgActive:            "rgba(60,45,10,0.11)",
		BorderHairline:      "rgba(60,45,10,0.10)",
		BorderDefault:       "rgba(60,45,10,0.18)",
		TextPrimary:         "#2A2440",
		TextSecondary:       "#5C5473",
		TextMuted:           "#857D9A",
		AccentHoney:         "#A97315",
		AccentBot:           "#4753D4",
		SignalRed:           "#C4343A",
		StatusSuccess:       "#1F8A5B",
		StatusReview:        "#1F6FD0",
		TrackBg:             "rgba(60,45,10,0.16)",
		TrackFill:           "#4A4270",
		PreserveHoneyAccent: true,
		TokenColors: []TokenColorRule{
			{
				Name:     "Comment",
				Scope:    []string{"comment", "punctuation.definition.comment"},
				Settings: TokenStyleSettings{Foreground: "#857D9A", FontStyle: "italic"},
			},
			{
				Name:     "Keyword",
				Scope:    []string{"keyword", "storage.type", "storage.modifier", "keyword.control"},
				Settings: TokenStyleSettings{Foreground: "#A97315"},
			},
			{
				Name:     "String",
				Scope:    []string{"string", "string.quoted", "string.template"},
				Settings: TokenStyleSettings{Foreground: "#1F8A5B"},
			},
			{
				Name:     "Constant",
				Scope:    []string{"constant.numeric", "constant.language", "constant.character"},
				Settings: TokenStyleSettings{Foreground: "#1F6FD0"},
			},
			{
				Name:     "Function",
				Scope:    []string{"entity.name.function", "support.function", "meta.function-call"},
				Settings: TokenStyleSettings{Foreground: "#6B3FB0"},
			},
			{
				Name:     "Type",
				Scope:    []string{"entity.name.type", "entity.name.class", "support.type"},
				Settings: TokenStyleSettings{Foreground: "#2A2440"},
			},
			{
				Name:     "Parameter",
				Scope:    []string{"variable.parameter", "variable.other"},
				Settings: TokenStyleSettings{Foreground: "#5C5473"},
			},
			{
				Name:     "Invalid",
				Scope:    []string{"invalid", "invalid.illegal"},
				Settings: TokenStyleSettings{Foreground: "#C4343A"},
			},
		},
		ANSI: ANSIPalette{
			Black:         "#2A2440",
			Red:           "#C4343A",
			Green:         "#1F8A5B",
			Yellow:        "#A97315",
			Blue:          "#4753D4",
			Magenta:       "#7B46B8",
			Cyan:          "#1F6FD0",
			White:         "#EFE9DC",
			BrightBlack:   "#857D9A",
			BrightRed:     "#D95258",
			BrightGreen:   "#2AA271",
			BrightYellow:  "#BF8A24",
			BrightBlue:    "#5F6BE8",
			BrightMagenta: "#9463D0",
			BrightCyan:    "#3D8BE4",
			BrightWhite:   "#FFFFFF",
		},
	}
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
