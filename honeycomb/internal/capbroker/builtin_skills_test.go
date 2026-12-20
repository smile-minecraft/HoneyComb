package capbroker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// globalSkillSources indexes one global skill directory.
func globalSkillSources(root string) []SkillSource {
	return []SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}}
}

// builtinSkillSession is a bot session used to compile skill indexes.
func builtinSkillSession() SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "bot", Role: protocol.RunRoleBot}
}

// findManifest returns the indexed manifest with the given name.
func findManifest(index CompiledIndex, name string) (protocol.SkillManifest, bool) {
	for _, manifest := range index.Manifests {
		if manifest.Name == name {
			return manifest, true
		}
	}
	return protocol.SkillManifest{}, false
}

// TestBuiltinSkillsAreIndexedAndLoadable proves the builtin genui-authoring
// skill is indexed with the disk skills, stays inside the 499 token index
// budget, loads its embedded body and carries no emoji.
func TestBuiltinSkillsAreIndexedAndLoadable(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(DefaultBuiltinSkills()...))
	index := compiler.CompiledIndex(builtinSkillSession())
	if index.Tokens > IndexTokenBudget {
		t.Fatalf("index tokens = %d, want at most %d", index.Tokens, IndexTokenBudget)
	}
	manifest, found := findManifest(index, GenUIAuthoringSkillName)
	if !found {
		t.Fatalf("index %+v omitted the builtin %q", index.Manifests, GenUIAuthoringSkillName)
	}
	if manifest.Layer != protocol.KnowledgeLayerGlobal || manifest.Path != "builtin/"+GenUIAuthoringSkillName+".md" {
		t.Fatalf("builtin manifest = %+v, want the global builtin path", manifest)
	}
	if !manifest.LazyLoad || manifest.BodyTokens <= 0 {
		t.Fatalf("builtin manifest = %+v, want a lazy loaded skill with a body size", manifest)
	}
	workerIndex := compiler.CompiledIndex(SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "workbee", Role: protocol.RunRoleWorker})
	if _, found := findManifest(workerIndex, "go-testing"); !found {
		t.Fatalf("worker index %+v lost the go-testing disk skill next to the builtin", workerIndex.Manifests)
	}
	if _, found := findManifest(workerIndex, GenUIAuthoringSkillName); !found {
		t.Fatalf("worker index %+v omitted the builtin %q", workerIndex.Manifests, GenUIAuthoringSkillName)
	}

	body, err := compiler.LoadSkill(GenUIAuthoringSkillName, protocol.KnowledgeLayerGlobal)
	if err != nil {
		t.Fatalf("LoadSkill(%s): %v", GenUIAuthoringSkillName, err)
	}
	for _, want := range []string{
		"resolvedActions",
		"ttlSeconds",
		"approval",
		"Prefer patch over a full redraw",
		"baseRevision",
		"plain text",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("builtin body is missing %q", want)
		}
	}
	for _, r := range body {
		if r < utf8.RuneSelf {
			continue
		}
		t.Fatalf("builtin body contains the non-ASCII rune %q, want plain ASCII with no emoji", r)
	}
}

// TestBuiltinSkillsRespectEveryRoleBudget proves the builtin keeps the compiled
// index within the budget for every run role.
func TestBuiltinSkillsRespectEveryRoleBudget(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(DefaultBuiltinSkills()...))
	for _, role := range []string{
		protocol.RunRoleBot, protocol.RunRoleLead, protocol.RunRoleWorker, protocol.RunRoleReviewer,
	} {
		role := role
		t.Run("index_budget_for_"+role, func(t *testing.T) {
			index := compiler.CompiledIndex(SessionContext{DomainID: "work", ProjectID: "alpha", Actor: "actor-" + role, Role: role})
			if index.Tokens > IndexTokenBudget {
				t.Fatalf("role %s index tokens = %d, want at most %d", role, index.Tokens, IndexTokenBudget)
			}
			if _, found := findManifest(index, GenUIAuthoringSkillName); !found {
				t.Fatalf("role %s index omitted the builtin %q", role, GenUIAuthoringSkillName)
			}
		})
	}
}

// TestBuiltinSkillPriorityRanksBelowDisk proves a disk skill with the same name
// replaces the builtin even when the disk skill lives at a different layer.
func TestBuiltinSkillPriorityRanksBelowDisk(t *testing.T) {
	t.Parallel()
	const diskOverride = `---
name: genui-authoring
description: Disk override of the builtin GenUI authoring guide
triggers: [genui, ui]
roles: [bot, lead, worker, reviewer]
---

# Disk override

DISK OVERRIDE MARKER: render a whole tree every time.
`
	t.Run("global_disk_skill_wins", func(t *testing.T) {
		root := t.TempDir()
		writeFileAt(t, filepath.Join(root, "genui-authoring.md"), diskOverride)
		compiler := NewSkillCompiler(globalSkillSources(root), WithBuiltinSkills(DefaultBuiltinSkills()...))
		index := compiler.CompiledIndex(builtinSkillSession())
		manifest, found := findManifest(index, GenUIAuthoringSkillName)
		if !found {
			t.Fatal("the disk override was not indexed")
		}
		if manifest.Description != "Disk override of the builtin GenUI authoring guide" {
			t.Fatalf("manifest description = %q, want the disk description", manifest.Description)
		}
		body, err := compiler.LoadSkill(GenUIAuthoringSkillName, protocol.KnowledgeLayerGlobal)
		if err != nil {
			t.Fatalf("LoadSkill: %v", err)
		}
		if !strings.Contains(body, "DISK OVERRIDE MARKER") {
			t.Fatalf("loaded body = %q, want the disk body", body)
		}
	})

	t.Run("project_disk_skill_wins_over_global_builtin", func(t *testing.T) {
		projectRoot := t.TempDir()
		writeFileAt(t, filepath.Join(projectRoot, "genui-authoring.md"), diskOverride)
		sources := []SkillSource{
			{Root: newSkillFixture(t), Layer: protocol.KnowledgeLayerGlobal},
			{Root: projectRoot, Layer: protocol.KnowledgeLayerProject},
		}
		compiler := NewSkillCompiler(sources, WithBuiltinSkills(DefaultBuiltinSkills()...))
		index := compiler.CompiledIndex(builtinSkillSession())
		if manifest, found := findManifest(index, GenUIAuthoringSkillName); !found || manifest.Layer != protocol.KnowledgeLayerProject {
			t.Fatalf("manifest = %+v (found %v), want the project disk skill only", manifest, found)
		}
		body, err := compiler.LoadSkill(GenUIAuthoringSkillName, "")
		if err != nil {
			t.Fatalf("LoadSkill: %v", err)
		}
		if !strings.Contains(body, "DISK OVERRIDE MARKER") {
			t.Fatalf("loaded body = %q, want the project disk body", body)
		}
	})
}

// TestInvalidBuiltinSkillIsSkipped proves one malformed builtin never empties
// the catalog: the valid builtin next to it is still indexed and loadable.
func TestInvalidBuiltinSkillIsSkipped(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(
		BuiltinSkill{Name: "bad name!", Content: "broken"},
		BuiltinSkill{Name: "empty-body", Content: "   "},
		GenUIAuthoringSkill(),
	))
	index := compiler.CompiledIndex(builtinSkillSession())
	if _, found := findManifest(index, GenUIAuthoringSkillName); !found {
		t.Fatalf("index %+v omitted the valid builtin next to invalid ones", index.Manifests)
	}
	for _, name := range []string{"bad name!", "empty-body"} {
		if _, err := compiler.LoadSkill(name, protocol.KnowledgeLayerGlobal); err == nil {
			t.Fatalf("LoadSkill(%q) succeeded, want the invalid builtin skipped", name)
		}
	}
}

// TestBuiltinSkillDefaultsToGlobalLayer proves a builtin without a layer lands
// in the global layer and a builtin path defaults under builtin/.
func TestBuiltinSkillDefaultsToGlobalLayer(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(nil, WithBuiltinSkills(BuiltinSkill{
		Name:        "minimal-builtin",
		Description: "A minimal builtin skill",
		Content:     "# Minimal\n\nBody text.\n",
	}))
	index := compiler.CompiledIndex(builtinSkillSession())
	manifest, found := findManifest(index, "minimal-builtin")
	if !found {
		t.Fatalf("index %+v omitted the minimal builtin", index.Manifests)
	}
	if manifest.Layer != protocol.KnowledgeLayerGlobal || manifest.Path != "builtin/minimal-builtin.md" {
		t.Fatalf("manifest = %+v, want the global builtin defaults", manifest)
	}
	body, err := compiler.LoadSkill("minimal-builtin", "")
	if err != nil {
		t.Fatalf("LoadSkill: %v", err)
	}
	if !strings.Contains(body, "Body text.") {
		t.Fatalf("body = %q, want the inline content", body)
	}
}

// TestVirtualMCPLoadsBuiltinSkill proves honeycomb_skill_load serves the
// embedded builtin body through the firewall.
func TestVirtualMCPLoadsBuiltinSkill(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(DefaultBuiltinSkills()...))
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, compiler); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	sess, err := registry.Issue(builtinSkillSession())
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	result, err := fw.CallTool(context.Background(), sess, "honeycomb_skill_load", map[string]any{
		"name": GenUIAuthoringSkillName,
	})
	if err != nil {
		t.Fatalf("honeycomb_skill_load: %v", err)
	}
	if result.IsError {
		t.Fatalf("honeycomb_skill_load result = %+v, want the builtin body", result)
	}
	loaded := result.Content[0].Text
	if !strings.Contains(loaded, "# GenUI authoring") {
		t.Fatalf("loaded skill = %q, want the builtin body", loaded)
	}
}
