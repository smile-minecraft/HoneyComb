package capbroker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// lateSkill is a skill a test writes after the compiler already scanned its
// folder, which is what hc skill add does to a running daemon.
const lateSkill = `---
name: late-skill
description: A skill written after the first scan of the compiler
roles: [worker]
---

# Late skill

The body of a skill the compiler learned about through a reload.
`

// secondFolderSkill is a skill of the folder a compiler is pointed at later.
const secondFolderSkill = `---
name: second-folder
description: A skill of the folder a compiler is pointed at later
roles: [worker]
---

# Second folder

The body of a skill of the second folder.
`

// TestSkillCompilerReloadIndexesASkillWrittenAfterTheFirstScan is the point of
// Reload: a skill file that lands after the first scan stays invisible until the
// compiler reads the folders again, and one reload makes it loadable without a
// new compiler or a restart.
func TestSkillCompilerReloadIndexesASkillWrittenAfterTheFirstScan(t *testing.T) {
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "go-testing", "SKILL.md"), goTestingSkill)
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	worker := SessionContext{Role: protocol.RunRoleWorker}

	// The first read scans the folder as it stands.
	if names := manifestNames(compiler.CompileIndex(worker)); !slices.Contains(names, "go-testing") {
		t.Fatalf("the index = %v, want the skill that was on disk at the first scan", names)
	}
	if _, err := compiler.LoadSkill("late-skill", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("LoadSkill(late-skill) error = %v, want it unknown before it exists", err)
	}

	// The skill is written after that scan: the cached index does not hold it
	// yet, which is the state hc skill add leaves behind without a reload.
	writeFileAt(t, filepath.Join(root, "late-skill", "SKILL.md"), lateSkill)
	if _, err := compiler.LoadSkill("late-skill", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("LoadSkill(late-skill) error = %v, want the cached index until the reload", err)
	}

	result := compiler.Reload()
	if result.Indexed != 2 {
		t.Fatalf("Reload() indexed %d skills, want the two of the folder", result.Indexed)
	}
	body, err := compiler.LoadSkill("late-skill", "")
	if err != nil {
		t.Fatalf("LoadSkill(late-skill) error = %v, want the reloaded skill", err)
	}
	if !strings.Contains(body, "learned about through a reload") {
		t.Fatalf("LoadSkill(late-skill) = %q, want the body of the file", body)
	}
	if names := manifestNames(compiler.CompileIndex(worker)); !slices.Contains(names, "late-skill") {
		t.Fatalf("the index = %v, want the reloaded skill", names)
	}

	// A skill the store removed leaves the index on the next reload.
	if err := os.RemoveAll(filepath.Join(root, "late-skill")); err != nil {
		t.Fatalf("RemoveAll() error = %v", err)
	}
	compiler.Reload()
	if _, err := compiler.LoadSkill("late-skill", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("LoadSkill(late-skill) error = %v, want it gone after the removal", err)
	}
	if names := manifestNames(compiler.CompileIndex(worker)); slices.Contains(names, "late-skill") {
		t.Fatalf("the index = %v, want the removed skill left out", names)
	}
}

// TestSkillCompilerSetSourcesReplacesTheFolders proves a compiler that is handed
// a new folder list indexes the new folders and drops the old ones.
func TestSkillCompilerSetSourcesReplacesTheFolders(t *testing.T) {
	first := newSkillFixture(t)
	second := t.TempDir()
	writeFileAt(t, filepath.Join(second, "second-folder", "SKILL.md"), secondFolderSkill)

	compiler := NewSkillCompiler([]SkillSource{{Root: first, Layer: protocol.KnowledgeLayerGlobal}})
	if _, err := compiler.Scan(); err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	compiler.SetSources([]SkillSource{{Root: second, Layer: protocol.KnowledgeLayerGlobal}})

	// The replaced list is indexed on the next read, with no Scan in between.
	if _, err := compiler.LoadSkill("second-folder", ""); err != nil {
		t.Fatalf("LoadSkill(second-folder) error = %v, want the skill of the new folder", err)
	}
	if _, err := compiler.LoadSkill("go-testing", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("LoadSkill(go-testing) error = %v, want the folder it replaced left out", err)
	}
}

// TestSkillCompilerReloadIsSafeOnAMissingCompiler pins the nil guard: a host that
// builds no compiler calls Reload on a nil one and gets nothing back.
func TestSkillCompilerReloadIsSafeOnAMissingCompiler(t *testing.T) {
	var compiler *SkillCompiler
	if result := compiler.Reload(); result.Indexed != 0 || len(result.Skipped) != 0 {
		t.Fatalf("Reload() on a nil compiler = %+v, want the zero result", result)
	}
}
