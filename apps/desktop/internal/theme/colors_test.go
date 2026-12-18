package theme

import (
	"math"
	"testing"
)

func TestParseColor(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantR    float64
		wantA    float64
		wantOK   bool
		wantText string
	}{
		{"short hex", "#abc", 170, 1, true, "#AABBCC"},
		{"short hex with alpha", "#abcd", 170, 221.0 / 255, true, ""},
		{"long hex", "#1A1726", 26, 1, true, "#1A1726"},
		{"long hex with alpha", "#FFFFFF0D", 255, 13.0 / 255, true, "rgba(255,255,255,0.051)"},
		{"rgba function", "rgba(210,200,240,0.06)", 210, 0.06, true, "rgba(210,200,240,0.06)"},
		{"rgb function", "rgb(10, 20, 30)", 10, 1, true, "#0A141E"},
		{"transparent", "transparent", 0, 0, true, "rgba(0,0,0,0)"},
		{"named colour unsupported", "rebeccapurple", 0, 0, false, ""},
		{"empty", "", 0, 0, false, ""},
		{"too short", "#12", 0, 0, false, ""},
		{"missing channel", "rgb(1,2)", 0, 0, false, ""},
		{"negative alpha", "rgba(1,2,3,-1)", 0, 0, false, ""},
		{"bad hex digit", "#gggggg", 0, 0, false, ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			parsed, ok := parseColor(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("parseColor(%q) ok = %v, want %v", tc.input, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if parsed.r != tc.wantR {
				t.Errorf("parseColor(%q).r = %v, want %v", tc.input, parsed.r, tc.wantR)
			}
			if math.Abs(parsed.a-tc.wantA) > 1e-6 {
				t.Errorf("parseColor(%q).a = %v, want %v", tc.input, parsed.a, tc.wantA)
			}
			if tc.wantText != "" {
				if got := formatColor(parsed); got != tc.wantText {
					t.Errorf("formatColor(parseColor(%q)) = %q, want %q", tc.input, got, tc.wantText)
				}
			}
		})
	}
}

func TestNormalizeColor(t *testing.T) {
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{"#abc", "#AABBCC", true},
		{"#1a1726", "#1A1726", true},
		{"  #E5A93B  ", "#E5A93B", true},
		{"rgba(218,208,248,0.07)", "rgba(218,208,248,0.07)", true},
		{"#FFFFFF80", "rgba(255,255,255,0.502)", true},
		{"#00000000", "rgba(0,0,0,0)", true},
		{"bogus", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeColor(tc.input)
		if ok != tc.ok {
			t.Errorf("normalizeColor(%q) ok = %v, want %v", tc.input, ok, tc.ok)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeColor(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestContrastRatio(t *testing.T) {
	black := rgba{a: 1}
	white := rgba{r: 255, g: 255, b: 255, a: 1}
	if got := contrastRatio(black, white); math.Abs(got-21) > 0.01 {
		t.Errorf("black on white contrast = %v, want 21", got)
	}
	if got := contrastRatio(white, white); math.Abs(got-1) > 0.001 {
		t.Errorf("white on white contrast = %v, want 1", got)
	}
	// Order must not matter.
	if contrastRatio(black, white) != contrastRatio(white, black) {
		t.Error("contrastRatio must be symmetric")
	}
}

func TestEnforceContrastAgainstDarkAndLightSurfaces(t *testing.T) {
	darkCanvas := rgba{r: 26, g: 23, b: 38, a: 1}
	lightCanvas := rgba{r: 251, g: 247, b: 239, a: 1}
	cases := []struct {
		name string
		fg   rgba
		bg   rgba
		min  float64
	}{
		{"near-black text on dark canvas", rgba{r: 30, g: 28, b: 40, a: 1}, darkCanvas, 4.5},
		{"mid grey text on dark canvas", rgba{r: 90, g: 88, b: 104, a: 1}, darkCanvas, 4.5},
		{"near-white text on light canvas", rgba{r: 245, g: 240, b: 232, a: 1}, lightCanvas, 4.5},
		{"translucent text on dark canvas", rgba{r: 255, g: 255, b: 255, a: 0.2}, darkCanvas, 4.5},
		{"muted text floor", rgba{r: 110, g: 108, b: 124, a: 1}, darkCanvas, 3.0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := enforceContrastAgainst(tc.fg, tc.bg, tc.min)
			if ratio := contrastRatio(got, tc.bg); ratio < tc.min {
				t.Errorf("contrast after enforcement = %.3f, want >= %.2f", ratio, tc.min)
			}
			if got.a != 1 {
				t.Errorf("enforced colour alpha = %v, want 1", got.a)
			}
		})
	}
}

func TestEnforceContrastLeavesReadableColoursAlone(t *testing.T) {
	canvas := rgba{r: 26, g: 23, b: 38, a: 1}
	fg := rgba{r: 236, g: 233, b: 245, a: 1}
	if got := enforceContrastAgainst(fg, canvas, 4.5); got != fg {
		t.Errorf("readable colour changed from %v to %v", fg, got)
	}
}

func TestShiftLightnessAndMix(t *testing.T) {
	canvas := rgba{r: 26, g: 23, b: 38, a: 1}
	lighter := shiftLightness(canvas, 0.05)
	if relativeLuminance(lighter) <= relativeLuminance(canvas) {
		t.Error("positive shift should lighten a dark colour")
	}
	darker := shiftLightness(canvas, -0.05)
	if relativeLuminance(darker) >= relativeLuminance(canvas) {
		t.Error("negative shift should darken a colour")
	}
	if clamped := shiftLightness(canvas, -5); relativeLuminance(clamped) != 0 {
		t.Error("lightness must clamp at zero")
	}
	mixed := mixColors(canvas, rgba{r: 255, g: 255, b: 255, a: 1}, 1)
	if mixed.r != 255 || mixed.g != 255 || mixed.b != 255 {
		t.Errorf("mix at weight 1 = %v, want pure white", mixed)
	}
}

func TestPickInkChoosesHigherContrast(t *testing.T) {
	dark := rgba{r: 20, g: 20, b: 30, a: 1}
	light := rgba{r: 250, g: 246, b: 238, a: 1}
	black := rgba{a: 1}
	white := rgba{r: 255, g: 255, b: 255, a: 1}
	if ink := pickInk(dark); ink != white {
		t.Errorf("pickInk(dark) = %v, want white", ink)
	}
	if ink := pickInk(light); ink != black {
		t.Errorf("pickInk(light) = %v, want black", ink)
	}
}

func TestCompositeOverBlendsAlpha(t *testing.T) {
	fg := rgba{r: 255, g: 255, b: 255, a: 0.5}
	bg := rgba{a: 1}
	blended := compositeOver(fg, bg)
	if math.Abs(blended.r-127.5) > 0.6 {
		t.Errorf("blended red = %v, want about 127.5", blended.r)
	}
	if blended.a != 1 {
		t.Errorf("blended alpha = %v, want 1", blended.a)
	}
	opaque := compositeOver(rgba{r: 10, g: 20, b: 30, a: 1}, bg)
	if opaque.r != 10 || opaque.g != 20 || opaque.b != 30 {
		t.Errorf("opaque colour changed: %v", opaque)
	}
}

func TestHSLConversionRoundTrip(t *testing.T) {
	cases := []rgba{
		{r: 26, g: 23, b: 38, a: 1},
		{r: 236, g: 233, b: 245, a: 1},
		{r: 229, g: 169, b: 59, a: 1},
		{r: 251, g: 247, b: 239, a: 1},
	}
	for _, original := range cases {
		round := hslToRGB(rgbToHSL(original))
		if math.Abs(round.r-original.r) > 1.5 || math.Abs(round.g-original.g) > 1.5 || math.Abs(round.b-original.b) > 1.5 {
			t.Errorf("round trip changed %v to %v", original, round)
		}
	}
}

func TestAlphaStringFormatsTranslucentTokens(t *testing.T) {
	if got := alphaString("#A39CBC", 0.06); got != "rgba(163,156,188,0.06)" {
		t.Errorf("alphaString = %q, want rgba(163,156,188,0.06)", got)
	}
	if got := alphaString("not-a-colour", 0.5); got != "rgba(0,0,0,0.5)" {
		t.Errorf("alphaString on invalid input = %q, want rgba(0,0,0,0.5)", got)
	}
}
