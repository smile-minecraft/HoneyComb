package studioparts

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
)

// ParseColor reads the colour notations VS Code themes and the HoneyComb
// presets use: #rgb, #rgba, #rrggbb, #rrggbbaa and rgb()/rgba() with 0..255
// channels and a 0..1 alpha.
func ParseColor(raw string) (s.Color, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return s.Color{}, false
	}
	if strings.HasPrefix(value, "#") {
		c, err := s.ParseHex(value)
		if err != nil {
			return s.Color{}, false
		}
		return c, true
	}
	lower := strings.ToLower(value)
	var body string
	switch {
	case strings.HasPrefix(lower, "rgba(") && strings.HasSuffix(lower, ")"):
		body = lower[len("rgba(") : len(lower)-1]
	case strings.HasPrefix(lower, "rgb(") && strings.HasSuffix(lower, ")"):
		body = lower[len("rgb(") : len(lower)-1]
	default:
		return s.Color{}, false
	}
	parts := strings.Split(body, ",")
	if len(parts) != 3 && len(parts) != 4 {
		return s.Color{}, false
	}
	var channels [3]uint8
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 255 {
			return s.Color{}, false
		}
		channels[i] = uint8(math.Round(v))
	}
	alpha := 1.0
	if len(parts) == 4 {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 1 {
			return s.Color{}, false
		}
		alpha = v
	}
	return s.RGBA(channels[0], channels[1], channels[2], float32(alpha)), true
}

// AccentHex renders a colour the way the accent field shows it: an upper case
// #RRGGBB, without the alpha, because the field takes an opaque accent only.
func AccentHex(c s.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// ReadableOn is black or white, whichever is easier to read on a colour.
func ReadableOn(c s.Color) s.Color {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	// Black and white contrast equally with a luminance of about 0.18.
	if 0.2126*linear(c.R)+0.7152*linear(c.G)+0.0722*linear(c.B) > 0.179 {
		return s.RGB(0x14, 0x10, 0x08)
	}
	return s.RGB(0xff, 0xff, 0xff)
}
