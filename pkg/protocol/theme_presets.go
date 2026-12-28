package protocol

// MidnightPlumID is the id of the built-in theme used by both clients.
const MidnightPlumID = "midnight-plum-dark"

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

// DaylightHoneycombID is the id of the built-in light theme.
const DaylightHoneycombID = "daylight-honeycomb"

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
