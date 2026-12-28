package assets

import (
	"bytes"
	"encoding/xml"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDetectMascot(t *testing.T) {
	cases := []struct {
		model string
		want  MascotKind
	}{
		{"gemini-2.5-pro", MascotGemini},
		{"gemini-4-hydrogen", MascotGemini},
		{"antigravity", MascotGemini},
		{"claude-opus-4-6", MascotClaude},
		{"anthropic/claude-sonnet-4", MascotClaude},
		{"gpt-5.3-codex", MascotOpenAI},
		{"o3-mini", MascotOpenAI},
		{"deepseek-r1", MascotDeepSeek},
		{"qwen-3-coder", MascotQwen},
		{"kimi-k2", MascotKimi},
		{"glm-4.5", MascotGLM},
		{"zhipu/chatglm", MascotGLM},
		{"group/workbee", MascotDefault},
		{"custom-local-llm", MascotDefault},
		{"", MascotDefault},
	}
	for _, tc := range cases {
		if got := DetectMascot(tc.model); got != tc.want {
			t.Errorf("DetectMascot(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
	for _, kind := range ListMascotKinds() {
		if MascotDisplayName(kind) == "" {
			t.Errorf("missing model name for %s", kind)
		}
	}
}

func TestDetectMascotAction(t *testing.T) {
	if got := DetectMascotAction("inspecting", "running", "worker", ""); got != ActionInspecting {
		t.Errorf("explicit action hint failed: got %q", got)
	}
	if got := DetectMascotAction("", "reviewing", "reviewer", "Checking diff"); got != ActionInspecting {
		t.Errorf("reviewing status = %q, want inspecting", got)
	}
	if got := DetectMascotAction("", "blocked", "worker", ""); got != ActionBlocked {
		t.Errorf("blocked status = %q, want blocked", got)
	}
	if got := DetectMascotAction("", "running", "worker", "Running pytest suite"); got != ActionRunning {
		t.Errorf("running tests = %q, want running", got)
	}
	if got := DetectMascotAction("", "running", "lead", "Dispatching subtasks"); got != ActionThinking {
		t.Errorf("lead dispatching = %q, want thinking", got)
	}
	if got := DetectMascotAction("", "running", "worker", "Editing view.go"); got != ActionCoding {
		t.Errorf("running edit = %q, want coding", got)
	}
}

func TestAllMascotSVGsParseCleanlyAndHaveNoEmoji(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		for _, action := range ListMascotActions() {
			for frame := 0; frame < MascotFrameCount; frame++ {
				raw := MascotSVG(kind, action, frame)
				if err := ValidateZeroEmojiIn("mascot", raw); err != nil {
					t.Fatalf("mascot %s/%s/%d has emoji: %v", kind, action, frame, err)
				}
				parsed, err := ui.ParseSVG(raw)
				if err != nil {
					t.Fatalf("ui.ParseSVG(%s/%s/%d) failed: %v", kind, action, frame, err)
				}
				if w, h := parsed.Size(); w <= 0 || h <= 0 {
					t.Fatalf("mascot %s/%s/%d invalid size %vx%v", kind, action, frame, w, h)
				}
			}
		}
	}
}

func TestIsometricCubeGeometryFitsCanvas(t *testing.T) {
	if MascotHexRadiusRatio <= 0 || MascotHexRadiusRatio > 1 {
		t.Fatalf("MascotHexRadiusRatio = %v, want in (0, 1]", MascotHexRadiusRatio)
	}
	corners := [][3]float64{
		{0, 0, 0},
		{isoCubeLen, 0, 0},
		{0, isoCubeLen, 0},
		{isoCubeLen, isoCubeLen, 0},
		{0, 0, isoCubeLen},
		{isoCubeLen, 0, isoCubeLen},
		{0, isoCubeLen, isoCubeLen},
		{isoCubeLen, isoCubeLen, isoCubeLen},
	}
	for _, c := range corners {
		x, y := isoPt(c[0], c[1], c[2])
		if x < 0 || x > 200 || y < 0 || y > 200 {
			t.Fatalf("isoPt(%v) = (%.1f, %.1f), escapes 200x200 SVG canvas", c, x, y)
		}
	}
}

func TestRoomBadgesAndPoseFrames(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		mark, ok := clipMarks()[kind]
		if ok != (kind != MascotDefault) {
			t.Fatalf("wrong provider badge for %s", kind)
		}
		for _, action := range ListMascotActions() {
			var first []byte
			for frame := 0; frame < MascotFrameCount; frame++ {
				raw := MascotSVG(kind, action, frame)
				var root struct{ XMLName xml.Name }
				if err := xml.Unmarshal(raw, &root); err != nil || root.XMLName.Local != "svg" || bytes.Contains(raw, []byte("%!")) {
					t.Fatalf("invalid SVG %s %s frame %d: %v", kind, action, frame, err)
				}
				if bytes.Count(raw, []byte(`width="7" height="19" rx="3.5"`)) != 2 || bytes.Count(raw, []byte(`<circle r="7"`)) != 2 {
					t.Fatalf("%s %s frame %d lost the paired eyes or circular hands", kind, action, frame)
				}
				if ok && !bytes.Contains(raw, []byte(mark.d)) {
					t.Fatalf("missing provider path for %s", kind)
				}
				if frame == 0 {
					first = raw
				}
				if frame == 1 && bytes.Equal(first, raw) {
					t.Fatalf("static pose: %s %s", kind, action)
				}
			}
		}
	}
}

func TestPortraitHairGradient(t *testing.T) {
	for _, kind := range ListMascotKinds() {
		data := CompanionSVG(kind)
		if bytes.Contains(data, []byte("url(#hr)")) && !bytes.Contains(data, []byte(`<linearGradient id="hr"`)) {
			t.Errorf("%s: missing hair fill", kind)
		}
	}
}
