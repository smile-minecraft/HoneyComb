package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// recordingSink captures the audit events a host publishes.
type recordingSink struct {
	mu     sync.Mutex
	events []protocol.Event
	fail   error
}

// EmitEvent implements protocol.EventSink.
func (s *recordingSink) EmitEvent(_ context.Context, ev protocol.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.events = append(s.events, ev)
	return nil
}

// Events returns a copy of every captured event.
func (s *recordingSink) Events() []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.Event(nil), s.events...)
}

// Kinds returns the event kinds in capture order.
func (s *recordingSink) Kinds() []string {
	out := make([]string, 0)
	for _, ev := range s.Events() {
		out = append(out, ev.Kind)
	}
	return out
}

// Count returns how many events of one kind were captured.
func (s *recordingSink) Count(kind string) int {
	count := 0
	for _, ev := range s.Events() {
		if ev.Kind == kind {
			count++
		}
	}
	return count
}

// Payloads decodes every payload of one kind into maps.
func (s *recordingSink) Payloads(t *testing.T, kind string) []map[string]any {
	t.Helper()
	out := make([]map[string]any, 0)
	for _, ev := range s.Events() {
		if ev.Kind != kind {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal(ev.Payload, &decoded); err != nil {
			t.Fatalf("decoding %s payload: %v", kind, err)
		}
		out = append(out, decoded)
	}
	return out
}

// writeTestFile writes one fixture file, creating its directory.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("creating %s: %v", filepath.Dir(path), err)
	}
	mode := os.FileMode(0o600)
	if filepath.Ext(path) == "" || filepath.Dir(path) != "" && filepath.Base(filepath.Dir(path)) == "bin" {
		mode = 0o755
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// writePlugin writes one plugin directory under root and returns its path.
func writePlugin(t *testing.T, root, id, manifest string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("creating plugin directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatalf("writing manifest: %v", err)
	}
	for relative, content := range files {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(relative)), content)
	}
	return dir
}

// themeAssetJSON is a minimal VS Code colour theme used by the fixtures.
const themeAssetJSON = "{\n" +
	"  \"name\": \"Hello Dark\",\n" +
	"  \"colors\": {\n" +
	"    \"editor.background\": \"#101010\",\n" +
	"    \"editor.foreground\": \"#f0f0f0\"\n" +
	"  },\n" +
	"  \"tokenColors\": []\n" +
	"}\n"

// previewAssetHTML is a minimal preview asset used by the fixtures.
const previewAssetHTML = "<!doctype html><html><body><p>preview</p></body></html>\n"

// iconAssetSVG is a minimal icon asset used by the fixtures.
const iconAssetSVG = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 8 8\"></svg>"

// providerAssetJSON is a minimal provider asset used by the fixtures.
const providerAssetJSON = "{\"name\": \"hello\"}\n"

// sobekManifest is a manifest that declares every extension point and every
// permission class the host knows about.
const sobekManifest = `id = "com.example.hello"
name = "Hello Plugin"
version = "1.0.0"
description = "Adds a greeting command"
runtime = "sobek"
entry = "main.js"

[permissions]
ui = ["channel.register", "surface.register", "usageAction.register", "command.register", "eventHook.subscribe", "theme.register", "provider.register", "surface.webviewPreview", "ui.render"]
hiveWork = ["work.read"]
workspace = ["workspace.read"]
network = ["api.example.com"]

[[contributes.channels]]
id = "hello-channel"
section = "plugins"
title = "Hello"
icon = "assets/icon.svg"

[[contributes.surfaces]]
id = "hello-surface"
title = "Hello"
shortcut = "cmd+shift+h"
icon = "assets/icon.svg"
webviewPreview = "webview/index.html"

[[contributes.usageActions]]
id = "hello-action"
section = "usage"
title = "Say hello"
icon = "assets/icon.svg"
command = "hello.greet"

[[contributes.commands]]
id = "hello.greet"
title = "Say hello"
keybinding = "cmd+shift+g"
category = "Hello"

[[contributes.eventHooks]]
id = "hello-hook"
events = ["work.updated"]
handler = "onWorkUpdated"

[[contributes.themes]]
id = "hello-theme"
name = "Hello Dark"
path = "themes/hello.json"
kind = "dark"

[[contributes.providers]]
id = "hello-provider"
kind = "mcp"
name = "Hello MCP"
entry = "providers/mcp.json"
`

// helloPluginSource is the sobek entry script used by the host tests. It
// declares a command, an event hook, and a surface renderer.
const helloPluginSource = "register({\n" +
	"  onCommand: function (name, payload) {\n" +
	"    host.log(\"command \" + name);\n" +
	"    return { command: name, greeting: \"hello\", echoed: payload };\n" +
	"  },\n" +
	"  onWorkUpdated: function (payload) {\n" +
	"    return { handled: \"work.updated\", payload: payload };\n" +
	"  },\n" +
	"  onRender: function (surfaceId, payload) {\n" +
	"    return {\n" +
	"      id: \"root\",\n" +
	"      type: \"stack\",\n" +
	"      children: [\n" +
	"        { id: \"title\", type: \"badge\", text: \"Hello \" + (payload && payload.count ? payload.count : 0) },\n" +
	"        { id: \"refresh\", type: \"button\", text: \"Refresh\", actionId: \"hello.greet\" }\n" +
	"      ]\n" +
	"    };\n" +
	"  }\n" +
	"});\n"

// helloPluginFiles is the file set of the hello plugin.
func helloPluginFiles() map[string]string {
	return map[string]string{
		"main.js":            helloPluginSource,
		"assets/icon.svg":    iconAssetSVG,
		"webview/index.html": previewAssetHTML,
		"themes/hello.json":  themeAssetJSON,
		"providers/mcp.json": providerAssetJSON,
	}
}

// newTestTrustStore returns an in-memory trust store for a test.
func newTestTrustStore() *TrustStore { return NewTrustStore() }

// canonicalDir resolves a directory through every symlink so an expectation
// matches the path the host reports after its containment checks. On macOS a
// temp directory under /var resolves to /private/var.
func canonicalDir(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolving %s: %v", path, err)
	}
	return resolved
}
