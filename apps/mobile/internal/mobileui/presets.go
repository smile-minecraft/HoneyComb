package mobileui

import (
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultThemeID is the id of the built-in theme the companion starts with.
const DefaultThemeID = "midnight-plum-dark"

// DefaultPalette returns HoneyComb Midnight Plum Dark, the design system
// default. This file is the only place the companion spells colour values:
// every view resolves semantic tokens, and the palette is replaced as soon as
// the operator picks another theme.
func DefaultPalette() protocol.ThemePalette {
	return protocol.ThemePalette{
		ID:             DefaultThemeID,
		Name:           "HoneyComb Midnight Plum Dark",
		Kind:           protocol.ThemeKindDark,
		Source:         "builtin",
		BgRail:         "#100E17",
		BgSidebar:      "#15121E",
		BgCanvas:       "#1A1726",
		BgDeck:         "#15121E",
		BgSurface:      "#211C30",
		BgElevated:     "#2B243E",
		BgHover:        "rgba(210, 200, 240, 0.06)",
		BgActive:       "rgba(210, 200, 240, 0.11)",
		BorderHairline: "rgba(218, 208, 248, 0.07)",
		BorderDefault:  "rgba(218, 208, 248, 0.14)",
		TextPrimary:    "#ECE9F5",
		TextSecondary:  "#A39CBC",
		TextMuted:      "#766F90",
		AccentHoney:    "#E5A93B",
		AccentBot:      "#5865F2",
		SignalRed:      "#E5484D",
		StatusSuccess:  "#30A46C",
		StatusReview:   "#52A9FF",
		TrackBg:        "rgba(220, 212, 246, 0.18)",
		TrackFill:      "#DED8F2",
		ANSI: protocol.ANSIPalette{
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

// DaylightThemeID is the id of the built-in light theme.
const DaylightThemeID = "daylight-honeycomb"

// DaylightPalette returns HoneyComb Daylight, the built-in light theme.
func DaylightPalette() protocol.ThemePalette {
	return protocol.ThemePalette{
		ID:                  DaylightThemeID,
		Name:                "HoneyComb Daylight",
		Kind:                protocol.ThemeKindLight,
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
		TextMuted:           "#857D9A",
		AccentHoney:         "#A97315",
		AccentBot:           "#4753D4",
		SignalRed:           "#C4343A",
		StatusSuccess:       "#1F8A5B",
		StatusReview:        "#1F6FD0",
		TrackBg:             "rgba(60,45,10,0.16)",
		TrackFill:           "#4A4270",
		PreserveHoneyAccent: true,
		ANSI: protocol.ANSIPalette{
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

// BuiltinPalettes returns the built-in themes in picker order.
func BuiltinPalettes() []protocol.ThemePalette {
	return []protocol.ThemePalette{DefaultPalette(), DaylightPalette()}
}

// DefaultTheme returns the validated token resolver of DefaultPalette.
func DefaultTheme() (app.Theme, error) {
	return app.NewTheme(DefaultPalette())
}
