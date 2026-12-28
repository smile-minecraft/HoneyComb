package assets

import (
	"encoding/xml"
	"fmt"
	"strings"
	"sync"
)

// MascotKind identifies the chibi AI-girl character matching a detected model
// family, with MascotDefault used whenever a model is unknown or unrecognised.
type MascotKind string

const (
	MascotGemini   MascotKind = "gemini"
	MascotClaude   MascotKind = "claude"
	MascotOpenAI   MascotKind = "openai"
	MascotDeepSeek MascotKind = "deepseek"
	MascotQwen     MascotKind = "qwen"
	MascotGLM      MascotKind = "glm"
	MascotKimi     MascotKind = "kimi"
	MascotDefault  MascotKind = "default"
)

// MascotAction identifies the animated pose the AI-girl performs inside her
// isometric cube room based on live agent activity.
type MascotAction string

const (
	ActionCoding     MascotAction = "coding"
	ActionInspecting MascotAction = "inspecting"
	ActionThinking   MascotAction = "thinking"
	ActionRunning    MascotAction = "running"
	ActionBlocked    MascotAction = "blocked"
	ActionIdle       MascotAction = "idle"
)

// MascotFrameCount is the number of animation frames per character and pose.
const MascotFrameCount = 4

// MascotHexRadiusRatio is the ratio of the inner isometric cube hexagon radius
// (96) to half the SVG viewBox (100), so callers can align the SVG interior
// pixel-for-pixel with the sculpted 3D hexagonal bevel rim.
const MascotHexRadiusRatio = 96.0 / 100.0

// ListMascotKinds returns every supported AI-girl character kind in stable order.
func ListMascotKinds() []MascotKind {
	return []MascotKind{
		MascotClaude,
		MascotOpenAI,
		MascotDeepSeek,
		MascotQwen,
		MascotGemini,
		MascotGLM,
		MascotKimi,
		MascotDefault,
	}
}

// ListMascotActions returns every supported AI-girl action pose in stable order.
func ListMascotActions() []MascotAction {
	return []MascotAction{
		ActionCoding,
		ActionInspecting,
		ActionThinking,
		ActionRunning,
		ActionBlocked,
		ActionIdle,
	}
}

// MascotDisplayName returns the crisp short model label printed flush along the
// lower-left 3D bevel rim of the cube cell.
func MascotDisplayName(kind MascotKind) string {
	switch kind {
	case MascotClaude:
		return "Claude"
	case MascotOpenAI:
		return "GPT"
	case MascotGemini:
		return "Gemini"
	case MascotDeepSeek:
		return "DeepSeek"
	case MascotQwen:
		return "Qwen"
	case MascotGLM:
		return "GLM"
	case MascotKimi:
		return "Kimi"
	default:
		return "Agent"
	}
}

// DetectMascot inspects candidate strings (model ID, agent ID, worker name)
// and returns the matching AI-girl character, falling back to MascotDefault.
func DetectMascot(candidates ...string) MascotKind {
	for _, raw := range candidates {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		switch {
		case strings.Contains(s, "gemini"),
			strings.Contains(s, "antigravity"),
			strings.Contains(s, "agy"),
			strings.Contains(s, "hydrogen"),
			strings.Contains(s, "neon"),
			strings.Contains(s, "carbon"):
			return MascotGemini
		case strings.Contains(s, "claude"),
			strings.Contains(s, "anthropic"),
			strings.Contains(s, "opus"),
			strings.Contains(s, "sonnet"),
			strings.Contains(s, "haiku"):
			return MascotClaude
		case strings.Contains(s, "gpt"),
			strings.Contains(s, "openai"),
			strings.Contains(s, "codex"),
			strings.HasPrefix(s, "o1"),
			strings.HasPrefix(s, "o3"),
			strings.HasPrefix(s, "o4"):
			return MascotOpenAI
		case strings.Contains(s, "deepseek"):
			return MascotDeepSeek
		case strings.Contains(s, "qwen"):
			return MascotQwen
		case strings.Contains(s, "kimi"), strings.Contains(s, "moonshot"):
			return MascotKimi
		case strings.Contains(s, "glm"),
			strings.Contains(s, "zhipu"),
			strings.Contains(s, "chatglm"):
			return MascotGLM
		}
	}
	return MascotDefault
}

// DetectMascotAction resolves the character pose from an explicit action hint,
// runtime status, role, and current step text.
func DetectMascotAction(actionHint, status, role, currentStep string) MascotAction {
	switch strings.ToLower(strings.TrimSpace(actionHint)) {
	case "coding", "writing", "edit":
		return ActionCoding
	case "inspecting", "review", "reviewing", "search", "reading":
		return ActionInspecting
	case "thinking", "planning", "reasoning", "lead", "orchestrating":
		return ActionThinking
	case "running", "testing", "verify", "build", "terminal":
		return ActionRunning
	case "blocked", "paused", "halted", "error":
		return ActionBlocked
	case "idle", "done", "waiting":
		return ActionIdle
	}

	st := strings.ToLower(strings.TrimSpace(status))
	switch st {
	case "blocked", "paused":
		return ActionBlocked
	case "reviewing":
		return ActionInspecting
	case "idle":
		return ActionIdle
	}

	step := strings.ToLower(strings.TrimSpace(currentStep))
	switch {
	case strings.Contains(step, "review"),
		strings.Contains(step, "inspect"),
		strings.Contains(step, "search"),
		strings.Contains(step, "read"),
		strings.Contains(step, "audit"):
		return ActionInspecting
	case strings.Contains(step, "test"),
		strings.Contains(step, "verify"),
		strings.Contains(step, "build"),
		strings.Contains(step, "run"),
		strings.Contains(step, "check"):
		return ActionRunning
	case strings.Contains(step, "plan"),
		strings.Contains(step, "think"),
		strings.Contains(step, "design"),
		strings.Contains(step, "orchestrat"),
		strings.Contains(step, "dispatch"):
		return ActionThinking
	case strings.Contains(step, "wait"),
		strings.Contains(step, "block"):
		return ActionBlocked
	}

	switch strings.ToLower(strings.TrimSpace(role)) {
	case "reviewer":
		return ActionInspecting
	case "lead":
		return ActionThinking
	}
	if st == "running" {
		return ActionCoding
	}
	return ActionIdle
}

type mascotPalette struct {
	kind        MascotKind
	hairTop     string
	hairBottom  string
	hairDark    string
	hairSheen   string
	eyeMain     string
	outfitMain  string
	outfitDark  string
	outfitTrim  string
	bowColor    string
	accent      string
	wallLeftA   string
	wallLeftB   string
	wallRightA  string
	wallRightB  string
	floorA      string
	floorB      string
	deskTop     string
	deskLeft    string
	deskRight   string
	ink         string
	hasHeadband bool
	clipboard   bool
}

func paletteForMascot(kind MascotKind) mascotPalette {
	const inkCol = "#2E334B"
	switch kind {
	case MascotKimi:
		p := paletteForMascot(MascotQwen)
		p.kind = MascotKimi
		p.hairTop, p.hairBottom, p.hairDark = "#415074", "#809EDC", "#243458"
		p.outfitMain, p.outfitDark, p.accent = "#5065BA", "#324588", "#98CBFF"
		p.hasHeadband = false
		return p
	case MascotClaude:
		return mascotPalette{
			kind:       MascotClaude,
			hairTop:    "#DF8B6B",
			hairBottom: "#F4D5BC",
			hairDark:   "#B05E43",
			hairSheen:  "#FFD4BD",
			eyeMain:    "#6C3B2B",
			outfitMain: "#D97B5C",
			outfitDark: "#B55D41",
			outfitTrim: "#FFF8F2",
			bowColor:   "#E68B6E",
			accent:     "#E88C6A",
			wallLeftA:  "#C97658",
			wallLeftB:  "#DC8F70",
			wallRightA: "#DC8F70",
			wallRightB: "#EAA486",
			floorA:     "#F6C9A6",
			floorB:     "#E8B088",
			deskTop:    "#F7D2B1",
			deskLeft:   "#DEAA82",
			deskRight:  "#C9916B",
			ink:        "#3D2B28",
		}
	case MascotOpenAI:
		return mascotPalette{
			kind:       MascotOpenAI,
			hairTop:    "#E2FAF4",
			hairBottom: "#93E2CE",
			hairDark:   "#59B39E",
			hairSheen:  "#FFFFFF",
			eyeMain:    "#287C6D",
			outfitMain: "#3D9D8A",
			outfitDark: "#2A7A6A",
			outfitTrim: "#F2FFFC",
			bowColor:   "#55B8A4",
			accent:     "#79E0C8",
			wallLeftA:  "#3E9685",
			wallLeftB:  "#56B3A0",
			wallRightA: "#58B5A2",
			wallRightB: "#76CFC0",
			floorA:     "#A8E8D8",
			floorB:     "#7ED1BE",
			deskTop:    "#B4EFE0",
			deskLeft:   "#86D1BF",
			deskRight:  "#6BB8A6",
			ink:        "#233B3A",
		}
	case MascotDeepSeek:
		return mascotPalette{
			kind:        MascotDeepSeek,
			hairTop:     "#4669B0",
			hairBottom:  "#689ED8",
			hairDark:    "#304983",
			hairSheen:   "#7EA7DE",
			eyeMain:     "#416CB2",
			outfitMain:  "#3A68BD",
			outfitDark:  "#274B91",
			outfitTrim:  "#F5F9FF",
			bowColor:    "#5B8EE6",
			accent:      "#8CC0FF",
			wallLeftA:   "#3561AD",
			wallLeftB:   "#4E7EC9",
			wallRightA:  "#4F80CC",
			wallRightB:  "#6B9CE0",
			floorA:      "#97BDF2",
			floorB:      "#719FE3",
			deskTop:     "#A8CAF7",
			deskLeft:    "#7EA8E3",
			deskRight:   "#628ECD",
			ink:         inkCol,
			hasHeadband: true,
		}
	case MascotQwen:
		return mascotPalette{
			kind:        MascotQwen,
			hairTop:     "#9980E3",
			hairBottom:  "#6E57BA",
			hairDark:    "#4D3B8F",
			hairSheen:   "#D4C4FF",
			eyeMain:     "#4D3A8F",
			outfitMain:  "#745AB8",
			outfitDark:  "#564094",
			outfitTrim:  "#FAF7FF",
			bowColor:    "#9880DC",
			accent:      "#C6B5FF",
			wallLeftA:   "#755DB5",
			wallLeftB:   "#9178D1",
			wallRightA:  "#947CD4",
			wallRightB:  "#AE98E8",
			floorA:      "#D2C3F7",
			floorB:      "#B5A2EA",
			deskTop:     "#DCD0FA",
			deskLeft:    "#B8A7E8",
			deskRight:   "#9C89D1",
			ink:         "#2E274A",
			hasHeadband: true,
		}
	case MascotGemini:
		return mascotPalette{
			kind:        MascotGemini,
			hairTop:     "#8BB7F7",
			hairBottom:  "#F2B6D2",
			hairDark:    "#6087CC",
			hairSheen:   "#E0EEFF",
			eyeMain:     "#3F5FA8",
			outfitMain:  "#6D8ED6",
			outfitDark:  "#5170B5",
			outfitTrim:  "#F9FBFF",
			bowColor:    "#D9A0C4",
			accent:      "#9DC2FF",
			wallLeftA:   "#769FE3",
			wallLeftB:   "#A1C1F5",
			wallRightA:  "#BFAEE8",
			wallRightB:  "#E8B5CF",
			floorA:      "#DCE1FA",
			floorB:      "#F2D1E0",
			deskTop:     "#E5E4FA",
			deskLeft:    "#C5C6EA",
			deskRight:   "#DFBACD",
			ink:         inkCol,
			hasHeadband: true,
		}
	case MascotGLM:
		return mascotPalette{
			kind:       MascotGLM,
			hairTop:    "#F2FAFF",
			hairBottom: "#B4DDF5",
			hairDark:   "#7AB1D4",
			hairSheen:  "#FFFFFF",
			eyeMain:    "#3275A8",
			outfitMain: "#5FA1CC",
			outfitDark: "#4581AB",
			outfitTrim: "#F5FBFF",
			bowColor:   "#87C4EB",
			accent:     "#9ED8FA",
			wallLeftA:  "#5E9FC7",
			wallLeftB:  "#7DBCE0",
			wallRightA: "#81C0E3",
			wallRightB: "#A5D7F2",
			floorA:     "#CEEBFB",
			floorB:     "#A8D8F2",
			deskTop:    "#D8F1FD",
			deskLeft:   "#ACD7EE",
			deskRight:  "#8EC1DE",
			ink:        "#25384B",
			clipboard:  true,
		}
	default:
		return mascotPalette{
			kind:       MascotDefault,
			hairTop:    "#845443",
			hairBottom: "#C18451",
			hairDark:   "#5B3540",
			hairSheen:  "#F6C687",
			eyeMain:    "#563340",
			outfitMain: "#694967",
			outfitDark: "#432F54",
			outfitTrim: "#FFF3DE",
			bowColor:   "#F1AA38",
			accent:     "#FFD572",
			wallLeftA:  "#9F673A",
			wallLeftB:  "#B67646",
			wallRightA: "#C58E53",
			wallRightB: "#E3B66F",
			floorA:     "#F9DDA6",
			floorB:     "#EFC281",
			deskTop:    "#FFE4AD",
			deskLeft:   "#D1955B",
			deskRight:  "#C6894F",
			ink:        inkCol,
		}
	}
}

// Isometric room coordinate helpers inside the 200x200 SVG canvas.
// Origin C=(0,0,0) sits at (100, 100); cube side length is 96 so the hollow
// isometric cube [0,96]^3 projects cleanly onto the pointy-top hexagon U0..U5
// of radius 96 centered at (100, 100).
const (
	isoCos30   = 0.8660254037844386
	isoSin30   = 0.5
	isoOriginX = 100.0
	isoOriginY = 100.0
	isoCubeLen = 96.0
)

func isoPt(u, v, h float64) (float64, float64) {
	return isoOriginX + (u-v)*isoCos30, isoOriginY + (u+v)*isoSin30 - h
}

func isoPolyPoints(pts ...[3]float64) string {
	var b strings.Builder
	for i, pt := range pts {
		if i > 0 {
			b.WriteByte(' ')
		}
		x, y := isoPt(pt[0], pt[1], pt[2])
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
	}
	return b.String()
}

func writeIsoPolygon(b *strings.Builder, fill string, fillOpacity float64, pts ...[3]float64) {
	fmt.Fprintf(b, `<polygon points="%s" fill="%s"`, isoPolyPoints(pts...), fill)
	if fillOpacity > 0 && fillOpacity < 1 {
		fmt.Fprintf(b, ` fill-opacity="%.2f"`, fillOpacity)
	}
	b.WriteString(`/>`)
}

func writeIsoBox(b *strings.Builder, u1, u2, v1, v2, h1, h2 float64, topCol, leftCol, rightCol string) {
	writeIsoPolygon(b, leftCol, 1,
		[3]float64{u1, v2, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u1, v2, h1})
	writeIsoPolygon(b, rightCol, 1,
		[3]float64{u2, v1, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u2, v1, h1})
	writeIsoPolygon(b, topCol, 1,
		[3]float64{u1, v1, h2}, [3]float64{u2, v1, h2}, [3]float64{u2, v2, h2}, [3]float64{u1, v2, h2})
}

func writeIsoLine(b *strings.Builder, a, c [3]float64, stroke string, width float64) {
	ax, ay := isoPt(a[0], a[1], a[2])
	cx, cy := isoPt(c[0], c[1], c[2])
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%.1f" stroke-linecap="round"/>`,
		ax, ay, cx, cy, stroke, width)
}

// MascotSVG synthesises one crisp vector SVG frame of a model-themed isometric
// cube diorama housing an animated chibi AI-girl in the requested character
// style and live action pose.
func MascotSVG(kind MascotKind, action MascotAction, frame int) []byte {
	if frame < 0 {
		frame = 0
	}
	f := frame % MascotFrameCount
	pal := paletteForMascot(kind)

	bobY := [4]float64{0, -1.8, 0, -0.9}[f]

	var b strings.Builder
	b.Grow(9000)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 200" width="200" height="200">`)

	// Gradients for soft anime lighting on walls, floor, and hair tips.
	b.WriteString(`<defs>`)
	fmt.Fprintf(&b, `<linearGradient id="wl" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.wallLeftB, pal.wallLeftA)
	fmt.Fprintf(&b, `<linearGradient id="wr" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.wallRightA, pal.wallRightB)
	fmt.Fprintf(&b, `<linearGradient id="fl" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.floorA, pal.floorB)
	hairGradient(&b, pal)
	b.WriteString(`</defs>`)

	// Hollow 3D isometric cube room interior.
	renderIsometricRoom(&b, pal)

	// Seat the figure on the u=0 wall. The writing desk spans the
	// opposite half of the floor. Mirror the scene for left-facing work.
	mirror := kind == MascotOpenAI || kind == MascotDeepSeek
	if mirror {
		b.WriteString(`<g transform="translate(200 0) scale(-1 1)">`)
	}
	hx, hy := 79., 82.+bobY
	if action == ActionThinking {
		hx = 80
	}
	renderChibiCharacter(&b, pal, action, hx, hy, f, mirror)
	renderIsometricActionScene(&b, pal, action, hx, hy, bobY, f)
	if mirror {
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg>`)
	return []byte(b.String())
}

// renderIsometricRoom draws the three luminous gradient interior faces of the
// open cube. The wall junctions are color changes, without keylines.
func renderIsometricRoom(b *strings.Builder, pal mascotPalette) {
	L := isoCubeLen

	// Back-left wall (u = 0).
	writeIsoPolygon(b, "url(#wl)", 1,
		[3]float64{0, 0, L}, [3]float64{0, 0, 0}, [3]float64{0, L, 0}, [3]float64{0, L, L})
	// Back-right wall (v = 0).
	writeIsoPolygon(b, "url(#wr)", 1,
		[3]float64{0, 0, L}, [3]float64{L, 0, L}, [3]float64{L, 0, 0}, [3]float64{0, 0, 0})
	// Isometric floor (h = 0).
	writeIsoPolygon(b, "url(#fl)", 1,
		[3]float64{0, 0, 0}, [3]float64{L, 0, 0}, [3]float64{L, L, 0}, [3]float64{0, L, 0})

	// Soft upper cavity shade strips along top ceiling rim for deep recessed look.
	writeIsoPolygon(b, "#161B2E", 0.14,
		[3]float64{0, 0, L}, [3]float64{0, L, L}, [3]float64{0, L, L - 10}, [3]float64{0, 0, L - 10})
	writeIsoPolygon(b, "#161B2E", 0.10,
		[3]float64{0, 0, L}, [3]float64{L, 0, L}, [3]float64{L, 0, L - 10}, [3]float64{0, 0, L - 10})

	// A broad contact shadow anchors the figure to the floor.
	writeIsoPolygon(b, pal.hairDark, .14, [3]float64{10, 24, 0}, [3]float64{78, 24, 0}, [3]float64{78, 88, 0}, [3]float64{10, 88, 0})
}

func hairGradient(b *strings.Builder, pal mascotPalette) {
	fmt.Fprintf(b, `<linearGradient id="hr" x1="0" y1="0" x2="0" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="48%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.hairTop, pal.hairTop, pal.hairBottom)
}

// The face and fringe share one inclined coordinate system. Only the props
// and gaze move relative to the head. Both eyes use the same capsule path.
func renderChibiCharacter(b *strings.Builder, p mascotPalette, action MascotAction, hx, hy float64, frame int, mirror bool) {
	tilt := 10.
	if action == ActionInspecting || action == ActionThinking {
		tilt = 5
	}
	fmt.Fprintf(b, `<g transform="translate(%.1f %.1f)">`, hx, hy)
	backHair(b, p)
	fmt.Fprintf(b, `<path fill="%s" d="M-16 29 Q-22 34 -22 53 Q-33 58 -38 78 L-18 87 L35 68 Q31 56 23 53 Q23 33 15 29Z"/>
    <path fill="%s" d="M-16 30 Q-25 32 -19 38 Q-25 42 -17 46 Q-22 51 -15 53 L-14 58 L-25 76 L-18 84 L25 64 L16 55 Q23 51 17 46 Q24 42 19 38 Q22 32 15 30Z"/>
    <path fill="%s" d="M-23 52 Q-4 61 24 53 L25 58 Q-3 65 -24 57Z M-8 45 L-11 56 L-3 54 L1 45 L7 55 L13 53 L9 44Z"/>
    <path fill="%s" d="M1 41 Q-20 26 -15 48 Q-14 53 1 46 Q18 55 17 49 Q20 26 1 41Z"/>
    <circle cx="1" cy="43" r="4" fill="%s"/>`, p.outfitMain, p.outfitTrim, p.outfitDark, p.bowColor, p.accent)
	fmt.Fprintf(b, `<g transform="rotate(%.1f)">`, tilt)
	if p.hasHeadband {
		headband(b, p)
	}
	b.WriteString(`<path fill="#FFF6EF" d="M-36 3 C-36 -25 -13 -34 10 -31 C32 -29 42 -12 42 7 C42 28 24 36 5 36 C-18 36 -36 26 -36 3Z"/>`)
	gaze := [4]float64{0, .8, 1.2, .3}[frame]
	for _, side := range []float64{-1, 1} {
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="22" rx="6.6" ry="3.1" fill="#FFD3CF" fill-opacity=".72"/>
        <rect x="%.1f" y="3.5" width="7" height="19" rx="3.5" fill="%s"/>`, 7+side*24, 7+side*15+gaze-3.5, p.eyeMain)
	}
	fringe(b, p, frame)
	hairPin(b, p, mirror)
	b.WriteString(`</g></g>`)
}

func backHair(b *strings.Builder, p mascotPalette) {
	fmt.Fprintf(b, `<g fill="%s"><path d="M-43 0 C-44 -60 44 -56 44 -1 Q45 16 49 24 L42 19 Q45 34 28 42 L29 34 Q17 44 -5 40 Q-24 44 -35 33 L-32 40 Q-51 30 -45 12Z"/>`, p.hairDark)
	switch p.kind {
	case MascotDeepSeek:
		for _, side := range []int{-1, 1} {
			fmt.Fprintf(b, `<g transform="scale(%d 1)">
            <path d="M31 -12 C54 0 39 15 48 30 Q61 45 50 53 Q54 47 47 43 Q56 62 29 68 Q16 61 22 42Z"/>
            <path fill="%s" d="M33 19 C31 38 50 32 46 53 Q43 63 28 65 Q37 58 34 52 C20 47 24 31 33 19Z"/>
            <path fill="%s" d="M30 30 C27 45 47 40 40 56 Q38 51 31 49 Q19 42 30 30Z"/>
            <path fill="%s" d="M36 -9 Q48 5 58 4 Q48 15 36 11Z"/>
            <path fill="%s" d="M38 -1 Q45 7 56 6 Q52 13 47 11 Q43 15 38 10Z"/></g>`, side, p.hairTop, p.hairSheen, p.hairDark, p.outfitTrim)
		}
	case MascotDefault:
		fmt.Fprintf(b, `<path d="M-33 6 C-56 7 -43 22 -51 35 Q-42 33 -43 27 C-45 43 -31 49 -24 37Z"/>
        <path fill="%s" d="M-39 12 L-51 7 Q-54 14 -50 21 L-39 17 L-29 21 L-29 6Z"/>`, p.accent)
	default:
		fmt.Fprintf(b, `<path fill="%s" d="M-40 3 Q-42 19 -32 27 Q-27 31 -24 38 Q-41 34 -40 21 L-45 27 Q-49 16 -40 3 M37 8 Q47 22 37 31 L39 25 Q30 37 24 36Z"/>`, p.hairBottom)
	}
	b.WriteString(`</g>`)
}

func headband(b *strings.Builder, p mascotPalette) {
	fmt.Fprintf(b, `<path fill="%s" d="M-43 -8 C-45 -58 45 -60 45 -9L39 2 L-39 -3Z"/>`, p.hairSheen)
	for i := -3; i <= 3; i++ {
		fmt.Fprintf(b, `<path transform="rotate(%d 0 -1)" fill="%s" d="M-6 -37 L-8 -46 Q-8 -53 0 -53 Q8 -53 8 -46 L6 -37Z"/>`, i*20, p.outfitTrim)
	}
}

// Paint the undercut, split fringe, reflected tips and crown in separate
// fills so the silhouette stays readable without a stroked outline.
func fringe(b *strings.Builder, p mascotPalette, frame int) {
	bangs := `Q21 -7 17 -19 Q17 -8 21 -3 Q12 -5 5 -19 Q1 -7 -13 -2`
	switch p.kind {
	case MascotDeepSeek, MascotQwen:
		bangs = `Q23 -6 21 -15 Q20 -5 13 2 L13 -4 Q10 1 11 5 Q1 3 -1 -5 L1 -1 Q-4 -5 -4 -19 Q-11 -10 -13 -2`
	case MascotOpenAI:
		bangs = `Q24 -3 19 -17 Q18 -5 7 1 L9 -9 Q4 -2 -1 -3 Q-6 -7 -6 -17 L-13 -2`
	case MascotGemini:
		bangs = `Q24 -4 25 -13 L20 -2 L17 -15 Q12 -3 3 -1 L6 -12 Q-3 -2 -13 -2`
	case MascotDefault:
		bangs = `Q23 -8 22 -19 Q16 -7 1 -3 L6 -13 Q-4 -3 -13 -2`
	}
	fmt.Fprintf(b, `<path fill="url(#hr)" d="M-13 -2 L-13 -8 Q-23 9 -18 20 L-23 18 Q-19 27 -11 29 Q-39 28 -43 2 C-50 -58 43 -61 44 -6 Q47 13 32 21 L35 21 Q31 26 26 26 Q34 14 29 -2 %sZ"/>
    <path fill="%s" opacity=".69" d="M-41 1 Q-39 -22 -15 -32 Q-35 -21 -35 6Z M-4 -33 Q9 -41 19 -30 Q9 -36 -4 -33Z M-13 -8 Q-8 -19 -2 -24 L-7 -14Z M21 -29 Q39 -21 38 5 Q34 -16 21 -29Z"/>
    <path fill="%s" d="M-42 1 Q-41 19 -18 28 Q-41 27 -42 1 M36 14 Q34 22 29 26 Q41 21 42 8Z M-37 15 Q-35 26 -25 32 Q-31 26 -30 22Z"/>
    <path fill="%s" opacity=".68" d="M-29 -21 Q-27 -28 -16 -29 L-18 -26 Q-10 -29 -17 -21 Q-19 -18 -21 -23Z M-7 -28 Q0 -21 5 -25 Q4 -15 -2 -19 L-4 -23 L-8 -22Z M15 -23 Q15 -30 20 -22 Q21 -16 15 -23Z"/>
    <ellipse cx="-11" cy="-26" rx="1.6" ry="2.7" fill="%s" transform="rotate(32 -11 -26)"/>`, bangs, p.hairDark, p.hairBottom, p.hairSheen, p.hairSheen)
	if p.hasHeadband {
		fmt.Fprintf(b, `<path fill="%s" d="M-42 -11 C-32 -58 33 -57 43 -10 C29 -53 -28 -53 -42 -11Z"/>`, p.outfitTrim)
	}
	if p.kind == MascotDeepSeek || p.kind == MascotOpenAI {
		dx := [4]float64{0, 2, .5, -1}[frame]
		fmt.Fprintf(b, `<path fill="%s" d="M6 -41 C16 -56 %.1f -61 -18 -51 C-1 -73 29 -57 6 -41Z"/>`, p.hairTop, -7+dx)
	}
}

type clipMark struct {
	d    string
	w, h float64
}

// Read each single-path mark once, retaining its original geometry. DeepSeek
// and Z.ai come from https://github.com/lobehub/lobe-icons (svg/mascot/LICENSE).
// Keep them separate from the ACP registry's official agent IDs.
var clipMarks = sync.OnceValue(func() map[MascotKind]clipMark {
	marks := make(map[MascotKind]clipMark)
	for _, kind := range ListMascotKinds() {
		var data []byte
		switch kind {
		case MascotDefault:
			continue
		case MascotDeepSeek:
			data, _ = svgFS.ReadFile("svg/mascot/deepseek.svg")
		case MascotGLM:
			data, _ = svgFS.ReadFile("svg/mascot/zai.svg")
		default:
			data, _ = AgentLogoSVG(string(kind))
		}
		var src struct {
			Box   string `xml:"viewBox,attr"`
			Paths []struct {
				D string `xml:"d,attr"`
			} `xml:"path"`
		}
		if xml.Unmarshal(data, &src) != nil || len(src.Paths) != 1 {
			continue
		}
		mark := clipMark{d: src.Paths[0].D}
		if n, _ := fmt.Sscanf(src.Box, "0 0 %f %f", &mark.w, &mark.h); n == 2 && min(mark.w, mark.h) > 0 && mark.d != "" {
			marks[kind] = mark
		}
	}
	return marks
})

func hairPin(b *strings.Builder, p mascotPalette, mirror bool) {
	x := 30
	if p.kind == MascotClaude || p.kind == MascotGemini || mirror {
		x = -28
	}
	flip := 1
	if mirror {
		flip = -1
	}
	fmt.Fprintf(b, `<g transform="translate(%d -12) scale(%d 1)">`, x, flip)
	if mark, ok := clipMarks()[p.kind]; ok {
		scale := 23 / max(mark.w, mark.h)
		fill := p.outfitTrim
		if p.kind == MascotOpenAI || p.kind == MascotGLM {
			fill = p.outfitDark
		}
		fmt.Fprintf(b, `<g transform="scale(%.6f) translate(%.2f %.2f)"><path d="%s" fill="%s" fill-rule="evenodd"/></g>`, scale, -mark.w/2, -mark.h/2, mark.d, fill)
	} else {
		fmt.Fprintf(b, `<path d="M0 -9 L8 -4.5 V4.5 L0 9 L-8 4.5 V-4.5Z" fill="%s"/><path d="M0 -9 L8 -4.5 L0 0 L-8 -4.5Z" fill="%s"/>`, p.accent, p.outfitTrim)
	}
	b.WriteString(`</g>`)
}

// Each hand is a single disc, with a small shadow on the prop underneath.
func hand(b *strings.Builder, p mascotPalette, x, y float64) {
	fmt.Fprintf(b, `<g transform="translate(%.1f %.1f)"><ellipse cy="3" rx="7.5" ry="6" fill="%s" opacity=".26"/><circle r="7" fill="#FFF6EF"/></g>`, x, y, p.outfitDark)
}

// renderIsometricActionScene draws the foreground 3D isometric desk strictly
// aligned to the cube's 30-degree isometric axes, plus the animated chibi hands
// and props matching each live agent activity.
func renderIsometricActionScene(b *strings.Builder, pal mascotPalette, action MascotAction, hx, hy, bobY float64, frame int) {
	deskH := 11.0
	if action == ActionInspecting {
		deskH = 9.0
	}

	// The work surface meets both front faces at the same height.
	writeIsoBox(b, 46, 96, 0, 96, 0, deskH, pal.deskTop, pal.deskLeft, pal.deskRight)

	switch action {
	case ActionIdle:
		// The curved gutter and page edges share the desk perspective.
		fmt.Fprintf(b, `<g transform="translate(109 150)">
          <path d="M-36 0 L3 -23 L36 -4 L-3 20Z" fill="%s"/>
          <path d="M-34 -3 L2 -24 L34 -6 V-2 L-3 18 L-34 1Z" fill="#F4DBBC"/>
          <path d="M-34 -3 Q-24 -13 -15 -13 Q-6 -21 2 -24 L34 -6 Q24 -3 16 5 Q7 6 -3 14Z" fill="#FFF8EA"/>
          <path d="M-15 -13 L16 5 M-26 -3 Q-21 -7 -16 -8 M-21 0 Q-16 -4 -11 -5 M-16 3 Q-10 -1 -6 -2 M-10 6 L-3 2 M-8 -13 L2 -19 M-3 -10 L7 -16 M2 -7 L12 -13 M8 -4 L16 -9" fill="none" stroke="%s" stroke-opacity=".6" stroke-width="1.2"/></g>`, pal.outfitDark, pal.deskRight)
		hand(b, pal, 79, 146+bobY*.3)
		hand(b, pal, 111, 127+bobY*.3)

	case ActionRunning:
		// The lid is nearer the viewer than the keyboard and fingertips.
		fmt.Fprintf(b, `<g>
        <path d="M70 151 L114 126 L149 145 L105 171 L70 155Z" fill="#8B9FB1"/>
        <path d="M70 151 L114 126 L149 145 L105 167Z" fill="#D7DFE9"/>
        <path d="M80 150 L115 131 M85 153 L120 134 M90 156 L125 137 M95 159 L130 140" stroke="%s" stroke-width="2.2" stroke-opacity=".68"/></g>`, pal.ink)
		hand(b, pal, 84, 148+[4]float64{-2, 1, -1, 0}[frame])
		hand(b, pal, 99, 134+[4]float64{0, -2, 1, -2}[frame])
		b.WriteString(`<path d="M104 167 L149 145 L157 108 Q157 105 153 107 L110 129Z" fill="#95A6BE"/>
        <path d="M112 131 L154 110 L151 123 L108 156Z" fill="#D1DBE6" opacity=".6"/>
        <ellipse cx="130" cy="136" rx="4" ry="5" fill="#F0F5F9"/>`)

	case ActionCoding:
		// Isometric paper or checklist clipboard + animated pen.
		if pal.clipboard {
			writeIsoPolygon(b, "#B8936C", 1,
				[3]float64{54, 42, deskH + 1}, [3]float64{86, 42, deskH + 1},
				[3]float64{86, 78, deskH + 1}, [3]float64{54, 78, deskH + 1})
			// Clipboard clip at top edge.
			writeIsoPolygon(b, "#9AA6B8", 1,
				[3]float64{65, 40, deskH + 3}, [3]float64{75, 40, deskH + 3},
				[3]float64{75, 45, deskH + 3}, [3]float64{65, 45, deskH + 3})
		}
		writeIsoPolygon(b, "#FFFFFF", 1,
			[3]float64{57, 45, deskH + 1.8}, [3]float64{83, 45, deskH + 1.8},
			[3]float64{83, 75, deskH + 1.8}, [3]float64{57, 75, deskH + 1.8})
		// Progressive animated written lines across frames 0..3.
		lineLen := [4]float64{10, 15, 20, 18}[frame]
		writeIsoLine(b, [3]float64{62, 52, deskH + 2.2}, [3]float64{62 + lineLen, 52, deskH + 2.2}, pal.outfitMain, 2.0)
		if frame >= 1 {
			writeIsoLine(b, [3]float64{62, 59, deskH + 2.2}, [3]float64{62 + lineLen*0.85, 59, deskH + 2.2}, "#7A86A0", 1.8)
		}
		if frame >= 2 {
			writeIsoLine(b, [3]float64{62, 66, deskH + 2.2}, [3]float64{76, 66, deskH + 2.2}, "#7A86A0", 1.8)
		}
		// hand + pen writing on the paper.
		penU := [4]float64{72, 74.75, 76, 76}[frame]
		penV := [4]float64{52, 59, 66, 66}[frame]
		px, py := isoPt(penU, penV, deskH+2.5)
		// The nib touches the active line and the barrel clears the sleeve.
		gripX, gripY := px+6, py-11
		hand(b, pal, gripX, gripY)
		fmt.Fprintf(b, `<path d="M%.1f %.1f l3 -6 M%.1f %.1f l8 -15" fill="none" stroke="%s" stroke-width="3.6" stroke-linecap="round"/><path d="M%.1f %.1f l6 -11" fill="none" stroke="%s" stroke-width="1.6"/>`, px, py, gripX+3, gripY-5, pal.ink, gripX+4, gripY-7, pal.accent)
		// Supporting hand steadying the paper.
		lx, ly := isoPt(57, 75, deskH+3.5)
		hand(b, pal, lx, ly)

	case ActionInspecting:
		// Round metallic-rimmed magnifying glass held directly over her left eye
		// without obscuring the iris.
		dx := [4]float64{-3.5, 0, 3.5, 0}[frame]
		dy := [4]float64{0, -1.6, 0, 1.0}[frame]
		lx := hx - 8 + dx
		ly := hy + 12 + dy
		// Match the grip to the moving lens.
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="5.2" stroke-linecap="round"/>`,
			lx-4, ly+16, lx-16, ly+41, pal.outfitDark)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#9AA8C7" stroke-width="3.6" stroke-linecap="round"/>`,
			lx-4, ly+16, lx-16, ly+41)
		hand(b, pal, lx-12, ly+31)
		// The glass reveals the original capsule, preserving both eye sizes.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="16.5" fill="#E3F2FF" fill-opacity=".16" stroke="%s" stroke-width="3"/>`, lx, ly, pal.outfitDark)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="15.0" fill="none" stroke="#DCE7FA" stroke-width="1.1"/>`, lx, ly)
		// Crisp specular reflection arc on lens glass.
		fmt.Fprintf(b, `<path d="M%.1f %.1f A11 11 0 0 1 %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="2.4" stroke-linecap="round"/>`,
			lx-10, ly-4, lx-2, ly-11)
		// Rest the other hand on the desk edge.
		rx, ry := isoPt(66, 40, deskH+3.5+bobY*0.3)
		hand(b, pal, rx, ry)

	case ActionThinking:
		// Floating panels follow the two walls.
		lift := [4]float64{0, -2.5, 0, -1.2}[frame]
		// Raised chibi hands on both sides of the desk.
		hand(b, pal, hx-37, hy+36+lift)
		hand(b, pal, hx+40, hy+36-lift*0.5)

		// Floating translucent holographic code panel on left wall plane (u-aligned).
		h1 := 27.0 + lift
		writeIsoPolygon(b, "#D8E4FF", 0.42,
			[3]float64{10, 62, h1}, [3]float64{10, 88, h1}, [3]float64{10, 88, h1 + 22}, [3]float64{10, 62, h1 + 22})
		writeIsoLine(b, [3]float64{10, 66, h1 + 15}, [3]float64{10, 83, h1 + 15}, "#FFFFFF", 1.8)
		writeIsoLine(b, [3]float64{10, 66, h1 + 9}, [3]float64{10, 79, h1 + 9}, pal.accent, 1.6)

		// Lower front-left floating UI card.
		h2 := 8.0 - lift*0.6
		writeIsoPolygon(b, "#E6E0FF", 0.48,
			[3]float64{38, 66, h2}, [3]float64{38, 90, h2}, [3]float64{38, 90, h2 + 18}, [3]float64{38, 66, h2 + 18})
		writeIsoLine(b, [3]float64{38, 70, h2 + 11}, [3]float64{38, 86, h2 + 11}, "#FFFFFF", 1.6)
		writeIsoLine(b, [3]float64{38, 70, h2 + 6}, [3]float64{38, 81, h2 + 6}, pal.accent, 1.5)

		// Upper right floating code card.
		h3 := 52.0 - lift*0.8
		writeIsoPolygon(b, "#D8E4FF", 0.42,
			[3]float64{62, 12, h3}, [3]float64{86, 12, h3}, [3]float64{86, 12, h3 + 20}, [3]float64{62, 12, h3 + 20})
		writeIsoLine(b, [3]float64{66, 12, h3 + 13}, [3]float64{82, 12, h3 + 13}, "#FFFFFF", 1.7)
		writeIsoLine(b, [3]float64{66, 12, h3 + 7}, [3]float64{77, 12, h3 + 7}, pal.accent, 1.5)

		// Lower right floating mini card.
		h4 := 14.0 + lift*0.7
		writeIsoPolygon(b, "#E6E0FF", 0.44,
			[3]float64{72, 26, h4}, [3]float64{92, 26, h4}, [3]float64{92, 26, h4 + 16}, [3]float64{72, 26, h4 + 16})
		writeIsoLine(b, [3]float64{76, 26, h4 + 9}, [3]float64{88, 26, h4 + 9}, "#FFFFFF", 1.5)

	case ActionBlocked:
		// Isometric blocked sheet with semantic red cross + startled hands + clean red alert icon.
		writeIsoPolygon(b, "#FFF5F5", 1,
			[3]float64{56, 44, deskH + 1.5}, [3]float64{84, 44, deskH + 1.5},
			[3]float64{84, 74, deskH + 1.5}, [3]float64{56, 74, deskH + 1.5})
		writeIsoLine(b, [3]float64{64, 52, deskH + 2}, [3]float64{76, 66, deskH + 2}, "#E5484D", 2.4)
		writeIsoLine(b, [3]float64{76, 52, deskH + 2}, [3]float64{64, 66, deskH + 2}, "#E5484D", 2.4)
		hand(b, pal, hx-18, hy+35)
		hand(b, pal, hx+18, hy+35)
		ax, ay := isoPt(66, 10, 74+bobY)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="11.5" fill="#E5484D" />`, ax, ay)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#FFFFFF" stroke-width="2.8" stroke-linecap="round"/>`, ax, ay-5.5, ax, ay+1)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="1.7" fill="#FFFFFF"/>`, ax, ay+5.5)
	}
}
