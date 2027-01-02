package uikit

import (
	s "github.com/egoist/mygo/style"
)

// Colors is a resolved snapshot of the active HoneyComb theme palette used by
// uikit components and surface helpers.
type Colors struct {
	Dark          bool
	Rail          s.Color
	Sidebar       s.Color
	Canvas        s.Color
	Surface       s.Color
	Elevated      s.Color
	Hover         s.Color
	Active        s.Color
	Hairline      s.Color
	Border        s.Color
	Text          s.Color
	TextSecondary s.Color
	Muted         s.Color
	Honey         s.Color
	Danger        s.Color
	Token         func(name string) s.Color
}

// ResolveToken looks up a named palette token, falling back to core fields when
// Token is nil.
func (c Colors) ResolveToken(name string) s.Color {
	if c.Token != nil {
		return c.Token(name)
	}
	switch name {
	case "bgRail":
		return c.Rail
	case "bgSidebar":
		return c.Sidebar
	case "bgCanvas":
		return c.Canvas
	case "bgSurface":
		return c.Surface
	case "bgElevated":
		return c.Elevated
	case "bgHover":
		return c.Hover
	case "bgActive":
		return c.Active
	case "borderHairline":
		return c.Hairline
	case "borderDefault":
		return c.Border
	case "textPrimary":
		return c.Text
	case "textSecondary":
		return c.TextSecondary
	case "textMuted":
		return c.Muted
	case "accentHoney":
		return c.Honey
	case "signalRed":
		return c.Danger
	default:
		return c.Text
	}
}

// DefaultDarkColors returns a self-contained dark palette suitable for unit
// tests and standalone component previews.
func DefaultDarkColors() Colors {
	return Colors{
		Dark:          true,
		Rail:          s.RGB(0x12, 0x11, 0x16),
		Sidebar:       s.RGB(0x18, 0x17, 0x1D),
		Canvas:        s.RGB(0x1C, 0x1B, 0x22),
		Surface:       s.RGB(0x24, 0x23, 0x2B),
		Elevated:      s.RGB(0x2C, 0x2A, 0x35),
		Hover:         s.RGBA(0xFF, 0xFF, 0xFF, 0.06),
		Active:        s.RGBA(0xFF, 0xFF, 0xFF, 0.11),
		Hairline:      s.RGBA(0xFF, 0xFF, 0xFF, 0.08),
		Border:        s.RGBA(0xFF, 0xFF, 0xFF, 0.16),
		Text:          s.RGB(0xF5, 0xF3, 0xEE),
		TextSecondary: s.RGB(0xB8, 0xB3, 0xAA),
		Muted:         s.RGB(0x88, 0x83, 0x7A),
		Honey:         s.RGB(0xF5, 0xB8, 0x3D),
		Danger:        s.RGB(0xE8, 0x55, 0x55),
	}
}

// Theme binds reactive palette colors and typography roles to uikit
// components. Zero fields fall back to safe defaults so components render
// cleanly in isolated tests.
type Theme struct {
	Colors   func() Colors
	Peek     func() Colors
	UIText   func(size float32, extra ...s.Attr) s.Attr
	BodyText func() s.Attr
	MetaText func() s.Attr
	MonoText func() s.Attr
}

func (t Theme) colors() Colors {
	if t.Colors != nil {
		return t.Colors()
	}
	return DefaultDarkColors()
}

func (t Theme) peek() Colors {
	if t.Peek != nil {
		return t.Peek()
	}
	return t.colors()
}

// Token binds a reactive color getter to a named theme token.
func (t Theme) Token(name string) func() s.Color {
	return func() s.Color { return t.colors().ResolveToken(name) }
}

// ChipFill returns a translucent tint derived from the named theme token.
func (t Theme) ChipFill(token string) func() s.Color {
	return func() s.Color { return t.colors().ResolveToken(token).Alpha(0.16) }
}

// TextAttr builds a UI text style at the given point size.
func (t Theme) TextAttr(size float32, extra ...s.Attr) s.Attr {
	if t.UIText != nil {
		return t.UIText(size, extra...)
	}
	attrs := make([]s.Attr, 0, len(extra)+1)
	attrs = append(attrs, s.FontSize(size))
	attrs = append(attrs, extra...)
	return s.Of(attrs...)
}

// BodyAttr returns the standard body text style.
func (t Theme) BodyAttr() s.Attr {
	if t.BodyText != nil {
		return t.BodyText()
	}
	return t.TextAttr(13)
}

// MetaAttr returns the muted metadata/caption text style.
func (t Theme) MetaAttr() s.Attr {
	if t.MetaText != nil {
		return t.MetaText()
	}
	return t.TextAttr(11)
}

// MonoAttr returns the monospace text style.
func (t Theme) MonoAttr() s.Attr {
	if t.MonoText != nil {
		return t.MonoText()
	}
	return t.TextAttr(12)
}
