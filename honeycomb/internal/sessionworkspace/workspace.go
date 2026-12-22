package sessionworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Errors a caller tells apart.
var (
	// ErrGitMissing reports a machine without a git executable.
	ErrGitMissing = errors.New("git is not installed or not on the PATH")
	// ErrNotRepository reports a project outside any git repository.
	ErrNotRepository = errors.New("the project is not a Git repository; run git init and commit once")
	// ErrNoCommits reports a repository without a first commit.
	ErrNoCommits = errors.New("the project has no commit yet; commit once so changes can be compared")
	// ErrNotFound reports a session without a working copy.
	ErrNotFound = errors.New("the session has no working copy")
	// ErrStale reports a decision about changes that are no longer the current
	// ones.
	ErrStale = errors.New("the changes are different from the ones that were reviewed")
	// ErrConflict reports project files that changed since the agent started.
	ErrConflict = errors.New("the project changed in the same files")
	// ErrNoChanges reports a decision without anything to decide about.
	ErrNoChanges = errors.New("there are no changes to decide about")
	// ErrNestedRepository reports changes inside a submodule or inside a git
	// repository the agent created. Git records no content for either, so
	// they can be discarded but not applied.
	ErrNestedRepository = errors.New("the changes contain a nested Git repository or a submodule")
	// ErrOutsideCheckout reports deletions the project can not show: the files
	// are outside its sparse checkout, so they are not on disk, and only its
	// index could record that they are gone.
	ErrOutsideCheckout = errors.New("the changes delete files outside the sparse checkout of the project; include them with git sparse-checkout add first")
)

const (
	// baseRef pins the snapshot a copy started from. References below
	// refs/worktree belong to one worktree, so the user never sees them, and
	// they keep git gc from collecting the snapshot.
	baseRef = "refs/worktree/honeycomb-base"

	stateFile = "state.json"
	indexFile = "index"
	hooksDir  = "no-hooks"

	snapshotPrefix = "snapshot-"
	applyPrefix    = "apply-"

	dirMode  = 0o700
	fileMode = 0o600
)

// safeSessionID matches the session ids that can name a directory as they are.
var safeSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,79}$`)

// Workspace is the working copy of one session.
type Workspace struct {
	SessionID   string
	ProjectRoot string
	// Path is where the agent works: the counterpart of ProjectRoot in the
	// copy.
	Path string
}

// state is what the manager remembers about one copy.
type state struct {
	SessionID   string `json:"sessionId"`
	ProjectRoot string `json:"projectRoot"`
	// Repository is the top level directory of the project's repository.
	Repository string `json:"repository"`
	// Tree is the top level directory of the copy.
	Tree string `json:"tree"`
	// Prefix is ProjectRoot relative to Repository.
	Prefix string `json:"prefix,omitempty"`
	// Base is the tree the copy is compared with.
	Base string `json:"base"`
}

func (s state) workspace() Workspace {
	return Workspace{SessionID: s.SessionID, ProjectRoot: s.ProjectRoot, Path: filepath.Join(s.Tree, s.Prefix)}
}

// Manager owns the working copies below one directory. Its locks live in
// memory, so one directory belongs to one manager at a time; the daemon
// guarantees that by running once per data directory.
type Manager struct {
	root string
	git  git

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewManager returns a manager that keeps its copies below root.
func NewManager(root string) (*Manager, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(absolute, hooksDir), dirMode); err != nil {
		return nil, fmt.Errorf("create the working copy directory: %w", err)
	}
	// Git reports real paths, so the root is one from the start.
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	return &Manager{
		root:  resolved,
		git:   git{hooks: filepath.Join(resolved, hooksDir)},
		locks: map[string]*sync.Mutex{},
	}, nil
}

// lock serialises the work on one session or one repository.
func (m *Manager) lock(key string) func() {
	m.mu.Lock()
	held, ok := m.locks[key]
	if !ok {
		held = &sync.Mutex{}
		m.locks[key] = held
	}
	m.mu.Unlock()
	held.Lock()
	return held.Unlock
}

// home is the directory that holds everything about one session.
func (m *Manager) home(sessionID string) (string, error) {
	if sessionID == "" {
		return "", errors.New("a session id is required")
	}
	name := sessionID
	if !safeSessionID.MatchString(name) || name == hooksDir {
		sum := sha256.Sum256([]byte(sessionID))
		name = "id-" + hex.EncodeToString(sum[:16])
	}
	return filepath.Join(m.root, name), nil
}

// load reads the state of one session.
func (m *Manager) load(sessionID string) (string, state, error) {
	home, err := m.home(sessionID)
	if err != nil {
		return "", state{}, err
	}
	raw, err := os.ReadFile(filepath.Join(home, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return home, state{}, ErrNotFound
	}
	if err != nil {
		return home, state{}, err
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return home, state{}, fmt.Errorf("read the working copy state: %w", err)
	}
	if st.SessionID != sessionID {
		return home, state{}, ErrNotFound
	}
	return home, st, nil
}

// save writes the state of one session in one step.
func (m *Manager) save(home string, st state) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(home, stateFile), raw, fileMode)
}

// privateIndex returns the index only the manager uses. The caller holds the
// lock of the session, so a lock file git left there belongs to a command that
// was killed.
func privateIndex(home string) string {
	index := filepath.Join(home, indexFile)
	_ = os.Remove(index + ".lock")
	return index
}

// sweep drops the scratch directories of a daemon that died at work. The
// caller holds the lock of the session.
func sweep(home string) {
	removeScratch(home, snapshotPrefix)
	removeScratch(home, applyPrefix)
}

// removeScratch deletes the directories in dir whose name starts with prefix.
// It is housekeeping only, so failures are ignored.
func removeScratch(dir, prefix string) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	}
}

// Open returns the working copy of a session and creates it from the current
// state of the project when the session has none.
func (m *Manager) Open(ctx context.Context, sessionID, projectRoot string) (Workspace, error) {
	defer m.lock("session:" + sessionID)()
	repository, prefix, err := m.locate(ctx, projectRoot)
	if err != nil {
		return Workspace{}, err
	}
	home, st, err := m.load(sessionID)
	switch {
	case err == nil:
		if st.Repository != repository || st.Prefix != prefix {
			return Workspace{}, fmt.Errorf("the working copy of this session belongs to %s", st.ProjectRoot)
		}
		sweep(home)
		if m.usable(ctx, st) {
			return st.workspace(), os.MkdirAll(st.workspace().Path, dirMode)
		}
		// The repository no longer knows the copy. It may still hold work, so
		// it is set aside and not deleted.
		aside := fmt.Sprintf("%s.orphaned-%d", home, time.Now().UnixNano())
		if err := os.Rename(home, aside); err != nil {
			return Workspace{}, fmt.Errorf("set the broken working copy aside: %w", err)
		}
		m.unregister(ctx, st)
	case errors.Is(err, ErrNotFound):
	default:
		return Workspace{}, err
	}
	st = state{
		SessionID: sessionID, ProjectRoot: projectRoot, Repository: repository, Prefix: prefix,
		// The agent reads its directory name as the name of the project.
		Tree: filepath.Join(home, filepath.Base(repository)),
	}
	// What is left without a state is a creation that never finished. The
	// repository may know it already, and would refuse to add it again.
	if err := m.forget(ctx, home, st); err != nil {
		return Workspace{}, err
	}
	if err := m.create(ctx, home, &st); err != nil {
		m.forget(ctx, home, st)
		return Workspace{}, err
	}
	return st.workspace(), nil
}

// locate finds the repository of a project and checks that it has a commit.
func (m *Manager) locate(ctx context.Context, projectRoot string) (repository, prefix string, err error) {
	resolved, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		return "", "", fmt.Errorf("open the project: %w", err)
	}
	top, err := m.git.text(ctx, resolved, "rev-parse", "--show-toplevel")
	if err != nil {
		var failure *gitError
		if errors.As(err, &failure) && (strings.Contains(failure.stderr, "not a git repository") ||
			strings.Contains(failure.stderr, "must be run in a work tree")) {
			return "", "", ErrNotRepository
		}
		return "", "", err
	}
	repository, err = filepath.EvalSymlinks(filepath.FromSlash(top))
	if err != nil {
		return "", "", err
	}
	if _, err := m.head(ctx, repository); err != nil {
		return "", "", err
	}
	prefix, err = filepath.Rel(repository, resolved)
	if err != nil {
		return "", "", err
	}
	if prefix == "." {
		prefix = ""
	}
	return repository, prefix, nil
}

// head returns the commit a repository has checked out.
func (m *Manager) head(ctx context.Context, dir string) (string, error) {
	commit, err := m.git.text(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	var failure *gitError
	if errors.As(err, &failure) {
		return "", ErrNoCommits
	}
	return commit, err
}

// usable reports whether git still knows the copy and its base.
func (m *Manager) usable(ctx context.Context, st state) bool {
	top, err := m.git.text(ctx, st.Tree, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(filepath.FromSlash(top)) != st.Tree {
		return false
	}
	_, err = m.git.text(ctx, st.Tree, "cat-file", "-e", st.Base+"^{tree}")
	return err == nil
}

// create makes the worktree and fills it with a snapshot of the project.
func (m *Manager) create(ctx context.Context, home string, st *state) error {
	if err := os.MkdirAll(home, dirMode); err != nil {
		return err
	}
	// Another session must not apply its changes while the project is read.
	defer m.lock("repository:" + st.Repository)()
	head, err := m.head(ctx, st.Repository)
	if err != nil {
		return err
	}
	project, err := m.snapshotProject(ctx, home, st.Repository)
	if err != nil {
		return err
	}
	// The lock keeps git worktree prune in the project from dropping the copy.
	if _, err := m.git.text(ctx, st.Repository, "worktree", "add", "--quiet", "--detach", "--no-checkout",
		"--lock", "--reason", "HoneyComb session", st.Tree, head); err != nil {
		return fmt.Errorf("create the working copy: %w", err)
	}
	if err := m.reset(ctx, home, st, project, head); err != nil {
		return err
	}
	if err := os.MkdirAll(st.workspace().Path, dirMode); err != nil {
		return err
	}
	return m.save(home, *st)
}

// snapshotProject writes the current files of the project as a tree. It works
// on a copy of the project's index, which spares hashing unchanged files.
func (m *Manager) snapshotProject(ctx context.Context, home, repository string) (string, error) {
	source, err := m.git.text(ctx, repository, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp(home, snapshotPrefix)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	index := filepath.Join(scratch, indexFile)
	raw, err := os.ReadFile(filepath.FromSlash(source))
	switch {
	case err == nil:
		if err := os.WriteFile(index, raw, fileMode); err != nil {
			return "", err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	// A nested repository without a commit cannot be part of a tree. Leaving it
	// out is safe: applying never writes over a path it does not know.
	if _, err := m.git.record(ctx, repository, index); err != nil {
		return "", fmt.Errorf("read the project: %w", err)
	}
	return m.git.indexed(ctx, repository, index, "write-tree")
}

// snapshot is what a copy holds at one moment.
type snapshot struct {
	tree string
	// nested lists, in order, the directories with content the tree cannot
	// hold: repositories without a commit and submodules with files in them.
	nested []string
}

// same reports whether two snapshots hold the same.
func (s snapshot) same(other snapshot) bool {
	return s.tree == other.tree && slices.Equal(s.nested, other.nested)
}

// unchanged reports whether the copy holds exactly its base.
func (s snapshot) unchanged(st state) bool { return s.tree == st.Base && len(s.nested) == 0 }

// snapshotCopy writes the current files of the copy as a tree, through an
// index only the manager uses: whatever the agent commits, stages or resets,
// the files are what counts.
//
// The index is only a cache. Git may collect the content it names, because no
// branch holds changes that wait for a decision, so a failure is answered once
// with an index made from the base.
func (m *Manager) snapshotCopy(ctx context.Context, home string, st state) (snapshot, error) {
	index := privateIndex(home)
	now, err := m.readCopy(ctx, st, index)
	var failure *gitError
	if !errors.As(err, &failure) {
		return now, err
	}
	if err := os.Remove(index); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return snapshot{}, err
	}
	if _, err := m.git.indexed(ctx, st.Tree, index, "read-tree", st.Base); err != nil {
		return snapshot{}, fmt.Errorf("read the working copy: %w", err)
	}
	return m.readCopy(ctx, st, index)
}

// readCopy records the files of the copy in an index and writes them as a tree.
func (m *Manager) readCopy(ctx context.Context, st state, index string) (snapshot, error) {
	nested, err := m.git.record(ctx, st.Tree, index)
	if err != nil {
		return snapshot{}, fmt.Errorf("read the working copy: %w", err)
	}
	for i := range nested {
		nested[i] = strings.TrimSuffix(nested[i], "/")
	}
	links, err := m.repositories(ctx, st.Tree, index)
	if err != nil {
		return snapshot{}, err
	}
	for _, link := range links {
		touched, err := m.touched(ctx, projectPath(st.Tree, link))
		if err != nil {
			return snapshot{}, fmt.Errorf("read the submodule %s: %w", link, err)
		}
		if touched {
			nested = append(nested, link)
		}
	}
	slices.Sort(nested)
	tree, err := m.git.indexed(ctx, st.Tree, index, "write-tree")
	if err != nil {
		return snapshot{}, fmt.Errorf("read the working copy: %w", err)
	}
	return snapshot{tree: tree, nested: slices.Compact(nested)}, nil
}

// repositories lists the submodules and nested repositories of an index.
func (m *Manager) repositories(ctx context.Context, dir, index string) ([]string, error) {
	entries, err := m.git.list(ctx, dir, index, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	var links []string
	for _, line := range entries {
		if meta, path, ok := strings.Cut(line, "\t"); ok && strings.HasPrefix(meta, modeRepository) {
			links = append(links, path)
		}
	}
	return links, nil
}

// touched reports whether the directory of a submodule holds work that git
// leaves out of the tree. A copy starts with that directory empty. An agent can
// check the submodule out, which alone is no work.
func (m *Manager) touched(ctx context.Context, dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(entries) == 0) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return true, nil
	}
	status, err := m.git.text(ctx, dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	return status != "", err
}

// reset makes the copy hold exactly tree, on top of the commit head, and makes
// tree its base. Files git ignores stay, so build caches survive. A caller that
// gives up does not stop it half way.
func (m *Manager) reset(ctx context.Context, home string, st *state, tree, head string) error {
	ctx = context.WithoutCancel(ctx)
	index := privateIndex(home)
	if _, err := m.git.indexed(ctx, st.Tree, index, "read-tree", "--reset", "-u", tree); err != nil {
		return fmt.Errorf("fill the working copy: %w", err)
	}
	// The agent's own view of git: HEAD is the commit of the project, and what
	// the user has not committed shows up as uncommitted.
	if _, err := m.git.text(ctx, st.Tree, "update-ref", "--no-deref", "HEAD", head); err != nil {
		return err
	}
	if _, err := m.git.text(ctx, st.Tree, "read-tree", "--reset", head); err != nil {
		return err
	}
	return m.rebase(ctx, st, tree)
}

// rebase makes tree the base of the copy without touching its files.
func (m *Manager) rebase(ctx context.Context, st *state, tree string) error {
	if _, err := m.git.text(ctx, st.Tree, "update-ref", baseRef, tree); err != nil {
		return fmt.Errorf("pin the snapshot: %w", err)
	}
	st.Base = tree
	return nil
}

// Refresh brings the copy up to the current state of the project and reports
// whether files changed. Changes that wait for a decision are never replaced:
// the copy then stays as it is.
func (m *Manager) Refresh(ctx context.Context, sessionID string) (bool, error) {
	defer m.lock("session:" + sessionID)()
	home, st, err := m.load(sessionID)
	if err != nil {
		return false, err
	}
	current, err := m.snapshotCopy(ctx, home, st)
	if err != nil {
		return false, err
	}
	if !current.unchanged(st) {
		return false, nil
	}
	defer m.lock("repository:" + st.Repository)()
	head, err := m.head(ctx, st.Repository)
	if err != nil {
		return false, err
	}
	project, err := m.snapshotProject(ctx, home, st.Repository)
	if err != nil {
		return false, err
	}
	copyHead, err := m.git.text(ctx, st.Tree, "rev-parse", "--verify", "--quiet", "HEAD")
	if err == nil && copyHead == head && project == st.Base {
		return false, nil
	}
	changed := project != st.Base
	if err := m.reset(ctx, home, &st, project, head); err != nil {
		return false, err
	}
	return changed, m.save(home, st)
}

// Remove deletes the copy of a session with everything in it. A session
// without a copy is not an error.
func (m *Manager) Remove(ctx context.Context, sessionID string) error {
	defer m.lock("session:" + sessionID)()
	home, st, err := m.load(sessionID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.forget(ctx, home, st)
}

// forget drops the worktree from the repository and deletes its files. The
// repository may be gone already, so only the deletion decides the outcome.
func (m *Manager) forget(ctx context.Context, home string, st state) error {
	m.unregister(ctx, st)
	return os.RemoveAll(home)
}

// unregister makes the repository forget the copy. It fails when there is
// nothing to forget, which is what the caller wants.
func (m *Manager) unregister(ctx context.Context, st state) {
	// A creation can be undone after its caller gave up.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, _ = m.git.text(cleanup, st.Repository, "worktree", "remove", "--force", "--force", st.Tree)
}
