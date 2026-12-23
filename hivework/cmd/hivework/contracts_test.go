package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
)

// projectDir builds a small multi language worktree for the suggestion
// command to scan.
func projectDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/demo\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(go.mod) error = %v", err)
	}
	manifest := filepath.Join(root, "web", "package.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
		t.Fatalf("MkdirAll(web) error = %v", err)
	}
	if err := os.WriteFile(manifest, []byte(`{"scripts":{"test":"vitest"}}`), 0o600); err != nil {
		t.Fatalf("WriteFile(package.json) error = %v", err)
	}
	return root
}

func TestVerifyContractsCommandPrintsASaveableDocument(t *testing.T) {
	root := projectDir(t)
	out := runCLI(t, "verify-contracts", "--root", root, "--json")
	if out.code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr: %s)", out.code, exitOK, out.stderr)
	}

	var document work.VerifyContractDocument
	if err := json.Unmarshal([]byte(out.stdout), &document); err != nil {
		t.Fatalf("Unmarshal(%s) error = %v", out.stdout, err)
	}
	ids := make([]string, 0, len(document.Contracts))
	for _, contract := range document.Contracts {
		ids = append(ids, contract.ID)
	}
	joined := strings.Join(ids, ",")
	for _, want := range []string{"go-test", "web-node-test"} {
		if !strings.Contains(joined, want) {
			t.Errorf("contract ids = %v, want %q", ids, want)
		}
	}
	for _, contract := range document.Contracts {
		if contract.ID != "web-node-test" {
			continue
		}
		if contract.Dir != "web" {
			t.Errorf("dir = %q, want web", contract.Dir)
		}
		if got := strings.Join(contract.Command, " "); got != "npm run test" {
			t.Errorf("command = %q, want npm run test", got)
		}
	}
}

func TestVerifyContractsCommandPrintsASummary(t *testing.T) {
	root := projectDir(t)
	out := runCLI(t, "verify-contracts", "--root", root)
	if out.code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr: %s)", out.code, exitOK, out.stderr)
	}
	if !strings.Contains(out.stdout, "go test ./...") {
		t.Errorf("summary = %q, want the suggested go command", out.stdout)
	}
	if !strings.Contains(out.stdout, "verify-contracts --root . --json") {
		t.Errorf("summary = %q, want the save hint", out.stdout)
	}
}

func TestVerifyContractsCommandReportsAnEmptyWorktree(t *testing.T) {
	out := runCLI(t, "verify-contracts", "--root", t.TempDir())
	if out.code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr: %s)", out.code, exitOK, out.stderr)
	}
	if !strings.Contains(out.stdout, "no verification contracts suggested") {
		t.Errorf("summary = %q, want the empty result", out.stdout)
	}
}

func TestVerifyContractsCommandRejectsAMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	out := runCLI(t, "verify-contracts", "--root", missing)
	if out.code != exitFailure {
		t.Fatalf("exit code = %d, want %d", out.code, exitFailure)
	}
	if !strings.Contains(out.stderr, "not a directory") {
		t.Errorf("stderr = %q, want a directory error", out.stderr)
	}
}
