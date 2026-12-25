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
// hexagon cell based on live agent activity.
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
	eyeColor   string
	outfitMain string
	outfitTrim string
	accent     string
	accessory  string
}

func paletteForMascot(kind MascotKind) mascotPalette {
	switch kind {
	case MascotGemini:
		// Sapphire wavy hair with white frilly maid headband and side bow.
		return mascotPalette{
			hairMain:   "#355EC9",
			hairDark:   "#203C8F",
			hairLight:  "#6B93F2",
			eyeColor:   "#234296",
			outfitMain: "#293556",
			outfitTrim: "#F5F7FF",
			accent:     "#82A8FF",
			accessory:  "headband",
		}
	case MascotClaude:
		// Warm terracotta bob with golden sunburst hairclip.
		return mascotPalette{
			hairMain:   "#C96846",
			hairDark:   "#8C3E24",
			hairLight:  "#EB9675",
			eyeColor:   "#6E301B",
			outfitMain: "#3D2B26",
			outfitTrim: "#F7E6D5",
			accent:     "#F2B86B",
			accessory:  "sunburst",
		}
	case MascotOpenAI:
		// Emerald-teal twin-tails with geometric hexagonal hairpins.
		return mascotPalette{
			hairMain:   "#1F967D",
			hairDark:   "#125E4E",
			hairLight:  "#58CFB5",
			eyeColor:   "#145E4E",
			outfitMain: "#1F3331",
			outfitTrim: "#E3F7F2",
			accent:     "#6EE7CE",
			accessory:  "twintails",
		}
	case MascotDeepSeek:
		// Ocean-cyan long hair with sleek silver wave hairclip.
		return mascotPalette{
			hairMain:   "#2777B0",
			hairDark:   "#174B73",
			hairLight:  "#69B5EB",
			eyeColor:   "#1A4F78",
			outfitMain: "#1D2F42",
			outfitTrim: "#E5F3FF",
			accent:     "#80C8FF",
			accessory:  "waveclip",
		}
	case MascotQwen:
		// Violet-lavender hair with star-diamond side ribbon.
		return mascotPalette{
			hairMain:   "#7557C9",
			hairDark:   "#4B348C",
			hairLight:  "#AD93F5",
			eyeColor:   "#49328A",
			outfitMain: "#2E2547",
			outfitTrim: "#F1EBFF",
			accent:     "#C6B0FF",
			accessory:  "ribbon",
		}
	case MascotWorkBee:
		// Honey-gold fluffy twin-buns with cute bee antennae and mini wings.
		return mascotPalette{
			hairMain:   "#D99B2E",
			hairDark:   "#966312",
			hairLight:  "#F7CA63",
			eyeColor:   "#6B430C",
			outfitMain: "#382E22",
			outfitTrim: "#FFF3D1",
			accent:     "#F5C249",
			accessory:  "bee",
		}
	default:
		// Default neutral pearl-lilac AI-girl with HoneyComb hex hairclip.
		return mascotPalette{
			hairMain:   "#6E7499",
			hairDark:   "#484D6B",
			hairLight:  "#A5ABD1",
			eyeColor:   "#3F4566",
			outfitMain: "#2D3042",
			outfitTrim: "#EEF0FA",
			accent:     "#E5A93C",
			accessory:  "hexclip",
		}
	}
}

// MascotSVG synthesises one crisp vector SVG frame of a chibi AI-girl in the
// requested character style and action pose. Every generated SVG uses plain
// vector paths, circles and rects compatible with MyGo's GPU SVG renderer.
func MascotSVG(kind MascotKind, action MascotAction, frame int) []byte {
	if frame < 0 {
		frame = 0
	}
	f := frame % MascotFrameCount
	pal := paletteForMascot(kind)

	// Gentle vertical breathing bob across frames.
	bobY := [4]float64{0, -1.6, 0, -0.8}[f]
	blink := f == 3 && action != ActionBlocked

	var b strings.Builder
	b.Grow(3200)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 160 160" width="160" height="160">`)

	// Optional WorkBee translucent back wings.
	if pal.accessory == "bee" {
		wingLift := [4]float64{0, -3.5, -1, -2.5}[f]
		fmt.Fprintf(&b, `<ellipse cx="42" cy="%.1f" rx="15" ry="9" fill="#B5D5E0" fill-opacity="0.58"/>`, 88+bobY+wingLift)
		fmt.Fprintf(&b, `<ellipse cx="118" cy="%.1f" rx="15" ry="9" fill="#B5D5E0" fill-opacity="0.58"/>`, 88+bobY+wingLift)
	}

	// Back hair silhouette.
	b.WriteString(renderBackHair(pal, bobY))

	// Torso & shoulders (centered at x=80).
	ty := 102 + bobY*0.6
	fmt.Fprintf(&b, `<path d="M54 %.1f C54 %.1f 106 %.1f 106 %.1f L110 140 L50 140 Z" fill="%s"/>`,
		ty+12, ty-2, ty-2, ty+12, pal.outfitMain)
	// Clean white collar trim.
	fmt.Fprintf(&b, `<path d="M67 %.1f L80 %.1f L93 %.1f L89 %.1f L80 %.1f L71 %.1f Z" fill="%s"/>`,
		ty+3, ty+14, ty+3, ty+1, ty+9, ty+1, pal.outfitTrim)

	// Head & face (clean chibi round silhouette inspired by reference art).
	hy := 66 + bobY
	fmt.Fprintf(&b, `<ellipse cx="80" cy="%.1f" rx="30" ry="27" fill="#FFF5EE"/>`, hy)
	// Soft rosy cheek blush.
	fmt.Fprintf(&b, `<ellipse cx="59" cy="%.1f" rx="5.5" ry="3.2" fill="#F5A9A9" fill-opacity="0.52"/>`, hy+9)
	fmt.Fprintf(&b, `<ellipse cx="101" cy="%.1f" rx="5.5" ry="3.2" fill="#F5A9A9" fill-opacity="0.52"/>`, hy+9)

	// Eyes (big vertical oval anime eyes; soft blink on frame 3).
	ey := hy + 4
	if blink {
		fmt.Fprintf(&b, `<path d="M62 %.1f Q67 %.1f 72 %.1f" fill="none" stroke="%s" stroke-width="2.8" stroke-linecap="round"/>`, ey+1, ey-3, ey+1, pal.eyeColor)
		fmt.Fprintf(&b, `<path d="M88 %.1f Q93 %.1f 98 %.1f" fill="none" stroke="%s" stroke-width="2.8" stroke-linecap="round"/>`, ey+1, ey-3, ey+1, pal.eyeColor)
	} else {
		eyeShiftX := 0.0
		if action == ActionInspecting {
			eyeShiftX = [4]float64{-1.5, 0, 1.5, 0}[f]
		} else if action == ActionThinking {
			eyeShiftX = [4]float64{1.2, 1.8, 1.2, 0.5}[f]
		}
		fmt.Fprintf(&b, `<ellipse cx="%.1f" cy="%.1f" rx="5.2" ry="8.8" fill="%s"/>`, 67+eyeShiftX, ey, pal.eyeColor)
		fmt.Fprintf(&b, `<ellipse cx="%.1f" cy="%.1f" rx="5.2" ry="8.8" fill="%s"/>`, 93+eyeShiftX, ey, pal.eyeColor)
		// Subtle top catchlights.
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="1.9" fill="#FFFFFF" fill-opacity="0.9"/>`, 65.5+eyeShiftX, ey-3.4)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="1.9" fill="#FFFFFF" fill-opacity="0.9"/>`, 91.5+eyeShiftX, ey-3.4)
	}

	// Front bangs & hair crown.
	b.WriteString(renderFrontHair(pal, bobY, f))

	// Signature model accessory (headband, sunburst clip, twin-tails, etc.).
	b.WriteString(renderAccessory(pal, bobY, f))

	// Foreground desk, hands, and animated action props.
	b.WriteString(renderActionProps(pal, action, bobY, f))

	b.WriteString(`</svg>`)
	return []byte(b.String())
}

func renderBackHair(pal mascotPalette, bobY float64) string {
	var b strings.Builder
	hy := 66 + bobY
	// Flowing back hair mass behind face and shoulders.
	fmt.Fprintf(&b, `<path d="M40 %.1f C38 %.1f 52 %.1f 80 %.1f C108 %.1f 122 %.1f 120 %.1f C124 %.1f 124 %.1f 112 %.1f L48 %.1f C36 %.1f 36 %.1f 40 %.1f Z" fill="%s"/>`,
		hy-6, hy-38, hy-42, hy-42, hy-42, hy-38, hy-6, hy+24, hy+46, hy+56, hy+56, hy+46, hy+24, hy-6, pal.hairDark)
	// Outer side hair tufts framing the cheeks.
	fmt.Fprintf(&b, `<path d="M42 %.1f C34 %.1f 33 %.1f 42 %.1f L53 %.1f Z" fill="%s"/>`,
		hy-8, hy+8, hy+20, hy+25, hy+12, pal.hairMain)
	fmt.Fprintf(&b, `<path d="M118 %.1f C126 %.1f 127 %.1f 118 %.1f L107 %.1f Z" fill="%s"/>`,
		hy-8, hy+8, hy+20, hy+25, hy+12, pal.hairMain)

	switch pal.accessory {
	case "twintails":
		fmt.Fprintf(&b, `<path d="M43 %.1f C26 %.1f 22 %.1f 31 %.1f C38 %.1f 46 %.1f 49 %.1f Z" fill="%s"/>`,
			hy-14, hy-6, hy+22, hy+42, hy+36, hy+22, hy+4, pal.hairMain)
		fmt.Fprintf(&b, `<path d="M117 %.1f C134 %.1f 138 %.1f 129 %.1f C122 %.1f 114 %.1f 111 %.1f Z" fill="%s"/>`,
			hy-14, hy-6, hy+22, hy+42, hy+36, hy+22, hy+4, pal.hairMain)
	case "bee":
		// Fluffy honey twin-buns.
		fmt.Fprintf(&b, `<circle cx="48" cy="%.1f" r="12" fill="%s"/>`, hy-24, pal.hairMain)
		fmt.Fprintf(&b, `<circle cx="112" cy="%.1f" r="12" fill="%s"/>`, hy-24, pal.hairMain)
	case "ribbon":
		// Side ponytail on right.
		fmt.Fprintf(&b, `<path d="M113 %.1f C130 %.1f 136 %.1f 126 %.1f C119 %.1f 112 %.1f 109 %.1f Z" fill="%s"/>`,
			hy-12, hy-4, hy+24, hy+44, hy+38, hy+20, hy+6, pal.hairMain)
	}
	return b.String()
}

func renderFrontHair(pal mascotPalette, bobY float64, frame int) string {
	var b strings.Builder
	hy := 66 + bobY
	// Top hair dome & layered bangs across forehead.
	fmt.Fprintf(&b, `<path d="M45 %.1f C46 %.1f 62 %.1f 80 %.1f C98 %.1f 114 %.1f 115 %.1f C111 %.1f 104 %.1f 99 %.1f L95 %.1f L89 %.1f L82 %.1f L74 %.1f L68 %.1f L61 %.1f C55 %.1f 49 %.1f 45 %.1f Z" fill="%s"/>`,
		hy-4, hy-34, hy-38, hy-38, hy-38, hy-34, hy-4,
		hy-14, hy-16, hy-6,
		hy-14, hy-2, hy-12, hy-1, hy-13, hy-5,
		hy-15, hy-13, hy-4, pal.hairMain)
	// Soft specular highlight arc on bangs.
	fmt.Fprintf(&b, `<path d="M60 %.1f Q80 %.1f 100 %.1f" fill="none" stroke="%s" stroke-width="3.2" stroke-linecap="round" stroke-opacity="0.72"/>`,
		hy-20, hy-27, hy-20, pal.hairLight)
	// Cute ahoge that wiggles subtly with frames.
	ahogeDX := [4]float64{0, 2.2, 0.8, -1.5}[frame]
	fmt.Fprintf(&b, `<path d="M80 %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="4" stroke-linecap="round"/>`,
		hy-36, 74+ahogeDX, hy-49, 64+ahogeDX*1.3, hy-43, pal.hairMain)
	return b.String()
}

func renderAccessory(pal mascotPalette, bobY float64, frame int) string {
	var b strings.Builder
	hy := 66 + bobY
	switch pal.accessory {
	case "headband":
		// White frilly maid headband + little sapphire side bow (matching reference art!).
		fmt.Fprintf(&b, `<path d="M51 %.1f C56 %.1f 104 %.1f 109 %.1f" fill="none" stroke="#F6F8FF" stroke-width="6.5" stroke-linecap="round"/>`,
			hy-21, hy-41, hy-41, hy-21)
		// Subtle lace scallops along headband.
		for _, pt := range [][2]float64{{58, -28}, {68, -33}, {80, -35}, {92, -33}, {102, -28}} {
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3.4" fill="#FFFFFF"/>`, pt[0], hy+pt[1])
		}
		// Side ribbon bow on the right.
		fmt.Fprintf(&b, `<path d="M108 %.1f L118 %.1f L115 %.1f Z" fill="%s"/>`, hy-14, hy-20, hy-9, pal.accent)
		fmt.Fprintf(&b, `<circle cx="109" cy="%.1f" r="3" fill="%s"/>`, hy-14, pal.hairLight)
	case "sunburst":
		// Golden sunburst hairclip on left side.
		cx, cy := 58.0, hy-19
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4.2" fill="%s"/>`, cx, cy, pal.accent)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-linecap="round"/>`, cx-7, cy, cx+7, cy, pal.accent)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-linecap="round"/>`, cx, cy-7, cx, cy+7, pal.accent)
	case "twintails":
		// Crisp white hexagonal tech clips.
		fmt.Fprintf(&b, `<polygon points="50,%.1f 55,%.1f 55,%.1f 50,%.1f 45,%.1f 45,%.1f" fill="%s"/>`,
			hy-22, hy-19, hy-13, hy-10, hy-13, hy-19, pal.outfitTrim)
		fmt.Fprintf(&b, `<polygon points="110,%.1f 115,%.1f 115,%.1f 110,%.1f 105,%.1f 105,%.1f" fill="%s"/>`,
			hy-22, hy-19, hy-13, hy-10, hy-13, hy-19, pal.outfitTrim)
	case "waveclip":
		// Sleek silver wave hairpin.
		fmt.Fprintf(&b, `<path d="M96 %.1f Q103 %.1f 110 %.1f" fill="none" stroke="%s" stroke-width="3.5" stroke-linecap="round"/>`,
			hy-19, hy-24, hy-17, pal.outfitTrim)
		fmt.Fprintf(&b, `<circle cx="110" cy="%.1f" r="2.8" fill="%s"/>`, hy-17, pal.accent)
	case "ribbon":
		// Violet diamond bow on right ponytail.
		fmt.Fprintf(&b, `<polygon points="111,%.1f 119,%.1f 111,%.1f 103,%.1f" fill="%s"/>`,
			hy-22, hy-15, hy-8, hy-15, pal.accent)
	case "bee":
		// Cute curved bee-antenna hairpins bobbing gently.
		wiggle := [4]float64{0, 1.5, 0, -1.5}[frame]
		fmt.Fprintf(&b, `<path d="M68 %.1f Q60 %.1f %.1f %.1f" fill="none" stroke="#382E22" stroke-width="2.4" stroke-linecap="round"/>`,
			hy-33, hy-45, 56+wiggle, hy-46)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3.4" fill="%s"/>`, 56+wiggle, hy-46, pal.accent)
		fmt.Fprintf(&b, `<path d="M92 %.1f Q100 %.1f %.1f %.1f" fill="none" stroke="#382E22" stroke-width="2.4" stroke-linecap="round"/>`,
			hy-33, hy-45, 104-wiggle, hy-46)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3.4" fill="%s"/>`, 104-wiggle, hy-46, pal.accent)
	default:
		// Crisp amber-rimmed hexagon hairclip for default AI-girl.
		fmt.Fprintf(&b, `<polygon points="102,%.1f 107,%.1f 107,%.1f 102,%.1f 97,%.1f 97,%.1f" fill="%s"/>`,
			hy-23, hy-20, hy-14, hy-11, hy-14, hy-20, pal.accent)
	}
	return b.String()
}

func renderActionProps(pal mascotPalette, action MascotAction, bobY float64, frame int) string {
	var b strings.Builder
	// Isometric-style foreground desk surface across lower hex.
	b.WriteString(`<path d="M22 126 L80 110 L138 126 L138 154 L22 154 Z" fill="#E6E1D8" fill-opacity="0.92"/>`)
	b.WriteString(`<path d="M22 126 L80 110 L138 126" fill="none" stroke="#B5AEA3" stroke-width="2"/>`)

	switch action {
	case ActionCoding:
		// Angled paper/code sheet on desk + animated hand holding pen (matching top two hexes in Image 1!).
		b.WriteString(`<polygon points="62,126 98,117 116,133 80,143" fill="#FFFFFF" stroke="#B5AEA3" stroke-width="1.5"/>`)
		// Code lines drawn progressively across animation frames.
		fmt.Fprintf(&b, `<line x1="74" y1="127" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-linecap="round"/>`,
			88+float64(frame)*2.5, 123.5-float64(frame)*0.6, pal.hairMain)
		if frame >= 1 {
			fmt.Fprintf(&b, `<line x1="79" y1="132" x2="%.1f" y2="%.1f" stroke="#7A7F94" stroke-width="2" stroke-linecap="round"/>`,
				92+float64(frame)*2.0, 128.5-float64(frame)*0.5)
		}
		if frame >= 2 {
			b.WriteString(`<line x1="84" y1="136" x2="100" y2="132" stroke="#7A7F94" stroke-width="2" stroke-linecap="round"/>`)
		}
		// Animated pen & little hand moving across paper.
		px := [4]float64{78, 86, 93, 83}[frame]
		py := [4]float64{125, 123, 127, 125}[frame]
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="3.2" stroke-linecap="round"/>`,
			px-10, py-14, px, py, pal.hairDark)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="5" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, px-6, py-8)
		// Little mug on right corner of desk.
		b.WriteString(`<ellipse cx="114" cy="123" rx="6" ry="3.5" fill="#FFFFFF" stroke="#B5AEA3" stroke-width="1.5"/>`)

	case ActionInspecting:
		// Magnifying glass held up over eye, scanning smoothly side-to-side (matching bottom hex in Image 1!).
		dx := [4]float64{-6, 0, 6, 0}[frame]
		dy := [4]float64{0, -2, 0, 1}[frame]
		lx, ly := 70.0+dx, 74.0+bobY+dy
		// Handle & little holding hand.
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="5.5" stroke-linecap="round"/>`,
			lx-3, ly+14, lx-9, ly+32, pal.hairDark)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, lx-6, ly+23)
		// Lens frame & subtle sky tint.
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="15" fill="#BEE3FF" fill-opacity="0.34" stroke="%s" stroke-width="3.6"/>`, lx, ly, pal.hairDark)
		fmt.Fprintf(&b, `<path d="M%.1f %.1f A9 9 0 0 1 %.1f %.1f" fill="none" stroke="#FFFFFF" stroke-width="2.2" stroke-linecap="round"/>`,
			lx-8, ly-4, lx-2, ly-9)

	case ActionThinking:
		// Hand near chin + 3 softly bobbing geometric thought dots.
		fmt.Fprintf(&b, `<circle cx="67" cy="%.1f" r="5.5" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, 96+bobY)
		for i := 0; i < 3; i++ {
			active := i == frame%3
			r := 2.4
			op := 0.45
			if active {
				r = 3.4
				op = 0.95
			}
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" fill-opacity="%.2f"/>`,
				112+float64(i)*8, 34+bobY-float64(i)*3, r, pal.accent, op)
		}

	case ActionRunning:
		// Mini console laptop on desk with animated progress lines + alternating typing hands.
		b.WriteString(`<rect x="56" y="106" width="48" height="28" rx="4" fill="#1F2433" stroke="#525B75" stroke-width="2"/>`)
		barW := [4]float64{14, 24, 34, 28}[frame]
		fmt.Fprintf(&b, `<rect x="63" y="114" width="%.1f" height="3.5" rx="1.5" fill="%s"/>`, barW, pal.accent)
		fmt.Fprintf(&b, `<rect x="63" y="121" width="%.1f" height="3.5" rx="1.5" fill="#5EEAD4"/>`, 38-barW*0.5)
		leftY := [4]float64{134, 130, 134, 131}[frame]
		rightY := [4]float64{130, 134, 131, 134}[frame]
		fmt.Fprintf(&b, `<circle cx="66" cy="%.1f" r="4.8" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, leftY)
		fmt.Fprintf(&b, `<circle cx="94" cy="%.1f" r="4.8" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, rightY)

	case ActionBlocked:
		// Raised hands + crisp alert diamond on top right.
		fmt.Fprintf(&b, `<circle cx="54" cy="%.1f" r="5" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, 104+bobY)
		fmt.Fprintf(&b, `<circle cx="106" cy="%.1f" r="5" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, 104+bobY)
		// Alert badge.
		fmt.Fprintf(&b, `<circle cx="122" cy="%.1f" r="10" fill="#E5484D"/>`, 38+bobY)
		fmt.Fprintf(&b, `<line x1="122" y1="%.1f" x2="122" y2="%.1f" stroke="#FFFFFF" stroke-width="2.6" stroke-linecap="round"/>`, 33+bobY, 39+bobY)
		fmt.Fprintf(&b, `<circle cx="122" cy="%.1f" r="1.5" fill="#FFFFFF"/>`, 43+bobY)

	default:
		// ActionIdle: relaxed desk hands + warm cup.
		fmt.Fprintf(&b, `<circle cx="64" cy="%.1f" r="4.8" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, 122+bobY*0.4)
		fmt.Fprintf(&b, `<circle cx="96" cy="%.1f" r="4.8" fill="#FFF5EE" stroke="#D9C5B8" stroke-width="1.2"/>`, 122+bobY*0.4)
		b.WriteString(`<rect x="106" y="117" width="12" height="10" rx="2" fill="#FFFFFF" stroke="#B5AEA3" stroke-width="1.5"/>`)
	}

	return b.String()
}
