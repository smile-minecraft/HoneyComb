package worktree

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultMaxNewFileBytes is the default per-file size limit for new files.
	DefaultMaxNewFileBytes int64 = 1 << 20
	// DefaultMaxNewFiles is the default limit of new files in one change.
	DefaultMaxNewFiles = 300
)

// generatedDirNames are directory names that almost always hold caches or
// build output.
var generatedDirNames = []string{
	"node_modules",
	".gocache",
	"__pycache__",
	".pytest_cache",
	".mypy_cache",
	".ruff_cache",
	".gradle",
	".venv",
	"venv",
	".tox",
	".nox",
	".cache",
	".next",
	".nuxt",
	".parcel-cache",
	".turbo",
	".svelte-kit",
	".terraform",
	".serverless",
	".yarn",
	".pnp",
	".eggs",
}

// genericBuildDirNames are shared names that may legitimately be tracked in a
// repository. They are only flagged when HEAD does not already track files
// below them.
var genericBuildDirNames = []string{"target", "build", "dist", "out", "bin", "obj"}

// editorDirNames are editor specific state directories.
var editorDirNames = []string{".idea", ".vscode", ".vs", ".history"}

// editorFileNames are operating system and editor junk files.
var editorFileNames = map[string]string{
	".ds_store":   ".DS_Store",
	"thumbs.db":   "Thumbs.db",
	"desktop.ini": "desktop.ini",
	".directory":  ".directory",
}

// editorFileSuffixes are editor temporary or backup suffixes.
var editorFileSuffixes = map[string]string{
	".swp":  "*.swp",
	".swo":  "*.swo",
	".swx":  "*.swx",
	".orig": "*.orig",
	".rej":  "*.rej",
	".tmp":  "*.tmp",
	"~":     "*~",
}

// artifactChecker evaluates the new file guardrails of one request.
type artifactChecker struct {
	ctx      context.Context
	git      GitRunner
	dir      string
	maxBytes int64
	maxFiles int
	tracked  map[string]bool
}

// newArtifactChecker applies the documented defaults to request limits.
func newArtifactChecker(ctx context.Context, git GitRunner, dir string, maxBytes int64, maxFiles int) *artifactChecker {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxNewFileBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxNewFiles
	}
	return &artifactChecker{
		ctx:      ctx,
		git:      git,
		dir:      dir,
		maxBytes: maxBytes,
		maxFiles: maxFiles,
		tracked:  map[string]bool{},
	}
}

// check reports every new file violation of change.
func (c *artifactChecker) check(change FileChange) []GuardViolation {
	var violations []GuardViolation
	normalized := normalizePath(change.Path)
	segments := strings.Split(normalized, "/")
	if len(segments) == 0 {
		return violations
	}
	base := strings.ToLower(segments[len(segments)-1])
	directories := segments[:len(segments)-1]

	if name, fix := editorFileName(base); name != "" {
		violations = append(violations, GuardViolation{
			Code:    CodeEditorArtifact,
			Path:    change.Path,
			Message: fmt.Sprintf("new file %q is an editor or operating system junk file (%s); delete it and add %s to .gitignore", change.Path, name, fix),
		})
	}
	if kind, directory := c.matchDirectory(directories); kind != "" {
		code := CodeCacheArtifact
		what := "generated cache or build directory"
		if kind == "editor" {
			code = CodeEditorArtifact
			what = "editor state directory"
		}
		violations = append(violations, GuardViolation{
			Code:    code,
			Path:    change.Path,
			Message: fmt.Sprintf("new file %q is inside the %s %q; delete it and add %s/ to .gitignore", change.Path, what, directory, directory),
		})
	}

	fullPath := filepath.Join(c.dir, filepath.FromSlash(change.Path))
	info, err := os.Lstat(fullPath)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		// Submodules, symlinks and deleted paths have no regular file payload
		// to size or sniff.
		return violations
	}
	if info.Size() > c.maxBytes {
		violations = append(violations, GuardViolation{
			Code: CodeOversizedFile,
			Path: change.Path,
			Message: fmt.Sprintf("new file %q is %s, above the %s limit for new files; remove it, add it to .gitignore, or allow it with allowFiles: [{\"path\": %q, \"reason\": \"...\"}]",
				change.Path, humanBytes(info.Size()), humanBytes(c.maxBytes), change.Path),
		})
	}
	if kind := executableBinaryKind(fullPath, info); kind != "" {
		violations = append(violations, GuardViolation{
			Code: CodeBinaryFile,
			Path: change.Path,
			Message: fmt.Sprintf("new file %q starts with a %s executable header; delete the built binary or add it to .gitignore, or allow it with allowFiles: [{\"path\": %q, \"reason\": \"...\"}]",
				change.Path, kind, change.Path),
		})
	}
	return violations
}

// matchDirectory returns the first generated or editor directory. Cache
// specific directory names always match. Directories whose name is generically
// shared with source trees (target, build, dist, ...) are exempt when HEAD
// tracks files below them.
func (c *artifactChecker) matchDirectory(directories []string) (string, string) {
	for index, segment := range directories {
		lower := strings.ToLower(segment)
		prefix := strings.Join(directories[:index+1], "/")
		if isGeneratedDirectory(lower) {
			// Cache specific names (node_modules, .gocache, go-build, ...)
			// always mark generated content, even when an earlier commit
			// already tracked files inside them.
			return "cache", prefix
		}
		if containsName(genericBuildDirNames, lower) {
			// target, build, dist and similar names may be legitimate
			// source directories. Only exempt them when HEAD already
			// tracks files below the directory.
			if c.directoryTracked(prefix) {
				continue
			}
			return "cache", prefix
		}
		if containsName(editorDirNames, lower) {
			return "editor", prefix
		}
	}
	return "", ""
}

func isGeneratedDirectory(lower string) bool {
	if containsName(generatedDirNames, lower) {
		return true
	}
	if strings.HasPrefix(lower, "go-build") {
		return true
	}
	return strings.HasSuffix(lower, ".egg-info") || strings.HasSuffix(lower, ".xcuserstate")
}

func containsName(names []string, candidate string) bool {
	for _, name := range names {
		if name == candidate {
			return true
		}
	}
	return false
}

// pathTracked reports whether HEAD already tracks exactly relPath. A path that
// a caller listed explicitly but the status scan does not report is a
// modification when HEAD tracks it and a new file otherwise.
func (c *artifactChecker) pathTracked(relPath string) bool {
	res, err := c.git.Run(c.ctx, c.dir, "--literal-pathspecs", "ls-tree", "--name-only", "-z", "HEAD", "--", relPath)
	if err != nil {
		return false
	}
	for _, path := range parseZList(res.Stdout) {
		if path == relPath {
			return true
		}
	}
	return false
}

// directoryTracked reports whether HEAD tracks any file below relDir. It is
// only consulted for generic build directory names.
func (c *artifactChecker) directoryTracked(relDir string) bool {
	if tracked, ok := c.tracked[relDir]; ok {
		return tracked
	}
	// Literal pathspecs keep glob characters in directory names from matching
	// unrelated files, and the trailing -- keeps the path out of options.
	res, err := c.git.Run(c.ctx, c.dir, "--literal-pathspecs", "ls-tree", "-r", "--name-only", "-z", "HEAD", "--", relDir)
	tracked := err == nil && len(parseZList(res.Stdout)) > 0
	c.tracked[relDir] = tracked
	return tracked
}

// editorFileName matches operating system and editor junk names.
func editorFileName(base string) (string, string) {
	if name, ok := editorFileNames[base]; ok {
		return name, name
	}
	if strings.HasPrefix(base, "._") {
		return "AppleDouble file", "._*"
	}
	for suffix, pattern := range editorFileSuffixes {
		if strings.HasSuffix(base, suffix) {
			return pattern, pattern
		}
	}
	return "", ""
}

// executableBinaryKind sniffs ELF, Mach-O and PE headers. Non regular files
// are skipped so symlinks are never followed to their target.
func executableBinaryKind(fullPath string, info os.FileInfo) string {
	if !info.Mode().IsRegular() {
		return ""
	}
	file, err := os.Open(fullPath)
	if err != nil {
		return ""
	}
	defer file.Close()
	header := make([]byte, 512)
	read, _ := io.ReadFull(file, header)
	header = header[:read]
	if read >= 4 {
		switch {
		case header[0] == 0x7f && header[1] == 'E' && header[2] == 'L' && header[3] == 'F':
			return "ELF"
		case isMachOMagic(header[:4]):
			return "Mach-O"
		}
	}
	if read >= 2 && header[0] == 'M' && header[1] == 'Z' {
		if read >= 0x40 {
			offset := int64(binary.LittleEndian.Uint32(header[0x3c:0x40]))
			pe := make([]byte, 4)
			if offset > 0 {
				if _, err := file.ReadAt(pe, offset); err == nil && string(pe) == "PE\x00\x00" {
					return "PE"
				}
			}
		}
		return ""
	}
	return ""
}

func isMachOMagic(magic []byte) bool {
	patterns := [][4]byte{
		{0xfe, 0xed, 0xfa, 0xce},
		{0xfe, 0xed, 0xfa, 0xcf},
		{0xce, 0xfa, 0xed, 0xfe},
		{0xcf, 0xfa, 0xed, 0xfe},
		{0xca, 0xfe, 0xba, 0xbe},
		{0xbe, 0xba, 0xfe, 0xca},
		{0xca, 0xfe, 0xba, 0xbf},
		{0xbf, 0xba, 0xfe, 0xca},
	}
	for _, pattern := range patterns {
		if len(magic) >= 4 && magic[0] == pattern[0] && magic[1] == pattern[1] && magic[2] == pattern[2] && magic[3] == pattern[3] {
			return true
		}
	}
	return false
}

// humanBytes renders a compact human readable byte count.
func humanBytes(size int64) string {
	const (
		kibi = 1024
		mebi = 1024 * kibi
	)
	switch {
	case size >= mebi:
		return fmt.Sprintf("%.1f MiB", float64(size)/float64(mebi))
	case size >= kibi:
		return fmt.Sprintf("%.1f KiB", float64(size)/float64(kibi))
	default:
		return fmt.Sprintf("%d bytes", size)
	}
}
