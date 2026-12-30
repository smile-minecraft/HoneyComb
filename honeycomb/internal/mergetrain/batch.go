package mergetrain

import (
	"path"
	"sort"
	"strings"
)

// batchCandidate is one pull request the train is willing to consider for a
// batch, with the files it touches already resolved.
type batchCandidate struct {
	Number     int
	Files      []string
	ScopePaths []string
}

// scopeViolation is a pull request that touched files it did not declare.
type scopeViolation struct {
	Number int
	Files  []string
}

// batchPlan is what planBatch decided: the disjoint batch, the pull requests
// that broke their scope, and the ones left in the queue for a later round.
type batchPlan struct {
	Chosen     []batchCandidate
	Violations []scopeViolation
	Skipped    []int
}

// planBatch picks the pull requests that may be pre-integrated together.
//
// A candidate is chosen when the files it touches are disjoint from every file
// the batch already claimed, so merging the batch can never produce a conflict
// between two of its own members. A candidate that touches an already claimed
// file is skipped, not rejected: it simply waits for a later round. A candidate
// that touches a file outside the scope it declared is reported as a violation,
// which the caller rejects, and never enters a batch.
func planBatch(candidates []batchCandidate, maxSize int) batchPlan {
	plan := batchPlan{}
	if maxSize < 1 {
		maxSize = 1
	}
	claimed := make(map[string]struct{})
	for _, candidate := range candidates {
		files := normalizeFiles(candidate.Files)
		if out := scopeViolations(candidate.ScopePaths, files); len(out) > 0 {
			plan.Violations = append(plan.Violations, scopeViolation{Number: candidate.Number, Files: out})
			continue
		}
		if len(plan.Chosen) >= maxSize {
			plan.Skipped = append(plan.Skipped, candidate.Number)
			continue
		}
		if overlaps(claimed, files) {
			plan.Skipped = append(plan.Skipped, candidate.Number)
			continue
		}
		chosen := candidate
		chosen.Files = files
		plan.Chosen = append(plan.Chosen, chosen)
		for _, file := range files {
			claimed[file] = struct{}{}
		}
	}
	return plan
}

// overlaps reports whether any of files is already claimed.
func overlaps(claimed map[string]struct{}, files []string) bool {
	for _, file := range files {
		if _, ok := claimed[file]; ok {
			return true
		}
	}
	return false
}

// normalizeFiles cleans a changed-file list: forward slashes, no leading "./",
// sorted and deduplicated, so two lists that name the same files compare equal.
func normalizeFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, file := range files {
		cleaned := cleanRepoPath(file)
		if cleaned == "" {
			continue
		}
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// cleanRepoPath turns a path as git reports it into the form scope patterns are
// matched against: forward slashes, no "./" prefix, no trailing slash, no ".."
// segment.
//
// The path is cleaned rather than trimmed so that "a/./b", "a//b" and "a/b"
// are one file to the scope gate.
func cleanRepoPath(file string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(file, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(trimmed)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return ""
	}
	// A path that walks out of the repository keeps its ".." segments: it is not
	// quietly folded into a file inside the tree, because a scope gate that
	// never saw the file would be no gate at all.
	return cleaned
}

// scopeViolations returns the files that none of the declared scope patterns
// covers. An empty scope list means the caller did not declare one, and then
// nothing is a violation.
func scopeViolations(scopePaths []string, files []string) []string {
	patterns := make([]string, 0, len(scopePaths))
	for _, scope := range scopePaths {
		// The pattern is only trimmed here; matchScope cleans it, because it is
		// the one place that needs to see a trailing slash before it goes away.
		if trimmed := strings.TrimSpace(scope); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	if len(patterns) == 0 {
		return nil
	}
	var out []string
	for _, file := range files {
		covered := false
		for _, pattern := range patterns {
			if matchScope(pattern, file) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, file)
		}
	}
	return out
}

// matchScope reports whether one declared scope pattern covers a repository
// path.
//
// The pattern is matched segment by segment so that "**" can stand for any
// number of directories:
//
//	"honeycomb/internal/mergetrain/**"  the whole package directory
//	"**/*.go"                           every Go file in the repository
//	"docs/*.md"                         the Markdown files directly in docs
//
// A pattern with a trailing slash is read as "everything below this directory".
func matchScope(pattern, file string) bool {
	pattern = strings.ReplaceAll(strings.TrimSpace(pattern), "\\", "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	pattern = cleanRepoPath(pattern)
	file = cleanRepoPath(file)
	if pattern == "" || file == "" {
		return false
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(file, "/"))
}

// matchSegments is the recursive half of matchScope.
func matchSegments(pattern, file []string) bool {
	for len(pattern) > 0 {
		switch pattern[0] {
		case "**":
			// "**" stands for zero or more directories.
			if matchSegments(pattern[1:], file) {
				return true
			}
			if len(file) == 0 {
				return false
			}
			file = file[1:]
		default:
			if len(file) == 0 {
				return false
			}
			ok, err := path.Match(pattern[0], file[0])
			if err != nil || !ok {
				return false
			}
			pattern = pattern[1:]
			file = file[1:]
		}
	}
	return len(file) == 0
}
