package assets

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Tray icon geometry. The menu bar renders a template image at 16 logical
// points, so the default bitmap is the 32 px Retina rendering; the range keeps
// smaller and larger renderings available without letting a caller ask for a
// blank or absurdly large icon.
const (
	// MinTrayIconSize and MaxTrayIconSize bound the generated bitmap.
	MinTrayIconSize = 16
	MaxTrayIconSize = 128
	// DefaultTrayIconSize is the 32 px Retina rendering of a 16 pt template
	// icon.
	DefaultTrayIconSize = 32
)

// WorkBee view box, identical to the one svg/workbee-worker.svg is authored in:
// the character occupies x 172..852 and y 173..853.
const (
	workBeeOriginX = 172.0
	workBeeOriginY = 173.0
	workBeeExtent  = 680.0
)

// WorkBee character geometry, transcribed from svg/workbee-worker.svg so the
// tray icon and the vector artwork stay one silhouette. The body is the rounded
// amber block, the two stripes are the dark bands crossing it, the wings are
// the two lobes above it, the legs are the four dark ellipses below it and the
// stinger is the triangle on the right.
const (
	workBeeBodyCenterX = 486.0
	workBeeBodyCenterY = 552.0
	workBeeBodyRadiusX = 268.0
	workBeeBodyRadiusY = 226.0

	// Curved stripe arcs transcribed from svg/workbee-worker.svg: each dark
	// stripe is the crescent inside the outer ellipse and outside the inner
	// ellipse, placing the bands at x~537..595 and x~654..709 near y=552.
	workBeeStripeAOuterX  = 360.0
	workBeeStripeAOuterY  = 550.4
	workBeeStripeAOuterRX = 234.8
	workBeeStripeAOuterRY = 289.6
	workBeeStripeAInnerX  = 339.5
	workBeeStripeAInnerY  = 550.9
	workBeeStripeAInnerRX = 197.8
	workBeeStripeAInnerRY = 257.1

	workBeeStripeBOuterX  = 489.0
	workBeeStripeBOuterY  = 549.8
	workBeeStripeBOuterRX = 219.8
	workBeeStripeBOuterRY = 290.8
	workBeeStripeBInnerX  = 453.4
	workBeeStripeBInnerY  = 549.4
	workBeeStripeBInnerRX = 200.8
	workBeeStripeBInnerRY = 276.5

	workBeeWingACenterX = 519.0
	workBeeWingACenterY = 282.0
	workBeeWingARadiusX = 67.0
	workBeeWingARadiusY = 51.5
	workBeeWingAAngle   = 52.0

	workBeeWingBCenterX = 612.5
	workBeeWingBCenterY = 288.75
	workBeeWingBRadiusX = 81.5
	workBeeWingBRadiusY = 67.25

	workBeeStingerBaseX   = 748.0
	workBeeStingerTopY    = 522.0
	workBeeStingerBottomY = 580.0
	workBeeStingerTipX    = 814.0
	workBeeStingerTipY    = 551.0

	// workBeeBodyMoat and workBeeWingMoat are the transparent separations a
	// 16 pt template icon needs: below that scale a solid wing blob and a solid
	// body blob would fuse into one unreadable shape.
	workBeeBodyMoat = 30.0
	workBeeWingMoat = 24.0
)

// trayIconSamples is the supersampling grid per pixel. A 4x4 grid keeps the
// 16 pt menu bar icon crisp while the whole bitmap still renders in well under
// a millisecond.
const trayIconSamples = 4

// workBeeLeg is one of the four legs below the body.
type workBeeLeg struct {
	centerX float64
	centerY float64
	radiusX float64
	radiusY float64
	angle   float64
}

// workBeeLegs are the four leg ellipses of the character.
var workBeeLegs = [...]workBeeLeg{
	{centerX: 352.8, centerY: 767.4, radiusX: 19.4, radiusY: 29.3, angle: -14.1},
	{centerX: 408.3, centerY: 783.7, radiusX: 19.0, radiusY: 27.2, angle: -16.0},
	{centerX: 583.6, centerY: 779.2, radiusX: 18.4, radiusY: 23.3, angle: -31.2},
	{centerX: 636.1, centerY: 764.1, radiusX: 19.4, radiusY: 28.0, angle: -26.3},
}

// WorkBeeTrayIconPNG renders the WorkBee silhouette as a monochrome black
// template PNG on a transparent background for the menu bar. macOS recolours a
// template image from its alpha channel, so the icon carries no colour of its
// own and reads correctly on both the dark and the light menu bar.
//
// The size is the edge length in pixels; DefaultTrayIconSize is the 16 pt
// Retina rendering.
func WorkBeeTrayIconPNG(size int) ([]byte, error) {
	if size < MinTrayIconSize || size > MaxTrayIconSize {
		return nil, fmt.Errorf("assets: tray icon size %d must be between %d and %d", size, MinTrayIconSize, MaxTrayIconSize)
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	unitPerPixel := workBeeExtent / float64(size)
	step := 1.0 / float64(trayIconSamples)
	total := float64(trayIconSamples * trayIconSamples)
	for row := 0; row < size; row++ {
		for column := 0; column < size; column++ {
			covered := 0.0
			for sampleY := 0; sampleY < trayIconSamples; sampleY++ {
				for sampleX := 0; sampleX < trayIconSamples; sampleX++ {
					x := workBeeOriginX + (float64(column)+(float64(sampleX)+0.5)*step)*unitPerPixel
					y := workBeeOriginY + (float64(row)+(float64(sampleY)+0.5)*step)*unitPerPixel
					if workBeeCovered(x, y) {
						covered++
					}
				}
			}
			if covered == 0 {
				continue
			}
			alpha := uint8(math.Round(covered / total * 255))
			if alpha == 0 {
				continue
			}
			img.SetNRGBA(column, row, color.NRGBA{A: alpha})
		}
	}
	var buffer bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&buffer, img); err != nil {
		return nil, fmt.Errorf("assets: encode tray icon: %w", err)
	}
	return buffer.Bytes(), nil
}

// workBeeCovered reports whether a point of the view box belongs to the WorkBee
// silhouette: the striped body, the legs, the stinger and the two wing lobes
// separated from the body by a transparent moat.
func workBeeCovered(x, y float64) bool {
	if workBeeBody(x, y, 0) {
		return !workBeeStripe(x, y)
	}
	if workBeeStinger(x, y) {
		return true
	}
	for _, leg := range workBeeLegs {
		if rotatedEllipseContains(x, y, leg.centerX, leg.centerY, leg.radiusX, leg.radiusY, leg.angle) {
			return true
		}
	}
	if workBeeBody(x, y, workBeeBodyMoat) {
		return false
	}
	if workBeeWingA(x, y, 0) && !workBeeWingB(x, y, workBeeWingMoat) {
		return true
	}
	return workBeeWingB(x, y, 0) && !workBeeWingA(x, y, workBeeWingMoat)
}

// workBeeBody reports whether a point falls inside the body, grown by margin
// units when a moat is requested.
func workBeeBody(x, y, margin float64) bool {
	return ellipseContains(x, y, workBeeBodyCenterX, workBeeBodyCenterY, workBeeBodyRadiusX+margin, workBeeBodyRadiusY+margin)
}

// workBeeStripe reports whether the point sits on one of the two curved dark
// body bands from svg/workbee-worker.svg, which become transparent cut outs in
// the template icon.
func workBeeStripe(x, y float64) bool {
	inStripeA := ellipseContains(x, y, workBeeStripeAOuterX, workBeeStripeAOuterY, workBeeStripeAOuterRX, workBeeStripeAOuterRY) &&
		!ellipseContains(x, y, workBeeStripeAInnerX, workBeeStripeAInnerY, workBeeStripeAInnerRX, workBeeStripeAInnerRY)
	if inStripeA {
		return true
	}
	return ellipseContains(x, y, workBeeStripeBOuterX, workBeeStripeBOuterY, workBeeStripeBOuterRX, workBeeStripeBOuterRY) &&
		!ellipseContains(x, y, workBeeStripeBInnerX, workBeeStripeBInnerY, workBeeStripeBInnerRX, workBeeStripeBInnerRY)
}

// workBeeWingA reports whether a point falls inside the left wing, grown by
// margin units.
func workBeeWingA(x, y, margin float64) bool {
	return rotatedEllipseContains(x, y, workBeeWingACenterX, workBeeWingACenterY,
		workBeeWingARadiusX+margin, workBeeWingARadiusY+margin, workBeeWingAAngle)
}

// workBeeWingB reports whether a point falls inside the right wing, grown by
// margin units.
func workBeeWingB(x, y, margin float64) bool {
	return rotatedEllipseContains(x, y, workBeeWingBCenterX, workBeeWingBCenterY,
		workBeeWingBRadiusX+margin, workBeeWingBRadiusY+margin, 0)
}

// workBeeStinger reports whether a point falls inside the triangle on the right
// of the body.
func workBeeStinger(x, y float64) bool {
	return triangleContains(x, y,
		workBeeStingerBaseX, workBeeStingerTopY,
		workBeeStingerTipX, workBeeStingerTipY,
		workBeeStingerBaseX, workBeeStingerBottomY)
}

// ellipseContains reports whether a point falls inside an axis aligned ellipse.
func ellipseContains(x, y, centerX, centerY, radiusX, radiusY float64) bool {
	if radiusX <= 0 || radiusY <= 0 {
		return false
	}
	dx := (x - centerX) / radiusX
	dy := (y - centerY) / radiusY
	return dx*dx+dy*dy <= 1
}

// rotatedEllipseContains reports whether a point falls inside an ellipse
// rotated clockwise by angle degrees.
func rotatedEllipseContains(x, y, centerX, centerY, radiusX, radiusY, angle float64) bool {
	localX, localY := rotatePoint(x-centerX, y-centerY, -angle)
	return ellipseContains(localX, localY, 0, 0, radiusX, radiusY)
}

// rotatePoint rotates a point around the origin by degrees, matching the SVG
// rotate() transform which turns clockwise in screen coordinates.
func rotatePoint(x, y, degrees float64) (float64, float64) {
	if degrees == 0 {
		return x, y
	}
	radians := degrees * math.Pi / 180
	cosine := math.Cos(radians)
	sine := math.Sin(radians)
	return x*cosine - y*sine, x*sine + y*cosine
}

// triangleContains reports whether a point falls inside a triangle, using a
// half plane test that also accepts points on an edge.
func triangleContains(x, y, ax, ay, bx, by, cx, cy float64) bool {
	d1 := (x-bx)*(ay-by) - (ax-bx)*(y-by)
	d2 := (x-cx)*(by-cy) - (bx-cx)*(y-cy)
	d3 := (x-ax)*(cy-ay) - (cx-ax)*(y-ay)
	hasNegative := d1 < 0 || d2 < 0 || d3 < 0
	hasPositive := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNegative && hasPositive)
}
