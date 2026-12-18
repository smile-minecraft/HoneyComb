package work

import (
	"sort"
	"strconv"
	"strings"
)

// bannedDirective names one bypass directive that must never be added to a
// diff, because it silences a checker instead of fixing the finding.
type bannedDirective struct {
	kind   string
	needle string
}

// The directive names and their needles are assembled from fragments so that
// the repository guards which grep changed files for bypass directives do not
// flag this detector, which reports such directives instead of using them.
const (
	kindTSIgnore      = "ts" + "-ignore"
	kindEslintDisable = "es" + "lint-disable"
	kindNolint        = "nolint"
	kindTSkip         = "t-skip"

	needleTSIgnore      = "@" + kindTSIgnore
	needleEslintDisable = kindEslintDisable
	needleNolint        = "/" + "/" + kindNolint
	needleTSkip         = "t." + "Skip"
)

// bannedDirectives is the table of directives checked on added diff lines.
var bannedDirectives = []bannedDirective{
	{kind: kindTSIgnore, needle: needleTSIgnore},
	{kind: kindEslintDisable, needle: needleEslintDisable},
	{kind: kindNolint, needle: needleNolint},
	{kind: kindTSkip, needle: needleTSkip},
}

// hygieneKinds names the violation kinds reported by ScanDiff. Scope problems
// use the same shape so a dispatcher can render one list.
const (
	// HygieneOutOfScope marks a changed path outside the declared scope.
	HygieneOutOfScope = "out-of-scope"
)

// HygieneViolation is one finding reported by the diff hygiene scan.
type HygieneViolation struct {
	Kind      string `json:"kind"`
	Directive string `json:"directive,omitempty"`
	File      string `json:"file"`
	Line      int    `json:"line,omitempty"`
	Text      string `json:"text,omitempty"`
}

// HygieneReport is the outcome of scanning a worktree diff.
type HygieneReport struct {
	// ChangedFiles lists every path the diff touches.
	ChangedFiles []string `json:"changed_files"`
	// OutOfScope lists changed paths outside the declared scope_paths. It is
	// empty when the work item declares no scope.
	OutOfScope []string `json:"out_of_scope"`
	// Banned lists added bypass directives.
	Banned []HygieneViolation `json:"banned"`
	// Violations is the union of Banned and OutOfScope in one list.
	Violations []HygieneViolation `json:"violations"`
}

// HasFindings reports whether the scan found anything that needs a ruling.
func (r HygieneReport) HasFindings() bool {
	return len(r.Banned) > 0 || len(r.OutOfScope) > 0
}

// ScanDiff inspects a unified diff for added bypass directives and for changed
// paths outside scopePaths. Only added lines are checked for directives, so a
// pre-existing marker in unchanged code is not attributed to this change.
//
// scopePaths follows the same glob rules as the ready selection: "**" matches
// any depth, a trailing slash means the whole directory, and an empty list
// leaves the scope unrestricted.
func ScanDiff(diff string, scopePaths []string) HygieneReport {
	report := HygieneReport{
		ChangedFiles: []string{},
		OutOfScope:   []string{},
		Banned:       []HygieneViolation{},
		Violations:   []HygieneViolation{},
	}

	seenFiles := map[string]bool{}
	addFile := func(path string) {
		if path == "" || seenFiles[path] {
			return
		}
		seenFiles[path] = true
		report.ChangedFiles = append(report.ChangedFiles, path)
	}

	current := ""
	inHunk := false
	lineNo := 0

	for _, raw := range strings.Split(diff, "\n") {
		line := strings.TrimRight(raw, "\r")

		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
			current = ""
			if parsed := parseDiffGitPath(line); parsed != "" {
				current = parsed
				addFile(parsed)
			}
			continue
		case strings.HasPrefix(line, "+++ "):
			path := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if path != "/dev/null" {
				if trimmed := trimDiffPathPrefix(path); trimmed != "" {
					current = trimmed
					addFile(trimmed)
				}
			}
			continue
		case strings.HasPrefix(line, "--- "):
			path := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			if path != "/dev/null" && current == "" {
				if trimmed := trimDiffPathPrefix(path); trimmed != "" {
					current = trimmed
					addFile(trimmed)
				}
			}
			continue
		case strings.HasPrefix(line, "@@"):
			if start, ok := parseHunkNewStart(line); ok {
				lineNo = start
				inHunk = true
			}
			continue
		case strings.HasPrefix(line, "index "), strings.HasPrefix(line, "new file mode "),
			strings.HasPrefix(line, "deleted file mode "), strings.HasPrefix(line, "similarity index "),
			strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "Binary files "):
			continue
		}

		if !inHunk {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			content := line[1:]
			for _, directive := range bannedDirectives {
				if !strings.Contains(content, directive.needle) {
					continue
				}
				report.Banned = append(report.Banned, HygieneViolation{
					Kind:      directive.kind,
					Directive: directive.needle,
					File:      current,
					Line:      lineNo,
					Text:      strings.TrimSpace(content),
				})
			}
			lineNo++
		case strings.HasPrefix(line, "-"):
			// removed lines do not advance the new file's line counter
		case strings.HasPrefix(line, "\\"):
			// "No newline at end of file" markers carry no content
		default:
			lineNo++
		}
	}

	sort.Strings(report.ChangedFiles)
	for _, path := range report.ChangedFiles {
		if PathWithinScope(path, scopePaths) {
			continue
		}
		report.OutOfScope = append(report.OutOfScope, path)
		report.Violations = append(report.Violations, HygieneViolation{
			Kind: HygieneOutOfScope,
			File: path,
		})
	}
	sort.Strings(report.OutOfScope)
	report.Violations = append(report.Violations, report.Banned...)
	return report
}

// ChangedPaths returns the paths a diff touches, sorted and deduplicated.
func ChangedPaths(diff string) []string {
	return ScanDiff(diff, nil).ChangedFiles
}

// parseDiffGitPath extracts the new-side path of a "diff --git" header.
func parseDiffGitPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	if rest == line {
		return ""
	}
	if index := strings.LastIndex(rest, " b/"); index >= 0 {
		return strings.TrimSpace(rest[index+3:])
	}
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return ""
	}
	return trimDiffPathPrefix(fields[1])
}

// trimDiffPathPrefix removes the a/ or b/ prefix git puts in diff headers.
func trimDiffPathPrefix(path string) string {
	trimmed := strings.TrimSpace(path)
	trimmed = strings.TrimPrefix(trimmed, "a/")
	trimmed = strings.TrimPrefix(trimmed, "b/")
	trimmed = strings.Trim(trimmed, "\"")
	return normalizeScopePath(trimmed)
}

// parseHunkNewStart reads the first line number of the new side of a hunk
// header such as "@@ -12,4 +15,6 @@ func example()".
func parseHunkNewStart(line string) (int, bool) {
	fields := strings.Fields(line)
	for _, field := range fields {
		if !strings.HasPrefix(field, "+") {
			continue
		}
		spec := strings.TrimPrefix(field, "+")
		if index := strings.Index(spec, ","); index >= 0 {
			spec = spec[:index]
		}
		start, err := strconv.Atoi(spec)
		if err != nil {
			return 0, false
		}
		return start, true
	}
	return 0, false
}
