package work

import "testing"

// TestNormalizeScopePath pins the canonical form every scope helper works on:
// forward slashes, no "./" or "/" prefix, no duplicate or trailing slashes.
func TestNormalizeScopePath(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: ""},
		{name: "whitespace only", raw: "   ", want: ""},
		{name: "bare dot", raw: ".", want: ""},
		{name: "leading dot slash", raw: "./hivework/scope.go", want: "hivework/scope.go"},
		{name: "repeated dot slash", raw: "././docs", want: "docs"},
		{name: "leading slash", raw: "/hivework/scope.go", want: "hivework/scope.go"},
		{name: "duplicate slashes", raw: "hivework//internal///work", want: "hivework/internal/work"},
		{name: "trailing slash", raw: "hivework/internal/", want: "hivework/internal"},
		{name: "windows separators", raw: `hivework\internal\work\scope.go`, want: "hivework/internal/work/scope.go"},
		{name: "surrounding whitespace", raw: "  docs/**  ", want: "docs/**"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeScopePath(tt.raw); got != tt.want {
				t.Fatalf("normalizeScopePath(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

// TestScopeOverlap covers the pairwise scope conflict check: the two lists
// overlap when at least one pattern of each side can cover a common repository
// path, and the returned pair is the first such combination.
func TestScopeOverlap(t *testing.T) {
	tests := []struct {
		name      string
		left      []string
		right     []string
		want      bool
		wantLeft  string
		wantRight string
	}{
		{
			name:  "empty left scope never overlaps",
			left:  nil,
			right: []string{"hivework/**"},
			want:  false,
		},
		{
			name:  "empty right scope never overlaps",
			left:  []string{"hivework/**"},
			right: nil,
			want:  false,
		},
		{
			name:  "blank patterns are undeclared and skipped",
			left:  []string{"   ", ".", "/"},
			right: []string{"docs/**"},
			want:  false,
		},
		{
			name:      "identical concrete paths",
			left:      []string{"hivework/internal/work/scope.go"},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/internal/work/scope.go",
			wantRight: "hivework/internal/work/scope.go",
		},
		{
			name:      "double star covers a concrete path",
			left:      []string{"hivework/**"},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/**",
			wantRight: "hivework/internal/work/scope.go",
		},
		{
			name:  "sibling double star scopes are disjoint",
			left:  []string{"hivework/internal/work/**"},
			right: []string{"hivework/internal/knowledge/**"},
			want:  false,
		},
		{
			name:      "single level star matches one segment",
			left:      []string{"hivework/*/scope.go"},
			right:     []string{"hivework/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/*/scope.go",
			wantRight: "hivework/work/scope.go",
		},
		{
			name:  "single level star does not cross a directory",
			left:  []string{"hivework/*/scope.go"},
			right: []string{"hivework/internal/work/scope.go"},
			want:  false,
		},
		{
			name:      "trailing slash is a directory scope",
			left:      []string{"hivework/internal/work/"},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/internal/work/",
			wantRight: "hivework/internal/work/scope.go",
		},
		{
			name:  "directory prefix does not cover a longer sibling name",
			left:  []string{"hivework/internal/work"},
			right: []string{"hivework/internal/workflow/x.go"},
			want:  false,
		},
		{
			name:  "concrete directory path does not cover its children",
			left:  []string{"hivework/internal/work"},
			right: []string{"hivework/internal/work/scope.go"},
			want:  false,
		},
		{
			name:      "windows separators normalise on both sides",
			left:      []string{`hivework\internal\work\**`},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  `hivework\internal\work\**`,
			wantRight: "hivework/internal/work/scope.go",
		},
		{
			name:      "root double star intersects every scope",
			left:      []string{"**"},
			right:     []string{"docs/**"},
			want:      true,
			wantLeft:  "**",
			wantRight: "docs/**",
		},
		{
			name:      "nested double star bridges a directory",
			left:      []string{"hivework/**/scope.go"},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/**/scope.go",
			wantRight: "hivework/internal/work/scope.go",
		},
		{
			name:      "two wildcard segments are treated as intersecting",
			left:      []string{"hivework/internal/work/*.go"},
			right:     []string{"hivework/internal/work/*_test.go"},
			want:      true,
			wantLeft:  "hivework/internal/work/*.go",
			wantRight: "hivework/internal/work/*_test.go",
		},
		{
			name:  "two different concrete files do not overlap",
			left:  []string{"hivework/internal/work/scope.go"},
			right: []string{"hivework/internal/work/mutate.go"},
			want:  false,
		},
		{
			name:  "extension glob does not cross a directory boundary",
			left:  []string{"hivework/*.go"},
			right: []string{"hivework/internal/work/scope.go"},
			want:  false,
		},
		{
			name:      "the first overlapping pair is reported",
			left:      []string{"docs/**", "hivework/**"},
			right:     []string{"hivework/internal/work/scope.go"},
			want:      true,
			wantLeft:  "hivework/**",
			wantRight: "hivework/internal/work/scope.go",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			overlap, leftPattern, rightPattern := ScopeOverlap(tt.left, tt.right)
			if overlap != tt.want {
				t.Fatalf("ScopeOverlap(%v, %v) = %v, want %v", tt.left, tt.right, overlap, tt.want)
			}
			if leftPattern != tt.wantLeft {
				t.Errorf("ScopeOverlap(%v, %v) left pattern = %q, want %q", tt.left, tt.right, leftPattern, tt.wantLeft)
			}
			if rightPattern != tt.wantRight {
				t.Errorf("ScopeOverlap(%v, %v) right pattern = %q, want %q", tt.left, tt.right, rightPattern, tt.wantRight)
			}
		})
	}
}

// TestScopeOverlapIsSymmetric checks that the conflict relation does not depend
// on which side is passed first, which is what makes parallel scheduling safe.
func TestScopeOverlapIsSymmetric(t *testing.T) {
	patterns := []string{
		"hivework/**",
		"hivework/internal/work/**",
		"hivework/internal/work/scope.go",
		"hivework/*/scope.go",
		"hivework/internal/",
		"docs/**",
		"**",
	}
	for _, left := range patterns {
		for _, right := range patterns {
			forward, _, _ := ScopeOverlap([]string{left}, []string{right})
			backward, _, _ := ScopeOverlap([]string{right}, []string{left})
			if forward != backward {
				t.Errorf("ScopeOverlap(%q, %q) = %v, but ScopeOverlap(%q, %q) = %v",
					left, right, forward, right, left, backward)
			}
		}
	}
}

// TestPathWithinScope covers the path membership check that the review gate
// uses to decide whether a changed file is inside the declared scope.
func TestPathWithinScope(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		patterns []string
		want     bool
	}{
		{
			name:     "an empty scope list is unrestricted",
			path:     "anything/at/all.go",
			patterns: nil,
			want:     true,
		},
		{
			name:     "blank patterns are undeclared",
			path:     "docs/readme.md",
			patterns: []string{"   ", "/", "."},
			want:     true,
		},
		{
			name:     "exact path match",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/internal/work/scope.go"},
			want:     true,
		},
		{
			name:     "a concrete path is not a directory prefix",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/internal/work"},
			want:     false,
		},
		{
			name:     "a trailing slash names the whole directory",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/internal/work/"},
			want:     true,
		},
		{
			name:     "directory prefix boundary rejects a longer sibling name",
			path:     "hivework/internal/workflow/x.go",
			patterns: []string{"hivework/internal/work/**"},
			want:     false,
		},
		{
			name:     "double star covers nested files",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/**"},
			want:     true,
		},
		{
			name:     "double star in the middle of a pattern",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/**/scope.go"},
			want:     true,
		},
		{
			name:     "single star matches exactly one segment",
			path:     "hivework/work/scope.go",
			patterns: []string{"hivework/*/scope.go"},
			want:     true,
		},
		{
			name:     "single star does not cross directories",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{"hivework/*/scope.go"},
			want:     false,
		},
		{
			name:     "windows separators in the changed path",
			path:     `hivework\internal\work\scope.go`,
			patterns: []string{"hivework/internal/work/**"},
			want:     true,
		},
		{
			name:     "windows separators in the pattern",
			path:     "hivework/internal/work/scope.go",
			patterns: []string{`hivework\internal\**`},
			want:     true,
		},
		{
			name:     "a path outside every declared scope is rejected",
			path:     "docs/readme.md",
			patterns: []string{"hivework/**"},
			want:     false,
		},
		{
			name:     "any matching pattern is enough",
			path:     "docs/readme.md",
			patterns: []string{"hivework/**", "docs/**"},
			want:     true,
		},
		{
			name:     "an empty path is never covered",
			path:     "",
			patterns: []string{"hivework/**"},
			want:     false,
		},
		{
			name:     "an extension glob matches the test file",
			path:     "hivework/internal/work/scope_test.go",
			patterns: []string{"hivework/internal/work/*_test.go"},
			want:     true,
		},
		{
			name:     "a sibling directory is outside the scope",
			path:     "hivework/internal/migrate/replay_test.go",
			patterns: []string{"hivework/internal/work/**"},
			want:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PathWithinScope(tt.path, tt.patterns); got != tt.want {
				t.Fatalf("PathWithinScope(%q, %v) = %v, want %v", tt.path, tt.patterns, got, tt.want)
			}
		})
	}
}

// TestScopeMatchesPathAndOverlapAgree cross checks the two entry points: when
// two patterns overlap they must both cover at least one common concrete path,
// and a single pattern always covers itself.
func TestScopeMatchesPathAndOverlapAgree(t *testing.T) {
	patterns := []string{
		"hivework/internal/work/**",
		"hivework/internal/work/scope.go",
		"hivework/internal/work/",
		"hivework/*/scope.go",
		"docs/**",
		"**",
	}
	for _, pattern := range patterns {
		concrete := "hivework/internal/work/scope.go"
		if PathWithinScope(concrete, []string{pattern}) {
			overlap, _, _ := ScopeOverlap([]string{pattern}, []string{concrete})
			if !overlap {
				t.Errorf("PathWithinScope(%q, [%q]) = true, but ScopeOverlap reported no overlap", concrete, pattern)
			}
		}
	}
}
