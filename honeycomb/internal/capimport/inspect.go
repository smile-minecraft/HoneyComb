package capimport

import (
	"path/filepath"
	"strings"
)

// Report is the combined read-only view of every requested source.
type Report struct {
	// MCP holds the normalized MCP server candidates and their conflicts.
	MCP MCPScanResult `json:"mcp"`
	// Skills holds the discovered skills and their conflicts.
	Skills SkillScanResult `json:"skills"`
}

// Inspect splits the roots by format and runs the matching read-only scan: a
// skill directory goes to InspectSkills and every other source goes to
// InspectMCP. No file is written and no path outside the given roots is read.
func Inspect(roots []SourceRoot) Report {
	var mcpRoots, skillRoots []SourceRoot
	for _, root := range roots {
		resolved := resolveRoot(root)
		if resolved.Format == FormatSkillDir {
			skillRoots = append(skillRoots, resolved)
			continue
		}
		mcpRoots = append(mcpRoots, resolved)
	}
	return Report{MCP: InspectMCP(mcpRoots), Skills: InspectSkills(skillRoots)}
}

// DefaultMCPRoots returns the conventional per-user and per-project MCP
// configuration files. Like DefaultSkillRoots it only builds paths: nothing is
// read from disk, and an empty homeDir or projectDir simply contributes no
// entries.
func DefaultMCPRoots(homeDir, projectDir string) []SourceRoot {
	var roots []SourceRoot
	if strings.TrimSpace(homeDir) != "" {
		roots = append(roots,
			SourceRoot{Path: filepath.Join(homeDir, ".claude.json"), Format: FormatClaudeJSON, Label: "claude"},
			SourceRoot{Path: filepath.Join(homeDir, ".cursor", "mcp.json"), Format: FormatCursorJSON, Label: "cursor"},
			SourceRoot{Path: filepath.Join(homeDir, ".codex", "config.toml"), Format: FormatCodexTOML, Label: "codex"},
			SourceRoot{Path: filepath.Join(homeDir, ".config", "opencode", "opencode.json"), Format: FormatOpenCodeJSON, Label: "opencode"},
			SourceRoot{Path: filepath.Join(homeDir, ".gemini", "settings.json"), Format: FormatGeminiJSON, Label: "gemini"},
			SourceRoot{Path: filepath.Join(homeDir, ".honeycomb", "capabilities.toml"), Format: FormatCapabilitiesTOML, Label: "honeycomb"},
		)
	}
	if strings.TrimSpace(projectDir) != "" {
		roots = append(roots,
			SourceRoot{Path: filepath.Join(projectDir, ".mcp.json"), Format: FormatClaudeProjectJSON, Label: "project"},
			SourceRoot{Path: filepath.Join(projectDir, "opencode.json"), Format: FormatOpenCodeJSON, Label: "project"},
		)
	}
	return roots
}
