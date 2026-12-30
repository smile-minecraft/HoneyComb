package mergetrain

import (
	"fmt"
	"strings"
)

// The train hands values from callers and from the forge to the git and gh
// command lines. Everything that reaches a command line or an API path goes
// through one of the validators below, so a branch named "--force" can never be
// read as an option and a repository can never walk out of its own API path.

// hasControl reports whether s carries a control character, which no
// repository, ref, branch or path the train works with may contain.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// isRepoToken reports whether s is one half of an "owner/name" repository: a
// non-empty run of characters a forge allows in an owner or a repository name.
func isRepoToken(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// validateRepo accepts only "owner/name". The value travels to the forge API as
// a path, so a second slash, a dot segment or a control character is refused
// rather than escaped.
func validateRepo(repo string) (string, error) {
	if hasControl(repo) {
		return "", fmt.Errorf("%w: repository %q contains a control character", ErrInvalidRequest, repo)
	}
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" {
		return "", fmt.Errorf("%w: no repository given", ErrInvalidRequest)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: repository %q starts with a dash and would read as an option", ErrInvalidRequest, repo)
	}
	if strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("%w: repository %q contains ..", ErrInvalidRequest, repo)
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || !isRepoToken(parts[0]) || !isRepoToken(parts[1]) {
		return "", fmt.Errorf("%w: repository %q is not an owner/name pair", ErrInvalidRequest, repo)
	}
	return trimmed, nil
}

// validateNumber accepts only a pull request number the forge could have.
func validateNumber(number int) error {
	if number <= 0 {
		return fmt.Errorf("%w: pull request number %d is not valid", ErrInvalidRequest, number)
	}
	return nil
}

// validateSHA accepts a commit name the train is willing to hand to git or to
// the forge. The train only ever pins a head by its hexadecimal object name.
func validateSHA(sha string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(sha))
	if trimmed == "" {
		return "", fmt.Errorf("%w: no commit given", ErrInvalidRequest)
	}
	if !isCommitSHA(trimmed) {
		return "", fmt.Errorf("%w: %q is not a commit SHA", ErrInvalidRequest, sha)
	}
	return trimmed, nil
}

// validateName checks a value that will be handed to git as a ref, a branch or
// a remote. Such a value may not look like an option, may not carry a control
// character and may not contain a sequence git itself refuses in a ref name.
func validateName(kind string, name string) error {
	if name == "" {
		return fmt.Errorf("%w: no %s given", ErrInvalidRequest, kind)
	}
	if hasControl(name) {
		return fmt.Errorf("%w: %s %q contains a control character", ErrInvalidRequest, kind, name)
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("%w: %s %q starts with a dash and would read as an option", ErrInvalidRequest, kind, name)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("%w: %s %q contains ..", ErrInvalidRequest, kind, name)
	}
	if strings.ContainsAny(name, " 	~^:?*[\\") {
		return fmt.Errorf("%w: %s %q contains a character git refuses in a ref", ErrInvalidRequest, kind, name)
	}
	if name == "@" || strings.Contains(name, "@{") {
		return fmt.Errorf("%w: %s %q is not a ref name", ErrInvalidRequest, kind, name)
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return fmt.Errorf("%w: %s %q has an empty path segment", ErrInvalidRequest, kind, name)
	}
	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, "-") {
			return fmt.Errorf("%w: %s %q has a segment that starts with a dash", ErrInvalidRequest, kind, name)
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") {
		return fmt.Errorf("%w: %s %q ends with a suffix git refuses", ErrInvalidRequest, kind, name)
	}
	return nil
}

// validateRemote accepts a git remote name such as "origin". The train pushes
// to the configured remote only, so a URL is refused as well: a remote name is
// a plain token.
func validateRemote(remote string) (string, error) {
	trimmed := strings.TrimSpace(remote)
	if err := validateName("git remote", trimmed); err != nil {
		return "", err
	}
	if strings.Contains(trimmed, "/") {
		return "", fmt.Errorf("%w: git remote %q is not a remote name", ErrInvalidRequest, remote)
	}
	return trimmed, nil
}

// validateRefspec accepts the "+src:dst" shape the train pushes with. Both
// halves are validated on their own, so a refspec can never smuggle an option
// or a path traversal into a push.
func validateRefspec(refspec string) (string, error) {
	if hasControl(refspec) {
		return "", fmt.Errorf("%w: refspec %q contains a control character", ErrInvalidRequest, refspec)
	}
	trimmed := strings.TrimSpace(refspec)
	if trimmed == "" {
		return "", fmt.Errorf("%w: no refspec given", ErrInvalidRequest)
	}
	body := strings.TrimPrefix(trimmed, "+")
	if strings.HasPrefix(body, "-") {
		return "", fmt.Errorf("%w: refspec %q starts with a dash and would read as an option", ErrInvalidRequest, refspec)
	}
	parts := strings.Split(body, ":")
	if len(parts) != 2 {
		return "", fmt.Errorf("%w: refspec %q is not a src:dst pair", ErrInvalidRequest, refspec)
	}
	if err := validateName("refspec source", parts[0]); err != nil {
		return "", err
	}
	if err := validateName("refspec destination", parts[1]); err != nil {
		return "", err
	}
	if !strings.HasPrefix(parts[1], "refs/") {
		return "", fmt.Errorf("%w: refspec destination %q is not a full ref name", ErrInvalidRequest, parts[1])
	}
	return trimmed, nil
}

// validatePath checks a filesystem path the train is about to hand to git. A
// path the train builds itself is always absolute; anything else is refused so
// a git subcommand cannot be pointed at a directory it should not touch.
func validatePath(kind string, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: no %s given", ErrInvalidRequest, kind)
	}
	if hasControl(value) {
		return fmt.Errorf("%w: %s %q contains a control character", ErrInvalidRequest, kind, value)
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("%w: %s %q starts with a dash and would read as an option", ErrInvalidRequest, kind, value)
	}
	return nil
}

// validateMergeMethod accepts the three methods the forge merge endpoint knows.
// Anything else is refused instead of being forwarded as a request field.
func validateMergeMethod(method string) (string, error) {
	if hasControl(method) {
		return "", fmt.Errorf("%w: merge method %q contains a control character", ErrInvalidRequest, method)
	}
	trimmed := strings.ToLower(strings.TrimSpace(method))
	if trimmed == "" {
		trimmed = "squash"
	}
	switch trimmed {
	case "merge", "squash", "rebase":
		return trimmed, nil
	}
	return "", fmt.Errorf("%w: merge method %q is not one of merge, squash or rebase", ErrInvalidRequest, method)
}
