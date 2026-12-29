package capbroker

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// swarmSwarmSkills returns the two builtin swarm skills under test.
func swarmBuiltinSkills() []BuiltinSkill {
	return []BuiltinSkill{SwarmDecomposeSkill(), WaveMergeReviewSkill()}
}

// swarmRoleSession builds a session context for one run role.
func swarmRoleSession(role string) SessionContext {
	return SessionContext{DomainID: "work", ProjectID: "alpha", Actor: role, Role: role}
}

// TestSwarmBuiltinSkillsAreIndexedAndLoadable proves both swarm builtins are
// indexed for a lead, stay inside the index token budget, carry the builtin
// path and layer, and load the embedded body.
func TestSwarmBuiltinSkillsAreIndexedAndLoadable(t *testing.T) {
	t.Parallel()
	compiler := NewSkillCompiler(nil, WithBuiltinSkills(swarmBuiltinSkills()...))
	index := compiler.CompiledIndex(swarmRoleSession(protocol.RunRoleLead))
	if index.Tokens > IndexTokenBudget {
		t.Fatalf("index tokens = %d, want at most %d", index.Tokens, IndexTokenBudget)
	}
	if index.Truncated {
		t.Fatalf("index was truncated: %+v", index.Manifests)
	}
	for _, want := range []string{SwarmDecomposeSkillName, WaveMergeReviewSkillName} {
		manifest, found := findManifest(index, want)
		if !found {
			t.Fatalf("index %+v omitted the builtin %q", index.Manifests, want)
		}
		if manifest.Layer != protocol.KnowledgeLayerGlobal {
			t.Fatalf("%s layer = %q, want the global layer", want, manifest.Layer)
		}
		if manifest.Path != "builtin/"+want+".md" {
			t.Fatalf("%s path = %q, want the builtin path", want, manifest.Path)
		}
		if !manifest.LazyLoad || manifest.BodyTokens <= 0 {
			t.Fatalf("%s manifest = %+v, want a lazy loaded skill with a body size", want, manifest)
		}
		if err := manifest.Validate(); err != nil {
			t.Fatalf("%s manifest is invalid: %v", want, err)
		}
		body, err := compiler.LoadSkill(want, protocol.KnowledgeLayerGlobal)
		if err != nil {
			t.Fatalf("LoadSkill(%s): %v", want, err)
		}
		if strings.TrimSpace(body) == "" {
			t.Fatalf("LoadSkill(%s) returned an empty body", want)
		}
	}
}

// TestSwarmBuiltinSkillsTeachTheirMethod pins the sections each builtin must
// keep: the tools a lead actually calls and the rules that keep a wave from
// colliding or self-reviewing.
func TestSwarmBuiltinSkillsTeachTheirMethod(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		skill    BuiltinSkill
		keywords []string
	}{
		{
			name:  SwarmDecomposeSkillName,
			skill: SwarmDecomposeSkill(),
			keywords: []string{
				"Wave 0",
				"scopePaths",
				"disjoint",
				"hivework_work_ready(disjointBatch: true)",
				"Canary",
				"start_swarm_batch",
				"wait_tasks",
				"mode \"any\"",
				"mode \"all\"",
				"10 to 20",
				"acceptance command",
				"verify_run",
				"Granularity",
				"Too fine",
				"Too coarse",
			},
		},
		{
			name:  WaveMergeReviewSkillName,
			skill: WaveMergeReviewSkill(),
			keywords: []string{
				"worktree",
				"scopePaths",
				"diff",
				"Never review your own work",
				"read-only reviewer bee",
				"different model family",
				"requeue",
				"loop breaker",
				"rebase",
				"verify_run",
				"Close the wave",
				"no reviewer approved its own diff",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.keywords {
				if !strings.Contains(tc.skill.Content, want) {
					t.Errorf("%s body is missing %q", tc.name, want)
				}
			}
		})
	}
}

// TestSwarmBuiltinSkillsArePlainASCII proves every byte of both builtins,
// metadata included, is ASCII: no emoji and no non-English text may enter a
// builtin body.
func TestSwarmBuiltinSkillsArePlainASCII(t *testing.T) {
	t.Parallel()
	for _, skill := range swarmBuiltinSkills() {
		fields := map[string]string{
			"Name":        skill.Name,
			"Description": skill.Description,
			"Path":        skill.Path,
			"Content":     skill.Content,
		}
		for label, value := range fields {
			for i, r := range value {
				if r < utf8.RuneSelf {
					continue
				}
				t.Fatalf("%s %s holds the non-ASCII rune %q at byte %d, want plain ASCII only", skill.Name, label, r, i)
			}
			for i := 0; i < len(value); i++ {
				if value[i] >= utf8.RuneSelf {
					t.Fatalf("%s %s holds the non-ASCII byte %d at offset %d, want plain ASCII only", skill.Name, label, value[i], i)
				}
			}
		}
		for label, list := range map[string][]string{
			"Triggers":  skill.Triggers,
			"StackTags": skill.StackTags,
			"Roles":     skill.Roles,
		} {
			for _, item := range list {
				for _, r := range item {
					if r >= utf8.RuneSelf {
						t.Fatalf("%s %s holds the non-ASCII rune %q, want plain ASCII only", skill.Name, label, r)
					}
				}
			}
		}
	}
}

// TestSwarmBuiltinSkillsFilterByRole proves the builtins are role scoped: a
// lead sees both, a reviewer sees the review guide only, and worker and bot
// sessions see neither.
func TestSwarmBuiltinSkillsFilterByRole(t *testing.T) {
	t.Parallel()
	cases := []struct {
		role string
		want map[string]bool
	}{
		{
			role: protocol.RunRoleLead,
			want: map[string]bool{SwarmDecomposeSkillName: true, WaveMergeReviewSkillName: true},
		},
		{
			role: protocol.RunRoleReviewer,
			want: map[string]bool{SwarmDecomposeSkillName: false, WaveMergeReviewSkillName: true},
		},
		{
			role: protocol.RunRoleWorker,
			want: map[string]bool{SwarmDecomposeSkillName: false, WaveMergeReviewSkillName: false},
		},
		{
			role: protocol.RunRoleBot,
			want: map[string]bool{SwarmDecomposeSkillName: false, WaveMergeReviewSkillName: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			t.Parallel()
			compiler := NewSkillCompiler(nil, WithBuiltinSkills(swarmBuiltinSkills()...))
			index := compiler.CompiledIndex(swarmRoleSession(tc.role))
			for name, visible := range tc.want {
				manifest, found := findManifest(index, name)
				if found != visible {
					t.Fatalf("role %s sees %q = %v, want %v", tc.role, name, found, visible)
				}
				if found && !strings.Contains(strings.Join(manifest.Roles, ","), tc.role) {
					t.Fatalf("role %s sees %q with roles %+v, want the role listed", tc.role, name, manifest.Roles)
				}
			}
		})
	}
}

// TestSwarmBuiltinSkillsDeclareExpectedMetadata pins the name, layer, path and
// role of each builtin so a rename cannot silently drop a role.
func TestSwarmBuiltinSkillsDeclareExpectedMetadata(t *testing.T) {
	t.Parallel()
	decompose := SwarmDecomposeSkill()
	if decompose.Name != SwarmDecomposeSkillName {
		t.Fatalf("decompose name = %q, want %q", decompose.Name, SwarmDecomposeSkillName)
	}
	if strings.Join(decompose.Roles, ",") != protocol.RunRoleLead {
		t.Fatalf("decompose roles = %+v, want the lead only", decompose.Roles)
	}
	if len(decompose.Triggers) == 0 {
		t.Fatal("decompose skill declares no triggers")
	}
	review := WaveMergeReviewSkill()
	if review.Name != WaveMergeReviewSkillName {
		t.Fatalf("review name = %q, want %q", review.Name, WaveMergeReviewSkillName)
	}
	roles := strings.Join(review.Roles, ",")
	for _, role := range []string{protocol.RunRoleLead, protocol.RunRoleReviewer} {
		if !strings.Contains(roles, role) {
			t.Fatalf("review roles = %+v, want %s included", review.Roles, role)
		}
	}
	if len(review.Triggers) == 0 {
		t.Fatal("review skill declares no triggers")
	}
	for _, skill := range swarmBuiltinSkills() {
		if strings.TrimSpace(skill.Description) == "" {
			t.Fatalf("%s declares no description", skill.Name)
		}
		if skill.Layer != protocol.KnowledgeLayerGlobal {
			t.Fatalf("%s layer = %q, want the global layer", skill.Name, skill.Layer)
		}
	}
}
