package assets

import (
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAvatarSVGsParseCleanlyAndHaveNoEmoji(t *testing.T) {
	seen := make(map[string]MascotKind)
	for _, kind := range ListMascotKinds() {
		raw := AvatarSVG(kind)
		if err := ValidateZeroEmojiIn("avatar", raw); err != nil {
			t.Fatalf("avatar %s has emoji: %v", kind, err)
		}
		parsed, err := ui.ParseSVG(raw)
		if err != nil {
			t.Fatalf("ui.ParseSVG(avatar %s) failed: %v", kind, err)
		}
		if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
			t.Fatalf("avatar %s needs SVG features MyGo leaves out: %v", kind, unsupported)
		}
		if w, h := parsed.Size(); w != 120 || h != 120 {
			t.Fatalf("avatar %s is %vx%v, want a square 120x120 plate", kind, w, h)
		}
		if previous, duplicate := seen[string(raw)]; duplicate {
			t.Fatalf("avatar %s paints the same art as %s", kind, previous)
		}
		seen[string(raw)] = kind
	}
}

// TestAvatarArtKeepsTheGrokBotCharacter proves every family keeps the parts of
// the style: a full-bleed circular plate the girl peeks out of, a white frilled
// headdress with a bow, two simple oval eyes with their highlights, soft blush
// and the small smile.
func TestAvatarArtKeepsTheGrokBotCharacter(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		svg := string(AvatarSVG(kind))
		for _, want := range []string{
			`<clipPath id="av-plate"><circle cx="60" cy="60" r="60"/></clipPath>`,
			`clip-path="url(#av-plate)"`,
			`<linearGradient id="av-bg"`,
			`<radialGradient id="av-glow"`,
			`<ellipse cx="47" cy="82" rx="6.2" ry="7.6"`,
			`<ellipse cx="73" cy="82" rx="6.2" ry="7.6"`,
			`<ellipse cx="45" cy="79" rx="2.3" ry="2.9"`,
			`<ellipse cx="39.5" cy="92" rx="6.2" ry="3.4"`,
			`d="M57 95.5 Q60 99 63 95.5"`,
			`d="M28 70 C 30 48 44 34 60 34 C 76 34 90 48 92 70`,
		} {
			if !strings.Contains(svg, want) {
				t.Errorf("avatar %s is missing %q", kind, want)
			}
		}
		pal := avatarPaletteFor(kind)
		if got := strings.Count(svg, `fill="`+pal.headdress+`"`); got != 9 {
			t.Errorf("avatar %s paints %d white headdress parts, want 7 frills, the band and the collar", kind, got)
		}
		if !strings.Contains(svg, `fill="`+pal.bow+`"`) {
			t.Errorf("avatar %s paints no bow", kind)
		}
		if !strings.Contains(svg, `fill="`+pal.blush+`" opacity=".55"`) {
			t.Errorf("avatar %s paints no blush", kind)
		}
	}
}

// TestAvatarPalettesAreDarkWithLightHair proves the plate is a dark background
// with a light AI girl on it, for every family.
func TestAvatarPalettesAreDarkWithLightHair(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		pal := avatarPaletteFor(kind)
		if pal.kind != kind {
			t.Errorf("palette of %s reports %s", kind, pal.kind)
		}
		for label, hex := range map[string]string{
			"plate top":    pal.plateTop,
			"plate bottom": pal.plateBottom,
		} {
			if luma := hexLuma(t, hex); luma > 90 {
				t.Errorf("avatar %s %s %s is luma %.0f, want a dark plate", kind, label, hex, luma)
			}
		}
		if luma := hexLuma(t, pal.hairTop); luma < 150 {
			t.Errorf("avatar %s hair %s is luma %.0f, too dark against the plate", kind, pal.hairTop, luma)
		}
		if luma := hexLuma(t, pal.headdress); luma < 200 {
			t.Errorf("avatar %s headdress %s is luma %.0f, want white", kind, pal.headdress, luma)
		}
		if pal.plateTop == pal.plateBottom {
			t.Errorf("avatar %s plate is a flat fill, want a smooth gradient", kind)
		}
	}
}

// hexLuma returns the perceived brightness of one #RRGGBB colour.
func hexLuma(t *testing.T, hex string) float64 {
	t.Helper()
	if len(hex) != 7 || hex[0] != '#' {
		t.Fatalf("colour %q is not #RRGGBB", hex)
	}
	value, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		t.Fatalf("colour %q is not hex: %v", hex, err)
	}
	r := float64((value >> 16) & 0xFF)
	g := float64((value >> 8) & 0xFF)
	b := float64(value & 0xFF)
	return 0.299*r + 0.587*g + 0.114*b
}
