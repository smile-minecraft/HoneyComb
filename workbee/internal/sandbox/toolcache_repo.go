package sandbox

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// toolCacheGitDirPrefix starts the pointer a linked worktree stores in its
	// .git file.
	toolCacheGitDirPrefix = "gitdir:"
	// toolCacheGitFileLimit bounds the bytes read from .git and commondir.
	// Both files hold a single short path.
	toolCacheGitFileLimit = 8192
	// toolCacheGitCommonDirName and toolCacheGitWorktreesName describe the git
	// worktree metadata layout: <commonGitDir>/worktrees/<name>.
	toolCacheGitCommonDirName = "commondir"
	toolCacheGitWorktreesName = "worktrees"
)

// toolCacheRepoRoot resolves the shared repository identity of a worktree root.
// A linked git worktree keeps a gitdir: pointer in .git and shares the git
// directory of the main repository through commondir, so normalizing it lets
// the main worktree and every linked worktree derive one cache key. Plain
// directories, main worktrees (a .git directory) and unreadable, corrupt or
// escaping pointers fall back to the worktree root itself, which keeps the
// per-directory cache key used before.
func toolCacheRepoRoot(worktreeRoot string) string {
	identity, ok := resolveToolCacheRepoRoot(worktreeRoot)
	if !ok {
		return worktreeRoot
	}
	return identity
}

func resolveToolCacheRepoRoot(worktreeRoot string) (string, bool) {
	root := filepath.Clean(worktreeRoot)
	if root == "" || root == "." || !filepath.IsAbs(root) {
		return "", false
	}
	// Only a regular .git file marks a linked worktree: a .git directory is a
	// main worktree, and a symlinked .git is never followed.
	dotGit := filepath.Join(root, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", false
	}
	gitDir, ok := readToolCacheGitDir(dotGit, root)
	if !ok {
		return "", false
	}
	commonGitDir, ok := readToolCacheGitCommonDir(gitDir)
	if !ok {
		return "", false
	}
	return toolCacheRepoIdentity(commonGitDir)
}

// readToolCacheGitDir parses the gitdir pointer of a linked worktree. A
// relative pointer is resolved against the worktree root and the result must be
// an existing real directory.
func readToolCacheGitDir(dotGit, worktreeRoot string) (string, bool) {
	data, err := readToolCacheFile(dotGit, toolCacheGitFileLimit)
	if err != nil {
		return "", false
	}
	line := firstToolCacheGitLine(data)
	if !strings.HasPrefix(line, toolCacheGitDirPrefix) {
		return "", false
	}
	target, ok := resolveToolCacheGitPath(strings.TrimPrefix(line, toolCacheGitDirPrefix), worktreeRoot)
	if !ok {
		return "", false
	}
	return canonicalToolCacheRepoDir(target)
}

// readToolCacheGitCommonDir resolves the shared git directory of a linked
// worktree. git records it in <gitDir>/commondir relative to the worktree git
// directory; without that file the <commonGitDir>/worktrees/<name> layout
// still names the shared directory as the parent of the worktrees directory.
func readToolCacheGitCommonDir(gitDir string) (string, bool) {
	if target, ok := toolCacheGitCommonDirFile(gitDir); ok {
		return target, true
	}
	parent := filepath.Dir(gitDir)
	if filepath.Base(parent) != toolCacheGitWorktreesName {
		return "", false
	}
	return canonicalToolCacheRepoDir(filepath.Dir(parent))
}

func toolCacheGitCommonDirFile(gitDir string) (string, bool) {
	data, err := readToolCacheFile(filepath.Join(gitDir, toolCacheGitCommonDirName), toolCacheGitFileLimit)
	if err != nil {
		return "", false
	}
	target, ok := resolveToolCacheGitPath(firstToolCacheGitLine(data), gitDir)
	if !ok {
		return "", false
	}
	return canonicalToolCacheRepoDir(target)
}

// toolCacheRepoIdentity maps a shared git directory to the cache identity of
// its repository. A regular repository keeps its git directory inside the main
// worktree, so the main worktree root is the identity: the main worktree and
// all of its linked worktrees then produce the same cache key, and the main
// worktree keeps the cache directory name it already had. Repositories without
// that layout (a bare repository or a separate git directory) fall back to the
// shared git directory itself, which all of their worktrees resolve to.
func toolCacheRepoIdentity(commonGitDir string) (string, bool) {
	if filepath.Base(commonGitDir) == ".git" {
		if mainRoot, ok := canonicalToolCacheRepoDir(filepath.Dir(commonGitDir)); ok {
			return mainRoot, true
		}
	}
	return commonGitDir, true
}

// firstToolCacheGitLine returns the trimmed first line of a git pointer file.
func firstToolCacheGitLine(data []byte) string {
	line := string(data)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	return strings.TrimSpace(line)
}

// resolveToolCacheGitPath resolves a pointer value against base. Values that
// are empty or carry a NUL byte are rejected instead of being repaired.
func resolveToolCacheGitPath(raw, base string) (string, bool) {
	target := strings.TrimSpace(raw)
	if target == "" || strings.ContainsRune(target, 0) {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(base, target)
	}
	return filepath.Clean(target), true
}

// canonicalToolCacheRepoDir resolves a git metadata directory to a stable real
// path. Anything that is not an existing directory, and anything that resolves
// to a filesystem root, is rejected so a hostile pointer cannot widen the key.
func canonicalToolCacheRepoDir(path string) (string, bool) {
	if path == "" || strings.ContainsRune(path, 0) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	resolved = filepath.Clean(resolved)
	if resolved == string(filepath.Separator) || resolved == filepath.VolumeName(resolved)+string(filepath.Separator) {
		return "", false
	}
	info, err := os.Lstat(resolved)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", false
	}
	return resolved, true
}
