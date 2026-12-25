package assets

import (
	"fmt"
	"strings"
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
	MascotWorkBee  MascotKind = "workbee"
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

// MascotTheme exposes the sculpted 3D hexagonal housing and continuous outer
// context capacity bar colours paired with each AI-girl character.
type MascotTheme struct {
	Label          string
	RimTopLeft     string
	RimTopRight    string
	RimLeft        string
	RimRight       string
	RimBottomLeft  string
	RimBottomRight string
	GrooveDark     string
	BarFill        string
	BarHighlight   string
	Outline        string
}

// ListMascotKinds returns every supported AI-girl character kind in stable order.
func ListMascotKinds() []MascotKind {
	return []MascotKind{
		MascotClaude,
		MascotOpenAI,
		MascotDeepSeek,
		MascotQwen,
		MascotGemini,
		MascotGLM,
		MascotWorkBee,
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
	return MascotThemeFor(kind).Label
}

// MascotThemeFor returns the 3D hexagonal housing and continuous context bar
// colour scheme matching kind.
func MascotThemeFor(kind MascotKind) MascotTheme {
	switch kind {
	case MascotClaude:
		return MascotTheme{
			Label:          "Claude",
			RimTopLeft:     "#EFA98B",
			RimTopRight:    "#E29172",
			RimLeft:        "#CE7B5E",
			RimRight:       "#BA684C",
			RimBottomLeft:  "#C97658",
			RimBottomRight: "#B26044",
			GrooveDark:     "#5B2E22",
			BarFill:        "#FFCEB3",
			BarHighlight:   "#FFF1E6",
			Outline:        "#2B2432",
		}
	case MascotOpenAI:
		return MascotTheme{
			Label:          "GPT",
			RimTopLeft:     "#82D8C4",
			RimTopRight:    "#67C3AF",
			RimLeft:        "#4EA997",
			RimRight:       "#3B8F7E",
			RimBottomLeft:  "#489F8D",
			RimBottomRight: "#368575",
			GrooveDark:     "#1E4E46",
			BarFill:        "#B4F7E6",
			BarHighlight:   "#E8FFF9",
			Outline:        "#1E2E35",
		}
	case MascotDeepSeek:
		return MascotTheme{
			Label:          "DeepSeek",
			RimTopLeft:     "#78A7EE",
			RimTopRight:    "#5C8DD9",
			RimLeft:        "#4370BC",
			RimRight:       "#31589C",
			RimBottomLeft:  "#3E69B3",
			RimBottomRight: "#2D508F",
			GrooveDark:     "#1B325E",
			BarFill:        "#A9CEFF",
			BarHighlight:   "#E3F0FF",
			Outline:        "#1E273D",
		}
	case MascotQwen:
		return MascotTheme{
			Label:          "Qwen",
			RimTopLeft:     "#B8A2EB",
			RimTopRight:    "#9D86D6",
			RimLeft:        "#826BC0",
			RimRight:       "#6C55A8",
			RimBottomLeft:  "#7D66BA",
			RimBottomRight: "#654FA0",
			GrooveDark:     "#372863",
			BarFill:        "#D9C9FF",
			BarHighlight:   "#F3EDFF",
			Outline:        "#25213B",
		}
	case MascotGemini:
		// Signature periwinkle-blue left transitioning smoothly into sakura-pink right.
		return MascotTheme{
			Label:          "Gemini",
			RimTopLeft:     "#9EC0FA",
			RimTopRight:    "#E5B2CD",
			RimLeft:        "#6E97E0",
			RimRight:       "#D593B4",
			RimBottomLeft:  "#7C9EE0",
			RimBottomRight: "#C98EB0",
			GrooveDark:     "#343E6E",
			BarFill:        "#CAE0FF",
			BarHighlight:   "#FFEBF4",
			Outline:        "#242942",
		}
	case MascotGLM:
		return MascotTheme{
			Label:          "GLM",
			RimTopLeft:     "#A8DBF5",
			RimTopRight:    "#8AC4E5",
			RimLeft:        "#6AAACE",
			RimRight:       "#528FB5",
			RimBottomLeft:  "#63A1C7",
			RimBottomRight: "#4C86AB",
			GrooveDark:     "#234B69",
			BarFill:        "#D2F1FF",
			BarHighlight:   "#F0FAFF",
			Outline:        "#1F2D3E",
		}
	case MascotWorkBee:
		return MascotTheme{
			Label:          "WorkBee",
			RimTopLeft:     "#F7CC74",
			RimTopRight:    "#E5B153",
			RimLeft:        "#CF963A",
			RimRight:       "#B37B26",
			RimBottomLeft:  "#C98E34",
			RimBottomRight: "#A97322",
			GrooveDark:     "#573B14",
			BarFill:        "#FFE39E",
			BarHighlight:   "#FFF6DA",
			Outline:        "#2E2620",
		}
	default:
		return MascotTheme{
			Label:          "Agent",
			RimTopLeft:     "#A2AEDB",
			RimTopRight:    "#8996C7",
			RimLeft:        "#6E7BAE",
			RimRight:       "#596696",
			RimBottomLeft:  "#6774A6",
			RimBottomRight: "#525E8C",
			GrooveDark:     "#2B314D",
			BarFill:        "#CCD5FA",
			BarHighlight:   "#EDF0FF",
			Outline:        "#222638",
		}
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
		case strings.Contains(s, "qwen"),
			strings.Contains(s, "kimi"),
			strings.Contains(s, "moonshot"):
			return MascotQwen
		case strings.Contains(s, "glm"),
			strings.Contains(s, "zhipu"),
			strings.Contains(s, "chatglm"):
			return MascotGLM
		case strings.Contains(s, "workbee"),
			strings.Contains(s, "magpie"):
			return MascotWorkBee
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
	eyeGlow     string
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
	longHair    bool
	openSmile   bool
	clipboard   bool
	accessory   string
}

func paletteForMascot(kind MascotKind) mascotPalette {
	const inkCol = "#2E334B"
	switch kind {
	case MascotClaude:
		return mascotPalette{
			kind:       MascotClaude,
			hairTop:    "#DF8B6B",
			hairBottom: "#F4D5BC",
			hairDark:   "#B05E43",
			hairSheen:  "#FFD4BD",
			eyeMain:    "#6C3B2B",
			eyeGlow:    "#B86B51",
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
			accessory:  "claude_star",
		}
	case MascotOpenAI:
		return mascotPalette{
			kind:       MascotOpenAI,
			hairTop:    "#E2FAF4",
			hairBottom: "#93E2CE",
			hairDark:   "#59B39E",
			hairSheen:  "#FFFFFF",
			eyeMain:    "#287C6D",
			eyeGlow:    "#65C9B5",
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
			openSmile:  true,
			accessory:  "openai_knot",
		}
	case MascotDeepSeek:
		return mascotPalette{
			kind:        MascotDeepSeek,
			hairTop:     "#4E86E3",
			hairBottom:  "#2D59B0",
			hairDark:    "#1F4087",
			hairSheen:   "#98C2FF",
			eyeMain:     "#234994",
			eyeGlow:     "#5D94EB",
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
			longHair:    true,
			accessory:   "deepseek_whale",
		}
	case MascotQwen:
		return mascotPalette{
			kind:        MascotQwen,
			hairTop:     "#9980E3",
			hairBottom:  "#6E57BA",
			hairDark:    "#4D3B8F",
			hairSheen:   "#D4C4FF",
			eyeMain:     "#4D3A8F",
			eyeGlow:     "#927BE0",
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
			openSmile:   true,
			accessory:   "qwen_star",
		}
	case MascotGemini:
		return mascotPalette{
			kind:        MascotGemini,
			hairTop:     "#8BB7F7",
			hairBottom:  "#F2B6D2",
			hairDark:    "#6087CC",
			hairSheen:   "#E0EEFF",
			eyeMain:     "#3F5FA8",
			eyeGlow:     "#8CB2FA",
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
			accessory:   "gemini_spark",
		}
	case MascotGLM:
		return mascotPalette{
			kind:       MascotGLM,
			hairTop:    "#F2FAFF",
			hairBottom: "#B4DDF5",
			hairDark:   "#7AB1D4",
			hairSheen:  "#FFFFFF",
			eyeMain:    "#3275A8",
			eyeGlow:    "#7DC2ED",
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
			accessory:  "glm_diamond",
		}
	case MascotWorkBee:
		return mascotPalette{
			kind:       MascotWorkBee,
			hairTop:    "#FBD575",
			hairBottom: "#DF9A32",
			hairDark:   "#A86B18",
			hairSheen:  "#FFF2C2",
			eyeMain:    "#7A4D12",
			eyeGlow:    "#E6A83A",
			outfitMain: "#CF8E2B",
			outfitDark: "#9E6718",
			outfitTrim: "#FFF9E8",
			bowColor:   "#F5C249",
			accent:     "#FFE082",
			wallLeftA:  "#C2862F",
			wallLeftB:  "#DAA14A",
			wallRightA: "#DDA44C",
			wallRightB: "#EFC06E",
			floorA:     "#FAE2B2",
			floorB:     "#E8C482",
			deskTop:    "#FCE9C0",
			deskLeft:   "#E3C082",
			deskRight:  "#CCA666",
			ink:        "#3B2D1E",
			openSmile:  true,
			clipboard:  true,
			accessory:  "bee",
		}
	default:
		return mascotPalette{
			kind:        MascotDefault,
			hairTop:     "#B4BFE6",
			hairBottom:  "#7D89B8",
			hairDark:    "#55608C",
			hairSheen:   "#E6ECFF",
			eyeMain:     "#454F7D",
			eyeGlow:     "#8F9BD1",
			outfitMain:  "#6370A3",
			outfitDark:  "#485380",
			outfitTrim:  "#F7F9FF",
			bowColor:    "#98A5D9",
			accent:      "#E5B24C",
			wallLeftA:   "#6673A3",
			wallLeftB:   "#818EC2",
			wallRightA:  "#8491C4",
			wallRightB:  "#A2AEDB",
			floorA:      "#CED6F2",
			floorB:      "#AEBAE0",
			deskTop:     "#D9E0F7",
			deskLeft:    "#B2BDDD",
			deskRight:   "#98A4C9",
			ink:         inkCol,
			hasHeadband: true,
			accessory:   "hexclip",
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

func writeIsoPolygon(b *strings.Builder, fill, stroke string, strokeW, fillOpacity float64, pts ...[3]float64) {
	fmt.Fprintf(b, `<polygon points="%s" fill="%s"`, isoPolyPoints(pts...), fill)
	if fillOpacity > 0 && fillOpacity < 1 {
		fmt.Fprintf(b, ` fill-opacity="%.2f"`, fillOpacity)
	}
	if stroke != "" && strokeW > 0 {
		fmt.Fprintf(b, ` stroke="%s" stroke-width="%.1f" stroke-linejoin="round"`, stroke, strokeW)
	}
	b.WriteString(`/>`)
}

func writeIsoBox(b *strings.Builder, u1, u2, v1, v2, h1, h2 float64, topCol, leftCol, rightCol, stroke string) {
	writeIsoPolygon(b, leftCol, stroke, 1.4, 1,
		[3]float64{u1, v2, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u1, v2, h1})
	writeIsoPolygon(b, rightCol, stroke, 1.4, 1,
		[3]float64{u2, v1, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u2, v1, h1})
	writeIsoPolygon(b, topCol, stroke, 1.4, 1,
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
	blink := f == 3 && action != ActionBlocked && action != ActionInspecting

	var b strings.Builder
	b.Grow(9000)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 200" width="200" height="200">`)

	// Gradients for soft anime lighting on walls, floor, and hair tips.
	b.WriteString(`<defs>`)
	fmt.Fprintf(&b, `<linearGradient id="wl" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.wallLeftB, pal.wallLeftA)
	fmt.Fprintf(&b, `<linearGradient id="wr" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.wallRightA, pal.wallRightB)
	fmt.Fprintf(&b, `<linearGradient id="fl" x1="0" y1="0" x2="1" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.floorA, pal.floorB)
	fmt.Fprintf(&b, `<linearGradient id="hr" x1="0" y1="0" x2="0" y2="1"><stop offset="0%%" stop-color="%s"/><stop offset="70%%" stop-color="%s"/><stop offset="100%%" stop-color="%s"/></linearGradient>`, pal.hairTop, pal.hairTop, pal.hairBottom)
	b.WriteString(`</defs>`)

	// 1. Hollow 3D isometric cube room interior.
	renderIsometricRoom(&b, pal)

	// 2. Seated chibi AI-girl positioned cleanly inside the cube behind her desk.
	hx, hy := 96.0, 82.0+bobY
	if action == ActionInspecting {
		hx, hy = 100.0, 81.0+bobY
	} else if action == ActionThinking {
		hx, hy = 99.0, 81.0+bobY
	}
	renderChibiCharacter(&b, pal, action, hx, hy, bobY, f, blink)

	// 3. Foreground true-isometric desk, hands, and animated action props.
	renderIsometricActionScene(&b, pal, action, hx, hy, bobY, f)

	b.WriteString(`</svg>`)
	return []byte(b.String())
}

// renderIsometricRoom draws the three luminous gradient interior faces of the
// open isometric cube plus clean architectural corner crease lines.
func renderIsometricRoom(b *strings.Builder, pal mascotPalette) {
	L := isoCubeLen

	// Back-left wall (u = 0).
	writeIsoPolygon(b, "url(#wl)", "", 0, 1,
		[3]float64{0, 0, L}, [3]float64{0, 0, 0}, [3]float64{0, L, 0}, [3]float64{0, L, L})
	// Back-right wall (v = 0).
	writeIsoPolygon(b, "url(#wr)", "", 0, 1,
		[3]float64{0, 0, L}, [3]float64{L, 0, L}, [3]float64{L, 0, 0}, [3]float64{0, 0, 0})
	// Isometric floor (h = 0).
	writeIsoPolygon(b, "url(#fl)", "", 0, 1,
		[3]float64{0, 0, 0}, [3]float64{L, 0, 0}, [3]float64{L, L, 0}, [3]float64{0, L, 0})

	// Soft upper cavity shade strips along top ceiling rim for deep recessed look.
	writeIsoPolygon(b, "#161B2E", "", 0, 0.14,
		[3]float64{0, 0, L}, [3]float64{0, L, L}, [3]float64{0, L, L - 10}, [3]float64{0, 0, L - 10})
	writeIsoPolygon(b, "#161B2E", "", 0, 0.10,
		[3]float64{0, 0, L}, [3]float64{L, 0, L}, [3]float64{L, 0, L - 10}, [3]float64{0, 0, L - 10})

	// Clean crisp isometric corner seams (U0->C, C->U4, C->U2).
	x0, y0 := isoPt(0, 0, L)
	xc, yc := isoPt(0, 0, 0)
	xl, yl := isoPt(0, L, 0)
	xr, yr := isoPt(L, 0, 0)
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-opacity="0.34" stroke-width="1.6"/>`, x0, y0, xc, yc, pal.ink)
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-opacity="0.34" stroke-width="1.6"/>`, xc, yc, xl, yl, pal.ink)
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-opacity="0.34" stroke-width="1.6"/>`, xc, yc, xr, yr, pal.ink)

	// Soft ambient floor shadow directly behind/beneath character & desk.
	writeIsoPolygon(b, pal.ink, "", 0, 0.12,
		[3]float64{18, 22, 0}, [3]float64{88, 22, 0}, [3]float64{88, 88, 0}, [3]float64{18, 88, 0})
}

func renderChibiCharacter(b *strings.Builder, pal mascotPalette, action MascotAction, hx, hy, bobY float64, frame int, blink bool) {
	// Optional translucent bee wings behind WorkBee.
	if pal.accessory == "bee" {
		wingLift := [4]float64{0, -4.0, -1.2, -3.0}[frame]
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="16" ry="9" fill="#DCF4FF" fill-opacity="0.72" stroke="%s" stroke-width="1.4"/>`, hx-36, hy+28+wingLift, pal.ink)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="16" ry="9" fill="#DCF4FF" fill-opacity="0.72" stroke="%s" stroke-width="1.4"/>`, hx+36, hy+28+wingLift, pal.ink)
	}

	// 1. Flowing outlined back hair silhouette.
	renderBackHair(b, pal, hx, hy)

	// 2. Seated chibi maid/collared torso tucked cleanly behind desk.
	ty := hy + 28
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="2.1" stroke-linejoin="round"/>`,
		hx-24, ty+11, hx-22, ty-2, hx+22, ty-2, hx+24, ty+11,
		hx+29, ty+46, hx-29, ty+46, pal.outfitMain, pal.ink)
	// Crisp white apron front & ruffled shoulder straps.
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.5" stroke-linejoin="round"/>`,
		hx-15, ty+5, hx+15, ty+5, hx+19, ty+45, hx-19, ty+45, pal.outfitTrim, pal.ink)
	// Crisp white V-collar.
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.6" stroke-linejoin="round"/>`,
		hx-14, ty+2, hx, ty+14, hx+14, ty+2, hx+9, ty-1, hx, ty+7, hx-9, ty-1, pal.outfitTrim, pal.ink)
	// Cute neck ribbon bow + twin tails.
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.4" stroke-linejoin="round"/>`,
		hx-1, ty+11, hx-10, ty+7, hx-9, ty+16, pal.bowColor, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.4" stroke-linejoin="round"/>`,
		hx+1, ty+11, hx+10, ty+7, hx+9, ty+16, pal.bowColor, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.3" stroke-linejoin="round"/>`,
		hx-2, ty+12, hx-6, ty+22, hx-1, ty+20, pal.bowColor, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s" stroke="%s" stroke-width="1.3" stroke-linejoin="round"/>`,
		hx+2, ty+12, hx+6, ty+22, hx+1, ty+20, pal.bowColor, pal.ink)
	fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.8" fill="%s" stroke="%s" stroke-width="1.4"/>`, hx, ty+11.5, pal.bowColor, pal.ink)

	// 3. Plump round chibi anime head with clean warm dark ink contour.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="#FFF5EE" stroke="%s" stroke-width="2.1"/>`,
		hx-30, hy+3,
		hx-30, hy-20, hx-17, hy-29, hx, hy-29,
		hx+17, hy-29, hx+30, hy-20, hx+30, hy+3,
		hx+30, hy+21, hx+17, hy+29, hx, hy+29,
		hx-17, hy+29, hx-30, hy+21, hx-30, hy+3, pal.ink)

	// Soft rosy anime blush ovals under outer eyes.
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.2" ry="3.4" fill="#F8A3B0" fill-opacity="0.62"/>`, hx-19.5, hy+12)
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.2" ry="3.4" fill="#F8A3B0" fill-opacity="0.62"/>`, hx+19.5, hy+12)

	// 4. Expressive vertical oval anime eyes.
	ey := hy + 5.5
	eyeShiftX := 0.0
	if action == ActionInspecting {
		eyeShiftX = [4]float64{-1.0, 0.5, 1.5, 0.5}[frame]
	} else if action == ActionThinking {
		eyeShiftX = [4]float64{0.8, 1.4, 0.8, 0.2}[frame]
	}
	leftEyeX := hx - 12.0 + eyeShiftX
	rightEyeX := hx + 12.0 + eyeShiftX

	if blink {
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.6" stroke-linecap="round"/>`,
			leftEyeX-5, ey+1, leftEyeX, ey-3.5, leftEyeX+5, ey+1, pal.eyeMain)
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.6" stroke-linecap="round"/>`,
			rightEyeX-5, ey+1, rightEyeX, ey-3.5, rightEyeX+5, ey+1, pal.eyeMain)
	} else {
		drawAnimeEye(b, leftEyeX, ey, 4.5, 8.2, pal)
		drawAnimeEye(b, rightEyeX, ey, 4.5, 8.2, pal)
	}

	// Expressive chibi mouth.
	my := hy + 16.5
	switch {
	case action == ActionBlocked:
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.6" fill="#E37B84" stroke="%s" stroke-width="1.3"/>`, hx, my+0.5, pal.ink)
	case action == ActionRunning || action == ActionThinking || pal.openSmile:
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f Q%.1f %.1f %.1f %.1f Z" fill="#F2949C" stroke="%s" stroke-width="1.4" stroke-linejoin="round"/>`,
			hx-4.2, my-0.5, hx, my+0.5, hx+4.2, my-0.5, hx, my+5.5, hx-4.2, my-0.5, pal.ink)
	default:
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="1.8" stroke-linecap="round"/>`,
			hx-3.4, my, hx, my+2.8, hx+3.4, my, pal.ink)
	}

	// 5. Smooth layered outlined front hair crown & bangs.
	renderFrontHair(b, pal, hx, hy, frame)

	// 6. Optional white scalloped maid headband + signature brand hairclip.
	renderAccessory(b, pal, hx, hy, frame)
}

func drawAnimeEye(b *strings.Builder, cx, cy, rx, ry float64, pal mascotPalette) {
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="%s"/>`, cx, cy, rx, ry, pal.eyeMain)
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="%s" fill-opacity="0.62"/>`, cx, cy+ry*0.30, rx*0.66, ry*0.38, pal.eyeGlow)
	fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="#FFFFFF" fill-opacity="0.95"/>`, cx-rx*0.28, cy-ry*0.36, rx*0.38)
}

func renderBackHair(b *strings.Builder, pal mascotPalette, hx, hy float64) {
	bottomY := hy + 34
	if pal.longHair {
		bottomY = hy + 58
	}
	// Back hair volume with clean dark ink contour.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f L%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="2.1" stroke-linejoin="round"/>`,
		hx-37, hy-4,
		hx-40, hy-38, hx-22, hy-43, hx, hy-43,
		hx+22, hy-43, hx+40, hy-38, hx+37, hy-4,
		hx+45, hy+16, hx+46, bottomY-8, hx+34, bottomY,
		hx-34, bottomY,
		hx-46, bottomY-8, hx-45, hy+16, hx-37, hy-4,
		pal.ink)

	// Flared anime ear-wing side locks curving past cheeks.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="1.9" stroke-linejoin="round"/>`,
		hx-32, hy-6, hx-46, hy+6, hx-48, hy+20, hx-36, hy+24, hx-30, hy+18, hx-27, hy+10, hx-28, hy-2, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="1.9" stroke-linejoin="round"/>`,
		hx+32, hy-6, hx+46, hy+6, hx+48, hy+20, hx+36, hy+24, hx+30, hy+18, hx+27, hy+10, hx+28, hy-2, pal.ink)

	if pal.accessory == "bee" {
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="12" fill="url(#hr)" stroke="%s" stroke-width="2.0"/>`, hx-30, hy-27, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="12" fill="url(#hr)" stroke="%s" stroke-width="2.0"/>`, hx+30, hy-27, pal.ink)
	}
}

func renderFrontHair(b *strings.Builder, pal mascotPalette, hx, hy float64, frame int) {
	// Smooth curved anime dome and soft layered bangs with dark-indigo contour.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="2.0" stroke-linejoin="round"/>`,
		hx-33, hy+3,
		hx-35, hy-29, hx-18, hy-39, hx, hy-39,
		hx+18, hy-39, hx+35, hy-29, hx+33, hy+3,
		hx+30, hy-8, hx+25, hy-14, hx+20, hy-2,
		hx+17, hy-13, hx+10, hy-15, hx+5, hy-0.5,
		hx+1, hy-11, hx-3, hy-13, hx-7, hy-1.5,
		hx-12, hy-14, hx-20, hy-12, hx-22, hy-1.5,
		hx-27, hy-12, hx-31, hy-8, hx-33, hy+3,
		pal.ink)

	// Soft side cheek locks framing the round face.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="1.8" stroke-linejoin="round"/>`,
		hx-32, hy-3, hx-36, hy+15, hx-31, hy+26, hx-23, hy+30, hx-25, hy+18, hx-27, hy+8, hx-26, hy-3, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="url(#hr)" stroke="%s" stroke-width="1.8" stroke-linejoin="round"/>`,
		hx+32, hy-3, hx+36, hy+15, hx+31, hy+26, hx+23, hy+30, hx+25, hy+18, hx+27, hy+8, hx+26, hy-3, pal.ink)

	// Glossy anime hair highlight band across crown.
	fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="3.6" stroke-linecap="round" stroke-opacity="0.72"/>`,
		hx-17, hy-20, hx, hy-28, hx+17, hy-20, pal.hairSheen)

	// Cute curling ahoge swaying subtly across frames.
	ahogeDX := [4]float64{0, 2.2, 0.8, -1.5}[frame]
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="3.2" stroke-linecap="round"/>`,
		hx-1, hy-38, hx-5+ahogeDX, hy-48, hx-14+ahogeDX*1.3, hy-46, hx-16+ahogeDX*1.3, hy-40, pal.ink)
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="1.8" stroke-linecap="round"/>`,
		hx-1, hy-38, hx-5+ahogeDX, hy-48, hx-14+ahogeDX*1.3, hy-46, hx-16+ahogeDX*1.3, hy-40, pal.hairTop)
}

func renderAccessory(b *strings.Builder, pal mascotPalette, hx, hy float64, frame int) {
	// Ruffled white maid headband (DeepSeek, Qwen, Gemini, Default).
	if pal.hasHeadband {
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="10.2" stroke-linecap="round"/>`,
			hx-28, hy-19, hx-20, hy-43, hx+20, hy-43, hx+28, hy-19, pal.ink)
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="7.2" stroke-linecap="round"/>`,
			hx-28, hy-19, hx-20, hy-43, hx+20, hy-43, hx+28, hy-19)
		for _, pt := range [][2]float64{{-22, -29}, {-13, -35}, {0, -37}, {13, -35}, {22, -29}} {
			fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.0" fill="#FFFFFF" stroke="%s" stroke-width="1.4"/>`, hx+pt[0], hy+pt[1], pal.ink)
		}
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="4.4" stroke-linecap="round"/>`,
			hx-24, hy-21, hx-17, hy-39, hx+17, hy-39, hx+24, hy-21)
	}

	switch pal.accessory {
	case "claude_star":
		// Claude's signature 8-ray terracotta sunburst/asterisk hairclip on upper-left!
		cx, cy := hx-21, hy-17
		for _, d := range [][2]float64{{0, -7.5}, {5.4, -5.4}, {7.5, 0}, {5.4, 5.4}} {
			fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="3.2" stroke-linecap="round"/>`,
				cx-d[0], cy-d[1], cx+d[0], cy+d[1], pal.ink)
			fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#F7C39B" stroke-width="1.7" stroke-linecap="round"/>`,
				cx-d[0], cy-d[1], cx+d[0], cy+d[1])
		}
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.6" fill="#E68867" stroke="%s" stroke-width="1.2"/>`, cx, cy, pal.ink)

	case "openai_knot":
		// Mint OpenAI hexagonal rosette knot clip on upper-right!
		cx, cy := hx+22, hy-16
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="8.0" fill="#82E0C8" stroke="%s" stroke-width="1.8"/>`, cx, cy, pal.ink)
		for _, pt := range [][2]float64{{0, -4.2}, {3.6, -2.1}, {3.6, 2.1}, {0, 4.2}, {-3.6, 2.1}, {-3.6, -2.1}} {
			fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="none" stroke="%s" stroke-width="1.2"/>`, cx+pt[0], cy+pt[1], pal.ink)
		}
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="#E8FFF9"/>`, cx, cy)

	case "deepseek_whale":
		// Adorable mini blue DeepSeek whale hairclip on right bangs!
		cx, cy := hx+24, hy-14
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="#5D9AF2" stroke="%s" stroke-width="1.6" stroke-linejoin="round"/>`,
			cx-8, cy+2, cx-8, cy-6, cx+5, cy-7, cx+8, cy, cx+7, cy+6, cx-5, cy+7, cx-8, cy+2, pal.ink)
		// Cute little whale tail fin.
		fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="#5D9AF2" stroke="%s" stroke-width="1.4" stroke-linejoin="round"/>`,
			cx+7, cy-1, cx+13, cy-6, cx+12, cy+2, pal.ink)
		// Pale belly + tiny dot eye.
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="#E8F4FF" stroke-width="2.2" stroke-linecap="round"/>`,
			cx-5, cy+3.5, cx, cy+5, cx+4, cy+3.2)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="1.2" fill="%s"/>`, cx-3.5, cy-0.5, pal.ink)

	case "qwen_star":
		// Crisp white-lavender 5-point star hairpin on upper-right!
		cx, cy := hx+24, hy-16
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="#F2ECFF" stroke="%s" stroke-width="1.6" stroke-linejoin="round"/>`,
			cx, cy-8.5, cx+2.4, cy-2.8, cx+8.5, cy-2.2, cx+3.8, cy+1.8, cx+5.2, cy+7.8,
			cx, cy+4.4, cx-5.2, cy+7.8, cx-3.8, cy+1.8, cx-8.5, cy-2.2, cx-2.4, cy-2.8, pal.ink)

	case "gemini_spark":
		// Signature 4-point glowing Gemini diamond-star hairpin on upper-left!
		cx, cy := hx-24, hy-16
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f Q%.1f %.1f %.1f %.1f Q%.1f %.1f %.1f %.1f Q%.1f %.1f %.1f %.1f Z" fill="#BCE0FF" stroke="%s" stroke-width="1.6" stroke-linejoin="round"/>`,
			cx, cy-9.5, cx+1.5, cy-1.5, cx+9.5, cy, cx+1.5, cy+1.5, cx, cy+9.5,
			cx-1.5, cy+1.5, cx-9.5, cy, cx-1.5, cy-1.5, cx, cy-9.5, pal.ink)

	case "glm_diamond":
		// Crisp faceted sky-blue crystal diamond clip on upper-right!
		cx, cy := hx+24, hy-15
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="#9ED8FA" stroke="%s" stroke-width="1.7" stroke-linejoin="round"/>`,
			cx, cy-9.5, cx+6.8, cy, cx, cy+9.5, cx-6.8, cy, pal.ink)
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="#E8F8FF"/>`,
			cx, cy-7.5, cx+4.2, cy, cx-4.2, cy)

	case "bee":
		wiggle := [4]float64{0, 1.8, 0, -1.8}[frame]
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.4" stroke-linecap="round"/>`,
			hx-12, hy-35, hx-20, hy-47, hx-24+wiggle, hy-48, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3.8" fill="%s" stroke="%s" stroke-width="1.5"/>`, hx-24+wiggle, hy-48, pal.accent, pal.ink)
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.4" stroke-linecap="round"/>`,
			hx+12, hy-35, hx+20, hy-47, hx+24-wiggle, hy-48, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3.8" fill="%s" stroke="%s" stroke-width="1.5"/>`, hx+24-wiggle, hy-48, pal.accent, pal.ink)

	default:
		cx, cy := hx+24, hy-16
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s" stroke="%s" stroke-width="1.6" stroke-linejoin="round"/>`,
			cx, cy-7, cx+6, cy-3.5, cx+6, cy+3.5, cx, cy+7, cx-6, cy+3.5, cx-6, cy-3.5, pal.accent, pal.ink)
	}
}

// renderIsometricActionScene draws the foreground 3D isometric desk strictly
// aligned to the cube's 30-degree isometric axes, plus the animated chibi hands
// and props matching each live agent activity.
func renderIsometricActionScene(b *strings.Builder, pal mascotPalette, action MascotAction, hx, hy, bobY float64, frame int) {
	deskH := 26.0
	if action == ActionInspecting {
		deskH = 22.0
	}

	// Harmonious model-tinted foreground isometric desk slab filling the lower-front wedge.
	writeIsoBox(b, 48, 96, 26, 96, 0, deskH, pal.deskTop, pal.deskLeft, pal.deskRight, pal.ink)

	switch action {
	case ActionIdle:
		// Open hardcover book resting on the isometric desk (inspired by Claude!).
		// Subtle open-book spine & curved pages.
		writeIsoPolygon(b, "#8E5D46", pal.ink, 1.5, 1,
			[3]float64{56, 40, deskH + 1}, [3]float64{84, 40, deskH + 1},
			[3]float64{84, 76, deskH + 1}, [3]float64{56, 76, deskH + 1})
		// Left open page.
		writeIsoPolygon(b, "#FFFBF2", pal.ink, 1.4, 1,
			[3]float64{57, 42, deskH + 4}, [3]float64{70, 42, deskH + 2},
			[3]float64{70, 74, deskH + 2}, [3]float64{57, 74, deskH + 4})
		// Right open page.
		writeIsoPolygon(b, "#FFF6E5", pal.ink, 1.4, 1,
			[3]float64{70, 42, deskH + 2}, [3]float64{83, 42, deskH + 4},
			[3]float64{83, 74, deskH + 4}, [3]float64{70, 74, deskH + 2})
		// Tiny book text lines on both pages.
		writeIsoLine(b, [3]float64{60, 49, deskH + 3.5}, [3]float64{67, 49, deskH + 2.6}, "#A69382", 1.3)
		writeIsoLine(b, [3]float64{60, 56, deskH + 3.5}, [3]float64{67, 56, deskH + 2.6}, "#A69382", 1.3)
		writeIsoLine(b, [3]float64{60, 63, deskH + 3.5}, [3]float64{66, 63, deskH + 2.6}, "#A69382", 1.3)
		writeIsoLine(b, [3]float64{73, 49, deskH + 2.6}, [3]float64{80, 49, deskH + 3.5}, "#A69382", 1.3)
		writeIsoLine(b, [3]float64{73, 56, deskH + 2.6}, [3]float64{80, 56, deskH + 3.5}, "#A69382", 1.3)
		// Cute chibi hands resting gently on the open pages.
		lx, ly := isoPt(55, 65, deskH+5+bobY*0.3)
		rx, ry := isoPt(68, 42, deskH+5+bobY*0.3)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, lx, ly, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, rx, ry, pal.ink)

	case ActionRunning:
		// Sleek 3D isometric silver laptop angled toward her (inspired by GPT!).
		// Keyboard deck lying flat on desk.
		writeIsoPolygon(b, "#D4DCE6", pal.ink, 1.5, 1,
			[3]float64{58, 44, deskH + 1.5}, [3]float64{84, 44, deskH + 1.5},
			[3]float64{84, 72, deskH + 1.5}, [3]float64{58, 72, deskH + 1.5})
		// Keycap rows in isometric perspective.
		writeIsoLine(b, [3]float64{64, 50, deskH + 2}, [3]float64{79, 50, deskH + 2}, "#7F8BA0", 2.0)
		writeIsoLine(b, [3]float64{64, 57, deskH + 2}, [3]float64{79, 57, deskH + 2}, "#7F8BA0", 2.0)
		writeIsoLine(b, [3]float64{66, 64, deskH + 2}, [3]float64{77, 64, deskH + 2}, "#7F8BA0", 2.0)
		// Raised metallic silver laptop lid facing her along v=72 edge (front-left angled!).
		writeIsoPolygon(b, "#BDC8D6", pal.ink, 1.6, 1,
			[3]float64{56, 72, deskH + 1.5}, [3]float64{84, 72, deskH + 1.5},
			[3]float64{84, 78, deskH + 23}, [3]float64{56, 78, deskH + 23})
		// Subtle metallic emblem on laptop back lid.
		emX, emY := isoPt(70, 75, deskH+12.5)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.6" fill="#EBF2FA" stroke="%s" stroke-width="1.0"/>`, emX, emY, pal.ink)
		// Animated alternating typing hands!
		lh := [4]float64{4.5, 1.8, 4.5, 2.2}[frame]
		rh := [4]float64{1.8, 4.5, 2.2, 4.5}[frame]
		lx, ly := isoPt(60, 62, deskH+lh)
		rx, ry := isoPt(66, 48, deskH+rh)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, lx, ly, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, rx, ry, pal.ink)

	case ActionCoding:
		// Isometric paper or checklist clipboard + animated pen (inspired by DeepSeek & GLM!).
		if pal.clipboard {
			writeIsoPolygon(b, "#B8936C", pal.ink, 1.5, 1,
				[3]float64{54, 42, deskH + 1}, [3]float64{86, 42, deskH + 1},
				[3]float64{86, 78, deskH + 1}, [3]float64{54, 78, deskH + 1})
			// Clipboard clip at top edge.
			writeIsoPolygon(b, "#9AA6B8", pal.ink, 1.3, 1,
				[3]float64{65, 40, deskH + 3}, [3]float64{75, 40, deskH + 3},
				[3]float64{75, 45, deskH + 3}, [3]float64{65, 45, deskH + 3})
		}
		writeIsoPolygon(b, "#FFFFFF", pal.ink, 1.4, 1,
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
		// Animated chibi hand + pen writing on the paper!
		penU := [4]float64{67, 73, 77, 71}[frame]
		penV := [4]float64{54, 59, 65, 57}[frame]
		px, py := isoPt(penU, penV, deskH+2.5)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="4.2" stroke-linecap="round"/>`,
			px-12, py-18, px, py, pal.ink)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2.0" stroke-linecap="round"/>`,
			px-12, py-18, px-1, py-1.5, pal.accent)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, px-7, py-10, pal.ink)
		// Supporting hand steadying the paper.
		lx, ly := isoPt(53, 70, deskH+3.5)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.0" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, lx, ly, pal.ink)

	case ActionInspecting:
		// Round metallic-rimmed magnifying glass held directly over her left eye
		// visibly magnifying her iris (inspired by Gemini!).
		dx := [4]float64{-3.5, 0, 3.5, 0}[frame]
		dy := [4]float64{0, -1.6, 0, 1.0}[frame]
		lx := hx - 12.0 + dx
		ly := hy + 5.5 + dy
		// Handle + cute chibi holding hand.
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="6.8" stroke-linecap="round"/>`,
			lx-3, ly+16, lx-9, ly+36, pal.ink)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#9AA8C7" stroke-width="3.6" stroke-linecap="round"/>`,
			lx-3, ly+16, lx-9, ly+36)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="6.0" fill="#FFF5EE" stroke="%s" stroke-width="1.7"/>`, lx-6.5, ly+26, pal.ink)
		// Glossy translucent glass lens + double-rimmed metallic bezel.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="16.5" fill="#E3F2FF" fill-opacity="0.78" stroke="%s" stroke-width="4.8"/>`, lx, ly, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="15.0" fill="none" stroke="#DCE7FA" stroke-width="2.0"/>`, lx, ly)
		// Magnified iris clearly visible right inside the glass!
		drawAnimeEye(b, lx+0.5, ly, 6.8, 11.2, pal)
		// Crisp specular reflection arc on lens glass.
		fmt.Fprintf(b, `<path d="M%.1f %.1f A11 11 0 0 1 %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="2.4" stroke-linecap="round"/>`,
			lx-10, ly-4, lx-2, ly-11)
		// Cute second hand resting on the isometric desk edge.
		rx, ry := isoPt(66, 40, deskH+3.5+bobY*0.3)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, rx, ry, pal.ink)

	case ActionThinking:
		// Expressive open hands + floating translucent isometric holographic UI/code cards (inspired by Qwen!).
		lift := [4]float64{0, -2.5, 0, -1.2}[frame]
		// Raised chibi hands on both sides of the desk.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.4" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, hx-26, hy+35+lift, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.4" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, hx+26, hy+35-lift*0.5, pal.ink)

		// Floating translucent holographic code panel on left wall plane (u-aligned).
		h1 := 46.0 + lift
		writeIsoPolygon(b, "#D8E4FF", "#FFFFFF", 1.2, 0.42,
			[3]float64{10, 62, h1}, [3]float64{10, 88, h1}, [3]float64{10, 88, h1 + 22}, [3]float64{10, 62, h1 + 22})
		writeIsoLine(b, [3]float64{10, 66, h1 + 15}, [3]float64{10, 83, h1 + 15}, "#FFFFFF", 1.8)
		writeIsoLine(b, [3]float64{10, 66, h1 + 9}, [3]float64{10, 79, h1 + 9}, pal.accent, 1.6)

		// Lower front-left floating UI card.
		h2 := 28.0 - lift*0.6
		writeIsoPolygon(b, "#E6E0FF", "#FFFFFF", 1.2, 0.48,
			[3]float64{38, 66, h2}, [3]float64{38, 90, h2}, [3]float64{38, 90, h2 + 18}, [3]float64{38, 66, h2 + 18})
		writeIsoLine(b, [3]float64{38, 70, h2 + 11}, [3]float64{38, 86, h2 + 11}, "#FFFFFF", 1.6)
		writeIsoLine(b, [3]float64{38, 70, h2 + 6}, [3]float64{38, 81, h2 + 6}, pal.accent, 1.5)

		// Upper right floating code card.
		h3 := 52.0 - lift*0.8
		writeIsoPolygon(b, "#D8E4FF", "#FFFFFF", 1.2, 0.42,
			[3]float64{62, 12, h3}, [3]float64{86, 12, h3}, [3]float64{86, 12, h3 + 20}, [3]float64{62, 12, h3 + 20})
		writeIsoLine(b, [3]float64{66, 12, h3 + 13}, [3]float64{82, 12, h3 + 13}, "#FFFFFF", 1.7)
		writeIsoLine(b, [3]float64{66, 12, h3 + 7}, [3]float64{77, 12, h3 + 7}, pal.accent, 1.5)

		// Lower right floating mini card.
		h4 := 28.0 + lift*0.7
		writeIsoPolygon(b, "#E6E0FF", "#FFFFFF", 1.1, 0.44,
			[3]float64{72, 26, h4}, [3]float64{92, 26, h4}, [3]float64{92, 26, h4 + 16}, [3]float64{72, 26, h4 + 16})
		writeIsoLine(b, [3]float64{76, 26, h4 + 9}, [3]float64{88, 26, h4 + 9}, "#FFFFFF", 1.5)

	case ActionBlocked:
		// Isometric blocked sheet with semantic red cross + startled hands + clean red alert icon.
		writeIsoPolygon(b, "#FFF5F5", pal.ink, 1.4, 1,
			[3]float64{56, 44, deskH + 1.5}, [3]float64{84, 44, deskH + 1.5},
			[3]float64{84, 74, deskH + 1.5}, [3]float64{56, 74, deskH + 1.5})
		writeIsoLine(b, [3]float64{64, 52, deskH + 2}, [3]float64{76, 66, deskH + 2}, "#E5484D", 2.4)
		writeIsoLine(b, [3]float64{76, 52, deskH + 2}, [3]float64{64, 66, deskH + 2}, "#E5484D", 2.4)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, hx-24, hy+33, pal.ink)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="%s" stroke-width="1.6"/>`, hx+24, hy+33, pal.ink)
		ax, ay := isoPt(66, 10, 74+bobY)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="11.5" fill="#E5484D" stroke="%s" stroke-width="1.8"/>`, ax, ay, pal.ink)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#FFFFFF" stroke-width="2.8" stroke-linecap="round"/>`, ax, ay-5.5, ax, ay+1)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="1.7" fill="#FFFFFF"/>`, ax, ay+5.5)
	}
}
