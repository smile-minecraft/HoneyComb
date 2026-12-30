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

// BuiltinPalettes returns the built-in themes in picker order. The catalogue
// belongs to pkg/protocol, so the phone offers exactly the themes the computer
// and the desktop shell offer.
func BuiltinPalettes() []protocol.ThemePalette {
	return protocol.ThemeCatalog()
}

// DefaultTheme returns the validated token resolver of DefaultPalette.
func DefaultTheme() (app.Theme, error) {
	return app.NewTheme(DefaultPalette())
}

// SyncTheme paints the view with the theme the controller holds now. It is safe
// to call from any goroutine - a broker session calls it after it read the theme
// of the computer - because the palette is only written on the UI goroutine.
func (m *Model) SyncTheme() {
	m.onUI(func() {
		theme := m.ctl.Theme()
		if current := m.Palette(); current != nil && current.ThemeID == theme.Palette().ID {
			return
		}
		if err := m.ApplyTheme(theme); err != nil {
			return
		}
		m.bump()
	})
}
