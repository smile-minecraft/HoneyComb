package workspace

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// BranchChanges lists the files the commits of a worktree changed since its
// branch left target, in path order.
func BranchChanges(ctx context.Context, root, target string) ([]deck.FileEntry, error) {
	if target == "" || strings.HasPrefix(target, "-") {
		return nil, errors.New("workspace: no branch to compare with")
	}
	out, err := runGit(ctx, root, "diff", "--no-renames", "--no-ext-diff", "--name-status", "-z", "refs/heads/"+target+"...HEAD", "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	var changed []deck.FileEntry
	for i := 0; i+1 < len(fields); i += 2 {
		status := deck.FileStatusModified
		switch fields[i] {
		case "A":
			status = deck.FileStatusAdded
		case "D":
			status = deck.FileStatusDeleted
		}
		changed = append(changed, deck.FileEntry{Path: fields[i+1], Status: status})
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].Path < changed[j].Path })
	return changed, nil
}
