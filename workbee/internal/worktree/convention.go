package worktree

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// conventionalSubjectPattern matches Conventional Commit subjects such as
// "feat(workbee): add publish guard" and "fix!: drop legacy flag".
var conventionalSubjectPattern = regexp.MustCompile(`^(feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)(\([^()\r\n]+\))?!?: \S.*$`)

// conventionalHistoryLimit is the number of recent non merge base commits
// inspected to infer the project convention.
const conventionalHistoryLimit = 20

// validateConventionalCommits enforces Conventional Commit subjects only when
// more than half of the recent non merge commits on the base branch follow the
// convention.
func validateConventionalCommits(ctx context.Context, git GitRunner, dir, remote, base, commitMessage, prTitle string) []GuardViolation {
	if dir == "" {
		return nil
	}
	if !projectFollowsConventionalCommits(ctx, git, dir, remote, base) {
		return nil
	}
	var violations []GuardViolation
	if subject := firstLine(commitMessage); subject != "" && !conventionalSubjectPattern.MatchString(subject) {
		violations = append(violations, GuardViolation{
			Code:  CodeCommitConvention,
			Field: FieldCommitMessage,
			Message: fmt.Sprintf("commit message first line %q does not follow Conventional Commits, which most recent commits on the base branch use; rewrite it like \"feat(scope): summary\" or \"fix: summary\"",
				subject),
		})
	}
	if subject := firstLine(prTitle); subject != "" && !conventionalSubjectPattern.MatchString(subject) {
		violations = append(violations, GuardViolation{
			Code:  CodeCommitConvention,
			Field: FieldPRTitle,
			Message: fmt.Sprintf("pull request title %q does not follow Conventional Commits, which most recent commits on the base branch use; rewrite it like \"feat: summary\" or \"fix: summary\"",
				subject),
		})
	}
	return violations
}

// projectFollowsConventionalCommits inspects the recent non merge commits on
// the base branch and reports whether more than half use Conventional Commits.
func projectFollowsConventionalCommits(ctx context.Context, git GitRunner, dir, remote, base string) bool {
	ref := currentBaseBranchRef(ctx, git, dir, remote, base)
	if strings.TrimSpace(ref) == "" {
		return false
	}
	res, err := git.Run(ctx, dir, "log", "--no-merges", "-n", fmt.Sprintf("%d", conventionalHistoryLimit), "--format=%s", ref, "--")
	if err != nil {
		return false
	}
	total := 0
	conventional := 0
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		subject := strings.TrimSpace(line)
		if subject == "" {
			continue
		}
		total++
		if conventionalSubjectPattern.MatchString(subject) {
			conventional++
		}
	}
	if total == 0 {
		return false
	}
	return conventional*2 > total
}

// firstLine returns the trimmed first line of value.
func firstLine(value string) string {
	normalized := strings.ReplaceAll(value, "\r\n", "\n")
	line := strings.SplitN(normalized, "\n", 2)[0]
	return strings.TrimSpace(line)
}
