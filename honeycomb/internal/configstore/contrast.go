package configstore

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ContrastRatio computes the WCAG 2.1 contrast ratio of a text colour on a
// surface colour, in the range 1:1 (the same colour) to 21:1 (black on white).
//
// A colour that is not a #rrggbb triple is an error rather than a zero ratio,
// so a guard rail can tell a rejected value from an unreadable one: an
// unreadable pair is refused for the wrong reason, which is the bug this
// function exists to prevent.
func ContrastRatio(foreground, background string) (float64, error) {
	fg, err := parseHexColor(foreground)
	if err != nil {
		return 0, fmt.Errorf("foreground: %v", err)
	}
	bg, err := parseHexColor(background)
	if err != nil {
		return 0, fmt.Errorf("background: %v", err)
	}
	first := relativeLuminance(fg)
	second := relativeLuminance(bg)
	lighter, darker := first, second
	if lighter < darker {
		lighter, darker = darker, lighter
	}
	return (lighter + 0.05) / (darker + 0.05), nil
}

// parseHexColor splits a #rrggbb colour into its three 0..255 channels.
func parseHexColor(value string) ([3]float64, error) {
	var channels [3]float64
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != 7 || !strings.HasPrefix(trimmed, "#") {
		return channels, fmt.Errorf("%q is not a #rrggbb colour", value)
	}
	for i := 0; i < 3; i++ {
		parsed, err := strconv.ParseUint(trimmed[1+i*2:3+i*2], 16, 8)
		if err != nil {
			return channels, fmt.Errorf("%q is not a #rrggbb colour", value)
		}
		channels[i] = float64(parsed)
	}
	return channels, nil
}

// relativeLuminance is the WCAG 2.1 relative luminance of one sRGB colour: the
// channels are linearised from the encoded sRGB values and weighted by the
// luminance coefficients of the standard.
func relativeLuminance(color [3]float64) float64 {
	linearised := func(channel float64) float64 {
		encoded := channel / 255
		if encoded <= 0.03928 {
			return encoded / 12.92
		}
		return math.Pow((encoded+0.055)/1.055, 2.4)
	}
	return 0.2126*linearised(color[0]) + 0.7152*linearised(color[1]) + 0.0722*linearised(color[2])
}
