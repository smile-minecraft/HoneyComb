package intellect

import (
	"path"
	"strings"
)

// The scope comparison of the parallel batch rule mirrors the one HiveWork
// schedules with, so a batch this package calls disjoint is one a lead may
// actually dispatch side by side. The source is hivework/internal/work/scope.go,
// which this package cannot import because it lives in the internal tree of the
// hivework module; mirror it here and keep the two in step when it changes.
//
// A scope pattern is a repository relative glob. A pattern without wildcards
// names one concrete path, a trailing slash is shorthand for the whole
// directory, and the "**" segment matches zero or more path segments. An empty
// pattern list means "no declared scope": the work item does not restrict its
// own paths and does not conflict with anybody else's scope.

// wildcardSegment is the segment that matches any number of path segments.
const wildcardSegment = "**"

// normalizeScopePath trims a repository relative path or pattern into its
// canonical form: forward slashes, no leading "./" or "/", no duplicate or
// trailing slashes.
func normalizeScopePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	for strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
	}
	trimmed = strings.TrimPrefix(trimmed, "/")
	for strings.Contains(trimmed, "//") {
		trimmed = strings.ReplaceAll(trimmed, "//", "/")
	}
	trimmed = strings.TrimSuffix(trimmed, "/")
	if trimmed == "." {
		return ""
	}
	return trimmed
}

// splitScopeSegments converts a normalized pattern into its segments, turning a
// trailing directory separator into an explicit "**" segment so that "dir/" and
// "dir/**" behave identically.
func splitScopeSegments(pattern string) []string {
	normalized := normalizeScopePath(pattern)
	if normalized == "" {
		return nil
	}
	if strings.HasSuffix(strings.TrimSpace(pattern), "/") {
		normalized += "/" + wildcardSegment
	}
	segments := strings.Split(normalized, "/")
	compact := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		compact = append(compact, segment)
	}
	return compact
}

// hasGlobMeta reports whether a segment contains wildcard characters.
func hasGlobMeta(segment string) bool {
	return strings.ContainsAny(segment, "*?[")
}

// segmentMayIntersect reports whether two pattern segments can match a common
// path segment. Two concrete segments must be equal; a concrete segment and a
// wildcard segment intersect when the concrete one matches the pattern. Two
// wildcard segments are treated as intersecting, because proving disjointness
// for arbitrary globs is not worth the risk of reporting conflicting work as
// parallel safe.
func segmentMayIntersect(left, right string) bool {
	leftMeta := hasGlobMeta(left)
	rightMeta := hasGlobMeta(right)
	switch {
	case !leftMeta && !rightMeta:
		return left == right
	case leftMeta && !rightMeta:
		matched, err := path.Match(left, right)
		return err != nil || matched
	case !leftMeta && rightMeta:
		matched, err := path.Match(right, left)
		return err != nil || matched
	default:
		return true
	}
}

// segmentMatcher decides whether two segment lists can match a common path.
// matchIndex memoizes already decided index pairs, which keeps the recursion
// linear for the short patterns a scope list contains.
type segmentMatcher struct {
	left  []string
	right []string
	seen  map[[2]int]bool
}

// intersect reports whether the segments after the two indexes can still match
// one common path.
func (m *segmentMatcher) intersect(i, j int) bool {
	if i == len(m.left) && j == len(m.right) {
		return true
	}
	// A side that is exhausted can only be matched when the other side still
	// has trailing "**" segments, which match zero remaining segments.
	if i == len(m.left) {
		return m.right[j] == wildcardSegment && m.intersect(i, j+1)
	}
	if j == len(m.right) {
		return m.left[i] == wildcardSegment && m.intersect(i+1, j)
	}
	key := [2]int{i, j}
	if m.seen[key] {
		return false
	}
	m.seen[key] = true

	if m.left[i] == wildcardSegment {
		// "**" matches zero segments, or it consumes one segment of the other
		// side and stays in place.
		return m.intersect(i+1, j) || m.intersect(i, j+1)
	}
	if m.right[j] == wildcardSegment {
		return m.intersect(i, j+1) || m.intersect(i+1, j)
	}
	if !segmentMayIntersect(m.left[i], m.right[j]) {
		return false
	}
	return m.intersect(i+1, j+1)
}

// scopePatternsIntersect reports whether two scope patterns can cover a common
// repository path.
func scopePatternsIntersect(left, right string) bool {
	leftSegments := splitScopeSegments(left)
	rightSegments := splitScopeSegments(right)
	if len(leftSegments) == 0 || len(rightSegments) == 0 {
		return false
	}
	matcher := &segmentMatcher{left: leftSegments, right: rightSegments, seen: map[[2]int]bool{}}
	return matcher.intersect(0, 0)
}

// scopesOverlap reports whether two scope path lists cover a common path. A list
// without a declared pattern overlaps nothing, which is the rule HiveWork
// applies: an item without a scope is never held back by another item's scope.
func scopesOverlap(left, right []string) bool {
	for _, leftPattern := range left {
		if normalizeScopePath(leftPattern) == "" {
			continue
		}
		for _, rightPattern := range right {
			if normalizeScopePath(rightPattern) == "" {
				continue
			}
			if scopePatternsIntersect(leftPattern, rightPattern) {
				return true
			}
		}
	}
	return false
}
