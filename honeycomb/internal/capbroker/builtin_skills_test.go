package capbroker

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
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

// defaultBuiltinSkillNames lists the five system builtin skills the broker
// indexes by default.
func defaultBuiltinSkillNames() []string {
	return []string{
		GenUIAuthoringSkillName,
		LeadProtocolSkillName,
		SwarmDecomposeSkillName,
		WaveMergeReviewSkillName,
		BugfixReproSkillName,
	}
}

// exposedToolNames collects the names of a listed tool surface.
func exposedToolNames(tools []ExposedTool) map[string]bool {
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		names[tool.Name] = true
	}
	return names
}

// TestDefaultBuiltinSkillsCoverTheWholeSet proves DefaultBuiltinSkills returns
// all five system builtin skills.
func TestDefaultBuiltinSkillsCoverTheWholeSet(t *testing.T) {
	t.Parallel()
	skills := DefaultBuiltinSkills()
	want := defaultBuiltinSkillNames()
	if len(skills) != len(want) {
		t.Fatalf("DefaultBuiltinSkills() returned %d skills, want %d", len(skills), len(want))
	}
	got := make(map[string]bool, len(skills))
	for _, skill := range skills {
		got[skill.Name] = true
	}
	for _, name := range want {
		if !got[name] {
			t.Errorf("DefaultBuiltinSkills() omitted %q", name)
		}
	}
}

// TestBuiltinSkillIndexFitsBudgetForEveryRole proves every role keeps its
// compiled index inside IndexTokenBudget with all five builtins registered, and
// that each role sees exactly the builtins whose role list names it.
func TestBuiltinSkillIndexFitsBudgetForEveryRole(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(globalSkillSources(newSkillFixture(t)), WithBuiltinSkills(DefaultBuiltinSkills()...))
	cases := []struct {
		role string
		want []string
	}{
		{protocol.RunRoleBot, []string{GenUIAuthoringSkillName}},
		{protocol.RunRoleLead, defaultBuiltinSkillNames()},
		{protocol.RunRoleWorker, []string{GenUIAuthoringSkillName, BugfixReproSkillName}},
		{protocol.RunRoleReviewer, []string{GenUIAuthoringSkillName, BugfixReproSkillName, WaveMergeReviewSkillName}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run("index_for_"+tc.role, func(t *testing.T) {
			index := compiler.CompiledIndex(SessionContext{
				DomainID:  "work",
				ProjectID: "alpha",
				Actor:     "actor-" + tc.role,
				Role:      tc.role,
			})
			if index.Tokens > IndexTokenBudget {
				t.Fatalf("role %s index tokens = %d, want at most %d", tc.role, index.Tokens, IndexTokenBudget)
			}
			if index.Truncated {
				t.Fatalf("role %s index was truncated at %d tokens", tc.role, index.Tokens)
			}
			for _, name := range defaultBuiltinSkillNames() {
				want := false
				for _, allowed := range tc.want {
					if allowed == name {
						want = true
					}
				}
				if _, found := findManifest(index, name); found != want {
					t.Errorf("role %s index has %q = %v, want %v", tc.role, name, found, want)
				}
			}
		})
	}
}

// TestBuiltinSkillBodiesLoadOnDemand proves every builtin stays one index line
// and hands out its body only through LoadSkill.
func TestBuiltinSkillBodiesLoadOnDemand(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(nil, WithBuiltinSkills(DefaultBuiltinSkills()...))
	index := compiler.CompiledIndex(SessionContext{
		DomainID:  "work",
		ProjectID: "alpha",
		Actor:     "lead-1",
		Role:      protocol.RunRoleLead,
	})
	for _, name := range defaultBuiltinSkillNames() {
		manifest, found := findManifest(index, name)
		if !found {
			t.Fatalf("lead index %+v omitted %q", index.Manifests, name)
		}
		if !manifest.LazyLoad || manifest.BodyTokens <= 0 {
			t.Fatalf("manifest %+v, want a lazy loaded builtin with a body size", manifest)
		}
		body, err := compiler.LoadSkill(name, protocol.KnowledgeLayerGlobal)
		if err != nil {
			t.Fatalf("LoadSkill(%s): %v", name, err)
		}
		if !strings.HasPrefix(body, "# ") {
			t.Fatalf("body of %q does not start with a markdown heading", name)
		}
		if EstimateTokens(body) <= EstimateTokens(renderSkillLine(manifest)) {
			t.Errorf("body of %q is not larger than its index line", name)
		}
		for _, r := range body {
			if r < utf8.RuneSelf {
				continue
			}
			t.Fatalf("body of %q contains the non-ASCII rune %q, want plain ASCII with no emoji", name, r)
		}
	}
}

// TestDiskSkillOverridesEveryBuiltin proves a disk skill with the same name
// replaces any of the five builtins, not only the GenUI guide.
func TestDiskSkillOverridesEveryBuiltin(t *testing.T) {
	t.Parallel()
	for _, name := range defaultBuiltinSkillNames() {
		name := name
		t.Run("disk_wins_for_"+name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			description := "Disk override of the builtin " + name
			disk := "---\n" +
				"name: " + name + "\n" +
				"description: " + description + "\n" +
				"triggers: [override]\n" +
				"roles: [bot, lead, worker, reviewer]\n" +
				"---\n\n# Disk override\n\nDISK OVERRIDE MARKER.\n"
			writeFileAt(t, filepath.Join(root, name+".md"), disk)
			compiler := NewSkillCompiler(globalSkillSources(root), WithBuiltinSkills(DefaultBuiltinSkills()...))
			index := compiler.CompiledIndex(builtinSkillSession())
			manifest, found := findManifest(index, name)
			if !found {
				t.Fatalf("index %+v omitted %q", index.Manifests, name)
			}
			if manifest.Description != description {
				t.Fatalf("manifest description = %q, want the disk description", manifest.Description)
			}
			body, err := compiler.LoadSkill(name, protocol.KnowledgeLayerGlobal)
			if err != nil {
				t.Fatalf("LoadSkill(%s): %v", name, err)
			}
			if !strings.Contains(body, "DISK OVERRIDE MARKER") {
				t.Fatalf("loaded body = %q, want the disk body", body)
			}
		})
	}
}

// hiveWorkWriteTools lists every hivework_* tool that writes state and must
// therefore stay invisible and uncallable for a read-only role.
func hiveWorkWriteTools() []string {
	return []string{
		HiveWorkToolWorkCreate,
		HiveWorkToolWorkUpdate,
		HiveWorkToolWorkComplete,
		HiveWorkToolEvidenceAdd,
		HiveWorkToolRulingRecord,
		HiveWorkToolSignalNote,
		HiveWorkToolHandoffWrite,
	}
}

// TestVirtualMCPHiveWorkWiresRealEngine proves WithVirtualMCPHiveWork installs
// the whole hivework_* surface on the firewall and serves it from a real
// engine: a Lead creates work and polls the disjoint batch through CallTool,
// while a bot and a reviewer neither see nor call any write tool.
func TestVirtualMCPHiveWorkWiresRealEngine(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, nil, WithVirtualMCPHiveWork(fixture.engine)); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	lead, err := registry.Issue(fixture.lead("proj-alpha"))
	if err != nil {
		t.Fatalf("Issue(lead): %v", err)
	}

	leadTools, err := fw.ListTools(fixture.ctx, lead)
	if err != nil {
		t.Fatalf("ListTools(lead): %v", err)
	}
	leadListed := exposedToolNames(leadTools)
	for _, want := range []string{
		HiveWorkToolWorkCreate,
		HiveWorkToolWorkReady,
		HiveWorkToolWorkGet,
		HiveWorkToolWorkList,
		HiveWorkToolWorkUpdate,
		HiveWorkToolWorkComplete,
		HiveWorkToolKnowledgeSearch,
		HiveWorkToolEvidenceAdd,
		HiveWorkToolRulingRecord,
		HiveWorkToolSignalNote,
		HiveWorkToolHandoffWrite,
	} {
		if !leadListed[want] {
			t.Errorf("the lead surface omitted %q", want)
		}
	}
	for _, tool := range leadTools {
		if tool.Name != HiveWorkToolWorkReady {
			continue
		}
		if !strings.Contains(string(tool.InputSchema), "disjointBatch") {
			t.Errorf("hivework_work_ready schema = %s, want the disjointBatch switch", tool.InputSchema)
		}
	}

	created, err := fw.CallTool(fixture.ctx, lead, HiveWorkToolWorkCreate, map[string]any{
		"kind":       "task",
		"workType":   "feature",
		"title":      "wire the hivework adapter",
		"objective":  "serve the hivework tools from a real engine",
		"scopePaths": []string{"honeycomb/internal/capbroker/**"},
		"acceptance": []string{"the lead plans work through the firewall"},
		"risk":       "medium",
	})
	if err != nil {
		t.Fatalf("CallTool(hivework_work_create): %v", err)
	}
	var work engine.Work
	decodeHiveWorkResult(t, created, &work)
	if work.WorkID == "" || work.ProjectID != "proj-alpha" {
		t.Fatalf("created work = %+v, want a work item in the session project", work)
	}

	polled, err := fw.CallTool(fixture.ctx, lead, HiveWorkToolWorkReady, map[string]any{
		"disjointBatch":      true,
		"excludeConflicting": true,
	})
	if err != nil {
		t.Fatalf("CallTool(hivework_work_ready): %v", err)
	}
	var ready engine.ReadyResult
	decodeHiveWorkResult(t, polled, &ready)
	if len(ready.Ready) != 1 || ready.Ready[0].WorkID != work.WorkID {
		t.Fatalf("ready work = %+v, want the work item just created", ready.Ready)
	}
	if len(ready.Batch) != 1 || ready.Batch[0].WorkID != work.WorkID {
		t.Fatalf("disjoint batch = %+v, want the work item just created", ready.Batch)
	}

	for _, role := range []string{protocol.RunRoleBot, protocol.RunRoleReviewer} {
		sess, err := registry.Issue(fixture.session(role, "proj-alpha", role+"-1", ""))
		if err != nil {
			t.Fatalf("Issue(%s): %v", role, err)
		}
		listed, err := fw.ListTools(fixture.ctx, sess)
		if err != nil {
			t.Fatalf("ListTools(%s): %v", role, err)
		}
		names := exposedToolNames(listed)
		if !names[HiveWorkToolWorkGet] || !names[HiveWorkToolWorkReady] {
			t.Errorf("%s surface omitted the read tools", role)
		}
		for _, writeTool := range hiveWorkWriteTools() {
			if names[writeTool] {
				t.Errorf("%s surface exposed the write tool %q", role, writeTool)
			}
			var policyErr *PolicyError
			if _, err := fw.CallTool(fixture.ctx, sess, writeTool, map[string]any{"title": "read only"}); !errors.As(err, &policyErr) {
				t.Errorf("%s %s error = %v, want a *PolicyError", role, writeTool, err)
			}
		}
	}
}

// TestVirtualMCPHiveWorkWithoutEngineFailsClosed proves the endpoint can
// register the surface before its database is open and that every hivework_*
// call then fails closed instead of panicking.
func TestVirtualMCPHiveWorkWithoutEngineFailsClosed(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	if _, err := NewVirtualMCP(fw, nil, WithVirtualMCPHiveWork(nil)); err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	sess, err := registry.Issue(SessionContext{
		DomainID:  "work",
		ProjectID: "alpha",
		Actor:     "lead-1",
		Role:      protocol.RunRoleLead,
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	tools, err := fw.ListTools(context.Background(), sess)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if !exposedToolNames(tools)[HiveWorkToolWorkCreate] {
		t.Error("the lead surface omitted hivework_work_create")
	}
	if _, err := fw.CallTool(context.Background(), sess, HiveWorkToolWorkCreate, map[string]any{"title": "no engine"}); !errors.Is(err, ErrHiveWorkEngineMissing) {
		t.Fatalf("hivework_work_create error = %v, want ErrHiveWorkEngineMissing", err)
	}
}

// TestFirewallWithHiveWorkEngineServesAdapter proves a firewall that opts in
// with WithHiveWorkEngine serves the adapter surface without a virtual MCP
// endpoint in front of it.
func TestFirewallWithHiveWorkEngineServesAdapter(t *testing.T) {
	t.Parallel()
	fixture := newHiveWorkFixture(t)
	fw, err := NewFirewall(nil, WithSessionRegistry(NewSessionRegistry()), WithHiveWorkEngine(fixture.engine))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	lead, err := fw.IssueSession(fixture.lead("proj-alpha"))
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	result, err := fw.CallTool(fixture.ctx, lead, HiveWorkToolWorkList, map[string]any{})
	if err != nil {
		t.Fatalf("CallTool(hivework_work_list): %v", err)
	}
	if result.IsError {
		t.Fatalf("hivework_work_list result = %+v, want the project work list", result)
	}
}
