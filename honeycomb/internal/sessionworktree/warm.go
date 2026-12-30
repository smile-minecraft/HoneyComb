package sessionworktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultWarmDirs are the dependency folders a warm-up looks at when the caller
// names none: the two folders a package manager fills that no agent can build
// or test without.
var DefaultWarmDirs = []string{"node_modules", ".venv"}

// WarmReport says what one warm-up did with each folder it was asked about. A
// name in Cloned is a folder the working copy received; a name in Skipped is a
// folder that was left alone.
type WarmReport struct {
	// Cloned names the folders the working copy received, by the name the
	// caller gave.
	Cloned []string
	// Skipped names the folders that were left alone: the project folder holds
	// none, the one it holds is a link or not a folder, the working copy
	// already has one, git does not ignore it, or the file system cannot clone
	// it without copying every byte.
	Skipped []string
}

// errCloneUnsupported reports a file system that cannot clone a file into a new
// name without writing every byte of it to storage of its own. A warm-up that
// meets it stops and skips the folder: a second full copy of every dependency
// is the disk and the time this call exists to save.
var errCloneUnsupported = errors.New("this file system cannot clone a file without copying it")

// WarmDependencies fills the working copy at targetRoot with the dependency
// folders of the project folder at sourceRoot, by cloning them copy-on-write
// where the file system can and by leaving them alone where it cannot. No byte
// of a dependency is ever copied.
//
// dirs names folders relative to the root of both trees, node_modules and .venv
// by default. A folder is cloned only when the project folder holds a folder of
// its own by that name, the working copy holds none yet, and git ignores it in
// the working copy, so the copy stays as clean as git left it. A folder that is
// left alone is named in the report instead of being reported as a failure; the
// call fails only when something outside those rules breaks, or when ctx ends.
func WarmDependencies(ctx context.Context, git Git, sourceRoot, targetRoot string, dirs []string) (WarmReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	source := strings.TrimSpace(sourceRoot)
	target := strings.TrimSpace(targetRoot)
	if source == "" || target == "" {
		return WarmReport{}, errors.New("warming a working copy needs the project folder and the working copy both")
	}
	if len(dirs) == 0 {
		dirs = DefaultWarmDirs
	}
	report := WarmReport{}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return report, fmt.Errorf("warming the working copy was cancelled: %w", err)
		}
		name, usable := warmName(dir)
		if !usable {
			report.Skipped = append(report.Skipped, strings.TrimSpace(dir))
			continue
		}
		cloned, err := warmFolder(ctx, git, source, target, name)
		if err != nil {
			return report, err
		}
		if cloned {
			report.Cloned = append(report.Cloned, name)
			continue
		}
		report.Skipped = append(report.Skipped, name)
	}
	return report, nil
}

// warmName reads one name of the list as a folder below the root of a tree. A
// name that leaves the tree, or that names the tree itself, is not a dependency
// folder: warming it would reach outside the two folders this call was given.
func warmName(dir string) (string, bool) {
	name := strings.TrimSpace(filepath.ToSlash(strings.TrimSpace(dir)))
	name = strings.TrimSuffix(name, "/")
	if name == "" || name == "." || strings.HasPrefix(name, "/") {
		return "", false
	}
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", false
	}
	return name, true
}

// warmFolder clones one dependency folder of the project folder into the
// working copy, and says whether it did. Every reason to leave the folder alone
// is an answer of its own and not a failure.
func warmFolder(ctx context.Context, git Git, sourceRoot, targetRoot, name string) (bool, error) {
	from := filepath.Join(sourceRoot, filepath.FromSlash(name))
	to := filepath.Join(targetRoot, filepath.FromSlash(name))
	info, err := os.Lstat(from)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("look at %s: %w", from, err)
	}
	// Only a folder of its own is a dependency folder. A link is left alone:
	// what it points at may live anywhere on the computer, and cloning it would
	// put files of another folder into the working copy.
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, nil
	}
	if _, err := os.Lstat(to); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("look at %s: %w", to, err)
	}
	// The folder the copy goes into has to be there already: making folders of
	// the working copy would leave git an entry it does not know.
	parent := filepath.Dir(to)
	if _, err := os.Lstat(parent); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("look at %s: %w", parent, err)
	}
	// A folder git does not ignore in the working copy would show up as a file
	// nobody committed: the copy would stop being clean the moment it is warmed.
	ignored, err := ignoredIn(ctx, git, targetRoot, name)
	if err != nil {
		return false, err
	}
	if !ignored {
		return false, nil
	}
	if err := cloneTree(from, to); err != nil {
		// A clone that stopped halfway leaves what it wrote behind: it is taken
		// back before the answer is given, so a folder reported as skipped is a
		// folder the working copy does not hold.
		if leftover := os.RemoveAll(to); leftover != nil {
			return false, fmt.Errorf("take back %s after a clone that stopped: %w", to, leftover)
		}
		if errors.Is(err, errCloneUnsupported) {
			return false, nil
		}
		return false, fmt.Errorf("clone %s into %s: %w", from, to, err)
	}
	return true, nil
}

// ignoredIn reports whether git ignores a folder of the working copy at root.
func ignoredIn(ctx context.Context, git Git, root, name string) (bool, error) {
	// The name is asked for with the slash of a folder, so a rule that ignores
	// folders only - node_modules/ - matches it.
	_, err := git.run(ctx, root, "check-ignore", "-q", "--", filepath.ToSlash(name)+"/")
	if err == nil {
		return true, nil
	}
	var failed *exec.ExitError
	if errors.As(err, &failed) && failed.ExitCode() == 1 {
		// 1 is git saying the name is not ignored, which is an answer and not a
		// failure of the call.
		return false, nil
	}
	return false, fmt.Errorf("ask git whether %s is ignored in %s: %w", name, root, err)
}
