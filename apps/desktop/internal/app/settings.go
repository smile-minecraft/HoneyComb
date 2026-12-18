package app

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Settings window errors.
var (
	// ErrUnknownPlugin reports a plugin id that is not installed.
	ErrUnknownPlugin = errors.New("app: unknown plugin")
	// ErrPluginNotTrusted reports an enable request for a plugin that asks for
	// workspace or network permissions and has not been trusted yet.
	ErrPluginNotTrusted = errors.New("app: plugin needs a workspace trust confirmation")
	// ErrUnknownTheme reports a theme id that is not in the catalog.
	ErrUnknownTheme = errors.New("app: unknown theme")
)

// Permission classes reported by the plugin manager.
const (
	PermissionUI        = "ui"
	PermissionHiveWork  = "hiveWork"
	PermissionWorkspace = "workspace"
	PermissionNetwork   = "network"
)

// ThemeUpdate is the palette change the settings window pushes to every pane
// after a hot theme switch, so the rail, sidebar, usage drawer, stage and deck
// editor repaint without a restart.
type ThemeUpdate struct {
	Entry               theme.ThemeEntry          `json:"entry"`
	Palette             *theme.Palette            `json:"-"`
	Generation          uint64                    `json:"generation"`
	TokenColors         []protocol.TokenColorRule `json:"tokenColors,omitempty"`
	PreserveHoneyAccent bool                      `json:"preserveHoneyAccent"`
}

// ThemeOption is one row of the theme list in the settings window.
type ThemeOption struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Kind   theme.Kind        `json:"kind"`
	Source theme.ThemeSource `json:"source"`
	Label  string            `json:"label,omitempty"`
	Active bool              `json:"active"`
}

// PermissionGroup is one permission class of a plugin.
type PermissionGroup struct {
	Class string   `json:"class"`
	Items []string `json:"items"`
}

// PermissionSummary is the minimal permission digest the plugin manager shows.
type PermissionSummary struct {
	Groups        []PermissionGroup `json:"groups"`
	Total         int               `json:"total"`
	RequiresTrust bool              `json:"requiresTrust"`
	Minimal       bool              `json:"minimal"`
}

// PluginView is one row of the plugin manager list.
type PluginView struct {
	ID           string                 `json:"id"`
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Description  string                 `json:"description,omitempty"`
	Runtime      protocol.PluginRuntime `json:"runtime"`
	Enabled      bool                   `json:"enabled"`
	Trusted      bool                   `json:"trusted"`
	Permissions  PermissionSummary      `json:"permissions"`
	Channels     int                    `json:"channels"`
	Surfaces     int                    `json:"surfaces"`
	UsageActions int                    `json:"usageActions"`
	Commands     int                    `json:"commands"`
	EventHooks   int                    `json:"eventHooks"`
	Themes       int                    `json:"themes"`
	Providers    int                    `json:"providers"`
}

// PluginRecord is the installed state of one plugin.
type PluginRecord struct {
	Manifest    protocol.PluginManifest
	Enabled     bool
	Trusted     bool
	InstalledAt time.Time
}

// SettingsController owns the settings window: the VS Code theme list with zero
// restart hot switching, the amber accent lock, and the plugin manager with its
// enable toggles, permission digest, workspace trust confirmation and uninstall
// action.
type SettingsController struct {
	mu       sync.RWMutex
	registry *theme.Registry
	now      func() time.Time

	listeners []func(ThemeUpdate)

	plugins []*PluginRecord
	index   map[string]int

	preserveHoney bool
}

// NewSettingsController builds the settings controller. Installed plugin
// manifests are validated up front, and the persisted settings restore the
// theme, the accent lock and the plugin enable and trust state.
func NewSettingsController(registry *theme.Registry, manifests []protocol.PluginManifest, cfg SettingsConfig, now func() time.Time) (*SettingsController, error) {
	if registry == nil {
		return nil, fmt.Errorf("app: settings need a theme registry")
	}
	if now == nil {
		now = time.Now
	}
	controller := &SettingsController{
		registry:      registry,
		now:           now,
		index:         make(map[string]int, len(manifests)),
		preserveHoney: cfg.PreserveHoneyAccent,
	}
	disabled := stringSet(cfg.DisabledPlugins)
	trusted := stringSet(cfg.TrustedPlugins)
	for i, manifest := range manifests {
		if err := manifest.Validate(); err != nil {
			return nil, fmt.Errorf("app: plugin manifest: %w", err)
		}
		if _, dup := controller.index[manifest.ID]; dup {
			return nil, fmt.Errorf("app: duplicate plugin id %q", manifest.ID)
		}
		record := &PluginRecord{
			Manifest:    manifest,
			Enabled:     !disabled[manifest.ID],
			Trusted:     trusted[manifest.ID],
			InstalledAt: now().UTC(),
		}
		controller.plugins = append(controller.plugins, record)
		controller.index[manifest.ID] = i
	}
	if err := registry.SetPreserveHoneyAccent(controller.preserveHoney); err != nil {
		return nil, fmt.Errorf("app: restore accent lock: %w", err)
	}
	if id := strings.TrimSpace(cfg.ThemeID); id != "" {
		if err := registry.Apply(id); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnknownTheme, err)
		}
	}
	return controller, nil
}

// DiscoverThemes scans the injected local directories for VS Code extension
// themes and loose HoneyComb theme files. The directories are passed in so the
// settings window never reads a real home directory unless the host asks it to.
func DiscoverThemes(opts theme.ScanOptions) ([]theme.ThemeEntry, error) {
	entries, err := theme.Scan(opts)
	if err != nil {
		return nil, fmt.Errorf("app: scan themes: %w", err)
	}
	return entries, nil
}

// stringSet builds a lookup set out of a string slice.
func stringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[strings.TrimSpace(value)] = true
	}
	return set
}

// Subscribe registers a listener that receives every theme change. Listeners
// run synchronously on the switching goroutine, so a repaint is complete before
// SelectTheme returns.
func (s *SettingsController) Subscribe(listener func(ThemeUpdate)) {
	if listener == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, listener)
}

// Themes lists the built-in Midnight Plum presets followed by every scanned
// local theme, marking the active one.
func (s *SettingsController) Themes() []ThemeOption {
	entries := s.registry.List()
	active := s.registry.Active()
	out := make([]ThemeOption, 0, len(entries))
	for _, entry := range entries {
		out = append(out, ThemeOption{
			ID:     entry.ID,
			Name:   entry.Name,
			Kind:   entry.Kind,
			Source: entry.Source,
			Label:  entry.Label,
			Active: entry.ID == active.ID,
		})
	}
	return out
}

// ActiveTheme returns the active theme option.
func (s *SettingsController) ActiveTheme() ThemeOption {
	active := s.registry.Active()
	for _, option := range s.Themes() {
		if option.ID == active.ID {
			return option
		}
	}
	return ThemeOption{ID: active.ID, Name: active.Name, Kind: active.Kind, Source: active.Source, Label: active.Label, Active: true}
}

// CurrentUpdate snapshots the active palette as a ThemeUpdate without changing
// anything.
func (s *SettingsController) CurrentUpdate() ThemeUpdate {
	s.mu.RLock()
	preserve := s.preserveHoney
	s.mu.RUnlock()
	palette := s.registry.Current()
	update := ThemeUpdate{
		Entry:               s.registry.Active(),
		Palette:             palette,
		Generation:          s.registry.Generation(),
		PreserveHoneyAccent: preserve,
	}
	if palette != nil {
		update.TokenColors = tokenColorRules(palette.TokenColors)
	}
	return update
}

// SelectTheme hot swaps the active theme without a restart and notifies every
// subscribed pane.
func (s *SettingsController) SelectTheme(id string) (ThemeUpdate, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ThemeUpdate{}, fmt.Errorf("%w: theme id is required", ErrUnknownTheme)
	}
	if err := s.registry.Apply(trimmed); err != nil {
		return ThemeUpdate{}, fmt.Errorf("%w: %v", ErrUnknownTheme, err)
	}
	update := s.CurrentUpdate()
	s.publish(update)
	return update, nil
}

// PreserveHoneyAccent reports whether the amber accent lock is on.
func (s *SettingsController) PreserveHoneyAccent() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.preserveHoney
}

// SetPreserveHoneyAccent locks or releases the amber accent and republishes.
func (s *SettingsController) SetPreserveHoneyAccent(enabled bool) (ThemeUpdate, error) {
	if err := s.registry.SetPreserveHoneyAccent(enabled); err != nil {
		return ThemeUpdate{}, fmt.Errorf("app: set accent lock: %w", err)
	}
	s.mu.Lock()
	s.preserveHoney = enabled
	s.mu.Unlock()
	update := s.CurrentUpdate()
	s.publish(update)
	return update, nil
}

// publish hands a theme update to every listener and reports failures back to
// the caller.
func (s *SettingsController) publish(update ThemeUpdate) {
	s.mu.RLock()
	listeners := make([]func(ThemeUpdate), len(s.listeners))
	copy(listeners, s.listeners)
	s.mu.RUnlock()
	for _, listener := range listeners {
		listener(update)
	}
}

// tokenColorRules converts palette token rules into the protocol form the deck
// editor consumes.
func tokenColorRules(rules []theme.TokenColorRule) []protocol.TokenColorRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]protocol.TokenColorRule, 0, len(rules))
	for _, rule := range rules {
		out = append(out, protocol.TokenColorRule{
			Name:       rule.Name,
			Scope:      append([]string(nil), rule.Scope...),
			Foreground: rule.Settings.Foreground,
			Background: rule.Settings.Background,
			FontStyle:  rule.Settings.FontStyle,
		})
	}
	return out
}

// Plugins lists the installed plugins in install order.
func (s *SettingsController) Plugins() []PluginView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PluginView, 0, len(s.plugins))
	for _, record := range s.plugins {
		out = append(out, pluginView(record))
	}
	return out
}

// pluginView projects one plugin record into its settings row.
func pluginView(record *PluginRecord) PluginView {
	manifest := record.Manifest
	contributes := manifest.Contributes
	return PluginView{
		ID:           manifest.ID,
		Name:         manifest.Name,
		Version:      manifest.Version,
		Description:  manifest.Description,
		Runtime:      manifest.Runtime,
		Enabled:      record.Enabled,
		Trusted:      record.Trusted,
		Permissions:  summarizePermissions(manifest.Permissions),
		Channels:     len(contributes.Channels),
		Surfaces:     len(contributes.Surfaces),
		UsageActions: len(contributes.UsageActions),
		Commands:     len(contributes.Commands),
		EventHooks:   len(contributes.EventHooks),
		Themes:       len(contributes.Themes),
		Providers:    len(contributes.Providers),
	}
}

// summarizePermissions groups a plugin's requested permissions and flags the
// ones that need a workspace trust confirmation.
func summarizePermissions(permissions protocol.PluginPermissions) PermissionSummary {
	groups := []PermissionGroup{
		{Class: PermissionUI, Items: sortedCopy(permissions.UI)},
		{Class: PermissionHiveWork, Items: sortedCopy(permissions.HiveWork)},
		{Class: PermissionWorkspace, Items: sortedCopy(permissions.Workspace)},
		{Class: PermissionNetwork, Items: sortedCopy(permissions.Network)},
	}
	summary := PermissionSummary{Groups: groups}
	for _, group := range groups {
		summary.Total += len(group.Items)
	}
	summary.RequiresTrust = len(permissions.Workspace) > 0 || len(permissions.Network) > 0
	summary.Minimal = len(permissions.HiveWork) == 0 && !summary.RequiresTrust
	return summary
}

// sortedCopy returns a sorted copy of values without mutating the manifest.
func sortedCopy(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

// lookup resolves a plugin record by id. The caller holds the lock.
func (s *SettingsController) lookup(id string) (*PluginRecord, error) {
	index, ok := s.index[strings.TrimSpace(id)]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownPlugin, id)
	}
	return s.plugins[index], nil
}

// SetPluginEnabled turns a plugin on or off. Enabling a plugin that requests
// workspace or network permissions requires a prior workspace trust
// confirmation.
func (s *SettingsController) SetPluginEnabled(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.lookup(id)
	if err != nil {
		return err
	}
	if enabled && !record.Trusted && summarizePermissions(record.Manifest.Permissions).RequiresTrust {
		return fmt.Errorf("%w: %s", ErrPluginNotTrusted, record.Manifest.ID)
	}
	record.Enabled = enabled
	return nil
}

// TrustPlugin records the workspace trust confirmation for a plugin.
func (s *SettingsController) TrustPlugin(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.lookup(id)
	if err != nil {
		return err
	}
	record.Trusted = true
	return nil
}

// UninstallPlugin removes a plugin from the installed list.
func (s *SettingsController) UninstallPlugin(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, ok := s.index[strings.TrimSpace(id)]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownPlugin, id)
	}
	s.plugins = append(s.plugins[:index], s.plugins[index+1:]...)
	s.index = make(map[string]int, len(s.plugins))
	for i, record := range s.plugins {
		s.index[record.Manifest.ID] = i
	}
	return nil
}

// EnabledPlugins returns the manifests of the enabled plugins, which is what the
// shell uses to register channels, surfaces, usage actions and palette
// commands.
func (s *SettingsController) EnabledPlugins() []protocol.PluginManifest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]protocol.PluginManifest, 0, len(s.plugins))
	for _, record := range s.plugins {
		if record.Enabled {
			out = append(out, record.Manifest)
		}
	}
	return out
}

// Settings snapshots the persisted settings state.
func (s *SettingsController) Settings() SettingsConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := SettingsConfig{
		ThemeID:             s.registry.Active().ID,
		PreserveHoneyAccent: s.preserveHoney,
	}
	for _, record := range s.plugins {
		if !record.Enabled {
			cfg.DisabledPlugins = append(cfg.DisabledPlugins, record.Manifest.ID)
		}
		if record.Trusted {
			cfg.TrustedPlugins = append(cfg.TrustedPlugins, record.Manifest.ID)
		}
	}
	cfg.DisabledPlugins = uniqueSorted(cfg.DisabledPlugins)
	cfg.TrustedPlugins = uniqueSorted(cfg.TrustedPlugins)
	return cfg
}
