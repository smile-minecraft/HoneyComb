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
// pixel-for-pixel with a painted outer 3D hexagonal bevel rim.
const MascotHexRadiusRatio = 96.0 / 100.0

// ListMascotKinds returns every supported AI-girl character kind in stable order.
func ListMascotKinds() []MascotKind {
	return []MascotKind{
		MascotGemini,
		MascotClaude,
		MascotOpenAI,
		MascotDeepSeek,
		MascotQwen,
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
	hairMain   string
	hairDark   string
	hairLight  string
	eyeMain    string
	eyeGlow    string
	outfitMain string
	outfitTrim string
	accent     string
	wallLeft   string
	wallRight  string
	floor      string
	accessory  string
}

func paletteForMascot(kind MascotKind) mascotPalette {
	switch kind {
	case MascotGemini:
		// Sapphire wavy hair with white frilly maid headband and side bow.
		return mascotPalette{
			hairMain:   "#3B66D4",
			hairDark:   "#24429A",
			hairLight:  "#7FA7FF",
			eyeMain:    "#2A50B5",
			eyeGlow:    "#6C97FA",
			outfitMain: "#293556",
			outfitTrim: "#F5F7FF",
			accent:     "#82A8FF",
			wallLeft:   "#2B2D45",
			wallRight:  "#363957",
			floor:      "#212236",
			accessory:  "headband",
		}
	case MascotClaude:
		// Warm terracotta bob with golden sunburst hairclip.
		return mascotPalette{
			hairMain:   "#CE6A48",
			hairDark:   "#8E3F24",
			hairLight:  "#F29E7E",
			eyeMain:    "#7A351D",
			eyeGlow:    "#D97D59",
			outfitMain: "#3D2B26",
			outfitTrim: "#F7E8D8",
			accent:     "#F2B86B",
			wallLeft:   "#352B36",
			wallRight:  "#423542",
			floor:      "#272029",
			accessory:  "sunburst",
		}
	case MascotOpenAI:
		// Emerald-teal twin-tails with geometric hexagonal hairpins.
		return mascotPalette{
			hairMain:   "#219B81",
			hairDark:   "#126150",
			hairLight:  "#64DBBE",
			eyeMain:    "#156655",
			eyeGlow:    "#4FC4AA",
			outfitMain: "#1F3331",
			outfitTrim: "#E5F8F3",
			accent:     "#6EE7CE",
			wallLeft:   "#25343B",
			wallRight:  "#2F424A",
			floor:      "#1C282E",
			accessory:  "twintails",
		}
	case MascotDeepSeek:
		// Ocean-cyan long hair with sleek silver wave hairclip.
		return mascotPalette{
			hairMain:   "#297CB8",
			hairDark:   "#174C75",
			hairLight:  "#6FC0F7",
			eyeMain:    "#1B5482",
			eyeGlow:    "#5AAEE8",
			outfitMain: "#1D2F42",
			outfitTrim: "#E6F4FF",
			accent:     "#80C8FF",
			wallLeft:   "#243042",
			wallRight:  "#2E3D54",
			floor:      "#1B2433",
			accessory:  "waveclip",
		}
	case MascotQwen:
		// Violet-lavender hair with star-diamond side ribbon.
		return mascotPalette{
			hairMain:   "#7B5CD1",
			hairDark:   "#4D3591",
			hairLight:  "#B59BF7",
			eyeMain:    "#4F3694",
			eyeGlow:    "#9B7FE8",
			outfitMain: "#2E2547",
			outfitTrim: "#F1EBFF",
			accent:     "#C6B0FF",
			wallLeft:   "#302A45",
			wallRight:  "#3C3557",
			floor:      "#241F36",
			accessory:  "ribbon",
		}
	case MascotWorkBee:
		// Honey-gold fluffy twin-buns with cute bee antennae and mini wings.
		return mascotPalette{
			hairMain:   "#DE9F2A",
			hairDark:   "#966310",
			hairLight:  "#FBD36B",
			eyeMain:    "#73480B",
			eyeGlow:    "#E6A832",
			outfitMain: "#382E22",
			outfitTrim: "#FFF4D4",
			accent:     "#F5C249",
			wallLeft:   "#36302B",
			wallRight:  "#443C35",
			floor:      "#282420",
			accessory:  "bee",
		}
	default:
		// Default neutral pearl-lilac AI-girl with HoneyComb hex hairclip.
		return mascotPalette{
			hairMain:   "#737AA3",
			hairDark:   "#494F70",
			hairLight:  "#AEB5DC",
			eyeMain:    "#444B6E",
			eyeGlow:    "#8C94BF",
			outfitMain: "#2D3042",
			outfitTrim: "#EEF0FA",
			accent:     "#E5A93C",
			wallLeft:   "#2D2C3F",
			wallRight:  "#38364F",
			floor:      "#222130",
			accessory:  "hexclip",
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

// writeIsoBox emits a 3D isometric box spanning [u1..u2] x [v1..v2] x [h1..h2]
// with top, front-left (v=v2), and front-right (u=u2) visible faces.
func writeIsoBox(b *strings.Builder, u1, u2, v1, v2, h1, h2 float64, topCol, leftCol, rightCol, stroke string) {
	// Front-left face (v = v2, faces down-left).
	writeIsoPolygon(b, leftCol, stroke, 1.0, 1,
		[3]float64{u1, v2, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u1, v2, h1})
	// Front-right face (u = u2, faces down-right).
	writeIsoPolygon(b, rightCol, stroke, 1.0, 1,
		[3]float64{u2, v1, h2}, [3]float64{u2, v2, h2}, [3]float64{u2, v2, h1}, [3]float64{u2, v1, h1})
	// Top face (h = h2).
	writeIsoPolygon(b, topCol, stroke, 1.0, 1,
		[3]float64{u1, v1, h2}, [3]float64{u2, v1, h2}, [3]float64{u2, v2, h2}, [3]float64{u1, v2, h2})
}

func writeIsoDashedLine(b *strings.Builder, a, c [3]float64, segments int, stroke string, opacity, width float64) {
	ax, ay := isoPt(a[0], a[1], a[2])
	cx, cy := isoPt(c[0], c[1], c[2])
	for i := 0; i < segments; i++ {
		t0 := float64(i) / float64(segments)
		t1 := (float64(i) + 0.54) / float64(segments)
		if t1 > 1 {
			t1 = 1
		}
		x0 := ax + (cx-ax)*t0
		y0 := ay + (cy-ay)*t0
		x1 := ax + (cx-ax)*t1
		y1 := ay + (cy-ay)*t1
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-opacity="%.2f" stroke-width="%.1f" stroke-linecap="round"/>`,
			x0, y0, x1, y1, stroke, opacity, width)
	}
}

// MascotSVG synthesises one crisp vector SVG frame of an isometric hexagonal
// cube room housing an animated chibi AI-girl in the requested character style
// and live action pose. Every emitted primitive is plain vector geometry
// compatible with MyGo's GPU SVG renderer and browsers alike.
func MascotSVG(kind MascotKind, action MascotAction, frame int) []byte {
	if frame < 0 {
		frame = 0
	}
	f := frame % MascotFrameCount
	pal := paletteForMascot(kind)

	// Gentle vertical breathing bob across frames.
	bobY := [4]float64{0, -1.8, 0, -0.9}[f]
	blink := f == 3 && action != ActionBlocked && action != ActionInspecting

	var b strings.Builder
	b.Grow(6400)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 200" width="200" height="200">`)

	// 1. Hollow 3D isometric cube room (3 interior faces + architectural details).
	renderIsometricRoom(&b, pal)

	// 2. Character seated inside the cube behind the isometric desk.
	hx, hy := 85.0, 74.0+bobY
	if action == ActionInspecting {
		hx, hy = 89.0, 72.0+bobY
	}
	renderChibiCharacter(&b, pal, action, hx, hy, bobY, f, blink)

	// 3. Foreground true-isometric desk, hands, and animated action props.
	renderIsometricActionScene(&b, pal, action, hx, hy, bobY, f)

	b.WriteString(`</svg>`)
	return []byte(b.String())
}

// renderIsometricRoom draws the three interior faces of the open isometric
// cube (back-left wall, back-right wall, floor), baseboards, subtle window/wall
// accents, and the dashed inner corner crease lines matching the sketch.
func renderIsometricRoom(b *strings.Builder, pal mascotPalette) {
	L := isoCubeLen

	// Back-left interior wall (u = 0).
	writeIsoPolygon(b, pal.wallLeft, "", 0, 1,
		[3]float64{0, 0, L}, [3]float64{0, 0, 0}, [3]float64{0, L, 0}, [3]float64{0, L, L})
	// Back-right interior wall (v = 0, catching top-left directional light).
	writeIsoPolygon(b, pal.wallRight, "", 0, 1,
		[3]float64{0, 0, L}, [3]float64{L, 0, L}, [3]float64{L, 0, 0}, [3]float64{0, 0, 0})
	// Isometric floor (h = 0).
	writeIsoPolygon(b, pal.floor, "", 0, 1,
		[3]float64{0, 0, 0}, [3]float64{L, 0, 0}, [3]float64{L, L, 0}, [3]float64{0, L, 0})

	// Subtle architectural baseboards grounding both walls onto the floor.
	writeIsoPolygon(b, "#171626", "", 0, 0.42,
		[3]float64{0, 0, 9}, [3]float64{0, L, 9}, [3]float64{0, L, 0}, [3]float64{0, 0, 0})
	writeIsoPolygon(b, "#1E1D30", "", 0, 0.34,
		[3]float64{0, 0, 9}, [3]float64{L, 0, 9}, [3]float64{L, 0, 0}, [3]float64{0, 0, 0})

	// Subtle isometric studio window panel on back-right wall to reinforce 3D perspective.
	writeIsoPolygon(b, "#FFFFFF", pal.accent, 0.8, 0.06,
		[3]float64{46, 0, 44}, [3]float64{82, 0, 44}, [3]float64{82, 0, 78}, [3]float64{46, 0, 78})
	// Subtle window mullion line along the wall's vertical axis.
	wx0, wy0 := isoPt(64, 0, 44)
	wx1, wy1 := isoPt(64, 0, 78)
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-opacity="0.22" stroke-width="1"/>`,
		wx0, wy0, wx1, wy1, pal.accent)

	// Subtle isometric floor mat aligned to the room axes.
	writeIsoPolygon(b, pal.accent, pal.accent, 0.8, 0.08,
		[3]float64{12, 16, 0}, [3]float64{84, 16, 0}, [3]float64{84, 86, 0}, [3]float64{12, 86, 0})

	// Crisp dashed cube corner crease lines (vertical U0->C, floor C->U4 and C->U2).
	writeIsoDashedLine(b, [3]float64{0, 0, L - 3}, [3]float64{0, 0, 2}, 7, "#B5B3D6", 0.45, 1.4)
	writeIsoDashedLine(b, [3]float64{0, 4, 0}, [3]float64{0, L - 4, 0}, 6, "#B5B3D6", 0.38, 1.3)
	writeIsoDashedLine(b, [3]float64{4, 0, 0}, [3]float64{L - 4, 0, 0}, 6, "#B5B3D6", 0.38, 1.3)

	// Ambient corner shadow beneath character's chair & desk.
	writeIsoPolygon(b, "#0D0C18", "", 0, 0.34,
		[3]float64{18, 22, 0}, [3]float64{92, 22, 0}, [3]float64{92, 88, 0}, [3]float64{18, 88, 0})
}

func renderChibiCharacter(b *strings.Builder, pal mascotPalette, action MascotAction, hx, hy, bobY float64, frame int, blink bool) {
	// Optional translucent bee wings behind WorkBee.
	if pal.accessory == "bee" {
		wingLift := [4]float64{0, -4.0, -1.2, -3.0}[frame]
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="16" ry="9" fill="#CBE6F0" fill-opacity="0.62"/>`, hx-36, hy+28+wingLift)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="16" ry="9" fill="#CBE6F0" fill-opacity="0.62"/>`, hx+36, hy+28+wingLift)
	}

	// 1. Flowing back hair silhouette (soft wavy anime volume).
	renderBackHair(b, pal, hx, hy)

	// 2. Seated chibi torso & shoulders tucked behind desk.
	ty := hy + 28
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s"/>`,
		hx-23, ty+10, hx-22, ty-2, hx+22, ty-2, hx+23, ty+10,
		hx+27, ty+42, hx-27, ty+42, pal.outfitMain)
	// Crisp white collar & accent tie/ribbon.
	fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s"/>`,
		hx-12, ty+2, hx, ty+14, hx+12, ty+2, hx+8, ty, hx, ty+8, hx-8, ty, pal.outfitTrim)
	fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3" fill="%s"/>`, hx, ty+12, pal.accent)

	// 3. Soft round chibi anime head (warm cream skin, gentle rounded cheeks).
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="#FFF6F0"/>`,
		hx-29, hy+2,
		hx-29, hy-19, hx-16, hy-28, hx, hy-28,
		hx+16, hy-28, hx+29, hy-19, hx+29, hy+2,
		hx+29, hy+20, hx+16, hy+28, hx, hy+28,
		hx-16, hy+28, hx-29, hy+20, hx-29, hy+2)

	// Soft rosy anime blush ovals under outer corners of eyes.
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.0" ry="3.2" fill="#F7A0AC" fill-opacity="0.56"/>`, hx-19, hy+11)
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.0" ry="3.2" fill="#F7A0AC" fill-opacity="0.56"/>`, hx+21, hy+11)

	// 4. Expressive vertical oval anime eyes (inspired directly by reference art!).
	ey := hy + 4.5
	eyeShiftX := 1.2 // slight cute 3/4 glance toward isometric desk
	if action == ActionInspecting {
		eyeShiftX = [4]float64{-1.2, 0.5, 2.2, 0.5}[frame]
	} else if action == ActionThinking {
		eyeShiftX = [4]float64{2.0, 2.8, 2.0, 1.0}[frame]
	}
	leftEyeX := hx - 11.5 + eyeShiftX
	rightEyeX := hx + 12.5 + eyeShiftX

	if blink {
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.8" stroke-linecap="round"/>`,
			leftEyeX-5, ey+1, leftEyeX, ey-3.5, leftEyeX+5, ey+1, pal.eyeMain)
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="2.8" stroke-linecap="round"/>`,
			rightEyeX-5, ey+1, rightEyeX, ey-3.5, rightEyeX+5, ey+1, pal.eyeMain)
	} else {
		// Left eye (rich vertical capsule with lower soft iris glow & upper catchlight).
		drawAnimeEye(b, leftEyeX, ey, 4.4, 8.2, pal)
		// Right eye.
		drawAnimeEye(b, rightEyeX, ey, 4.4, 8.2, pal)
	}

	if action == ActionBlocked {
		// Tiny worried "o" mouth when blocked.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.2" fill="#C97676"/>`, hx+1, hy+16)
	}

	// 5. Smooth layered front hair crown, swept bangs, and curling ahoge.
	renderFrontHair(b, pal, hx, hy, frame)

	// 6. Signature model hair accessory (scalloped maid headband, sunburst clip, etc.).
	renderAccessory(b, pal, hx, hy, frame)
}

func drawAnimeEye(b *strings.Builder, cx, cy, rx, ry float64, pal mascotPalette) {
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="%s"/>`, cx, cy, rx, ry, pal.eyeMain)
	// Soft lighter lower iris highlight for luminous anime feel.
	fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="%s" fill-opacity="0.58"/>`, cx, cy+ry*0.32, rx*0.66, ry*0.38, pal.eyeGlow)
	// Crisp top catchlight.
	fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="#FFFFFF" fill-opacity="0.92"/>`, cx-rx*0.30, cy-ry*0.38, rx*0.36)
}

func renderBackHair(b *strings.Builder, pal mascotPalette, hx, hy float64) {
	// Lush flowing wavy back hair framing head and shoulders.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f L%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx-37, hy-4,
		hx-40, hy-38, hx-22, hy-43, hx, hy-43,
		hx+22, hy-43, hx+40, hy-38, hx+37, hy-4,
		hx+44, hy+24, hx+42, hy+46, hx+30, hy+56,
		hx-30, hy+56,
		hx-42, hy+46, hx-44, hy+24, hx-37, hy-4,
		pal.hairDark)

	// Cute flared anime ear-wing hair tufts curving out past the cheeks (matching reference!).
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx-31, hy-8, hx-45, hy+4, hx-46, hy+19, hx-35, hy+24, hx-30, hy+18, hx-26, hy+10, hx-27, hy-2, pal.hairMain)
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx+31, hy-8, hx+45, hy+4, hx+46, hy+19, hx+35, hy+24, hx+30, hy+18, hx+26, hy+10, hx+27, hy-2, pal.hairMain)

	switch pal.accessory {
	case "twintails":
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
			hx-33, hy-16, hx-52, hy-6, hx-54, hy+26, hx-44, hy+46, hx-36, hy+38, hx-31, hy+20, hx-29, hy+2, pal.hairMain)
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
			hx+33, hy-16, hx+52, hy-6, hx+54, hy+26, hx+44, hy+46, hx+36, hy+38, hx+31, hy+20, hx+29, hy+2, pal.hairMain)
	case "bee":
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="12.5" fill="%s"/>`, hx-30, hy-26, pal.hairMain)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="12.5" fill="%s"/>`, hx+30, hy-26, pal.hairMain)
	case "ribbon":
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
			hx+31, hy-14, hx+50, hy-4, hx+54, hy+26, hx+43, hy+46, hx+36, hy+38, hx+31, hy+18, hx+29, hy+4, pal.hairMain)
	}
}

func renderFrontHair(b *strings.Builder, pal mascotPalette, hx, hy float64, frame int) {
	// Smooth curved anime dome and gently tapered front bangs (zero jagged edges).
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx-32, hy+2,
		hx-34, hy-28, hx-17, hy-38, hx, hy-38,
		hx+17, hy-38, hx+34, hy-28, hx+32, hy+2,
		hx+29, hy-8, hx+24, hy-14, hx+19, hy-3,
		hx+17, hy-13, hx+10, hy-15, hx+5, hy-1,
		hx+1, hy-11, hx-3, hy-13, hx-7, hy-2,
		hx-12, hy-14, hx-20, hy-12, hx-22, hy-2,
		hx-26, hy-12, hx-30, hy-8, hx-32, hy+2,
		pal.hairMain)

	// Long soft side cheek locks framing the jawline.
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx-31, hy-4, hx-34, hy+14, hx-30, hy+25, hx-23, hy+29, hx-25, hy+18, hx-26, hy+8, hx-25, hy-4, pal.hairMain)
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f Z" fill="%s"/>`,
		hx+31, hy-4, hx+34, hy+14, hx+30, hy+25, hx+23, hy+29, hx+25, hy+18, hx+26, hy+8, hx+25, hy-4, pal.hairMain)

	// Soft anime specular crown sheen.
	fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="3.2" stroke-linecap="round" stroke-opacity="0.65"/>`,
		hx-18, hy-21, hx, hy-29, hx+18, hy-21, pal.hairLight)

	// Graceful curling ahoge on top (animated gentle sway).
	ahogeDX := [4]float64{0, 2.6, 1.0, -1.8}[frame]
	fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="3.8" stroke-linecap="round"/>`,
		hx-1, hy-37, hx-6+ahogeDX, hy-50, hx-17+ahogeDX*1.3, hy-47, hx-19+ahogeDX*1.4, hy-40, pal.hairMain)
}

func renderAccessory(b *strings.Builder, pal mascotPalette, hx, hy float64, frame int) {
	switch pal.accessory {
	case "headband":
		// Frilly white maid headband arching across crown + blue side bow (matching reference art!).
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="#DCE3F7" stroke-width="8.5" stroke-linecap="round"/>`,
			hx-28, hy-19, hx-20, hy-42, hx+20, hy-42, hx+28, hy-19)
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="6.2" stroke-linecap="round"/>`,
			hx-28, hy-20, hx-20, hy-43, hx+20, hy-43, hx+28, hy-20)
		// Soft lace scallops along the headband.
		for _, pt := range [][2]float64{{-22, -28}, {-12, -34}, {0, -36}, {12, -34}, {22, -28}} {
			fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3.6" fill="#FFFFFF"/>`, hx+pt[0], hy+pt[1])
		}
		// Cute sapphire side bow on right ear lock.
		fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s"/>`,
			hx+27, hy-12, hx+38, hy-18, hx+35, hy-7, pal.accent)
		fmt.Fprintf(b, `<path d="M%.1f %.1f L%.1f %.1f L%.1f %.1f Z" fill="%s"/>`,
			hx+27, hy-12, hx+35, hy-3, hx+29, hy-1, pal.hairLight)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.8" fill="%s"/>`, hx+28, hy-12, pal.hairMain)

	case "sunburst":
		cx, cy := hx-21, hy-19
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.2" fill="%s"/>`, cx, cy, pal.accent)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-linecap="round"/>`, cx-7, cy, cx+7, cy, pal.accent)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-linecap="round"/>`, cx, cy-7, cx, cy+7, pal.accent)

	case "twintails":
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
			hx-29, hy-22, hx-24, hy-19, hx-24, hy-13, hx-29, hy-10, hx-34, hy-13, hx-34, hy-19, pal.outfitTrim)
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
			hx+29, hy-22, hx+34, hy-19, hx+34, hy-13, hx+29, hy-10, hx+24, hy-13, hx+24, hy-19, pal.outfitTrim)

	case "waveclip":
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="3.5" stroke-linecap="round"/>`,
			hx+16, hy-19, hx+23, hy-24, hx+30, hy-17, pal.outfitTrim)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="2.8" fill="%s"/>`, hx+30, hy-17, pal.accent)

	case "ribbon":
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
			hx+29, hy-22, hx+37, hy-15, hx+29, hy-8, hx+21, hy-15, pal.accent)

	case "bee":
		wiggle := [4]float64{0, 1.8, 0, -1.8}[frame]
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="#382E22" stroke-width="2.4" stroke-linecap="round"/>`,
			hx-12, hy-34, hx-20, hy-46, hx-24+wiggle, hy-47)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3.5" fill="%s"/>`, hx-24+wiggle, hy-47, pal.accent)
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="#382E22" stroke-width="2.4" stroke-linecap="round"/>`,
			hx+12, hy-34, hx+20, hy-46, hx+24-wiggle, hy-47)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="3.5" fill="%s"/>`, hx+24-wiggle, hy-47, pal.accent)

	default:
		// Classic white scalloped headband + golden HoneyComb hex hairclip.
		fmt.Fprintf(b, `<path d="M%.1f %.1f C%.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="#EEF0FA" stroke-width="5.2" stroke-linecap="round"/>`,
			hx-27, hy-19, hx-19, hy-41, hx+19, hy-41, hx+27, hy-19)
		fmt.Fprintf(b, `<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
			hx+24, hy-22, hx+29, hy-19, hx+29, hy-13, hx+24, hy-10, hx+19, hy-13, hx+19, hy-19, pal.accent)
	}
}

// renderIsometricActionScene draws the 3D isometric desk strictly aligned to
// the cube's 30-degree isometric axes, plus the animated action props & hands.
func renderIsometricActionScene(b *strings.Builder, pal mascotPalette, action MascotAction, hx, hy, bobY float64, frame int) {
	// Desk geometry: sits in the lower-right front half of the cube room
	// (u in [44..92], v in [22..86]), leaving the character clearly seated
	// behind the back-left edge (u=44) facing down-right toward her work!
	deskH := 28.0
	if action == ActionInspecting {
		deskH = 22.0
	}
	// Three visible isometric desk legs reaching the floor (h=0).
	writeIsoBox(b, 46, 51, 79, 84, 0, deskH-6, "#BFB5A6", "#9E9486", "#877E71", "")
	writeIsoBox(b, 85, 90, 79, 84, 0, deskH-6, "#BFB5A6", "#9E9486", "#877E71", "")
	writeIsoBox(b, 85, 90, 24, 29, 0, deskH-6, "#BFB5A6", "#9E9486", "#877E71", "")
	// Main 3D isometric tabletop slab (top + shaded left & right front aprons).
	writeIsoBox(b, 44, 92, 22, 86, deskH-6, deskH, "#EFEAE0", "#D1C8BA", "#B5AB9B", "#8C8275")

	switch action {
	case ActionCoding:
		// Isometric paper/code pad lying flat on the desk (strictly parallel to cube axes!).
		writeIsoPolygon(b, "#FFFFFF", "#B8AFA2", 1.1, 1,
			[3]float64{52, 42, deskH + 0.5},
			[3]float64{82, 42, deskH + 0.5},
			[3]float64{82, 74, deskH + 0.5},
			[3]float64{52, 74, deskH + 0.5})
		// Progressive animated code lines drawn in isometric coordinates across frames.
		lineLen := [4]float64{10, 16, 22, 20}[frame]
		writeIsoLine(b, [3]float64{58, 49, deskH + 0.8}, [3]float64{58 + lineLen, 49, deskH + 0.8}, pal.hairMain, 2.0)
		if frame >= 1 {
			writeIsoLine(b, [3]float64{58, 56, deskH + 0.8}, [3]float64{58 + lineLen*0.85, 56, deskH + 0.8}, "#787E96", 1.8)
		}
		if frame >= 2 {
			writeIsoLine(b, [3]float64{58, 63, deskH + 0.8}, [3]float64{74, 63, deskH + 0.8}, "#787E96", 1.8)
		}
		// Animated chibi hand + pen writing on the isometric paper!
		penU := [4]float64{64, 71, 75, 68}[frame]
		penV := [4]float64{51, 56, 62, 54}[frame]
		px, py := isoPt(penU, penV, deskH+1)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="3.2" stroke-linecap="round"/>`,
			px-11, py-16, px, py, pal.hairDark)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, px-7, py-9)
		// Supporting left hand resting on desk edge.
		lx, ly := isoPt(48, 70, deskH+2)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, lx, ly)
		// Cute little ceramic mug on right corner of isometric desk (just like the sketch!).
		mx, my := isoPt(78, 30, deskH+3)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.2" ry="3.8" fill="#FFFFFF" stroke="#B5ACA0" stroke-width="1.3"/>`, mx, my)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="4.2" ry="2.2" fill="%s" fill-opacity="0.55"/>`, mx, my, pal.accent)

	case ActionInspecting:
		// Isometric diff sheet on the desk that she is closely inspecting.
		writeIsoPolygon(b, "#FFFFFF", "#B8AFA2", 1.1, 1,
			[3]float64{54, 44, deskH + 0.5},
			[3]float64{82, 44, deskH + 0.5},
			[3]float64{82, 74, deskH + 0.5},
			[3]float64{54, 74, deskH + 0.5})
		writeIsoLine(b, [3]float64{60, 52, deskH + 0.8}, [3]float64{76, 52, deskH + 0.8}, "#34D399", 2.0)
		writeIsoLine(b, [3]float64{60, 60, deskH + 0.8}, [3]float64{74, 60, deskH + 0.8}, "#F87171", 2.0)
		writeIsoLine(b, [3]float64{60, 67, deskH + 0.8}, [3]float64{78, 67, deskH + 0.8}, "#787E96", 1.6)
		// Magnifying glass held directly over her eye, visibly magnifying it (matching bottom cube in sketch!).
		dx := [4]float64{-4.5, 0, 4.5, 0}[frame]
		dy := [4]float64{0, -1.8, 0, 1.2}[frame]
		lx := hx - 10.5 + dx
		ly := hy + 4.5 + dy
		// Handle & cute chibi hand holding the magnifying glass.
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="5.6" stroke-linecap="round"/>`,
			lx-3, ly+14, lx-9, ly+34, pal.hairDark)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.6" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, lx-6, ly+25)
		// Circular tinted glass lens.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="15.5" fill="#D9F0FF" fill-opacity="0.55" stroke="%s" stroke-width="3.6"/>`, lx, ly, pal.hairDark)
		// Magnified cute anime eye visible right inside the glass lens!
		drawAnimeEye(b, lx+0.6, ly, 6.2, 10.6, pal)
		// Crisp glass highlight arc.
		fmt.Fprintf(b, `<path d="M%.1f %.1f A10 10 0 0 1 %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="2.2" stroke-linecap="round"/>`,
			lx-9, ly-4, lx-2, ly-10)
		// Other hand resting on the isometric desk edge.
		rx, ry := isoPt(50, 66, deskH+2)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, rx, ry)

	case ActionThinking:
		// Isometric plan blueprint spread across the desk.
		writeIsoPolygon(b, "#263659", "#6990D6", 1.1, 0.95,
			[3]float64{52, 36, deskH + 0.5},
			[3]float64{84, 36, deskH + 0.5},
			[3]float64{84, 74, deskH + 0.5},
			[3]float64{52, 74, deskH + 0.5})
		// Mini blueprint grid lines in isometric space.
		writeIsoLine(b, [3]float64{58, 44, deskH + 0.8}, [3]float64{76, 44, deskH + 0.8}, pal.accent, 1.8)
		writeIsoLine(b, [3]float64{58, 54, deskH + 0.8}, [3]float64{72, 54, deskH + 0.8}, "#A8C6FF", 1.5)
		writeIsoLine(b, [3]float64{58, 64, deskH + 0.8}, [3]float64{78, 64, deskH + 0.8}, "#A8C6FF", 1.5)
		// Thoughtful chibi hand touching chin.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.4" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, hx-10, hy+28)
		// Floating isometric mini thought dots drifting toward back-right wall.
		for i := 0; i < 3; i++ {
			active := i == frame%3
			r := 2.6
			op := 0.48
			if active {
				r = 3.9
				op = 0.96
			}
			tx, ty := isoPt(42+float64(i)*12, 8, 64+float64(i)*7+bobY)
			fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" fill-opacity="%.2f"/>`, tx, ty, r, pal.accent, op)
		}

	case ActionRunning:
		// True 3D isometric open laptop sitting on the desk!
		// Keyboard deck lying flat on desk.
		writeIsoPolygon(b, "#2D344A", "#525D7D", 1.1, 1,
			[3]float64{54, 42, deskH + 1},
			[3]float64{78, 42, deskH + 1},
			[3]float64{78, 68, deskH + 1},
			[3]float64{54, 68, deskH + 1})
		// Upright isometric laptop lid along u=78 facing the AI-girl.
		writeIsoPolygon(b, "#181D2B", "#5A668A", 1.3, 1,
			[3]float64{78, 42, deskH + 1},
			[3]float64{82, 42, deskH + 21},
			[3]float64{82, 68, deskH + 21},
			[3]float64{78, 68, deskH + 1})
		// Animated progress bar lines glowing cleanly on the isometric lid.
		barV := [4]float64{52, 58, 64, 60}[frame]
		writeIsoLine(b, [3]float64{80.6, 46, deskH + 14}, [3]float64{80.6, barV, deskH + 14}, pal.accent, 2.2)
		writeIsoLine(b, [3]float64{80.6, 46, deskH + 9}, [3]float64{80.6, 62 - (barV-50)*0.4, deskH + 9}, "#5EEAD4", 2.0)
		// Alternating animated typing hands over the isometric keyboard!
		lh := [4]float64{4, 1.5, 4, 2}[frame]
		rh := [4]float64{1.5, 4, 2, 4}[frame]
		lx, ly := isoPt(56, 62, deskH+lh)
		rx, ry := isoPt(60, 48, deskH+rh)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, lx, ly)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, rx, ry)

	case ActionBlocked:
		// Isometric blocked log sheet with red error cross on desk.
		writeIsoPolygon(b, "#3A2229", "#E5484D", 1.1, 0.95,
			[3]float64{54, 42, deskH + 0.5},
			[3]float64{82, 42, deskH + 0.5},
			[3]float64{82, 72, deskH + 0.5},
			[3]float64{54, 72, deskH + 0.5})
		writeIsoLine(b, [3]float64{62, 50, deskH + 0.8}, [3]float64{74, 64, deskH + 0.8}, "#F87171", 2.2)
		writeIsoLine(b, [3]float64{74, 50, deskH + 0.8}, [3]float64{62, 64, deskH + 0.8}, "#F87171", 2.2)
		// Raised startled hands above the desk + crisp red exclamation alert badge.
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, hx-22, hy+30)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="5.2" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, hx+24, hy+30)
		ax, ay := isoPt(64, 12, 72+bobY)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="11.5" fill="#E5484D"/>`, ax, ay)
		fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#FFFFFF" stroke-width="2.8" stroke-linecap="round"/>`, ax, ay-5.5, ax, ay+1)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="1.7" fill="#FFFFFF"/>`, ax, ay+5.2)

	default:
		// ActionIdle: relaxed chibi hands resting on desk + warm cup with gentle animated steam.
		lx, ly := isoPt(52, 66, deskH+2)
		rx, ry := isoPt(58, 48, deskH+2)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, lx, ly)
		fmt.Fprintf(b, `<circle cx="%.1f" cy="%.1f" r="4.8" fill="#FFF6F0" stroke="#D9C3B4" stroke-width="1.2"/>`, rx, ry)
		mx, my := isoPt(74, 34, deskH+3)
		fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="6.5" ry="3.8" fill="#FFFFFF" stroke="#B5ACA0" stroke-width="1.3"/>`, mx, my)
		steamShift := [4]float64{0, -2.0, -3.5, -1.5}[frame]
		fmt.Fprintf(b, `<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="#E5E7F5" stroke-opacity="0.65" stroke-width="1.6" stroke-linecap="round"/>`,
			mx-1, my-4+steamShift, mx-3, my-9+steamShift, mx+1, my-13+steamShift)
	}
}

func writeIsoLine(b *strings.Builder, a, c [3]float64, stroke string, width float64) {
	ax, ay := isoPt(a[0], a[1], a[2])
	cx, cy := isoPt(c[0], c[1], c[2])
	fmt.Fprintf(b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%.1f" stroke-linecap="round"/>`,
		ax, ay, cx, cy, stroke, width)
}
