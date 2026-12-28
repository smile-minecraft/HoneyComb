package capimport

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// writeFixture writes content to dir/rel and returns the path. Every fixture
// lives under the caller's t.TempDir(), so no test touches a real user home.
func writeFixture(t *testing.T, dir, rel, content string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// findServer returns the candidate declared under name.
func findServer(t *testing.T, result MCPScanResult, name string) ImportedMCPServer {
	t.Helper()
	for _, candidate := range result.Servers {
		if candidate.Preview.Name == name {
			return candidate
		}
	}
	t.Fatalf("server %q not found; scanned %v", name, serverNames(result))
	return ImportedMCPServer{}
}

// serverNames lists the candidate names for failure messages.
func serverNames(result MCPScanResult) []string {
	names := make([]string, 0, len(result.Servers))
	for _, candidate := range result.Servers {
		names = append(names, candidate.Preview.Name)
	}
	sort.Strings(names)
	return names
}

// findSkill returns the candidate declared under name.
func findSkill(t *testing.T, result SkillScanResult, name string) SkillCandidate {
	t.Helper()
	for _, candidate := range result.Skills {
		if candidate.Name == name {
			return candidate
		}
	}
	t.Fatalf("skill %q not found in %d candidates", name, len(result.Skills))
	return SkillCandidate{}
}

// conflictKinds lists the conflict kinds reported for subject.
func conflictKinds(result []Conflict, subject string) []ConflictKind {
	var kinds []ConflictKind
	for _, conflict := range result {
		if conflict.Subject == subject {
			kinds = append(kinds, conflict.Kind)
		}
	}
	return kinds
}
