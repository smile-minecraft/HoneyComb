package theme

import (
	"math"
	"strconv"
	"strings"
)

// rgba holds a colour with 8-bit channels and a 0..1 alpha value.
type rgba struct {
	r float64
	g float64
	b float64
	a float64
}

// hsl holds hue in degrees (0..360) plus 0..1 saturation and lightness.
type hsl struct {
	h float64
	s float64
	l float64
}

// parseColor accepts the colour syntaxes VS Code themes use: #rgb, #rgba,
// #rrggbb, #rrggbbaa, rgb(), rgba() and the literal transparent.
func parseColor(raw string) (rgba, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return rgba{}, false
	}
	lower := strings.ToLower(s)
	if lower == "transparent" {
		return rgba{a: 0}, true
	}
	if strings.HasPrefix(lower, "#") {
		return parseHexColor(lower[1:])
	}
	if strings.HasPrefix(lower, "rgb(") || strings.HasPrefix(lower, "rgba(") {
		open := strings.IndexByte(lower, '(')
		end := strings.LastIndexByte(lower, ')')
		if open < 0 || end < open {
			return rgba{}, false
		}
		parts := strings.Split(lower[open+1:end], ",")
		if len(parts) != 3 && len(parts) != 4 {
			return rgba{}, false
		}
		values := make([]float64, len(parts))
		for i, part := range parts {
			value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
			if err != nil {
				return rgba{}, false
			}
			values[i] = value
		}
		alpha := 1.0
		if len(values) == 4 {
			alpha = values[3]
			if alpha > 1 {
				alpha /= 255
			}
		}
		if alpha < 0 || alpha > 1 {
			return rgba{}, false
		}
		return rgba{
			r: clampByteValue(values[0]),
			g: clampByteValue(values[1]),
			b: clampByteValue(values[2]),
			a: alpha,
		}, true
	}
	return rgba{}, false
}

func parseHexColor(hex string) (rgba, bool) {
	switch len(hex) {
	case 3, 4, 6, 8:
	default:
		return rgba{}, false
	}
	channels := make([]float64, 0, 4)
	if len(hex) == 3 || len(hex) == 4 {
		for i := 0; i < len(hex); i++ {
			value, ok := hexDigit(hex[i])
			if !ok {
				return rgba{}, false
			}
			channels = append(channels, float64(value*17))
		}
	} else {
		for i := 0; i < len(hex); i += 2 {
			high, ok := hexDigit(hex[i])
			if !ok {
				return rgba{}, false
			}
			low, ok := hexDigit(hex[i+1])
			if !ok {
				return rgba{}, false
			}
			channels = append(channels, float64(high*16+low))
		}
	}
	out := rgba{r: channels[0], g: channels[1], b: channels[2], a: 1}
	if len(channels) == 4 {
		out.a = channels[3] / 255
	}
	return out, true
}

func hexDigit(ch byte) (int, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0'), true
	case ch >= 'a' && ch <= 'f':
		return int(ch-'a') + 10, true
	case ch >= 'A' && ch <= 'F':
		return int(ch-'A') + 10, true
	default:
		return 0, false
	}
}

// normalizeColor rewrites any supported colour syntax into the canonical
// #RRGGBB / rgba(r,g,b,a) form used by HoneyComb design tokens.
func normalizeColor(raw string) (string, bool) {
	parsed, ok := parseColor(raw)
	if !ok {
		return "", false
	}
	return formatColor(parsed), true
}

func formatColor(c rgba) string {
	r, g, b := roundByte(c.r), roundByte(c.g), roundByte(c.b)
	if c.a >= 0.999 {
		return "#" + twoDigitHex(r) + twoDigitHex(g) + twoDigitHex(b)
	}
	return "rgba(" + strconv.Itoa(r) + "," + strconv.Itoa(g) + "," + strconv.Itoa(b) + "," + trimFloat(clamp01(c.a)) + ")"
}

func twoDigitHex(value int) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[(value>>4)&0x0F], digits[value&0x0F]})
}

func trimFloat(value float64) string {
	rounded := math.Round(value*1000) / 1000
	if rounded == math.Trunc(rounded) {
		return strconv.FormatInt(int64(rounded), 10)
	}
	text := strconv.FormatFloat(rounded, 'f', 3, 64)
	return strings.TrimRight(strings.TrimRight(text, "0"), ".")
}

func clamp01(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func clampByteValue(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return value
}

func roundByte(value float64) int {
	return int(math.Round(clampByteValue(value)))
}

// compositeOver alpha-blends fg over an opaque bg.
func compositeOver(fg, bg rgba) rgba {
	if fg.a >= 1 {
		return rgba{r: fg.r, g: fg.g, b: fg.b, a: 1}
	}
	alpha := fg.a + bg.a*(1-fg.a)
	if alpha <= 0 {
		return rgba{a: 0}
	}
	blend := func(front, back float64) float64 {
		return (front*fg.a + back*bg.a*(1-fg.a)) / alpha
	}
	return rgba{r: blend(fg.r, bg.r), g: blend(fg.g, bg.g), b: blend(fg.b, bg.b), a: alpha}
}

// relativeLuminance implements the WCAG 2.x relative luminance definition.
func relativeLuminance(c rgba) float64 {
	return 0.2126*linearizeChannel(c.r) + 0.7152*linearizeChannel(c.g) + 0.0722*linearizeChannel(c.b)
}

func linearizeChannel(value float64) float64 {
	scaled := clampByteValue(value) / 255
	if scaled <= 0.03928 {
		return scaled / 12.92
	}
	return math.Pow((scaled+0.055)/1.055, 2.4)
}

// contrastRatio returns the WCAG contrast ratio between two colours.
func contrastRatio(a, b rgba) float64 {
	first, second := relativeLuminance(a), relativeLuminance(b)
	if first < second {
		first, second = second, first
	}
	return (first + 0.05) / (second + 0.05)
}

func rgbToHSL(c rgba) hsl {
	r, g, b := clampByteValue(c.r)/255, clampByteValue(c.g)/255, clampByteValue(c.b)/255
	max := math.Max(r, math.Max(g, b))
	min := math.Min(r, math.Min(g, b))
	out := hsl{l: (max + min) / 2}
	if max == min {
		return out
	}
	delta := max - min
	if out.l > 0.5 {
		out.s = delta / (2 - max - min)
	} else {
		out.s = delta / (max + min)
	}
	switch max {
	case r:
		out.h = (g - b) / delta
		if g < b {
			out.h += 6
		}
	case g:
		out.h = (b-r)/delta + 2
	default:
		out.h = (r-g)/delta + 4
	}
	out.h *= 60
	return out
}

func hslToRGB(c hsl) rgba {
	hue := math.Mod(c.h, 360)
	if hue < 0 {
		hue += 360
	}
	h := hue / 360
	s := clamp01(c.s)
	l := clamp01(c.l)
	if s == 0 {
		return rgba{r: l * 255, g: l * 255, b: l * 255, a: 1}
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	return rgba{
		r: hueToChannel(p, q, h+1.0/3) * 255,
		g: hueToChannel(p, q, h) * 255,
		b: hueToChannel(p, q, h-1.0/3) * 255,
		a: 1,
	}
}

func hueToChannel(p, q, t float64) float64 {
	value := t
	if value < 0 {
		value++
	}
	if value > 1 {
		value--
	}
	switch {
	case value < 1.0/6:
		return p + (q-p)*6*value
	case value < 1.0/2:
		return q
	case value < 2.0/3:
		return p + (q-p)*(2.0/3-value)*6
	default:
		return p
	}
}

// shiftLightness moves a colour along the HSL lightness axis and keeps alpha.
func shiftLightness(c rgba, delta float64) rgba {
	adjusted := rgbToHSL(c)
	adjusted.l = clamp01(adjusted.l + delta)
	out := hslToRGB(adjusted)
	out.a = c.a
	return out
}

func withLightness(c rgba, lightness float64) rgba {
	adjusted := rgbToHSL(c)
	adjusted.l = clamp01(lightness)
	out := hslToRGB(adjusted)
	out.a = c.a
	return out
}

// mixColors interpolates from a to b; weight is the share of b in the result.
func mixColors(a, b rgba, weight float64) rgba {
	t := clamp01(weight)
	return rgba{
		r: a.r + (b.r-a.r)*t,
		g: a.g + (b.g-a.g)*t,
		b: a.b + (b.b-a.b)*t,
		a: a.a + (b.a-a.a)*t,
	}
}

func withAlpha(c rgba, alpha float64) rgba {
	return rgba{r: c.r, g: c.g, b: c.b, a: clamp01(alpha)}
}

func alphaString(color string, alpha float64) string {
	parsed, ok := parseColor(color)
	if !ok {
		parsed = rgba{a: 1}
	}
	return formatColor(withAlpha(parsed, alpha))
}

// pickInk returns black or white, whichever reads better on bg.
func pickInk(bg rgba) rgba {
	black := rgba{a: 1}
	white := rgba{r: 255, g: 255, b: 255, a: 1}
	if contrastRatio(black, bg) >= contrastRatio(white, bg) {
		return black
	}
	return white
}

// enforceContrastAgainst raises the contrast of fg over bg to at least min by
// moving its HSL lightness toward whichever extreme reads better on bg.
func enforceContrastAgainst(fg, bg rgba, min float64) rgba {
	if fg.a < 1 {
		fg = compositeOver(fg, bg)
	}
	if contrastRatio(fg, bg) >= min {
		return fg
	}
	black := rgba{a: 1}
	white := rgba{r: 255, g: 255, b: 255, a: 1}
	target := white
	if contrastRatio(black, bg) > contrastRatio(white, bg) {
		target = black
	}
	start := rgbToHSL(fg).l
	targetLightness := rgbToHSL(target).l
	const steps = 100
	for i := 1; i <= steps; i++ {
		ratio := float64(i) / steps
		candidate := withLightness(fg, start+(targetLightness-start)*ratio)
		candidate.a = 1
		if contrastRatio(candidate, bg) >= min {
			return candidate
		}
	}
	return target
}

// enforceContrastLadder keeps a foreground readable on every supplied surface.
func enforceContrastLadder(fg string, min float64, surfaces []rgba) string {
	parsed, ok := parseColor(fg)
	if !ok {
		return fg
	}
	for _, surface := range surfaces {
		parsed = enforceContrastAgainst(parsed, surface, min)
	}
	return formatColor(parsed)
}
