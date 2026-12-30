package assets

import (
	"fmt"
	"strings"
)

// avatarMouthInk is the one warm dark the tiny smile is drawn in, on the skin
// of every family.
const avatarMouthInk = "#8A5B60"

// avatarPalette holds the flat colours one model family paints its chat avatar
// with: the dark plate the AI girl peeks out of, her hair, the white frilled
// maid headdress and the small accents that keep her readable at 36 DIP.
type avatarPalette struct {
	kind           MascotKind
	plateTop       string
	plateBottom    string
	glow           string
	sparkle        string
	hairTop        string
	hairBottom     string
	hairDark       string
	hairSheen      string
	eye            string
	eyeShine       string
	skin           string
	skinShade      string
	blush          string
	headdress      string
	headdressShade string
	bow            string
	bowShade       string
	outfit         string
	accent         string
}

// avatarPaletteFor returns the palette of one model family, with the default
// HoneyComb / Grok Bot colours for every model the window does not know.
func avatarPaletteFor(kind MascotKind) avatarPalette {
	const (
		eyeShine  = "#FFFFFF"
		skin      = "#FFE3D0"
		skinShade = "#F2BFA6"
		blush     = "#FF8FA2"
	)
	switch kind {
	case MascotGemini:
		return avatarPalette{
			kind:           MascotGemini,
			plateTop:       "#0B1024",
			plateBottom:    "#182046",
			glow:           "#6E8BFF",
			sparkle:        "#A9BEFF",
			hairTop:        "#8E9BEE",
			hairBottom:     "#5560D6",
			hairDark:       "#343C93",
			hairSheen:      "#C9D3FF",
			eye:            "#2E3AA8",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F5F7FF",
			headdressShade: "#BFC9F0",
			bow:            "#8FA0FF",
			bowShade:       "#6A7BE0",
			outfit:         "#1D2452",
			accent:         "#7C9BFF",
		}
	case MascotClaude:
		return avatarPalette{
			kind:           MascotClaude,
			plateTop:       "#1B1110",
			plateBottom:    "#2C1A16",
			glow:           "#E08A63",
			sparkle:        "#F2B48C",
			hairTop:        "#D08A63",
			hairBottom:     "#A85838",
			hairDark:       "#7A3B26",
			hairSheen:      "#F3C6A8",
			eye:            "#7A3A28",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#FFF7F2",
			headdressShade: "#E6C8B6",
			bow:            "#E68B6E",
			bowShade:       "#C06C52",
			outfit:         "#3A211B",
			accent:         "#E88C6A",
		}
	case MascotOpenAI:
		return avatarPalette{
			kind:           MascotOpenAI,
			plateTop:       "#08181A",
			plateBottom:    "#102A2B",
			glow:           "#4FD1B5",
			sparkle:        "#9BF0DC",
			hairTop:        "#7BC9B4",
			hairBottom:     "#3F9484",
			hairDark:       "#2A6B5E",
			hairSheen:      "#BEEBE0",
			eye:            "#1B6152",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F2FFFC",
			headdressShade: "#B4DED2",
			bow:            "#58C4AC",
			bowShade:       "#3A9C88",
			outfit:         "#0F2E2C",
			accent:         "#5FD8BE",
		}
	case MascotDeepSeek:
		return avatarPalette{
			kind:           MascotDeepSeek,
			plateTop:       "#08101F",
			plateBottom:    "#132040",
			glow:           "#4C7DFF",
			sparkle:        "#9DBBFF",
			hairTop:        "#7E9BEF",
			hairBottom:     "#4360C4",
			hairDark:       "#2B3F86",
			hairSheen:      "#C4D4FF",
			eye:            "#254C9E",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F4F8FF",
			headdressShade: "#B9C9E8",
			bow:            "#6C9BFF",
			bowShade:       "#4A75DB",
			outfit:         "#12214A",
			accent:         "#6B95FF",
		}
	case MascotQwen:
		return avatarPalette{
			kind:           MascotQwen,
			plateTop:       "#130E22",
			plateBottom:    "#241A3C",
			glow:           "#A277FF",
			sparkle:        "#D0B6FF",
			hairTop:        "#A87FE8",
			hairBottom:     "#6B44C0",
			hairDark:       "#472C86",
			hairSheen:      "#D8C4FF",
			eye:            "#5B3AA0",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F8F5FF",
			headdressShade: "#C9BEE6",
			bow:            "#B78CFF",
			bowShade:       "#8F63DB",
			outfit:         "#221640",
			accent:         "#B48CFF",
		}
	case MascotGLM:
		return avatarPalette{
			kind:           MascotGLM,
			plateTop:       "#07131F",
			plateBottom:    "#112438",
			glow:           "#3FA9F5",
			sparkle:        "#9BD8FF",
			hairTop:        "#74AEE0",
			hairBottom:     "#3B79B8",
			hairDark:       "#28517D",
			hairSheen:      "#C2E2FF",
			eye:            "#1C5A8E",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F2FAFF",
			headdressShade: "#B6D2E8",
			bow:            "#7CC4F7",
			bowShade:       "#4E9CD4",
			outfit:         "#0E2338",
			accent:         "#54B6F7",
		}
	case MascotKimi:
		return avatarPalette{
			kind:           MascotKimi,
			plateTop:       "#0A0E1E",
			plateBottom:    "#181F3E",
			glow:           "#8FB2FF",
			sparkle:        "#C6D8FF",
			hairTop:        "#8FA6E0",
			hairBottom:     "#556BC0",
			hairDark:       "#37477E",
			hairSheen:      "#CCD8FF",
			eye:            "#35488E",
			eyeShine:       eyeShine,
			skin:           skin,
			skinShade:      skinShade,
			blush:          blush,
			headdress:      "#F6F8FF",
			headdressShade: "#BDC7E6",
			bow:            "#9DB6F0",
			bowShade:       "#7189CC",
			outfit:         "#151C3C",
			accent:         "#A2C0FF",
		}
	}
	return avatarPalette{
		kind:           MascotDefault,
		plateTop:       "#12131A",
		plateBottom:    "#20222E",
		glow:           "#FFC24D",
		sparkle:        "#FFD98A",
		hairTop:        "#9AA0C4",
		hairBottom:     "#5F6689",
		hairDark:       "#3F4560",
		hairSheen:      "#D7DBF0",
		eye:            "#22263A",
		eyeShine:       eyeShine,
		skin:           skin,
		skinShade:      skinShade,
		blush:          blush,
		headdress:      "#FBFBFF",
		headdressShade: "#C6CBE0",
		bow:            "#FFC24D",
		bowShade:       "#E0A22F",
		outfit:         "#2A2E42",
		accent:         "#FFC24D",
	}
}

// AvatarSVG synthesises the chat portrait of one model family: a chibi AI girl
// peeking up from the bottom of a dark plate, in a white frilled maid headdress
// with a bow, simple oval eyes and soft blush.
//
// The drawing is flat vector art on a full-bleed circular plate, so a caller can
// paint it at any size - a 36 DIP conversation avatar or a large profile card -
// without clipping it itself. Every family keeps its own palette, and models the
// window does not know fall back to the HoneyComb / Grok Bot colours.
func AvatarSVG(kind MascotKind) []byte {
	pal := avatarPaletteFor(kind)
	var b strings.Builder
	b.Grow(6000)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 120" width="120" height="120">`)
	avatarDefs(&b, pal)
	b.WriteString(`<g clip-path="url(#av-plate)">`)
	avatarPlate(&b, pal)
	// The girl is drawn a little small and low, so the dark plate stays visible
	// around her and she reads as peeking up from below.
	b.WriteString(`<g transform="translate(60 62) scale(0.94) translate(-60 -60)">`)
	avatarHair(&b, pal)
	avatarOutfit(&b, pal)
	avatarFace(&b, pal)
	avatarHeaddress(&b, pal)
	avatarBow(&b, pal)
	avatarExpression(&b, pal)
	b.WriteString(`</g>`)
	fmt.Fprintf(&b, `<circle cx="60" cy="60" r="58.6" fill="none" stroke="%s" stroke-width="1.6" opacity=".4"/>`, pal.accent)
	b.WriteString(`</g></svg>`)
	return []byte(b.String())
}

// avatarDefs paints the plate, the glow behind the girl and the hair gradient.
func avatarDefs(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<defs>
    <clipPath id="av-plate"><circle cx="60" cy="60" r="60"/></clipPath>
    <linearGradient id="av-bg" x1="0" y1="0" x2="0" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>
    <radialGradient id="av-glow"><stop offset="0%%" stop-color="%s" stop-opacity=".8"/><stop offset="100%%" stop-color="%s" stop-opacity="0"/></radialGradient>
    <linearGradient id="av-hair" x1="0" y1="0" x2="0" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="46%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>
  </defs>`, p.plateTop, p.plateBottom, p.glow, p.glow, p.hairTop, p.hairTop, p.hairBottom)
}

// avatarPlate paints the dark circular plate, the soft glow and three sparkles.
func avatarPlate(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<rect width="120" height="120" fill="url(#av-bg)"/>
    <circle cx="60" cy="70" r="46" fill="url(#av-glow)"/>
    <circle cx="22" cy="26" r="1.8" fill="%s" opacity=".7"/>
    <circle cx="97" cy="30" r="1.4" fill="%s" opacity=".55"/>
    <circle cx="101" cy="88" r="1.6" fill="%s" opacity=".5"/>`, p.sparkle, p.sparkle, p.sparkle)
}

// avatarHair paints the hair that falls past the bottom of the plate, which is
// what makes the girl read as peeking up from below.
func avatarHair(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<path fill="url(#av-hair)" d="M60 34 C 96 34 108 62 106 92 L105 126 L15 126 L14 92 C 12 62 24 34 60 34 Z"/>
    <path fill="%s" opacity=".45" d="M14 98 Q60 122 106 98 L105 126 L15 126 Z"/>
    <path fill="%s" opacity=".6" d="M18 84 C 20 70 28 58 38 52 C 29 62 25 74 24 90 Z"/>
    <path fill="%s" opacity=".6" d="M102 84 C 100 70 92 58 82 52 C 91 62 95 74 96 90 Z"/>`, p.hairDark, p.hairDark, p.hairDark)
}

// avatarOutfit paints the shoulders and the white collar under the chin.
func avatarOutfit(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<path fill="%s" d="M40 103 C 46 116 74 116 80 103 L88 126 L32 126 Z"/>
    <path fill="%s" d="M53 105 L60 118 L67 105 L60 111 Z"/>`, p.outfit, p.headdress)
}

// avatarFace paints the face, the flat cheek shade, the fringe over the
// forehead and the sheen across the fringe.
func avatarFace(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<ellipse cx="60" cy="80" rx="29.5" ry="27" fill="%s"/>
    <path fill="%s" opacity=".35" d="M80 64 C 84 72 84 84 79 93 C 81 84 81 72 80 64 Z"/>
    <path fill="url(#av-hair)" d="M31 76 C 32 52 44 38 60 38 C 76 38 88 52 89 76 C 86 68 82 62 78 58 C 78 65 74 69 69 71 C 70 65 68 60 64 56 C 62 64 56 69 48 70 C 42 68 36 71 31 76 Z"/>
    <path fill="none" stroke="%s" stroke-width="3.2" stroke-linecap="round" opacity=".45" d="M41 61 Q52 49 68 50"/>`, p.skin, p.skinShade, p.hairSheen)
}

// avatarHeaddress paints the white maid headdress: seven scalloped frills along
// the top of the head, the band under them and its shade.
func avatarHeaddress(b *strings.Builder, p avatarPalette) {
	for _, frill := range [][3]float64{
		{31, 52, 4.4}, {38.5, 42.5, 4.6}, {48.5, 35, 4.8}, {60, 31.5, 5},
		{71.5, 35, 4.8}, {81.5, 42.5, 4.6}, {89, 52, 4.4},
	} {
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, frill[0], frill[1], frill[2], p.headdress)
	}
	fmt.Fprintf(b, `<path fill="%s" d="M28 70 C 30 48 44 34 60 34 C 76 34 90 48 92 70 C 88 58 76 46 60 46 C 44 46 32 58 28 70 Z"/>
    <path fill="none" stroke="%s" stroke-width="1.4" opacity=".55" d="M28 70 C 32 58 44 46 60 46 C 76 46 88 58 92 70"/>`, p.headdress, p.headdressShade)
}

// avatarBow paints the bow knotted on the right of the headdress.
func avatarBow(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<path fill="%s" d="M89 55 C 83 49 77 49 75 53 C 73 58 79 62 85 59 Z"/>
    <path fill="%s" d="M89 55 C 95 49 101 49 103 53 C 105 58 99 62 93 59 Z"/>
    <circle cx="89" cy="55" r="3.2" fill="%s"/>`, p.bow, p.bow, p.bowShade)
}

// avatarExpression paints the two simple oval eyes with their highlights, the
// soft blush and the small smile.
func avatarExpression(b *strings.Builder, p avatarPalette) {
	fmt.Fprintf(b, `<ellipse cx="47" cy="82" rx="6.2" ry="7.6" fill="%s"/>
    <ellipse cx="73" cy="82" rx="6.2" ry="7.6" fill="%s"/>
    <ellipse cx="45" cy="79" rx="2.3" ry="2.9" fill="%s" opacity=".95"/>
    <ellipse cx="71" cy="79" rx="2.3" ry="2.9" fill="%s" opacity=".95"/>
    <ellipse cx="49.6" cy="85.4" rx="1.2" ry="1.4" fill="%s" opacity=".55"/>
    <ellipse cx="75.6" cy="85.4" rx="1.2" ry="1.4" fill="%s" opacity=".55"/>
    <ellipse cx="39.5" cy="92" rx="6.2" ry="3.4" fill="%s" opacity=".55"/>
    <ellipse cx="80.5" cy="92" rx="6.2" ry="3.4" fill="%s" opacity=".55"/>
    <path fill="none" stroke="%s" stroke-width="1.6" stroke-linecap="round" opacity=".8" d="M57 95.5 Q60 99 63 95.5"/>`,
		p.eye, p.eye, p.eyeShine, p.eyeShine, p.eyeShine, p.eyeShine, p.blush, p.blush, avatarMouthInk)
}
