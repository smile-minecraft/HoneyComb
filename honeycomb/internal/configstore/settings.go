// Package configstore holds the unified config document of one honeycombd data
// directory: the settings struct the config schema is reflected from, the
// revisions a config.patch and a config.rollback walk through, the migration of
// a legacy studio.json, and the parent-directory file watcher that hot reloads
// a hand edited config file.
//
// The store is the one place a setting of this computer lives, so the desktop
// studio, the command line, a paired phone (read only) and the project lead
// agent through ade_* all read and write the same document, at the same
// revision, with the origin of every change recorded.
package configstore

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SchemaName is the name of the config schema the store reflects from Settings.
const SchemaName = "honeycomb.config"

// Guard rail bounds of the L1 settings an agent may change through ade_*. They
// are the outer bounds of the whole product, not the narrower ones one surface
// clamps to, so a value accepted here is always renderable somewhere.
const (
	// MinUIScale is the smallest interface zoom factor a config may carry.
	MinUIScale = 0.75
	// MaxUIScale is the largest interface zoom factor a config may carry.
	MaxUIScale = 2.0
	// MinFontSize is the smallest font size in points a config may carry.
	MinFontSize = 10
	// MaxFontSize is the largest font size in points a config may carry.
	MaxFontSize = 32
)

// MinContrastRatio is the WCAG 2.1 contrast ratio a custom colour pair has to
// reach before the store accepts it: the AA threshold of body text.
const MinContrastRatio = 4.5

// Errors reported by the store.
var (
	// ErrRevisionConflict is returned when a patch or a rollback was built
	// against a revision the config no longer carries.
	ErrRevisionConflict = errors.New("configstore: revision conflict")
	// ErrUnknownRevision is returned for a rollback target the store no longer
	// keeps.
	ErrUnknownRevision = errors.New("configstore: unknown revision")
	// ErrInvalidConfig is returned when a value passed the schema but not the
	// guard rails: an out of range zoom factor or a colour pair below the
	// contrast threshold.
	ErrInvalidConfig = errors.New("configstore: invalid config")
)

// Settings is the unified config document of one honeycombd data directory. The
// config schema a client renders is reflected from this struct, so a setting
// with no field here can never be patched, and a field whose bounds are
// declared here is validated by the schema before the store ever sees it.
type Settings struct {
	// Appearance is what every HoneyComb surface of this computer renders with.
	Appearance AppearanceSettings `json:"appearance" hc:"desc=Appearance of every HoneyComb surface on this computer"`
	// Plugins is the plugin policy of this computer.
	Plugins PluginSettings `json:"plugins" hc:"desc=Plugin policy of this computer"`
	// Workspace is the trust boundary of this computer. Every field is read
	// only: no client and no agent may switch a boundary off, which is what
	// makes it a boundary.
	Workspace WorkspaceSettings `json:"workspace" hc:"desc=Trust boundary of this computer"`
}

// AppearanceSettings are the L1 settings: they take effect at once and one
// emergency shortcut restores the defaults, so a bad value can never lock a
// surface out.
type AppearanceSettings struct {
	// Theme is the id of the theme every surface renders with.
	Theme string `json:"theme" hc:"desc=Theme id every surface renders with;maxlen=64;default=dark"`
	// UIScale is the interface zoom factor.
	UIScale float64 `json:"uiScale" hc:"desc=Interface zoom factor between 0.75 and 2.0;min=0.75;max=2;default=1"`
	// FontSize is the base interface font size in points.
	FontSize int `json:"fontSize" hc:"desc=Base interface font size in points;min=10;max=32;default=14"`
	// Colors are the custom colour overrides keyed by UI token. Every entry has
	// to reach the WCAG contrast ratio before the store accepts it.
	Colors map[string]ColorOverride `json:"colors" hc:"desc=Custom colour override keyed by UI token"`
}

// ColorOverride is one custom colour pair of the interface. The pair is what
// the contrast guard rail is checked against, because one colour alone has no
// contrast: only a text colour on a surface colour has.
type ColorOverride struct {
	// Foreground is the text colour as #rrggbb.
	Foreground string `json:"foreground" hc:"desc=Text colour as #rrggbb;pattern=^#[0-9a-fA-F]{6}$"`
	// Background is the surface colour as #rrggbb.
	Background string `json:"background" hc:"desc=Surface colour as #rrggbb;pattern=^#[0-9a-fA-F]{6}$"`
}

// PluginSettings is the plugin policy of this computer.
type PluginSettings struct {
	// Enabled names the plugins switched on, keyed by plugin id. A plugin that
	// is absent from the map keeps the state it was discovered with.
	Enabled map[string]bool `json:"enabled" hc:"desc=Whether a plugin is switched on, keyed by plugin id"`
	// ReloadOnChange reloads a plugin of this computer when a file that belongs
	// to it changes.
	ReloadOnChange bool `json:"reloadOnChange" hc:"desc=Reload a plugin when one of its files changes;default=true"`
}

// WorkspaceSettings is the trust boundary of this computer. Every field is read
// only, so an attempt to switch one of them off fails schema validation and is
// reported as a refusal instead of being silently ignored.
type WorkspaceSettings struct {
	// RequireTrust keeps a project plugin from running until its workspace was
	// approved on this computer.
	RequireTrust bool `json:"requireTrust" hc:"readonly;desc=A project plugin never runs until its workspace was approved;default=true"`
	// LoopbackOnly keeps the daemon listener on loopback: no setting opens it
	// to a network.
	LoopbackOnly bool `json:"loopbackOnly" hc:"readonly;desc=The daemon listens on loopback only;default=true"`
	// CredentialsReadable keeps a credential in the secret store: no config
	// field and no tool ever returns one in plaintext.
	CredentialsReadable bool `json:"credentialsReadable" hc:"readonly;desc=A credential never leaves the secret store in plaintext;default=false"`
}

// DefaultSettings returns the config of a data directory that has never been
// written: the defaults the schema declares.
func DefaultSettings() Settings {
	return Settings{
		Appearance: AppearanceSettings{
			Theme:    "dark",
			UIScale:  1,
			FontSize: 14,
			Colors:   map[string]ColorOverride{},
		},
		Plugins: PluginSettings{
			Enabled:        map[string]bool{},
			ReloadOnChange: true,
		},
		Workspace: WorkspaceSettings{
			RequireTrust:        true,
			LoopbackOnly:        true,
			CredentialsReadable: false,
		},
	}
}

// SettingsSchema reflects the config schema of Settings. It is derived once and
// shared by the store, the daemon and every client that renders a settings
// screen, so a field can never mean two different things.
func SettingsSchema() (protocol.ConfigSchema, error) {
	schema, err := protocol.ReflectConfigSchema(SchemaName, Settings{})
	if err != nil {
		return protocol.ConfigSchema{}, err
	}
	return schema, nil
}

// ValidateSettings applies the guard rails the schema cannot express: a custom
// colour pair has to reach the WCAG contrast ratio, and the L1 bounds are
// re-checked here because a stored file may have been edited by hand.
func ValidateSettings(settings Settings) error {
	appearance := settings.Appearance
	if math.IsNaN(appearance.UIScale) || math.IsInf(appearance.UIScale, 0) ||
		appearance.UIScale < MinUIScale || appearance.UIScale > MaxUIScale {
		return fmt.Errorf("%w: appearance.uiScale %g is outside %g..%g",
			ErrInvalidConfig, appearance.UIScale, MinUIScale, MaxUIScale)
	}
	if appearance.FontSize < MinFontSize || appearance.FontSize > MaxFontSize {
		return fmt.Errorf("%w: appearance.fontSize %d is outside %d..%d",
			ErrInvalidConfig, appearance.FontSize, MinFontSize, MaxFontSize)
	}
	return ValidateColors(appearance.Colors)
}

// ValidateColors checks every custom colour pair against the WCAG contrast
// guard rail, in a stable order so the first refusal a person reads does not
// move between runs.
func ValidateColors(colors map[string]ColorOverride) error {
	tokens := make([]string, 0, len(colors))
	for token := range colors {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	for _, token := range tokens {
		pair := colors[token]
		ratio, err := ContrastRatio(pair.Foreground, pair.Background)
		if err != nil {
			return fmt.Errorf("%w: appearance.colors.%s: %v", ErrInvalidConfig, token, err)
		}
		if ratio < MinContrastRatio {
			return fmt.Errorf("%w: appearance.colors.%s contrast %.2f:1 is below %.1f:1",
				ErrInvalidConfig, token, ratio, MinContrastRatio)
		}
	}
	return nil
}

// ValidateConfigPath reports whether a config path is one an agent may change
// through ade_*. The trust boundary of the workspace is refused outright: it is
// the L3 rail, so a path under it never reaches the schema.
func ValidateConfigPath(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return fmt.Errorf("%w: config path is required", ErrInvalidConfig)
	}
	if trimmed == "workspace" || strings.HasPrefix(trimmed, "workspace.") {
		return fmt.Errorf("%w: %s is a read only trust boundary and can never be patched by a tool",
			ErrInvalidConfig, trimmed)
	}
	return nil
}
