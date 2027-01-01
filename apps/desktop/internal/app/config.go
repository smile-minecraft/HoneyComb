package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// Fixed and resizable pane geometry of the Studio window, in device independent
// pixels. The rail is a fixed 64 px strip, the sidebar resizes between 180 px
// and 420 px (default 248 px) or collapses to nothing, and the deck may be
// dragged between 380 px and 720 px (default 480 px).
const (
	// TitleBarHeight is 0 because Studio embeds its header controls directly
	// into the top pane band with no separate dead strip above the workspace.
	TitleBarHeight      = 0
	RailWidth           = 64
	SidebarMinWidth     = 180
	SidebarDefaultWidth = 248
	SidebarMaxWidth     = 420
	SidebarWidth        = SidebarDefaultWidth
	DeckMinWidth        = 380
	DeckDefaultWidth    = 480
	DeckMaxWidth        = 720
	// StageMinWidth is what the stage needs to stay readable. In a window too
	// narrow for every pane, the sidebar gives way to an open deck.
	StageMinWidth       = 420
	LayoutDefaultWidth  = 1440
	LayoutDefaultHeight = 900
	LayoutMinWidth      = 960
	LayoutMinHeight     = 640
	// Reserve room for the branch action above the fixed handle, including
	// platforms with taller font metrics.
	UsageDrawerHeight = UsageHandleHeight + 300
	// UsageHandleHeight is the status card at the bottom left of the window
	// while the usage drawer above it is closed.
	UsageHandleHeight = 72
)

// configVersion is the schema version written into persisted settings.
const configVersion = 1

// Interface zoom and typography defaults. The zoom factor moves in 0.10 steps
// between the two bounds, and each of the three text roles has its own size
// range because code and terminal text stay legible at sizes that would make
// the interface chrome oversized.
const (
	// DefaultUIScale is the zoom factor of a fresh install.
	DefaultUIScale = 1.0
	// MinUIScale and MaxUIScale bound the interface zoom factor.
	MinUIScale = 0.75
	MaxUIScale = 1.75
	// UIScaleStep is the increment of the zoom in and zoom out commands.
	UIScaleStep = 0.10

	// DefaultUIFontFamily, DefaultCodeFontFamily and DefaultTerminalFontFamily
	// are the font families a fresh install starts from. Studio bundles Latin
	// subsets of Inter and Fira Code inside apps/desktop and falls back to OS
	// CJK and Emoji faces at render time.
	DefaultUIFontFamily       = "Inter"
	DefaultCodeFontFamily     = "Fira Code"
	DefaultTerminalFontFamily = "Fira Code"
	// DefaultCodeLigatures turns programming ligatures on in code and diff
	// views while the terminal always keeps them off for grid alignment.
	DefaultCodeLigatures = true

	// DefaultUIFontSize is the interface font size in points.
	DefaultUIFontSize = 13
	// MinUIFontSize and MaxUIFontSize bound the interface font size.
	MinUIFontSize = 11
	MaxUIFontSize = 20
	// DefaultCodeFontSize is the editor font size in points.
	DefaultCodeFontSize = 12
	// MinCodeFontSize and MaxCodeFontSize bound the editor font size.
	MinCodeFontSize = 10
	MaxCodeFontSize = 24
	// DefaultTerminalFontSize is the terminal font size in points.
	DefaultTerminalFontSize = 12
	// MinTerminalFontSize and MaxTerminalFontSize bound the terminal font size.
	MinTerminalFontSize = 10
	MaxTerminalFontSize = 24

	// DefaultBackgroundRun keeps the window resident in the menu bar after it
	// closes, so the agents keep working without a visible window.
	DefaultBackgroundRun = true
	// DefaultLocale is the default display language of a fresh install.
	DefaultLocale = "en"
)

// LayoutConfig is the persisted window geometry.
type LayoutConfig struct {
	WindowWidth      float64 `json:"windowWidth"`
	WindowHeight     float64 `json:"windowHeight"`
	SidebarWidth     int     `json:"sidebarWidth"`
	DeckWidth        int     `json:"deckWidth"`
	DeckCollapsed    bool    `json:"deckCollapsed"`
	SidebarCollapsed bool    `json:"sidebarCollapsed"`
	UsageExpanded    bool    `json:"usageExpanded"`
	StageView        string  `json:"stageView"`
}

// SettingsConfig is the persisted settings window state.
//
// Every field added after the first release carries a zero value that
// normalizes to its documented default, so a settings file written by an older
// build still loads without a migration step.
type SettingsConfig struct {
	ThemeID             string   `json:"themeId"`
	AccentToken         string   `json:"accentToken,omitempty"`
	PreserveHoneyAccent bool     `json:"preserveHoneyAccent"`
	DisabledPlugins     []string `json:"disabledPlugins,omitempty"`
	TrustedPlugins      []string `json:"trustedPlugins,omitempty"`
	// ImportedThemes are the VS Code theme files imported from the settings
	// panel; they are registered again on the next start.
	ImportedThemes []ImportedTheme `json:"importedThemes,omitempty"`
	// UIScale is the interface zoom factor between MinUIScale and MaxUIScale.
	UIScale float64 `json:"uiScale"`
	// UIFontFamily is the interface font, while CodeFontFamily and
	// TerminalFontFamily are the editor and terminal fonts.
	UIFontFamily       string `json:"uiFontFamily"`
	CodeFontFamily     string `json:"codeFontFamily"`
	TerminalFontFamily string `json:"terminalFontFamily"`
	// UIFontSize, CodeFontSize and TerminalFontSize are font sizes in points.
	UIFontSize       int `json:"uiFontSize"`
	CodeFontSize     int `json:"codeFontSize"`
	TerminalFontSize int `json:"terminalFontSize"`
	// CodeLigatures enables OpenType programming ligatures (calt/liga) in code
	// and diff views. A nil pointer means the field was never written and
	// normalizes to DefaultCodeLigatures.
	CodeLigatures *bool `json:"codeLigatures,omitempty"`
	// BackgroundRun keeps the app resident in the menu bar when the window
	// closes. A nil pointer means the field was never written and normalizes to
	// DefaultBackgroundRun.
	BackgroundRun *bool `json:"backgroundRun"`
	// OnboardingCompleted records that the first run wizard was finished or
	// skipped, so a fresh install opens the wizard and later runs do not.
	OnboardingCompleted bool `json:"onboardingCompleted"`
	// Locale is the preferred Studio UI display language: a built-in locale
	// such as en, zh-TW, zh-CN or ja, or the code of any loaded language plugin.
	Locale string `json:"locale,omitempty"`
	// UserAvatar is the picture the person using the window chose for
	// themselves, stored inside the settings folder as a slash separated path
	// relative to the settings file. It is the 256 px PNG Studio cut out of the
	// picture that was picked, so moving or deleting that picture changes
	// nothing. An empty value means the default letter avatar.
	UserAvatar string `json:"userAvatar,omitempty"`
}

// BackgroundRunEnabled reports the persisted background running flag, treating
// an unset field as the shipped default of running in the menu bar.
func (s SettingsConfig) BackgroundRunEnabled() bool {
	if s.BackgroundRun == nil {
		return DefaultBackgroundRun
	}
	return *s.BackgroundRun
}

// CodeLigaturesEnabled reports whether programming ligatures are enabled in
// code and diff views, treating an unset field as DefaultCodeLigatures.
func (s SettingsConfig) CodeLigaturesEnabled() bool {
	if s.CodeLigatures == nil {
		return DefaultCodeLigatures
	}
	return *s.CodeLigatures
}

// normalize folds every settings field into its supported range so a
// hand-edited, truncated or legacy settings file always yields usable values.
func (s SettingsConfig) normalize() SettingsConfig {
	s.ThemeID = strings.TrimSpace(s.ThemeID)
	s.DisabledPlugins = uniqueSorted(s.DisabledPlugins)
	s.TrustedPlugins = uniqueSorted(s.TrustedPlugins)
	s.UIScale = normalizeUIScale(s.UIScale)
	s.UIFontFamily = normalizeFontFamily(s.UIFontFamily, DefaultUIFontFamily)
	s.CodeFontFamily = normalizeFontFamily(s.CodeFontFamily, DefaultCodeFontFamily)
	s.TerminalFontFamily = normalizeFontFamily(s.TerminalFontFamily, DefaultTerminalFontFamily)
	s.UIFontSize = clampFontSize(s.UIFontSize, MinUIFontSize, MaxUIFontSize, DefaultUIFontSize)
	s.CodeFontSize = clampFontSize(s.CodeFontSize, MinCodeFontSize, MaxCodeFontSize, DefaultCodeFontSize)
	s.TerminalFontSize = clampFontSize(s.TerminalFontSize, MinTerminalFontSize, MaxTerminalFontSize, DefaultTerminalFontSize)
	s.CodeLigatures = normalizeBoolDefault(s.CodeLigatures, DefaultCodeLigatures)
	s.BackgroundRun = normalizeBackgroundRun(s.BackgroundRun)
	s.Locale = normalizeLocale(s.Locale)
	s.UserAvatar = normalizeUserAvatar(s.UserAvatar)
	return s
}

// normalizeUserAvatar folds a stored avatar reference into a slash separated
// path inside the settings folder. A value that would reach outside that folder
// means no avatar at all, so a hand-edited settings file can never make the
// window read a picture from somewhere else on the disk.
func normalizeUserAvatar(reference string) string {
	trimmed := strings.TrimSpace(reference)
	if trimmed == "" {
		return ""
	}
	slashed := filepath.ToSlash(trimmed)
	if strings.HasPrefix(slashed, "/") || strings.Contains(slashed, ":") {
		return ""
	}
	clean := path.Clean(slashed)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

// UserAvatarPath resolves a stored avatar reference to the file it names inside
// the folder of the settings file. An empty reference, or a shell that keeps
// its settings in memory only, answers an empty path.
func UserAvatarPath(configPath, reference string) string {
	ref := normalizeUserAvatar(reference)
	if ref == "" {
		return ""
	}
	clean := strings.TrimSpace(configPath)
	if clean == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(clean), filepath.FromSlash(ref))
}

// normalizeLocale folds a display language code or alias onto a locale of the
// active i18n registry, defaulting to English. The registry includes any
// external language plugins loaded at startup or after a reload.
func normalizeLocale(raw string) string {
	return string(i18n.Normalize(raw))
}

// LocaleScanOptions derives the external language pack directories. Explicit
// LocalesDir and PluginsDir values win; otherwise the locales and plugins
// folders sit next to the config file. An empty result simply scans nothing.
func LocaleScanOptions(configPath, localesDir, pluginsDir string) i18n.ScanOptions {
	locales := strings.TrimSpace(localesDir)
	plugins := strings.TrimSpace(pluginsDir)
	if trimmed := strings.TrimSpace(configPath); trimmed != "" && (locales == "" || plugins == "") {
		dir := filepath.Dir(trimmed)
		if locales == "" {
			locales = filepath.Join(dir, "locales")
		}
		if plugins == "" {
			plugins = filepath.Join(dir, "plugins")
		}
	}
	return i18n.ScanOptions{LocalesDir: locales, PluginsDir: plugins}
}

// normalizeUIScale clamps a zoom factor into the supported range, snaps it to
// the 0.05 grid so arithmetic like 1.0 plus 0.10 never writes float noise into
// the config file, and treats an unset value as the shipped default.
func normalizeUIScale(scale float64) float64 {
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		return DefaultUIScale
	}
	if scale < MinUIScale {
		scale = MinUIScale
	}
	if scale > MaxUIScale {
		scale = MaxUIScale
	}
	return math.Round(scale*20) / 20
}

// normalizeFontFamily trims a font family and falls back to the default when it
// is empty.
func normalizeFontFamily(family, fallback string) string {
	if trimmed := strings.TrimSpace(family); trimmed != "" {
		return trimmed
	}
	return fallback
}

// clampFontSize folds a font size into its range, treating zero as unset.
func clampFontSize(size, min, max, fallback int) int {
	switch {
	case size == 0:
		return fallback
	case size < min:
		return min
	case size > max:
		return max
	default:
		return size
	}
}

// normalizeBackgroundRun returns an owned pointer to the background running
// flag, defaulting an unset field to the shipped behaviour.
func normalizeBackgroundRun(value *bool) *bool {
	return normalizeBoolDefault(value, DefaultBackgroundRun)
}

// normalizeBoolDefault returns an owned pointer to a boolean setting, using
// fallback when the field was not persisted.
func normalizeBoolDefault(value *bool, fallback bool) *bool {
	enabled := fallback
	if value != nil {
		enabled = *value
	}
	return &enabled
}

// defaultSettingsConfig is the settings block a fresh install starts from.
func defaultSettingsConfig() SettingsConfig {
	background := DefaultBackgroundRun
	codeLigatures := DefaultCodeLigatures
	return SettingsConfig{
		UIScale:             DefaultUIScale,
		UIFontFamily:        DefaultUIFontFamily,
		CodeFontFamily:      DefaultCodeFontFamily,
		TerminalFontFamily:  DefaultTerminalFontFamily,
		UIFontSize:          DefaultUIFontSize,
		CodeFontSize:        DefaultCodeFontSize,
		TerminalFontSize:    DefaultTerminalFontSize,
		CodeLigatures:       &codeLigatures,
		BackgroundRun:       &background,
		OnboardingCompleted: false,
		Locale:              DefaultLocale,
	}
}

// Config is the complete persisted shell configuration.
type Config struct {
	Version  int            `json:"version"`
	Layout   LayoutConfig   `json:"layout"`
	Settings SettingsConfig `json:"settings"`
}

// DefaultConfig returns the configuration a fresh install starts from.
func DefaultConfig() Config {
	return Config{
		Version: configVersion,
		Layout: LayoutConfig{
			WindowWidth:      LayoutDefaultWidth,
			WindowHeight:     LayoutDefaultHeight,
			SidebarWidth:     SidebarDefaultWidth,
			DeckWidth:        DeckDefaultWidth,
			SidebarCollapsed: false,
			StageView:        string(stage.ViewHexMap),
		},
		Settings: defaultSettingsConfig(),
	}
}

// normalize clamps out-of-range values back into the supported range so a
// hand-edited or truncated settings file can never produce an unusable window.
func (c Config) normalize() Config {
	if c.Version <= 0 {
		c.Version = configVersion
	}
	if c.Layout.WindowWidth < LayoutMinWidth {
		c.Layout.WindowWidth = LayoutDefaultWidth
	}
	if c.Layout.WindowHeight < LayoutMinHeight {
		c.Layout.WindowHeight = LayoutDefaultHeight
	}
	c.Layout.SidebarWidth = clampSidebarWidth(c.Layout.SidebarWidth)
	c.Layout.DeckWidth = clampDeckWidth(c.Layout.DeckWidth)
	switch stage.View(c.Layout.StageView) {
	case stage.ViewHexMap, stage.ViewKanban, stage.ViewConversation:
	default:
		c.Layout.StageView = string(stage.ViewHexMap)
	}
	c.Settings = c.Settings.normalize()
	return c
}

// clampSidebarWidth keeps the sidebar inside its 180 px to 420 px range,
// falling back to the 248 px default when unset so older config files keep the
// shipped width.
func clampSidebarWidth(width int) int {
	switch {
	case width <= 0:
		return SidebarDefaultWidth
	case width < SidebarMinWidth:
		return SidebarMinWidth
	case width > SidebarMaxWidth:
		return SidebarMaxWidth
	default:
		return width
	}
}

// clampDeckWidth keeps the deck inside its 380 px to 720 px range, falling back
// to the 480 px default when unset.
func clampDeckWidth(width int) int {
	switch {
	case width <= 0:
		return DeckDefaultWidth
	case width < DeckMinWidth:
		return DeckMinWidth
	case width > DeckMaxWidth:
		return DeckMaxWidth
	default:
		return width
	}
}

// uniqueSorted returns a trimmed, de-duplicated and sorted copy of values.
func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sortStrings(out)
	return out
}

// sortStrings sorts in place without pulling fmt or reflect into the hot path.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// LoadConfig reads a configuration file. A missing file is not an error: the
// defaults are returned so a first run works without any preamble.
func LoadConfig(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("app: config path is required")
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DefaultConfig().normalize(), nil
		}
		return Config{}, fmt.Errorf("app: read config: %w", err)
	}
	var cfg Config
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("app: decode config: %w", err)
	}
	return cfg.normalize(), nil
}

// SaveConfig writes a configuration file atomically, keeping the parent
// directory intact so concurrent readers never observe a partial file.
func SaveConfig(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("app: config path is required")
	}
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return fmt.Errorf("app: create config directory: %w", err)
	}
	encoded, err := json.MarshalIndent(cfg.normalize(), "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode config: %w", err)
	}
	encoded = append(encoded, '\n')
	temp, err := os.CreateTemp(filepath.Dir(clean), ".honeycomb-studio-*.json")
	if err != nil {
		return fmt.Errorf("app: create config temp file: %w", err)
	}
	tempName := temp.Name()
	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		os.Remove(tempName)
		return fmt.Errorf("app: write config temp file: %w", err)
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("app: close config temp file: %w", err)
	}
	if err := os.Rename(tempName, clean); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("app: replace config file: %w", err)
	}
	return nil
}
