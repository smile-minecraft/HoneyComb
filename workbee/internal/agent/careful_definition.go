package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// testDefinitions maps every file that defines a test to a digest of the part
// that defines it. A proof belongs to the definitions it was made with.
type testDefinitions map[string]string

var (
	testArguments = regexp.MustCompile(`(?:\[[^\]]*\]|\([^()]*\))+$`)
	// distinctiveName is a name nobody gives to anything but a test, so any file
	// that holds it has to do with the test.
	distinctiveName = regexp.MustCompile(`^(?:Test|Fuzz|Benchmark|Example|test)[A-Za-z0-9_]{3,}$`)
	goTestName      = regexp.MustCompile(`^(?:Test|Fuzz|Benchmark|Example)\w*(?:/|$)`)
)

// testWord is the part of a printed test name that the source has to hold: the
// function, or the title without the groups around it and its arguments. It is
// empty when the name is too short to look for.
func testWord(name string) string {
	if goTestName.MatchString(name) {
		name, _, _ = strings.Cut(name, "/")
	} else {
		name = strings.TrimSpace(testArguments.ReplaceAllString(name, ""))
		for _, separator := range []string{" > ", " \u203a ", "::"} {
			if at := strings.LastIndex(name, separator); at >= 0 {
				name = name[at+len(separator):]
			}
		}
		if !strings.ContainsAny(name, " \t") {
			name = name[strings.LastIndex(name, ".")+1:]
		}
	}
	if utf8.RuneCountInString(name) < 3 {
		return ""
	}
	return name
}

// testDefinition returns the digest of what one file says about the test, empty
// when the file does not define it.
//
// In Go it covers the file without its other functions, so that adding another
// test or changing a helper leaves the proof of the first one standing. What is
// left is not judged any further: an import, a constraint or a variable can
// change a test without being named in it. Everywhere else it covers the whole
// file. Only source code defines tests; documents, reports and data mention
// them.
func testDefinition(file string, content []byte, name string) string {
	word := testWord(name)
	extension := strings.ToLower(path.Ext(strings.TrimSuffix(file, worktree.InlineTests)))
	if word == "" || !sourceExtensions[extension] {
		return ""
	}
	if extension == ".go" && goTestName.MatchString(name) {
		names := strings.Split(name, "/")
		if !slices.ContainsFunc(names, func(name string) bool { return strings.Contains(string(content), name) }) {
			return ""
		}
		if parts, ok := goTestSource(content, names); ok {
			return digestOf(parts...)
		}
		// Code that does not parse is compared as a whole.
	}
	if !containsWord(string(content), word) {
		return ""
	}
	if !distinctiveName.MatchString(word) && !isTestPath(file) && !declaresTest(string(content), word) {
		return ""
	}
	return digestOf(string(content))
}

// sourceExtensions are the files that can define a test. A test in a language
// that is missing here has no known definition, and then a change of any test
// file voids its proof.
var sourceExtensions = func() map[string]bool {
	known := map[string]bool{}
	for _, extension := range strings.Fields(`
		.go .rs .py .pyi .js .jsx .mjs .cjs .ts .tsx .mts .cts .vue .svelte .astro .coffee
		.java .kt .kts .scala .groovy .clj .cljs .cljc .swift .m .mm
		.c .h .cc .cpp .cxx .hh .hpp .hxx .cs .fs .fsx .vb .zig .nim .d .cr .v .sol
		.rb .php .pl .pm .t .lua .dart .ex .exs .erl .elm .hs .ml .jl .r
		.sh .bash .zsh .bats .ps1 .feature .robot`) {
		known[extension] = true
	}
	return known
}()

func digestOf(parts ...string) string {
	if len(parts) == 0 {
		return ""
	}
	digest := sha256.New()
	for _, part := range parts {
		_, _ = digest.Write([]byte(part))
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// declaresTest looks for the usual ways to declare a test in a file that is not
// named like a test file. An ordinary name in product code is no declaration:
// the function that a test is named after would count as the test otherwise.
func declaresTest(content, word string) bool {
	quoted := regexp.QuoteMeta(word)
	return regexp.MustCompile(
		"\\b(?:test|it|specify|scenario)\\b[\\w.]*\\s*\\(\\s*[\"'`]" + quoted + "[\"'`]" +
			`|#\[(?:\w+::)*test\b[^\]]*\][^{}]*\bfn\s+` + quoted + `\b` +
			`|@(?:\w+)?Test\b[^{}]*\b(?:void|fun|func)\s+` + quoted + `\b`,
	).MatchString(content)
}

// containsWord reports whether content holds word and not only a longer name
// around it.
func containsWord(content, word string) bool {
	first, _ := utf8.DecodeRuneInString(word)
	last, _ := utf8.DecodeLastRuneInString(word)
	for from := 0; ; {
		at := strings.Index(content[from:], word)
		if at < 0 {
			return false
		}
		start, end := from+at, from+at+len(word)
		before, _ := utf8.DecodeLastRuneInString(content[:start])
		after, _ := utf8.DecodeRuneInString(content[end:])
		if !(nameRune(first) && nameRune(before)) && !(nameRune(last) && nameRune(after)) {
			return true
		}
		from = end
	}
}

func nameRune(r rune) bool {
	return r != utf8.RuneError && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
}

// goDirective matches the comments that change how a file is built.
var goDirective = regexp.MustCompile(`^//(?:go:|export |line )|^//\s*\+build\b|^/\*line `)

// goTestSource returns the parts of a Go file that a proof of the test covers:
// everything but the functions that only run when somebody calls them. It keeps
// the test function names[0], init and TestMain, which run without being called,
// all methods when a subtest is a suite method, and the directives on every
// function. It returns nothing when the file does not define the test, and
// false for code that does not parse.
func goTestSource(content []byte, names []string) ([]string, bool) {
	files := token.NewFileSet()
	parsed, err := parser.ParseFile(files, "", content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	base := files.File(parsed.FileStart)
	defined, suite := false, false
	for _, declaration := range parsed.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok {
			if function.Recv == nil {
				defined = defined || function.Name.Name == names[0]
			} else if slices.Contains(names[1:], function.Name.Name) {
				defined, suite = true, true
			}
		}
	}
	if !defined {
		return nil, true
	}
	var parts []string
	keep := func(from, to int) {
		if text := strings.TrimSpace(string(content[from:to])); text != "" {
			parts = append(parts, text)
		}
	}
	at := 0
	for _, declaration := range parsed.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		start, end := base.Offset(function.Pos()), base.Offset(function.End())
		if function.Doc != nil {
			start = base.Offset(function.Doc.Pos())
		}
		// Cutting at both ends of every function keeps a new one from joining or
		// parting what stands around it.
		keep(at, start)
		at = end
		name := function.Name.Name
		if function.Recv != nil && suite || function.Recv == nil && (name == names[0] || name == "init" || name == "TestMain") {
			keep(start, end)
		}
	}
	keep(at, len(content))
	for _, group := range parsed.Comments {
		for _, comment := range group.List {
			if goDirective.MatchString(comment.Text) {
				parts = append(parts, comment.Text)
			}
		}
	}
	return parts, true
}

// goEmbeds lists the patterns of the go:embed directives of a file.
func goEmbeds(content []byte) []string {
	var patterns []string
	for _, line := range strings.Split(string(content), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "//go:embed")
		if !ok {
			continue
		}
		for rest = strings.TrimSpace(rest); rest != ""; rest = strings.TrimSpace(rest) {
			pattern := rest
			if quoted, err := strconv.QuotedPrefix(rest); err == nil {
				pattern, _ = strconv.Unquote(quoted)
				rest = rest[len(quoted):]
			} else {
				if end := strings.IndexAny(rest, " \t"); end >= 0 {
					pattern = rest[:end]
				}
				rest = rest[len(pattern):]
			}
			patterns = append(patterns, strings.TrimPrefix(pattern, "all:"))
		}
	}
	return patterns
}

// embeds reports whether one of the patterns of a file in dir takes in file,
// itself or through a folder above it.
func embeds(patterns []string, dir, file string) bool {
	if dir != "." {
		inside, ok := strings.CutPrefix(file, dir+"/")
		if !ok {
			return false
		}
		file = inside
	}
	for _, pattern := range patterns {
		if pattern == "." {
			return true
		}
		for part := file; part != "."; part = path.Dir(part) {
			if matched, _ := path.Match(pattern, part); matched {
				return true
			}
		}
	}
	return false
}
