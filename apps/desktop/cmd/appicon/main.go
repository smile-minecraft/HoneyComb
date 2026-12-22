// Command appicon draws the app icon of HoneyComb Studio: the WorkBee logo on
// the plum of the default theme, in the shape of a macOS icon. Run it again
// after the logo changed:
//
//	go run ./cmd/appicon cmd/honeycomb-studio/resources/icon.png
package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

// The grid of macOS icons: a rounded square of 824 points on a canvas of 1024.
const (
	canvas = 1024
	tile   = 824
	corner = 185
	logo   = 640
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: appicon <file.png>")
		os.Exit(2)
	}
	if err := draw(os.Args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "appicon: %v\n", err)
		os.Exit(1)
	}
}

// plum is the background of the logo, light enough for its dark outline.
var plum = ui.LinearGradient{From: s.Hex("#9C86DB"), To: s.Hex("#5A4696"), Angle: 180, Oklab: true}

func draw(path string) error {
	svg, err := assets.WorkBeeSVG(assets.WorkBeeWorker)
	if err != nil {
		return err
	}
	bee := ui.MustParseSVG(svg)
	on := func(backdrop s.Color) image.Image {
		return ui.Render(func() {
			ui.Row().Style(s.Width(canvas), s.Height(canvas), s.Align(s.Center), s.Justify(s.Center), s.Background(backdrop)).Children(func() {
				ui.Row().Style(
					s.Width(tile), s.Height(tile), s.Radius(corner), s.Align(s.Center), s.Justify(s.Center),
					ui.GradientFill(plum), s.Shadow(s.BoxShadow{Y: 12, Blur: 28, Color: s.RGBA(0, 0, 0, 0.3)}),
				).Children(func() {
					ui.Image(bee).Style(s.Width(logo), s.Height(logo))
				})
			})
		}, canvas, canvas, 1)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(file, cutOut(on(s.Hex("#000000")), on(s.Hex("#FFFFFF")))), file.Close())
}

// cutOut finds the transparency of a picture that was drawn on black and on
// white: a frame of the window is always opaque.
func cutOut(black, white image.Image) image.Image {
	out := image.NewNRGBA(black.Bounds())
	for y := out.Rect.Min.Y; y < out.Rect.Max.Y; y++ {
		for x := out.Rect.Min.X; x < out.Rect.Max.X; x++ {
			dark := color.NRGBAModel.Convert(black.At(x, y)).(color.NRGBA)
			light := color.NRGBAModel.Convert(white.At(x, y)).(color.NRGBA)
			alpha := 255 - max(0, int(light.G)-int(dark.G))
			if alpha == 0 {
				continue
			}
			full := func(c uint8) uint8 { return uint8(min(255, (int(c)*255+alpha/2)/alpha)) }
			out.SetNRGBA(x, y, color.NRGBA{R: full(dark.R), G: full(dark.G), B: full(dark.B), A: uint8(alpha)})
		}
	}
	return out
}
