package storagegov

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestWorktreePolicyConditions(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	policy := WorktreePolicy{AfterDays: 7, OnMerge: true, OnDelete: true, Unchanged: true, IdleSeconds: 600}
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-10 * time.Second)

	cases := []struct {
		name      string
		candidate WorktreeCandidate
		reclaim   bool
		condition string
	}{
		{
			name:      "merged pull request takes its copy back",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/a", Merged: true, LastUsed: recent},
			reclaim:   true,
			condition: ConditionOnMerge,
		},
		{
			name:      "deleted branch takes its copy back",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/b", Deleted: true, LastUsed: recent},
			reclaim:   true,
			condition: ConditionOnDelete,
		},
		{
			name:      "unchanged copy past its lifetime is reclaimed",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/c", Unchanged: true, LastUsed: old},
			reclaim:   true,
			condition: ConditionUnchanged,
		},
		{
			name:      "idle copy past its lifetime is reclaimed by age",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/d", LastUsed: old},
			reclaim:   true,
			condition: ConditionAfterDays,
		},
		{
			name:      "copy in use is never a candidate",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/e", Merged: true, ActiveSession: true, LastUsed: old},
			reclaim:   false,
		},
		{
			name:      "copy with a terminal is never a candidate",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/f", Deleted: true, HasTerminals: true, LastUsed: old},
			reclaim:   false,
		},
		{
			name:      "copy with changes is never a candidate",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/g", Merged: true, Dirty: true, LastUsed: old},
			reclaim:   false,
		},
		{
			name:      "main checkout is never a candidate",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/h", Merged: true, MainCheckout: true, LastUsed: old},
			reclaim:   false,
		},
		{
			name:      "unchanged copy used inside the idle window stays",
			candidate: WorktreeCandidate{Path: "/tmp/worktrees/i", Unchanged: true, LastUsed: recent},
			reclaim:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := policy.Evaluate(now, tc.candidate)
			if verdict.Reclaim != tc.reclaim {
				t.Fatalf("Reclaim = %v, want %v (reason %q)", verdict.Reclaim, tc.reclaim, verdict.Reason)
			}
			if tc.condition != "" && verdict.Condition != tc.condition {
				t.Fatalf("Condition = %q, want %q", verdict.Condition, tc.condition)
			}
		})
	}
}

func TestWorktreePolicyKeepsSleepSafeAndProtectedPaths(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	home := filepath.Join(dataDir, "home")
	policy := WorktreePolicy{AfterDays: 1, OnMerge: true, OnDelete: true, SleepSafe: DefaultSleepSafePaths(home, dataDir)}
	old := now.Add(-30 * 24 * time.Hour)

	sleepSafe := filepath.Join(home, ".ssh", "copy")
	verdict := policy.Evaluate(now, WorktreeCandidate{Path: sleepSafe, Merged: true, LastUsed: old})
	if verdict.Reclaim {
		t.Fatalf("sleep safe path %s must be kept, got %+v", sleepSafe, verdict)
	}
	secret := filepath.Join(dataDir, "secretstore", "copy")
	verdict = policy.Evaluate(now, WorktreeCandidate{Path: secret, Merged: true, LastUsed: old})
	if verdict.Reclaim {
		t.Fatalf("secret store path %s must be kept, got %+v", secret, verdict)
	}
	envCopy := filepath.Join(dataDir, "worktrees", "copy", ".env")
	verdict = policy.Evaluate(now, WorktreeCandidate{Path: envCopy, Merged: true, LastUsed: old})
	if verdict.Reclaim {
		t.Fatalf("hard protected path %s must be kept, got %+v", envCopy, verdict)
	}
	plain := filepath.Join(dataDir, "worktrees", "copy")
	verdict = policy.Evaluate(now, WorktreeCandidate{Path: plain, Merged: true, LastUsed: old})
	if !verdict.Reclaim || verdict.Condition != ConditionOnMerge {
		t.Fatalf("plain copy verdict = %+v, want reclaimed on merge", verdict)
	}
}

func TestHooksPathNoHooksIsReadFromGitConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]" + "\n" + "\thooksPath = no-hooks" + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HooksPathNoHooks(dir) {
		t.Fatal("a repository configured with core.hooksPath no-hooks must be reported as protected")
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".git", "config"), []byte("[core]"+"\n"+"\thooksPath = .githooks"+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if HooksPathNoHooks(other) {
		t.Fatal("a repository with a custom hooks path must not be reported as protected")
	}
}

// TestWorktreePolicyKeepsALiveProtectedCopy pins that Evaluate reads the
// protection set of the governor: a copy another subsystem protected through
// Governor.Protect is never collected, however old and untouched it is.
func TestWorktreePolicyKeepsALiveProtectedCopy(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	copyPath := filepath.Join(root, "worktrees", "copy")
	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatal(err)
	}
	g := newTestGovernor(t, root, now)
	if err := g.Protect(protocol.StorageProtectedEntry{
		Path: copyPath, Kind: protocol.StorageProtectionActiveWorktree, WorkID: "work-1", Reason: "a session works in it",
	}); err != nil {
		t.Fatalf("Protect() = %v", err)
	}

	old := now.Add(-30 * 24 * time.Hour)
	policy := WorktreePolicy{AfterDays: 1, OnMerge: true, OnDelete: true, Protection: g.Protection()}
	verdict := policy.Evaluate(now, WorktreeCandidate{Path: copyPath, Merged: true, LastUsed: old})
	if verdict.Reclaim {
		t.Fatalf("live protected copy %s must be kept, got %+v", copyPath, verdict)
	}
	if !strings.Contains(verdict.Reason, "protected") {
		t.Fatalf("reason = %q, want the live protection named", verdict.Reason)
	}

	// The same copy without the protection set of the governor is collected, so
	// the verdict above is the live entry and not the path itself.
	bare := WorktreePolicy{AfterDays: 1, OnMerge: true, OnDelete: true}
	if got := bare.Evaluate(now, WorktreeCandidate{Path: copyPath, Merged: true, LastUsed: old}); !got.Reclaim {
		t.Fatalf("unprotected copy verdict = %+v, want reclaimed on merge", got)
	}
}
