package theme

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildScanFixture lays out a fake extensions folder and theme folder.
func buildScanFixture(t *testing.T) (ScanOptions, string) {
	t.Helper()
	root := t.TempDir()
	extensionsDir := filepath.Join(root, "extensions")
	themesDir := filepath.Join(root, "themes")

	extensionDir := filepath.Join(extensionsDir, "plum-theme-pack")
	writeThemeFile(t, filepath.Join(extensionDir, "themes", "plum-dark.json"), `{
  "name": "Plum Dark",
  "type": "dark",
  "colors": {
    "editor.background": "#12121B",
    "editor.foreground": "#ECECF6"
  }
}`)
	writeThemeFile(t, filepath.Join(extensionDir, "themes", "plum-hc.json"), `{
  "name": "Plum HC",
  "type": "hc",
  "colors": {
    "editor.background": "#000000",
    "editor.foreground": "#FFFFFF"
  }
}`)
	writeThemeFile(t, filepath.Join(root, "escaped.json"), `{
  "name": "Escaped",
  "type": "dark",
  "colors": {
    "editor.background": "#1B1B1B",
    "editor.foreground": "#F5F5F5"
  }
}`)
	absoluteTarget := writeThemeFile(t, filepath.Join(root, "absolute.json"), `{
  "name": "Absolute",
  "type": "dark",
  "colors": {
    "editor.background": "#1C1C1C",
    "editor.foreground": "#F5F5F5"
  }
}`)

	manifest := map[string]any{
		"name": "plum-theme-pack",
		"contributes": map[string]any{
			"themes": []map[string]string{
				{"label": "Plum Dark", "uiTheme": "vs-dark", "path": "./themes/plum-dark.json"},
				{"label": "Plum HC", "uiTheme": "hc-black", "path": "themes/plum-hc.json"},
				{"label": "Ghost", "uiTheme": "vs-dark", "path": "./themes/missing.json"},
				{"label": "Escape", "uiTheme": "vs-dark", "path": "../escaped.json"},
				{"label": "Absolute", "uiTheme": "vs-dark", "path": absoluteTarget},
			},
		},
	}
	writeThemeFile(t, filepath.Join(extensionDir, "package.json"), mustJSON(t, manifest))
	writeThemeFile(t, filepath.Join(extensionsDir, "broken-manifest", "package.json"), "{ not json")

	writeThemeFile(t, filepath.Join(themesDir, "custom-a.jsonc"), `{
  // JSONC theme with a trailing comma
  "name": "Custom A",
  "type": "light",
  "colors": {
    "editor.background": "#FBF7EF",
    "editor.foreground": "#241F35",
  },
}`)
	writeThemeFile(t, filepath.Join(themesDir, "custom-b.json"), `{
  "name": "Custom B",
  "type": "dark",
  "colors": {
    "editor.background": "#101018",
    "editor.foreground": "#F0F0FA"
  }
}`)
	writeThemeFile(t, filepath.Join(themesDir, "broken.json"), "{ broken")
	writeThemeFile(t, filepath.Join(themesDir, "notes.txt"), "not a theme")
	writeThemeFile(t, filepath.Join(themesDir, "nested", "deep.json"), `{
  "name": "Deep",
  "type": "dark",
  "colors": {
    "editor.background": "#0D0D13",
    "editor.foreground": "#EEEEF6"
  }
}`)

	return ScanOptions{ExtensionsDir: extensionsDir, ThemesDir: themesDir}, extensionDir
}

func mustJSON(t *testing.T, payload any) string {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return string(encoded)
}

func TestScanDiscoversExtensionsAndCustomThemes(t *testing.T) {
	opts, extensionDir := buildScanFixture(t)
	entries, err := Scan(opts)
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("Scan returned %d entries, want 4: %+v", len(entries), entries)
	}

	wantIDs := []string{
		"custom:custom-a",
		"custom:custom-b",
		"extension:plum-theme-pack:plum-dark",
		"extension:plum-theme-pack:plum-hc",
	}
	for i, want := range wantIDs {
		if entries[i].ID != want {
			t.Errorf("entry %d id = %q, want %q", i, entries[i].ID, want)
		}
	}

	byID := map[string]ThemeEntry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}

	customA := byID["custom:custom-a"]
	if customA.Name != "Custom A" || customA.Kind != KindLight || customA.Source != SourceCustom {
		t.Errorf("custom-a = %+v", customA)
	}
	if customA.Root != opts.ThemesDir {
		t.Errorf("custom-a root = %q, want %q", customA.Root, opts.ThemesDir)
	}

	dark := byID["extension:plum-theme-pack:plum-dark"]
	if dark.Name != "Plum Dark" || dark.Kind != KindDark || dark.Source != SourceExtension {
		t.Errorf("plum dark = %+v", dark)
	}
	if dark.Extension != "plum-theme-pack" || dark.Label != "Plum Dark" {
		t.Errorf("plum dark metadata = %+v", dark)
	}
	if dark.Root != extensionDir {
		t.Errorf("plum dark root = %q, want %q", dark.Root, extensionDir)
	}
	if !strings.HasSuffix(dark.Path, filepath.Join("themes", "plum-dark.json")) {
		t.Errorf("plum dark path = %q", dark.Path)
	}

	highContrast := byID["extension:plum-theme-pack:plum-hc"]
	if highContrast.Kind != KindHCDark {
		t.Errorf("plum hc kind = %q, want %q", highContrast.Kind, KindHCDark)
	}
	if !strings.HasSuffix(highContrast.Path, filepath.Join("themes", "plum-hc.json")) {
		t.Errorf("plum hc path = %q", highContrast.Path)
	}

	for _, entry := range entries {
		if strings.Contains(entry.Path, "escaped.json") || strings.Contains(entry.Path, "absolute.json") {
			t.Errorf("traversal candidate leaked into the results: %+v", entry)
		}
		if strings.Contains(entry.Path, "nested") {
			t.Errorf("nested theme directory should not be scanned: %+v", entry)
		}
		if strings.Contains(entry.Path, "broken") {
			t.Errorf("broken fixture leaked into the results: %+v", entry)
		}
	}
}

func TestScanMissingDirectoriesAreEmpty(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		opts ScanOptions
	}{
		{"missing both", ScanOptions{ExtensionsDir: filepath.Join(root, "nope"), ThemesDir: filepath.Join(root, "nope2")}},
		{"empty options", ScanOptions{}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			entries, err := Scan(tc.opts)
			if err != nil {
				t.Fatalf("Scan returned error: %v", err)
			}
			if len(entries) != 0 {
				t.Errorf("Scan returned %d entries, want 0", len(entries))
			}
		})
	}
}

func TestScanRejectsExtensionThemeOutsideItsDirectory(t *testing.T) {
	root := t.TempDir()
	extensionsDir := filepath.Join(root, "extensions")
	extensionDir := filepath.Join(extensionsDir, "sneaky")
	writeThemeFile(t, filepath.Join(root, "payload.json"), `{
  "name": "Payload",
  "type": "dark",
  "colors": {
    "editor.background": "#101010"
  }
}`)
	writeThemeFile(t, filepath.Join(extensionDir, "themes", "real.json"), `{
  "name": "Real",
  "type": "dark",
  "colors": {
    "editor.background": "#111111"
  }
}`)
	manifest := map[string]any{
		"name": "sneaky",
		"contributes": map[string]any{
			"themes": []map[string]string{
				{"label": "Payload", "uiTheme": "vs-dark", "path": "../../payload.json"},
				{"label": "Real", "uiTheme": "vs-dark", "path": "./themes/real.json"},
			},
		},
	}
	writeThemeFile(t, filepath.Join(extensionDir, "package.json"), mustJSON(t, manifest))

	entries, err := Scan(ScanOptions{ExtensionsDir: extensionsDir})
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("Scan returned %d entries, want only the contained theme: %+v", len(entries), entries)
	}
	if entries[0].Name != "Real" {
		t.Errorf("entry = %+v, want Real", entries[0])
	}
}

func TestSafeJoinRejectsEscapes(t *testing.T) {
	base := filepath.Join(t.TempDir(), "extension")
	if err := os.MkdirAll(base, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ok := []string{"theme.json", "./themes/dark.json", "themes/deep/dark.json"}
	for _, rel := range ok {
		resolved, err := safeJoin(base, rel)
		if err != nil {
			t.Errorf("safeJoin(%q) returned error: %v", rel, err)
			continue
		}
		if !strings.HasPrefix(resolved, base+string(filepath.Separator)) {
			t.Errorf("safeJoin(%q) = %q, want a path under %q", rel, resolved, base)
		}
	}
	rejected := []string{"", "  ", "../outside.json", "themes/../../outside.json", "/etc/passwd", ".."}
	for _, rel := range rejected {
		if resolved, err := safeJoin(base, rel); err == nil {
			t.Errorf("safeJoin(%q) = %q, want an error", rel, resolved)
		}
	}
}

func TestSafeJoinRejectsSymlinkedEscapes(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "extension")
	outside := filepath.Join(root, "outside")
	writeThemeFile(t, filepath.Join(outside, "theme.json"), `{
  "name": "Outside",
  "type": "dark",
  "colors": {}
}`)
	if err := os.MkdirAll(base, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(base, "linked")
	if err := os.Symlink(outside, link); err != nil {
		// Platforms without symlink support simply skip this containment check;
		// the lexical guard above still applies.
		return
	}
	if resolved, err := safeJoin(base, "linked/theme.json"); err == nil {
		t.Fatalf("safeJoin followed a symlink out of the extension: %q", resolved)
	}
}

func TestKindHelpers(t *testing.T) {
	typeCases := []struct {
		input string
		want  Kind
		ok    bool
	}{
		{"dark", KindDark, true},
		{"vs-dark", KindDark, true},
		{"light", KindLight, true},
		{"vs", KindLight, true},
		{"hc", KindHCDark, true},
		{"hc-black", KindHCDark, true},
		{"hc-light", KindHCLight, true},
		{"  VS-DARK  ", KindDark, true},
		{"solarized", "", false},
		{"", "", false},
	}
	for _, tc := range typeCases {
		got, ok := kindFromType(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("kindFromType(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}
	canvasCases := []struct {
		input string
		want  Kind
		ok    bool
	}{
		{"#000000", KindDark, true},
		{"#101018", KindDark, true},
		{"#FFFFFF", KindLight, true},
		{"#FBF7EF", KindLight, true},
		{"", "", false},
		{"nonsense", "", false},
	}
	for _, tc := range canvasCases {
		got, ok := kindFromCanvas(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("kindFromCanvas(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}
	if !KindDark.IsDark() || !KindHCDark.IsDark() || KindLight.IsDark() || KindHCLight.IsDark() {
		t.Error("IsDark misclassified a theme kind")
	}
}

func TestSlugify(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"Plum Dark", "plum-dark"},
		{"  A/B  C  ", "a-b-c"},
		{"Midnight Plum Dark 2024", "midnight-plum-dark-2024"},
		{"Custom A", "custom-a"},
		{"!!!", "theme"},
		{"", "theme"},
	}
	for _, tc := range cases {
		if got := slugify(tc.input); got != tc.want {
			t.Errorf("slugify(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestFileStem(t *testing.T) {
	if got := fileStem(filepath.Join("a", "plum-dark.jsonc")); got != "plum-dark" {
		t.Errorf("fileStem = %q, want plum-dark", got)
	}
}
