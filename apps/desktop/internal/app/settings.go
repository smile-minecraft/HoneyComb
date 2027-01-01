package app

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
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
	// ErrUIScaleOutOfRange reports an interface zoom factor outside the
	// supported range.
	ErrUIScaleOutOfRange = errors.New("app: ui scale must be between 0.75 and 1.75")
	// ErrFontSizeOutOfRange reports a font size outside the range of its role.
	ErrFontSizeOutOfRange = errors.New("app: font size out of range")
	// ErrFontFamilyRequired reports an empty font family.
	ErrFontFamilyRequired = errors.New("app: font family is required")
)

// Text roles of the three custom font families. The interface, the code editor
// and the terminal each pick a family and a size of their own.
const (
	FontRoleUI       = "ui"
	FontRoleCode     = "code"
	FontRoleTerminal = "terminal"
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
// restart hot switching, the amber accent lock, the interface zoom and the three
// custom font families, the background running switch, the first run wizard
// flag, and the plugin manager with its enable toggles, permission digest,
// workspace trust confirmation and uninstall action.
type SettingsController struct {
	mu       sync.RWMutex
	registry *theme.Registry
	now      func() time.Time

	listeners           []func(ThemeUpdate)
	appearanceListeners []func(AppearanceUpdate)

	plugins []*PluginRecord
	index   map[string]int

	preserveHoney bool
	accentToken   string

	appearance appearanceState

	// localeScan remembers the external language pack directories so a reload
	// rescans the same folders.
	localeScan i18n.ScanOptions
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
	restored := cfg.normalize()
	controller := &SettingsController{
		registry:      registry,
		now:           now,
		index:         make(map[string]int, len(manifests)),
		preserveHoney: restored.PreserveHoneyAccent,
		accentToken:   restored.AccentToken,
		appearance: appearanceState{
			uiScale:             restored.UIScale,
			uiFontFamily:        restored.UIFontFamily,
			codeFontFamily:      restored.CodeFontFamily,
			terminalFontFamily:  restored.TerminalFontFamily,
			uiFontSize:          restored.UIFontSize,
			codeFontSize:        restored.CodeFontSize,
			terminalFontSize:    restored.TerminalFontSize,
			codeLigatures:       restored.CodeLigaturesEnabled(),
			backgroundRun:       restored.BackgroundRunEnabled(),
			onboardingCompleted: restored.OnboardingCompleted,
			locale:              restored.Locale,
			userAvatar:          restored.UserAvatar,
		},
	}
	disabled := stringSet(restored.DisabledPlugins)
	trusted := stringSet(restored.TrustedPlugins)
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
	if err := registry.SetAccentToken(controller.accentToken); err != nil {
		return nil, fmt.Errorf("app: restore accent: %w", err)
	}
	if id := strings.TrimSpace(restored.ThemeID); id != "" {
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

// AccentToken is empty when the theme supplies the accent.
func (s *SettingsController) AccentToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accentToken
}

func (s *SettingsController) SetAccentToken(token string) (ThemeUpdate, error) {
	if err := s.registry.SetAccentToken(token); err != nil {
		return ThemeUpdate{}, err
	}
	s.mu.Lock()
	s.accentToken = token
	s.mu.Unlock()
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
		AccentToken:         s.accentToken,
		UIScale:             s.appearance.uiScale,
		UIFontFamily:        s.appearance.uiFontFamily,
		CodeFontFamily:      s.appearance.codeFontFamily,
		TerminalFontFamily:  s.appearance.terminalFontFamily,
		UIFontSize:          s.appearance.uiFontSize,
		CodeFontSize:        s.appearance.codeFontSize,
		TerminalFontSize:    s.appearance.terminalFontSize,
		CodeLigatures:       boolPointer(s.appearance.codeLigatures),
		BackgroundRun:       boolPointer(s.appearance.backgroundRun),
		OnboardingCompleted: s.appearance.onboardingCompleted,
		Locale:              s.appearance.locale,
		UserAvatar:          s.appearance.userAvatar,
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

// AppearanceUpdate is the interface zoom, typography and background running
// state the settings window pushes to every pane after a change, so the rail,
// sidebar, usage drawer, stage and deck repaint without a restart.
type AppearanceUpdate struct {
	UIScale             float64 `json:"uiScale"`
	UIFontFamily        string  `json:"uiFontFamily"`
	CodeFontFamily      string  `json:"codeFontFamily"`
	TerminalFontFamily  string  `json:"terminalFontFamily"`
	UIFontSize          int     `json:"uiFontSize"`
	CodeFontSize        int     `json:"codeFontSize"`
	TerminalFontSize    int     `json:"terminalFontSize"`
	CodeLigatures       bool    `json:"codeLigatures"`
	BackgroundRun       bool    `json:"backgroundRun"`
	OnboardingCompleted bool    `json:"onboardingCompleted"`
	Locale              string  `json:"locale"`
	// UserAvatar is the stored avatar reference inside the settings folder and
	// UserAvatarRevision counts the avatar changes, so a transcript repaints the
	// moment the picture is replaced or reset.
	UserAvatar         string `json:"userAvatar,omitempty"`
	UserAvatarRevision uint64 `json:"userAvatarRevision"`
	Generation         uint64 `json:"generation"`
}

// FontSettings is the typography half of the appearance settings: the family
// and the size of the interface, code editor and terminal text.
type FontSettings struct {
	UIFontFamily       string `json:"uiFontFamily"`
	CodeFontFamily     string `json:"codeFontFamily"`
	TerminalFontFamily string `json:"terminalFontFamily"`
	UIFontSize         int    `json:"uiFontSize"`
	CodeFontSize       int    `json:"codeFontSize"`
	TerminalFontSize   int    `json:"terminalFontSize"`
}

// FontOption is one selectable font family of the appearance settings. Role is
// FontRoleUI, FontRoleCode or FontRoleTerminal.
type FontOption struct {
	Role   string `json:"role"`
	Family string `json:"family"`
	Label  string `json:"label"`
}

// fontPresets lists the families the appearance settings offer for each of the
// three text roles, with the shipped bundled default first and the OS system
// fallback right behind it.
var fontPresets = []FontOption{
	{Role: FontRoleUI, Family: DefaultUIFontFamily, Label: "Inter"},
	{Role: FontRoleUI, Family: "system-ui", Label: "System UI"},
	{Role: FontRoleUI, Family: "SF Pro Text", Label: "SF Pro Text"},
	{Role: FontRoleUI, Family: "Helvetica Neue", Label: "Helvetica Neue"},
	{Role: FontRoleUI, Family: "PingFang TC", Label: "PingFang TC"},
	{Role: FontRoleCode, Family: DefaultCodeFontFamily, Label: "Fira Code"},
	{Role: FontRoleCode, Family: "monospace", Label: "System Mono"},
	{Role: FontRoleCode, Family: "JetBrains Mono", Label: "JetBrains Mono"},
	{Role: FontRoleCode, Family: "SF Mono", Label: "SF Mono"},
	{Role: FontRoleCode, Family: "Menlo", Label: "Menlo"},
	{Role: FontRoleCode, Family: "Cascadia Code", Label: "Cascadia Code"},
	{Role: FontRoleTerminal, Family: DefaultTerminalFontFamily, Label: "Fira Code"},
	{Role: FontRoleTerminal, Family: "monospace", Label: "System Mono"},
	{Role: FontRoleTerminal, Family: "JetBrains Mono", Label: "JetBrains Mono"},
	{Role: FontRoleTerminal, Family: "SF Mono", Label: "SF Mono"},
	{Role: FontRoleTerminal, Family: "Menlo", Label: "Menlo"},
	{Role: FontRoleTerminal, Family: "Iosevka", Label: "Iosevka"},
}

// appearanceState is the live appearance state guarded by
// SettingsController.mu. Generation counts published changes so a pane can
// skip a repaint it has already applied.
type appearanceState struct {
	uiScale             float64
	uiFontFamily        string
	codeFontFamily      string
	terminalFontFamily  string
	uiFontSize          int
	codeFontSize        int
	terminalFontSize    int
	codeLigatures       bool
	backgroundRun       bool
	onboardingCompleted bool
	locale              string
	userAvatar          string
	// userAvatarRevision counts the avatar changes of this run, so a window
	// repaints the messages it already drew when the picture changes.
	userAvatarRevision uint64
	generation         uint64
}

// update projects the live state onto the published snapshot.
func (a appearanceState) update() AppearanceUpdate {
	return AppearanceUpdate{
		UIScale:             a.uiScale,
		UIFontFamily:        a.uiFontFamily,
		CodeFontFamily:      a.codeFontFamily,
		TerminalFontFamily:  a.terminalFontFamily,
		UIFontSize:          a.uiFontSize,
		CodeFontSize:        a.codeFontSize,
		TerminalFontSize:    a.terminalFontSize,
		CodeLigatures:       a.codeLigatures,
		BackgroundRun:       a.backgroundRun,
		OnboardingCompleted: a.onboardingCompleted,
		Locale:              a.locale,
		UserAvatar:          a.userAvatar,
		UserAvatarRevision:  a.userAvatarRevision,
		Generation:          a.generation,
	}
}

// boolPointer returns an owned pointer to a persisted boolean, so callers can
// never alias a controller field.
func boolPointer(value bool) *bool { return &value }

// FontPresets returns the selectable font families of the interface, the code
// editor and the terminal.
func (s *SettingsController) FontPresets() []FontOption {
	return append([]FontOption(nil), fontPresets...)
}

// SubscribeAppearance registers a listener that receives every zoom, typography
// and background running change. Listeners run synchronously on the changing
// goroutine, so a repaint is complete before the setter returns.
func (s *SettingsController) SubscribeAppearance(listener func(AppearanceUpdate)) {
	if listener == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appearanceListeners = append(s.appearanceListeners, listener)
}

// Appearance snapshots the live zoom, typography and background state.
func (s *SettingsController) Appearance() AppearanceUpdate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.update()
}

// UIScale returns the interface zoom factor.
func (s *SettingsController) UIScale() float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.uiScale
}

// BackgroundRun reports whether the app stays resident in the menu bar after
// the window closes.
func (s *SettingsController) BackgroundRun() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.backgroundRun
}

// UserAvatar returns the stored avatar reference, empty while the window shows
// the default letter avatar.
func (s *SettingsController) UserAvatar() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.userAvatar
}

// OnboardingCompleted reports whether the first run wizard has been finished or
// skipped.
func (s *SettingsController) OnboardingCompleted() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.onboardingCompleted
}

// Locale returns the active display language code, which may be a built-in
// locale or any loaded language plugin code.
func (s *SettingsController) Locale() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.appearance.locale == "" {
		return DefaultLocale
	}
	return s.appearance.locale
}

// LocalePlugins returns the metadata of every active language plugin: the
// built-in languages plus any loaded external language packs.
func (s *SettingsController) LocalePlugins() []i18n.LanguagePlugin {
	return i18n.Plugins()
}

// ReloadLocales rescans the external language pack directories configured for
// this controller, merges them over the built-in languages and returns the
// active language plugins. If the active locale belonged to a pack that is no
// longer present it falls back to the default language and publishes the change.
func (s *SettingsController) ReloadLocales() ([]i18n.LanguagePlugin, error) {
	s.mu.RLock()
	opts := s.localeScan
	s.mu.RUnlock()
	if _, err := i18n.LoadExternal(opts); err != nil {
		return nil, fmt.Errorf("app: reload language packs: %w", err)
	}
	plugins := i18n.Plugins()
	s.mu.RLock()
	current := s.appearance.locale
	s.mu.RUnlock()
	if current != "" {
		normalized := string(i18n.Normalize(current))
		if normalized != current {
			s.updateAppearance(func(state *appearanceState) {
				state.locale = normalized
			})
		}
	}
	return plugins, nil
}

// SetLocale changes the active display language and notifies appearance
// listeners. Any locale code or alias of an active language plugin is accepted.
func (s *SettingsController) SetLocale(locale string) (AppearanceUpdate, error) {
	normalized := string(i18n.Normalize(locale))
	return s.updateAppearance(func(state *appearanceState) {
		state.locale = normalized
	}), nil
}

// SetUIScale sets the interface zoom factor. Values outside MinUIScale and
// MaxUIScale are rejected instead of silently clamped, so a slider can never
// disagree with the persisted value.
func (s *SettingsController) SetUIScale(scale float64) (AppearanceUpdate, error) {
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale < MinUIScale || scale > MaxUIScale {
		return AppearanceUpdate{}, fmt.Errorf("%w: %.2f", ErrUIScaleOutOfRange, scale)
	}
	snapped := normalizeUIScale(scale)
	return s.updateAppearance(func(state *appearanceState) {
		state.uiScale = snapped
	}), nil
}

// ZoomIn raises the interface zoom by one UIScaleStep, stopping at MaxUIScale.
func (s *SettingsController) ZoomIn() (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.uiScale = normalizeUIScale(state.uiScale + UIScaleStep)
	}), nil
}

// ZoomOut lowers the interface zoom by one UIScaleStep, stopping at MinUIScale.
func (s *SettingsController) ZoomOut() (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.uiScale = normalizeUIScale(state.uiScale - UIScaleStep)
	}), nil
}

// ZoomReset restores the interface zoom to DefaultUIScale.
func (s *SettingsController) ZoomReset() (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.uiScale = DefaultUIScale
	}), nil
}

// SetFonts replaces the family and size of the interface, code and terminal
// text in one atomic change so the three panes never disagree mid-edit.
func (s *SettingsController) SetFonts(fonts FontSettings) (AppearanceUpdate, error) {
	validated, err := validateFonts(fonts)
	if err != nil {
		return AppearanceUpdate{}, err
	}
	return s.updateAppearance(func(state *appearanceState) {
		state.uiFontFamily = validated.UIFontFamily
		state.codeFontFamily = validated.CodeFontFamily
		state.terminalFontFamily = validated.TerminalFontFamily
		state.uiFontSize = validated.UIFontSize
		state.codeFontSize = validated.CodeFontSize
		state.terminalFontSize = validated.TerminalFontSize
	}), nil
}

// SetCodeLigatures turns programming ligatures on or off in code and diff views.
func (s *SettingsController) SetCodeLigatures(enabled bool) (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.codeLigatures = enabled
	}), nil
}

// CodeLigatures reports whether programming ligatures are enabled in code and
// diff views.
func (s *SettingsController) CodeLigatures() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.appearance.codeLigatures
}

// SetBackgroundRun turns the menu bar residency on or off.
func (s *SettingsController) SetBackgroundRun(enabled bool) (AppearanceUpdate, error) {
	return s.updateAppearance(func(state *appearanceState) {
		state.backgroundRun = enabled
	}), nil
}

// SetUserAvatar records the picture the person using the window chose for
// themselves and bumps the avatar revision, so every surface that already drew
// their messages repaints. The reference names a file inside the settings
// folder; anything that would reach outside it, and the empty reference that
// resets the avatar, means the default letter avatar.
func (s *SettingsController) SetUserAvatar(reference string) (AppearanceUpdate, error) {
	avatar := normalizeUserAvatar(reference)
	return s.updateAppearance(func(state *appearanceState) {
		state.userAvatar = avatar
		state.userAvatarRevision++
	}), nil
}

// CompleteOnboarding records that the first run wizard was finished, so later
// starts open the workspace directly.
func (s *SettingsController) CompleteOnboarding() (AppearanceUpdate, error) {
	return s.setOnboarding(true), nil
}

// ResetOnboarding clears the completion flag so the wizard opens again.
func (s *SettingsController) ResetOnboarding() (AppearanceUpdate, error) {
	return s.setOnboarding(false), nil
}

// setOnboarding writes the completion flag and publishes the update.
func (s *SettingsController) setOnboarding(completed bool) AppearanceUpdate {
	return s.updateAppearance(func(state *appearanceState) {
		state.onboardingCompleted = completed
	})
}

// updateAppearance applies one appearance change under the write lock, bumps
// the generation and hands the snapshot to every listener.
func (s *SettingsController) updateAppearance(apply func(state *appearanceState)) AppearanceUpdate {
	s.mu.Lock()
	apply(&s.appearance)
	s.appearance.generation++
	update := s.appearance.update()
	listeners := make([]func(AppearanceUpdate), len(s.appearanceListeners))
	copy(listeners, s.appearanceListeners)
	s.mu.Unlock()
	for _, listener := range listeners {
		listener(update)
	}
	return update
}

// validateFonts folds a typography request into its supported ranges or reports
// the first field that is out of bounds.
func validateFonts(fonts FontSettings) (FontSettings, error) {
	uiFamily := strings.TrimSpace(fonts.UIFontFamily)
	if uiFamily == "" {
		return FontSettings{}, fmt.Errorf("%w: %s", ErrFontFamilyRequired, FontRoleUI)
	}
	codeFamily := strings.TrimSpace(fonts.CodeFontFamily)
	if codeFamily == "" {
		return FontSettings{}, fmt.Errorf("%w: %s", ErrFontFamilyRequired, FontRoleCode)
	}
	terminalFamily := strings.TrimSpace(fonts.TerminalFontFamily)
	if terminalFamily == "" {
		return FontSettings{}, fmt.Errorf("%w: %s", ErrFontFamilyRequired, FontRoleTerminal)
	}
	uiSize, err := validateFontSize(FontRoleUI, fonts.UIFontSize, MinUIFontSize, MaxUIFontSize)
	if err != nil {
		return FontSettings{}, err
	}
	codeSize, err := validateFontSize(FontRoleCode, fonts.CodeFontSize, MinCodeFontSize, MaxCodeFontSize)
	if err != nil {
		return FontSettings{}, err
	}
	terminalSize, err := validateFontSize(FontRoleTerminal, fonts.TerminalFontSize, MinTerminalFontSize, MaxTerminalFontSize)
	if err != nil {
		return FontSettings{}, err
	}
	return FontSettings{
		UIFontFamily:       uiFamily,
		CodeFontFamily:     codeFamily,
		TerminalFontFamily: terminalFamily,
		UIFontSize:         uiSize,
		CodeFontSize:       codeSize,
		TerminalFontSize:   terminalSize,
	}, nil
}

// validateFontSize checks one role's font size against its range.
func validateFontSize(role string, size, min, max int) (int, error) {
	if size < min || size > max {
		return 0, fmt.Errorf("%w: %s font size %d must be between %d and %d", ErrFontSizeOutOfRange, role, size, min, max)
	}
	return size, nil
}
