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

// maxConflictNames bounds how many files a refusal names.
const maxConflictNames = 5

// scratchPrefix starts the name of the directory a new file is prepared in,
// beside its target so the last step is a rename.
const scratchPrefix = ".honeycomb-apply-"

// refusal names the files a change is refused for.
func refusal(reason error, paths []string) error {
	sort.Strings(paths)
	shown := paths
	more := ""
	if len(shown) > maxConflictNames {
		shown, more = shown[:maxConflictNames], fmt.Sprintf(" and %d more", len(paths)-maxConflictNames)
	}
	return fmt.Errorf("%w: %s%s", reason, strings.Join(shown, ", "), more)
}

// unapplied compares the project with the base of the copy and returns the
// changes the project does not hold yet. A project file that is neither the
// one the agent started from nor the one it produced is a conflict.
func (m *Manager) unapplied(ctx context.Context, home string, st state, deltas []delta) ([]delta, error) {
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
	var blocked, absent []string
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
		if current.exists() && !change.after.exists() {
			if _, err := os.Lstat(projectPath(st.Repository, change.path)); errors.Is(err, fs.ErrNotExist) {
				absent = append(absent, change.path)
				continue
			}
		}
		open = append(open, change)
	}
	if len(blocked) > 0 {
		return nil, refusal(ErrConflict, blocked)
	}
	if len(absent) > 0 {
		return nil, refusal(ErrOutsideCheckout, absent)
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
		if deleted[partial] || renamed(repository, partial, deleted) {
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

// renamed reports whether the file at path is one the same change deletes under
// a name that differs only in upper and lower case.
func renamed(repository, path string, deleted map[string]bool) bool {
	if (&spelling{root: repository}).has(path) {
		// The file system tells the two names apart, so this is another file.
		return false
	}
	for old := range deleted {
		if strings.EqualFold(old, path) && sameNode(projectPath(repository, old), projectPath(repository, path)) {
			return true
		}
	}
	return false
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
	scratch, err := os.MkdirTemp(home, applyPrefix)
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
		err := copyNode(projectPath(backup, change.path), projectPath(st.Repository, change.path))
		// A file outside a sparse checkout is part of the project but not on
		// disk. Without a backup, undoing means deleting it again.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("back up %s: %w", change.path, err)
		}
	}
	// What a daemon that died here left in the project must not end up in a
	// commit.
	swept := map[string]bool{}
	for _, change := range ordered {
		if dir := filepath.Dir(projectPath(st.Repository, change.path)); !swept[dir] {
			swept[dir] = true
			removeScratch(dir, scratchPrefix)
		}
	}
	// From here on the project changes, so a cancelled caller no longer stops
	// the work half way.
	done := 0
	defer func() {
		if err == nil {
			return
		}
		// The change that failed left its file alone: each one is a single step.
		if undo := restore(st.Repository, backup, ordered[:done]); undo != nil {
			err = fmt.Errorf("%w; some files could not be put back: %w", err, undo)
		}
	}()
	for _, change := range ordered {
		target := projectPath(st.Repository, change.path)
		if !change.after.exists() {
			if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("delete %s: %w", change.path, err)
			}
			done++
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
			if !change.before.exists() {
				pruneEmpty(st.Repository, filepath.Dir(target))
			}
			return fmt.Errorf("write %s: %w", change.path, err)
		}
		done++
	}
	return nil
}

func projectPath(root, path string) string { return filepath.Join(root, filepath.FromSlash(path)) }

// stage takes the new files out of the copy byte for byte: git would convert
// line endings on the way, and the project would receive something else than
// the agent wrote and tested. The staged files themselves are then compared
// with the reviewed tree, so nothing that was written to the copy meanwhile
// reaches the project.
func (m *Manager) stage(ctx context.Context, scratch, staged string, st state, tree string, changes []delta) error {
	if err := os.MkdirAll(staged, dirMode); err != nil {
		return err
	}
	var paths []string
	for _, change := range changes {
		if !change.after.exists() {
			continue
		}
		paths = append(paths, change.path)
		target := projectPath(staged, change.path)
		if err := copyNode(target, projectPath(st.Tree, change.path)); err != nil {
			return fmt.Errorf("read %s from the working copy: %w", change.path, err)
		}
		if change.after.mode == modeSymlink {
			continue
		}
		info, err := os.Lstat(target)
		if err != nil {
			return err
		}
		// The executable bit is the reviewed one, also where git ignores the
		// one on disk.
		mode := info.Mode().Perm() &^ 0o111
		if change.after.mode == modeExecutable {
			mode |= mode >> 2 & 0o111
		}
		if err := os.Chmod(target, mode); err != nil {
			return err
		}
	}
	// Every path the changes do not touch keeps the entry of the reviewed tree,
	// so the outcome is that tree exactly when the staged files are its files.
	index := filepath.Join(scratch, indexFile)
	if _, err := m.git.indexed(ctx, st.Tree, index, "read-tree", tree); err != nil {
		return fmt.Errorf("check the staged files: %w", err)
	}
	within := []string{"--git-dir=" + filepath.Join(st.Tree, ".git"), "--work-tree=" + staged}
	if err := m.git.each(ctx, staged, index, paths,
		append(within, "-c", "core.ignoreCase=false", "update-index", "--add", "-z", "--stdin")...); err != nil {
		return fmt.Errorf("check the staged files: %w", err)
	}
	got, err := m.git.indexed(ctx, st.Tree, index, "write-tree")
	if err != nil {
		return fmt.Errorf("check the staged files: %w", err)
	}
	if got != tree {
		return ErrStale
	}
	return nil
}

// restore undoes the given changes, last one first.
func restore(repository, backup string, changes []delta) error {
	var failures []error
	for i := len(changes) - 1; i >= 0; i-- {
		change := changes[i]
		target := projectPath(repository, change.path)
		// A new file has no backup. The disk may offer the one of a file whose
		// name differs only in upper and lower case.
		if change.before.exists() {
			saved := projectPath(backup, change.path)
			if _, err := os.Lstat(saved); err == nil {
				if err := replaceNode(target, saved); err != nil {
					failures = append(failures, err)
				}
				continue
			}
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
	scratch, err := os.MkdirTemp(dir, scratchPrefix)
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
