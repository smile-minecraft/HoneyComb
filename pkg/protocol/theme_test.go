package protocol

import (
	"encoding/json"
	"reflect"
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

func TestThemeCatalog(t *testing.T) {
	t.Run("lists every built-in theme in a stable order", func(t *testing.T) {
		want := []string{"midnight-plum-dark", "daylight-honeycomb", "honeycomb-contrast", "paper-hive-light"}
		ids := ThemeCatalogIDs()
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("ThemeCatalogIDs() = %v, want %v", ids, want)
		}
		catalog := ThemeCatalog()
		if len(catalog) != len(want) {
			t.Fatalf("ThemeCatalog() returned %d palettes, want %d", len(catalog), len(want))
		}
		seenIDs := map[string]bool{}
		seenNames := map[string]bool{}
		for i, palette := range catalog {
			if palette.ID != want[i] {
				t.Fatalf("catalog[%d].ID = %q, want %q", i, palette.ID, want[i])
			}
			if seenIDs[palette.ID] {
				t.Fatalf("duplicate theme id %q in the catalog", palette.ID)
			}
			seenIDs[palette.ID] = true
			if seenNames[palette.Name] {
				t.Fatalf("duplicate theme name %q in the catalog", palette.Name)
			}
			seenNames[palette.Name] = true
			if palette.Source != "builtin" {
				t.Errorf("catalog[%d].Source = %q, want %q", i, palette.Source, "builtin")
			}
			if err := palette.Validate(); err != nil {
				t.Errorf("catalog[%d] (%s) is invalid: %v", i, palette.ID, err)
			}
		}
	})

	t.Run("declares the documented kinds", func(t *testing.T) {
		want := map[string]ThemeKind{
			MidnightPlumID:      ThemeKindDark,
			DaylightHoneycombID: ThemeKindLight,
			HoneycombContrastID: ThemeKindHCDark,
			PaperHiveID:         ThemeKindLight,
		}
		catalog := ThemeCatalog()
		if len(catalog) != len(want) {
			t.Fatalf("ThemeCatalog() returned %d palettes, want %d", len(catalog), len(want))
		}
		for _, palette := range catalog {
			kind, ok := want[palette.ID]
			if !ok {
				t.Fatalf("unexpected catalog id %q", palette.ID)
			}
			if palette.Kind != kind {
				t.Errorf("theme %q kind = %q, want %q", palette.ID, palette.Kind, kind)
			}
		}
	})

	t.Run("returns fresh palettes", func(t *testing.T) {
		first := ThemeCatalog()
		first[0].BgCanvas = "#000000"
		first[0].ANSI.Black = "#000000"
		first[2].TokenColors[0].Foreground = "#000000"
		first[2].TokenColors[0].Scope[0] = "mutated.scope"

		second := ThemeCatalog()
		if second[0].BgCanvas == "#000000" {
			t.Error("mutating a returned palette changed the next catalog read")
		}
		if second[0].ANSI.Black == "#000000" {
			t.Error("mutating a returned ANSI palette changed the next catalog read")
		}
		if second[2].TokenColors[0].Foreground == "#000000" {
			t.Error("mutating a returned token colour rule changed the next catalog read")
		}
		if second[2].TokenColors[0].Scope[0] == "mutated.scope" {
			t.Error("mutating a returned token colour scope changed the next catalog read")
		}
		if MidnightPlumPalette().BgCanvas == "#000000" {
			t.Error("mutating a catalog palette changed MidnightPlumPalette")
		}
		ids := ThemeCatalogIDs()
		ids[0] = "mutated-id"
		if ThemeCatalogIDs()[0] == "mutated-id" {
			t.Error("mutating the returned id slice changed the next catalog read")
		}
	})
}

func TestBuiltinPaletteFunctions(t *testing.T) {
	cases := []struct {
		id    string
		build func() ThemePalette
	}{
		{MidnightPlumID, MidnightPlumPalette},
		{DaylightHoneycombID, DaylightHoneycombPalette},
		{HoneycombContrastID, HoneycombContrastPalette},
		{PaperHiveID, PaperHivePalette},
	}
	if len(cases) != len(ThemeCatalogIDs()) {
		t.Fatalf("declared %d palette functions for %d catalog ids", len(cases), len(ThemeCatalogIDs()))
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			palette := tc.build()
			if palette.ID != tc.id {
				t.Fatalf("palette id = %q, want %q", palette.ID, tc.id)
			}
			if palette.Source != "builtin" {
				t.Errorf("palette source = %q, want %q", palette.Source, "builtin")
			}
			requireValid(t, palette.Validate())
			looked, ok := LookupTheme(tc.id)
			if !ok {
				t.Fatalf("LookupTheme(%q) reported an unknown theme", tc.id)
			}
			if !reflect.DeepEqual(looked, palette) {
				t.Errorf("LookupTheme(%q) = %+v, want %+v", tc.id, looked, palette)
			}
		})
	}
}

func TestLookupTheme(t *testing.T) {
	t.Run("canonical ids", func(t *testing.T) {
		for _, id := range ThemeCatalogIDs() {
			palette, ok := LookupTheme(id)
			if !ok {
				t.Fatalf("LookupTheme(%q) reported an unknown theme", id)
			}
			if palette.ID != id {
				t.Errorf("LookupTheme(%q).ID = %q, want %q", id, palette.ID, id)
			}
			requireValid(t, palette.Validate())
		}
	})

	t.Run("retired aliases resolve to a canonical theme", func(t *testing.T) {
		aliases := ThemeAliases()
		if len(aliases) == 0 {
			t.Fatal("ThemeAliases() is empty; the daemon spellings must keep resolving")
		}
		for alias, canonical := range aliases {
			if alias == canonical {
				t.Errorf("alias %q resolves to itself", alias)
			}
			palette, ok := LookupTheme(alias)
			if !ok {
				t.Fatalf("LookupTheme(%q) reported an unknown theme", alias)
			}
			if palette.ID != canonical {
				t.Errorf("LookupTheme(%q).ID = %q, want %q", alias, palette.ID, canonical)
			}
			if _, ok := LookupTheme(canonical); !ok {
				t.Errorf("alias %q points at unknown theme %q", alias, canonical)
			}
		}
		if got := NormalizeThemeID("honeycomb-dark"); got != MidnightPlumID {
			t.Errorf("NormalizeThemeID(%q) = %q, want %q", "honeycomb-dark", got, MidnightPlumID)
		}
		if got := NormalizeThemeID("honeycomb-light"); got != DaylightHoneycombID {
			t.Errorf("NormalizeThemeID(%q) = %q, want %q", "honeycomb-light", got, DaylightHoneycombID)
		}
	})

	t.Run("unknown ids", func(t *testing.T) {
		for _, id := range []string{"", "   ", "does-not-exist", "midnight-plum", "paper-hive", "honeycomb"} {
			if palette, ok := LookupTheme(id); ok {
				t.Errorf("LookupTheme(%q) = %+v, want no match", id, palette)
			}
			if got := NormalizeThemeID(id); got != "" {
				t.Errorf("NormalizeThemeID(%q) = %q, want an empty id", id, got)
			}
		}
	})

	t.Run("aliases map is a fresh copy", func(t *testing.T) {
		aliases := ThemeAliases()
		aliases[MidnightPlumID] = "mutated"
		if ThemeAliases()[MidnightPlumID] == "mutated" {
			t.Error("mutating ThemeAliases() changed the shared alias table")
		}
	})
}

func TestNormalizeThemeID(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "dark canonical", in: MidnightPlumID, want: MidnightPlumID},
		{name: "light canonical", in: DaylightHoneycombID, want: DaylightHoneycombID},
		{name: "contrast canonical", in: HoneycombContrastID, want: HoneycombContrastID},
		{name: "paper canonical", in: PaperHiveID, want: PaperHiveID},
		{name: "surrounding space", in: "  daylight-honeycomb	", want: DaylightHoneycombID},
		{name: "letter case", in: "Honeycomb-Contrast", want: HoneycombContrastID},
		{name: "dark alias", in: "honeycomb-dark", want: MidnightPlumID},
		{name: "light alias", in: "  HONEYCOMB-LIGHT ", want: DaylightHoneycombID},
		{name: "empty", in: "", want: ""},
		{name: "blank", in: "   ", want: ""},
		{name: "unknown", in: "solarized-dark", want: ""},
		{name: "prefix only", in: "honeycomb", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeThemeID(tc.in); got != tc.want {
				t.Fatalf("NormalizeThemeID(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDefaultTheme(t *testing.T) {
	if DefaultThemeID != MidnightPlumID {
		t.Fatalf("DefaultThemeID = %q, want %q", DefaultThemeID, MidnightPlumID)
	}
	if DefaultThemeID != "midnight-plum-dark" {
		t.Fatalf("DefaultThemeID = %q, want %q", DefaultThemeID, "midnight-plum-dark")
	}
	palette := DefaultTheme()
	if palette.ID != DefaultThemeID {
		t.Fatalf("DefaultTheme().ID = %q, want %q", palette.ID, DefaultThemeID)
	}
	if palette.Kind != ThemeKindDark {
		t.Errorf("DefaultTheme().Kind = %q, want %q", palette.Kind, ThemeKindDark)
	}
	requireValid(t, palette.Validate())
	if _, ok := LookupTheme(DefaultThemeID); !ok {
		t.Errorf("LookupTheme(%q) reported an unknown theme", DefaultThemeID)
	}
}

func TestThemePaletteClone(t *testing.T) {
	original := validThemePalette()
	cloned := original.Clone()
	if !reflect.DeepEqual(cloned, original) {
		t.Fatalf("Clone() = %+v, want %+v", cloned, original)
	}
	cloned.BgCanvas = "#000000"
	cloned.ANSI.Black = "#000000"
	cloned.TokenColors[0].Foreground = "#000000"
	cloned.TokenColors[0].Scope[0] = "mutated.scope"
	if original.BgCanvas == "#000000" {
		t.Error("mutating the clone changed the palette surface colour")
	}
	if original.ANSI.Black == "#000000" {
		t.Error("mutating the clone changed the palette ANSI colour")
	}
	if original.TokenColors[0].Foreground == "#000000" || original.TokenColors[0].Scope[0] == "mutated.scope" {
		t.Error("mutating the clone changed the palette token colour rule")
	}

	rule := validTokenColorRule()
	ruleClone := rule.Clone()
	ruleClone.Scope[0] = "mutated.scope"
	if rule.Scope[0] == "mutated.scope" {
		t.Error("mutating the rule clone changed the original scope")
	}
}
