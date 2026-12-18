package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func validANSIPalette() ANSIPalette {
	return ANSIPalette{
		Black:         "#1b1b1f",
		Red:           "#e5484d",
		Green:         "#30a46c",
		Yellow:        "#f5d90a",
		Blue:          "#0091ff",
		Magenta:       "#8e4ec6",
		Cyan:          "#00a2c7",
		White:         "#e8e8ec",
		BrightBlack:   "#3a3a42",
		BrightRed:     "#ff6369",
		BrightGreen:   "#3dd68c",
		BrightYellow:  "#ffe629",
		BrightBlue:    "#3b9eff",
		BrightMagenta: "#bf7af0",
		BrightCyan:    "#22b8cf",
		BrightWhite:   "#ffffff",
	}
}

func validTokenColorRule() TokenColorRule {
	return TokenColorRule{
		Name:       "keyword",
		Scope:      []string{"keyword", "storage.type"},
		Foreground: "#ffb224",
		Background: "#1b1b1f",
		FontStyle:  "bold",
	}
}

func validThemePalette() ThemePalette {
	return ThemePalette{
		ID:                  "hc-dark-honey",
		Name:                "HoneyComb Dark Honey",
		Kind:                ThemeKindDark,
		Source:              "vscode:Default Dark+",
		BgRail:              "#141416",
		BgSidebar:           "#18181b",
		BgCanvas:            "#1b1b1f",
		BgDeck:              "#202024",
		BgSurface:           "#242429",
		BgElevated:          "#2c2c33",
		BgHover:             "#303038",
		BgActive:            "#3a3a44",
		BorderHairline:      "#2a2a31",
		BorderDefault:       "#3a3a44",
		TextPrimary:         "#f2f2f4",
		TextSecondary:       "#b8b8c2",
		TextMuted:           "#7c7c88",
		AccentHoney:         "#ffb224",
		AccentBot:           "#3b9eff",
		SignalRed:           "#e5484d",
		StatusSuccess:       "#30a46c",
		StatusReview:        "#3b9eff",
		TrackBg:             "#2a2a31",
		TrackFill:           "#ffb224",
		TokenColors:         []TokenColorRule{validTokenColorRule()},
		ANSI:                validANSIPalette(),
		PreserveHoneyAccent: true,
	}
}

func TestThemeKind(t *testing.T) {
	t.Run("accessors", func(t *testing.T) {
		assertEnumAccessors(t, themeKinds, ThemeKindValues, ThemeKind.IsValid, ThemeKind.Validate)
	})

	t.Run("high contrast kinds keep their json spelling", func(t *testing.T) {
		payload := map[string]ThemeKind{
			"dark":    ThemeKindDark,
			"light":   ThemeKindLight,
			"hcDark":  ThemeKindHCDark,
			"hcLight": ThemeKindHCLight,
		}
		out := assertJSONRoundTrip(t, payload)
		if out["hcDark"] != ThemeKindHCDark || out["hcLight"] != ThemeKindHCLight {
			t.Fatalf("round trip = %+v", out)
		}
	})
}

func TestTokenColorRuleValidate(t *testing.T) {
	t.Run("valid rule round trips", func(t *testing.T) {
		rule := validTokenColorRule()
		requireValid(t, rule.Validate())
		out := assertJSONRoundTrip(t, rule)
		requireValid(t, out.Validate())
		if out.Foreground != rule.Foreground || len(out.Scope) != len(rule.Scope) {
			t.Fatalf("round trip = %+v, want %+v", out, rule)
		}
	})

	t.Run("foreground only and font style only are valid", func(t *testing.T) {
		foregroundOnly := TokenColorRule{Name: "string", Scope: []string{"string"}, Foreground: "#30a46c"}
		requireValid(t, foregroundOnly.Validate())

		styleOnly := TokenColorRule{Name: "comment", Scope: []string{"comment"}, FontStyle: "italic"}
		requireValid(t, styleOnly.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*TokenColorRule)
		field  string
	}{
		{name: "missing name", mutate: func(r *TokenColorRule) { r.Name = "" }, field: "name"},
		{name: "missing scope", mutate: func(r *TokenColorRule) { r.Scope = nil }, field: "scope"},
		{name: "empty scope entry", mutate: func(r *TokenColorRule) { r.Scope = []string{"keyword", " "} }, field: "scope"},
		{name: "no visual effect", mutate: func(r *TokenColorRule) {
			r.Foreground = ""
			r.Background = ""
			r.FontStyle = ""
		}, field: "foreground"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule := validTokenColorRule()
			tc.mutate(&rule)
			requireFieldViolation(t, rule.Validate(), tc.field)
		})
	}
}

func TestANSIPaletteValidate(t *testing.T) {
	t.Run("valid palette round trips", func(t *testing.T) {
		palette := validANSIPalette()
		requireValid(t, palette.Validate())
		out := assertJSONRoundTrip(t, palette)
		requireValid(t, out.Validate())
		if out != palette {
			t.Fatalf("round trip = %+v, want %+v", out, palette)
		}
	})

	t.Run("sixteen slots are validated", func(t *testing.T) {
		slots := validANSIPalette().namedColors()
		if len(slots) != 16 {
			t.Fatalf("ANSI palette has %d slots, want 16", len(slots))
		}
		for _, slot := range slots {
			t.Run(slot.name, func(t *testing.T) {
				palette := validANSIPalette()
				clearANSISlot(&palette, slot.name)
				requireFieldViolation(t, palette.Validate(), "ansi."+slot.name)
			})
		}
	})
}

// clearANSISlot blanks one ANSI slot by its JSON field name.
func clearANSISlot(palette *ANSIPalette, name string) {
	switch name {
	case "black":
		palette.Black = ""
	case "red":
		palette.Red = ""
	case "green":
		palette.Green = ""
	case "yellow":
		palette.Yellow = ""
	case "blue":
		palette.Blue = ""
	case "magenta":
		palette.Magenta = ""
	case "cyan":
		palette.Cyan = ""
	case "white":
		palette.White = ""
	case "brightBlack":
		palette.BrightBlack = ""
	case "brightRed":
		palette.BrightRed = ""
	case "brightGreen":
		palette.BrightGreen = ""
	case "brightYellow":
		palette.BrightYellow = ""
	case "brightBlue":
		palette.BrightBlue = ""
	case "brightMagenta":
		palette.BrightMagenta = ""
	case "brightCyan":
		palette.BrightCyan = ""
	case "brightWhite":
		palette.BrightWhite = ""
	}
}

func TestThemePaletteValidate(t *testing.T) {
	t.Run("valid palette round trips", func(t *testing.T) {
		palette := validThemePalette()
		requireValid(t, palette.Validate())
		out := assertJSONRoundTrip(t, palette)
		requireValid(t, out.Validate())
		if out.AccentHoney != palette.AccentHoney || out.PreserveHoneyAccent != palette.PreserveHoneyAccent {
			t.Fatalf("round trip = %+v, want %+v", out, palette)
		}
	})

	t.Run("design tokens", func(t *testing.T) {
		tokens := validThemePalette().namedColors()
		if len(tokens) != 20 {
			t.Fatalf("theme palette exposes %d design tokens, want 20", len(tokens))
		}
		want := map[string]bool{
			"bgRail": true, "bgSidebar": true, "bgCanvas": true, "bgDeck": true,
			"bgSurface": true, "bgElevated": true, "bgHover": true, "bgActive": true,
			"borderHairline": true, "borderDefault": true, "textPrimary": true,
			"textSecondary": true, "textMuted": true, "accentHoney": true, "accentBot": true,
			"signalRed": true, "statusSuccess": true, "statusReview": true,
			"trackBg": true, "trackFill": true,
		}
		for _, token := range tokens {
			if !want[token.name] {
				t.Fatalf("unexpected design token %q", token.name)
			}
			delete(want, token.name)
		}
		if len(want) != 0 {
			t.Fatalf("missing design tokens: %v", want)
		}
	})

	t.Run("every design token is required", func(t *testing.T) {
		for _, token := range validThemePalette().namedColors() {
			t.Run(token.name, func(t *testing.T) {
				palette := validThemePalette()
				clearDesignToken(&palette, token.name)
				requireFieldViolation(t, palette.Validate(), token.name)
			})
		}
	})

	t.Run("json keys are stable", func(t *testing.T) {
		raw, err := json.Marshal(validThemePalette())
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		for _, token := range validThemePalette().namedColors() {
			if _, ok := decoded[token.name]; !ok {
				t.Fatalf("marshalled palette is missing the %q key", token.name)
			}
		}
		for _, key := range []string{"id", "name", "kind", "tokenColors", "ansi", "preserveHoneyAccent"} {
			if _, ok := decoded[key]; !ok {
				t.Fatalf("marshalled palette is missing the %q key", key)
			}
		}
	})

	t.Run("missing id, name, and kind", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*ThemePalette)
			field  string
		}{
			{name: "missing id", mutate: func(p *ThemePalette) { p.ID = "" }, field: "id"},
			{name: "missing name", mutate: func(p *ThemePalette) { p.Name = "" }, field: "name"},
			{name: "invalid kind", mutate: func(p *ThemePalette) { p.Kind = "solarized" }, field: "kind"},
			{name: "invalid token colour rule", mutate: func(p *ThemePalette) {
				p.TokenColors[0].Scope = nil
			}, field: "tokenColors[0].scope"},
			{name: "missing ansi slot", mutate: func(p *ThemePalette) { p.ANSI.Red = "" }, field: "ansi.red"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				palette := validThemePalette()
				tc.mutate(&palette)
				requireFieldViolation(t, palette.Validate(), tc.field)
			})
		}
	})

	t.Run("source is optional", func(t *testing.T) {
		palette := validThemePalette()
		palette.Source = ""
		palette.TokenColors = nil
		requireValid(t, palette.Validate())
	})

	t.Run("empty token list is valid", func(t *testing.T) {
		palette := validThemePalette()
		palette.TokenColors = nil
		requireValid(t, palette.Validate())
	})

	t.Run("error message names the missing token", func(t *testing.T) {
		palette := validThemePalette()
		palette.AccentHoney = ""
		err := palette.Validate()
		if err == nil || !strings.Contains(err.Error(), "accentHoney") {
			t.Fatalf("error = %v, want a violation naming accentHoney", err)
		}
	})
}

// clearDesignToken blanks one design token by its JSON field name.
func clearDesignToken(palette *ThemePalette, name string) {
	switch name {
	case "bgRail":
		palette.BgRail = ""
	case "bgSidebar":
		palette.BgSidebar = ""
	case "bgCanvas":
		palette.BgCanvas = ""
	case "bgDeck":
		palette.BgDeck = ""
	case "bgSurface":
		palette.BgSurface = ""
	case "bgElevated":
		palette.BgElevated = ""
	case "bgHover":
		palette.BgHover = ""
	case "bgActive":
		palette.BgActive = ""
	case "borderHairline":
		palette.BorderHairline = ""
	case "borderDefault":
		palette.BorderDefault = ""
	case "textPrimary":
		palette.TextPrimary = ""
	case "textSecondary":
		palette.TextSecondary = ""
	case "textMuted":
		palette.TextMuted = ""
	case "accentHoney":
		palette.AccentHoney = ""
	case "accentBot":
		palette.AccentBot = ""
	case "signalRed":
		palette.SignalRed = ""
	case "statusSuccess":
		palette.StatusSuccess = ""
	case "statusReview":
		palette.StatusReview = ""
	case "trackBg":
		palette.TrackBg = ""
	case "trackFill":
		palette.TrackFill = ""
	}
}
