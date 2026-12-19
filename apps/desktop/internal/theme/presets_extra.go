package theme

// Two more compiled-in themes: a high-contrast dark theme and a warm paper
// light theme. Both start from a baseline palette and replace the surface,
// text and syntax colours, so every token the shell reads stays defined.

// Additional built-in theme identifiers.
const (
	// PresetHoneycombContrastID is the high-contrast dark theme.
	PresetHoneycombContrastID = "honeycomb-contrast"
	// PresetPaperHiveID is the warm paper light theme.
	PresetPaperHiveID = "paper-hive-light"
)

// HoneycombContrast returns a fresh copy of the high-contrast dark palette.
func HoneycombContrast() *Palette {
	p := MidnightPlumDark()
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
		{Name: "Comment", Scope: []string{"comment", "punctuation.definition.comment"}, Settings: TokenStyleSettings{Foreground: "#A8A8B8", FontStyle: "italic"}},
		{Name: "Keyword", Scope: []string{"keyword", "storage.type", "storage.modifier", "keyword.control"}, Settings: TokenStyleSettings{Foreground: "#FFC24A"}},
		{Name: "String", Scope: []string{"string", "string.quoted", "string.template"}, Settings: TokenStyleSettings{Foreground: "#7EE2A8"}},
		{Name: "Constant", Scope: []string{"constant.numeric", "constant.language", "constant.character"}, Settings: TokenStyleSettings{Foreground: "#8CCBFF"}},
		{Name: "Function", Scope: []string{"entity.name.function", "support.function", "meta.function-call"}, Settings: TokenStyleSettings{Foreground: "#E0B4FF"}},
		{Name: "Type", Scope: []string{"entity.name.type", "entity.name.class", "support.type"}, Settings: TokenStyleSettings{Foreground: "#FFFFFF"}},
		{Name: "Parameter", Scope: []string{"variable.parameter", "variable.other"}, Settings: TokenStyleSettings{Foreground: "#D6D6E0"}},
		{Name: "Invalid", Scope: []string{"invalid", "invalid.illegal"}, Settings: TokenStyleSettings{Foreground: "#FF6B70"}},
	}
	p.ANSI.Black = "#0A0A10"
	p.ANSI.White = "#FFFFFF"
	return p
}

// PaperHive returns a fresh copy of the warm paper light palette.
func PaperHive() *Palette {
	p := DaylightHoneycomb()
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
	p.TextMuted = "#7A6C55"
	p.AccentHoney = "#B9770E"
	p.TokenColors = []TokenColorRule{
		{Name: "Comment", Scope: []string{"comment", "punctuation.definition.comment"}, Settings: TokenStyleSettings{Foreground: "#7A6C55", FontStyle: "italic"}},
		{Name: "Keyword", Scope: []string{"keyword", "storage.type", "storage.modifier", "keyword.control"}, Settings: TokenStyleSettings{Foreground: "#A0522D"}},
		{Name: "String", Scope: []string{"string", "string.quoted", "string.template"}, Settings: TokenStyleSettings{Foreground: "#2E7D32"}},
		{Name: "Constant", Scope: []string{"constant.numeric", "constant.language", "constant.character"}, Settings: TokenStyleSettings{Foreground: "#1F5FA8"}},
		{Name: "Function", Scope: []string{"entity.name.function", "support.function", "meta.function-call"}, Settings: TokenStyleSettings{Foreground: "#7B3FA0"}},
		{Name: "Type", Scope: []string{"entity.name.type", "entity.name.class", "support.type"}, Settings: TokenStyleSettings{Foreground: "#2A2216"}},
		{Name: "Parameter", Scope: []string{"variable.parameter", "variable.other"}, Settings: TokenStyleSettings{Foreground: "#5A4E3A"}},
		{Name: "Invalid", Scope: []string{"invalid", "invalid.illegal"}, Settings: TokenStyleSettings{Foreground: "#C62828"}},
	}
	return p
}
