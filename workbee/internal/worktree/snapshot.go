package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FileSnapshot is the content of every file of a worktree git does not ignore,
// as digests. It is read from disk each time and never from the git index, so
// neither a file time that was put back nor an index entry marked unchanged
// can hide an edit.
type FileSnapshot struct {
	// Fingerprint identifies the whole content.
	Fingerprint string
	// Files maps a slash separated path to the digest of its content. The
	// inline tests of a Rust file have an entry of their own, see InlineTests.
	Files map[string]string
}

// InlineTests is appended to the path of a source file that carries its unit
// tests in the same file, to name the part that holds the tests.
const InlineTests = "#inline-tests"

// rustTestMarker opens the unit tests of a Rust file, by convention at its end.
var rustTestMarker = []byte("#[cfg(test)]")

// SnapshotFiles reads the content of every tracked and untracked file below dir
// that git does not ignore.
func SnapshotFiles(ctx context.Context, git GitRunner, dir string) (*FileSnapshot, error) {
	res, err := gitOrCLI(git).Run(ctx, dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("worktree: list the files of %s: %w", dir, err)
	}
	snapshot := &FileSnapshot{Files: map[string]string{}}
	for _, path := range parseZList(res.Stdout) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, seen := snapshot.Files[path]; seen {
			continue
		}
		if err := snapshot.add(dir, path); err != nil {
			return nil, fmt.Errorf("worktree: read %s: %w", path, err)
		}
	}
	paths := make([]string, 0, len(snapshot.Files))
	for path := range snapshot.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	digest := sha256.New()
	for _, path := range paths {
		fmt.Fprintf(digest, "%d:%s=%s\n", len(path), path, snapshot.Files[path])
	}
	snapshot.Fingerprint = hex.EncodeToString(digest.Sum(nil))
	return snapshot, nil
}

// add records one path. A tracked file that is gone from disk has no entry.
func (s *FileSnapshot) add(dir, path string) error {
	full := filepath.Join(dir, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return err
		}
		s.Files[path] = "link:" + target
		return nil
	case !info.Mode().IsRegular():
		// A submodule or a nested repository: publishing refuses the latter, and
		// the former only changes through a commit of its own.
		s.Files[path] = "other:" + info.Mode().Type().String()
		return nil
	}
	mode := "file:"
	if info.Mode().Perm()&0o111 != 0 {
		mode = "exec:"
	}
	if strings.EqualFold(filepath.Ext(path), ".rs") {
		content, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		code, tests := splitInlineTests(content)
		if tests != nil {
			s.Files[path+InlineTests] = mode + sum(tests)
		}
		s.Files[path] = mode + sum(code)
		return nil
	}
	file, err := os.Open(full)
	if err != nil {
		return err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return err
	}
	s.Files[path] = mode + hex.EncodeToString(digest.Sum(nil))
	return nil
}

// splitInlineTests separates the code of a Rust file from its unit tests, which
// are nil when it has none.
func splitInlineTests(content []byte) (code, tests []byte) {
	at := bytes.Index(content, rustTestMarker)
	if at < 0 {
		return content, nil
	}
	return content[:at], content[at:]
}

// ReadSnapshotFile reads what one entry of a snapshot of dir stands for: a file,
// or one of the two parts of a Rust file. An entry that is no regular file has
// no content of its own.
func ReadSnapshotFile(dir, path string) ([]byte, error) {
	name, inline := strings.CutSuffix(path, InlineTests)
	full := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	content, err := os.ReadFile(full)
	if err != nil || !strings.EqualFold(filepath.Ext(name), ".rs") {
		return content, err
	}
	code, tests := splitInlineTests(content)
	if inline {
		return tests, nil
	}
	return code, nil
}

func sum(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

// ChangedSince lists the paths whose content differs between earlier and s, in
// order, including the ones only one of them has.
func (s *FileSnapshot) ChangedSince(earlier *FileSnapshot) []string {
	var changed []string
	for path, digest := range s.Files {
		if before, ok := earlier.Files[path]; !ok || before != digest {
			changed = append(changed, path)
		}
	}
	for path := range earlier.Files {
		if _, ok := s.Files[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}
