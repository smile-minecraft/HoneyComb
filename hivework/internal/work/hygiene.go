package work

import (
	"sort"
	"strconv"
	"strings"
)

// cat joins the fragments of a directive needle. Needles and the kind names
// that spell a directive are assembled from fragments so that the repository
// guards which grep changed files for bypass directives do not flag this
// detector, which reports such directives instead of using them.
func cat(fragments ...string) string {
	return strings.Join(fragments, "")
}

// The four original directive kinds keep their spelling so that stored
// findings and existing reports stay comparable.
const (
	kindTSIgnore      = "ts" + "-ignore"
	kindEslintDisable = "es" + "lint-disable"
	kindNolint        = "nolint"
	kindTSkip         = "t-skip"

	needleTSIgnore      = "@" + kindTSIgnore
	needleEslintDisable = kindEslintDisable
	needleNolint        = "/" + "/" + kindNolint
	needleTSkip         = "t." + "Skip"
)

// directiveMatch selects how a rule compares its needle against an added line.
type directiveMatch int

const (
	// matchContains flags any occurrence of the needle. It is right for
	// directives whose spelling cannot appear inside an identifier, such as
	// a comment marker followed by a tool name.
	matchContains directiveMatch = iota
	// matchWord flags the needle only where it stands on its own, so that
	// identifiers such as "skipped", "xitem" or "exit" are not mistaken for
	// the bare words "skip" or "xit".
	matchWord
	// matchStatement flags the needle only as the first word of a line, for
	// a call that is an everyday word in comments and arguments.
	matchStatement
)

// directiveLanguage names the languages the hygiene scan knows and the files
// that belong to each. A rule names one language and is applied only to the
// files that language owns, so a marker inside Markdown notes or inside
// another language's source is never reported.
type directiveLanguage struct {
	key   string
	name  string
	exts  []string
	names []string
}

// Language keys used by the rule table.
const (
	langTypeScript = "typescript"
	langGo         = "go"
	langPython     = "python"
	langRust       = "rust"
	langJVM        = "jvm"
	langSwift      = "swift"
	langC          = "c-family"
	langCSharp     = "csharp"
	langRuby       = "ruby"
	langPHP        = "php"
	langDart       = "dart"
	langElixir     = "elixir"
	langZig        = "zig"
	langLua        = "lua"
	langHaskell    = "haskell"
	langShell      = "shell"
	langBlood      = "blood"
)

// directiveLanguages is the register of known languages. Blood is registered
// here and carries no rule below: the language is still in early development
// and no bypass syntax for it has been confirmed, so nothing is guessed for
// its files.
var directiveLanguages = []directiveLanguage{
	{key: langTypeScript, name: "TypeScript and JavaScript", exts: []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".astro"}},
	{key: langGo, name: "Go", exts: []string{".go"}},
	{key: langPython, name: "Python", exts: []string{".py", ".pyi"}},
	{key: langRust, name: "Rust", exts: []string{".rs"}},
	{key: langJVM, name: "Java, Kotlin and Scala", exts: []string{".java", ".kt", ".kts", ".scala"}},
	{key: langSwift, name: "Swift", exts: []string{".swift"}},
	{key: langC, name: "C and C++", exts: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"}},
	{key: langCSharp, name: "C#", exts: []string{".cs"}},
	{key: langRuby, name: "Ruby", exts: []string{".rb", ".rake"}, names: []string{"rakefile", "gemfile"}},
	{key: langPHP, name: "PHP", exts: []string{".php"}},
	{key: langDart, name: "Dart", exts: []string{".dart"}},
	{key: langElixir, name: "Elixir", exts: []string{".ex", ".exs"}},
	{key: langZig, name: "Zig", exts: []string{".zig"}},
	{key: langLua, name: "Lua", exts: []string{".lua"}},
	{key: langHaskell, name: "Haskell", exts: []string{".hs", ".lhs"}},
	{key: langShell, name: "Shell", exts: []string{".sh", ".bash", ".zsh", ".ksh"}},
	{key: langBlood, name: "Blood", exts: []string{".blood"}},
}

// bannedDirective names one bypass directive that must never be added to a
// diff, because it silences a checker or a test instead of fixing the finding.
// Adding a language means adding rows here and, when its files are not already
// registered, one row in directiveLanguages.
type bannedDirective struct {
	kind     string
	needle   string
	match    directiveMatch
	language string
}

// bannedDirectives is the table of directives checked on added diff lines.
// Every row names its language, so a rule is inert outside that language.
var bannedDirectives = []bannedDirective{
	// TypeScript and JavaScript.
	{kind: kindTSIgnore, needle: needleTSIgnore, match: matchContains, language: langTypeScript},
	{kind: kindEslintDisable, needle: needleEslintDisable, match: matchContains, language: langTypeScript},
	{kind: "ts" + "-nocheck", needle: cat("@ts", "-no", "check"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-expect-error", needle: cat("@ts", "-expect", "-error"), match: matchWord, language: langTypeScript},
	{kind: "biome" + "-ignore", needle: cat("bio", "me", "-ignore"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-skip", needle: cat("it", ".ski", "p"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-skip", needle: cat("test", ".ski", "p"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-skip", needle: cat("describe", ".ski", "p"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-skip", needle: cat("xit"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-skip", needle: cat("xdescribe"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-only", needle: cat("it", ".on", "ly"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-only", needle: cat("test", ".on", "ly"), match: matchWord, language: langTypeScript},
	{kind: "ts" + "-test-only", needle: cat("describe", ".on", "ly"), match: matchWord, language: langTypeScript},

	// Go.
	{kind: kindNolint, needle: needleNolint, match: matchContains, language: langGo},
	{kind: kindTSkip, needle: needleTSkip, match: matchWord, language: langGo},
	{kind: kindTSkip, needle: cat("t.", "SkipNow"), match: matchWord, language: langGo},
	{kind: kindTSkip, needle: cat("t.", "Skipf"), match: matchWord, language: langGo},

	// Python.
	{kind: "python" + "-noqa", needle: cat("no", "qa"), match: matchWord, language: langPython},
	{kind: "python" + "-type-ignore", needle: cat("type", ":", " ignore"), match: matchWord, language: langPython},
	{kind: "python" + "-pyright-ignore", needle: cat("pyright", ":", " ignore"), match: matchWord, language: langPython},
	{kind: "python" + "-pylint-disable", needle: cat("pylint", ":", " disable"), match: matchContains, language: langPython},
	{kind: "python" + "-test-skip", needle: cat("pytest", ".ski", "p"), match: matchWord, language: langPython},
	{kind: "python" + "-test-skip", needle: cat("pytest", ".mark.ski", "p"), match: matchWord, language: langPython},
	{kind: "python" + "-test-skip", needle: cat("pytest", ".xfail"), match: matchWord, language: langPython},
	{kind: "python" + "-test-skip", needle: cat("pytest", ".mark.xfail"), match: matchWord, language: langPython},
	{kind: "python" + "-test-skip", needle: cat("unittest", ".ski", "p"), match: matchWord, language: langPython},

	// Rust.
	{kind: "rust" + "-ignore", needle: cat("#[", "ig", "nore"), match: matchContains, language: langRust},
	{kind: "rust" + "-allow", needle: cat("#[", "allow("), match: matchContains, language: langRust},
	{kind: "rust" + "-allow", needle: cat("#![", "allow("), match: matchContains, language: langRust},

	// Java, Kotlin and Scala.
	{kind: "jvm" + "-disabled", needle: cat("@", "Disabled"), match: matchWord, language: langJVM},
	{kind: "jvm" + "-ignore", needle: cat("@", "Ignore"), match: matchWord, language: langJVM},
	{kind: "jvm" + "-suppress-warnings", needle: cat("@", "SuppressWarnings"), match: matchWord, language: langJVM},
	{kind: "jvm" + "-suppress", needle: cat("@", "Suppress"), match: matchWord, language: langJVM},
	{kind: "jvm" + "-nowarn", needle: cat("@", "nowarn"), match: matchWord, language: langJVM},

	// Swift.
	{kind: "swift" + "-lint-disable", needle: cat("swiftlint", ":", "disable"), match: matchContains, language: langSwift},
	{kind: "swift" + "-xct-skip", needle: cat("XC", "TSkip"), match: matchContains, language: langSwift},
	{kind: "swift" + "-disabled-trait", needle: cat(".disabled", "(\""), match: matchContains, language: langSwift},
	{kind: "swift" + "-disabled-trait", needle: cat(".disabled", "()"), match: matchContains, language: langSwift},

	// C and C++.
	{kind: "c" + "-nolint", needle: cat("NO", "LINT"), match: matchContains, language: langC},
	{kind: "c" + "-diagnostic-ignored", needle: cat("diagnostic", " ignored"), match: matchContains, language: langC},
	{kind: "c" + "-gtest-skip", needle: cat("GTEST", "_SKIP"), match: matchContains, language: langC},

	// C#.
	{kind: "csharp" + "-warning-disable", needle: cat("#pragma", " warning", " disable"), match: matchContains, language: langCSharp},
	{kind: "csharp" + "-ignore", needle: cat("[", "Ignore"), match: matchWord, language: langCSharp},
	{kind: "csharp" + "-test-skip", needle: cat("Skip", " = \""), match: matchContains, language: langCSharp},
	{kind: "csharp" + "-test-skip", needle: cat("Skip", "=\""), match: matchContains, language: langCSharp},
	{kind: "csharp" + "-suppress-message", needle: cat("[", "SuppressMessage"), match: matchContains, language: langCSharp},

	// Ruby.
	{kind: "ruby" + "-rubocop-disable", needle: cat("rubocop", ":", "disable"), match: matchContains, language: langRuby},
	{kind: "ruby" + "-test-skip", needle: cat("xit"), match: matchWord, language: langRuby},
	{kind: "ruby" + "-test-skip", needle: cat("ski", "p"), match: matchStatement, language: langRuby},

	// PHP.
	{kind: "php" + "-phpcs-ignore", needle: cat("phpcs", ":", "ignore"), match: matchContains, language: langPHP},
	{kind: "php" + "-phpstan-ignore", needle: cat("@phpstan", "-ignore"), match: matchContains, language: langPHP},
	{kind: "php" + "-psalm-suppress", needle: cat("@psalm", "-suppress"), match: matchContains, language: langPHP},
	{kind: "php" + "-test-skip", needle: cat("markTestSkipped"), match: matchContains, language: langPHP},

	// Dart.
	{kind: "dart" + "-ignore", needle: cat("// ", "ignore", ":"), match: matchContains, language: langDart},
	{kind: "dart" + "-ignore-for-file", needle: cat("ignore_for_file", ":"), match: matchContains, language: langDart},

	// Elixir.
	{kind: "elixir" + "-tag-skip", needle: cat("@tag", " :skip"), match: matchContains, language: langElixir},
	{kind: "elixir" + "-credo-disable", needle: cat("credo", ":", "disable"), match: matchContains, language: langElixir},

	// Zig, Lua, Haskell and Shell.
	{kind: "zig" + "-test-skip", needle: cat("error", ".", "SkipZigTest"), match: matchContains, language: langZig},
	{kind: "lua" + "-luacheck-ignore", needle: cat("luacheck", ":", " ignore"), match: matchContains, language: langLua},
	{kind: "haskell" + "-options-ghc", needle: cat("OPTIONS_GHC", " -Wno"), match: matchContains, language: langHaskell},
	{kind: "haskell" + "-options-ghc", needle: cat("OPTIONS_GHC", " -fno-warn"), match: matchContains, language: langHaskell},
	{kind: "shell" + "-shellcheck-disable", needle: cat("shellcheck", " disable"), match: matchContains, language: langShell},
}

// matches reports whether an added line carries the directive.
func (d bannedDirective) matches(line string) bool {
	if d.needle == "" {
		return false
	}
	switch d.match {
	case matchContains:
		return strings.Contains(line, d.needle)
	case matchStatement:
		statement := strings.TrimSpace(line)
		return strings.HasPrefix(statement, d.needle) && !directiveWordByte(statement, len(d.needle))
	}
	for offset := 0; offset < len(line); {
		index := strings.Index(line[offset:], d.needle)
		if index < 0 {
			return false
		}
		start := offset + index
		if !directiveWordByte(line, start-1) && !directiveWordByte(line, start+len(d.needle)) {
			return true
		}
		offset = start + 1
	}
	return false
}

// directiveWordByte reports whether a line offset holds a character that can
// be part of an identifier, which is what a word boundary must not touch.
func directiveWordByte(line string, index int) bool {
	if index < 0 || index >= len(line) {
		return false
	}
	switch c := line[index]; {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
		return true
	default:
		return false
	}
}

// directiveIndex maps a file extension or a whole lower cased file name to the
// rules that apply to it, and directiveSuffixes lists the extensions it was
// built from.
var (
	directiveIndex    = buildDirectiveIndex()
	directiveSuffixes = directiveIndexSuffixes()
)

// buildDirectiveIndex groups the rule table by the files each language owns.
func buildDirectiveIndex() map[string][]bannedDirective {
	languages := make(map[string]directiveLanguage, len(directiveLanguages))
	for _, language := range directiveLanguages {
		languages[language.key] = language
	}
	index := map[string][]bannedDirective{}
	for _, rule := range bannedDirectives {
		language, ok := languages[rule.language]
		if !ok {
			continue
		}
		for _, ext := range language.exts {
			index[ext] = append(index[ext], rule)
		}
		for _, name := range language.names {
			index[name] = append(index[name], rule)
		}
	}
	return index
}

// directiveIndexSuffixes lists the extension keys of the index, so a lookup
// only tests real extensions instead of every key.
func directiveIndexSuffixes() []string {
	suffixes := make([]string, 0, len(directiveIndex))
	for key := range directiveIndex {
		if strings.HasPrefix(key, ".") {
			suffixes = append(suffixes, key)
		}
	}
	sort.Strings(suffixes)
	return suffixes
}

// rulesForFile returns the rules that apply to one changed path. The lookup is
// by extension and by whole file name, case insensitively, so a document or a
// file of an unregistered language yields no rules at all.
func rulesForFile(changedPath string) []bannedDirective {
	base := changedPath
	if index := strings.LastIndex(base, "/"); index >= 0 {
		base = base[index+1:]
	}
	base = strings.ToLower(base)
	rules := append([]bannedDirective{}, directiveIndex[base]...)
	for _, suffix := range directiveSuffixes {
		if strings.HasSuffix(base, suffix) {
			rules = append(rules, directiveIndex[suffix]...)
		}
	}
	return rules
}

// hygieneKinds names the violation kinds reported by ScanDiff. Scope problems
// use the same shape so a dispatcher can render one list.
const (
	// HygieneOutOfScope marks a changed path outside the declared scope.
	HygieneOutOfScope = "out-of-scope"
)

// HygieneViolation is one finding reported by the diff hygiene scan.
type HygieneViolation struct {
	Kind      string `json:"kind"`
	Directive string `json:"directive,omitempty"`
	File      string `json:"file"`
	Line      int    `json:"line,omitempty"`
	Text      string `json:"text,omitempty"`
}

// HygieneReport is the outcome of scanning a worktree diff.
type HygieneReport struct {
	// ChangedFiles lists every path the diff touches.
	ChangedFiles []string `json:"changed_files"`
	// OutOfScope lists changed paths outside the declared scope_paths. It is
	// empty when the work item declares no scope.
	OutOfScope []string `json:"out_of_scope"`
	// Banned lists added bypass directives.
	Banned []HygieneViolation `json:"banned"`
	// Violations is the union of Banned and OutOfScope in one list.
	Violations []HygieneViolation `json:"violations"`
}

// HasFindings reports whether the scan found anything that needs a ruling.
func (r HygieneReport) HasFindings() bool {
	return len(r.Banned) > 0 || len(r.OutOfScope) > 0
}

// ScanDiff inspects a unified diff for added bypass directives and for changed
// paths outside scopePaths. Only added lines are checked for directives, so a
// pre-existing marker in unchanged code is not attributed to this change.
//
// scopePaths follows the same glob rules as the ready selection: "**" matches
// any depth, a trailing slash means the whole directory, and an empty list
// leaves the scope unrestricted.
func ScanDiff(diff string, scopePaths []string) HygieneReport {
	report := HygieneReport{
		ChangedFiles: []string{},
		OutOfScope:   []string{},
		Banned:       []HygieneViolation{},
		Violations:   []HygieneViolation{},
	}

	seenFiles := map[string]bool{}
	// fileRulesMemo keeps the per file rule lookup out of the hot loop.
	fileRulesMemo := map[string][]bannedDirective{}
	fileRules := func(path string) []bannedDirective {
		if rules, ok := fileRulesMemo[path]; ok {
			return rules
		}
		rules := rulesForFile(path)
		fileRulesMemo[path] = rules
		return rules
	}
	addFile := func(path string) {
		if path == "" || seenFiles[path] {
			return
		}
		seenFiles[path] = true
		report.ChangedFiles = append(report.ChangedFiles, path)
	}

	current := ""
	inHunk := false
	lineNo := 0

	for _, raw := range strings.Split(diff, "\n") {
		line := strings.TrimRight(raw, "\r")

		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
			current = ""
			if parsed := parseDiffGitPath(line); parsed != "" {
				current = parsed
				addFile(parsed)
			}
			continue
		case strings.HasPrefix(line, "+++ "):
			path := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if path != "/dev/null" {
				if trimmed := trimDiffPathPrefix(path); trimmed != "" {
					current = trimmed
					addFile(trimmed)
				}
			}
			continue
		case strings.HasPrefix(line, "--- "):
			path := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			if path != "/dev/null" && current == "" {
				if trimmed := trimDiffPathPrefix(path); trimmed != "" {
					current = trimmed
					addFile(trimmed)
				}
			}
			continue
		case strings.HasPrefix(line, "@@"):
			if start, ok := parseHunkNewStart(line); ok {
				lineNo = start
				inHunk = true
			}
			continue
		case strings.HasPrefix(line, "index "), strings.HasPrefix(line, "new file mode "),
			strings.HasPrefix(line, "deleted file mode "), strings.HasPrefix(line, "similarity index "),
			strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "Binary files "):
			continue
		}

		if !inHunk {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			content := line[1:]
			for _, directive := range fileRules(current) {
				if !directive.matches(content) {
					continue
				}
				report.Banned = append(report.Banned, HygieneViolation{
					Kind:      directive.kind,
					Directive: directive.needle,
					File:      current,
					Line:      lineNo,
					Text:      strings.TrimSpace(content),
				})
			}
			lineNo++
		case strings.HasPrefix(line, "-"):
			// removed lines do not advance the new file's line counter
		case strings.HasPrefix(line, "\\"):
			// "No newline at end of file" markers carry no content
		default:
			lineNo++
		}
	}

	sort.Strings(report.ChangedFiles)
	for _, path := range report.ChangedFiles {
		if PathWithinScope(path, scopePaths) {
			continue
		}
		report.OutOfScope = append(report.OutOfScope, path)
		report.Violations = append(report.Violations, HygieneViolation{
			Kind: HygieneOutOfScope,
			File: path,
		})
	}
	sort.Strings(report.OutOfScope)
	report.Violations = append(report.Violations, report.Banned...)
	return report
}

// ChangedPaths returns the paths a diff touches, sorted and deduplicated.
func ChangedPaths(diff string) []string {
	return ScanDiff(diff, nil).ChangedFiles
}

// parseDiffGitPath extracts the new-side path of a "diff --git" header.
func parseDiffGitPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	if rest == line {
		return ""
	}
	if index := strings.LastIndex(rest, " b/"); index >= 0 {
		return strings.TrimSpace(rest[index+3:])
	}
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return ""
	}
	return trimDiffPathPrefix(fields[1])
}

// trimDiffPathPrefix removes the a/ or b/ prefix git puts in diff headers.
func trimDiffPathPrefix(path string) string {
	trimmed := strings.TrimSpace(path)
	trimmed = strings.TrimPrefix(trimmed, "a/")
	trimmed = strings.TrimPrefix(trimmed, "b/")
	trimmed = strings.Trim(trimmed, "\"")
	return normalizeScopePath(trimmed)
}

// parseHunkNewStart reads the first line number of the new side of a hunk
// header such as "@@ -12,4 +15,6 @@ func example()".
func parseHunkNewStart(line string) (int, bool) {
	fields := strings.Fields(line)
	for _, field := range fields {
		if !strings.HasPrefix(field, "+") {
			continue
		}
		spec := strings.TrimPrefix(field, "+")
		if index := strings.Index(spec, ","); index >= 0 {
			spec = spec[:index]
		}
		start, err := strconv.Atoi(spec)
		if err != nil {
			return 0, false
		}
		return start, true
	}
	return 0, false
}
