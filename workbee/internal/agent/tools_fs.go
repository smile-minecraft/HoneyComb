package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Filesystem tool limits.
const (
	// maxReadBytes bounds one read tool result.
	maxReadBytes = 64 << 10
	// maxReadLines bounds the number of numbered lines one read returns.
	maxReadLines = 2000
	// defaultGrepResults and maxGrepResults bound grep output.
	defaultGrepResults = 50
	maxGrepResults     = 500
	// defaultGlobResults and maxGlobResults bound glob output.
	defaultGlobResults = 200
	maxGlobResults     = 1000
	// maxSearchedFileBytes skips files that are too large to search cheaply.
	maxSearchedFileBytes = 2 << 20
	// maxSnippetBytes caps one matched line in grep output.
	maxSnippetBytes = 400
)

// skippedWalkDirs are directory names grep and glob never descend into.
var skippedWalkDirs = map[string]struct{}{
	".git":            {},
	"node_modules":    {},
	"vendor":          {},
	"dist":            {},
	"build":           {},
	".next":           {},
	"target":          {},
	".venv":           {},
	"__pycache__":     {},
	".idea":           {},
	".go-build-cache": {},
}

// Filesystem tool schemas.
var (
	readSchema   = json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path inside the worktree, relative or absolute."},"startLine":{"type":"integer","minimum":1,"description":"First line to return, 1 based."},"endLine":{"type":"integer","minimum":1,"description":"Last line to return, inclusive."}},"required":["path"]}`)
	grepSchema   = json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Regular expression, or literal text when fixedStrings is true."},"path":{"type":"string","description":"Directory or file to search. Defaults to the worktree root."},"glob":{"type":"string","description":"Only search files whose base name matches this glob."},"maxResults":{"type":"integer","minimum":1,"description":"Maximum number of matching lines to return."},"fixedStrings":{"type":"boolean","description":"Treat query as literal text instead of a regular expression."},"caseSensitive":{"type":"boolean","description":"Match case sensitively. Defaults to false."}},"required":["query"]}`)
	globSchema   = json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Glob pattern. Use ** to cross directory boundaries."},"path":{"type":"string","description":"Directory to start from. Defaults to the worktree root."},"maxResults":{"type":"integer","minimum":1,"description":"Maximum number of paths to return."}},"required":["pattern"]}`)
	writeSchema  = json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path inside the worktree and inside the scope paths."},"content":{"type":"string","description":"Complete file content."}},"required":["path","content"]}`)
	editSchema   = json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path inside the worktree and inside the scope paths."},"edits":{"type":"array","description":"Exact text replacements applied in order.","items":{"type":"object","properties":{"oldText":{"type":"string","description":"Exact text to replace, including indentation."},"newText":{"type":"string","description":"Replacement text."},"replaceAll":{"type":"boolean","description":"Replace every occurrence instead of requiring a unique match."}},"required":["oldText","newText"]}}},"required":["path","edits"]}`)
	deleteSchema = json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"File or empty directory to remove."}},"required":["path"]}`)
)

// registerCoreTools registers the tools of the session role. The worker and the
// reviewer share the read-only tools and differ only in the write tools, which
// are never registered for a reviewer.
func (s *Session) registerCoreTools() error {
	catalog := map[string]*Tool{
		ToolRead: {
			Name:        ToolRead,
			Description: "Read a workspace file with line numbers. Use startLine and endLine to page through a large file.",
			Parameters:  readSchema,
			ReadOnly:    true,
			handler:     s.toolRead,
		},
		ToolGrep: {
			Name:        ToolGrep,
			Description: "Search the workspace for a regular expression and return matching lines as path:line: text.",
			Parameters:  grepSchema,
			ReadOnly:    true,
			handler:     s.toolGrep,
		},
		ToolGlob: {
			Name:        ToolGlob,
			Description: "List workspace paths that match a glob pattern.",
			Parameters:  globSchema,
			ReadOnly:    true,
			handler:     s.toolGlob,
		},
		ToolWrite: {
			Name:        ToolWrite,
			Description: "Create or replace a workspace file with the supplied content.",
			Parameters:  writeSchema,
			ReadOnly:    false,
			handler:     s.toolWrite,
		},
		ToolEdit: {
			Name:        ToolEdit,
			Description: "Replace exact text inside a workspace file. Each oldText must match once, unless replaceAll is set.",
			Parameters:  editSchema,
			ReadOnly:    false,
			handler:     s.toolEdit,
		},
		ToolDelete: {
			Name:        ToolDelete,
			Description: "Delete a workspace file or an empty directory.",
			Parameters:  deleteSchema,
			ReadOnly:    false,
			handler:     s.toolDelete,
		},
	}
	if s.cfg.Role == protocol.RoleReviewer {
		catalog = s.withReviewTools(catalog)
	} else {
		catalog = s.withWorkerTools(catalog)
	}
	for _, name := range RoleTools(s.cfg.Role) {
		tool, ok := catalog[name]
		if !ok {
			return fmt.Errorf("%w: role %q has no definition for tool %q", ErrInvalidConfig, s.cfg.Role, name)
		}
		if err := s.registry.register(tool); err != nil {
			return err
		}
	}
	if s.careful != nil {
		return s.registry.register(s.riskListTool())
	}
	return nil
}

// withWorkerTools adds the worker-only tools to a catalog.
func (s *Session) withWorkerTools(catalog map[string]*Tool) map[string]*Tool {
	catalog[ToolRunPreset] = &Tool{
		Name:        ToolRunPreset,
		Description: "Run an allowlisted command through the sandbox and return its exit code, stdout and stderr.",
		Parameters:  runPresetSchema,
		ReadOnly:    false,
		handler:     s.toolRunPreset,
	}
	catalog[ToolCodemode] = &Tool{
		Name:        ToolCodemode,
		Description: "Run a CodeMode script over the tool registry to analyse many files in one step. Use tools.search to discover tools and tools.exec to call them.",
		Parameters:  codemodeSchema,
		ReadOnly:    false,
		handler:     s.toolCodemode,
	}
	catalog[ToolPublishPR] = &Tool{
		Name:        ToolPublishPR,
		Description: "Commit the scoped change in the worktree, push the head branch and open a draft or ready pull request. It never merges. Preflight (gh CLI, login, GitHub remote) runs before the first commit or push. Use preview: true first to inspect the files, the client preflight and the guardrail violations without changing anything.",
		Parameters:  publishSchema,
		ReadOnly:    false,
		handler:     s.toolPublishPR,
	}
	catalog[ToolSyncBase] = &Tool{
		Name:        ToolSyncBase,
		Description: "Fetch the remote base branch and merge it into the current branch without rebasing, resetting or force pushing. Dirty changes need commitMessage and pass the publish checks first. Conflicts keep the merge open: edit the conflicted files, then call action finish with resolvedFiles listing every conflicted path, because the worker cannot run git add and syncBase stages the listed paths itself. Other worktree changes stay out of the merge commit. Conflicted files outside scopePaths can only be aborted and reported.",
		Parameters:  syncBaseSchema,
		ReadOnly:    false,
		handler:     s.toolSyncBase,
	}
	return catalog
}

// withReviewTools adds the reviewer-only tools to a catalog.
func (s *Session) withReviewTools(catalog map[string]*Tool) map[string]*Tool {
	catalog[ToolRunPreset] = &Tool{
		Name:        ToolRunPreset,
		Description: "Run a read-only allowlisted command through the sandbox and return its exit code, stdout and stderr.",
		Parameters:  runPresetSchema,
		ReadOnly:    true,
		handler:     s.toolRunPreset,
	}
	catalog[ToolCodemode] = &Tool{
		Name:        ToolCodemode,
		Description: "Run a read-only CodeMode script over the tool registry. Write tools are unavailable.",
		Parameters:  codemodeSchema,
		ReadOnly:    true,
		handler:     s.toolCodemode,
	}
	catalog[ToolSubmitReview] = &Tool{
		Name:        ToolSubmitReview,
		Description: "Submit the structured review verdict with one finding per defect. Call it exactly once to finish the review.",
		Parameters:  submitReviewSchema,
		ReadOnly:    true,
		handler:     s.toolSubmitReview,
	}
	return catalog
}

// decodeArgs decodes tool arguments. Empty arguments decode to zero values.
func decodeArgs(call Call, target any) error {
	trimmed := strings.TrimSpace(string(call.Args))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(trimmed), target); err != nil {
		return fmt.Errorf("%s arguments are not valid JSON: %v", call.Name, err)
	}
	return nil
}

// checkPath resolves path through the sandbox policy. A denied path is a policy
// denial, so the loop counts it instead of reporting a plain tool failure.
func (s *Session) checkPath(tool, path string, write bool) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("%s requires a path", tool)
	}
	resolved, err := s.sandbox.Policy().CheckPath(trimmed, write)
	if err != nil {
		return "", &PolicyDenyError{Tool: tool, Reason: err.Error()}
	}
	if write && s.careful != nil {
		if top, _, _ := strings.Cut(s.relativePath(resolved), "/"); strings.EqualFold(top, ".git") {
			return "", &PolicyDenyError{Tool: tool, Reason: "careful mode does not let the repository settings change"}
		}
	}
	return resolved, nil
}

// relativePath renders a resolved path relative to the worktree root.
func (s *Session) relativePath(resolved string) string {
	root := s.sandbox.Policy().WorktreeRoot
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return filepath.ToSlash(resolved)
	}
	return filepath.ToSlash(rel)
}

// toolRead implements the read tool.
func (s *Session) toolRead(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Path      string `json:"path"`
		StartLine int    `json:"startLine"`
		EndLine   int    `json:"endLine"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	resolved, err := s.checkPath(ToolRead, args.Path, false)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return Result{Text: "read failed: " + err.Error(), IsError: true}, nil
	}
	if info.IsDir() {
		return Result{Text: fmt.Sprintf("read failed: %s is a directory; use glob or grep", args.Path), IsError: true}, nil
	}
	data, err := readCapped(resolved, maxReadBytes)
	if err != nil {
		return Result{Text: "read failed: " + err.Error(), IsError: true}, nil
	}
	if bytesContainNUL(data) {
		return Result{Text: fmt.Sprintf("read failed: %s looks like a binary file", args.Path), IsError: true}, nil
	}

	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	rel := s.relativePath(resolved)
	start := args.StartLine
	if start < 1 {
		start = 1
	}
	if start > len(lines) {
		return Result{
			Text:    fmt.Sprintf("read failed: %s has %d lines, startLine %d is past the end", rel, len(lines), start),
			IsError: true,
		}, nil
	}
	end := args.EndLine
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	if end < start {
		end = start
	}
	if end-start+1 > maxReadLines {
		end = start + maxReadLines - 1
	}

	var out strings.Builder
	written := 0
	truncatedAt := 0
	for line := start; line <= end; line++ {
		entry := fmt.Sprintf("%d\t%s\n", line, lines[line-1])
		if written+len(entry) > maxReadBytes {
			truncatedAt = line
			break
		}
		out.WriteString(entry)
		written += len(entry)
	}
	if truncatedAt > 0 {
		fmt.Fprintf(&out, "[output truncated at %d bytes at line %d; continue from startLine %d]\n",
			maxReadBytes, truncatedAt, truncatedAt)
	} else if end < len(lines) {
		fmt.Fprintf(&out, "[%s has %d lines; continue from startLine %d]\n", rel, len(lines), end+1)
	}
	return Result{Text: out.String()}, nil
}

// toolWrite implements the write tool.
func (s *Session) toolWrite(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	resolved, err := s.checkPath(ToolWrite, args.Path, true)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return Result{Text: "write failed: " + err.Error(), IsError: true}, nil
	}
	if err := os.WriteFile(resolved, []byte(args.Content), 0o644); err != nil {
		return Result{Text: "write failed: " + err.Error(), IsError: true}, nil
	}
	rel := s.relativePath(resolved)
	return Result{
		Text:          fmt.Sprintf("wrote %d bytes to %s", len(args.Content), rel),
		ModifiedFiles: []string{rel},
	}, nil
}

// toolEdit implements the edit tool.
func (s *Session) toolEdit(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Path  string `json:"path"`
		Edits []struct {
			OldText    string `json:"oldText"`
			NewText    string `json:"newText"`
			ReplaceAll bool   `json:"replaceAll"`
		} `json:"edits"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	resolved, err := s.checkPath(ToolEdit, args.Path, true)
	if err != nil {
		return Result{}, err
	}
	rel := s.relativePath(resolved)
	if len(args.Edits) == 0 {
		return Result{Text: "edit failed: no edits were supplied", IsError: true}, nil
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil {
		return Result{Text: "edit failed: " + statErr.Error(), IsError: true}, nil
	}
	data, readErr := os.ReadFile(resolved)
	if readErr != nil {
		return Result{Text: "edit failed: " + readErr.Error(), IsError: true}, nil
	}
	content := string(data)

	replaced := 0
	for index, edit := range args.Edits {
		position := index + 1
		if edit.OldText == "" {
			return Result{Text: fmt.Sprintf("edit %d failed: oldText is empty", position), IsError: true}, nil
		}
		if edit.OldText == edit.NewText {
			return Result{Text: fmt.Sprintf("edit %d failed: oldText and newText are identical", position), IsError: true}, nil
		}
		occurrences := strings.Count(content, edit.OldText)
		switch {
		case occurrences == 0:
			return Result{
				Text:    fmt.Sprintf("edit %d failed: oldText was not found in %s; read the file again and copy the exact text", position, rel),
				IsError: true,
			}, nil
		case occurrences > 1 && !edit.ReplaceAll:
			return Result{
				Text:    fmt.Sprintf("edit %d failed: oldText matches %d times in %s; pass replaceAll or include more context", position, occurrences, rel),
				IsError: true,
			}, nil
		}
		if edit.ReplaceAll {
			content = strings.ReplaceAll(content, edit.OldText, edit.NewText)
			replaced += occurrences
			continue
		}
		content = strings.Replace(content, edit.OldText, edit.NewText, 1)
		replaced++
	}
	if err := os.WriteFile(resolved, []byte(content), info.Mode().Perm()); err != nil {
		return Result{Text: "edit failed: " + err.Error(), IsError: true}, nil
	}
	return Result{
		Text:          fmt.Sprintf("applied %d edits (%d replacements) to %s", len(args.Edits), replaced, rel),
		ModifiedFiles: []string{rel},
	}, nil
}

// toolDelete implements the delete tool.
func (s *Session) toolDelete(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	resolved, err := s.checkPath(ToolDelete, args.Path, true)
	if err != nil {
		return Result{}, err
	}
	rel := s.relativePath(resolved)
	if rel == "." || rel == "" {
		return Result{}, &PolicyDenyError{Tool: ToolDelete, Reason: "the worktree root cannot be deleted"}
	}
	if _, statErr := os.Stat(resolved); statErr != nil {
		return Result{Text: "delete failed: " + statErr.Error(), IsError: true}, nil
	}
	if err := os.Remove(resolved); err != nil {
		return Result{Text: "delete failed: " + err.Error(), IsError: true}, nil
	}
	return Result{Text: "deleted " + rel, ModifiedFiles: []string{rel}}, nil
}

// toolGrep implements the grep tool.
func (s *Session) toolGrep(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Query         string `json:"query"`
		Path          string `json:"path"`
		Glob          string `json:"glob"`
		MaxResults    int    `json:"maxResults"`
		FixedStrings  bool   `json:"fixedStrings"`
		CaseSensitive bool   `json:"caseSensitive"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(args.Query) == "" {
		return Result{}, fmt.Errorf("grep requires a query")
	}
	root := args.Path
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	resolvedRoot, err := s.checkPath(ToolGrep, root, false)
	if err != nil {
		return Result{}, err
	}
	pattern := args.Query
	if args.FixedStrings {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !args.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	matcher, err := regexp.Compile(pattern)
	if err != nil {
		return Result{Text: fmt.Sprintf("grep failed: invalid pattern: %v", err), IsError: true}, nil
	}
	limit := args.MaxResults
	switch {
	case limit <= 0:
		limit = defaultGrepResults
	case limit > maxGrepResults:
		limit = maxGrepResults
	}

	var (
		matches   []string
		truncated bool
	)
	walkErr := filepath.WalkDir(resolvedRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entry.IsDir() {
			if path != resolvedRoot && isSkippedDir(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if args.Glob != "" && !matchesBaseGlob(args.Glob, entry.Name()) {
			return nil
		}
		if info, statErr := entry.Info(); statErr != nil || info.Size() > maxSearchedFileBytes {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || bytesContainNUL(data) {
			return nil
		}
		rel := s.relativePath(path)
		for number, line := range strings.Split(string(data), "\n") {
			if !matcher.MatchString(line) {
				continue
			}
			if len(matches) >= limit {
				truncated = true
				return fs.SkipAll
			}
			matches = append(matches, fmt.Sprintf("%s:%d: %s", rel, number+1, oneLine(line, maxSnippetBytes)))
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.SkipAll) {
		return Result{}, walkErr
	}
	if len(matches) == 0 {
		return Result{Text: "no matches"}, nil
	}
	var out strings.Builder
	out.WriteString(strings.Join(matches, "\n"))
	out.WriteString("\n")
	if truncated {
		fmt.Fprintf(&out, "[stopped after %d matches; narrow the query or raise maxResults]\n", limit)
	}
	return Result{Text: out.String()}, nil
}

// toolGlob implements the glob tool.
func (s *Session) toolGlob(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		MaxResults int    `json:"maxResults"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	pattern := strings.TrimSpace(args.Pattern)
	if pattern == "" {
		return Result{}, fmt.Errorf("glob requires a pattern")
	}
	root := args.Path
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	resolvedRoot, err := s.checkPath(ToolGlob, root, false)
	if err != nil {
		return Result{}, err
	}
	limit := args.MaxResults
	switch {
	case limit <= 0:
		limit = defaultGlobResults
	case limit > maxGlobResults:
		limit = maxGlobResults
	}

	var (
		found     []string
		truncated bool
	)
	walkErr := filepath.WalkDir(resolvedRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entry.IsDir() {
			if path != resolvedRoot && isSkippedDir(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(resolvedRoot, path)
		if relErr != nil {
			return nil
		}
		matched := false
		if strings.Contains(pattern, "/") {
			matched = matchGlobPattern(pattern, filepath.ToSlash(rel))
		} else {
			matched = matchesBaseGlob(pattern, entry.Name())
		}
		if !matched {
			return nil
		}
		if len(found) >= limit {
			truncated = true
			return fs.SkipAll
		}
		found = append(found, s.relativePath(path))
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.SkipAll) {
		return Result{}, walkErr
	}
	if len(found) == 0 {
		return Result{Text: "no paths matched " + pattern}, nil
	}
	sort.Strings(found)
	var out strings.Builder
	out.WriteString(strings.Join(found, "\n"))
	out.WriteString("\n")
	if truncated {
		fmt.Fprintf(&out, "[stopped after %d paths; narrow the pattern or raise maxResults]\n", limit)
	}
	return Result{Text: out.String()}, nil
}

// readCapped reads at most limit bytes of a file.
func readCapped(path string, limit int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		data = data[:limit]
	}
	return data, nil
}

// bytesContainNUL reports whether data looks like a binary payload.
func bytesContainNUL(data []byte) bool {
	limit := len(data)
	if limit > 8192 {
		limit = 8192
	}
	for _, b := range data[:limit] {
		if b == 0 {
			return true
		}
	}
	return false
}

// isSkippedDir reports whether a directory name is never searched.
func isSkippedDir(name string) bool {
	_, skip := skippedWalkDirs[name]
	return skip
}

// matchesBaseGlob reports whether a base name matches a simple glob.
func matchesBaseGlob(pattern, name string) bool {
	matched, err := filepath.Match(pattern, name)
	return err == nil && matched
}

// matchGlobPattern matches a slash separated pattern against a relative path.
// A "**" segment matches zero or more path segments.
func matchGlobPattern(pattern, rel string) bool {
	return matchGlobSegments(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

// matchGlobSegments matches pattern segments against path segments.
func matchGlobSegments(pattern, path []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for i := 0; i <= len(path); i++ {
				if matchGlobSegments(pattern[1:], path[i:]) {
					return true
				}
			}
			return false
		}
		if len(path) == 0 {
			return false
		}
		matched, err := filepath.Match(pattern[0], path[0])
		if err != nil || !matched {
			return false
		}
		pattern = pattern[1:]
		path = path[1:]
	}
	return len(path) == 0
}
