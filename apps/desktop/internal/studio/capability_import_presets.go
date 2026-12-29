package studio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// capabilityImportPreset is one shortcut source a person can import from: the
// configuration file or the skill folder another tool already keeps in the
// home directory. The relative path stays slash separated so one table serves
// every platform and a test can resolve it against a fake home.
type capabilityImportPreset struct {
	ID           string
	Label        string
	Kind         string // daemonlink.CapabilityImportKindMCP or daemonlink.CapabilityImportKindSkill
	Format       string
	RelativePath string // slash-separated relative path under home dir
}

// mcpImportPresets lists the MCP configuration files the import wizard offers,
// in the order it shows them.
func mcpImportPresets() []capabilityImportPreset {
	return []capabilityImportPreset{
		{ID: "claude-code", Label: "Claude Code", Kind: daemonlink.CapabilityImportKindMCP, Format: "claude-json", RelativePath: ".claude.json"},
		{ID: "cursor", Label: "Cursor", Kind: daemonlink.CapabilityImportKindMCP, Format: "cursor-json", RelativePath: ".cursor/mcp.json"},
		{ID: "codex", Label: "Codex", Kind: daemonlink.CapabilityImportKindMCP, Format: "codex-toml", RelativePath: ".codex/config.toml"},
		{ID: "opencode", Label: "OpenCode", Kind: daemonlink.CapabilityImportKindMCP, Format: "opencode-json", RelativePath: ".config/opencode/opencode.json"},
		{ID: "gemini", Label: "Gemini", Kind: daemonlink.CapabilityImportKindMCP, Format: "gemini-json", RelativePath: ".gemini/settings.json"},
	}
}

// skillImportPresets lists the skill folders the import wizard offers, in the
// order it shows them.
func skillImportPresets() []capabilityImportPreset {
	return []capabilityImportPreset{
		{ID: "claude-code", Label: "Claude Code", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".claude/skills"},
		{ID: "codex", Label: "Codex", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".codex/skills"},
		{ID: "cursor", Label: "Cursor", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".cursor/skills"},
		{ID: "gemini", Label: "Gemini", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".gemini/config/skills"},
	}
}

// capabilityImportPresetName names one preset in an error message, falling
// back to its identifier when it carries no label.
func capabilityImportPresetName(preset capabilityImportPreset) string {
	if label := strings.TrimSpace(preset.Label); label != "" {
		return label
	}
	if id := strings.TrimSpace(preset.ID); id != "" {
		return id
	}
	return preset.RelativePath
}

// resolveImportPresetSource turns one preset into the source a preview reads.
// homeDir is injected so a test resolves against a fake home and the daemon
// never learns where a person really lives.
func resolveImportPresetSource(preset capabilityImportPreset, homeDir func() (string, error)) (daemonlink.CapabilityImportSource, error) {
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	name := capabilityImportPresetName(preset)
	home, err := homeDir()
	if err != nil {
		return daemonlink.CapabilityImportSource{}, fmt.Errorf("resolve home directory for %s: %w", name, err)
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return daemonlink.CapabilityImportSource{}, fmt.Errorf("resolve home directory for %s: home directory is empty", name)
	}
	return daemonlink.CapabilityImportSource{
		Path:   filepath.Join(home, filepath.FromSlash(preset.RelativePath)),
		Format: preset.Format,
	}, nil
}

// filterImportPreviewByKind keeps the section of the preview that belongs to
// kind and drops the other one, so the MCP wizard never shows a skill and the
// skill wizard never shows an MCP server. Any other kind passes through
// untouched.
func filterImportPreviewByKind(preview daemonlink.CapabilityImportPreviewResult, kind string) daemonlink.CapabilityImportPreviewResult {
	switch kind {
	case daemonlink.CapabilityImportKindMCP:
		return daemonlink.CapabilityImportPreviewResult{MCP: preview.MCP}
	case daemonlink.CapabilityImportKindSkill:
		return daemonlink.CapabilityImportPreviewResult{Skills: preview.Skills}
	default:
		return preview
	}
}

// readyImportKeysForKind lists the ticked-by-default keys of one kind: the
// candidates of that kind alone that an apply may store without a person
// ticking anything.
func readyImportKeysForKind(preview daemonlink.CapabilityImportPreviewResult, kind string) []string {
	filtered := filterImportPreviewByKind(preview, kind)
	var keys []string
	for _, candidate := range filtered.MCP.Servers {
		if candidate.Preview.Status != daemonlink.CapabilityImportStatusReady {
			continue
		}
		keys = append(keys, capabilityImportKey(daemonlink.CapabilityImportKindMCP, candidate.Preview.Name, candidate.Preview.Source.Path))
	}
	for _, candidate := range filtered.Skills.Skills {
		if candidate.Status != daemonlink.CapabilityImportStatusReady {
			continue
		}
		keys = append(keys, capabilityImportKey(daemonlink.CapabilityImportKindSkill, candidate.Name, candidate.Path))
	}
	return keys
}

// importSelectionsForKind turns the ticked candidates of one kind into the
// selection list an apply takes. An MCP apply never carries a skill and a
// skill apply never carries an MCP server, whatever the shared ticked set says.
func importSelectionsForKind(preview daemonlink.CapabilityImportPreviewResult, selections map[string]bool, kind string) []daemonlink.CapabilityImportSelection {
	filtered := filterImportPreviewByKind(preview, kind)
	var out []daemonlink.CapabilityImportSelection
	for _, candidate := range filtered.MCP.Servers {
		key := capabilityImportKey(daemonlink.CapabilityImportKindMCP, candidate.Preview.Name, candidate.Preview.Source.Path)
		if selections[key] {
			out = append(out, daemonlink.CapabilityImportSelection{
				Kind: daemonlink.CapabilityImportKindMCP, Name: candidate.Preview.Name, Source: candidate.Preview.Source.Path,
			})
		}
	}
	for _, candidate := range filtered.Skills.Skills {
		key := capabilityImportKey(daemonlink.CapabilityImportKindSkill, candidate.Name, candidate.Path)
		if selections[key] {
			out = append(out, daemonlink.CapabilityImportSelection{
				Kind: daemonlink.CapabilityImportKindSkill, Name: candidate.Name, Source: candidate.Path,
			})
		}
	}
	return out
}

// importPreviewSummaryForKind summarizes the preview section of one kind, so
// each wizard step reports only the candidates it is about. An unknown kind
// falls back to the combined summary.
func importPreviewSummaryForKind(m *Model, preview daemonlink.CapabilityImportPreviewResult, kind string) string {
	switch kind {
	case daemonlink.CapabilityImportKindMCP:
		return m.tf("Found %d MCP server(s), with %d conflict(s).", len(preview.MCP.Servers), len(preview.MCP.Conflicts))
	case daemonlink.CapabilityImportKindSkill:
		return m.tf("Found %d skill(s), with %d conflict(s).", len(preview.Skills.Skills), len(preview.Skills.Conflicts))
	default:
		return capabilityPreviewSummary(m, preview)
	}
}
