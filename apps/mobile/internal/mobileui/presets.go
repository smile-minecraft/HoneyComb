package mobileui

import (
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	DefaultThemeID  = protocol.MidnightPlumID
	DaylightThemeID = protocol.DaylightHoneycombID
)

// DefaultPalette and DaylightPalette use the same tokens as Studio.
func DefaultPalette() protocol.ThemePalette  { return protocol.MidnightPlumPalette() }
func DaylightPalette() protocol.ThemePalette { return protocol.DaylightHoneycombPalette() }

// BuiltinPalettes returns the built-in themes in picker order.
func BuiltinPalettes() []protocol.ThemePalette {
	return []protocol.ThemePalette{DefaultPalette(), DaylightPalette()}
}

// DefaultTheme returns the validated token resolver of DefaultPalette.
func DefaultTheme() (app.Theme, error) {
	return app.NewTheme(DefaultPalette())
}
