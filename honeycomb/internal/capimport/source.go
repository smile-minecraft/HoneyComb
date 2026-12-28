package capimport

import (
	"os"
	"path/filepath"
	"strings"
)

// SourceFormat identifies the on-disk layout of an importable capability source.
type SourceFormat string

// Source formats understood by this package.
const (
	// FormatClaudeJSON is the per-user Claude configuration (~/.claude.json):
	// a top level "mcpServers" object plus optional per-project sections.
	FormatClaudeJSON SourceFormat = "claude-json"
	// FormatClaudeProjectJSON is a project scoped .mcp.json file.
	FormatClaudeProjectJSON SourceFormat = "claude-project-json"
	// FormatCursorJSON is ~/.cursor/mcp.json.
	FormatCursorJSON SourceFormat = "cursor-json"
	// FormatCodexTOML is the [mcp_servers.<name>] section of ~/.codex/config.toml.
	FormatCodexTOML SourceFormat = "codex-toml"
	// FormatOpenCodeJSON is the "mcp" table of opencode.json.
	FormatOpenCodeJSON SourceFormat = "opencode-json"
	// FormatGeminiJSON is a Gemini style settings file that spells the
	// streamable HTTP endpoint httpUrl.
	FormatGeminiJSON SourceFormat = "gemini-json"
	// FormatCapabilitiesTOML is HoneyComb's own ~/.honeycomb/capabilities.toml.
	FormatCapabilitiesTOML SourceFormat = "capabilities-toml"
	// FormatSkillDir marks a directory scanned for SKILL.md files.
	FormatSkillDir SourceFormat = "skill-dir"
)

// Status reports whether an imported candidate can be applied as-is.
type Status string

// Candidate statuses.
const (
	// StatusReady means the entry parsed and validated.
	StatusReady Status = "ready"
	// StatusInvalid means the entry could not be parsed or failed validation.
	StatusInvalid Status = "invalid"
	// StatusDisabled means the entry parsed but is switched off in its source.
	StatusDisabled Status = "disabled"
)

// SourceRoot is one location to read capabilities from. Path is always injected
// by the caller: this package never resolves a real user home directory and
// never writes to a source.
type SourceRoot struct {
	// Path is an absolute path to a configuration file or a skill directory.
	Path string
	// Format selects the parser. An empty format is derived from Path.
	Format SourceFormat
	// Label is an optional human readable tag such as "claude" or "cursor".
	// It is copied into SourceRef.Label.
	Label string
}

// SourceRef records where one imported entry came from.
type SourceRef struct {
	// Format is the parser that read the entry.
	Format SourceFormat `json:"format"`
	// Path is the file the entry was read from. For skills it is the SKILL.md.
	Path string `json:"path"`
	// Label is the SourceRoot label, when one was given.
	Label string `json:"label,omitempty"`
	// Pointer locates the entry inside Path, for example
	// "mcpServers.github" or "[mcp_servers.codex]".
	Pointer string `json:"pointer,omitempty"`
}

// resolveRoot fills Format when it is empty: a directory is treated as a skill
// root, a file is matched against the conventional names this package reads,
// and anything else falls back to the generic mcpServers JSON reader.
func resolveRoot(root SourceRoot) SourceRoot {
	if root.Format != "" {
		return root
	}
	if info, err := os.Stat(root.Path); err == nil && info.IsDir() {
		root.Format = FormatSkillDir
		return root
	}
	if format, ok := guessFormat(root.Path); ok {
		root.Format = format
		return root
	}
	root.Format = FormatClaudeJSON
	return root
}

// guessFormat maps a conventional file name to the format that reads it.
func guessFormat(path string) (SourceFormat, bool) {
	switch strings.ToLower(filepath.Base(path)) {
	case ".claude.json":
		return FormatClaudeJSON, true
	case ".mcp.json":
		return FormatClaudeProjectJSON, true
	case "mcp.json":
		return FormatCursorJSON, true
	case "config.toml":
		return FormatCodexTOML, true
	case "opencode.json":
		return FormatOpenCodeJSON, true
	case "capabilities.toml":
		return FormatCapabilitiesTOML, true
	case "settings.json":
		return FormatGeminiJSON, true
	default:
		return "", false
	}
}

// copyStringMap returns a defensive copy of in, or nil when in is empty.
func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// copyStrings returns a defensive copy of in, or nil when in is empty.
func copyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}
