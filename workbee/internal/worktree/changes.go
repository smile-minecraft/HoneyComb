package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FileChange describes one path a publish would include.
type FileChange struct {
	// Path is the repository relative path as git reported it.
	Path string
	// Status is the porcelain XY status for worktree changes or the
	// name-status letter for commits ahead of the base branch.
	Status string
	// New reports whether the path is absent from the base commit tree and
	// is not a deletion.
	New bool
}

// PublishFile is one file listed by a publish preview.
type PublishFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	New    bool   `json:"new"`
	Size   int64  `json:"size"`
}

// baseTreeHas reports whether path exists in the base commit tree.
func baseTreeHas(basePaths map[string]struct{}, path string) bool {
	_, ok := basePaths[path]
	return ok
}

// deletionStatus reports whether a porcelain or diff status records a
// deletion. The status scan runs with --no-renames, so a rename appears as a
// deletion plus an addition instead of a status letter that hides the newness
// of the destination.
func deletionStatus(status string) bool {
	return strings.Contains(status, "D")
}

// parsePorcelainChanges decodes git status --porcelain=v1 -z output produced
// with --no-renames. Rename or copy records mean the command ran without
// --no-renames, which would hide one side of a rename, so they are an error
// rather than something to unwrap quietly.
func parsePorcelainChanges(output string) ([]FileChange, error) {
	records := strings.Split(output, "\x00")
	changes := make([]FileChange, 0, len(records))
	for _, record := range records {
		if record == "" {
			continue
		}
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		path := record[3:]
		if strings.ContainsAny(status, "RC") {
			return nil, fmt.Errorf("worktree: unexpected rename or copy status %q for %q; git status must run with --no-renames", status, path)
		}
		changes = append(changes, FileChange{Path: path, Status: status})
	}
	return changes, nil
}

// worktreeChanges lists every staged, unstaged and untracked path in dir.
// Newness is decided against the base commit tree: a path the base commit
// never had is new even when its current status is a plain modification of a
// file committed earlier on the branch.
func worktreeChanges(ctx context.Context, git GitRunner, dir string, basePaths map[string]struct{}) ([]FileChange, error) {
	res, err := git.Run(ctx, dir, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect changes in %s: %w", dir, err)
	}
	changes, err := parsePorcelainChanges(res.Stdout)
	if err != nil {
		return nil, err
	}
	for index := range changes {
		changes[index].New = !deletionStatus(changes[index].Status) && !baseTreeHas(basePaths, changes[index].Path)
	}
	return changes, nil
}

// aheadChanges lists the files changed by commits that are already ahead of
// the base branch. Files merged in from the base branch are not included
// because the diff starts at the merge base, and newness is decided by the
// base commit tree so a committed file stays new when a later commit or the
// worktree touches it again.
func aheadChanges(ctx context.Context, git GitRunner, dir string, probe *repoProbe, base, baseCommit string, basePaths map[string]struct{}) ([]FileChange, error) {
	if strings.TrimSpace(base) == "" {
		return nil, nil
	}
	if baseCommit == "" {
		// No common ancestor: the empty tree is the base, so every file in
		// HEAD is new.
		res, err := git.Run(ctx, dir, "ls-tree", "-r", "-z", "--name-only", "HEAD")
		if err != nil {
			return nil, fmt.Errorf("worktree: list files at HEAD when %s shares no history: %w", base, err)
		}
		paths := parseZList(res.Stdout)
		changes := make([]FileChange, 0, len(paths))
		for _, path := range paths {
			changes = append(changes, FileChange{Path: path, Status: "A", New: true})
		}
		return changes, nil
	}
	allRes, err := git.Run(ctx, dir, "diff", "--no-renames", "--name-only", "-z", baseCommit, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: list files ahead of %s: %w", base, err)
	}
	deletedRes, err := git.Run(ctx, dir, "diff", "--no-renames", "--name-only", "-z", "--diff-filter=D", baseCommit, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: list deleted files ahead of %s: %w", base, err)
	}
	deleted := map[string]struct{}{}
	for _, path := range parseZList(deletedRes.Stdout) {
		deleted[path] = struct{}{}
	}
	paths := parseZList(allRes.Stdout)
	changes := make([]FileChange, 0, len(paths))
	for _, path := range paths {
		_, isDeleted := deleted[path]
		newFile := !isDeleted && !baseTreeHas(basePaths, path)
		status := "M"
		if isDeleted {
			status = "D"
		} else if newFile {
			status = "A"
		}
		changes = append(changes, FileChange{Path: path, Status: status, New: newFile})
	}
	return changes, nil
}

// mergeChanges combines worktree, ahead and explicitly listed paths without
// duplicates. Worktree entries are the freshest, but when one path has both a
// staged deletion and an untracked record the file on disk decides: an
// existing file is checked, so the non-deletion entry wins.
func mergeChanges(dir string, lists ...[]FileChange) []FileChange {
	index := map[string]int{}
	merged := make([]FileChange, 0)
	for _, list := range lists {
		for _, change := range list {
			if change.Path == "" {
				continue
			}
			position, ok := index[change.Path]
			if !ok {
				index[change.Path] = len(merged)
				merged = append(merged, change)
				continue
			}
			merged[position] = preferExistingChange(dir, merged[position], change)
		}
	}
	return merged
}

// preferExistingChange resolves two reports of the same path against the
// file on disk.
func preferExistingChange(dir string, current, next FileChange) FileChange {
	exists := pathExists(dir, current.Path)
	currentDeleted := deletionStatus(current.Status)
	nextDeleted := deletionStatus(next.Status)
	if exists {
		if currentDeleted && !nextDeleted {
			return next
		}
		return current
	}
	if !currentDeleted && nextDeleted {
		return next
	}
	return current
}

// pathExists reports whether rel names an entry on disk under dir.
func pathExists(dir, rel string) bool {
	if dir == "" || rel == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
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
	res, err := git.Run(ctx, dir, "diff", "--no-renames", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, fmt.Errorf("worktree: list conflicted files in %s: %w", dir, err)
	}
	return parseZList(res.Stdout), nil
}
