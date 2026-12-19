package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

// decodeTrayIcon encodes an icon and decodes it back into an image.
func decodeTrayIcon(t *testing.T, size int) image.Image {
	t.Helper()
	data, err := WorkBeeTrayIconPNG(size)
	if err != nil {
		t.Fatalf("WorkBeeTrayIconPNG(%d) failed: %v", size, err)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the tray icon is not a valid PNG: %v", err)
	}
	return decoded
}

// trayIconPixelStats counts the opaque, transparent and anti-aliased pixels of
// an icon and reports whether every visible pixel is pure black.
func trayIconPixelStats(t *testing.T, img image.Image) (opaque, transparent, blended int, colorLeak bool) {
	t.Helper()
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			switch {
			case a == 0:
				transparent++
				continue
			case a == 0xFFFF:
				opaque++
			default:
				blended++
			}
			if r != 0 || g != 0 || b != 0 {
				colorLeak = true
			}
		}
	}
	return opaque, transparent, blended, colorLeak
}

func TestWorkBeeTrayIconPNGDefaultsToTheRetinaMenuBarSize(t *testing.T) {
	if DefaultTrayIconSize != 32 {
		t.Fatalf("DefaultTrayIconSize = %d, want 32 for a 16 pt Retina menu bar icon", DefaultTrayIconSize)
	}
	img := decodeTrayIcon(t, DefaultTrayIconSize)
	bounds := img.Bounds()
	if bounds.Dx() != DefaultTrayIconSize || bounds.Dy() != DefaultTrayIconSize {
		t.Fatalf("icon bounds = %dx%d, want %dx%d", bounds.Dx(), bounds.Dy(), DefaultTrayIconSize, DefaultTrayIconSize)
	}
	opaque, transparent, blended, colorLeak := trayIconPixelStats(t, img)
	if opaque == 0 {
		t.Fatal("the tray icon has no opaque pixel, so the menu bar would show nothing")
	}
	if transparent == 0 {
		t.Fatal("the tray icon has no transparent pixel, so the menu bar would show a black square")
	}
	if blended == 0 {
		t.Fatal("the tray icon has no anti-aliased pixel, so the silhouette would be jagged")
	}
	total := bounds.Dx() * bounds.Dy()
	if opaque < total/5 {
		t.Fatalf("the glyph covers %d of %d opaque pixels, which is too thin for a menu bar icon", opaque, total)
	}
	if coverage := opaque + blended; coverage > total*3/4 {
		t.Fatalf("the glyph covers %d of %d pixels, so the icon would read as a filled square", coverage, total)
	}
	if colorLeak {
		t.Fatal("a template icon must be pure black with an alpha channel")
	}
	if got := color.NRGBAModel.Convert(img.At(DefaultTrayIconSize/2, DefaultTrayIconSize/2)).(color.NRGBA); got.A == 0 {
		t.Fatalf("the centre of the WorkBee body must be covered, got %+v", got)
	}
}

func TestWorkBeeTrayIconPNGCoversEverySupportedSize(t *testing.T) {
	for _, size := range []int{MinTrayIconSize, 24, DefaultTrayIconSize, 64, MaxTrayIconSize} {
		img := decodeTrayIcon(t, size)
		if bounds := img.Bounds(); bounds.Dx() != size || bounds.Dy() != size {
			t.Fatalf("size %d produced bounds %dx%d", size, bounds.Dx(), bounds.Dy())
		}
		opaque, transparent, _, colorLeak := trayIconPixelStats(t, img)
		if opaque == 0 || transparent == 0 {
			t.Fatalf("size %d must mix opaque and transparent pixels, got %d and %d", size, opaque, transparent)
		}
		if colorLeak {
			t.Fatalf("size %d leaked colour into a template icon", size)
		}
	}
}

func TestWorkBeeTrayIconPNGRejectsOutOfRangeSizes(t *testing.T) {
	for _, size := range []int{-1, 0, MinTrayIconSize - 1, MaxTrayIconSize + 1, 4096} {
		if _, err := WorkBeeTrayIconPNG(size); err == nil {
			t.Fatalf("WorkBeeTrayIconPNG(%d) must fail", size)
		}
	}
}

func TestTrayIconSourceIsFreeOfEmoji(t *testing.T) {
	source, err := os.ReadFile("tray.go")
	if err != nil {
		t.Fatalf("read tray.go: %v", err)
	}
	if err := ValidateZeroEmojiIn("tray.go", source); err != nil {
		t.Fatalf("tray.go must stay free of system emoji: %v", err)
	}
	if err := ValidateZeroEmoji(); err != nil {
		t.Fatalf("embedded assets must stay free of system emoji: %v", err)
	}
	data, err := WorkBeeTrayIconPNG(DefaultTrayIconSize)
	if err != nil {
		t.Fatalf("WorkBeeTrayIconPNG failed: %v", err)
	}
	if err := ValidateZeroEmojiIn("tray icon", data); err != nil {
		t.Fatalf("the generated tray icon must stay free of system emoji: %v", err)
	}
}
