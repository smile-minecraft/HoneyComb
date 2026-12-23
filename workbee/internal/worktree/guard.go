package worktree

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Violation codes reported inside GuardError.
const (
	// CodeProtectedBranch marks an attempt to publish to main or master.
	CodeProtectedBranch = "protected_branch"
	// CodeInvalidBranch marks a branch name that cannot be passed to git,
	// such as one that starts with a dash and would be read as an option.
	CodeInvalidBranch = "invalid_branch"
	// CodeBaseBranchConflict marks a publish that targets its own base branch.
	CodeBaseBranchConflict = "base_branch_conflict"
	// CodeForbiddenFile marks a local-only, secret or internal file.
	CodeForbiddenFile = "forbidden_file"
	// CodeOutOfScope marks a change outside the declared scope paths.
	CodeOutOfScope = "out_of_scope_path"
	// CodeMissingScope marks a publish without any scope paths.
	CodeMissingScope = "missing_scope_paths"
	// CodeInvalidPath marks a listed path that cannot name a file inside the
	// repository, such as an absolute path or one that climbs out with "..".
	CodeInvalidPath = "invalid_path"
	// CodeEmptyField marks a missing commit message, pull request title or body.
	CodeEmptyField = "empty_field"
	// CodeNonEnglish marks commit or pull request text that is not English.
	CodeNonEnglish = "non_english_content"
	// CodePlaceholder marks placeholder text instead of a real description.
	CodePlaceholder = "placeholder_content"
	// CodeAIAttribution marks an AI attribution or generation statement.
	CodeAIAttribution = "ai_attribution"
	// CodeInternalIdentifier marks a leaked internal work or session identifier.
	CodeInternalIdentifier = "internal_identifier"
	// CodeNoChanges marks a publish without any worktree change.
	CodeNoChanges = "no_changes"
	// CodeGitFailure marks a git invocation that prevented the guard from running.
	CodeGitFailure = "git_failure"
	// CodeCacheArtifact marks a new file inside a cache or build output directory.
	CodeCacheArtifact = "cache_artifact"
	// CodeEditorArtifact marks a new editor or operating system junk file.
	CodeEditorArtifact = "editor_artifact"
	// CodeOversizedFile marks a new file above the per-file size limit.
	CodeOversizedFile = "oversized_file"
	// CodeBinaryFile marks a new executable binary file.
	CodeBinaryFile = "binary_file"
	// CodeTooManyFiles marks a change that adds too many files at once.
	CodeTooManyFiles = "too_many_files"
	// CodeCommitConvention marks a non Conventional Commit subject in a project
	// whose history follows Conventional Commits.
	CodeCommitConvention = "conventional_commit"
	// CodeMergeInProgress marks a publish attempted during an unfinished merge.
	CodeMergeInProgress = "merge_in_progress"
	// CodePullRequestClient marks a pull request transport that cannot work,
	// such as a missing gh CLI, a missing login or a non GitHub remote.
	CodePullRequestClient = "pull_request_client"
)

// Field names reported inside GuardViolation.
const (
	FieldCommitMessage = "commit_message"
	FieldPRTitle       = "pr_title"
	FieldPRBody        = "pr_body"
	FieldHeadBranch    = "head_branch"
	FieldBaseBranch    = "base_branch"
	FieldFiles         = "files"
	FieldAllowFiles    = "allow_files"
)

// protectedBranches lists the branches that must never receive a push.
var protectedBranches = []string{"main", "master"}

// GuardViolation is a single guardrail breach found in a publish request.
type GuardViolation struct {
	// Code is the stable machine readable violation code.
	Code string `json:"code"`
	// Field names the offending request field, when there is one.
	Field string `json:"field,omitempty"`
	// Path names the offending file, when there is one.
	Path string `json:"path,omitempty"`
	// Message explains the breach for humans.
	Message string `json:"message"`
}

// String renders the violation on a single line.
func (v GuardViolation) String() string {
	parts := []string{v.Code}
	if v.Field != "" {
		parts = append(parts, "field="+v.Field)
	}
	if v.Path != "" {
		parts = append(parts, "path="+v.Path)
	}
	head := strings.Join(parts, " ")
	if v.Message == "" {
		return head
	}
	return head + ": " + v.Message
}

// GuardError aggregates every guardrail violation found in one request so the
// caller can report all of them at once.
type GuardError struct {
	Violations []GuardViolation
}

// Error implements error.
func (e *GuardError) Error() string {
	lines := make([]string, 0, len(e.Violations))
	for _, violation := range e.Violations {
		lines = append(lines, violation.String())
	}
	return "worktree: publish request rejected: " + strings.Join(lines, "; ")
}

// HasCode reports whether any violation carries code.
func (e *GuardError) HasCode(code string) bool {
	for _, violation := range e.Violations {
		if violation.Code == code {
			return true
		}
	}
	return false
}

// Codes returns the violation codes in report order.
func (e *GuardError) Codes() []string {
	codes := make([]string, 0, len(e.Violations))
	for _, violation := range e.Violations {
		codes = append(codes, violation.Code)
	}
	return codes
}

// ValidatePublishRequest runs every guardrail against req and reports all
// violations in a single GuardError. A nil error means the request is allowed
// to be published.
//
// The guardrail is deliberately fail-closed: whenever the changed files cannot
// be determined, or the request carries no scope, the request is rejected.
func ValidatePublishRequest(ctx context.Context, req PublishRequest) error {
	violations := validatePublishRequest(ctx, req)
	if len(violations) == 0 {
		return nil
	}
	return &GuardError{Violations: violations}
}

// validatePublishRequest collects every guardrail violation of req.
func validatePublishRequest(ctx context.Context, req PublishRequest) []GuardViolation {
	return evaluatePublishRequest(ctx, req).Violations
}

// ValidateCommitRequest runs the publish file and commit message guardrails
// without the pull request fields. syncBase uses it before committing dirty
// worktree changes.
func ValidateCommitRequest(ctx context.Context, req PublishRequest) error {
	violations := evaluateCommitRequest(ctx, req)
	if len(violations) == 0 {
		return nil
	}
	return &GuardError{Violations: violations}
}

// validateHeadBranch rejects empty and protected target branches.
func validateHeadBranch(branch string) []GuardViolation {
	if branch == "" {
		return []GuardViolation{{
			Code:    CodeEmptyField,
			Field:   FieldHeadBranch,
			Message: "the target branch must not be empty",
		}}
	}
	if strings.HasPrefix(branch, "-") {
		return []GuardViolation{{
			Code:    CodeInvalidBranch,
			Field:   FieldHeadBranch,
			Message: fmt.Sprintf("branch %q starts with a dash and would be read as a git option", branch),
		}}
	}
	normalized := strings.ToLower(strings.TrimPrefix(strings.ToLower(branch), "refs/heads/"))
	for _, protected := range protectedBranches {
		if normalized == protected {
			return []GuardViolation{{
				Code:    CodeProtectedBranch,
				Field:   FieldHeadBranch,
				Message: fmt.Sprintf("branch %q is protected and must never be published to", branch),
			}}
		}
	}
	return nil
}

// validateBaseBranchName rejects a base branch that git would read as an
// option instead of a ref.
func validateBaseBranchName(base string) []GuardViolation {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" || !strings.HasPrefix(trimmed, "-") {
		return nil
	}
	return []GuardViolation{{
		Code:    CodeInvalidBranch,
		Field:   FieldBaseBranch,
		Message: fmt.Sprintf("base branch %q starts with a dash and would be read as a git option", trimmed),
	}}
}

// validateBranchPair rejects a publish that would push onto its own base branch.
func validateBranchPair(branch, base string) []GuardViolation {
	trimmedBase := strings.TrimSpace(base)
	if branch == "" || trimmedBase == "" {
		return nil
	}
	if strings.EqualFold(branch, trimmedBase) {
		return []GuardViolation{{
			Code:    CodeBaseBranchConflict,
			Field:   FieldHeadBranch,
			Message: fmt.Sprintf("the target branch %q is also the base branch", branch),
		}}
	}
	return nil
}

// validateContent checks one piece of publish text for emptiness, language,
// placeholder content, AI attribution and leaked internal identifiers.
func validateContent(field, value string) []GuardViolation {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return []GuardViolation{{
			Code:    CodeEmptyField,
			Field:   field,
			Message: "must not be empty",
		}}
	}
	var violations []GuardViolation
	if share, ok := cjkShare(trimmed); ok && share >= cjkRatioLimit {
		violations = append(violations, GuardViolation{
			Code:  CodeNonEnglish,
			Field: field,
			Message: fmt.Sprintf("about %.0f%% of the text is CJK; publish text must be English",
				share*100),
		})
	}
	if isPlaceholder(trimmed) {
		violations = append(violations, GuardViolation{
			Code:    CodePlaceholder,
			Field:   field,
			Message: "the text is placeholder content instead of a description of the change",
		})
	}
	if match, ok := firstMatch(aiAttributionPatterns, trimmed); ok {
		violations = append(violations, GuardViolation{
			Code:    CodeAIAttribution,
			Field:   field,
			Message: fmt.Sprintf("contains an AI attribution or generation statement (%q)", match),
		})
	}
	if match, ok := firstMatch(internalIDPatterns, trimmed); ok {
		violations = append(violations, GuardViolation{
			Code:    CodeInternalIdentifier,
			Field:   field,
			Message: fmt.Sprintf("contains an internal work or session identifier (%q)", match),
		})
	}
	return violations
}

// cjkRatioLimit is the CJK share of all letters that makes content non-English.
// Pure English text scores zero.
const cjkRatioLimit = 0.15

// cjkShare returns the CJK share of the letters in value.
func cjkShare(value string) (float64, bool) {
	cjk, other := 0, 0
	for _, r := range value {
		switch {
		case isCJK(r):
			cjk++
		case unicode.IsLetter(r):
			other++
		}
	}
	if cjk == 0 {
		return 0, false
	}
	total := cjk + other
	if total == 0 {
		return 0, false
	}
	return float64(cjk) / float64(total), true
}

// isCJK reports whether r belongs to a CJK script.
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// placeholderMessages lists text that describes nothing at all.
var placeholderMessages = map[string]struct{}{
	"wip":            {},
	"wip commit":     {},
	"todo":           {},
	"tbd":            {},
	"xxx":            {},
	"xxxx":           {},
	"asdf":           {},
	"asdfasdf":       {},
	"qwerty":         {},
	"test":           {},
	"test commit":    {},
	"testing":        {},
	"update":         {},
	"updates":        {},
	"change":         {},
	"changes":        {},
	"fix":            {},
	"fixes":          {},
	"commit":         {},
	"commit message": {},
	"message":        {},
	"title":          {},
	"body":           {},
	"pr":             {},
	"pull request":   {},
	"placeholder":    {},
	"dummy":          {},
	"sample":         {},
	"example":        {},
	"none":           {},
	"nil":            {},
	"n/a":            {},
	"na":             {},
	"etc":            {},
	"temp":           {},
	"tmp":            {},
}

// isPlaceholder reports whether value is placeholder text or too short to say
// anything about the change.
func isPlaceholder(value string) bool {
	normalized := normalizePlaceholder(value)
	if normalized == "" {
		return true
	}
	if _, ok := placeholderMessages[normalized]; ok {
		return true
	}
	letters := 0
	for _, r := range normalized {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters < minDescriptionLetters
}

// minDescriptionLetters is the shortest text that can describe a change.
const minDescriptionLetters = 3

// normalizePlaceholder lowercases, trims punctuation and collapses whitespace.
func normalizePlaceholder(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	trimmed = strings.TrimFunc(trimmed, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return strings.Join(strings.Fields(trimmed), " ")
}

// aiBrandPatternSources match unambiguous AI brands and generation statements.
var aiBrandPatternSources = []string{
	`(?i)co-?authored-by\s*:`,
	`(?i)\bco[ -]authored by\b`,
	`(?i)\bgenerated (?:by|with|using)\b`,
	`(?i)\bauto-?generated (?:by|with|using)\b`,
	`(?i)\b(?:written|created|authored|produced) by (?:an? )?(?:ai|bot|agent|llm)\b`,
	`(?i)\bai[ -]generated\b`,
	`(?i)\bai[ -]assisted\b`,
	`(?i)\bwith (?:the )?help of (?:an? )?ai\b`,
	`(?i)\b(?:this|the) (?:pr|pull request|commit|change) was generated\b`,
	`(?i)\bclaude\b`,
	`(?i)\bchat\s?gpt\b`,
	`(?i)\bgpt-[0-9][0-9.]*\b`,
	`(?i)\bopenai\b`,
	`(?i)\banthropic\b`,
	`(?i)\bgemini\b`,
	`(?i)\bcopilot\b`,
	`(?i)\bdevin\b`,
	`\x{1F916}`,
}

// aiContextualPatternSources match tool names that are also ordinary project
// names. They only count as attribution next to an attribution verb or an agent
// noun, so a module name such as workbee in a commit scope stays allowed.
var aiContextualPatternSources = []string{
	`(?i)\b(?:generated|created|written|authored|made|produced|assisted|powered|committed|pushed)\b[^\n]{0,48}?\b(?:workbee|opencode|open code|antigravity|codex|cursor)\b`,
	`(?i)\b(?:by|with|using|via|from)\b[^\n]{0,24}?\b(?:workbee|opencode|open code|antigravity|codex|cursor)\b`,
	`(?i)\b(?:workbee|opencode|antigravity|codex|cursor)\s+(?:agent|bot|ai|cli|assistant|model)\b`,
}

// internalIDPatternSources match internal work, session and plan identifiers.
var internalIDPatternSources = []string{
	`(?i)\bwork-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`,
	`(?i)\bsess_[0-9a-z]{16,}\b`,
	`(?i)\bplan-[0-9a-f]{4,}(?:-[0-9a-f]+)*\b`,
	`(?i)\b(?:work|sess|session|plan|thread|task)[-_][0-9a-f]{8,}\b`,
}

// Compiled guardrail patterns.
var (
	aiAttributionPatterns = compilePatterns(aiBrandPatternSources, aiContextualPatternSources)
	internalIDPatterns    = compilePatterns(internalIDPatternSources)
)

// compilePatterns compiles every pattern of every source list, skipping the
// ones Go rejects. TestGuardPatternsCompile keeps the lists honest.
func compilePatterns(sources ...[]string) []*regexp.Regexp {
	total := 0
	for _, source := range sources {
		total += len(source)
	}
	compiled := make([]*regexp.Regexp, 0, total)
	for _, source := range sources {
		for _, pattern := range source {
			expression, err := regexp.Compile(pattern)
			if err != nil {
				continue
			}
			compiled = append(compiled, expression)
		}
	}
	return compiled
}

// firstMatch returns the first pattern match in value.
func firstMatch(patterns []*regexp.Regexp, value string) (string, bool) {
	for _, expression := range patterns {
		if match := expression.FindString(value); match != "" {
			return strings.TrimSpace(match), true
		}
	}
	return "", false
}

// forbiddenDirSegments lists local-only directories that must never be pushed.
var forbiddenDirSegments = []string{
	".project-doc",
	".smilework",
	".ultrawork",
	".workbee",
	".honeycomb",
}

// forbiddenSuffixes lists local-only file suffixes that must never be pushed.
var forbiddenSuffixes = []struct {
	suffix string
	reason string
}{
	{".db", "a local database file"},
	{".db-wal", "a local database file"},
	{".db-shm", "a local database file"},
	{".sqlite", "a local database file"},
	{".sqlite-wal", "a local database file"},
	{".sqlite-shm", "a local database file"},
	{".sqlite3", "a local database file"},
	{".sqlite3-wal", "a local database file"},
	{".sqlite3-shm", "a local database file"},
	{".log", "a local log file"},
	{".pem", "private key material"},
	{".key", "private key material"},
}

// forbiddenPathReason returns why path must not be published, or an empty
// string when the path is allowed.
func forbiddenPathReason(path string) string {
	normalized := normalizePath(path)
	if normalized == "" {
		return ""
	}
	segments := strings.Split(normalized, "/")
	for _, segment := range segments {
		for _, directory := range forbiddenDirSegments {
			if strings.EqualFold(segment, directory) {
				return "the internal directory " + directory + " must never be published"
			}
		}
	}
	base := strings.ToLower(segments[len(segments)-1])
	if base == ".env" {
		return "environment files must never be published"
	}
	if strings.HasPrefix(base, ".env.") && base != ".env.example" {
		return "environment files must never be published (only .env.example is allowed)"
	}
	// Thumbs.db is operating system junk, not a local database, and is
	// reported by the editor artifact check with a .gitignore remedy.
	if base == "thumbs.db" {
		return ""
	}
	for _, rule := range forbiddenSuffixes {
		if strings.HasSuffix(base, rule.suffix) {
			return rule.reason + " must never be published"
		}
	}
	return ""
}

// pathInScope reports whether path matches at least one scope pattern.
func pathInScope(scopes []string, path string) bool {
	normalized := normalizePath(path)
	if normalized == "" {
		return false
	}
	for _, scope := range scopes {
		expression, err := compileScopePattern(scope)
		if err != nil {
			continue
		}
		if expression.MatchString(normalized) {
			return true
		}
	}
	return false
}

// compileScopePattern turns a scope glob into an anchored regular expression.
// "**" spans directory separators, "*" stays inside one segment, "?" matches a
// single character, a trailing slash means "everything below", and a pattern
// without wildcards also matches everything below it.
func compileScopePattern(pattern string) (*regexp.Regexp, error) {
	normalized := normalizeScopeGlob(pattern)
	if normalized == "" {
		return nil, errors.New("worktree: empty scope pattern")
	}
	if strings.HasSuffix(normalized, "/") {
		normalized += "**"
	}
	hasWildcard := strings.ContainsAny(normalized, "*?")
	var builder strings.Builder
	// (?s) keeps "." matching file names that contain newlines.
	builder.WriteString("(?s)^")
	for index := 0; index < len(normalized); {
		switch {
		case strings.HasPrefix(normalized[index:], "**/"):
			builder.WriteString("(?:[^/]+/)*")
			index += 3
		case strings.HasPrefix(normalized[index:], "**"):
			builder.WriteString(".*")
			index += 2
		case normalized[index] == '*':
			builder.WriteString("[^/]*")
			index++
		case normalized[index] == '?':
			builder.WriteString("[^/]")
			index++
		default:
			builder.WriteString(regexp.QuoteMeta(string(normalized[index])))
			index++
		}
	}
	if !hasWildcard {
		builder.WriteString("(?:/.*)?")
	}
	builder.WriteString("$")
	return regexp.Compile(builder.String())
}

// normalizePath renders a repository-relative path in the form git reports.
func normalizePath(path string) string {
	// File names may legitimately start or end with whitespace, so only NUL
	// bytes are removed. Trimming whitespace would silently point the checks at
	// a different path.
	normalized := strings.ReplaceAll(path, "\x00", "")
	// On Windows a backslash is a directory separator, so it becomes a slash.
	// On macOS and Linux a backslash is an ordinary file name character:
	// converting it there would let a file named "workbee\evil.txt" in the
	// repository root pass as "workbee/evil.txt" inside the scope.
	normalized = filepath.ToSlash(normalized)
	for strings.HasPrefix(normalized, "./") {
		normalized = normalized[2:]
	}
	normalized = strings.TrimPrefix(normalized, "/")
	return normalized
}

// normalizeScopeGlob renders a scope pattern. Unlike file paths, a pattern may
// be written with Windows separators on any platform, so its backslashes always
// become slashes. Paths reported by git are never converted outside Windows.
func normalizeScopeGlob(pattern string) string {
	return normalizePath(strings.ReplaceAll(pattern, "\\", "/"))
}

// cleanRequestedPath validates a caller supplied path and returns its
// repository relative form. Absolute paths and paths that climb out of the
// repository are rejected so a path outside the worktree can never be staged
// or committed by a publish.
func cleanRequestedPath(raw string) (string, string) {
	trimmed := strings.ReplaceAll(raw, "\x00", "")
	if strings.TrimSpace(trimmed) == "" {
		return "", "the path must not be empty"
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "\\") || filepath.IsAbs(trimmed) || hasWindowsDrivePrefix(trimmed) {
		return "", fmt.Sprintf("absolute path %q is not allowed; pass a path relative to the repository root such as workbee/file.go", raw)
	}
	cleaned := path.Clean(filepath.ToSlash(trimmed))
	if cleaned == "." {
		return "", fmt.Sprintf("path %q points at the repository root; name the files to publish", raw)
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Sprintf("path %q climbs out of the repository; name the files to publish", raw)
	}
	return cleaned, ""
}

// cleanRequestedPaths renders the listed publish paths in their repository
// relative form. Paths that the guardrails reject are dropped here because they
// are already reported as violations before anything is staged.
func cleanRequestedPaths(files []string) []string {
	cleaned := make([]string, 0, len(files))
	for _, raw := range files {
		if path, reason := cleanRequestedPath(raw); reason == "" {
			cleaned = append(cleaned, path)
		}
	}
	return cleaned
}

// hasWindowsDrivePrefix reports whether path starts with a drive letter such as
// "C:", which names an absolute path on Windows.
func hasWindowsDrivePrefix(path string) bool {
	if len(path) < 2 || path[1] != ':' {
		return false
	}
	first := path[0]
	return (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
}

// normalizePaths normalizes a list of paths and drops empty entries.
func normalizePaths(paths []string) []string {
	normalized := make([]string, 0, len(paths))
	for _, path := range paths {
		if value := normalizePath(path); value != "" {
			normalized = append(normalized, value)
		}
	}
	return normalized
}

// mergePaths returns the union of two path lists in first-seen order.
func mergePaths(lists ...[]string) []string {
	seen := map[string]struct{}{}
	merged := make([]string, 0)
	for _, list := range lists {
		for _, path := range list {
			if path == "" {
				continue
			}
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			merged = append(merged, path)
		}
	}
	return merged
}
