package app

import (
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Token names a semantic colour token of the active theme. UI code never holds
// colour literals: it resolves a Token against the VS Code derived palette that
// honeycombd streams, so light, dark, and high contrast themes stay legible.
type Token string

// Semantic design tokens, matching the protocol.ThemePalette field names.
const (
	TokenBgRail         Token = "bgRail"
	TokenBgSidebar      Token = "bgSidebar"
	TokenBgCanvas       Token = "bgCanvas"
	TokenBgDeck         Token = "bgDeck"
	TokenBgSurface      Token = "bgSurface"
	TokenBgElevated     Token = "bgElevated"
	TokenBgHover        Token = "bgHover"
	TokenBgActive       Token = "bgActive"
	TokenBorderHairline Token = "borderHairline"
	TokenBorderDefault  Token = "borderDefault"
	TokenTextPrimary    Token = "textPrimary"
	TokenTextSecondary  Token = "textSecondary"
	TokenTextMuted      Token = "textMuted"
	TokenAccentHoney    Token = "accentHoney"
	TokenAccentBot      Token = "accentBot"
	TokenSignalRed      Token = "signalRed"
	TokenStatusSuccess  Token = "statusSuccess"
	TokenStatusReview   Token = "statusReview"
	TokenTrackBg        Token = "trackBg"
	TokenTrackFill      Token = "trackFill"
)

// tokenOrder lists every semantic token in palette order.
var tokenOrder = []Token{
	TokenBgRail,
	TokenBgSidebar,
	TokenBgCanvas,
	TokenBgDeck,
	TokenBgSurface,
	TokenBgElevated,
	TokenBgHover,
	TokenBgActive,
	TokenBorderHairline,
	TokenBorderDefault,
	TokenTextPrimary,
	TokenTextSecondary,
	TokenTextMuted,
	TokenAccentHoney,
	TokenAccentBot,
	TokenSignalRed,
	TokenStatusSuccess,
	TokenStatusReview,
	TokenTrackBg,
	TokenTrackFill,
}

// TokenValues returns every semantic token in palette order.
func TokenValues() []Token {
	tokens := make([]Token, len(tokenOrder))
	copy(tokens, tokenOrder)
	return tokens
}

// IsValid reports whether t is a defined semantic token.
func (t Token) IsValid() bool {
	for _, token := range tokenOrder {
		if token == t {
			return true
		}
	}
	return false
}

// Theme resolves semantic tokens against one validated palette.
type Theme struct {
	palette protocol.ThemePalette
	tokens  map[Token]string
}

// paletteTokens maps every semantic token onto its palette value.
func paletteTokens(palette protocol.ThemePalette) map[Token]string {
	return map[Token]string{
		TokenBgRail:         palette.BgRail,
		TokenBgSidebar:      palette.BgSidebar,
		TokenBgCanvas:       palette.BgCanvas,
		TokenBgDeck:         palette.BgDeck,
		TokenBgSurface:      palette.BgSurface,
		TokenBgElevated:     palette.BgElevated,
		TokenBgHover:        palette.BgHover,
		TokenBgActive:       palette.BgActive,
		TokenBorderHairline: palette.BorderHairline,
		TokenBorderDefault:  palette.BorderDefault,
		TokenTextPrimary:    palette.TextPrimary,
		TokenTextSecondary:  palette.TextSecondary,
		TokenTextMuted:      palette.TextMuted,
		TokenAccentHoney:    palette.AccentHoney,
		TokenAccentBot:      palette.AccentBot,
		TokenSignalRed:      palette.SignalRed,
		TokenStatusSuccess:  palette.StatusSuccess,
		TokenStatusReview:   palette.StatusReview,
		TokenTrackBg:        palette.TrackBg,
		TokenTrackFill:      palette.TrackFill,
	}
}

// NewTheme validates palette and returns the token resolver for it.
func NewTheme(palette protocol.ThemePalette) (Theme, error) {
	if err := palette.Validate(); err != nil {
		return Theme{}, fmt.Errorf("app: theme palette: %w", err)
	}
	return Theme{palette: palette, tokens: paletteTokens(palette)}, nil
}

// Color resolves token against the palette. An unknown token resolves to the
// empty string so the renderer keeps the default of the surface it paints.
func (t Theme) Color(token Token) string { return t.tokens[token] }

// Palette returns the palette the theme was built from.
func (t Theme) Palette() protocol.ThemePalette { return t.palette }
