package sessionworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxConflictNames bounds how many files a conflict names.
const maxConflictNames = 5

// conflict reports the project files that stand in the way.
func conflict(paths []string) error {
	shown := paths
	more := ""
	if len(shown) > maxConflictNames {
		shown, more = shown[:maxConflictNames], fmt.Sprintf(" and %d more", len(paths)-maxConflictNames)
	}
	return fmt.Errorf("%w: %s%s", ErrConflict, strings.Join(shown, ", "), more)
}

// unapplied compares the project with the base of the copy and returns the
// changes the project does not hold yet. A project file that is neither the
// one the agent started from nor the one it produced is a conflict.
func (m *Manager) unapplied(ctx context.Context, home string, st state, tree string, deltas []delta) ([]delta, error) {
	project, err := m.snapshotProject(ctx, home, st.Repository)
	if err != nil {
		return nil, err
	}
	moved, err := m.compare(ctx, st.Tree, st.Base, project)
	if err != nil {
		return nil, err
	}
	now := make(map[string]entry, len(moved))
	for _, change := range moved {
		now[change.path] = change.after
	}
	deleted := map[string]bool{}
	for _, change := range deltas {
		if !change.after.exists() {
			deleted[change.path] = true
		}
	}
	var open []delta
	var blocked []string
	for _, change := range deltas {
		current, changed := now[change.path]
		switch {
		case !changed:
			current = change.before
		case current == change.after || (!current.exists() && !change.after.exists()):
			// Both sides agree already.
			continue
		default:
			blocked = append(blocked, change.path)
			continue
		}
		// A file the snapshot does not hold can still be there: git ignores it,
		// or it hides behind a link. Those are the user's and never replaced.
		if !current.exists() && change.after.exists() && !m.free(st.Repository, change.path, deleted) {
			blocked = append(blocked, change.path)
			continue
		}
		open = append(open, change)
	}
	if len(blocked) > 0 {
		sort.Strings(blocked)
		return nil, conflict(blocked)
	}
	return open, nil
}

// free reports whether a new file can be created at path: nothing is there,
// and every parent is a real directory or missing. A parent or a leaf that the
// same change deletes counts as missing.
func (m *Manager) free(repository, path string, deleted map[string]bool) bool {
	parts := strings.Split(path, "/")
	for i := 1; i <= len(parts); i++ {
		partial := strings.Join(parts[:i], "/")
		info, err := os.Lstat(filepath.Join(repository, filepath.FromSlash(partial)))
		if errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if err != nil {
			return false
		}
		if deleted[partial] {
			return true
		}
		if i < len(parts) && info.IsDir() {
			continue
		}
		// The leaf exists. A directory is only in the way while it keeps
		// something the change does not delete.
		return i == len(parts) && info.IsDir() && emptied(repository, partial, deleted)
	}
	return true
}

// emptied reports whether a directory holds nothing but files the change
// deletes.
func emptied(repository, dir string, deleted map[string]bool) bool {
	empty := true
	err := filepath.WalkDir(filepath.Join(repository, filepath.FromSlash(dir)), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(repository, path)
		if err != nil {
			return err
		}
		if !deleted[filepath.ToSlash(relative)] {
			empty = false
			return fs.SkipAll
		}
		return nil
	})
	return err == nil && empty
}

// write moves the changes into the project. Everything that can fail without
// touching the project happens first, and a failure after that puts back what
// was already written.
func (m *Manager) write(ctx context.Context, home string, st state, tree string, changes []delta) (err error) {
	if len(changes) == 0 {
		return nil
	}
	scratch, err := os.MkdirTemp(home, "apply-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	staged, backup := filepath.Join(scratch, "staged"), filepath.Join(scratch, "backup")
	if err := m.stage(ctx, scratch, staged, st, tree, changes); err != nil {
		return err
	}

	// Deletions come first: a file can take the place of a directory and the
	// other way round.
	ordered := append([]delta(nil), changes...)
	sort.SliceStable(ordered, func(i, j int) bool { return !ordered[i].after.exists() && ordered[j].after.exists() })
	for _, change := range ordered {
		if !change.before.exists() {
			continue
		}
		if err := copyNode(projectPath(backup, change.path), projectPath(st.Repository, change.path)); err != nil {
			return fmt.Errorf("back up %s: %w", change.path, err)
		}
	}
	// From here on the project changes, so a cancelled caller no longer stops
	// the work half way.
	done := 0
	defer func() {
		if err == nil {
			return
		}
		if undo := restore(st.Repository, backup, ordered[:done]); undo != nil {
			err = fmt.Errorf("%w; some files could not be put back: %w", err, undo)
		}
	}()
	for _, change := range ordered {
		done++
		target := projectPath(st.Repository, change.path)
		if !change.after.exists() {
			if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("delete %s: %w", change.path, err)
			}
			pruneEmpty(st.Repository, filepath.Dir(target))
			continue
		}
		if info, err := os.Lstat(target); err == nil && info.IsDir() {
			// Only an emptied directory gets this far, and Remove refuses any
			// other.
			if err := removeEmptyTree(target); err != nil {
				return fmt.Errorf("replace %s: %w", change.path, err)
			}
		}
		if err := replaceNode(target, projectPath(staged, change.path)); err != nil {
			return fmt.Errorf("write %s: %w", change.path, err)
		}
	}
	return nil
}

func projectPath(root, path string) string { return filepath.Join(root, filepath.FromSlash(path)) }

// stage checks the new files out of the reviewed tree, so what reaches the
// project is what the digest names even if the copy changes meanwhile.
func (m *Manager) stage(ctx context.Context, scratch, staged string, st state, tree string, changes []delta) error {
	index := filepath.Join(scratch, indexFile)
	if _, err := m.git.indexed(ctx, st.Tree, index, "read-tree", tree); err != nil {
		return err
	}
	var paths strings.Builder
	for _, change := range changes {
		if change.after.exists() {
			paths.WriteString(change.path)
			paths.WriteByte(0)
		}
	}
	if paths.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(staged, dirMode); err != nil {
		return err
	}
	_, _, err := m.git.run(ctx, gitCall{
		dir: st.Tree, index: index, stdin: paths.String(),
		args: []string{"checkout-index", "--force", "--ignore-skip-worktree-bits", "-z", "--stdin",
			"--prefix=" + filepath.ToSlash(staged) + "/"},
	})
	return err
}

// restore undoes the given changes, last one first.
func restore(repository, backup string, changes []delta) error {
	var failures []error
	for i := len(changes) - 1; i >= 0; i-- {
		change := changes[i]
		target := projectPath(repository, change.path)
		if change.before.exists() {
			if err := replaceNode(target, projectPath(backup, change.path)); err != nil {
				failures = append(failures, err)
			}
			continue
		}
		if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, err)
			continue
		}
		pruneEmpty(repository, filepath.Dir(target))
	}
	return errors.Join(failures...)
}

// pruneEmpty deletes the empty directories from dir up to the repository, the
// way git does after it deletes the last file of a directory.
func pruneEmpty(repository, dir string) {
	for dir != repository && strings.HasPrefix(dir, repository+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// removeEmptyTree deletes a directory that holds nothing but directories.
func removeEmptyTree(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, child := range entries {
		if !child.IsDir() {
			return fmt.Errorf("%s is not empty", dir)
		}
		if err := removeEmptyTree(filepath.Join(dir, child.Name())); err != nil {
			return err
		}
	}
	return os.Remove(dir)
}

// copyNode copies one file or link, with the permission bits of a file.
func copyNode(target, source string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		return os.Symlink(link, target)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", source)
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// The umask narrowed the mode the file was created with.
	return os.Chmod(target, info.Mode().Perm())
}

// replaceNode puts source at target in one step: a reader sees the old content
// or the new one. An existing file keeps its permission bits apart from the
// executable ones, which belong to the change.
func replaceNode(target, source string) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(dir, ".honeycomb-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	fresh := filepath.Join(scratch, "new")
	if err := copyNode(fresh, source); err != nil {
		return err
	}
	old, oldErr := os.Lstat(target)
	info, err := os.Lstat(fresh)
	if err != nil {
		return err
	}
	if oldErr == nil && old.Mode().IsRegular() && info.Mode().IsRegular() {
		mode := old.Mode().Perm() &^ 0o111
		if info.Mode()&0o111 != 0 {
			mode |= 0o111 & (mode>>2 | info.Mode().Perm()&0o100)
		}
		if err := os.Chmod(fresh, mode); err != nil {
			return err
		}
	}
	return os.Rename(fresh, target)
}

// writeFileAtomic replaces one file in one step.
func writeFileAtomic(path string, content []byte, mode fs.FileMode) error {
	scratch, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	name := scratch.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := scratch.Write(content); err != nil {
		_ = scratch.Close()
		return err
	}
	if err := scratch.Sync(); err != nil {
		_ = scratch.Close()
		return err
	}
	if err := scratch.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return os.Rename(name, path)
}
