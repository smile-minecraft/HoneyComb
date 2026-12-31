package assets

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestCompanionPortraitsParseCleanlyAndHaveNoEmoji proves every model family
// hands the window a Q-style headshot the renderer can actually paint: a
// square 116x116 drawing that parses, needs no SVG feature MyGo leaves out,
// carries no emoji, and paints one distinct character per family.
func TestCompanionPortraitsParseCleanlyAndHaveNoEmoji(t *testing.T) {
	seen := make(map[string]MascotKind)
	for _, kind := range ListMascotKinds() {
		raw := CompanionSVG(kind)
		if err := ValidateZeroEmojiIn("companion portrait", raw); err != nil {
			t.Fatalf("companion portrait %s has emoji: %v", kind, err)
		}
		parsed, err := ui.ParseSVG(raw)
		if err != nil {
			t.Fatalf("ui.ParseSVG(companion portrait %s) failed: %v", kind, err)
		}
		if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
			t.Fatalf("companion portrait %s needs SVG features MyGo leaves out: %v", kind, unsupported)
		}
		if w, h := parsed.Size(); w != 116 || h != 116 {
			t.Fatalf("companion portrait %s is %vx%v, want a square 116x116 headshot", kind, w, h)
		}
		if previous, duplicate := seen[string(raw)]; duplicate {
			t.Fatalf("companion portrait %s paints the same art as %s", kind, previous)
		}
		seen[string(raw)] = kind
		if !bytes.Equal(CompanionSVG(kind), raw) {
			t.Fatalf("companion portrait %s paints different art on every call", kind)
		}
	}
	if got := len(seen); got != len(ListMascotKinds()) {
		t.Fatalf("painted %d distinct portraits, want %d", got, len(ListMascotKinds()))
	}
}

// TestCompanionPortraitArtKeepsTheChibiCharacter proves every family paints the
// Q-style character the hive already shows: one light face, two capsule eyes in
// the family's own eye colour, the paired blush, the family's hair gradient, its
// outfit, bow and trim, and the maid headdress on the families that wear it.
func TestCompanionPortraitArtKeepsTheChibiCharacter(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		svg := string(CompanionSVG(kind))
		pal := paletteForMascot(kind)
		for _, want := range []string{
			"<linearGradient id=\"hr\"",
			"stop-color=\"" + pal.hairTop + "\"",
			"stop-color=\"" + pal.hairBottom + "\"",
			"fill=\"url(#hr)\"",
			"fill=\"#FFF6EF\"",
			"fill=\"#FFD3CF\" fill-opacity=\".72\"",
			"fill=\"" + pal.outfitMain + "\"",
			"fill=\"" + pal.bowColor + "\"",
			"fill=\"" + pal.accent + "\"",
			"fill=\"" + pal.hairDark + "\"",
		} {
			if !strings.Contains(svg, want) {
				t.Errorf("companion portrait %s is missing %q", kind, want)
			}
		}
		if got := strings.Count(svg, "width=\"7\" height=\"19\" rx=\"3.5\" fill=\""+pal.eyeMain+"\""); got != 2 {
			t.Errorf("companion portrait %s paints %d capsule eyes in %s, want the paired eyes", kind, got, pal.eyeMain)
		}
		if got := strings.Count(svg, "fill=\"#FFD3CF\" fill-opacity=\".72\""); got != 2 {
			t.Errorf("companion portrait %s paints %d blush cheeks, want the pair", kind, got)
		}
		band := "<path fill=\"" + pal.hairSheen + "\" d=\"M-43 -8"
		if got := strings.Contains(svg, band); got != pal.hasHeadband {
			t.Errorf("companion portrait %s headdress = %v, want %v", kind, got, pal.hasHeadband)
		}
	}
}

// TestCompanionPortraitLeavesTheCanvasTransparent proves the headshot is a cut
// out character and not the old full-bleed plate: the root paints no fill of
// its own, no shape spans the canvas, and the only rectangles are the two eyes,
// so everything outside the character stays transparent for the surface behind
// the avatar to show through.
func TestCompanionPortraitLeavesTheCanvasTransparent(t *testing.T) {
	const root = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 116 116\">"
	for _, kind := range ListMascotKinds() {
		svg := string(CompanionSVG(kind))
		if !strings.HasPrefix(svg, root) {
			t.Errorf("companion portrait %s does not open on a bare %s", kind, root)
		}
		if !strings.HasSuffix(svg, "</g></svg>") {
			t.Errorf("companion portrait %s paints something outside the character group", kind)
		}
		for _, spans := range []string{"width=\"116\"", "height=\"116\"", "r=\"58\"", "clipPath", "M0 0", "currentColor"} {
			if strings.Contains(svg, spans) {
				t.Errorf("companion portrait %s carries %q, which would cover the canvas", kind, spans)
			}
		}
		if got := strings.Count(svg, "<rect"); got != 2 {
			t.Errorf("companion portrait %s paints %d rectangles, want the two eye capsules alone", kind, got)
		}
	}
}

// TestCompanionPortraitUnknownFamilyFallsBackToDefault proves a family the
// window does not know paints the HoneyComb / Grok Bot character, while every
// family it does know keeps its own drawing.
func TestCompanionPortraitUnknownFamilyFallsBackToDefault(t *testing.T) {
	def := CompanionSVG(MascotDefault)
	if len(def) == 0 {
		t.Fatal("the default companion portrait is empty")
	}
	for _, kind := range []MascotKind{"", "no-such-family", MascotKind("MascotOpenAI"), MascotKind("OPENAI"), MascotKind("gemini-2")} {
		if got := CompanionSVG(kind); !bytes.Equal(got, def) {
			t.Errorf("CompanionSVG(%q) does not fall back to the %s portrait", kind, MascotDefault)
		}
	}
	for _, kind := range ListMascotKinds() {
		if kind == MascotDefault {
			continue
		}
		if bytes.Equal(CompanionSVG(kind), def) {
			t.Errorf("companion portrait %s falls back to the default art", kind)
		}
	}
}
