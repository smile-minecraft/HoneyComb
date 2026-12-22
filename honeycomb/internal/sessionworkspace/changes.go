package sessionworkspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

// maxDiffBytes bounds the diff text a review carries.
const maxDiffBytes = 256 << 10

// Status names what happened to one file.
type Status string

// The states of a changed file.
const (
	StatusAdded    Status = "added"
	StatusModified Status = "modified"
	StatusDeleted  Status = "deleted"
	// StatusNested marks a submodule or nested repository. Such changes can be
	// discarded but not applied.
	StatusNested Status = "nested"
)

// FileChange is one changed file. Path is relative to the repository and uses
// slashes.
type FileChange struct {
	Path      string
	Status    Status
	Additions int
	Deletions int
	Binary    bool
}

// Changes is what the agent changed since the base of its copy.
type Changes struct {
	// Digest names exactly this set of changes. It is empty without changes.
	Digest string
	// Files lists every change, in the order the diff shows them.
	Files []FileChange
	Diff  string
	// Truncated reports a diff that was cut. Files is always complete.
	Truncated bool
}

// entry is one path of a tree: its mode and object.
type entry struct {
	mode   string
	object string
}

// zeroMode is the mode git prints for a path a tree does not hold.
const zeroMode = "000000"

func (e entry) exists() bool { return e.mode != "" && e.mode != zeroMode }

const (
	modeExecutable = "100755"
	modeSymlink    = "120000"
	modeRepository = "160000"
)

// delta is one path that differs between two trees.
type delta struct {
	path   string
	before entry
	after  entry
}

// repository reports whether the change is about a submodule or nested
// repository and not about a file.
func (d delta) repository() bool {
	return d.before.mode == modeRepository || d.after.mode == modeRepository
}

// digestOf names the step from the base to a snapshot in one repository.
func digestOf(st state, now snapshot) string {
	parts := append([]string{st.Repository, st.Base, now.tree}, now.nested...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Changes reports what the agent changed and the project has not received.
func (m *Manager) Changes(ctx context.Context, sessionID string) (Changes, error) {
	defer m.lock("session:" + sessionID)()
	home, st, err := m.load(sessionID)
	if err != nil {
		return Changes{}, err
	}
	now, err := m.snapshotCopy(ctx, home, st)
	if err != nil {
		return Changes{}, err
	}
	if now.unchanged(st) {
		return Changes{}, nil
	}
	tree := now.tree
	deltas, err := m.compare(ctx, st.Tree, st.Base, tree)
	if err != nil {
		return Changes{}, err
	}
	counts, err := m.countLines(ctx, st.Tree, st.Base, tree)
	if err != nil {
		return Changes{}, err
	}
	out := Changes{Digest: digestOf(st, now), Files: make([]FileChange, 0, len(deltas)+len(now.nested))}
	for _, path := range now.nested {
		if !slices.ContainsFunc(deltas, func(d delta) bool { return d.path == path }) {
			out.Files = append(out.Files, FileChange{Path: path, Status: StatusNested})
		}
	}
	for _, change := range deltas {
		file := counts[change.path]
		file.Path = change.path
		switch {
		case change.repository():
			file = FileChange{Path: change.path, Status: StatusNested}
		case !change.before.exists():
			file.Status = StatusAdded
		case !change.after.exists():
			file.Status = StatusDeleted
		default:
			file.Status = StatusModified
		}
		out.Files = append(out.Files, file)
	}
	diff, cut, err := m.git.run(ctx, gitCall{dir: st.Tree, limit: maxDiffBytes, args: diffTree(st.Base, tree, "--patch")})
	if err != nil {
		return Changes{}, err
	}
	if cut {
		// Never end inside a line, or inside a character.
		diff = diff[:bytes.LastIndexByte(diff, '\n')+1]
	}
	out.Diff, out.Truncated = strings.ToValidUTF8(string(diff), "\uFFFD"), cut
	return out, nil
}

// diffTree builds the arguments of one tree comparison. The plumbing command
// and its explicit options keep the display settings of the user out of it.
func diffTree(from, to string, format ...string) []string {
	args := append([]string{"diff-tree", "-r", "--no-renames", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/"}, format...)
	return append(args, from, to)
}

// compare lists the paths that differ between two trees.
func (m *Manager) compare(ctx context.Context, dir, from, to string) ([]delta, error) {
	out, _, err := m.git.run(ctx, gitCall{dir: dir, args: diffTree(from, to, "--raw", "--no-abbrev", "-z")})
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("read the changed paths: %d fields", len(fields))
	}
	deltas := make([]delta, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		// ":100644 100755 <object> <object> M"
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) != 5 {
			return nil, fmt.Errorf("read the changed paths: %q", fields[i])
		}
		deltas = append(deltas, delta{
			path:   fields[i+1],
			before: entry{mode: meta[0], object: meta[2]},
			after:  entry{mode: meta[1], object: meta[3]},
		})
	}
	return deltas, nil
}

// countLines counts the added and removed lines of every changed path.
func (m *Manager) countLines(ctx context.Context, dir, from, to string) (map[string]FileChange, error) {
	out, _, err := m.git.run(ctx, gitCall{dir: dir, args: diffTree(from, to, "--numstat", "-z")})
	if err != nil {
		return nil, err
	}
	counts := map[string]FileChange{}
	for _, record := range strings.Split(string(out), "\x00") {
		added, rest, ok := strings.Cut(record, "\t")
		if !ok {
			continue
		}
		removed, path, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		if added == "-" {
			counts[path] = FileChange{Binary: true}
			continue
		}
		additions, addErr := strconv.Atoi(added)
		deletions, delErr := strconv.Atoi(removed)
		if addErr != nil || delErr != nil {
			return nil, fmt.Errorf("read the changed lines: %q", record)
		}
		counts[path] = FileChange{Additions: additions, Deletions: deletions}
	}
	return counts, nil
}

// pending reads the changes a decision is about and checks that they are the
// reviewed ones.
func (m *Manager) pending(ctx context.Context, home string, st state, digest string) (snapshot, error) {
	now, err := m.snapshotCopy(ctx, home, st)
	if err != nil {
		return snapshot{}, err
	}
	if now.unchanged(st) {
		return snapshot{}, ErrNoChanges
	}
	if digest != digestOf(st, now) {
		return snapshot{}, ErrStale
	}
	return now, nil
}

// Discard drops the reviewed changes: the copy returns to its base.
func (m *Manager) Discard(ctx context.Context, sessionID, digest string) error {
	defer m.lock("session:" + sessionID)()
	home, st, err := m.load(sessionID)
	if err != nil {
		return err
	}
	now, err := m.pending(ctx, home, st, digest)
	if err != nil {
		return err
	}
	deltas, err := m.compare(ctx, st.Tree, st.Base, now.tree)
	if err != nil {
		return err
	}
	// From here on the copy changes, so a cancelled caller no longer stops the
	// work half way.
	ctx = context.WithoutCancel(ctx)
	// Git leaves the files of a nested repository alone, so they go first.
	nested := now.nested
	for _, change := range deltas {
		if change.after.mode == modeRepository {
			nested = append(nested, change.path)
		}
	}
	for _, path := range nested {
		if err := os.RemoveAll(projectPath(st.Tree, path)); err != nil {
			return fmt.Errorf("restore the working copy: %w", err)
		}
	}
	index := privateIndex(home)
	if _, err := m.git.indexed(ctx, st.Tree, index, "read-tree", "--reset", "-u", st.Base); err != nil {
		return fmt.Errorf("restore the working copy: %w", err)
	}
	links, err := m.repositories(ctx, st.Tree, index)
	if err != nil {
		return err
	}
	for _, link := range links {
		if err := os.MkdirAll(projectPath(st.Tree, link), 0o755); err != nil {
			return err
		}
	}
	return os.MkdirAll(st.workspace().Path, dirMode)
}

// Apply writes the reviewed changes into the project. Either every changed
// file reaches the project or none does. The staged state, the commit and the
// branch of the project stay as they are, so the user reviews and commits the
// result like their own work.
//
// A daemon that dies half way leaves a project the same call completes: files
// that already hold the reviewed content count as done.
func (m *Manager) Apply(ctx context.Context, sessionID, digest string) error {
	defer m.lock("session:" + sessionID)()
	home, st, err := m.load(sessionID)
	if err != nil {
		return err
	}
	defer m.lock("repository:" + st.Repository)()
	now, err := m.pending(ctx, home, st, digest)
	if err != nil {
		return err
	}
	deltas, err := m.compare(ctx, st.Tree, st.Base, now.tree)
	if err != nil {
		return err
	}
	nested := now.nested
	for _, change := range deltas {
		if change.repository() {
			nested = append(nested, change.path)
		}
	}
	if len(nested) > 0 {
		slices.Sort(nested)
		return fmt.Errorf("%w: %s", ErrNestedRepository, strings.Join(slices.Compact(nested), ", "))
	}
	open, err := m.unapplied(ctx, home, st, deltas)
	if err != nil {
		return err
	}
	if err := m.write(ctx, home, st, now.tree, open); err != nil {
		return err
	}
	// The project holds the changes now, so they are the new base, also when the
	// caller gave up meanwhile.
	if err := m.rebase(context.WithoutCancel(ctx), &st, now.tree); err != nil {
		return err
	}
	return m.save(home, st)
}
