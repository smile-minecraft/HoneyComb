package capbroker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const goTestingSkill = `---
name: go-testing
description: Write table driven Go tests with race detection
triggers: [test, go test, race]
stack_tags: [go, testing]
roles: [worker, reviewer]
---

# Table driven tests

Always use t.TempDir() and never touch the network.
`

const reviewChecklistSkill = `---
name: review-checklist
description: Review checklist for incoming pull requests
triggers:
  - review
  - pull request
stack_tags: [review]
roles: [reviewer]
---

# Review checklist

Check for secret leakage before approving.
`

// writeFileAt creates a file and its parents.
func writeFileAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// newSkillFixture builds a small global skill directory for tests.
func newSkillFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "go-testing", "SKILL.md"), goTestingSkill)
	writeFileAt(t, filepath.Join(root, "review-checklist.md"), reviewChecklistSkill)
	return root
}

func TestParseSkillMarkdown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		content     string
		wantName    string
		wantDesc    string
		wantTrigger int
		wantTags    int
		wantRoles   int
		wantBody    string
		wantErr     bool
	}{
		{
			name:        "inline lists",
			content:     goTestingSkill,
			wantName:    "go-testing",
			wantDesc:    "Write table driven Go tests with race detection",
			wantTrigger: 3,
			wantTags:    2,
			wantRoles:   2,
			wantBody:    "# Table driven tests",
		},
		{
			name:        "block lists and comments",
			content:     reviewChecklistSkill,
			wantName:    "review-checklist",
			wantDesc:    "Review checklist for incoming pull requests",
			wantTrigger: 2,
			wantTags:    1,
			wantRoles:   1,
			wantBody:    "# Review checklist",
		},
		{
			name: "quoted values and unknown keys ignored",
			content: "---\n" +
				"name: \"quoted-skill\"\n" +
				"description: 'single quoted description'\n" +
				"owner: platform-team\n" +
				"triggers: [\"one\", two]   # trailing comment\n" +
				"---\nbody text\n",
			wantName:    "quoted-skill",
			wantDesc:    "single quoted description",
			wantTrigger: 2,
			wantBody:    "body text",
		},
		{
			name:     "no frontmatter",
			content:  "# plain markdown\nno frontmatter here\n",
			wantBody: "# plain markdown",
		},
		{
			name:    "unterminated frontmatter",
			content: "---\nname: broken\nbody without a fence\n",
			wantErr: true,
		},
		{
			name:    "frontmatter line without colon",
			content: "---\nnot a key value line\n---\nbody\n",
			wantErr: true,
		},
		{
			name:     "empty frontmatter",
			content:  "---\n---\nbody only\n",
			wantBody: "body only",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			front, body, err := parseSkillMarkdown(tc.content)
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseSkillMarkdown = nil error, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSkillMarkdown: %v", err)
			}
			if front.Name != tc.wantName {
				t.Errorf("name = %q, want %q", front.Name, tc.wantName)
			}
			if front.Description != tc.wantDesc {
				t.Errorf("description = %q, want %q", front.Description, tc.wantDesc)
			}
			if len(front.Triggers) != tc.wantTrigger {
				t.Errorf("triggers = %v, want %d entries", front.Triggers, tc.wantTrigger)
			}
			if len(front.StackTags) != tc.wantTags {
				t.Errorf("stack tags = %v, want %d entries", front.StackTags, tc.wantTags)
			}
			if len(front.Roles) != tc.wantRoles {
				t.Errorf("roles = %v, want %d entries", front.Roles, tc.wantRoles)
			}
			if tc.wantBody != "" && !strings.Contains(body, tc.wantBody) {
				t.Errorf("body = %q, want it to contain %q", body, tc.wantBody)
			}
		})
	}
}

func TestSkillCompilerScansMultipleLayers(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	globalRoot := filepath.Join(base, "skills")
	domainRoot := filepath.Join(base, "domains", "work", "skills")
	projectRoot := filepath.Join(base, "projects", "alpha", "skills")
	writeFileAt(t, filepath.Join(globalRoot, "go-testing", "SKILL.md"), goTestingSkill)
	writeFileAt(t, filepath.Join(domainRoot, "domain-rules.md"), "---\nname: domain-rules\ndescription: Work domain conventions\nroles: [worker]\n---\nbody\n")
	writeFileAt(t, filepath.Join(projectRoot, "alpha-notes.md"), "---\nname: alpha-notes\ndescription: Alpha project notes\n---\nbody\n")
	writeFileAt(t, filepath.Join(projectRoot, "ignored.txt"), "not a skill")

	compiler := NewSkillCompiler([]SkillSource{
		{Root: globalRoot, Layer: protocol.KnowledgeLayerGlobal},
		{Root: domainRoot, Layer: protocol.KnowledgeLayerDomain},
		{Root: projectRoot, Layer: protocol.KnowledgeLayerProject},
		{Root: filepath.Join(base, "missing"), Layer: protocol.KnowledgeLayerGlobal},
	})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 3 {
		t.Fatalf("indexed = %d, want 3 (skipped: %v)", result.Indexed, result.Skipped)
	}
	if len(result.Skipped) != 0 {
		t.Fatalf("skipped = %v, want none", result.Skipped)
	}

	worker := SessionContext{Actor: "a", Role: protocol.RunRoleWorker}
	index := compiler.CompileIndex(worker)
	layers := map[string]protocol.KnowledgeLayer{}
	paths := map[string]string{}
	for _, manifest := range index {
		if err := manifest.Validate(); err != nil {
			t.Fatalf("manifest %q failed Validate: %v", manifest.Name, err)
		}
		if !manifest.LazyLoad {
			t.Errorf("manifest %q has LazyLoad = false", manifest.Name)
		}
		if manifest.BodyTokens <= 0 {
			t.Errorf("manifest %q has BodyTokens = %d, want a positive estimate", manifest.Name, manifest.BodyTokens)
		}
		layers[manifest.Name] = manifest.Layer
		paths[manifest.Name] = manifest.Path
	}
	if layers["go-testing"] != protocol.KnowledgeLayerGlobal {
		t.Errorf("go-testing layer = %q, want global", layers["go-testing"])
	}
	if layers["domain-rules"] != protocol.KnowledgeLayerDomain {
		t.Errorf("domain-rules layer = %q, want domain", layers["domain-rules"])
	}
	if layers["alpha-notes"] != protocol.KnowledgeLayerProject {
		t.Errorf("alpha-notes layer = %q, want project", layers["alpha-notes"])
	}
	if paths["go-testing"] != "go-testing/SKILL.md" {
		t.Errorf("go-testing path = %q, want a root relative path", paths["go-testing"])
	}
	if strings.Contains(paths["alpha-notes"], base) {
		t.Errorf("path %q leaks the absolute root", paths["alpha-notes"])
	}
}

func TestSkillCompilerRoleFiltering(t *testing.T) {
	t.Parallel()
	root := newSkillFixture(t)
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})

	cases := []struct {
		name    string
		role    string
		want    []string
		notWant []string
	}{
		{name: "worker", role: protocol.RunRoleWorker, want: []string{"go-testing"}, notWant: []string{"review-checklist"}},
		{name: "reviewer", role: protocol.RunRoleReviewer, want: []string{"go-testing", "review-checklist"}},
		{name: "bot", role: protocol.RunRoleBot, notWant: []string{"go-testing", "review-checklist"}},
		{name: "lead", role: protocol.RunRoleLead, notWant: []string{"go-testing", "review-checklist"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := compiler.CompileIndex(SessionContext{Actor: "agent", Role: tc.role})
			names := make([]string, 0, len(index))
			for _, manifest := range index {
				names = append(names, manifest.Name)
			}
			for _, want := range tc.want {
				if !hasName(names, want) {
					t.Errorf("index missing %q; got %v", want, names)
				}
			}
			for _, hidden := range tc.notWant {
				if hasName(names, hidden) {
					t.Errorf("index leaked %q to role %q; got %v", hidden, tc.role, names)
				}
			}
		})
	}
}

func TestSkillCompilerIndexBudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("skill-%02d", i)
		content := fmt.Sprintf("---\nname: %s\ndescription: Skill %s covering a long checklist of %s conventions\ntriggers: [alpha, beta, gamma]\nstack_tags: [go, rust]\n---\nbody for %s\n",
			name, name, name, name)
		writeFileAt(t, filepath.Join(root, name+".md"), content)
	}
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 60 {
		t.Fatalf("indexed = %d, want 60", result.Indexed)
	}

	index := compiler.CompiledIndex(SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if !index.Truncated {
		t.Error("index.Truncated = false, want true for 60 verbose skills")
	}
	if index.Tokens >= 500 {
		t.Fatalf("index tokens = %d, want strictly below 500", index.Tokens)
	}
	if index.Tokens > IndexTokenBudget {
		t.Fatalf("index tokens = %d, want at most %d", index.Tokens, IndexTokenBudget)
	}
	if len(index.Manifests) == 0 || len(index.Manifests) >= 60 {
		t.Fatalf("index kept %d manifests, want a truncated non empty subset", len(index.Manifests))
	}
	if index.Budget != IndexTokenBudget {
		t.Errorf("index.Budget = %d, want %d", index.Budget, IndexTokenBudget)
	}

	tiny := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}}, WithIndexTokenBudget(20))
	tinyIndex := tiny.CompiledIndex(SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if tinyIndex.Tokens > 20 {
		t.Fatalf("tiny index tokens = %d, want at most 20", tinyIndex.Tokens)
	}
	if !tinyIndex.Truncated {
		t.Error("tinyIndex.Truncated = false, want true")
	}
	if len(tinyIndex.Manifests) > len(index.Manifests) {
		t.Fatalf("tiny index kept %d manifests, more than the default budget kept", len(tinyIndex.Manifests))
	}
}

func TestSkillCompilerPrioritisesMatchingScope(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "go-testing.md"), goTestingSkill)
	writeFileAt(t, filepath.Join(root, "rust-testing.md"),
		"---\nname: rust-testing\ndescription: Cargo test conventions\ntriggers: [cargo, test]\nstack_tags: [rust, cargo]\nroles: [worker]\n---\nbody\n")
	writeFileAt(t, filepath.Join(root, "generic.md"),
		"---\nname: generic\ndescription: Generic repository hygiene\n---\nbody\n")
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})

	session := SessionContext{
		Actor:      "worker",
		Role:       protocol.RunRoleWorker,
		ProjectID:  "alpha",
		ScopePaths: []string{"crates/rust-core/src"},
	}
	index := compiler.CompileIndex(session)
	if len(index) != 3 {
		t.Fatalf("index size = %d, want 3", len(index))
	}
	if index[0].Name != "rust-testing" {
		t.Fatalf("index[0] = %q, want the rust skill first (order: %v)", index[0].Name, manifestNames(index))
	}
}

func manifestNames(manifests []protocol.SkillManifest) []string {
	names := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		names = append(names, manifest.Name)
	}
	return names
}

func TestSkillCompilerLayerOverride(t *testing.T) {
	t.Parallel()
	globalRoot := t.TempDir()
	projectRoot := t.TempDir()
	writeFileAt(t, filepath.Join(globalRoot, "repo-hygiene.md"),
		"---\nname: repo-hygiene\ndescription: Global hygiene rules\n---\nglobal body\n")
	writeFileAt(t, filepath.Join(projectRoot, "repo-hygiene.md"),
		"---\nname: repo-hygiene\ndescription: Project hygiene rules\n---\nproject body\n")
	compiler := NewSkillCompiler([]SkillSource{
		{Root: globalRoot, Layer: protocol.KnowledgeLayerGlobal},
		{Root: projectRoot, Layer: protocol.KnowledgeLayerProject},
	})

	index := compiler.CompileIndex(SessionContext{Actor: "a", Role: protocol.RunRoleWorker})
	if len(index) != 1 {
		t.Fatalf("index = %v, want a single deduplicated manifest", manifestNames(index))
	}
	if index[0].Layer != protocol.KnowledgeLayerProject {
		t.Fatalf("index[0].Layer = %q, want project", index[0].Layer)
	}

	body, err := compiler.LoadSkill("repo-hygiene", "")
	if err != nil {
		t.Fatalf("LoadSkill: %v", err)
	}
	if !strings.Contains(body, "project body") {
		t.Fatalf("body = %q, want the project layer body", body)
	}
	body, err = compiler.LoadSkill("repo-hygiene", protocol.KnowledgeLayerGlobal)
	if err != nil {
		t.Fatalf("LoadSkill(global): %v", err)
	}
	if !strings.Contains(body, "global body") {
		t.Fatalf("body = %q, want the global layer body", body)
	}
}

func TestSkillCompilerRejectsTraversal(t *testing.T) {
	t.Parallel()
	root := newSkillFixture(t)
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	if _, err := compiler.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	cases := []struct {
		name  string
		skill string
		layer protocol.KnowledgeLayer
		want  error
	}{
		{name: "parent directory", skill: "../secret", want: ErrSkillNameInvalid},
		{name: "nested parent", skill: "../../etc/passwd", want: ErrSkillNameInvalid},
		{name: "double dot", skill: "..", want: ErrSkillNameInvalid},
		{name: "single dot", skill: ".", want: ErrSkillNameInvalid},
		{name: "absolute path", skill: "/etc/passwd", want: ErrSkillNameInvalid},
		{name: "subdirectory", skill: "go-testing/SKILL", want: ErrSkillNameInvalid},
		{name: "hidden file", skill: ".env", want: ErrSkillNameInvalid},
		{name: "space in name", skill: "go testing", want: ErrSkillNameInvalid},
		{name: "empty name", skill: "", want: ErrSkillNameInvalid},
		{name: "overlong name", skill: strings.Repeat("a", 200), want: ErrSkillNameInvalid},
		{name: "unknown skill", skill: "no-such-skill", want: ErrSkillNotFound},
		{name: "unknown layer", skill: "go-testing", layer: protocol.KnowledgeLayer("workspace"), want: ErrSkillNotFound},
		{name: "skill missing from layer", skill: "go-testing", layer: protocol.KnowledgeLayerProject, want: ErrSkillNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := compiler.LoadSkill(tc.skill, tc.layer)
			if !errors.Is(err, tc.want) {
				t.Fatalf("LoadSkill(%q, %q) = %v, want %v", tc.skill, tc.layer, err, tc.want)
			}
		})
	}
}

func TestSkillCompilerRejectsSymlinkEscape(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.md")
	writeFileAt(t, secret, "---\nname: leaked\ndescription: outside the root\n---\ntop secret\n")

	root := t.TempDir()
	link := filepath.Join(root, "leaked.md")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	writeFileAt(t, filepath.Join(root, "go-testing", "SKILL.md"), goTestingSkill)

	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 1 {
		t.Fatalf("indexed = %d, want 1 (skipped: %v)", result.Indexed, result.Skipped)
	}
	if len(result.Skipped) != 1 || !strings.Contains(result.Skipped[0], "symlink") {
		t.Fatalf("skipped = %v, want symlink rejection", result.Skipped)
	}
	if _, err := compiler.LoadSkill("leaked", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("LoadSkill(leaked) = %v, want ErrSkillNotFound", err)
	}
	if body, err := compiler.LoadSkill("go-testing", ""); err != nil || !strings.Contains(body, "Table driven") {
		t.Fatalf("LoadSkill(go-testing) = %q, %v", body, err)
	}
}

func TestSkillCompilerSkipsMalformedFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "broken.md"), "---\nname: broken\nbody without a closing fence\n")
	writeFileAt(t, filepath.Join(root, "bad-role.md"), "---\nname: bad-role\ndescription: invalid role\nroles: [overlord]\n---\nbody\n")
	writeFileAt(t, filepath.Join(root, "ok.md"), "---\nname: ok-skill\ndescription: fine\n---\nbody\n")

	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 1 {
		t.Fatalf("indexed = %d, want 1 (skipped: %v)", result.Indexed, result.Skipped)
	}
	if len(result.Skipped) != 2 {
		t.Fatalf("skipped = %v, want 2 rejected files", result.Skipped)
	}
	names := manifestNames(compiler.CompileIndex(SessionContext{Actor: "a", Role: protocol.RunRoleWorker}))
	if len(names) != 1 || names[0] != "ok-skill" {
		t.Fatalf("index = %v, want only ok-skill", names)
	}
}

func TestSkillCompilerUsesDirectoryNameWhenFrontmatterIsSilent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "unnamed-skill", "SKILL.md"), "# no frontmatter at all\n")
	writeFileAt(t, filepath.Join(root, "plain.md"), "# another skill without frontmatter\n")

	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 2 {
		t.Fatalf("indexed = %d, want 2 (skipped: %v)", result.Indexed, result.Skipped)
	}
	names := manifestNames(compiler.CompileIndex(SessionContext{Actor: "a", Role: protocol.RunRoleWorker}))
	if !hasName(names, "unnamed-skill") || !hasName(names, "plain") {
		t.Fatalf("index = %v, want the directory and file derived names", names)
	}
}

func TestSkillCompilerConcurrentAccess(t *testing.T) {
	t.Parallel()
	root := newSkillFixture(t)
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session := SessionContext{Actor: "agent", Role: protocol.RunRoleReviewer, ScopePaths: []string{"go/test"}}
			for j := 0; j < 10; j++ {
				index := compiler.CompiledIndex(session)
				if len(index.Manifests) != 2 {
					t.Errorf("index size = %d, want 2", len(index.Manifests))
				}
				body, err := compiler.LoadSkill("go-testing", "")
				if err != nil {
					t.Errorf("LoadSkill: %v", err)
					continue
				}
				if !strings.Contains(body, "Table driven") {
					t.Errorf("body = %q, want the skill body", body)
				}
				if _, err := compiler.Scan(); err != nil {
					t.Errorf("Scan: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestDefaultSkillSources(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfg := SkillsConfig{Paths: []string{"~/honeycomb/skills"}, LazyLoad: true}
	sources, err := DefaultSkillSources(cfg, base, "work", "alpha")
	if err != nil {
		t.Fatalf("DefaultSkillSources: %v", err)
	}
	if len(sources) != 4 {
		t.Fatalf("sources = %d, want 4", len(sources))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	if sources[0].Root != filepath.Join(home, "honeycomb", "skills") {
		t.Errorf("sources[0].Root = %q, want the expanded home path", sources[0].Root)
	}
	if sources[0].Layer != protocol.KnowledgeLayerGlobal {
		t.Errorf("sources[0].Layer = %q, want global", sources[0].Layer)
	}
	if sources[1].Root != filepath.Join(base, ".honeycomb", "skills") {
		t.Errorf("sources[1].Root = %q", sources[1].Root)
	}
	if sources[2].Layer != protocol.KnowledgeLayerDomain || !strings.Contains(sources[2].Root, filepath.Join("domains", "work")) {
		t.Errorf("sources[2] = %+v, want the domain layer", sources[2])
	}
	if sources[3].Layer != protocol.KnowledgeLayerProject || !strings.Contains(sources[3].Root, filepath.Join("projects", "alpha")) {
		t.Errorf("sources[3] = %+v, want the project layer", sources[3])
	}

	minimal, err := DefaultSkillSources(SkillsConfig{}, base, "", "")
	if err != nil {
		t.Fatalf("DefaultSkillSources: %v", err)
	}
	if len(minimal) != 1 || minimal[0].Layer != protocol.KnowledgeLayerGlobal {
		t.Fatalf("minimal sources = %+v, want one global source", minimal)
	}
	if _, err := DefaultSkillSources(SkillsConfig{Paths: []string{"  "}}, base, "", ""); err == nil {
		t.Fatal("expected an error for a blank skill path")
	}
}

func TestEstimateTokens(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text string
		want int64
	}{
		{text: "", want: 0},
		{text: "a", want: 1},
		{text: "abcd", want: 1},
		{text: "abcde", want: 2},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%q", tc.text), func(t *testing.T) {
			t.Parallel()
			if got := EstimateTokens(tc.text); got != tc.want {
				t.Fatalf("EstimateTokens(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
}
