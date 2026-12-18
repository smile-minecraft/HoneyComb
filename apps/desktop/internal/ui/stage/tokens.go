package stage

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// Token names a semantic design token. Stage styles reference tokens instead
// of colour literals, so the host resolves every paint value from the active
// protocol.ThemePalette and light, dark, and high-contrast themes stay legible.
type Token string

const (
	// TokenNone means "no paint" on a draw command field.
	TokenNone Token = ""

	// TokenCanvas is the stage canvas background.
	TokenCanvas Token = "bgCanvas"
	// TokenSurface is the resting surface of cards, columns, and capsules.
	TokenSurface Token = "bgSurface"
	// TokenElevated is the raised surface of the info card and result cards.
	TokenElevated Token = "bgElevated"
	// TokenHover is the hover and disabled-control surface.
	TokenHover Token = "bgHover"
	// TokenActive is the selected tab and pressed surface.
	TokenActive Token = "bgActive"
	// TokenHairline is the decorative one-pixel divider.
	TokenHairline Token = "borderHairline"
	// TokenBorder is the default control border.
	TokenBorder Token = "borderDefault"
	// TokenTextPrimary is primary text.
	TokenTextPrimary Token = "textPrimary"
	// TokenTextSecondary is supporting text.
	TokenTextSecondary Token = "textSecondary"
	// TokenTextMuted is placeholder and metadata text.
	TokenTextMuted Token = "textMuted"
	// TokenHoney is the amber honey accent for sealed work and working bees.
	TokenHoney Token = "accentHoney"
	// TokenBotAccent is the bright purple accent for running work.
	TokenBotAccent Token = "accentBot"
	// TokenDanger is the blocked and failed signal.
	TokenDanger Token = "signalRed"
	// TokenSuccess is the completed and passed signal.
	TokenSuccess Token = "statusSuccess"
	// TokenReview is the blue review signal.
	TokenReview Token = "statusReview"
	// TokenTrackBg is the empty track surface.
	TokenTrackBg Token = "trackBg"
	// TokenTrackFill is the filled track surface.
	TokenTrackFill Token = "trackFill"
	// TokenAvatarLead is the lead-agent avatar key.
	TokenAvatarLead Token = "avatarLead"
	// TokenAvatarBot is the domain-bot avatar key.
	TokenAvatarBot Token = "avatarBot"
	// TokenBadgePaused is the pause badge key carried by a halted WorkBee.
	TokenBadgePaused Token = "badgePaused"
)

// stageTokens lists every defined token in declaration order.
var stageTokens = []Token{
	TokenCanvas, TokenSurface, TokenElevated, TokenHover, TokenActive,
	TokenHairline, TokenBorder, TokenTextPrimary, TokenTextSecondary,
	TokenTextMuted, TokenHoney, TokenBotAccent, TokenDanger, TokenSuccess,
	TokenReview, TokenTrackBg, TokenTrackFill, TokenAvatarLead, TokenAvatarBot,
	TokenBadgePaused,
}

// Tokens returns every token defined by the stage in declaration order.
func Tokens() []Token { return append([]Token(nil), stageTokens...) }

// Valid reports whether t is a defined stage token. TokenNone is the absence
// of paint and is therefore not a defined token.
func (t Token) Valid() bool {
	for _, defined := range stageTokens {
		if t == defined {
			return true
		}
	}
	return false
}

// Resolve maps a semantic token onto the matching field of the active theme
// palette. It reports false when the palette does not define the token.
func (t Token) Resolve(palette protocol.ThemePalette) (string, bool) {
	switch t {
	case TokenCanvas:
		return palette.BgCanvas, true
	case TokenSurface:
		return palette.BgSurface, true
	case TokenElevated:
		return palette.BgElevated, true
	case TokenHover:
		return palette.BgHover, true
	case TokenActive:
		return palette.BgActive, true
	case TokenHairline:
		return palette.BorderHairline, true
	case TokenBorder:
		return palette.BorderDefault, true
	case TokenTextPrimary:
		return palette.TextPrimary, true
	case TokenTextSecondary:
		return palette.TextSecondary, true
	case TokenTextMuted:
		return palette.TextMuted, true
	case TokenHoney:
		return palette.AccentHoney, true
	case TokenBotAccent:
		return palette.AccentBot, true
	case TokenDanger:
		return palette.SignalRed, true
	case TokenSuccess:
		return palette.StatusSuccess, true
	case TokenReview:
		return palette.StatusReview, true
	case TokenTrackBg:
		return palette.TrackBg, true
	case TokenTrackFill:
		return palette.TrackFill, true
	case TokenAvatarLead:
		return palette.AccentHoney, true
	case TokenAvatarBot:
		return palette.AccentBot, true
	case TokenBadgePaused:
		return palette.TextSecondary, true
	}
	return "", false
}
