package protocol

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Response language presets. Any other well-formed language code or language
// name is accepted as well, so a user can ask for a language that has no
// preset here.
const (
	// ResponseLanguageAuto answers in the language the user writes in.
	ResponseLanguageAuto = "auto"
	// ResponseLanguageEnglish pins responses to English.
	ResponseLanguageEnglish = "en"
	// ResponseLanguageTraditionalChinese pins responses to Traditional Chinese.
	ResponseLanguageTraditionalChinese = "zh-TW"
	// ResponseLanguageSimplifiedChinese pins responses to Simplified Chinese.
	ResponseLanguageSimplifiedChinese = "zh-CN"
	// ResponseLanguageJapanese pins responses to Japanese.
	ResponseLanguageJapanese = "ja"
)

// Prompt injection defaults and limits.
const (
	// DefaultResponseLanguage keeps the response in the language the user writes in.
	DefaultResponseLanguage = ResponseLanguageAuto
	// DefaultInjectSubagents shares the injected prompt with subagents too.
	DefaultInjectSubagents = true
	// DefaultPromptInjectionEnabled turns prompt injection on by default.
	DefaultPromptInjectionEnabled = true
	// MaxResponseLanguageLength is the longest accepted language value, in runes.
	MaxResponseLanguageLength = 64
	// MaxCustomInstructionsBytes is the largest accepted custom instruction block (8 KiB).
	MaxCustomInstructionsBytes = 8 * 1024
)

// ResponseLanguageValues lists the built-in response language presets in a
// stable order. Custom language codes and names are accepted beyond this list.
func ResponseLanguageValues() []string {
	return []string{
		ResponseLanguageAuto,
		ResponseLanguageEnglish,
		ResponseLanguageTraditionalChinese,
		ResponseLanguageSimplifiedChinese,
		ResponseLanguageJapanese,
	}
}

// NormalizeResponseLanguage trims value, maps an empty value to
// ResponseLanguageAuto, and canonicalises the casing of a language tag such as
// "zh_tw" to "zh-TW". A custom language name that is not a language tag is
// returned trimmed and otherwise untouched.
func NormalizeResponseLanguage(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return DefaultResponseLanguage
	}
	if strings.EqualFold(trimmed, ResponseLanguageAuto) {
		return ResponseLanguageAuto
	}
	canonical, ok := canonicalLanguageTag(trimmed)
	if !ok {
		return trimmed
	}
	return canonical
}

// canonicalLanguageTag rewrites a well-formed language tag with the usual
// casing (primary subtag lowercase, two letter region uppercase, four letter
// script title case). It reports false when value is not a language tag, which
// keeps free-form language names such as "Japanese" untouched.
func canonicalLanguageTag(value string) (string, bool) {
	tag := strings.ReplaceAll(value, "_", "-")
	parts := strings.Split(tag, "-")
	if len(parts) == 0 || len(parts[0]) < 2 || len(parts[0]) > 3 || !isASCIIAlpha(parts[0]) {
		return "", false
	}
	out := make([]string, 0, len(parts))
	for i, part := range parts {
		if len(part) == 0 || len(part) > 8 || !isASCIIAlphaNumeric(part) {
			return "", false
		}
		switch {
		case i == 0:
			out = append(out, strings.ToLower(part))
		case len(part) == 4 && isASCIIAlpha(part):
			out = append(out, strings.ToUpper(part[:1])+strings.ToLower(part[1:]))
		case len(part) == 2 && isASCIIAlpha(part):
			out = append(out, strings.ToUpper(part))
		default:
			out = append(out, strings.ToLower(part))
		}
	}
	return strings.Join(out, "-"), true
}

// isASCIIAlpha reports whether value is one or more ASCII letters.
func isASCIIAlpha(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// isASCIIAlphaNumeric reports whether value is one or more ASCII letters or digits.
func isASCIIAlphaNumeric(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

// boolPointer returns a pointer to a copy of value.
func boolPointer(value bool) *bool {
	v := value
	return &v
}

// PromptInjectionPolicy controls whether HoneyComb injects the shared worker
// prompt into an agent session, which language the agent answers in, and what
// extra instructions ride along with it.
//
// Enabled and InjectSubagents are optional booleans so a value decoded from
// JSON can still be told apart from an explicit false: a nil pointer means
// "unset", which resolves to true. DefaultPromptInjectionPolicy and Normalize
// fill the default, and IsEnabled and InjectsSubagents read it without the
// caller having to check for nil.
type PromptInjectionPolicy struct {
	// Enabled turns prompt injection on. Nil means DefaultPromptInjectionEnabled.
	Enabled *bool `json:"enabled,omitempty"`
	// ResponseLanguage is the language the agent answers in. An empty value
	// means DefaultResponseLanguage.
	ResponseLanguage string `json:"responseLanguage,omitempty"`
	// CustomInstructions is extra instruction text appended to the injected
	// prompt. It is capped at MaxCustomInstructionsBytes.
	CustomInstructions string `json:"customInstructions,omitempty"`
	// InjectSubagents shares the injected prompt with spawned subagents. Nil
	// means DefaultInjectSubagents.
	InjectSubagents *bool `json:"injectSubagents,omitempty"`
}

// DefaultPromptInjectionPolicy returns the policy used when nothing is configured:
// injection on, the user's own language, no custom instructions, and the prompt
// shared with subagents.
func DefaultPromptInjectionPolicy() PromptInjectionPolicy {
	return PromptInjectionPolicy{
		Enabled:          boolPointer(DefaultPromptInjectionEnabled),
		ResponseLanguage: DefaultResponseLanguage,
		InjectSubagents:  boolPointer(DefaultInjectSubagents),
	}
}

// IsEnabled reports whether prompt injection is on. An unset flag means on.
func (p PromptInjectionPolicy) IsEnabled() bool {
	if p.Enabled == nil {
		return DefaultPromptInjectionEnabled
	}
	return *p.Enabled
}

// InjectsSubagents reports whether subagents receive the injected prompt. An
// unset flag means yes.
func (p PromptInjectionPolicy) InjectsSubagents() bool {
	if p.InjectSubagents == nil {
		return DefaultInjectSubagents
	}
	return *p.InjectSubagents
}

// Normalize returns a copy of p with defaults filled in: unset flags become
// explicit values, the response language is trimmed and canonicalised, and the
// custom instructions are trimmed. Out-of-range values are left for Validate to
// report instead of being silently repaired.
func (p PromptInjectionPolicy) Normalize() PromptInjectionPolicy {
	enabled := p.IsEnabled()
	p.Enabled = boolPointer(enabled)
	subagents := p.InjectsSubagents()
	p.InjectSubagents = boolPointer(subagents)
	p.ResponseLanguage = NormalizeResponseLanguage(p.ResponseLanguage)
	p.CustomInstructions = strings.TrimSpace(p.CustomInstructions)
	return p
}

// Validate returns a *ValidationError describing every invalid prompt
// injection field. The policy is validated in its normalized form, so an unset
// language is accepted as DefaultResponseLanguage.
func (p PromptInjectionPolicy) Validate() error {
	var v ValidationError
	n := p.Normalize()

	switch {
	case !utf8.ValidString(n.ResponseLanguage):
		v.add("responseLanguage", "must be valid UTF-8")
	case utf8.RuneCountInString(n.ResponseLanguage) > MaxResponseLanguageLength:
		v.add("responseLanguage", fmt.Sprintf("must be at most %d characters (got %d)",
			MaxResponseLanguageLength, utf8.RuneCountInString(n.ResponseLanguage)))
	case hasControlRune(n.ResponseLanguage):
		v.add("responseLanguage", "must not contain control characters or line breaks")
	}

	if len(n.CustomInstructions) > MaxCustomInstructionsBytes {
		v.add("customInstructions", fmt.Sprintf("must be at most %d bytes (got %d)",
			MaxCustomInstructionsBytes, len(n.CustomInstructions)))
	}
	if !utf8.ValidString(n.CustomInstructions) {
		v.add("customInstructions", "must be valid UTF-8")
	} else if hasForbiddenInstructionRune(n.CustomInstructions) {
		v.add("customInstructions", "must not contain NUL or control characters other than tab and line breaks")
	}
	return v.err()
}

// hasControlRune reports whether value contains a control character, including
// the newline and tab characters.
func hasControlRune(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// hasForbiddenInstructionRune reports whether value contains a control
// character that instruction text may not carry. Tabs and line breaks are
// allowed in instruction text.
func hasForbiddenInstructionRune(value string) bool {
	for _, r := range value {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// Swarm concurrency defaults and hard ceilings. HoneyComb runs work in two
// independent pools: WorkBee workers and peer agents.
const (
	// DefaultWorkBeePerSession is the default number of concurrent WorkBee workers
	// inside one session.
	DefaultWorkBeePerSession = 16
	// DefaultWorkBeeOverall is the default number of concurrent WorkBee workers
	// across every session.
	DefaultWorkBeeOverall = 24
	// DefaultPeerPerSession is the default number of concurrent peer agents inside
	// one session.
	DefaultPeerPerSession = 4
	// DefaultPeerOverall is the default number of concurrent peer agents across
	// every session.
	DefaultPeerOverall = 8
	// MaxWorkBeeConcurrency is the hard ceiling for the WorkBee pool, both per
	// session and overall.
	MaxWorkBeeConcurrency = 32
	// MaxPeerConcurrency is the hard ceiling for the peer pool, both per session
	// and overall.
	MaxPeerConcurrency = 16
)

// SwarmConcurrencyPolicy is the two-pool concurrency quota of a swarm run.
// Every field is a count of concurrently running agents; a zero value means the
// corresponding default applies.
type SwarmConcurrencyPolicy struct {
	// WorkBeePerSession is the WorkBee worker quota of one session.
	WorkBeePerSession int `json:"workBeePerSession"`
	// WorkBeeOverall is the WorkBee worker quota across all sessions.
	WorkBeeOverall int `json:"workBeeOverall"`
	// PeerPerSession is the peer agent quota of one session.
	PeerPerSession int `json:"peerPerSession"`
	// PeerOverall is the peer agent quota across all sessions.
	PeerOverall int `json:"peerOverall"`
}

// DefaultSwarmConcurrencyPolicy returns the quota used when nothing is configured.
func DefaultSwarmConcurrencyPolicy() SwarmConcurrencyPolicy {
	return SwarmConcurrencyPolicy{
		WorkBeePerSession: DefaultWorkBeePerSession,
		WorkBeeOverall:    DefaultWorkBeeOverall,
		PeerPerSession:    DefaultPeerPerSession,
		PeerOverall:       DefaultPeerOverall,
	}
}

// Normalize returns a copy of p with every zero quota replaced by its default.
// Negative and over-ceiling quotas are left untouched for Validate to report.
func (p SwarmConcurrencyPolicy) Normalize() SwarmConcurrencyPolicy {
	if p.WorkBeePerSession == 0 {
		p.WorkBeePerSession = DefaultWorkBeePerSession
	}
	if p.WorkBeeOverall == 0 {
		p.WorkBeeOverall = DefaultWorkBeeOverall
	}
	if p.PeerPerSession == 0 {
		p.PeerPerSession = DefaultPeerPerSession
	}
	if p.PeerOverall == 0 {
		p.PeerOverall = DefaultPeerOverall
	}
	return p
}

// Validate returns a *ValidationError describing every invalid quota. Negative
// quotas, quotas above the hard ceiling, and a per-session quota above the
// overall quota of the same pool are rejected. A zero quota is accepted and
// resolved through Normalize.
func (p SwarmConcurrencyPolicy) Validate() error {
	var v ValidationError
	n := p.Normalize()

	checkConcurrencyQuota(&v, "workBeePerSession", n.WorkBeePerSession, MaxWorkBeeConcurrency)
	checkConcurrencyQuota(&v, "workBeeOverall", n.WorkBeeOverall, MaxWorkBeeConcurrency)
	checkConcurrencyQuota(&v, "peerPerSession", n.PeerPerSession, MaxPeerConcurrency)
	checkConcurrencyQuota(&v, "peerOverall", n.PeerOverall, MaxPeerConcurrency)

	if !v.Has("workBeePerSession") && !v.Has("workBeeOverall") &&
		n.WorkBeePerSession > n.WorkBeeOverall {
		v.add("workBeePerSession", fmt.Sprintf("must not exceed workBeeOverall (%d > %d)",
			n.WorkBeePerSession, n.WorkBeeOverall))
	}
	if !v.Has("peerPerSession") && !v.Has("peerOverall") &&
		n.PeerPerSession > n.PeerOverall {
		v.add("peerPerSession", fmt.Sprintf("must not exceed peerOverall (%d > %d)",
			n.PeerPerSession, n.PeerOverall))
	}
	return v.err()
}

// checkConcurrencyQuota records a violation when value is negative or above ceiling.
func checkConcurrencyQuota(v *ValidationError, field string, value, ceiling int) {
	switch {
	case value < 0:
		v.add(field, fmt.Sprintf("must be greater than or equal to 0 (got %d)", value))
	case value > ceiling:
		v.add(field, fmt.Sprintf("must be at most %d (got %d)", ceiling, value))
	}
}

// scopeGlobStar is the path segment that matches zero or more path segments.
const scopeGlobStar = "**"

// Reasons reported by FindScopeConflicts.
const (
	// ScopeConflictExactPath means both tasks list the same normalized path.
	ScopeConflictExactPath = "exact-path"
	// ScopeConflictDirectoryPrefix means one plain path is a directory prefix of
	// the other, so the deeper path lives inside it.
	ScopeConflictDirectoryPrefix = "directory-prefix"
	// ScopeConflictGlobOverlap means at least one path uses * or ** and the two
	// patterns can match a common path.
	ScopeConflictGlobOverlap = "glob-overlap"
)

// ScopeTask is the part of a dispatched task that FindScopeConflicts needs: the
// task identity and the path patterns it is allowed to touch.
type ScopeTask struct {
	ID         string   `json:"id"`
	Title      string   `json:"title,omitempty"`
	ScopePaths []string `json:"scopePaths,omitempty"`
}

// ScopeConflict reports two tasks whose scope paths overlap, so running them
// at the same time could make both write the same file.
type ScopeConflict struct {
	// TaskA and TaskB identify the two conflicting tasks.
	TaskA string `json:"taskA"`
	TaskB string `json:"taskB"`
	// PathA and PathB are the conflicting scope paths, as the tasks declared them.
	PathA string `json:"pathA"`
	PathB string `json:"pathB"`
	// Reason is one of ScopeConflictExactPath, ScopeConflictDirectoryPrefix, or
	// ScopeConflictGlobOverlap.
	Reason string `json:"reason"`
}

// scopeEntry is one normalized scope path of one task.
type scopeEntry struct {
	label    string
	raw      string
	norm     string
	hasGlob  bool
	segments []string
}

// FindScopeConflicts reports every pair of tasks whose scope paths can touch
// the same file or directory, so a dispatcher can refuse to start the swarm or
// reshape the tasks before any agent runs. It is a pure function: the result
// depends only on tasks, is ordered by task index and then by the order the
// scope paths were declared, and is empty when nothing overlaps.
//
// Paths are compared after normalizing separators (Windows \ and Unix /),
// dropping leading ./ and repeated slashes, and folding the trailing slash of a
// directory. A path without any glob matches itself and everything below it, so
// "a/b" conflicts with "a/b/c.go". Single * matches inside one path segment and
// ** matches zero or more segments. Sibling names that merely share a prefix,
// such as "a/foo.go" and "a/foobar.go", do not conflict.
func FindScopeConflicts(tasks []ScopeTask) []ScopeConflict {
	entries := make([][]scopeEntry, len(tasks))
	for i, task := range tasks {
		label := strings.TrimSpace(task.ID)
		if label == "" {
			label = fmt.Sprintf("task#%d", i)
		}
		seen := make(map[string]bool, len(task.ScopePaths))
		for _, raw := range task.ScopePaths {
			entry, ok := newScopeEntry(label, raw)
			if !ok || seen[entry.norm] {
				continue
			}
			seen[entry.norm] = true
			entries[i] = append(entries[i], entry)
		}
	}

	conflicts := make([]ScopeConflict, 0)
	reported := make(map[string]bool)
	for i := 0; i < len(tasks); i++ {
		for j := i + 1; j < len(tasks); j++ {
			for _, a := range entries[i] {
				for _, b := range entries[j] {
					if !scopeSegmentsOverlap(a.segments, b.segments) {
						continue
					}
					key := a.label + "\x00" + b.label + "\x00" + a.norm + "\x00" + b.norm
					if reported[key] {
						continue
					}
					reported[key] = true
					conflicts = append(conflicts, ScopeConflict{
						TaskA:  a.label,
						TaskB:  b.label,
						PathA:  a.raw,
						PathB:  b.raw,
						Reason: scopeConflictReason(a, b),
					})
				}
			}
		}
	}
	return conflicts
}

// newScopeEntry normalizes one declared scope path. It reports false when the
// path carries no usable segment, which is the case for an empty path, "." or a
// bare root separator. A path without a glob gets a trailing ** segment so it
// also covers everything below it.
func newScopeEntry(label, raw string) (scopeEntry, bool) {
	norm := normalizeScopePath(raw)
	if norm == "" {
		return scopeEntry{}, false
	}
	hasGlob := strings.ContainsAny(norm, "*?")
	segments := strings.Split(norm, "/")
	if !hasGlob {
		segments = append(segments, scopeGlobStar)
	}
	return scopeEntry{
		label:    label,
		raw:      strings.TrimSpace(raw),
		norm:     norm,
		hasGlob:  hasGlob,
		segments: segments,
	}, true
}

// normalizeScopePath folds a declared scope path into a comparable form. It
// returns the empty string when nothing usable remains.
func normalizeScopePath(raw string) string {
	path := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	parts := strings.Split(path, "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		segments = append(segments, part)
	}
	if len(segments) == 0 {
		return ""
	}
	if isDriveSegment(segments[0]) {
		segments[0] = strings.ToUpper(segments[0])
	}
	return strings.Join(segments, "/")
}

// isDriveSegment reports whether segment is a Windows drive letter such as "C:".
func isDriveSegment(segment string) bool {
	if len(segment) != 2 || segment[1] != ':' {
		return false
	}
	c := segment[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// scopeConflictReason classifies why two overlapping scope paths collide.
func scopeConflictReason(a, b scopeEntry) string {
	switch {
	case a.norm == b.norm:
		return ScopeConflictExactPath
	case a.hasGlob || b.hasGlob:
		return ScopeConflictGlobOverlap
	default:
		return ScopeConflictDirectoryPrefix
	}
}

// scopeSegmentsOverlap reports whether two normalized segment patterns can
// match a common path. A ** segment matches zero or more segments, so a pattern
// ending in ** also matches its own prefix path.
func scopeSegmentsOverlap(a, b []string) bool {
	return segmentsOverlapFrom(a, b, 0, 0, make(map[[2]int]bool))
}

// segmentsOverlapFrom memoizes the segment sequence intersection search.
func segmentsOverlapFrom(a, b []string, i, j int, memo map[[2]int]bool) bool {
	key := [2]int{i, j}
	if result, ok := memo[key]; ok {
		return result
	}
	var result bool
	switch {
	case i == len(a) && j == len(b):
		result = true
	case i == len(a):
		result = allGlobStar(b[j:])
	case j == len(b):
		result = allGlobStar(a[i:])
	case a[i] == scopeGlobStar:
		result = segmentsOverlapFrom(a, b, i+1, j, memo) || segmentsOverlapFrom(a, b, i, j+1, memo)
	case b[j] == scopeGlobStar:
		result = segmentsOverlapFrom(a, b, i, j+1, memo) || segmentsOverlapFrom(a, b, i+1, j, memo)
	default:
		result = segmentPatternsOverlap(a[i], b[j]) && segmentsOverlapFrom(a, b, i+1, j+1, memo)
	}
	memo[key] = result
	return result
}

// allGlobStar reports whether every segment is a ** wildcard.
func allGlobStar(segments []string) bool {
	for _, segment := range segments {
		if segment != scopeGlobStar {
			return false
		}
	}
	return true
}

// segmentPatternsOverlap reports whether two single-segment glob patterns, in
// which * matches any run of characters and ? matches one character, can match
// a common segment name. Neither pattern may contain a path separator.
func segmentPatternsOverlap(a, b string) bool {
	left := []rune(a)
	right := []rune(b)
	n, m := len(left), len(right)
	dp := make([][]bool, n+1)
	for i := range dp {
		dp[i] = make([]bool, m+1)
	}
	dp[n][m] = true
	for i := n; i >= 0; i-- {
		for j := m; j >= 0; j-- {
			if i == n && j == m {
				continue
			}
			switch {
			case i == n:
				dp[i][j] = right[j] == '*' && dp[i][j+1]
			case j == m:
				dp[i][j] = left[i] == '*' && dp[i+1][j]
			case left[i] == '*':
				dp[i][j] = dp[i+1][j] || dp[i][j+1]
			case right[j] == '*':
				dp[i][j] = dp[i][j+1] || dp[i+1][j]
			default:
				dp[i][j] = segmentRunesMatch(left[i], right[j]) && dp[i+1][j+1]
			}
		}
	}
	return dp[0][0]
}

// segmentRunesMatch reports whether two segment pattern characters can match
// the same character.
func segmentRunesMatch(a, b rune) bool {
	return a == '?' || b == '?' || a == b
}
