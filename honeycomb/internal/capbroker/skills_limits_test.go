package capbroker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestSkillCompilerStopsAtDepthLimit proves a source tree cannot make the
// compiler walk arbitrarily deep, and that a shallow skill beside the deep tree
// still indexes.
func TestSkillCompilerStopsAtDepthLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "go-testing", "SKILL.md"), goTestingSkill)

	deep := root
	for level := 1; level <= maxSkillScanDepth; level++ {
		deep = filepath.Join(deep, fmt.Sprintf("level%d", level))
	}
	writeFileAt(t, filepath.Join(deep, "SKILL.md"), reviewChecklistSkill)

	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 1 {
		t.Fatalf("indexed = %d, want 1", result.Indexed)
	}
	if names := manifestNames(compiler.CompileIndex(SessionContext{Role: "worker"})); len(names) != 1 || names[0] != "go-testing" {
		t.Fatalf("compiled names = %v, want [go-testing]", names)
	}
	if !containsSkipReason(result.Skipped, "scan depth limit") {
		t.Fatalf("skipped = %v, want a depth limit reason", result.Skipped)
	}
}

// TestSkillCompilerStopsAtEntryLimit proves one source directory cannot make
// the compiler read an unbounded number of entries.
func TestSkillCompilerStopsAtEntryLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i <= maxSkillScanEntries; i++ {
		name := filepath.Join(root, fmt.Sprintf("f%05d.txt", i))
		file, err := os.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if err := file.Close(); err != nil {
			t.Fatalf("close %s: %v", name, err)
		}
	}

	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 0 {
		t.Fatalf("indexed = %d, want 0", result.Indexed)
	}
	if !containsSkipReason(result.Skipped, "scan entry limit") {
		t.Fatalf("skipped entries = %d, want an entry limit reason", len(result.Skipped))
	}
}

// TestSkillCompilerScansExternalSource proves a source outside the honeycomb
// data directory is scanned without ever being written to.
func TestSkillCompilerScansExternalSource(t *testing.T) {
	t.Parallel()
	root := newSkillFixture(t)
	compiler := NewSkillCompiler([]SkillSource{{Root: root, Layer: protocol.KnowledgeLayerGlobal}})
	result, err := compiler.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Indexed != 2 {
		t.Fatalf("indexed = %d, want 2", result.Indexed)
	}
	body, err := compiler.LoadSkill("go-testing", protocol.KnowledgeLayerGlobal)
	if err != nil {
		t.Fatalf("LoadSkill: %v", err)
	}
	if !strings.Contains(body, "t.TempDir()") {
		t.Fatalf("skill body = %q", body)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			t.Fatalf("scanning a source wrote %s into it", entry.Name())
		}
	}
}

func containsSkipReason(skipped []string, reason string) bool {
	for _, entry := range skipped {
		if strings.Contains(entry, reason) {
			return true
		}
	}
	return false
}
