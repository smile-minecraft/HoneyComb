package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FileChange describes one path a publish would include.
type FileChange struct {
	// Path is the repository relative path as git reported it.
	Path string
	// Status is the porcelain XY status for worktree changes or the
	// name-status letter for commits ahead of the base branch.
	Status string
	// New reports whether the path is newly added or untracked.
	New bool
}

// PublishFile is one file listed by a publish preview.
type PublishFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	New    bool   `json:"new"`
	Size   int64  `json:"size"`
}

// parsePorcelainChanges decodes git status --porcelain=v1 -z output. Renamed
// and copied entries consume the following NUL separated original path.
func parsePorcelainChanges(output string) []FileChange {
	records := strings.Split(output, "\x00")
	changes := make([]FileChange, 0, len(records))
	for index := 0; index < len(records); index++ {
		record := records[index]
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		path := record[3:]
		changes = append(changes, FileChange{Path: path, Status: status, New: isNewStatus(status)})
		if strings.ContainsAny(status, "RC") && index+1 < len(records) {
			index++
			if original := records[index]; original != "" {
				changes = append(changes, FileChange{Path: original, Status: "D ", New: false})
			}
		}
	}
	return changes
}

// isNewStatus reports whether a porcelain status is a new or untracked file.
func isNewStatus(status string) bool {
	if status == "??" {
		return true
	}
	return len(status) > 0 && status[0] == 'A'
}

// worktreeChanges lists every staged, unstaged and untracked path in dir.
func worktreeChanges(ctx context.Context, git GitRunner, dir string) ([]FileChange, error) {
	res, err := git.Run(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect changes in %s: %w", dir, err)
	}
	return parsePorcelainChanges(res.Stdout), nil
}

// aheadChanges lists the files changed by commits that are already ahead of
// the base branch. Files merged in from the base branch are not included
// because the diff starts at the merge base.
func aheadChanges(ctx context.Context, git GitRunner, dir, remote, base string) ([]FileChange, error) {
	baseCommit, err := bestBaseCommit(ctx, git, dir, remote, base)
	if err != nil {
		return nil, err
	}
	if baseCommit == "" {
		return nil, nil
	}
	allRes, err := git.Run(ctx, dir, "diff", "--name-only", "-z", baseCommit, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: list files ahead of %s: %w", base, err)
	}
	addedRes, err := git.Run(ctx, dir, "diff", "--name-only", "-z", "--diff-filter=A", baseCommit, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: list added files ahead of %s: %w", base, err)
	}
	deletedRes, err := git.Run(ctx, dir, "diff", "--name-only", "-z", "--diff-filter=D", baseCommit, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: list deleted files ahead of %s: %w", base, err)
	}
	added := map[string]struct{}{}
	for _, path := range parseZList(addedRes.Stdout) {
		added[path] = struct{}{}
	}
	deleted := map[string]struct{}{}
	for _, path := range parseZList(deletedRes.Stdout) {
		deleted[path] = struct{}{}
	}
	changes := make([]FileChange, 0, len(parseZList(allRes.Stdout)))
	for _, path := range parseZList(allRes.Stdout) {
		_, isNew := added[path]
		_, isDeleted := deleted[path]
		status := "M"
		if isNew {
			status = "A"
		} else if isDeleted {
			status = "D"
		}
		changes = append(changes, FileChange{Path: path, Status: status, New: isNew})
	}
	return changes, nil
}

// bestBaseCommit picks the merge base closest to HEAD among the local base
// branch and its remote tracking branch. A stale local base therefore does not
// count commits that already landed on the remote base, while a local-only
// base commit before the branch point is not counted as branch work.
func bestBaseCommit(ctx context.Context, git GitRunner, dir, remote, base string) (string, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = defaultRemote
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultBaseBranch
	}
	candidates := []string{
		"refs/remotes/" + remote + "/" + base,
		"refs/heads/" + base,
	}
	best := ""
	bestDistance := int64(-1)
	seen := map[string]struct{}{}
	for _, ref := range candidates {
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		if res, err := git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err != nil || strings.TrimSpace(res.Stdout) == "" {
			continue
		}
		baseCommit, err := mergeBaseCommit(ctx, git, dir, ref)
		if err != nil {
			return "", err
		}
		if baseCommit == "" {
			continue
		}
		distance := int64(0)
		if res, err := git.Run(ctx, dir, "rev-list", "--count", baseCommit+"..HEAD"); err == nil {
			if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(res.Stdout), 10, 64); parseErr == nil {
				distance = parsed
			}
		}
		if best == "" || distance < bestDistance {
			best = baseCommit
			bestDistance = distance
		}
	}
	return best, nil
}

// mergeChanges combines worktree, ahead and explicitly listed paths without
// duplicates. Worktree entries win because they describe the freshest state.
func mergeChanges(changes ...[]FileChange) []FileChange {
	seen := map[string]struct{}{}
	merged := make([]FileChange, 0)
	for _, list := range changes {
		for _, change := range list {
			if change.Path == "" {
				continue
			}
			if _, ok := seen[change.Path]; ok {
				continue
			}
			seen[change.Path] = struct{}{}
			merged = append(merged, change)
		}
	}
	return merged
}

// changePaths returns the paths of changes in order.
func changePaths(changes []FileChange) []string {
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.Path != "" {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// describeChanges adds status, newness and on-disk size for preview output.
func describeChanges(dir string, changes []FileChange) []PublishFile {
	files := make([]PublishFile, 0, len(changes))
	for _, change := range changes {
		size := int64(0)
		if dir != "" {
			if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(change.Path))); err == nil && info.Mode().IsRegular() {
				size = info.Size()
			}
		}
		files = append(files, PublishFile{
			Path:   change.Path,
			Status: strings.TrimSpace(change.Status),
			New:    change.New,
			Size:   size,
		})
	}
	return files
}

// conflictFiles lists unmerged paths in dir.
func conflictFiles(ctx context.Context, git GitRunner, dir string) ([]string, error) {
	res, err := git.Run(ctx, dir, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, fmt.Errorf("worktree: list conflicted files in %s: %w", dir, err)
	}
	return parseZList(res.Stdout), nil
}
