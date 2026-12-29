package studio

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// fakeHome is a home directory that exists in no file system. Every path test
// resolves against it, so no test ever reads the home of whoever runs it.
const fakeHome = "/fake-home-9f3c"

// mixedImportPreview builds one preview that carries both MCP servers and
// skills, each with a conflict, a ready candidate and a non-ready one, so a
// per-kind helper can be checked for leaking the other section.
func mixedImportPreview() daemonlink.CapabilityImportPreviewResult {
	mcpSource := daemonlink.CapabilityImportSourceRef{Format: "claude-json", Path: fakeHome + "/.claude.json"}
	skillSource := daemonlink.CapabilityImportSourceRef{Format: "skill-dir", Path: fakeHome + "/.claude/skills"}
	return daemonlink.CapabilityImportPreviewResult{
		MCP: daemonlink.CapabilityImportMCPResult{
			Servers: []daemonlink.CapabilityImportMCPServerCandidate{
				{Preview: daemonlink.CapabilityImportMCPServer{
					Name: "github", Command: "npx", Status: daemonlink.CapabilityImportStatusReady, Source: mcpSource,
				}},
				{Preview: daemonlink.CapabilityImportMCPServer{
					Name: "broken", Status: daemonlink.CapabilityImportStatusInvalid, Problem: "no command or url", Source: mcpSource,
				}},
			},
			Conflicts: []daemonlink.CapabilityImportConflict{{
				Kind: "duplicate", Subject: "github", Detail: "declared twice",
				Sources: []daemonlink.CapabilityImportSourceRef{mcpSource},
			}},
			SourcesScanned: 2,
		},
		Skills: daemonlink.CapabilityImportSkillResult{
			Skills: []daemonlink.CapabilityImportSkillCandidate{
				{
					Name: "review", Path: fakeHome + "/.claude/skills/review/SKILL.md",
					Root: fakeHome + "/.claude/skills", Source: skillSource, Status: daemonlink.CapabilityImportStatusReady,
				},
				{
					Name: "draft", Path: fakeHome + "/.claude/skills/draft/SKILL.md",
					Root: fakeHome + "/.claude/skills", Source: skillSource, Status: daemonlink.CapabilityImportStatusDisabled,
				},
			},
			Conflicts: []daemonlink.CapabilityImportConflict{{
				Kind: "name-collision", Subject: "review", Detail: "declared in two roots",
				Sources: []daemonlink.CapabilityImportSourceRef{skillSource},
			}},
			Skipped:        []string{"notes.md"},
			RootsScanned:   1,
			EntriesVisited: 7,
			Truncated:      true,
		},
	}
}

// TestMCPImportPresets pins the shortcut MCP sources, their order and the
// format each one is parsed with.
func TestMCPImportPresets(t *testing.T) {
	want := []capabilityImportPreset{
		{ID: "claude-code", Label: "Claude Code", Kind: daemonlink.CapabilityImportKindMCP, Format: "claude-json", RelativePath: ".claude.json"},
		{ID: "cursor", Label: "Cursor", Kind: daemonlink.CapabilityImportKindMCP, Format: "cursor-json", RelativePath: ".cursor/mcp.json"},
		{ID: "codex", Label: "Codex", Kind: daemonlink.CapabilityImportKindMCP, Format: "codex-toml", RelativePath: ".codex/config.toml"},
		{ID: "opencode", Label: "OpenCode", Kind: daemonlink.CapabilityImportKindMCP, Format: "opencode-json", RelativePath: ".config/opencode/opencode.json"},
		{ID: "gemini", Label: "Gemini", Kind: daemonlink.CapabilityImportKindMCP, Format: "gemini-json", RelativePath: ".gemini/settings.json"},
	}
	got := mcpImportPresets()
	if len(got) != len(want) {
		t.Fatalf("mcpImportPresets() returned %d presets, want %d", len(got), len(want))
	}
	for i, preset := range got {
		if preset != want[i] {
			t.Errorf("mcpImportPresets()[%d] = %+v, want %+v", i, preset, want[i])
		}
		if preset.Kind != daemonlink.CapabilityImportKindMCP {
			t.Errorf("mcpImportPresets()[%d] kind = %q, want %q", i, preset.Kind, daemonlink.CapabilityImportKindMCP)
		}
		assertPresetPathHygiene(t, preset)
	}
}

// TestSkillImportPresets pins the shortcut skill folders, their order and the
// format each one is scanned with.
func TestSkillImportPresets(t *testing.T) {
	want := []capabilityImportPreset{
		{ID: "claude-code", Label: "Claude Code", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".claude/skills"},
		{ID: "codex", Label: "Codex", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".codex/skills"},
		{ID: "cursor", Label: "Cursor", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".cursor/skills"},
		{ID: "gemini", Label: "Gemini", Kind: daemonlink.CapabilityImportKindSkill, Format: "skill-dir", RelativePath: ".gemini/config/skills"},
	}
	got := skillImportPresets()
	if len(got) != len(want) {
		t.Fatalf("skillImportPresets() returned %d presets, want %d", len(got), len(want))
	}
	for i, preset := range got {
		if preset != want[i] {
			t.Errorf("skillImportPresets()[%d] = %+v, want %+v", i, preset, want[i])
		}
		if preset.Kind != daemonlink.CapabilityImportKindSkill {
			t.Errorf("skillImportPresets()[%d] kind = %q, want %q", i, preset.Kind, daemonlink.CapabilityImportKindSkill)
		}
		assertPresetPathHygiene(t, preset)
	}
}

// assertPresetPathHygiene checks that one preset names a relative path that is
// slash separated, so it resolves the same way on every platform.
func assertPresetPathHygiene(t *testing.T, preset capabilityImportPreset) {
	t.Helper()
	if preset.ID == "" || preset.Label == "" || preset.Format == "" {
		t.Errorf("preset %+v has an empty id, label or format", preset)
	}
	if preset.RelativePath == "" {
		t.Errorf("preset %q has no relative path", preset.ID)
	}
	if strings.Contains(preset.RelativePath, "\\") {
		t.Errorf("preset %q relative path %q must stay slash separated", preset.ID, preset.RelativePath)
	}
	if strings.HasPrefix(preset.RelativePath, "/") {
		t.Errorf("preset %q relative path %q must stay relative to home", preset.ID, preset.RelativePath)
	}
}

// TestResolveImportPresetSourceUsesInjectedHome checks that every preset
// resolves under the home directory the caller injects.
func TestResolveImportPresetSourceUsesInjectedHome(t *testing.T) {
	presets := append(mcpImportPresets(), skillImportPresets()...)
	for _, preset := range presets {
		source, err := resolveImportPresetSource(preset, func() (string, error) { return fakeHome, nil })
		if err != nil {
			t.Fatalf("resolveImportPresetSource(%q) error: %v", preset.ID, err)
		}
		want := filepath.Join(fakeHome, filepath.FromSlash(preset.RelativePath))
		if source.Path != want {
			t.Errorf("resolveImportPresetSource(%q).Path = %q, want %q", preset.ID, source.Path, want)
		}
		if source.Format != preset.Format {
			t.Errorf("resolveImportPresetSource(%q).Format = %q, want %q", preset.ID, source.Format, preset.Format)
		}
		if !strings.HasPrefix(source.Path, filepath.FromSlash(fakeHome)) {
			t.Errorf("resolveImportPresetSource(%q).Path = %q, want it under %q", preset.ID, source.Path, filepath.FromSlash(fakeHome))
		}
	}
}

// TestResolveImportPresetSourceRejectsBadHome checks the error paths of the
// home directory lookup: a failure and a blank answer both refuse to resolve.
func TestResolveImportPresetSourceRejectsBadHome(t *testing.T) {
	preset := mcpImportPresets()[0]
	boom := errors.New("no home directory")
	cases := []struct {
		name    string
		homeDir func() (string, error)
	}{
		{name: "error", homeDir: func() (string, error) { return "", boom }},
		{name: "empty", homeDir: func() (string, error) { return "", nil }},
		{name: "blank", homeDir: func() (string, error) { return "   ", nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, err := resolveImportPresetSource(preset, tc.homeDir)
			if err == nil {
				t.Fatalf("resolveImportPresetSource(%q) error = nil, want a failure", tc.name)
			}
			if source.Path != "" || source.Format != "" {
				t.Errorf("resolveImportPresetSource(%q) = %+v, want a zero source", tc.name, source)
			}
			if tc.name == "error" && !errors.Is(err, boom) {
				t.Errorf("resolveImportPresetSource(error) = %v, want it to wrap %v", err, boom)
			}
		})
	}
}

// TestFilterImportPreviewByKindKeepsOneSection checks that the MCP wizard sees
// the MCP section alone and the skill wizard the skill section alone, and that
// any other kind passes the whole preview through.
func TestFilterImportPreviewByKindKeepsOneSection(t *testing.T) {
	preview := mixedImportPreview()

	mcpOnly := filterImportPreviewByKind(preview, daemonlink.CapabilityImportKindMCP)
	if len(mcpOnly.MCP.Servers) != 2 || len(mcpOnly.MCP.Conflicts) != 1 || mcpOnly.MCP.SourcesScanned != 2 {
		t.Errorf("filtered MCP section = %+v, want both servers, the conflict and the scanned count", mcpOnly.MCP)
	}
	if len(mcpOnly.Skills.Skills) != 0 || len(mcpOnly.Skills.Conflicts) != 0 || len(mcpOnly.Skills.Skipped) != 0 ||
		mcpOnly.Skills.RootsScanned != 0 || mcpOnly.Skills.EntriesVisited != 0 || mcpOnly.Skills.Truncated {
		t.Errorf("filtered MCP preview kept skills: %+v", mcpOnly.Skills)
	}

	skillOnly := filterImportPreviewByKind(preview, daemonlink.CapabilityImportKindSkill)
	if len(skillOnly.Skills.Skills) != 2 || len(skillOnly.Skills.Conflicts) != 1 ||
		skillOnly.Skills.RootsScanned != 1 || skillOnly.Skills.EntriesVisited != 7 || !skillOnly.Skills.Truncated {
		t.Errorf("filtered skill section = %+v, want both skills, the conflict and the scan counts", skillOnly.Skills)
	}
	if len(skillOnly.MCP.Servers) != 0 || len(skillOnly.MCP.Conflicts) != 0 || skillOnly.MCP.SourcesScanned != 0 {
		t.Errorf("filtered skill preview kept MCP servers: %+v", skillOnly.MCP)
	}

	for _, kind := range []string{"", "unknown"} {
		whole := filterImportPreviewByKind(preview, kind)
		if len(whole.MCP.Servers) != 2 || len(whole.Skills.Skills) != 2 {
			t.Errorf("filterImportPreviewByKind(%q) = %+v, want the whole preview", kind, whole)
		}
	}
}

// TestReadyImportKeysForKindIsolatesTypes checks that the default ticked set
// of one kind holds that kind's ready candidates and nothing else.
func TestReadyImportKeysForKindIsolatesTypes(t *testing.T) {
	preview := mixedImportPreview()

	mcpKeys := readyImportKeysForKind(preview, daemonlink.CapabilityImportKindMCP)
	wantMCP := []string{capabilityImportKey(daemonlink.CapabilityImportKindMCP, "github", fakeHome+"/.claude.json")}
	if len(mcpKeys) != 1 || mcpKeys[0] != wantMCP[0] {
		t.Errorf("readyImportKeysForKind(mcp) = %q, want %q", mcpKeys, wantMCP)
	}

	skillKeys := readyImportKeysForKind(preview, daemonlink.CapabilityImportKindSkill)
	wantSkill := []string{capabilityImportKey(daemonlink.CapabilityImportKindSkill, "review", fakeHome+"/.claude/skills/review/SKILL.md")}
	if len(skillKeys) != 1 || skillKeys[0] != wantSkill[0] {
		t.Errorf("readyImportKeysForKind(skill) = %q, want %q", skillKeys, wantSkill)
	}

	all := readyImportKeysForKind(preview, "")
	if len(all) != 2 {
		t.Errorf("readyImportKeysForKind(empty) = %q, want both ready candidates", all)
	}
}

// TestImportSelectionsForKindIsolatesTypes checks that an apply of one kind
// carries that kind's ticked candidates alone, even when the shared ticked set
// holds every candidate of the preview.
func TestImportSelectionsForKindIsolatesTypes(t *testing.T) {
	preview := mixedImportPreview()
	selections := map[string]bool{}
	for _, key := range capabilityImportReadyKeys(preview) {
		selections[key] = true
	}
	// Tick the non-ready candidates too, so the filter has to drop them by kind
	// alone rather than by status.
	selections[capabilityImportKey(daemonlink.CapabilityImportKindMCP, "broken", fakeHome+"/.claude.json")] = true
	selections[capabilityImportKey(daemonlink.CapabilityImportKindSkill, "draft", fakeHome+"/.claude/skills/draft/SKILL.md")] = true

	mcpOut := importSelectionsForKind(preview, selections, daemonlink.CapabilityImportKindMCP)
	if len(mcpOut) != 2 {
		t.Fatalf("importSelectionsForKind(mcp) = %+v, want the two MCP servers", mcpOut)
	}
	for _, selection := range mcpOut {
		if selection.Kind != daemonlink.CapabilityImportKindMCP {
			t.Errorf("importSelectionsForKind(mcp) returned %+v, want MCP only", selection)
		}
		if selection.Source != fakeHome+"/.claude.json" {
			t.Errorf("importSelectionsForKind(mcp) source = %q, want the MCP config file", selection.Source)
		}
	}

	skillOut := importSelectionsForKind(preview, selections, daemonlink.CapabilityImportKindSkill)
	if len(skillOut) != 2 {
		t.Fatalf("importSelectionsForKind(skill) = %+v, want the two skills", skillOut)
	}
	for _, selection := range skillOut {
		if selection.Kind != daemonlink.CapabilityImportKindSkill {
			t.Errorf("importSelectionsForKind(skill) returned %+v, want skills only", selection)
		}
		if !strings.HasPrefix(selection.Source, fakeHome+"/.claude/skills/") {
			t.Errorf("importSelectionsForKind(skill) source = %q, want a SKILL.md under the skill folder", selection.Source)
		}
	}

	empty := importSelectionsForKind(preview, map[string]bool{}, daemonlink.CapabilityImportKindMCP)
	if len(empty) != 0 {
		t.Errorf("importSelectionsForKind(mcp) with nothing ticked = %+v, want none", empty)
	}
}

// TestImportPreviewSummaryForKind checks the summary each wizard step shows.
func TestImportPreviewSummaryForKind(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)

	preview := mixedImportPreview()
	cases := []struct {
		name string
		kind string
		want string
	}{
		{name: "mcp", kind: daemonlink.CapabilityImportKindMCP, want: "Found 2 MCP server(s), with 1 conflict(s)."},
		{name: "skill", kind: daemonlink.CapabilityImportKindSkill, want: "Found 2 skill(s), with 1 conflict(s)."},
		{name: "combined", kind: "", want: "Found 2 MCP server(s) and 2 skill(s), with 2 conflict(s)."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importPreviewSummaryForKind(model, preview, tc.kind); got != tc.want {
				t.Errorf("importPreviewSummaryForKind(%q) = %q, want %q", tc.kind, got, tc.want)
			}
		})
	}
}
