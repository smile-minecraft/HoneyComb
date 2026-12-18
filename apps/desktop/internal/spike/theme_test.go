package spike

import (
	"strings"
	"sync"
	"testing"
)

func TestStripJSONC(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name:  "line comment is dropped",
			input: "{\n  // a note\n  \"a\": 1\n}",
			want:  "{\n  \n  \"a\": 1\n}",
		},
		{
			name:  "block comment is dropped and keeps its newlines",
			input: "{\n  /* first\n     second */\n  \"a\": 1\n}",
			want:  "{\n  \n\n  \"a\": 1\n}",
		},
		{
			name:  "comment markers inside a string survive",
			input: "{\"url\": \"https://mygo.run/docs\", \"note\": \"/* keep */\"}",
			want:  "{\"url\": \"https://mygo.run/docs\", \"note\": \"/* keep */\"}",
		},
		{
			name:  "escaped quote before a slash stays in the string",
			input: "{\"pattern\": \"a\\\"//b\"}",
			want:  "{\"pattern\": \"a\\\"//b\"}",
		},
		{
			name:    "unterminated block comment is an error",
			input:   "{\"a\": 1 /* never closed",
			wantErr: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := stripJSONC([]byte(testCase.input))
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("stripJSONC() = %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("stripJSONC() error = %v", err)
			}
			if string(got) != testCase.want {
				t.Fatalf("stripJSONC() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestStripTrailingCommas(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "object trailing comma", input: "{\"a\": 1,}", want: "{\"a\": 1}"},
		{name: "array trailing comma", input: "[1, 2, ]", want: "[1, 2 ]"},
		{name: "comma in a string survives", input: "{\"a\": \"x,\"}", want: "{\"a\": \"x,\"}"},
		{name: "comma between members survives", input: "[1, 2]", want: "[1, 2]"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := string(stripTrailingCommas([]byte(testCase.input))); got != testCase.want {
				t.Fatalf("stripTrailingCommas() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestParseColor(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    Color
		wantHex string
		wantErr bool
	}{
		{name: "short form", input: "#fff", want: Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, wantHex: "#ffffff"},
		{name: "short form with alpha", input: "#f0a8", want: Color{R: 0xff, G: 0x00, B: 0xaa, A: 0x88}, wantHex: "#ff00aa"},
		{name: "long form", input: "#1e1e1e", want: Color{R: 0x1e, G: 0x1e, B: 0x1e, A: 0xff}, wantHex: "#1e1e1e"},
		{name: "long form with alpha", input: "#11223344", want: Color{R: 0x11, G: 0x22, B: 0x33, A: 0x44}, wantHex: "#112233"},
		{name: "surrounding space", input: "  #2563eb  ", want: Color{R: 0x25, G: 0x63, B: 0xeb, A: 0xff}, wantHex: "#2563eb"},
		{name: "missing hash", input: "1e1e1e", wantErr: true},
		{name: "too short", input: "#12", wantErr: true},
		{name: "not hex", input: "#gggggg", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := ParseColor(testCase.input)
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("ParseColor(%q) = %v, want an error", testCase.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseColor(%q) error = %v", testCase.input, err)
			}
			if got != testCase.want {
				t.Fatalf("ParseColor(%q) = %+v, want %+v", testCase.input, got, testCase.want)
			}
			if got.Hex() != testCase.wantHex {
				t.Fatalf("Hex() = %q, want %q", got.Hex(), testCase.wantHex)
			}
		})
	}
}

func TestColorAlphaAndMix(t *testing.T) {
	base := Color{R: 0, G: 0, B: 0, A: 0xff}
	if got := base.WithAlpha(0x80).String(); got != "#00000080" {
		t.Fatalf("String() = %q, want %q", got, "#00000080")
	}
	if got := base.String(); got != "#000000" {
		t.Fatalf("String() = %q, want %q", got, "#000000")
	}

	white := Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	if got := base.Mix(white, 0.5); got.R != 0x80 || got.G != 0x80 || got.B != 0x80 {
		t.Fatalf("Mix(0.5) = %+v, want mid grey", got)
	}
	if got := base.Mix(white, 0); got != base {
		t.Fatalf("Mix(0) = %+v, want %+v", got, base)
	}
	if got := base.Mix(white, 1); got != white {
		t.Fatalf("Mix(1) = %+v, want %+v", got, white)
	}
	if base.Luminance() >= white.Luminance() {
		t.Fatalf("black luminance %g must stay below white luminance %g", base.Luminance(), white.Luminance())
	}
}

func TestParseThemeJSONCReadsThePresets(t *testing.T) {
	sources := map[string]string{
		"dark":  PresetDarkThemeJSONC,
		"light": PresetLightThemeJSONC,
	}
	for name, document := range sources {
		t.Run(name, func(t *testing.T) {
			source, err := ParseThemeJSONC([]byte(document))
			if err != nil {
				t.Fatalf("ParseThemeJSONC() error = %v", err)
			}
			if source.Name == "" {
				t.Fatalf("theme name is empty")
			}
			if len(source.Colors) < 20 {
				t.Fatalf("color count = %d, want the full palette", len(source.Colors))
			}
			if len(source.TokenColors) == 0 {
				t.Fatalf("tokenColors is empty")
			}
			var arrayScopes, stringScopes int
			for _, rule := range source.TokenColors {
				if len(rule.Scope) == 0 {
					t.Fatalf("token rule %q has no scope", rule.Name)
				}
				if len(rule.Scope) > 1 {
					arrayScopes++
				} else {
					stringScopes++
				}
			}
			if arrayScopes == 0 || stringScopes == 0 {
				t.Fatalf("scope shapes = %d array, %d string, want both", arrayScopes, stringScopes)
			}
		})
	}
}

func TestParseThemeJSONCRejectsUnsupportedDocuments(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "include is refused", input: `{"include": "./base.json", "colors": {"editor.background": "#000000"}}`, wantErr: "include"},
		{name: "empty colors", input: `{"name": "nothing", "colors": {}}`, wantErr: "colors"},
		{name: "broken json", input: `{"colors": {"editor.background": }}`, wantErr: "theme"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := ParseThemeJSONC([]byte(testCase.input))
			if err == nil {
				t.Fatalf("ParseThemeJSONC() = nil error, want one mentioning %q", testCase.wantErr)
			}
			if !strings.Contains(err.Error(), testCase.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", err, testCase.wantErr)
			}
		})
	}
}

func TestMapPaletteFromPresets(t *testing.T) {
	cases := []struct {
		name        string
		document    string
		wantMode    PaletteMode
		wantCanvas  string
		wantSurface string
		wantRail    string
		wantAccent  string
		wantText    string
	}{
		{
			name:        "dark",
			document:    PresetDarkThemeJSONC,
			wantMode:    PaletteDark,
			wantCanvas:  "#1e1e1e",
			wantSurface: "#20232a",
			wantRail:    "#16181d",
			wantAccent:  "#4c8dff",
			wantText:    "#d4d4d4",
		},
		{
			name:        "light",
			document:    PresetLightThemeJSONC,
			wantMode:    PaletteLight,
			wantCanvas:  "#ffffff",
			wantSurface: "#f6f7f9",
			wantRail:    "#eef0f3",
			wantAccent:  "#2563eb",
			wantText:    "#1f2328",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			theme, err := NewTheme([]byte(testCase.document))
			if err != nil {
				t.Fatalf("NewTheme() error = %v", err)
			}
			palette := theme.Palette

			if palette.Mode != testCase.wantMode {
				t.Fatalf("mode = %s, want %s", palette.Mode, testCase.wantMode)
			}
			if got := palette.Canvas.Hex(); got != testCase.wantCanvas {
				t.Fatalf("canvas = %s, want %s", got, testCase.wantCanvas)
			}
			if got := palette.Surface.Hex(); got != testCase.wantSurface {
				t.Fatalf("surface = %s, want %s", got, testCase.wantSurface)
			}
			if got := palette.Rail.Hex(); got != testCase.wantRail {
				t.Fatalf("rail = %s, want %s", got, testCase.wantRail)
			}
			if got := palette.Accent.Hex(); got != testCase.wantAccent {
				t.Fatalf("accent = %s, want %s", got, testCase.wantAccent)
			}
			if got := palette.Text.Hex(); got != testCase.wantText {
				t.Fatalf("text = %s, want %s", got, testCase.wantText)
			}

			opaque := map[string]Color{
				"canvas":        palette.Canvas,
				"surface":       palette.Surface,
				"surfaceRaised": palette.SurfaceRaised,
				"channel":       palette.Channel,
				"border":        palette.Border,
				"text":          palette.Text,
				"textMuted":     palette.TextMuted,
				"accent":        palette.Accent,
				"hexCell":       palette.HexCell,
				"beeGlyph":      palette.BeeGlyph,
				"diffAdded":     palette.DiffAddedSurface,
				"diffRemoved":   palette.DiffRemovedSurface,
			}
			for token, color := range opaque {
				if color.A != 0xff {
					t.Fatalf("token %s alpha = %d, want 255", token, color.A)
				}
			}
		})
	}
}

func TestMapPaletteRequiresBaseColors(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{name: "no editor background", input: `{"colors": {"editor.foreground": "#ffffff"}}`},
		{name: "no editor foreground", input: `{"colors": {"editor.background": "#000000"}}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := NewTheme([]byte(testCase.input)); err == nil {
				t.Fatalf("NewTheme() = nil error, want the missing base colour to be reported")
			}
		})
	}
}

func TestMapPaletteDerivesMissingTokens(t *testing.T) {
	theme, err := NewTheme([]byte(`{"name": "minimal", "colors": {"editor.background": "#101010", "editor.foreground": "#f0f0f0"}}`))
	if err != nil {
		t.Fatalf("NewTheme() error = %v", err)
	}
	palette := theme.Palette

	if palette.Surface != palette.Canvas {
		t.Fatalf("surface = %s, want the canvas colour %s", palette.Surface, palette.Canvas)
	}
	if palette.Channel != palette.Surface {
		t.Fatalf("channel colour = %s, want the surface colour %s", palette.Channel, palette.Surface)
	}
	if palette.TextMuted == palette.Text {
		t.Fatalf("muted text equals the text colour, want a derived tone")
	}
	if palette.Border == palette.Canvas {
		t.Fatalf("border equals the canvas colour, want a derived tone")
	}
	if palette.Mode != PaletteDark {
		t.Fatalf("mode = %s, want a dark mode derived from the canvas luminance", palette.Mode)
	}
}

func TestThemeColorForScopeUsesLongestPrefix(t *testing.T) {
	document := `{
		"name": "scopes",
		"type": "dark",
		"colors": {"editor.background": "#101010", "editor.foreground": "#f0f0f0"},
		"tokenColors": [
			{"scope": "variable", "settings": {"foreground": "#111111"}},
			{"scope": "variable.other", "settings": {"foreground": "#222222"}},
			{"scope": ["keyword", "keyword.control"], "settings": {"foreground": "#333333", "fontStyle": "bold"}},
		]
	}`
	theme, err := NewTheme([]byte(document))
	if err != nil {
		t.Fatalf("NewTheme() error = %v", err)
	}

	cases := []struct {
		name      string
		scope     string
		wantColor string
		wantFound bool
	}{
		{name: "longest prefix wins", scope: "variable.other.readwrite", wantColor: "#222222", wantFound: true},
		{name: "shorter prefix still matches", scope: "variable.parameter", wantColor: "#111111", wantFound: true},
		{name: "exact scope", scope: "keyword.control", wantColor: "#333333", wantFound: true},
		{name: "prefix with a dot boundary", scope: "keyword.operator", wantColor: "#333333", wantFound: true},
		{name: "unknown scope falls back to the text token", scope: "markup.raw", wantColor: "#f0f0f0", wantFound: false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			color, found := theme.ColorForScope(testCase.scope)
			if found != testCase.wantFound {
				t.Fatalf("ColorForScope(%q) found = %t, want %t", testCase.scope, found, testCase.wantFound)
			}
			if got := color.Hex(); got != testCase.wantColor {
				t.Fatalf("ColorForScope(%q) = %s, want %s", testCase.scope, got, testCase.wantColor)
			}
		})
	}
}

func TestScopeMatchesStaysOnDotBoundaries(t *testing.T) {
	cases := []struct {
		rule  string
		scope string
		want  bool
	}{
		{rule: "keyword", scope: "keyword", want: true},
		{rule: "keyword", scope: "keyword.control", want: true},
		{rule: "keyword", scope: "keywords", want: false},
		{rule: "", scope: "keyword", want: false},
		{rule: "keyword.control", scope: "keyword", want: false},
	}
	for _, testCase := range cases {
		if got := scopeMatches(testCase.rule, testCase.scope); got != testCase.want {
			t.Fatalf("scopeMatches(%q, %q) = %t, want %t", testCase.rule, testCase.scope, got, testCase.want)
		}
	}
}

func TestRegistryLoadSwitchAndReport(t *testing.T) {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		t.Fatalf("NewRegistryWithPresets() error = %v", err)
	}
	if got := registry.Names(); len(got) != 2 || got[0] != "dark" || got[1] != "light" {
		t.Fatalf("Names() = %v, want [dark light]", got)
	}
	if registry.Active() != nil {
		t.Fatalf("Active() = %v before the first switch, want nil", registry.Active())
	}

	if _, err := registry.Switch("light"); err != nil {
		t.Fatalf("Switch(light) error = %v", err)
	}
	if active := registry.Active(); active == nil || active.Mode != PaletteLight {
		t.Fatalf("active mode = %v, want light", active)
	}
	if last := registry.LastSwitch(); last < 0 || last > SwitchBudget {
		t.Fatalf("LastSwitch() = %s, want it within the %s budget", last, SwitchBudget)
	}

	if _, err := registry.Switch("dark"); err != nil {
		t.Fatalf("Switch(dark) error = %v", err)
	}
	if active := registry.Active(); active == nil || active.Mode != PaletteDark {
		t.Fatalf("active mode = %v, want dark", active)
	}

	if _, err := registry.Switch("solarized"); err == nil {
		t.Fatalf("Switch(solarized) = nil error, want an unknown theme error")
	}
	if err := registry.Load("dark", []byte(PresetDarkThemeJSONC)); err != nil {
		t.Fatalf("reload error = %v", err)
	}
	if got := registry.Names(); len(got) != 2 {
		t.Fatalf("Names() after reload = %v, want two entries", got)
	}
}

func TestRegistryRejectsBrokenTheme(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Load("broken", []byte(`{"colors": {}}`)); err == nil {
		t.Fatalf("Load() = nil error, want the empty colors to be rejected")
	}
	if err := registry.Load("", []byte(PresetDarkThemeJSONC)); err == nil {
		t.Fatalf("Load() with an empty name = nil error, want an error")
	}
	if got := registry.Names(); len(got) != 0 {
		t.Fatalf("Names() = %v, want no loaded theme", got)
	}
}

func TestThemeHotSwitchStaysWithinBudget(t *testing.T) {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		t.Fatalf("NewRegistryWithPresets() error = %v", err)
	}

	order := []string{"light", "dark"}
	for i := 0; i < 20; i++ {
		name := order[i%len(order)]
		elapsed, switchErr := registry.Switch(name)
		if switchErr != nil {
			t.Fatalf("Switch(%s) error = %v", name, switchErr)
		}
		if elapsed > SwitchBudget {
			t.Fatalf("Switch(%s) took %s, budget is %s", name, elapsed, SwitchBudget)
		}
		if active := registry.Active(); active == nil || active.Name != name {
			t.Fatalf("Active() = %v, want %s", active, name)
		}
	}
}

func TestRegistryConcurrentSwitchAndRead(t *testing.T) {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		t.Fatalf("NewRegistryWithPresets() error = %v", err)
	}
	if _, err := registry.Switch("dark"); err != nil {
		t.Fatalf("Switch(dark) error = %v", err)
	}

	var wait sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			order := []string{"light", "dark"}
			for i := 0; i < 200; i++ {
				name := order[(worker+i)%len(order)]
				if _, switchErr := registry.Switch(name); switchErr != nil {
					t.Errorf("Switch(%s) error = %v", name, switchErr)
					return
				}
				if active := registry.Active(); active == nil {
					t.Errorf("Active() = nil while switching")
					return
				}
			}
		}(worker)
	}
	wait.Wait()
}

func BenchmarkThemeHotSwitch(b *testing.B) {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		b.Fatalf("NewRegistryWithPresets() error = %v", err)
	}
	if _, err := registry.Switch("dark"); err != nil {
		b.Fatalf("Switch(dark) error = %v", err)
	}
	order := []string{"light", "dark"}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		registry.Switch(order[i%len(order)])
	}
}

func BenchmarkThemeParse(b *testing.B) {
	document := []byte(PresetDarkThemeJSONC)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		NewTheme(document)
	}
}
