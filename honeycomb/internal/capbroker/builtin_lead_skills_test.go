package capbroker

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// leadBuiltinSkillCase is one builtin skill under test together with the
// expectations that are specific to its content.
type leadBuiltinSkillCase struct {
	name             string
	spec             BuiltinSkill
	wantRoles        []string
	mustHaveTriggers []string
	mustNotHaveRoles []string
	mustContain      []string
	minTokens        int64
	maxTokens        int64
}

// leadBuiltinSkillCases lists the two builtin skills this file guards.
func leadBuiltinSkillCases() []leadBuiltinSkillCase {
	return []leadBuiltinSkillCase{
		{
			name:             LeadProtocolSkillName,
			spec:             LeadProtocolSkill(),
			wantRoles:        []string{protocol.RunRoleLead},
			mustHaveTriggers: []string{"lead", "dispatch", "handoff"},
			mustNotHaveRoles: []string{protocol.RunRoleBot, protocol.RunRoleWorker, protocol.RunRoleReviewer},
			mustContain: []string{
				"acceptance criteria",
				"HiveWork",
				"WorkBee",
				"diff",
				"verification",
				"handoff",
				"pitfall",
			},
			minTokens: 200,
			maxTokens: 3000,
		},
		{
			name:             BugfixReproSkillName,
			spec:             BugfixReproSkill(),
			wantRoles:        []string{protocol.RunRoleLead, protocol.RunRoleWorker, protocol.RunRoleReviewer},
			mustHaveTriggers: []string{"bugfix", "repro", "regression"},
			mustNotHaveRoles: []string{protocol.RunRoleBot},
			mustContain: []string{
				"failing test",
				"root cause",
				"Fix minimally",
				"regression guard",
				"evidence",
			},
			minTokens: 200,
			maxTokens: 3000,
		},
	}
}

// assertPureASCII fails when value carries any byte at or above 0x80, which
// rejects every non-ASCII rune and every emoji.
func assertPureASCII(t *testing.T, label, value string) {
	t.Helper()
	if !utf8.ValidString(value) {
		t.Fatalf("%s is not valid UTF-8", label)
	}
	for i := 0; i < len(value); i++ {
		if value[i] >= utf8.RuneSelf {
			t.Fatalf("%s byte %d = %d, want plain ASCII with no emoji", label, i, value[i])
		}
	}
	if strings.Contains(value, "	") {
		t.Fatalf("%s contains a tab, want spaces only", label)
	}
}

// assertContainsAll fails when text is missing one of the required markers.
func assertContainsAll(t *testing.T, label, text string, markers []string) {
	t.Helper()
	for _, marker := range markers {
		if !strings.Contains(text, marker) {
			t.Fatalf("%s is missing %q", label, marker)
		}
	}
}

// TestLeadBuiltinSkillsCompileToValidManifests proves both builtin skills pass
// the same manifest validation a disk skill passes, carry a lazy loaded plain
// ASCII body and size it with the compiler estimator.
func TestLeadBuiltinSkillsCompileToValidManifests(t *testing.T) {
	t.Parallel()
	for _, tc := range leadBuiltinSkillCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			compiled, ok := compileBuiltinSkill(tc.spec, EstimateTokens)
			if !ok {
				t.Fatalf("compileBuiltinSkill(%q) failed, want a valid builtin", tc.name)
			}
			manifest := compiled.manifest
			if err := manifest.Validate(); err != nil {
				t.Fatalf("manifest.Validate() = %v, want nil", err)
			}
			if manifest.Name != tc.name {
				t.Fatalf("manifest name = %q, want %q", manifest.Name, tc.name)
			}
			if manifest.Layer != protocol.KnowledgeLayerGlobal {
				t.Fatalf("manifest layer = %q, want %q", manifest.Layer, protocol.KnowledgeLayerGlobal)
			}
			if want := "builtin/" + tc.name + ".md"; manifest.Path != want {
				t.Fatalf("manifest path = %q, want %q", manifest.Path, want)
			}
			if !manifest.LazyLoad {
				t.Fatal("manifest lazyLoad = false, want true: the body loads on demand")
			}
			if !compiled.builtin || compiled.inline == "" {
				t.Fatal("compiled builtin lost its inline body")
			}
			if want := EstimateTokens(tc.spec.Content); manifest.BodyTokens != want {
				t.Fatalf("manifest bodyTokens = %d, want the estimate %d", manifest.BodyTokens, want)
			}
			if manifest.BodyTokens < tc.minTokens || manifest.BodyTokens > tc.maxTokens {
				t.Fatalf("manifest bodyTokens = %d, want between %d and %d", manifest.BodyTokens, tc.minTokens, tc.maxTokens)
			}
			if len(tc.spec.Content) > maxSkillFileBytes {
				t.Fatalf("content bytes = %d, want at most %d", len(tc.spec.Content), maxSkillFileBytes)
			}
			if strings.TrimSpace(tc.spec.Content) == "" {
				t.Fatal("content is empty, want the skill body")
			}
			if strings.TrimSpace(tc.spec.Description) == "" {
				t.Fatal("description is empty, want a one line catalog summary")
			}
		})
	}
}

// TestLeadBuiltinSkillsArePlainASCII proves the metadata, the triggers and the
// body of both builtins stay pure ASCII with no emoji anywhere.
func TestLeadBuiltinSkillsArePlainASCII(t *testing.T) {
	t.Parallel()
	for _, tc := range leadBuiltinSkillCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := tc.spec
			assertPureASCII(t, "name", spec.Name)
			assertPureASCII(t, "description", spec.Description)
			assertPureASCII(t, "path", spec.Path)
			assertPureASCII(t, "layer", string(spec.Layer))
			assertPureASCII(t, "content", spec.Content)
			for _, tag := range spec.StackTags {
				assertPureASCII(t, "stack tag", tag)
			}
			for i, trigger := range spec.Triggers {
				assertPureASCII(t, "trigger", trigger)
				if strings.TrimSpace(trigger) == "" || strings.ToLower(trigger) != trigger {
					t.Fatalf("trigger %d = %q, want a lowercase non empty token", i, trigger)
				}
			}
			for i, role := range spec.Roles {
				assertPureASCII(t, "role", role)
				if !protocol.IsValidRunRole(role) {
					t.Fatalf("role %d = %q, want an accepted run role", i, role)
				}
			}
			assertContainsAll(t, "body", spec.Content, tc.mustContain)
			if !strings.HasPrefix(spec.Content, "# ") {
				t.Fatal("body does not start with a markdown heading")
			}
		})
	}
}

// TestLeadBuiltinSkillsDeclareRolesAndTriggers proves each skill is bound to the
// run roles that should see it and carries the trigger words that rank it.
func TestLeadBuiltinSkillsDeclareRolesAndTriggers(t *testing.T) {
	t.Parallel()
	for _, tc := range leadBuiltinSkillCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := tc.spec
			if len(spec.Roles) != len(tc.wantRoles) {
				t.Fatalf("roles = %v, want %v", spec.Roles, tc.wantRoles)
			}
			for i, role := range tc.wantRoles {
				if spec.Roles[i] != role {
					t.Fatalf("roles = %v, want %v", spec.Roles, tc.wantRoles)
				}
			}
			for _, role := range tc.mustNotHaveRoles {
				if skillMatchesRole(skillManifestForTest(t, spec), role) {
					t.Fatalf("skill %q matches role %q, want it hidden from that role", tc.name, role)
				}
			}
			seen := map[string]bool{}
			for _, trigger := range spec.Triggers {
				if seen[trigger] {
					t.Fatalf("trigger %q is listed twice", trigger)
				}
				seen[trigger] = true
			}
			for _, want := range tc.mustHaveTriggers {
				if !seen[want] {
					t.Fatalf("triggers %v omit %q", spec.Triggers, want)
				}
			}
		})
	}
}

// skillManifestForTest compiles a builtin spec into the manifest the index
// would show for it.
func skillManifestForTest(t *testing.T, spec BuiltinSkill) protocol.SkillManifest {
	t.Helper()
	compiled, ok := compileBuiltinSkill(spec, EstimateTokens)
	if !ok {
		t.Fatalf("compileBuiltinSkill(%q) failed, want a valid builtin", spec.Name)
	}
	return compiled.manifest
}

// TestLeadBuiltinSkillsIndexByRole proves the lead index ranks the lead protocol
// first, the worker index still sees the bugfix guide, the lead only protocol
// stays out of the worker catalog, and every role stays inside the index budget.
func TestLeadBuiltinSkillsIndexByRole(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(nil, WithBuiltinSkills(
		GenUIAuthoringSkill(), LeadProtocolSkill(), BugfixReproSkill(),
	))
	for _, role := range []string{
		protocol.RunRoleBot, protocol.RunRoleLead, protocol.RunRoleWorker, protocol.RunRoleReviewer,
	} {
		role := role
		t.Run("index_budget_for_"+role, func(t *testing.T) {
			t.Parallel()
			index := compiler.CompiledIndex(SessionContext{
				DomainID: "work", ProjectID: "alpha", Actor: "actor-" + role, Role: role,
			})
			if index.Tokens > IndexTokenBudget {
				t.Fatalf("role %s index tokens = %d, want at most %d", role, index.Tokens, IndexTokenBudget)
			}
			if _, found := findManifest(index, GenUIAuthoringSkillName); !found {
				t.Fatalf("role %s index %+v lost the GenUI builtin", role, index.Manifests)
			}
		})
	}

	t.Run("lead_index", func(t *testing.T) {
		t.Parallel()
		index := compiler.CompiledIndex(SessionContext{
			DomainID: "work", ProjectID: "alpha", Actor: "lead-1", Role: protocol.RunRoleLead,
		})
		for _, name := range []string{LeadProtocolSkillName, BugfixReproSkillName} {
			manifest, found := findManifest(index, name)
			if !found {
				t.Fatalf("lead index %+v omitted the builtin %q", index.Manifests, name)
			}
			if manifest.Layer != protocol.KnowledgeLayerGlobal || manifest.Path != "builtin/"+name+".md" {
				t.Fatalf("manifest = %+v, want the global builtin path", manifest)
			}
			if !manifest.LazyLoad || manifest.BodyTokens <= 0 {
				t.Fatalf("manifest = %+v, want a lazy loaded skill with a body size", manifest)
			}
		}
		if index.Manifests[0].Name != LeadProtocolSkillName {
			t.Fatalf("lead index starts with %q, want the lead protocol first", index.Manifests[0].Name)
		}
	})

	t.Run("worker_index", func(t *testing.T) {
		t.Parallel()
		index := compiler.CompiledIndex(SessionContext{
			DomainID: "work", ProjectID: "alpha", Actor: "workbee-1", Role: protocol.RunRoleWorker,
		})
		if _, found := findManifest(index, BugfixReproSkillName); !found {
			t.Fatalf("worker index %+v omitted the builtin %q", index.Manifests, BugfixReproSkillName)
		}
		if _, found := findManifest(index, LeadProtocolSkillName); found {
			t.Fatalf("worker index %+v carries the lead only protocol", index.Manifests)
		}
	})

	t.Run("reviewer_index", func(t *testing.T) {
		t.Parallel()
		index := compiler.CompiledIndex(SessionContext{
			DomainID: "work", ProjectID: "alpha", Actor: "reviewer-1", Role: protocol.RunRoleReviewer,
		})
		if _, found := findManifest(index, BugfixReproSkillName); !found {
			t.Fatalf("reviewer index %+v omitted the builtin %q", index.Manifests, BugfixReproSkillName)
		}
	})
}

// TestLeadBuiltinSkillsLoadBody proves the on demand load path serves both
// builtin bodies and that a disk skill of the same name still wins.
func TestLeadBuiltinSkillsLoadBody(t *testing.T) {
	t.Parallel()
	t.Run("builtin_bodies", func(t *testing.T) {
		t.Parallel()
		compiler := NewSkillCompiler(nil, WithBuiltinSkills(LeadProtocolSkill(), BugfixReproSkill()))
		for _, tc := range leadBuiltinSkillCases() {
			body, err := compiler.LoadSkill(tc.name, protocol.KnowledgeLayerGlobal)
			if err != nil {
				t.Fatalf("LoadSkill(%s): %v", tc.name, err)
			}
			if body != tc.spec.Content {
				t.Fatalf("LoadSkill(%s) returned %d bytes, want the builtin body", tc.name, len(tc.spec.Content))
			}
			assertPureASCII(t, "loaded body", body)
			assertContainsAll(t, "loaded body", body, tc.mustContain)
			if _, err := compiler.LoadSkill(tc.name, ""); err != nil {
				t.Fatalf("LoadSkill(%s) with no layer: %v", tc.name, err)
			}
		}
	})

	t.Run("disk_override_wins", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFileAt(t, filepath.Join(root, BugfixReproSkillName+".md"), `---
name: honeycomb-bugfix-repro
description: Disk override of the builtin bugfix guide
triggers: [bugfix]
roles: [worker]
---

# Disk override

DISK OVERRIDE MARKER: ship the fix without a failing test.
`)
		compiler := NewSkillCompiler(globalSkillSources(root), WithBuiltinSkills(BugfixReproSkill()))
		body, err := compiler.LoadSkill(BugfixReproSkillName, protocol.KnowledgeLayerGlobal)
		if err != nil {
			t.Fatalf("LoadSkill(%s): %v", BugfixReproSkillName, err)
		}
		if !strings.Contains(body, "DISK OVERRIDE MARKER") {
			t.Fatalf("loaded body = %q, want the disk override", body)
		}
	})
}
