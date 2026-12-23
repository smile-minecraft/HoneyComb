package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// repoProbe memoises the read-only git lookups of one publish or sync request
// so a single evaluation neither repeats a command nor forks git more than
// needed. A probe must never be reused across a mutation (commit, merge, push
// or index change) because its cache would report stale repository state.
type repoProbe struct {
	ctx    context.Context
	git    GitRunner
	dir    string
	remote string
	cache  map[string]probeEntry

	baseTrees map[string]baseTreeEntry

	remoteDefaultSet bool
	remoteDefault    string
	remoteDefaultErr error
}

// baseTreeEntry is the cached base commit tree of one base branch.
type baseTreeEntry struct {
	commit string
	paths  map[string]struct{}
	err    error
}

// probeEntry is one memoised git invocation.
type probeEntry struct {
	res GitResult
	err error
}

// newRepoProbe returns a probe bound to one repository directory and remote.
func newRepoProbe(ctx context.Context, git GitRunner, dir, remote string) *repoProbe {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = defaultRemote
	}
	return &repoProbe{
		ctx:       ctx,
		git:       git,
		dir:       dir,
		remote:    remote,
		cache:     map[string]probeEntry{},
		baseTrees: map[string]baseTreeEntry{},
	}
}

// run executes one read-only git command and caches its outcome.
func (p *repoProbe) run(args ...string) (GitResult, error) {
	key := strings.Join(args, "\x00")
	if entry, ok := p.cache[key]; ok {
		return entry.res, entry.err
	}
	res, err := p.git.Run(p.ctx, p.dir, args...)
	p.cache[key] = probeEntry{res: res, err: err}
	return res, err
}

// text returns the trimmed standard output of a cached git command.
func (p *repoProbe) text(args ...string) (string, error) {
	res, err := p.run(args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

// remoteDefaultBranch reports the default branch of the probe remote. It uses
// the remote tracking HEAD first and ls-remote as a fallback. It never guesses
// a branch name: an unreachable remote or an unknown default is an error that
// explains why the base branch could not be resolved.
func (p *repoProbe) remoteDefaultBranch() (string, error) {
	if p.remoteDefaultSet {
		return p.remoteDefault, p.remoteDefaultErr
	}
	branch, err := p.remoteDefaultBranchUncached()
	p.remoteDefaultSet = true
	p.remoteDefault = branch
	p.remoteDefaultErr = err
	return branch, err
}

// cachedRemoteDefaultBranch returns a previously resolved remote default
// branch without running git again. It lets a request whose base branch was
// just resolved over ls-remote reuse that answer for the protected branch
// check instead of failing because the local tracking HEAD is absent.
func (p *repoProbe) cachedRemoteDefaultBranch() (string, error, bool) {
	if !p.remoteDefaultSet {
		return "", nil, false
	}
	return p.remoteDefault, p.remoteDefaultErr, true
}

func (p *repoProbe) remoteDefaultBranchUncached() (string, error) {
	if p.dir == "" {
		return "", errors.New("worktree: resolving the base branch needs a repository directory")
	}
	if known, ok := p.knownRemoteDefaultBranch(); ok {
		return known, nil
	}
	res, err := p.run("ls-remote", "--symref", p.remote, "HEAD")
	if err != nil {
		var cmdErr *GitCommandError
		if errors.As(err, &cmdErr) && strings.Contains(strings.ToLower(cmdErr.Result.Stderr), "does not appear to be a git repository") {
			return "", fmt.Errorf("worktree: resolve the default branch of remote %q: the remote is not configured or unreadable: %w", p.remote, err)
		}
		return "", fmt.Errorf("worktree: resolve the default branch of remote %q: %w", p.remote, err)
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		fields := strings.Fields(line)
		// ls-remote --symref prints "ref: refs/heads/<branch>\tHEAD".
		if len(fields) >= 3 && fields[0] == "ref:" && fields[2] == "HEAD" && strings.HasPrefix(fields[1], "refs/heads/") {
			return strings.TrimPrefix(fields[1], "refs/heads/"), nil
		}
	}
	return "", fmt.Errorf("worktree: remote %q reports no default branch; pass baseBranch explicitly", p.remote)
}

// knownRemoteDefaultBranch reports the default branch of the probe remote when
// it can be read locally from refs/remotes/<remote>/HEAD. It never touches the
// network, so callers that already know the base branch can guard against a
// differently named default without paying for an ls-remote.
func (p *repoProbe) knownRemoteDefaultBranch() (string, bool) {
	if p.dir == "" {
		return "", false
	}
	value, err := p.text("symbolic-ref", "--quiet", "--short", "refs/remotes/"+p.remote+"/HEAD")
	if err != nil {
		return "", false
	}
	prefix := p.remote + "/"
	if !strings.HasPrefix(value, prefix) || len(value) <= len(prefix) {
		return "", false
	}
	return strings.TrimPrefix(value, prefix), true
}

// missingRemoteDefaultReason explains why the default branch of the remote
// could not be read from the local tracking refs. It only inspects the local
// configuration, so it never reaches for the network.
func (p *repoProbe) missingRemoteDefaultReason() error {
	if _, err := p.run("remote", "get-url", p.remote); err != nil {
		return fmt.Errorf("remote %q is not configured: %w", p.remote, err)
	}
	return fmt.Errorf("remote %q has no refs/remotes/%s/HEAD yet; run git remote set-head %s --auto in the repository so the default branch can be checked", p.remote, p.remote, p.remote)
}

// resolveBaseBranch returns requested when it is set, otherwise the remote
// default branch. It never falls back to a guessed branch name.
func (p *repoProbe) resolveBaseBranch(requested string) (string, error) {
	if branch := strings.TrimSpace(requested); branch != "" {
		return branch, nil
	}
	return p.remoteDefaultBranch()
}

// resolvedBaseBranch returns requested, or the cached remote default branch
// when requested is empty and the default is known.
func (p *repoProbe) resolvedBaseBranch() string {
	branch, err := p.remoteDefaultBranch()
	if err != nil {
		return ""
	}
	return branch
}

// baseRefCandidates lists the refs that may stand for base, most authoritative
// first: the remote tracking branch a pull request is compared against, then
// the local base branch for a repository without a remote tracking branch, then
// the raw name so a tag or another commitish still resolves.
func (p *repoProbe) baseRefCandidates(base string) []string {
	return []string{
		"refs/remotes/" + p.remote + "/" + base,
		"refs/heads/" + base,
		base,
	}
}

// currentBaseRef returns the ref that best represents base. The remote tracking
// branch always wins over a local base branch, even when the local branch is
// further ahead, because the pull request brings the commits the local branch
// has and the remote does not. The local branch is only used when the
// repository has no remote tracking branch for base.
func (p *repoProbe) currentBaseRef(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	for _, ref := range p.baseRefCandidates(base) {
		if p.refExists(ref) {
			return ref
		}
	}
	return base
}

// refExists reports whether ref resolves to a commit.
func (p *repoProbe) refExists(ref string) bool {
	value, err := p.text("rev-parse", "--verify", "--quiet", ref)
	return err == nil && value != ""
}

// mergeBase reports the merge base of baseRef and HEAD. It returns an empty
// string when the two refs share no history.
func (p *repoProbe) mergeBase(baseRef string) (string, error) {
	value, err := p.text("merge-base", baseRef, "HEAD")
	if err != nil {
		var cmdErr *GitCommandError
		if errors.As(err, &cmdErr) && cmdErr.Result.ExitCode == 1 {
			return "", nil
		}
		return "", fmt.Errorf("worktree: find merge base of %s and HEAD: %w", baseRef, err)
	}
	return value, nil
}

// baseTree returns the merge base commit of base and HEAD together with
// every path present in that base commit tree. Without a common ancestor the
// base is the empty tree, so the set is empty and every path counts as new.
// The lookup runs once per probe regardless of how many callers need it.
func (p *repoProbe) baseTree(base string) (string, map[string]struct{}, error) {
	base = strings.TrimSpace(base)
	if entry, ok := p.baseTrees[base]; ok {
		return entry.commit, entry.paths, entry.err
	}
	commit, err := p.bestBaseCommit(base)
	if err != nil {
		p.baseTrees[base] = baseTreeEntry{err: err}
		return "", nil, err
	}
	paths := map[string]struct{}{}
	if commit != "" {
		res, err := p.run("ls-tree", "-r", "-z", "--name-only", commit)
		if err != nil {
			wrapped := fmt.Errorf("worktree: list files at base commit %s: %w", commit, err)
			p.baseTrees[base] = baseTreeEntry{err: wrapped}
			return "", nil, wrapped
		}
		for _, path := range parseZList(res.Stdout) {
			paths[path] = struct{}{}
		}
	}
	p.baseTrees[base] = baseTreeEntry{commit: commit, paths: paths}
	return commit, paths, nil
}

// bestBaseCommit picks the merge base of the authoritative base ref and HEAD.
// The remote tracking branch wins whenever it exists, so a local base branch
// that holds commits nobody pushed cannot shrink the file list a pull request
// would bring in. The local branch is used only when the repository has no
// remote tracking branch for base.
func (p *repoProbe) bestBaseCommit(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", nil
	}
	for _, ref := range p.baseRefCandidates(base) {
		if !p.refExists(ref) {
			continue
		}
		baseCommit, err := p.mergeBase(ref)
		if err != nil {
			return "", err
		}
		if baseCommit == "" {
			continue
		}
		return baseCommit, nil
	}
	return "", nil
}
