//go:build darwin

package sandbox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// defaultTmpAliasBaseDir is the production parent of the short TMPDIR alias
// directories: /tmp/wb<uid>/<hash> stays far below the 104-byte macOS unix
// socket path limit.
const defaultTmpAliasBaseDir = "/tmp"

// tmpAliasBaseDir is the parent of the short TMPDIR alias directories. It is
// a variable so tests never have to touch /tmp itself.
var tmpAliasBaseDir = defaultTmpAliasBaseDir

// tmpAliasFallbackBaseDir is the second candidate base for the alias
// directories. Production leaves it empty so the host TMPDIR is used; tests
// point it at a throwaway directory.
var tmpAliasFallbackBaseDir = ""

// tmpAliasBaseDirs returns the candidate parents of the short TMPDIR alias
// directories in priority order: the configured base (/tmp in production), an
// explicitly configured fallback, and the host TMPDIR. /tmp gives the shortest
// path for unix sockets, but a sandbox can deny writes below it, so a runner
// that cannot use it falls through to the next writable base instead of
// failing every command.
func tmpAliasBaseDirs() []string {
	candidates := []string{tmpAliasBaseDir, tmpAliasFallbackBaseDir, os.TempDir()}
	bases := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || !filepath.IsAbs(trimmed) {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		duplicate := false
		for _, base := range bases {
			if base == cleaned {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		bases = append(bases, cleaned)
	}
	return bases
}

// isTmpAliasBase reports whether dir is one of the candidate alias bases.
func isTmpAliasBase(dir string) bool {
	cleaned := filepath.Clean(dir)
	for _, base := range tmpAliasBaseDirs() {
		if base == cleaned {
			return true
		}
	}
	return false
}

func randomAliasSuffix(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("%w: random tmp alias suffix: %v", ErrToolCacheUnsafe, err)
	}
	return hex.EncodeToString(buf), nil
}

func tmpAliasEntryName(tmpDir string) string {
	sum := sha256.Sum256([]byte(tmpDir))
	return hex.EncodeToString(sum[:])[:12]
}

func tmpAliasParentPrefix(uid int) string {
	return fmt.Sprintf("wb%d", uid)
}

func aliasDirOwnedByUID(info os.FileInfo, uid int) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == uid
}

// validTmpAliasParent reports whether path is a private 0700 directory owned
// by uid and named wb<uid> or wb<uid>-<suffix> directly below the alias base.
func validTmpAliasParent(path string, uid int) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	if !isTmpAliasBase(filepath.Dir(path)) {
		return false
	}
	prefix := tmpAliasParentPrefix(uid)
	name := filepath.Base(path)
	if name != prefix && !strings.HasPrefix(name, prefix+"-") {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	if !aliasDirOwnedByUID(info, uid) || info.Mode().Perm() != 0o700 {
		return false
	}
	return true
}

func validTmpAliasPath(alias, target string, uid int) bool {
	if alias == "" || !filepath.IsAbs(alias) || filepath.Clean(alias) != alias {
		return false
	}
	parent := filepath.Dir(alias)
	if !validTmpAliasParent(parent, uid) {
		return false
	}
	info, err := os.Lstat(alias)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	link, err := os.Readlink(alias)
	return err == nil && link == target
}

// ensureTmpAliasParentIn returns <base>/wb<uid> when it is a private directory
// owned by this user. A directory occupied by someone else, a symlink, or a
// directory with looser permissions is never reused: a fresh random name is
// created instead.
func ensureTmpAliasParentIn(baseDir string, uid int) (string, error) {
	base := filepath.Join(baseDir, tmpAliasParentPrefix(uid))
	if _, err := os.Lstat(base); err == nil {
		if validTmpAliasParent(base, uid) {
			return base, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: stat tmp alias root %q: %v", ErrToolCacheUnsafe, base, err)
	}
	if err := os.Mkdir(base, 0o700); err == nil {
		if validTmpAliasParent(base, uid) {
			return base, nil
		}
		return "", fmt.Errorf("%w: tmp alias root %q is not usable", ErrToolCacheUnsafe, base)
	} else if !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%w: create tmp alias root %q: %v", ErrToolCacheUnsafe, base, err)
	} else if validTmpAliasParent(base, uid) {
		// Another runner created the canonical private directory between our
		// stat and mkdir; share it instead of creating a fallback parent.
		return base, nil
	}
	// The canonical name is occupied by a directory we must not use.
	for i := 0; i < 32; i++ {
		suffix, err := randomAliasSuffix(8)
		if err != nil {
			return "", err
		}
		alt := filepath.Join(baseDir, tmpAliasParentPrefix(uid)+"-"+suffix)
		if err := os.Mkdir(alt, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", fmt.Errorf("%w: create tmp alias root %q: %v", ErrToolCacheUnsafe, alt, err)
		}
		if validTmpAliasParent(alt, uid) {
			return alt, nil
		}
		return "", fmt.Errorf("%w: tmp alias root %q is not usable", ErrToolCacheUnsafe, alt)
	}
	return "", fmt.Errorf("%w: cannot allocate tmp alias root below %q", ErrToolCacheUnsafe, baseDir)
}

// prepareToolCacheTmpAlias creates a short symlink below the first writable
// alias base that points at the project's tmp cache leaf. The symlink's
// directory must be a real 0700 directory owned by this user; occupied names
// get a fresh random alias.
func prepareToolCacheTmpAlias(projectDir, tmpDir string) (string, error) {
	uid := os.Getuid()
	aliasFile := filepath.Join(projectDir, toolCacheTmpAliasName)
	data, err := readToolCacheFile(aliasFile, 4096)
	if err == nil {
		candidate := strings.TrimSpace(string(data))
		if validTmpAliasPath(candidate, tmpDir, uid) {
			return candidate, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: read tmp alias record: %v", ErrToolCacheUnsafe, err)
	}

	alias, err := createTmpAlias(uid, tmpDir)
	if err != nil {
		return "", err
	}
	if err := writeToolCacheAliasFile(aliasFile, alias+"\n"); err != nil {
		return "", err
	}
	return alias, nil
}

// createTmpAlias links tmpDir into the first alias base that accepts it end to
// end. A base can refuse the alias directory or the symlink itself, and a
// sandbox that denies writes below /tmp refuses both, so each candidate is
// tried as a whole before the next one.
func createTmpAlias(uid int, tmpDir string) (string, error) {
	var firstErr error
	for _, base := range tmpAliasBaseDirs() {
		parent, err := ensureTmpAliasParentIn(base, uid)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		alias, err := createTmpAliasIn(parent, uid, tmpDir)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return alias, nil
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("%w: no usable tmp alias base directory", ErrToolCacheUnsafe)
	}
	return "", firstErr
}

// createTmpAliasIn links tmpDir into parent. An occupied name is never reused
// or replaced; a fresh random suffix is tried instead.
func createTmpAliasIn(parent string, uid int, tmpDir string) (string, error) {
	prefix := tmpAliasEntryName(tmpDir)
	name := prefix
	for i := 0; i < 32; i++ {
		candidate := filepath.Join(parent, name)
		symlinkErr := os.Symlink(tmpDir, candidate)
		if symlinkErr == nil {
			return candidate, nil
		}
		if !errors.Is(symlinkErr, os.ErrExist) {
			return "", fmt.Errorf("%w: create tmp alias %q: %v", ErrToolCacheUnsafe, candidate, symlinkErr)
		}
		if validTmpAliasPath(candidate, tmpDir, uid) {
			return candidate, nil
		}
		suffix, suffixErr := randomAliasSuffix(4)
		if suffixErr != nil {
			return "", suffixErr
		}
		name = prefix + "-" + suffix
	}
	return "", fmt.Errorf("%w: cannot allocate tmp alias below %q", ErrToolCacheUnsafe, parent)
}

func validToolCacheTmpAlias(projectDir, alias string) bool {
	if alias == "" {
		return false
	}
	tmpDir := filepath.Join(projectDir, "tmp")
	if !validTmpAliasPath(alias, tmpDir, os.Getuid()) {
		return false
	}
	data, err := readToolCacheFile(filepath.Join(projectDir, toolCacheTmpAliasName), 4096)
	return err == nil && strings.TrimSpace(string(data)) == alias
}

// removeToolCacheTmpAlias removes only the symlink this project recorded and
// only when it still points at the project's tmp leaf inside a private alias
// directory. The symlink target is never touched.
func removeToolCacheTmpAlias(projectDir string) bool {
	data, err := readToolCacheFile(filepath.Join(projectDir, toolCacheTmpAliasName), 4096)
	if err != nil {
		return false
	}
	uid := os.Getuid()
	alias := strings.TrimSpace(string(data))
	if !validTmpAliasPath(alias, filepath.Join(projectDir, "tmp"), uid) {
		return false
	}
	if err := os.Remove(alias); err != nil {
		return false
	}
	// Remove the private alias directory only when it is now empty.
	_ = os.Remove(filepath.Dir(alias))
	return true
}

// cleanupToolCacheTmpAlias removes the recorded short TMPDIR symlink and its
// record when the last runner closes its project cache. Only a symlink this
// project recorded below a private alias directory and pointing at its tmp
// leaf is removed; the target directory and anything else are left alone.
func cleanupToolCacheTmpAlias(projectDir string) {
	if !removeToolCacheTmpAlias(projectDir) {
		return
	}
	record := filepath.Join(projectDir, toolCacheTmpAliasName)
	info, err := os.Lstat(record)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return
	}
	_ = os.Remove(record)
}
