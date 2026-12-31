package capimport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultSkillRoots(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	roots := DefaultSkillRoots(home)
	if len(roots) != 5 {
		t.Fatalf("roots = %d, want 5", len(roots))
	}
	want := []struct {
		label string
		path  string
	}{
		{"agents", filepath.Join(home, ".agents", "skills")},
		{"claude", filepath.Join(home, ".claude", "skills")},
		{"codex", filepath.Join(home, ".codex", "skills")},
		{"pi", filepath.Join(home, ".pi", "agent", "skills")},
		{"gemini", filepath.Join(home, ".gemini", "config", "skills")},
	}
	for i, entry := range want {
		if roots[i].Label != entry.label {
			t.Errorf("roots[%d].Label = %q, want %q", i, roots[i].Label, entry.label)
		}
		if roots[i].Path != entry.path {
			t.Errorf("roots[%d].Path = %q, want %q", i, roots[i].Path, entry.path)
		}
		if roots[i].Format != FormatSkillDir {
			t.Errorf("roots[%d].Format = %q, want %q", i, roots[i].Format, FormatSkillDir)
		}
	}
}

func TestDefaultSkillRootsEmptyHome(t *testing.T) {
	t.Parallel()
	if roots := DefaultSkillRoots("   "); len(roots) != 0 {
		t.Errorf("roots = %v, want none for an empty home directory", roots)
	}
}

func TestInspectSkillsFrontMatter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "alpha/SKILL.md", `---
name: alpha
description: Alpha skill for tests
---
# Alpha
`)
	writeFixture(t, root, "beta/SKILL.md", `---
description: >
  Folded description
  across lines
---
# Beta
`)
	writeFixture(t, root, "gamma/SKILL.md", `---
description: |
  Literal first line
  Literal second line
---
`)
	writeFixture(t, root, "delta/SKILL.md", "# Delta without frontmatter\n")
	writeFixture(t, root, "broken/SKILL.md", "---\nname: broken\n")
	writeFixture(t, root, "malformed/SKILL.md", "---\nthis is not a pair\n---\n")
	writeFixture(t, root, "notes/README.md", "# Not a skill\n")
	writeFixture(t, root, ".hidden/SKILL.md", `---
name: hidden
---
`)

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir, Label: "claude"}})
	if result.RootsScanned != 1 {
		t.Errorf("RootsScanned = %d, want 1", result.RootsScanned)
	}

	alpha := findSkill(t, result, "alpha")
	if alpha.Status != StatusReady {
		t.Errorf("alpha status = %q, want ready (%s)", alpha.Status, alpha.Problem)
	}
	if alpha.Description != "Alpha skill for tests" {
		t.Errorf("alpha description = %q", alpha.Description)
	}
	if alpha.Source.Label != "claude" {
		t.Errorf("alpha label = %q, want claude", alpha.Source.Label)
	}
	if alpha.Root != root {
		t.Errorf("alpha root = %q, want %q", alpha.Root, root)
	}

	beta := findSkill(t, result, "beta")
	if beta.Description != "Folded description across lines" {
		t.Errorf("beta description = %q, want the folded scalar", beta.Description)
	}

	gamma := findSkill(t, result, "gamma")
	if gamma.Description != "Literal first line\nLiteral second line" {
		t.Errorf("gamma description = %q, want the literal scalar", gamma.Description)
	}

	delta := findSkill(t, result, "delta")
	if delta.Status != StatusReady {
		t.Errorf("delta status = %q, want ready (%s)", delta.Status, delta.Problem)
	}

	broken := findSkill(t, result, "broken")
	if broken.Status != StatusInvalid {
		t.Errorf("broken status = %q, want invalid", broken.Status)
	}
	if !strings.Contains(broken.Problem, "unterminated") {
		t.Errorf("broken problem = %q, want the unterminated message", broken.Problem)
	}

	malformed := findSkill(t, result, "malformed")
	if malformed.Status != StatusInvalid {
		t.Errorf("malformed status = %q, want invalid", malformed.Status)
	}

	for _, candidate := range result.Skills {
		if candidate.Name == "hidden" {
			t.Error("a hidden directory must not be scanned")
		}
		if strings.HasSuffix(candidate.Path, "README.md") {
			t.Error("README.md must not be reported as a skill")
		}
	}
	if len(result.Skills) != 6 {
		t.Errorf("skills = %d, want 6", len(result.Skills))
	}
}

func TestInspectSkillsDepthLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "SKILL.md", "---\nname: at-root\n---\n")
	writeFixture(t, root, "a/b/c/d/e/f/SKILL.md", "---\nname: depth-six\n---\n")
	writeFixture(t, root, "a/b/c/d/e/f/g/SKILL.md", "---\nname: depth-seven\n---\n")

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	names := make([]string, 0, len(result.Skills))
	for _, candidate := range result.Skills {
		names = append(names, candidate.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "at-root") {
		t.Errorf("skills = %v, want the root level SKILL.md", names)
	}
	if !strings.Contains(joined, "depth-six") {
		t.Errorf("skills = %v, want the file at depth %d", names, MaxSkillDepth)
	}
	if strings.Contains(joined, "depth-seven") {
		t.Errorf("skills = %v, must not include a file deeper than %d", names, MaxSkillDepth)
	}
}

func TestInspectSkillsEntryCap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	for _, name := range []string{"one", "two", "three", "four", "five"} {
		writeFixture(t, root, name+"/SKILL.md", "---\nname: "+name+"\n---\n")
	}

	result := inspectSkills(
		[]SourceRoot{{Path: root, Format: FormatSkillDir}},
		skillScanLimits{depth: MaxSkillDepth, entries: 3},
	)
	if !result.Truncated {
		t.Error("Truncated = false, want true once the entry cap is reached")
	}
	if result.EntriesVisited > 3 {
		t.Errorf("EntriesVisited = %d, want at most 3", result.EntriesVisited)
	}
	if len(result.Skills) >= 5 {
		t.Errorf("skills = %d, want fewer than the 5 fixtures after truncation", len(result.Skills))
	}
}

func TestInspectSkillsDuplicateSource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "alpha/SKILL.md", "---\nname: alpha\n---\n")

	// The same root is scanned twice, which is how overlapping roots reach one
	// file through two scan paths.
	result := InspectSkills([]SourceRoot{
		{Path: root, Format: FormatSkillDir},
		{Path: root, Format: FormatSkillDir},
	})
	if len(result.Skills) != 1 {
		t.Fatalf("skills = %d, want 1: %+v", len(result.Skills), result.Skills)
	}
	if len(result.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want 1 duplicate-source conflict", result.Conflicts)
	}
	conflict := result.Conflicts[0]
	if conflict.Kind != ConflictDuplicateSource {
		t.Errorf("conflict kind = %q, want %q", conflict.Kind, ConflictDuplicateSource)
	}
	if len(conflict.Sources) != 2 {
		t.Errorf("conflict sources = %d, want 2", len(conflict.Sources))
	}
}

func TestInspectSkillsOverlappingRootsReportDuplicateSource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "alpha/SKILL.md", "---\nname: alpha\n---\n")

	result := InspectSkills([]SourceRoot{
		{Path: root, Format: FormatSkillDir},
		{Path: filepath.Join(root, "alpha"), Format: FormatSkillDir},
	})
	if len(result.Skills) != 1 {
		t.Fatalf("skills = %d, want 1: %+v", len(result.Skills), result.Skills)
	}
	if got := conflictKinds(result.Conflicts, result.Skills[0].Path); len(got) != 1 || got[0] != ConflictDuplicateSource {
		t.Errorf("conflicts = %+v, want one duplicate-source conflict", result.Conflicts)
	}
}

func TestInspectSkillsNameCollision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claudeRoot := filepath.Join(dir, "claude-skills")
	codexRoot := filepath.Join(dir, "codex-skills")
	writeFixture(t, claudeRoot, "shared/SKILL.md", "---\nname: shared\ndescription: from claude\n---\n")
	writeFixture(t, codexRoot, "shared-copy/SKILL.md", "---\nname: shared\ndescription: from codex\n---\n")

	result := InspectSkills([]SourceRoot{
		{Path: claudeRoot, Format: FormatSkillDir, Label: "claude"},
		{Path: codexRoot, Format: FormatSkillDir, Label: "codex"},
	})
	if len(result.Skills) != 2 {
		t.Fatalf("skills = %d, want 2", len(result.Skills))
	}
	if got := conflictKinds(result.Conflicts, "shared"); len(got) != 1 || got[0] != ConflictNameCollision {
		t.Fatalf("conflicts = %+v, want one name-collision conflict", result.Conflicts)
	}
	if len(result.Conflicts[0].Sources) != 2 {
		t.Errorf("conflict sources = %d, want 2", len(result.Conflicts[0].Sources))
	}
}

func TestInspectSkillsSkipsMissingAndNonDirectoryRoots(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := writeFixture(t, dir, "not-a-dir.txt", "plain text")

	result := InspectSkills([]SourceRoot{
		{Path: filepath.Join(dir, "absent"), Format: FormatSkillDir},
		{Path: file, Format: FormatSkillDir},
	})
	if len(result.Skills) != 0 {
		t.Errorf("skills = %+v, want none", result.Skills)
	}
	if result.RootsScanned != 0 {
		t.Errorf("RootsScanned = %d, want 0", result.RootsScanned)
	}
	if len(result.Skipped) != 1 || !strings.Contains(result.Skipped[0], "not a directory") {
		t.Errorf("Skipped = %v, want one not-a-directory note", result.Skipped)
	}
}

func TestInspectSkillsSkipsSymlinkedSkill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := writeFixture(t, dir, "target.md", "---\nname: linked\n---\n")
	root := filepath.Join(dir, "skills")
	if err := os.MkdirAll(filepath.Join(root, "linked"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(root, "linked", "SKILL.md")); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	if len(result.Skills) != 0 {
		t.Errorf("skills = %+v, want none: symlinks must not be followed", result.Skills)
	}
	found := false
	for _, note := range result.Skipped {
		if strings.Contains(note, "symlink") {
			found = true
		}
	}
	if !found {
		t.Errorf("Skipped = %v, want a symlink note", result.Skipped)
	}
}

func TestInspectSkillsNameFallsBackToDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "my-skill/SKILL.md", "---\ndescription: no name declared\n---\n")

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	if len(result.Skills) != 1 {
		t.Fatalf("skills = %d, want 1", len(result.Skills))
	}
	if result.Skills[0].Name != "my-skill" {
		t.Errorf("name = %q, want my-skill", result.Skills[0].Name)
	}
	if result.Skills[0].Status != StatusReady {
		t.Errorf("status = %q, want ready (%s)", result.Skills[0].Status, result.Skills[0].Problem)
	}
}

// TestInspectSkillsFrontMatterKeepsADashLineInADescription proves the frontmatter
// block ends at a closing fence of its own: a description that quotes a dash line
// stays inside the block instead of ending it early and losing the name.
func TestInspectSkillsFrontMatterKeepsADashLineInADescription(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "quoted/SKILL.md", "---\nname: quoted\ndescription: |\n  Run the tool, then print:\n  ---\n  done\n---\n# Quoted\n")

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	quoted := findSkill(t, result, "quoted")
	if quoted.Status != StatusReady {
		t.Fatalf("status = %q, want ready (%s)", quoted.Status, quoted.Problem)
	}
	if !strings.Contains(quoted.Description, "---") || !strings.Contains(quoted.Description, "done") {
		t.Errorf("description = %q, want the whole quoted block", quoted.Description)
	}
}

// TestInspectSkillsNestedNameDoesNotOverrideTheSkillName proves a name nested
// under another key belongs to that key and not to the skill.
func TestInspectSkillsNestedNameDoesNotOverrideTheSkillName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "real-name/SKILL.md", "---\nname: real-name\ndescription: a skill\nmetadata:\n  name: nested-name\n  owner: someone\n---\n# Real\n")

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	if len(result.Skills) != 1 {
		t.Fatalf("skills = %d, want 1", len(result.Skills))
	}
	if result.Skills[0].Name != "real-name" {
		t.Errorf("name = %q, want real-name", result.Skills[0].Name)
	}
}

// TestInspectSkillsRejectsANameTheStoreWouldRefuse proves a skill whose name could
// not become a folder is reported invalid by the scan instead of being offered as
// ready and failing at apply time.
func TestInspectSkillsRejectsANameTheStoreWouldRefuse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "skills")
	writeFixture(t, root, "spaced/SKILL.md", "---\nname: not a folder name\ndescription: a skill\n---\n")
	writeFixture(t, root, "../escape/SKILL.md", "---\nname: ../escape\n---\n")

	result := InspectSkills([]SourceRoot{{Path: root, Format: FormatSkillDir}})
	spaced := findSkill(t, result, "not a folder name")
	if spaced.Status != StatusInvalid {
		t.Errorf("status = %q, want invalid for a name with a space", spaced.Status)
	}
	if !strings.Contains(spaced.Problem, "skill name") {
		t.Errorf("problem = %q, want the name complaint", spaced.Problem)
	}
	for _, candidate := range result.Skills {
		if candidate.Status != StatusInvalid {
			continue
		}
		if !strings.Contains(candidate.Problem, "skill name") && candidate.Name == "../escape" {
			t.Errorf("candidate %+v, want the escaping name refused", candidate)
		}
	}
}
