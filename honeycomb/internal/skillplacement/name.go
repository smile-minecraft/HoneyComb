package skillplacement

import (
	"fmt"
	"strings"
)

// ValidateSkillName rejects anything that is not a plain identifier, which also
// rejects every path traversal attempt. A skill name becomes a directory name
// in the store and in every account, so it must be safe as one.
func ValidateSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrSkillName)
	}
	if len(name) > 128 {
		return fmt.Errorf("%w: %q is too long", ErrSkillName, name)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("%w: %q is not a valid skill name", ErrSkillName, name)
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		alnum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
		if alnum || ch == '_' || ch == '-' || ch == '.' {
			continue
		}
		return fmt.Errorf("%w: %q contains %q", ErrSkillName, name, string(ch))
	}
	if strings.HasPrefix(name, ".") {
		return fmt.Errorf("%w: %q must not start with a dot", ErrSkillName, name)
	}
	return nil
}

// skipDirectoryName reports whether a directory is never part of a package or
// a store listing: version control metadata, dependency trees and dot
// directories in general.
func skipDirectoryName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "node_modules":
		return true
	default:
		return false
	}
}
