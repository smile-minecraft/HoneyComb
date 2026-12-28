package assets

import "strings"

// CompanionSVG crops the same idle character used in the hive to a headshot.
//
//go:generate go run generate_portraits.go
func CompanionSVG(kind MascotKind) []byte {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 116 116">`)
	pal := paletteForMascot(kind)
	b.WriteString(`<defs>`)
	hairGradient(&b, pal)
	b.WriteString(`</defs>`)
	renderChibiCharacter(&b, pal, ActionIdle, 58, 63, 0, false)
	b.WriteString(`</svg>`)
	return []byte(b.String())
}
