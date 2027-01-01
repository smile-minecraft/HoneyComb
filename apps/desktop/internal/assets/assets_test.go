package assets

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// expectedIcons is the minimum icon set HoneyComb Studio's shell requires.
var expectedIcons = []string{
	"arrow-left", "arrow-right", "attach", "bell", "bot", "branch", "browser", "check",
	"chevron-down", "chevron-right", "chevron-up", "close", "copy", "device", "diff",
	"divide", "editor", "files", "folder", "hex-map", "kanban", "link", "minus",
	"multiply", "pause", "plus", "pull-request", "retry", "scorecard", "search",
	"session", "settings", "shield-check", "side-chat", "sliders", "sparkles", "stop",
	"terminal", "trash", "warning",
}

func TestIconSVGIsValidVectorArt(t *testing.T) {
	names := ListIcons()
	if len(names) == 0 {
		t.Fatal("ListIcons returned no icons")
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("ListIcons must be sorted, got %v", names)
	}

	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			data, err := IconSVG(name)
			if err != nil {
				t.Fatalf("IconSVG(%q) returned error: %v", name, err)
			}
			svg := string(data)
			required := []string{
				"<svg",
				"xmlns=\"http://www.w3.org/2000/svg\"",
				"viewBox=\"-12 -12 24 24\"",
				"</svg>",
			}
			for _, want := range required {
				if !strings.Contains(svg, want) {
					t.Errorf("icon %q is missing %q", name, want)
				}
			}
			if got := strings.Count(svg, "<svg"); got != 1 {
				t.Errorf("icon %q has %d <svg> roots, want 1", name, got)
			}
			parsed, err := ui.ParseSVG(data)
			if err != nil {
				t.Fatalf("ui.ParseSVG(%q) failed: %v", name, err)
			}
			if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
				t.Errorf("icon %q uses unsupported SVG features: %v", name, unsupported)
			}
		})
	}
}

func TestListIconsCoversRequiredSet(t *testing.T) {
	have := map[string]bool{}
	for _, name := range ListIcons() {
		have[name] = true
	}
	for _, want := range expectedIcons {
		if !have[want] {
			t.Errorf("icon %q is missing from the embedded set", want)
		}
	}
}

func TestIconSVGRejectsUnknownAndTraversal(t *testing.T) {
	for _, name := range []string{"", "nope", "../workbee-worker", "svg/icons/plus", "plus.svg"} {
		if _, err := IconSVG(name); err == nil {
			t.Errorf("IconSVG(%q) should fail", name)
		}
	}
}

func TestWorkBeeVariantsShareGeometry(t *testing.T) {
	variants := ListWorkBeeVariants()
	if len(variants) != 3 {
		t.Fatalf("want 3 WorkBee variants, got %d", len(variants))
	}

	normalized := map[WorkBeeVariant]string{}
	for _, variant := range variants {
		data, err := WorkBeeSVG(variant)
		if err != nil {
			t.Fatalf("WorkBeeSVG(%q) returned error: %v", variant, err)
		}
		svg := string(data)
		if !strings.Contains(svg, "viewBox=\"172 173 680 680\"") {
			t.Errorf("variant %q lost the original viewBox", variant)
		}
		normalized[variant] = normalizeGeometry(svg)
	}

	base := normalized[WorkBeeWorker]
	for _, variant := range variants {
		if variant == WorkBeeWorker {
			continue
		}
		if normalized[variant] != base {
			t.Errorf("variant %q geometry differs from the worker variant", variant)
		}
	}
}

func TestWorkBeeVariantPalettes(t *testing.T) {
	worker := mustWorkBeeSVG(t, WorkBeeWorker)
	reviewer := mustWorkBeeSVG(t, WorkBeeReviewer)
	halted := mustWorkBeeSVG(t, WorkBeeHalted)

	cases := []struct {
		name     string
		svg      string
		contains []string
		excludes []string
	}{
		{
			name:     "worker",
			svg:      worker,
			contains: []string{"#D6992F", "#EDB347", "#B5D5E0", "#BEDFE8", "aria-label=\"WorkBee\""},
		},
		{
			name:     "reviewer",
			svg:      reviewer,
			contains: []string{"#52A9FF", "#3889D9", "#D7E6F2", "#E3EFF8", "aria-label=\"WorkBee Reviewer\""},
			excludes: []string{"#D6992F", "#EDB347"},
		},
		{
			name:     "halted",
			svg:      halted,
			contains: []string{"#8A8694", "#6E6A78", "#CFCDD6", "#DEDCE4", "aria-label=\"WorkBee Halted\""},
			excludes: []string{"#D6992F", "#EDB347", "#52A9FF"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			for _, want := range tc.contains {
				if !strings.Contains(tc.svg, want) {
					t.Errorf("variant %s is missing %q", tc.name, want)
				}
			}
			for _, banned := range tc.excludes {
				if strings.Contains(tc.svg, banned) {
					t.Errorf("variant %s must not contain %q", tc.name, banned)
				}
			}
		})
	}
}

func TestWorkBeeSVGRejectsUnknownVariant(t *testing.T) {
	for _, variant := range []WorkBeeVariant{"", "queen", "WORKER"} {
		if _, err := WorkBeeSVG(variant); err == nil {
			t.Errorf("WorkBeeSVG(%q) should fail", variant)
		}
	}
}

func TestIsEmojiRune(t *testing.T) {
	cases := []struct {
		name string
		r    rune
		want bool
	}{
		{"latin letter", 'A', false},
		{"digit", '7', false},
		{"hyphen", '-', false},
		{"cjk ideograph", 0x8702, false},
		{"first supplementary emoji block", 0x1F000, true},
		{"grinning face", 0x1F600, true},
		{"bee emoji", 0x1F41D, true},
		{"dingbats", 0x2700, true},
		{"heavy check mark", 0x2714, true},
		{"watch", 0x231A, true},
		{"hourglass", 0x23F3, true},
		{"black right pointing triangle", 0x25B6, true},
		{"white medium star", 0x2B50, true},
		{"variation selector sixteen", 0xFE0F, true},
		{"combining enclosing keycap", 0x20E3, true},
		{"regional indicator a", 0x1F1E6, true},
		{"flag tag letter", 0xE0041, true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := IsEmojiRune(tc.r); got != tc.want {
				t.Errorf("IsEmojiRune(U+%04X) = %v, want %v", tc.r, got, tc.want)
			}
		})
	}
}

func TestValidateZeroEmojiOnEmbeddedAssets(t *testing.T) {
	if err := ValidateZeroEmoji(); err != nil {
		t.Fatalf("embedded assets must contain no system emoji: %v", err)
	}
	paths, err := embeddedPaths()
	if err != nil {
		t.Fatalf("embeddedPaths returned error: %v", err)
	}
	if len(paths) < 28 {
		t.Fatalf("expected the full asset set, found %d embedded files", len(paths))
	}
}

func TestValidateZeroEmojiInRejectsEmoji(t *testing.T) {
	if err := ValidateZeroEmojiIn("clean", []byte("<svg><title>WorkBee</title></svg>")); err != nil {
		t.Fatalf("clean input reported an error: %v", err)
	}
	dirty := []byte("text " + string([]rune{0x1F41D}) + " more")
	if err := ValidateZeroEmojiIn("dirty", dirty); err == nil {
		t.Fatal("bee emoji input should be rejected")
	}
}

// TestDesktopTreeHasNoSystemEmoji scans every text source under apps/desktop,
// including Go files, SVG assets and JSON metadata.
func TestDesktopTreeHasNoSystemEmoji(t *testing.T) {
	root := filepath.Join("..", "..")
	scanned := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.ContainsRune(string(data), 0) {
			return nil
		}
		// The scanner's own guard tables use numeric rune literals only, so no
		// file in the tree may contain a forbidden code point.
		if err := ValidateZeroEmojiIn(path, data); err != nil {
			t.Errorf("%v", err)
		}
		scanned++
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if scanned == 0 {
		t.Fatal("desktop tree scan found no files")
	}
}

func mustWorkBeeSVG(t *testing.T, variant WorkBeeVariant) string {
	t.Helper()
	data, err := WorkBeeSVG(variant)
	if err != nil {
		t.Fatalf("WorkBeeSVG(%q) returned error: %v", variant, err)
	}
	return string(data)
}

var (
	colourAttrPattern = regexp.MustCompile(`(fill|stroke)="[^"]*"`)
	titlePattern      = regexp.MustCompile(`<title>[^<]*</title>`)
	ariaPattern       = regexp.MustCompile(`aria-label="[^"]*"`)
)

// normalizeGeometry strips every palette-dependent attribute so that only the
// character geometry remains comparable.
func normalizeGeometry(svg string) string {
	out := titlePattern.ReplaceAllString(svg, "<title></title>")
	out = ariaPattern.ReplaceAllString(out, `aria-label=""`)
	out = colourAttrPattern.ReplaceAllString(out, `$1="X"`)
	return strings.Join(strings.Fields(out), " ")
}

func TestWithoutEmoji(t *testing.T) {
	bee, heart := string(rune(0x1F41D)), string([]rune{0x2764, 0xFE0F})
	cases := map[string]string{
		"Fix the parser  twice": "Fix the parser  twice",
		"修好 " + bee + " 標誌":     "修好 標誌",
		heart + bee:             "",
	}
	for in, want := range cases {
		if got := WithoutEmoji(in); got != want {
			t.Errorf("WithoutEmoji(%q) = %q, want %q", in, got, want)
		}
	}
}

// officialAgentLogos lists the provider logos of the official ACP Registry in
// sorted order. Their SVGs keep the viewBox each provider published, so no test
// may pin one grid.
var officialAgentLogos = []string{
	"amp", "antigravity", "claude", "cline", "codex", "cursor-agent",
	"gemini", "goose", "kimi", "kiro", "opencode", "pi", "qwen",
}

// expectedAgentLogos lists every agent logo ID: the 13 providers of the
// official ACP Registry plus WorkBee, which reuses WorkBeeSVG.
var expectedAgentLogos = []string{
	"amp", "antigravity", "claude", "cline", "codex", "cursor-agent",
	"gemini", "goose", "kimi", "kiro", "opencode", "pi", "qwen", "workbee",
}

func TestListAgentLogosCoversOfficialRegistryAndWorkBee(t *testing.T) {
	got := ListAgentLogos()
	if !sort.StringsAreSorted(got) {
		t.Fatalf("ListAgentLogos must be sorted, got %v", got)
	}
	if len(got) != len(expectedAgentLogos) {
		t.Fatalf("ListAgentLogos returned %d entries (%v), want %d (%v)", len(got), got, len(expectedAgentLogos), expectedAgentLogos)
	}
	for i, want := range expectedAgentLogos {
		if got[i] != want {
			t.Errorf("ListAgentLogos()[%d] = %q, want %q", i, got[i], want)
		}
	}
}

func TestAgentLogoSVGsAreOfficialRegistryOriginals(t *testing.T) {
	for _, id := range officialAgentLogos {
		id := id
		t.Run(id, func(t *testing.T) {
			data, ok := AgentLogoSVG(id)
			if !ok {
				t.Fatalf("AgentLogoSVG(%q) returned ok=false", id)
			}
			if len(data) == 0 {
				t.Fatalf("AgentLogoSVG(%q) returned empty bytes", id)
			}
			if err := ValidateZeroEmojiIn("agent:"+id, data); err != nil {
				t.Fatalf("AgentLogoSVG(%q) failed zero-emoji validation: %v", id, err)
			}
			svgText := string(data)
			for _, want := range []string{
				"<svg",
				`xmlns="http://www.w3.org/2000/svg"`,
				`viewBox="`,
				"currentColor",
				"</svg>",
			} {
				if !strings.Contains(svgText, want) {
					t.Errorf("agent logo %q is missing %q", id, want)
				}
			}
			if got := strings.Count(svgText, "<svg"); got != 1 {
				t.Errorf("agent logo %q has %d <svg> roots, want 1", id, got)
			}
			if strings.Contains(svgText, `fill="#`) || strings.Contains(svgText, `stroke="#`) {
				t.Errorf("agent logo %q hard-codes a hex colour", id)
			}
			parsed, err := ui.ParseSVG(data)
			if err != nil {
				t.Fatalf("ui.ParseSVG(%q) failed: %v", id, err)
			}
			if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
				t.Errorf("agent logo %q uses unsupported SVG features: %v", id, unsupported)
			}
		})
	}
}

func TestWorkBeeLogoReusesWorkBeeSVG(t *testing.T) {
	data, ok := AgentLogoSVG("workbee")
	if !ok {
		t.Fatal("AgentLogoSVG(workbee) returned ok=false")
	}
	want, err := WorkBeeSVG(WorkBeeWorker)
	if err != nil {
		t.Fatalf("WorkBeeSVG(worker) returned error: %v", err)
	}
	if string(data) != string(want) {
		t.Error("AgentLogoSVG(workbee) does not return the WorkBeeSVG worker character")
	}
	if strings.Contains(string(data), "currentColor") {
		t.Error("the WorkBee character is a full colour drawing, want no currentColor")
	}
	parsed, err := ui.ParseSVG(data)
	if err != nil {
		t.Fatalf("ui.ParseSVG(workbee) failed: %v", err)
	}
	if unsupported := parsed.Unsupported(); len(unsupported) > 0 {
		t.Errorf("workbee logo uses unsupported SVG features: %v", unsupported)
	}
}

func TestAgentLogosSkipProvidersOutsideOfficialRegistry(t *testing.T) {
	for _, id := range []string{"omp", "openclaw"} {
		if data, ok := AgentLogoSVG(id); ok || len(data) != 0 {
			t.Errorf("AgentLogoSVG(%q) = (%d bytes, %v), want (nil, false)", id, len(data), ok)
		}
	}
	if data, ok := AgentLogoSVG("oh-my-pi"); ok || len(data) != 0 {
		t.Errorf("AgentLogoSVG(oh-my-pi) = (%d bytes, %v), want (nil, false)", len(data), ok)
	}
}

func TestAgentLogoAliasesAndUnknownIDs(t *testing.T) {
	aliases := map[string]string{
		"amp-acp":         "amp",
		"AMP-ACP":         "amp",
		"antigravity-acp": "antigravity",
		"CLAUDE":          "claude",
		"  Claude-Code  ": "claude",
		"claude-agent":    "claude",
		"claude-acp":      "claude",
		"codex-acp":       "codex",
		"cursor":          "cursor-agent",
		"Cursor":          "cursor-agent",
		"gemini-cli":      "gemini",
		"GEMINI-CLI":      "gemini",
		"kimi-code":       "kimi",
		"pi-acp":          "pi",
		"qwen-code":       "qwen",
		"openai":          "codex",
		"OpenAI":          "codex",
		"WorkBee":         "workbee",
	}
	for input, wantCanonical := range aliases {
		if got := CanonicalAgentLogoID(input); got != wantCanonical {
			t.Errorf("CanonicalAgentLogoID(%q) = %q, want %q", input, got, wantCanonical)
		}
		gotBytes, ok := AgentLogoSVG(input)
		if !ok {
			t.Errorf("AgentLogoSVG(%q) returned ok=false, want true", input)
			continue
		}
		wantBytes, ok := AgentLogoSVG(wantCanonical)
		if !ok {
			t.Fatalf("AgentLogoSVG(%q) returned ok=false", wantCanonical)
		}
		if string(gotBytes) != string(wantBytes) {
			t.Errorf("AgentLogoSVG(%q) bytes differ from canonical %q", input, wantCanonical)
		}
	}

	for _, bad := range []string{"", "   ", "custom-agent", "unknown", "omp", "openclaw", "../workbee-worker", "svg/agents/claude", "claude.svg"} {
		if data, ok := AgentLogoSVG(bad); ok || len(data) != 0 {
			t.Errorf("AgentLogoSVG(%q) = (%d bytes, %v), want (nil, false)", bad, len(data), ok)
		}
	}
}

// actionIconNames are the operation glyphs: the arithmetic symbols and the
// arrows. They are drawn as minimal white line art over one coloured disc, and
// it is that disc which holds their contrast on a light theme.
var actionIconNames = []string{"arrow-left", "arrow-right", "divide", "minus", "multiply", "plus"}

// actionIconDisc is the jelly disc of the operation glyphs.
const actionIconDisc = `<circle cx="0" cy="0" r="10.5" fill="#339CFF"/>`

// mustIconSVG returns the embedded bytes of one icon, failing the test when the
// asset is missing.
func mustIconSVG(t *testing.T, name string) string {
	t.Helper()
	data, err := IconSVG(name)
	if err != nil {
		t.Fatalf("IconSVG(%q) returned error: %v", name, err)
	}
	return string(data)
}

// TestActionIconsAreWhiteStrokesOnAColouredDisc proves every operation glyph is
// white line art on a single coloured disc: no coloured stroke is left inside
// the glyph, so the lines read against the disc in both themes.
func TestActionIconsAreWhiteStrokesOnAColouredDisc(t *testing.T) {
	for _, name := range actionIconNames {
		name := name
		t.Run(name, func(t *testing.T) {
			svg := mustIconSVG(t, name)
			if !strings.Contains(svg, actionIconDisc) {
				t.Errorf("icon %q has no coloured disc behind its strokes: %s", name, svg)
			}
			if !strings.Contains(svg, `stroke="white"`) {
				t.Errorf("icon %q is not drawn with white line strokes: %s", name, svg)
			}
			if strings.Contains(svg, `stroke="#`) {
				t.Errorf("icon %q strokes its glyph in colour: %s", name, svg)
			}
			if got := strings.Count(svg, `fill="#`); got != 1 {
				t.Errorf("icon %q has %d coloured fills, want the single disc behind the strokes: %s", name, got, svg)
			}
		})
	}
}

// TestBrowserIconCarriesAWhiteRim proves the browser badge keeps its blue globe
// drawing and gains a white circular rim inside the disc edge.
func TestBrowserIconCarriesAWhiteRim(t *testing.T) {
	svg := mustIconSVG(t, "browser")
	if !strings.Contains(svg, `<circle cx="0" cy="0" r="8.3" fill="none" stroke="white"`) {
		t.Errorf("browser icon has no white circular rim: %s", svg)
	}
	if !strings.Contains(svg, `<circle cx="0" cy="0" r="10.5" fill="#48B5FF"/>`) {
		t.Errorf("browser icon lost its blue disc: %s", svg)
	}
	for _, stroke := range []string{"M-7.3 0H7.3", "M0-7.3C-4.2-3.6-4.2 3.6 0 7.3", "M0-7.3C4.2-3.6 4.2 3.6 0 7.3"} {
		if !strings.Contains(svg, stroke) {
			t.Errorf("browser icon lost the globe stroke %q: %s", stroke, svg)
		}
	}
}

// TestColourIconsKeepTheirPalette proves the restyle reached only the operation
// glyphs: the remaining icons keep their full-colour Jelly drawing.
func TestColourIconsKeepTheirPalette(t *testing.T) {
	cases := map[string]string{
		"bell":         "#FFC544",
		"chevron-down": "#339CFF",
		"check":        "#22CA91",
		"close":        "#FF4769",
		"folder":       "#FFC544",
		"kanban":       "#FFC544",
		"search":       "#977AFF",
		"send":         "#339CFF",
		"stop":         "#FF4769",
	}
	for name, ink := range cases {
		name, ink := name, ink
		t.Run(name, func(t *testing.T) {
			if svg := mustIconSVG(t, name); !strings.Contains(svg, ink) {
				t.Errorf("icon %q lost its %s drawing: %s", name, ink, svg)
			}
		})
	}
}

// TestOperationIconSourcesShipAnOutlineMaster keeps an outline source beside
// every operation glyph, so the arithmetic set is documented the same way as
// the rest of the Jelly icons.
func TestOperationIconSourcesShipAnOutlineMaster(t *testing.T) {
	for _, name := range []string{"divide", "minus", "multiply", "plus"} {
		data, err := svgFS.ReadFile(iconDir + "/source/" + name + ".svg")
		if err != nil {
			t.Errorf("icon %q has no outline source: %v", name, err)
			continue
		}
		if !strings.Contains(string(data), "data-aliases=") {
			t.Errorf("outline source of %q names no alias: %s", name, data)
		}
	}
}
