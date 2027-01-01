package storagegov

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	ConditionAfterDays = "after-days"
	ConditionOnMerge   = "on-merge"
	ConditionOnDelete  = "on-delete"
	ConditionUnchanged = "unchanged"
)

type WorktreePolicy struct {
	AfterDays int
	// After bounds the age of a copy shorter than a day, which is what the
	// resource budget of a daemon states in seconds. AfterDays wins when both
	// are set.
	After       time.Duration
	OnMerge     bool
	OnDelete    bool
	Unchanged   bool
	IdleSeconds int
	SleepSafe   []string
	Now         func() time.Time
	// Protection is the live protection set of the governor. A copy another
	// subsystem protected through Governor.Protect is kept, so a worktree an
	// account, a job or a backup holds never gets collected behind its back.
	Protection protocol.StorageProtection
}

func DefaultWorktreePolicy() WorktreePolicy {
	return WorktreePolicy{
		AfterDays:   14,
		OnMerge:     true,
		OnDelete:    true,
		Unchanged:   true,
		IdleSeconds: 30 * 60,
	}
}

type WorktreeCandidate struct {
	Path          string
	Branch        string
	WorkID        string
	Merged        bool
	Deleted       bool
	Unchanged     bool
	Dirty         bool
	ActiveSession bool
	HasTerminals  bool
	MainCheckout  bool
	LastUsed      time.Time
}

type WorktreeVerdict struct {
	Reclaim   bool
	Condition string
	Reason    string
}

func DefaultSleepSafePaths(home, dataDir string) []string {
	var out []string
	if home != "" {
		for _, name := range []string{".ssh", ".gnupg", ".aws", ".config", ".kube", ".docker"} {
			out = append(out, filepath.Join(home, name))
		}
	}
	if dataDir != "" {
		for _, name := range []string{"secretstore", ".honeycomb-secrets"} {
			out = append(out, filepath.Join(dataDir, name))
		}
	}
	return out
}

func (p WorktreePolicy) Evaluate(now time.Time, candidate WorktreeCandidate) WorktreeVerdict {
	if strings.TrimSpace(candidate.Path) == "" {
		return WorktreeVerdict{Reason: "no working copy"}
	}
	if candidate.MainCheckout {
		return WorktreeVerdict{Reason: "main checkout is never a candidate"}
	}
	if candidate.ActiveSession || candidate.HasTerminals {
		return WorktreeVerdict{Reason: "active session or terminal sits in the copy"}
	}
	if candidate.Dirty {
		return WorktreeVerdict{Reason: "copy holds changes no commit stored"}
	}
	for _, protection := range []protocol.StorageProtection{{}, p.Protection} {
		if kind, protected := protection.Protects(candidate.Path); protected {
			return WorktreeVerdict{Reason: "protected as " + string(kind)}
		}
	}
	if p.sleepSafe(candidate.Path) {
		return WorktreeVerdict{Reason: "copy is on the sleep safe list"}
	}
	if p.OnMerge && candidate.Merged {
		return WorktreeVerdict{Reclaim: true, Condition: ConditionOnMerge, Reason: "pull request landed"}
	}
	if p.OnDelete && candidate.Deleted {
		return WorktreeVerdict{Reclaim: true, Condition: ConditionOnDelete, Reason: "branch was deleted or pull request closed"}
	}
	if p.IdleSeconds > 0 && !candidate.LastUsed.IsZero() && now.Sub(candidate.LastUsed) < time.Duration(p.IdleSeconds)*time.Second {
		return WorktreeVerdict{Reason: "copy was used more recently than the idle limit"}
	}
	if limit := p.ageLimit(); limit > 0 && !candidate.LastUsed.IsZero() && now.Sub(candidate.LastUsed) >= limit {
		if p.Unchanged && candidate.Unchanged {
			return WorktreeVerdict{Reclaim: true, Condition: ConditionUnchanged, Reason: "copy stayed unchanged past its lifetime"}
		}
		return WorktreeVerdict{Reclaim: true, Condition: ConditionAfterDays, Reason: "copy stayed idle past its lifetime"}
	}
	return WorktreeVerdict{Reason: "kept: no cleanup condition is met"}
}

// ageLimit is how long a copy may stay idle before an age condition applies.
func (p WorktreePolicy) ageLimit() time.Duration {
	if p.AfterDays > 0 {
		return time.Duration(p.AfterDays) * 24 * time.Hour
	}
	if p.After > 0 {
		return p.After
	}
	return 0
}

func (p WorktreePolicy) sleepSafe(path string) bool {
	clean := filepath.Clean(path)
	for _, entry := range p.SleepSafe {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		cleanEntry := filepath.Clean(filepath.FromSlash(trimmed))
		if clean == cleanEntry || strings.HasPrefix(clean, cleanEntry+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func HooksPathNoHooks(repoDir string) bool {
	data, err := os.ReadFile(filepath.Join(repoDir, ".git", "config"))
	if err != nil {
		return false
	}
	text := strings.ToLower(string(data))
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "hookspath") {
			value := strings.TrimSpace(strings.TrimPrefix(line, "hookspath"))
			value = strings.TrimSpace(strings.TrimPrefix(value, "="))
			value = strings.Trim(value, "\"")
			if value == "no-hooks" {
				return true
			}
		}
	}
	return false
}
