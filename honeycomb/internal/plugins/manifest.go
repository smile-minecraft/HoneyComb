// Package plugins implements the HoneyComb native plugin host: plugin.toml
// discovery, workspace trust, a least-privilege permission firewall, the seven
// extension points, the dual runtime hosts (embedded sobek sandbox and
// out-of-process JSON-RPC) and the declarative UI schema.
package plugins

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ManifestFileName is the descriptor every plugin directory must ship.
const ManifestFileName = "plugin.toml"

// maxManifestBytes caps the size of a plugin.toml document. Anything larger is
// rejected before it is decoded.
const maxManifestBytes = 256 << 10

// pluginIDPattern constrains plugin ids so that an id can also name the plugin
// directory without introducing any path traversal surface.
var pluginIDPattern = regexp.MustCompile("^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$")

// Sentinel errors returned by the plugin host. Callers compare with errors.Is.
var (
	// ErrInvalidManifest reports a plugin.toml that violates host policy.
	ErrInvalidManifest = errors.New("plugins: invalid manifest")
	// ErrUnsafePath reports an absolute, traversing, URL, or escaping path.
	ErrUnsafePath = errors.New("plugins: unsafe plugin path")
	// ErrPathEscape reports a path that resolves outside the plugin directory.
	ErrPathEscape = errors.New("plugins: path escapes plugin directory")
	// ErrWorkspaceNotTrusted reports a project plugin loaded without trust.
	ErrWorkspaceNotTrusted = errors.New("plugins: workspace not trusted")
	// ErrPermissionDenied reports a capability the firewall refused.
	ErrPermissionDenied = errors.New("plugins: permission denied")
	// ErrRuntimeUnavailable reports a runtime that cannot serve a request.
	ErrRuntimeUnavailable = errors.New("plugins: runtime unavailable")
	// ErrSandboxTimeout reports an embedded invocation that ran out of time.
	ErrSandboxTimeout = errors.New("plugins: sandbox timeout")
	// ErrSandboxBudget reports an embedded invocation that ran out of budget.
	ErrSandboxBudget = errors.New("plugins: sandbox budget exhausted")
	// ErrHandlerNotFound reports a missing plugin entry point.
	ErrHandlerNotFound = errors.New("plugins: handler not found")
	// ErrRegistryConflict reports an id or keybinding already taken.
	ErrRegistryConflict = errors.New("plugins: registry conflict")
	// ErrUIContract reports a declarative UI tree or patch the host rejects.
	ErrUIContract = errors.New("plugins: ui contract violation")
	// ErrProcessProtocol reports a malformed JSON-RPC exchange.
	ErrProcessProtocol = errors.New("plugins: process protocol error")
	// ErrRuntimeTimeout reports a runtime call that missed its deadline.
	ErrRuntimeTimeout = errors.New("plugins: plugin runtime timed out")
	// ErrHostClosed reports a call made after Close.
	ErrHostClosed = errors.New("plugins: host closed")
)

// ManifestError reports one plugin.toml field the host refuses.
type ManifestError struct {
	// Field is the dotted path of the offending manifest field.
	Field string
	// Reason explains why the field is refused.
	Reason string
}

// Error implements the error interface.
func (e *ManifestError) Error() string {
	return fmt.Sprintf("plugins: manifest field %s %s", e.Field, e.Reason)
}

// Unwrap keeps errors.Is(err, ErrInvalidManifest) working for field errors.
func (e *ManifestError) Unwrap() error { return ErrInvalidManifest }

// Manifest is a decoded plugin.toml descriptor together with the location it
// was read from.
type Manifest struct {
	protocol.PluginManifest
	// Path is the absolute path of the plugin.toml file.
	Path string `json:"-"`
	// Dir is the absolute path of the plugin directory.
	Dir string `json:"-"`
}

// tomlManifest mirrors plugin.toml. Every field is spelled out so that
// DisallowUnknownFields rejects descriptors with keys the host would ignore.
type tomlManifest struct {
	ID          string          `toml:"id"`
	Name        string          `toml:"name"`
	Version     string          `toml:"version"`
	Description string          `toml:"description"`
	Runtime     string          `toml:"runtime"`
	Entry       string          `toml:"entry"`
	Permissions tomlPermissions `toml:"permissions"`
	Contributes tomlContributes `toml:"contributes"`
}

// tomlPermissions mirrors the four permission classes of a plugin.
type tomlPermissions struct {
	UI        []string `toml:"ui"`
	HiveWork  []string `toml:"hiveWork"`
	Workspace []string `toml:"workspace"`
	Network   []string `toml:"network"`
}

// tomlContributes mirrors the seven extension points of a plugin.
type tomlContributes struct {
	Channels     []tomlChannel     `toml:"channels"`
	Surfaces     []tomlSurface     `toml:"surfaces"`
	UsageActions []tomlUsageAction `toml:"usageActions"`
	Commands     []tomlCommand     `toml:"commands"`
	EventHooks   []tomlEventHook   `toml:"eventHooks"`
	Themes       []tomlTheme       `toml:"themes"`
	Providers    []tomlProvider    `toml:"providers"`
}

// tomlChannel mirrors one [[contributes.channels]] entry.
type tomlChannel struct {
	ID      string `toml:"id"`
	Section string `toml:"section"`
	Title   string `toml:"title"`
	Icon    string `toml:"icon"`
}

// tomlSurface mirrors one [[contributes.surfaces]] entry.
type tomlSurface struct {
	ID             string `toml:"id"`
	Title          string `toml:"title"`
	Shortcut       string `toml:"shortcut"`
	Icon           string `toml:"icon"`
	WebviewPreview string `toml:"webviewPreview"`
}

// tomlUsageAction mirrors one [[contributes.usageActions]] entry.
type tomlUsageAction struct {
	ID      string `toml:"id"`
	Section string `toml:"section"`
	Title   string `toml:"title"`
	Icon    string `toml:"icon"`
	Command string `toml:"command"`
}

// tomlCommand mirrors one [[contributes.commands]] entry.
type tomlCommand struct {
	ID         string `toml:"id"`
	Title      string `toml:"title"`
	Keybinding string `toml:"keybinding"`
	Category   string `toml:"category"`
}

// tomlEventHook mirrors one [[contributes.eventHooks]] entry.
type tomlEventHook struct {
	ID      string   `toml:"id"`
	Events  []string `toml:"events"`
	Handler string   `toml:"handler"`
}

// tomlTheme mirrors one [[contributes.themes]] entry.
type tomlTheme struct {
	ID   string `toml:"id"`
	Name string `toml:"name"`
	Path string `toml:"path"`
	Kind string `toml:"kind"`
}

// tomlProvider mirrors one [[contributes.providers]] entry.
type tomlProvider struct {
	ID    string `toml:"id"`
	Kind  string `toml:"kind"`
	Name  string `toml:"name"`
	Entry string `toml:"entry"`
}

// toProtocol converts the decoded TOML document into the protocol manifest.
func (m tomlManifest) toProtocol() protocol.PluginManifest {
	contributes := protocol.PluginContributes{}
	for _, channel := range m.Contributes.Channels {
		contributes.Channels = append(contributes.Channels, protocol.PluginChannelContribution{
			ID:      channel.ID,
			Section: channel.Section,
			Title:   channel.Title,
			Icon:    channel.Icon,
		})
	}
	for _, surface := range m.Contributes.Surfaces {
		contributes.Surfaces = append(contributes.Surfaces, protocol.PluginSurfaceContribution{
			ID:             surface.ID,
			Title:          surface.Title,
			Shortcut:       surface.Shortcut,
			Icon:           surface.Icon,
			WebviewPreview: surface.WebviewPreview,
		})
	}
	for _, action := range m.Contributes.UsageActions {
		contributes.UsageActions = append(contributes.UsageActions, protocol.PluginUsageActionContribution{
			ID:      action.ID,
			Section: action.Section,
			Title:   action.Title,
			Icon:    action.Icon,
			Command: action.Command,
		})
	}
	for _, command := range m.Contributes.Commands {
		contributes.Commands = append(contributes.Commands, protocol.PluginCommandContribution{
			ID:         command.ID,
			Title:      command.Title,
			Keybinding: command.Keybinding,
			Category:   command.Category,
		})
	}
	for _, hook := range m.Contributes.EventHooks {
		contributes.EventHooks = append(contributes.EventHooks, protocol.PluginEventHookContribution{
			ID:      hook.ID,
			Events:  hook.Events,
			Handler: hook.Handler,
		})
	}
	for _, theme := range m.Contributes.Themes {
		contributes.Themes = append(contributes.Themes, protocol.PluginThemeContribution{
			ID:   theme.ID,
			Name: theme.Name,
			Path: theme.Path,
			Kind: protocol.ThemeKind(theme.Kind),
		})
	}
	for _, provider := range m.Contributes.Providers {
		contributes.Providers = append(contributes.Providers, protocol.PluginProviderContribution{
			ID:    provider.ID,
			Kind:  protocol.PluginProviderKind(provider.Kind),
			Name:  provider.Name,
			Entry: provider.Entry,
		})
	}
	return protocol.PluginManifest{
		ID:          m.ID,
		Name:        m.Name,
		Version:     m.Version,
		Description: m.Description,
		Runtime:     protocol.PluginRuntime(m.Runtime),
		Entry:       m.Entry,
		Permissions: protocol.PluginPermissions{
			UI:        m.Permissions.UI,
			HiveWork:  m.Permissions.HiveWork,
			Workspace: m.Permissions.Workspace,
			Network:   m.Permissions.Network,
		},
		Contributes: contributes,
	}
}

// ParseManifest decodes and validates a plugin.toml document stored in dir.
// Unknown keys, oversized documents, and every path that could leave dir are
// rejected: the manifest is the plugin's whole declared authority.
func ParseManifest(dir string, data []byte) (*Manifest, error) {
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidManifest, ManifestFileName, maxManifestBytes)
	}
	var raw tomlManifest
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: decoding %s: %w", ErrInvalidManifest, ManifestFileName, err)
	}
	manifest := &Manifest{
		PluginManifest: raw.toProtocol(),
		Path:           filepath.Join(dir, ManifestFileName),
		Dir:            filepath.Dir(filepath.Join(dir, ManifestFileName)),
	}
	if err := validateManifest(manifest); err != nil {
		return nil, err
	}
	return manifest, nil
}

// LoadManifest reads and validates <dir>/plugin.toml. The descriptor must be a
// regular file reached without following a symlink.
func LoadManifest(dir string) (*Manifest, error) {
	path := filepath.Join(dir, ManifestFileName)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("plugins: reading %s: %w", ManifestFileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s is a symlink", ErrUnsafePath, ManifestFileName)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, ManifestFileName)
	}
	if info.Size() > maxManifestBytes {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidManifest, ManifestFileName, maxManifestBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("plugins: reading %s: %w", ManifestFileName, err)
	}
	return ParseManifest(dir, data)
}

// validateManifest enforces the protocol contract and the extra host policy:
// only the sobek and process runtimes are executable, the id is path-safe, and
// every asset path stays relative to the plugin directory.
func validateManifest(m *Manifest) error {
	if err := m.PluginManifest.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	switch m.Runtime {
	case protocol.PluginRuntimeSobek, protocol.PluginRuntimeProcess:
	case protocol.PluginRuntimeWasm:
		return &ManifestError{Field: "runtime", Reason: "must be \"sobek\" or \"process\" (wasm is not hosted)"}
	default:
		return &ManifestError{Field: "runtime", Reason: fmt.Sprintf("is not hosted (got %q)", m.Runtime)}
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return &ManifestError{Field: "id", Reason: "must match " + pluginIDPattern.String()}
	}
	for _, asset := range m.assetPaths() {
		if err := safeRelativePath(asset.value); err != nil {
			return &ManifestError{Field: asset.field, Reason: err.Error()}
		}
	}
	return nil
}

// manifestAsset pairs one manifest path field with the value it declared.
type manifestAsset struct {
	field string
	value string
}

// assetPaths returns every path a manifest points at, in declaration order.
func (m *Manifest) assetPaths() []manifestAsset {
	assets := []manifestAsset{{field: "entry", value: m.Entry}}
	for i, channel := range m.Contributes.Channels {
		assets = append(assets, manifestAsset{
			field: fmt.Sprintf("contributes.channels[%d].icon", i),
			value: channel.Icon,
		})
	}
	for i, surface := range m.Contributes.Surfaces {
		if surface.Icon != "" {
			assets = append(assets, manifestAsset{
				field: fmt.Sprintf("contributes.surfaces[%d].icon", i),
				value: surface.Icon,
			})
		}
		if surface.WebviewPreview != "" {
			assets = append(assets, manifestAsset{
				field: fmt.Sprintf("contributes.surfaces[%d].webviewPreview", i),
				value: surface.WebviewPreview,
			})
		}
	}
	for i, action := range m.Contributes.UsageActions {
		if action.Icon != "" {
			assets = append(assets, manifestAsset{
				field: fmt.Sprintf("contributes.usageActions[%d].icon", i),
				value: action.Icon,
			})
		}
	}
	for i, theme := range m.Contributes.Themes {
		assets = append(assets, manifestAsset{
			field: fmt.Sprintf("contributes.themes[%d].path", i),
			value: theme.Path,
		})
	}
	for i, provider := range m.Contributes.Providers {
		assets = append(assets, manifestAsset{
			field: fmt.Sprintf("contributes.providers[%d].entry", i),
			value: provider.Entry,
		})
	}
	return assets
}

// safeRelativePath reports whether value is a relative, slash-separated path
// that cannot name anything outside the directory it is resolved against. It
// rejects empty paths, URLs, absolute paths, Windows drive prefixes, control
// characters, backslashes, and "." or ".." segments.
func safeRelativePath(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("is required")
	}
	if strings.TrimSpace(value) != value {
		return errors.New("must not have surrounding whitespace")
	}
	if strings.Contains(value, "://") {
		return errors.New("must not be a URL")
	}
	if strings.ContainsAny(value, "\\") {
		return errors.New("must use forward slashes")
	}
	if strings.HasPrefix(value, "/") || filepath.IsAbs(value) {
		return errors.New("must be a relative path")
	}
	if strings.Contains(value, ":") {
		return errors.New("must not carry a scheme or drive prefix")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return errors.New("must not contain control characters")
		}
	}
	for _, segment := range strings.Split(value, "/") {
		switch segment {
		case "":
			return errors.New("must not contain empty path segments")
		case ".", "..":
			return errors.New("must not contain parent or current directory segments")
		}
	}
	return nil
}

// ResolveAsset resolves a manifest asset path relative to root and proves, with
// EvalSymlinks on both ends, that the resolved file stays inside root. It is
// the single choke point for entry, icon, theme, provider, and WebviewPreview
// containment checks.
func ResolveAsset(root, value string) (string, error) {
	if err := safeRelativePath(value); err != nil {
		return "", fmt.Errorf("%w: %q %s", ErrUnsafePath, value, err.Error())
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("plugins: resolving plugin directory %s: %w", root, err)
	}
	canonicalRoot, err = filepath.Abs(canonicalRoot)
	if err != nil {
		return "", fmt.Errorf("plugins: resolving plugin directory %s: %w", root, err)
	}
	candidate := filepath.Join(canonicalRoot, filepath.FromSlash(value))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("plugins: resolving asset %q: %w", value, err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("plugins: resolving asset %q: %w", value, err)
	}
	rel, err := filepath.Rel(canonicalRoot, resolved)
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, value)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q resolves outside the plugin directory", ErrPathEscape, value)
	}
	return resolved, nil
}

// ContainsPath proves that target, after resolving symlinks, stays inside root.
func ContainsPath(root, target string) error {
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("plugins: resolving root %s: %w", root, err)
	}
	canonicalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("plugins: resolving %s: %w", target, err)
	}
	rel, err := filepath.Rel(canonicalRoot, canonicalTarget)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrPathEscape, target)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %s escapes %s", ErrPathEscape, target, root)
	}
	return nil
}
