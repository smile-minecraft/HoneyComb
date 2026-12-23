package sandbox

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"
)

// scopeSharedCase is one scope pattern and repository relative path pair the
// sandbox file check and the guarded publishing scope check must agree on.
type scopeSharedCase struct {
	name    string
	pattern string
	path    string
	want    bool
}

// scopeSharedCases pairs every documented scope pattern with several paths.
// internal/worktree/publish_attack_test.go keeps the same rows, so the write
// check and the publish scope check stay pinned to one expectation table.
func scopeSharedCases(root string) []scopeSharedCase {
	backslash := "\\"
	absScope := filepath.Join(root, "workbee")
	outsideScope := filepath.Join(filepath.Dir(root), "outside", "workbee")
	cases := []scopeSharedCase{
		{"bare directory matches itself", "workbee", "workbee", true},
		{"bare directory matches a child", "workbee", "workbee/x.go", true},
		{"bare directory matches a nested child", "workbee", "workbee/internal/worktree/pool.go", true},
		{"bare directory rejects a prefix sibling", "workbee", "hivework/x.go", false},
		{"bare directory is case sensitive", "workbee", "WORKBEE/x.go", false},

		{"trailing slash matches a child", "workbee/", "workbee/x.go", true},
		{"trailing slash matches a nested child", "workbee/", "workbee/internal/worktree/pool.go", true},
		{"trailing slash matches the directory", "workbee/", "workbee", true},
		{"trailing slash rejects a prefix sibling", "workbee/", "hivework/x.go", false},

		{"double star matches a direct child", "workbee/**", "workbee/x.go", true},
		{"double star matches a nested child", "workbee/**", "workbee/a/b/c.go", true},
		{"double star matches the directory", "workbee/**", "workbee", true},
		{"double star rejects a prefix sibling", "workbee/**", "workbee-other/x.go", false},
		{"double star rejects a parent directory", "workbee/**", "x/workbee/x.go", false},

		{"absolute directory matches a child", absScope, "workbee/x.go", true},
		{"absolute directory matches a nested child", absScope, "workbee/deep/y.go", true},
		{"absolute directory rejects a sibling", absScope, "hivework/x.go", false},

		{"absolute double star matches a child", absScope + "/**", "workbee/x.go", true},
		{"absolute double star matches a nested child", absScope + "/**", "workbee/deep/y.go", true},
		{"absolute double star rejects a sibling", absScope + "/**", "hivework/x.go", false},

		{"absolute path outside root matches nothing", outsideScope, "workbee/x.go", false},
		{"absolute path outside root rejects its own subtree name", outsideScope, "outside/workbee/x.go", false},

		{"star matches one segment only", "*.go", "pool.go", true},
		{"star rejects a nested file", "*.go", "workbee/pool.go", false},
		{"star rejects a longer suffix", "*.go", "pool.go.bak", false},
		{"star rejects another extension", "*.go", "readme.md", false},

		{"question mark matches one byte", "a?c/**", "abc/x.go", true},
		{"question mark matches a nested child", "a?c/**", "abc/deep/y.go", true},
		{"question mark needs exactly one byte", "a?c/**", "ac/x.go", false},
		{"question mark rejects two bytes", "a?c/**", "abbc/x.go", false},

		{"leading dot slash matches a child", "./workbee", "workbee/x.go", true},
		{"leading dot slash matches the directory", "./workbee", "workbee", true},
		{"leading dot slash rejects a sibling", "./workbee", "hivework/x.go", false},

		{"backslashes in a pattern are separators", "workbee" + backslash + "**", "workbee/x.go", true},
	}
	if runtime.GOOS != "windows" {
		// Outside Windows a backslash is an ordinary file name character, so a
		// root level file called "workbee\evil.txt" is not inside workbee/**.
		cases = append(cases,
			scopeSharedCase{"backslash file name stays outside", "workbee/**", "workbee" + backslash + "evil.txt", false},
			scopeSharedCase{"backslash file name is not a separator", "workbee/**", "workbee" + backslash + "internal" + backslash + "pool.go", false},
		)
	}
	return cases
}

// TestScopeSharedWithPublishMatcher pins the sandbox write check to the scope
// verdicts the guarded publishing path reports for the same pattern and path.
func TestScopeSharedWithPublishMatcher(t *testing.T) {
	root := t.TempDir()
	for _, tc := range scopeSharedCases(root) {
		t.Run(tc.name, func(t *testing.T) {
			scopes := []string{tc.pattern}
			if got := PathInScope(root, scopes, tc.path); got != tc.want {
				t.Errorf("PathInScope(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
			}
			policy := Policy{Role: RoleWorker, WorktreeRoot: root, ScopePaths: scopes}
			_, writeErr := policy.CheckPath(tc.path, true)
			if allowed := writeErr == nil; allowed != tc.want {
				t.Errorf("Policy.CheckPath(%q, write) under scope %q error = %v, want allowed=%v", tc.path, tc.pattern, writeErr, tc.want)
			}
			if writeErr != nil && !errors.Is(writeErr, ErrScopeViolation) {
				t.Errorf("Policy.CheckPath(%q, write) error = %v, want %v", tc.path, writeErr, ErrScopeViolation)
			}
			// Scope patterns limit writes only: reading the same path is allowed.
			if _, readErr := policy.CheckPath(tc.path, false); readErr != nil {
				t.Errorf("Policy.CheckPath(%q, read) error = %v, want nil", tc.path, readErr)
			}
		})
	}
}
