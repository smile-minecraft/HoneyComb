package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// minimalSobekManifest is the smallest manifest the host accepts.
const minimalSobekManifest = `id = "com.example.min"
name = "Minimal"
version = "1.0.0"
runtime = "sobek"
entry = "main.js"
`

// TestParseManifestAcceptsCompleteDescriptor covers every extension point and
// permission class in one descriptor.
func TestParseManifestAcceptsCompleteDescriptor(t *testing.T) {
	dir := t.TempDir()
	manifest, err := ParseManifest(dir, []byte(sobekManifest))
	if err != nil {
		t.Fatalf("ParseManifest() error = %v", err)
	}
	if got, want := manifest.ID, "com.example.hello"; got != want {
		t.Fatalf("ID = %q, want %q", got, want)
	}
	if got, want := manifest.Runtime, "sobek"; string(got) != want {
		t.Fatalf("Runtime = %q, want %q", got, want)
	}
	if len(manifest.Contributes.Channels) != 1 || len(manifest.Contributes.Surfaces) != 1 ||
		len(manifest.Contributes.UsageActions) != 1 || len(manifest.Contributes.Commands) != 1 ||
		len(manifest.Contributes.EventHooks) != 1 || len(manifest.Contributes.Themes) != 1 ||
		len(manifest.Contributes.Providers) != 1 {
		t.Fatalf("contributes were not decoded: %+v", manifest.Contributes)
	}
	surface := manifest.Contributes.Surfaces[0]
	if surface.Shortcut != "cmd+shift+h" || surface.WebviewPreview != "webview/index.html" {
		t.Fatalf("surface decoded as %+v", surface)
	}
	hook := manifest.Contributes.EventHooks[0]
	if hook.Handler != "onWorkUpdated" || len(hook.Events) != 1 || hook.Events[0] != "work.updated" {
		t.Fatalf("event hook decoded as %+v", hook)
	}
	theme := manifest.Contributes.Themes[0]
	if string(theme.Kind) != "dark" {
		t.Fatalf("theme kind = %q, want dark", theme.Kind)
	}
	if manifest.Path != filepath.Join(dir, ManifestFileName) {
		t.Fatalf("Path = %q, want %q", manifest.Path, filepath.Join(dir, ManifestFileName))
	}
	if len(manifest.Permissions.Network) != 1 || manifest.Permissions.Network[0] != "api.example.com" {
		t.Fatalf("network permission = %+v", manifest.Permissions.Network)
	}
}

// TestParseManifestAcceptsProcessRuntime covers the out-of-process runtime.
func TestParseManifestAcceptsProcessRuntime(t *testing.T) {
	manifest, err := ParseManifest(t.TempDir(), []byte(`id = "com.example.proc"
name = "Process"
version = "0.1.0"
runtime = "process"
entry = "bin/plugin"
`))
	if err != nil {
		t.Fatalf("ParseManifest() error = %v", err)
	}
	if manifest.Runtime != "process" {
		t.Fatalf("Runtime = %q, want process", manifest.Runtime)
	}
}

// TestParseManifestRejectsInvalidDescriptors is the table of descriptors the
// host must refuse.
func TestParseManifestRejectsInvalidDescriptors(t *testing.T) {
	cases := []struct {
		name      string
		manifest  string
		wantField string
		wantErr   error
	}{
		{
			name: "unknown key",
			manifest: `id = "com.example.min"
name = "Minimal"
version = "1.0.0"
runtime = "sobek"
entry = "main.js"
surprise = "value"
`,
			wantErr: ErrInvalidManifest,
		},
		{
			name: "unknown permission",
			manifest: `id = "com.example.min"
name = "Minimal"
version = "1.0.0"
runtime = "sobek"
entry = "main.js"

[permissions]
filesystem = ["everything"]
`,
			wantErr: ErrInvalidManifest,
		},
		{
			name:      "wasm runtime is not hosted",
			manifest:  strings.Replace(minimalSobekManifest, "sobek", "wasm", 1),
			wantField: "runtime",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:     "unknown runtime",
			manifest: strings.Replace(minimalSobekManifest, "sobek", "python", 1),
			wantErr:  ErrInvalidManifest,
		},
		{
			name:      "id with uppercase",
			manifest:  strings.Replace(minimalSobekManifest, "com.example.min", "Com.Example.Min", 1),
			wantField: "id",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "id traversal",
			manifest:  strings.Replace(minimalSobekManifest, "com.example.min", "..", 1),
			wantField: "id",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:     "missing entry",
			manifest: strings.Replace(minimalSobekManifest, "entry = \"main.js\"", "", 1),
			wantErr:  ErrInvalidManifest,
		},
		{
			name:      "absolute entry",
			manifest:  strings.Replace(minimalSobekManifest, "main.js", "/etc/passwd", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "url entry",
			manifest:  strings.Replace(minimalSobekManifest, "main.js", "https://example.com/main.js", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "parent traversal entry",
			manifest:  strings.Replace(minimalSobekManifest, "main.js", "../escape.js", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "nested traversal entry",
			manifest:  strings.Replace(minimalSobekManifest, "main.js", "bin/../../escape.js", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "windows entry",
			manifest:  strings.Replace(minimalSobekManifest, "entry = \"main.js\"", "entry = 'bin\\main.js'", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:      "drive letter entry",
			manifest:  strings.Replace(minimalSobekManifest, "main.js", "C:main.js", 1),
			wantField: "entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name:     "non semantic version",
			manifest: strings.Replace(minimalSobekManifest, "1.0.0", "1.0", 1),
			wantErr:  ErrInvalidManifest,
		},
		{
			name: "surface preview traversal",
			manifest: minimalSobekManifest + `
[[contributes.surfaces]]
id = "s"
title = "S"
webviewPreview = "../../outside.html"
`,
			wantField: "contributes.surfaces[0].webviewPreview",
			wantErr:   ErrInvalidManifest,
		},
		{
			name: "channel icon url",
			manifest: minimalSobekManifest + `
[[contributes.channels]]
id = "c"
section = "plugins"
title = "C"
icon = "https://cdn.example.com/icon.svg"
`,
			wantField: "contributes.channels[0].icon",
			wantErr:   ErrInvalidManifest,
		},
		{
			name: "usage action icon traversal",
			manifest: minimalSobekManifest + `
[[contributes.usageActions]]
id = "a"
section = "usage"
title = "A"
command = "hello.greet"
icon = "../icon.svg"
`,
			wantField: "contributes.usageActions[0].icon",
			wantErr:   ErrInvalidManifest,
		},
		{
			name: "theme absolute path",
			manifest: minimalSobekManifest + `
[[contributes.themes]]
id = "t"
name = "T"
path = "/tmp/theme.json"
kind = "dark"
`,
			wantField: "contributes.themes[0].path",
			wantErr:   ErrInvalidManifest,
		},
		{
			name: "provider traversal entry",
			manifest: minimalSobekManifest + `
[[contributes.providers]]
id = "p"
kind = "mcp"
name = "P"
entry = "../provider.json"
`,
			wantField: "contributes.providers[0].entry",
			wantErr:   ErrInvalidManifest,
		},
		{
			name: "unsupported theme kind",
			manifest: minimalSobekManifest + `
[[contributes.themes]]
id = "t"
name = "T"
path = "themes/t.json"
kind = "solarized"
`,
			wantErr: ErrInvalidManifest,
		},
		{
			name: "duplicate command id",
			manifest: minimalSobekManifest + `
[[contributes.commands]]
id = "dup"
title = "One"

[[contributes.commands]]
id = "dup"
title = "Two"
`,
			wantErr: ErrInvalidManifest,
		},
		{
			name:     "empty document",
			manifest: "",
			wantErr:  ErrInvalidManifest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest, err := ParseManifest(t.TempDir(), []byte(tc.manifest))
			if err == nil {
				t.Fatalf("ParseManifest() succeeded with %+v, want error", manifest)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantField != "" {
				var fieldErr *ManifestError
				if !errors.As(err, &fieldErr) {
					t.Fatalf("error = %v, want *ManifestError", err)
				}
				if fieldErr.Field != tc.wantField {
					t.Fatalf("field = %q, want %q", fieldErr.Field, tc.wantField)
				}
			}
		})
	}
}

// TestParseManifestRejectsOversizedDocument proves the size cap is enforced
// before the document is decoded.
func TestParseManifestRejectsOversizedDocument(t *testing.T) {
	oversized := minimalSobekManifest + "\n# " + strings.Repeat("x", maxManifestBytes)
	if _, err := ParseManifest(t.TempDir(), []byte(oversized)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("error = %v, want ErrInvalidManifest", err)
	}
}

// TestSafeRelativePath is the table of path shapes the host classifies.
func TestSafeRelativePath(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "simple file", value: "main.js"},
		{name: "nested file", value: "assets/icons/icon.svg"},
		{name: "dotfile", value: ".hidden.js"},
		{name: "empty", value: "", wantErr: true},
		{name: "whitespace only", value: "   ", wantErr: true},
		{name: "surrounding whitespace", value: " main.js", wantErr: true},
		{name: "absolute", value: "/etc/passwd", wantErr: true},
		{name: "parent", value: "../escape.js", wantErr: true},
		{name: "nested parent", value: "a/../../escape.js", wantErr: true},
		{name: "current directory", value: "./main.js", wantErr: true},
		{name: "empty segment", value: "assets//icon.svg", wantErr: true},
		{name: "trailing slash", value: "assets/", wantErr: true},
		{name: "windows separators", value: "assets\\icon.svg", wantErr: true},
		{name: "url", value: "https://example.com/main.js", wantErr: true},
		{name: "file url", value: "file:///etc/passwd", wantErr: true},
		{name: "drive prefix", value: "C:main.js", wantErr: true},
		{name: "control character", value: "main\u0000.js", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := safeRelativePath(tc.value)
			if tc.wantErr && err == nil {
				t.Fatalf("safeRelativePath(%q) = nil, want error", tc.value)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("safeRelativePath(%q) = %v, want nil", tc.value, err)
			}
		})
	}
}

// TestResolveAssetRejectsSymlinkEscapes proves EvalSymlinks containment: a
// symlink inside the plugin directory cannot point the host at a file outside.
func TestResolveAssetRejectsSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside.js")
	writeTestFile(t, outside, "// outside")
	dir := writePlugin(t, root, "com.example.min", minimalSobekManifest, map[string]string{"main.js": "// inside"})
	link := filepath.Join(dir, "escape.js")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("creating symlink: %v", err)
	}

	if _, err := ResolveAsset(dir, "escape.js"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("ResolveAsset(escape.js) error = %v, want ErrPathEscape", err)
	}
	resolved, err := ResolveAsset(dir, "main.js")
	if err != nil {
		t.Fatalf("ResolveAsset(main.js) error = %v", err)
	}
	if want := filepath.Join(canonicalDir(t, dir), "main.js"); resolved != want {
		t.Fatalf("ResolveAsset(main.js) = %q, want %q", resolved, want)
	}
	if _, err := ResolveAsset(dir, "../outside.js"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ResolveAsset(../outside.js) error = %v, want ErrUnsafePath", err)
	}
	if _, err := ResolveAsset(dir, "missing.js"); err == nil {
		t.Fatal("ResolveAsset(missing.js) = nil, want error")
	}
}

// TestLoadManifestRejectsSymlinkedDescriptor proves a manifest that is itself a
// symlink is refused.
func TestLoadManifestRejectsSymlinkedDescriptor(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real.toml")
	writeTestFile(t, real, minimalSobekManifest)
	dir := filepath.Join(root, "com.example.min")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("creating directory: %v", err)
	}
	if err := os.Symlink(real, filepath.Join(dir, ManifestFileName)); err != nil {
		t.Fatalf("creating symlink: %v", err)
	}
	if _, err := LoadManifest(dir); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("LoadManifest() error = %v, want ErrUnsafePath", err)
	}
}

// TestLoadManifestRoundTripsAFile proves the on-disk reader matches the parser.
func TestLoadManifestRoundTripsAFile(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "com.example.hello", sobekManifest, nil)
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	if manifest.ID != "com.example.hello" || manifest.Dir != dir {
		t.Fatalf("manifest = %+v", manifest)
	}
}
