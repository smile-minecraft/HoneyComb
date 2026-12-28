// Package app assembles the HoneyComb Studio desktop shell from the headless
// UI packages: the 64 px rail, the collapsible sidebar, the usage drawer, the
// three-view stage, and the right-hand deck, plus the settings window, the
// command palette, the keyboard matrix, the system menu and tray model, and the
// local daemon connector.
//
// The package is pure Go with no cgo and no web view. Every UI surface colour
// comes from the active theme palette and every glyph is an embedded Jelly
// vector SVG, so the shell never carries a colour literal or a system emoji.
package app

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

// iconAliases maps the icon keys emitted by the UI packages onto the embedded
// SVG icon set. The UI packages name the semantic glyph they want, while
// internal/assets owns the embedded Jelly vector icon set; keeping the
// mapping here means neither package has to change when a key is added.
var iconAliases = map[string]string{
	// Rail and sidebar keys.
	"bot-dm":   "bot",
	"bot":      "bot",
	"hexagon":  "hex-map",
	"hex-map":  "hex-map",
	"plugin":   "link",
	"session":  "session",
	"kanban":   "kanban",
	"search":   "search",
	"plus":     "plus",
	"bell":     "bell",
	"settings": "settings",
	// Usage dock keys.
	"laptop":          "device",
	"server":          "device",
	"device":          "device",
	"external-editor": "editor",
	"terminal":        "terminal",
	"git-branch":      "branch",
	"git-worktree":    "folder",
	"cloud-upload":    "pull-request",
	"diff":            "diff",
	"meter":           "kanban",
	// Deck surface and tab keys.
	"icon.surface.browser":     "browser",
	"icon.surface.terminal":    "terminal",
	"icon.surface.files":       "files",
	"icon.surface.diff":        "diff",
	"icon.surface.pullRequest": "pull-request",
	"icon.surface.linkedItems": "link",
	"icon.surface.device":      "device",
	"icon.surface.sideChat":    "side-chat",
	"icon.surface.plugin":      "link",
	"icon.tab.editor":          "editor",
	// Intuitive icon-first stage, lens and action keys.
	"attach":        "attach",
	"scorecard":     "scorecard",
	"lens-status":   "lens-status",
	"lens-risk":     "lens-risk",
	"lens-cost":     "lens-cost",
	"lens-critical": "lens-critical",
	"copy":          "copy",
	"retry":         "retry",
	"stop":          "stop",
	"trash":         "trash",
	"sparkles":      "sparkles",
	"shield-check":  "shield-check",
	"sliders":       "sliders",
}

// iconAssetSet is the set of icon names the embedded asset package ships.
var iconAssetSet = func() map[string]struct{} {
	names := assets.ListIcons()
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}()

// IconAssetName resolves a UI icon key onto the name of an embedded SVG.
func IconAssetName(name string) (string, error) {
	key := strings.TrimSpace(name)
	if key == "" {
		return "", fmt.Errorf("app: icon name is required")
	}
	if alias, ok := iconAliases[key]; ok {
		if _, exists := iconAssetSet[alias]; !exists {
			return "", fmt.Errorf("app: icon alias %q points at missing asset %q", key, alias)
		}
		return alias, nil
	}
	if _, ok := iconAssetSet[key]; ok {
		return key, nil
	}
	if derived, ok := deriveIconAssetName(key); ok {
		if _, exists := iconAssetSet[derived]; exists {
			return derived, nil
		}
	}
	return "", fmt.Errorf("app: unknown icon %q", name)
}

// deriveIconAssetName converts a dotted icon key such as
// "icon.surface.pullRequest" into the dashed asset name "pull-request".
func deriveIconAssetName(key string) (string, bool) {
	trimmed := strings.TrimPrefix(key, "icon.")
	if trimmed == key {
		return "", false
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) == 0 || len(parts) > 2 {
		return "", false
	}
	last := parts[len(parts)-1]
	var b strings.Builder
	for i, r := range last {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), b.Len() > 0
}

// ResolveIconSVG returns the raw SVG bytes of a UI icon key. It is the single
// entry point the native renderer uses, so an unknown key fails the render
// instead of silently drawing nothing. Keys prefixed with "agent:" resolve to
// the corresponding embedded agent logo SVG.
func ResolveIconSVG(name string) ([]byte, error) {
	key := strings.TrimSpace(name)
	if strings.HasPrefix(key, "agent:") {
		agentID := strings.TrimPrefix(key, "agent:")
		data, ok := ResolveAgentLogoSVG(agentID)
		if !ok {
			return nil, fmt.Errorf("app: unknown agent logo %q", agentID)
		}
		return data, nil
	}
	assetName, err := IconAssetName(name)
	if err != nil {
		return nil, err
	}
	data, err := assets.IconSVG(assetName)
	if err != nil {
		return nil, fmt.Errorf("app: load icon %q: %w", name, err)
	}
	if err := assets.ValidateZeroEmojiIn("icon:"+assetName, data); err != nil {
		return nil, fmt.Errorf("app: icon %q: %w", name, err)
	}
	return data, nil
}

// ResolveAgentLogoSVG returns the raw SVG bytes for a known agent ID (with
// case normalization and alias resolution), validated against the zero-emoji
// rule. Unknown or custom agents return (nil, false).
func ResolveAgentLogoSVG(agentID string) ([]byte, bool) {
	data, ok := assets.AgentLogoSVG(agentID)
	if !ok {
		return nil, false
	}
	canonical := assets.CanonicalAgentLogoID(agentID)
	if err := assets.ValidateZeroEmojiIn("agent:"+canonical, data); err != nil {
		return nil, false
	}
	return data, true
}

// IconNames returns every UI icon key that resolves to an embedded asset.
func IconNames() []string {
	out := make([]string, 0, len(iconAliases))
	seen := map[string]struct{}{}
	for key := range iconAliases {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	for _, name := range assets.ListIcons() {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}
