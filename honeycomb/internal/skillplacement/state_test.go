package skillplacement

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountKeyIsSafeAndStable(t *testing.T) {
	cases := map[string]string{
		"":              "default",
		"codex":         "codex",
		"claude-code":   "claude-code",
		"agent_a":       "agent_a",
		"../escape":     "",
		"claude code/1": "",
		"Claude Code":   "",
	}
	for raw, want := range cases {
		got := AccountKey(raw)
		if strings.ContainsAny(got, `/\\`) || strings.Contains(got, "..") {
			t.Fatalf("AccountKey(%q) = %q, which is not a safe file name", raw, got)
		}
		if got != AccountKey(raw) {
			t.Fatalf("AccountKey(%q) is not stable", raw)
		}
		if want != "" && got != want {
			t.Fatalf("AccountKey(%q) = %q, want %q", raw, got, want)
		}
	}
	if AccountKey("claude code/1") == AccountKey("claude code/2") {
		t.Fatal("two different accounts collapsed to one state file name")
	}
}

func TestStatePathsStayOutOfAccountSkills(t *testing.T) {
	stateDir := DefaultStateDir("/data/honeycomb")
	if stateDir != filepath.Join("/data/honeycomb", "state", "skill-placement") {
		t.Fatalf("DefaultStateDir = %q", stateDir)
	}
	receipt := ReceiptPath(stateDir, "codex")
	journal := JournalPath(stateDir, "codex")
	if receipt != filepath.Join(stateDir, "receipts", "codex.json") {
		t.Fatalf("ReceiptPath = %q", receipt)
	}
	if journal != filepath.Join(stateDir, "journals", "codex.json") {
		t.Fatalf("JournalPath = %q", journal)
	}
	if !strings.HasSuffix(receipt, ".json") || !strings.HasSuffix(journal, ".json") {
		t.Fatal("state files must be json")
	}
}
