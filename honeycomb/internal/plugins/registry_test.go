package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// registryFixture writes the full hello plugin and returns its directory.
func registryFixture(t *testing.T) string {
	t.Helper()
	return writePlugin(t, t.TempDir(), "com.example.hello", sobekManifest, helloPluginFiles())
}

// registrationFor turns a plugin directory into the registration its manifest
// declares.
func registrationFor(t *testing.T, dir string) Registration {
	t.Helper()
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	return Registration{PluginID: manifest.ID, Dir: dir, Contributes: manifest.Contributes}
}

// registryWithGrants returns a registry whose firewall granted the hello
// manifest permissions.
func registryWithGrants(t *testing.T, sink *recordingSink, pluginID string, perms protocol.PluginPermissions) *Registry {
	t.Helper()
	firewall := NewFirewall(NewAuditor(sink))
	firewall.Grant(pluginID, perms)
	return NewRegistry(firewall)
}

// TestRegistryRegistersAllSevenExtensionPoints walks every extension point and
// the asset resolution each one performs.
func TestRegistryRegistersAllSevenExtensionPoints(t *testing.T) {
	dir := registryFixture(t)
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	sink := &recordingSink{}
	registry := registryWithGrants(t, sink, manifest.ID, manifest.Permissions)
	ctx := context.Background()
	if err := registry.Register(ctx, Registration{
		PluginID:    manifest.ID,
		Dir:         dir,
		Contributes: manifest.Contributes,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	if len(registry.Channels()) != 1 || len(registry.Surfaces()) != 1 || len(registry.UsageActions()) != 1 ||
		len(registry.Commands()) != 1 || len(registry.EventHooks()) != 1 || len(registry.Themes()) != 1 ||
		len(registry.Providers()) != 1 {
		t.Fatalf("registry did not publish all seven extension points")
	}

	channel, ok := registry.Channel("hello-channel")
	if !ok {
		t.Fatal("Channel(hello-channel) not found")
	}
	if want := filepath.Join(canonicalDir(t, dir), "assets", "icon.svg"); channel.IconPath != want {
		t.Fatalf("channel icon = %q, want %q", channel.IconPath, want)
	}

	surface, ok := registry.Surface("hello-surface")
	if !ok {
		t.Fatal("Surface(hello-surface) not found")
	}
	if want := filepath.Join(canonicalDir(t, dir), "webview", "index.html"); surface.PreviewPath != want {
		t.Fatalf("preview path = %q, want %q", surface.PreviewPath, want)
	}
	if want := filepath.Join(canonicalDir(t, dir), "assets", "icon.svg"); surface.IconPath != want {
		t.Fatalf("surface icon = %q, want %q", surface.IconPath, want)
	}

	command, ok := registry.Command("hello.greet")
	if !ok {
		t.Fatal("Command(hello.greet) not found")
	}
	if command.Accelerator != "cmd+shift+g" {
		t.Fatalf("accelerator = %q, want cmd+shift+g", command.Accelerator)
	}
	if kind, pluginID, id, owned := registry.KeybindingOwner("Shift+Cmd+G"); !owned || kind != kindCommand ||
		pluginID != manifest.ID || id != "hello.greet" {
		t.Fatalf("KeybindingOwner() = %v %q %q %v", kind, pluginID, id, owned)
	}

	theme, ok := registry.Theme("hello-theme")
	if !ok {
		t.Fatal("Theme(hello-theme) not found")
	}
	if want := filepath.Join(canonicalDir(t, dir), "themes", "hello.json"); theme.ThemePath != want {
		t.Fatalf("theme path = %q, want %q", theme.ThemePath, want)
	}

	provider, ok := registry.Provider("hello-provider")
	if !ok {
		t.Fatal("Provider(hello-provider) not found")
	}
	if want := filepath.Join(canonicalDir(t, dir), "providers", "mcp.json"); provider.EntryPath != want {
		t.Fatalf("provider entry = %q, want %q", provider.EntryPath, want)
	}

	hooks := registry.EventHooksFor("work.updated")
	if len(hooks) != 1 || hooks[0].Contribution.Handler != "onWorkUpdated" {
		t.Fatalf("EventHooksFor(work.updated) = %+v", hooks)
	}
	if got := registry.EventHooksFor("work.created"); len(got) != 0 {
		t.Fatalf("EventHooksFor(work.created) = %+v, want none", got)
	}
	if got := registry.count(manifest.ID); got != 7 {
		t.Fatalf("count() = %d, want 7", got)
	}
}

// TestRegistryRefusesDuplicateAndReservedIdentifiers covers the conflict rules
// of the registry.
func TestRegistryRefusesDuplicateAndReservedIdentifiers(t *testing.T) {
	dir := registryFixture(t)
	perms := protocol.PluginPermissions{UI: []string{
		CapabilityChannelRegister, CapabilitySurfaceRegister, CapabilityCommandRegister,
		CapabilityUsageActionRegister, CapabilityEventHookSubscribe, CapabilityThemeRegister,
		CapabilityProviderRegister,
	}}

	cases := []struct {
		name       string
		contribute func() protocol.PluginContributes
	}{
		{
			name: "duplicate channel id",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
					{ID: "shared", Section: "plugins", Title: "One"},
					{ID: "shared", Section: "plugins", Title: "Two"},
				}}
			},
		},
		{
			name: "built-in channel sessions",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
					{ID: "sessions", Section: "plugins", Title: "Sessions"},
				}}
			},
		},
		{
			name: "built-in channel hex-map",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
					{ID: "hex-map", Section: "plugins", Title: "Hex map"},
				}}
			},
		},
		{
			name: "built-in channel kanban",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
					{ID: "kanban", Section: "plugins", Title: "Kanban"},
				}}
			},
		},
		{
			name: "keybinding conflict inside one plugin",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{
					Commands: []protocol.PluginCommandContribution{{ID: "a", Title: "A", Keybinding: "cmd+shift+g"}},
					Surfaces: []protocol.PluginSurfaceContribution{{ID: "s", Title: "S", Shortcut: "Shift+Cmd+G"}},
				}
			},
		},
		{
			name: "malformed keybinding",
			contribute: func() protocol.PluginContributes {
				return protocol.PluginContributes{
					Commands: []protocol.PluginCommandContribution{{ID: "a", Title: "A", Keybinding: "cmd+shift"}},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			registry := registryWithGrants(t, sink, "com.example.other", perms)
			err := registry.Register(context.Background(), Registration{
				PluginID:    "com.example.other",
				Dir:         dir,
				Contributes: tc.contribute(),
			})
			if err == nil {
				t.Fatal("Register() = nil, want a conflict error")
			}
			if !errors.Is(err, ErrRegistryConflict) && !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("error = %v, want a conflict or manifest error", err)
			}
			if registry.Registered("com.example.other") {
				t.Fatal("a refused registration must leave nothing behind")
			}
			if got := registry.count("com.example.other"); got != 0 {
				t.Fatalf("count() = %d, want 0", got)
			}
		})
	}
}

// TestRegistryRefusesIDTakenByAnotherPlugin proves ids are globally exclusive
// and a failed registration leaves the first plugin untouched.
func TestRegistryRefusesIDTakenByAnotherPlugin(t *testing.T) {
	dir := registryFixture(t)
	perms := protocol.PluginPermissions{UI: []string{CapabilityChannelRegister, CapabilityCommandRegister}}
	sink := &recordingSink{}
	registry := registryWithGrants(t, sink, "com.example.first", perms)
	registry.firewall.Grant("com.example.second", perms)
	ctx := context.Background()

	if err := registry.Register(ctx, Registration{
		PluginID: "com.example.first",
		Dir:      dir,
		Contributes: protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
			{ID: "shared", Section: "plugins", Title: "First"},
		}},
	}); err != nil {
		t.Fatalf("first Register() error = %v", err)
	}
	err := registry.Register(ctx, Registration{
		PluginID: "com.example.second",
		Dir:      dir,
		Contributes: protocol.PluginContributes{
			Channels: []protocol.PluginChannelContribution{{ID: "shared", Section: "plugins", Title: "Second"}},
			Commands: []protocol.PluginCommandContribution{{ID: "second.command", Title: "Second"}},
		},
	})
	if !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("second Register() error = %v, want ErrRegistryConflict", err)
	}
	if _, leaked := registry.Command("second.command"); leaked {
		t.Fatal("a refused registration leaked a command")
	}
	channel, ok := registry.Channel("shared")
	if !ok || channel.PluginID != "com.example.first" {
		t.Fatalf("channel = %+v, want the first plugin's channel", channel)
	}
}

// TestRegistryRefusesKeybindingTakenByAnotherPlugin proves shortcut exclusivity
// holds across plugins.
func TestRegistryRefusesKeybindingTakenByAnotherPlugin(t *testing.T) {
	dir := registryFixture(t)
	perms := protocol.PluginPermissions{UI: []string{CapabilityCommandRegister}}
	registry := registryWithGrants(t, &recordingSink{}, "com.example.first", perms)
	registry.firewall.Grant("com.example.second", perms)
	ctx := context.Background()

	if err := registry.Register(ctx, Registration{
		PluginID: "com.example.first",
		Dir:      dir,
		Contributes: protocol.PluginContributes{Commands: []protocol.PluginCommandContribution{
			{ID: "first.command", Title: "First", Keybinding: "cmd+shift+g"},
		}},
	}); err != nil {
		t.Fatalf("first Register() error = %v", err)
	}
	err := registry.Register(ctx, Registration{
		PluginID: "com.example.second",
		Dir:      dir,
		Contributes: protocol.PluginContributes{Commands: []protocol.PluginCommandContribution{
			{ID: "second.command", Title: "Second", Keybinding: "shift+cmd+g"},
		}},
	})
	if !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("second Register() error = %v, want ErrRegistryConflict", err)
	}
	if _, ok := registry.Command("second.command"); ok {
		t.Fatal("a refused registration leaked a command")
	}
}

// TestRegistryRefusesEscapingPreviewAsset proves the WebviewPreview containment
// check holds even when a registration bypasses the manifest parser.
func TestRegistryRefusesEscapingPreviewAsset(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside.html")
	writeTestFile(t, outside, previewAssetHTML)
	dir := writePlugin(t, root, "com.example.hello", sobekManifest, helloPluginFiles())
	if err := os.Symlink(outside, filepath.Join(dir, "webview", "escape.html")); err != nil {
		t.Fatalf("creating symlink: %v", err)
	}
	perms := protocol.PluginPermissions{UI: []string{CapabilitySurfaceRegister, CapabilityWebviewPreview}}
	sink := &recordingSink{}
	registry := registryWithGrants(t, sink, "com.example.hello", perms)

	cases := []struct {
		name    string
		preview string
		wantErr error
	}{
		{name: "parent traversal", preview: "../outside.html", wantErr: ErrUnsafePath},
		{name: "absolute path", preview: "/etc/hosts", wantErr: ErrUnsafePath},
		{name: "url", preview: "https://example.com/preview.html", wantErr: ErrUnsafePath},
		{name: "symlink escape", preview: "webview/escape.html", wantErr: ErrPathEscape},
		{name: "missing file", preview: "webview/absent.html"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := registry.Register(context.Background(), Registration{
				PluginID: "com.example.hello",
				Dir:      dir,
				Contributes: protocol.PluginContributes{Surfaces: []protocol.PluginSurfaceContribution{
					{ID: "surface", Title: "Surface", WebviewPreview: tc.preview},
				}},
			})
			if err == nil {
				t.Fatal("Register() = nil, want an asset containment error")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if registry.Registered("com.example.hello") {
				t.Fatal("a refused registration must leave nothing behind")
			}
		})
	}
}

// TestRegistryRefusesExternalThemeReferences proves a theme asset may not reach
// outside the plugin directory.
func TestRegistryRefusesExternalThemeReferences(t *testing.T) {
	cases := []struct {
		name  string
		theme string
	}{
		{
			name:  "external url",
			theme: `{"colors": {"editor.background": "#101010"}, "url": "https://example.com/theme.json"}`,
		},
		{
			name:  "protocol relative url",
			theme: `{"colors": {"editor.background": "#101010"}, "include": "//example.com/theme"}`,
		},
		{
			name:  "css import",
			theme: `{"colors": {"editor.background": "url(https://example.com/bg.png)"}}`,
		},
		{
			name:  "script scheme",
			theme: `{"colors": {"editor.background": "#101010"}, "note": "javascript:alert(1)"}`,
		},
		{
			name:  "non hex colour",
			theme: `{"colors": {"editor.background": "red"}}`,
		},
		{
			name:  "empty theme",
			theme: `{}`,
		},
		{
			name:  "invalid json",
			theme: "not json",
		},
	}
	perms := protocol.PluginPermissions{UI: []string{CapabilityThemeRegister}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writePlugin(t, t.TempDir(), "com.example.theme", minimalSobekManifest, map[string]string{
				"themes/hello.json": tc.theme,
			})
			registry := registryWithGrants(t, &recordingSink{}, "com.example.theme", perms)
			err := registry.Register(context.Background(), Registration{
				PluginID: "com.example.theme",
				Dir:      dir,
				Contributes: protocol.PluginContributes{Themes: []protocol.PluginThemeContribution{
					{ID: "theme", Name: "Theme", Path: "themes/hello.json", Kind: protocol.ThemeKindDark},
				}},
			})
			if err == nil {
				t.Fatal("Register() = nil, want a theme asset error")
			}
			if !errors.Is(err, ErrInvalidManifest) && !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("error = %v, want a manifest or path error", err)
			}
		})
	}
}

// TestRegistryRefusesEscapingProviderEntry proves a provider asset stays inside
// the plugin directory.
func TestRegistryRefusesEscapingProviderEntry(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "provider.json")
	writeTestFile(t, outside, providerAssetJSON)
	dir := writePlugin(t, root, "com.example.provider", minimalSobekManifest, map[string]string{
		"providers/mcp.json": providerAssetJSON,
	})
	if err := os.Symlink(outside, filepath.Join(dir, "providers", "escape.json")); err != nil {
		t.Fatalf("creating symlink: %v", err)
	}
	registry := registryWithGrants(t, &recordingSink{}, "com.example.provider",
		protocol.PluginPermissions{UI: []string{CapabilityProviderRegister}})
	err := registry.Register(context.Background(), Registration{
		PluginID: "com.example.provider",
		Dir:      dir,
		Contributes: protocol.PluginContributes{Providers: []protocol.PluginProviderContribution{
			{ID: "provider", Kind: protocol.PluginProviderMCP, Name: "Provider", Entry: "providers/escape.json"},
		}},
	})
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Register() error = %v, want ErrPathEscape", err)
	}
}

// TestRegistryRequiresDeclaredPermissions proves the firewall gates every
// extension point before anything is published.
func TestRegistryRequiresDeclaredPermissions(t *testing.T) {
	dir := registryFixture(t)
	sink := &recordingSink{}
	registry := registryWithGrants(t, sink, "com.example.hello", protocol.PluginPermissions{})
	ctx := context.Background()

	if err := registry.Register(ctx, Registration{
		PluginID: "com.example.hello",
		Dir:      dir,
		Contributes: protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
			{ID: "hello-channel", Section: "plugins", Title: "Hello"},
		}},
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Register() error = %v, want ErrPermissionDenied", err)
	}
	if sink.Count(EventPluginPermissionDenied) != 1 {
		t.Fatalf("audit events = %v, want one denial", sink.Kinds())
	}
	if _, ok := registry.Channel("hello-channel"); ok {
		t.Fatal("a denied registration published a channel")
	}
	if got := registry.count("com.example.hello"); got != 0 {
		t.Fatalf("count() = %d, want 0", got)
	}
}

// TestRegistryUnregisterReleasesEverything proves one plugin's unload frees its
// ids, keybindings, and event subscriptions for the next plugin.
func TestRegistryUnregisterReleasesEverything(t *testing.T) {
	dir := registryFixture(t)
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	registry := registryWithGrants(t, &recordingSink{}, manifest.ID, manifest.Permissions)
	registry.firewall.Grant("com.example.second", manifest.Permissions)
	ctx := context.Background()

	if err := registry.Register(ctx, Registration{
		PluginID:    manifest.ID,
		Dir:         dir,
		Contributes: manifest.Contributes,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if err := registry.Register(ctx, Registration{
		PluginID:    "com.example.second",
		Dir:         dir,
		Contributes: manifest.Contributes,
	}); !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("second Register() error = %v, want ErrRegistryConflict", err)
	}
	if removed := registry.Unregister(manifest.ID); removed != 7 {
		t.Fatalf("Unregister() = %d, want 7", removed)
	}
	if registry.Registered(manifest.ID) {
		t.Fatal("plugin is still registered after Unregister()")
	}
	if len(registry.Channels()) != 0 || len(registry.Surfaces()) != 0 || len(registry.UsageActions()) != 0 ||
		len(registry.Commands()) != 0 || len(registry.EventHooks()) != 0 || len(registry.Themes()) != 0 ||
		len(registry.Providers()) != 0 {
		t.Fatal("Unregister() left contributions behind")
	}
	if hooks := registry.EventHooksFor("work.updated"); len(hooks) != 0 {
		t.Fatalf("EventHooksFor() = %+v, want none", hooks)
	}
	if _, _, _, owned := registry.KeybindingOwner("cmd+shift+g"); owned {
		t.Fatal("Unregister() kept the keybinding")
	}
	if err := registry.Register(ctx, Registration{
		PluginID:    "com.example.second",
		Dir:         dir,
		Contributes: manifest.Contributes,
	}); err != nil {
		t.Fatalf("Register() after unload error = %v", err)
	}
	if got := registry.Unregister("com.example.absent"); got != 0 {
		t.Fatalf("Unregister(absent) = %d, want 0", got)
	}
}

// TestRegistryListsInRegistrationOrder proves listings stay deterministic.
func TestRegistryListsInRegistrationOrder(t *testing.T) {
	dir := registryFixture(t)
	perms := protocol.PluginPermissions{UI: []string{CapabilityChannelRegister}}
	registry := registryWithGrants(t, &recordingSink{}, "com.example.first", perms)
	registry.firewall.Grant("com.example.second", perms)
	ctx := context.Background()
	for _, pluginID := range []string{"com.example.first", "com.example.second"} {
		if err := registry.Register(ctx, Registration{
			PluginID: pluginID,
			Dir:      dir,
			Contributes: protocol.PluginContributes{Channels: []protocol.PluginChannelContribution{
				{ID: pluginID + ".channel", Section: "plugins", Title: strings.ToUpper(pluginID)},
			}},
		}); err != nil {
			t.Fatalf("Register(%s) error = %v", pluginID, err)
		}
	}
	channels := registry.Channels()
	if len(channels) != 2 || channels[0].PluginID != "com.example.first" || channels[1].PluginID != "com.example.second" {
		t.Fatalf("channels = %+v, want registration order", channels)
	}
}

// TestNormalizeAccelerator is the table of accelerator shapes the registry
// folds into one canonical form before comparing them.
func TestNormalizeAccelerator(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "empty", value: "", want: ""},
		{name: "cmd shift g", value: "cmd+shift+g", want: "cmd+shift+g"},
		{name: "shift cmd g", value: "Shift+Cmd+G", want: "cmd+shift+g"},
		{name: "command alias", value: "Command+Shift+g", want: "cmd+shift+g"},
		{name: "ctrl alt delete", value: "Ctrl+Alt+Delete", want: "ctrl+alt+delete"},
		{name: "option alias", value: "option+cmd+k", want: "cmd+alt+k"},
		{name: "single key", value: "F2", want: "f2"},
		{name: "modifier only", value: "cmd+shift", wantErr: true},
		{name: "two keys", value: "cmd+a+b", wantErr: true},
		{name: "empty segment", value: "cmd++g", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeAccelerator(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeAccelerator(%q) = %q, want error", tc.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeAccelerator(%q) error = %v", tc.value, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeAccelerator(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}
