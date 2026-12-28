// Package assets exposes HoneyComb Studio's embedded zero-emoji vector assets:
// the WorkBee character SVG variants, the full-colour Jelly vector icon set
// (with MIT-licensed geometry adapted from Made of Jelly) and the provider
// logos of the official ACP Registry.
//
// Every asset is a pure vector SVG with no dependence on system emoji fonts.
// The UI icons share a plump rounded 24x24 Jelly coordinate system with soft
// candy fills so desktop Studio and mobile Companion render vibrant, tactile
// iconography across light and dark themes. The WorkBee variants keep the
// original character geometry while differing only in their palette. The agent
// logos under svg/agents are the SVGs the official ACP Registry publishes
// (https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json),
// embedded verbatim instead of being redrawn by hand.
package assets

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

//go:embed svg
var svgFS embed.FS

// WorkBeeVariant selects one of the WorkBee character renderings.
type WorkBeeVariant string

// WorkBee character variants. All three share identical geometry.
const (
	// WorkBeeWorker is the amber implementation bee.
	WorkBeeWorker WorkBeeVariant = "worker"
	// WorkBeeReviewer is the cool blue review bee.
	WorkBeeReviewer WorkBeeVariant = "reviewer"
	// WorkBeeHalted is the desaturated paused bee shown after a circuit breaker.
	WorkBeeHalted WorkBeeVariant = "halted"
)

// iconDir is the embedded directory holding the full-color Jelly vector icons.
const iconDir = "svg/icons"

// agentLogoDir is the embedded directory holding the provider logos of the
// official ACP Registry.
const agentLogoDir = "svg/agents"

// workBeeLogoID is the canonical ID of the WorkBee logo. WorkBee has no logo of
// its own: it reuses the original WorkBeeSVG character.
const workBeeLogoID = "workbee"

// workBeeVariants lists every supported WorkBee variant in stable order.
var workBeeVariants = []WorkBeeVariant{WorkBeeWorker, WorkBeeReviewer, WorkBeeHalted}

// agentLogoAliases maps alternate agent identifiers onto their canonical logo
// asset ID. The "-acp" keys are the identifiers the official ACP Registry uses
// for the same providers.
var agentLogoAliases = map[string]string{
	"amp-acp":         "amp",
	"antigravity-acp": "antigravity",
	"claude-acp":      "claude",
	"claude-code":     "claude",
	"claude-agent":    "claude",
	"codex-acp":       "codex",
	"cursor":          "cursor-agent",
	"gemini-cli":      "gemini",
	"kimi-code":       "kimi",
	"pi-acp":          "pi",
	"qwen-code":       "qwen",
	"openai":          "codex",
}

var (
	iconOnce sync.Once
	iconList []string
	iconErr  error

	agentLogoOnce sync.Once
	agentLogoList []string
	agentLogoErr  error
)

// WorkBeeSVG returns the raw SVG bytes for one WorkBee variant.
func WorkBeeSVG(variant WorkBeeVariant) ([]byte, error) {
	for _, known := range workBeeVariants {
		if variant != known {
			continue
		}
		name := "svg/workbee-" + string(variant) + ".svg"
		data, err := svgFS.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("assets: read workbee variant %q: %w", string(variant), err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("assets: unknown workbee variant %q", string(variant))
}

// ListWorkBeeVariants returns every supported WorkBee variant in stable order.
func ListWorkBeeVariants() []WorkBeeVariant {
	out := make([]WorkBeeVariant, len(workBeeVariants))
	copy(out, workBeeVariants)
	return out
}

// IconSVG returns the raw SVG bytes for a named line icon.
//
// Only names present in the embedded icon set are accepted, so callers cannot
// escape the embedded directory with crafted paths.
func IconSVG(name string) ([]byte, error) {
	names, err := loadIcons()
	if err != nil {
		return nil, err
	}
	for _, known := range names {
		if name != known {
			continue
		}
		data, err := svgFS.ReadFile(iconDir + "/" + known + ".svg")
		if err != nil {
			return nil, fmt.Errorf("assets: read icon %q: %w", name, err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("assets: unknown icon %q", name)
}

// ListIcons returns every embedded icon name in lexicographic order.
func ListIcons() []string {
	names, err := loadIcons()
	if err != nil {
		return nil
	}
	out := make([]string, len(names))
	copy(out, names)
	return out
}

func loadIcons() ([]string, error) {
	iconOnce.Do(func() {
		entries, err := svgFS.ReadDir(iconDir)
		if err != nil {
			iconErr = fmt.Errorf("assets: read icon directory: %w", err)
			return
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".svg") {
				continue
			}
			names = append(names, strings.TrimSuffix(entry.Name(), ".svg"))
		}
		sort.Strings(names)
		iconList = names
	})
	return iconList, iconErr
}

// CanonicalAgentLogoID normalizes an agent identifier (trim, lowercase) and
// resolves known aliases onto their canonical logo asset ID.
func CanonicalAgentLogoID(id string) string {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" {
		return ""
	}
	if canonical, ok := agentLogoAliases[key]; ok {
		return canonical
	}
	return key
}

// AgentLogoSVG returns the raw SVG bytes for a known agent logo.
//
// Input is normalized with CanonicalAgentLogoID. WorkBee reuses the original
// WorkBeeSVG character, while every other provider is read from the SVGs of the
// official ACP Registry embedded under svg/agents. Unknown or empty IDs, and the
// providers the official registry does not publish (omp and openclaw), return
// (nil, false).
func AgentLogoSVG(id string) ([]byte, bool) {
	canonical := CanonicalAgentLogoID(id)
	if canonical == "" {
		return nil, false
	}
	if canonical == workBeeLogoID {
		data, err := WorkBeeSVG(WorkBeeWorker)
		if err != nil {
			return nil, false
		}
		return data, true
	}
	names, err := loadAgentLogos()
	if err != nil {
		return nil, false
	}
	for _, known := range names {
		if canonical != known {
			continue
		}
		data, err := svgFS.ReadFile(agentLogoDir + "/" + known + ".svg")
		if err != nil {
			return nil, false
		}
		return data, true
	}
	return nil, false
}

// ListAgentLogos returns every agent logo ID in lexicographic order: the SVGs
// of the official ACP Registry plus WorkBee, which reuses WorkBeeSVG.
func ListAgentLogos() []string {
	names, err := loadAgentLogos()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(names)+1)
	out = append(out, names...)
	out = append(out, workBeeLogoID)
	sort.Strings(out)
	return out
}

func loadAgentLogos() ([]string, error) {
	agentLogoOnce.Do(func() {
		entries, err := svgFS.ReadDir(agentLogoDir)
		if err != nil {
			agentLogoErr = fmt.Errorf("assets: read agent logo directory: %w", err)
			return
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".svg") {
				continue
			}
			names = append(names, strings.TrimSuffix(entry.Name(), ".svg"))
		}
		sort.Strings(names)
		agentLogoList = names
	})
	return agentLogoList, agentLogoErr
}

// forbiddenEmojiRanges lists the code point ranges reserved for system emoji,
// regional indicators, flag tags and shape symbols that must never appear in
// UI assets or UI sources.
var forbiddenEmojiRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// forbiddenEmojiRunes lists isolated code points that are also off limits.
var forbiddenEmojiRunes = map[rune]struct{}{
	0x20E3: {},
	0x2328: {},
	0x23CF: {},
	0x24C2: {},
	0x25B6: {},
	0x25C0: {},
	0x2B50: {},
	0x2B55: {},
	0x3030: {},
	0x303D: {},
	0x3297: {},
	0x3299: {},
	0xFE0F: {},
}

// IsEmojiRune reports whether r is a forbidden system emoji code point.
func IsEmojiRune(r rune) bool {
	if _, ok := forbiddenEmojiRunes[r]; ok {
		return true
	}
	for _, span := range forbiddenEmojiRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

// WithoutEmoji returns text without its forbidden code points, for words that
// come from a user or an agent and are shown as part of the interface.
func WithoutEmoji(text string) string {
	if !strings.ContainsFunc(text, IsEmojiRune) {
		return text
	}
	const zeroWidthJoiner = 0x200D
	kept := strings.Map(func(r rune) rune {
		if r == zeroWidthJoiner || IsEmojiRune(r) {
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(kept), " ")
}

// ValidateZeroEmojiIn reports the first forbidden code point found in src.
// label identifies the offending asset in the returned error.
func ValidateZeroEmojiIn(label string, src []byte) error {
	for offset, r := range string(src) {
		if IsEmojiRune(r) {
			return fmt.Errorf("assets: %s contains forbidden emoji U+%04X at offset %d", label, r, offset)
		}
	}
	return nil
}

// ValidateZeroEmoji verifies that every embedded asset is free of system emoji.
func ValidateZeroEmoji() error {
	paths, err := embeddedPaths()
	if err != nil {
		return err
	}
	for _, name := range paths {
		data, err := svgFS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("assets: read %s: %w", name, err)
		}
		if err := ValidateZeroEmojiIn(name, data); err != nil {
			return err
		}
	}
	return nil
}

// embeddedPaths returns every embedded asset path in lexicographic order.
func embeddedPaths() ([]string, error) {
	var paths []string
	err := fs.WalkDir(svgFS, "svg", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		paths = append(paths, name)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("assets: walk embedded svg tree: %w", err)
	}
	sort.Strings(paths)
	return paths, nil
}
