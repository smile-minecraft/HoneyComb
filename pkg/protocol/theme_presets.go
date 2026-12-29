package protocol

import "strings"

// Built-in theme identifiers. Every HoneyComb surface resolves a theme through
// ThemeCatalog, so a theme id chosen on the daemon, the desktop shell, or the
// phone names the same palette everywhere instead of a client-local spelling.
const (
	// MidnightPlumID is the id of the default built-in dark theme.
	MidnightPlumID = "midnight-plum-dark"
	// DaylightHoneycombID is the id of the default built-in light theme.
	DaylightHoneycombID = "daylight-honeycomb"
	// HoneycombContrastID is the id of the built-in high-contrast dark theme.
	HoneycombContrastID = "honeycomb-contrast"
	// PaperHiveID is the id of the built-in warm paper light theme.
	PaperHiveID = "paper-hive-light"
)

// DefaultThemeID is the built-in theme every surface starts from.
const DefaultThemeID = MidnightPlumID

// MidnightPlumPalette returns the shared dark workbench and terminal tokens.
func MidnightPlumPalette() ThemePalette {
	return ThemePalette{
		ID:                  MidnightPlumID,
		Name:                "HoneyComb Midnight Plum Dark",
		Kind:                ThemeKindDark,
		PreserveHoneyAccent: true,
		Source:              "builtin",
		BgRail:              "#100E17",
		BgSidebar:           "#15121E",
		BgCanvas:            "#1A1726",
		BgDeck:              "#15121E",
		BgSurface:           "#241F34",
		BgElevated:          "#302941",
		BgHover:             "rgba(210,200,240,0.06)",
		BgActive:            "rgba(210,200,240,0.11)",
		BorderHairline:      "rgba(218,208,248,0.09)",
		BorderDefault:       "rgba(218,208,248,0.17)",
		TextPrimary:         "#ECE9F5",
		TextSecondary:       "#B3ACC9",
		TextMuted:           "#9992B2",
		AccentHoney:         "#E5A93B",
		AccentBot:           "#5865F2",
		SignalRed:           "#E5484D",
		StatusSuccess:       "#30A46C",
		StatusReview:        "#52A9FF",
		TrackBg:             "rgba(220,212,246,0.18)",
		TrackFill:           "#DED8F2",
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

// DaylightHoneycombPalette returns HoneyComb Daylight, the built-in light theme.
func DaylightHoneycombPalette() ThemePalette {
	return ThemePalette{
		ID:                  DaylightHoneycombID,
		Name:                "HoneyComb Daylight",
		Kind:                ThemeKindLight,
		Source:              "builtin",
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
		TextMuted:           "#6B637F",
		AccentHoney:         "#895909",
		AccentBot:           "#4753D4",
		SignalRed:           "#C4343A",
		StatusSuccess:       "#16754C",
		StatusReview:        "#1F6FD0",
		TrackBg:             "rgba(60,45,10,0.16)",
		TrackFill:           "#4A4270",
		PreserveHoneyAccent: true,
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

// HoneycombContrastPalette returns the built-in high-contrast dark theme. It
// keeps the Midnight Plum hues and pushes every surface, border, and text token
// to an accessible contrast ratio.
func HoneycombContrastPalette() ThemePalette {
	p := MidnightPlumPalette()
	p.ID = HoneycombContrastID
	p.Name = "HoneyComb Contrast"
	p.Kind = ThemeKindHCDark
	p.BgRail = "#000000"
	p.BgSidebar = "#05050A"
	p.BgCanvas = "#0A0A10"
	p.BgDeck = "#05050A"
	p.BgSurface = "#12121A"
	p.BgElevated = "#1C1C26"
	p.BgHover = "rgba(255,255,255,0.08)"
	p.BgActive = "rgba(255,255,255,0.16)"
	p.BorderHairline = "rgba(255,255,255,0.18)"
	p.BorderDefault = "rgba(255,255,255,0.34)"
	p.TextPrimary = "#FFFFFF"
	p.TextSecondary = "#D6D6E0"
	p.TextMuted = "#A8A8B8"
	p.AccentHoney = "#FFC24A"
	p.TokenColors = []TokenColorRule{
		{Name: "Comment", Scope: []string{"comment", "punctuation.definition.comment"}, Foreground: "#A8A8B8", FontStyle: "italic"},
		{Name: "Keyword", Scope: []string{"keyword", "storage.type", "storage.modifier", "keyword.control"}, Foreground: "#FFC24A"},
		{Name: "String", Scope: []string{"string", "string.quoted", "string.template"}, Foreground: "#7EE2A8"},
		{Name: "Constant", Scope: []string{"constant.numeric", "constant.language", "constant.character"}, Foreground: "#8CCBFF"},
		{Name: "Function", Scope: []string{"entity.name.function", "support.function", "meta.function-call"}, Foreground: "#E0B4FF"},
		{Name: "Type", Scope: []string{"entity.name.type", "entity.name.class", "support.type"}, Foreground: "#FFFFFF"},
		{Name: "Parameter", Scope: []string{"variable.parameter", "variable.other"}, Foreground: "#D6D6E0"},
		{Name: "Invalid", Scope: []string{"invalid", "invalid.illegal"}, Foreground: "#FF6B70"},
	}
	p.ANSI.Black = "#0A0A10"
	p.ANSI.White = "#FFFFFF"
	return p
}

// PaperHivePalette returns the built-in warm paper light theme. It keeps the
// Daylight Honeycomb accents and warms every surface towards printed paper.
func PaperHivePalette() ThemePalette {
	p := DaylightHoneycombPalette()
	p.ID = PaperHiveID
	p.Name = "HoneyComb Paper Hive"
	p.BgRail = "#E9E1CF"
	p.BgSidebar = "#F1EADB"
	p.BgCanvas = "#FBF7EE"
	p.BgDeck = "#F1EADB"
	p.BgSurface = "#FFFDF7"
	p.BgElevated = "#FFFFFF"
	p.BgHover = "rgba(80,60,20,0.06)"
	p.BgActive = "rgba(80,60,20,0.11)"
	p.BorderHairline = "rgba(80,60,20,0.10)"
	p.BorderDefault = "rgba(80,60,20,0.20)"
	p.TextPrimary = "#2A2216"
	p.TextSecondary = "#5A4E3A"
	p.TextMuted = "#6C5F49"
	p.AccentHoney = "#B9770E"
	p.TokenColors = []TokenColorRule{
		{Name: "Comment", Scope: []string{"comment", "punctuation.definition.comment"}, Foreground: "#6C5F49", FontStyle: "italic"},
		{Name: "Keyword", Scope: []string{"keyword", "storage.type", "storage.modifier", "keyword.control"}, Foreground: "#A0522D"},
		{Name: "String", Scope: []string{"string", "string.quoted", "string.template"}, Foreground: "#2E7D32"},
		{Name: "Constant", Scope: []string{"constant.numeric", "constant.language", "constant.character"}, Foreground: "#1F5FA8"},
		{Name: "Function", Scope: []string{"entity.name.function", "support.function", "meta.function-call"}, Foreground: "#7B3FA0"},
		{Name: "Type", Scope: []string{"entity.name.type", "entity.name.class", "support.type"}, Foreground: "#2A2216"},
		{Name: "Parameter", Scope: []string{"variable.parameter", "variable.other"}, Foreground: "#5A4E3A"},
		{Name: "Invalid", Scope: []string{"invalid", "invalid.illegal"}, Foreground: "#C62828"},
	}
	return p
}

// themeCatalogOrder is the canonical, user-visible order of the built-in themes.
func themeCatalogOrder() []string {
	return []string{MidnightPlumID, DaylightHoneycombID, HoneycombContrastID, PaperHiveID}
}

// themePaletteByID returns a fresh palette for a canonical theme id.
func themePaletteByID(id string) (ThemePalette, bool) {
	switch id {
	case MidnightPlumID:
		return MidnightPlumPalette(), true
	case DaylightHoneycombID:
		return DaylightHoneycombPalette(), true
	case HoneycombContrastID:
		return HoneycombContrastPalette(), true
	case PaperHiveID:
		return PaperHivePalette(), true
	default:
		return ThemePalette{}, false
	}
}

// themeAliases maps retired client-local theme ids onto canonical built-in ids.
// A surface that still persists one of these spellings keeps resolving to the
// shared palette while it moves onto ThemeCatalog.
func themeAliases() map[string]string {
	return map[string]string{
		"honeycomb-dark":  MidnightPlumID,
		"honeycomb-light": DaylightHoneycombID,
	}
}

// ThemeAliases returns every retired theme id with the canonical id it resolves
// to. The catalogue is returned as a fresh map so callers may modify it.
func ThemeAliases() map[string]string { return themeAliases() }

// ThemeCatalog returns every built-in theme in a stable order. Each call returns
// fresh palettes, so a caller may mutate what it receives without disturbing the
// next reader.
func ThemeCatalog() []ThemePalette {
	ids := themeCatalogOrder()
	palettes := make([]ThemePalette, 0, len(ids))
	for _, id := range ids {
		if palette, ok := themePaletteByID(id); ok {
			palettes = append(palettes, palette)
		}
	}
	return palettes
}

// ThemeCatalogIDs returns the canonical id of every built-in theme, in the same
// order as ThemeCatalog.
func ThemeCatalogIDs() []string { return themeCatalogOrder() }

// DefaultTheme returns the palette of DefaultThemeID.
func DefaultTheme() ThemePalette { return MidnightPlumPalette() }

// NormalizeThemeID resolves id, including a retired alias, to a canonical theme
// id. It ignores surrounding space and letter case, and returns "" when id names
// no theme the catalogue knows.
func NormalizeThemeID(id string) string {
	trimmed := strings.ToLower(strings.TrimSpace(id))
	if trimmed == "" {
		return ""
	}
	if canonical, ok := themeAliases()[trimmed]; ok {
		return canonical
	}
	if _, ok := themePaletteByID(trimmed); ok {
		return trimmed
	}
	return ""
}

// LookupTheme returns a fresh palette for id, accepting a canonical id or a
// retired alias. The boolean is false when the catalogue does not know id.
func LookupTheme(id string) (ThemePalette, bool) {
	canonical := NormalizeThemeID(id)
	if canonical == "" {
		return ThemePalette{}, false
	}
	return themePaletteByID(canonical)
}
