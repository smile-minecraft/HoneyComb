package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// reservedChannelIDs are the built-in rail channels. A plugin may never
// replace, shadow, or rename them.
var reservedChannelIDs = map[string]struct{}{
	"sessions": {},
	"hex-map":  {},
	"kanban":   {},
}

// maxThemeBytes caps a theme asset the host is willing to parse.
const maxThemeBytes = 2 << 20

// hexColorPattern matches a CSS hex colour with an optional alpha channel.
var hexColorPattern = regexp.MustCompile("^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$")

// contributionKind names one of the seven extension points.
type contributionKind string

// The seven extension points a plugin may contribute to.
const (
	// kindChannel is a custom rail channel.
	kindChannel contributionKind = "channel"
	// kindSurface is a custom main surface.
	kindSurface contributionKind = "surface"
	// kindUsageAction is a usage panel action or meter.
	kindUsageAction contributionKind = "usageAction"
	// kindCommand is a palette command with an optional keybinding.
	kindCommand contributionKind = "command"
	// kindEventHook subscribes a handler to domain events.
	kindEventHook contributionKind = "eventHook"
	// kindTheme is a VS Code colour theme asset pack.
	kindTheme contributionKind = "theme"
	// kindProvider is an MCP server, skill, or bot provider.
	kindProvider contributionKind = "provider"
)

// ChannelEntry is a registered custom channel.
type ChannelEntry struct {
	PluginID     string
	Contribution protocol.PluginChannelContribution
	IconPath     string
}

// SurfaceEntry is a registered custom surface. PreviewPath and IconPath are the
// resolved absolute assets that passed containment checks.
type SurfaceEntry struct {
	PluginID     string
	Contribution protocol.PluginSurfaceContribution
	PreviewPath  string
	IconPath     string
}

// UsageActionEntry is a registered usage panel action.
type UsageActionEntry struct {
	PluginID     string
	Contribution protocol.PluginUsageActionContribution
	IconPath     string
}

// CommandEntry is a registered palette command.
type CommandEntry struct {
	PluginID     string
	Contribution protocol.PluginCommandContribution
	Accelerator  string
}

// EventHookEntry is a registered event hook.
type EventHookEntry struct {
	PluginID     string
	Contribution protocol.PluginEventHookContribution
}

// ThemeEntry is a registered VS Code theme asset pack.
type ThemeEntry struct {
	PluginID     string
	Contribution protocol.PluginThemeContribution
	ThemePath    string
}

// ProviderEntry is a registered MCP, skill, or bot provider.
type ProviderEntry struct {
	PluginID     string
	Contribution protocol.PluginProviderContribution
	EntryPath    string
}

// registeredContribution is one entry in the registry index.
type registeredContribution struct {
	kind        contributionKind
	id          string
	pluginID    string
	value       any
	accelerator string
}

// Registration is the complete set of contributions one plugin asks to publish.
type Registration struct {
	// PluginID is the plugin that owns every contribution.
	PluginID string
	// Dir is the plugin directory every asset is resolved against.
	Dir string
	// Contributes is the manifest contribution block.
	Contributes protocol.PluginContributes
}

// Registry owns the seven extension points. It enforces globally unique
// contribution ids, keybinding exclusivity, built-in channel reservations,
// asset containment, and a single-plugin unload that removes everything the
// plugin published.
type Registry struct {
	mu           sync.RWMutex
	firewall     *Firewall
	index        map[contributionKind]map[string]*registeredContribution
	byPlugin     map[string][]*registeredContribution
	eventHooks   map[string][]*registeredContribution
	accelerators map[string]*registeredContribution
	order        []string
}

// NewRegistry returns an empty registry whose registrations are gated by the
// firewall.
func NewRegistry(firewall *Firewall) *Registry {
	return &Registry{
		firewall:     firewall,
		index:        make(map[contributionKind]map[string]*registeredContribution),
		byPlugin:     make(map[string][]*registeredContribution),
		eventHooks:   make(map[string][]*registeredContribution),
		accelerators: make(map[string]*registeredContribution),
	}
}

// Register publishes every contribution of one plugin. Registration is atomic:
// either the whole contribution block is accepted or nothing is registered.
func (r *Registry) Register(ctx context.Context, reg Registration) error {
	if strings.TrimSpace(reg.PluginID) == "" {
		return errors.New("plugins: registration requires a plugin id")
	}
	if err := r.authorize(ctx, reg); err != nil {
		return err
	}
	pending, err := r.prepare(reg)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byPlugin[reg.PluginID]; exists {
		return fmt.Errorf("%w: plugin %s is already registered", ErrRegistryConflict, reg.PluginID)
	}
	for _, contribution := range pending {
		if existing, taken := r.index[contribution.kind][contribution.id]; taken {
			return fmt.Errorf("%w: %s %q is already registered by plugin %s",
				ErrRegistryConflict, contribution.kind, contribution.id, existing.pluginID)
		}
		if contribution.accelerator != "" {
			if existing, taken := r.accelerators[contribution.accelerator]; taken {
				return fmt.Errorf("%w: keybinding %q is already bound by plugin %s (%s %q)",
					ErrRegistryConflict, contribution.accelerator, existing.pluginID, existing.kind, existing.id)
			}
		}
	}
	for _, contribution := range pending {
		table, ok := r.index[contribution.kind]
		if !ok {
			table = make(map[string]*registeredContribution)
			r.index[contribution.kind] = table
		}
		table[contribution.id] = contribution
		if contribution.accelerator != "" {
			r.accelerators[contribution.accelerator] = contribution
		}
		if contribution.kind == kindEventHook {
			hook := contribution.value.(EventHookEntry)
			for _, event := range hook.Contribution.Events {
				key := strings.TrimSpace(event)
				r.eventHooks[key] = append(r.eventHooks[key], contribution)
			}
		}
	}
	r.byPlugin[reg.PluginID] = pending
	r.order = append(r.order, reg.PluginID)
	return nil
}

// authorize runs the firewall check for every extension point the registration
// touches. A denied capability aborts the registration before any state changes.
func (r *Registry) authorize(ctx context.Context, reg Registration) error {
	if r.firewall == nil {
		return nil
	}
	checks := []struct {
		needed bool
		token  string
	}{
		{len(reg.Contributes.Channels) > 0, CapabilityChannelRegister},
		{len(reg.Contributes.Surfaces) > 0, CapabilitySurfaceRegister},
		{len(reg.Contributes.UsageActions) > 0, CapabilityUsageActionRegister},
		{len(reg.Contributes.Commands) > 0, CapabilityCommandRegister},
		{len(reg.Contributes.EventHooks) > 0, CapabilityEventHookSubscribe},
		{len(reg.Contributes.Themes) > 0, CapabilityThemeRegister},
		{len(reg.Contributes.Providers) > 0, CapabilityProviderRegister},
	}
	for _, surface := range reg.Contributes.Surfaces {
		if surface.WebviewPreview != "" {
			checks = append(checks, struct {
				needed bool
				token  string
			}{true, CapabilityWebviewPreview})
			break
		}
	}
	for _, check := range checks {
		if !check.needed {
			continue
		}
		if err := r.firewall.AllowUI(ctx, reg.PluginID, check.token); err != nil {
			return err
		}
	}
	return nil
}

// prepare validates one registration and builds its contributions without
// touching registry state, so a failure never leaves a partial registration.
func (r *Registry) prepare(reg Registration) ([]*registeredContribution, error) {
	pending := make([]*registeredContribution, 0, len(reg.Contributes.Channels)+
		len(reg.Contributes.Surfaces)+len(reg.Contributes.UsageActions)+
		len(reg.Contributes.Commands)+len(reg.Contributes.EventHooks)+
		len(reg.Contributes.Themes)+len(reg.Contributes.Providers))

	seenIDs := make(map[contributionKind]map[string]struct{})
	seenAccelerators := make(map[string]string)

	claimID := func(kind contributionKind, id string) error {
		table, ok := seenIDs[kind]
		if !ok {
			table = make(map[string]struct{})
			seenIDs[kind] = table
		}
		if _, duplicate := table[id]; duplicate {
			return fmt.Errorf("%w: %s %q is contributed twice", ErrRegistryConflict, kind, id)
		}
		table[id] = struct{}{}
		return nil
	}
	claimAccelerator := func(accelerator, owner string) error {
		if accelerator == "" {
			return nil
		}
		if previous, duplicate := seenAccelerators[accelerator]; duplicate {
			return fmt.Errorf("%w: keybinding %q is claimed by %s and %s",
				ErrRegistryConflict, accelerator, previous, owner)
		}
		seenAccelerators[accelerator] = owner
		return nil
	}

	for _, channel := range reg.Contributes.Channels {
		id := strings.TrimSpace(channel.ID)
		if _, reserved := reservedChannelIDs[strings.ToLower(id)]; reserved {
			return nil, fmt.Errorf("%w: channel id %q is a built-in channel", ErrRegistryConflict, id)
		}
		if err := claimID(kindChannel, id); err != nil {
			return nil, err
		}
		iconPath, err := r.resolveAsset(reg.Dir, channel.Icon, "channel "+id+" icon")
		if err != nil {
			return nil, err
		}
		pending = append(pending, &registeredContribution{
			kind: kindChannel, id: id, pluginID: reg.PluginID,
			value: ChannelEntry{PluginID: reg.PluginID, Contribution: channel, IconPath: iconPath},
		})
	}

	for _, surface := range reg.Contributes.Surfaces {
		id := strings.TrimSpace(surface.ID)
		if err := claimID(kindSurface, id); err != nil {
			return nil, err
		}
		if surface.WebviewPreview != "" {
			preview, err := ResolveAsset(reg.Dir, surface.WebviewPreview)
			if err != nil {
				return nil, fmt.Errorf("plugins: surface %q webviewPreview: %w", id, err)
			}
			if err := requireRegularFile(preview); err != nil {
				return nil, fmt.Errorf("plugins: surface %q webviewPreview: %w", id, err)
			}
			surface.WebviewPreview = preview
		}
		iconPath, err := r.resolveAsset(reg.Dir, surface.Icon, "surface "+id+" icon")
		if err != nil {
			return nil, err
		}
		pending = append(pending, &registeredContribution{
			kind: kindSurface, id: id, pluginID: reg.PluginID,
			value: SurfaceEntry{
				PluginID:     reg.PluginID,
				Contribution: surface,
				PreviewPath:  surface.WebviewPreview,
				IconPath:     iconPath,
			},
		})
	}

	for _, action := range reg.Contributes.UsageActions {
		id := strings.TrimSpace(action.ID)
		if err := claimID(kindUsageAction, id); err != nil {
			return nil, err
		}
		iconPath, err := r.resolveAsset(reg.Dir, action.Icon, "usage action "+id+" icon")
		if err != nil {
			return nil, err
		}
		pending = append(pending, &registeredContribution{
			kind: kindUsageAction, id: id, pluginID: reg.PluginID,
			value: UsageActionEntry{PluginID: reg.PluginID, Contribution: action, IconPath: iconPath},
		})
	}

	for _, command := range reg.Contributes.Commands {
		id := strings.TrimSpace(command.ID)
		if err := claimID(kindCommand, id); err != nil {
			return nil, err
		}
		accelerator, err := normalizeAccelerator(command.Keybinding)
		if err != nil {
			return nil, fmt.Errorf("plugins: command %q keybinding: %w", id, err)
		}
		if err := claimAccelerator(accelerator, "command "+id); err != nil {
			return nil, err
		}
		pending = append(pending, &registeredContribution{
			kind: kindCommand, id: id, pluginID: reg.PluginID, accelerator: accelerator,
			value: CommandEntry{PluginID: reg.PluginID, Contribution: command, Accelerator: accelerator},
		})
	}

	for _, surface := range reg.Contributes.Surfaces {
		accelerator, err := normalizeAccelerator(surface.Shortcut)
		if err != nil {
			return nil, fmt.Errorf("plugins: surface %q shortcut: %w", surface.ID, err)
		}
		if err := claimAccelerator(accelerator, "surface "+surface.ID); err != nil {
			return nil, err
		}
		if accelerator == "" {
			continue
		}
		for _, contribution := range pending {
			if contribution.kind == kindSurface && contribution.id == strings.TrimSpace(surface.ID) {
				contribution.accelerator = accelerator
			}
		}
	}

	for _, hook := range reg.Contributes.EventHooks {
		id := strings.TrimSpace(hook.ID)
		if err := claimID(kindEventHook, id); err != nil {
			return nil, err
		}
		pending = append(pending, &registeredContribution{
			kind: kindEventHook, id: id, pluginID: reg.PluginID,
			value: EventHookEntry{PluginID: reg.PluginID, Contribution: hook},
		})
	}

	for _, theme := range reg.Contributes.Themes {
		id := strings.TrimSpace(theme.ID)
		if err := claimID(kindTheme, id); err != nil {
			return nil, err
		}
		themePath, err := ResolveAsset(reg.Dir, theme.Path)
		if err != nil {
			return nil, fmt.Errorf("plugins: theme %q path: %w", id, err)
		}
		if err := validateThemeAsset(themePath); err != nil {
			return nil, fmt.Errorf("plugins: theme %q: %w", id, err)
		}
		pending = append(pending, &registeredContribution{
			kind: kindTheme, id: id, pluginID: reg.PluginID,
			value: ThemeEntry{PluginID: reg.PluginID, Contribution: theme, ThemePath: themePath},
		})
	}

	for _, provider := range reg.Contributes.Providers {
		id := strings.TrimSpace(provider.ID)
		if err := claimID(kindProvider, id); err != nil {
			return nil, err
		}
		entryPath, err := ResolveAsset(reg.Dir, provider.Entry)
		if err != nil {
			return nil, fmt.Errorf("plugins: provider %q entry: %w", id, err)
		}
		if err := requireRegularFile(entryPath); err != nil {
			return nil, fmt.Errorf("plugins: provider %q entry: %w", id, err)
		}
		pending = append(pending, &registeredContribution{
			kind: kindProvider, id: id, pluginID: reg.PluginID,
			value: ProviderEntry{PluginID: reg.PluginID, Contribution: provider, EntryPath: entryPath},
		})
	}

	return pending, nil
}

// resolveAsset resolves an optional asset path, returning an empty path when the
// manifest left it unset.
func (r *Registry) resolveAsset(dir, value, what string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	resolved, err := ResolveAsset(dir, value)
	if err != nil {
		return "", fmt.Errorf("plugins: %s: %w", what, err)
	}
	if err := requireRegularFile(resolved); err != nil {
		return "", fmt.Errorf("plugins: %s: %w", what, err)
	}
	return resolved, nil
}

// requireRegularFile rejects missing, symlinked-at-target-time, or non-regular
// assets so that a plugin cannot point the host at a directory or a device.
func requireRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("plugins: inspecting %s: %w", filepath.Base(path), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, filepath.Base(path))
	}
	return nil
}

// Unregister removes every contribution published by one plugin and releases
// the ids, keybindings, and event subscriptions it held.
func (r *Registry) Unregister(pluginID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	contributions, ok := r.byPlugin[pluginID]
	if !ok {
		return 0
	}
	for _, contribution := range contributions {
		if table, exists := r.index[contribution.kind]; exists {
			if table[contribution.id] == contribution {
				delete(table, contribution.id)
			}
		}
		if contribution.accelerator != "" && r.accelerators[contribution.accelerator] == contribution {
			delete(r.accelerators, contribution.accelerator)
		}
		if contribution.kind == kindEventHook {
			hook := contribution.value.(EventHookEntry)
			for _, event := range hook.Contribution.Events {
				key := strings.TrimSpace(event)
				filtered := r.eventHooks[key][:0]
				for _, registered := range r.eventHooks[key] {
					if registered != contribution {
						filtered = append(filtered, registered)
					}
				}
				if len(filtered) == 0 {
					delete(r.eventHooks, key)
					continue
				}
				r.eventHooks[key] = filtered
			}
		}
	}
	delete(r.byPlugin, pluginID)
	for i, registered := range r.order {
		if registered == pluginID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return len(contributions)
}

// Registered reports whether a plugin currently holds contributions.
func (r *Registry) Registered(pluginID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.byPlugin[pluginID]
	return ok
}

// count reports how many contributions one plugin holds.
func (r *Registry) count(pluginID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byPlugin[pluginID])
}

// entriesOfKind returns every registered contribution of one kind, ordered by
// plugin registration order and then contribution order.
func (r *Registry) entriesOfKind(kind contributionKind) []*registeredContribution {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*registeredContribution, 0)
	for _, pluginID := range r.order {
		for _, contribution := range r.byPlugin[pluginID] {
			if contribution.kind == kind {
				out = append(out, contribution)
			}
		}
	}
	return out
}

// lookup returns one contribution by kind and id.
func (r *Registry) lookup(kind contributionKind, id string) (*registeredContribution, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	table, ok := r.index[kind]
	if !ok {
		return nil, false
	}
	contribution, exists := table[strings.TrimSpace(id)]
	return contribution, exists
}

// Channels lists every registered custom channel.
func (r *Registry) Channels() []ChannelEntry {
	entries := r.entriesOfKind(kindChannel)
	out := make([]ChannelEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(ChannelEntry))
	}
	return out
}

// Surfaces lists every registered custom surface.
func (r *Registry) Surfaces() []SurfaceEntry {
	entries := r.entriesOfKind(kindSurface)
	out := make([]SurfaceEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(SurfaceEntry))
	}
	return out
}

// UsageActions lists every registered usage action.
func (r *Registry) UsageActions() []UsageActionEntry {
	entries := r.entriesOfKind(kindUsageAction)
	out := make([]UsageActionEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(UsageActionEntry))
	}
	return out
}

// Commands lists every registered command.
func (r *Registry) Commands() []CommandEntry {
	entries := r.entriesOfKind(kindCommand)
	out := make([]CommandEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(CommandEntry))
	}
	return out
}

// EventHooks lists every registered event hook.
func (r *Registry) EventHooks() []EventHookEntry {
	entries := r.entriesOfKind(kindEventHook)
	out := make([]EventHookEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(EventHookEntry))
	}
	return out
}

// Themes lists every registered theme.
func (r *Registry) Themes() []ThemeEntry {
	entries := r.entriesOfKind(kindTheme)
	out := make([]ThemeEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(ThemeEntry))
	}
	return out
}

// Providers lists every registered provider.
func (r *Registry) Providers() []ProviderEntry {
	entries := r.entriesOfKind(kindProvider)
	out := make([]ProviderEntry, 0, len(entries))
	for _, contribution := range entries {
		out = append(out, contribution.value.(ProviderEntry))
	}
	return out
}

// Channel returns one registered channel.
func (r *Registry) Channel(id string) (ChannelEntry, bool) {
	contribution, ok := r.lookup(kindChannel, id)
	if !ok {
		return ChannelEntry{}, false
	}
	return contribution.value.(ChannelEntry), true
}

// Surface returns one registered surface.
func (r *Registry) Surface(id string) (SurfaceEntry, bool) {
	contribution, ok := r.lookup(kindSurface, id)
	if !ok {
		return SurfaceEntry{}, false
	}
	return contribution.value.(SurfaceEntry), true
}

// UsageAction returns one registered usage action.
func (r *Registry) UsageAction(id string) (UsageActionEntry, bool) {
	contribution, ok := r.lookup(kindUsageAction, id)
	if !ok {
		return UsageActionEntry{}, false
	}
	return contribution.value.(UsageActionEntry), true
}

// Command returns one registered command.
func (r *Registry) Command(id string) (CommandEntry, bool) {
	contribution, ok := r.lookup(kindCommand, id)
	if !ok {
		return CommandEntry{}, false
	}
	return contribution.value.(CommandEntry), true
}

// Theme returns one registered theme.
func (r *Registry) Theme(id string) (ThemeEntry, bool) {
	contribution, ok := r.lookup(kindTheme, id)
	if !ok {
		return ThemeEntry{}, false
	}
	return contribution.value.(ThemeEntry), true
}

// Provider returns one registered provider.
func (r *Registry) Provider(id string) (ProviderEntry, bool) {
	contribution, ok := r.lookup(kindProvider, id)
	if !ok {
		return ProviderEntry{}, false
	}
	return contribution.value.(ProviderEntry), true
}

// EventHooksFor lists the hooks subscribed to one event kind.
func (r *Registry) EventHooksFor(kind string) []EventHookEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	contributions := r.eventHooks[strings.TrimSpace(kind)]
	out := make([]EventHookEntry, 0, len(contributions))
	for _, contribution := range contributions {
		out = append(out, contribution.value.(EventHookEntry))
	}
	return out
}

// KeybindingOwner reports which contribution currently owns an accelerator.
func (r *Registry) KeybindingOwner(accelerator string) (contributionKind, string, string, bool) {
	normalised, err := normalizeAccelerator(accelerator)
	if err != nil || normalised == "" {
		return "", "", "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	contribution, ok := r.accelerators[normalised]
	if !ok {
		return "", "", "", false
	}
	return contribution.kind, contribution.pluginID, contribution.id, true
}

// acceleratorModifierOrder is the canonical modifier order used when comparing
// keybindings, so "Shift+Cmd+H" and "cmd+shift+h" collide as they should.
var acceleratorModifierOrder = []string{"cmd", "ctrl", "alt", "shift"}

// normalizeAccelerator folds an accelerator into its canonical lowercase form.
// An empty accelerator returns an empty string and no error; anything that is
// not a modifier set plus one key is rejected.
func normalizeAccelerator(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	modifiers := make(map[string]struct{})
	key := ""
	for _, raw := range strings.Split(trimmed, "+") {
		token := strings.ToLower(strings.TrimSpace(raw))
		if token == "" {
			return "", fmt.Errorf("%w: malformed accelerator %q", ErrInvalidManifest, value)
		}
		switch token {
		case "command", "cmd", "meta", "super", "win", "windows":
			modifiers["cmd"] = struct{}{}
		case "control", "ctrl":
			modifiers["ctrl"] = struct{}{}
		case "option", "alt", "opt":
			modifiers["alt"] = struct{}{}
		case "shift":
			modifiers["shift"] = struct{}{}
		default:
			if key != "" {
				return "", fmt.Errorf("%w: accelerator %q names more than one key", ErrInvalidManifest, value)
			}
			key = token
		}
	}
	if key == "" {
		return "", fmt.Errorf("%w: accelerator %q has no key", ErrInvalidManifest, value)
	}
	parts := make([]string, 0, len(acceleratorModifierOrder)+1)
	for _, modifier := range acceleratorModifierOrder {
		if _, ok := modifiers[modifier]; ok {
			parts = append(parts, modifier)
		}
	}
	parts = append(parts, key)
	return strings.Join(parts, "+"), nil
}

// themeAsset is the subset of a VS Code colour theme the host inspects.
type themeAsset struct {
	Colors      map[string]string `json:"colors"`
	TokenColors []themeTokenColor `json:"tokenColors"`
}

// themeTokenColor mirrors one tokenColors rule of a VS Code theme.
type themeTokenColor struct {
	Name     string            `json:"name"`
	Scope    []string          `json:"scope"`
	Settings map[string]string `json:"settings"`
}

// validateThemeAsset proves that a theme asset is a local JSON document that
// references no external URL: every colour is a hex literal and no string in the
// document points at the network.
func validateThemeAsset(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspecting theme asset: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: theme asset is not a regular file", ErrUnsafePath)
	}
	if info.Size() > maxThemeBytes {
		return fmt.Errorf("%w: theme asset is larger than %d bytes", ErrInvalidManifest, maxThemeBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading theme asset: %w", err)
	}
	var theme themeAsset
	if err := json.Unmarshal(data, &theme); err != nil {
		return fmt.Errorf("%w: theme asset is not valid JSON: %v", ErrInvalidManifest, err)
	}
	if len(theme.Colors) == 0 && len(theme.TokenColors) == 0 {
		return fmt.Errorf("%w: theme asset declares neither colors nor tokenColors", ErrInvalidManifest)
	}
	for name, value := range theme.Colors {
		if err := validateThemeColor(value); err != nil {
			return fmt.Errorf("color %q: %w", name, err)
		}
	}
	for i, rule := range theme.TokenColors {
		for name, value := range rule.Settings {
			if name == "fontStyle" {
				if err := rejectExternalReference(value); err != nil {
					return fmt.Errorf("tokenColors[%d].settings.%s: %w", i, name, err)
				}
				continue
			}
			if err := validateThemeColor(value); err != nil {
				return fmt.Errorf("tokenColors[%d].settings.%s: %w", i, name, err)
			}
		}
		for _, scope := range rule.Scope {
			if err := rejectExternalReference(scope); err != nil {
				return fmt.Errorf("tokenColors[%d].scope: %w", i, err)
			}
		}
	}
	if err := rejectExternalReferenceInJSON(data); err != nil {
		return err
	}
	return nil
}

// validateThemeColor accepts only hex colour literals in a theme.
func validateThemeColor(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if !hexColorPattern.MatchString(trimmed) {
		return fmt.Errorf("%w: %q is not a hex colour literal", ErrInvalidManifest, value)
	}
	return nil
}

// externalReferenceMarkers are substrings that would make a theme asset reach
// outside the plugin directory.
var externalReferenceMarkers = []string{"http://", "https://", "url(", "@import", "data:", "//"}

// rejectExternalReference reports a string that references an external
// resource or a protocol-relative URL.
func rejectExternalReference(value string) error {
	lowered := strings.ToLower(value)
	for _, marker := range externalReferenceMarkers {
		if strings.Contains(lowered, marker) {
			return fmt.Errorf("%w: %q references an external resource", ErrInvalidManifest, value)
		}
	}
	return nil
}

// rejectExternalReferenceInJSON walks a decoded JSON document and rejects any
// string that references an external resource.
func rejectExternalReferenceInJSON(data []byte) error {
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("%w: theme asset is not valid JSON: %v", ErrInvalidManifest, err)
	}
	return walkJSONStrings(document, func(value string) error {
		if err := rejectExternalReference(value); err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(value), "javascript:") {
			return fmt.Errorf("%w: %q references a script scheme", ErrInvalidManifest, value)
		}
		return nil
	})
}

// walkJSONStrings visits every string inside a decoded JSON value.
func walkJSONStrings(value any, visit func(string) error) error {
	switch typed := value.(type) {
	case string:
		return visit(typed)
	case []any:
		for _, item := range typed {
			if err := walkJSONStrings(item, visit); err != nil {
				return err
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if err := visit(key); err != nil {
				return err
			}
			if err := walkJSONStrings(typed[key], visit); err != nil {
				return err
			}
		}
	}
	return nil
}
