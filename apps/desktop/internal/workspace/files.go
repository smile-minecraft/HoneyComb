// Package workspace is the real data behind the Studio deck: the project
// file tree with its git status, file contents and diffs, HTML and Markdown
// previews, the terminal screen model and the pull request list. Every
// function works on a project root on the local disk; nothing here reaches a
// remote service except through the local gh and git commands.
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// Limits of a tree scan and of one file read.
const (
	DefaultMaxEntries = 4000
	DefaultMaxDepth   = 10
	MaxFileBytes      = 1 << 20
	gitTimeout        = 5 * time.Second
)

// ErrOutsideRoot reports a path that escapes the project root.
var ErrOutsideRoot = errors.New("workspace: path escapes the project root")

// ErrBinaryFile reports a file the editor cannot show as text.
var ErrBinaryFile = errors.New("workspace: file is not text")

// skippedDirs are directories a tree scan never descends into.
var skippedDirs = map[string]bool{
	".git": true, "node_modules": true, ".honeycomb": true, ".smilework": true, ".workbee": true,
	".ultrawork": true, ".project-doc": true, "dist": true, "build": true, ".idea": true, ".vscode": true,
	".DS_Store": true, "__pycache__": true, "target": true,
}

// ScanOptions bounds a tree scan.
type ScanOptions struct {
	MaxEntries int
	MaxDepth   int
}

// Tree is one scan of a project root.
type Tree struct {
	Root      string
	Entries   []deck.FileEntry
	Truncated bool
	Git       bool
	// Branch is the checked out branch, or the short commit of a detached
	// HEAD. It is empty outside a git worktree and before the first commit.
	Branch string
}

// Scan walks root into deck file entries, directories before files, and
// marks each file with its git status when root is inside a git worktree.
func Scan(ctx context.Context, root string, opts ScanOptions) (Tree, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return Tree{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Tree{}, err
	}
	if !info.IsDir() {
		return Tree{}, fmt.Errorf("workspace: %s is not a directory", abs)
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = DefaultMaxEntries
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = DefaultMaxDepth
	}
	status, git := GitStatus(ctx, abs)
	tree := Tree{Root: abs, Git: git}
	if git {
		tree.Branch = GitBranch(ctx, abs)
	}
	stop := errors.New("stop")
	walkErr := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == abs {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == abs {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, relErr := filepath.Rel(abs, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if skippedDirs[name] || strings.Count(rel, "/") >= opts.MaxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() || name == ".DS_Store" {
			return nil
		}
		// A worktree keeps the pointer to its git directory in a file named
		// .git, which is no file of the project: a tree that listed it offered
		// the person a row they could neither read nor diff.
		if name == ".git" || !plainPathName(rel) {
			return nil
		}
		if len(tree.Entries) >= opts.MaxEntries {
			tree.Truncated = true
			return stop
		}
		tree.Entries = append(tree.Entries, deck.FileEntry{Path: rel, Status: status[rel]})
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, stop) {
		return tree, walkErr
	}
	// A changed path the walk did not list is still part of the work tree: a
	// deleted file, or a submodule git keeps as one entry. They join the list
	// after the walk, so the files a pull request flow commits from hold them.
	walked := make(map[string]bool, len(tree.Entries))
	for _, entry := range tree.Entries {
		walked[entry.Path] = true
	}
	for path, st := range status {
		if walked[path] || skippedPath(path) || !plainPathName(path) {
			continue
		}
		tree.Entries = append(tree.Entries, deck.FileEntry{Path: path, Status: st})
	}
	sort.SliceStable(tree.Entries, func(i, j int) bool { return tree.Entries[i].Path < tree.Entries[j].Path })
	return tree, nil
}

// GitStatus reads the porcelain status of a worktree, keyed by slash paths
// relative to root. ok is false when root is not in a git worktree or git is
// not installed.
func GitStatus(ctx context.Context, root string) (map[string]deck.FileStatus, bool) {
	out, err := runGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return map[string]deck.FileStatus{}, false
	}
	prefix, err := runGit(ctx, root, "rev-parse", "--show-prefix")
	if err != nil {
		return map[string]deck.FileStatus{}, false
	}
	base := strings.TrimSpace(string(prefix))
	status := map[string]deck.FileStatus{}
	records := strings.Split(string(out), "\x00")
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		code, path := record[:2], record[3:]
		if code[0] == 'R' || code[0] == 'C' {
			i++
		}
		if base != "" {
			if !strings.HasPrefix(path, base) {
				continue
			}
			path = strings.TrimPrefix(path, base)
		}
		status[path] = statusFor(code)
	}
	return status, true
}

// GitBranch names what HEAD of a worktree points at: a branch, or the short
// commit of a detached HEAD.
func GitBranch(ctx context.Context, root string) string {
	if out, err := runGit(ctx, root, "symbolic-ref", "--short", "--quiet", "HEAD"); err == nil {
		return strings.TrimSpace(string(out))
	}
	out, err := runGit(ctx, root, "rev-parse", "--short", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// skippedPath reports whether a slash path lies in a directory scans skip.
func skippedPath(path string) bool {
	segments := strings.Split(path, "/")
	for _, segment := range segments[:len(segments)-1] {
		if skippedDirs[segment] {
			return true
		}
	}
	return false
}

// plainPathName reports a path a file tree can carry. One name outside that
// set, a control character in a name a script wrote, is no reason for the
// whole tree to go missing: the scan leaves that entry out and lists the rest.
func plainPathName(path string) bool {
	if path == "" || strings.ContainsRune(path, '\\') || strings.ContainsRune(path, ':') || strings.HasPrefix(path, "/") {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// statusFor maps a two-letter porcelain code onto a deck file status.
func statusFor(code string) deck.FileStatus {
	switch {
	case code == "??":
		return deck.FileStatusUntracked
	case strings.ContainsRune(code, 'D'):
		return deck.FileStatusDeleted
	case strings.ContainsRune(code, 'A'):
		return deck.FileStatusAdded
	default:
		return deck.FileStatusModified
	}
}

// Resolve joins a slash path onto root and refuses anything that escapes it,
// including through a symlink.
func Resolve(root, rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", ErrOutsideRoot
	}
	// A UI path is slash-separated and relative to root. Both a leading slash
	// and a Windows rooted or drive path name a location outside root, so they
	// are refused the same way on every host.
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", ErrOutsideRoot
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" ||
		clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", ErrOutsideRoot
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootAbs, clean)
	realRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		inside, relErr := filepath.Rel(realRoot, real)
		if relErr != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return "", ErrOutsideRoot
		}
	}
	return full, nil
}

// ReadText reads one text file of the project, refusing binaries and files
// larger than MaxFileBytes.
func ReadText(root, rel string) (string, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("workspace: %s is a directory", rel)
	}
	if info.Size() > MaxFileBytes {
		return "", fmt.Errorf("workspace: %s is larger than %d bytes", rel, MaxFileBytes)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if !IsText(data) {
		return "", ErrBinaryFile
	}
	return string(data), nil
}

// IsText reports whether data reads as UTF-8 text.
func IsText(data []byte) bool {
	sample := data
	if len(sample) > 8000 {
		sample = sample[:8000]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	for len(sample) > 0 {
		r, size := utf8.DecodeRune(sample)
		if r == utf8.RuneError && size == 1 {
			return len(sample) < 4
		}
		sample = sample[size:]
	}
	return true
}

// FileDiff is the before and after text of one changed file.
type FileDiff struct {
	Path   string
	Status deck.FileStatus
	Old    string
	New    string
}

// Diff reads the HEAD version and the working version of one file. An
// untracked file has no old text and a deleted file no new text.
func Diff(ctx context.Context, root, rel string) (FileDiff, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return FileDiff{}, err
	}
	diff := FileDiff{Path: rel, Status: deck.FileStatusModified}
	head, headErr := runGit(ctx, filepath.Dir(full), "show", "HEAD:./"+filepath.Base(full))
	if headErr == nil {
		if !IsText(head) {
			return FileDiff{}, ErrBinaryFile
		}
		diff.Old = string(head)
	} else {
		diff.Status = deck.FileStatusUntracked
	}
	current, err := os.ReadFile(full)
	switch {
	case err == nil:
		if !IsText(current) {
			return FileDiff{}, ErrBinaryFile
		}
		diff.New = string(current)
	case errors.Is(err, os.ErrNotExist) && headErr == nil:
		diff.Status = deck.FileStatusDeleted
	default:
		return FileDiff{}, err
	}
	if headErr == nil && diff.Status == deck.FileStatusModified && diff.Old == diff.New {
		diff.Status = deck.FileStatusUnchanged
	}
	return diff, nil
}

// Changed lists the changed files of a worktree in path order.
func Changed(ctx context.Context, root string) ([]deck.FileEntry, error) {
	status, ok := GitStatus(ctx, root)
	if !ok {
		return nil, errors.New("workspace: not a git worktree or git is not installed")
	}
	out := make([]deck.FileEntry, 0, len(status))
	for path, st := range status {
		if skippedPath(path) {
			continue
		}
		out = append(out, deck.FileEntry{Path: path, Status: st})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// runGit runs one git command in dir with a bounded time.
func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	return runCommand(ctx, dir, "git", "", args...)
}
