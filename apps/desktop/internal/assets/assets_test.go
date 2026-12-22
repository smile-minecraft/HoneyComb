package assets

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// expectedIcons is the minimum icon set HoneyComb Studio's shell requires.
var expectedIcons = []string{
	"bell", "bot", "branch", "browser", "check", "chevron-down", "chevron-right",
	"close", "device", "diff", "editor", "files", "folder", "hex-map", "kanban",
	"link", "pause", "plus", "pull-request", "search", "session", "settings",
	"side-chat", "terminal", "warning",
}

func TestIconSVGIsValidMonochromeLineArt(t *testing.T) {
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
				"viewBox=\"0 0 24 24\"",
				"stroke-width=\"1.5\"",
				"stroke-linecap=\"round\"",
				"stroke-linejoin=\"round\"",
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
			if strings.Contains(svg, "fill=\"#") {
				t.Errorf("icon %q hard-codes a fill colour", name)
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
